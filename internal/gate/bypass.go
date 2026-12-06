package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

const (
	// MaxBypassReasonChars caps mandatory bypass justifications (ADR-0007 §3.4).
	MaxBypassReasonChars = 1000

	// ServiceGatePrincipal is the implicit system principal disallowed from bypass_actors (ADR-0007 §3.1).
	ServiceGatePrincipal = "svc:stravin-gate"

	// reasonRuleNonBypassable is the viewer overlay reason code when a rule has no effective bypass actors.
	reasonRuleNonBypassable = "RULE_NON_BYPASSABLE" //nolint:gosec // policy reason code, not a credential
)

// ErrInvalidActorScope indicates an invalid bypass actor scope or mode at ruleset save time (HTTP 422 INVALID_ACTOR_SCOPE).
var ErrInvalidActorScope = errors.New("invalid bypass actor scope")

// BypassPolicy controls how a rule resolves its effective bypass actors (ADR-0007 §3.3).
type BypassPolicy string

const (
	BypassPolicyInherit  BypassPolicy = "inherit"
	BypassPolicyOverride BypassPolicy = "override"
	BypassPolicyNone     BypassPolicy = "none"
)

// BypassActorType classifies a bypass actor entry (ADR-0007 §3.1).
type BypassActorType string

const (
	BypassActorOrgRole  BypassActorType = "org_role"
	BypassActorRepoRole BypassActorType = "repo_role"
	BypassActorTeam     BypassActorType = "team"
	BypassActorUser     BypassActorType = "user"
	BypassActorApp      BypassActorType = "app"
)

// BypassMode controls how a matching actor may bypass a rule (ADR-0007 §3.2).
type BypassMode string

const (
	BypassModeAlways          BypassMode = "always"
	BypassModePullRequestOnly BypassMode = "pull_request_only"
	BypassModeExempt          BypassMode = "exempt"
)

// BypassActor defines one scoped bypass entry on a ruleset default or individual rule (ADR-0007 §3.1).
type BypassActor struct {
	ActorType    BypassActorType `json:"actor_type"`
	ActorRef     string          `json:"actor_ref"`
	BypassMode   BypassMode      `json:"bypass_mode"`
	ExemptReason string          `json:"exempt_reason,omitempty"`
}

// TeamDirectory resolves the owning organization of a team for bypass actor scope validation (ADR-0007 §3.1).
type TeamDirectory interface {
	GetTeamOwnerOrgID(ctx context.Context, tenantID, teamID string) (string, error)
}

// MemoryTeamDirectory is an in-memory tenant-isolated TeamDirectory for unit tests and local dev.
type MemoryTeamDirectory struct {
	mu     sync.RWMutex
	owners map[string]string // entityKey(tenantID, teamID) -> ownerOrgID
}

// NewMemoryTeamDirectory constructs an empty MemoryTeamDirectory.
func NewMemoryTeamDirectory() *MemoryTeamDirectory {
	return &MemoryTeamDirectory{
		owners: make(map[string]string),
	}
}

// SetTeamOwner registers the owning org ID for a team within a tenant.
func (d *MemoryTeamDirectory) SetTeamOwner(tenantID, teamID, ownerOrgID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.owners[entityKey(tenantID, strings.TrimSpace(teamID))] = strings.TrimSpace(ownerOrgID)
}

// GetTeamOwnerOrgID returns the owning org ID for teamID in tenantID.
func (d *MemoryTeamDirectory) GetTeamOwnerOrgID(_ context.Context, tenantID, teamID string) (string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	orgID, ok := d.owners[entityKey(tenantID, strings.TrimSpace(teamID))]
	if !ok || orgID == "" {
		return "", ErrNotFound
	}
	return orgID, nil
}

// HTTPTeamDirectory resolves team owning organizations from stravin-auth POST /v1/auth/teams/expand-members.
type HTTPTeamDirectory struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPTeamDirectory constructs an HTTPTeamDirectory targeting stravin-auth.
func NewHTTPTeamDirectory(baseURL string, client *http.Client) *HTTPTeamDirectory {
	if client == nil {
		client = telemetry.NewHTTPClient(3 * time.Second)
	}
	return &HTTPTeamDirectory{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Client:  client,
	}
}

// GetTeamOwnerOrgID queries stravin-auth for teamID's owning org ID within tenantID, failing closed on any error.
func (d *HTTPTeamDirectory) GetTeamOwnerOrgID(ctx context.Context, tenantID, teamID string) (string, error) {
	trimmed := strings.TrimSpace(teamID)
	if d == nil || d.BaseURL == "" || trimmed == "" {
		return "", ErrNotFound
	}
	payload, err := json.Marshal(map[string]any{
		"team_ids": []string{trimmed},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.BaseURL+"/v1/auth/teams/expand-members", bytes.NewReader(payload)) //nolint:gosec // operator-configured stravin-auth URL
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := d.Client.Do(req) //nolint:gosec // operator-configured stravin-auth endpoint
	if err != nil {
		return "", fmt.Errorf("resolve team owner org from stravin-auth: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("stravin-auth /v1/auth/teams/expand-members returned HTTP %d", resp.StatusCode)
	}
	var decoded struct {
		Teams []struct {
			TeamID string `json:"team_id"`
			OrgID  string `json:"org_id"`
		} `json:"teams"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&decoded); err != nil {
		return "", fmt.Errorf("decode stravin-auth team response: %w", err)
	}
	for _, tm := range decoded.Teams {
		if strings.TrimSpace(tm.TeamID) == trimmed {
			if orgID := strings.TrimSpace(tm.OrgID); orgID != "" {
				return orgID, nil
			}
			return "", ErrNotFound
		}
	}
	if len(decoded.Teams) == 1 {
		if orgID := strings.TrimSpace(decoded.Teams[0].OrgID); orgID != "" {
			return orgID, nil
		}
	}
	return "", ErrNotFound
}

// NormalizeBypassPolicy canonicalizes a per-rule bypass_policy, defaulting empty to "inherit".
func NormalizeBypassPolicy(raw BypassPolicy) (BypassPolicy, error) {
	p := BypassPolicy(strings.ToLower(strings.TrimSpace(string(raw))))
	if p == "" {
		return BypassPolicyInherit, nil
	}
	switch p {
	case BypassPolicyInherit, BypassPolicyOverride, BypassPolicyNone:
		return p, nil
	default:
		return "", &RulesetConflictError{
			Code:    "INVALID_ACTOR_SCOPE",
			Message: fmt.Sprintf("invalid bypass_policy %q: must be inherit, override, or none", raw),
			Err:     ErrInvalidActorScope,
		}
	}
}

// NormalizeAndValidateBypassActors enforces ADR-0007 §3.1-§3.2 actor scope and mode invariants:
//   - svc:stravin-gate is disallowed anywhere in bypass_actors;
//   - repo_role is rejected on org rulesets with 422 INVALID_ACTOR_SCOPE;
//   - exempt is restricted to app actors only with a mandatory exempt_reason (<= 1,000 chars);
//   - org_role and repo_role require valid RBAC roles (write | maintainer | admin | owner).
func NormalizeAndValidateBypassActors(scopeType RulesetScopeType, actors []BypassActor) ([]BypassActor, error) {
	if len(actors) == 0 {
		return nil, nil
	}
	out := make([]BypassActor, 0, len(actors))
	seen := make(map[string]struct{}, len(actors))
	for _, raw := range actors {
		actorType := BypassActorType(strings.ToLower(strings.TrimSpace(string(raw.ActorType))))
		actorRef := strings.TrimSpace(raw.ActorRef)
		mode := BypassMode(strings.ToLower(strings.TrimSpace(string(raw.BypassMode))))
		exemptReason := strings.TrimSpace(raw.ExemptReason)

		if strings.EqualFold(actorRef, ServiceGatePrincipal) {
			return nil, &RulesetConflictError{
				Code:    "INVALID_ACTOR_SCOPE",
				Message: fmt.Sprintf("%s is an implicit system principal and cannot be added to bypass_actors", ServiceGatePrincipal),
				Err:     ErrInvalidActorScope,
			}
		}

		switch actorType {
		case BypassActorOrgRole:
			normRole, err := normalizeBypassRole(actorRef)
			if err != nil {
				return nil, err
			}
			actorRef = normRole
		case BypassActorRepoRole:
			if scopeType == RulesetScopeOrg {
				return nil, &RulesetConflictError{
					Code:    "INVALID_ACTOR_SCOPE",
					Message: "repo_role bypass actors are only allowed on repository-scoped rulesets",
					Err:     ErrInvalidActorScope,
				}
			}
			normRole, err := normalizeBypassRole(actorRef)
			if err != nil {
				return nil, err
			}
			actorRef = normRole
		case BypassActorTeam, BypassActorUser, BypassActorApp:
			if actorRef == "" {
				return nil, &RulesetConflictError{
					Code:    "INVALID_ACTOR_SCOPE",
					Message: fmt.Sprintf("bypass actor of type %q requires a non-empty actor_ref", actorType),
					Err:     ErrInvalidActorScope,
				}
			}
		default:
			return nil, &RulesetConflictError{
				Code:    "INVALID_ACTOR_SCOPE",
				Message: fmt.Sprintf("unsupported bypass actor_type %q", raw.ActorType),
				Err:     ErrInvalidActorScope,
			}
		}

		switch mode {
		case BypassModeAlways, BypassModePullRequestOnly:
			exemptReason = ""
		case BypassModeExempt:
			if actorType != BypassActorApp {
				return nil, &RulesetConflictError{
					Code:    "INVALID_ACTOR_SCOPE",
					Message: fmt.Sprintf("bypass_mode=exempt is restricted to app actors (got %q)", actorType),
					Err:     ErrInvalidActorScope,
				}
			}
			if exemptReason == "" {
				return nil, &RulesetConflictError{
					Code:    "INVALID_ACTOR_SCOPE",
					Message: "exempt_reason is required when bypass_mode is exempt",
					Err:     ErrInvalidActorScope,
				}
			}
			if utf8.RuneCountInString(exemptReason) > MaxBypassReasonChars {
				return nil, &RulesetConflictError{
					Code:    "INVALID_ACTOR_SCOPE",
					Message: fmt.Sprintf("exempt_reason exceeds maximum length of %d characters", MaxBypassReasonChars),
					Err:     ErrInvalidActorScope,
				}
			}
		default:
			return nil, &RulesetConflictError{
				Code:    "INVALID_ACTOR_SCOPE",
				Message: fmt.Sprintf("unsupported bypass_mode %q: must be always, pull_request_only, or exempt", raw.BypassMode),
				Err:     ErrInvalidActorScope,
			}
		}

		dedupKey := string(actorType) + ":" + actorRef + ":" + string(mode)
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		out = append(out, BypassActor{
			ActorType:    actorType,
			ActorRef:     actorRef,
			BypassMode:   mode,
			ExemptReason: exemptReason,
		})
	}
	return out, nil
}

func normalizeBypassRole(raw string) (string, error) {
	r := strings.ToLower(strings.TrimSpace(raw))
	switch r {
	case "write", "maintainer", "admin", "owner":
		return r, nil
	default:
		return "", &RulesetConflictError{
			Code:    "INVALID_ACTOR_SCOPE",
			Message: fmt.Sprintf("invalid bypass role %q: must be write, maintainer, admin, or owner", raw),
			Err:     ErrInvalidActorScope,
		}
	}
}

// extractInlineRuleBypassMeta supports legacy callers/tests that embed bypass fields inside rule.Params JSON.
func extractInlineRuleBypassMeta(raw json.RawMessage) (policy BypassPolicy, actors []BypassActor, defaultActors []BypassActor, reqReason *bool, disallowAuthor *bool) {
	if len(raw) == 0 {
		return "", nil, nil, nil, nil
	}
	var doc struct {
		BypassPolicy            BypassPolicy  `json:"bypass_policy"`
		BypassActors            []BypassActor `json:"bypass_actors"`
		DefaultBypassActors     []BypassActor `json:"default_bypass_actors"`
		RequireBypassReason     *bool         `json:"require_bypass_reason"`
		BypassDisallowedForAuth *bool         `json:"bypass_disallowed_for_author"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", nil, nil, nil, nil
	}
	return doc.BypassPolicy, doc.BypassActors, doc.DefaultBypassActors, doc.RequireBypassReason, doc.BypassDisallowedForAuth
}

// EffectiveBypassActors resolves a rule's active bypass actors per ADR-0007 §3.3:
//   - inherit: uses the ruleset's default_bypass_actors[]
//   - override: uses ONLY the rule's own bypass_actors[] (replaces default; never merges)
//   - none: non-bypassable (empty list)
func EffectiveBypassActors(rs *Ruleset, rule RulesetRule) []BypassActor {
	policy := rule.BypassPolicy
	ruleActors := rule.BypassActors
	var defaultActors []BypassActor
	if rs != nil {
		defaultActors = rs.DefaultBypassActors
	}
	if policy == "" || len(ruleActors) == 0 || len(defaultActors) == 0 {
		inlinePol, inlineActors, inlineDefaults, _, _ := extractInlineRuleBypassMeta(rule.Params)
		if policy == "" && inlinePol != "" {
			policy = inlinePol
		}
		if len(ruleActors) == 0 && len(inlineActors) > 0 {
			ruleActors = inlineActors
		}
		if len(defaultActors) == 0 && len(inlineDefaults) > 0 {
			defaultActors = inlineDefaults
		}
	}
	if policy == "" {
		policy = BypassPolicyInherit
	}
	switch policy {
	case BypassPolicyNone:
		return nil
	case BypassPolicyOverride:
		if len(ruleActors) == 0 {
			return nil
		}
		return append([]BypassActor(nil), ruleActors...)
	case BypassPolicyInherit:
		if len(defaultActors) == 0 {
			return nil
		}
		return append([]BypassActor(nil), defaultActors...)
	default:
		return nil
	}
}

// EffectiveBypassDisallowedForAuthor returns whether the PR author, initiator, or last pusher is blocked
// from bypassing this rule (ADR-0007 §3.4: default true for pull_request_approvals and code_owners_review).
func EffectiveBypassDisallowedForAuthor(rule RulesetRule) bool {
	if rule.BypassDisallowedForAuthor != nil {
		return *rule.BypassDisallowedForAuthor
	}
	if _, _, _, _, inline := extractInlineRuleBypassMeta(rule.Params); inline != nil {
		return *inline
	}
	return rule.RuleType == RulePullRequestApprovals || rule.RuleType == RuleCodeOwnersReview
}

// EffectiveRequireBypassReason returns whether a ruleset requires a non-empty bypass_reason (default true).
func EffectiveRequireBypassReason(rs *Ruleset) bool {
	if rs == nil {
		return true
	}
	if rs.RequireBypassReason != nil {
		return *rs.RequireBypassReason
	}
	return true
}

// cloneBypassActors returns a deep copy of a BypassActor slice.
func cloneBypassActors(in []BypassActor) []BypassActor {
	if len(in) == 0 {
		return nil
	}
	return append([]BypassActor(nil), in...)
}

// RuleBypassMatch describes how an actor matched a rule's effective bypass list.
type RuleBypassMatch struct {
	Allowed             bool
	AuthorBlocked       bool
	NotBypassableReason string
	MatchedActor        *BypassActor
}

// EvaluateRuleBypassAuthority evaluates whether actor may bypass one specific rule on one ruleset
// under ADR-0007 §3.1-§3.4 scope and separation-of-duties semantics.
//
// Security invariants enforced:
//   - svc:stravin-gate never matches bypass_actors.
//   - Agents are evaluated strictly on their own PrincipalFact (never inheriting on_behalf_of human bypass).
//   - org_role uses effective_org_role(actor, owning_org) at owning org or ancestors ONLY (never child orgs or repo_role).
//   - repo_role is only valid on repository-scoped rulesets.
//   - team checks membership AND (when teamDir is supplied) that the team is owned at or above the ruleset's owning org.
//   - user matches human principals only; app matches app principals only; exempt matches app actors only.
//   - bypass_disallowed_for_author blocks PR author, initiator, and last pusher.
func EvaluateRuleBypassAuthority(
	ctx context.Context,
	tenantID string,
	rs *Ruleset,
	rule RulesetRule,
	actor *PrincipalFact,
	pr *PREvaluationFacts,
	repoMeta *RepoMetadata,
	teamDir TeamDirectory,
) RuleBypassMatch {
	if rs == nil {
		return RuleBypassMatch{Allowed: false, NotBypassableReason: reasonRuleNonBypassable}
	}
	effectiveActors := EffectiveBypassActors(rs, rule)
	if len(effectiveActors) == 0 {
		return RuleBypassMatch{Allowed: false, NotBypassableReason: reasonRuleNonBypassable}
	}
	if actor == nil || strings.TrimSpace(actor.PrincipalID) == "" {
		return RuleBypassMatch{Allowed: false, NotBypassableReason: "ACTOR_NOT_AUTHORIZED"}
	}
	if strings.EqualFold(strings.TrimSpace(actor.PrincipalID), ServiceGatePrincipal) {
		return RuleBypassMatch{Allowed: false, NotBypassableReason: "ACTOR_NOT_AUTHORIZED"}
	}

	// Check author / initiator / last_pusher guard before granting bypass (ADR-0007 §3.4).
	if pr != nil && EffectiveBypassDisallowedForAuthor(rule) && isPRAuthorInitiatorOrLastPusher(actor.PrincipalID, pr) {
		return RuleBypassMatch{
			Allowed:             false,
			AuthorBlocked:       true,
			NotBypassableReason: "BYPASS_DISALLOWED_FOR_AUTHOR",
		}
	}

	owningOrgID, allowedOrgIDs := resolveRulesetOwningOrgScope(rs, repoMeta, actor)
	actorKind := normalizeKindDefault(actor.ActorKind)

	// Prefer exempt match for apps if present, then always, then pull_request_only.
	var best *BypassActor
	for i := range effectiveActors {
		entry := effectiveActors[i]
		if !actorMatchesBypassEntry(ctx, tenantID, rs.ScopeType, owningOrgID, allowedOrgIDs, entry, actor, actorKind, teamDir) {
			continue
		}
		if best == nil || bypassModePrecedence(entry.BypassMode) > bypassModePrecedence(best.BypassMode) {
			cp := entry
			best = &cp
		}
	}
	if best == nil {
		return RuleBypassMatch{Allowed: false, NotBypassableReason: "ACTOR_NOT_AUTHORIZED"}
	}
	return RuleBypassMatch{
		Allowed:      true,
		MatchedActor: best,
	}
}

func bypassModePrecedence(m BypassMode) int {
	switch m {
	case BypassModeExempt:
		return 3
	case BypassModeAlways:
		return 2
	case BypassModePullRequestOnly:
		return 1
	default:
		return 0
	}
}

func isPRAuthorInitiatorOrLastPusher(actorID string, pr *PREvaluationFacts) bool {
	if pr == nil {
		return false
	}
	id := strings.TrimSpace(actorID)
	if id == "" {
		return false
	}
	if pr.AuthorID != "" && id == strings.TrimSpace(pr.AuthorID) {
		return true
	}
	if pr.InitiatorID != "" && id == strings.TrimSpace(pr.InitiatorID) {
		return true
	}
	if pr.LastPusherID != "" && id == strings.TrimSpace(pr.LastPusherID) {
		return true
	}
	return false
}

// resolveRulesetOwningOrgScope returns (owningOrgID, allowedOrgIDsSet) for a ruleset.
// For org rulesets: owningOrgID is rs.ScopeID; allowedOrgIDs is {rs.ScopeID} U ancestors(rs.ScopeID).
// For repo rulesets: owningOrgID is repo's direct org; allowedOrgIDs is {directOrg} U ancestors(directOrg).
// Descendant sub-orgs are NEVER included in allowedOrgIDs.
func resolveRulesetOwningOrgScope(rs *Ruleset, repoMeta *RepoMetadata, actor *PrincipalFact) (string, map[string]struct{}) {
	allowed := make(map[string]struct{})
	if rs == nil {
		return "", allowed
	}
	if rs.ScopeType == RulesetScopeOrg {
		owningOrg := strings.TrimSpace(rs.ScopeID)
		if owningOrg == "" {
			return "", allowed
		}
		allowed[owningOrg] = struct{}{}
		// Extract ancestors up to (and including) owningOrg from repoMeta or actor.OrgAncestorIDs.
		if repoMeta != nil {
			for _, anc := range repoMeta.OrgAncestors {
				allowed[anc.OrgID] = struct{}{}
				if anc.OrgID == owningOrg {
					return owningOrg, allowed
				}
			}
		}
		if actor != nil && len(actor.OrgAncestorIDs) > 0 {
			ancMap := make(map[string]struct{})
			for _, oid := range actor.OrgAncestorIDs {
				ancMap[oid] = struct{}{}
				if oid == owningOrg {
					return owningOrg, ancMap
				}
			}
		}
		return owningOrg, allowed
	}

	// Repository-scoped ruleset: owning org is the repository's direct org.
	if repoMeta != nil {
		for _, anc := range repoMeta.OrgAncestors {
			allowed[anc.OrgID] = struct{}{}
		}
		if repoMeta.OrgID != "" {
			allowed[repoMeta.OrgID] = struct{}{}
			return repoMeta.OrgID, allowed
		}
		if len(repoMeta.OrgAncestors) > 0 {
			direct := repoMeta.OrgAncestors[len(repoMeta.OrgAncestors)-1].OrgID
			return direct, allowed
		}
	}
	if actor != nil && len(actor.OrgAncestorIDs) > 0 {
		for _, oid := range actor.OrgAncestorIDs {
			allowed[oid] = struct{}{}
		}
		return actor.OrgAncestorIDs[len(actor.OrgAncestorIDs)-1], allowed
	}
	return "", allowed
}

func actorMatchesBypassEntry(
	ctx context.Context,
	tenantID string,
	scopeType RulesetScopeType,
	owningOrgID string,
	allowedOrgIDs map[string]struct{},
	entry BypassActor,
	actor *PrincipalFact,
	actorKind string,
	teamDir TeamDirectory,
) bool {
	if strings.EqualFold(strings.TrimSpace(entry.ActorRef), ServiceGatePrincipal) {
		return false
	}
	// exempt is restricted to app principals ONLY (ADR-0007 §3.2).
	if entry.BypassMode == BypassModeExempt {
		if entry.ActorType != BypassActorApp || actorKind != "app" {
			return false
		}
		return strings.TrimSpace(actor.PrincipalID) == strings.TrimSpace(entry.ActorRef)
	}

	switch entry.ActorType {
	case BypassActorOrgRole:
		// org_role is evaluated strictly at owningOrgID or its ancestors; NEVER child orgs or repo_role.
		if owningOrgID == "" || len(actor.OrgRoles) == 0 {
			return false
		}
		effectiveRole := effectiveOrgRoleAtScope(actor.OrgRoles, owningOrgID, allowedOrgIDs)
		return roleMeetsMinimum(effectiveRole, entry.ActorRef)

	case BypassActorRepoRole:
		// repo_role is ONLY valid on repository-scoped rulesets (ADR-0007 §3.1).
		if scopeType != RulesetScopeRepo {
			return false
		}
		return roleMeetsMinimum(actor.RepoRole, entry.ActorRef)

	case BypassActorTeam:
		teamID := strings.TrimSpace(entry.ActorRef)
		if teamID == "" || !hasAnyTeam(actor.TeamIDs, []string{teamID}) {
			return false
		}
		// Fail closed: team ownership must be verified at or above the ruleset's owning org.
		if teamDir == nil || owningOrgID == "" || len(allowedOrgIDs) == 0 {
			return false
		}
		ownerOrg, err := teamDir.GetTeamOwnerOrgID(ctx, tenantID, teamID)
		ownerOrg = strings.TrimSpace(ownerOrg)
		if err != nil || ownerOrg == "" {
			return false
		}
		if _, ok := allowedOrgIDs[ownerOrg]; !ok {
			return false
		}
		return true

	case BypassActorUser:
		// user must be a human principal; agents NEVER inherit on_behalf_of human bypass (ADR-0007 §3.1).
		if actorKind != "human" {
			return false
		}
		return strings.TrimSpace(actor.PrincipalID) == strings.TrimSpace(entry.ActorRef)

	case BypassActorApp:
		if actorKind != "app" {
			return false
		}
		return strings.TrimSpace(actor.PrincipalID) == strings.TrimSpace(entry.ActorRef)

	default:
		return false
	}
}

func effectiveOrgRoleAtScope(orgRoles map[string]string, owningOrgID string, allowedOrgIDs map[string]struct{}) string {
	ranks := map[string]int{
		"read":       1,
		"write":      2,
		"maintainer": 3,
		"admin":      4,
		"owner":      5,
	}
	bestRole := ""
	bestRank := 0
	check := func(oid string) {
		r := strings.ToLower(strings.TrimSpace(orgRoles[oid]))
		if rank := ranks[r]; rank > bestRank {
			bestRank = rank
			bestRole = r
		}
	}
	check(owningOrgID)
	for oid := range allowedOrgIDs {
		check(oid)
	}
	return bestRole
}

// BypassEvalRequest holds all inputs for evaluating a bypass or exemption request on a failing set of rules.
type BypassEvalRequest struct {
	TenantID              string
	BypassEnabled         bool
	Rulesets              []*Ruleset
	PRFacts               []*PREvaluationFacts // one or more PRs (stack)
	FailingRulesByPR      map[string][]*PREvaluationFacts
	FailingRuleIDs        []string
	UnmetRequirements     []UnmetRequirement
	EvaluatedPolicyDigest string // fresh digest computed by Gate
	Actor                 *PrincipalFact
	RepoMeta              *RepoMetadata
	TeamDir               TeamDirectory

	// Caller-supplied bypass fields
	BypassRuleIDs       []string
	BypassAllFailing    bool
	AcknowledgedRuleIDs []string
	BypassReason        string
	SubmittedDigest     string
}

// RuleBypassAttribution records per-rule bypass or exemption attribution for audit and response payloads.
type RuleBypassAttribution struct {
	Result          RuleResult // RuleResultBypassed | RuleResultExempt
	BypassActorID   string
	BypassActorType BypassActorType
	BypassMode      BypassMode
	BypassReason    string
}

// BypassEvalOutcome is the validated outcome of EvaluateBypassRequest.
type BypassEvalOutcome struct {
	EnforcedResult  EnforcedResult
	BypassUsed      bool
	ExemptUsed      bool
	BypassedRuleIDs []string
	ExemptedRuleIDs []string
	Attributions    map[string]RuleBypassAttribution // rule_id -> attribution
}

// EvaluateBypassRequest enforces ADR-0007 §3.1-§3.5 & review-gate.md §4.4 for DecideAndLand and Bypass & Enqueue.
func EvaluateBypassRequest(ctx context.Context, req BypassEvalRequest) (*BypassEvalOutcome, error) {
	failingIDs := dedupeTrimStrings(req.FailingRuleIDs)
	sort.Strings(failingIDs)

	explicitBypassRequested := len(req.BypassRuleIDs) > 0 || req.BypassAllFailing

	// If no rules failed, nothing to bypass.
	if len(failingIDs) == 0 {
		if explicitBypassRequested && !req.BypassEnabled {
			return nil, &MergeAPIError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       "BYPASS_NOT_AUTHORIZED",
				ErrorMsg:   "rule bypass is not enabled (rulesets.bypass_enabled is false)",
				Err:        ErrBypassNotAuthorized,
			}
		}
		if explicitBypassRequested && strings.TrimSpace(req.SubmittedDigest) != req.EvaluatedPolicyDigest {
			return nil, &MergeAPIError{
				HTTPStatus:            http.StatusConflict,
				Code:                  "POLICY_DIGEST_STALE",
				ErrorMsg:              "submitted evaluated_policy_digest does not match current evaluation",
				EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
				Err:                   ErrPolicyDigestStale,
			}
		}
		return &BypassEvalOutcome{
			EnforcedResult:  EnforcedResultPassed,
			BypassedRuleIDs: []string{},
			ExemptedRuleIDs: []string{},
			Attributions:    map[string]RuleBypassAttribution{},
		}, nil
	}

	// Gate ALL bypass and exempt evaluation behind rulesets.bypass_enabled (default disabled).
	if !req.BypassEnabled {
		if explicitBypassRequested {
			return nil, &MergeAPIError{
				HTTPStatus:            http.StatusUnprocessableEntity,
				Code:                  "BYPASS_NOT_AUTHORIZED",
				ErrorMsg:              "rule bypass is not enabled (rulesets.bypass_enabled is false)",
				EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
				BlockingRuleIDs:       failingIDs,
				Err:                   ErrBypassNotAuthorized,
			}
		}
		msg := "active ruleset requirements not met"
		if len(req.UnmetRequirements) > 0 {
			msg = req.UnmetRequirements[0].Message
		}
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "RULES_NOT_MET",
			ErrorMsg:              msg,
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			UnmetRequirements:     req.UnmetRequirements,
			BlockingRuleIDs:       failingIDs,
			Err:                   ErrPolicyIneligible,
		}
	}

	// Index active rules and their owning rulesets.
	type ruleOwner struct {
		rs   *Ruleset
		rule RulesetRule
	}
	ruleIndex := make(map[string]ruleOwner)
	for _, rs := range req.Rulesets {
		if rs == nil || rs.Enforcement != EnforcementActive {
			continue
		}
		for _, r := range rs.Rules {
			ruleIndex[r.ID] = ruleOwner{rs: rs, rule: r}
		}
	}

	// Step 1: Partition failing rules into auto-exempted (app + exempt mode) vs remaining failing rules.
	attributions := make(map[string]RuleBypassAttribution, len(failingIDs))
	var exemptedIDs []string
	var remainingFailing []string

	for _, rid := range failingIDs {
		owner, ok := ruleIndex[rid]
		if !ok {
			remainingFailing = append(remainingFailing, rid)
			continue
		}
		prsForRule := failingPRsForRule(rid, req.FailingRulesByPR, req.PRFacts)
		match := evaluateRuleBypassAcrossPRs(ctx, req.TenantID, owner.rs, owner.rule, req.Actor, prsForRule, req.RepoMeta, req.TeamDir)
		if match.Allowed && match.MatchedActor != nil && match.MatchedActor.BypassMode == BypassModeExempt {
			exemptedIDs = append(exemptedIDs, rid)
			attributions[rid] = RuleBypassAttribution{
				Result:          RuleResultExempt,
				BypassActorID:   req.Actor.PrincipalID,
				BypassActorType: match.MatchedActor.ActorType,
				BypassMode:      BypassModeExempt,
				BypassReason:    match.MatchedActor.ExemptReason,
			}
		} else {
			remainingFailing = append(remainingFailing, rid)
		}
	}

	// If every failing rule was auto-exempted by an app, allow without requiring explicit bypass flags.
	if len(remainingFailing) == 0 {
		if explicitBypassRequested && strings.TrimSpace(req.SubmittedDigest) != req.EvaluatedPolicyDigest {
			return nil, &MergeAPIError{
				HTTPStatus:            http.StatusConflict,
				Code:                  "POLICY_DIGEST_STALE",
				ErrorMsg:              "submitted evaluated_policy_digest does not match current evaluation",
				EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
				Err:                   ErrPolicyDigestStale,
			}
		}
		sort.Strings(exemptedIDs)
		return &BypassEvalOutcome{
			EnforcedResult:  EnforcedResultExempt,
			ExemptUsed:      true,
			BypassedRuleIDs: []string{},
			ExemptedRuleIDs: exemptedIDs,
			Attributions:    attributions,
		}, nil
	}

	// Remaining failing rules exist; if caller did not request a bypass, return 422 RULES_NOT_MET.
	if !explicitBypassRequested {
		msg := "active ruleset requirements not met"
		if len(req.UnmetRequirements) > 0 {
			msg = req.UnmetRequirements[0].Message
		}
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "RULES_NOT_MET",
			ErrorMsg:              msg,
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			UnmetRequirements:     req.UnmetRequirements,
			BlockingRuleIDs:       remainingFailing,
			Err:                   ErrPolicyIneligible,
		}
	}

	// Step 2: Mandatory evaluated_policy_digest check (for BOTH bypass_rule_ids[] and bypass_all_failing + acknowledged_rule_ids[]).
	if strings.TrimSpace(req.SubmittedDigest) == "" || strings.TrimSpace(req.SubmittedDigest) != req.EvaluatedPolicyDigest {
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusConflict,
			Code:                  "POLICY_DIGEST_STALE",
			ErrorMsg:              "submitted evaluated_policy_digest is missing or stale; re-evaluate and retry",
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			BlockingRuleIDs:       remainingFailing,
			Err:                   ErrPolicyDigestStale,
		}
	}

	// Verify caller acknowledged every failing rule under whichever form they used.
	if req.BypassAllFailing {
		ackSet := toStringSet(req.AcknowledgedRuleIDs)
		var unacked []string
		for _, rid := range remainingFailing {
			if _, ok := ackSet[rid]; !ok {
				unacked = append(unacked, rid)
			}
		}
		if len(unacked) > 0 {
			return nil, &MergeAPIError{
				HTTPStatus:            http.StatusConflict,
				Code:                  "POLICY_DIGEST_STALE",
				ErrorMsg:              "bypass_all_failing requires acknowledged_rule_ids covering all failing active rules",
				EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
				BlockingRuleIDs:       unacked,
				Err:                   ErrPolicyDigestStale,
			}
		}
	} else {
		requestedSet := toStringSet(req.BypassRuleIDs)
		var uncovered []string
		for _, rid := range remainingFailing {
			if _, ok := requestedSet[rid]; !ok {
				uncovered = append(uncovered, rid)
			}
		}
		if len(uncovered) > 0 {
			return nil, &MergeAPIError{
				HTTPStatus:            http.StatusUnprocessableEntity,
				Code:                  "BYPASS_NOT_AUTHORIZED",
				ErrorMsg:              fmt.Sprintf("bypass_rule_ids does not cover all failing active rules: %s", strings.Join(uncovered, ", ")),
				EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
				BlockingRuleIDs:       uncovered,
				Err:                   ErrBypassNotAuthorized,
			}
		}
	}

	// Step 3: Per-rule intersection across EVERY remaining failing active rule.
	var (
		authorBlockedIDs []string
		unauthorizedIDs  []string
		bypassedIDs      []string
		requireReason    bool
		matchedPerRule   = make(map[string]BypassActor, len(remainingFailing))
	)
	for _, rid := range remainingFailing {
		owner, ok := ruleIndex[rid]
		if !ok {
			unauthorizedIDs = append(unauthorizedIDs, rid)
			continue
		}
		prsForRule := failingPRsForRule(rid, req.FailingRulesByPR, req.PRFacts)
		match := evaluateRuleBypassAcrossPRs(ctx, req.TenantID, owner.rs, owner.rule, req.Actor, prsForRule, req.RepoMeta, req.TeamDir)
		if !match.Allowed || match.MatchedActor == nil {
			if match.AuthorBlocked {
				authorBlockedIDs = append(authorBlockedIDs, rid)
			} else {
				unauthorizedIDs = append(unauthorizedIDs, rid)
			}
			continue
		}
		if EffectiveRequireBypassReason(owner.rs) {
			requireReason = true
		}
		matchedPerRule[rid] = *match.MatchedActor
		bypassedIDs = append(bypassedIDs, rid)
	}

	if len(unauthorizedIDs) > 0 {
		blocking := append(append([]string(nil), unauthorizedIDs...), authorBlockedIDs...)
		sort.Strings(blocking)
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "BYPASS_NOT_AUTHORIZED",
			ErrorMsg:              fmt.Sprintf("actor is not authorized to bypass failing rule(s): %s", strings.Join(blocking, ", ")),
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			BlockingRuleIDs:       blocking,
			Err:                   ErrBypassNotAuthorized,
		}
	}
	if len(authorBlockedIDs) > 0 {
		sort.Strings(authorBlockedIDs)
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "BYPASS_DISALLOWED_FOR_AUTHOR",
			ErrorMsg:              fmt.Sprintf("PR author, initiator, or last pusher cannot bypass rule(s): %s", strings.Join(authorBlockedIDs, ", ")),
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			BlockingRuleIDs:       authorBlockedIDs,
			Err:                   ErrBypassDisallowedAuthor,
		}
	}

	// Step 4: Mandatory bypass_reason validation (non-empty, max 1,000 chars).
	reason := strings.TrimSpace(req.BypassReason)
	if requireReason && reason == "" {
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "BYPASS_REASON_REQUIRED",
			ErrorMsg:              "bypass_reason is required when bypassing active rules",
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			BlockingRuleIDs:       bypassedIDs,
			Err:                   ErrBypassReasonRequired,
		}
	}
	if utf8.RuneCountInString(reason) > MaxBypassReasonChars {
		return nil, &MergeAPIError{
			HTTPStatus:            http.StatusUnprocessableEntity,
			Code:                  "BYPASS_REASON_REQUIRED",
			ErrorMsg:              fmt.Sprintf("bypass_reason exceeds maximum length of %d characters", MaxBypassReasonChars),
			EvaluatedPolicyDigest: req.EvaluatedPolicyDigest,
			BlockingRuleIDs:       bypassedIDs,
			Err:                   ErrBypassReasonRequired,
		}
	}

	// Step 5: Record per-rule attribution.
	for _, rid := range bypassedIDs {
		matched := matchedPerRule[rid]
		attributions[rid] = RuleBypassAttribution{
			Result:          RuleResultBypassed,
			BypassActorID:   req.Actor.PrincipalID,
			BypassActorType: matched.ActorType,
			BypassMode:      matched.BypassMode,
			BypassReason:    reason,
		}
	}
	sort.Strings(bypassedIDs)
	sort.Strings(exemptedIDs)

	return &BypassEvalOutcome{
		EnforcedResult:  EnforcedResultBypassed,
		BypassUsed:      len(bypassedIDs) > 0,
		ExemptUsed:      len(exemptedIDs) > 0,
		BypassedRuleIDs: bypassedIDs,
		ExemptedRuleIDs: exemptedIDs,
		Attributions:    attributions,
	}, nil
}

func failingPRsForRule(ruleID string, byRule map[string][]*PREvaluationFacts, fallback []*PREvaluationFacts) []*PREvaluationFacts {
	if byRule != nil {
		if prs := byRule[ruleID]; len(prs) > 0 {
			return prs
		}
	}
	return fallback
}

func evaluateRuleBypassAcrossPRs(
	ctx context.Context,
	tenantID string,
	rs *Ruleset,
	rule RulesetRule,
	actor *PrincipalFact,
	prs []*PREvaluationFacts,
	repoMeta *RepoMetadata,
	teamDir TeamDirectory,
) RuleBypassMatch {
	if len(prs) == 0 {
		return EvaluateRuleBypassAuthority(ctx, tenantID, rs, rule, actor, nil, repoMeta, teamDir)
	}
	var last RuleBypassMatch
	for _, pr := range prs {
		m := EvaluateRuleBypassAuthority(ctx, tenantID, rs, rule, actor, pr, repoMeta, teamDir)
		if !m.Allowed {
			return m
		}
		last = m
	}
	return last
}

// ApplyViewerBypassOverlayWithConfig computes per-viewer bypass metadata (viewer_can_bypass,
// viewer_bypass_authority, not_bypassable_reason) in memory without mutating the cached outcome (ADR-0007 §4.7).
func ApplyViewerBypassOverlayWithConfig(
	ctx context.Context,
	tenantID string,
	cached *RulesetEvaluationOutcome,
	bypassEnabled bool,
	rulesets []*Ruleset,
	viewer *PrincipalFact,
	pr *PREvaluationFacts,
	repoMeta *RepoMetadata,
	teamDir TeamDirectory,
) *RulesetEvaluationOutcome {
	if cached == nil {
		return nil
	}
	if !bypassEnabled {
		return ApplyViewerBypassOverlay(cached, viewer)
	}

	// Build lookup from (ruleset_id, rule_id) -> (*Ruleset, RulesetRule).
	rsByID := make(map[string]*Ruleset, len(rulesets))
	ruleByID := make(map[string]RulesetRule)
	for _, rs := range rulesets {
		if rs == nil {
			continue
		}
		rsByID[rs.ID] = rs
		for _, r := range rs.Rules {
			ruleByID[rs.ID+"\x00"+r.ID] = r
		}
	}

	// Synthesize minimal PR author/initiator/last_pusher facts from cached viewer-independent metadata on cache hits.
	effPR := pr
	if effPR == nil && (cached.PRAuthorID != "" || cached.PRInitiatorID != "" || cached.LastPusherID != "") {
		effPR = &PREvaluationFacts{
			AuthorID:     cached.PRAuthorID,
			InitiatorID:  cached.PRInitiatorID,
			LastPusherID: cached.LastPusherID,
		}
	}

	cp := *cached
	cp.FailingRuleIDs = append([]string(nil), cached.FailingRuleIDs...)
	cp.Requirements = append([]CollapsedRequirement(nil), cached.Requirements...)
	cp.UnmetRequirements = append([]UnmetRequirement(nil), cached.UnmetRequirements...)
	cp.Rulesets = make([]EvaluatedRulesetResult, len(cached.Rulesets))

	for i, rsRes := range cached.Rulesets {
		rsCopy := rsRes
		rsCopy.Rules = make([]EvaluatedRuleResult, len(rsRes.Rules))
		rsModel := rsByID[rsRes.RulesetID]
		for j, rRes := range rsRes.Rules {
			rCopy := rRes
			rCopy.ViewerCanBypass = false
			rCopy.ViewerBypassAuthority = nil
			rCopy.NotBypassableReason = nil

			if rCopy.Result == RuleResultFail && rsRes.Enforcement == EnforcementActive {
				ruleModel, hasRule := ruleByID[rsRes.RulesetID+"\x00"+rRes.RuleID]
				if !hasRule || rsModel == nil {
					reason := reasonRuleNonBypassable
					rCopy.NotBypassableReason = &reason
				} else {
					match := EvaluateRuleBypassAuthority(ctx, tenantID, rsModel, ruleModel, viewer, effPR, repoMeta, teamDir)
					if match.Allowed && match.MatchedActor != nil {
						rCopy.ViewerCanBypass = true
						rCopy.ViewerBypassAuthority = &ViewerBypassAuthority{
							ActorType:  string(match.MatchedActor.ActorType),
							ActorRef:   match.MatchedActor.ActorRef,
							BypassMode: string(match.MatchedActor.BypassMode),
						}
					} else {
						reason := match.NotBypassableReason
						if reason == "" {
							reason = "ACTOR_NOT_AUTHORIZED"
						}
						rCopy.NotBypassableReason = &reason
					}
				}
			}
			rsCopy.Rules[j] = rCopy
		}
		cp.Rulesets[i] = rsCopy
	}
	return &cp
}

// applyBypassAttributionsToOutcome updates a cloned outcome's rule results and enforced_result with per-rule bypass/exempt attribution.
func applyBypassAttributionsToOutcome(outcome *RulesetEvaluationOutcome, bypass *BypassEvalOutcome) *RulesetEvaluationOutcome {
	if outcome == nil || bypass == nil {
		return outcome
	}
	cp := *outcome
	cp.EnforcedResult = bypass.EnforcedResult
	cp.Mergeable = true
	cp.Eligible = true
	cp.Rulesets = make([]EvaluatedRulesetResult, len(outcome.Rulesets))
	for i, rs := range outcome.Rulesets {
		rsCopy := rs
		rsCopy.Rules = make([]EvaluatedRuleResult, len(rs.Rules))
		for j, r := range rs.Rules {
			rCopy := r
			if attr, ok := bypass.Attributions[r.RuleID]; ok && rs.Enforcement == EnforcementActive {
				rCopy.Result = attr.Result
				rCopy.BypassActorID = attr.BypassActorID
				rCopy.BypassActorType = string(attr.BypassActorType)
				rCopy.BypassMode = string(attr.BypassMode)
				rCopy.BypassReason = attr.BypassReason
			}
			rsCopy.Rules[j] = rCopy
		}
		cp.Rulesets[i] = rsCopy
	}
	return &cp
}
