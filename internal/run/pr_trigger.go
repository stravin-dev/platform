package run

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

// TriggerPRWorkflowsInput triggers pull_request workflows with ADR-0007 §2.1 A3 target-branch provenance.
type TriggerPRWorkflowsInput struct {
	RepoID                string   `json:"repo_id"`
	CoreTenantID          string   `json:"core_tenant_id,omitempty"`
	CoreRepoID            string   `json:"core_repo_id,omitempty"`
	PRNumber              int64    `json:"pr_number,omitempty"`
	BaseRef               string   `json:"base_ref"`
	BaseCommitOID         string   `json:"base_commit_oid"`
	HeadRef               string   `json:"head_ref,omitempty"`
	HeadCommitOID         string   `json:"head_commit_oid"`
	HeadTreeOID           string   `json:"head_tree_oid,omitempty"`
	TargetProtected       bool     `json:"target_protected"`
	IsForkPR              bool     `json:"is_fork_pr"`
	RequiredWorkflowPaths []string `json:"required_workflow_paths,omitempty"`
	AllowPRHeadFeedback   bool     `json:"allow_pr_head_feedback,omitempty"`
	PolicyVersion         string   `json:"policy_version,omitempty"`
	ActorID               string   `json:"actor_id,omitempty"`
}

// TriggeredPRRun pairs a created workflow run with its jobs and feedback-only indicator.
type TriggeredPRRun struct {
	Run          WorkflowRun   `json:"run"`
	Jobs         []WorkflowJob `json:"jobs"`
	FeedbackOnly bool          `json:"feedback_only"`
}

// TriggerPRWorkflowsResult summarizes the runs created for a PR event.
type TriggerPRWorkflowsResult struct {
	Runs []TriggeredPRRun `json:"runs"`
}

// ApproveTrustedPRChecksInput represents the maintainer "Approve and run trusted checks" action
// for fork PRs (ADR-0007 §2.1 A3, run-gate.md §3).
type ApproveTrustedPRChecksInput struct {
	RepoID                string   `json:"repo_id"`
	CoreTenantID          string   `json:"core_tenant_id,omitempty"`
	CoreRepoID            string   `json:"core_repo_id,omitempty"`
	PRNumber              int64    `json:"pr_number,omitempty"`
	BaseRef               string   `json:"base_ref"`
	BaseCommitOID         string   `json:"base_commit_oid"`
	HeadRef               string   `json:"head_ref,omitempty"`
	HeadCommitOID         string   `json:"head_commit_oid"`
	HeadTreeOID           string   `json:"head_tree_oid,omitempty"`
	RequiredWorkflowPaths []string `json:"required_workflow_paths,omitempty"`
	PolicyVersion         string   `json:"policy_version,omitempty"`
	ActorID               string   `json:"actor_id"`
}

// ApproveTrustedPRChecksResult lists the trusted runs started on the protected pool.
type ApproveTrustedPRChecksResult struct {
	ApprovedBy string           `json:"approved_by"`
	ApprovedAt time.Time        `json:"approved_at"`
	Runs       []TriggeredPRRun `json:"runs"`
}

type discoveredWorkflow struct {
	Path    string
	BlobOID string
	Spec    workflow.WorkflowIR
}

// TriggerPRWorkflows resolves and starts pull_request workflows for a PR targeting BaseRef.
//
// Security invariants (ADR-0007 §2.1 A3):
//   - Protected target (non-fork): required workflows are resolved strictly from BaseCommitOID
//     (workflow_source=target_branch, workflow_source_oid=BaseCommitOID) and run on a trusted pool.
//   - Optional PR-modified copies (AllowPRHeadFeedback=true): run for feedback only on untrusted-pr
//     with workflow_source=pr_head, so they NEVER satisfy required check provenance.
//   - Fork PRs: always execute on untrusted-pr (runner_pool_class=untrusted) and never satisfy
//     required checks until a maintainer invokes ApproveTrustedPRChecks.
func (s *Service) TriggerPRWorkflows(ctx context.Context, in TriggerPRWorkflowsInput) (TriggerPRWorkflowsResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return TriggerPRWorkflowsResult{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if strings.TrimSpace(in.RepoID) == "" || strings.TrimSpace(in.HeadCommitOID) == "" {
		return TriggerPRWorkflowsResult{}, fmt.Errorf("%w: repo_id and head_commit_oid are required", ErrInvalidArgument)
	}
	if in.TargetProtected && strings.TrimSpace(in.BaseCommitOID) == "" {
		return TriggerPRWorkflowsResult{}, fmt.Errorf("%w: base_commit_oid is required for protected targets", ErrInvalidArgument)
	}
	if s.gitFetcher == nil {
		return TriggerPRWorkflowsResult{}, fmt.Errorf("%w: git workflow fetcher is not configured", ErrInvalidArgument)
	}

	coreTenant, coreRepo := s.resolveCoreCoords(ctx, tenantID, in.RepoID, in.CoreTenantID, in.CoreRepoID)
	baseRef := normalizeRefName(in.BaseRef, "refs/heads/main")
	headRef := strings.TrimSpace(in.HeadRef)
	if headRef == "" {
		if in.PRNumber > 0 {
			headRef = fmt.Sprintf("refs/pull/%d/head", in.PRNumber)
		} else {
			headRef = "refs/pull/head"
		}
	}
	baseBranch := strings.TrimPrefix(baseRef, "refs/heads/")
	requiredSet := toPathSet(in.RequiredWorkflowPaths)

	var out TriggerPRWorkflowsResult

	if in.IsForkPR {
		// Fork PRs ALWAYS run on untrusted-pr and NEVER satisfy required checks.
		sourceOID := in.HeadCommitOID
		wfSource := WorkflowSourcePRHead
		if in.TargetProtected && in.BaseCommitOID != "" {
			sourceOID = in.BaseCommitOID
			wfSource = WorkflowSourceTargetBranch
		}
		workflows, dErr := s.discoverPRWorkflows(ctx, coreTenant, coreRepo, sourceOID, baseBranch, requiredSet)
		if dErr != nil {
			return TriggerPRWorkflowsResult{}, dErr
		}
		for _, wf := range workflows {
			spec := forceSpecPool(wf.Spec, PoolUntrustedPR)
			r, jobs, cErr := s.CreateWorkflowRun(ctx, CreateRunInput{
				RepoID:            in.RepoID,
				CoreTenantID:      coreTenant,
				CoreRepoID:        coreRepo,
				WorkflowPath:      wf.Path,
				WorkflowSource:    wfSource,
				WorkflowSourceOID: sourceOID,
				TriggerEvent:      "pull_request",
				RefName:           headRef,
				BaseRefName:       baseRef,
				DefaultRefName:    baseRef,
				CommitOID:         in.HeadCommitOID,
				TreeOID:           in.HeadTreeOID,
				PolicyVersion:     in.PolicyVersion,
				IsForkPR:          true,
				ActorID:           in.ActorID,
				Spec:              spec,
			})
			if cErr != nil {
				return TriggerPRWorkflowsResult{}, cErr
			}
			out.Runs = append(out.Runs, TriggeredPRRun{Run: r, Jobs: jobs, FeedbackOnly: true})
		}
		return out, nil
	}

	if in.TargetProtected {
		// Protected target: resolve required workflows strictly from target branch tip.
		targetWFs, dErr := s.discoverPRWorkflows(ctx, coreTenant, coreRepo, in.BaseCommitOID, baseBranch, requiredSet)
		if dErr != nil {
			return TriggerPRWorkflowsResult{}, dErr
		}
		targetBlobByPath := make(map[string]string, len(targetWFs))
		for _, wf := range targetWFs {
			targetBlobByPath[wf.Path] = wf.BlobOID
			spec := ensureTrustedSpecPool(wf.Spec)
			r, jobs, cErr := s.CreateWorkflowRun(ctx, CreateRunInput{
				RepoID:            in.RepoID,
				CoreTenantID:      coreTenant,
				CoreRepoID:        coreRepo,
				WorkflowPath:      wf.Path,
				WorkflowSource:    WorkflowSourceTargetBranch,
				WorkflowSourceOID: in.BaseCommitOID,
				TriggerEvent:      "pull_request",
				RefName:           headRef,
				BaseRefName:       baseRef,
				DefaultRefName:    baseRef,
				CommitOID:         in.HeadCommitOID,
				TreeOID:           in.HeadTreeOID,
				PolicyVersion:     in.PolicyVersion,
				ActorID:           in.ActorID,
				Spec:              spec,
			})
			if cErr != nil {
				return TriggerPRWorkflowsResult{}, cErr
			}
			out.Runs = append(out.Runs, TriggeredPRRun{Run: r, Jobs: jobs, FeedbackOnly: false})
		}

		// Optional PR-head feedback-only execution for PR-modified workflow files.
		// Runs on untrusted-pr with workflow_source=pr_head so it can NEVER satisfy required checks.
		if in.AllowPRHeadFeedback {
			headWFs, hErr := s.discoverPRWorkflows(ctx, coreTenant, coreRepo, in.HeadCommitOID, baseBranch, nil)
			if hErr != nil {
				return TriggerPRWorkflowsResult{}, hErr
			}
			for _, wf := range headWFs {
				if baseBlob, ok := targetBlobByPath[wf.Path]; ok && baseBlob == wf.BlobOID {
					continue // unchanged from target branch; already running trusted
				}
				spec := forceSpecPool(wf.Spec, PoolUntrustedPR)
				r, jobs, cErr := s.CreateWorkflowRun(ctx, CreateRunInput{
					RepoID:            in.RepoID,
					CoreTenantID:      coreTenant,
					CoreRepoID:        coreRepo,
					WorkflowPath:      wf.Path,
					WorkflowSource:    WorkflowSourcePRHead,
					WorkflowSourceOID: in.HeadCommitOID,
					TriggerEvent:      "pull_request",
					RefName:           headRef,
					BaseRefName:       baseRef,
					DefaultRefName:    baseRef,
					CommitOID:         in.HeadCommitOID,
					TreeOID:           in.HeadTreeOID,
					PolicyVersion:     in.PolicyVersion,
					ActorID:           in.ActorID,
					Spec:              spec,
				})
				if cErr != nil {
					return TriggerPRWorkflowsResult{}, cErr
				}
				out.Runs = append(out.Runs, TriggeredPRRun{Run: r, Jobs: jobs, FeedbackOnly: true})
			}
		}
		return out, nil
	}

	// Unprotected non-fork PR: load from PR head.
	headWFs, dErr := s.discoverPRWorkflows(ctx, coreTenant, coreRepo, in.HeadCommitOID, baseBranch, requiredSet)
	if dErr != nil {
		return TriggerPRWorkflowsResult{}, dErr
	}
	for _, wf := range headWFs {
		r, jobs, cErr := s.CreateWorkflowRun(ctx, CreateRunInput{
			RepoID:            in.RepoID,
			CoreTenantID:      coreTenant,
			CoreRepoID:        coreRepo,
			WorkflowPath:      wf.Path,
			WorkflowSource:    WorkflowSourcePRHead,
			WorkflowSourceOID: in.HeadCommitOID,
			TriggerEvent:      "pull_request",
			RefName:           headRef,
			BaseRefName:       baseRef,
			DefaultRefName:    baseRef,
			CommitOID:         in.HeadCommitOID,
			TreeOID:           in.HeadTreeOID,
			PolicyVersion:     in.PolicyVersion,
			ActorID:           in.ActorID,
			Spec:              wf.Spec,
		})
		if cErr != nil {
			return TriggerPRWorkflowsResult{}, cErr
		}
		out.Runs = append(out.Runs, TriggeredPRRun{Run: r, Jobs: jobs, FeedbackOnly: false})
	}
	return out, nil
}

// ApproveTrustedPRChecks executes the maintainer "Approve and run trusted checks" action for a fork PR.
// Workflows are loaded strictly from BaseCommitOID (target branch tip) and executed on the protected pool
// against the pinned HeadCommitOID so a later fork push cannot piggyback on the approval.
func (s *Service) ApproveTrustedPRChecks(ctx context.Context, in ApproveTrustedPRChecksInput) (ApproveTrustedPRChecksResult, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return ApproveTrustedPRChecksResult{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if strings.TrimSpace(in.RepoID) == "" || strings.TrimSpace(in.BaseCommitOID) == "" || strings.TrimSpace(in.HeadCommitOID) == "" {
		return ApproveTrustedPRChecksResult{}, fmt.Errorf("%w: repo_id, base_commit_oid, and head_commit_oid are required", ErrInvalidArgument)
	}
	if strings.TrimSpace(in.ActorID) == "" {
		return ApproveTrustedPRChecksResult{}, fmt.Errorf("%w: actor_id is required to approve trusted checks", ErrInvalidArgument)
	}
	if s.gitFetcher == nil {
		return ApproveTrustedPRChecksResult{}, fmt.Errorf("%w: git workflow fetcher is not configured", ErrInvalidArgument)
	}

	coreTenant, coreRepo := s.resolveCoreCoords(ctx, tenantID, in.RepoID, in.CoreTenantID, in.CoreRepoID)
	baseRef := normalizeRefName(in.BaseRef, "refs/heads/main")
	headRef := strings.TrimSpace(in.HeadRef)
	if headRef == "" {
		if in.PRNumber > 0 {
			headRef = fmt.Sprintf("refs/pull/%d/head", in.PRNumber)
		} else {
			headRef = "refs/pull/head"
		}
	}
	baseBranch := strings.TrimPrefix(baseRef, "refs/heads/")
	requiredSet := toPathSet(in.RequiredWorkflowPaths)

	targetWFs, err := s.discoverPRWorkflows(ctx, coreTenant, coreRepo, in.BaseCommitOID, baseBranch, requiredSet)
	if err != nil {
		return ApproveTrustedPRChecksResult{}, err
	}

	now := time.Now().UTC()
	res := ApproveTrustedPRChecksResult{
		ApprovedBy: strings.TrimSpace(in.ActorID),
		ApprovedAt: now,
	}
	for _, wf := range targetWFs {
		spec := forceSpecPool(wf.Spec, PoolProtected)
		r, jobs, cErr := s.CreateWorkflowRun(ctx, CreateRunInput{
			RepoID:            in.RepoID,
			CoreTenantID:      coreTenant,
			CoreRepoID:        coreRepo,
			WorkflowPath:      wf.Path,
			WorkflowSource:    WorkflowSourceTargetBranch,
			WorkflowSourceOID: in.BaseCommitOID,
			TriggerEvent:      "pull_request",
			RefName:           headRef,
			BaseRefName:       baseRef,
			DefaultRefName:    baseRef,
			CommitOID:         in.HeadCommitOID,
			TreeOID:           in.HeadTreeOID,
			PolicyVersion:     in.PolicyVersion,
			IsForkPR:          true,
			ApprovedBy:        res.ApprovedBy,
			ApprovedAt:        &now,
			ActorID:           res.ApprovedBy,
			Spec:              spec,
		})
		if cErr != nil {
			return ApproveTrustedPRChecksResult{}, cErr
		}
		res.Runs = append(res.Runs, TriggeredPRRun{Run: r, Jobs: jobs, FeedbackOnly: false})
	}
	return res, nil
}

func (s *Service) resolveCoreCoords(ctx context.Context, tenantID, repoID, coreTenant, coreRepo string) (string, string) {
	ct := strings.TrimSpace(coreTenant)
	cr := strings.TrimSpace(coreRepo)
	if ct != "" && cr != "" {
		return ct, cr
	}
	if s.repoResolver != nil {
		if meta, err := s.repoResolver.ResolveByFullName(ctx, tenantID, repoID); err == nil {
			if ct == "" {
				ct = meta.CoreTenantID
			}
			if cr == "" {
				cr = meta.CoreRepoID
			}
		}
	}
	if ct == "" {
		ct = tenantID
	}
	if cr == "" {
		cr = repoID
	}
	return ct, cr
}

func (s *Service) discoverPRWorkflows(
	ctx context.Context,
	coreTenant, coreRepo, sourceCommitOID, targetBranch string,
	pathFilter map[string]struct{},
) ([]discoveredWorkflow, error) {
	_, entries, err := s.gitFetcher.ListWorkflowTree(ctx, coreTenant, coreRepo, sourceCommitOID, workflow.WorkflowsDir)
	if err != nil {
		if isGitTreeNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s at %s: %w", workflow.WorkflowsDir, sourceCommitOID, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })

	compiler := workflow.NewCompiler(workflow.Options{})
	var out []discoveredWorkflow
	for _, entry := range entries {
		if entry.Type != "" && entry.Type != "blob" {
			continue
		}
		ext := strings.ToLower(path.Ext(entry.Name))
		if ext != ".yml" && ext != ".yaml" && ext != ".cue" {
			continue
		}
		wfPath := path.Join(workflow.WorkflowsDir, entry.Name)
		if len(pathFilter) > 0 {
			if _, ok := pathFilter[wfPath]; !ok {
				continue
			}
		}
		blob, bErr := s.gitFetcher.GetBlob(ctx, coreTenant, coreRepo, entry.OID, uint64(workflow.MaxRawWorkflowBytes))
		if bErr != nil {
			return nil, fmt.Errorf("get workflow blob %s (%s): %w", wfPath, entry.OID, bErr)
		}
		ir, cErr := compiler.CompileBytes(ctx, wfPath, blob, nil)
		if cErr != nil {
			continue
		}
		if !matchesPRTrigger(ir.Triggers, targetBranch) {
			continue
		}
		out = append(out, discoveredWorkflow{
			Path:    wfPath,
			BlobOID: entry.OID,
			Spec:    *ir,
		})
	}
	return out, nil
}

func matchesPRTrigger(triggers []workflow.TriggerIR, targetBranch string) bool {
	for _, tr := range triggers {
		ev := strings.ToLower(strings.TrimSpace(tr.Event))
		if ev != "pull_request" && ev != "pull_request_target" {
			continue
		}
		if len(tr.Branches) == 0 {
			return true
		}
		for _, pattern := range tr.Branches {
			if matchBranchPattern(strings.TrimSpace(pattern), targetBranch) {
				return true
			}
		}
	}
	return false
}

func forceSpecPool(spec workflow.WorkflowIR, pool string) workflow.WorkflowIR {
	cp := spec
	cp.Jobs = make([]workflow.JobIR, len(spec.Jobs))
	for i, j := range spec.Jobs {
		j.RunnerPool = pool
		cp.Jobs[i] = j
	}
	return cp
}

func ensureTrustedSpecPool(spec workflow.WorkflowIR) workflow.WorkflowIR {
	cp := spec
	cp.Jobs = make([]workflow.JobIR, len(spec.Jobs))
	for i, j := range spec.Jobs {
		if !IsProtectedPool(j.RunnerPool) {
			j.RunnerPool = PoolProtected
		}
		cp.Jobs[i] = j
	}
	return cp
}

func normalizeRefName(ref, fallback string) string {
	r := strings.TrimSpace(ref)
	if r == "" {
		return fallback
	}
	if !strings.HasPrefix(r, "refs/") {
		return "refs/heads/" + r
	}
	return r
}

func toPathSet(paths []string) map[string]struct{} {
	if len(paths) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}
