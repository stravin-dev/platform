package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/webhooks"
	"stravin.dev/platform/pkg/tenant"
)

type stubAccessChecker struct {
	mu      sync.RWMutex
	allowed map[string]bool
	err     error
}

func (c *stubAccessChecker) FilterAuthorized(_ context.Context, _, _, _ string, principalIDs []string) ([]string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.err != nil {
		return nil, c.err
	}
	var out []string
	for _, id := range principalIDs {
		if c.allowed[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

func (c *stubAccessChecker) revoke(principalID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.allowed, principalID)
}

type recordingEmailSender struct {
	mu   sync.Mutex
	sent []EmailMessage
}

func (r *recordingEmailSender) SendEmail(_ context.Context, msg EmailMessage) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, msg)
	return "email_" + msg.MessageID, nil
}

func (r *recordingEmailSender) messages() []EmailMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]EmailMessage, len(r.sent))
	copy(out, r.sent)
	return out
}

func TestRBACLeakPreventionDropsUnauthorizedAndReChecksDigest(t *testing.T) {
	access := &stubAccessChecker{
		allowed: map[string]bool{
			"alice": true,
			// "bob" is NOT authorized for secret-repo
		},
	}
	emails := &recordingEmailSender{}
	svc, err := NewService(
		NewMemoryStore(),
		WithAccessChecker(access),
		WithAdapter(NewEmailAdapter("notify.stravin.test", emails)),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Event mentions both alice (authorized) and bob (unauthorized).
	delivered, err := svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:             "evt_private_pr_1",
		TenantID:            "acme",
		RepoID:              "secret-repo",
		ThreadKey:           "acme:secret-repo:pr:42",
		TriggerType:         "review.mention",
		Title:               "CONFIDENTIAL PR #42: M&A Acquisition",
		BodySnippet:         "Secret acquisition details",
		DeepLinkURL:         "https://app.stravin.dev/acme/secret-repo/pulls/42",
		CandidatePrincipals: []string{"alice", "bob"},
		MentionedPrincipals: []string{"bob"},
	})
	if err != nil {
		t.Fatalf("ProcessEvent: %v", err)
	}
	if delivered != 1 {
		t.Fatalf("expected exactly 1 authorized delivery (alice), got %d", delivered)
	}

	ctx := tenant.WithTenant(context.Background(), "acme")
	aliceItems, aliceUnread, err := svc.ListInbox(ctx, "alice", "", 10)
	if err != nil || len(aliceItems) != 1 || aliceUnread != 1 {
		t.Fatalf("expected 1 unread inbox item for alice, got %d (unread=%d, err=%v)", len(aliceItems), aliceUnread, err)
	}
	bobItems, _, err := svc.ListInbox(ctx, "bob", "", 10)
	if err != nil || len(bobItems) != 0 {
		t.Fatalf("unauthorized user bob leaked %d inbox items", len(bobItems))
	}
	for _, msg := range emails.messages() {
		if msg.To == "bob" {
			t.Fatalf("unauthorized user bob received leaked email: %+v", msg)
		}
	}

	// Now put alice into daily digest mode, enqueue a private PR notification,
	// revoke alice's repo access BEFORE digest flush, and verify zero email leakage on flush.
	_, err = svc.UpdatePreferences(ctx, "alice", Preferences{
		DefaultLevel:  NotificationLevelWatch,
		DigestCadence: DigestCadenceDaily,
		Channels:      map[ChannelKind]bool{ChannelInApp: true, ChannelEmail: true},
	})
	if err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}
	_, err = svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:             "evt_private_pr_2",
		TenantID:            "acme",
		RepoID:              "secret-repo",
		ThreadKey:           "acme:secret-repo:pr:43",
		TriggerType:         "review.comment",
		Title:               "CONFIDENTIAL PR #43",
		CandidatePrincipals: []string{"alice"},
	})
	if err != nil {
		t.Fatalf("ProcessEvent digest: %v", err)
	}
	if got := svc.PendingDigestCount("acme", "alice"); got != 1 {
		t.Fatalf("expected 1 buffered digest item, got %d", got)
	}

	// Revoke alice before flush.
	access.revoke("alice")
	beforeFlush := len(emails.messages())
	flushed, err := svc.FlushDigest(context.Background(), "acme", "alice")
	if err != nil {
		t.Fatalf("FlushDigest: %v", err)
	}
	if flushed != 0 {
		t.Fatalf("expected 0 flushed emails after RBAC revocation, got %d", flushed)
	}
	if len(emails.messages()) != beforeFlush {
		t.Fatalf("revoked user received leaked email during digest flush")
	}
}

func TestHTTPAuthAccessCheckerIntegratesWithFilterContract(t *testing.T) {
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/rbac/filter" || r.Header.Get(tenant.HeaderName) != "acme" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req rbacFilterRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"allowed_principal_ids": []string{"alice"},
			"denied_principal_ids":  []string{"eve"},
		})
	}))
	defer authSrv.Close()

	checker := NewHTTPAuthAccessChecker(authSrv.URL, authSrv.Client())
	allowed, err := checker.FilterAuthorized(context.Background(), "acme", "repo-1", "repo:read", []string{"alice", "eve"})
	if err != nil {
		t.Fatalf("FilterAuthorized: %v", err)
	}
	if len(allowed) != 1 || allowed[0] != "alice" {
		t.Fatalf("expected [alice], got %v", allowed)
	}
}

func TestQuietHoursSuppressionSecurityBypassAndDigestFlush(t *testing.T) {
	// 23:30 UTC falls inside overnight quiet hours 22:00-07:00 UTC.
	fixedNow := time.Date(2026, 11, 27, 23, 30, 0, 0, time.UTC)
	access := &stubAccessChecker{allowed: map[string]bool{"alice": true}}
	emails := &recordingEmailSender{}

	svc, err := NewService(
		NewMemoryStore(),
		WithAccessChecker(access),
		WithAdapter(NewEmailAdapter("notify.stravin.test", emails)),
		WithClock(func() time.Time { return fixedNow }),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx := tenant.WithTenant(context.Background(), "acme")
	_, err = svc.UpdatePreferences(ctx, "alice", Preferences{
		DefaultLevel:  NotificationLevelWatch,
		DigestCadence: DigestCadenceInstant,
		QuietHours: QuietHours{
			Enabled:             true,
			StartLocal:          "22:00",
			EndLocal:            "07:00",
			Timezone:            "UTC",
			AllowSecurityAlerts: true,
		},
		Channels: map[ChannelKind]bool{
			ChannelInApp: true,
			ChannelEmail: true,
		},
	})
	if err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}

	// Normal PR event during quiet hours: held in digest queue (0 emails sent now).
	_, err = svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:             "evt_quiet_1",
		TenantID:            "acme",
		RepoID:              "core",
		ThreadKey:           "acme:core:pr:10",
		TriggerType:         "review.comment",
		Title:               "Comment on PR #10",
		CandidatePrincipals: []string{"alice"},
	})
	if err != nil {
		t.Fatalf("ProcessEvent quiet: %v", err)
	}
	if len(emails.messages()) != 0 {
		t.Fatalf("expected 0 emails during quiet hours, got %d", len(emails.messages()))
	}
	if svc.PendingDigestCount("acme", "alice") != 1 {
		t.Fatalf("expected 1 queued quiet-hours item")
	}

	// Security alert bypasses quiet hours and delivers immediately!
	_, err = svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:             "evt_sec_1",
		TenantID:            "acme",
		RepoID:              "core",
		ThreadKey:           "acme:core:alert:1",
		TriggerType:         "auth.security_alert",
		Title:               "New SSH key added",
		CandidatePrincipals: []string{"alice"},
	})
	if err != nil {
		t.Fatalf("ProcessEvent security alert: %v", err)
	}
	if len(emails.messages()) != 1 || emails.messages()[0].Subject != "New SSH key added" {
		t.Fatalf("expected security alert to bypass quiet hours, got %+v", emails.messages())
	}

	// Flush digest after quiet hours exit -> delivers held email with RFC 5322 threading headers.
	flushed, err := svc.FlushDigest(context.Background(), "acme", "alice")
	if err != nil || flushed != 1 {
		t.Fatalf("expected 1 flushed digest email, got %d (err=%v)", flushed, err)
	}
	msgs := emails.messages()
	if len(msgs) != 2 || msgs[1].InReplyTo == "" || msgs[1].References != msgs[1].InReplyTo {
		t.Fatalf("expected RFC 5322 threading headers on flushed email, got %+v", msgs)
	}
}

func TestLiveSSEDeliveryAndRevocationDisconnect(t *testing.T) {
	access := &stubAccessChecker{allowed: map[string]bool{"alice": true}}
	svc, err := NewService(NewMemoryStore(), WithAccessChecker(access))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	srv := httptest.NewServer(NewHandler(svc))
	defer srv.Close()

	streamCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/v1/notify/stream", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(PrincipalHeaderName, "alice")

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/notify/stream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", resp.Header.Get("Content-Type"))
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", resp.Header.Get("X-Accel-Buffering"))
	}

	scanner := bufio.NewScanner(resp.Body)
	// Read initial connected event.
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			break
		}
	}

	// Emit a live notification event for alice.
	_, err = svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:             "evt_sse_1",
		TenantID:            "acme",
		RepoID:              "core",
		ThreadKey:           "acme:core:pr:99",
		TriggerType:         "review.review_requested",
		Title:               "Review requested on PR #99",
		CandidatePrincipals: []string{"alice"},
	})
	if err != nil {
		t.Fatalf("ProcessEvent: %v", err)
	}

	var gotEvent, gotData string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			gotEvent = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			gotData = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if gotEvent != "notification" || !strings.Contains(gotData, "Review requested on PR #99") {
		t.Fatalf("unexpected SSE frame: event=%q data=%q", gotEvent, gotData)
	}

	// Revoking alice must terminate the live SSE stream immediately.
	_, err = svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:            "evt_revoke_alice",
		TenantID:           "acme",
		TriggerType:        "auth.principal_revoked",
		RevokedPrincipalID: "alice",
	})
	if err != nil {
		t.Fatalf("ProcessEvent revoke: %v", err)
	}
	// Stream should reach EOF promptly.
	_, _ = io.Copy(io.Discard, resp.Body)
	if svc.Hub().ActiveSubscribers("acme", "alice") != 0 {
		t.Fatalf("expected 0 active SSE subscribers after revocation")
	}
}

func TestSlackTeamsAdaptersAndInboxPreferencesHTTP(t *testing.T) {
	var slackHits, teamsHits int
	chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slack":
			slackHits++
		case "/teams":
			teamsHits++
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer chatSrv.Close()

	// Production SSRF config must block Slack/Teams webhooks pointing to loopback/metadata IPs.
	prodSlack := NewSlackAdapter("https://169.254.169.254/latest", webhooks.DefaultProductionSSRFConfig())
	if _, err := prodSlack.Deliver(context.Background(), RenderedNotification{Title: "test"}); !errors.Is(err, webhooks.ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for Slack metadata target, got %v", err)
	}

	// Test SSRF override allows httptest.Server for Slack & Teams adapters.
	testSSRF := webhooks.SSRFConfig{AllowPrivateNetworks: true, RequireHTTPS: false}
	access := &stubAccessChecker{allowed: map[string]bool{"alice": true}}
	svc, err := NewService(
		NewMemoryStore(),
		WithAccessChecker(access),
		WithAdapter(NewSlackAdapter(chatSrv.URL+"/slack", testSSRF)),
		WithAdapter(NewTeamsAdapter(chatSrv.URL+"/teams", testSSRF)),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := NewHandler(svc)

	// PUT /v1/notify/preferences enabling slack & teams.
	prefsBody := `{"default_level":"watch","digest_cadence":"instant","channels":{"in_app":true,"slack":true,"teams":true}}`
	req := httptest.NewRequest(http.MethodPut, "/v1/notify/preferences", strings.NewReader(prefsBody))
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(PrincipalHeaderName, "alice")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT preferences: got %d: %s", rec.Code, rec.Body.String())
	}

	// Trigger notification -> hits Slack & Teams adapters + populates inbox.
	_, err = svc.ProcessEvent(context.Background(), NotificationEvent{
		EventID:             "evt_chat_1",
		TenantID:            "acme",
		RepoID:              "core",
		ThreadKey:           "acme:core:pr:7",
		TriggerType:         "gate.entry.merged",
		Title:               "PR #7 merged",
		CandidatePrincipals: []string{"alice"},
	})
	if err != nil {
		t.Fatalf("ProcessEvent: %v", err)
	}
	if slackHits != 1 || teamsHits != 1 {
		t.Fatalf("expected 1 slack + 1 teams delivery, got slack=%d teams=%d", slackHits, teamsHits)
	}

	// GET /v1/notify/inbox -> 1 unread item, then POST /v1/notify/inbox/{id}/read.
	req = httptest.NewRequest(http.MethodGet, "/v1/notify/inbox?state=unread", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(PrincipalHeaderName, "alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET inbox: got %d", rec.Code)
	}
	var inboxResp struct {
		Items       []InboxItem `json:"items"`
		UnreadCount int         `json:"unread_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &inboxResp); err != nil {
		t.Fatalf("unmarshal inbox: %v", err)
	}
	if len(inboxResp.Items) != 1 || inboxResp.UnreadCount != 1 {
		t.Fatalf("unexpected inbox response: %+v", inboxResp)
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/notify/inbox/"+inboxResp.Items[0].ID+"/read", nil)
	req.Header.Set(tenant.HeaderName, "acme")
	req.Header.Set(PrincipalHeaderName, "alice")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST read: got %d: %s", rec.Code, rec.Body.String())
	}
}
