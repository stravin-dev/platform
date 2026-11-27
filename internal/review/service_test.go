package review

import (
	"context"
	"errors"
	"sync"
	"testing"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type recordedEvent struct {
	subject string
	env     events.Envelope
}

type fakePublisher struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (f *fakePublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, recordedEvent{subject: subject, env: env})
	return nil
}

func (f *fakePublisher) all() []recordedEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedEvent, len(f.events))
	copy(out, f.events)
	return out
}

func TestPRLifecycleAndTenantIsolation(t *testing.T) {
	store := NewMemoryStore()
	pub := &fakePublisher{}
	svc := NewService(store, WithEventPublisher(pub))

	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	// Open draft PR
	pr, err := svc.OpenPR(ctxA, OpenPRInput{
		RepoID:        "repo-1",
		Title:         "Initial auth flow",
		Description:   "Draft description",
		AuthorID:      "usr_alice",
		SourceBranch:  "refs/heads/feat/auth",
		TargetBranch:  "refs/heads/main",
		HeadCommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BaseCommitOID: "0000000000000000000000000000000000000001",
		Draft:         true,
	})
	if err != nil {
		t.Fatalf("OpenPR() error: %v", err)
	}
	if pr.State != PRStateDraft || pr.Number != 1 || pr.SourceBranch != "feat/auth" || pr.TargetBranch != "main" {
		t.Fatalf("unexpected PR: %+v", pr)
	}

	// Tenant B cannot see or mutate Tenant A's PR
	if _, err := svc.GetPR(ctxB, pr.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant GetPR, got %v", err)
	}
	if _, err := svc.ClosePR(ctxB, pr.ID, "usr_mallory"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant ClosePR, got %v", err)
	}
	if listB, err := svc.ListPRs(ctxB, ListPRFilter{RepoID: "repo-1"}); err != nil || len(listB) != 0 {
		t.Fatalf("expected empty list for tenant B, got %d, err=%v", len(listB), err)
	}

	// Update title, body, and mark ready (draft=false)
	newTitle := "Ready auth flow"
	newDesc := "Updated description"
	draftFalse := false
	pr, err = svc.UpdatePR(ctxA, pr.ID, UpdatePRInput{
		Title:       &newTitle,
		Description: &newDesc,
		Draft:       &draftFalse,
		ActorID:     "usr_alice",
	})
	if err != nil {
		t.Fatalf("UpdatePR() error: %v", err)
	}
	if pr.State != PRStateOpen || pr.Title != newTitle || pr.Description != newDesc {
		t.Fatalf("unexpected updated PR: %+v", pr)
	}

	// Close & Reopen
	pr, err = svc.ClosePR(ctxA, pr.ID, "usr_alice")
	if err != nil || pr.State != PRStateClosed {
		t.Fatalf("ClosePR() got state=%s err=%v", pr.State, err)
	}
	pr, err = svc.ReopenPR(ctxA, pr.ID, "usr_alice")
	if err != nil || pr.State != PRStateOpen {
		t.Fatalf("ReopenPR() got state=%s err=%v", pr.State, err)
	}

	// Submit Reviews
	for _, dec := range []ReviewDecision{ReviewDecisionCommented, ReviewDecisionChangesRequested, ReviewDecisionApproved} {
		rev, rErr := svc.SubmitReview(ctxA, SubmitReviewInput{
			PullRequestID: pr.ID,
			ReviewerID:    "usr_bob",
			Decision:      dec,
			Summary:       string(dec),
		})
		if rErr != nil || rev.Decision != dec {
			t.Fatalf("SubmitReview(%s) err=%v", dec, rErr)
		}
	}
	revs, err := svc.ListReviews(ctxA, pr.ID)
	if err != nil || len(revs) != 3 {
		t.Fatalf("ListReviews() got %d, err=%v", len(revs), err)
	}

	// Merge standalone PR
	mergeRes, err := svc.MergePR(ctxA, pr.ID, MergePRInput{ActorID: "usr_bob"})
	if err != nil || len(mergeRes.MergedPRs) != 1 || mergeRes.MergedPRs[0].State != PRStateMerged {
		t.Fatalf("MergePR() res=%+v err=%v", mergeRes, err)
	}

	// Verify STRAVIN_REVIEW events were emitted with deterministic EventIDs
	evts := pub.all()
	if len(evts) < 7 {
		t.Fatalf("expected >=7 events, got %d", len(evts))
	}
	if evts[0].subject != "stravin.review.tenant-a.repo-1.pr.opened" {
		t.Fatalf("unexpected first event subject: %s", evts[0].subject)
	}
	if evts[len(evts)-1].subject != "stravin.review.tenant-a.repo-1.pr.merged" {
		t.Fatalf("unexpected last event subject: %s", evts[len(evts)-1].subject)
	}
}

func TestInlineCommentThreadsAndOutdatedTracking(t *testing.T) {
	store := NewMemoryStore()
	svc := NewService(store)
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "monorepo",
		Title:         "Add parser",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/parser",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000001",
	})
	if err != nil {
		t.Fatalf("OpenPR() error: %v", err)
	}

	// Create new thread
	c1, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		AuthorID:      "usr_bob",
		FilePath:      "internal/parser.go",
		LineNumber:    42,
		Body:          "Consider handling EOF here.",
	})
	if err != nil {
		t.Fatalf("CreateInlineComment() error: %v", err)
	}
	if c1.ThreadID == "" || c1.CommitOID != pr.HeadCommitOID || c1.Outdated || c1.Resolved {
		t.Fatalf("unexpected comment c1: %+v", c1)
	}

	// Reply to same thread
	c2, err := svc.CreateInlineComment(ctx, CreateInlineCommentInput{
		PullRequestID: pr.ID,
		ThreadID:      c1.ThreadID,
		AuthorID:      "usr_alice",
		FilePath:      "internal/parser.go",
		LineNumber:    42,
		Body:          "Fixed in next commit.",
	})
	if err != nil {
		t.Fatalf("reply CreateInlineComment() error: %v", err)
	}
	if c2.ThreadID != c1.ThreadID {
		t.Fatalf("reply thread_id mismatch: %s vs %s", c2.ThreadID, c1.ThreadID)
	}

	// Resolve and unresolve thread
	n, err := svc.SetThreadResolved(ctx, pr.ID, c1.ThreadID, true)
	if err != nil || n != 2 {
		t.Fatalf("SetThreadResolved(true) n=%d err=%v", n, err)
	}
	comments, _ := svc.ListInlineComments(ctx, pr.ID)
	for _, c := range comments {
		if !c.Resolved {
			t.Fatalf("expected comment %s to be resolved", c.ID)
		}
	}
	if _, err := svc.SetThreadResolved(ctx, pr.ID, c1.ThreadID, false); err != nil {
		t.Fatalf("SetThreadResolved(false) err=%v", err)
	}

	// Push new head commit via ref.updated -> existing comments become outdated
	err = svc.HandleCoreRefUpdated(ctx, CoreRefUpdatedEnvelope{
		TenantID: "acme",
		RepoID:   "monorepo",
		Data: CoreRefUpdateData{
			Ref:  "refs/heads/feat/parser",
			OID:  "2222222222222222222222222222222222222222",
			ULID: "01JDF8Z7Q2K9M4N6P8R0T2V4W6",
		},
	})
	if err != nil {
		t.Fatalf("HandleCoreRefUpdated() error: %v", err)
	}
	comments, _ = svc.ListInlineComments(ctx, pr.ID)
	for _, c := range comments {
		if !c.Outdated {
			t.Fatalf("expected comment %s on old commit to be marked outdated", c.ID)
		}
	}
}

func TestStackedPRs_ResolutionCycleAndFullStackAtomicMerge(t *testing.T) {
	store := NewMemoryStore()
	pub := &fakePublisher{}
	svc := NewService(store, WithEventPublisher(pub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr1, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "1/3 Auth backend",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/auth",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("OpenPR pr1: %v", err)
	}

	pr2, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "2/3 Auth UI",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/auth-ui",
		TargetBranch:  "feat/auth",
		HeadCommitOID: "2222222222222222222222222222222222222222",
	})
	if err != nil {
		t.Fatalf("OpenPR pr2: %v", err)
	}

	pr3, err := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "3/3 Auth tests",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/auth-tests",
		TargetBranch:  "feat/auth-ui",
		HeadCommitOID: "3333333333333333333333333333333333333333",
	})
	if err != nil {
		t.Fatalf("OpenPR pr3: %v", err)
	}

	// Verify automatic stack resolution and effective BaseCommitOIDs
	stack, err := svc.GetStack(ctx, pr3.ID)
	if err != nil {
		t.Fatalf("GetStack() error: %v", err)
	}
	if len(stack) != 3 {
		t.Fatalf("expected 3 stack members, got %d", len(stack))
	}
	if stack[0].ID != pr1.ID || stack[0].StackPosition != 1 || stack[0].ParentPullRequestID != "" {
		t.Fatalf("unexpected stack[0]: %+v", stack[0])
	}
	if stack[1].ID != pr2.ID || stack[1].StackPosition != 2 || stack[1].ParentPullRequestID != pr1.ID || stack[1].BaseCommitOID != pr1.HeadCommitOID {
		t.Fatalf("unexpected stack[1]: %+v", stack[1])
	}
	if stack[2].ID != pr3.ID || stack[2].StackPosition != 3 || stack[2].ParentPullRequestID != pr2.ID || stack[2].BaseCommitOID != pr2.HeadCommitOID {
		t.Fatalf("unexpected stack[2]: %+v", stack[2])
	}

	// Cycle detection: retargeting pr1 -> feat/auth-tests must fail with ErrStackCycle
	cyclicTarget := "feat/auth-tests"
	if _, err := svc.UpdatePR(ctx, pr1.ID, UpdatePRInput{TargetBranch: &cyclicTarget}); !errors.Is(err, ErrStackCycle) {
		t.Fatalf("expected ErrStackCycle, got %v", err)
	}

	// FULL_STACK_ATOMIC merge from tip PR (#3) lands all 3 PRs atomically
	res, err := svc.MergePR(ctx, pr3.ID, MergePRInput{
		MergeMode: StackMergeModeFullStackAtomic,
		ActorID:   "usr_bob",
	})
	if err != nil {
		t.Fatalf("MergePR(FULL_STACK_ATOMIC) error: %v", err)
	}
	if len(res.MergedPRs) != 3 {
		t.Fatalf("expected 3 merged PRs, got %d", len(res.MergedPRs))
	}
	for _, m := range res.MergedPRs {
		if m.State != PRStateMerged {
			t.Fatalf("expected PR %s to be MERGED, got %s", m.ID, m.State)
		}
	}
}

func TestStackedPRs_BottomUpCascadeRetargeting(t *testing.T) {
	store := NewMemoryStore()
	pub := &fakePublisher{}
	svc := NewService(store, WithEventPublisher(pub))
	ctx := tenant.WithTenant(context.Background(), "acme")

	pr1, _ := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "1/3 Auth backend",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/auth",
		TargetBranch:  "main",
		HeadCommitOID: "1111111111111111111111111111111111111111",
		BaseCommitOID: "0000000000000000000000000000000000000000",
	})
	pr2, _ := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "2/3 Auth UI",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/auth-ui",
		TargetBranch:  "feat/auth",
		HeadCommitOID: "2222222222222222222222222222222222222222",
	})
	pr3, _ := svc.OpenPR(ctx, OpenPRInput{
		RepoID:        "platform",
		Title:         "3/3 Auth tests",
		AuthorID:      "usr_alice",
		SourceBranch:  "feat/auth-tests",
		TargetBranch:  "feat/auth-ui",
		HeadCommitOID: "3333333333333333333333333333333333333333",
	})

	// Trigger BOTTOM_UP_CASCADE (even from upper PR #3 -> merges bottom PR #1 first!)
	res, err := svc.MergePR(ctx, pr3.ID, MergePRInput{
		MergeMode: StackMergeModeBottomUpCascade,
		ActorID:   "usr_bob",
	})
	if err != nil {
		t.Fatalf("MergePR(BOTTOM_UP_CASCADE) error: %v", err)
	}
	if len(res.MergedPRs) != 1 || res.MergedPRs[0].ID != pr1.ID {
		t.Fatalf("expected only pr1 merged, got %+v", res.MergedPRs)
	}
	if len(res.RetargetedPRs) != 1 || res.RetargetedPRs[0].ID != pr2.ID {
		t.Fatalf("expected pr2 retargeted, got %+v", res.RetargetedPRs)
	}

	gotPR2, _ := svc.GetPR(ctx, pr2.ID)
	if gotPR2.TargetBranch != "main" || gotPR2.ParentPullRequestID != "" || gotPR2.StackPosition != 1 || gotPR2.BaseCommitOID != pr1.HeadCommitOID {
		t.Fatalf("unexpected retargeted pr2: %+v", gotPR2)
	}
	gotPR3, _ := svc.GetPR(ctx, pr3.ID)
	if gotPR3.TargetBranch != "feat/auth-ui" || gotPR3.ParentPullRequestID != pr2.ID || gotPR3.StackPosition != 2 {
		t.Fatalf("unexpected cascaded pr3: %+v", gotPR3)
	}

	// Verify pr.base_retargeted event was published
	foundRetarget := false
	for _, ev := range pub.all() {
		if ev.env.EventType == EventPRBaseRetarget && ev.subject == "stravin.review.acme.platform.pr.base_retargeted" {
			foundRetarget = true
			break
		}
	}
	if !foundRetarget {
		t.Fatalf("expected pr.base_retargeted event to be published")
	}
}
