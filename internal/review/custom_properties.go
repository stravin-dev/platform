package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	maxPropertyNameLen     = 64
	maxPropertyValueLen    = 128
	maxAllowedValuesCount  = 100
	maxImpactRespBytes     = 1 << 20
	codePolicyScopeRequire = "POLICY_SCOPE_REQUIRED"
)

var rePropertyName = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

// OrgPropertyDefinition defines a governed organization-owned repository custom property schema (ADR-0007 §1.3).
type OrgPropertyDefinition struct {
	ID            string    `json:"id"`
	TenantID      string    `json:"tenant_id"`
	OrgID         string    `json:"org_id"`
	OrgPath       string    `json:"org_path,omitempty"`
	Name          string    `json:"name"`
	AllowedValues []string  `json:"allowed_values"`
	Required      bool      `json:"required"`
	EditorMinRole string    `json:"editor_min_role"` // "admin" or "owner"
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CreateOrgPropertyDefinitionInput carries fields for POST /v1/orgs/{org}/properties.
type CreateOrgPropertyDefinitionInput struct {
	Name          string   `json:"name"`
	AllowedValues []string `json:"allowed_values,omitempty"`
	Required      bool     `json:"required,omitempty"`
	EditorMinRole string   `json:"editor_min_role,omitempty"`
}

// UpdateOrgPropertyDefinitionInput carries partial-update fields for PATCH /v1/orgs/{org}/properties/{name}.
type UpdateOrgPropertyDefinitionInput struct {
	AllowedValues *[]string `json:"allowed_values,omitempty"`
	Required      *bool     `json:"required,omitempty"`
	EditorMinRole *string   `json:"editor_min_role,omitempty"`
}

// UpdateRepoCustomPropertiesInput carries property mutations for PATCH/PUT /v1/orgs/{org}/repos/{repo}/properties.
// Pointer values distinguish explicit deletion (nil or "") from setting a value.
type UpdateRepoCustomPropertiesInput struct {
	Properties map[string]*string `json:"properties"`
	Replace    bool               `json:"-"`
}

// RepoPropertiesChangedEvent is the payload emitted on review.repo.properties_changed (ADR-0007 §1.3).
type RepoPropertiesChangedEvent struct {
	TenantID    string            `json:"tenant_id"`
	RepoID      string            `json:"repo_id"`
	OwnerSlug   string            `json:"owner_slug"`
	RepoName    string            `json:"repo_name"`
	ActorID     string            `json:"actor_id"`
	Before      map[string]string `json:"before"`
	After       map[string]string `json:"after"`
	ChangedKeys []string          `json:"changed_keys"`
	OccurredAt  time.Time         `json:"occurred_at"`
}

// PolicyMutationKind classifies policy-relevant mutations guarded by Gate POST /v1/rulesets/impact (ADR-0007 §1.3).
type PolicyMutationKind string

const (
	PolicyMutationRepoRename          PolicyMutationKind = "repo_renamed"
	PolicyMutationRepoMove            PolicyMutationKind = "repo_moved"
	PolicyMutationOrgMove             PolicyMutationKind = "org_moved"
	PolicyMutationDefaultBranchChange PolicyMutationKind = "default_branch_changed"
	PolicyMutationPropertyChange      PolicyMutationKind = "property_change"
)

// RulesetImpactRequest is sent to Gate POST /v1/rulesets/impact before committing a policy-relevant mutation.
type RulesetImpactRequest struct {
	TenantID         string             `json:"tenant_id"`
	RepoID           string             `json:"repo_id,omitempty"`
	OrgPath          string             `json:"org_path,omitempty"`
	MutationKind     PolicyMutationKind `json:"mutation_kind"`
	ActorID          string             `json:"actor_id"`
	OldFullName      string             `json:"old_full_name,omitempty"`
	NewFullName      string             `json:"new_full_name,omitempty"`
	OldOrgPath       string             `json:"old_org_path,omitempty"`
	NewOrgPath       string             `json:"new_org_path,omitempty"`
	OldDefaultBranch string             `json:"old_default_branch,omitempty"`
	NewDefaultBranch string             `json:"new_default_branch,omitempty"`
	BeforeProperties map[string]string  `json:"before_properties,omitempty"`
	AfterProperties  map[string]string  `json:"after_properties,omitempty"`
}

// DroppedRuleset identifies an active or evaluate ancestor ruleset that would stop applying after a mutation.
type DroppedRuleset struct {
	RulesetID   string `json:"ruleset_id"`
	Name        string `json:"name,omitempty"`
	ScopeType   string `json:"scope_type"`
	ScopeID     string `json:"scope_id"`
	ScopePath   string `json:"scope_path,omitempty"`
	Enforcement string `json:"enforcement,omitempty"`
}

// RulesetImpactResponse is the verdict returned by Gate POST /v1/rulesets/impact.
type RulesetImpactResponse struct {
	Allowed          bool             `json:"allowed"`
	Code             string           `json:"code,omitempty"`
	Reason           string           `json:"reason,omitempty"`
	BeforeRulesetIDs []string         `json:"before_ruleset_ids,omitempty"`
	AfterRulesetIDs  []string         `json:"after_ruleset_ids,omitempty"`
	DroppedRulesets  []DroppedRuleset `json:"dropped_rulesets,omitempty"`
}

// PolicyScopeRequiredError is returned when Gate denies a policy-relevant mutation because it would
// drop an ancestor ruleset without caller admin authority on that scope (403 POLICY_SCOPE_REQUIRED).
type PolicyScopeRequiredError struct {
	Code            string           `json:"code"`
	Reason          string           `json:"reason"`
	DroppedRulesets []DroppedRuleset `json:"dropped_rulesets,omitempty"`
}

func (e *PolicyScopeRequiredError) Error() string {
	if e == nil {
		return ErrPolicyScopeRequired.Error()
	}
	if strings.TrimSpace(e.Reason) != "" {
		return fmt.Sprintf("%s: %s", codePolicyScopeRequire, e.Reason)
	}
	return fmt.Sprintf("%s: %s", codePolicyScopeRequire, ErrPolicyScopeRequired.Error())
}

func (e *PolicyScopeRequiredError) Unwrap() error {
	return ErrPolicyScopeRequired
}

// RulesetImpactChecker evaluates whether a policy-relevant mutation would drop any ancestor ruleset
// without caller admin authority on that scope (ADR-0007 §1.3).
type RulesetImpactChecker interface {
	CheckRulesetImpact(ctx context.Context, req RulesetImpactRequest) (*RulesetImpactResponse, error)
}

// AllowAllRulesetImpactChecker is the Phase 1 stub that allows all mutations until Gate's Phase 2
// POST /v1/rulesets/impact endpoint lands.
type AllowAllRulesetImpactChecker struct{}

// CheckRulesetImpact always allows the mutation in Phase 1 stub mode.
func (AllowAllRulesetImpactChecker) CheckRulesetImpact(_ context.Context, _ RulesetImpactRequest) (*RulesetImpactResponse, error) {
	return &RulesetImpactResponse{Allowed: true}, nil
}

// HTTPRulesetImpactClient calls Gate's POST /v1/rulesets/impact endpoint.
// While allowUnimplemented is true (Phase 1 default), 404/501 responses from Gate are treated as allowed.
type HTTPRulesetImpactClient struct {
	baseURL            string
	client             *http.Client
	allowUnimplemented bool
}

// NewHTTPRulesetImpactClient constructs a Gate ruleset impact HTTP client.
func NewHTTPRulesetImpactClient(baseURL string, client *http.Client) *HTTPRulesetImpactClient {
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	return &HTTPRulesetImpactClient{
		baseURL:            strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:             client,
		allowUnimplemented: true,
	}
}

// CheckRulesetImpact posts req to {baseURL}/v1/rulesets/impact and parses the verdict.
func (c *HTTPRulesetImpactClient) CheckRulesetImpact(ctx context.Context, req RulesetImpactRequest) (*RulesetImpactResponse, error) {
	if c == nil || c.baseURL == "" {
		return &RulesetImpactResponse{Allowed: true}, nil
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal ruleset impact request: %w", err)
	}
	endpoint := c.baseURL + "/v1/rulesets/impact"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload)) //nolint:gosec // G704: operator-configured stravin-gate URL
	if err != nil {
		return nil, fmt.Errorf("build ruleset impact request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if tid := strings.TrimSpace(req.TenantID); tid != "" {
		httpReq.Header.Set(tenant.HeaderName, tid)
	}
	if actor := strings.TrimSpace(req.ActorID); actor != "" {
		httpReq.Header.Set(rbac.ActorHeaderName, actor)
	}
	telemetry.InjectHTTP(ctx, httpReq)

	resp, err := c.client.Do(httpReq) //nolint:gosec // operator-configured stravin-gate endpoint
	if err != nil {
		return nil, fmt.Errorf("call stravin-gate ruleset impact: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImpactRespBytes))
	if err != nil {
		return nil, fmt.Errorf("read stravin-gate ruleset impact response: %w", err)
	}

	if c.allowUnimplemented && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented) {
		return &RulesetImpactResponse{Allowed: true}, nil
	}
	if resp.StatusCode == http.StatusForbidden {
		var out RulesetImpactResponse
		_ = json.Unmarshal(body, &out)
		out.Allowed = false
		if strings.TrimSpace(out.Code) == "" {
			out.Code = codePolicyScopeRequire
		}
		return &out, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("stravin-gate ruleset impact returned HTTP %d", resp.StatusCode)
	}
	var out RulesetImpactResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode stravin-gate ruleset impact response: %w", err)
	}
	return &out, nil
}

// PolicyMutationAuditEvent records a policy-relevant configuration mutation for Phase 3 chained audit logging (ADR-0007 §1.3).
type PolicyMutationAuditEvent struct {
	EventID          string             `json:"event_id"`
	TenantID         string             `json:"tenant_id"`
	RepoID           string             `json:"repo_id,omitempty"`
	OrgPath          string             `json:"org_path,omitempty"`
	MutationKind     PolicyMutationKind `json:"mutation_kind"`
	ActorID          string             `json:"actor_id"`
	BeforeRulesetIDs []string           `json:"before_ruleset_ids,omitempty"`
	AfterRulesetIDs  []string           `json:"after_ruleset_ids,omitempty"`
	Metadata         map[string]any     `json:"metadata,omitempty"`
	OccurredAt       time.Time          `json:"occurred_at"`
}

// PolicyAuditRecorder is the Phase 3 seam for recording policy-relevant configuration mutations.
type PolicyAuditRecorder interface {
	RecordPolicyMutation(ctx context.Context, evt PolicyMutationAuditEvent) error
}

// NoopPolicyAuditRecorder is the default no-op recorder until Phase 3 chained audit lands.
type NoopPolicyAuditRecorder struct{}

// RecordPolicyMutation is a no-op.
func (NoopPolicyAuditRecorder) RecordPolicyMutation(_ context.Context, _ PolicyMutationAuditEvent) error {
	return nil
}

// ValidatePropertyName validates and canonicalizes a custom property name.
func ValidatePropertyName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" || len(name) > maxPropertyNameLen || !rePropertyName.MatchString(name) {
		return "", fmt.Errorf("%w: invalid property name %q (must match ^[a-z][a-z0-9._-]{0,63}$)", ErrInvalidArgument, raw)
	}
	return name, nil
}

// ValidatePropertyEditorMinRole ensures editor_min_role is strictly "admin" or "owner" (default "admin").
func ValidatePropertyEditorMinRole(raw string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if role == "" {
		return "admin", nil
	}
	if role != "admin" && role != "owner" {
		return "", fmt.Errorf("%w: editor_min_role must be \"admin\" or \"owner\", got %q", ErrInvalidArgument, raw)
	}
	return role, nil
}

// NormalizeAllowedValues trims, validates, and deduplicates allowed property values while preserving order.
func NormalizeAllowedValues(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	if len(raw) > maxAllowedValuesCount {
		return nil, fmt.Errorf("%w: allowed_values exceeds maximum of %d entries", ErrInvalidArgument, maxAllowedValuesCount)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: allowed_values must not contain empty values", ErrInvalidArgument)
		}
		if utf8.RuneCountInString(trimmed) > maxPropertyValueLen {
			return nil, fmt.Errorf("%w: allowed value %q exceeds %d characters", ErrInvalidArgument, trimmed, maxPropertyValueLen)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

func cloneOrgPropertyDefinition(def *OrgPropertyDefinition) *OrgPropertyDefinition {
	if def == nil {
		return nil
	}
	cp := *def
	if def.AllowedValues != nil {
		cp.AllowedValues = append([]string(nil), def.AllowedValues...)
	} else {
		cp.AllowedValues = []string{}
	}
	return &cp
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func orgRoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "read":
		return 1
	case "write":
		return 2
	case "maintainer":
		return 3
	case "admin":
		return 4
	case "owner":
		return 5
	default:
		return 0
	}
}

func orgAncestryPaths(orgPath string) []string {
	clean := strings.Trim(strings.ToLower(strings.TrimSpace(orgPath)), "/")
	if clean == "" {
		return nil
	}
	parts := strings.Split(clean, "/")
	out := make([]string, 0, len(parts))
	for i := range parts {
		out = append(out, strings.Join(parts[:i+1], "/"))
	}
	return out
}

type orgHierarchyNode struct {
	OrgID         string
	OrgPath       string
	IsPersonal    bool
	DirectRole    string
	EffectiveRole string // max role across this org and its ancestors ONLY (never descendants or repo bindings)
}

func (s *Service) resolveOrgHierarchy(ctx context.Context, tenantID, orgPath, callerPrincipalID, bearerToken string) ([]orgHierarchyNode, error) {
	if s.orgAuthorizer == nil {
		return nil, ErrForbidden
	}
	paths := orgAncestryPaths(orgPath)
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: invalid org path %q", ErrInvalidArgument, orgPath)
	}

	// Resolve leaf org first so we fail fast on nonexistent orgs and obtain authoritative ancestor_ids.
	leafPath := paths[len(paths)-1]
	leafAccess, err := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, leafPath, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}

	nodes := make([]orgHierarchyNode, len(paths))
	nodes[len(paths)-1] = orgHierarchyNode{
		OrgID:      leafAccess.OrgID,
		OrgPath:    leafPath,
		IsPersonal: leafAccess.IsPersonal,
		DirectRole: strings.ToLower(strings.TrimSpace(leafAccess.CallerRole)),
	}

	for i := 0; i < len(paths)-1; i++ {
		p := paths[i]
		acc, accErr := s.orgAuthorizer.ResolveOrgAccess(ctx, tenantID, p, callerPrincipalID, bearerToken)
		if accErr != nil {
			// If caller cannot read parent org membership (403), caller has no role on that parent org,
			// but we still retain the parent's OrgID from leafAccess.AncestorIDs so ancestor schemas are enforced.
			if errors.Is(accErr, ErrForbidden) {
				ancID := ""
				if i < len(leafAccess.AncestorIDs) {
					ancID = leafAccess.AncestorIDs[i]
				}
				nodes[i] = orgHierarchyNode{
					OrgID:   ancID,
					OrgPath: p,
				}
				continue
			}
			return nil, accErr
		}
		nodes[i] = orgHierarchyNode{
			OrgID:      acc.OrgID,
			OrgPath:    p,
			IsPersonal: acc.IsPersonal,
			DirectRole: strings.ToLower(strings.TrimSpace(acc.CallerRole)),
		}
	}

	// Compute cumulative effective org role from root downward:
	// an ancestor's role inherits downward, never upward from descendants.
	maxRole := ""
	for i := range nodes {
		if orgRoleRank(nodes[i].DirectRole) > orgRoleRank(maxRole) {
			maxRole = nodes[i].DirectRole
		}
		nodes[i].EffectiveRole = maxRole
	}
	return nodes, nil
}

func collectHierarchyOrgIDs(nodes []orgHierarchyNode) []string {
	seen := make(map[string]struct{}, len(nodes))
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		oid := strings.TrimSpace(n.OrgID)
		if oid == "" {
			continue
		}
		if _, ok := seen[oid]; ok {
			continue
		}
		seen[oid] = struct{}{}
		ids = append(ids, oid)
	}
	return ids
}

func canEditOrgSchema(node orgHierarchyNode, minRole string) bool {
	reqRole := minRole
	if orgRoleRank(reqRole) < orgRoleRank("admin") {
		reqRole = "admin"
	}
	if node.IsPersonal {
		return node.EffectiveRole == "owner"
	}
	return orgRoleRank(node.EffectiveRole) >= orgRoleRank(reqRole)
}

// CreateOrgPropertyDefinition creates a governed custom-property schema owned by orgPath.
// Only admin/owner on orgPath or its ancestors may create schemas, and child orgs cannot shadow ancestor properties.
func (s *Service) CreateOrgPropertyDefinition(
	ctx context.Context,
	orgPath, callerPrincipalID, bearerToken string,
	in CreateOrgPropertyDefinitionInput,
) (*OrgPropertyDefinition, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgPath)
	if err != nil {
		return nil, err
	}
	name, err := ValidatePropertyName(in.Name)
	if err != nil {
		return nil, err
	}
	allowedValues, err := NormalizeAllowedValues(in.AllowedValues)
	if err != nil {
		return nil, err
	}
	editorMinRole, err := ValidatePropertyEditorMinRole(in.EditorMinRole)
	if err != nil {
		return nil, err
	}

	nodes, err := s.resolveOrgHierarchy(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	leaf := nodes[len(nodes)-1]
	if !canEditOrgSchema(leaf, editorMinRole) {
		return nil, ErrForbidden
	}

	// Prevent child orgs from shadowing a property already defined by an ancestor org.
	if len(nodes) > 1 {
		ancestorIDs := collectHierarchyOrgIDs(nodes[:len(nodes)-1])
		ancestorDefs, listErr := s.store.ListOrgPropertyDefinitions(ctx, tenantID, ancestorIDs)
		if listErr != nil {
			return nil, listErr
		}
		for _, ad := range ancestorDefs {
			if ad.Name == name {
				return nil, fmt.Errorf("%w: property %q is already defined by ancestor org %q", ErrConflict, name, ad.OrgID)
			}
		}
	}

	propID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	def := &OrgPropertyDefinition{
		ID:            propID,
		TenantID:      tenantID,
		OrgID:         leaf.OrgID,
		OrgPath:       leaf.OrgPath,
		Name:          name,
		AllowedValues: allowedValues,
		Required:      in.Required,
		EditorMinRole: editorMinRole,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.store.CreateOrgPropertyDefinition(ctx, def); err != nil {
		return nil, err
	}
	return cloneOrgPropertyDefinition(def), nil
}

// ListOrgPropertyDefinitions lists property definitions owned by orgPath (and optionally its ancestors).
func (s *Service) ListOrgPropertyDefinitions(
	ctx context.Context,
	orgPath, callerPrincipalID, bearerToken string,
	includeAncestors bool,
) ([]*OrgPropertyDefinition, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgPath)
	if err != nil {
		return nil, err
	}
	nodes, err := s.resolveOrgHierarchy(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	leaf := nodes[len(nodes)-1]
	if orgRoleRank(leaf.EffectiveRole) < orgRoleRank("read") {
		return nil, ErrForbidden
	}

	orgIDs := []string{leaf.OrgID}
	if includeAncestors {
		orgIDs = collectHierarchyOrgIDs(nodes)
	}
	defs, err := s.store.ListOrgPropertyDefinitions(ctx, tenantID, orgIDs)
	if err != nil {
		return nil, err
	}
	if defs == nil {
		return []*OrgPropertyDefinition{}, nil
	}
	return defs, nil
}

// GetOrgPropertyDefinition fetches a single property definition owned by orgPath.
func (s *Service) GetOrgPropertyDefinition(
	ctx context.Context,
	orgPath, propName, callerPrincipalID, bearerToken string,
) (*OrgPropertyDefinition, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgPath)
	if err != nil {
		return nil, err
	}
	name, err := ValidatePropertyName(propName)
	if err != nil {
		return nil, err
	}
	nodes, err := s.resolveOrgHierarchy(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	leaf := nodes[len(nodes)-1]
	if orgRoleRank(leaf.EffectiveRole) < orgRoleRank("read") {
		return nil, ErrForbidden
	}
	return s.store.GetOrgPropertyDefinition(ctx, tenantID, leaf.OrgID, name)
}

// UpdateOrgPropertyDefinition updates allowed_values, required, or editor_min_role for an org property schema.
func (s *Service) UpdateOrgPropertyDefinition(
	ctx context.Context,
	orgPath, propName, callerPrincipalID, bearerToken string,
	in UpdateOrgPropertyDefinitionInput,
) (*OrgPropertyDefinition, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgPath)
	if err != nil {
		return nil, err
	}
	name, err := ValidatePropertyName(propName)
	if err != nil {
		return nil, err
	}
	nodes, err := s.resolveOrgHierarchy(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}
	leaf := nodes[len(nodes)-1]

	existing, err := s.store.GetOrgPropertyDefinition(ctx, tenantID, leaf.OrgID, name)
	if err != nil {
		return nil, err
	}
	if !canEditOrgSchema(leaf, existing.EditorMinRole) {
		return nil, ErrForbidden
	}

	updated := cloneOrgPropertyDefinition(existing)
	if in.AllowedValues != nil {
		vals, vErr := NormalizeAllowedValues(*in.AllowedValues)
		if vErr != nil {
			return nil, vErr
		}
		updated.AllowedValues = vals
	}
	if in.Required != nil {
		updated.Required = *in.Required
	}
	if in.EditorMinRole != nil {
		nextRole, rErr := ValidatePropertyEditorMinRole(*in.EditorMinRole)
		if rErr != nil {
			return nil, rErr
		}
		if !canEditOrgSchema(leaf, nextRole) {
			return nil, ErrForbidden
		}
		updated.EditorMinRole = nextRole
	}
	updated.UpdatedAt = s.now().UTC()

	if err := s.store.UpdateOrgPropertyDefinition(ctx, updated); err != nil {
		return nil, err
	}
	return cloneOrgPropertyDefinition(updated), nil
}

// DeleteOrgPropertyDefinition removes a custom-property schema from orgPath.
func (s *Service) DeleteOrgPropertyDefinition(
	ctx context.Context,
	orgPath, propName, callerPrincipalID, bearerToken string,
) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgPath)
	if err != nil {
		return err
	}
	name, err := ValidatePropertyName(propName)
	if err != nil {
		return err
	}
	nodes, err := s.resolveOrgHierarchy(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return err
	}
	leaf := nodes[len(nodes)-1]
	existing, err := s.store.GetOrgPropertyDefinition(ctx, tenantID, leaf.OrgID, name)
	if err != nil {
		return err
	}
	if !canEditOrgSchema(leaf, existing.EditorMinRole) {
		return ErrForbidden
	}
	return s.store.DeleteOrgPropertyDefinition(ctx, tenantID, leaf.OrgID, name)
}

// GetRepoCustomProperties returns the current governed custom-property values for a repository.
func (s *Service) GetRepoCustomProperties(ctx context.Context, orgPath, repoName string) (map[string]string, error) {
	repo, err := s.GetRepository(ctx, orgPath, repoName)
	if err != nil {
		return nil, err
	}
	if len(repo.CustomProperties) == 0 {
		return map[string]string{}, nil
	}
	return cloneStringMap(repo.CustomProperties), nil
}

// UpdateRepoCustomProperties validates governed property schemas, enforces defining-org (or ancestor)
// admin/owner RBAC server-side, checks Gate ruleset impact, persists changes, and emits
// review.repo.properties_changed + Phase 3 audit hook.
func (s *Service) UpdateRepoCustomProperties(
	ctx context.Context,
	orgPath, repoName, callerPrincipalID, bearerToken string,
	in UpdateRepoCustomPropertiesInput,
) (*Repository, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(callerPrincipalID) == "" {
		return nil, ErrUnauthorized
	}
	cleanOrg, err := ValidateOrgPath(orgPath)
	if err != nil {
		return nil, err
	}
	cleanRepo, err := ValidateRepoName(repoName)
	if err != nil {
		return nil, err
	}
	if !in.Replace && len(in.Properties) == 0 {
		return nil, fmt.Errorf("%w: properties map must not be empty", ErrInvalidArgument)
	}

	repo, err := s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanOrg, cleanRepo)
	if err != nil {
		return nil, err
	}

	nodes, err := s.resolveOrgHierarchy(ctx, tenantID, cleanOrg, callerPrincipalID, bearerToken)
	if err != nil {
		return nil, err
	}

	orgIDs := collectHierarchyOrgIDs(nodes)
	defs, err := s.store.ListOrgPropertyDefinitions(ctx, tenantID, orgIDs)
	if err != nil {
		return nil, err
	}

	// Build effective schema map keyed by property name; closest-to-root ancestor wins so child orgs cannot weaken.
	nodeByOrgID := make(map[string]orgHierarchyNode, len(nodes))
	depthByOrgID := make(map[string]int, len(nodes))
	for i, n := range nodes {
		if n.OrgID != "" {
			nodeByOrgID[n.OrgID] = n
			depthByOrgID[n.OrgID] = i
		}
	}
	effectiveDefs := make(map[string]*OrgPropertyDefinition, len(defs))
	for _, d := range defs {
		existing, ok := effectiveDefs[d.Name]
		if !ok || depthByOrgID[d.OrgID] < depthByOrgID[existing.OrgID] {
			effectiveDefs[d.Name] = d
		}
	}

	before := cloneStringMap(repo.CustomProperties)
	if before == nil {
		before = map[string]string{}
	}
	next := make(map[string]string, len(before)+len(in.Properties))
	if !in.Replace {
		for k, v := range before {
			next[k] = v
		}
	}

	// Validate every requested property key, defining-org RBAC, and schema constraints.
	for rawKey, rawVal := range in.Properties {
		key, kErr := ValidatePropertyName(rawKey)
		if kErr != nil {
			return nil, kErr
		}
		def, ok := effectiveDefs[key]
		if !ok {
			return nil, fmt.Errorf("%w: unknown custom property %q (not defined in org hierarchy)", ErrInvalidArgument, key)
		}
		definingNode, hasNode := nodeByOrgID[def.OrgID]
		if !hasNode || !canEditOrgSchema(definingNode, def.EditorMinRole) {
			return nil, fmt.Errorf("%w: only %s/owner on defining org %q or its ancestors may modify property %q",
				ErrForbidden, def.EditorMinRole, def.OrgID, key)
		}

		if rawVal == nil || strings.TrimSpace(*rawVal) == "" {
			if def.Required {
				return nil, fmt.Errorf("%w: property %q is required and cannot be cleared", ErrInvalidArgument, key)
			}
			delete(next, key)
			continue
		}

		val := strings.TrimSpace(*rawVal)
		if utf8.RuneCountInString(val) > maxPropertyValueLen {
			return nil, fmt.Errorf("%w: value for property %q exceeds %d characters", ErrInvalidArgument, key, maxPropertyValueLen)
		}
		if err := validatePropertyValueAgainstDef(def, val); err != nil {
			return nil, err
		}
		next[key] = val
	}

	// For PUT (Replace), verify any omitted existing key can be removed by caller and all required properties are present.
	if in.Replace {
		for prevKey := range before {
			if _, kept := next[prevKey]; kept {
				continue
			}
			def, ok := effectiveDefs[prevKey]
			if !ok {
				continue
			}
			definingNode, hasNode := nodeByOrgID[def.OrgID]
			if !hasNode || !canEditOrgSchema(definingNode, def.EditorMinRole) {
				return nil, fmt.Errorf("%w: only %s/owner on defining org %q or its ancestors may remove property %q",
					ErrForbidden, def.EditorMinRole, def.OrgID, prevKey)
			}
			if def.Required {
				return nil, fmt.Errorf("%w: required property %q cannot be omitted", ErrInvalidArgument, prevKey)
			}
		}
		for name, def := range effectiveDefs {
			if def.Required && strings.TrimSpace(next[name]) == "" {
				return nil, fmt.Errorf("%w: required property %q must be provided", ErrInvalidArgument, name)
			}
		}
	}

	changedKeys := diffPropertyKeys(before, next)
	if len(changedKeys) == 0 {
		return cloneRepository(repo), nil
	}

	impactResp, err := s.checkRulesetImpact(ctx, RulesetImpactRequest{
		TenantID:         tenantID,
		RepoID:           repo.ID,
		OrgPath:          cleanOrg,
		MutationKind:     PolicyMutationPropertyChange,
		ActorID:          callerPrincipalID,
		OldFullName:      repo.FullName,
		NewFullName:      repo.FullName,
		BeforeProperties: before,
		AfterProperties:  next,
	})
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	if err := s.store.UpdateRepositoryCustomProperties(ctx, tenantID, cleanOrg, cleanRepo, next, now); err != nil {
		return nil, err
	}

	eventID := fmt.Sprintf("review:%s:%s:%s:%d", EventRepoPropertiesChanged, tenantID, repo.ID, now.UnixNano())
	_ = s.publisher.Publish(ctx, EventRepoPropertiesChanged, eventID, tenantID, repo.ID, callerPrincipalID, RepoPropertiesChangedEvent{
		TenantID:    tenantID,
		RepoID:      repo.ID,
		OwnerSlug:   cleanOrg,
		RepoName:    cleanRepo,
		ActorID:     callerPrincipalID,
		Before:      before,
		After:       next,
		ChangedKeys: changedKeys,
		OccurredAt:  now,
	})

	s.recordPolicyMutationAudit(ctx, PolicyMutationAuditEvent{
		EventID:          eventID,
		TenantID:         tenantID,
		RepoID:           repo.ID,
		OrgPath:          cleanOrg,
		MutationKind:     PolicyMutationPropertyChange,
		ActorID:          callerPrincipalID,
		BeforeRulesetIDs: impactResp.BeforeRulesetIDs,
		AfterRulesetIDs:  impactResp.AfterRulesetIDs,
		Metadata: map[string]any{
			"changed_keys": changedKeys,
			"before":       before,
			"after":        next,
		},
		OccurredAt: now,
	})

	return s.store.GetRepositoryByOwnerName(ctx, tenantID, cleanOrg, cleanRepo)
}

func validatePropertyValueAgainstDef(def *OrgPropertyDefinition, val string) error {
	if len(def.AllowedValues) == 0 {
		return nil
	}
	for _, allowed := range def.AllowedValues {
		if allowed == val {
			return nil
		}
	}
	return fmt.Errorf("%w: value %q is not in allowed_values for property %q", ErrInvalidArgument, val, def.Name)
}

func diffPropertyKeys(before, after map[string]string) []string {
	keys := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}
	var changed []string
	for k := range keys {
		bv, bok := before[k]
		av, aok := after[k]
		if bok != aok || bv != av {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	return changed
}

func (s *Service) checkRulesetImpact(ctx context.Context, req RulesetImpactRequest) (*RulesetImpactResponse, error) {
	checker := s.impactChecker
	if checker == nil {
		checker = AllowAllRulesetImpactChecker{}
	}
	resp, err := checker.CheckRulesetImpact(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("check ruleset impact for %s: %w", req.MutationKind, err)
	}
	if resp == nil {
		return &RulesetImpactResponse{Allowed: true}, nil
	}
	if !resp.Allowed {
		code := strings.TrimSpace(resp.Code)
		if code == "" {
			code = codePolicyScopeRequire
		}
		reason := strings.TrimSpace(resp.Reason)
		if reason == "" {
			reason = fmt.Sprintf("mutation %s would drop one or more ancestor rulesets requiring scope admin authority", req.MutationKind)
		}
		return nil, &PolicyScopeRequiredError{
			Code:            code,
			Reason:          reason,
			DroppedRulesets: resp.DroppedRulesets,
		}
	}
	return resp, nil
}

func (s *Service) recordPolicyMutationAudit(ctx context.Context, evt PolicyMutationAuditEvent) {
	if s.auditRecorder == nil {
		return
	}
	_ = s.auditRecorder.RecordPolicyMutation(ctx, evt)
}
