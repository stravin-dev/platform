package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/tenant"
)

// ErrNoQueuedJob indicates stravin-run currently has no matching queued job to lease.
var ErrNoQueuedJob = errors.New("no queued job available")

// AgentConfig configures stravin-runner's Phase 1 pull-lease worker loop.
type AgentConfig struct {
	RunURL             string
	TenantID           string
	RunnerPool         string
	RunnerInstanceID   string
	Labels             []string
	JITToken           string
	JobID              string
	Ephemeral          bool
	WorkDir            string
	CoreEdgeURL        string
	CoreEdgeToken      string
	PollInterval       time.Duration
	HeartbeatInterval  time.Duration
	CacheURLOverride   string
	RuntimeURLOverride string
	HTTPClient         *http.Client
	Registry           *RuntimeRegistry
	Logger             *slog.Logger
	JobIsolation       string
	JobImage           string
	JobMemory          string
	JobPidsLimit       int
	SandboxFactory     JobSandboxFactory
	CacheSocketPath    string
}

// Agent executes jobs leased from stravin-run over the Phase 1 pull-lease HTTP protocol.
type Agent struct {
	cfg         AgentConfig
	client      *http.Client
	registry    *RuntimeRegistry
	cacheClient *CacheClient
}

// NewAgent constructs an Agent with default runtimes and environment-driven endpoint overrides.
func NewAgent(cfg AgentConfig) *Agent {
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 100 * time.Millisecond
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if strings.TrimSpace(cfg.JobIsolation) == "" {
		cfg.JobIsolation = JobIsolationHost
	}
	if strings.TrimSpace(cfg.JobImage) == "" {
		cfg.JobImage = DefaultJobImage
	}
	if strings.TrimSpace(cfg.JobMemory) == "" {
		cfg.JobMemory = DefaultJobMemory
	}
	if cfg.JobPidsLimit <= 0 {
		cfg.JobPidsLimit = DefaultJobPidsLimit
	}
	if cfg.SandboxFactory == nil && strings.EqualFold(strings.TrimSpace(cfg.JobIsolation), JobIsolationDocker) {
		cfg.SandboxFactory = &DockerJobSandboxFactory{
			DefaultImage: cfg.JobImage,
			Memory:       cfg.JobMemory,
			PidsLimit:    cfg.JobPidsLimit,
		}
	}
	if cfg.CacheURLOverride == "" {
		cfg.CacheURLOverride = strings.TrimSpace(os.Getenv("STRAVIN_CACHE_URL"))
	}
	if cfg.RuntimeURLOverride == "" {
		cfg.RuntimeURLOverride = strings.TrimSpace(os.Getenv("STRAVIN_RUNTIME_URL"))
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	reg := cfg.Registry
	if reg == nil {
		reg = NewRuntimeRegistry(
			&CompositeRuntime{},
			&OCIRuntime{},
			&WasmRuntime{},
		)
	}
	var cacheClient *CacheClient
	if sock := strings.TrimSpace(cfg.CacheSocketPath); sock != "" {
		cacheClient = NewCacheClient(sock)
	}
	return &Agent{
		cfg:         cfg,
		client:      c,
		registry:    reg,
		cacheClient: cacheClient,
	}
}

// RunOnce claims a single leased job, runs heartbeat + cancel-poll, executes steps,
// streams logs, and reports the terminal conclusion (exiting cleanly for --ephemeral).
func (a *Agent) RunOnce(ctx context.Context) (run.Conclusion, error) {
	claim, err := a.claimLease(ctx)
	if err != nil {
		return run.ConclusionNone, err
	}

	runtimeURL := strings.TrimRight(a.cfg.RunURL, "/")
	cacheURL := runtimeURL
	if a.cfg.RuntimeURLOverride != "" || a.cfg.CacheURLOverride != "" {
		if !claim.Lease.EndpointOverrideAllowed {
			_ = a.reportResult(ctx, claim.Lease, run.ConclusionFailure, nil)
			return run.ConclusionFailure, fmt.Errorf("tenant residency policy forbids STRAVIN_CACHE_URL / STRAVIN_RUNTIME_URL overrides")
		}
		if a.cfg.RuntimeURLOverride != "" {
			runtimeURL = strings.TrimRight(a.cfg.RuntimeURLOverride, "/")
		}
		if a.cfg.CacheURLOverride != "" {
			cacheURL = strings.TrimRight(a.cfg.CacheURLOverride, "/")
		}
	}

	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()

	var tokenMu sync.RWMutex
	currentToken := claim.Lease.RuntimeToken
	getToken := func() string {
		tokenMu.RLock()
		defer tokenMu.RUnlock()
		return currentToken
	}

	// Background heartbeat + <200ms cancel-poll loop.
	hbDone := make(chan struct{})
	var cancelledByServer bool
	var cancelMu sync.Mutex
	go func() {
		defer close(hbDone)
		ticker := time.NewTicker(a.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-execCtx.Done():
				return
			case <-ticker.C:
				hb, hbErr := a.heartbeat(execCtx, claim.Lease)
				if hbErr != nil {
					continue
				}
				if hb.CancelRequested {
					cancelMu.Lock()
					cancelledByServer = true
					cancelMu.Unlock()
					cancelExec()
					return
				}
				if hb.RefreshedRuntimeToken != "" {
					tokenMu.Lock()
					currentToken = hb.RefreshedRuntimeToken
					tokenMu.Unlock()
				}
			}
		}
	}()

	jobEnv := make(map[string]string)
	if claim.Job.Spec != nil {
		copyAllowedEnv(jobEnv, claim.Job.Spec.Env)
	}

	var (
		pathDirs   []string
		state      = make(map[string]string)
		outputs    = make(map[string]string)
		logMu      sync.Mutex
		logSeq     int64
		conclusion = run.ConclusionSuccess
		workDir    = a.cfg.WorkDir
	)

	sendLog := func(stepID, line string, mask bool) {
		if mask {
			line = MaskSecrets(line, []string{getToken(), claim.Lease.GitReadToken, a.cfg.CoreEdgeToken})
		}
		logMu.Lock()
		logSeq++
		seq := logSeq
		logMu.Unlock()
		if err := a.appendLog(ctx, claim.Lease, run.LogChunk{
			Sequence:  seq,
			StepID:    stepID,
			Data:      line + "\n",
			Timestamp: time.Now().UTC(),
		}); err != nil {
			a.cfg.Logger.WarnContext(ctx, "failed to append job log chunk",
				"job_id", claim.Job.ID, "step_id", stepID, "sequence", seq, "err", err)
		}
	}
	appendMaskedLog := func(stepID, line string) {
		sendLog(stepID, line, true)
	}

	checkoutFailed := false
	if strings.TrimSpace(a.cfg.CoreEdgeURL) != "" && (strings.TrimSpace(claim.CommitOID) != "" || strings.TrimSpace(claim.RefName) != "") {
		tmpDir, tmpErr := os.MkdirTemp("", "stravin-runner-ws-*")
		if tmpErr != nil {
			appendMaskedLog("checkout", "failed to create workspace: "+tmpErr.Error())
			conclusion = run.ConclusionFailure
			checkoutFailed = true
		} else {
			defer func() { _ = os.RemoveAll(tmpDir) }()
			workDir = tmpDir
			repoURL, urlErr := buildRepoCloneURL(a.cfg.CoreEdgeURL, claim.CoreTenantID, claim.CoreRepoID, claim.Lease.RepoID)
			if urlErr != nil {
				appendMaskedLog("checkout", "failed to resolve clone URL: "+urlErr.Error())
				conclusion = run.ConclusionFailure
				checkoutFailed = true
			} else {
				logCheckout := func(line string) {
					appendMaskedLog("checkout", line)
				}
				var coErr error
				if a.cacheClient != nil && IsValidHexDigest(strings.TrimSpace(claim.CommitOID)) {
					coErr = a.cacheClient.CheckoutCommit(execCtx, workDir, a.cfg.TenantID, claim.Lease.RepoID, repoURL, a.cfg.CoreEdgeToken, claim.RefName, claim.CommitOID, logCheckout)
					if coErr != nil && execCtx.Err() == nil {
						a.cfg.Logger.WarnContext(execCtx, "local cache checkout failed, falling back to direct fetch",
							"job_id", claim.Job.ID, "err", coErr)
						// Reset workspace dir before falling back to direct fetch.
						_ = os.RemoveAll(filepath.Join(workDir, ".git"))
						coErr = checkoutCommit(execCtx, workDir, repoURL, a.cfg.CoreEdgeToken, claim.RefName, claim.CommitOID, logCheckout)
					}
				} else {
					coErr = checkoutCommit(execCtx, workDir, repoURL, a.cfg.CoreEdgeToken, claim.RefName, claim.CommitOID, logCheckout)
				}
				if coErr != nil {
					appendMaskedLog("checkout", "checkout failed: "+coErr.Error())
					if errors.Is(coErr, context.Canceled) || execCtx.Err() != nil {
						conclusion = run.ConclusionCancelled
					} else {
						conclusion = run.ConclusionFailure
					}
					checkoutFailed = true
				}
			}
		}
	}

	var sandbox JobSandbox
	sandboxFailed := false
	if !checkoutFailed && claim.Job.Spec != nil && a.cfg.SandboxFactory != nil {
		jobImage := strings.TrimSpace(claim.Job.Spec.Container)
		if jobImage == "" {
			jobImage = a.cfg.JobImage
		}
		sb, sbErr := a.cfg.SandboxFactory.Start(execCtx, JobSandboxSpec{
			JobID:     claim.Job.ID,
			Image:     jobImage,
			WorkDir:   workDir,
			Memory:    a.cfg.JobMemory,
			PidsLimit: a.cfg.JobPidsLimit,
		})
		if sbErr != nil {
			appendMaskedLog("sandbox", "failed to start job sandbox: "+sbErr.Error())
			if errors.Is(sbErr, context.Canceled) || execCtx.Err() != nil {
				conclusion = run.ConclusionCancelled
			} else {
				conclusion = run.ConclusionFailure
			}
			sandboxFailed = true
		} else {
			sandbox = sb
			defer func() { _ = sandbox.Close(context.Background()) }()
		}
	}

	if !checkoutFailed && !sandboxFailed && claim.Job.Spec != nil {
		for _, step := range claim.Job.Spec.Steps {
			if execCtx.Err() != nil {
				conclusion = run.ConclusionCancelled
				break
			}
			runtimeEnv := map[string]string{
				"STRAVIN_RUNTIME_URL":   runtimeURL,
				"STRAVIN_CACHE_URL":     cacheURL,
				"STRAVIN_RUNTIME_TOKEN": getToken(),
			}
			res, stepErr := a.registry.Execute(execCtx, StepExecRequest{
				Step:       step,
				WorkDir:    workDir,
				Env:        cloneMap(jobEnv),
				RuntimeEnv: runtimeEnv,
				PathDirs:   append([]string(nil), pathDirs...),
				State:      cloneMap(state),
				Secrets:    []string{getToken(), claim.Lease.GitReadToken, a.cfg.CoreEdgeToken},
				Sandbox:    sandbox,
				OnLog: func(stepID, line string) {
					sendLog(stepID, line, false)
				},
			})
			maps.Copy(outputs, res.Outputs)
			maps.Copy(jobEnv, res.EnvUpdates)
			pathDirs = append(res.PathAdditions, pathDirs...)
			maps.Copy(state, res.StateUpdates)

			if stepErr != nil {
				if errors.Is(stepErr, context.Canceled) || execCtx.Err() != nil {
					conclusion = run.ConclusionCancelled
					break
				}
				if !step.ContinueOnError {
					conclusion = run.ConclusionFailure
					break
				}
			}
		}
	}

	cancelExec()
	<-hbDone

	cancelMu.Lock()
	if cancelledByServer {
		conclusion = run.ConclusionCancelled
	}
	cancelMu.Unlock()

	if err := a.reportResult(ctx, claim.Lease, conclusion, outputs); err != nil {
		return conclusion, err
	}
	return conclusion, nil
}

// RunLoop continuously polls stravin-run for queued jobs and executes them until ctx is cancelled.
func (a *Agent) RunLoop(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		conc, err := a.RunOnce(ctx)
		if err == nil {
			a.cfg.Logger.InfoContext(ctx, "completed leased job",
				"pool", a.cfg.RunnerPool, "instance_id", a.cfg.RunnerInstanceID, "conclusion", conc)
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, ErrNoQueuedJob) {
			a.cfg.Logger.WarnContext(ctx, "runner lease poll failed",
				"pool", a.cfg.RunnerPool, "instance_id", a.cfg.RunnerInstanceID, "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(a.cfg.PollInterval):
		}
	}
}

func (a *Agent) claimLease(ctx context.Context) (run.ClaimLeaseResult, error) {
	in := run.ClaimLeaseInput{
		RunnerPool:       a.cfg.RunnerPool,
		RunnerInstanceID: a.cfg.RunnerInstanceID,
		Labels:           a.cfg.Labels,
		JobID:            a.cfg.JobID,
	}
	var out run.ClaimLeaseResult
	if err := a.postJSON(ctx, "/v1/runner/leases", in, &out); err != nil {
		return run.ClaimLeaseResult{}, err
	}
	return out, nil
}

func (a *Agent) heartbeat(ctx context.Context, lease run.RunnerLease) (run.HeartbeatResult, error) {
	in := run.HeartbeatInput{
		LeaseID: lease.LeaseID,
		Tuple:   lease.Tuple(),
	}
	var out run.HeartbeatResult
	if err := a.postJSON(ctx, "/v1/runner/leases/"+lease.LeaseID+"/heartbeat", in, &out); err != nil {
		return run.HeartbeatResult{}, err
	}
	return out, nil
}

func (a *Agent) appendLog(ctx context.Context, lease run.RunnerLease, chunk run.LogChunk) error {
	in := run.AppendLogsInput{
		LeaseID: lease.LeaseID,
		Tuple:   lease.Tuple(),
		Chunks:  []run.LogChunk{chunk},
	}
	return a.postJSON(ctx, "/v1/runner/leases/"+lease.LeaseID+"/logs", in, nil)
}

func (a *Agent) reportResult(ctx context.Context, lease run.RunnerLease, conc run.Conclusion, outputs map[string]string) error {
	in := run.ReportResultInput{
		LeaseID:    lease.LeaseID,
		Tuple:      lease.Tuple(),
		Conclusion: conc,
		Outputs:    outputs,
	}
	return a.postJSON(ctx, "/v1/runner/leases/"+lease.LeaseID+"/result", in, nil)
}

func (a *Agent) postJSON(ctx context.Context, path string, payload, dst any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.cfg.RunURL, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tenant.HeaderName, a.cfg.TenantID)
	if a.cfg.JITToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.JITToken)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusNotFound && path == "/v1/runner/leases" {
			return fmt.Errorf("%w: %s", ErrNoQueuedJob, strings.TrimSpace(string(body)))
		}
		return fmt.Errorf("stravin-run %s returned %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if dst != nil {
		if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
			return fmt.Errorf("decode response %s: %w", path, err)
		}
	}
	return nil
}
