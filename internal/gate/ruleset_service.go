package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/tenant"
)

const repoScopeDepth = 1000

// CreateRulesetInput carries fields for POST /v1/{scope}/rulesets.
type CreateRulesetInput struct {
	ScopeType           RulesetScopeType   `json:"-"`
	ScopeID             string             `json:"-"`
	ScopePath           string             `json:"scope_path,omitempty"`
	Name                string             `json:"name"`
	TargetCategory      RulesetCategory    `json:"target_category,omitempty"`
	Enforcement         RulesetEnforcement `json:"enforcement,omitempty"`
	RepoSelector        RepoSelector       `json:"repo_selector,omitempty"`
	RefSelector         RefSelector        `json:"ref_selector,omitempty"`
	DefaultBypassActors []BypassActor      `json:"default_bypass_actors,omitempty"`
	RequireBypassReason *bool              `json:"require_bypass_reason,omitempty"`
	Rules               []RulesetRule      `json:"rules"`
	ActorID             string             `json:"-"`
}

// UpdateRulesetInput carries partial/full update fields for PATCH /v1/{scope}/rulesets/{ruleset_id}.
type UpdateRulesetInput struct {
	ScopeType           RulesetScopeType    `json:"-"`
	ScopeID             string              `json:"-"`
	RulesetID           string              `json:"-"`
	ExpectedVersion     int64               `json:"-"`
	ScopePath           *string             `json:"scope_path,omitempty"`
	Name                *string             `json:"name,omitempty"`
	Enforcement         *RulesetEnforcement `json:"enforcement,omitempty"`
	RepoSelector        *RepoSelector       `json:"repo_selector,omitempty"`
	RefSelector         *RefSelector        `json:"ref_selector,omitempty"`
	DefaultBypassActors *[]BypassActor      `json:"default_bypass_actors,omitempty"`
	RequireBypassReason *bool               `json:"require_bypass_reason,omitempty"`
	Rules               *[]RulesetRule      `json:"rules,omitempty"`
	ActorID             string              `json:"-"`
}

// RulesetMutationResult wraps the saved Ruleset, optional published bundle_sha256, and any non-blocking save-time warnings.
type RulesetMutationResult struct {
	Ruleset      *Ruleset         `json:"ruleset"`
	BundleSHA256 string           `json:"bundle_sha256,omitempty"`
	Warnings     []RulesetWarning `json:"warnings,omitempty"`
}

// CreateRuleset validates, checks ADR-0007 §1.5 composition, persists, and refreshes materialized matches.
func (s *Service) CreateRuleset(ctx context.Context, in CreateRulesetInput) (*RulesetMutationResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	rsID, err := id.NewID()
	if err != nil {
		return nil, err
	}
	rsID = "rs_" + rsID

	rules := make([]RulesetRule, len(in.Rules))
	for i, r := range in.Rules {
		rid := strings.TrimSpace(r.ID)
		if rid == "" {
			gen, idErr := id.NewID()
			if idErr != nil {
				return nil, idErr
			}
			rid = "rr_" + gen
		}
		rules[i] = RulesetRule{
			ID:                        rid,
			TenantID:                  tenantID,
			RulesetID:                 rsID,
			RuleType:                  r.RuleType,
			Params:                    r.Params,
			BypassPolicy:              r.BypassPolicy,
			BypassActors:              cloneBypassActors(r.BypassActors),
			BypassDisallowedForAuthor: r.BypassDisallowedForAuthor,
			CreatedAt:                 now,
			UpdatedAt:                 now,
		}
	}

	rs := &Ruleset{
		ID:                  rsID,
		TenantID:            tenantID,
		ScopeType:           in.ScopeType,
		ScopeID:             in.ScopeID,
		ScopePath:           in.ScopePath,
		Name:                in.Name,
		TargetCategory:      in.TargetCategory,
		Enforcement:         in.Enforcement,
		PolicyVersion:       1,
		RepoSelector:        in.RepoSelector,
		RefSelector:         in.RefSelector,
		DefaultBypassActors: cloneBypassActors(in.DefaultBypassActors),
		RequireBypassReason: in.RequireBypassReason,
		Rules:               rules,
		CreatedBy:           strings.TrimSpace(in.ActorID),
		UpdatedBy:           strings.TrimSpace(in.ActorID),
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if rs.ScopePath == "" && rs.ScopeType == RulesetScopeOrg && s.repoDir != nil {
		if ancs, ancErr := s.repoDir.GetOrgAncestors(ctx, tenantID, rs.ScopeID); ancErr == nil && len(ancs) > 0 {
			rs.ScopePath = ancs[len(ancs)-1].OrgPath
		}
	}
	if err := NormalizeAndValidateRuleset(rs); err != nil {
		return nil, err
	}
	if err := s.validateRulesetBypassScope(ctx, tenantID, rs); err != nil {
		return nil, err
	}

	warnings, err := s.validateRulesetSaveComposition(ctx, tenantID, rs)
	if err != nil {
		return nil, err
	}
	if err := s.store.CreateRuleset(ctx, rs); err != nil {
		return nil, err
	}
	if err := s.recomputeMatchesForRuleset(ctx, tenantID, rs, nil); err != nil {
		return nil, err
	}
	bundleSHA, err := s.publishScopePolicy(ctx, tenantID, rs.ScopeType, rs.ScopeID)
	if err != nil {
		return nil, err
	}
	s.emitRulesetConfigAudit(ctx, tenantID, AuditActionCreate, rs.CreatedBy, rs.ScopeType, rs.ScopeID, rs.ID, nil, rs, rs.PolicyVersion, bundleSHA)
	if reasons := DetectRulesetDowngrade(nil, rs); len(reasons) > 0 {
		s.emitRulesetDowngraded(ctx, tenantID, AuditActionCreate, rs.CreatedBy, AuditActorHuman, rs.ScopeType, rs.ScopeID, rs.ID, rs.Name, rs.PolicyVersion, "", rs.Enforcement, reasons, nil)
	}
	return &RulesetMutationResult{Ruleset: rs, BundleSHA256: bundleSHA, Warnings: warnings}, nil
}

// GetRuleset fetches a single ruleset scoped to (tenant, scopeType, scopeID, rulesetID).
func (s *Service) GetRuleset(ctx context.Context, scopeType RulesetScopeType, scopeID, rulesetID string) (*Ruleset, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	rs, err := s.store.GetRuleset(ctx, tenantID, strings.TrimSpace(rulesetID))
	if err != nil {
		return nil, err
	}
	if rs.ScopeType != scopeType || rs.ScopeID != strings.TrimSpace(scopeID) {
		return nil, ErrNotFound
	}
	return rs, nil
}

// ListRulesets lists all rulesets owned by a specific scope.
func (s *Service) ListRulesets(ctx context.Context, scopeType RulesetScopeType, scopeID string) ([]*Ruleset, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListRulesetsByScope(ctx, tenantID, scopeType, strings.TrimSpace(scopeID))
}

// ListInheritedRulesets returns ancestor-org rulesets that apply to the given scope (ordered root -> parent).
// For repo scopes, only org rulesets matching the repository's selectors are returned.
// For org scopes, rulesets owned by strict ancestor orgs are returned.
func (s *Service) ListInheritedRulesets(ctx context.Context, scopeType RulesetScopeType, scopeID string) ([]*Ruleset, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return []*Ruleset{}, nil
	}
	if scopeType == RulesetScopeRepo {
		meta, _ := s.resolveRepoMetadata(ctx, tenantID, scopeID)
		layered, _, err := s.resolveLayeredRulesetsForRepo(ctx, tenantID, meta)
		if err != nil {
			return nil, err
		}
		out := make([]*Ruleset, 0, len(layered))
		for _, item := range layered {
			if item.Ruleset == nil || item.Ruleset.ScopeType == RulesetScopeRepo {
				continue
			}
			out = append(out, item.Ruleset)
		}
		return out, nil
	}
	if s.repoDir == nil {
		return []*Ruleset{}, nil
	}
	ancestors, err := s.repoDir.GetOrgAncestors(ctx, tenantID, scopeID)
	if err != nil || len(ancestors) == 0 {
		return []*Ruleset{}, nil
	}
	scopes := make([]RulesetScopeRef, 0, len(ancestors))
	depthByOrg := make(map[string]int, len(ancestors))
	for _, anc := range ancestors {
		if anc.OrgID == "" || anc.OrgID == scopeID {
			continue
		}
		scopes = append(scopes, RulesetScopeRef{ScopeType: RulesetScopeOrg, ScopeID: anc.OrgID})
		depthByOrg[anc.OrgID] = anc.Depth
	}
	if len(scopes) == 0 {
		return []*Ruleset{}, nil
	}
	byScope, err := s.fetchRulesetsByScope(ctx, tenantID, scopes)
	if err != nil {
		return nil, err
	}
	var out []*Ruleset
	for _, ref := range scopes {
		out = append(out, byScope[ref]...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		di := depthByOrg[out[i].ScopeID]
		dj := depthByOrg[out[j].ScopeID]
		if di != dj {
			return di < dj
		}
		return out[i].Name < out[j].Name
	})
	if out == nil {
		out = []*Ruleset{}
	}
	return out, nil
}

// UpdateRuleset enforces If-Match optimistic concurrency, validates composition, updates, and refreshes materialized matches.
func (s *Service) UpdateRuleset(ctx context.Context, in UpdateRulesetInput) (*RulesetMutationResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if in.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: If-Match policy_version header is required", ErrPreconditionFailed)
	}
	existing, err := s.GetRuleset(ctx, in.ScopeType, in.ScopeID, in.RulesetID)
	if err != nil {
		return nil, err
	}
	if existing.PolicyVersion != in.ExpectedVersion {
		return nil, ErrPreconditionFailed
	}

	prevMatchedRepos, _ := s.store.ListReposMatchedByRuleset(ctx, tenantID, existing.ID)
	now := s.now()
	updated := cloneRuleset(existing)
	if in.Name != nil {
		updated.Name = *in.Name
	}
	if in.ScopePath != nil {
		updated.ScopePath = *in.ScopePath
	}
	if in.Enforcement != nil {
		updated.Enforcement = *in.Enforcement
	}
	if in.RepoSelector != nil {
		updated.RepoSelector = *in.RepoSelector
	}
	if in.RefSelector != nil {
		updated.RefSelector = *in.RefSelector
	}
	if in.DefaultBypassActors != nil {
		updated.DefaultBypassActors = cloneBypassActors(*in.DefaultBypassActors)
	}
	if in.RequireBypassReason != nil {
		v := *in.RequireBypassReason
		updated.RequireBypassReason = &v
	}
	if in.Rules != nil {
		newRules := make([]RulesetRule, len(*in.Rules))
		for i, r := range *in.Rules {
			rid := strings.TrimSpace(r.ID)
			if rid == "" {
				gen, idErr := id.NewID()
				if idErr != nil {
					return nil, idErr
				}
				rid = "rr_" + gen
			}
			newRules[i] = RulesetRule{
				ID:                        rid,
				TenantID:                  tenantID,
				RulesetID:                 updated.ID,
				RuleType:                  r.RuleType,
				Params:                    r.Params,
				BypassPolicy:              r.BypassPolicy,
				BypassActors:              cloneBypassActors(r.BypassActors),
				BypassDisallowedForAuthor: r.BypassDisallowedForAuthor,
				CreatedAt:                 now,
				UpdatedAt:                 now,
			}
		}
		updated.Rules = newRules
	}
	updated.UpdatedBy = strings.TrimSpace(in.ActorID)
	updated.UpdatedAt = now

	if err := NormalizeAndValidateRuleset(updated); err != nil {
		return nil, err
	}
	if err := s.validateRulesetBypassScope(ctx, tenantID, updated); err != nil {
		return nil, err
	}
	warnings, err := s.validateRulesetSaveComposition(ctx, tenantID, updated)
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateRuleset(ctx, updated, in.ExpectedVersion); err != nil {
		return nil, err
	}
	if err := s.recomputeMatchesForRuleset(ctx, tenantID, updated, prevMatchedRepos); err != nil {
		return nil, err
	}
	bundleSHA, err := s.publishScopePolicy(ctx, tenantID, updated.ScopeType, updated.ScopeID)
	if err != nil {
		return nil, err
	}
	downgrades := DetectRulesetDowngrade(existing, updated)
	action := AuditActionUpdate
	if existing.Enforcement != updated.Enforcement {
		action = AuditActionEnforcementChange
	} else {
		for _, r := range downgrades {
			if r == DowngradeBypassListGrown || r == DowngradeExemptAdded {
				action = AuditActionBypassListChange
				break
			}
		}
	}
	s.emitRulesetConfigAudit(ctx, tenantID, action, updated.UpdatedBy, updated.ScopeType, updated.ScopeID, updated.ID, existing, updated, updated.PolicyVersion, bundleSHA)
	if len(downgrades) > 0 {
		s.emitRulesetDowngraded(ctx, tenantID, action, updated.UpdatedBy, AuditActorHuman, updated.ScopeType, updated.ScopeID, updated.ID, updated.Name, updated.PolicyVersion, existing.Enforcement, updated.Enforcement, downgrades, nil)
	}
	return &RulesetMutationResult{Ruleset: updated, BundleSHA256: bundleSHA, Warnings: warnings}, nil
}

// DeleteRuleset enforces If-Match optimistic concurrency, deletes the ruleset, and refreshes materialized matches.
func (s *Service) DeleteRuleset(ctx context.Context, scopeType RulesetScopeType, scopeID, rulesetID string, expectedVersion int64) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if expectedVersion < 1 {
		return fmt.Errorf("%w: If-Match policy_version header is required", ErrPreconditionFailed)
	}
	existing, _ := s.GetRuleset(ctx, scopeType, scopeID, rulesetID)
	prevMatchedRepos, _ := s.store.ListReposMatchedByRuleset(ctx, tenantID, strings.TrimSpace(rulesetID))
	if err := s.store.DeleteRuleset(ctx, tenantID, scopeType, strings.TrimSpace(scopeID), strings.TrimSpace(rulesetID), expectedVersion); err != nil {
		return err
	}
	repos := make([]RepoMetadata, 0, len(prevMatchedRepos))
	for _, repoID := range prevMatchedRepos {
		if meta, ok := s.resolveRepoMetadata(ctx, tenantID, repoID); ok {
			repos = append(repos, meta)
		}
	}
	_ = s.recomputeReposMatchesBatch(ctx, tenantID, repos)
	bundleSHA, err := s.publishScopePolicy(ctx, tenantID, scopeType, strings.TrimSpace(scopeID))
	if err != nil {
		return err
	}
	var beforeSnap any
	var prevName string
	var prevEnf RulesetEnforcement
	if existing != nil {
		beforeSnap = existing
		prevName = existing.Name
		prevEnf = existing.Enforcement
	}
	actor := actorIDFromContext(ctx)
	s.emitRulesetConfigAudit(ctx, tenantID, AuditActionDelete, actor, scopeType, strings.TrimSpace(scopeID), strings.TrimSpace(rulesetID), beforeSnap, nil, expectedVersion, bundleSHA)
	s.emitRulesetDowngraded(ctx, tenantID, AuditActionDelete, actor, AuditActorHuman, scopeType, strings.TrimSpace(scopeID), strings.TrimSpace(rulesetID), prevName, expectedVersion, prevEnf, EnforcementDisabled, []DowngradeReason{DowngradeRulesetDeleted}, nil)
	return nil
}

// RecordPolicyConfigMutation records a policy-relevant non-CRUD mutation (PROPERTY_CHANGE,
// REPO_RENAMED, REPO_MOVED, ORG_MOVED, DEFAULT_BRANCH_CHANGED, AUDIT_POLICY_CHANGE) into the
// scope's asynchronous config audit chain (ADR-0007 §4.2).
func (s *Service) RecordPolicyConfigMutation(
	ctx context.Context,
	action AuditConfigAction,
	actorID string,
	actorKind AuditActorKind,
	scopeType RulesetScopeType,
	scopeID string,
	before, after any,
	dedupID string,
) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if s.configAuditSink == nil {
		return nil
	}
	beforeRaw, err := marshalAuditSnapshot(before)
	if err != nil {
		return err
	}
	afterRaw, err := marshalAuditSnapshot(after)
	if err != nil {
		return err
	}
	rawID, err := id.NewID()
	if err != nil {
		return err
	}
	if actorKind == "" {
		actorKind = AuditActorHuman
	}
	s.configAuditSink.RecordConfigMutation(ctx, &RulesetAuditLogRecord{
		TenantID:   tenantID,
		ID:         "ral_" + rawID,
		Action:     action,
		ActorID:    strings.TrimSpace(actorID),
		ActorKind:  actorKind,
		ScopeType:  scopeType,
		ScopeID:    strings.TrimSpace(scopeID),
		BeforeJSON: beforeRaw,
		AfterJSON:  afterRaw,
		DedupID:    strings.TrimSpace(dedupID),
		OccurredAt: s.now().UTC().Truncate(time.Microsecond),
	})
	return nil
}

func (s *Service) validateRulesetBypassScope(ctx context.Context, tenantID string, rs *Ruleset) error {
	if rs == nil {
		return nil
	}
	var allActors []BypassActor
	allActors = append(allActors, rs.DefaultBypassActors...)
	for _, r := range rs.Rules {
		allActors = append(allActors, r.BypassActors...)
	}
	var teamRefs []string
	for _, a := range allActors {
		if a.ActorType == BypassActorTeam {
			teamRefs = append(teamRefs, a.ActorRef)
		}
	}
	if len(teamRefs) == 0 {
		return nil
	}
	if s.teamDir == nil {
		return &RulesetConflictError{
			Code:    "INVALID_ACTOR_SCOPE",
			Message: "team bypass actors cannot be validated because team directory is not configured",
			Err:     ErrInvalidActorScope,
		}
	}

	allowedOrgs := make(map[string]struct{})
	if rs.ScopeType == RulesetScopeOrg {
		allowedOrgs[rs.ScopeID] = struct{}{}
		if s.repoDir != nil {
			if ancs, err := s.repoDir.GetOrgAncestors(ctx, tenantID, rs.ScopeID); err == nil {
				for _, anc := range ancs {
					allowedOrgs[anc.OrgID] = struct{}{}
				}
			}
		}
	} else if s.repoDir != nil {
		if meta, err := s.repoDir.GetRepoMetadata(ctx, tenantID, rs.ScopeID); err == nil && meta != nil {
			if meta.OrgID != "" {
				allowedOrgs[meta.OrgID] = struct{}{}
			}
			for _, anc := range meta.OrgAncestors {
				allowedOrgs[anc.OrgID] = struct{}{}
			}
		}
	}

	for _, teamID := range dedupeTrimStrings(teamRefs) {
		ownerOrg, err := s.teamDir.GetTeamOwnerOrgID(ctx, tenantID, teamID)
		ownerOrg = strings.TrimSpace(ownerOrg)
		if err != nil || ownerOrg == "" {
			return &RulesetConflictError{
				Code:    "INVALID_ACTOR_SCOPE",
				Message: fmt.Sprintf("team %q cannot be resolved or is not owned at or above ruleset scope", teamID),
				Err:     ErrInvalidActorScope,
			}
		}
		if len(allowedOrgs) > 0 {
			if _, ok := allowedOrgs[ownerOrg]; !ok {
				return &RulesetConflictError{
					Code:    "INVALID_ACTOR_SCOPE",
					Message: fmt.Sprintf("team %q (owned by org %q) is not owned at or above ruleset scope %s:%s", teamID, ownerOrg, rs.ScopeType, rs.ScopeID),
					Err:     ErrInvalidActorScope,
				}
			}
		}
	}
	return nil
}

func (s *Service) publishScopePolicy(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (string, error) {
	if s.policyPublisher == nil {
		return "", nil
	}
	res, err := s.policyPublisher.PublishScope(ctx, tenantID, scopeType, scopeID)
	if err != nil {
		return "", err
	}
	return res.BundleSHA256, nil
}

func (s *Service) emitRulesetConfigAudit(
	ctx context.Context,
	tenantID string,
	action AuditConfigAction,
	actorID string,
	scopeType RulesetScopeType,
	scopeID string,
	rulesetID string,
	before, after any,
	policyVersion int64,
	bundleSHA256 string,
) {
	if s.configAuditSink == nil {
		return
	}
	beforeRaw, err := marshalAuditSnapshot(before)
	if err != nil {
		return
	}
	afterRaw, err := marshalAuditSnapshot(after)
	if err != nil {
		return
	}
	rawID, err := id.NewID()
	if err != nil {
		return
	}
	s.configAuditSink.RecordConfigMutation(ctx, &RulesetAuditLogRecord{
		TenantID:      tenantID,
		ID:            "ral_" + rawID,
		Action:        action,
		ActorID:       strings.TrimSpace(actorID),
		ActorKind:     AuditActorHuman,
		ScopeType:     scopeType,
		ScopeID:       strings.TrimSpace(scopeID),
		RulesetID:     strings.TrimSpace(rulesetID),
		BeforeJSON:    beforeRaw,
		AfterJSON:     afterRaw,
		PolicyVersion: policyVersion,
		BundleSHA256:  strings.TrimSpace(bundleSHA256),
		DedupID:       fmt.Sprintf("%s:%s:v%d:%s", action, rulesetID, policyVersion, rawID),
		OccurredAt:    s.now().UTC().Truncate(time.Microsecond),
	})
}

func (s *Service) emitRulesetDowngraded(
	ctx context.Context,
	tenantID string,
	action AuditConfigAction,
	actorID string,
	actorKind AuditActorKind,
	scopeType RulesetScopeType,
	scopeID string,
	rulesetID string,
	rulesetName string,
	policyVersion int64,
	prevEnforcement RulesetEnforcement,
	newEnforcement RulesetEnforcement,
	reasons []DowngradeReason,
	droppedRulesetIDs []string,
) {
	if s.events == nil || len(reasons) == 0 {
		return
	}
	rawID, err := id.NewID()
	if err != nil {
		return
	}
	var owners []string
	if s.ownersResolver != nil {
		owners = s.ownersResolver(ctx, tenantID, scopeType, scopeID)
	}
	if actorKind == "" {
		actorKind = AuditActorHuman
	}
	targetName := rulesetName
	if targetName == "" {
		targetName = rulesetID
	}
	if targetName == "" {
		targetName = scopeID
	}
	reasonStr := formatDowngradeReasons(reasons)
	payload := RulesetEnforcementDowngradedPayload{
		Priority:            EventPriorityHigh,
		Title:               fmt.Sprintf("Ruleset enforcement downgraded on %s (%s)", scopeID, targetName),
		BodySnippet:         fmt.Sprintf("Actor %s triggered %s on %s/%s (%s).", actorID, action, scopeType, scopeID, reasonStr),
		ThreadKey:           fmt.Sprintf("%s:%s:alert:downgrade:%s", tenantID, scopeID, rawID),
		ScopeType:           scopeType,
		ScopeID:             scopeID,
		RulesetID:           rulesetID,
		RulesetName:         rulesetName,
		PolicyVersion:       policyVersion,
		PreviousEnforcement: prevEnforcement,
		NewEnforcement:      newEnforcement,
		Reasons:             reasons,
		DroppedRulesetIDs:   droppedRulesetIDs,
		MutationAction:      action,
		ActorID:             strings.TrimSpace(actorID),
		ActorKind:           actorKind,
		CandidatePrincipals: owners,
		OccurredAt:          s.now().UTC().Truncate(time.Microsecond),
	}
	_ = s.events.Publish(ctx, EventRulesetEnforcementDowngraded, "evt_downgrade_"+rawID, tenantID, scopeID, strings.TrimSpace(actorID), payload)
}

// EmitDroppedRulesetsDowngrade emits a high-priority ruleset.enforcement_downgraded event
// when a property, rename, move, org-move, or default-branch mutation drops matching rulesets (ADR-0007 §4.2).
func (s *Service) EmitDroppedRulesetsDowngrade(
	ctx context.Context,
	action AuditConfigAction,
	actorID string,
	actorKind AuditActorKind,
	scopeType RulesetScopeType,
	scopeID string,
	droppedRulesetIDs []string,
) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	if len(droppedRulesetIDs) == 0 {
		return nil
	}
	s.emitRulesetDowngraded(
		ctx,
		tenantID,
		action,
		actorID,
		actorKind,
		scopeType,
		strings.TrimSpace(scopeID),
		"",
		"",
		0,
		EnforcementActive,
		EnforcementDisabled,
		[]DowngradeReason{DowngradeRulesetDroppedByMutate},
		droppedRulesetIDs,
	)
	return nil
}

func marshalAuditSnapshot(v any) ([]byte, error) {
	if v == nil {
		return []byte("{}"), nil
	}
	return CanonicalizeValue(v)
}

// GetEffectiveRules resolves all matching layered rulesets for (repoID, targetRef) and composes them per ADR-0007 §1.5.
func (s *Service) GetEffectiveRules(ctx context.Context, repoID, targetRef string) (*EffectiveRulesResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return nil, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	meta, _ := s.resolveRepoMetadata(ctx, tenantID, repoID)
	defaultBranch := meta.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	normRef := strings.TrimSpace(targetRef)
	if normRef == "" {
		normRef = NormalizeTargetRef(RulesetCategoryBranch, defaultBranch)
	} else if !strings.HasPrefix(normRef, "refs/") {
		normRef = NormalizeTargetRef(RulesetCategoryBranch, normRef)
	}

	layered, setVersion, err := s.resolveLayeredRulesetsForRepo(ctx, tenantID, meta)
	if err != nil {
		return nil, err
	}

	matchedForRef := make([]ScopedRuleset, 0, len(layered))
	for _, item := range layered {
		if item.Ruleset.Enforcement == EnforcementDisabled {
			continue
		}
		if MatchesRefSelector(item.Ruleset.TargetCategory, item.Ruleset.RefSelector, normRef, defaultBranch) {
			matchedForRef = append(matchedForRef, item)
		}
	}
	res := ComposeEffectiveRules(repoID, normRef, setVersion, matchedForRef)
	if len(res.CodeOwnersRules) > 0 {
		s.appendCodeOwnersUnsatisfiableWarnings(ctx, tenantID, repoID, normRef, res)
	}
	return res, nil
}

func (s *Service) appendCodeOwnersUnsatisfiableWarnings(
	ctx context.Context,
	tenantID, repoID, targetRef string,
	res *EffectiveRulesResult,
) {
	var groups []string
	if s.codeOwnersHealth != nil {
		if found, err := s.codeOwnersHealth.FindUnsatisfiableCodeOwnersGroups(ctx, tenantID, repoID, targetRef, res.CodeOwnersRules); err == nil {
			groups = append(groups, found...)
		}
	}
	if len(groups) == 0 {
		if qs, ok := s.store.(AuditQueryStore); ok {
			if rows, _, err := qs.QueryRuleEvaluations(ctx, RuleEvaluationQueryFilter{
				TenantID:  tenantID,
				RepoIDs:   []string{repoID},
				TargetRef: targetRef,
				Limit:     20,
			}); err == nil {
				seen := make(map[string]struct{})
				for _, row := range rows {
					if len(row.RulesetResultsJSON) == 0 {
						continue
					}
					var parsed NormalizedRulesetResults
					if err := json.Unmarshal(row.RulesetResultsJSON, &parsed); err != nil {
						continue
					}
					for _, ro := range parsed.RuleOutcomes {
						if ro.RuleType != string(RuleCodeOwnersReview) {
							continue
						}
						for _, req := range ro.UnmetRequirements {
							if strings.Contains(req, "CODEOWNERS_GROUP_UNSATISFIABLE") {
								if _, dup := seen[req]; !dup {
									seen[req] = struct{}{}
									groups = append(groups, req)
								}
							}
						}
					}
				}
			}
		}
	}
	if len(groups) == 0 {
		return
	}
	sort.Strings(groups)
	affected := make([]string, 0, len(res.CodeOwnersRules))
	seenRS := make(map[string]struct{}, len(res.CodeOwnersRules))
	for _, r := range res.CodeOwnersRules {
		if _, dup := seenRS[r.Provenance.RulesetID]; !dup {
			seenRS[r.Provenance.RulesetID] = struct{}{}
			affected = append(affected, r.Provenance.RulesetID)
		}
	}
	res.Warnings = append(res.Warnings, RulesetWarning{
		Code:                "CODEOWNERS_GROUP_UNSATISFIABLE",
		Message:             fmt.Sprintf("CODEOWNERS has unsatisfiable owner group(s) with no eligible approvers: %s", strings.Join(groups, ", ")),
		AffectedRulesetIDs:  affected,
		UnsatisfiableGroups: groups,
	})
}

// GetRulesetShadowImpact computes how many of the last N terminal decisions in scope
// an evaluate-mode ruleset would have blocked if switched to active (ADR-0007 §7.1).
func (s *Service) GetRulesetShadowImpact(
	ctx context.Context,
	scopeType RulesetScopeType,
	scopeID, rulesetID string,
	last int,
) (*ShadowImpactResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if last <= 0 {
		last = DefaultRuleInsightsLimit
	}
	if last > MaxRuleInsightsLimit {
		last = MaxRuleInsightsLimit
	}
	rs, err := s.GetRuleset(ctx, scopeType, scopeID, rulesetID)
	if err != nil {
		return nil, err
	}

	out := &ShadowImpactResult{
		RulesetID:        rs.ID,
		RulesetName:      rs.Name,
		ScopeType:        rs.ScopeType,
		ScopeID:          rs.ScopeID,
		Enforcement:      rs.Enforcement,
		WindowSize:       last,
		BlockedDecisions: []ShadowImpactDecision{},
	}

	qs, ok := s.store.(AuditQueryStore)
	if !ok {
		return out, nil
	}

	filter := RuleEvaluationQueryFilter{
		TenantID: tenantID,
		Limit:    last,
	}
	if scopeType == RulesetScopeRepo {
		filter.RepoIDs = []string{strings.TrimSpace(scopeID)}
	} else {
		var repoIDs []string
		if s.repoDir != nil {
			if repos, rErr := s.repoDir.ListReposInOrgSubtree(ctx, tenantID, strings.TrimSpace(scopeID)); rErr == nil {
				for _, r := range repos {
					if r.RepoID != "" {
						repoIDs = append(repoIDs, r.RepoID)
					}
				}
			}
		}
		if len(repoIDs) > 0 {
			filter.RepoIDs = repoIDs
		} else {
			filter.OrgIDs = []string{strings.TrimSpace(scopeID)}
		}
	}

	rows, _, err := qs.QueryRuleEvaluations(ctx, filter)
	if err != nil {
		return nil, err
	}
	out.TotalEvaluated = len(rows)

	for _, row := range rows {
		failingTypes := shadowFailingRuleTypesForRuleset(row, rs.ID)
		if len(failingTypes) == 0 {
			continue
		}
		out.WouldHaveBlocked++
		out.BlockedDecisions = append(out.BlockedDecisions, ShadowImpactDecision{
			EvaluationID:     row.ID,
			DecisionID:       row.DecisionID,
			RepoID:           row.RepoID,
			TargetRef:        row.TargetRef,
			EventKind:        row.EventKind,
			PullRequestID:    row.PullRequestID,
			PRNumber:         row.PRNumber,
			HeadCommitOID:    row.HeadCommitOID,
			ActorID:          row.ActorID,
			FailingRuleTypes: failingTypes,
			OccurredAt:       row.OccurredAt,
		})
	}
	return out, nil
}

func shadowFailingRuleTypesForRuleset(row *RuleEvaluationRecord, rulesetID string) []string {
	if row == nil || len(row.RulesetResultsJSON) == 0 {
		return nil
	}
	var parsed NormalizedRulesetResults
	if err := json.Unmarshal(row.RulesetResultsJSON, &parsed); err != nil {
		return nil
	}
	matched := false
	for _, ref := range parsed.Rulesets {
		if ref.RulesetID == rulesetID {
			matched = true
			break
		}
	}
	var failing []string
	seen := make(map[string]struct{})
	for _, ro := range parsed.RuleOutcomes {
		if ro.RulesetID != rulesetID {
			continue
		}
		upper := strings.ToUpper(strings.TrimSpace(ro.Result))
		if upper == "FAILED" || upper == "EVALUATE_FAILED" || upper == "FAIL" {
			rt := ro.RuleType
			if rt == "" {
				rt = ro.RuleID
			}
			if _, dup := seen[rt]; !dup {
				seen[rt] = struct{}{}
				failing = append(failing, rt)
			}
		}
	}
	if len(failing) == 0 && matched && row.ShadowResult == ShadowResultEvaluateFailed {
		failing = append(failing, "evaluate_failed")
	}
	sort.Strings(failing)
	return failing
}

// RecomputeRepoMatches recomputes and persists gate.repo_matched_rulesets for repo and returns the new ruleset_set_version.
func (s *Service) RecomputeRepoMatches(ctx context.Context, tenantID string, repo RepoMetadata) (string, error) {
	byScope, err := s.fetchRulesetsByScope(ctx, tenantID, collectUniqueRepoScopes([]RepoMetadata{repo}))
	if err != nil {
		return "", err
	}
	_, matches, setVersion := resolveLayeredFromScopeMap(tenantID, repo, byScope, s.now())
	if err := s.store.ReplaceRepoMatchedRulesets(ctx, tenantID, repo.RepoID, matches); err != nil {
		return "", err
	}
	s.OnRulesetVersionChanged(ctx, tenantID, repo.RepoID, setVersion)
	return setVersion, nil
}

// recomputeReposMatchesBatch recomputes and persists gate.repo_matched_rulesets for all repos in O(1) store calls.
func (s *Service) recomputeReposMatchesBatch(ctx context.Context, tenantID string, repos []RepoMetadata) error {
	if len(repos) == 0 {
		return nil
	}
	byScope, err := s.fetchRulesetsByScope(ctx, tenantID, collectUniqueRepoScopes(repos))
	if err != nil {
		return err
	}
	now := s.now()
	matchesByRepo := make(map[string][]RepoMatchedRuleset, len(repos))
	versionsByRepo := make(map[string]string, len(repos))
	for _, repo := range repos {
		_, matches, rsv := resolveLayeredFromScopeMap(tenantID, repo, byScope, now)
		matchesByRepo[repo.RepoID] = matches
		versionsByRepo[repo.RepoID] = rsv
	}
	if err := s.store.ReplaceReposMatchedRulesets(ctx, tenantID, matchesByRepo); err != nil {
		return err
	}
	for repoID, rsv := range versionsByRepo {
		s.OnRulesetVersionChanged(ctx, tenantID, repoID, rsv)
	}
	return nil
}

// RecomputeOnPolicyMutation refreshes gate.repo_matched_rulesets and republishes affected org PolicyData scopes
// after a property, rename, move, org-move, or default-branch change (ADR-0007 §5.2, §5.5).
func (s *Service) RecomputeOnPolicyMutation(ctx context.Context, req RulesetImpactRequest) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return err
	}
	orgScopes := make(map[string]struct{})
	addAncestors := func(ancs []OrgAncestor) {
		for _, a := range ancs {
			if strings.TrimSpace(a.OrgID) != "" {
				orgScopes[a.OrgID] = struct{}{}
			}
		}
	}
	if s.repoDir != nil && strings.TrimSpace(req.OldOrgPath) != "" {
		if ancs, ancErr := s.repoDir.GetOrgAncestorsByPath(ctx, tenantID, req.OldOrgPath); ancErr == nil {
			addAncestors(ancs)
		}
	}

	if req.MutationKind == PolicyMutationOrgMove && s.repoDir != nil {
		ancs, ancErr := s.repoDir.GetOrgAncestorsByPath(ctx, tenantID, req.NewOrgPath)
		if ancErr == nil && len(ancs) > 0 {
			addAncestors(ancs)
			repos, listErr := s.repoDir.ListReposInOrgSubtree(ctx, tenantID, ancs[len(ancs)-1].OrgID)
			if listErr != nil {
				return listErr
			}
			if err := s.recomputeReposMatchesBatch(ctx, tenantID, repos); err != nil {
				return err
			}
			for _, repo := range repos {
				addAncestors(repo.OrgAncestors)
			}
		}
	} else if strings.TrimSpace(req.RepoID) != "" {
		meta, _ := s.resolveRepoMetadata(ctx, tenantID, req.RepoID)
		if _, err := s.RecomputeRepoMatches(ctx, tenantID, meta); err != nil {
			return err
		}
		addAncestors(meta.OrgAncestors)
	}

	if s.policyPublisher == nil || len(orgScopes) == 0 {
		return nil
	}
	orgIDs := make([]string, 0, len(orgScopes))
	for orgID := range orgScopes {
		orgIDs = append(orgIDs, orgID)
	}
	sort.Strings(orgIDs)
	for _, orgID := range orgIDs {
		bundleSHA, pubErr := s.publishScopePolicy(ctx, tenantID, RulesetScopeOrg, orgID)
		if pubErr != nil {
			return pubErr
		}
		if action := auditActionForPolicyMutation(req.MutationKind); action != "" {
			s.emitRulesetConfigAudit(ctx, tenantID, action, req.ActorID, RulesetScopeOrg, orgID, "", nil, map[string]any{
				"mutation_kind": req.MutationKind,
				"repo_id":       req.RepoID,
				"bundle_sha256": bundleSHA,
			}, 0, bundleSHA)
		}
	}
	return nil
}

func auditActionForPolicyMutation(kind PolicyMutationKind) AuditConfigAction {
	switch kind {
	case PolicyMutationPropertyChange:
		return AuditActionPropertyChange
	case PolicyMutationRepoRename:
		return AuditActionRepoRenamed
	case PolicyMutationRepoMove:
		return AuditActionRepoMoved
	case PolicyMutationOrgMove:
		return AuditActionOrgMoved
	case PolicyMutationDefaultBranchChange:
		return AuditActionDefaultBranchChanged
	default:
		return ""
	}
}

// GetRepoCutoverStatus returns the per-repository legacy-to-native ruleset cutover status (ADR-0007 §6).
func (s *Service) GetRepoCutoverStatus(ctx context.Context, repoID string) (*RepoCutoverStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.cutover == nil {
		return &RepoCutoverStatus{
			TenantID:             tenantID,
			RepoID:               strings.TrimSpace(repoID),
			State:                CutoverStateLegacy,
			PushEnforced:         false,
			ShowNotEnforcedBadge: true,
			UpdatedAt:            s.now(),
		}, nil
	}
	return s.cutover.GetStatus(ctx, tenantID, repoID)
}

// CutoverRepo switches a repository from legacy Wasm branch hooks to Core's native ruleset chain.
func (s *Service) CutoverRepo(ctx context.Context, repoID, actorID string) (*RepoCutoverStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.cutover == nil {
		return nil, errors.New("cutover orchestrator is not configured")
	}
	return s.cutover.CutoverRepo(ctx, tenantID, repoID, actorID)
}

// RollbackRepoCutover restores legacy Wasm hooks and reverts a repository's cutover status.
func (s *Service) RollbackRepoCutover(ctx context.Context, repoID, actorID, reason string) (*RepoCutoverStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if s.cutover == nil {
		return nil, errors.New("cutover orchestrator is not configured")
	}
	return s.cutover.RollbackRepo(ctx, tenantID, repoID, actorID, reason)
}

// CheckRulesetImpact implements POST /v1/rulesets/impact (ADR-0007 §1.3, §7.1):
// evaluates which active/evaluate rulesets would be added or dropped by a proposed policy-relevant mutation
// and verifies server-side that actorID holds admin on every dropped ruleset's owning scope.
func (s *Service) CheckRulesetImpact(ctx context.Context, req RulesetImpactRequest) (*RulesetImpactResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if req.TenantID != "" && !tenant.Match(tenantID, req.TenantID) {
		return nil, ErrTenantMismatch
	}
	actorID := strings.TrimSpace(req.ActorID)

	beforeSet := make(map[string]*Ruleset)
	afterSet := make(map[string]*Ruleset)

	switch req.MutationKind {
	case PolicyMutationPropertyChange, PolicyMutationRepoRename, PolicyMutationRepoMove, PolicyMutationDefaultBranchChange:
		repoID := strings.TrimSpace(req.RepoID)
		if repoID == "" {
			return nil, fmt.Errorf("%w: repo_id is required for %s", ErrInvalidArgument, req.MutationKind)
		}
		baseMeta, _ := s.resolveRepoMetadata(ctx, tenantID, repoID)
		beforeMeta := cloneRepoMetadata(baseMeta)
		afterMeta := cloneRepoMetadata(baseMeta)

		if req.OldFullName != "" {
			beforeMeta.FullPath = req.OldFullName
		}
		if req.NewFullName != "" {
			afterMeta.FullPath = req.NewFullName
		}
		if req.OldOrgPath != "" {
			beforeMeta.OrgPath = req.OldOrgPath
			if s.repoDir != nil {
				if ancs, ancErr := s.repoDir.GetOrgAncestorsByPath(ctx, tenantID, req.OldOrgPath); ancErr == nil {
					beforeMeta.OrgAncestors = ancs
					if len(ancs) > 0 {
						beforeMeta.OrgID = ancs[len(ancs)-1].OrgID
					}
				}
			}
		}
		if req.NewOrgPath != "" {
			afterMeta.OrgPath = req.NewOrgPath
			if s.repoDir != nil {
				if ancs, ancErr := s.repoDir.GetOrgAncestorsByPath(ctx, tenantID, req.NewOrgPath); ancErr == nil {
					afterMeta.OrgAncestors = ancs
					if len(ancs) > 0 {
						afterMeta.OrgID = ancs[len(ancs)-1].OrgID
					}
				}
			} else if req.OldOrgPath != "" && req.NewOrgPath != req.OldOrgPath {
				afterMeta.OrgAncestors = filterAncestorsByPathPrefix(afterMeta.OrgAncestors, req.NewOrgPath)
			}
		}
		if req.BeforeProperties != nil {
			beforeMeta.CustomProps = req.BeforeProperties
		}
		if req.AfterProperties != nil {
			afterMeta.CustomProps = req.AfterProperties
		}
		if req.OldDefaultBranch != "" {
			beforeMeta.DefaultBranch = req.OldDefaultBranch
		}
		if req.NewDefaultBranch != "" {
			afterMeta.DefaultBranch = req.NewDefaultBranch
		}

		if err := s.collectRepoImpactSets(ctx, tenantID, req.MutationKind, beforeMeta, afterMeta, beforeSet, afterSet); err != nil {
			return nil, err
		}

	case PolicyMutationOrgMove:
		if s.repoDir == nil {
			return &RulesetImpactResponse{Allowed: true}, nil
		}
		oldPath := strings.Trim(strings.TrimSpace(req.OldOrgPath), "/")
		if oldPath == "" {
			oldPath = strings.Trim(strings.TrimSpace(req.OrgPath), "/")
		}
		newPath := strings.Trim(strings.TrimSpace(req.NewOrgPath), "/")
		if oldPath == "" || newPath == "" {
			return nil, fmt.Errorf("%w: old_org_path and new_org_path are required for org_moved", ErrInvalidArgument)
		}
		oldAncs, ancErr := s.repoDir.GetOrgAncestorsByPath(ctx, tenantID, oldPath)
		if ancErr != nil || len(oldAncs) == 0 {
			return &RulesetImpactResponse{Allowed: true}, nil
		}
		movedOrg := oldAncs[len(oldAncs)-1]
		newParentPath := parentOrgPath(newPath)
		var newAncs []OrgAncestor
		if newParentPath != "" {
			if pAncs, pErr := s.repoDir.GetOrgAncestorsByPath(ctx, tenantID, newParentPath); pErr == nil {
				newAncs = append(newAncs, pAncs...)
			}
		}
		newAncs = append(newAncs, OrgAncestor{
			OrgID:   movedOrg.OrgID,
			OrgPath: newPath,
			Depth:   len(newAncs),
		})

		repos, listErr := s.repoDir.ListReposInOrgSubtree(ctx, tenantID, movedOrg.OrgID)
		if listErr != nil {
			return nil, listErr
		}
		if len(repos) > 0 {
			afterRepos := make([]RepoMetadata, len(repos))
			allRepos := make([]RepoMetadata, 0, len(repos)*2)
			for i, repo := range repos {
				afterRepo := cloneRepoMetadata(repo)
				afterRepo.FullPath = replacePathPrefix(repo.FullPath, oldPath, newPath)
				afterRepo.OrgPath = replacePathPrefix(repo.OrgPath, oldPath, newPath)
				afterRepo.OrgAncestors = rebuildSubtreeAncestors(repo.OrgAncestors, movedOrg.OrgID, newAncs, oldPath, newPath)
				afterRepos[i] = afterRepo
				allRepos = append(allRepos, repo, afterRepo)
			}
			byScope, fetchErr := s.fetchRulesetsByScope(ctx, tenantID, collectUniqueRepoScopes(allRepos))
			if fetchErr != nil {
				return nil, fetchErr
			}
			for i, repo := range repos {
				collectRepoImpactSetsFromScopeMap(tenantID, PolicyMutationOrgMove, repo, afterRepos[i], byScope, beforeSet, afterSet)
			}
		}

	default:
		return nil, fmt.Errorf("%w: unsupported mutation_kind %q", ErrInvalidArgument, req.MutationKind)
	}

	resp := &RulesetImpactResponse{Allowed: true}
	for id := range beforeSet {
		resp.BeforeRulesetIDs = append(resp.BeforeRulesetIDs, id)
	}
	for id := range afterSet {
		resp.AfterRulesetIDs = append(resp.AfterRulesetIDs, id)
		if _, existed := beforeSet[id]; !existed {
			resp.AddedRulesetIDs = append(resp.AddedRulesetIDs, id)
		}
	}
	sort.Strings(resp.BeforeRulesetIDs)
	sort.Strings(resp.AfterRulesetIDs)
	sort.Strings(resp.AddedRulesetIDs)

	var dropped []*Ruleset
	for id, rs := range beforeSet {
		if _, still := afterSet[id]; !still {
			dropped = append(dropped, rs)
		}
	}
	sortRulesetsDeterministic(dropped)

	reqScopesSeen := make(map[string]struct{})
	var missingScopes []string
	for _, rs := range dropped {
		resp.DroppedRulesets = append(resp.DroppedRulesets, DroppedRuleset{
			RulesetID:   rs.ID,
			Name:        rs.Name,
			ScopeType:   string(rs.ScopeType),
			ScopeID:     rs.ScopeID,
			ScopePath:   rs.ScopePath,
			Enforcement: string(rs.Enforcement),
		})
		scopeKey := string(rs.ScopeType) + ":" + rs.ScopeID
		if _, seen := reqScopesSeen[scopeKey]; !seen {
			reqScopesSeen[scopeKey] = struct{}{}
			resp.RequiredScopes = append(resp.RequiredScopes, scopeKey)
			if s.scopeAuth != nil {
				var allowed bool
				var authErr error
				switch {
				case actorID == "":
					allowed = false
				case rs.ScopeType == RulesetScopeOrg:
					allowed, authErr = s.scopeAuth.CheckOrgRole(ctx, tenantID, actorID, rs.ScopeID, rbac.RoleAdmin)
				default:
					allowed, authErr = s.scopeAuth.CheckRepoRole(ctx, tenantID, actorID, rs.ScopeID, rbac.RoleAdmin)
				}
				if authErr != nil || !allowed {
					missingScopes = append(missingScopes, scopeKey)
				}
			}
		}
	}
	sort.Strings(resp.RequiredScopes)

	if len(missingScopes) > 0 {
		sort.Strings(missingScopes)
		resp.Allowed = false
		resp.Code = "POLICY_SCOPE_REQUIRED"
		resp.Reason = fmt.Sprintf("mutation drops active/evaluate rulesets requiring admin on scopes: %s", strings.Join(missingScopes, ", "))
		return resp, &PolicyScopeRequiredError{Response: resp}
	}
	return resp, nil
}

// MigrateBranchPolicies runs idempotent migration from legacy gate.branch_policies to repo-scoped Branch rulesets.
func (s *Service) MigrateBranchPolicies(ctx context.Context) (int, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return 0, err
	}
	return s.store.MigrateBranchPolicies(ctx, tenantID)
}

func (s *Service) syncBranchPolicyToRuleset(ctx context.Context, bp *BranchPolicy) error {
	if bp == nil {
		return nil
	}
	rs := BranchPolicyToRuleset(bp)
	existing, err := s.store.GetRulesetBySourceBranchPolicy(ctx, bp.TenantID, bp.ID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if err := s.store.CreateRuleset(ctx, rs); err != nil && !errors.Is(err, ErrDuplicateRulesetName) {
			return err
		}
	} else {
		rs.ID = existing.ID
		rs.CreatedAt = existing.CreatedAt
		for i := range rs.Rules {
			rs.Rules[i].RulesetID = existing.ID
		}
		if err := s.store.UpdateRuleset(ctx, rs, existing.PolicyVersion); err != nil {
			return err
		}
	}
	meta, _ := s.resolveRepoMetadata(ctx, bp.TenantID, bp.RepoID)
	_, err = s.RecomputeRepoMatches(ctx, bp.TenantID, meta)
	return err
}

func (s *Service) collectRepoImpactSets(
	ctx context.Context,
	tenantID string,
	kind PolicyMutationKind,
	beforeMeta, afterMeta RepoMetadata,
	beforeSet, afterSet map[string]*Ruleset,
) error {
	byScope, err := s.fetchRulesetsByScope(ctx, tenantID, collectUniqueRepoScopes([]RepoMetadata{beforeMeta, afterMeta}))
	if err != nil {
		return err
	}
	collectRepoImpactSetsFromScopeMap(tenantID, kind, beforeMeta, afterMeta, byScope, beforeSet, afterSet)
	return nil
}

func collectRepoImpactSetsFromScopeMap(
	tenantID string,
	kind PolicyMutationKind,
	beforeMeta, afterMeta RepoMetadata,
	byScope map[RulesetScopeRef][]*Ruleset,
	beforeSet, afterSet map[string]*Ruleset,
) {
	beforeLayered, _, _ := resolveLayeredFromScopeMap(tenantID, beforeMeta, byScope, time.Time{})
	afterLayered, _, _ := resolveLayeredFromScopeMap(tenantID, afterMeta, byScope, time.Time{})
	if kind == PolicyMutationDefaultBranchChange {
		oldRef := NormalizeTargetRef(RulesetCategoryBranch, beforeMeta.DefaultBranch)
		newRef := NormalizeTargetRef(RulesetCategoryBranch, afterMeta.DefaultBranch)
		for _, item := range beforeLayered {
			if item.Ruleset.Enforcement == EnforcementDisabled {
				continue
			}
			if MatchesRefSelector(item.Ruleset.TargetCategory, item.Ruleset.RefSelector, oldRef, beforeMeta.DefaultBranch) {
				beforeSet[item.Ruleset.ID] = item.Ruleset
			}
		}
		for _, item := range afterLayered {
			if item.Ruleset.Enforcement == EnforcementDisabled {
				continue
			}
			// Check whether the old default branch still remains protected after changing default branch.
			if MatchesRefSelector(item.Ruleset.TargetCategory, item.Ruleset.RefSelector, oldRef, afterMeta.DefaultBranch) {
				afterSet[item.Ruleset.ID] = item.Ruleset
			}
			// Also note rulesets newly covering the new default branch.
			if newRef != oldRef && MatchesRefSelector(item.Ruleset.TargetCategory, item.Ruleset.RefSelector, newRef, afterMeta.DefaultBranch) {
				if _, already := beforeSet[item.Ruleset.ID]; !already {
					afterSet[item.Ruleset.ID] = item.Ruleset
				}
			}
		}
		return
	}
	for _, item := range beforeLayered {
		if item.Ruleset.Enforcement != EnforcementDisabled {
			beforeSet[item.Ruleset.ID] = item.Ruleset
		}
	}
	for _, item := range afterLayered {
		if item.Ruleset.Enforcement != EnforcementDisabled {
			afterSet[item.Ruleset.ID] = item.Ruleset
		}
	}
}

func (s *Service) validateRulesetSaveComposition(ctx context.Context, tenantID string, cand *Ruleset) ([]RulesetWarning, error) {
	if cand.Enforcement != EnforcementActive {
		return nil, nil
	}
	if cand.ScopeType == RulesetScopeRepo {
		meta, _ := s.resolveRepoMetadata(ctx, tenantID, cand.ScopeID)
		layered, _, err := s.resolveLayeredRulesetsForRepo(ctx, tenantID, meta)
		if err != nil {
			return nil, err
		}
		return ValidateSaveTimeComposition(
			ScopedRuleset{Ruleset: cand, ScopeDepth: repoScopeDepth},
			layered,
			meta.RepoID,
			meta.DefaultBranch,
		)
	}

	// Org-scoped ruleset: check against ancestors + same-scope + every matched repo in subtree.
	candDepth := 0
	var ancestorScopes []RulesetScopeRef
	depthByScope := map[RulesetScopeRef]int{}
	if s.repoDir != nil {
		if ancs, ancErr := s.repoDir.GetOrgAncestors(ctx, tenantID, cand.ScopeID); ancErr == nil && len(ancs) > 0 {
			for _, anc := range ancs {
				ref := RulesetScopeRef{ScopeType: RulesetScopeOrg, ScopeID: anc.OrgID}
				ancestorScopes = append(ancestorScopes, ref)
				depthByScope[ref] = anc.Depth
				if anc.OrgID == cand.ScopeID {
					candDepth = anc.Depth
				}
			}
		}
	}
	if len(ancestorScopes) == 0 {
		ref := RulesetScopeRef{ScopeType: RulesetScopeOrg, ScopeID: cand.ScopeID}
		ancestorScopes = append(ancestorScopes, ref)
		depthByScope[ref] = 0
	}

	// Collect matched repos in the org subtree up front so we fetch all required scopes in one batched query.
	var matchedRepos []RepoMetadata
	if s.repoDir != nil {
		repos, listErr := s.repoDir.ListReposInOrgSubtree(ctx, tenantID, cand.ScopeID)
		if listErr != nil {
			return nil, listErr
		}
		for _, repo := range repos {
			if MatchesRepoSelector(cand.RepoSelector, repo, cand.ScopeID, cand.ScopePath) {
				matchedRepos = append(matchedRepos, repo)
			}
		}
	}

	byScope, err := s.fetchRulesetsByScope(ctx, tenantID, collectUniqueRepoScopes(matchedRepos, ancestorScopes...))
	if err != nil {
		return nil, err
	}

	// Validate against ancestor + same-scope rulesets even when no repos are registered yet.
	var layeredScope []ScopedRuleset
	for _, sc := range ancestorScopes {
		for _, rs := range byScope[sc] {
			layeredScope = append(layeredScope, ScopedRuleset{
				Ruleset:    rs,
				ScopeDepth: depthByScope[sc],
			})
		}
	}
	var allWarnings []RulesetWarning
	w, err := ValidateSaveTimeComposition(ScopedRuleset{Ruleset: cand, ScopeDepth: candDepth}, layeredScope, "", "main")
	if err != nil {
		return nil, err
	}
	allWarnings = append(allWarnings, w...)

	// Validate against every repo in the org subtree that matches cand's RepoSelector (catches descendant conflicts).
	for _, repo := range matchedRepos {
		layered, _, _ := resolveLayeredFromScopeMap(tenantID, repo, byScope, time.Time{})
		rw, rErr := ValidateSaveTimeComposition(
			ScopedRuleset{Ruleset: cand, ScopeDepth: candDepth},
			layered,
			repo.RepoID,
			repo.DefaultBranch,
		)
		if rErr != nil {
			return nil, rErr
		}
		allWarnings = append(allWarnings, rw...)
	}
	return dedupeWarnings(allWarnings), nil
}

func (s *Service) recomputeMatchesForRuleset(ctx context.Context, tenantID string, rs *Ruleset, prevMatchedRepos []string) error {
	repoSet := make(map[string]RepoMetadata)
	for _, repoID := range prevMatchedRepos {
		meta, _ := s.resolveRepoMetadata(ctx, tenantID, repoID)
		repoSet[repoID] = meta
	}
	if rs.ScopeType == RulesetScopeRepo {
		meta, _ := s.resolveRepoMetadata(ctx, tenantID, rs.ScopeID)
		repoSet[rs.ScopeID] = meta
	} else if s.repoDir != nil {
		repos, err := s.repoDir.ListReposInOrgSubtree(ctx, tenantID, rs.ScopeID)
		if err != nil {
			return err
		}
		for _, repo := range repos {
			repoSet[repo.RepoID] = repo
		}
	}
	repos := make([]RepoMetadata, 0, len(repoSet))
	for _, meta := range repoSet {
		repos = append(repos, meta)
	}
	return s.recomputeReposMatchesBatch(ctx, tenantID, repos)
}

func (s *Service) resolveRepoMetadata(ctx context.Context, tenantID, repoID string) (RepoMetadata, bool) {
	if s.repoDir != nil {
		if m, err := s.repoDir.GetRepoMetadata(ctx, tenantID, repoID); err == nil && m != nil {
			return *m, true
		}
	}
	return RepoMetadata{
		TenantID:      tenantID,
		RepoID:        repoID,
		DefaultBranch: "main",
	}, false
}

func (s *Service) resolveLayeredRulesetsForRepo(ctx context.Context, tenantID string, repo RepoMetadata) ([]ScopedRuleset, string, error) {
	byScope, err := s.fetchRulesetsByScope(ctx, tenantID, collectUniqueRepoScopes([]RepoMetadata{repo}))
	if err != nil {
		return nil, "", err
	}
	layered, _, setVersion := resolveLayeredFromScopeMap(tenantID, repo, byScope, time.Time{})
	return layered, setVersion, nil
}

func (s *Service) fetchRulesetsByScope(ctx context.Context, tenantID string, scopes []RulesetScopeRef) (map[RulesetScopeRef][]*Ruleset, error) {
	byScope := make(map[RulesetScopeRef][]*Ruleset, len(scopes))
	if len(scopes) == 0 {
		return byScope, nil
	}
	rulesets, err := s.store.ListRulesetsByScopes(ctx, tenantID, scopes)
	if err != nil {
		return nil, err
	}
	for _, rs := range rulesets {
		ref := RulesetScopeRef{ScopeType: rs.ScopeType, ScopeID: rs.ScopeID}
		byScope[ref] = append(byScope[ref], rs)
	}
	return byScope, nil
}

func collectUniqueRepoScopes(repos []RepoMetadata, extra ...RulesetScopeRef) []RulesetScopeRef {
	seen := make(map[RulesetScopeRef]struct{}, len(repos)+len(extra))
	out := make([]RulesetScopeRef, 0, len(repos)+len(extra))
	add := func(ref RulesetScopeRef) {
		if _, ok := seen[ref]; ok {
			return
		}
		seen[ref] = struct{}{}
		out = append(out, ref)
	}
	for _, ref := range extra {
		add(ref)
	}
	for _, repo := range repos {
		for _, anc := range repo.OrgAncestors {
			add(RulesetScopeRef{ScopeType: RulesetScopeOrg, ScopeID: anc.OrgID})
		}
		add(RulesetScopeRef{ScopeType: RulesetScopeRepo, ScopeID: repo.RepoID})
	}
	return out
}

func resolveLayeredFromScopeMap(
	tenantID string,
	repo RepoMetadata,
	byScope map[RulesetScopeRef][]*Ruleset,
	now time.Time,
) ([]ScopedRuleset, []RepoMatchedRuleset, string) {
	scopes, depthByScope, pathByOrg := buildRepoScopes(repo)
	var layered []ScopedRuleset
	var matches []RepoMatchedRuleset
	for _, sc := range scopes {
		for _, rs := range byScope[sc] {
			if rs.Enforcement == EnforcementDisabled {
				continue
			}
			if rs.ScopeType == RulesetScopeOrg {
				orgPath := rs.ScopePath
				if orgPath == "" {
					orgPath = pathByOrg[rs.ScopeID]
				}
				if !MatchesRepoSelector(rs.RepoSelector, repo, rs.ScopeID, orgPath) {
					continue
				}
			}
			depth := depthByScope[sc]
			layered = append(layered, ScopedRuleset{Ruleset: rs, ScopeDepth: depth})
			matches = append(matches, RepoMatchedRuleset{
				ID:             "rmr_" + repo.RepoID + "_" + rs.ID,
				TenantID:       tenantID,
				RepoID:         repo.RepoID,
				RulesetID:      rs.ID,
				ScopeType:      rs.ScopeType,
				ScopeID:        rs.ScopeID,
				ScopeDepth:     depth,
				TargetCategory: rs.TargetCategory,
				Enforcement:    rs.Enforcement,
				PolicyVersion:  rs.PolicyVersion,
				UpdatedAt:      now,
			})
		}
	}
	setVersion := ComputeRulesetSetVersion(matches)
	for i := range matches {
		matches[i].RulesetSetVersion = setVersion
	}
	return layered, matches, setVersion
}

func buildRepoScopes(repo RepoMetadata) ([]RulesetScopeRef, map[RulesetScopeRef]int, map[string]string) {
	scopes := make([]RulesetScopeRef, 0, len(repo.OrgAncestors)+1)
	depthByScope := make(map[RulesetScopeRef]int, len(repo.OrgAncestors)+1)
	pathByOrg := make(map[string]string, len(repo.OrgAncestors))
	for _, anc := range repo.OrgAncestors {
		ref := RulesetScopeRef{ScopeType: RulesetScopeOrg, ScopeID: anc.OrgID}
		scopes = append(scopes, ref)
		depthByScope[ref] = anc.Depth
		pathByOrg[anc.OrgID] = anc.OrgPath
	}
	repoRef := RulesetScopeRef{ScopeType: RulesetScopeRepo, ScopeID: repo.RepoID}
	scopes = append(scopes, repoRef)
	depthByScope[repoRef] = repoScopeDepth
	return scopes, depthByScope, pathByOrg
}

func filterAncestorsByPathPrefix(ancs []OrgAncestor, newOrgPath string) []OrgAncestor {
	normNew := strings.Trim(strings.TrimSpace(newOrgPath), "/")
	var out []OrgAncestor
	for _, a := range ancs {
		p := strings.Trim(a.OrgPath, "/")
		if p == normNew || strings.HasPrefix(normNew, p+"/") {
			out = append(out, a)
		}
	}
	return out
}

func parentOrgPath(orgPath string) string {
	idx := strings.LastIndex(orgPath, "/")
	if idx <= 0 {
		return ""
	}
	return orgPath[:idx]
}

func replacePathPrefix(fullPath, oldPrefix, newPrefix string) string {
	full := strings.Trim(fullPath, "/")
	if full == oldPrefix {
		return newPrefix
	}
	if strings.HasPrefix(full, oldPrefix+"/") {
		return newPrefix + strings.TrimPrefix(full, oldPrefix)
	}
	return full
}

func rebuildSubtreeAncestors(existing []OrgAncestor, movedOrgID string, newPrefix []OrgAncestor, oldPath, newPath string) []OrgAncestor {
	out := append([]OrgAncestor(nil), newPrefix...)
	foundMoved := false
	for _, anc := range existing {
		if anc.OrgID == movedOrgID {
			foundMoved = true
			continue
		}
		if foundMoved {
			out = append(out, OrgAncestor{
				OrgID:   anc.OrgID,
				OrgPath: replacePathPrefix(anc.OrgPath, oldPath, newPath),
				Depth:   len(out),
			})
		}
	}
	return out
}

func dedupeWarnings(in []RulesetWarning) []RulesetWarning {
	if len(in) <= 1 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]RulesetWarning, 0, len(in))
	for _, w := range in {
		key := w.Code + "\x00" + w.Message + "\x00" + strings.Join(w.AffectedRulesetIDs, ",") + "\x00" + strings.Join(w.AffectedRepoIDs, ",")
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, w)
	}
	return out
}
