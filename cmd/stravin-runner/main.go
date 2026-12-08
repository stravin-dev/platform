package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/runner"
)

const version = "0.1.0"

func main() {
	if err := execute(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "stravin-runner: %v\n", err)
		os.Exit(1)
	}
}

func execute(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) > 0 && args[0] == "cache-daemon" {
		fs := flag.NewFlagSet("cache-daemon", flag.ContinueOnError)
		socketPath := fs.String("socket", envOr("STRAVIN_CACHE_DAEMON_SOCKET", "/tmp/stravin-runner-cache.sock"), "Unix domain socket path for host-local LRU cache")
		cacheDir := fs.String("dir", envOr("STRAVIN_CACHE_DAEMON_DIR", "/tmp/stravin-runner-cache"), "directory for cached immutable objects and Git packs")
		maxBytes := fs.Int64("max-bytes", envInt64Or("STRAVIN_CACHE_DAEMON_MAX_BYTES", runner.DefaultCacheMaxBytes), "maximum disk quota in bytes for LRU cache")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		daemon, err := runner.StartCacheDaemon(runner.CacheDaemonConfig{
			SocketPath: *socketPath,
			CacheDir:   *cacheDir,
			MaxBytes:   *maxBytes,
		})
		if err != nil {
			return err
		}
		slog.Info("stravin-runner cache-daemon listening",
			"socket", daemon.SocketPath(),
			"dir", *cacheDir,
			"max_bytes", *maxBytes,
		)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return daemon.Shutdown(shutdownCtx)
	}

	if len(args) > 0 && args[0] == "local" {
		fs := flag.NewFlagSet("local", flag.ContinueOnError)
		workflowPath := fs.String("workflow", "", "path to workflow file under .stravin/workflows/")
		jobFilter := fs.String("job", "", "optional job id to run")
		workDir := fs.String("workdir", ".", "working directory for local steps")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		res, err := runner.RunLocalWorkflow(ctx, runner.LocalRunConfig{
			WorkflowPath: *workflowPath,
			WorkDir:      *workDir,
			JobFilter:    *jobFilter,
			OnLog: func(jobKey, stepID, line string) {
				fmt.Printf("[%s/%s] %s\n", jobKey, stepID, line)
			},
		})
		if err != nil {
			return err
		}
		for jobKey, conc := range res.JobOutcomes {
			fmt.Printf("job %s: %s\n", jobKey, conc)
			if conc != run.ConclusionSuccess && conc != run.ConclusionSkipped {
				return fmt.Errorf("local job %s finished with %s", jobKey, conc)
			}
		}
		return nil
	}

	fs := flag.NewFlagSet("stravin-runner", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "print runner version and exit")
	jitToken := fs.String("jit-token", "", "single-use JIT runner registration token")
	ephemeral := fs.Bool("ephemeral", true, "exit after executing a single leased job")
	runURL := fs.String("run-url", envOr("STRAVIN_RUN_URL", "http://127.0.0.1:8083"), "stravin-run control plane base URL")
	tenantID := fs.String("tenant-id", envOr("STRAVIN_TENANT_ID", "default"), "tenant identifier")
	pool := fs.String("pool", envOr("STRAVIN_RUNNER_POOL", run.PoolDefault), "authorized runner pool")
	instanceID := fs.String("instance-id", envOr("STRAVIN_RUNNER_INSTANCE_ID", "runner-local-1"), "runner instance identifier")
	labels := fs.String("labels", envOr("STRAVIN_RUNNER_LABELS", ""), "comma-separated runner labels")
	workDir := fs.String("workdir", ".", "job working directory")
	coreEdgeURL := fs.String("core-edge-url", envOr("STRAVIN_CORE_EDGE_URL", ""), "stravin-edge base URL for Git checkout")
	coreEdgeToken := fs.String("core-edge-token", envOr("STRAVIN_CORE_EDGE_TOKEN", ""), "stravin-edge bearer token for internal Git checkout")
	pollInterval := fs.Duration("poll-interval", time.Second, "poll interval in daemon mode (--ephemeral=false)")
	jobIsolation := fs.String("job-isolation", envOr("STRAVIN_RUNNER_JOB_ISOLATION", runner.JobIsolationHost), "per-job isolation mode: host or docker")
	jobImage := fs.String("job-image", envOr("STRAVIN_RUNNER_JOB_IMAGE", runner.DefaultJobImage), "default Docker image for jobs without container:")
	jobMemory := fs.String("job-memory", envOr("STRAVIN_RUNNER_JOB_MEMORY", runner.DefaultJobMemory), "per-job container memory limit (e.g. 1g)")
	jobPidsLimit := fs.Int("job-pids-limit", envIntOr("STRAVIN_RUNNER_JOB_PIDS_LIMIT", runner.DefaultJobPidsLimit), "per-job container PIDs limit")
	cacheSocket := fs.String("cache-socket", envOr("STRAVIN_RUNNER_CACHE_SOCKET", ""), "optional host-local cache-daemon Unix socket path (disabled when empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		fmt.Printf("stravin-runner %s\n", version)
		return nil
	}

	isolationMode := strings.ToLower(strings.TrimSpace(*jobIsolation))
	if isolationMode != runner.JobIsolationHost && isolationMode != runner.JobIsolationDocker {
		return fmt.Errorf("invalid --job-isolation %q (expected %q or %q)", *jobIsolation, runner.JobIsolationHost, runner.JobIsolationDocker)
	}

	var labelList []string
	for _, l := range strings.Split(*labels, ",") {
		if trimmed := strings.TrimSpace(l); trimmed != "" {
			labelList = append(labelList, trimmed)
		}
	}

	agentCfg := runner.AgentConfig{
		RunURL:           *runURL,
		TenantID:         *tenantID,
		RunnerPool:       *pool,
		RunnerInstanceID: *instanceID,
		Labels:           labelList,
		JITToken:         *jitToken,
		Ephemeral:        *ephemeral,
		WorkDir:          *workDir,
		CoreEdgeURL:      *coreEdgeURL,
		CoreEdgeToken:    *coreEdgeToken,
		PollInterval:     *pollInterval,
		JobIsolation:     isolationMode,
		JobImage:         *jobImage,
		JobMemory:        *jobMemory,
		JobPidsLimit:     *jobPidsLimit,
		CacheSocketPath:  *cacheSocket,
	}

	if *jitToken != "" {
		agent := runner.NewAgent(agentCfg)
		conc, err := agent.RunOnce(ctx)
		if err != nil {
			return err
		}
		if conc != run.ConclusionSuccess {
			return fmt.Errorf("leased job finished with conclusion %s", conc)
		}
		return nil
	}

	if !*ephemeral {
		slog.Info("starting stravin-runner daemon",
			"run_url", *runURL,
			"tenant_id", *tenantID,
			"pool", *pool,
			"instance_id", *instanceID,
			"labels", labelList,
			"core_edge_url", *coreEdgeURL,
			"job_isolation", isolationMode,
			"job_image", *jobImage,
		)
		agent := runner.NewAgent(agentCfg)
		if err := agent.RunLoop(ctx); err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	}

	fmt.Printf("stravin-runner %s (use --version, local, cache-daemon, --jit-token, or --ephemeral=false)\n", version)
	return nil
}

func envInt64Or(key string, fallback int64) int64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}
