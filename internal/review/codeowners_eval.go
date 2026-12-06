package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"stravin.dev/platform/pkg/rbac"
	"stravin.dev/platform/pkg/telemetry"
	"stravin.dev/platform/pkg/tenant"
)

// ExpandedCodeownersTeamMember represents one active team member returned by stravin-auth ExpandTeamMembers.
type ExpandedCodeownersTeamMember struct {
	PrincipalID string    `json:"principal_id"`
	Username    string    `json:"username"`
	Email       string    `json:"email"`
	ActorKind   ActorKind `json:"actor_kind"`
	TeamRole    string    `json:"team_role"`
}

// ExpandedCodeownersTeam represents one resolved team from stravin-auth POST /v1/auth/teams/expand-members.
type ExpandedCodeownersTeam struct {
	TeamID  string                         `json:"team_id"`
	OrgID   string                         `json:"org_id"`
	Slug    string                         `json:"slug"`
	Members []ExpandedCodeownersTeamMember `json:"members"`
}

// CodeownersPrincipalRole holds live role and actor_kind eligibility resolved from stravin-auth.
type CodeownersPrincipalRole struct {
	PrincipalID string    `json:"principal_id"`
	ActorKind   ActorKind `json:"actor_kind"`
	RepoRole    string    `json:"repo_role"`
}

// CodeownersTeamExpander resolves team references ("@org/team-slug" or team ID) live via stravin-auth.
type CodeownersTeamExpander interface {
	ExpandTeamMembers(ctx context.Context, tenantID string, teamRefs []string) ([]ExpandedCodeownersTeam, error)
}

// CodeownersPrincipalEligibilityResolver resolves live repo roles and actor kinds for candidate principals.
type CodeownersPrincipalEligibilityResolver interface {
	ResolvePrincipalsForRepo(ctx context.Context, tenantID, repoID string, principalIDs []string) ([]CodeownersPrincipalRole, error)
}

// CodeownersUserLookup optionally resolves @username or email CODEOWNERS tokens to live principal IDs.
type CodeownersUserLookup interface {
	ResolveCodeownersUser(ctx context.Context, tenantID, repoID, ownerToken string) (principalID string, actorKind ActorKind, ok bool, err error)
}

// CodeownersRepoAdminResolver optionally resolves live repo admin/owner principal IDs for @repo-admins.
type CodeownersRepoAdminResolver interface {
	ListRepoAdminPrincipalIDs(ctx context.Context, tenantID, repoID string) ([]string, error)
}

// HTTPCodeownersAuthClient implements CodeownersTeamExpander and CodeownersPrincipalEligibilityResolver
// against stravin-auth's P1.1 endpoints (POST /v1/auth/teams/expand-members and
// POST /v1/auth/principals/resolve-for-repo).
type HTTPCodeownersAuthClient struct {
	baseURL string
	client  *http.Client
}

// NewHTTPCodeownersAuthClient constructs an HTTPCodeownersAuthClient targeting stravin-auth baseURL.
func NewHTTPCodeownersAuthClient(baseURL string, client *http.Client) *HTTPCodeownersAuthClient {
	if client == nil {
		client = telemetry.NewHTTPClient(5 * time.Second)
	}
	return &HTTPCodeownersAuthClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

// ExpandTeamMembers calls stravin-auth POST /v1/auth/teams/expand-members for tenantID.
func (c *HTTPCodeownersAuthClient) ExpandTeamMembers(ctx context.Context, tenantID string, teamRefs []string) ([]ExpandedCodeownersTeam, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("codeowners auth client baseURL is not configured")
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	if len(teamRefs) == 0 {
		return []ExpandedCodeownersTeam{}, nil
	}

	payload, err := json.Marshal(map[string]any{"team_ids": teamRefs})
	if err != nil {
		return nil, fmt.Errorf("marshal expand-members request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/teams/expand-members", bytes.NewReader(payload)) //nolint:gosec // G704: operator-configured stravin-auth URL
	if err != nil {
		return nil, fmt.Errorf("build expand-members request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req) //nolint:gosec // operator-configured stravin-auth endpoint
	if err != nil {
		return nil, fmt.Errorf("call stravin-auth expand-members: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("stravin-auth expand-members returned HTTP %d", resp.StatusCode)
	}

	var out struct {
		Teams []ExpandedCodeownersTeam `json:"teams"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode expand-members response: %w", err)
	}
	return out.Teams, nil
}

// ResolvePrincipalsForRepo calls stravin-auth POST /v1/auth/principals/resolve-for-repo for tenantID.
func (c *HTTPCodeownersAuthClient) ResolvePrincipalsForRepo(ctx context.Context, tenantID, repoID string, principalIDs []string) ([]CodeownersPrincipalRole, error) {
	if c == nil || c.baseURL == "" {
		return nil, fmt.Errorf("codeowners auth client baseURL is not configured")
	}
	tenantID = strings.TrimSpace(tenantID)
	repoID = strings.TrimSpace(repoID)
	if tenantID == "" || repoID == "" {
		return nil, fmt.Errorf("%w: tenant_id and repo_id are required", ErrInvalidArgument)
	}
	if len(principalIDs) == 0 {
		return []CodeownersPrincipalRole{}, nil
	}

	payload, err := json.Marshal(map[string]any{
		"repo_id":       repoID,
		"principal_ids": principalIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal resolve-for-repo request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/principals/resolve-for-repo", bytes.NewReader(payload)) //nolint:gosec // G704: operator-configured stravin-auth URL
	if err != nil {
		return nil, fmt.Errorf("build resolve-for-repo request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, tenantID)
	telemetry.InjectHTTP(ctx, req)

	resp, err := c.client.Do(req) //nolint:gosec // operator-configured stravin-auth endpoint
	if err != nil {
		return nil, fmt.Errorf("call stravin-auth resolve-for-repo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("stravin-auth resolve-for-repo returned HTTP %d", resp.StatusCode)
	}

	var out struct {
		Principals []CodeownersPrincipalRole `json:"principals"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode resolve-for-repo response: %w", err)
	}
	return out.Principals, nil
}

// LoadedCodeowners holds the trusted CODEOWNERS blob resolved strictly from the target branch tip.
type LoadedCodeowners struct {
	Path    string
	BlobOID string
	Raw     []byte
	Found   bool
}

// LocateTargetBranchCodeowners resolves the target-branch CODEOWNERS path and blob OID
// via GitData.ListRefs + ListTree without reading the blob bytes (used to probe the match cache).
func LocateTargetBranchCodeowners(
	ctx context.Context,
	gitData GitDataClient,
	coreTenant, coreRepo, targetBranch string,
) (*LoadedCodeowners, error) {
	if gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}
	targetBranch = NormalizeBranch(targetBranch)
	if targetBranch == "" {
		return nil, fmt.Errorf("%w: target_branch is required", ErrInvalidArgument)
	}

	coreCtx := tenant.WithTenant(ctx, coreTenant)
	refsResp, err := gitData.ListRefs(coreCtx, &ListRefsRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		Prefix:   "refs/heads/",
	})
	if err != nil {
		return nil, fmt.Errorf("resolve target branch %q: %w", targetBranch, err)
	}
	targetCommitOID := findBranchTargetOID(refsResp, targetBranch)
	if targetCommitOID == "" {
		return &LoadedCodeowners{Found: false}, nil
	}

	// Cache directory listings per parent dir so we never issue duplicate ListTree RPCs.
	dirCache := make(map[string][]TreeEntry, 4)
	for _, candidate := range CodeownersCandidatePaths {
		dir := path.Dir(candidate)
		if dir == "." {
			dir = ""
		}
		entries, loaded := dirCache[dir]
		if !loaded {
			treeResp, treeErr := gitData.ListTree(coreCtx, &ListTreeRequest{
				TenantID:  coreTenant,
				RepoID:    coreRepo,
				CommitOID: targetCommitOID,
				Path:      dir,
			})
			if treeErr != nil {
				if errors.Is(treeErr, ErrNotFound) {
					dirCache[dir] = nil
					continue
				}
				// Missing directory on Core may also come back as gRPC NotFound; treat as absent.
				if strings.Contains(strings.ToLower(treeErr.Error()), "not found") {
					dirCache[dir] = nil
					continue
				}
				return nil, fmt.Errorf("list target branch tree %q: %w", dir, treeErr)
			}
			if treeResp != nil {
				entries = treeResp.Entries
			}
			dirCache[dir] = entries
		}

		entry := findTreeBlobEntry(entries, candidate)
		if entry == nil {
			continue
		}
		return &LoadedCodeowners{
			Path:    candidate,
			BlobOID: entry.OID,
			Found:   true,
		}, nil
	}

	return &LoadedCodeowners{Found: false}, nil
}

// LoadTargetBranchCodeowners loads CODEOWNERS strictly from targetBranch's tip commit via Core
// GitData.ListRefs + ListTree + GetBlob using precedence:
// .stravin/CODEOWNERS -> .github/CODEOWNERS -> CODEOWNERS -> docs/CODEOWNERS.
// It NEVER reads from a PR head commit.
func LoadTargetBranchCodeowners(
	ctx context.Context,
	gitData GitDataClient,
	coreTenant, coreRepo, targetBranch string,
) (*LoadedCodeowners, error) {
	loc, err := LocateTargetBranchCodeowners(ctx, gitData, coreTenant, coreRepo, targetBranch)
	if err != nil || !loc.Found {
		return loc, err
	}
	coreCtx := tenant.WithTenant(ctx, coreTenant)
	raw, blobErr := gitData.GetBlob(coreCtx, &GetBlobRequest{
		TenantID: coreTenant,
		RepoID:   coreRepo,
		BlobOID:  loc.BlobOID,
		MaxBytes: DefaultCodeownersMaxBytes,
	})
	if blobErr != nil {
		return nil, fmt.Errorf("read target branch %s (%s): %w", loc.Path, loc.BlobOID, blobErr)
	}
	loc.Raw = raw
	return loc, nil
}

func findBranchTargetOID(resp *ListRefsResponse, branch string) string {
	if resp == nil {
		return ""
	}
	fullRef := "refs/heads/" + branch
	for _, r := range resp.Refs {
		if r.Name == fullRef || (r.Kind != "tag" && r.ShortName == branch) {
			return strings.TrimSpace(r.TargetOID)
		}
	}
	return ""
}

func findTreeBlobEntry(entries []TreeEntry, candidatePath string) *TreeEntry {
	base := path.Base(candidatePath)
	for i := range entries {
		e := &entries[i]
		if e.Type != "" && e.Type != "blob" {
			continue
		}
		if normalizeRepoPath(e.Path) == candidatePath || (e.Path == "" && e.Name == base) {
			return e
		}
	}
	return nil
}

// CodeownersEvalOptions configures live CODEOWNERS evaluation matching ADR-0007 §2.1 code_owners_review.
type CodeownersEvalOptions struct {
	MinApprovalsPerOwnerGroup int
	MinRole                   string
	EligiblePrincipalKinds    []ActorKind
	RequireOwnerForAllPaths   bool
	ProtectCodeownersFile     *bool // nil defaults to true per ADR-0007 §1.3
	FailOnParseError          *bool // nil defaults to true per ADR-0007 §2.1
}

func (o CodeownersEvalOptions) normalized() (minApprovals int, minRole string, kinds map[ActorKind]bool, protectFile, failParse bool) {
	minApprovals = o.MinApprovalsPerOwnerGroup
	if minApprovals <= 0 {
		minApprovals = 1
	}
	minRole = strings.ToLower(strings.TrimSpace(o.MinRole))
	if minRole == "" {
		minRole = rbac.RoleWrite
	}
	kinds = make(map[ActorKind]bool)
	if len(o.EligiblePrincipalKinds) == 0 {
		kinds[ActorKindHuman] = true
	} else {
		for _, k := range o.EligiblePrincipalKinds {
			if nk, ok := NormalizeActorKind(string(k)); ok {
				kinds[nk] = true
			}
		}
	}
	protectFile = true
	if o.ProtectCodeownersFile != nil {
		protectFile = *o.ProtectCodeownersFile
	}
	failParse = true
	if o.FailOnParseError != nil {
		failParse = *o.FailOnParseError
	}
	return
}

// CodeownersIssue captures a deterministic policy failure or warning from CODEOWNERS evaluation.
type CodeownersIssue struct {
	Code     string `json:"code"`
	Detail   string `json:"detail"`
	GroupKey string `json:"group_key,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// EvaluatedOwnerGroup combines cached path match counts/samples with live-resolved eligible principals.
type EvaluatedOwnerGroup struct {
	GroupKey                     string   `json:"group_key"`
	Owners                       []string `json:"owners"`
	MatchedPathCount             int      `json:"matched_path_count"`
	SamplePaths                  []string `json:"sample_paths,omitempty"`
	EligiblePrincipalIDs         []string `json:"eligible_principal_ids"`
	Satisfiable                  bool     `json:"satisfiable"`
	UnsatisfiableReason          string   `json:"unsatisfiable_reason,omitempty"`
	ImplicitCodeownersProtection bool     `json:"implicit_codeowners_protection,omitempty"`
}

// CodeownersEvaluation is the complete live evaluation output for a PR diff against target-branch CODEOWNERS.
type CodeownersEvaluation struct {
	CodeownersPath        string                `json:"codeowners_path,omitempty"`
	CodeownersBlobOID     string                `json:"codeowners_blob_oid,omitempty"`
	CacheHit              bool                  `json:"cache_hit"`
	CodeownersFileChanged bool                  `json:"codeowners_file_changed"`
	MatchedPathCount      int                   `json:"matched_path_count"`
	UnownedPathCount      int                   `json:"unowned_path_count"`
	UnownedSamplePaths    []string              `json:"unowned_sample_paths,omitempty"`
	Groups                []EvaluatedOwnerGroup `json:"groups"`
	Issues                []CodeownersIssue     `json:"issues,omitempty"`
}

// EvaluateCodeownersInput identifies the target branch and commit range to evaluate.
type EvaluateCodeownersInput struct {
	RepoID       string
	TargetBranch string
	BaseOID      string
	HeadOID      string
	Options      CodeownersEvalOptions
}

// EvaluatePRCodeowners evaluates CODEOWNERS for an existing pull request using its target branch
// and pinned (base_commit_oid, head_commit_oid) commit range.
func (s *Service) EvaluatePRCodeowners(ctx context.Context, prID string, opts CodeownersEvalOptions) (*CodeownersEvaluation, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.store.GetPullRequest(ctx, tenantID, strings.TrimSpace(prID))
	if err != nil {
		return nil, err
	}
	return s.EvaluateCodeowners(ctx, EvaluateCodeownersInput{
		RepoID:       pr.RepoID,
		TargetBranch: pr.TargetBranch,
		BaseOID:      pr.BaseCommitOID,
		HeadOID:      pr.HeadCommitOID,
		Options:      opts,
	})
}

// EvaluateCodeowners resolves target-branch CODEOWNERS, matches all changed paths via GitData.ListChangedPaths
// (backed by the immutable content-addressed match cache), and resolves team memberships and role eligibility
// live on every evaluation.
func (s *Service) EvaluateCodeowners(ctx context.Context, in EvaluateCodeownersInput) (*CodeownersEvaluation, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repoID := strings.TrimSpace(in.RepoID)
	targetBranch := NormalizeBranch(in.TargetBranch)
	baseOID := strings.TrimSpace(in.BaseOID)
	headOID := strings.TrimSpace(in.HeadOID)
	if repoID == "" || targetBranch == "" || baseOID == "" || headOID == "" {
		return nil, fmt.Errorf("%w: repo_id, target_branch, base_oid, and head_oid are required", ErrInvalidArgument)
	}
	if s.gitData == nil {
		return nil, fmt.Errorf("core gitdata client is not configured")
	}

	minApprovals, minRole, allowedKinds, protectFile, failParse := in.Options.normalized()
	coreTenant, coreRepo := s.resolveCoreRepoKeys(ctx, tenantID, repoID)

	located, err := LocateTargetBranchCodeowners(ctx, s.gitData, coreTenant, coreRepo, targetBranch)
	if err != nil {
		return nil, err
	}

	blobOID := "none"
	if located.Found {
		blobOID = located.BlobOID
	}

	cacheKey := CodeownersMatchCacheKey{
		TenantID:          tenantID,
		RepoID:            repoID,
		CodeownersBlobOID: blobOID,
		BaseOID:           baseOID,
		HeadOID:           headOID,
	}

	var matchRes *CodeownersMatchResult
	cacheHit := false
	if s.codeownersCache != nil {
		if cached, ok := s.codeownersCache.Get(cacheKey); ok {
			matchRes = cached
			cacheHit = true
		}
	}

	if !cacheHit {
		coreCtx := tenant.WithTenant(ctx, coreTenant)
		var compiled *CodeownersFile
		if located.Found {
			raw, blobErr := s.gitData.GetBlob(coreCtx, &GetBlobRequest{
				TenantID: coreTenant,
				RepoID:   coreRepo,
				BlobOID:  located.BlobOID,
				MaxBytes: DefaultCodeownersMaxBytes,
			})
			if blobErr != nil {
				return nil, fmt.Errorf("read target branch %s (%s): %w", located.Path, located.BlobOID, blobErr)
			}
			parsed, parseErr := ParseCodeowners(located.Path, raw)
			if parseErr != nil {
				if failParse {
					return nil, parseErr
				}
				var pe *CodeownersParseError
				line := 0
				if errors.As(parseErr, &pe) {
					line = pe.Line
				}
				return &CodeownersEvaluation{
					CodeownersPath:    located.Path,
					CodeownersBlobOID: located.BlobOID,
					Groups:            []EvaluatedOwnerGroup{},
					Issues: []CodeownersIssue{{
						Code:   CodeCodeownersParseError,
						Detail: parseErr.Error(),
						Line:   line,
					}},
				}, nil
			}
			compiled = parsed
		}

		changed, listErr := s.gitData.ListChangedPaths(coreCtx, &ListChangedPathsRequest{
			TenantID: coreTenant,
			RepoID:   coreRepo,
			BaseOID:  baseOID,
			HeadOID:  headOID,
			ThreeDot: true,
			MaxPaths: DefaultMaxChangedPaths,
		})
		if listErr != nil {
			return nil, listErr
		}
		// Cache the pure match result (protectCodeownersFile=false) so both protect=true and protect=false
		// evaluations share one immutable entry, then apply protect_codeowners_file live below.
		computed, matchErr := compiled.MatchChangedPaths(changed, false)
		if matchErr != nil {
			return nil, matchErr
		}
		computed.CodeownersBlobOID = blobOID
		if located.Found {
			computed.CodeownersPath = located.Path
		}
		if s.codeownersCache != nil {
			s.codeownersCache.Set(cacheKey, computed)
		}
		matchRes = computed
	}

	// Apply implicit CODEOWNERS file protection live when protect_codeowners_file is enabled.
	effectiveGroups := append([]MatchedOwnerGroup(nil), matchRes.MatchedOwnerGroups...)
	if protectFile && len(matchRes.UncoveredCodeownersPaths) > 0 {
		effectiveGroups = applyImplicitCodeownersProtection(matchRes.UncoveredCodeownersPaths, effectiveGroups)
	}

	eval := &CodeownersEvaluation{
		CodeownersPath:        matchRes.CodeownersPath,
		CodeownersBlobOID:     matchRes.CodeownersBlobOID,
		CacheHit:              cacheHit,
		CodeownersFileChanged: matchRes.CodeownersFileChanged,
		MatchedPathCount:      matchRes.MatchedPathCount,
		UnownedPathCount:      matchRes.UnownedPathCount,
		UnownedSamplePaths:    append([]string(nil), matchRes.UnownedSamplePaths...),
		Groups:                make([]EvaluatedOwnerGroup, 0, len(effectiveGroups)),
	}

	if in.Options.RequireOwnerForAllPaths && matchRes.UnownedPathCount > 0 {
		eval.Issues = append(eval.Issues, CodeownersIssue{
			Code:   CodeCodeownersUnownedPath,
			Detail: fmt.Sprintf("%d changed path(s) have no CODEOWNERS match", matchRes.UnownedPathCount),
		})
	}

	// Live membership expansion & role eligibility check on every evaluation (never cached).
	evaluatedGroups, groupIssues, err := s.resolveLiveGroupEligibility(
		ctx, tenantID, repoID, effectiveGroups, minApprovals, minRole, allowedKinds,
	)
	if err != nil {
		return nil, err
	}
	eval.Groups = evaluatedGroups
	eval.Issues = append(eval.Issues, groupIssues...)
	return eval, nil
}

func applyImplicitCodeownersProtection(
	uncovered []string,
	groups []MatchedOwnerGroup,
) []MatchedOwnerGroup {
	if len(uncovered) == 0 {
		return groups
	}

	for i := range groups {
		if groups[i].GroupKey == ImplicitRepoAdminsOwner {
			groups[i].MatchedPathCount += len(uncovered)
			groups[i].ImplicitCodeownersProtection = true
			for _, p := range uncovered {
				if len(groups[i].SamplePaths) < DefaultCodeownersSampleLimit {
					groups[i].SamplePaths = append(groups[i].SamplePaths, p)
				}
			}
			return groups
		}
	}

	samples := uncovered
	if len(samples) > DefaultCodeownersSampleLimit {
		samples = samples[:DefaultCodeownersSampleLimit]
	}
	groups = append(groups, MatchedOwnerGroup{
		GroupKey:                     ImplicitRepoAdminsOwner,
		Owners:                       []string{ImplicitRepoAdminsOwner},
		MatchedPathCount:             len(uncovered),
		SamplePaths:                  append([]string(nil), samples...),
		ImplicitCodeownersProtection: true,
	})
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].GroupKey < groups[j].GroupKey
	})
	return groups
}

func (s *Service) resolveLiveGroupEligibility(
	ctx context.Context,
	tenantID, repoID string,
	groups []MatchedOwnerGroup,
	minApprovals int,
	minRole string,
	allowedKinds map[ActorKind]bool,
) ([]EvaluatedOwnerGroup, []CodeownersIssue, error) {
	if len(groups) == 0 {
		return []EvaluatedOwnerGroup{}, nil, nil
	}

	// Collect all unique team refs and user tokens across matched groups.
	teamRefSet := make(map[string]struct{})
	userTokenSet := make(map[string]struct{})
	needsRepoAdmins := false
	for _, g := range groups {
		for _, owner := range g.Owners {
			switch {
			case owner == ImplicitRepoAdminsOwner:
				needsRepoAdmins = true
			case isTeamOwnerToken(owner):
				teamRefSet[owner] = struct{}{}
			default:
				userTokenSet[owner] = struct{}{}
			}
		}
	}

	// 1. Expand all teams in one batch via ExpandTeamMembers.
	teamMembersByRef := make(map[string][]ExpandedCodeownersTeamMember)
	if len(teamRefSet) > 0 && s.codeownersTeamExpander != nil {
		refs := make([]string, 0, len(teamRefSet))
		for ref := range teamRefSet {
			refs = append(refs, ref)
		}
		sort.Strings(refs)
		expanded, err := s.codeownersTeamExpander.ExpandTeamMembers(ctx, tenantID, refs)
		if err != nil {
			return nil, nil, fmt.Errorf("expand codeowners teams: %w", err)
		}
		for _, t := range expanded {
			// Index by canonical "@org/slug" and team_id; also match any requested "@.../slug" suffix.
			if t.TeamID != "" {
				teamMembersByRef[strings.ToLower(t.TeamID)] = t.Members
			}
			slug := strings.ToLower(strings.TrimSpace(t.Slug))
			org := strings.ToLower(strings.TrimSpace(t.OrgID))
			if org != "" && slug != "" {
				teamMembersByRef["@"+org+"/"+slug] = t.Members
			}
			if slug != "" {
				for _, ref := range refs {
					if strings.HasSuffix(ref, "/"+slug) {
						if _, exists := teamMembersByRef[ref]; !exists {
							teamMembersByRef[ref] = t.Members
						}
					}
				}
			}
		}
	}

	// 2. Resolve individual user/email owner tokens live when a user lookup is configured.
	userPrincipalByToken := make(map[string]string)
	userKindByID := make(map[string]ActorKind)
	if len(userTokenSet) > 0 && s.codeownersUserLookup != nil {
		for tok := range userTokenSet {
			pid, kind, ok, err := s.codeownersUserLookup.ResolveCodeownersUser(ctx, tenantID, repoID, tok)
			if err != nil {
				return nil, nil, fmt.Errorf("resolve codeowners user %q: %w", tok, err)
			}
			if ok && strings.TrimSpace(pid) != "" {
				userPrincipalByToken[tok] = strings.TrimSpace(pid)
				if kind != "" {
					userKindByID[strings.TrimSpace(pid)] = kind
				}
			}
		}
	}

	// 3. Resolve @repo-admins live when implicit CODEOWNERS protection applies.
	var repoAdminIDs []string
	if needsRepoAdmins && s.codeownersRepoAdmins != nil {
		ids, err := s.codeownersRepoAdmins.ListRepoAdminPrincipalIDs(ctx, tenantID, repoID)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve repo admins for CODEOWNERS protection: %w", err)
		}
		repoAdminIDs = ids
	}

	// 4. Collect all candidate principal IDs and resolve live repo roles + actor kinds in one batch.
	candidateSet := make(map[string]struct{})
	for _, members := range teamMembersByRef {
		for _, m := range members {
			if pid := strings.TrimSpace(m.PrincipalID); pid != "" {
				candidateSet[pid] = struct{}{}
				if m.ActorKind != "" {
					userKindByID[pid] = m.ActorKind
				}
			}
		}
	}
	for _, pid := range userPrincipalByToken {
		candidateSet[pid] = struct{}{}
	}
	for _, pid := range repoAdminIDs {
		if trimmed := strings.TrimSpace(pid); trimmed != "" {
			candidateSet[trimmed] = struct{}{}
		}
	}

	roleByPrincipal := make(map[string]CodeownersPrincipalRole)
	if len(candidateSet) > 0 && s.codeownersRoleResolver != nil {
		pids := make([]string, 0, len(candidateSet))
		for pid := range candidateSet {
			pids = append(pids, pid)
		}
		sort.Strings(pids)
		resolvedRoles, err := s.codeownersRoleResolver.ResolvePrincipalsForRepo(ctx, tenantID, repoID, pids)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve codeowners principal roles: %w", err)
		}
		for _, r := range resolvedRoles {
			roleByPrincipal[strings.TrimSpace(r.PrincipalID)] = r
		}
	}

	// 5. Evaluate satisfiability of every matched owner group.
	out := make([]EvaluatedOwnerGroup, 0, len(groups))
	var issues []CodeownersIssue

	for _, g := range groups {
		eligibleSet := make(map[string]struct{})
		groupMinRole := minRole
		if g.ImplicitCodeownersProtection {
			// Implicit @repo-admins requires at least admin role.
			if codeownersRoleRank(rbac.RoleAdmin) > codeownersRoleRank(groupMinRole) {
				groupMinRole = rbac.RoleAdmin
			}
		}

		checkCandidate := func(pid string, fallbackKind ActorKind) {
			pid = strings.TrimSpace(pid)
			if pid == "" {
				return
			}
			kind := fallbackKind
			role := ""
			if resolved, ok := roleByPrincipal[pid]; ok {
				if resolved.ActorKind != "" {
					kind = resolved.ActorKind
				}
				role = resolved.RepoRole
			}
			if kind == "" {
				kind = ActorKindHuman
			}
			if !allowedKinds[kind] {
				return
			}
			if s.codeownersRoleResolver != nil && !roleSatisfies(role, groupMinRole) {
				return
			}
			eligibleSet[pid] = struct{}{}
		}

		for _, owner := range g.Owners {
			switch {
			case owner == ImplicitRepoAdminsOwner:
				for _, pid := range repoAdminIDs {
					checkCandidate(pid, userKindByID[pid])
				}
			case isTeamOwnerToken(owner):
				for _, m := range teamMembersByRef[owner] {
					checkCandidate(m.PrincipalID, m.ActorKind)
				}
			default:
				if pid, ok := userPrincipalByToken[owner]; ok {
					checkCandidate(pid, userKindByID[pid])
				}
			}
		}

		eligible := make([]string, 0, len(eligibleSet))
		for pid := range eligibleSet {
			eligible = append(eligible, pid)
		}
		sort.Strings(eligible)

		satisfiable := len(eligible) >= minApprovals
		eg := EvaluatedOwnerGroup{
			GroupKey:                     g.GroupKey,
			Owners:                       append([]string(nil), g.Owners...),
			MatchedPathCount:             g.MatchedPathCount,
			SamplePaths:                  append([]string(nil), g.SamplePaths...),
			EligiblePrincipalIDs:         eligible,
			Satisfiable:                  satisfiable,
			ImplicitCodeownersProtection: g.ImplicitCodeownersProtection,
		}
		if !satisfiable {
			eg.UnsatisfiableReason = CodeCodeownersGroupUnsatisfiable
			issues = append(issues, CodeownersIssue{
				Code:     CodeCodeownersGroupUnsatisfiable,
				GroupKey: g.GroupKey,
				Detail: fmt.Sprintf(
					"owner group %s has %d eligible member(s) for min_role=%s (requires %d)",
					g.GroupKey, len(eligible), groupMinRole, minApprovals,
				),
			})
		}
		out = append(out, eg)
	}

	return out, issues, nil
}

func isTeamOwnerToken(owner string) bool {
	return strings.HasPrefix(owner, "@") && strings.Contains(owner, "/")
}

func codeownersRoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case rbac.RoleRead:
		return 1
	case rbac.RoleWrite:
		return 2
	case rbac.RoleMaintainer:
		return 3
	case rbac.RoleAdmin:
		return 4
	case rbac.RoleOwner:
		return 5
	default:
		return 0
	}
}

func roleSatisfies(actual, minimum string) bool {
	minR := codeownersRoleRank(minimum)
	if minR == 0 {
		return true
	}
	return codeownersRoleRank(actual) >= minR
}
