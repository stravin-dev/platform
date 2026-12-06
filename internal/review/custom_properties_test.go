package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

type recordingEventPublisher struct {
	mu     sync.Mutex
	events []publishedReviewEvent
}

type publishedReviewEvent struct {
	subject string
	env     events.Envelope
}

func (r *recordingEventPublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, publishedReviewEvent{subject: subject, env: env})
	return nil
}

func (r *recordingEventPublisher) snapshot() []publishedReviewEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]publishedReviewEvent, len(r.events))
	copy(cp, r.events)
	return cp
}

type mockRulesetImpactChecker struct {
	mu       sync.Mutex
	requests []RulesetImpactRequest
	respFn   func(req RulesetImpactRequest) (*RulesetImpactResponse, error)
}

func (m *mockRulesetImpactChecker) CheckRulesetImpact(_ context.Context, req RulesetImpactRequest) (*RulesetImpactResponse, error) {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	fn := m.respFn
	m.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return &RulesetImpactResponse{Allowed: true}, nil
}

func (m *mockRulesetImpactChecker) lastRequest() (RulesetImpactRequest, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.requests) == 0 {
		return RulesetImpactRequest{}, false
	}
	return m.requests[len(m.requests)-1], true
}

type recordingAuditRecorder struct {
	mu     sync.Mutex
	events []PolicyMutationAuditEvent
}

func (r *recordingAuditRecorder) RecordPolicyMutation(_ context.Context, evt PolicyMutationAuditEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, evt)
	return nil
}

func (r *recordingAuditRecorder) snapshot() []PolicyMutationAuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]PolicyMutationAuditEvent, len(r.events))
	copy(cp, r.events)
	return cp
}

type staticRepoRBACChecker struct {
	roles map[string]string // actorID + ":" + repoID -> role
}

func (c *staticRepoRBACChecker) CheckPermission(_ context.Context, _, actorID, repoID, minRole string) (bool, error) {
	role := c.roles[actorID+":"+repoID]
	return orgRoleRank(role) >= orgRoleRank(minRole), nil
}

func doReviewJSONReq(t *testing.T, h http.Handler, method, path, tenantID, actorID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode json body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if tenantID != "" {
		req.Header.Set(tenant.HeaderName, tenantID)
	}
	if actorID != "" {
		req.Header.Set("X-Stravin-Actor-ID", actorID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOrgPropertySchemaCRUDAndValidation(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("acme", "corp", false, map[string]string{
		"usr_owner":  "owner",
		"usr_admin":  "admin",
		"usr_member": "write",
	})
	authz.SetOrg("acme", "corp/eng", false, map[string]string{
		"usr_eng_admin": "admin",
	})

	svc := NewService(store, WithOrgAuthorizer(authz))
	h := NewHandler(svc)

	// Invalid editor_min_role (below admin) is rejected with 400.
	rec := doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "acme", "usr_admin", map[string]any{
		"name":            "compliance_tier",
		"allowed_values":  []string{"tier-1", "tier-2"},
		"required":        true,
		"editor_min_role": "maintainer",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for editor_min_role=maintainer, got %d: %s", rec.Code, rec.Body.String())
	}

	// Non-admin org member cannot create schema (403), even if spoofing role in body.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "acme", "usr_member", map[string]any{
		"name":            "compliance_tier",
		"allowed_values":  []string{"tier-1", "tier-2"},
		"required":        true,
		"editor_min_role": "admin",
		"role":            "owner", // spoofed client field must be ignored
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin member, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unauthenticated caller rejected with 401.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "acme", "", map[string]any{
		"name": "compliance_tier",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing actor, got %d: %s", rec.Code, rec.Body.String())
	}

	// Org admin creates schema on parent org corp.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "acme", "usr_admin", map[string]any{
		"name":            "compliance_tier",
		"allowed_values":  []string{"tier-1", "tier-2", "tier-1"},
		"required":        true,
		"editor_min_role": "admin",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating property schema, got %d: %s", rec.Code, rec.Body.String())
	}
	var created OrgPropertyDefinition
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created def: %v", err)
	}
	if created.Name != "compliance_tier" || !created.Required || created.EditorMinRole != "admin" {
		t.Fatalf("unexpected created def: %+v", created)
	}
	if len(created.AllowedValues) != 2 || created.AllowedValues[0] != "tier-1" || created.AllowedValues[1] != "tier-2" {
		t.Fatalf("expected deduplicated allowed_values, got %v", created.AllowedValues)
	}

	// Duplicate property on same org -> 409.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "acme", "usr_admin", map[string]any{
		"name": "compliance_tier",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate property, got %d: %s", rec.Code, rec.Body.String())
	}

	// Child org cannot shadow parent org property -> 409.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/"+url.PathEscape("corp/eng")+"/properties", "acme", "usr_eng_admin", map[string]any{
		"name": "compliance_tier",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when child org tries to shadow parent property, got %d: %s", rec.Code, rec.Body.String())
	}

	// Child org can create its own non-conflicting property.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/"+url.PathEscape("corp/eng")+"/properties", "acme", "usr_eng_admin", map[string]any{
		"name":           "service_group",
		"allowed_values": []string{"payments", "platform"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for child org property, got %d: %s", rec.Code, rec.Body.String())
	}

	// List with include_ancestors=true returns both parent and child schemas.
	rec = doReviewJSONReq(t, h, http.MethodGet, "/v1/orgs/"+url.PathEscape("corp/eng")+"/properties?include_ancestors=true", "acme", "usr_eng_admin", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing properties, got %d: %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Properties []*OrgPropertyDefinition `json:"properties"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Properties) != 2 {
		t.Fatalf("expected 2 properties with include_ancestors=true, got %d", len(listResp.Properties))
	}

	// Owner-only property cannot be modified or deleted by org admin.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "acme", "usr_owner", map[string]any{
		"name":            "sox_scope",
		"allowed_values":  []string{"in-scope", "out-of-scope"},
		"required":        true,
		"editor_min_role": "owner",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for owner-only property, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodPatch, "/v1/orgs/corp/properties/sox_scope", "acme", "usr_admin", map[string]any{
		"required": false,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when admin updates owner-only property, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodDelete, "/v1/orgs/corp/properties/sox_scope", "acme", "usr_admin", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when admin deletes owner-only property, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodDelete, "/v1/orgs/corp/properties/sox_scope", "acme", "usr_owner", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when owner deletes owner-only property, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRepoCustomPropertiesRBACNegativeAndSchemaValidation(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("acme", "corp", false, map[string]string{
		"usr_root_owner": "owner",
		"usr_root_admin": "admin",
	})
	authz.SetOrg("acme", "corp/eng", false, map[string]string{
		"usr_child_admin": "admin",
		"usr_child_owner": "owner",
	})

	pub := &recordingEventPublisher{}
	audit := &recordingAuditRecorder{}
	repoRBAC := &staticRepoRBACChecker{
		roles: map[string]string{
			"usr_repo_admin:corp/eng/api":  "admin",
			"usr_child_admin:corp/eng/api": "admin",
			"usr_root_admin:corp/eng/api":  "admin",
		},
	}

	svc := NewService(store,
		WithOrgAuthorizer(authz),
		WithEventPublisher(pub),
		WithPolicyAuditRecorder(audit),
	)
	h := NewHandler(svc, WithRBACChecker(repoRBAC))

	// Create repository under child org corp/eng.
	ctx := tenant.WithTenant(context.Background(), "acme")
	createdRepo, err := svc.CreateRepository(ctx, "corp/eng", "usr_child_admin", "", CreateRepositoryInput{Name: "api"})
	if err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	// Define parent org property (admin+) and parent owner-only property (owner), plus child org property.
	if _, err := svc.CreateOrgPropertyDefinition(ctx, "corp", "usr_root_admin", "", CreateOrgPropertyDefinitionInput{
		Name:          "compliance_tier",
		AllowedValues: []string{"tier-1", "tier-2"},
		Required:      true,
		EditorMinRole: "admin",
	}); err != nil {
		t.Fatalf("CreateOrgPropertyDefinition parent: %v", err)
	}
	if _, err := svc.CreateOrgPropertyDefinition(ctx, "corp", "usr_root_owner", "", CreateOrgPropertyDefinitionInput{
		Name:          "sox_scope",
		AllowedValues: []string{"yes", "no"},
		Required:      false,
		EditorMinRole: "owner",
	}); err != nil {
		t.Fatalf("CreateOrgPropertyDefinition parent owner-only: %v", err)
	}
	if _, err := svc.CreateOrgPropertyDefinition(ctx, "corp/eng", "usr_child_admin", "", CreateOrgPropertyDefinitionInput{
		Name:          "service_group",
		AllowedValues: []string{"payments", "core"},
		Required:      false,
		EditorMinRole: "admin",
	}); err != nil {
		t.Fatalf("CreateOrgPropertyDefinition child: %v", err)
	}

	propsURL := "/v1/orgs/" + url.PathEscape("corp/eng") + "/repos/api/properties"

	// 1. NEGATIVE SECURITY: Repo admin (no org admin role) MUST be rejected with 403 for both parent and child properties.
	rec := doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_repo_admin", map[string]any{
		"properties": map[string]any{"compliance_tier": "tier-1"},
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("repo admin MUST get 403 on parent property, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_repo_admin", map[string]any{
		"properties": map[string]any{"service_group": "payments"},
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("repo admin MUST get 403 on child org property, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. NEGATIVE SECURITY: Child-org admin AND child-org owner MUST be rejected with 403 on parent-org property.
	for _, actor := range []string{"usr_child_admin", "usr_child_owner"} {
		rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", actor, map[string]any{
			"properties": map[string]any{"compliance_tier": "tier-1"},
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s MUST get 403 on parent-org property, got %d: %s", actor, rec.Code, rec.Body.String())
		}
	}

	// 3. Child-org admin CAN update child-org property.
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_child_admin", map[string]any{
		"properties": map[string]any{"service_group": "payments"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("child-org admin should succeed on child-org property, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Schema validation: disallowed value -> 400; unknown property -> 400.
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_root_admin", map[string]any{
		"properties": map[string]any{"compliance_tier": "tier-999"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed value, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_root_admin", map[string]any{
		"properties": map[string]any{"undeclared_prop": "foo"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown property, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Parent-org admin CAN set parent-org property (editor_min_role=admin), NOT owner-only property.
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_root_admin", map[string]any{
		"properties": map[string]any{"sox_scope": "yes"},
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("parent admin MUST get 403 on owner-only property, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_root_admin", map[string]any{
		"properties": map[string]any{"compliance_tier": "tier-1"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("parent admin should succeed on parent property, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Required property cannot be cleared via PATCH (null or "") or omitted via PUT.
	rec = doReviewJSONReq(t, h, http.MethodPatch, propsURL, "acme", "usr_root_admin", map[string]any{
		"properties": map[string]any{"compliance_tier": nil},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 clearing required property, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReviewJSONReq(t, h, http.MethodPut, propsURL, "acme", "usr_root_admin", map[string]any{
		"properties": map[string]any{"service_group": "core"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 omitting required property on PUT, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Verify review.repo.properties_changed event and Phase 3 audit hook fired.
	evts := pub.snapshot()
	if len(evts) != 2 {
		t.Fatalf("expected 2 repo.properties_changed events, got %d", len(evts))
	}
	lastEvt := evts[len(evts)-1]
	wantSubject := "stravin.review.acme." + createdRepo.ID + ".repo.properties_changed"
	if lastEvt.subject != wantSubject || lastEvt.env.EventType != EventRepoPropertiesChanged {
		t.Fatalf("unexpected event subject=%q type=%q, want %q / %q", lastEvt.subject, lastEvt.env.EventType, wantSubject, EventRepoPropertiesChanged)
	}
	var payload RepoPropertiesChangedEvent
	if err := json.Unmarshal(lastEvt.env.Payload, &payload); err != nil {
		t.Fatalf("decode event payload: %v", err)
	}
	if payload.After["compliance_tier"] != "tier-1" || payload.After["service_group"] != "payments" {
		t.Fatalf("unexpected event payload: %+v", payload)
	}

	auditEvts := audit.snapshot()
	if len(auditEvts) != 2 || auditEvts[1].MutationKind != PolicyMutationPropertyChange {
		t.Fatalf("expected 2 property_change audit events, got %+v", auditEvts)
	}

	// 8. Verify GET returns current properties.
	rec = doReviewJSONReq(t, h, http.MethodGet, propsURL, "acme", "usr_repo_admin", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 GET properties, got %d: %s", rec.Code, rec.Body.String())
	}
	var getResp struct {
		Properties map[string]string `json:"properties"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("decode GET properties: %v", err)
	}
	if getResp.Properties["compliance_tier"] != "tier-1" || getResp.Properties["service_group"] != "payments" {
		t.Fatalf("unexpected GET properties: %+v", getResp.Properties)
	}
}

func TestPolicyRelevantMutationImpactSeamRejects403PolicyScopeRequired(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("acme", "corp", false, map[string]string{"usr_admin": "admin"})
	authz.SetOrg("acme", "corp/eng", false, map[string]string{"usr_admin": "admin"})
	authz.SetOrg("acme", "corp/other", false, map[string]string{"usr_admin": "admin"})

	dropped := []DroppedRuleset{
		{
			RulesetID:   "rs_parent_prod",
			Name:        "Corp Production Guard",
			ScopeType:   "org",
			ScopeID:     "org_corp",
			ScopePath:   "corp",
			Enforcement: "active",
		},
	}

	denyImpact := true
	impactMock := &mockRulesetImpactChecker{
		respFn: func(req RulesetImpactRequest) (*RulesetImpactResponse, error) {
			if denyImpact {
				return &RulesetImpactResponse{
					Allowed:          false,
					Code:             "POLICY_SCOPE_REQUIRED",
					Reason:           "mutation drops ancestor ruleset rs_parent_prod",
					BeforeRulesetIDs: []string{"rs_parent_prod"},
					AfterRulesetIDs:  []string{},
					DroppedRulesets:  dropped,
				}, nil
			}
			return &RulesetImpactResponse{
				Allowed:          true,
				BeforeRulesetIDs: []string{"rs_parent_prod"},
				AfterRulesetIDs:  []string{"rs_parent_prod"},
			}, nil
		},
	}
	pub := &recordingEventPublisher{}
	audit := &recordingAuditRecorder{}
	routeMap := NewMemoryRouteMapPublisher()

	svc := NewService(store,
		WithOrgAuthorizer(authz),
		WithRulesetImpactChecker(impactMock),
		WithPolicyAuditRecorder(audit),
		WithEventPublisher(pub),
		WithRouteMapPublisher(routeMap),
	)
	h := NewHandler(svc)

	ctx := tenant.WithTenant(context.Background(), "acme")
	if _, err := svc.CreateRepository(ctx, "corp/eng", "usr_admin", "", CreateRepositoryInput{
		Name:          "payments",
		DefaultBranch: "main",
	}); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if _, err := svc.CreateOrgPropertyDefinition(ctx, "corp", "usr_admin", "", CreateOrgPropertyDefinitionInput{
		Name:          "tier",
		AllowedValues: []string{"prod", "dev"},
	}); err != nil {
		t.Fatalf("CreateOrgPropertyDefinition: %v", err)
	}

	assert403PolicyScopeRequired := func(t *testing.T, rec *httptest.ResponseRecorder, wantKind PolicyMutationKind) {
		t.Helper()
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403, got %d: %s", wantKind, rec.Code, rec.Body.String())
		}
		var body struct {
			Code            string           `json:"code"`
			Error           string           `json:"error"`
			DroppedRulesets []DroppedRuleset `json:"dropped_rulesets"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: decode error body: %v", wantKind, err)
		}
		if body.Code != "POLICY_SCOPE_REQUIRED" {
			t.Fatalf("%s: expected code=POLICY_SCOPE_REQUIRED, got %q", wantKind, body.Code)
		}
		if len(body.DroppedRulesets) != 1 || body.DroppedRulesets[0].RulesetID != "rs_parent_prod" {
			t.Fatalf("%s: expected dropped_rulesets, got %+v", wantKind, body.DroppedRulesets)
		}
		last, ok := impactMock.lastRequest()
		if !ok || last.MutationKind != wantKind {
			t.Fatalf("%s: expected impact check kind %q, got %+v", wantKind, wantKind, last)
		}
	}

	engPath := url.PathEscape("corp/eng")

	// 1. Repo rename blocked with 403 POLICY_SCOPE_REQUIRED.
	rec := doReviewJSONReq(t, h, http.MethodPatch, "/v1/orgs/"+engPath+"/repos/payments", "acme", "usr_admin", map[string]any{
		"name": "payments-renamed",
	})
	assert403PolicyScopeRequired(t, rec, PolicyMutationRepoRename)
	if _, err := svc.GetRepository(ctx, "corp/eng", "payments"); err != nil {
		t.Fatalf("repo should remain at original name after denied rename: %v", err)
	}

	// 2. Default-branch change blocked with 403 POLICY_SCOPE_REQUIRED.
	rec = doReviewJSONReq(t, h, http.MethodPatch, "/v1/orgs/"+engPath+"/repos/payments", "acme", "usr_admin", map[string]any{
		"default_branch": "develop",
	})
	assert403PolicyScopeRequired(t, rec, PolicyMutationDefaultBranchChange)
	r, err := svc.GetRepository(ctx, "corp/eng", "payments")
	if err != nil || r.DefaultBranch != "main" {
		t.Fatalf("default_branch should remain main after denied change, got %+v (err=%v)", r, err)
	}

	// 3. Repo move blocked with 403 POLICY_SCOPE_REQUIRED.
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/"+engPath+"/repos/payments/move", "acme", "usr_admin", map[string]any{
		"destination_org": "corp/other",
	})
	assert403PolicyScopeRequired(t, rec, PolicyMutationRepoMove)
	if _, err := svc.GetRepository(ctx, "corp/eng", "payments"); err != nil {
		t.Fatalf("repo should remain in corp/eng after denied move: %v", err)
	}

	// 4. Property value update blocked with 403 POLICY_SCOPE_REQUIRED (and no event emitted).
	rec = doReviewJSONReq(t, h, http.MethodPatch, "/v1/orgs/"+engPath+"/repos/payments/properties", "acme", "usr_admin", map[string]any{
		"properties": map[string]any{"tier": "dev"},
	})
	assert403PolicyScopeRequired(t, rec, PolicyMutationPropertyChange)
	if len(pub.snapshot()) != 0 {
		t.Fatalf("expected 0 events emitted on denied property change, got %d", len(pub.snapshot()))
	}

	// 5. Org move blocked with ErrPolicyScopeRequired.
	_, err = svc.MoveOrgReposWithActor(ctx, "acme", "corp/eng", "corp/other", "usr_admin")
	if !errors.Is(err, ErrPolicyScopeRequired) {
		t.Fatalf("expected ErrPolicyScopeRequired on denied org move, got %v", err)
	}
	if last, _ := impactMock.lastRequest(); last.MutationKind != PolicyMutationOrgMove {
		t.Fatalf("expected org_moved impact request, got %+v", last)
	}

	// Flip mock Gate to allow and verify move + audit hook succeed.
	denyImpact = false
	rec = doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/"+engPath+"/repos/payments/move", "acme", "usr_admin", map[string]any{
		"destination_org": "corp/other",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on allowed repo move, got %d: %s", rec.Code, rec.Body.String())
	}
	movedRepo, err := svc.GetRepository(ctx, "corp/other", "payments")
	if err != nil || movedRepo.FullName != "corp/other/payments" {
		t.Fatalf("expected repo moved to corp/other/payments, got %+v (err=%v)", movedRepo, err)
	}
	if auditEvts := audit.snapshot(); len(auditEvts) != 1 || auditEvts[0].MutationKind != PolicyMutationRepoMove {
		t.Fatalf("expected 1 repo_moved audit event, got %+v", auditEvts)
	}
}

func TestHTTPRulesetImpactClient(t *testing.T) {
	t.Parallel()

	var statusToReturn int
	var respBody any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/rulesets/impact" {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		if r.Header.Get(tenant.HeaderName) != "acme" || r.Header.Get(rbac.ActorHeaderName) != "usr_alice" {
			http.Error(w, "missing headers", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusToReturn)
		if respBody != nil {
			_ = json.NewEncoder(w).Encode(respBody)
		}
	}))
	defer srv.Close()

	client := NewHTTPRulesetImpactClient(srv.URL, srv.Client())
	req := RulesetImpactRequest{
		TenantID:     "acme",
		RepoID:       "repo_1",
		MutationKind: PolicyMutationRepoRename,
		ActorID:      "usr_alice",
	}

	// 404 (Phase 2 endpoint not yet deployed) -> allowed in Phase 1 stub mode.
	statusToReturn = http.StatusNotFound
	respBody = nil
	res, err := client.CheckRulesetImpact(context.Background(), req)
	if err != nil || !res.Allowed {
		t.Fatalf("expected 404 fallback to allow, got (%+v, %v)", res, err)
	}

	// 403 Forbidden -> Allowed=false with POLICY_SCOPE_REQUIRED.
	statusToReturn = http.StatusForbidden
	respBody = RulesetImpactResponse{
		Allowed: false,
		Code:    "POLICY_SCOPE_REQUIRED",
		Reason:  "drops ancestor ruleset",
		DroppedRulesets: []DroppedRuleset{
			{RulesetID: "rs_1", ScopeType: "org", ScopeID: "org_corp"},
		},
	}
	res, err = client.CheckRulesetImpact(context.Background(), req)
	if err != nil || res.Allowed || res.Code != "POLICY_SCOPE_REQUIRED" || len(res.DroppedRulesets) != 1 {
		t.Fatalf("expected 403 denial verdict, got (%+v, %v)", res, err)
	}

	// 200 OK -> Allowed=true with ruleset IDs.
	statusToReturn = http.StatusOK
	respBody = RulesetImpactResponse{
		Allowed:          true,
		BeforeRulesetIDs: []string{"rs_1"},
		AfterRulesetIDs:  []string{"rs_1"},
	}
	res, err = client.CheckRulesetImpact(context.Background(), req)
	if err != nil || !res.Allowed || len(res.BeforeRulesetIDs) != 1 {
		t.Fatalf("expected 200 allow verdict, got (%+v, %v)", res, err)
	}

	// 500 Internal Server Error -> fails closed.
	statusToReturn = http.StatusInternalServerError
	respBody = nil
	if _, err := client.CheckRulesetImpact(context.Background(), req); err == nil {
		t.Fatalf("expected 500 to fail closed with error")
	}
}

func TestOrgCustomPropertiesCrossTenantIsolation(t *testing.T) {
	t.Parallel()

	store := NewMemoryStore()
	authz := NewInMemoryOrgAuthorizer()
	authz.SetOrg("tenant-a", "corp", false, map[string]string{"usr_a": "admin"})
	authz.SetOrg("tenant-b", "corp", false, map[string]string{"usr_b": "admin"})

	svc := NewService(store, WithOrgAuthorizer(authz))
	h := NewHandler(svc)

	// Tenant A defines a property and creates a repo.
	rec := doReviewJSONReq(t, h, http.MethodPost, "/v1/orgs/corp/properties", "tenant-a", "usr_a", map[string]any{
		"name":           "data_class",
		"allowed_values": []string{"public", "restricted"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("tenant-a create property failed: %d %s", rec.Code, rec.Body.String())
	}
	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	if _, err := svc.CreateRepository(ctxA, "corp", "usr_a", "", CreateRepositoryInput{Name: "ledger"}); err != nil {
		t.Fatalf("CreateRepository tenant-a: %v", err)
	}

	// Tenant B cannot see, update, or delete Tenant A's property schema.
	rec = doReviewJSONReq(t, h, http.MethodGet, "/v1/orgs/corp/properties/data_class", "tenant-b", "usr_b", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("tenant-b should get 404 reading tenant-a schema, got %d", rec.Code)
	}
	rec = doReviewJSONReq(t, h, http.MethodDelete, "/v1/orgs/corp/properties/data_class", "tenant-b", "usr_b", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("tenant-b should get 404 deleting tenant-a schema, got %d", rec.Code)
	}
	rec = doReviewJSONReq(t, h, http.MethodPatch, "/v1/orgs/corp/repos/ledger/properties", "tenant-b", "usr_b", map[string]any{
		"properties": map[string]any{"data_class": "public"},
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("tenant-b should get 404 updating tenant-a repo properties, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify Tenant A's schema is still intact.
	rec = doReviewJSONReq(t, h, http.MethodGet, "/v1/orgs/corp/properties/data_class", "tenant-a", "usr_a", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "data_class") {
		t.Fatalf("tenant-a schema should remain intact, got %d: %s", rec.Code, rec.Body.String())
	}
}
