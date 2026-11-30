// Package workflow implements Stravin's pure CUE v1 workflow compiler (ADR-0005),
// compiling both .stravin/workflows/*.yml (YAML 1.2) and .stravin/workflows/*.cue
// independently against the canonical #Workflow schema into a validated WorkflowIR.
package workflow

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/encoding/jsonschema"
)

//go:embed schema.cue
var canonicalSchemaCUE string

// SchemaVersion identifies the canonical Workflow IR contract version.
const SchemaVersion = "v1"

// StepRuntime identifies an ADR-0005 supported action execution runtime.
type StepRuntime string

const (
	StepRuntimeUnspecified StepRuntime = ""
	StepRuntimeComposite   StepRuntime = "composite"
	StepRuntimeOCI         StepRuntime = "oci"
	StepRuntimeWasm        StepRuntime = "wasm"
)

// WorkflowIR is the canonical validated intermediate representation emitted by the
// CUE v1 compiler and consumed by stravin-run's Temporal DAG engine.
type WorkflowIR struct {
	SchemaVersion string            `json:"schema_version"`
	SourcePath    string            `json:"source_path"`
	Name          string            `json:"name"`
	Triggers      []TriggerIR       `json:"triggers,omitempty"`
	WorkflowCall  *WorkflowCallIR   `json:"workflow_call,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Jobs          []JobIR           `json:"jobs"`
}

// TriggerIR describes a normalized workflow trigger.
type TriggerIR struct {
	Event         string   `json:"event"`
	Branches      []string `json:"branches,omitempty"`
	Paths         []string `json:"paths,omitempty"`
	Types         []string `json:"types,omitempty"`
	CronSchedules []string `json:"cron_schedules,omitempty"`
}

// WorkflowCallIR represents the Wave 3 reserved on.workflow_call schema seam (activated in Wave 4).
type WorkflowCallIR struct {
	ExecutionWave int                           `json:"execution_wave"`
	Inputs        map[string]WorkflowCallInput  `json:"inputs,omitempty"`
	Outputs       map[string]WorkflowCallOutput `json:"outputs,omitempty"`
	Secrets       map[string]WorkflowCallSecret `json:"secrets,omitempty"`
}

// WorkflowCallInput defines a typed input for a reusable workflow.
type WorkflowCallInput struct {
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
}

// WorkflowCallOutput defines a mapped output for a reusable workflow.
type WorkflowCallOutput struct {
	Description string `json:"description,omitempty"`
	Value       string `json:"value"`
}

// WorkflowCallSecret defines a declared secret for a reusable workflow.
type WorkflowCallSecret struct {
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// JobIR represents a single job node in the compiled workflow DAG.
type JobIR struct {
	ID               string               `json:"id"`
	Name             string               `json:"name,omitempty"`
	Needs            []string             `json:"needs,omitempty"`
	If               string               `json:"if,omitempty"`
	RunsOn           []string             `json:"runs_on,omitempty"`
	RunnerPool       string               `json:"runner_pool,omitempty"`
	Container        string               `json:"container,omitempty"`
	Env              map[string]string    `json:"env,omitempty"`
	TimeoutMinutes   int                  `json:"timeout_minutes,omitempty"`
	Strategy         *MatrixStrategyIR    `json:"strategy,omitempty"`
	Services         []ServiceContainerIR `json:"services,omitempty"`
	Steps            []StepIR             `json:"steps,omitempty"`
	WorkflowCall     *WorkflowCallJobIR   `json:"workflow_call,omitempty"`
	ExpandedJobCount int                  `json:"expanded_job_count"`
}

// WorkflowCallJobIR represents the reserved job-level uses: union variant (Wave 4 execution).
type WorkflowCallJobIR struct {
	ExecutionWave  int               `json:"execution_wave"`
	Uses           string            `json:"uses"`
	With           map[string]string `json:"with,omitempty"`
	Secrets        map[string]string `json:"secrets,omitempty"`
	InheritSecrets bool              `json:"inherit_secrets,omitempty"`
}

// MatrixStrategyIR holds matrix expansion configuration for a job.
type MatrixStrategyIR struct {
	Dimensions  map[string][]string `json:"dimensions,omitempty"`
	Include     []map[string]string `json:"include,omitempty"`
	Exclude     []map[string]string `json:"exclude,omitempty"`
	FailFast    bool                `json:"fail_fast"`
	MaxParallel int                 `json:"max_parallel,omitempty"`
}

// ServiceContainerIR defines a sidecar service container attached to a job.
type ServiceContainerIR struct {
	Name  string            `json:"name"`
	Image string            `json:"image"`
	Env   map[string]string `json:"env,omitempty"`
	Ports []string          `json:"ports,omitempty"`
}

// StepIR represents a single execution step within a standard job.
type StepIR struct {
	ID               string            `json:"id,omitempty"`
	Name             string            `json:"name,omitempty"`
	If               string            `json:"if,omitempty"`
	Uses             string            `json:"uses,omitempty"`
	With             map[string]string `json:"with,omitempty"`
	Run              string            `json:"run,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	WorkingDirectory string            `json:"working_directory,omitempty"`
	ContinueOnError  bool              `json:"continue_on_error,omitempty"`
	TimeoutMinutes   int               `json:"timeout_minutes,omitempty"`
	Runtime          StepRuntime       `json:"runtime,omitempty"`
}

// ExportJSONSchema exports the canonical #Workflow CUE schema as JSON Schema
// for .stravin/workflows/*.yml IDE autocomplete and linting.
func ExportJSONSchema() ([]byte, error) {
	ctx := cuecontext.New()
	val := ctx.CompileString(canonicalSchemaCUE)
	if err := val.Err(); err != nil {
		return nil, fmt.Errorf("compile canonical schema: %w", err)
	}
	wfDef := val.LookupPath(cue.ParsePath("#Workflow"))
	if err := wfDef.Err(); err != nil {
		return nil, fmt.Errorf("lookup #Workflow definition: %w", err)
	}

	cfg := &jsonschema.GenerateConfig{}
	schemaAST, err := jsonschema.Generate(wfDef, cfg)
	if err != nil {
		return nil, fmt.Errorf("generate json schema: %w", err)
	}
	schemaVal := ctx.BuildExpr(schemaAST)
	if err := schemaVal.Err(); err != nil {
		return nil, fmt.Errorf("build json schema value: %w", err)
	}
	raw, err := schemaVal.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("marshal json schema: %w", err)
	}
	var pretty any
	if err := json.Unmarshal(raw, &pretty); err != nil {
		return nil, err
	}
	return json.MarshalIndent(pretty, "", "  ")
}
