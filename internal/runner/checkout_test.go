package runner_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/runner"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

// startTestGitEdgeServer creates a bare Git repo with one commit containing files
// and serves it via Git Smart HTTP at /<coreTenant>/<coreRepo>.git, requiring Bearer expectedToken.
func startTestGitEdgeServer(t *testing.T, coreTenant, coreRepo, expectedToken string, files map[string]string) (*httptest.Server, string) {
	t.Helper()

	tmp := t.TempDir()
	work := filepath.Join(tmp, "work")
	bare := filepath.Join(tmp, "bare.git")

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@stravin.dev",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@stravin.dev",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	runGit(tmp, "init", "--bare", bare)
	runGit(work, "init", "-b", "main")
	for name, content := range files {
		full := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir file parent: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write file %s: %v", name, err)
		}
	}
	runGit(work, "add", ".")
	runGit(work, "commit", "-m", "initial commit")
	commitOID := runGit(work, "rev-parse", "HEAD")
	runGit(work, "push", bare, "HEAD:refs/heads/main")

	expectedPrefix := "/" + coreTenant + "/" + coreRepo + ".git"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if expectedToken != "" && r.Header.Get("Authorization") != "Bearer "+expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, expectedPrefix) {
			http.NotFound(w, r)
			return
		}
		sub := strings.TrimPrefix(r.URL.Path, expectedPrefix)
		switch sub {
		case "/info/refs":
			if r.URL.Query().Get("service") != "git-upload-pack" {
				http.Error(w, "unsupported service", http.StatusBadRequest)
				return
			}
			cmd := exec.Command("git", "upload-pack", "--stateless-rpc", "--advertise-refs", bare)
			out, err := cmd.Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			header := "# service=git-upload-pack\n"
			_, _ = fmt.Fprintf(w, "%04x%s0000", len(header)+4, header)
			_, _ = w.Write(out)
		case "/git-upload-pack":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			cmd := exec.Command("git", "upload-pack", "--stateless-rpc", bare)
			cmd.Stdin = bytes.NewReader(body)
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Run(); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			_, _ = w.Write(stdout.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, commitOID
}

func TestAgent_CheckoutAndStepPassAndFailPropagation(t *testing.T) {
	const (
		tenantID   = "default"
		coreTenant = "default"
		coreRepo   = "repo_01checkout"
		edgeToken  = "super-secret-edge-token-xyz"
	)

	edgeSrv, commitOID := startTestGitEdgeServer(t, coreTenant, coreRepo, edgeToken, map[string]string{
		"hello.txt": "hello-from-git-commit\n",
	})

	svc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(svc))
	defer runSrv.Close()

	ctx := tenant.WithTenant(context.Background(), tenantID)

	// 1. Passing workflow: verifies checked-out file content and verifies edgeToken is not leaked.
	passRun, _, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/demo",
		CoreTenantID: coreTenant,
		CoreRepoID:   coreRepo,
		WorkflowPath: ".stravin/workflows/ci.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    commitOID,
		Spec: workflow.WorkflowIR{
			Name: "CI Pass",
			Jobs: []workflow.JobIR{{
				ID:     "lint",
				RunsOn: []string{"ubuntu-latest"},
				Steps: []workflow.StepIR{{
					ID: "verify",
					Run: `set -e
test "$(cat hello.txt)" = "hello-from-git-commit"
test -z "${STRAVIN_CORE_EDGE_TOKEN:-}"
! grep -q "super-secret-edge-token-xyz" .git/config
echo "verified-ok"
`,
				}},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun(pass): %v", err)
	}

	agent := runner.NewAgent(runner.AgentConfig{
		RunURL:           runSrv.URL,
		TenantID:         tenantID,
		RunnerPool:       run.PoolDefault,
		RunnerInstanceID: "runner-test-1",
		Labels:           []string{"ubuntu-latest"},
		CoreEdgeURL:      edgeSrv.URL,
		CoreEdgeToken:    edgeToken,
	})

	conc, err := agent.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce(pass): %v", err)
	}
	if conc != run.ConclusionSuccess {
		t.Fatalf("pass job conclusion = %s, want SUCCESS", conc)
	}

	gotPassRun, gotPassJobs, err := svc.GetWorkflowRun(ctx, passRun.ID)
	if err != nil {
		t.Fatalf("GetWorkflowRun(pass): %v", err)
	}
	if gotPassRun.Status != run.RunStatusCompleted || gotPassRun.Conclusion != run.ConclusionSuccess {
		t.Fatalf("pass run state = (%s, %s), want (COMPLETED, SUCCESS)", gotPassRun.Status, gotPassRun.Conclusion)
	}
	if len(gotPassJobs) != 1 || gotPassJobs[0].Conclusion != run.ConclusionSuccess {
		t.Fatalf("pass jobs = %+v, want 1 SUCCESS", gotPassJobs)
	}

	// 2. Failing workflow: non-zero step exit fails immediately and marks run FAILURE.
	failRun, _, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/demo",
		CoreTenantID: coreTenant,
		CoreRepoID:   coreRepo,
		WorkflowPath: ".stravin/workflows/pre-commit.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    commitOID,
		Spec: workflow.WorkflowIR{
			Name: "Pre-commit Fail",
			Jobs: []workflow.JobIR{{
				ID:     "precommit",
				RunsOn: []string{"ubuntu-latest"},
				Steps: []workflow.StepIR{
					{
						ID:  "failing_step",
						Run: `test -f hello.txt && echo "pre-commit failed" >&2 && exit 1`,
					},
					{
						ID:  "must_not_run",
						Run: `echo "should not execute"`,
					},
				},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun(fail): %v", err)
	}

	conc, err = agent.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce(fail): %v", err)
	}
	if conc != run.ConclusionFailure {
		t.Fatalf("fail job conclusion = %s, want FAILURE", conc)
	}

	gotFailRun, gotFailJobs, err := svc.GetWorkflowRun(ctx, failRun.ID)
	if err != nil {
		t.Fatalf("GetWorkflowRun(fail): %v", err)
	}
	if gotFailRun.Status != run.RunStatusCompleted || gotFailRun.Conclusion != run.ConclusionFailure {
		t.Fatalf("fail run state = (%s, %s), want (COMPLETED, FAILURE)", gotFailRun.Status, gotFailRun.Conclusion)
	}
	if len(gotFailJobs) != 1 || gotFailJobs[0].Conclusion != run.ConclusionFailure {
		t.Fatalf("fail jobs = %+v, want 1 FAILURE", gotFailJobs)
	}
}

func TestAgent_RunLoopPollsAndExecutesQueuedJob(t *testing.T) {
	svc := run.NewService(run.NewMemoryStore())
	runSrv := httptest.NewServer(run.NewHandler(svc))
	defer runSrv.Close()

	loopCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	agent := runner.NewAgent(runner.AgentConfig{
		RunURL:           runSrv.URL,
		TenantID:         "default",
		RunnerPool:       run.PoolDefault,
		RunnerInstanceID: "runner-daemon-1",
		WorkDir:          t.TempDir(),
		PollInterval:     20 * time.Millisecond,
	})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = agent.RunLoop(loopCtx)
	}()

	// Queue a job after the daemon has already started polling an empty queue.
	time.Sleep(40 * time.Millisecond)
	ctx := tenant.WithTenant(context.Background(), "default")
	wfRun, _, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/demo",
		WorkflowPath: ".stravin/workflows/ci.yml",
		TriggerEvent: "push",
		RefName:      "refs/heads/main",
		CommitOID:    "dddddddddddddddddddddddddddddddddddddddd",
		Spec: workflow.WorkflowIR{
			Name: "Daemon Poll",
			Jobs: []workflow.JobIR{{
				ID: "echo",
				Steps: []workflow.StepIR{{
					ID:  "s1",
					Run: "echo ok",
				}},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _, gErr := svc.GetWorkflowRun(ctx, wfRun.ID)
		if gErr == nil && got.Status == run.RunStatusCompleted {
			if got.Conclusion != run.ConclusionSuccess {
				t.Fatalf("run conclusion = %s, want SUCCESS", got.Conclusion)
			}
			cancel()
			wg.Wait()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	t.Fatalf("timed out waiting for daemon runner to complete queued run %s", wfRun.ID)
}
