package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type recordingPublisher struct {
	mu     sync.Mutex
	events []publishedEvent
}

type publishedEvent struct {
	Subject  string
	Envelope events.Envelope
}

func (p *recordingPublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, publishedEvent{Subject: subject, Envelope: env})
	return nil
}

func (p *recordingPublisher) lastByType(eventType string) (publishedEvent, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.events) - 1; i >= 0; i-- {
		if p.events[i].Envelope.EventType == eventType {
			return p.events[i], true
		}
	}
	return publishedEvent{}, false
}

func newLifecycleTestHarness(t *testing.T, clock func() time.Time) (*Service, http.Handler, *recordingPublisher) {
	t.Helper()
	pub := &recordingPublisher{}
	jwksMgr, err := NewJWKSManager(DefaultIssuer, 3, clock)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{
		Store:       NewMemoryStore(),
		Hasher:      fastHasher(),
		JWKS:        jwksMgr,
		Revocations: NewMemoryRevocationStore(clock),
		Events:      pub,
		Now:         clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, NewHTTPHandler(svc, true), pub
}

func TestPersonalOrgProvisioningAndGuards(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	svc, handler, _ := newLifecycleTestHarness(t, func() time.Time { return now })

	alice, aliceTok := createUserAndSession(t, svc, "acme", "alice")
	_, bobTok := createUserAndSession(t, svc, "acme", "bob")
	_ = bobTok

	// Personal org was automatically provisioned with slug == username and is_personal == true.
	rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/alice", "acme", aliceTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET personal org = %d: %s", rec.Code, rec.Body.String())
	}
	var orgView OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &orgView); err != nil {
		t.Fatal(err)
	}
	if !orgView.IsPersonal || orgView.Slug != "alice" || orgView.MemberCount != 1 {
		t.Fatalf("unexpected personal org: %+v", orgView)
	}

	// Verify alice is sole owner of her personal org.
	ctx := tenant.WithTenant(context.Background(), "acme")
	mem, err := svc.store.GetOrgMembership(ctx, "acme", orgView.ID, alice.ID)
	if err != nil || mem.Role != RoleOwner {
		t.Fatalf("expected alice to be sole owner of personal org, got mem=%+v err=%v", mem, err)
	}

	// Personal org MUST reject invitations.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/alice/invitations", "acme", aliceTok, map[string]any{
		"email": "bob@acme.dev",
		"role":  "write",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 inviting to personal org, got %d: %s", rec.Code, rec.Body.String())
	}

	// Personal org MUST reject direct member addition and role updates.
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/orgs/alice/members/bob", "acme", aliceTok, map[string]any{
		"role":       "write",
		"visibility": "public",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 adding member to personal org, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/alice/members/alice", "acme", aliceTok, map[string]any{
		"role": "admin",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 patching personal org member, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/alice/members/alice", "acme", aliceTok, nil); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 removing personal org owner, got %d: %s", rec.Code, rec.Body.String())
	}

	// Personal org MUST reject DELETE /v1/orgs/{org} even with matching confirm_org_slug.
	if rec := doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/alice", "acme", aliceTok, map[string]any{
		"confirm_org_slug": "alice",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting personal org, got %d: %s", rec.Code, rec.Body.String())
	}

	// Creating a multi-member org colliding with an existing username MUST fail with 409.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", aliceTok, map[string]any{
		"slug":         "bob",
		"display_name": "Bob Org",
	}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 org slug colliding with username, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestOrgLifecycle_LastOwnerProtectionAndDoubleVerifiedDelete(t *testing.T) {
	now := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	svc, handler, pub := newLifecycleTestHarness(t, func() time.Time { return now })

	alice, aliceTok := createUserAndSession(t, svc, "acme", "alice")
	_, bobTok := createUserAndSession(t, svc, "acme", "bob")
	_, carolTok := createUserAndSession(t, svc, "acme", "carol")

	// Create multi-member org -> alice is atomically assigned owner.
	rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", aliceTok, map[string]any{
		"slug":         "rocket-labs",
		"display_name": "Rocket Labs",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/orgs = %d: %s", rec.Code, rec.Body.String())
	}
	var org OrganizationView
	if err := json.Unmarshal(rec.Body.Bytes(), &org); err != nil {
		t.Fatal(err)
	}
	if org.IsPersonal || org.Slug != "rocket-labs" {
		t.Fatalf("unexpected created org: %+v", org)
	}

	// Add bob as admin.
	if rec := doAuthJSONReq(t, handler, http.MethodPut, "/v1/orgs/rocket-labs/members/bob", "acme", aliceTok, map[string]any{
		"role":       "admin",
		"visibility": "public",
	}); rec.Code != http.StatusOK {
		t.Fatalf("add bob as admin = %d: %s", rec.Code, rec.Body.String())
	}

	// Sole owner alice CANNOT demote herself -> 409 last_owner_protected.
	rec = doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/rocket-labs/members/alice", "acme", aliceTok, map[string]any{
		"role": "admin",
	})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "last_owner_protected") {
		t.Fatalf("expected 409 last_owner_protected on self-demotion, got %d: %s", rec.Code, rec.Body.String())
	}

	// Sole owner alice CANNOT leave -> 409 last_owner_protected.
	rec = doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/rocket-labs/members/alice", "acme", aliceTok, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "last_owner_protected") {
		t.Fatalf("expected 409 last_owner_protected on self-leave, got %d: %s", rec.Code, rec.Body.String())
	}

	// Admin bob CANNOT promote himself or carol to owner, and CANNOT delete the org.
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/rocket-labs/members/bob", "acme", bobTok, map[string]any{
		"role": "owner",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 admin self-promotion to owner, got %d", rec.Code)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/rocket-labs", "acme", bobTok, map[string]any{
		"confirm_org_slug": "rocket-labs",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 admin delete org, got %d", rec.Code)
	}

	// Owner alice promotes bob to owner -> now 2 owners exist.
	if rec := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/rocket-labs/members/bob", "acme", aliceTok, map[string]any{
		"role": "owner",
	}); rec.Code != http.StatusOK {
		t.Fatalf("promote bob to owner = %d: %s", rec.Code, rec.Body.String())
	}

	// Concurrent last-owner race test: both alice and bob try to demote themselves simultaneously.
	// Exactly ONE must succeed and ONE must be rejected with 409 last_owner_protected!
	var succeeded, blocked atomic.Int32
	var wg sync.WaitGroup
	for _, tc := range []struct {
		user string
		tok  string
	}{{"alice", aliceTok}, {"bob", bobTok}} {
		wg.Add(1)
		go func(user, tok string) {
			defer wg.Done()
			r := doAuthJSONReq(t, handler, http.MethodPatch, "/v1/orgs/rocket-labs/members/"+user, "acme", tok, map[string]any{
				"role": "admin",
			})
			switch r.Code {
			case http.StatusOK:
				succeeded.Add(1)
			case http.StatusConflict:
				blocked.Add(1)
			default:
				t.Errorf("unexpected status %d for %s: %s", r.Code, user, r.Body.String())
			}
		}(tc.user, tc.tok)
	}
	wg.Wait()
	if succeeded.Load() != 1 || blocked.Load() != 1 {
		t.Fatalf("concurrent last-owner race violated: succeeded=%d blocked=%d (want 1, 1)", succeeded.Load(), blocked.Load())
	}

	// Identify whichever user is still owner.
	ownerTok := aliceTok
	ownerID := alice.ID
	ctx := tenant.WithTenant(context.Background(), "acme")
	if m, err := svc.store.GetOrgMembership(ctx, "acme", org.ID, alice.ID); err == nil && m.Role != RoleOwner {
		ownerTok = bobTok
		bobP, _ := svc.store.GetPrincipalByUsername(ctx, "acme", "bob")
		ownerID = bobP.ID
	}
	_ = carolTok

	// Delete org: missing or wrong confirm_org_slug -> 400 confirmation_mismatch.
	rec = doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/rocket-labs", "acme", ownerTok, map[string]any{
		"confirm_org_slug": "wrong-slug",
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "confirmation_mismatch") {
		t.Fatalf("expected 400 confirmation_mismatch, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/rocket-labs", "acme", ownerTok, map[string]any{})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "confirmation_mismatch") {
		t.Fatalf("expected 400 confirmation_mismatch for empty body, got %d: %s", rec.Code, rec.Body.String())
	}

	// Delete org with exact slug match -> 204 + auth.org.deleted event published.
	rec = doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/rocket-labs", "acme", ownerTok, map[string]any{
		"confirm_org_slug": "rocket-labs",
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/orgs/rocket-labs = %d: %s", rec.Code, rec.Body.String())
	}

	// Org is gone.
	if rec := doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/rocket-labs", "acme", ownerTok, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}

	// auth.org.deleted event emitted with expected fields.
	ev, ok := pub.lastByType("auth.org.deleted")
	if !ok {
		t.Fatalf("expected auth.org.deleted event to be published")
	}
	if ev.Subject != "stravin.auth.acme.org.deleted" {
		t.Fatalf("unexpected subject %q", ev.Subject)
	}
	var payload map[string]any
	if err := json.Unmarshal(ev.Envelope.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["org_id"] != org.ID || payload["org_slug"] != "rocket-labs" || payload["deleted_by"] != ownerID {
		t.Fatalf("unexpected auth.org.deleted payload: %+v", payload)
	}
}

func TestEmailVerifiedOrgInvitations_FullFlowAndEdgeCases(t *testing.T) {
	currentNow := time.Date(2026, 11, 27, 16, 0, 0, 0, time.UTC)
	svc, handler, pub := newLifecycleTestHarness(t, func() time.Time { return currentNow })
	ctx := tenant.WithTenant(context.Background(), "acme")

	_, ownerTok := createUserAndSession(t, svc, "acme", "owner")
	bob, bobTok := createUserAndSession(t, svc, "acme", "bob")
	_, eveTok := createUserAndSession(t, svc, "acme", "eve")

	// Unverified user with matching email for testing email_verified enforcement.
	unverified, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username:      "unverified",
		Email:         "unverified@acme.dev",
		EmailVerified: false,
		Password:      "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatal(err)
	}
	unverifiedLogin, err := svc.LoginWithPassword(ctx, unverified.Username, "correct-horse-battery-staple", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Create org.
	rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs", "acme", ownerTok, map[string]any{
		"slug":         "orbital",
		"display_name": "Orbital Systems",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/orgs = %d: %s", rec.Code, rec.Body.String())
	}

	// 1. Invite Bob (case-insensitive email) as maintainer.
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/orbital/invitations", "acme", ownerTok, map[string]any{
		"email": "BOB@ACME.DEV",
		"role":  "maintainer",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST invite = %d: %s", rec.Code, rec.Body.String())
	}
	// Raw token & token_hash MUST NOT appear in HTTP response.
	if strings.Contains(rec.Body.String(), InvitationTokenPrefix) || strings.Contains(rec.Body.String(), "token_hash") {
		t.Fatalf("invitation response leaked token material: %s", rec.Body.String())
	}
	var createdInv OrgInvitation
	if err := json.Unmarshal(rec.Body.Bytes(), &createdInv); err != nil {
		t.Fatal(err)
	}
	if createdInv.Status != OrgInvitationStatusPending || createdInv.Email != "bob@acme.dev" || createdInv.Role != RoleMaintainer {
		t.Fatalf("unexpected invitation: %+v", createdInv)
	}

	// Bob MUST NOT be a member yet!
	if _, err := svc.store.GetOrgMembership(ctx, "acme", createdInv.OrgID, bob.ID); err == nil {
		t.Fatalf("invitee must NOT be added to org_memberships before accepting invitation")
	}

	// auth.org.invite_created event published with raw token.
	ev, ok := pub.lastByType("auth.org.invite_created")
	if !ok {
		t.Fatalf("expected auth.org.invite_created event")
	}
	var invPayload map[string]string
	if err := json.Unmarshal(ev.Envelope.Payload, &invPayload); err != nil {
		t.Fatal(err)
	}
	rawToken := invPayload["token"]
	if !strings.HasPrefix(rawToken, InvitationTokenPrefix) || invPayload["org_slug"] != "orbital" || invPayload["email"] != "bob@acme.dev" {
		t.Fatalf("unexpected invite event payload: %+v", invPayload)
	}

	// GET /v1/orgs/orbital/invitations returns pending invite without token.
	rec = doAuthJSONReq(t, handler, http.MethodGet, "/v1/orgs/orbital/invitations", "acme", ownerTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET invitations = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), rawToken) {
		t.Fatalf("GET invitations leaked raw token!")
	}

	// Non-matching user Eve CANNOT accept Bob's invitation -> 403.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/invitations/"+rawToken+"/accept", "acme", eveTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-matching user accepting invite, got %d: %s", rec.Code, rec.Body.String())
	}

	// Bob accepts -> 200 OK, becomes maintainer, invitation marked accepted.
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/invitations/"+rawToken+"/accept", "acme", bobTok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("bob accept invite = %d: %s", rec.Code, rec.Body.String())
	}
	var acceptRes AcceptOrgInvitationResult
	if err := json.Unmarshal(rec.Body.Bytes(), &acceptRes); err != nil {
		t.Fatal(err)
	}
	if acceptRes.Invitation.Status != OrgInvitationStatusAccepted || acceptRes.Membership.Role != RoleMaintainer {
		t.Fatalf("unexpected accept result: %+v", acceptRes)
	}

	// Replay of accepted token MUST be rejected with 410 Gone.
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/invitations/"+rawToken+"/accept", "acme", bobTok, nil); rec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone on token replay, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Unverified email rejected on accept -> 403.
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/orbital/invitations", "acme", ownerTok, map[string]any{
		"email": "unverified@acme.dev",
		"role":  "read",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite unverified = %d: %s", rec.Code, rec.Body.String())
	}
	ev, _ = pub.lastByType("auth.org.invite_created")
	_ = json.Unmarshal(ev.Envelope.Payload, &invPayload)
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/invitations/"+invPayload["token"]+"/accept", "acme", unverifiedLogin.SessionSecret, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unverified email accepting invite, got %d", rec.Code)
	}

	// 3. Revoked invitation rejected with 410 Gone.
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/orbital/invitations", "acme", ownerTok, map[string]any{
		"email": "eve@acme.dev",
		"role":  "write",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite eve = %d", rec.Code)
	}
	var eveInv OrgInvitation
	_ = json.Unmarshal(rec.Body.Bytes(), &eveInv)
	ev, _ = pub.lastByType("auth.org.invite_created")
	_ = json.Unmarshal(ev.Envelope.Payload, &invPayload)
	eveToken := invPayload["token"]

	if rec := doAuthJSONReq(t, handler, http.MethodDelete, "/v1/orgs/orbital/invitations/"+eveInv.ID, "acme", ownerTok, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke invite = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/invitations/"+eveToken+"/accept", "acme", eveTok, nil); rec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for revoked invite, got %d", rec.Code)
	}

	// 4. Expired invitation (after 7-day TTL) rejected with 410 Gone.
	rec = doAuthJSONReq(t, handler, http.MethodPost, "/v1/orgs/orbital/invitations", "acme", ownerTok, map[string]any{
		"email": "eve@acme.dev",
		"role":  "write",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite eve #2 = %d", rec.Code)
	}
	ev, _ = pub.lastByType("auth.org.invite_created")
	_ = json.Unmarshal(ev.Envelope.Payload, &invPayload)
	expToken := invPayload["token"]

	currentNow = currentNow.Add(DefaultInvitationTTL + time.Minute)
	eveFreshLogin, err := svc.LoginWithPassword(ctx, "eve", "correct-horse-battery-staple", time.Hour)
	if err != nil {
		t.Fatalf("re-login eve after clock advance: %v", err)
	}
	if rec := doAuthJSONReq(t, handler, http.MethodPost, "/v1/invitations/"+expToken+"/accept", "acme", eveFreshLogin.SessionSecret, nil); rec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for expired invite, got %d: %s", rec.Code, rec.Body.String())
	}
}
