package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

const (
	// MaxRawWorkflowBytes caps raw workflow file size (512 KiB, ADR-0005).
	MaxRawWorkflowBytes = 512 * 1024
	// MaxCompiledIRBytes caps serialized compiled WorkflowIR size (1 MiB, ADR-0005).
	MaxCompiledIRBytes = 1024 * 1024
	// MaxMatrixJobs caps expanded matrix job combinations (256, ADR-0005).
	MaxMatrixJobs = 256
)

var (
	reExprBlock         = regexp.MustCompile(`\$\{\{(.*?)\}\}`)
	reHexSHA1           = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reHexSHA256         = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reOCIImageRef       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*(?::[0-9]+)?(?:/[a-zA-Z0-9][a-zA-Z0-9._-]*)*(?::[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127})?@sha256:[0-9a-f]{64}$`)
	reContainerImageRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/@:+-]*$`)
	reFirstParty        = regexp.MustCompile(`^stravin-actions/[A-Za-z0-9._-]+(?:/[A-Za-z0-9._/-]+)?@([A-Za-z0-9._-]+)$`)
)

// deniedEnvKeys blocks sensitive loader, runtime, and runner-control variables from
// being set via workflow/job/step env: maps or STRAVIN_ENV (ADR-0005).
var deniedEnvKeys = map[string]struct{}{
	"LD_PRELOAD":            {},
	"LD_LIBRARY_PATH":       {},
	"DYLD_INSERT_LIBRARIES": {},
	"DYLD_LIBRARY_PATH":     {},
	"NODE_OPTIONS":          {},
	"PYTHONSTARTUP":         {},
	"PYTHONPATH":            {},
	"PERL5OPT":              {},
	"RUBYOPT":               {},
	"BASH_ENV":              {},
	"ENV":                   {},
	"STRAVIN_RUNTIME_TOKEN": {},
	"STRAVIN_RUNTIME_URL":   {},
	"STRAVIN_CACHE_URL":     {},
	"STRAVIN_OUTPUT":        {},
	"STRAVIN_ENV":           {},
	"STRAVIN_PATH":          {},
	"STRAVIN_STATE":         {},
}

// IsDeniedEnvKey reports whether key is blocked from untrusted workflow env maps and STRAVIN_ENV.
func IsDeniedEnvKey(key string) bool {
	_, blocked := deniedEnvKeys[strings.ToUpper(strings.TrimSpace(key))]
	return blocked
}

// ValidateOCIImageRef validates a digest-pinned OCI image reference (without oci:// or docker:// scheme),
// rejecting leading dashes, whitespace, control characters, and unpinned digests.
func ValidateOCIImageRef(imageRef string) error {
	if imageRef == "" {
		return fmt.Errorf("OCI image reference must not be empty")
	}
	if strings.HasPrefix(imageRef, "-") {
		return fmt.Errorf("OCI image reference %q must not start with '-'", imageRef)
	}
	if !reOCIImageRef.MatchString(imageRef) {
		return fmt.Errorf("OCI image reference %q is invalid or not pinned to an immutable @sha256:<64 hex> digest", imageRef)
	}
	return nil
}

// ValidateContainerImageRef validates a job-level container image reference, rejecting
// empty values, leading dashes, whitespace, control characters, and shell metacharacters.
func ValidateContainerImageRef(imageRef string) error {
	if imageRef == "" {
		return fmt.Errorf("container image reference must not be empty")
	}
	if strings.HasPrefix(imageRef, "-") {
		return fmt.Errorf("container image reference %q must not start with '-'", imageRef)
	}
	for _, r := range imageRef {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("container image reference %q must not contain whitespace or control characters", imageRef)
		}
	}
	if !reContainerImageRef.MatchString(imageRef) {
		return fmt.Errorf("container image reference %q contains invalid characters", imageRef)
	}
	return nil
}

func validateEnvMap(scope string, env map[string]string) error {
	for k := range env {
		if IsDeniedEnvKey(k) {
			return fmt.Errorf("%s sets forbidden env key %q", scope, k)
		}
	}
	return nil
}

// untrustedContextPrefixes lists event-context expressions that MUST NOT be interpolated
// directly inside `run:` shell scripts (ADR-0005). Authors must bind them via `env:`.
var untrustedContextPrefixes = []string{
	"stravin.event.pull_request.title",
	"stravin.event.pull_request.body",
	"stravin.event.pull_request.head.ref",
	"stravin.event.pull_request.head.label",
	"stravin.event.head_ref",
	"stravin.head_ref",
	"stravin.event.comment.body",
	"stravin.event.review.body",
	"stravin.event.issue.title",
	"stravin.event.issue.body",
	"stravin.event.head_commit.message",
	"stravin.event.head_commit.author.name",
	"stravin.event.commits",
	"stravin.event.author.name",
	"stravin.event.sender.name",
	"stravin.actor_name",
	"github.event.pull_request.title",
	"github.event.pull_request.body",
	"github.event.pull_request.head.ref",
	"github.event.pull_request.head.label",
	"github.head_ref",
	"github.event.comment.body",
	"github.event.review.body",
	"github.event.issue.title",
	"github.event.issue.body",
	"github.event.head_commit.message",
	"github.event.commits",
}

// validateWorkflowSecurity runs the uniform post-IR ADR-0005 security pass on a compiled WorkflowIR.
func validateWorkflowSecurity(ir *WorkflowIR, maxIRBytes, maxMatrixJobs int) error {
	if maxIRBytes <= 0 {
		maxIRBytes = MaxCompiledIRBytes
	}
	if maxMatrixJobs <= 0 {
		maxMatrixJobs = MaxMatrixJobs
	}

	if len(ir.Jobs) == 0 {
		return fmt.Errorf("workflow %q must define at least one job", ir.Name)
	}
	if err := validateEnvMap(fmt.Sprintf("workflow %q", ir.Name), ir.Env); err != nil {
		return err
	}

	jobIDs := make(map[string]struct{}, len(ir.Jobs))
	for _, j := range ir.Jobs {
		jobIDs[j.ID] = struct{}{}
	}

	totalExpanded := 0
	for i := range ir.Jobs {
		job := &ir.Jobs[i]
		if job.Container != "" {
			if err := ValidateContainerImageRef(job.Container); err != nil {
				return fmt.Errorf("job %q container: %w", job.ID, err)
			}
		}
		if err := validateEnvMap(fmt.Sprintf("job %q", job.ID), job.Env); err != nil {
			return err
		}
		for _, svc := range job.Services {
			if err := validateEnvMap(fmt.Sprintf("job %q service %q", job.ID, svc.Name), svc.Env); err != nil {
				return err
			}
		}

		// Validate DAG needs references exist and have no self-dependency.
		for _, dep := range job.Needs {
			if dep == job.ID {
				return fmt.Errorf("job %q cannot depend on itself", job.ID)
			}
			if _, ok := jobIDs[dep]; !ok {
				return fmt.Errorf("job %q references unknown dependency %q", job.ID, dep)
			}
		}

		// Mutually exclusive: standard steps job vs. reserved Wave 4 WorkflowCallJob.
		if job.WorkflowCall != nil && len(job.Steps) > 0 {
			return fmt.Errorf("job %q cannot specify both job-level uses and steps", job.ID)
		}
		if job.WorkflowCall == nil && len(job.Steps) == 0 {
			return fmt.Errorf("job %q must specify either steps or job-level uses", job.ID)
		}

		// Validate job-level reusable workflow call pinning.
		if job.WorkflowCall != nil {
			if err := validateUsesPinning(job.WorkflowCall.Uses, true); err != nil {
				return fmt.Errorf("job %q workflow_call uses: %w", job.ID, err)
			}
		}

		// Compute and bound matrix expansion.
		expanded, err := countMatrixExpansion(job.Strategy, maxMatrixJobs)
		if err != nil {
			return fmt.Errorf("job %q: %w", job.ID, err)
		}
		job.ExpandedJobCount = expanded
		totalExpanded += expanded
		if totalExpanded > maxMatrixJobs {
			return fmt.Errorf("workflow %q expands to %d matrix jobs, exceeding maximum %d", ir.Name, totalExpanded, maxMatrixJobs)
		}

		// Validate each step.
		for idx, step := range job.Steps {
			if err := validateStepSecurity(job.ID, idx, step); err != nil {
				return err
			}
		}
	}

	if err := detectJobCycles(ir.Jobs); err != nil {
		return err
	}

	// Enforce compiled IR size limit (<= 1 MiB).
	encoded, err := json.Marshal(ir)
	if err != nil {
		return fmt.Errorf("marshal compiled IR: %w", err)
	}
	if len(encoded) > maxIRBytes {
		return fmt.Errorf("compiled workflow IR size %d bytes exceeds maximum %d bytes", len(encoded), maxIRBytes)
	}
	return nil
}

func validateStepSecurity(jobID string, idx int, step StepIR) error {
	if step.Uses == "" && step.Run == "" {
		return fmt.Errorf("job %q step %d must define either uses or run", jobID, idx)
	}
	if err := validateEnvMap(fmt.Sprintf("job %q step %d", jobID, idx), step.Env); err != nil {
		return err
	}

	// Validate ADR-0005 supported runtimes (composite, oci, wasm only; NO node).
	switch step.Runtime {
	case StepRuntimeUnspecified, StepRuntimeComposite, StepRuntimeOCI, StepRuntimeWasm:
	default:
		return fmt.Errorf("job %q step %d uses unsupported runtime %q (allowed: composite, oci, wasm)", jobID, idx, step.Runtime)
	}

	// Validate uses: pinning policy.
	if step.Uses != "" {
		if err := validateUsesPinning(step.Uses, false); err != nil {
			return fmt.Errorf("job %q step %d: %w", jobID, idx, err)
		}
	}

	// Reject untrusted ${{ }} context interpolation inside run: scripts.
	if step.Run != "" {
		if badExpr, ok := findUntrustedInterpolation(step.Run); ok {
			return fmt.Errorf(
				"job %q step %d interpolates untrusted expression %q directly in run: script; bind it via env: and reference \"$VAR\" instead",
				jobID, idx, badExpr,
			)
		}
	}
	return nil
}

func findUntrustedInterpolation(script string) (string, bool) {
	matches := reExprBlock.FindAllStringSubmatch(script, -1)
	for _, m := range matches {
		expr := strings.TrimSpace(m[1])
		normalized := strings.ToLower(strings.ReplaceAll(expr, " ", ""))
		for _, prefix := range untrustedContextPrefixes {
			if strings.Contains(normalized, prefix) {
				return m[0], true
			}
		}
	}
	return "", false
}

// validateUsesPinning enforces ADR-0005 pinning:
//   - Local repo paths (`./...`) allowed if they do not traverse outside the repo (`..`).
//   - First-party `stravin-actions/*` allowed with immutable version tag or SHA.
//   - OCI references (`oci://...` or `docker://...`) MUST pin `@sha256:<64 hex>`.
//   - All other external references MUST pin a full 40-char SHA-1 or 64-char SHA-256 commit OID.
func validateUsesPinning(uses string, isWorkflowCall bool) error {
	uses = strings.TrimSpace(uses)
	if uses == "" {
		return fmt.Errorf("uses reference must not be empty")
	}

	if strings.HasPrefix(uses, "./") {
		if strings.Contains(uses, "..") {
			return fmt.Errorf("local uses path %q must not contain '..' traversal", uses)
		}
		return nil
	}

	if strings.HasPrefix(uses, "oci://") || strings.HasPrefix(uses, "docker://") {
		imageRef := strings.TrimPrefix(strings.TrimPrefix(uses, "oci://"), "docker://")
		if err := ValidateOCIImageRef(imageRef); err != nil {
			return fmt.Errorf("OCI uses reference %q: %w", uses, err)
		}
		return nil
	}

	if !isWorkflowCall && reFirstParty.MatchString(uses) {
		return nil
	}

	at := strings.LastIndex(uses, "@")
	if at <= 0 || at == len(uses)-1 {
		return fmt.Errorf("external uses reference %q must specify @<full-commit-sha>", uses)
	}
	ref := uses[at+1:]
	if !reHexSHA1.MatchString(ref) && !reHexSHA256.MatchString(ref) {
		return fmt.Errorf("external uses reference %q must be pinned to a full 40-char SHA-1 or 64-char SHA-256 commit SHA (mutable ref %q rejected)", uses, ref)
	}
	return nil
}

func countMatrixExpansion(strategy *MatrixStrategyIR, maxJobs int) (int, error) {
	if strategy == nil {
		return 1, nil
	}
	total := 1
	if len(strategy.Dimensions) == 0 {
		if len(strategy.Include) > 0 {
			total = len(strategy.Include)
		}
	} else {
		for dim, vals := range strategy.Dimensions {
			if len(vals) == 0 {
				return 0, fmt.Errorf("matrix dimension %q must contain at least one value", dim)
			}
			total *= len(vals)
			if total > maxJobs {
				return 0, fmt.Errorf("matrix expansion exceeds maximum %d jobs", maxJobs)
			}
		}
		total += len(strategy.Include)
	}
	if len(strategy.Exclude) > 0 && total > len(strategy.Exclude) {
		total -= len(strategy.Exclude)
	}
	if total > maxJobs {
		return 0, fmt.Errorf("matrix expansion (%d jobs) exceeds maximum %d jobs", total, maxJobs)
	}
	if total < 1 {
		total = 1
	}
	return total, nil
}

func detectJobCycles(jobs []JobIR) error {
	adj := make(map[string][]string, len(jobs))
	for _, j := range jobs {
		adj[j.ID] = j.Needs
	}
	// 0 = unvisited, 1 = visiting, 2 = visited
	state := make(map[string]int, len(jobs))
	var visit func(id string) error
	visit = func(id string) error {
		state[id] = 1
		for _, dep := range adj[id] {
			switch state[dep] {
			case 1:
				return fmt.Errorf("cyclic job dependency detected involving %q -> %q", id, dep)
			case 0:
				if err := visit(dep); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		return nil
	}
	for _, j := range jobs {
		if state[j.ID] == 0 {
			if err := visit(j.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
