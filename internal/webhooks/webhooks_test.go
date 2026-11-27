package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type stubResolver struct {
	ips map[string][]net.IPAddr
}

func (r stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if addrs, ok := r.ips[host]; ok {
		return addrs, nil
	}
	return nil, errors.New("no such host")
}

func testSSRFConfig() SSRFConfig {
	return SSRFConfig{
		AllowPrivateNetworks: true,
		RequireHTTPS:         false,
	}
}

func TestHMACSigningAndSanitization(t *testing.T) {
	secret, err := GenerateSigningSecret()
	if err != nil {
		t.Fatalf("GenerateSigningSecret: %v", err)
	}
	if !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("expected whsec_ prefix, got %q", secret)
	}

	payload := []byte(`{"event_id":"evt_1","data":{"ref":"refs/heads/main"}}`)
	sig := SignPayload(secret, payload)
	if !VerifySignature(secret, payload, sig) {
		t.Fatalf("VerifySignature returned false for valid signature")
	}
	if VerifySignature(secret, []byte(`{"tampered":true}`), sig) {
		t.Fatalf("VerifySignature accepted tampered payload")
	}
	if VerifySignature("whsec_wrong", payload, sig) {
		t.Fatalf("VerifySignature accepted wrong secret")
	}
	if VerifySignature(secret, payload, "md5=deadbeef") {
		t.Fatalf("VerifySignature accepted invalid prefix")
	}

	cipher, err := NewAESGCMCipher([]byte("test-kms-key-32-bytes-minimum-len"))
	if err != nil {
		t.Fatalf("NewAESGCMCipher: %v", err)
	}
	ct, err := cipher.Encrypt([]byte(secret))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Equal(ct, []byte(secret)) {
		t.Fatalf("ciphertext must not equal plaintext")
	}
	pt, err := cipher.Decrypt(ct)
	if err != nil || string(pt) != secret {
		t.Fatalf("Decrypt mismatch: got %q, err %v", string(pt), err)
	}

	// Verify forbidden tokens/secrets are stripped recursively.
	raw := json.RawMessage(`{"ref":"refs/heads/main","git_token":"ghs_secret","nested":{"runner_lease_token":"rlt_123","oidc_assertion":"jwt","ok":true}}`)
	sanitized, truncated := SanitizeEventData(raw)
	if truncated {
		t.Fatalf("small payload should not be truncated")
	}
	s := string(sanitized)
	for _, forbidden := range []string{"ghs_secret", "rlt_123", "oidc_assertion", "git_token"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("sanitized payload leaked %q: %s", forbidden, s)
		}
	}
	if !strings.Contains(s, `"refs/heads/main"`) || !strings.Contains(s, `"ok":true`) {
		t.Fatalf("sanitized payload dropped non-secret fields: %s", s)
	}
}

func TestSSRFBlocksPrivateLoopbackLinkLocalAndDNSRebinding(t *testing.T) {
	blockedIPs := []string{
		"127.0.0.1",
		"127.0.1.1",
		"::1",
		"::ffff:127.0.0.1",
		"10.0.0.1",
		"172.16.0.5",
		"192.168.1.10",
		"169.254.169.254", // AWS/cloud metadata
		"100.64.0.1",      // CGNAT
		"0.0.0.0",
		"::",
		"fc00::1",
		"fd12:3456::1",
		"fe80::1",
		"224.0.0.1",
		"ff02::1",
	}
	for _, raw := range blockedIPs {
		ip := net.ParseIP(raw)
		if !IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%s) = false, want true", raw)
		}
	}

	publicIPs := []string{"93.184.216.34", "1.1.1.1", "2606:2800:220:1:248:1893:25c8:1946"}
	for _, raw := range publicIPs {
		ip := net.ParseIP(raw)
		if IsBlockedIP(ip) {
			t.Errorf("IsBlockedIP(%s) = true, want false", raw)
		}
	}

	prodCfg := DefaultProductionSSRFConfig()
	if _, err := ValidateWebhookURL("http://hooks.example.com/hook", prodCfg); !errors.Is(err, ErrInsecureScheme) {
		t.Fatalf("expected ErrInsecureScheme for http:// in prod mode, got %v", err)
	}
	if _, err := ValidateWebhookURL("https://169.254.169.254/latest/meta-data/", prodCfg); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for metadata IP, got %v", err)
	}
	if _, err := ValidateWebhookURL("https://localhost:8443/hook", prodCfg); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for localhost, got %v", err)
	}

	// DNS rebinding defense: hostname passes URL check but resolves to 169.254.169.254 at dial time.
	rebindCfg := SSRFConfig{
		AllowPrivateNetworks: false,
		RequireHTTPS:         true,
		Resolver: stubResolver{
			ips: map[string][]net.IPAddr{
				"rebind.attacker.test": {{IP: net.ParseIP("169.254.169.254")}},
			},
		},
	}
	dialer := NewSafeDialer(rebindCfg, 2*time.Second)
	conn, err := dialer.DialContext(context.Background(), "tcp", "rebind.attacker.test:443")
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for DNS rebinding target, got %v", err)
	}
}

func TestWebhookDeliveryHMACBackoffAndDLQReplay(t *testing.T) {
	var (
		mu              sync.Mutex
		receivedHeaders []http.Header
		receivedBodies  [][]byte
		failCount       atomic.Int32
	)
	// First 3 attempts fail with 503 (exhausting MaxAttempts=3 -> DLQ); replay attempt succeeds with 200.
	failCount.Store(3)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		receivedHeaders = append(receivedHeaders, r.Header.Clone())
		receivedBodies = append(receivedBodies, body)
		mu.Unlock()
		if failCount.Add(-1) >= 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("downstream unavailable"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("accepted"))
	}))
	defer target.Close()

	var recordedDelays []time.Duration
	svc, err := NewService(
		NewMemoryStore(),
		WithSSRFConfig(testSSRFConfig()),
		WithBackoff(BackoffPolicy{
			MaxAttempts: 3,
			BaseDelay:   10 * time.Millisecond,
			MaxDelay:    100 * time.Millisecond,
			Sleep: func(_ context.Context, d time.Duration) error {
				recordedDelays = append(recordedDelays, d)
				return nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx := tenant.WithTenant(context.Background(), "acme")
	created, err := svc.CreateEndpoint(ctx, CreateEndpointInput{
		RepoID: "monorepo",
		URL:    target.URL,
		Events: []string{"core.ref.updated"},
	})
	if err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}

	// Fan out via JetStream EventConsumer.
	consumer := NewEventConsumer(svc, nil)
	envBytes, _ := json.Marshal(events.Envelope{
		EventID:   "evt_100",
		EventType: "core.ref.updated",
		TenantID:  "acme",
		RepoID:    "monorepo",
		Payload:   json.RawMessage(`{"ref":"refs/heads/main","git_token":"must_strip"}`),
	})
	if err := consumer.HandleMessage(context.Background(), "stravin.core.acme.monorepo.ref.updated", envBytes); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	// Verify exponential backoff delays (10ms -> 20ms).
	if len(recordedDelays) != 2 || recordedDelays[0] != 10*time.Millisecond || recordedDelays[1] != 20*time.Millisecond {
		t.Fatalf("unexpected backoff delays: %v", recordedDelays)
	}

	// Verify DLQ entry was created.
	dlqEntries, err := svc.ListDLQEntries(ctx, created.Endpoint.ID, 10)
	if err != nil {
		t.Fatalf("ListDLQEntries: %v", err)
	}
	if len(dlqEntries) != 1 {
		t.Fatalf("expected 1 DLQ entry, got %d", len(dlqEntries))
	}
	dlqEntry := dlqEntries[0]
	if dlqEntry.AttemptCount != 3 || dlqEntry.EventID != "evt_100" {
		t.Fatalf("unexpected DLQ entry: %+v", dlqEntry)
	}

	// Replay DLQ entry (now target returns 200 OK).
	replayed, err := svc.ReplayDLQ(ctx, dlqEntry.ID)
	if err != nil {
		t.Fatalf("ReplayDLQ: %v", err)
	}
	if replayed.Status != DeliveryStatusSuccess {
		t.Fatalf("expected replay status success, got %s", replayed.Status)
	}
	if replayed.ID == dlqEntry.DeliveryID {
		t.Fatalf("replay must allocate a new X-Stravin-Delivery ID")
	}

	// Verify HMAC signature, headers, and zero leaked git_token on replayed delivery.
	mu.Lock()
	defer mu.Unlock()
	if len(receivedHeaders) != 4 {
		t.Fatalf("expected 4 total HTTP attempts (3 failed + 1 replay), got %d", len(receivedHeaders))
	}
	lastHdr := receivedHeaders[3]
	lastBody := receivedBodies[3]
	if !VerifySignature(created.SigningSecretOnce, lastBody, lastHdr.Get("X-Stravin-Signature-256")) {
		t.Fatalf("HMAC verification failed on delivered payload")
	}
	if lastHdr.Get("X-Stravin-Event") != "core.ref.updated" || lastHdr.Get("X-Stravin-Event-ID") != "evt_100" {
		t.Fatalf("unexpected event headers: %+v", lastHdr)
	}
	if lastHdr.Get("X-Stravin-Delivery") != replayed.ID || lastHdr.Get("X-Stravin-Timestamp") == "" {
		t.Fatalf("missing delivery or timestamp headers: %+v", lastHdr)
	}
	if strings.Contains(string(lastBody), "must_strip") {
		t.Fatalf("outbound webhook payload leaked git_token: %s", string(lastBody))
	}
}

func TestHTTPHandlerCRUDTenantIsolationAndDLQEndpoints(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	svc, err := NewService(NewMemoryStore(), WithSSRFConfig(testSSRFConfig()))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHandler(svc)

	// Missing X-Stravin-Tenant-ID must be rejected with 400.
	req := httptest.NewRequest(http.MethodGet, "/v1/webhooks/endpoints", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without tenant header, got %d", rec.Code)
	}

	// Create endpoint under tenant "acme".
	createBody := `{"repo_id":"core","url":"` + target.URL + `","events":["review.pr.approved"]}`
	req = httptest.NewRequest(http.MethodPost, "/v1/webhooks/endpoints", strings.NewReader(createBody))
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}
	var created CreateEndpointResult
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.SigningSecretOnce == "" || !strings.HasPrefix(created.Endpoint.ID, "whep_") {
		t.Fatalf("unexpected create response: %+v", created)
	}

	// Cross-tenant GET from "other-tenant" must return 404.
	req = httptest.NewRequest(http.MethodGet, "/v1/webhooks/endpoints/"+created.Endpoint.ID, nil)
	req.Header.Set(tenant.HeaderName, "other-tenant")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant GET, got %d", rec.Code)
	}

	// Ping endpoint under "acme" succeeds.
	req = httptest.NewRequest(http.MethodPost, "/v1/webhooks/endpoints/"+created.Endpoint.ID+"/ping", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 ping, got %d: %s", rec.Code, rec.Body.String())
	}

	// GET /v1/webhooks/dlq returns 200.
	req = httptest.NewRequest(http.MethodGet, "/v1/webhooks/dlq", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 DLQ list, got %d", rec.Code)
	}
}

func TestEventConsumerRejectsTenantMismatch(t *testing.T) {
	svc, err := NewService(NewMemoryStore(), WithSSRFConfig(testSSRFConfig()))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	consumer := NewEventConsumer(svc, nil)
	raw, _ := json.Marshal(events.Envelope{
		EventID:   "evt_bad",
		EventType: "core.ref.updated",
		TenantID:  "evil-tenant",
		RepoID:    "repo",
	})
	err = consumer.HandleMessage(context.Background(), "stravin.core.acme.repo.ref.updated", raw)
	if !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch, got %v", err)
	}
}
