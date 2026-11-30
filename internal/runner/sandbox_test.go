package runner_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/runner"
	"stravin.dev/platform/pkg/workflow"
)

type fakeDockerHarness struct {
	bin        string
	root       string
	logFile    string
	createArgs string
	envCopy    string
	envMode    string
	envPath    string
}

func newFakeDockerHarness(t *testing.T) *fakeDockerHarness {
	t.Helper()
	tmp := t.TempDir()
	h := &fakeDockerHarness{
		bin:        filepath.Join(tmp, "fake-docker"),
		root:       filepath.Join(tmp, "containers"),
		logFile:    filepath.Join(tmp, "docker.log"),
		createArgs: filepath.Join(tmp, "create-args.txt"),
		envCopy:    filepath.Join(tmp, "env-copy.txt"),
		envMode:    filepath.Join(tmp, "env-mode.txt"),
		envPath:    filepath.Join(tmp, "env-path.txt"),
	}
	if err := os.MkdirAll(h.root, 0o700); err != nil {
		t.Fatalf("mkdir fake containers root: %v", err)
	}

	script := `#!/bin/sh
set -eu
ROOT="` + h.root + `"
LOG="` + h.logFile + `"
CREATE_ARGS="` + h.createArgs + `"
ENV_COPY="` + h.envCopy + `"
ENV_MODE="` + h.envMode + `"
ENV_PATH="` + h.envPath + `"

subcmd="$1"
shift

printf '%s' "$subcmd" >> "$LOG"
for a in "$@"; do
  printf ' %s' "$a" >> "$LOG"
done
printf '\n' >> "$LOG"

case "$subcmd" in
  create)
    : > "$CREATE_ARGS"
    for a in "$@"; do
      printf '%s\n' "$a" >> "$CREATE_ARGS"
    done
    cid="cid-fake-$$"
    mkdir -p "$ROOT/$cid/workspace" "$ROOT/$cid/tmp"
    printf '%s\n' "$cid"
    ;;
  cp)
    src="$1"
    dst="$2"
    case "$dst" in
      *:*)
        cid="${dst%%:*}"
        cpath="${dst#*:}"
        target="$ROOT/$cid$cpath"
        mkdir -p "$target"
        cp -R "$src" "$target"
        ;;
      *)
        cid="${src%%:*}"
        cpath="${src#*:}"
        mkdir -p "$dst"
        cp -R "$ROOT/$cid$cpath" "$dst"
        ;;
    esac
    ;;
  start)
    ;;
  kill)
    ;;
  rm)
    ;;
  exec)
    envfile=""
    workdir="/workspace"
    while [ $# -gt 0 ]; do
      case "$1" in
        -i)
          shift
          ;;
        --env-file)
          envfile="$2"
          shift 2
          ;;
        -w)
          workdir="$2"
          shift 2
          ;;
        *)
          break
          ;;
      esac
    done
    cid="$1"
    shift
    if [ "$1" = "rm" ]; then
      exit 0
    fi
    if [ -n "$envfile" ]; then
      printf '%s' "$envfile" > "$ENV_PATH"
      cp "$envfile" "$ENV_COPY"
      ls -l "$envfile" | awk '{print $1}' > "$ENV_MODE"
    fi
    # Expect: sh -e -c <script>
    shift 3
    step_script="$1"
    host_wd="$ROOT/$cid$workdir"
    mkdir -p "$host_wd"
    (
      unset STRAVIN_CORE_EDGE_TOKEN
      set -a
      if [ -n "$envfile" ]; then
        while IFS= read -r line; do
          case "$line" in
            STRAVIN_OUTPUT=*|STRAVIN_ENV=*|STRAVIN_PATH=*|STRAVIN_STATE=*)
              k="${line%%=*}"
              v="${line#*=}"
              export "$k=$ROOT/$cid$v"
              ;;
            *=*)
              export "$line"
              ;;
          esac
        done < "$envfile"
      fi
      set +a
      cd "$host_wd"
      sh -e -c "$step_script"
    )
    ;;
  *)
    echo "unexpected docker subcmd: $subcmd" >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(h.bin, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake docker script: %v", err)
	}
	return h
}

func TestDockerJobSandbox_HardenedFlagsCopyEnvFileAndCommandFiles(t *testing.T) {
	t.Setenv("STRAVIN_CORE_EDGE_TOKEN", "host-edge-secret-must-not-leak")

	h := newFakeDockerHarness(t)
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("from-workspace\n"), 0o600); err != nil {
		t.Fatalf("write workspace file: %v", err)
	}

	factory := &runner.DockerJobSandboxFactory{
		Binary:       h.bin,
		DefaultImage: "platform-stravin-runner-job:latest",
		Memory:       "512m",
		PidsLimit:    128,
	}

	sb, err := factory.Start(context.Background(), runner.JobSandboxSpec{
		JobID:   "job-1",
		Image:   "python:3.12-slim",
		WorkDir: wsDir,
	})
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer func() {
		if closeErr := sb.Close(context.Background()); closeErr != nil {
			t.Errorf("Close() error: %v", closeErr)
		}
	}()

	// Verify hardened flags and -- separator in docker create.
	rawCreate, err := os.ReadFile(h.createArgs)
	if err != nil {
		t.Fatalf("read create args: %v", err)
	}
	createArgs := strings.Split(strings.TrimSpace(string(rawCreate)), "\n")
	for _, want := range []string{
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
		"--pids-limit=128",
		"--memory=512m",
		"--workdir=/workspace",
		"--entrypoint=",
	} {
		if !slices.Contains(createArgs, want) {
			t.Fatalf("expected %q in docker create args: %v", want, createArgs)
		}
	}
	sepIdx := slices.Index(createArgs, "--")
	if sepIdx < 0 || sepIdx+1 >= len(createArgs) || createArgs[sepIdx+1] != "python:3.12-slim" {
		t.Fatalf("expected '-- python:3.12-slim' in docker create args, got: %v", createArgs)
	}

	var logs []string
	res, err := sb.ExecStep(context.Background(), runner.StepExecRequest{
		Step: workflow.StepIR{
			ID: "step-1",
			Env: map[string]string{
				"STEP_VAR":     "step-ok",
				"LD_PRELOAD":   "/tmp/evil.so",
				"NODE_OPTIONS": "--require=/tmp/evil.js",
			},
			Run: `
cat hello.txt
echo "secret=super-secret-jwt-999"
echo "edge_leak=${STRAVIN_CORE_EDGE_TOKEN:-none}"
echo "out1=val1" >> "$STRAVIN_OUTPUT"
echo "SAFE_NEXT=propagated" >> "$STRAVIN_ENV"
echo "BASH_ENV=/tmp/bad" >> "$STRAVIN_ENV"
echo "/opt/custom/bin" >> "$STRAVIN_PATH"
echo "STATE_K=state_v" >> "$STRAVIN_STATE"
`,
		},
		Env: map[string]string{
			"JOB_VAR":  "job-ok",
			"BASH_ENV": "/tmp/evil.sh",
		},
		RuntimeEnv: map[string]string{
			"STRAVIN_RUNTIME_TOKEN": "super-secret-jwt-999",
		},
		State:   map[string]string{"PREV_STATE": "1"},
		Secrets: []string{"super-secret-jwt-999"},
		OnLog: func(_, line string) {
			logs = append(logs, line)
		},
	})
	if err != nil {
		t.Fatalf("ExecStep() error: %v", err)
	}

	// Verify workspace file copied and secret masked in logs.
	joinedLogs := strings.Join(logs, "\n")
	if !strings.Contains(joinedLogs, "from-workspace") {
		t.Fatalf("expected workspace file content in logs, got:\n%s", joinedLogs)
	}
	if strings.Contains(joinedLogs, "super-secret-jwt-999") {
		t.Fatalf("secret leaked in logs:\n%s", joinedLogs)
	}
	if !strings.Contains(joinedLogs, "secret=***") {
		t.Fatalf("expected masked secret in logs, got:\n%s", joinedLogs)
	}
	if !strings.Contains(joinedLogs, "edge_leak=none") {
		t.Fatalf("host STRAVIN_CORE_EDGE_TOKEN leaked into container:\n%s", joinedLogs)
	}

	// Verify --env-file permissions, contents, denied-key filtering, and cleanup.
	modeBytes, err := os.ReadFile(h.envMode)
	if err != nil {
		t.Fatalf("read env-file mode: %v", err)
	}
	if mode := strings.TrimSpace(string(modeBytes)); !strings.HasPrefix(mode, "-rw-------") {
		t.Fatalf("expected 0600 permissions on --env-file, got %q", mode)
	}

	envBytes, err := os.ReadFile(h.envCopy)
	if err != nil {
		t.Fatalf("read env-file copy: %v", err)
	}
	envContent := string(envBytes)
	for _, forbidden := range []string{"LD_PRELOAD=", "NODE_OPTIONS=", "BASH_ENV=", "STRAVIN_CORE_EDGE_TOKEN="} {
		if strings.Contains(envContent, forbidden) {
			t.Fatalf("forbidden env %q present in --env-file:\n%s", forbidden, envContent)
		}
	}
	if !strings.Contains(envContent, "JOB_VAR=job-ok\n") || !strings.Contains(envContent, "STEP_VAR=step-ok\n") {
		t.Fatalf("expected safe env vars in --env-file:\n%s", envContent)
	}

	envPathBytes, err := os.ReadFile(h.envPath)
	if err != nil {
		t.Fatalf("read env-file path: %v", err)
	}
	if _, statErr := os.Stat(strings.TrimSpace(string(envPathBytes))); !os.IsNotExist(statErr) {
		t.Fatalf("expected temp --env-file %q to be cleaned up, statErr=%v", string(envPathBytes), statErr)
	}

	// Verify command files round-trip.
	if res.Outputs["out1"] != "val1" {
		t.Fatalf("expected output out1=val1, got %v", res.Outputs)
	}
	if res.EnvUpdates["SAFE_NEXT"] != "propagated" {
		t.Fatalf("expected env SAFE_NEXT=propagated, got %v", res.EnvUpdates)
	}
	if _, leaked := res.EnvUpdates["BASH_ENV"]; leaked {
		t.Fatalf("denied env BASH_ENV leaked into EnvUpdates: %v", res.EnvUpdates)
	}
	if !slices.Contains(res.DeniedEnvKeys, "BASH_ENV") {
		t.Fatalf("expected BASH_ENV in DeniedEnvKeys, got %v", res.DeniedEnvKeys)
	}
	if !slices.Contains(res.PathAdditions, "/opt/custom/bin") {
		t.Fatalf("expected /opt/custom/bin in PathAdditions, got %v", res.PathAdditions)
	}
	if res.StateUpdates["STATE_K"] != "state_v" || res.StateUpdates["PREV_STATE"] != "1" {
		t.Fatalf("expected seeded and updated state, got %v", res.StateUpdates)
	}

	// Verify Close runs docker rm -f even with a cancelled context.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sb.Close(cancelledCtx); err != nil {
		t.Fatalf("Close(cancelledCtx) error: %v", err)
	}
	logBytes, err := os.ReadFile(h.logFile)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	if !strings.Contains(string(logBytes), "rm -f ") {
		t.Fatalf("expected 'rm -f' in docker log, got:\n%s", string(logBytes))
	}
}

func TestDockerJobSandbox_RejectsInvalidImageRef(t *testing.T) {
	h := newFakeDockerHarness(t)
	factory := &runner.DockerJobSandboxFactory{Binary: h.bin}

	for _, bad := range []string{"", "--privileged", "alpine:3.21;id", "alpine:3.21 latest"} {
		if _, err := factory.Start(context.Background(), runner.JobSandboxSpec{Image: bad}); err == nil {
			t.Fatalf("expected invalid image %q to be rejected", bad)
		}
	}
	if _, err := os.Stat(h.logFile); !os.IsNotExist(err) {
		t.Fatalf("docker CLI should not have been invoked for invalid images")
	}
}

func TestDockerJobSandbox_CancelKillsContainerAndCloseRemoves(t *testing.T) {
	h := newFakeDockerHarness(t)
	factory := &runner.DockerJobSandboxFactory{
		Binary:       h.bin,
		DefaultImage: "alpine:3.21",
	}

	sb, err := factory.Start(context.Background(), runner.JobSandboxSpec{
		JobID:   "job-cancel",
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	_, execErr := sb.ExecStep(ctx, runner.StepExecRequest{
		Step: workflow.StepIR{
			ID:  "hang",
			Run: "sleep 30",
		},
	})
	if execErr == nil {
		t.Fatal("expected cancelled step to return error")
	}

	if err := sb.Close(ctx); err != nil {
		t.Fatalf("Close() after cancel error: %v", err)
	}

	logBytes, err := os.ReadFile(h.logFile)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, "kill ") {
		t.Fatalf("expected 'kill <cid>' on cancellation, got:\n%s", logText)
	}
	if !strings.Contains(logText, "rm -f ") {
		t.Fatalf("expected 'rm -f <cid>' on Close, got:\n%s", logText)
	}
}

func TestDockerJobSandbox_StepFailureStillCleansUp(t *testing.T) {
	h := newFakeDockerHarness(t)
	factory := &runner.DockerJobSandboxFactory{
		Binary:       h.bin,
		DefaultImage: "alpine:3.21",
	}

	sb, err := factory.Start(context.Background(), runner.JobSandboxSpec{
		JobID:   "job-fail",
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	res, execErr := sb.ExecStep(context.Background(), runner.StepExecRequest{
		Step: workflow.StepIR{
			ID:  "fail-step",
			Run: "exit 42",
		},
	})
	if execErr == nil {
		t.Fatal("expected non-zero exit step to return error")
	}
	if res.ExitCode != 42 {
		t.Fatalf("expected exit code 42, got %d", res.ExitCode)
	}

	if err := sb.Close(context.Background()); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	logBytes, err := os.ReadFile(h.logFile)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	if !strings.Contains(string(logBytes), "rm -f ") {
		t.Fatalf("expected 'rm -f <cid>' after failure, got:\n%s", string(logBytes))
	}
}

type recordingSandbox struct {
	id       string
	spec     runner.JobSandboxSpec
	closed   bool
	execLogs []string
	failStep bool
}

func (r *recordingSandbox) ExecStep(_ context.Context, req runner.StepExecRequest) (runner.StepExecResult, error) {
	r.execLogs = append(r.execLogs, req.Step.ID)
	if req.OnLog != nil {
		req.OnLog(req.Step.ID, "sandbox="+r.id)
	}
	if r.failStep {
		return runner.StepExecResult{ExitCode: 1}, os.ErrInvalid
	}
	return runner.StepExecResult{
		Outputs: map[string]string{"sandbox_id": r.id},
	}, nil
}

func (r *recordingSandbox) Close(_ context.Context) error {
	r.closed = true
	return nil
}

type recordingSandboxFactory struct {
	mu        sync.Mutex
	sandboxes []*recordingSandbox
}

func (f *recordingSandboxFactory) Start(_ context.Context, spec runner.JobSandboxSpec) (runner.JobSandbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := "sb-" + spec.JobID
	sb := &recordingSandbox{
		id:       id,
		spec:     spec,
		failStep: spec.JobID == "job-2",
	}
	f.sandboxes = append(f.sandboxes, sb)
	return sb, nil
}

func TestAgent_SequentialJobsGetDistinctSandboxesAndAlwaysClose(t *testing.T) {
	jobs := []run.ClaimLeaseResult{
		{
			Lease: run.RunnerLease{
				LeaseID:      "lease-1",
				TenantID:     "t1",
				RepoID:       "r1",
				RunID:        "run-1",
				JobID:        "job-1",
				RuntimeToken: "tok-1",
			},
			Job: run.WorkflowJob{
				ID: "job-1",
				Spec: &workflow.JobIR{
					ID:        "job-1",
					Container: "python:3.12-slim",
					Steps: []workflow.StepIR{
						{ID: "s1", Run: "echo one"},
					},
				},
			},
		},
		{
			Lease: run.RunnerLease{
				LeaseID:      "lease-2",
				TenantID:     "t1",
				RepoID:       "r1",
				RunID:        "run-2",
				JobID:        "job-2",
				RuntimeToken: "tok-2",
			},
			Job: run.WorkflowJob{
				ID: "job-2",
				Spec: &workflow.JobIR{
					ID: "job-2",
					Steps: []workflow.StepIR{
						{ID: "s2", Run: "exit 1"},
					},
				},
			},
		},
	}

	var mu sync.Mutex
	nextIdx := 0
	var reported []run.ReportResultInput

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/runner/leases":
			mu.Lock()
			idx := nextIdx
			nextIdx++
			mu.Unlock()
			if idx >= len(jobs) {
				http.Error(w, "no queued job", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(jobs[idx])
		case strings.HasSuffix(r.URL.Path, "/heartbeat"):
			_ = json.NewEncoder(w).Encode(run.HeartbeatResult{})
		case strings.HasSuffix(r.URL.Path, "/logs"):
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/result"):
			var in run.ReportResultInput
			_ = json.NewDecoder(r.Body).Decode(&in)
			mu.Lock()
			reported = append(reported, in)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	factory := &recordingSandboxFactory{}
	agent := runner.NewAgent(runner.AgentConfig{
		RunURL:         srv.URL,
		TenantID:       "t1",
		RunnerPool:     run.PoolDefault,
		JobIsolation:   runner.JobIsolationDocker,
		JobImage:       "platform-stravin-runner-job:latest",
		SandboxFactory: factory,
	})

	conc1, err := agent.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("job 1 RunOnce error: %v", err)
	}
	if conc1 != run.ConclusionSuccess {
		t.Fatalf("expected job 1 success, got %s", conc1)
	}

	conc2, err := agent.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("job 2 RunOnce error: %v", err)
	}
	if conc2 != run.ConclusionFailure {
		t.Fatalf("expected job 2 failure, got %s", conc2)
	}

	if len(factory.sandboxes) != 2 {
		t.Fatalf("expected 2 distinct sandboxes, got %d", len(factory.sandboxes))
	}
	sb1, sb2 := factory.sandboxes[0], factory.sandboxes[1]
	if sb1.id == sb2.id {
		t.Fatalf("expected distinct sandbox IDs, both were %q", sb1.id)
	}
	if sb1.spec.Image != "python:3.12-slim" {
		t.Fatalf("expected job 1 sandbox image=python:3.12-slim, got %q", sb1.spec.Image)
	}
	if sb2.spec.Image != "platform-stravin-runner-job:latest" {
		t.Fatalf("expected job 2 sandbox fallback image=platform-stravin-runner-job:latest, got %q", sb2.spec.Image)
	}
	if !sb1.closed || !sb2.closed {
		t.Fatalf("expected both sandboxes closed (sb1=%v, sb2=%v)", sb1.closed, sb2.closed)
	}
	if len(reported) != 2 || reported[0].Conclusion != run.ConclusionSuccess || reported[1].Conclusion != run.ConclusionFailure {
		t.Fatalf("unexpected reported results: %+v", reported)
	}
}
