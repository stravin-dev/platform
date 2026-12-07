package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

const (
	// CorePolicySchemaVersionV1 matches Core's internal/hooks/ruleset.PolicySchemaVersionV1.
	CorePolicySchemaVersionV1 = 1

	// CorePolicyEnvelopeVersionV1 matches Core's internal/hooks/ruleset.PolicyEnvelopeVersionV1.
	CorePolicyEnvelopeVersionV1 = 1

	// CorePolicyFailModeClosed enforces fail-closed evaluation on stravin-node (ADR-0007 §5.5).
	CorePolicyFailModeClosed = "closed"

	maxCoreAdminResponseBytes = 1 << 20 // 1 MiB
)

// CorePolicyData matches stravin-dev/core/internal/hooks/ruleset.PolicyData wire format exactly.
type CorePolicyData struct {
	SchemaVersion int                 `json:"schema_version"`
	TenantID      string              `json:"tenant_id"`
	ScopeType     string              `json:"scope_type"`
	ScopeID       string              `json:"scope_id"`
	BundleSHA256  string              `json:"bundle_sha256,omitempty"`
	Rulesets      []CorePolicyRuleset `json:"rulesets"`
}

// CorePolicyRuleset matches stravin-dev/core/internal/hooks/ruleset.Ruleset wire format.
type CorePolicyRuleset struct {
	RulesetID           string                  `json:"ruleset_id"`
	Name                string                  `json:"name,omitempty"`
	PolicyVersion       int64                   `json:"policy_version"`
	TargetCategory      string                  `json:"target_category"`
	Enforcement         string                  `json:"enforcement"`
	RepoTarget          *CorePolicyRepoTarget   `json:"repo_target,omitempty"`
	RefSelector         CorePolicyRefSelector   `json:"ref_selector,omitempty"`
	DefaultBypassActors []CorePolicyBypassActor `json:"default_bypass_actors,omitempty"`
	RequireBypassReason *bool                   `json:"require_bypass_reason,omitempty"`
	Rules               []CorePolicyRule        `json:"rules"`
}

// CorePolicyRepoTarget matches stravin-dev/core/internal/hooks/ruleset.RepoTarget.
// Symbolic ~ALL org targeting uses MatchAll: true + optional ExcludedRepoIDs (ADR-0007 §5.2).
type CorePolicyRepoTarget struct {
	MatchAll        bool     `json:"match_all,omitempty"`
	IncludedRepoIDs []string `json:"included_repo_ids,omitempty"`
	ExcludedRepoIDs []string `json:"excluded_repo_ids,omitempty"`
}

// CorePolicyRefSelector matches stravin-dev/core/internal/hooks/ruleset.RefSelector.
type CorePolicyRefSelector struct {
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

// CorePolicyBypassActor matches stravin-dev/core/internal/hooks/ruleset.BypassActor.
// Actors are always symbolic references (never expanded to member user IDs).
type CorePolicyBypassActor struct {
	ActorType    string `json:"actor_type"`
	ActorRef     string `json:"actor_ref"`
	BypassMode   string `json:"bypass_mode"`
	ExemptReason string `json:"exempt_reason,omitempty"`
}

// CorePolicyRule matches stravin-dev/core/internal/hooks/ruleset.Rule.
type CorePolicyRule struct {
	RuleID       string                  `json:"rule_id"`
	Type         string                  `json:"type"`
	BypassPolicy string                  `json:"bypass_policy,omitempty"`
	BypassActors []CorePolicyBypassActor `json:"bypass_actors,omitempty"`
	Params       CorePolicyRuleParams    `json:"params,omitempty"`
}

// CorePolicyRuleParams matches stravin-dev/core/internal/hooks/ruleset.RuleParams.
type CorePolicyRuleParams struct {
	Pattern                   string   `json:"pattern,omitempty"`
	Operator                  string   `json:"operator,omitempty"`
	Negate                    bool     `json:"negate,omitempty"`
	Patterns                  []string `json:"patterns,omitempty"`
	Extensions                []string `json:"extensions,omitempty"`
	Exceptions                []string `json:"exceptions,omitempty"`
	MaxPathLength             int      `json:"max_path_length,omitempty"`
	MaxFileSizeBytes          int64    `json:"max_file_size_bytes,omitempty"`
	UpdateAllowsFetchAndMerge bool     `json:"update_allows_fetch_and_merge,omitempty"`
}

// CorePolicyEnvelope matches stravin-dev/core/internal/hooks/ruleset.PolicyEnvelope wire format.
type CorePolicyEnvelope struct {
	EnvelopeVersion int             `json:"envelope_version"`
	Alg             string          `json:"alg"`
	Kid             string          `json:"kid"`
	BundleSHA256    string          `json:"bundle_sha256"`
	SignatureB64    string          `json:"signature_b64"`
	Payload         json.RawMessage `json:"payload"`
}

// EnvelopeSigningInput builds the exact domain-separated signing input verified by Core
// (core/internal/hooks/ruleset/envelope.go: EnvelopeSigningInput).
func EnvelopeSigningInput(version int, alg, kid, bundleSHA256 string) []byte {
	return []byte(fmt.Sprintf("stravin-policy-envelope-v%d\n%s\n%s\n%s", version, alg, kid, strings.ToLower(bundleSHA256)))
}

// ValidateCorePolicyData checks structural and security invariants matching Core's PolicyData.Validate().
func ValidateCorePolicyData(p CorePolicyData) error {
	if p.SchemaVersion != CorePolicySchemaVersionV1 {
		return fmt.Errorf("%w: unsupported policy schema_version %d", ErrInvalidArgument, p.SchemaVersion)
	}
	if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.ScopeID) == "" {
		return fmt.Errorf("%w: tenant_id and scope_id are required", ErrInvalidArgument)
	}
	if p.ScopeType != string(RulesetScopeOrg) && p.ScopeType != string(RulesetScopeRepo) {
		return fmt.Errorf("%w: invalid scope_type %q", ErrInvalidArgument, p.ScopeType)
	}
	for _, rs := range p.Rulesets {
		if strings.TrimSpace(rs.RulesetID) == "" {
			return fmt.Errorf("%w: ruleset_id is required", ErrInvalidArgument)
		}
		switch RulesetCategory(rs.TargetCategory) {
		case RulesetCategoryBranch, RulesetCategoryTag, RulesetCategoryPush:
		default:
			return fmt.Errorf("%w: ruleset %q invalid target_category %q", ErrInvalidArgument, rs.RulesetID, rs.TargetCategory)
		}
		switch RulesetEnforcement(rs.Enforcement) {
		case EnforcementActive, EnforcementEvaluate, EnforcementDisabled:
		default:
			return fmt.Errorf("%w: ruleset %q invalid enforcement %q", ErrInvalidArgument, rs.RulesetID, rs.Enforcement)
		}
		for _, a := range rs.DefaultBypassActors {
			if err := validateCoreBypassActor(p.ScopeType, a); err != nil {
				return err
			}
		}
		for _, r := range rs.Rules {
			if strings.TrimSpace(r.RuleID) == "" || strings.TrimSpace(r.Type) == "" {
				return fmt.Errorf("%w: rule_id and type are required", ErrInvalidArgument)
			}
			for _, a := range r.BypassActors {
				if err := validateCoreBypassActor(p.ScopeType, a); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateCoreBypassActor(scopeType string, a CorePolicyBypassActor) error {
	switch a.ActorType {
	case "org_role", "team", "user", "app":
	case "repo_role":
		if scopeType != string(RulesetScopeRepo) {
			return fmt.Errorf("%w: repo_role bypass actor is forbidden on org-scoped rulesets", ErrInvalidArgument)
		}
	default:
		return fmt.Errorf("%w: invalid bypass actor_type %q", ErrInvalidArgument, a.ActorType)
	}
	if strings.TrimSpace(a.ActorRef) == "" {
		return fmt.Errorf("%w: bypass actor_ref is required", ErrInvalidArgument)
	}
	switch a.BypassMode {
	case "always", "pull_request_only":
	case "exempt":
		if a.ActorType != "app" {
			return fmt.Errorf("%w: exempt bypass_mode is allowed only for app actors", ErrInvalidArgument)
		}
		if strings.TrimSpace(a.ExemptReason) == "" {
			return fmt.Errorf("%w: exempt bypass_mode requires non-empty exempt_reason", ErrInvalidArgument)
		}
	default:
		return fmt.Errorf("%w: invalid bypass_mode %q", ErrInvalidArgument, a.BypassMode)
	}
	return nil
}

// SignPolicyEnvelope serializes policy deterministically, hashes the exact payload bytes,
// and signs the canonical envelope input using Gate's crypto-agile MergeSigningKey.
func SignPolicyEnvelope(policy CorePolicyData, signer MergeSigningKey) ([]byte, string, error) {
	if signer == nil {
		return nil, "", fmt.Errorf("%w: signing key is required", ErrInvalidArgument)
	}
	alg := strings.TrimSpace(signer.Alg())
	kid := strings.TrimSpace(signer.KID())
	if alg == "" || strings.EqualFold(alg, "none") || kid == "" {
		return nil, "", fmt.Errorf("%w: signer requires valid alg and kid", ErrInvalidArgument)
	}
	if policy.Rulesets == nil {
		policy.Rulesets = []CorePolicyRuleset{}
	}
	policy.BundleSHA256 = ""
	if err := ValidateCorePolicyData(policy); err != nil {
		return nil, "", err
	}

	payloadBytes, err := json.Marshal(policy)
	if err != nil {
		return nil, "", fmt.Errorf("marshal policy data: %w", err)
	}
	sum := sha256.Sum256(payloadBytes)
	bundleSHA := hex.EncodeToString(sum[:])

	signingInput := EnvelopeSigningInput(CorePolicyEnvelopeVersionV1, alg, kid, bundleSHA)
	sig, err := signer.Sign(signingInput)
	if err != nil {
		return nil, "", fmt.Errorf("sign policy envelope: %w", err)
	}

	env := CorePolicyEnvelope{
		EnvelopeVersion: CorePolicyEnvelopeVersionV1,
		Alg:             alg,
		Kid:             kid,
		BundleSHA256:    bundleSHA,
		SignatureB64:    base64.RawURLEncoding.EncodeToString(sig),
		Payload:         payloadBytes,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, "", fmt.Errorf("marshal policy envelope: %w", err)
	}
	return raw, bundleSHA, nil
}

// VerifyPolicyEnvelope verifies a signed CorePolicyEnvelope against Gate's JWKSManager
// using constant-time digest and tenant/scope checks.
func VerifyPolicyEnvelope(
	rawEnvelope []byte,
	jwks *JWKSManager,
	expectedTenantID string,
	expectedScopeType RulesetScopeType,
	expectedScopeID string,
) (CorePolicyData, string, error) {
	if jwks == nil {
		return CorePolicyData{}, "", fmt.Errorf("%w: JWKS manager is required", ErrInvalidArgument)
	}
	if len(rawEnvelope) == 0 {
		return CorePolicyData{}, "", fmt.Errorf("%w: empty policy envelope", ErrInvalidArgument)
	}
	var env CorePolicyEnvelope
	if err := json.Unmarshal(rawEnvelope, &env); err != nil {
		return CorePolicyData{}, "", fmt.Errorf("%w: parse policy envelope: %w", ErrInvalidArgument, err)
	}
	if env.EnvelopeVersion != CorePolicyEnvelopeVersionV1 {
		return CorePolicyData{}, "", fmt.Errorf("%w: unsupported envelope_version %d", ErrInvalidArgument, env.EnvelopeVersion)
	}
	if strings.TrimSpace(env.Alg) == "" || strings.EqualFold(strings.TrimSpace(env.Alg), "none") {
		return CorePolicyData{}, "", fmt.Errorf("%w: unsupported alg %q", ErrInvalidArgument, env.Alg)
	}
	if len(env.Payload) == 0 {
		return CorePolicyData{}, "", fmt.Errorf("%w: empty payload", ErrInvalidArgument)
	}

	actualSum := sha256.Sum256(env.Payload)
	actualSHA := hex.EncodeToString(actualSum[:])
	envSHA := strings.ToLower(strings.TrimSpace(env.BundleSHA256))
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(envSHA)) != 1 {
		return CorePolicyData{}, "", fmt.Errorf("%w: bundle_sha256 mismatch", ErrInvalidArgument)
	}

	key, ok := jwks.KeyByID(env.Kid)
	if !ok || key == nil || key.Alg() != env.Alg {
		return CorePolicyData{}, "", fmt.Errorf("%w: unknown or mismatched signing key %q", ErrInvalidArgument, env.Kid)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(env.SignatureB64))
	if err != nil || len(sigBytes) == 0 {
		return CorePolicyData{}, "", fmt.Errorf("%w: invalid signature_b64", ErrInvalidArgument)
	}
	signingInput := EnvelopeSigningInput(env.EnvelopeVersion, env.Alg, env.Kid, actualSHA)
	if !key.Verify(signingInput, sigBytes) {
		return CorePolicyData{}, "", fmt.Errorf("%w: policy envelope signature mismatch", ErrInvalidArgument)
	}

	var policy CorePolicyData
	if err := json.Unmarshal(env.Payload, &policy); err != nil {
		return CorePolicyData{}, "", fmt.Errorf("%w: decode policy payload: %w", ErrInvalidArgument, err)
	}
	if err := ValidateCorePolicyData(policy); err != nil {
		return CorePolicyData{}, "", err
	}
	if !tenant.Match(expectedTenantID, policy.TenantID) {
		return CorePolicyData{}, "", ErrTenantMismatch
	}
	if policy.ScopeType != string(expectedScopeType) ||
		subtle.ConstantTimeCompare([]byte(policy.ScopeID), []byte(expectedScopeID)) != 1 {
		return CorePolicyData{}, "", fmt.Errorf("%w: scope mismatch (%s/%s != %s/%s)",
			ErrInvalidArgument, policy.ScopeType, policy.ScopeID, expectedScopeType, expectedScopeID)
	}
	policy.BundleSHA256 = actualSHA
	return policy, actualSHA, nil
}

// ConfigureRulesetPolicyRequest matches Core's POST /v1/admin/ruleset-policy JSON contract.
type ConfigureRulesetPolicyRequest struct {
	TenantID       string          `json:"tenant_id"`
	ScopeType      string          `json:"scope_type"`
	ScopeID        string          `json:"scope_id"`
	FailMode       string          `json:"fail_mode"`
	PolicyEnvelope json.RawMessage `json:"policy_envelope"`
}

// ConfigureRulesetPolicyResponse matches Core's ConfigureRulesetPolicyResult JSON contract.
type ConfigureRulesetPolicyResponse struct {
	TenantID     string `json:"tenant_id"`
	ScopeType    string `json:"scope_type"`
	ScopeID      string `json:"scope_id"`
	BundleSHA256 string `json:"bundle_sha256"`
	S3Key        string `json:"s3_key"`
	FailMode     string `json:"fail_mode"`
}

// CoreAdminClient is the narrow seam for publishing signed PolicyData envelopes to Core.
type CoreAdminClient interface {
	ConfigureRulesetPolicy(ctx context.Context, req ConfigureRulesetPolicyRequest) (*ConfigureRulesetPolicyResponse, error)
}

// HTTPCoreAdminClient calls Core's authenticated HTTP Admin API (POST /v1/admin/ruleset-policy).
type HTTPCoreAdminClient struct {
	baseURL    string
	adminToken string
	httpClient *http.Client
}

// NewHTTPCoreAdminClient creates an authenticated HTTP client for Core's Admin API.
func NewHTTPCoreAdminClient(baseURL, adminToken string) *HTTPCoreAdminClient {
	return &HTTPCoreAdminClient{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		adminToken: strings.TrimSpace(adminToken),
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

// ConfigureRulesetPolicy publishes a signed PolicyEnvelope to Core with fail_mode="closed".
func (c *HTTPCoreAdminClient) ConfigureRulesetPolicy(ctx context.Context, req ConfigureRulesetPolicyRequest) (*ConfigureRulesetPolicyResponse, error) {
	if c == nil || c.baseURL == "" {
		return nil, errors.New("core admin client base URL is not configured")
	}
	req.FailMode = CorePolicyFailModeClosed
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal ConfigureRulesetPolicy request: %w", err)
	}
	endpoint := c.baseURL + "/v1/admin/ruleset-policy"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body)) //nolint:gosec // operator-configured internal Core Admin API URL
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.adminToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.adminToken)
	}
	resp, err := c.httpClient.Do(httpReq) //nolint:gosec // operator-configured internal Core Admin API URL
	if err != nil {
		return nil, fmt.Errorf("call core ConfigureRulesetPolicy: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxCoreAdminResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read core ConfigureRulesetPolicy response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("core ConfigureRulesetPolicy returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var out ConfigureRulesetPolicyResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("decode Core ConfigureRulesetPolicy response: %w", err)
	}
	return &out, nil
}

// PublishedPolicyRecord stores the last envelope accepted by MemoryCoreAdminClient.
type PublishedPolicyRecord struct {
	TenantID       string
	ScopeType      RulesetScopeType
	ScopeID        string
	BundleSHA256   string
	S3Key          string
	FailMode       string
	PolicyEnvelope []byte
	PublishedAt    time.Time
}

// MemoryCoreAdminClient is a thread-safe in-memory CoreAdminClient for unit and integration tests.
type MemoryCoreAdminClient struct {
	mu       sync.RWMutex
	jwks     *JWKSManager
	policies map[string]PublishedPolicyRecord
	counts   map[string]int
	failNext error
	failFor  map[string]error
}

// NewMemoryCoreAdminClient creates an in-memory CoreAdminClient that optionally verifies envelopes with jwks.
func NewMemoryCoreAdminClient(jwks *JWKSManager) *MemoryCoreAdminClient {
	return &MemoryCoreAdminClient{
		jwks:     jwks,
		policies: make(map[string]PublishedPolicyRecord),
		counts:   make(map[string]int),
		failFor:  make(map[string]error),
	}
}

func policyScopeMapKey(tenantID string, scopeType RulesetScopeType, scopeID string) string {
	return strings.TrimSpace(tenantID) + "|" + string(scopeType) + "|" + strings.TrimSpace(scopeID)
}

// SetFailNext injects an error returned on the next ConfigureRulesetPolicy call.
func (m *MemoryCoreAdminClient) SetFailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext = err
}

// SetFailForScope injects an error for a specific scope.
func (m *MemoryCoreAdminClient) SetFailForScope(tenantID string, scopeType RulesetScopeType, scopeID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := policyScopeMapKey(tenantID, scopeType, scopeID)
	if err == nil {
		delete(m.failFor, key)
		return
	}
	m.failFor[key] = err
}

// ConfigureRulesetPolicy verifies and records the published PolicyEnvelope in memory.
func (m *MemoryCoreAdminClient) ConfigureRulesetPolicy(_ context.Context, req ConfigureRulesetPolicyRequest) (*ConfigureRulesetPolicyResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failNext != nil {
		err := m.failNext
		m.failNext = nil
		return nil, err
	}
	key := policyScopeMapKey(req.TenantID, RulesetScopeType(req.ScopeType), req.ScopeID)
	if err, exists := m.failFor[key]; exists {
		return nil, err
	}
	if req.FailMode != "" && req.FailMode != CorePolicyFailModeClosed {
		return nil, fmt.Errorf("%w: fail_mode must be closed", ErrInvalidArgument)
	}

	var bundleSHA string
	if m.jwks != nil {
		_, sha, err := VerifyPolicyEnvelope(req.PolicyEnvelope, m.jwks, req.TenantID, RulesetScopeType(req.ScopeType), req.ScopeID)
		if err != nil {
			return nil, err
		}
		bundleSHA = sha
	} else {
		var env CorePolicyEnvelope
		if err := json.Unmarshal(req.PolicyEnvelope, &env); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(env.Payload)
		bundleSHA = hex.EncodeToString(sum[:])
	}

	s3Key := "policies/" + bundleSHA + ".json"
	envCopy := append([]byte(nil), req.PolicyEnvelope...)
	m.policies[key] = PublishedPolicyRecord{
		TenantID:       req.TenantID,
		ScopeType:      RulesetScopeType(req.ScopeType),
		ScopeID:        req.ScopeID,
		BundleSHA256:   bundleSHA,
		S3Key:          s3Key,
		FailMode:       CorePolicyFailModeClosed,
		PolicyEnvelope: envCopy,
		PublishedAt:    time.Now().UTC(),
	}
	m.counts[key]++

	return &ConfigureRulesetPolicyResponse{
		TenantID:     req.TenantID,
		ScopeType:    req.ScopeType,
		ScopeID:      req.ScopeID,
		BundleSHA256: bundleSHA,
		S3Key:        s3Key,
		FailMode:     CorePolicyFailModeClosed,
	}, nil
}

// GetPublishedPolicy returns the latest published PolicyEnvelope record for a scope.
func (m *MemoryCoreAdminClient) GetPublishedPolicy(tenantID string, scopeType RulesetScopeType, scopeID string) (PublishedPolicyRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.policies[policyScopeMapKey(tenantID, scopeType, scopeID)]
	return rec, ok
}

// PublishCount returns how many times a scope was published.
func (m *MemoryCoreAdminClient) PublishCount(tenantID string, scopeType RulesetScopeType, scopeID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.counts[policyScopeMapKey(tenantID, scopeType, scopeID)]
}

// PublishScopeResult summarizes a completed scope PolicyData publish to Core.
type PublishScopeResult struct {
	TenantID     string           `json:"tenant_id"`
	ScopeType    RulesetScopeType `json:"scope_type"`
	ScopeID      string           `json:"scope_id"`
	BundleSHA256 string           `json:"bundle_sha256"`
	S3Key        string           `json:"s3_key"`
	RulesetCount int              `json:"ruleset_count"`
	PublishedAt  time.Time        `json:"published_at"`
}

// PolicyPublisher compiles per-scope data-only PolicyData documents, signs them via Gate's
// crypto-agile JWKSManager, and publishes them to Core's ConfigureRulesetPolicy Admin API (ADR-0007 §5.5).
type PolicyPublisher struct {
	store     Store
	repoDir   RepoDirectory
	jwks      *JWKSManager
	coreAdmin CoreAdminClient
	now       func() time.Time
}

// NewPolicyPublisher constructs a PolicyPublisher.
func NewPolicyPublisher(store Store, repoDir RepoDirectory, jwks *JWKSManager, coreAdmin CoreAdminClient) *PolicyPublisher {
	return &PolicyPublisher{
		store:     store,
		repoDir:   repoDir,
		jwks:      jwks,
		coreAdmin: coreAdmin,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// BuildScopePolicy compiles a deterministic, data-only CorePolicyData document for one scope.
func (p *PolicyPublisher) BuildScopePolicy(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (CorePolicyData, error) {
	tenantID = strings.TrimSpace(tenantID)
	scopeID = strings.TrimSpace(scopeID)
	if tenantID == "" || scopeID == "" {
		return CorePolicyData{}, fmt.Errorf("%w: tenant_id and scope_id are required", ErrInvalidArgument)
	}
	if scopeType != RulesetScopeOrg && scopeType != RulesetScopeRepo {
		return CorePolicyData{}, fmt.Errorf("%w: invalid scope_type %q", ErrInvalidArgument, scopeType)
	}

	rulesets, err := p.store.ListRulesetsByScope(ctx, tenantID, scopeType, scopeID)
	if err != nil {
		return CorePolicyData{}, fmt.Errorf("list rulesets for scope %s/%s: %w", scopeType, scopeID, err)
	}

	sort.Slice(rulesets, func(i, j int) bool { return rulesets[i].ID < rulesets[j].ID })

	var subtreeRepos []RepoMetadata
	var subtreeLoaded bool
	loadSubtree := func() []RepoMetadata {
		if subtreeLoaded || p.repoDir == nil || scopeType != RulesetScopeOrg {
			return subtreeRepos
		}
		subtreeLoaded = true
		if repos, listErr := p.repoDir.ListReposInOrgSubtree(ctx, tenantID, scopeID); listErr == nil {
			subtreeRepos = repos
		}
		return subtreeRepos
	}

	compiled := make([]CorePolicyRuleset, 0, len(rulesets))
	for _, rs := range rulesets {
		if rs == nil || rs.Enforcement == EnforcementDisabled {
			continue
		}
		if !tenant.Match(tenantID, rs.TenantID) {
			continue
		}

		var repoTarget *CorePolicyRepoTarget
		if scopeType == RulesetScopeOrg {
			rt, rtErr := p.buildOrgRepoTarget(ctx, tenantID, rs, loadSubtree)
			if rtErr != nil {
				return CorePolicyData{}, rtErr
			}
			repoTarget = rt
		}

		coreRules, defaultBypass, reqReason := compileCoreRules(rs)
		compiled = append(compiled, CorePolicyRuleset{
			RulesetID:           rs.ID,
			Name:                rs.Name,
			PolicyVersion:       rs.PolicyVersion,
			TargetCategory:      string(rs.TargetCategory),
			Enforcement:         string(rs.Enforcement),
			RepoTarget:          repoTarget,
			RefSelector:         CorePolicyRefSelector{Include: sortedStringsCopy(rs.RefSelector.Include), Exclude: sortedStringsCopy(rs.RefSelector.Exclude)},
			DefaultBypassActors: defaultBypass,
			RequireBypassReason: reqReason,
			Rules:               coreRules,
		})
	}

	return CorePolicyData{
		SchemaVersion: CorePolicySchemaVersionV1,
		TenantID:      tenantID,
		ScopeType:     string(scopeType),
		ScopeID:       scopeID,
		Rulesets:      compiled,
	}, nil
}

// PublishScope compiles, signs, and publishes a single scope's PolicyData to Core (fail_mode="closed").
func (p *PolicyPublisher) PublishScope(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (*PublishScopeResult, error) {
	if p == nil || p.store == nil || p.jwks == nil || p.coreAdmin == nil {
		return nil, errors.New("policy publisher is not fully configured")
	}
	policy, err := p.BuildScopePolicy(ctx, tenantID, scopeType, scopeID)
	if err != nil {
		return nil, err
	}
	key, err := p.jwks.ActiveKey()
	if err != nil {
		return nil, err
	}
	rawEnvelope, bundleSHA, err := SignPolicyEnvelope(policy, key)
	if err != nil {
		return nil, err
	}
	resp, err := p.coreAdmin.ConfigureRulesetPolicy(ctx, ConfigureRulesetPolicyRequest{
		TenantID:       policy.TenantID,
		ScopeType:      policy.ScopeType,
		ScopeID:        policy.ScopeID,
		FailMode:       CorePolicyFailModeClosed,
		PolicyEnvelope: rawEnvelope,
	})
	if err != nil {
		return nil, err
	}
	if resp.BundleSHA256 != "" && subtle.ConstantTimeCompare([]byte(strings.ToLower(resp.BundleSHA256)), []byte(bundleSHA)) != 1 {
		return nil, fmt.Errorf("core returned mismatched bundle_sha256 %q (expected %q)", resp.BundleSHA256, bundleSHA)
	}
	return &PublishScopeResult{
		TenantID:     policy.TenantID,
		ScopeType:    scopeType,
		ScopeID:      policy.ScopeID,
		BundleSHA256: bundleSHA,
		S3Key:        resp.S3Key,
		RulesetCount: len(policy.Rulesets),
		PublishedAt:  p.now(),
	}, nil
}

func (p *PolicyPublisher) buildOrgRepoTarget(
	ctx context.Context,
	tenantID string,
	rs *Ruleset,
	loadSubtree func() []RepoMetadata,
) (*CorePolicyRepoTarget, error) {
	sel := rs.RepoSelector

	// Pure symbolic ~ALL org targeting (ADR-0007 §5.2): never enumerate repo IDs.
	if sel.MatchAll && len(sel.Properties) == 0 && len(sel.ExcludePaths) == 0 {
		return &CorePolicyRepoTarget{
			MatchAll:        true,
			ExcludedRepoIDs: sortedStringsCopy(sel.ExcludedRepoIDs),
		}, nil
	}

	// Symbolic ~ALL with path exclusions: keep MatchAll=true and append path-excluded repos.
	if sel.MatchAll && len(sel.Properties) == 0 && len(sel.ExcludePaths) > 0 {
		excluded := make(map[string]struct{}, len(sel.ExcludedRepoIDs))
		for _, id := range sel.ExcludedRepoIDs {
			excluded[id] = struct{}{}
		}
		for _, repo := range loadSubtree() {
			if !MatchesRepoSelector(sel, repo, rs.ScopeID, rs.ScopePath) {
				excluded[repo.RepoID] = struct{}{}
			}
		}
		excludedList := make([]string, 0, len(excluded))
		for id := range excluded {
			excludedList = append(excludedList, id)
		}
		sort.Strings(excludedList)
		return &CorePolicyRepoTarget{
			MatchAll:        true,
			ExcludedRepoIDs: excludedList,
		}, nil
	}

	// Explicit repo_ids, include_paths, or property filters: use materialized gate.repo_matched_rulesets.
	matched, err := p.store.ListReposMatchedByRuleset(ctx, tenantID, rs.ID)
	if err != nil {
		return nil, fmt.Errorf("list matched repos for ruleset %s: %w", rs.ID, err)
	}
	if len(matched) == 0 && len(sel.RepoIDs) > 0 && len(sel.Properties) == 0 && len(sel.IncludePaths) == 0 {
		matched = sel.RepoIDs
	}
	return &CorePolicyRepoTarget{
		IncludedRepoIDs: sortedStringsCopy(matched),
	}, nil
}

func compileCoreRules(rs *Ruleset) ([]CorePolicyRule, []CorePolicyBypassActor, *bool) {
	sortedRules := append([]RulesetRule(nil), rs.Rules...)
	sort.Slice(sortedRules, func(i, j int) bool { return sortedRules[i].ID < sortedRules[j].ID })

	var (
		out           = make([]CorePolicyRule, 0, len(sortedRules))
		defaultBypass = bypassActorsToCore(rs.DefaultBypassActors)
		reqReason     = rs.RequireBypassReason
	)
	for _, r := range sortedRules {
		if !isCoreEnforceableRuleType(r.RuleType) {
			continue
		}
		var meta struct {
			BypassPolicy              string                  `json:"bypass_policy"`
			BypassActors              []CorePolicyBypassActor `json:"bypass_actors"`
			DefaultBypassActors       []CorePolicyBypassActor `json:"default_bypass_actors"`
			RequireBypassReason       *bool                   `json:"require_bypass_reason"`
			Pattern                   string                  `json:"pattern"`
			Operator                  string                  `json:"operator"`
			Negate                    bool                    `json:"negate"`
			Patterns                  []string                `json:"patterns"`
			Extensions                []string                `json:"extensions"`
			Exceptions                []string                `json:"exceptions"`
			MaxPathLength             int                     `json:"max_path_length"`
			MaxFileSizeBytes          int64                   `json:"max_file_size_bytes"`
			UpdateAllowsFetchAndMerge bool                    `json:"update_allows_fetch_and_merge"`
		}
		if len(r.Params) > 0 {
			_ = json.Unmarshal(r.Params, &meta)
		}
		if len(meta.DefaultBypassActors) > 0 && len(defaultBypass) == 0 {
			defaultBypass = meta.DefaultBypassActors
		}
		if meta.RequireBypassReason != nil && reqReason == nil {
			reqReason = meta.RequireBypassReason
		}
		bypassPolicy := strings.TrimSpace(string(r.BypassPolicy))
		if bypassPolicy == "" {
			bypassPolicy = strings.TrimSpace(meta.BypassPolicy)
		}
		bypassActors := bypassActorsToCore(r.BypassActors)
		if len(bypassActors) == 0 && len(meta.BypassActors) > 0 {
			bypassActors = meta.BypassActors
		}
		out = append(out, CorePolicyRule{
			RuleID:       r.ID,
			Type:         string(r.RuleType),
			BypassPolicy: bypassPolicy,
			BypassActors: bypassActors,
			Params: CorePolicyRuleParams{
				Pattern:                   meta.Pattern,
				Operator:                  meta.Operator,
				Negate:                    meta.Negate,
				Patterns:                  sortedStringsCopy(meta.Patterns),
				Extensions:                sortedStringsCopy(meta.Extensions),
				Exceptions:                sortedStringsCopy(meta.Exceptions),
				MaxPathLength:             meta.MaxPathLength,
				MaxFileSizeBytes:          meta.MaxFileSizeBytes,
				UpdateAllowsFetchAndMerge: meta.UpdateAllowsFetchAndMerge,
			},
		})
	}
	return out, defaultBypass, reqReason
}

func bypassActorsToCore(in []BypassActor) []CorePolicyBypassActor {
	if len(in) == 0 {
		return nil
	}
	out := make([]CorePolicyBypassActor, 0, len(in))
	for _, a := range in {
		out = append(out, CorePolicyBypassActor{
			ActorType:    string(a.ActorType),
			ActorRef:     a.ActorRef,
			BypassMode:   string(a.BypassMode),
			ExemptReason: a.ExemptReason,
		})
	}
	return out
}

func isCoreEnforceableRuleType(rt RuleType) bool {
	switch rt {
	case RuleCreation, RuleUpdate, RuleDeletion, RuleNonFastForward,
		RulePullRequestApprovals, RuleCodeOwnersReview, RuleRequiredStatusChecks, RuleMergeQueue,
		RuleRequiredLinearHistory, RuleRequiredSignatures, RuleRequiredSignoff,
		RuleCommitMessagePattern, RuleCommitAuthorEmailPattern, RuleCommitterEmailPattern,
		RuleBranchNamePattern, RuleTagNamePattern,
		RuleFilePathRestriction, RuleMaxFilePathLength, RuleFileExtensionRestriction, RuleMaxFileSize:
		return true
	default:
		return false
	}
}

func sortedStringsCopy(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := dedupeTrimStrings(in)
	sort.Strings(out)
	return out
}
