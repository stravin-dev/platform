package runner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"stravin.dev/platform/pkg/workflow"
)

const (
	maxCompositeDepth = 8
	cancelGraceWindow = 50 * time.Millisecond
)

// ociDigestPattern enforces immutable @sha256:<64-hex> digest pinning (ADR-0005).
var ociDigestPattern = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

// StepExecRequest carries all inputs and mutable job state for executing one workflow step.
type StepExecRequest struct {
	Step       workflow.StepIR
	WorkDir    string
	Env        map[string]string
	PathDirs   []string
	State      map[string]string
	Secrets    []string
	OnLog      func(stepID, line string)
	Depth      int
	Dispatcher *RuntimeRegistry
}

// StepExecResult returns outputs, env mutations, PATH additions, state updates, and denied env keys.
type StepExecResult struct {
	ExitCode      int
	Outputs       map[string]string
	EnvUpdates    map[string]string
	DeniedEnvKeys []string
	PathAdditions []string
	StateUpdates  map[string]string
}

// StepRuntime is the pluggable Strategy interface for executing composite, oci, and wasm steps.
type StepRuntime interface {
	Name() workflow.StepRuntime
	Execute(ctx context.Context, req StepExecRequest) (StepExecResult, error)
}

// RuntimeRegistry dispatches steps to their configured StepRuntime tier.
type RuntimeRegistry struct {
	runtimes map[workflow.StepRuntime]StepRuntime
}

// NewRuntimeRegistry constructs a RuntimeRegistry with the given StepRuntime implementations.
func NewRuntimeRegistry(rts ...StepRuntime) *RuntimeRegistry {
	reg := &RuntimeRegistry{
		runtimes: make(map[workflow.StepRuntime]StepRuntime, len(rts)),
	}
	for _, rt := range rts {
		if rt != nil {
			reg.runtimes[rt.Name()] = rt
		}
	}
	return reg
}

// Resolve selects the appropriate StepRuntime for step.
func (r *RuntimeRegistry) Resolve(step workflow.StepIR) (StepRuntime, error) {
	tier := step.Runtime
	if tier == workflow.StepRuntimeUnspecified {
		switch {
		case strings.HasPrefix(step.Uses, "oci://"):
			tier = workflow.StepRuntimeOCI
		case strings.HasPrefix(step.Uses, "wasm://") || strings.HasSuffix(step.Uses, ".wasm"):
			tier = workflow.StepRuntimeWasm
		default:
			tier = workflow.StepRuntimeComposite
		}
	}
	rt, ok := r.runtimes[tier]
	if !ok {
		return nil, fmt.Errorf("unsupported step runtime %q", tier)
	}
	return rt, nil
}

// Execute dispatches req to the resolved StepRuntime.
func (r *RuntimeRegistry) Execute(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	rt, err := r.Resolve(req.Step)
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	req.Dispatcher = r
	return rt.Execute(ctx, req)
}

// CompositeAction defines a reusable composite action expanded into the runner's step queue.
type CompositeAction struct {
	Name  string
	Steps []workflow.StepIR
}

// ActionResolver resolves a uses: reference into a CompositeAction definition.
type ActionResolver interface {
	ResolveComposite(ctx context.Context, uses string) (CompositeAction, error)
}

// MapActionResolver is an in-memory ActionResolver useful for local actions and tests.
type MapActionResolver map[string]CompositeAction

// ResolveComposite looks up uses in the map.
func (m MapActionResolver) ResolveComposite(_ context.Context, uses string) (CompositeAction, error) {
	act, ok := m[uses]
	if !ok {
		return CompositeAction{}, fmt.Errorf("composite action %q not found", uses)
	}
	return act, nil
}

// CompositeRuntime executes shell run: steps and recursively expands composite uses: actions.
type CompositeRuntime struct {
	Resolver ActionResolver
}

// Name returns StepRuntimeComposite.
func (c *CompositeRuntime) Name() workflow.StepRuntime { return workflow.StepRuntimeComposite }

// Execute runs a shell step or recursively expands a composite action into the step queue.
func (c *CompositeRuntime) Execute(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	if req.Step.Uses != "" && req.Step.Run == "" {
		return c.executeCompositeAction(ctx, req)
	}
	return c.executeShellStep(ctx, req)
}

func (c *CompositeRuntime) executeCompositeAction(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	if req.Depth >= maxCompositeDepth {
		return StepExecResult{ExitCode: 1}, fmt.Errorf("composite action nesting depth exceeded (%d)", maxCompositeDepth)
	}
	if c.Resolver == nil {
		return StepExecResult{ExitCode: 1}, fmt.Errorf("no composite action resolver configured for %q", req.Step.Uses)
	}
	act, err := c.Resolver.ResolveComposite(ctx, req.Step.Uses)
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}

	mergedEnv := cloneMap(req.Env)
	maps.Copy(mergedEnv, req.Step.Env)
	for k, v := range req.Step.With {
		mergedEnv["INPUT_"+normalizeInputName(k)] = v
	}

	combined := StepExecResult{
		Outputs:      make(map[string]string),
		EnvUpdates:   make(map[string]string),
		StateUpdates: make(map[string]string),
	}
	pathDirs := append([]string(nil), req.PathDirs...)
	state := cloneMap(req.State)

	for _, child := range act.Steps {
		childReq := StepExecRequest{
			Step:       child,
			WorkDir:    req.WorkDir,
			Env:        cloneMap(mergedEnv),
			PathDirs:   append([]string(nil), pathDirs...),
			State:      cloneMap(state),
			Secrets:    req.Secrets,
			OnLog:      req.OnLog,
			Depth:      req.Depth + 1,
			Dispatcher: req.Dispatcher,
		}
		var subRes StepExecResult
		var subErr error
		if req.Dispatcher != nil {
			subRes, subErr = req.Dispatcher.Execute(ctx, childReq)
		} else {
			subRes, subErr = c.Execute(ctx, childReq)
		}
		maps.Copy(combined.Outputs, subRes.Outputs)
		maps.Copy(combined.EnvUpdates, subRes.EnvUpdates)
		maps.Copy(mergedEnv, subRes.EnvUpdates)
		combined.DeniedEnvKeys = append(combined.DeniedEnvKeys, subRes.DeniedEnvKeys...)
		combined.PathAdditions = append(combined.PathAdditions, subRes.PathAdditions...)
		pathDirs = append(subRes.PathAdditions, pathDirs...)
		maps.Copy(combined.StateUpdates, subRes.StateUpdates)
		maps.Copy(state, subRes.StateUpdates)
		if subErr != nil {
			combined.ExitCode = subRes.ExitCode
			if combined.ExitCode == 0 {
				combined.ExitCode = 1
			}
			return combined, subErr
		}
	}
	return combined, nil
}

func (c *CompositeRuntime) executeShellStep(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	cf, err := NewCommandFiles()
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	defer cf.Cleanup()

	// Seed STRAVIN_STATE if prior state exists.
	if len(req.State) > 0 {
		var sb strings.Builder
		for k, v := range req.State {
			fmt.Fprintf(&sb, "%s=%s\n", k, v)
		}
		_ = os.WriteFile(cf.State, []byte(sb.String()), 0o600)
	}

	envMap := buildProcessEnv(req.Env, req.Step.Env, cf.EnvVars(), req.PathDirs)
	cmd := exec.Command("sh", "-e", "-c", req.Step.Run) //#nosec G204 -- executing workflow step script by design
	if req.Step.WorkingDirectory != "" {
		cmd.Dir = req.Step.WorkingDirectory
	} else if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}
	cmd.Env = flattenEnv(envMap)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}

	if err := cmd.Start(); err != nil {
		return StepExecResult{ExitCode: 1}, fmt.Errorf("start shell step: %w", err)
	}

	// Enforce <200ms cancel propagation: SIGTERM process group -> grace -> SIGKILL.
	doneCh := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				timer := time.NewTimer(cancelGraceWindow)
				defer timer.Stop()
				select {
				case <-doneCh:
				case <-timer.C:
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				}
			}
		case <-doneCh:
		}
	}()

	var wg sync.WaitGroup
	streamPipe := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 16*1024), 512*1024)
		for sc.Scan() {
			if req.OnLog != nil {
				req.OnLog(req.Step.ID, MaskSecrets(sc.Text(), req.Secrets))
			}
		}
	}
	wg.Add(2)
	go streamPipe(stdoutPipe)
	go streamPipe(stderrPipe)

	wg.Wait()
	waitErr := cmd.Wait()
	close(doneCh)

	outputs, _ := ParseKeyValueFile(cf.Output)
	envUpdates, denied, _ := ParseEnvFile(cf.Env)
	pathAdds, _ := ParsePathFile(cf.Path)
	stateUpdates, _ := ParseKeyValueFile(cf.State)

	res := StepExecResult{
		Outputs:       outputs,
		EnvUpdates:    envUpdates,
		DeniedEnvKeys: denied,
		PathAdditions: pathAdds,
		StateUpdates:  stateUpdates,
	}

	if waitErr != nil {
		res.ExitCode = 1
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		}
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("step %q failed (exit %d): %w", req.Step.ID, res.ExitCode, waitErr)
	}
	return res, nil
}

// OCIExecSpec describes a hardened, digest-pinned container execution request.
type OCIExecSpec struct {
	Image       string
	WorkDir     string
	Env         map[string]string
	ReadOnlyFS  bool
	DropAllCaps bool
	OnLog       func(line string)
}

// OCIExecutor abstracts container execution (Docker CLI in production, mock in unit tests).
type OCIExecutor interface {
	RunContainer(ctx context.Context, spec OCIExecSpec) (int, error)
}

// DockerCLIExecutor runs digest-pinned OCI containers via local Docker Engine.
type DockerCLIExecutor struct {
	Binary string
}

// RunContainer executes a hardened container (--rm --read-only --cap-drop=ALL).
func (d *DockerCLIExecutor) RunContainer(ctx context.Context, spec OCIExecSpec) (int, error) {
	bin := d.Binary
	if bin == "" {
		bin = "docker"
	}
	args := []string{"run", "--rm"}
	if spec.ReadOnlyFS {
		args = append(args, "--read-only")
	}
	if spec.DropAllCaps {
		args = append(args, "--cap-drop=ALL")
	}
	if spec.WorkDir != "" {
		args = append(args, "-v", spec.WorkDir+":/workspace", "-w", "/workspace")
	}
	for k, v := range spec.Env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, strings.TrimPrefix(spec.Image, "oci://"))

	cmd := exec.CommandContext(ctx, bin, args...) //#nosec G204 -- controlled docker invocation
	out, err := cmd.CombinedOutput()
	if spec.OnLog != nil && len(out) > 0 {
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			spec.OnLog(line)
		}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), err
		}
		return 1, err
	}
	return 0, nil
}

// OCIRuntime executes digest-pinned OCI container actions (ADR-0005).
type OCIRuntime struct {
	Executor OCIExecutor
}

// Name returns StepRuntimeOCI.
func (o *OCIRuntime) Name() workflow.StepRuntime { return workflow.StepRuntimeOCI }

// Execute validates immutable @sha256 digest pinning and delegates to Executor.
func (o *OCIRuntime) Execute(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	image := strings.TrimSpace(req.Step.Uses)
	if !ociDigestPattern.MatchString(image) {
		return StepExecResult{ExitCode: 1}, fmt.Errorf("oci image %q must be pinned by immutable @sha256 digest", image)
	}
	execImpl := o.Executor
	if execImpl == nil {
		execImpl = &DockerCLIExecutor{}
	}

	cf, err := NewCommandFiles()
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	defer cf.Cleanup()

	env := cloneMap(req.Env)
	maps.Copy(env, req.Step.Env)
	maps.Copy(env, cf.EnvVars())
	for k, v := range req.Step.With {
		env["INPUT_"+normalizeInputName(k)] = v
	}

	code, err := execImpl.RunContainer(ctx, OCIExecSpec{
		Image:       image,
		WorkDir:     req.WorkDir,
		Env:         env,
		ReadOnlyFS:  true,
		DropAllCaps: true,
		OnLog: func(line string) {
			if req.OnLog != nil {
				req.OnLog(req.Step.ID, MaskSecrets(line, req.Secrets))
			}
		},
	})

	outputs, _ := ParseKeyValueFile(cf.Output)
	envUpdates, denied, _ := ParseEnvFile(cf.Env)
	pathAdds, _ := ParsePathFile(cf.Path)
	stateUpdates, _ := ParseKeyValueFile(cf.State)

	return StepExecResult{
		ExitCode:      code,
		Outputs:       outputs,
		EnvUpdates:    envUpdates,
		DeniedEnvKeys: denied,
		PathAdditions: pathAdds,
		StateUpdates:  stateUpdates,
	}, err
}

// WasmExecSpec describes a sandboxed Wasm action execution request (ADR-0005).
type WasmExecSpec struct {
	ModuleRef string
	WorkDir   string
	Env       map[string]string
	OnLog     func(line string)
}

// WasmExecutor is the clean pluggable seam for executing Wasm modules (e.g. wazero).
type WasmExecutor interface {
	RunModule(ctx context.Context, spec WasmExecSpec) (int, error)
}

// WasmRuntime executes optional sandboxed Wasm actions via WasmExecutor.
type WasmRuntime struct {
	Executor WasmExecutor
}

// Name returns StepRuntimeWasm.
func (w *WasmRuntime) Name() workflow.StepRuntime { return workflow.StepRuntimeWasm }

// Execute bridges INPUT_<NAME> and STRAVIN_* command files into the WasmExecutor seam.
func (w *WasmRuntime) Execute(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	if w.Executor == nil {
		return StepExecResult{ExitCode: 1}, fmt.Errorf("wasm executor not configured for module %q", req.Step.Uses)
	}
	cf, err := NewCommandFiles()
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	defer cf.Cleanup()

	env := cloneMap(req.Env)
	maps.Copy(env, req.Step.Env)
	maps.Copy(env, cf.EnvVars())
	for k, v := range req.Step.With {
		env["INPUT_"+normalizeInputName(k)] = v
	}

	code, err := w.Executor.RunModule(ctx, WasmExecSpec{
		ModuleRef: req.Step.Uses,
		WorkDir:   req.WorkDir,
		Env:       env,
		OnLog: func(line string) {
			if req.OnLog != nil {
				req.OnLog(req.Step.ID, MaskSecrets(line, req.Secrets))
			}
		},
	})

	outputs, _ := ParseKeyValueFile(cf.Output)
	envUpdates, denied, _ := ParseEnvFile(cf.Env)
	pathAdds, _ := ParsePathFile(cf.Path)
	stateUpdates, _ := ParseKeyValueFile(cf.State)

	return StepExecResult{
		ExitCode:      code,
		Outputs:       outputs,
		EnvUpdates:    envUpdates,
		DeniedEnvKeys: denied,
		PathAdditions: pathAdds,
		StateUpdates:  stateUpdates,
	}, err
}

func normalizeInputName(k string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(k), "-", "_"))
}

func cloneMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	maps.Copy(out, in)
	return out
}

func buildProcessEnv(baseEnv, stepEnv, cmdFilesEnv map[string]string, extraPaths []string) map[string]string {
	env := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	maps.Copy(env, baseEnv)
	maps.Copy(env, stepEnv)
	maps.Copy(env, cmdFilesEnv)
	if len(extraPaths) > 0 {
		prefix := strings.Join(extraPaths, string(os.PathListSeparator))
		if cur := env["PATH"]; cur != "" {
			env["PATH"] = prefix + string(os.PathListSeparator) + cur
		} else {
			env["PATH"] = prefix
		}
	}
	return env
}

func flattenEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}
