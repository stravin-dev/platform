// Canonical Stravin Workflow v1 CUE Schema (ADR-0005).
// Both .stravin/workflows/*.yml (YAML 1.2) and .stravin/workflows/*.cue unify against #Workflow.

#Workflow: {
	name: string & != ""

	// Trigger specification. Accepts a single event name, a list of event names,
	// or a structured trigger map including the Wave 4 reserved workflow_call seam.
	on: string | [...string] | #TriggerMap

	env?: [string]: string

	jobs: [string]: #Job
}

#TriggerMap: {
	push?: #BranchPathTrigger | null
	pull_request?: #BranchPathTrigger | null
	merge_group?: #MergeGroupTrigger | null
	workflow_dispatch?: #WorkflowDispatchTrigger | null
	schedule?: [...#CronSchedule]
	// Reserved in Wave 3 for Wave 4 reusable workflow calls.
	workflow_call?: #WorkflowCallTrigger | null
}

#BranchPathTrigger: {
	branches?: [...string]
	paths?: [...string]
	types?: [...string]
}

#MergeGroupTrigger: {
	types?: [...string]
}

#WorkflowDispatchTrigger: {
	inputs?: [string]: {
		description?: string
		required?:    bool
		default?:     string
		type?:        "string" | "boolean" | "choice" | "number"
	}
}

#CronSchedule: {
	cron: string & != ""
}

#WorkflowCallTrigger: {
	inputs?: [string]: {
		description?: string
		required?:    bool
		default?:     string
		type?:        "string" | "boolean" | "number"
	}
	outputs?: [string]: {
		description?: string
		value:        string
	}
	secrets?: [string]: {
		description?: string
		required?:    bool
	}
}

#Job: {
	name?: string
	needs?: string | [...string]
	if?: string
	"runs-on"?: string | [...string]
	runner_pool?: string
	container?: (string & != "") | #JobContainer
	env?: [string]: string
	"timeout-minutes"?: int & >0 & <=360
	strategy?: #Strategy
	services?: [string]: #ServiceContainer

	// Standard job steps (mutually exclusive with job-level uses: WorkflowCallJob).
	steps?: [...#Step]

	// Reserved Wave 4 reusable workflow call fields (WorkflowCallJob).
	uses?: string
	with?: [string]: string | int | bool | float
	secrets?: "inherit" | {[string]: string}
}

#Strategy: {
	matrix: {
		include?: [...{[string]: string | int | bool | float}]
		exclude?: [...{[string]: string | int | bool | float}]
		[string]: _
	}
	"fail-fast"?:    bool
	"max-parallel"?: int & >0
}

#JobContainer: {
	image: string & != ""
}

#ServiceContainer: {
	image: string & != ""
	env?: [string]: string
	ports?: [...string]
}

#Step: {
	id?:                  string
	name?:                string
	if?:                  string
	uses?:                string
	with?: [string]:      string | int | bool | float
	run?:                 string
	env?: [string]:       string
	"working-directory"?: string
	"continue-on-error"?: bool
	"timeout-minutes"?:   int & >0 & <=360
	// Supported ADR-0005 step runtimes only (host "node" runtime is intentionally omitted).
	using?: "composite" | "oci" | "wasm"
}
