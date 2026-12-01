package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/web"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

func TestSecurity_RunRerunProxyRBAC(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")

	authSvc, err := auth.NewService(auth.ServiceConfig{Store: auth.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	authSrv := httptest.NewServer(auth.NewHTTPHandler(authSvc, false))
	t.Cleanup(authSrv.Close)

	checker := rbac.NewHTTPChecker(authSrv.URL, authSrv.Client())
	runSvc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(runSvc, run.WithRBACChecker(checker)))
	t.Cleanup(runSrv.Close)

	bff, err := web.NewHandler(web.Config{
		AuthUpstreamURL: authSrv.URL,
		RunUpstreamURL:  runSrv.URL,
		AllowedOrigins:  []string{"http://localhost:8080"},
		DefaultTenantID: "acme",
	})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{bff: bff, authSvc: authSvc}
	readerCookies, readerCSRF, readerID := env.createUserAndLogin(t, "acme", "reader", "reader-strong-pass")
	writerCookies, writerCSRF, writerID := env.createUserAndLogin(t, "acme", "writer", "writer-strong-pass")

	if _, err := authSvc.SetRoleBinding(ctx, readerID, "acme/widgets", auth.RoleRead); err != nil {
		t.Fatal(err)
	}
	if _, err := authSvc.SetRoleBinding(ctx, writerID, "acme/widgets", auth.RoleWrite); err != nil {
		t.Fatal(err)
	}

	srcRun, _, err := runSvc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/widgets",
		WorkflowPath: ".stravin/workflows/ci.cue",
		TriggerEvent: "push",
		RefName:      "refs/heads/feat/checks",
		CommitOID:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CommitTitle:  "feat: checks",
		ActorName:    "writer",
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{
				{ID: "test", Name: "Test", RunnerPool: "hosted-default", Steps: []workflow.StepIR{{Name: "run", Run: "echo ok"}}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	send := func(cookies []*http.Cookie, csrf, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/run/runs/"+srcRun.ID+"/rerun", strings.NewReader(body))
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			req.Header.Set(web.CSRFHeaderName, csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		bff.ServeHTTP(rec, req)
		return rec
	}

	// 1. Anonymous caller (with valid CSRF double-submit token, no session) receives 401.
	anonCSRF := []*http.Cookie{{Name: web.CSRFCookieName, Value: "anon-csrf-token"}}
	if rec := send(anonCSRF, "anon-csrf-token", `{"failed_only":true}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous rerun, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 2. Read-only caller receives 403.
	if rec := send(readerCookies, readerCSRF, `{"failed_only":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only rerun, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. Write caller succeeds with 201 and creates run_number=2 attributed to writer.
	rec := send(writerCookies, writerCSRF, `{"failed_only":false}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for write rerun, got %d (%s)", rec.Code, rec.Body.String())
	}
	var payload struct {
		Run  run.WorkflowRun   `json:"run"`
		Jobs []run.WorkflowJob `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode rerun payload: %v", err)
	}
	if payload.Run.ID == srcRun.ID {
		t.Fatalf("expected distinct rerun ID, got %s", payload.Run.ID)
	}
	if payload.Run.RunNumber != 2 {
		t.Fatalf("expected run_number=2, got %d", payload.Run.RunNumber)
	}
	if payload.Run.ActorName != "writer" {
		t.Fatalf("expected actor_name=writer, got %q", payload.Run.ActorName)
	}
	if len(payload.Jobs) != 1 || payload.Jobs[0].Status != run.JobStatusQueued {
		t.Fatalf("expected 1 queued job, got %+v", payload.Jobs)
	}
}
