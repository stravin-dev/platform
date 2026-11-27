package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestCompileYAML_ValidWorkflowAndYAML12(t *testing.T) {
	c := NewCompiler(Options{})
	yml := `
name: CI
on:
  push:
    branches: [main]
  pull_request:
    branches: [main]
env:
  CONFIRM: yes
jobs:
  test:
    runs-on: [hosted, linux-arm64]
    strategy:
      matrix:
        go: ["1.26"]
        os: [linux, darwin]
    steps:
      - name: Checkout
        uses: stravin-actions/checkout@v1
      - name: Run tests
        env:
          PR_TITLE: ${{ stravin.event.pull_request.title }}
        run: |
          echo "Testing $PR_TITLE"
          go test -race ./...
`
	ir, err := c.CompileBytes(context.Background(), ".stravin/workflows/ci.yml", []byte(yml), nil)
	if err != nil {
		t.Fatalf("CompileBytes(yaml) failed: %v", err)
	}
	if ir.SchemaVersion != SchemaVersion || ir.Name != "CI" {
		t.Fatalf("unexpected header: %+v", ir)
	}
	if ir.Env["CONFIRM"] != "yes" {
		t.Fatalf("expected YAML 1.2 string 'yes', got %q", ir.Env["CONFIRM"])
	}
	if len(ir.Triggers) != 2 {
		t.Fatalf("expected 2 triggers, got %d", len(ir.Triggers))
	}
	if len(ir.Jobs) != 1 || ir.Jobs[0].ExpandedJobCount != 2 {
		t.Fatalf("expected 1 job with 2 matrix expansions, got %+v", ir.Jobs)
	}
}

func TestCompileCUE_AndSharedLib_1File1WorkflowIsolation(t *testing.T) {
	c := NewCompiler(Options{})
	repoFS := fstest.MapFS{
		".stravin/lib/common.cue": &fstest.MapFile{
			Data: []byte(`package lib

#GoTestStep: {
	name: "Go Test"
	run:  "go test -race ./..."
}
`),
		},
		// Same-stem ci.yml and ci.cue MUST compile independently (never collapsed/unified).
		".stravin/workflows/ci.yml": &fstest.MapFile{
			Data: []byte(`
name: YAML CI
on: push
jobs:
  lint:
    runs-on: hosted
    steps:
      - uses: stravin-actions/checkout@v1
      - run: golangci-lint run ./...
`),
		},
		".stravin/workflows/ci.cue": &fstest.MapFile{
			Data: []byte(`import "stravin.local/lib"

name: "CUE CI"
on: "pull_request"
jobs: test: {
	"runs-on": "hosted"
	steps: [
		{uses: "stravin-actions/checkout@v1", using: "composite"},
		lib.#GoTestStep,
	]
}
`),
		},
	}

	compiled, err := c.CompileFS(context.Background(), repoFS)
	if err != nil {
		t.Fatalf("CompileFS failed: %v", err)
	}
	if len(compiled) != 2 {
		t.Fatalf("expected 2 isolated workflows, got %d", len(compiled))
	}
	if compiled[".stravin/workflows/ci.yml"].Name != "YAML CI" {
		t.Fatalf("unexpected ci.yml name: %q", compiled[".stravin/workflows/ci.yml"].Name)
	}
	if compiled[".stravin/workflows/ci.cue"].Name != "CUE CI" {
		t.Fatalf("unexpected ci.cue name: %q", compiled[".stravin/workflows/ci.cue"].Name)
	}
}

func TestGuardrail_RawFileSizeCap(t *testing.T) {
	c := NewCompiler(Options{MaxRawBytes: 128})
	big := "name: Big\non: push\njobs:\n  a:\n    steps:\n      - run: " + strings.Repeat("x", 200)
	_, err := c.CompileBytes(context.Background(), ".stravin/workflows/big.yml", []byte(big), nil)
	if err == nil || !strings.Contains(err.Error(), "raw size") {
		t.Fatalf("expected raw size error, got: %v", err)
	}
}

func TestGuardrail_CompiledIRSizeCap(t *testing.T) {
	c := NewCompiler(Options{MaxIRBytes: 256})
	yml := `
name: LargeIR
on: push
jobs:
  a:
    runs-on: hosted
    steps:
      - name: Step with long payload
        run: ` + strings.Repeat("echo hello; ", 30) + `
`
	_, err := c.CompileBytes(context.Background(), ".stravin/workflows/ir.yml", []byte(yml), nil)
	if err == nil || !strings.Contains(err.Error(), "compiled workflow IR size") {
		t.Fatalf("expected compiled IR size error, got: %v", err)
	}
}

func TestGuardrail_YAMLAnchorsAllowedAndAliasBombRejected(t *testing.T) {
	c := NewCompiler(Options{})

	// Valid shallow anchor/alias MUST succeed.
	validYML := `
name: AnchorsOK
on: push
jobs:
  build:
    runs-on: &pool [hosted, linux]
    steps:
      - run: echo build
  test:
    needs: build
    runs-on: *pool
    steps:
      - run: echo test
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/anchors.yml", []byte(validYML), nil); err != nil {
		t.Fatalf("valid YAML anchor/alias rejected: %v", err)
	}

	// Alias depth > 4 MUST fail.
	deepBomb := `
name: DeepBomb
on: push
env:
  a: &a "x"
  b: &b [*a, *a]
  c: &c [*b, *b]
  d: &d [*c, *c]
  e: &e [*d, *d]
  f: [*e, *e]
jobs:
  j:
    steps:
      - run: echo hi
`
	_, err := c.CompileBytes(context.Background(), ".stravin/workflows/bomb.yml", []byte(deepBomb), nil)
	if err == nil || (!strings.Contains(err.Error(), "alias depth") && !strings.Contains(err.Error(), "alias bomb")) {
		t.Fatalf("expected alias depth/bomb rejection, got: %v", err)
	}
}

func TestGuardrail_DuplicateYAMLKeysRejected(t *testing.T) {
	c := NewCompiler(Options{})
	dupYML := `
name: DupKeys
on: push
jobs:
  build:
    steps:
      - run: echo one
  build:
    steps:
      - run: echo two
`
	_, err := c.CompileBytes(context.Background(), ".stravin/workflows/dup.yml", []byte(dupYML), nil)
	if err == nil || !strings.Contains(err.Error(), "duplicate yaml key") {
		t.Fatalf("expected duplicate yaml key error, got: %v", err)
	}
}

func TestGuardrail_ForbiddenCUEToolAndExternalImports(t *testing.T) {
	c := NewCompiler(Options{})

	toolCUE := `import "tool/exec"
name: "BadTool"
on: "push"
jobs: a: steps: [{run: "echo hi"}]
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/tool.cue", []byte(toolCUE), nil); err == nil || !strings.Contains(err.Error(), "forbidden CUE tool import") {
		t.Fatalf("expected forbidden tool/* import error, got: %v", err)
	}

	extCUE := `import "github.com/evil/pkg"
name: "BadExt"
on: "push"
jobs: a: steps: [{run: "echo hi"}]
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/ext.cue", []byte(extCUE), nil); err == nil || !strings.Contains(err.Error(), "forbidden external") {
		t.Fatalf("expected forbidden external import error, got: %v", err)
	}
}

func TestGuardrail_MatrixExpansionCap(t *testing.T) {
	c := NewCompiler(Options{})
	yml := `
name: HugeMatrix
on: push
jobs:
  fanout:
    strategy:
      matrix:
        a: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17]
        b: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16]
    steps:
      - run: echo hi
`
	_, err := c.CompileBytes(context.Background(), ".stravin/workflows/matrix.yml", []byte(yml), nil)
	if err == nil || !strings.Contains(err.Error(), "matrix expansion") {
		t.Fatalf("expected matrix expansion cap error, got: %v", err)
	}
}

func TestGuardrail_UntrustedExpressionInterpolationInRunRejected(t *testing.T) {
	c := NewCompiler(Options{})
	yml := `
name: ShellInjection
on: pull_request
jobs:
  check:
    steps:
      - run: echo "${{ stravin.event.pull_request.title }}"
`
	_, err := c.CompileBytes(context.Background(), ".stravin/workflows/inject.yml", []byte(yml), nil)
	if err == nil || !strings.Contains(err.Error(), "untrusted expression") {
		t.Fatalf("expected untrusted expression rejection, got: %v", err)
	}
}

func TestGuardrail_UsesPinningPolicy(t *testing.T) {
	c := NewCompiler(Options{})

	// Mutable external tag MUST be rejected.
	mutableTag := `
name: Unpinned
on: push
jobs:
  a:
    steps:
      - uses: thirdparty/action@v1
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/unpinned.yml", []byte(mutableTag), nil); err == nil || !strings.Contains(err.Error(), "pinned to a full") {
		t.Fatalf("expected mutable tag rejection, got: %v", err)
	}

	// Unpinned OCI tag MUST be rejected.
	unpinnedOCI := `
name: UnpinnedOCI
on: push
jobs:
  a:
    steps:
      - uses: oci://ghcr.io/org/tool:latest
        using: oci
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/oci-bad.yml", []byte(unpinnedOCI), nil); err == nil || !strings.Contains(err.Error(), "@sha256:") {
		t.Fatalf("expected unpinned OCI rejection, got: %v", err)
	}

	// Full SHA-1, OCI @sha256 digest, first-party stravin-actions/*, and local ./ MUST pass.
	pinnedOK := `
name: PinnedOK
on: push
jobs:
  a:
    steps:
      - uses: stravin-actions/checkout@v1
        using: composite
      - uses: thirdparty/action@0123456789abcdef0123456789abcdef01234567
        using: wasm
      - uses: oci://ghcr.io/org/tool@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
        using: oci
      - uses: ./.stravin/actions/local-helper
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/pinned.yml", []byte(pinnedOK), nil); err != nil {
		t.Fatalf("expected valid pinned references to pass, got: %v", err)
	}
}

func TestGuardrail_NodeRuntimeRejected(t *testing.T) {
	c := NewCompiler(Options{})
	yml := `
name: NodeNotAllowed
on: push
jobs:
  a:
    steps:
      - uses: ./.stravin/actions/js
        using: node
`
	if _, err := c.CompileBytes(context.Background(), ".stravin/workflows/node.yml", []byte(yml), nil); err == nil {
		t.Fatalf("expected using: node to be rejected by #Workflow schema")
	}
}

func TestWorkflowCall_ReservedWave4Seam(t *testing.T) {
	c := NewCompiler(Options{})
	yml := `
name: ReusableCaller
on:
  workflow_call:
    inputs:
      env:
        type: string
        required: true
    secrets:
      deploy_token:
        required: true
jobs:
  call-deploy:
    uses: org/infra/.stravin/workflows/deploy.yml@0123456789abcdef0123456789abcdef01234567
    with:
      env: staging
    secrets:
      deploy_token: ${{ secrets.DEPLOY_TOKEN }}
`
	ir, err := c.CompileBytes(context.Background(), ".stravin/workflows/reusable.yml", []byte(yml), nil)
	if err != nil {
		t.Fatalf("expected reserved workflow_call seam to compile, got: %v", err)
	}
	if ir.WorkflowCall == nil || ir.WorkflowCall.ExecutionWave != 4 {
		t.Fatalf("expected WorkflowCall trigger flagged for Wave 4, got %+v", ir.WorkflowCall)
	}
	if len(ir.Jobs) != 1 || ir.Jobs[0].WorkflowCall == nil || ir.Jobs[0].WorkflowCall.ExecutionWave != 4 {
		t.Fatalf("expected WorkflowCallJob flagged for Wave 4, got %+v", ir.Jobs)
	}
}

func TestGuardrail_CompileTimeout(t *testing.T) {
	c := NewCompiler(Options{CompileTimeout: time.Nanosecond})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.CompileBytes(ctx, ".stravin/workflows/ci.yml", []byte("name: X\non: push\njobs:\n  a:\n    steps:\n      - run: echo hi\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected compile timeout error, got: %v", err)
	}
}

func TestExportJSONSchema(t *testing.T) {
	raw, err := ExportJSONSchema()
	if err != nil {
		t.Fatalf("ExportJSONSchema() failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("exported JSON schema is invalid JSON: %v", err)
	}
	if len(parsed) == 0 {
		t.Fatalf("exported JSON schema is empty")
	}
}
