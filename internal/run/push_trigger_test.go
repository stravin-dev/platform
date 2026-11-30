package run_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/tenant"
)

type stubGitWorkflowFetcher struct {
	trees map[string]struct {
		treeOID string
		entries []run.WorkflowTreeEntry
		err     error
	}
	blobs   map[string][]byte
	commits map[string]run.CommitMetadata
}

func (s *stubGitWorkflowFetcher) ListWorkflowTree(_ context.Context, coreTenantID, coreRepoID, commitOID, dirPath string) (string, []run.WorkflowTreeEntry, error) {
	key := coreTenantID + "\x00" + coreRepoID + "\x00" + commitOID + "\x00" + dirPath
	t, ok := s.trees[key]
	if !ok {
		return "", nil, status.Error(codes.NotFound, "tree not found")
	}
	return t.treeOID, t.entries, t.err
}

func (s *stubGitWorkflowFetcher) GetBlob(_ context.Context, _, _, blobOID string, _ uint64) ([]byte, error) {
	data, ok := s.blobs[blobOID]
	if !ok {
		return nil, status.Error(codes.NotFound, "blob not found")
	}
	return data, nil
}

func (s *stubGitWorkflowFetcher) GetCommit(_ context.Context, _, _, commitOID string) (run.CommitMetadata, error) {
	cm, ok := s.commits[commitOID]
	if !ok {
		return run.CommitMetadata{}, status.Error(codes.NotFound, "commit not found")
	}
	return cm, nil
}

func TestCoreRefConsumer_PushTriggersWorkflowIdempotentlyAndSkipsNonPush(t *testing.T) {
	// Fake stravin-review catalog HTTP server resolving (default, repo_01core) -> acme/demo.
	reviewSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/catalog/repos/by-core" &&
			r.URL.Query().Get("core_tenant_id") == "default" &&
			r.URL.Query().Get("core_repo_id") == "repo_01core" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tenant_id":      "default",
				"owner_slug":     "acme",
				"name":           "demo",
				"full_name":      "acme/demo",
				"core_tenant_id": "default",
				"core_repo_id":   "repo_01core",
				"default_branch": "main",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer reviewSrv.Close()

	commitMain := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	commitRelease := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	treeOID := "1111111111111111111111111111111111111111"

	preCommitYAML := `
name: Pre-commit
on: push
jobs:
  lint:
    runs-on: ubuntu-latest
    steps:
      - id: precommit
        name: Run pre-commit
        run: pre-commit run --all-files
`
	prOnlyYAML := `
name: PR Checks
on: pull_request
jobs:
  check:
    steps:
      - id: test
        run: echo pr
`
	releaseOnlyYAML := `
name: Release Push
on:
  push:
    branches:
      - "release/*"
jobs:
  release:
    steps:
      - id: rel
        run: echo release
`

	fetcher := &stubGitWorkflowFetcher{
		trees: map[string]struct {
			treeOID string
			entries []run.WorkflowTreeEntry
			err     error
		}{
			"default\x00repo_01core\x00" + commitMain + "\x00.stravin/workflows": {
				treeOID: treeOID,
				entries: []run.WorkflowTreeEntry{
					{Name: "pre-commit.yml", Type: "blob", OID: "blob_precommit"},
					{Name: "pr-only.yml", Type: "blob", OID: "blob_pr"},
					{Name: "release.yaml", Type: "blob", OID: "blob_release"},
					{Name: "README.md", Type: "blob", OID: "blob_readme"},
				},
			},
			"default\x00repo_01core\x00" + commitRelease + "\x00.stravin/workflows": {
				treeOID: treeOID,
				entries: []run.WorkflowTreeEntry{
					{Name: "release.yaml", Type: "blob", OID: "blob_release"},
				},
			},
		},
		blobs: map[string][]byte{
			"blob_precommit": []byte(preCommitYAML),
			"blob_pr":        []byte(prOnlyYAML),
			"blob_release":   []byte(releaseOnlyYAML),
		},
		commits: map[string]run.CommitMetadata{
			commitMain: {
				Message:     "\n  feat(run): add workflow display metadata\n\nDetailed body line.",
				AuthorName:  "Alice Developer",
				AuthorEmail: "alice@example.com",
			},
			commitRelease: {
				Message:     strings.Repeat("x", 240) + "\nsecond line",
				AuthorName:  "",
				AuthorEmail: "release-bot@example.com",
			},
		},
	}

	resolver := run.NewHTTPReviewRepoResolver(reviewSrv.URL, reviewSrv.Client())
	svc := run.NewService(run.NewMemoryStore(), run.WithRepoResolver(resolver))
	consumer := run.NewCoreRefConsumer(svc, fetcher, resolver, nil)

	pushMainPayload, err := json.Marshal(run.CoreRefUpdatedEnvelope{
		EventID:   "evt_1",
		EventType: "ref.updated",
		TenantID:  "default",
		RepoID:    "repo_01core",
		Data: run.CoreRefUpdateData{
			Ref:     "refs/heads/main",
			OID:     commitMain,
			PrevOID: "0000000000000000000000000000000000000000",
			ActorID: "usr_alice",
		},
	})
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}

	subj := "stravin.core.default.repo_01core.ref.updated"
	if err := consumer.HandleMessage(context.Background(), subj, pushMainPayload); err != nil {
		t.Fatalf("HandleMessage(main push): %v", err)
	}

	// Redelivery of the exact same message must be idempotent (no duplicate run).
	if err := consumer.HandleMessage(context.Background(), subj, pushMainPayload); err != nil {
		t.Fatalf("HandleMessage(redelivery): %v", err)
	}

	ctx := tenant.WithTenant(context.Background(), "default")
	runs, err := svc.ListWorkflowRuns(ctx, run.ListRunsFilter{RepoID: "acme/demo"})
	if err != nil {
		t.Fatalf("ListWorkflowRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected exactly 1 triggered run on main push, got %d: %+v", len(runs), runs)
	}
	gotRun := runs[0]
	if gotRun.WorkflowPath != ".stravin/workflows/pre-commit.yml" {
		t.Fatalf("workflow_path = %q, want .stravin/workflows/pre-commit.yml", gotRun.WorkflowPath)
	}
	if gotRun.TriggerEvent != "push" || gotRun.CommitOID != commitMain || gotRun.RefName != "refs/heads/main" {
		t.Fatalf("unexpected run metadata: %+v", gotRun)
	}
	if gotRun.CoreTenantID != "default" || gotRun.CoreRepoID != "repo_01core" {
		t.Fatalf("expected immutable core keys (default, repo_01core), got (%q, %q)", gotRun.CoreTenantID, gotRun.CoreRepoID)
	}
	if gotRun.RunNumber != 1 {
		t.Fatalf("expected first run_number = 1, got %d", gotRun.RunNumber)
	}
	if gotRun.CommitTitle != "feat(run): add workflow display metadata" {
		t.Fatalf("commit_title = %q, want %q", gotRun.CommitTitle, "feat(run): add workflow display metadata")
	}
	if gotRun.ActorName != "Alice Developer" {
		t.Fatalf("actor_name = %q, want %q", gotRun.ActorName, "Alice Developer")
	}

	// ClaimJobLease must surface CommitOID, RefName, CoreTenantID, CoreRepoID for stravin-runner.
	claim, err := svc.ClaimJobLease(ctx, run.ClaimLeaseInput{
		RunnerPool:       run.PoolDefault,
		RunnerInstanceID: "runner-1",
		Labels:           []string{"ubuntu-latest"},
	})
	if err != nil {
		t.Fatalf("ClaimJobLease: %v", err)
	}
	if claim.CommitOID != commitMain || claim.RefName != "refs/heads/main" ||
		claim.CoreTenantID != "default" || claim.CoreRepoID != "repo_01core" {
		t.Fatalf("unexpected claim metadata: %+v", claim)
	}

	// Push to release/v1 should match the branch-filtered release.yaml workflow.
	pushReleasePayload, _ := json.Marshal(run.CoreRefUpdatedEnvelope{
		EventID:   "evt_2",
		EventType: "ref.updated",
		TenantID:  "default",
		RepoID:    "repo_01core",
		Data: run.CoreRefUpdateData{
			Ref: "refs/heads/release/v1",
			OID: commitRelease,
		},
	})
	if err := consumer.HandleMessage(context.Background(), subj, pushReleasePayload); err != nil {
		t.Fatalf("HandleMessage(release push): %v", err)
	}
	runs, _ = svc.ListWorkflowRuns(ctx, run.ListRunsFilter{RepoID: "acme/demo"})
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs after release/v1 push, got %d", len(runs))
	}
	var releaseRun run.WorkflowRun
	for _, r := range runs {
		if r.CommitOID == commitRelease {
			releaseRun = r
			break
		}
	}
	if releaseRun.RunNumber != 2 {
		t.Fatalf("expected second run_number = 2, got %d", releaseRun.RunNumber)
	}
	if releaseRun.ActorName != "release-bot" || strings.Contains(releaseRun.ActorName, "@") {
		t.Fatalf("expected email local-part actor_name without raw email, got %q", releaseRun.ActorName)
	}
	if len([]rune(releaseRun.CommitTitle)) != 200 || !strings.HasSuffix(releaseRun.CommitTitle, "…") {
		t.Fatalf("expected truncated 200-rune commit_title with ellipsis, got len=%d %q", len([]rune(releaseRun.CommitTitle)), releaseRun.CommitTitle)
	}

	// Branch deletion (all-zero OID) and tag push must be ignored cleanly.
	deletePayload, _ := json.Marshal(run.CoreRefUpdatedEnvelope{
		EventID:  "evt_3",
		TenantID: "default",
		RepoID:   "repo_01core",
		Data: run.CoreRefUpdateData{
			Ref: "refs/heads/main",
			OID: "0000000000000000000000000000000000000000",
		},
	})
	if err := consumer.HandleMessage(context.Background(), subj, deletePayload); err != nil {
		t.Fatalf("HandleMessage(delete): %v", err)
	}
	tagPayload, _ := json.Marshal(run.CoreRefUpdatedEnvelope{
		EventID:  "evt_4",
		TenantID: "default",
		RepoID:   "repo_01core",
		Data: run.CoreRefUpdateData{
			Ref: "refs/tags/v1.0.0",
			OID: commitMain,
		},
	})
	if err := consumer.HandleMessage(context.Background(), subj, tagPayload); err != nil {
		t.Fatalf("HandleMessage(tag): %v", err)
	}
	runs, _ = svc.ListWorkflowRuns(ctx, run.ListRunsFilter{RepoID: "acme/demo"})
	if len(runs) != 2 {
		t.Fatalf("expected still 2 runs after delete/tag events, got %d", len(runs))
	}

	// Repo with no .stravin/workflows directory must return nil (ack cleanly).
	noWfPayload, _ := json.Marshal(run.CoreRefUpdatedEnvelope{
		EventID:  "evt_5",
		TenantID: "default",
		RepoID:   "repo_nowf",
		Data: run.CoreRefUpdateData{
			Ref: "refs/heads/main",
			OID: "cccccccccccccccccccccccccccccccccccccccc",
		},
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.default.repo_nowf.ref.updated", noWfPayload); err != nil {
		t.Fatalf("HandleMessage(no workflows dir): %v", err)
	}
}

func TestWorkflowRun_RunNumberMonotonicPerTenantRepo(t *testing.T) {
	store := run.NewMemoryStore()
	ctx := context.Background()

	r1, err := store.CreateRun(ctx, run.WorkflowRun{
		ID:       "run_1",
		TenantID: "t1",
		RepoID:   "acme/alpha",
	})
	if err != nil {
		t.Fatalf("CreateRun r1: %v", err)
	}
	r2, err := store.CreateRun(ctx, run.WorkflowRun{
		ID:          "run_2",
		TenantID:    "t1",
		RepoID:      "acme/alpha",
		CommitTitle: "fix: retry logic",
		ActorName:   "Ben",
	})
	if err != nil {
		t.Fatalf("CreateRun r2: %v", err)
	}
	rOtherRepo, err := store.CreateRun(ctx, run.WorkflowRun{
		ID:       "run_3",
		TenantID: "t1",
		RepoID:   "acme/beta",
	})
	if err != nil {
		t.Fatalf("CreateRun rOtherRepo: %v", err)
	}
	rExplicit, err := store.CreateRun(ctx, run.WorkflowRun{
		ID:        "run_4",
		TenantID:  "t1",
		RepoID:    "acme/alpha",
		RunNumber: 42,
	})
	if err != nil {
		t.Fatalf("CreateRun rExplicit: %v", err)
	}
	rNext, err := store.CreateRun(ctx, run.WorkflowRun{
		ID:       "run_5",
		TenantID: "t1",
		RepoID:   "acme/alpha",
	})
	if err != nil {
		t.Fatalf("CreateRun rNext: %v", err)
	}

	if r1.RunNumber != 1 || r2.RunNumber != 2 {
		t.Fatalf("expected alpha runs 1, 2; got %d, %d", r1.RunNumber, r2.RunNumber)
	}
	if rOtherRepo.RunNumber != 1 {
		t.Fatalf("expected beta run_number 1, got %d", rOtherRepo.RunNumber)
	}
	if rExplicit.RunNumber != 42 || rNext.RunNumber != 43 {
		t.Fatalf("expected explicit 42 then 43, got %d, %d", rExplicit.RunNumber, rNext.RunNumber)
	}

	got, err := store.GetRun(ctx, "t1", "run_2")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.RunNumber != 2 || got.CommitTitle != "fix: retry logic" || got.ActorName != "Ben" {
		t.Fatalf("unexpected GetRun display metadata: %+v", got)
	}
}
