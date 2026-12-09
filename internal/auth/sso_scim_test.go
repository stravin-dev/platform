package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// --- SSRF-Safe Egress Transport Tests ---

func TestSSRF_ValidateEgressIPAndURL(t *testing.T) {
	blockedIPs := []string{
		"127.0.0.1",
		"127.255.255.254",
		"10.0.0.1",
		"172.16.0.1",
		"172.31.255.254",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"::1",
		"::",
		"fc00::1",
		"fd00:ec2::254",
		"fe80::1",
		"ff02::1",
		"::ffff:169.254.169.254",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.5",
	}
	for _, raw := range blockedIPs {
		addr := netip.MustParseAddr(raw)
		if err := ValidateEgressIP(addr); !errors.Is(err, ErrBlockedSSRF) {
			t.Errorf("ValidateEgressIP(%s) = %v, want ErrBlockedSSRF", raw, err)
		}
	}

	allowedIPs := []string{
		"93.184.216.34",
		"8.8.8.8",
		"2606:2800:220:1:248:1893:25c8:1946",
	}
	for _, raw := range allowedIPs {
		addr := netip.MustParseAddr(raw)
		if err := ValidateEgressIP(addr); err != nil {
			t.Errorf("ValidateEgressIP(%s) unexpected error: %v", raw, err)
		}
	}

	blockedURLs := []string{
		"http://accounts.google.com/.well-known/openid-configuration",
		"https://localhost/.well-known/jwks.json",
		"https://127.0.0.1/.well-known/jwks.json",
		"https://169.254.169.254/latest/meta-data/",
		"https://[::1]/.well-known/jwks.json",
		"https://metadata.internal/computeMetadata/v1/",
	}
	for _, rawURL := range blockedURLs {
		if err := ValidateEgressURL(rawURL); !errors.Is(err, ErrBlockedSSRF) {
			t.Errorf("ValidateEgressURL(%s) = %v, want ErrBlockedSSRF", rawURL, err)
		}
	}
	if err := ValidateEgressURL("https://accounts.google.com/.well-known/openid-configuration"); err != nil {
		t.Errorf("ValidateEgressURL(google) unexpected error: %v", err)
	}
}

func TestSSRF_SafeHTTPClientBlocksLoopbackAndAllowsTestHook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"keys":[]}`))
	}))
	defer srv.Close()

	// Production safe client must block httptest loopback server.
	safeClient := NewSafeHTTPClient(2 * time.Second)
	resp, err := safeClient.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrBlockedSSRF) {
		t.Fatalf("NewSafeHTTPClient.Get(loopback) = %v, want ErrBlockedSSRF", err)
	}

	// Test-only hook permits httptest loopback server.
	testClient := newSafeHTTPClientForTest(2 * time.Second)
	resp2, err := testClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("newSafeHTTPClientForTest.Get() error: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp2.StatusCode)
	}
}

// --- Mock OIDC IdP Helpers (EdDSA / RS256 / ES256) ---

type mockOIDCServer struct {
	srv     *httptest.Server
	alg     string
	kid     string
	edPriv  ed25519.PrivateKey
	edPub   ed25519.PublicKey
	rsaPriv *rsa.PrivateKey
	ecPriv  *ecdsa.PrivateKey

	mu             sync.Mutex
	expectedCode   string
	expectedChal   string
	nextClaims     map[string]any
	overrideIssuer string
}

func newMockOIDCServer(t *testing.T, alg string) *mockOIDCServer {
	t.Helper()
	m := &mockOIDCServer{
		alg:          alg,
		kid:          "kid-" + strings.ToLower(alg) + "-1",
		expectedCode: "auth-code-123",
	}
	switch alg {
	case "EdDSA":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		m.edPub, m.edPriv = pub, priv
	case "RS256":
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		m.rsaPriv = priv
	case "ES256":
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		m.ecPriv = priv
	default:
		t.Fatalf("unsupported test alg %s", alg)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		m.mu.Lock()
		iss := m.overrideIssuer
		m.mu.Unlock()
		if iss == "" {
			iss = m.srv.URL
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 iss,
			"authorization_endpoint": m.srv.URL + "/authorize",
			"token_endpoint":         m.srv.URL + "/token",
			"jwks_uri":               m.srv.URL + "/jwks.json",
		})
	})
	mux.HandleFunc("/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(oidcJWKS{Keys: []oidcJWK{m.publicJWK()}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		wantCode := m.expectedCode
		wantChal := m.expectedChal
		claims := make(map[string]any, len(m.nextClaims))
		for k, v := range m.nextClaims {
			claims[k] = v
		}
		m.mu.Unlock()

		if r.FormValue("code") != wantCode {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		if wantChal != "" && PKCEChallengeS256(r.FormValue("code_verifier")) != wantChal {
			http.Error(w, "invalid_pkce", http.StatusBadRequest)
			return
		}
		if _, ok := claims["iss"]; !ok {
			claims["iss"] = m.srv.URL
		}
		idToken := m.signJWT(t, claims)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "upstream-provider-token-must-never-leak",
			"token_type":   "Bearer",
			"id_token":     idToken,
		})
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockOIDCServer) publicJWK() oidcJWK {
	switch m.alg {
	case "EdDSA":
		return oidcJWK{
			Kty: "OKP",
			Crv: "Ed25519",
			Use: "sig",
			Alg: "EdDSA",
			Kid: m.kid,
			X:   base64.RawURLEncoding.EncodeToString(m.edPub),
		}
	case "RS256":
		eBytes := big.NewInt(int64(m.rsaPriv.E)).Bytes()
		return oidcJWK{
			Kty: "RSA",
			Use: "sig",
			Alg: "RS256",
			Kid: m.kid,
			N:   base64.RawURLEncoding.EncodeToString(m.rsaPriv.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(eBytes),
		}
	case "ES256":
		rawPub, err := m.ecPriv.PublicKey.Bytes()
		if err != nil || len(rawPub) != 65 {
			panic("invalid test P-256 public key bytes")
		}
		return oidcJWK{
			Kty: "EC",
			Crv: "P-256",
			Use: "sig",
			Alg: "ES256",
			Kid: m.kid,
			X:   base64.RawURLEncoding.EncodeToString(rawPub[1:33]),
			Y:   base64.RawURLEncoding.EncodeToString(rawPub[33:65]),
		}
	default:
		return oidcJWK{}
	}
}

func (m *mockOIDCServer) signJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdrBytes, _ := json.Marshal(map[string]string{
		"alg": m.alg,
		"typ": "JWT",
		"kid": m.kid,
	})
	payloadBytes, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." +
		base64.RawURLEncoding.EncodeToString(payloadBytes)

	var sig []byte
	switch m.alg {
	case "EdDSA":
		sig = ed25519.Sign(m.edPriv, []byte(signingInput))
	case "RS256":
		digest := sha256.Sum256([]byte(signingInput))
		var err error
		sig, err = rsa.SignPKCS1v15(rand.Reader, m.rsaPriv, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
	case "ES256":
		digest := sha256.Sum256([]byte(signingInput))
		r, s, err := ecdsa.Sign(rand.Reader, m.ecPriv, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (m *mockOIDCServer) setExpectation(code, challenge string, claims map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expectedCode = code
	m.expectedChal = challenge
	m.nextClaims = claims
}

// --- Native OIDC + Google Preset + PKCE/State/Nonce/Replay Tests ---

func TestNativeOIDC_AlgorithmsPKCEStateReplayAndSoleIssuer(t *testing.T) {
	for _, alg := range []string{"EdDSA", "RS256", "ES256"} {
		t.Run(alg, func(t *testing.T) {
			now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
			idpSrv := newMockOIDCServer(t, alg)

			svc, err := NewService(ServiceConfig{
				Store:        NewMemoryStore(),
				Hasher:       fastHasher(),
				EgressClient: newSafeHTTPClientForTest(5 * time.Second),
				Now:          func() time.Time { return now },
			})
			if err != nil {
				t.Fatal(err)
			}
			handler := NewHTTPHandler(svc, true)
			adminBearer := createTestTenantAdminToken(t, svc, "acme")

			// 1. Configure OIDC provider via PUT /v1/auth/sso/providers
			putRec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/sso/providers", "acme", adminBearer, map[string]any{
				"id":            "idp_corp",
				"protocol":      "oidc",
				"display_name":  "Corp OIDC",
				"issuer_url":    idpSrv.srv.URL,
				"client_id":     "stravin-web",
				"client_secret": "top-secret",
				"redirect_uri":  "https://stravin.local/callback",
			})
			if putRec.Code != http.StatusOK {
				t.Fatalf("PUT provider status = %d: %s", putRec.Code, putRec.Body.String())
			}

			// List providers & verify tenant isolation
			listRec := doJSONReq(t, handler, http.MethodGet, "/v1/auth/sso/providers", "acme", nil)
			if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), "idp_corp") {
				t.Fatalf("GET providers failed: %d %s", listRec.Code, listRec.Body.String())
			}
			otherTenantList := doJSONReq(t, handler, http.MethodGet, "/v1/auth/sso/providers", "beta", nil)
			if strings.Contains(otherTenantList.Body.String(), "idp_corp") {
				t.Fatalf("cross-tenant provider leak: %s", otherTenantList.Body.String())
			}

			// 2. Begin SSO login -> extracts PKCE challenge & nonce from redirect URL
			beginRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_corp/begin", "acme", map[string]any{})
			if beginRec.Code != http.StatusOK {
				t.Fatalf("begin status = %d: %s", beginRec.Code, beginRec.Body.String())
			}
			var beginRes SSOBeginResult
			if err := json.Unmarshal(beginRec.Body.Bytes(), &beginRes); err != nil {
				t.Fatal(err)
			}
			parsedRedirect, err := url.Parse(beginRes.RedirectURL)
			if err != nil {
				t.Fatal(err)
			}
			q := parsedRedirect.Query()
			if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" {
				t.Fatalf("missing PKCE/nonce params in redirect URL: %s", beginRes.RedirectURL)
			}

			// Configure mock IdP to verify PKCE challenge and issue valid ID token with matching nonce
			idpSrv.setExpectation("code-ok", q.Get("code_challenge"), map[string]any{
				"sub":            "ext-user-001",
				"aud":            "stravin-web",
				"exp":            now.Add(5 * time.Minute).Unix(),
				"iat":            now.Unix(),
				"nonce":          q.Get("nonce"),
				"email":          "ada@acme.dev",
				"email_verified": true,
			})

			// 3. Complete SSO callback -> Stravin mints its OWN session cookie & Ed25519 JWT
			cbRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_corp/callback", "acme", map[string]any{
				"code":  "code-ok",
				"state": beginRes.State,
			})
			if cbRec.Code != http.StatusOK {
				t.Fatalf("callback status = %d: %s", cbRec.Code, cbRec.Body.String())
			}
			var loginRes SSOLoginResult
			if err := json.Unmarshal(cbRec.Body.Bytes(), &loginRes); err != nil {
				t.Fatal(err)
			}
			if loginRes.Principal.Email != "ada@acme.dev" {
				t.Fatalf("unexpected principal email: %s", loginRes.Principal.Email)
			}
			if strings.Contains(cbRec.Body.String(), "upstream-provider-token-must-never-leak") {
				t.Fatalf("upstream IdP token leaked in SSO callback response")
			}
			// Verify Stravin-minted JWT with Stravin's own JWKSManager (Sole Token Issuer Invariant)
			claims, err := svc.JWKS().VerifyToken(loginRes.Token.AccessToken, DefaultAudience)
			if err != nil {
				t.Fatalf("VerifyToken(stravin jwt) failed: %v", err)
			}
			if claims.Sub != loginRes.Principal.ID || claims.TenantID != "acme" {
				t.Fatalf("unexpected Stravin JWT claims: %+v", claims)
			}
			cookies := cbRec.Result().Cookies()
			if len(cookies) == 0 || cookies[0].Name != SessionCookie || !cookies[0].HttpOnly {
				t.Fatalf("expected HttpOnly %s cookie, got %+v", SessionCookie, cookies)
			}

			// 4. State replay protection: re-using same state must fail with 401
			replayRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_corp/callback", "acme", map[string]any{
				"code":  "code-ok",
				"state": beginRes.State,
			})
			if replayRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 on state replay, got %d", replayRec.Code)
			}
		})
	}
}

func TestGoogleOIDCPreset_HostedDomainAndUnverifiedEmailAndNoAutoLink(t *testing.T) {
	// Verify GoogleOIDCConfig preset defaults
	gcfg := GoogleOIDCConfig("acme", "idp_google", "goog-client", "goog-secret", "https://stravin.local/cb", "Acme.Com")
	if gcfg.IssuerURL != GoogleOIDCIssuer || !gcfg.RequireVerifiedEmail || gcfg.HostedDomain != "acme.com" {
		t.Fatalf("unexpected GoogleOIDCConfig: %+v", gcfg)
	}
	if len(gcfg.Scopes) != 3 || gcfg.Scopes[0] != "openid" {
		t.Fatalf("unexpected GoogleOIDCConfig scopes: %+v", gcfg.Scopes)
	}

	now := time.Date(2026, 11, 27, 15, 30, 0, 0, time.UTC)
	idpSrv := newMockOIDCServer(t, "RS256")
	svc, err := NewService(ServiceConfig{
		Store:        NewMemoryStore(),
		Hasher:       fastHasher(),
		EgressClient: newSafeHTTPClientForTest(5 * time.Second),
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	adminBearer := createTestTenantAdminToken(t, svc, "acme")

	// Configure provider with Google preset + hd lock ("acme.com") using mock issuer URL
	putRec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/sso/providers", "acme", adminBearer, map[string]any{
		"id":            "idp_google",
		"preset":        "google",
		"issuer_url":    idpSrv.srv.URL,
		"client_id":     "goog-client",
		"client_secret": "goog-secret",
		"redirect_uri":  "https://stravin.local/cb",
		"hosted_domain": "acme.com",
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT google provider status = %d: %s", putRec.Code, putRec.Body.String())
	}

	// Helper to begin + extract nonce/challenge
	startFlow := func() (state, nonce, challenge string) {
		rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_google/begin", "acme", map[string]any{})
		if rec.Code != http.StatusOK {
			t.Fatalf("begin status = %d: %s", rec.Code, rec.Body.String())
		}
		var res SSOBeginResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		u, _ := url.Parse(res.RedirectURL)
		if u.Query().Get("hd") != "acme.com" {
			t.Fatalf("expected hd=acme.com in redirect url, got %s", res.RedirectURL)
		}
		return res.State, u.Query().Get("nonce"), u.Query().Get("code_challenge")
	}

	// 1. Wrong hosted domain ("gmail.com") -> 403 Forbidden
	st, nonce, chal := startFlow()
	idpSrv.setExpectation("c1", chal, map[string]any{
		"sub": "g-1", "aud": "goog-client", "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": nonce, "email": "outsider@gmail.com", "email_verified": true, "hd": "gmail.com",
	})
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_google/callback", "acme", map[string]any{"code": "c1", "state": st}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong hd, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Wrong nonce -> 401 Unauthorized
	st, _, chal = startFlow()
	idpSrv.setExpectation("c2", chal, map[string]any{
		"sub": "g-2", "aud": "goog-client", "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": "wrong-nonce", "email": "bob@acme.com", "email_verified": true, "hd": "acme.com",
	})
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_google/callback", "acme", map[string]any{"code": "c2", "state": st}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for nonce mismatch, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. email_verified=false -> 409 Conflict (ACCOUNT_LINK_REQUIRED)
	st, nonce, chal = startFlow()
	idpSrv.setExpectation("c3", chal, map[string]any{
		"sub": "g-3", "aud": "goog-client", "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": nonce, "email": "unverified@acme.com", "email_verified": false, "hd": "acme.com",
	})
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_google/callback", "acme", map[string]any{"code": "c3", "state": st}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for email_verified=false, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Existing unlinked local account with same email -> 409 Conflict (no silent takeover!)
	ctxAcme := tenant.WithTenant(context.Background(), "acme")
	localUser, err := svc.CreatePrincipal(ctxAcme, CreatePrincipalRequest{
		Username: "bob", Email: "bob@acme.com", EmailVerified: true, Password: "local-password-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	st, nonce, chal = startFlow()
	idpSrv.setExpectation("c4", chal, map[string]any{
		"sub": "g-bob", "aud": "goog-client", "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": nonce, "email": "bob@acme.com", "email_verified": true, "hd": "acme.com",
	})
	if rec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_google/callback", "acme", map[string]any{"code": "c4", "state": st}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 ACCOUNT_LINK_REQUIRED for unlinked local email, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. After explicit LinkExternalIdentity, SSO login succeeds as that local principal!
	if _, err := svc.LinkExternalIdentity(ctxAcme, "idp_google", "g-bob", localUser.ID); err != nil {
		t.Fatal(err)
	}
	st, nonce, chal = startFlow()
	idpSrv.setExpectation("c5", chal, map[string]any{
		"sub": "g-bob", "aud": "goog-client", "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": nonce, "email": "bob@acme.com", "email_verified": true, "hd": "acme.com",
	})
	cbRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_google/callback", "acme", map[string]any{"code": "c5", "state": st})
	if cbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 after explicit link, got %d: %s", cbRec.Code, cbRec.Body.String())
	}
	var linkedRes SSOLoginResult
	_ = json.Unmarshal(cbRec.Body.Bytes(), &linkedRes)
	if linkedRes.Principal.ID != localUser.ID {
		t.Fatalf("expected linked principal %s, got %s", localUser.ID, linkedRes.Principal.ID)
	}
}

// --- WorkOS SSO Adapter Tests ---

func TestWorkOSSSOAdapter_EndToEnd(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	workosSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sso/token" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		if r.FormValue("client_secret") != "sk_test_workos" || r.FormValue("code") != "wos-code-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "workos-access-token-never-forwarded",
			"profile": map[string]any{
				"id":             "prof_01",
				"idp_id":         "okta-sub-99",
				"email":          "grace@acme.dev",
				"email_verified": true,
				"groups":         []string{"stravin-admins"},
			},
		})
	}))
	defer workosSrv.Close()

	svc, err := NewService(ServiceConfig{
		Store:        NewMemoryStore(),
		Hasher:       fastHasher(),
		EgressClient: newSafeHTTPClientForTest(5 * time.Second),
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	adminBearer := createTestTenantAdminToken(t, svc, "acme")

	putRec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/sso/providers", "acme", adminBearer, map[string]any{
		"id":                   "idp_workos",
		"protocol":             "workos",
		"display_name":         "Okta via WorkOS",
		"client_id":            "client_workos_1",
		"client_secret":        "sk_test_workos",
		"redirect_uri":         "https://stravin.local/workos/cb",
		"workos_connection_id": "conn_01",
		"workos_api_base_url":  workosSrv.URL,
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT workos provider status = %d: %s", putRec.Code, putRec.Body.String())
	}

	beginRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_workos/begin", "acme", map[string]any{})
	if beginRec.Code != http.StatusOK {
		t.Fatalf("workos begin status = %d: %s", beginRec.Code, beginRec.Body.String())
	}
	var beginRes SSOBeginResult
	_ = json.Unmarshal(beginRec.Body.Bytes(), &beginRes)
	if !strings.Contains(beginRes.RedirectURL, "connection=conn_01") {
		t.Fatalf("unexpected workos redirect url: %s", beginRes.RedirectURL)
	}

	cbRec := doJSONReq(t, handler, http.MethodPost, "/v1/auth/sso/idp_workos/callback", "acme", map[string]any{
		"code":  "wos-code-1",
		"state": beginRes.State,
	})
	if cbRec.Code != http.StatusOK {
		t.Fatalf("workos callback status = %d: %s", cbRec.Code, cbRec.Body.String())
	}
	if strings.Contains(cbRec.Body.String(), "workos-access-token-never-forwarded") {
		t.Fatalf("workos upstream access token leaked")
	}
	var res SSOLoginResult
	_ = json.Unmarshal(cbRec.Body.Bytes(), &res)
	if res.Principal.Email != "grace@acme.dev" {
		t.Fatalf("unexpected principal: %+v", res.Principal)
	}
	if _, err := svc.JWKS().VerifyToken(res.Token.AccessToken, DefaultAudience); err != nil {
		t.Fatalf("stravin JWT verification failed: %v", err)
	}
}

// --- SCIM 2.0 Directory Sync + Instant Revocation + WorkOS DirSync Equivalence Tests ---

func doSCIMReq(t *testing.T, handler http.Handler, method, path, tenantID, bearerToken string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode scim body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/scim+json")
	if tenantID != "" {
		req.Header.Set(tenant.HeaderName, tenantID)
	}
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSCIM2_UserGroupCRUDAndInstantDeprovisioningRevocation(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 30, 0, 0, time.UTC)
	pub := &fakePublisher{}
	revStore := NewMemoryRevocationStore(func() time.Time { return now })
	svc, err := NewService(ServiceConfig{
		Store:       NewMemoryStore(),
		Hasher:      fastHasher(),
		Revocations: revStore,
		Events:      pub,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	adminBearer := createTestTenantAdminToken(t, svc, "acme")

	// 1. Mint scoped SCIM bearer token for tenant "acme"
	tokRec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/auth/scim/tokens", "acme", adminBearer, map[string]any{
		"idp_id": "idp_okta",
		"name":   "okta-scim-prod",
	})
	if tokRec.Code != http.StatusCreated {
		t.Fatalf("create scim token status = %d: %s", tokRec.Code, tokRec.Body.String())
	}
	var tokRes CreateSCIMTokenResult
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokRes)
	if !strings.HasPrefix(tokRes.PlaintextSecret, SCIMTokenPrefix) {
		t.Fatalf("unexpected scim token prefix: %s", tokRes.PlaintextSecret)
	}

	// 1b. List SCIM tokens returns metadata for tenant "acme" without plaintext secret or hash,
	// and isolates across tenants.
	listTokRec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/auth/scim/tokens", "acme", adminBearer, nil)
	if listTokRec.Code != http.StatusOK {
		t.Fatalf("list scim tokens status = %d: %s", listTokRec.Code, listTokRec.Body.String())
	}
	if strings.Contains(listTokRec.Body.String(), tokRes.PlaintextSecret) ||
		strings.Contains(listTokRec.Body.String(), "token_hash") ||
		strings.Contains(listTokRec.Body.String(), "plaintext_secret") {
		t.Fatalf("list scim tokens leaked secret/hash material: %s", listTokRec.Body.String())
	}
	var listTokResp struct {
		Tokens []SCIMToken `json:"tokens"`
	}
	if err := json.Unmarshal(listTokRec.Body.Bytes(), &listTokResp); err != nil {
		t.Fatalf("unmarshal list scim tokens: %v", err)
	}
	if len(listTokResp.Tokens) != 1 || listTokResp.Tokens[0].ID != tokRes.Token.ID || listTokResp.Tokens[0].Name != "okta-scim-prod" || listTokResp.Tokens[0].TokenPrefix == "" || listTokResp.Tokens[0].RevokedAt != nil {
		t.Fatalf("unexpected listed scim tokens: %+v", listTokResp.Tokens)
	}
	betaAdminBearer := createTestTenantAdminToken(t, svc, "beta")
	betaListRec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/auth/scim/tokens", "beta", betaAdminBearer, nil)
	if betaListRec.Code != http.StatusOK {
		t.Fatalf("beta list scim tokens status = %d: %s", betaListRec.Code, betaListRec.Body.String())
	}
	var betaListResp struct {
		Tokens []SCIMToken `json:"tokens"`
	}
	if err := json.Unmarshal(betaListRec.Body.Bytes(), &betaListResp); err != nil {
		t.Fatalf("unmarshal beta list scim tokens: %v", err)
	}
	if len(betaListResp.Tokens) != 0 {
		t.Fatalf("cross-tenant scim token leak: got %+v", betaListResp.Tokens)
	}

	// Unauthenticated & cross-tenant SCIM calls must fail with 401
	if rec := doSCIMReq(t, handler, http.MethodGet, "/v1/auth/scim/v2/Users", "acme", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
	}
	if rec := doSCIMReq(t, handler, http.MethodGet, "/v1/auth/scim/v2/Users", "beta", tokRes.PlaintextSecret, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for cross-tenant scim token, got %d", rec.Code)
	}

	// 2. Provision user via POST /v1/auth/scim/v2/Users
	createUserRec := doSCIMReq(t, handler, http.MethodPost, "/v1/auth/scim/v2/Users", "acme", tokRes.PlaintextSecret, map[string]any{
		"schemas":    []string{SCIMSchemaUser},
		"externalId": "okta-u-42",
		"userName":   "charlie@acme.dev",
		"active":     true,
		"emails":     []map[string]any{{"value": "charlie@acme.dev", "primary": true}},
	})
	if createUserRec.Code != http.StatusCreated {
		t.Fatalf("SCIM create user status = %d: %s", createUserRec.Code, createUserRec.Body.String())
	}
	var scimUser SCIMUser
	_ = json.Unmarshal(createUserRec.Body.Bytes(), &scimUser)
	if scimUser.ID == "" || scimUser.UserName != "charlie@acme.dev" {
		t.Fatalf("unexpected SCIM user: %+v", scimUser)
	}

	// GET Users list & GET Users/{id}
	if listRec := doSCIMReq(t, handler, http.MethodGet, "/v1/auth/scim/v2/Users", "acme", tokRes.PlaintextSecret, nil); listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), scimUser.ID) {
		t.Fatalf("SCIM list users failed: %d %s", listRec.Code, listRec.Body.String())
	}
	if getRec := doSCIMReq(t, handler, http.MethodGet, "/v1/auth/scim/v2/Users/"+scimUser.ID, "acme", tokRes.PlaintextSecret, nil); getRec.Code != http.StatusOK {
		t.Fatalf("SCIM get user failed: %d %s", getRec.Code, getRec.Body.String())
	}

	// 3. Provision SCIM Group with RBAC role mapping -> grants repo write role
	createGrpRec := doSCIMReq(t, handler, http.MethodPost, "/v1/auth/scim/v2/Groups", "acme", tokRes.PlaintextSecret, map[string]any{
		"schemas":      []string{SCIMSchemaGroup},
		"externalId":   "okta-grp-eng",
		"displayName":  "Engineering",
		"mappedRepoId": "monorepo",
		"mappedRole":   "write",
		"members":      []map[string]any{{"value": scimUser.ID}},
	})
	if createGrpRec.Code != http.StatusCreated {
		t.Fatalf("SCIM create group status = %d: %s", createGrpRec.Code, createGrpRec.Body.String())
	}
	var scimGrp SCIMGroup
	_ = json.Unmarshal(createGrpRec.Body.Bytes(), &scimGrp)

	ctxAcme := tenant.WithTenant(context.Background(), "acme")
	allowed, role, err := svc.CheckPermission(ctxAcme, scimUser.ID, "monorepo", RoleWrite)
	if err != nil || !allowed || role != RoleWrite {
		t.Fatalf("expected SCIM group member to have write role, got allowed=%v role=%s err=%v", allowed, role, err)
	}

	// 4. Issue active session, PAT, and STS JWT for charlie before deprovisioning
	sessRes, err := svc.issueSession(ctxAcme, "acme", Principal{ID: scimUser.ID, TenantID: "acme", Active: true}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	patRes, err := svc.CreatePAT(ctxAcme, scimUser.ID, "charlie-cli", []string{ScopeGitWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	jwtRes, err := svc.ExchangeToken(ctxAcme, ExchangeTokenRequest{
		PrincipalID: scimUser.ID,
		RepoID:      "monorepo",
		Scopes:      []string{ScopeGitWrite},
		TTLSeconds:  120,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 5. Deprovision via SCIM PATCH active=false -> instant revocation of session, PAT, Valkey JTI, & STRAVIN_AUTH event!
	patchRec := doSCIMReq(t, handler, http.MethodPatch, "/v1/auth/scim/v2/Users/"+scimUser.ID, "acme", tokRes.PlaintextSecret, map[string]any{
		"schemas": []string{SCIMSchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "active", "value": false},
		},
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("SCIM deactivate PATCH status = %d: %s", patchRec.Code, patchRec.Body.String())
	}

	// Session must be revoked
	if _, _, err := svc.VerifySession(ctxAcme, sessRes.SessionSecret); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked for session after SCIM deactivation, got %v", err)
	}
	// PAT must be revoked
	if _, _, err := svc.VerifyPAT(ctxAcme, patRes.PlaintextSecret, ScopeGitWrite); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked for PAT after SCIM deactivation, got %v", err)
	}
	// Active JWT jti must be written to Valkey auth:jti:revoked:acme:<jti>
	revoked, err := revStore.IsJTIRevoked(ctxAcme, "acme", jwtRes.JTI)
	if err != nil || !revoked {
		t.Fatalf("expected active JTI %s to be revoked in Valkey, got revoked=%v err=%v", jwtRes.JTI, revoked, err)
	}
	epoch, err := revStore.GetRevocationEpoch(ctxAcme, "acme", scimUser.ID)
	if err != nil || epoch != 1 {
		t.Fatalf("expected rev_epoch=1 in Valkey, got %d err=%v", epoch, err)
	}

	// STRAVIN_AUTH principal.revoked event must be published with revoked_jtis containing jwtRes.JTI
	var foundRevokedEvt bool
	for _, ev := range pub.list() {
		if ev.subject == "stravin.auth.acme.principal.revoked" && ev.env.EventType == "auth.principal.revoked" {
			if strings.Contains(string(ev.env.Payload), jwtRes.JTI) && strings.Contains(string(ev.env.Payload), "scim_deactivated") {
				foundRevokedEvt = true
			}
		}
	}
	if !foundRevokedEvt {
		t.Fatalf("expected stravin.auth.acme.principal.revoked event with jti %s, got %+v", jwtRes.JTI, pub.list())
	}

	// 6. SCIM Group PATCH remove member + DELETE Group
	rmRec := doSCIMReq(t, handler, http.MethodPatch, "/v1/auth/scim/v2/Groups/"+scimGrp.ID, "acme", tokRes.PlaintextSecret, map[string]any{
		"schemas": []string{SCIMSchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "remove", "path": "members", "value": []map[string]any{{"value": scimUser.ID}}},
		},
	})
	if rmRec.Code != http.StatusOK {
		t.Fatalf("SCIM group PATCH remove status = %d: %s", rmRec.Code, rmRec.Body.String())
	}
	if delGrp := doSCIMReq(t, handler, http.MethodDelete, "/v1/auth/scim/v2/Groups/"+scimGrp.ID, "acme", tokRes.PlaintextSecret, nil); delGrp.Code != http.StatusNoContent {
		t.Fatalf("SCIM delete group status = %d", delGrp.Code)
	}
}

func TestWorkOSDirectorySyncAdapter_SignatureVerificationAndDeprovisioningEquivalence(t *testing.T) {
	now := time.Date(2026, 11, 27, 17, 0, 0, 0, time.UTC)
	pub := &fakePublisher{}
	revStore := NewMemoryRevocationStore(func() time.Time { return now })
	svc, err := NewService(ServiceConfig{
		Store:       NewMemoryStore(),
		Hasher:      fastHasher(),
		Revocations: revStore,
		Events:      pub,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHTTPHandler(svc, true)
	adminBearer := createTestTenantAdminToken(t, svc, "acme")

	webhookSecret := "whsec_test_stravin_workos_secret"
	putRec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/auth/sso/providers", "acme", adminBearer, map[string]any{
		"id":                    "idp_wos_dir",
		"protocol":              "workos",
		"display_name":          "WorkOS DirSync",
		"client_id":             "client_wos",
		"client_secret":         "sk_wos",
		"workos_connection_id":  "conn_wos",
		"workos_webhook_secret": webhookSecret,
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT workos provider status = %d: %s", putRec.Code, putRec.Body.String())
	}

	sendWebhook := func(body []byte, sigHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/dsync/workos/webhooks?provider_id=idp_wos_dir", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(tenant.HeaderName, "acme")
		if sigHeader != "" {
			req.Header.Set("WorkOS-Signature", sigHeader)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	createBody := []byte(`{"id":"event_1","event":"dsync.user.created","data":{"id":"dir_usr_1","idp_id":"wos-sub-1","state":"active","emails":[{"value":"diana@acme.dev","primary":true}]}}`)

	// 1. Invalid signature -> 401
	if rec := sendWebhook(createBody, "t=1795644311, v1=deadbeef"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", rec.Code)
	}
	// 2. Stale timestamp (> 5m old) -> 401
	staleSig := SignWorkOSWebhook(webhookSecret, now.Add(-10*time.Minute), createBody)
	if rec := sendWebhook(createBody, staleSig); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for stale timestamp, got %d", rec.Code)
	}

	// 3. Valid signed dsync.user.created -> provisions user
	if rec := sendWebhook(createBody, SignWorkOSWebhook(webhookSecret, now, createBody)); rec.Code != http.StatusOK {
		t.Fatalf("dsync.user.created status = %d: %s", rec.Code, rec.Body.String())
	}
	ctxAcme := tenant.WithTenant(context.Background(), "acme")
	diana, err := svc.store.GetPrincipalByEmail(ctxAcme, "acme", "diana@acme.dev")
	if err != nil {
		t.Fatalf("expected diana provisioned: %v", err)
	}

	// 4. Signed dsync.group.user_added -> grants inferred admin role for "stravin-admins"
	grpBody := []byte(`{"id":"event_2","event":"dsync.group.user_added","data":{"user":{"id":"dir_usr_1","idp_id":"wos-sub-1"},"group":{"id":"dir_grp_1","idp_id":"wos-grp-1","name":"stravin-admins"}}}`)
	if rec := sendWebhook(grpBody, SignWorkOSWebhook(webhookSecret, now, grpBody)); rec.Code != http.StatusOK {
		t.Fatalf("dsync.group.user_added status = %d: %s", rec.Code, rec.Body.String())
	}
	allowed, role, err := svc.CheckPermission(ctxAcme, diana.ID, "any-repo", RoleAdmin)
	if err != nil || !allowed || role != RoleAdmin {
		t.Fatalf("expected diana to have admin role from WorkOS group, got allowed=%v role=%s err=%v", allowed, role, err)
	}

	// 5. Mint active JWT, then send signed dsync.user.deleted -> instant Valkey JTI + rev_epoch + STRAVIN_AUTH event!
	jwtRes, err := svc.ExchangeToken(ctxAcme, ExchangeTokenRequest{
		PrincipalID: diana.ID,
		Scopes:      []string{ScopeGitWrite},
		TTLSeconds:  120,
	})
	if err != nil {
		t.Fatal(err)
	}
	delBody := []byte(`{"id":"event_3","event":"dsync.user.deleted","data":{"id":"dir_usr_1","idp_id":"wos-sub-1"}}`)
	if rec := sendWebhook(delBody, SignWorkOSWebhook(webhookSecret, now, delBody)); rec.Code != http.StatusOK {
		t.Fatalf("dsync.user.deleted status = %d: %s", rec.Code, rec.Body.String())
	}

	revoked, err := revStore.IsJTIRevoked(ctxAcme, "acme", jwtRes.JTI)
	if err != nil || !revoked {
		t.Fatalf("expected WorkOS dsync.user.deleted to revoke JTI %s in Valkey, got %v err=%v", jwtRes.JTI, revoked, err)
	}
	var foundWorkOSEvt bool
	for _, ev := range pub.list() {
		if ev.subject == "stravin.auth.acme.principal.revoked" && strings.Contains(string(ev.env.Payload), "workos_dsync_deleted") {
			foundWorkOSEvt = true
		}
	}
	if !foundWorkOSEvt {
		t.Fatalf("expected principal.revoked event with workos_dsync_deleted, got %+v", pub.list())
	}
}
