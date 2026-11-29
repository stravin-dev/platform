package runner

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/workflow"
)

// LocalServer embeds stravin-run's Artifacts & Cache HTTP server on loopback (127.0.0.1:0)
// for 1:1 local execution parity (ADR-0005 & run-artifacts-cache.md Section 2).
type LocalServer struct {
	svc      *run.Service
	blobs    *run.LocalBlobStorage
	srv      *http.Server
	listener net.Listener
	blobDir  string
	baseURL  string
	token    string
	ownDir   bool
}

// StartLocalServer launches an embedded loopback HTTP artifact & cache server on 127.0.0.1:0.
func StartLocalServer(blobDir string) (*LocalServer, error) {
	ownDir := false
	if strings.TrimSpace(blobDir) == "" {
		dir, err := os.MkdirTemp("", "stravin-local-blobs-*")
		if err != nil {
			return nil, fmt.Errorf("create local blob dir: %w", err)
		}
		blobDir = dir
		ownDir = true
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		if ownDir {
			_ = os.RemoveAll(blobDir)
		}
		return nil, fmt.Errorf("listen loopback: %w", err)
	}

	baseURL := "http://" + ln.Addr().String()
	blobs, err := run.NewLocalBlobStorage(blobDir, baseURL)
	if err != nil {
		_ = ln.Close()
		if ownDir {
			_ = os.RemoveAll(blobDir)
		}
		return nil, err
	}

	svc := run.NewService(
		run.NewMemoryStore(),
		run.WithBlobStorage(blobs),
		run.WithBaseURL(baseURL),
	)

	tok, _, err := svc.Tokens().MintRuntimeToken(run.RuntimeTokenClaims{
		Subject:         "job_local",
		TenantID:        "local",
		RepoID:          "local-repo",
		RunID:           "run_local",
		JobID:           "job_local",
		AttemptID:       "att_01",
		RefScope:        "refs/heads/local",
		DefaultRefScope: "refs/heads/main",
		RunnerPool:      run.PoolDefault,
		Scopes:          []string{"artifact:read", "artifact:write", "cache:read", "cache:write"},
	}, run.MaxRuntimeTokenTTL)
	if err != nil {
		_ = ln.Close()
		if ownDir {
			_ = os.RemoveAll(blobDir)
		}
		return nil, err
	}

	srv := &http.Server{
		Handler:           run.NewHandler(svc),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()

	return &LocalServer{
		svc:      svc,
		blobs:    blobs,
		srv:      srv,
		listener: ln,
		blobDir:  blobDir,
		baseURL:  baseURL,
		token:    tok,
		ownDir:   ownDir,
	}, nil
}

// RuntimeURL returns the loopback STRAVIN_RUNTIME_URL.
func (l *LocalServer) RuntimeURL() string { return l.baseURL }

// CacheURL returns the loopback STRAVIN_CACHE_URL.
func (l *LocalServer) CacheURL() string { return l.baseURL }

// RuntimeToken returns the scoped local STRAVIN_RUNTIME_TOKEN.
func (l *LocalServer) RuntimeToken() string { return l.token }

// Close shuts down the loopback HTTP server and cleans up temporary storage if owned.
func (l *LocalServer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := l.srv.Shutdown(ctx)
	if l.ownDir {
		_ = os.RemoveAll(l.blobDir)
	}
	return err
}

// LocalRunConfig configures stravin-runner local execution.
type LocalRunConfig struct {
	WorkflowPath string
	WorkDir      string
	JobFilter    string
	BlobDir      string
	Registry     *RuntimeRegistry
	OnLog        func(jobKey, stepID, line string)
}

// LocalRunResult summarizes local workflow execution outcomes.
type LocalRunResult struct {
	RuntimeURL  string
	CacheURL    string
	JobOutcomes map[string]run.Conclusion
	JobOutputs  map[string]map[string]string
}

// RunLocalWorkflow compiles a workflow file, starts the embedded loopback artifact/cache server,
// injects STRAVIN_RUNTIME_URL, STRAVIN_CACHE_URL, and STRAVIN_RUNTIME_TOKEN, and runs the DAG locally.
func RunLocalWorkflow(ctx context.Context, cfg LocalRunConfig) (LocalRunResult, error) {
	if strings.TrimSpace(cfg.WorkflowPath) == "" {
		return LocalRunResult{}, fmt.Errorf("workflow path is required")
	}
	raw, err := os.ReadFile(cfg.WorkflowPath)
	if err != nil {
		return LocalRunResult{}, fmt.Errorf("read workflow %s: %w", cfg.WorkflowPath, err)
	}
	compiler := workflow.NewCompiler(workflow.Options{})
	ir, err := compiler.CompileBytes(ctx, cfg.WorkflowPath, raw, nil)
	if err != nil {
		return LocalRunResult{}, fmt.Errorf("compile workflow: %w", err)
	}
	nodes, err := run.ExpandWorkflowDAG(*ir)
	if err != nil {
		return LocalRunResult{}, err
	}

	localSrv, err := StartLocalServer(cfg.BlobDir)
	if err != nil {
		return LocalRunResult{}, err
	}
	defer func() { _ = localSrv.Close() }()

	reg := cfg.Registry
	if reg == nil {
		reg = NewRuntimeRegistry(&CompositeRuntime{}, &OCIRuntime{}, &WasmRuntime{})
	}

	out := LocalRunResult{
		RuntimeURL:  localSrv.RuntimeURL(),
		CacheURL:    localSrv.CacheURL(),
		JobOutcomes: make(map[string]run.Conclusion, len(nodes)),
		JobOutputs:  make(map[string]map[string]string, len(nodes)),
	}

	for _, node := range nodes {
		if cfg.JobFilter != "" && node.BaseJobID != cfg.JobFilter && node.JobKey != cfg.JobFilter {
			continue
		}
		env := make(map[string]string, len(ir.Env)+len(node.Spec.Env))
		copyAllowedEnv(env, ir.Env)
		copyAllowedEnv(env, node.Spec.Env)
		runtimeEnv := map[string]string{
			"STRAVIN_RUNTIME_URL":   localSrv.RuntimeURL(),
			"STRAVIN_CACHE_URL":     localSrv.CacheURL(),
			"STRAVIN_RUNTIME_TOKEN": localSrv.RuntimeToken(),
		}

		var pathDirs []string
		state := make(map[string]string)
		jobOuts := make(map[string]string)
		conc := run.ConclusionSuccess

		for _, step := range node.Spec.Steps {
			res, sErr := reg.Execute(ctx, StepExecRequest{
				Step:       step,
				WorkDir:    cfg.WorkDir,
				Env:        cloneMap(env),
				RuntimeEnv: cloneMap(runtimeEnv),
				PathDirs:   append([]string(nil), pathDirs...),
				State:      cloneMap(state),
				Secrets:    []string{localSrv.RuntimeToken()},
				OnLog: func(stepID, line string) {
					if cfg.OnLog != nil {
						cfg.OnLog(node.JobKey, stepID, line)
					}
				},
			})
			maps.Copy(jobOuts, res.Outputs)
			maps.Copy(env, res.EnvUpdates)
			pathDirs = append(res.PathAdditions, pathDirs...)
			maps.Copy(state, res.StateUpdates)

			if sErr != nil && !step.ContinueOnError {
				conc = run.ConclusionFailure
				break
			}
		}
		out.JobOutcomes[node.JobKey] = conc
		out.JobOutputs[node.JobKey] = jobOuts
	}
	return out, nil
}
