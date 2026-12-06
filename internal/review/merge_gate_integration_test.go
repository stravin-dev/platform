package review_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"stravin.dev/platform/internal/gate"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type mapRBACChecker struct {
	roles map[string]string // principal|repo -> highest role
}

func (m *mapRBACChecker) CheckPermission(_ context.Context, _, principalID, repoID, minimumRole string) (bool, error) {
	rank := map[string]int{
		rbac.RoleRead:       1,
		rbac.RoleWrite:      2,
		rbac.RoleMaintainer: 3,
		rbac.RoleAdmin:      4,
		rbac.RoleOwner:      5,
	}
	got := rank[m.roles[principalID+"|"+repoID]]
	want := rank[minimumRole]
	return want > 0 && got >= want, nil
}

func TestReviewToGate_MergePullRequestPolicyEnforcement(t *testing.T) {
	checker := &mapRBACChecker{
		roles: map[string]string{
			"usr_maint|hello/bar":        rbac.RoleMaintainer,
			"usr_writer|hello/bar":       rbac.RoleWrite,
			"usr_rev|hello/bar":          rbac.RoleWrite,
			"usr_maint|hello/world/bar":  rbac.RoleMaintainer,
			"usr_writer|hello/world/bar": rbac.RoleWrite,
			"usr_rev|hello/world/bar":    rbac.RoleWrite,
		},
	}

	var reviewSrv *httptest.Server
	var reviewClient *gate.HTTPReviewClient
	gateSvc := gate.NewService(gate.NewMemoryStore())
	gateSrv := httptest.NewServer(gate.NewHandler(gateSvc, gate.WithRBACChecker(checker)))
	t.Cleanup(gateSrv.Close)

	reviewSvc := review.NewService(
		review.NewMemoryStore(),
		review.WithGatePolicyClient(review.NewHTTPGatePolicyClient(gateSrv.URL, gateSrv.Client())),
	)
	reviewHandler := review.NewHandler(reviewSvc, review.WithRBACChecker(checker))
	reviewSrv = httptest.NewServer(reviewHandler)
	t.Cleanup(reviewSrv.Close)

	// Wire Gate -> Review live eligibility callback just like cmd/stravin-gate/main.go does in production.
	reviewClient = gate.NewHTTPReviewClient(reviewSrv.URL)
	gateSvc = gate.NewService(
		gate.NewMemoryStore(),
		gate.WithReviewClient(reviewClient),
		gate.WithEligibilityProvider(reviewClient),
		gate.WithLiveEligibilityProvider(reviewClient),
	)
	gateSrv.Config.Handler = gate.NewHandler(gateSvc, gate.WithRBACChecker(checker))

	doReview := func(method, rawURL, actor string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, rawURL, &buf)
		req.Header.Set(tenant.HeaderName, "default")
		if actor != "" {
			req.Header.Set(rbac.ActorHeaderName, actor)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		reviewHandler.ServeHTTP(rec, req)
		return rec
	}

	for _, repoID := range []string{"hello/bar", "hello/world/bar"} {
		t.Run(repoID, func(t *testing.T) {
			escaped := url.PathEscape(repoID)
			ctx := tenant.WithTenant(context.Background(), "default")

			// 1. Open PR #1 with no branch policy configured in stravin-gate -> 404 from gate -> merge allowed.
			openRec := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls", "usr_writer", review.OpenPRInput{
				Title:         "PR 1",
				AuthorID:      "usr_writer",
				SourceBranch:  "feat/one",
				TargetBranch:  "main",
				HeadCommitOID: "1111111111111111111111111111111111111111",
				BaseCommitOID: "0000000000000000000000000000000000000000",
				ObjectFormat:  "sha1",
			})
			if openRec.Code != http.StatusCreated {
				t.Fatalf("open PR #1: got %d (%s), want 201", openRec.Code, openRec.Body.String())
			}

			// Security invariant: RoleWrite cannot merge (403).
			if rec := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls/1/merge", "usr_writer", map[string]string{}); rec.Code != http.StatusForbidden {
				t.Fatalf("writer merge PR #1: got %d (%s), want 403", rec.Code, rec.Body.String())
			}

			// Maintainer merges numeric PR #1 cleanly when no policy exists.
			mergeRec := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls/1/merge", "usr_maint", map[string]string{})
			if mergeRec.Code != http.StatusOK {
				t.Fatalf("maintainer merge PR #1 (no policy): got %d (%s), want 200", mergeRec.Code, mergeRec.Body.String())
			}

			// 2. Configure branch policy on stravin-gate requiring 1 approval (direct merge allowed).
			mqDisabled := false
			if _, err := gateSvc.SetBranchPolicy(ctx, gate.SetBranchPolicyInput{
				RepoID:            repoID,
				BranchPattern:     "main",
				RequiredApprovals: 1,
				MergeQueueEnabled: &mqDisabled,
			}); err != nil {
				t.Fatalf("SetBranchPolicy(%s): %v", repoID, err)
			}

			// Open PR #2 and attempt merge without approval -> 422 policy blocked.
			openRec2 := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls", "usr_writer", review.OpenPRInput{
				Title:         "PR 2",
				AuthorID:      "usr_writer",
				SourceBranch:  "feat/two",
				TargetBranch:  "main",
				HeadCommitOID: "2222222222222222222222222222222222222222",
				BaseCommitOID: "1111111111111111111111111111111111111111",
				ObjectFormat:  "sha1",
			})
			if openRec2.Code != http.StatusCreated {
				t.Fatalf("open PR #2: got %d (%s), want 201", openRec2.Code, openRec2.Body.String())
			}
			var pr2 review.PullRequest
			if err := json.NewDecoder(openRec2.Body).Decode(&pr2); err != nil {
				t.Fatalf("decode PR #2: %v", err)
			}

			if rec := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls/2/merge", "usr_maint", map[string]string{}); rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("merge PR #2 without approval: got %d (%s), want 422", rec.Code, rec.Body.String())
			}

			// Approve PR #2 and merge by UUID -> 200 OK.
			revRec := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls/"+pr2.ID+"/reviews", "usr_rev", review.SubmitReviewInput{
				ReviewerID: "usr_rev",
				Decision:   review.ReviewDecisionApproved,
				Summary:    "LGTM",
			})
			if revRec.Code != http.StatusCreated {
				t.Fatalf("submit approval on PR #2: got %d (%s), want 201", revRec.Code, revRec.Body.String())
			}
			if rec := doReview(http.MethodPost, "/v1/repos/"+escaped+"/pulls/"+pr2.ID+"/merge", "usr_maint", map[string]string{}); rec.Code != http.StatusOK {
				t.Fatalf("merge PR #2 after approval: got %d (%s), want 200", rec.Code, rec.Body.String())
			}
		})
	}
}
