package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"stravin.dev/platform/pkg/workflow"
)

const (
	// JobIsolationHost runs shell steps directly on the runner host/container.
	JobIsolationHost = "host"
	// JobIsolationDocker runs each job in a dedicated ephemeral Docker container.
	JobIsolationDocker = "docker"

	// DefaultJobImage is the fallback ephemeral container image when a job omits container:.
	DefaultJobImage = "platform-stravin-runner-job:latest"
	// DefaultJobMemory is the default per-job container memory limit.
	DefaultJobMemory = "1g"
	// DefaultJobPidsLimit is the default per-job container PIDs limit.
	DefaultJobPidsLimit = 256

	containerWorkspaceDir = "/workspace"
	defaultContainerPATH  = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	dockerCleanupTimeout  = 15 * time.Second
	dockerKillTimeout     = 5 * time.Second
	dockerCmdFileTimeout  = 10 * time.Second
)

// JobSandboxSpec describes the ephemeral per-job execution environment to provision.
type JobSandboxSpec struct {
	JobID     string
	Image     string
	WorkDir   string
	Memory    string
	PidsLimit int
}

// JobSandbox is an active ephemeral per-job execution environment (Docker container now,
// or future Firecracker/Kata/vfkit microVM backends implementing the same seam).
type JobSandbox interface {
	ExecStep(ctx context.Context, req StepExecRequest) (StepExecResult, error)
	Close(ctx context.Context) error
}

// JobSandboxFactory is the pluggable Strategy interface for provisioning per-job sandboxes.
type JobSandboxFactory interface {
	Start(ctx context.Context, spec JobSandboxSpec) (JobSandbox, error)
}

// DockerJobSandboxFactory provisions hardened ephemeral Docker containers via the Docker CLI.
type DockerJobSandboxFactory struct {
	Binary       string
	DefaultImage string
	Memory       string
	PidsLimit    int
}

// Start creates a hardened container, copies spec.WorkDir into /workspace via docker cp,
// and starts the container keep-alive process.
func (f *DockerJobSandboxFactory) Start(ctx context.Context, spec JobSandboxSpec) (JobSandbox, error) {
	bin := strings.TrimSpace(f.Binary)
	if bin == "" {
		bin = "docker"
	}

	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = strings.TrimSpace(f.DefaultImage)
	}
	if err := workflow.ValidateContainerImageRef(image); err != nil {
		return nil, fmt.Errorf("invalid job container image: %w", err)
	}

	memory := strings.TrimSpace(spec.Memory)
	if memory == "" {
		memory = strings.TrimSpace(f.Memory)
	}
	if memory == "" {
		memory = DefaultJobMemory
	}
	if strings.HasPrefix(memory, "-") || strings.ContainsAny(memory, " \t\r\n") {
		return nil, fmt.Errorf("invalid job memory limit %q", memory)
	}

	pidsLimit := spec.PidsLimit
	if pidsLimit <= 0 {
		pidsLimit = f.PidsLimit
	}
	if pidsLimit <= 0 {
		pidsLimit = DefaultJobPidsLimit
	}

	createArgs := []string{
		"create",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
		fmt.Sprintf("--pids-limit=%d", pidsLimit),
		"--memory=" + memory,
		"--workdir=" + containerWorkspaceDir,
		"--entrypoint=",
		"--",
		image,
		"sh", "-c", "sleep infinity",
	}

	cidOut, err := runDockerOutput(ctx, bin, createArgs...)
	if err != nil {
		return nil, fmt.Errorf("docker create (%s): %w", image, err)
	}
	cid := strings.TrimSpace(cidOut)
	if cid == "" {
		return nil, fmt.Errorf("docker create (%s): empty container id", image)
	}

	sb := &DockerJobSandbox{
		bin:         bin,
		containerID: cid,
	}

	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		if err := runDockerCmd(ctx, bin, "cp", wd+"/.", cid+":"+containerWorkspaceDir); err != nil {
			_ = sb.Close(context.Background())
			return nil, fmt.Errorf("docker cp workspace: %w", err)
		}
	}

	if err := runDockerCmd(ctx, bin, "start", cid); err != nil {
		_ = sb.Close(context.Background())
		return nil, fmt.Errorf("docker start: %w", err)
	}

	return sb, nil
}

// DockerJobSandbox manages a single ephemeral Docker container for one job.
type DockerJobSandbox struct {
	bin         string
	containerID string
	closeOnce   sync.Once
	closeErr    error
}

// ContainerID returns the underlying Docker container ID.
func (s *DockerJobSandbox) ContainerID() string {
	return s.containerID
}

// ExecStep runs a shell step inside the container via docker exec with a 0600 --env-file,
// STRAVIN_* command-file round-trip support, secret-masked log streaming, and immediate
// docker kill on context cancellation.
func (s *DockerJobSandbox) ExecStep(ctx context.Context, req StepExecRequest) (StepExecResult, error) {
	cf, err := NewCommandFiles()
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	defer cf.Cleanup()

	if len(req.State) > 0 {
		keys := make([]string, 0, len(req.State))
		for k := range req.State {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var sb strings.Builder
		for _, k := range keys {
			fmt.Fprintf(&sb, "%s=%s\n", k, req.State[k])
		}
		if err := os.WriteFile(cf.State, []byte(sb.String()), 0o600); err != nil {
			return StepExecResult{ExitCode: 1}, fmt.Errorf("seed step state file: %w", err)
		}
	}

	containerCmdDir := "/tmp/" + filepath.Base(cf.Dir)
	if err := runDockerCmd(ctx, s.bin, "cp", cf.Dir, s.containerID+":/tmp/"); err != nil {
		return StepExecResult{ExitCode: 1}, fmt.Errorf("copy step command files into container: %w", err)
	}

	cmdFilesEnv := map[string]string{
		"STRAVIN_OUTPUT": containerCmdDir + "/output",
		"STRAVIN_ENV":    containerCmdDir + "/env",
		"STRAVIN_PATH":   containerCmdDir + "/path",
		"STRAVIN_STATE":  containerCmdDir + "/state",
	}

	envMap := buildContainerStepEnv(req.Env, req.Step.Env, req.RuntimeEnv, cmdFilesEnv, req.PathDirs)
	envFile, err := writeDockerEnvFile(envMap)
	if err != nil {
		return StepExecResult{ExitCode: 1}, err
	}
	defer func() { _ = os.Remove(envFile) }()

	workdir := resolveContainerWorkDir(req.Step.WorkingDirectory)
	execArgs := []string{
		"exec",
		"-i",
		"--env-file", envFile,
		"-w", workdir,
		s.containerID,
		"sh", "-e", "-c", req.Step.Run,
	}

	cmd := exec.Command(s.bin, execArgs...) //#nosec G204 -- controlled docker exec invocation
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
		return StepExecResult{ExitCode: 1}, fmt.Errorf("start docker exec step: %w", err)
	}

	doneCh := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerKillTimeout)
			defer cancel()
			_ = runDockerCmd(killCtx, s.bin, "kill", s.containerID)
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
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

	var (
		outputs      map[string]string
		envUpdates   map[string]string
		denied       []string
		pathAdds     []string
		stateUpdates map[string]string
	)
	if ctx.Err() == nil {
		readDir, mkErr := os.MkdirTemp("", "stravin-cmd-out-*")
		if mkErr == nil {
			defer func() { _ = os.RemoveAll(readDir) }()
			cpCtx, cancelCP := context.WithTimeout(context.Background(), dockerCmdFileTimeout)
			cpErr := runDockerCmd(cpCtx, s.bin, "cp", s.containerID+":"+containerCmdDir+"/.", readDir)
			cancelCP()
			if cpErr == nil {
				outputs, _ = ParseKeyValueFile(filepath.Join(readDir, "output"))
				envUpdates, denied, _ = ParseEnvFile(filepath.Join(readDir, "env"))
				pathAdds, _ = ParsePathFile(filepath.Join(readDir, "path"))
				stateUpdates, _ = ParseKeyValueFile(filepath.Join(readDir, "state"))
			}
		}
		rmCtx, cancelRM := context.WithTimeout(context.Background(), dockerCmdFileTimeout)
		_ = runDockerCmd(rmCtx, s.bin, "exec", s.containerID, "rm", "-rf", containerCmdDir)
		cancelRM()
	}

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

// Close unconditionally removes the container via docker rm -f using a fresh background
// timeout context so cancelled jobs cannot leak containers.
func (s *DockerJobSandbox) Close(_ context.Context) error {
	s.closeOnce.Do(func() {
		if s.containerID == "" {
			return
		}
		rmCtx, cancel := context.WithTimeout(context.Background(), dockerCleanupTimeout)
		defer cancel()
		s.closeErr = runDockerCmd(rmCtx, s.bin, "rm", "-f", s.containerID)
	})
	return s.closeErr
}

func buildContainerStepEnv(baseEnv, stepEnv, runtimeEnv, cmdFilesEnv map[string]string, extraPaths []string) map[string]string {
	env := make(map[string]string, len(baseEnv)+len(stepEnv)+len(runtimeEnv)+len(cmdFilesEnv)+1)
	copyAllowedEnv(env, baseEnv)
	copyAllowedEnv(env, stepEnv)
	maps.Copy(env, runtimeEnv)
	maps.Copy(env, cmdFilesEnv)
	if len(extraPaths) > 0 {
		prefix := strings.Join(extraPaths, ":")
		basePath := env["PATH"]
		if basePath == "" {
			basePath = defaultContainerPATH
		}
		env["PATH"] = prefix + ":" + basePath
	}
	return env
}

func resolveContainerWorkDir(stepWorkDir string) string {
	wd := strings.TrimSpace(stepWorkDir)
	if wd == "" {
		return containerWorkspaceDir
	}
	if strings.HasPrefix(wd, "/") {
		return path.Clean(wd)
	}
	return path.Join(containerWorkspaceDir, wd)
}

func runDockerOutput(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...) //#nosec G204 -- controlled docker invocation
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

func runDockerCmd(ctx context.Context, bin string, args ...string) error {
	_, err := runDockerOutput(ctx, bin, args...)
	return err
}
