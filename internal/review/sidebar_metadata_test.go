package review_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type stubRBACChecker struct {
	roles map[string]string // principalID -> highest role
}

func (c stubRBACChecker) CheckPermission(_ context.Context, _, principalID, _, minimumRole string) (bool, error) {
	rank := map[string]int{
		rbac.RoleRead:       1,
		rbac.RoleWrite:      2,
		rbac.RoleMaintainer: 3,
		rbac.RoleAdmin:      4,
		rbac.RoleOwner:      5,
	}
	return rank[c.roles[principalID]] >= rank[minimumRole], nil
}

func TestPRSidebarMetadata_AssignableLabelsAndPersistence(t *testing.T) {
	// Fake stravin-auth assignable server returning ONLY write-eligible users & teams.
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/rbac/assignable" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("min_role") != rbac.RoleWrite {
			t.Errorf("expected min_role=write, got %q", r.URL.Query().Get("min_role"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(review.AssignableResponse{
			Users: []review.AssignableUser{
				{ID: "usr_alice", Username: "alice", DisplayName: "Alice Dev", AvatarURL: "/api/v1/avatars/users/alice", Role: "write"},
				{ID: "usr_bob", Username: "bob", DisplayName: "Bob Maintainer", AvatarURL: "/api/v1/avatars/users/bob", Role: "maintainer"},
			},
			Teams: []review.AssignableTeam{
				{ID: "team_core", OrgID: "org_acme", OrgFullPath: "acme", Slug: "core-eng", Name: "Core Engineering", Role: "write"},
			},
		})
	}))
	defer authSrv.Close()

	store := review.NewMemoryStore()
	svc := review.NewService(
		store,
		review.WithOrgAuthorizer(&review.HTTPOrgAuthorizer{
			BaseURL: authSrv.URL,
			Client:  authSrv.Client(),
		}),
	)

	checker := stubRBACChecker{
		roles: map[string]string{
			"usr_alice":  rbac.RoleWrite,
			"usr_reader": rbac.RoleRead,
		},
	}
	h := review.NewHandler(svc, review.WithRBACChecker(checker))

	ctx := tenant.WithTenant(context.Background(), "acme")
	repoID := "acme/platform"
	pr, err := svc.OpenPR(ctx, review.OpenPRInput{
		RepoID:       repoID,
		Title:        "Add sidebar pickers",
		Description:  "Initial PR",
		AuthorID:     "usr_alice",
		SourceBranch: "feat/sidebar",
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("OpenPR: %v", err)
	}

	encodedRepo := url.PathEscape(repoID)

	// 1. GET /v1/repos/{repo_id}/assignable returns write-eligible users & teams.
	req := httptest.NewRequest(http.MethodGet, "/v1/repos/"+encodedRepo+"/assignable", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(rbac.ActorHeaderName, "usr_reader")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET assignable expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var assignable review.AssignableResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &assignable); err != nil {
		t.Fatalf("unmarshal assignable: %v", err)
	}
	if len(assignable.Users) != 2 || len(assignable.Teams) != 1 {
		t.Fatalf("unexpected assignable payload: %+v", assignable)
	}

	// 2. GET /v1/repos/{repo_id}/labels returns default repo labels.
	lblReq := httptest.NewRequest(http.MethodGet, "/v1/repos/"+encodedRepo+"/labels", nil)
	lblReq.Header.Set(tenant.HeaderName, "acme")
	lblReq.Header.Set(rbac.ActorHeaderName, "usr_reader")
	lblRec := httptest.NewRecorder()
	h.ServeHTTP(lblRec, lblReq)
	if lblRec.Code != http.StatusOK {
		t.Fatalf("GET labels expected 200, got %d: %s", lblRec.Code, lblRec.Body.String())
	}
	var lblPayload struct {
		Labels []review.RepoLabel `json:"labels"`
	}
	if err := json.Unmarshal(lblRec.Body.Bytes(), &lblPayload); err != nil {
		t.Fatalf("unmarshal labels: %v", err)
	}
	if len(lblPayload.Labels) < 6 {
		t.Fatalf("expected >= 6 default repo labels, got %d", len(lblPayload.Labels))
	}

	// 3. PATCH by read-only user is rejected with 403 Forbidden.
	patchBody := map[string]any{
		"labels": []review.RepoLabel{{Name: "bug"}},
	}
	rawBody, _ := json.Marshal(patchBody)
	readPatch := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(rawBody))
	readPatch.Header.Set(tenant.HeaderName, "acme")
	readPatch.Header.Set(rbac.ActorHeaderName, "usr_reader")
	readRec := httptest.NewRecorder()
	h.ServeHTTP(readRec, readPatch)
	if readRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only PATCH, got %d: %s", readRec.Code, readRec.Body.String())
	}

	// 4. PATCH with non-write user reviewer is rejected with 400.
	badRevBody, _ := json.Marshal(map[string]any{
		"reviewers": []review.PRReviewer{{Kind: review.ReviewerKindUser, ID: "usr_reader", Slug: "reader"}},
	})
	badRevReq := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(badRevBody))
	badRevReq.Header.Set(tenant.HeaderName, "acme")
	badRevReq.Header.Set(rbac.ActorHeaderName, "usr_alice")
	badRevRec := httptest.NewRecorder()
	h.ServeHTTP(badRevRec, badRevReq)
	if badRevRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-write reviewer, got %d: %s", badRevRec.Code, badRevRec.Body.String())
	}

	// 5. PATCH with non-write team reviewer is rejected with 400.
	badTeamBody, _ := json.Marshal(map[string]any{
		"reviewers": []review.PRReviewer{{Kind: review.ReviewerKindTeam, ID: "team_readonly", Slug: "observers"}},
	})
	badTeamReq := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(badTeamBody))
	badTeamReq.Header.Set(tenant.HeaderName, "acme")
	badTeamReq.Header.Set(rbac.ActorHeaderName, "usr_alice")
	badTeamRec := httptest.NewRecorder()
	h.ServeHTTP(badTeamRec, badTeamReq)
	if badTeamRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-write team reviewer, got %d: %s", badTeamRec.Code, badTeamRec.Body.String())
	}

	// 6. PATCH with non-write assignee is rejected with 400.
	badAsgBody, _ := json.Marshal(map[string]any{
		"assignees": []review.PRAssignee{{ID: "usr_reader", Username: "reader"}},
	})
	badAsgReq := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(badAsgBody))
	badAsgReq.Header.Set(tenant.HeaderName, "acme")
	badAsgReq.Header.Set(rbac.ActorHeaderName, "usr_alice")
	badAsgRec := httptest.NewRecorder()
	h.ServeHTTP(badAsgRec, badAsgReq)
	if badAsgRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-write assignee, got %d: %s", badAsgRec.Code, badAsgRec.Body.String())
	}

	// 7. PATCH with > 10 assignees is rejected with 400.
	tooMany := make([]review.PRAssignee, 11)
	for i := range tooMany {
		tooMany[i] = review.PRAssignee{ID: "usr_alice", Username: "alice"}
	}
	tooManyBody, _ := json.Marshal(map[string]any{"assignees": tooMany})
	tooManyReq := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(tooManyBody))
	tooManyReq.Header.Set(tenant.HeaderName, "acme")
	tooManyReq.Header.Set(rbac.ActorHeaderName, "usr_alice")
	tooManyRec := httptest.NewRecorder()
	h.ServeHTTP(tooManyRec, tooManyReq)
	if tooManyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >10 assignees, got %d: %s", tooManyRec.Code, tooManyRec.Body.String())
	}

	// 8. Valid PATCH persists reviewers (user + team), assignees, and labels.
	validBody, _ := json.Marshal(map[string]any{
		"reviewers": []review.PRReviewer{
			{Kind: review.ReviewerKindUser, ID: "usr_bob", Slug: "bob"},
			{Kind: review.ReviewerKindTeam, ID: "team_core", Slug: "core-eng"},
		},
		"assignees": []review.PRAssignee{
			{ID: "usr_alice", Username: "alice"},
		},
		"labels": []review.RepoLabel{
			{Name: "bug"},
			{Name: "dependencies"},
		},
	})
	validReq := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(validBody))
	validReq.Header.Set(tenant.HeaderName, "acme")
	validReq.Header.Set(rbac.ActorHeaderName, "usr_alice")
	validRec := httptest.NewRecorder()
	h.ServeHTTP(validRec, validReq)
	if validRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid PATCH, got %d: %s", validRec.Code, validRec.Body.String())
	}

	var updated review.PullRequest
	if err := json.Unmarshal(validRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal updated PR: %v", err)
	}
	if len(updated.Reviewers) != 2 {
		t.Fatalf("expected 2 reviewers, got %+v", updated.Reviewers)
	}
	if updated.Reviewers[0].DisplayName != "Bob Maintainer" {
		t.Errorf("expected enriched reviewer display_name 'Bob Maintainer', got %q", updated.Reviewers[0].DisplayName)
	}
	if updated.Reviewers[1].Kind != review.ReviewerKindTeam || updated.Reviewers[1].Slug != "acme/core-eng" {
		t.Errorf("expected enriched team reviewer 'acme/core-eng', got %+v", updated.Reviewers[1])
	}
	if len(updated.Assignees) != 1 || updated.Assignees[0].Username != "alice" {
		t.Fatalf("expected 1 assignee alice, got %+v", updated.Assignees)
	}
	if len(updated.Labels) != 2 || updated.Labels[0].Color != "#d73a4a" {
		t.Fatalf("expected 2 enriched labels with bug=#d73a4a, got %+v", updated.Labels)
	}

	// 9. GET PR confirms persistence.
	getReq := httptest.NewRequest(http.MethodGet, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, nil)
	getReq.Header.Set(tenant.HeaderName, "acme")
	getReq.Header.Set(rbac.ActorHeaderName, "usr_reader")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET PR expected 200, got %d: %s", getRec.Code, getRec.Body.String())
	}
	var detail struct {
		PullRequest review.PullRequest `json:"pull_request"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal GET PR: %v", err)
	}
	if len(detail.PullRequest.Reviewers) != 2 || len(detail.PullRequest.Assignees) != 1 || len(detail.PullRequest.Labels) != 2 {
		t.Fatalf("GET PR did not persist sidebar metadata: %+v", detail.PullRequest)
	}

	// 9b. Repo PR list (GET /v1/repos/{repo_id}/pulls) and ListRecentPullRequests include persisted labels.
	listReq := httptest.NewRequest(http.MethodGet, "/v1/repos/"+encodedRepo+"/pulls", nil)
	listReq.Header.Set(tenant.HeaderName, "acme")
	listReq.Header.Set(rbac.ActorHeaderName, "usr_reader")
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET repo pulls expected 200, got %d: %s", listRec.Code, listRec.Body.String())
	}
	var listPayload struct {
		PullRequests []review.PullRequest `json:"pull_requests"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal repo pulls: %v", err)
	}
	if len(listPayload.PullRequests) != 1 || len(listPayload.PullRequests[0].Labels) != 2 {
		t.Fatalf("expected repo PR list to include 2 labels, got %+v", listPayload.PullRequests)
	}
	if listPayload.PullRequests[0].Labels[0].Name != "bug" || listPayload.PullRequests[0].Labels[0].Color != "#d73a4a" {
		t.Fatalf("unexpected repo PR list label[0]: %+v", listPayload.PullRequests[0].Labels[0])
	}

	recentPRs, err := svc.ListRecentPullRequests(ctx, review.ListRecentPRsFilter{
		RepoIDs:          []string{repoID},
		IncludeAllStates: true,
		Limit:            10,
	})
	if err != nil {
		t.Fatalf("ListRecentPullRequests: %v", err)
	}
	if len(recentPRs) != 1 || len(recentPRs[0].Labels) != 2 || recentPRs[0].Labels[0].Name != "bug" {
		t.Fatalf("expected ListRecentPullRequests to include 2 labels, got %+v", recentPRs)
	}

	// 10. Clearing with empty slices persists empty state.
	clearBody, _ := json.Marshal(map[string]any{
		"reviewers": []review.PRReviewer{},
		"assignees": []review.PRAssignee{},
		"labels":    []review.RepoLabel{},
	})
	clearReq := httptest.NewRequest(http.MethodPatch, "/v1/repos/"+encodedRepo+"/pulls/"+pr.ID, bytes.NewReader(clearBody))
	clearReq.Header.Set(tenant.HeaderName, "acme")
	clearReq.Header.Set(rbac.ActorHeaderName, "usr_alice")
	clearRec := httptest.NewRecorder()
	h.ServeHTTP(clearRec, clearReq)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on clear PATCH, got %d: %s", clearRec.Code, clearRec.Body.String())
	}
	var cleared review.PullRequest
	if err := json.Unmarshal(clearRec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("unmarshal cleared PR: %v", err)
	}
	if len(cleared.Reviewers) != 0 || len(cleared.Assignees) != 0 || len(cleared.Labels) != 0 {
		t.Fatalf("expected cleared metadata, got reviewers=%+v assignees=%+v labels=%+v", cleared.Reviewers, cleared.Assignees, cleared.Labels)
	}
}
