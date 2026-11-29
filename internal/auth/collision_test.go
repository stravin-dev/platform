package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"stravin.dev/platform/pkg/tenant"
)

func TestOrgRepoCollision_CreateAndMoveFailClosed(t *testing.T) {
	var (
		mu         sync.RWMutex
		repos      = map[string]bool{"acme/api": true, "acme/platform/core": true}
		forceError int
	)

	reviewServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		errCode := forceError
		mu.RUnlock()
		if errCode != 0 {
			w.WriteHeader(errCode)
			return
		}
		const prefix = "/v1/catalog/repos/"
		if !strings.HasPrefix(r.URL.EscapedPath(), prefix) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rest := strings.TrimPrefix(r.URL.EscapedPath(), prefix)
		parts := strings.Split(rest, "/")
		if len(parts) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		owner, err1 := url.PathUnescape(parts[0])
		repo, err2 := url.PathUnescape(parts[1])
		if err1 != nil || err2 != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.RLock()
		exists := repos[owner+"/"+repo]
		mu.RUnlock()
		if exists {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"full_name":"` + owner + `/` + repo + `"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer reviewServer.Close()

	svc, err := NewService(ServiceConfig{
		Store: NewMemoryStore(),
		RepoCollisionChecker: &HTTPRepoCollisionChecker{
			BaseURL: reviewServer.URL,
			Client:  reviewServer.Client(),
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHTTPHandler(svc, false)

	ctx := tenant.WithTenant(context.Background(), "t1")
	owner, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@acme.test",
		Password: "password1234",
	})
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	if _, err := svc.CreateOrganization(ctx, owner.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme",
	}); err != nil {
		t.Fatalf("CreateOrganization acme: %v", err)
	}
	loginRes, err := svc.LoginWithPassword(ctx, "alice", "password1234", 0)
	if err != nil {
		t.Fatalf("LoginWithPassword: %v", err)
	}

	doAuthReq := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(tenant.HeaderName, "t1")
		req.Header.Set("Authorization", "Bearer "+loginRes.SessionSecret)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. CreateOrganization colliding with repo acme/api -> 409 Conflict.
	rec := doAuthReq(http.MethodPost, "/v1/orgs", `{"slug":"api","parent_path":"acme","display_name":"API"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on colliding sub-org create, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Fail-closed when stravin-review returns 503 during CreateOrganization.
	mu.Lock()
	forceError = http.StatusServiceUnavailable
	mu.Unlock()
	rec = doAuthReq(http.MethodPost, "/v1/orgs", `{"slug":"eng","parent_path":"acme","display_name":"Eng"}`)
	if rec.Code == http.StatusCreated || rec.Code == http.StatusOK {
		t.Fatalf("expected fail-closed error on review 503, got %d: %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	forceError = 0
	mu.Unlock()

	// 3. Create non-colliding sub-org acme/eng and child acme/eng/core -> 201 Created.
	rec = doAuthReq(http.MethodPost, "/v1/orgs", `{"slug":"eng","parent_path":"acme","display_name":"Eng"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for acme/eng, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthReq(http.MethodPost, "/v1/orgs", `{"slug":"core","parent_path":"acme/eng","display_name":"Core"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for acme/eng/core, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. MoveOrganization direct target collision: rename acme/eng -> acme/api -> 409 Conflict.
	rec = doAuthReq(http.MethodPatch, "/v1/orgs/"+url.PathEscape("acme/eng")+"/move", `{"slug":"api"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on direct target move collision, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. MoveOrganization descendant target collision: rename acme/eng -> acme/platform
	//    would move child acme/eng/core -> acme/platform/core which collides with repo acme/platform/core -> 409 Conflict.
	rec = doAuthReq(http.MethodPatch, "/v1/orgs/"+url.PathEscape("acme/eng")+"/move", `{"slug":"platform"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on descendant target move collision, got %d: %s", rec.Code, rec.Body.String())
	}
	// Verify acme/eng was NOT moved.
	if _, err := svc.GetOrganization(ctx, "acme/eng", owner.ID); err != nil {
		t.Fatalf("expected acme/eng to remain intact after rejected move: %v", err)
	}

	// 6. Fail-closed when stravin-review returns 500 during MoveOrganization.
	mu.Lock()
	forceError = http.StatusInternalServerError
	mu.Unlock()
	rec = doAuthReq(http.MethodPatch, "/v1/orgs/"+url.PathEscape("acme/eng")+"/move", `{"slug":"infra"}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected fail-closed error on review 500 during move, got %d: %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	forceError = 0
	mu.Unlock()

	// 7. Non-colliding move acme/eng -> acme/infra succeeds -> 200 OK.
	rec = doAuthReq(http.MethodPatch, "/v1/orgs/"+url.PathEscape("acme/eng")+"/move", `{"slug":"infra"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on non-colliding move, got %d: %s", rec.Code, rec.Body.String())
	}
}
