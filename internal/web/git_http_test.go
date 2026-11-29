package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/auth"
	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

type gitHTTPTestEnv struct {
	handler     http.Handler
	mu          sync.Mutex
	edgeCalls   []recordedEdgeCall
	stsCalls    []auth.ExchangeTokenRequest
	revokedSess []string
}

type recordedEdgeCall struct {
	Method      string
	Path        string
	RawQuery    string
	AuthHeader  string
	GitProtocol string
	ContentType string
	StravinHdrs map[string]string
	Body        string
}

func newGitHTTPTestEnv(t *testing.T, edgeToken string) *gitHTTPTestEnv {
	t.Helper()

	env := &gitHTTPTestEnv{}

	repos := map[string]review.Repository{
		"hello/bar": {
			ID:           "repo_public_1",
			TenantID:     "default",
			OwnerType:    review.RepoOwnerTypeOrg,
			OwnerSlug:    "hello",
			Name:         "bar",
			FullName:     "hello/bar",
			CoreTenantID: "default",
			CoreRepoID:   "core_repo_public_1",
			Visibility:   review.RepoVisibilityPublic,
		},
		"hello/secret": {
			ID:           "repo_private_1",
			TenantID:     "default",
			OwnerType:    review.RepoOwnerTypeOrg,
			OwnerSlug:    "hello",
			Name:         "secret",
			FullName:     "hello/secret",
			CoreTenantID: "default",
			CoreRepoID:   "core_repo_private_1",
			Visibility:   review.RepoVisibilityPrivate,
		},
		"hello/world/bar": {
			ID:           "repo_nested_1",
			TenantID:     "default",
			OwnerType:    review.RepoOwnerTypeOrg,
			OwnerSlug:    "hello/world",
			Name:         "bar",
			FullName:     "hello/world/bar",
			CoreTenantID: "tnt_root",
			CoreRepoID:   "core_repo_nested_1",
			Visibility:   review.RepoVisibilityPublic,
		},
	}

	// Fake stravin-auth
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/pats/verify":
			var req struct {
				Token         string `json:"token"`
				RequiredScope string `json:"required_scope"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.Token {
			case "strv_pat_alice_rw":
				writeJSON(w, http.StatusOK, map[string]any{
					"token":     map[string]any{"id": "pat_1", "scopes": []string{auth.ScopeGitRead, auth.ScopeGitWrite}},
					"principal": auth.Principal{ID: "usr_alice", TenantID: "default", Username: "alice", Email: "alice@example.com"},
				})
			case "strv_pat_bob_ro":
				if req.RequiredScope == auth.ScopeGitWrite {
					writeJSONError(w, http.StatusForbidden, "insufficient scope")
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"token":     map[string]any{"id": "pat_2", "scopes": []string{auth.ScopeGitRead}},
					"principal": auth.Principal{ID: "usr_bob", TenantID: "default", Username: "bob", Email: "bob@example.com"},
				})
			case "strv_pat_mallory":
				writeJSON(w, http.StatusOK, map[string]any{
					"token":     map[string]any{"id": "pat_3", "scopes": []string{auth.ScopeGitRead, auth.ScopeGitWrite}},
					"principal": auth.Principal{ID: "usr_mallory", TenantID: "default", Username: "mallory", Email: "mallory@example.com"},
				})
			default:
				writeJSONError(w, http.StatusUnauthorized, "invalid pat")
			}

		case "/v1/auth/sessions/verify":
			var req struct {
				SessionSecret string `json:"session_secret"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.SessionSecret == "strv_ses_alice" {
				writeJSON(w, http.StatusOK, map[string]any{
					"session":   auth.Session{ID: "sess_1", TenantID: "default", PrincipalID: "usr_alice", ExpiresAt: time.Now().Add(time.Hour)},
					"principal": auth.Principal{ID: "usr_alice", TenantID: "default", Username: "alice", Email: "alice@example.com"},
				})
				return
			}
			writeJSONError(w, http.StatusUnauthorized, "invalid session")

		case "/v1/auth/login/password":
			var req struct {
				Username string `json:"username"`
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Username == "alice" && req.Password == "s3cr3t-pass" {
				writeJSON(w, http.StatusOK, LoginResponse{
					Principal:     auth.Principal{ID: "usr_alice", TenantID: "default", Username: "alice", Email: "alice@example.com"},
					Session:       auth.Session{ID: "sess_pw", TenantID: "default", PrincipalID: "usr_alice", ExpiresAt: time.Now().Add(time.Minute)},
					SessionSecret: "strv_ses_ephemeral",
				})
				return
			}
			writeJSONError(w, http.StatusUnauthorized, "invalid credentials")

		case "/v1/auth/sessions/revoke":
			var req struct {
				SessionSecret string `json:"session_secret"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			env.mu.Lock()
			env.revokedSess = append(env.revokedSess, req.SessionSecret)
			env.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})

		case "/v1/auth/rbac/check":
			var req struct {
				PrincipalID string    `json:"principal_id"`
				RepoID      string    `json:"repo_id"`
				MinimumRole auth.Role `json:"minimum_role"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			allowed := false
			switch req.PrincipalID {
			case "usr_alice":
				allowed = true // read & write on all repos
			case "usr_bob":
				allowed = req.MinimumRole == auth.RoleRead
			case "usr_mallory":
				allowed = false
			}
			writeJSON(w, http.StatusOK, map[string]bool{"allowed": allowed})

		case "/v1/auth/sts/exchange":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				writeJSONError(w, http.StatusUnauthorized, "missing bearer")
				return
			}
			var req auth.ExchangeTokenRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			env.mu.Lock()
			env.stsCalls = append(env.stsCalls, req)
			env.mu.Unlock()
			writeJSON(w, http.StatusOK, auth.MintedToken{
				AccessToken: "jwt-for-" + req.PrincipalID + "-" + req.RepoID + "-" + strings.Join(req.Scopes, ","),
				TokenType:   "Bearer",
				JTI:         "jti_1",
				ExpiresIn:   300,
			})

		default:
			writeJSONError(w, http.StatusNotFound, "not found")
		}
	}))
	t.Cleanup(authSrv.Close)

	// Fake stravin-review
	reviewSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawPath := r.URL.RawPath
		if rawPath == "" {
			rawPath = r.URL.Path
		}
		const prefix = "/v1/catalog/repos/"
		if strings.HasPrefix(rawPath, prefix) {
			rest := strings.TrimPrefix(rawPath, prefix)
			parts := strings.SplitN(rest, "/", 2)
			if len(parts) == 2 {
				owner := strings.ReplaceAll(parts[0], "%2F", "/")
				owner = strings.ReplaceAll(owner, "%2f", "/")
				key := owner + "/" + parts[1]
				if repo, ok := repos[key]; ok {
					writeJSON(w, http.StatusOK, repo)
					return
				}
			}
		}
		writeJSONError(w, http.StatusNotFound, "not found")
	}))
	t.Cleanup(reviewSrv.Close)

	// Fake stravin-edge
	edgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		stravinHdrs := make(map[string]string)
		for k, vals := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-stravin-") {
				stravinHdrs[k] = strings.Join(vals, ",")
			}
		}
		env.mu.Lock()
		env.edgeCalls = append(env.edgeCalls, recordedEdgeCall{
			Method:      r.Method,
			Path:        r.URL.Path,
			RawQuery:    r.URL.RawQuery,
			AuthHeader:  r.Header.Get("Authorization"),
			GitProtocol: r.Header.Get("Git-Protocol"),
			ContentType: r.Header.Get("Content-Type"),
			StravinHdrs: stravinHdrs,
			Body:        string(bodyBytes),
		})
		env.mu.Unlock()

		switch {
		case strings.HasSuffix(r.URL.Path, "/info/refs"):
			svc := r.URL.Query().Get("service")
			w.Header().Set("Content-Type", "application/x-"+svc+"-advertisement")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("001e# service=" + svc + "\n0000"))
		case strings.HasSuffix(r.URL.Path, "/git-upload-pack"):
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("PACK-UPLOAD-RESPONSE:" + string(bodyBytes)))
		case strings.HasSuffix(r.URL.Path, "/git-receive-pack"):
			w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("PACK-RECEIVE-RESPONSE:" + string(bodyBytes)))
		default:
			http.Error(w, "unexpected edge path", http.StatusNotFound)
		}
	}))
	t.Cleanup(edgeSrv.Close)

	h, err := NewHandler(Config{
		AuthUpstreamURL:     authSrv.URL,
		ReviewUpstreamURL:   reviewSrv.URL,
		CoreEdgeUpstreamURL: edgeSrv.URL,
		CoreEdgeToken:       edgeToken,
		DefaultTenantID:     "default",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	env.handler = h
	return env
}

func basicAuthHeader(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

func TestGitSmartHTTP_PublicCloneAnonymous(t *testing.T) {
	env := newGitHTTPTestEnv(t, "static-edge-tok")

	// 1. info/refs discovery
	req := httptest.NewRequest(http.MethodGet, "/hello/bar.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set(ActorHeaderName, "spoofed-actor")
	req.Header.Set(tenant.HeaderName, "spoofed-tenant")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("info/refs status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/x-git-upload-pack-advertisement" {
		t.Fatalf("Content-Type = %q, want git-upload-pack advertisement", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if !strings.Contains(rec.Body.String(), "# service=git-upload-pack") {
		t.Fatalf("unexpected body: %q", rec.Body.String())
	}

	// 2. POST git-upload-pack (must bypass CSRF middleware and stream body)
	postReq := httptest.NewRequest(http.MethodPost, "/hello/bar.git/git-upload-pack", bytes.NewBufferString("0032want deadbeef\n0000"))
	postReq.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	postReq.Header.Set("Git-Protocol", "version=2")
	postRec := httptest.NewRecorder()
	env.handler.ServeHTTP(postRec, postReq)

	if postRec.Code != http.StatusOK {
		t.Fatalf("git-upload-pack status = %d, want 200; body=%s", postRec.Code, postRec.Body.String())
	}
	if got := postRec.Header().Get("Content-Type"); got != "application/x-git-upload-pack-result" {
		t.Fatalf("Content-Type = %q, want upload-pack result", got)
	}
	if got := postRec.Body.String(); got != "PACK-UPLOAD-RESPONSE:0032want deadbeef\n0000" {
		t.Fatalf("body = %q", got)
	}

	env.mu.Lock()
	defer env.mu.Unlock()
	if len(env.edgeCalls) != 2 {
		t.Fatalf("expected 2 edge calls, got %d", len(env.edgeCalls))
	}
	call0 := env.edgeCalls[0]
	if call0.Path != "/default/core_repo_public_1.git/info/refs" || call0.RawQuery != "service=git-upload-pack" {
		t.Fatalf("unexpected edge path/query: %s?%s", call0.Path, call0.RawQuery)
	}
	if call0.GitProtocol != "version=2" {
		t.Fatalf("Git-Protocol not preserved: %q", call0.GitProtocol)
	}
	if call0.AuthHeader != "Bearer static-edge-tok" {
		t.Fatalf("edge Authorization = %q, want Bearer static-edge-tok", call0.AuthHeader)
	}
	if len(call0.StravinHdrs) != 0 {
		t.Fatalf("spoofable X-Stravin-* headers leaked to edge: %v", call0.StravinHdrs)
	}
}

func TestGitSmartHTTP_PrivateCloneUnauthenticatedReturns401WithChallenge(t *testing.T) {
	env := newGitHTTPTestEnv(t, "")

	req := httptest.NewRequest(http.MethodGet, "/hello/secret.git/info/refs?service=git-upload-pack", nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); got != `Basic realm="Stravin"` {
		t.Fatalf("WWW-Authenticate = %q, want Basic realm=\"Stravin\"", got)
	}
}

func TestGitSmartHTTP_PrivateCloneAuthenticatedAuthorizedMintsSTSJWT(t *testing.T) {
	env := newGitHTTPTestEnv(t, "")

	cases := []struct {
		name       string
		authHeader string
	}{
		{"basic PAT", basicAuthHeader("alice", "strv_pat_alice_rw")},
		{"basic password", basicAuthHeader("alice", "s3cr3t-pass")},
		{"bearer session", "Bearer strv_ses_alice"},
		{"bearer PAT", "Bearer strv_pat_alice_rw"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/hello/secret.git/info/refs?service=git-upload-pack", nil)
			req.Header.Set("Authorization", tc.authHeader)
			rec := httptest.NewRecorder()
			env.handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			env.mu.Lock()
			last := env.edgeCalls[len(env.edgeCalls)-1]
			env.mu.Unlock()
			if last.Path != "/default/core_repo_private_1.git/info/refs" {
				t.Fatalf("edge path = %q", last.Path)
			}
			wantAuth := "Bearer jwt-for-usr_alice-core_repo_private_1-git:read"
			if last.AuthHeader != wantAuth {
				t.Fatalf("edge auth = %q, want %q", last.AuthHeader, wantAuth)
			}
		})
	}

	// Verify password login revoked its ephemeral session.
	env.mu.Lock()
	revoked := len(env.revokedSess)
	env.mu.Unlock()
	if revoked == 0 {
		t.Fatalf("expected ephemeral password-login session to be revoked")
	}
}

func TestGitSmartHTTP_PrivateCloneAuthenticatedUnauthorizedReturns404(t *testing.T) {
	env := newGitHTTPTestEnv(t, "")

	req := httptest.NewRequest(http.MethodGet, "/hello/secret.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", basicAuthHeader("mallory", "strv_pat_mallory"))
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (hide private repo existence)", rec.Code)
	}
}

func TestGitSmartHTTP_PushRequiresAuthAndWriteRBAC(t *testing.T) {
	env := newGitHTTPTestEnv(t, "")

	// Unauthenticated push to PUBLIC repo -> 401 + WWW-Authenticate
	req := httptest.NewRequest(http.MethodGet, "/hello/bar.git/info/refs?service=git-receive-pack", nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth push info/refs status = %d, want 401", rec.Code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); got != `Basic realm="Stravin"` {
		t.Fatalf("WWW-Authenticate = %q", got)
	}

	// Unauthenticated POST git-receive-pack -> 401 + WWW-Authenticate (not 403 CSRF!)
	postUnauth := httptest.NewRequest(http.MethodPost, "/hello/bar.git/git-receive-pack", bytes.NewBufferString("pack"))
	postUnauthRec := httptest.NewRecorder()
	env.handler.ServeHTTP(postUnauthRec, postUnauth)
	if postUnauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth push POST status = %d, want 401", postUnauthRec.Code)
	}

	// Authenticated unauthorized user push -> 404
	reqRO := httptest.NewRequest(http.MethodPost, "/hello/bar.git/git-receive-pack", bytes.NewBufferString("pack"))
	reqRO.Header.Set("Authorization", basicAuthHeader("mallory", "strv_pat_mallory"))
	recRO := httptest.NewRecorder()
	env.handler.ServeHTTP(recRO, reqRO)
	if recRO.Code != http.StatusNotFound {
		t.Fatalf("unauthorized push status = %d, want 404", recRO.Code)
	}

	// Authorized write user push -> 200 with git:write JWT
	reqOK := httptest.NewRequest(http.MethodPost, "/hello/bar.git/git-receive-pack", bytes.NewBufferString("0000PACKDATA"))
	reqOK.Header.Set("Authorization", basicAuthHeader("alice", "strv_pat_alice_rw"))
	reqOK.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	recOK := httptest.NewRecorder()
	env.handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("authorized push status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}
	if recOK.Body.String() != "PACK-RECEIVE-RESPONSE:0000PACKDATA" {
		t.Fatalf("push response body = %q", recOK.Body.String())
	}
	env.mu.Lock()
	last := env.edgeCalls[len(env.edgeCalls)-1]
	env.mu.Unlock()
	if last.AuthHeader != "Bearer jwt-for-usr_alice-core_repo_public_1-git:write" {
		t.Fatalf("push edge auth = %q", last.AuthHeader)
	}
}

func TestGitSmartHTTP_NestedSubOrgClone(t *testing.T) {
	env := newGitHTTPTestEnv(t, "static-edge-tok")

	req := httptest.NewRequest(http.MethodGet, "/hello/world/bar.git/info/refs?service=git-upload-pack", nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("nested org clone status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.mu.Lock()
	last := env.edgeCalls[len(env.edgeCalls)-1]
	env.mu.Unlock()
	if last.Path != "/tnt_root/core_repo_nested_1.git/info/refs" {
		t.Fatalf("nested org edge path = %q, want /tnt_root/core_repo_nested_1.git/info/refs", last.Path)
	}
}

func TestGitSmartHTTP_RejectsInvalidServiceAndPathTraversal(t *testing.T) {
	env := newGitHTTPTestEnv(t, "static-edge-tok")

	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus []int
	}{
		{
			name:       "dumb HTTP missing service",
			method:     http.MethodGet,
			target:     "/hello/bar.git/info/refs",
			wantStatus: []int{http.StatusForbidden, http.StatusBadRequest},
		},
		{
			name:       "unknown service",
			method:     http.MethodGet,
			target:     "/hello/bar.git/info/refs?service=git-evil-pack",
			wantStatus: []int{http.StatusForbidden, http.StatusBadRequest},
		},
		{
			name:       "path traversal dotdot",
			method:     http.MethodGet,
			target:     "/hello/../evil.git/info/refs?service=git-upload-pack",
			wantStatus: []int{http.StatusBadRequest, http.StatusNotFound},
		},
		{
			name:       "encoded dotdot traversal",
			method:     http.MethodGet,
			target:     "/hello/%2e%2e/bar.git/info/refs?service=git-upload-pack",
			wantStatus: []int{http.StatusBadRequest, http.StatusNotFound},
		},
		{
			name:       "cookie-only auth rejected on private repo",
			method:     http.MethodGet,
			target:     "/hello/secret.git/info/refs?service=git-upload-pack",
			wantStatus: []int{http.StatusUnauthorized},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			if tc.name == "cookie-only auth rejected on private repo" {
				req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "strv_ses_alice"})
			}
			rec := httptest.NewRecorder()
			env.handler.ServeHTTP(rec, req)

			matched := false
			for _, want := range tc.wantStatus {
				if rec.Code == want {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("status = %d, want one of %v; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}
