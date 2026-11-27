package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"stravin.dev/platform/pkg/workflow"
)

const (
	// MaxWorkflowCallDepth enforces ADR-0005 max reusable workflow nesting depth (<= 4).
	MaxWorkflowCallDepth = 4
)

// Domain sentinel errors for Wave 4 reusable workflow_call resolution (ADR-0005).
var (
	ErrUnpinnedWorkflowCall      = errors.New("cross-repo workflow_call must be pinned to a full commit SHA")
	ErrWorkflowCallCycle         = errors.New("workflow_call cycle detected")
	ErrWorkflowCallDepthExceeded = errors.New("workflow_call nesting depth exceeds maximum 4")
	ErrSecretsInheritForbidden   = errors.New("secrets: inherit is forbidden across cross-repo or untrusted boundaries")
	ErrWorkflowCallInputInvalid  = errors.New("workflow_call input validation failed")
	ErrWorkflowCallSecretMissing = errors.New("workflow_call required secret missing")
	ErrNotReusableWorkflow       = errors.New("target workflow does not declare on.workflow_call")
)

var (
	reCallSHA1      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reCallSHA256    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reInputExpr     = regexp.MustCompile(`\$\{\{\s*inputs\.([A-Za-z0-9_-]+)\s*\}\}`)
	reJobOutputExpr = regexp.MustCompile(`\$\{\{\s*jobs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)\s*\}\}`)
	reNeedOutExpr   = regexp.MustCompile(`\$\{\{\s*needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)\s*\}\}`)
)

// WorkflowSource holds raw bytes and optional .stravin/lib/*.cue helpers for a fetched reusable workflow.
type WorkflowSource struct {
	RepoID   string
	Ref      string
	Path     string
	Raw      []byte
	LibFiles map[string][]byte
}

// WorkflowSourceFetcher abstracts fetching same-repo and cross-repo SHA-pinned workflows.
type WorkflowSourceFetcher interface {
	FetchWorkflow(ctx context.Context, tenantID, repoID, ref, filePath string) (WorkflowSource, error)
}

// InMemoryWorkflowFetcher is an in-memory WorkflowSourceFetcher for tests and local seeding.
type InMemoryWorkflowFetcher struct {
	mu      sync.RWMutex
	sources map[string]WorkflowSource
}

// NewInMemoryWorkflowFetcher creates an empty InMemoryWorkflowFetcher.
func NewInMemoryWorkflowFetcher() *InMemoryWorkflowFetcher {
	return &InMemoryWorkflowFetcher{
		sources: make(map[string]WorkflowSource),
	}
}

func workflowSourceKey(tenantID, repoID, ref, filePath string) string {
	return tenantID + "\x00" + repoID + "\x00" + ref + "\x00" + path.Clean(filePath)
}

// Put registers a workflow file for (tenantID, repoID, ref, filePath).
func (f *InMemoryWorkflowFetcher) Put(tenantID, repoID, ref, filePath string, raw []byte, libFiles map[string][]byte) {
	f.mu.Lock()
	cp := make([]byte, len(raw))
	copy(cp, raw)
	var libs map[string][]byte
	if len(libFiles) > 0 {
		libs = make(map[string][]byte, len(libFiles))
		for k, v := range libFiles {
			vc := make([]byte, len(v))
			copy(vc, v)
			libs[k] = vc
		}
	}
	f.sources[workflowSourceKey(tenantID, repoID, ref, filePath)] = WorkflowSource{
		RepoID:   repoID,
		Ref:      ref,
		Path:     path.Clean(filePath),
		Raw:      cp,
		LibFiles: libs,
	}
	f.mu.Unlock()
}

// FetchWorkflow looks up a registered workflow source.
func (f *InMemoryWorkflowFetcher) FetchWorkflow(_ context.Context, tenantID, repoID, ref, filePath string) (WorkflowSource, error) {
	f.mu.RLock()
	src, ok := f.sources[workflowSourceKey(tenantID, repoID, ref, filePath)]
	f.mu.RUnlock()
	if !ok {
		return WorkflowSource{}, fmt.Errorf("%w: workflow %s/%s@%s not found", ErrNotFound, repoID, filePath, ref)
	}
	return src, nil
}

// WorkflowCallRef is a parsed and validated job-level `uses:` reference.
type WorkflowCallRef struct {
	RepoID      string
	Ref         string
	Path        string
	IsCrossRepo bool
}

// CallKey returns a canonical identity key used for cycle detection.
func (r WorkflowCallRef) CallKey() string {
	return r.RepoID + "@" + r.Ref + ":" + r.Path
}

// ParseWorkflowCallRef parses and validates a same-repo (`./.stravin/workflows/...`) or
// cross-repo SHA-pinned (`owner/repo/.stravin/workflows/...@<full-sha>`) workflow_call reference.
func ParseWorkflowCallRef(uses, callerRepoID, callerCommitOID string) (WorkflowCallRef, error) {
	uses = strings.TrimSpace(uses)
	if uses == "" {
		return WorkflowCallRef{}, fmt.Errorf("%w: workflow_call uses must not be empty", ErrInvalidArgument)
	}

	// Same-repo local workflow reference.
	if strings.HasPrefix(uses, "./") {
		if strings.Contains(uses, "..") {
			return WorkflowCallRef{}, fmt.Errorf("%w: local workflow_call path %q must not contain '..'", ErrInvalidArgument, uses)
		}
		clean := path.Clean(strings.TrimPrefix(uses, "./"))
		if err := validateWorkflowFilePath(clean); err != nil {
			return WorkflowCallRef{}, err
		}
		return WorkflowCallRef{
			RepoID:      callerRepoID,
			Ref:         callerCommitOID,
			Path:        clean,
			IsCrossRepo: false,
		}, nil
	}

	// Cross-repo (or explicit @ref) reference: MUST be pinned to a full 40-char SHA-1 or 64-char SHA-256.
	at := strings.LastIndex(uses, "@")
	if at <= 0 || at == len(uses)-1 {
		return WorkflowCallRef{}, fmt.Errorf("%w: %q missing @<full-commit-sha>", ErrUnpinnedWorkflowCall, uses)
	}
	target := uses[:at]
	ref := uses[at+1:]
	if !reCallSHA1.MatchString(ref) && !reCallSHA256.MatchString(ref) {
		return WorkflowCallRef{}, fmt.Errorf("%w: mutable or short ref %q in %q rejected", ErrUnpinnedWorkflowCall, ref, uses)
	}
	if strings.Contains(target, "..") {
		return WorkflowCallRef{}, fmt.Errorf("%w: workflow_call path %q must not contain '..'", ErrInvalidArgument, uses)
	}

	const marker = "/" + workflow.WorkflowsDir + "/"
	idx := strings.Index(target, marker)
	if idx <= 0 {
		return WorkflowCallRef{}, fmt.Errorf("%w: cross-repo workflow_call %q must reference <repo>/.stravin/workflows/<file>", ErrInvalidArgument, uses)
	}
	repoID := strings.Trim(target[:idx], "/")
	filePath := path.Clean(target[idx+1:])
	if repoID == "" {
		return WorkflowCallRef{}, fmt.Errorf("%w: missing repository in %q", ErrInvalidArgument, uses)
	}
	if err := validateWorkflowFilePath(filePath); err != nil {
		return WorkflowCallRef{}, err
	}

	return WorkflowCallRef{
		RepoID:      repoID,
		Ref:         ref,
		Path:        filePath,
		IsCrossRepo: repoID != callerRepoID,
	}, nil
}

func validateWorkflowFilePath(filePath string) error {
	if !strings.HasPrefix(filePath, workflow.WorkflowsDir+"/") {
		return fmt.Errorf("%w: workflow_call path %q must reside under %s/", ErrInvalidArgument, filePath, workflow.WorkflowsDir)
	}
	ext := strings.ToLower(path.Ext(filePath))
	if ext != ".yml" && ext != ".yaml" && ext != ".cue" {
		return fmt.Errorf("%w: workflow_call path %q must have .yml, .yaml, or .cue extension", ErrInvalidArgument, filePath)
	}
	return nil
}

// WorkflowCallPolicy configures security guardrails on WorkflowCallResolver.
type WorkflowCallPolicy struct {
	// AllowSameRepoInheritSecrets permits `secrets: inherit` ONLY for trusted same-repo calls.
	// Defaults to false; cross-repo or untrusted calls ALWAYS reject `secrets: inherit`.
	AllowSameRepoInheritSecrets bool
	// MaxDepth overrides MaxWorkflowCallDepth if > 0 and <= MaxWorkflowCallDepth.
	MaxDepth int
}

// WorkflowCallContext carries caller identity and trust boundary metadata during resolution.
type WorkflowCallContext struct {
	TenantID     string
	RepoID       string
	CommitOID    string
	RefName      string
	WorkflowPath string
	RunnerPool   string
	Untrusted    bool
}

// WorkflowCallOutputMapping maps a called workflow's declared outputs (from its expanded child jobs)
// back onto the caller job ID so downstream jobs can consume needs.<caller_job_id>.outputs.*.
type WorkflowCallOutputMapping struct {
	CallerJobID string            `json:"caller_job_id"`
	TerminalIDs []string          `json:"terminal_ids"`
	Outputs     map[string]string `json:"outputs"`
}

// ResolvedWorkflow holds the flattened WorkflowIR and output-bubbling mappings ready for DAG execution.
type ResolvedWorkflow struct {
	Spec           workflow.WorkflowIR         `json:"spec"`
	OutputMappings []WorkflowCallOutputMapping `json:"output_mappings,omitempty"`
}

// HasWorkflowCalls reports whether any job in spec invokes a reusable workflow via job-level uses.
func HasWorkflowCalls(spec workflow.WorkflowIR) bool {
	for _, j := range spec.Jobs {
		if j.WorkflowCall != nil {
			return true
		}
	}
	return false
}

// WorkflowCallResolver expands Wave 4 reusable workflow calls into a validated flat DAG subgraph
// enforcing ADR-0005 pinning, cycle detection, depth <= 4, typed inputs, outputs bubbling, and secrets isolation.
type WorkflowCallResolver struct {
	fetcher  WorkflowSourceFetcher
	compiler *workflow.Compiler
	policy   WorkflowCallPolicy
}

// NewWorkflowCallResolver constructs a WorkflowCallResolver backed by fetcher.
func NewWorkflowCallResolver(fetcher WorkflowSourceFetcher, policy WorkflowCallPolicy) *WorkflowCallResolver {
	return &WorkflowCallResolver{
		fetcher:  fetcher,
		compiler: workflow.NewCompiler(workflow.Options{}),
		policy:   policy,
	}
}

func (r *WorkflowCallResolver) maxDepth() int {
	if r.policy.MaxDepth > 0 && r.policy.MaxDepth <= MaxWorkflowCallDepth {
		return r.policy.MaxDepth
	}
	return MaxWorkflowCallDepth
}

// Resolve expands all job-level workflow_call nodes in rootSpec into executable jobs with rewritten
// needs edges and output-bubbling mappings.
func (r *WorkflowCallResolver) Resolve(
	ctx context.Context,
	callCtx WorkflowCallContext,
	rootSpec workflow.WorkflowIR,
) (ResolvedWorkflow, error) {
	if r == nil || r.fetcher == nil {
		return ResolvedWorkflow{}, fmt.Errorf("%w: workflow_call fetcher not configured", ErrInvalidArgument)
	}
	rootPath := callCtx.WorkflowPath
	if rootPath == "" {
		rootPath = rootSpec.SourcePath
	}
	if rootPath == "" {
		rootPath = workflow.WorkflowsDir + "/root.yml"
	}
	rootKey := WorkflowCallRef{
		RepoID: callCtx.RepoID,
		Ref:    callCtx.CommitOID,
		Path:   path.Clean(strings.TrimPrefix(rootPath, "./")),
	}.CallKey()

	isUntrusted := callCtx.Untrusted || IsUntrustedPool(callCtx.RunnerPool) || IsPRRefScope(callCtx.RefName)

	jobs, mappings, _, err := r.expandWorkflow(
		ctx,
		callCtx.TenantID,
		callCtx.RepoID,
		callCtx.CommitOID,
		isUntrusted,
		"",
		rootSpec,
		0,
		[]string{rootKey},
	)
	if err != nil {
		return ResolvedWorkflow{}, err
	}

	resolvedSpec := rootSpec
	resolvedSpec.Jobs = jobs
	return ResolvedWorkflow{
		Spec:           resolvedSpec,
		OutputMappings: mappings,
	}, nil
}

func (r *WorkflowCallResolver) expandWorkflow(
	ctx context.Context,
	tenantID, currentRepoID, currentCommitOID string,
	isUntrusted bool,
	idPrefix string,
	spec workflow.WorkflowIR,
	depth int,
	callStack []string,
) ([]workflow.JobIR, []WorkflowCallOutputMapping, map[string][]string, error) {
	// terminalByLocalID maps each local job ID in spec to its concrete terminal job ID(s) after expansion.
	terminalByLocalID := make(map[string][]string, len(spec.Jobs))
	// nestedMappings tracks output mappings produced by child workflow_call jobs in this scope.
	nestedMappings := make(map[string]WorkflowCallOutputMapping)

	var expandedJobs []workflow.JobIR
	var allMappings []WorkflowCallOutputMapping

	// Process jobs in topological order so upstream workflow_call terminal IDs are known before rewriting downstream needs.
	orderedJobs, err := topoSortJobs(spec.Jobs)
	if err != nil {
		return nil, nil, nil, err
	}

	for _, job := range orderedJobs {
		rewrittenNeeds := rewriteNeeds(job.Needs, terminalByLocalID, idPrefix)
		scopedID := qualifyJobID(idPrefix, job.ID)

		if job.WorkflowCall == nil {
			jCopy := cloneJobIR(job)
			jCopy.ID = scopedID
			jCopy.Needs = rewrittenNeeds
			expandedJobs = append(expandedJobs, jCopy)
			terminalByLocalID[job.ID] = []string{scopedID}
			continue
		}

		// Depth check (ADR-0005: max nesting depth <= 4).
		nextDepth := depth + 1
		if nextDepth > r.maxDepth() {
			return nil, nil, nil, fmt.Errorf("%w: job %q at depth %d (max %d)", ErrWorkflowCallDepthExceeded, job.ID, nextDepth, r.maxDepth())
		}

		// Parse & enforce SHA pinning for cross-repo calls.
		ref, err := ParseWorkflowCallRef(job.WorkflowCall.Uses, currentRepoID, currentCommitOID)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("job %q: %w", job.ID, err)
		}

		// Enforce strict secrets: boundary isolation.
		if job.WorkflowCall.InheritSecrets {
			if ref.IsCrossRepo || isUntrusted || !r.policy.AllowSameRepoInheritSecrets {
				return nil, nil, nil, fmt.Errorf("%w: job %q calling %q", ErrSecretsInheritForbidden, job.ID, job.WorkflowCall.Uses)
			}
		}

		// Cycle detection against active call stack.
		callKey := ref.CallKey()
		if slices.Contains(callStack, callKey) {
			return nil, nil, nil, fmt.Errorf("%w: %s -> %s", ErrWorkflowCallCycle, strings.Join(callStack, " -> "), callKey)
		}

		// Fetch & compile reusable workflow.
		src, err := r.fetcher.FetchWorkflow(ctx, tenantID, ref.RepoID, ref.Ref, ref.Path)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("job %q fetch %s: %w", job.ID, job.WorkflowCall.Uses, err)
		}
		calleeIR, err := r.compiler.CompileBytes(ctx, src.Path, src.Raw, src.LibFiles)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("job %q compile %s: %w", job.ID, job.WorkflowCall.Uses, err)
		}
		if calleeIR.WorkflowCall == nil {
			return nil, nil, nil, fmt.Errorf("%w: %q", ErrNotReusableWorkflow, job.WorkflowCall.Uses)
		}

		// Validate typed inputs and resolve defaults.
		resolvedInputs, err := validateAndResolveInputs(job.ID, calleeIR.WorkflowCall.Inputs, job.WorkflowCall.With)
		if err != nil {
			return nil, nil, nil, err
		}

		// Validate explicit secrets contract and build isolated secret map.
		isolatedSecrets, err := validateAndIsolateSecrets(job.ID, calleeIR.WorkflowCall.Secrets, job.WorkflowCall)
		if err != nil {
			return nil, nil, nil, err
		}

		// Substitute inputs into callee jobs and attach isolated secrets + caller needs on entry jobs.
		preparedCallee := prepareCalleeWorkflow(*calleeIR, resolvedInputs, isolatedSecrets, job.RunnerPool)

		nextStack := make([]string, len(callStack)+1)
		copy(nextStack, callStack)
		nextStack[len(callStack)] = callKey

		childUntrusted := isUntrusted || ref.IsCrossRepo
		childJobs, childMappings, childTerminals, err := r.expandWorkflow(
			ctx,
			tenantID,
			ref.RepoID,
			ref.Ref,
			childUntrusted,
			scopedID,
			preparedCallee,
			nextDepth,
			nextStack,
		)
		if err != nil {
			return nil, nil, nil, err
		}

		// Wire caller's upstream needs onto entry jobs of the called workflow (jobs with no internal needs).
		if len(rewrittenNeeds) > 0 {
			for i := range childJobs {
				if len(childJobs[i].Needs) == 0 {
					childJobs[i].Needs = append([]string(nil), rewrittenNeeds...)
				}
			}
		}

		expandedJobs = append(expandedJobs, childJobs...)
		allMappings = append(allMappings, childMappings...)

		// Identify terminal job IDs of the expanded callee subgraph.
		terminals := computeTerminalJobIDs(childJobs)
		terminalByLocalID[job.ID] = terminals

		// Build output-bubbling mapping from callee's on.workflow_call.outputs -> caller job ID.
		if len(calleeIR.WorkflowCall.Outputs) > 0 {
			outMap := make(map[string]string, len(calleeIR.WorkflowCall.Outputs))
			for outName, outDef := range calleeIR.WorkflowCall.Outputs {
				outMap[outName] = rewriteCalleeOutputExpr(outDef.Value, scopedID, childTerminals, childMappings)
			}
			m := WorkflowCallOutputMapping{
				CallerJobID: scopedID,
				TerminalIDs: terminals,
				Outputs:     outMap,
			}
			allMappings = append(allMappings, m)
			nestedMappings[job.ID] = m
		}
	}

	_ = nestedMappings
	return expandedJobs, allMappings, terminalByLocalID, nil
}

func validateAndResolveInputs(
	callerJobID string,
	schema map[string]workflow.WorkflowCallInput,
	provided map[string]string,
) (map[string]string, error) {
	resolved := make(map[string]string, len(schema))

	// Reject unknown inputs when the callee defines an input schema.
	for k := range provided {
		if _, declared := schema[k]; !declared {
			return nil, fmt.Errorf("%w: job %q passed undeclared input %q", ErrWorkflowCallInputInvalid, callerJobID, k)
		}
	}

	for name, def := range schema {
		val, ok := provided[name]
		if !ok || val == "" {
			if def.Default != "" {
				val = def.Default
				ok = true
			} else if def.Required {
				return nil, fmt.Errorf("%w: job %q missing required input %q", ErrWorkflowCallInputInvalid, callerJobID, name)
			}
		}
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(def.Type)) {
		case "", "string":
			// Any string is valid.
		case "boolean":
			if val != "true" && val != "false" {
				return nil, fmt.Errorf("%w: job %q input %q expects boolean, got %q", ErrWorkflowCallInputInvalid, callerJobID, name, val)
			}
		case "number":
			if _, err := strconv.ParseFloat(val, 64); err != nil {
				return nil, fmt.Errorf("%w: job %q input %q expects number, got %q", ErrWorkflowCallInputInvalid, callerJobID, name, val)
			}
		default:
			return nil, fmt.Errorf("%w: job %q input %q has unsupported type %q", ErrWorkflowCallInputInvalid, callerJobID, name, def.Type)
		}
		resolved[name] = val
	}
	return resolved, nil
}

func validateAndIsolateSecrets(
	callerJobID string,
	declared map[string]workflow.WorkflowCallSecret,
	call *workflow.WorkflowCallJobIR,
) (map[string]string, error) {
	isolated := make(map[string]string, len(declared))
	if call.InheritSecrets {
		// Allowed only for same-repo trusted calls when explicitly enabled in policy.
		return isolated, nil
	}
	for name, sec := range declared {
		val, ok := call.Secrets[name]
		if !ok || strings.TrimSpace(val) == "" {
			if sec.Required {
				return nil, fmt.Errorf("%w: job %q missing required secret %q", ErrWorkflowCallSecretMissing, callerJobID, name)
			}
			continue
		}
		isolated[name] = val
	}
	return isolated, nil
}

func prepareCalleeWorkflow(
	callee workflow.WorkflowIR,
	inputs map[string]string,
	isolatedSecrets map[string]string,
	callerPool string,
) workflow.WorkflowIR {
	out := callee
	out.Jobs = make([]workflow.JobIR, len(callee.Jobs))
	for i, j := range callee.Jobs {
		jc := cloneJobIR(j)
		if jc.RunnerPool == "" && callerPool != "" {
			jc.RunnerPool = callerPool
		}
		jc.Name = substituteInputs(jc.Name, inputs)
		jc.If = substituteInputs(jc.If, inputs)
		if len(jc.Env) > 0 {
			for k, v := range jc.Env {
				jc.Env[k] = substituteInputs(v, inputs)
			}
		}
		if len(isolatedSecrets) > 0 {
			if jc.Env == nil {
				jc.Env = make(map[string]string, len(isolatedSecrets))
			}
			for k, v := range isolatedSecrets {
				jc.Env["STRAVIN_CALL_SECRET_"+k] = v
			}
		}
		for sIdx := range jc.Steps {
			jc.Steps[sIdx].Name = substituteInputs(jc.Steps[sIdx].Name, inputs)
			jc.Steps[sIdx].Run = substituteInputs(jc.Steps[sIdx].Run, inputs)
			jc.Steps[sIdx].If = substituteInputs(jc.Steps[sIdx].If, inputs)
			for k, v := range jc.Steps[sIdx].Env {
				jc.Steps[sIdx].Env[k] = substituteInputs(v, inputs)
			}
			for k, v := range jc.Steps[sIdx].With {
				jc.Steps[sIdx].With[k] = substituteInputs(v, inputs)
			}
		}
		if jc.WorkflowCall != nil {
			for k, v := range jc.WorkflowCall.With {
				jc.WorkflowCall.With[k] = substituteInputs(v, inputs)
			}
		}
		out.Jobs[i] = jc
	}
	return out
}

func substituteInputs(s string, inputs map[string]string) string {
	if s == "" || len(inputs) == 0 || !strings.Contains(s, "${{") {
		return s
	}
	return reInputExpr.ReplaceAllStringFunc(s, func(match string) string {
		m := reInputExpr.FindStringSubmatch(match)
		if len(m) != 2 {
			return match
		}
		if val, ok := inputs[m[1]]; ok {
			return val
		}
		return match
	})
}

func rewriteCalleeOutputExpr(
	expr, scopedPrefix string,
	_ map[string][]string,
	childMappings []WorkflowCallOutputMapping,
) string {
	byCallerID := make(map[string]WorkflowCallOutputMapping, len(childMappings))
	for _, cm := range childMappings {
		byCallerID[cm.CallerJobID] = cm
	}
	return reJobOutputExpr.ReplaceAllStringFunc(expr, func(match string) string {
		m := reJobOutputExpr.FindStringSubmatch(match)
		if len(m) != 3 {
			return match
		}
		targetJob := qualifyJobID(scopedPrefix, m[1])
		outKey := m[2]
		// If the referenced job in the callee was itself a nested workflow_call, follow its output expression.
		if nested, ok := byCallerID[targetJob]; ok {
			if nestedExpr, exists := nested.Outputs[outKey]; exists {
				return nestedExpr
			}
		}
		return fmt.Sprintf("${{ jobs.%s.outputs.%s }}", targetJob, outKey)
	})
}

// evaluateOutputExpr resolves `${{ jobs.<id>.outputs.<key> }}` references against completed job outputs.
func evaluateOutputExpr(expr string, jobOutputs map[string]map[string]string) string {
	return reJobOutputExpr.ReplaceAllStringFunc(expr, func(match string) string {
		m := reJobOutputExpr.FindStringSubmatch(match)
		if len(m) != 3 {
			return ""
		}
		if outs, ok := jobOutputs[m[1]]; ok {
			return outs[m[2]]
		}
		return ""
	})
}

// substituteNeedsOutputs resolves `${{ needs.<job_id>.outputs.<key> }}` in strings.
func substituteNeedsOutputs(s string, needsOutputs map[string]map[string]string) string {
	if s == "" || len(needsOutputs) == 0 || !strings.Contains(s, "${{") {
		return s
	}
	return reNeedOutExpr.ReplaceAllStringFunc(s, func(match string) string {
		m := reNeedOutExpr.FindStringSubmatch(match)
		if len(m) != 3 {
			return match
		}
		if outs, ok := needsOutputs[m[1]]; ok {
			if val, exists := outs[m[2]]; exists {
				return val
			}
		}
		return match
	})
}

func qualifyJobID(prefix, id string) string {
	if prefix == "" {
		return id
	}
	return prefix + "__" + id
}

func rewriteNeeds(needs []string, terminalByLocalID map[string][]string, idPrefix string) []string {
	if len(needs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(needs))
	var out []string
	for _, dep := range needs {
		if terms, ok := terminalByLocalID[dep]; ok && len(terms) > 0 {
			for _, t := range terms {
				if _, exists := seen[t]; !exists {
					seen[t] = struct{}{}
					out = append(out, t)
				}
			}
			continue
		}
		q := qualifyJobID(idPrefix, dep)
		if _, exists := seen[q]; !exists {
			seen[q] = struct{}{}
			out = append(out, q)
		}
	}
	sort.Strings(out)
	return out
}

func computeTerminalJobIDs(jobs []workflow.JobIR) []string {
	depended := make(map[string]struct{}, len(jobs))
	for _, j := range jobs {
		for _, dep := range j.Needs {
			depended[dep] = struct{}{}
		}
	}
	var terminals []string
	for _, j := range jobs {
		if _, used := depended[j.ID]; !used {
			terminals = append(terminals, j.ID)
		}
	}
	sort.Strings(terminals)
	return terminals
}

func topoSortJobs(jobs []workflow.JobIR) ([]workflow.JobIR, error) {
	if err := detectDAGCycle(jobs); err != nil {
		return nil, err
	}
	byID := make(map[string]workflow.JobIR, len(jobs))
	inDeg := make(map[string]int, len(jobs))
	dependents := make(map[string][]string, len(jobs))
	for _, j := range jobs {
		byID[j.ID] = j
		inDeg[j.ID] = len(j.Needs)
		for _, dep := range j.Needs {
			dependents[dep] = append(dependents[dep], j.ID)
		}
	}

	var queue []string
	for _, j := range jobs {
		if inDeg[j.ID] == 0 {
			queue = append(queue, j.ID)
		}
	}
	sort.Strings(queue)

	var out []workflow.JobIR
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		out = append(out, byID[cur])
		nexts := dependents[cur]
		sort.Strings(nexts)
		for _, nxt := range nexts {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				queue = append(queue, nxt)
				sort.Strings(queue)
			}
		}
	}
	return out, nil
}

func cloneJobIR(j workflow.JobIR) workflow.JobIR {
	cp := j
	cp.Needs = append([]string(nil), j.Needs...)
	cp.RunsOn = append([]string(nil), j.RunsOn...)
	if j.Env != nil {
		cp.Env = make(map[string]string, len(j.Env))
		maps.Copy(cp.Env, j.Env)
	}
	if len(j.Steps) > 0 {
		cp.Steps = make([]workflow.StepIR, len(j.Steps))
		for i, st := range j.Steps {
			sc := st
			if st.Env != nil {
				sc.Env = make(map[string]string, len(st.Env))
				maps.Copy(sc.Env, st.Env)
			}
			if st.With != nil {
				sc.With = make(map[string]string, len(st.With))
				maps.Copy(sc.With, st.With)
			}
			cp.Steps[i] = sc
		}
	}
	if j.WorkflowCall != nil {
		wc := *j.WorkflowCall
		if j.WorkflowCall.With != nil {
			wc.With = make(map[string]string, len(j.WorkflowCall.With))
			maps.Copy(wc.With, j.WorkflowCall.With)
		}
		if j.WorkflowCall.Secrets != nil {
			wc.Secrets = make(map[string]string, len(j.WorkflowCall.Secrets))
			maps.Copy(wc.Secrets, j.WorkflowCall.Secrets)
		}
		cp.WorkflowCall = &wc
	}
	return cp
}
