package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/internal/runner"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

type mockOCIExecutor struct {
	lastSpec runner.OCIExecSpec
	exitCode int
	err      error
}

func (m *mockOCIExecutor) RunContainer(_ context.Context, spec runner.OCIExecSpec) (int, error) {
	m.lastSpec = spec
	if spec.OnLog != nil {
		spec.OnLog("oci step ran with input=" + spec.Env["INPUT_TARGET"])
	}
	if outPath := spec.Env["STRAVIN_OUTPUT"]; outPath != "" {
		_ = os.WriteFile(outPath, []byte("digest=sha256:ok\n"), 0o600)
	}
	return m.exitCode, m.err
}

type mockWasmExecutor struct {
	lastSpec runner.WasmExecSpec
}

func (m *mockWasmExecutor) RunModule(_ context.Context, spec runner.WasmExecSpec) (int, error) {
	m.lastSpec = spec
	if outPath := spec.Env["STRAVIN_OUTPUT"]; outPath != "" {
		_ = os.WriteFile(outPath, []byte("cache-hit=true\n"), 0o600)
	}
	return 0, nil
}

func TestCompositeRuntime_FileCommandsDenyListAndRecursiveExpansion(t *testing.T) {
	resolver := runner.MapActionResolver{
		"stravin-actions/setup-demo@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {
			Name: "Setup Demo",
			Steps: []workflow.StepIR{
				{
					ID: "write-cmds",
					Run: `
echo "greeting=hello-$INPUT_NAME" >> "$STRAVIN_OUTPUT"
cat <<'EOF' >> "$STRAVIN_OUTPUT"
multiline<<END_ML
line1
line2
END_ML
EOF
echo "SAFE_VAR=ok123" >> "$STRAVIN_ENV"
echo "LD_PRELOAD=/tmp/evil.so" >> "$STRAVIN_ENV"
echo "NODE_OPTIONS=--require=/tmp/evil.js" >> "$STRAVIN_ENV"
echo "STRAVIN_RUNTIME_TOKEN=forged" >> "$STRAVIN_ENV"
echo "/opt/stravin/bin" >> "$STRAVIN_PATH"
echo "POST_KEY=saved_state" >> "$STRAVIN_STATE"
echo "token leak test: $STRAVIN_RUNTIME_TOKEN"
`,
				},
				{
					ID:  "verify-propagation",
					Run: `echo "downstream=$SAFE_VAR" >> "$STRAVIN_OUTPUT"`,
				},
			},
		},
	}

	reg := runner.NewRuntimeRegistry(&runner.CompositeRuntime{Resolver: resolver})

	var logs []string
	res, err := reg.Execute(context.Background(), runner.StepExecRequest{
		Step: workflow.StepIR{
			ID:      "setup",
			Uses:    "stravin-actions/setup-demo@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			With:    map[string]string{"name": "world"},
			Runtime: workflow.StepRuntimeComposite,
		},
		WorkDir: t.TempDir(),
		Env:     map[string]string{"STRAVIN_RUNTIME_TOKEN": "super-secret-jwt-12345"},
		Secrets: []string{"super-secret-jwt-12345"},
		OnLog: func(_, line string) {
			logs = append(logs, line)
		},
	})
	if err != nil {
		t.Fatalf("Execute composite: %v", err)
	}

	if res.Outputs["greeting"] != "hello-world" {
		t.Fatalf("expected greeting=hello-world, got %q", res.Outputs["greeting"])
	}
	if res.Outputs["multiline"] != "line1\nline2" {
		t.Fatalf("expected multiline output, got %q", res.Outputs["multiline"])
	}
	if res.Outputs["downstream"] != "ok123" {
		t.Fatalf("expected SAFE_VAR propagated to downstream step, got %q", res.Outputs["downstream"])
	}
	if _, leaked := res.EnvUpdates["LD_PRELOAD"]; leaked {
		t.Fatal("LD_PRELOAD must be blocked by STRAVIN_ENV deny-list")
	}
	if _, leaked := res.EnvUpdates["STRAVIN_RUNTIME_TOKEN"]; leaked {
		t.Fatal("STRAVIN_RUNTIME_TOKEN must be blocked by STRAVIN_ENV deny-list")
	}
	for _, k := range []string{"LD_PRELOAD", "NODE_OPTIONS", "STRAVIN_RUNTIME_TOKEN"} {
		if !slices.Contains(res.DeniedEnvKeys, k) {
			t.Fatalf("expected %s in DeniedEnvKeys, got %v", k, res.DeniedEnvKeys)
		}
	}
	if !slices.Contains(res.PathAdditions, "/opt/stravin/bin") {
		t.Fatalf("expected /opt/stravin/bin in PathAdditions, got %v", res.PathAdditions)
	}
	if res.StateUpdates["POST_KEY"] != "saved_state" {
		t.Fatalf("expected POST_KEY=saved_state, got %v", res.StateUpdates)
	}
	joinedLogs := strings.Join(logs, "\n")
	if strings.Contains(joinedLogs, "super-secret-jwt-12345") || !strings.Contains(joinedLogs, "***") {
		t.Fatalf("expected runtime token masked in logs, got %q", joinedLogs)
	}
}

func TestOCIRuntime_DigestPinningAndWasmRuntime(t *testing.T) {
	ociMock := &mockOCIExecutor{}
	wasmMock := &mockWasmExecutor{}
	reg := runner.NewRuntimeRegistry(
		&runner.CompositeRuntime{},
		&runner.OCIRuntime{Executor: ociMock},
		&runner.WasmRuntime{Executor: wasmMock},
	)

	// Unpinned tag MUST be rejected.
	if _, err := reg.Execute(context.Background(), runner.StepExecRequest{
		Step: workflow.StepIR{
			ID:      "bad-oci",
			Uses:    "oci://ghcr.io/example/tool:latest",
			Runtime: workflow.StepRuntimeOCI,
		},
	}); err == nil {
		t.Fatal("expected unpinned OCI image to be rejected")
	}

	// Digest-pinned OCI image succeeds with hardened sandbox flags.
	ociRes, err := reg.Execute(context.Background(), runner.StepExecRequest{
		Step: workflow.StepIR{
			ID:      "good-oci",
			Uses:    "oci://ghcr.io/example/tool@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			With:    map[string]string{"target": "linux-amd64"},
			Runtime: workflow.StepRuntimeOCI,
		},
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute pinned OCI: %v", err)
	}
	if !ociMock.lastSpec.ReadOnlyFS || !ociMock.lastSpec.DropAllCaps {
		t.Fatalf("expected hardened OCI flags, got %+v", ociMock.lastSpec)
	}
	if ociRes.Outputs["digest"] != "sha256:ok" {
		t.Fatalf("expected OCI output digest=sha256:ok, got %v", ociRes.Outputs)
	}

	// Sandboxed Wasm action execution via WasmExecutor seam.
	wasmRes, err := reg.Execute(context.Background(), runner.StepExecRequest{
		Step: workflow.StepIR{
			ID:      "cache-wasm",
			Uses:    "wasm://stravin-actions/cache.wasm",
			With:    map[string]string{"key": "go-v1"},
			Runtime: workflow.StepRuntimeWasm,
		},
		WorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Execute wasm: %v", err)
	}
	if wasmMock.lastSpec.Env["INPUT_KEY"] != "go-v1" || wasmRes.Outputs["cache-hit"] != "true" {
		t.Fatalf("unexpected wasm execution result: env=%v out=%v", wasmMock.lastSpec.Env, wasmRes.Outputs)
	}
}

func TestAgent_PullLeaseFastCancelAndEndpointOverride(t *testing.T) {
	svc := run.NewService(run.NewMemoryStore())
	srv := httptest.NewServer(run.NewHandler(svc))
	defer srv.Close()

	ctx := tenant.WithTenant(context.Background(), "acme")

	// 1. Normal ephemeral job execution with overridable STRAVIN_CACHE_URL.
	wfRun, _, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:    "repo-1",
		CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Spec: workflow.WorkflowIR{
			Name: "Fast",
			Jobs: []workflow.JobIR{{
				ID:         "build",
				RunnerPool: run.PoolDefault,
				Steps: []workflow.StepIR{{
					ID:  "check-env",
					Run: `echo "cache_url=$STRAVIN_CACHE_URL" >> "$STRAVIN_OUTPUT"`,
				}},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun: %v", err)
	}

	agent := runner.NewAgent(runner.AgentConfig{
		RunURL:            srv.URL,
		TenantID:          "acme",
		RunnerPool:        run.PoolDefault,
		RunnerInstanceID:  "microvm-1",
		JITToken:          "jit-one-time",
		Ephemeral:         true,
		WorkDir:           t.TempDir(),
		HeartbeatInterval: 25 * time.Millisecond,
		CacheURLOverride:  "http://127.0.0.1:9999/nvme-cache",
	})
	conc, err := agent.RunOnce(context.Background())
	if err != nil || conc != run.ConclusionSuccess {
		t.Fatalf("Agent.RunOnce expected SUCCESS, got %s err=%v", conc, err)
	}
	gotRun, gotJobs, err := svc.GetWorkflowRun(ctx, wfRun.ID)
	if err != nil {
		t.Fatalf("GetWorkflowRun: %v", err)
	}
	if gotRun.Status != run.RunStatusCompleted || gotJobs[0].Outputs["cache_url"] != "http://127.0.0.1:9999/nvme-cache" {
		t.Fatalf("expected overridden STRAVIN_CACHE_URL in job output, got run=%s out=%v", gotRun.Status, gotJobs[0].Outputs)
	}

	// 2. <200ms cancel propagation during long-running shell step.
	slowRun, _, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:    "repo-1",
		CommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Spec: workflow.WorkflowIR{
			Name: "Slow",
			Jobs: []workflow.JobIR{{
				ID:         "sleep",
				RunnerPool: run.PoolDefault,
				Steps: []workflow.StepIR{{
					ID:  "wait",
					Run: `sleep 10`,
				}},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun slow: %v", err)
	}

	slowAgent := runner.NewAgent(runner.AgentConfig{
		RunURL:            srv.URL,
		TenantID:          "acme",
		RunnerPool:        run.PoolDefault,
		RunnerInstanceID:  "microvm-2",
		JITToken:          "jit-two",
		Ephemeral:         true,
		WorkDir:           t.TempDir(),
		HeartbeatInterval: 20 * time.Millisecond,
	})

	doneCh := make(chan run.Conclusion, 1)
	go func() {
		c, _ := slowAgent.RunOnce(context.Background())
		doneCh <- c
	}()

	// Wait briefly for the agent to lease the job, then cancel the run.
	time.Sleep(60 * time.Millisecond)
	cancelStart := time.Now()
	if _, err := svc.CancelWorkflowRun(ctx, slowRun.ID, "gate-eviction"); err != nil {
		t.Fatalf("CancelWorkflowRun: %v", err)
	}

	select {
	case c := <-doneCh:
		if c != run.ConclusionCancelled {
			t.Fatalf("expected CANCELLED, got %s", c)
		}
		if elapsed := time.Since(cancelStart); elapsed > 200*time.Millisecond {
			t.Fatalf("runner cancel exceeded 200ms SLA: %v", elapsed)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for runner to abort on cancel")
	}
}

func TestLocalRunner_EmbeddedLoopbackArtifactsAndCache(t *testing.T) {
	workDir := t.TempDir()
	wfPath := filepath.Join(workDir, ".stravin", "workflows", "ci.yml")
	if err := os.MkdirAll(filepath.Dir(wfPath), 0o750); err != nil {
		t.Fatalf("mkdir workflows: %v", err)
	}

	wfYAML := `
name: Local Parity
on: push
jobs:
  verify:
    runs-on: [linux-amd64]
    steps:
      - id: check-vars
        run: |
          echo "runtime_url=$STRAVIN_RUNTIME_URL" >> "$STRAVIN_OUTPUT"
          echo "cache_url=$STRAVIN_CACHE_URL" >> "$STRAVIN_OUTPUT"
          test -n "$STRAVIN_RUNTIME_TOKEN"
`
	if err := os.WriteFile(wfPath, []byte(wfYAML), 0o600); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	res, err := runner.RunLocalWorkflow(context.Background(), runner.LocalRunConfig{
		WorkflowPath: wfPath,
		WorkDir:      workDir,
	})
	if err != nil {
		t.Fatalf("RunLocalWorkflow: %v", err)
	}
	if res.JobOutcomes["verify"] != run.ConclusionSuccess {
		t.Fatalf("expected verify SUCCESS, got %v", res.JobOutcomes)
	}
	if !strings.HasPrefix(res.JobOutputs["verify"]["runtime_url"], "http://127.0.0.1:") {
		t.Fatalf("expected loopback STRAVIN_RUNTIME_URL, got %q", res.JobOutputs["verify"]["runtime_url"])
	}
	if !strings.HasPrefix(res.JobOutputs["verify"]["cache_url"], "http://127.0.0.1:") {
		t.Fatalf("expected loopback STRAVIN_CACHE_URL, got %q", res.JobOutputs["verify"]["cache_url"])
	}

	// Directly exercise StartLocalServer's loopback cache reserve -> PUT -> commit -> lookup flow.
	localSrv, err := runner.StartLocalServer("")
	if err != nil {
		t.Fatalf("StartLocalServer: %v", err)
	}
	defer func() { _ = localSrv.Close() }()

	post := func(u string, body any) *http.Response {
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, u, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+localSrv.RuntimeToken())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", u, err)
		}
		return resp
	}

	resResp := post(localSrv.CacheURL()+"/v1/cache/reserve", run.ReserveCacheInput{
		PrimaryKey: "local-go-mod",
		Version:    "v1",
	})
	defer func() { _ = resResp.Body.Close() }()
	if resResp.StatusCode != http.StatusCreated {
		t.Fatalf("reserve status=%d", resResp.StatusCode)
	}
	var reserved run.ReserveCacheResult
	_ = json.NewDecoder(resResp.Body).Decode(&reserved)

	putReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPut, reserved.Parts[0].UploadURL, strings.NewReader("cached-bytes"))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT cache part: %v", err)
	}
	etag := putResp.Header.Get("ETag")
	_ = putResp.Body.Close()

	commitResp := post(localSrv.CacheURL()+"/v1/cache/"+reserved.CacheID+"/commit", run.CommitCacheInput{
		UploadID:      reserved.UploadID,
		ArchiveSHA256: "abc",
		TotalBytes:    12,
		ETags:         []run.PartETag{{PartNumber: 1, ETag: etag}},
	})
	defer func() { _ = commitResp.Body.Close() }()
	if commitResp.StatusCode != http.StatusOK {
		t.Fatalf("commit status=%d", commitResp.StatusCode)
	}

	lookResp := post(localSrv.CacheURL()+"/v1/cache/lookup", run.LookupCacheInput{
		PrimaryKey: "local-go-mod",
		Version:    "v1",
	})
	defer func() { _ = lookResp.Body.Close() }()
	var looked run.LookupCacheResult
	_ = json.NewDecoder(lookResp.Body).Decode(&looked)
	if looked.CacheHit != run.CacheHitExact || looked.DownloadURL == "" {
		t.Fatalf("expected exact cache hit on loopback server, got %+v", looked)
	}
}
