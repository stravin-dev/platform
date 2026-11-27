package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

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
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		fmt.Printf("stravin-runner %s\n", version)
		return nil
	}

	if *jitToken != "" {
		var labelList []string
		for _, l := range strings.Split(*labels, ",") {
			if trimmed := strings.TrimSpace(l); trimmed != "" {
				labelList = append(labelList, trimmed)
			}
		}
		agent := runner.NewAgent(runner.AgentConfig{
			RunURL:           *runURL,
			TenantID:         *tenantID,
			RunnerPool:       *pool,
			RunnerInstanceID: *instanceID,
			Labels:           labelList,
			JITToken:         *jitToken,
			Ephemeral:        *ephemeral,
			WorkDir:          *workDir,
		})
		conc, err := agent.RunOnce(ctx)
		if err != nil {
			return err
		}
		if conc != run.ConclusionSuccess {
			return fmt.Errorf("leased job finished with conclusion %s", conc)
		}
		return nil
	}

	fmt.Printf("stravin-runner %s (use --version, local, or --jit-token)\n", version)
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
