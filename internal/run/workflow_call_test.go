package run_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"go.temporal.io/sdk/testsuite"

	"stravin.dev/platform/internal/run"
	"stravin.dev/platform/pkg/tenant"
	"stravin.dev/platform/pkg/workflow"
)

const (
	testSHA1   = "1111111111111111111111111111111111111111"
	testSHA2   = "2222222222222222222222222222222222222222"
	testSHA256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func TestWorkflowCall_SameRepoExpansionOutputsAndTemporalDAG(t *testing.T) {
	fetcher := run.NewInMemoryWorkflowFetcher()
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/reusable-build.yml", []byte(`
name: Reusable Build
on:
  workflow_call:
    inputs:
      target:
        type: string
        required: true
      race:
        type: boolean
        default: "true"
    outputs:
      artifact_digest:
        value: ${{ jobs.compile.outputs.digest }}
    secrets:
      SIGNING_KEY:
        required: true
jobs:
  compile:
    runs-on: [linux-amd64]
    steps:
      - name: Build target
        run: echo "building ${{ inputs.target }} race=${{ inputs.race }}"
`), nil)

	resolver := run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{})
	rootSpec := workflow.WorkflowIR{
		SchemaVersion: workflow.SchemaVersion,
		SourcePath:    ".stravin/workflows/ci.yml",
		Name:          "Main CI",
		Jobs: []workflow.JobIR{
			{
				ID: "call_build",
				WorkflowCall: &workflow.WorkflowCallJobIR{
					ExecutionWave: 4,
					Uses:          "./.stravin/workflows/reusable-build.yml",
					With: map[string]string{
						"target": "linux/amd64",
					},
					Secrets: map[string]string{
						"SIGNING_KEY": "${{ secrets.PROD_SIGNING_KEY }}",
					},
				},
			},
			{
				ID:     "deploy",
				Needs:  []string{"call_build"},
				RunsOn: []string{"linux-amd64"},
				Steps: []workflow.StepIR{
					{
						Name: "Deploy artifact",
						Env: map[string]string{
							"DIGEST": "${{ needs.call_build.outputs.artifact_digest }}",
						},
						Run: `echo "deploying $DIGEST"`,
					},
				},
			},
		},
	}

	resolved, err := resolver.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:     "acme",
		RepoID:       "acme/app",
		CommitOID:    testSHA1,
		RefName:      "refs/heads/main",
		WorkflowPath: ".stravin/workflows/ci.yml",
	}, rootSpec)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(resolved.Spec.Jobs) != 2 {
		t.Fatalf("expected 2 expanded jobs (call_build__compile + deploy), got %d", len(resolved.Spec.Jobs))
	}
	if resolved.Spec.Jobs[0].ID != "call_build__compile" {
		t.Fatalf("expected prefixed job id call_build__compile, got %q", resolved.Spec.Jobs[0].ID)
	}
	if !strings.Contains(resolved.Spec.Jobs[0].Steps[0].Run, "building linux/amd64 race=true") {
		t.Fatalf("expected inputs substituted with default, got %q", resolved.Spec.Jobs[0].Steps[0].Run)
	}
	if len(resolved.Spec.Jobs[1].Needs) != 1 || resolved.Spec.Jobs[1].Needs[0] != "call_build__compile" {
		t.Fatalf("expected deploy.needs rewritten to [call_build__compile], got %v", resolved.Spec.Jobs[1].Needs)
	}

	// Execute expanded subgraph inside Temporal ExecuteDAGWorkflow and verify outputs bubble to deploy.
	var ts testsuite.WorkflowTestSuite
	env := ts.NewTestWorkflowEnvironment()

	var (
		mu             sync.Mutex
		deployDigest   string
		deployNeedsOut map[string]map[string]string
	)
	acts := &run.DAGActivities{
		DispatchJob: func(_ context.Context, in run.JobDispatchInput) (run.JobDispatchResult, error) {
			if in.Node.JobKey == "call_build__compile" {
				return run.JobDispatchResult{
					JobKey:     in.Node.JobKey,
					Conclusion: run.ConclusionSuccess,
					Outputs:    map[string]string{"digest": "sha256:deadbeef"},
				}, nil
			}
			if in.Node.JobKey == "deploy" {
				mu.Lock()
				deployDigest = in.Node.Spec.Steps[0].Env["DIGEST"]
				deployNeedsOut = in.NeedsOutputs
				mu.Unlock()
			}
			return run.JobDispatchResult{JobKey: in.Node.JobKey, Conclusion: run.ConclusionSuccess}, nil
		},
	}
	env.RegisterActivity(acts)

	env.ExecuteWorkflow(run.ExecuteDAGWorkflow, run.WorkflowExecutionInput{
		TenantID:       "acme",
		RepoID:         "acme/app",
		RunID:          "run_wc_1",
		CommitOID:      testSHA1,
		TreeOID:        testSHA2,
		AppID:          run.DefaultAppID,
		PolicyVersion:  "v1",
		Spec:           resolved.Spec,
		OutputMappings: resolved.OutputMappings,
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("ExecuteDAGWorkflow: %v", err)
	}

	var wfRes run.WorkflowExecutionResult
	if err := env.GetWorkflowResult(&wfRes); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	if wfRes.Conclusion != run.ConclusionSuccess {
		t.Fatalf("expected SUCCESS, got %s", wfRes.Conclusion)
	}
	if deployDigest != "sha256:deadbeef" {
		t.Fatalf("expected bubbled output sha256:deadbeef in deploy env, got %q (needs=%+v)", deployDigest, deployNeedsOut)
	}
	if wfRes.CallerOutputs["call_build"]["artifact_digest"] != "sha256:deadbeef" {
		t.Fatalf("expected caller output recorded, got %+v", wfRes.CallerOutputs)
	}
}

func TestWorkflowCall_CrossRepoSHAPinningAndMutableRefRejection(t *testing.T) {
	fetcher := run.NewInMemoryWorkflowFetcher()
	reusable := []byte(`
name: Shared Lint
on:
  workflow_call: {}
jobs:
  lint:
    runs-on: [linux-amd64]
    steps:
      - run: echo "lint"
`)
	fetcher.Put("acme", "acme/shared-ci", testSHA2, ".stravin/workflows/lint.yml", reusable, nil)
	fetcher.Put("acme", "acme/shared-ci", testSHA256, ".stravin/workflows/lint.yml", reusable, nil)

	resolver := run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{})
	baseCtx := run.WorkflowCallContext{
		TenantID:  "acme",
		RepoID:    "acme/service",
		CommitOID: testSHA1,
		RefName:   "refs/heads/main",
	}

	// Mutable @main and @v1 tags MUST be rejected.
	for _, badUses := range []string{
		"acme/shared-ci/.stravin/workflows/lint.yml@main",
		"acme/shared-ci/.stravin/workflows/lint.yml@v1",
		"acme/shared-ci/.stravin/workflows/lint.yml@deadbeef",
	} {
		_, err := resolver.Resolve(context.Background(), baseCtx, workflow.WorkflowIR{
			Name: "Bad",
			Jobs: []workflow.JobIR{{
				ID:           "call",
				WorkflowCall: &workflow.WorkflowCallJobIR{Uses: badUses},
			}},
		})
		if !errors.Is(err, run.ErrUnpinnedWorkflowCall) {
			t.Fatalf("expected ErrUnpinnedWorkflowCall for %q, got %v", badUses, err)
		}
	}

	// Full 40-char SHA-1 and 64-char SHA-256 MUST succeed.
	for _, goodUses := range []string{
		"acme/shared-ci/.stravin/workflows/lint.yml@" + testSHA2,
		"acme/shared-ci/.stravin/workflows/lint.yml@" + testSHA256,
	} {
		resolved, err := resolver.Resolve(context.Background(), baseCtx, workflow.WorkflowIR{
			Name: "Good",
			Jobs: []workflow.JobIR{{
				ID:           "call",
				WorkflowCall: &workflow.WorkflowCallJobIR{Uses: goodUses},
			}},
		})
		if err != nil {
			t.Fatalf("expected pinned %q to succeed, got %v", goodUses, err)
		}
		if len(resolved.Spec.Jobs) != 1 || resolved.Spec.Jobs[0].ID != "call__lint" {
			t.Fatalf("unexpected expanded jobs: %+v", resolved.Spec.Jobs)
		}
	}
}

func TestWorkflowCall_CycleDetection(t *testing.T) {
	fetcher := run.NewInMemoryWorkflowFetcher()
	// Indirect cycle: A -> B -> A.
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/a.yml", []byte(`
name: A
on:
  workflow_call: {}
jobs:
  call_b:
    uses: ./.stravin/workflows/b.yml
`), nil)
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/b.yml", []byte(`
name: B
on:
  workflow_call: {}
jobs:
  call_a:
    uses: ./.stravin/workflows/a.yml
`), nil)

	resolver := run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{})
	_, err := resolver.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:     "acme",
		RepoID:       "acme/app",
		CommitOID:    testSHA1,
		WorkflowPath: ".stravin/workflows/a.yml",
	}, workflow.WorkflowIR{
		Name: "A",
		Jobs: []workflow.JobIR{{
			ID:           "call_b",
			WorkflowCall: &workflow.WorkflowCallJobIR{Uses: "./.stravin/workflows/b.yml"},
		}},
	})
	if !errors.Is(err, run.ErrWorkflowCallCycle) {
		t.Fatalf("expected ErrWorkflowCallCycle, got %v", err)
	}

	// Self-recursion: root -> root.
	_, err = resolver.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:     "acme",
		RepoID:       "acme/app",
		CommitOID:    testSHA1,
		WorkflowPath: ".stravin/workflows/self.yml",
	}, workflow.WorkflowIR{
		Name: "Self",
		Jobs: []workflow.JobIR{{
			ID:           "recurse",
			WorkflowCall: &workflow.WorkflowCallJobIR{Uses: "./.stravin/workflows/self.yml"},
		}},
	})
	if !errors.Is(err, run.ErrWorkflowCallCycle) {
		t.Fatalf("expected ErrWorkflowCallCycle on self recursion, got %v", err)
	}
}

func TestWorkflowCall_MaxDepthEnforcement(t *testing.T) {
	fetcher := run.NewInMemoryWorkflowFetcher()
	// Chain: d1 -> d2 -> d3 -> d4 -> leaf (depth 4 allowed).
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/d1.yml", []byte(`
name: D1
on:
  workflow_call: {}
jobs:
  next:
    uses: ./.stravin/workflows/d2.yml
`), nil)
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/d2.yml", []byte(`
name: D2
on:
  workflow_call: {}
jobs:
  next:
    uses: ./.stravin/workflows/d3.yml
`), nil)
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/d3.yml", []byte(`
name: D3
on:
  workflow_call: {}
jobs:
  next:
    uses: ./.stravin/workflows/d4.yml
`), nil)
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/d4.yml", []byte(`
name: D4
on:
  workflow_call: {}
jobs:
  leaf:
    runs-on: [linux-amd64]
    steps:
      - run: echo "depth 4 ok"
`), nil)

	resolver := run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{})
	callCtx := run.WorkflowCallContext{
		TenantID:     "acme",
		RepoID:       "acme/app",
		CommitOID:    testSHA1,
		WorkflowPath: ".stravin/workflows/root.yml",
	}

	// Depth 4 MUST succeed.
	resolved, err := resolver.Resolve(context.Background(), callCtx, workflow.WorkflowIR{
		Name: "Root",
		Jobs: []workflow.JobIR{{
			ID:           "c1",
			WorkflowCall: &workflow.WorkflowCallJobIR{Uses: "./.stravin/workflows/d1.yml"},
		}},
	})
	if err != nil {
		t.Fatalf("expected depth 4 to succeed, got %v", err)
	}
	if len(resolved.Spec.Jobs) != 1 || resolved.Spec.Jobs[0].ID != "c1__next__next__next__leaf" {
		t.Fatalf("unexpected depth-4 expanded job: %+v", resolved.Spec.Jobs)
	}

	// Add depth 5 -> MUST be rejected.
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/d4.yml", []byte(`
name: D4
on:
  workflow_call: {}
jobs:
  next:
    uses: ./.stravin/workflows/d5.yml
`), nil)
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/d5.yml", []byte(`
name: D5
on:
  workflow_call: {}
jobs:
  leaf:
    runs-on: [linux-amd64]
    steps:
      - run: echo "too deep"
`), nil)

	_, err = resolver.Resolve(context.Background(), callCtx, workflow.WorkflowIR{
		Name: "Root",
		Jobs: []workflow.JobIR{{
			ID:           "c1",
			WorkflowCall: &workflow.WorkflowCallJobIR{Uses: "./.stravin/workflows/d1.yml"},
		}},
	})
	if !errors.Is(err, run.ErrWorkflowCallDepthExceeded) {
		t.Fatalf("expected ErrWorkflowCallDepthExceeded at depth 5, got %v", err)
	}
}

func TestWorkflowCall_SecretsInheritBoundaryAndTypedInputs(t *testing.T) {
	fetcher := run.NewInMemoryWorkflowFetcher()
	reusable := []byte(`
name: Secure Deploy
on:
  workflow_call:
    inputs:
      retries:
        type: number
        required: true
    secrets:
      DEPLOY_TOKEN:
        required: true
jobs:
  ship:
    runs-on: [linux-amd64]
    steps:
      - run: echo "shipping retries=${{ inputs.retries }}"
`)
	fetcher.Put("acme", "acme/external", testSHA2, ".stravin/workflows/deploy.yml", reusable, nil)
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/deploy.yml", reusable, nil)

	// 1. Cross-repo secrets: inherit is ALWAYS forbidden, even if AllowSameRepoInheritSecrets is true.
	permissive := run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{AllowSameRepoInheritSecrets: true})
	_, err := permissive.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:  "acme",
		RepoID:    "acme/app",
		CommitOID: testSHA1,
		RefName:   "refs/heads/main",
	}, workflow.WorkflowIR{
		Name: "CrossRepoInherit",
		Jobs: []workflow.JobIR{{
			ID: "call",
			WorkflowCall: &workflow.WorkflowCallJobIR{
				Uses:           "acme/external/.stravin/workflows/deploy.yml@" + testSHA2,
				With:           map[string]string{"retries": "3"},
				InheritSecrets: true,
			},
		}},
	})
	if !errors.Is(err, run.ErrSecretsInheritForbidden) {
		t.Fatalf("expected ErrSecretsInheritForbidden for cross-repo inherit, got %v", err)
	}

	// 2. Same-repo secrets: inherit on untrusted PR ref is forbidden even with AllowSameRepoInheritSecrets=true.
	_, err = permissive.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:  "acme",
		RepoID:    "acme/app",
		CommitOID: testSHA1,
		RefName:   "refs/pull/42/head",
	}, workflow.WorkflowIR{
		Name: "UntrustedPRInherit",
		Jobs: []workflow.JobIR{{
			ID: "call",
			WorkflowCall: &workflow.WorkflowCallJobIR{
				Uses:           "./.stravin/workflows/deploy.yml",
				With:           map[string]string{"retries": "3"},
				InheritSecrets: true,
			},
		}},
	})
	if !errors.Is(err, run.ErrSecretsInheritForbidden) {
		t.Fatalf("expected ErrSecretsInheritForbidden on PR ref, got %v", err)
	}

	// 3. Same-repo secrets: inherit rejected by default policy.
	strict := run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{})
	_, err = strict.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:  "acme",
		RepoID:    "acme/app",
		CommitOID: testSHA1,
		RefName:   "refs/heads/main",
	}, workflow.WorkflowIR{
		Name: "DefaultStrict",
		Jobs: []workflow.JobIR{{
			ID: "call",
			WorkflowCall: &workflow.WorkflowCallJobIR{
				Uses:           "./.stravin/workflows/deploy.yml",
				With:           map[string]string{"retries": "3"},
				InheritSecrets: true,
			},
		}},
	})
	if !errors.Is(err, run.ErrSecretsInheritForbidden) {
		t.Fatalf("expected ErrSecretsInheritForbidden by default, got %v", err)
	}

	// 4. Invalid typed input (non-number for number input).
	_, err = strict.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:  "acme",
		RepoID:    "acme/app",
		CommitOID: testSHA1,
		RefName:   "refs/heads/main",
	}, workflow.WorkflowIR{
		Name: "BadInput",
		Jobs: []workflow.JobIR{{
			ID: "call",
			WorkflowCall: &workflow.WorkflowCallJobIR{
				Uses:    "./.stravin/workflows/deploy.yml",
				With:    map[string]string{"retries": "not-a-number"},
				Secrets: map[string]string{"DEPLOY_TOKEN": "tok"},
			},
		}},
	})
	if !errors.Is(err, run.ErrWorkflowCallInputInvalid) {
		t.Fatalf("expected ErrWorkflowCallInputInvalid, got %v", err)
	}

	// 5. Missing required explicit secret.
	_, err = strict.Resolve(context.Background(), run.WorkflowCallContext{
		TenantID:  "acme",
		RepoID:    "acme/app",
		CommitOID: testSHA1,
		RefName:   "refs/heads/main",
	}, workflow.WorkflowIR{
		Name: "MissingSecret",
		Jobs: []workflow.JobIR{{
			ID: "call",
			WorkflowCall: &workflow.WorkflowCallJobIR{
				Uses: "./.stravin/workflows/deploy.yml",
				With: map[string]string{"retries": "2"},
			},
		}},
	})
	if !errors.Is(err, run.ErrWorkflowCallSecretMissing) {
		t.Fatalf("expected ErrWorkflowCallSecretMissing, got %v", err)
	}
}

func TestService_CreateWorkflowRunExpandsWorkflowCall(t *testing.T) {
	fetcher := run.NewInMemoryWorkflowFetcher()
	fetcher.Put("acme", "acme/app", testSHA1, ".stravin/workflows/unit.yml", []byte(`
name: Unit
on:
  workflow_call: {}
jobs:
  go_test:
    runs-on: [linux-amd64]
    steps:
      - run: go test ./...
`), nil)

	store := run.NewMemoryStore()
	svc := run.NewService(store, run.WithWorkflowCallResolver(run.NewWorkflowCallResolver(fetcher, run.WorkflowCallPolicy{})))
	ctx := tenant.WithTenant(context.Background(), "acme")

	wfRun, jobs, err := svc.CreateWorkflowRun(ctx, run.CreateRunInput{
		RepoID:       "acme/app",
		WorkflowPath: ".stravin/workflows/ci.yml",
		CommitOID:    testSHA1,
		TreeOID:      testSHA2,
		Spec: workflow.WorkflowIR{
			Name: "CI",
			Jobs: []workflow.JobIR{{
				ID:           "tests",
				WorkflowCall: &workflow.WorkflowCallJobIR{Uses: "./.stravin/workflows/unit.yml"},
			}},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkflowRun with workflow_call: %v", err)
	}
	if wfRun.ID == "" || len(jobs) != 1 || jobs[0].JobKey != "tests__go_test" {
		t.Fatalf("expected expanded job tests__go_test, got run=%+v jobs=%+v", wfRun, jobs)
	}
}
