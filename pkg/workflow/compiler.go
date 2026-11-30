package workflow

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	"cuelang.org/go/cue/parser"
)

const (
	// DefaultCompileTimeout caps single workflow compilation wall time (ADR-0005).
	DefaultCompileTimeout = 2 * time.Second
	// WorkflowsDir is the canonical repository directory for workflow definitions.
	WorkflowsDir = ".stravin/workflows"
	// LibDir is the canonical repository directory for shared pure CUE helper definitions.
	LibDir = ".stravin/lib"
	// LocalLibImportPath is the hermetic import path for repo-local .stravin/lib/*.cue helpers.
	LocalLibImportPath = "stravin.local/lib"
)

// allowedStdlibCUEImports enumerates pure deterministic CUE stdlib packages permitted in workflows.
// All tool/* packages (tool/exec, tool/http, tool/file, tool/os, tool/cli) are strictly forbidden.
var allowedStdlibCUEImports = map[string]struct{}{
	"encoding/json": {},
	"encoding/yaml": {},
	"list":          {},
	"math":          {},
	"path":          {},
	"regexp":        {},
	"strconv":       {},
	"strings":       {},
	"struct":        {},
	"time":          {},
}

// Options configures workflow compilation guardrails. Zero values use ADR-0005 defaults.
type Options struct {
	MaxRawBytes    int
	MaxIRBytes     int
	MaxYAMLAlias   int
	MaxYAMLNodes   int
	MaxMatrixJobs  int
	CompileTimeout time.Duration
}

func (o Options) withDefaults() Options {
	if o.MaxRawBytes <= 0 {
		o.MaxRawBytes = MaxRawWorkflowBytes
	}
	if o.MaxIRBytes <= 0 {
		o.MaxIRBytes = MaxCompiledIRBytes
	}
	if o.MaxYAMLAlias <= 0 {
		o.MaxYAMLAlias = MaxYAMLAliasDepth
	}
	if o.MaxYAMLNodes <= 0 {
		o.MaxYAMLNodes = MaxYAMLExpandedNodes
	}
	if o.MaxMatrixJobs <= 0 {
		o.MaxMatrixJobs = MaxMatrixJobs
	}
	if o.CompileTimeout <= 0 {
		o.CompileTimeout = DefaultCompileTimeout
	}
	return o
}

// Compiler compiles Stravin YAML 1.2 and CUE workflow files into validated WorkflowIR.
type Compiler struct {
	opts Options
}

// NewCompiler creates a new CUE v1 workflow compiler with the given guardrail options.
func NewCompiler(opts Options) *Compiler {
	return &Compiler{opts: opts.withDefaults()}
}

// CompileBytes compiles a single workflow file (.yml, .yaml, or .cue) independently.
// Optional libFiles maps relative filenames under .stravin/lib/ to their pure CUE contents.
func (c *Compiler) CompileBytes(ctx context.Context, sourcePath string, raw []byte, libFiles map[string][]byte) (*WorkflowIR, error) {
	if len(raw) > c.opts.MaxRawBytes {
		return nil, fmt.Errorf("workflow %q raw size %d bytes exceeds maximum %d bytes", sourcePath, len(raw), c.opts.MaxRawBytes)
	}

	compileCtx, cancel := context.WithTimeout(ctx, c.opts.CompileTimeout)
	defer cancel()

	type result struct {
		ir  *WorkflowIR
		err error
	}
	ch := make(chan result, 1)
	go func() {
		ir, err := c.compileSync(sourcePath, raw, libFiles)
		ch <- result{ir: ir, err: err}
	}()

	select {
	case <-compileCtx.Done():
		return nil, fmt.Errorf("workflow %q compilation timed out after %s: %w", sourcePath, c.opts.CompileTimeout, compileCtx.Err())
	case res := <-ch:
		return res.ir, res.err
	}
}

// CompileFS discovers and compiles every workflow file under .stravin/workflows/
// independently (strict 1-file = 1-workflow isolation). Shared helpers are loaded
// exclusively from .stravin/lib/*.cue.
func (c *Compiler) CompileFS(ctx context.Context, repoFS fs.FS) (map[string]*WorkflowIR, error) {
	libFiles, err := loadRepoLibFiles(repoFS, c.opts.MaxRawBytes)
	if err != nil {
		return nil, err
	}

	entries, err := fs.ReadDir(repoFS, WorkflowsDir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", WorkflowsDir, err)
	}

	results := make(map[string]*WorkflowIR)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(path.Ext(entry.Name()))
		if ext != ".yml" && ext != ".yaml" && ext != ".cue" {
			continue
		}
		relPath := path.Join(WorkflowsDir, entry.Name())
		raw, readErr := fs.ReadFile(repoFS, relPath)
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", relPath, readErr)
		}
		ir, compErr := c.CompileBytes(ctx, relPath, raw, libFiles)
		if compErr != nil {
			return nil, fmt.Errorf("compile %s: %w", relPath, compErr)
		}
		results[relPath] = ir
	}
	return results, nil
}

func loadRepoLibFiles(repoFS fs.FS, maxBytes int) (map[string][]byte, error) {
	entries, err := fs.ReadDir(repoFS, LibDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "file does not exist") {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", LibDir, err)
	}
	libs := make(map[string][]byte)
	for _, entry := range entries {
		if entry.IsDir() || strings.ToLower(path.Ext(entry.Name())) != ".cue" {
			continue
		}
		rel := path.Join(LibDir, entry.Name())
		raw, readErr := fs.ReadFile(repoFS, rel)
		if readErr != nil {
			return nil, fmt.Errorf("read %s: %w", rel, readErr)
		}
		if len(raw) > maxBytes {
			return nil, fmt.Errorf("lib file %q raw size %d exceeds maximum %d", rel, len(raw), maxBytes)
		}
		libs[entry.Name()] = raw
	}
	return libs, nil
}

func (c *Compiler) compileSync(sourcePath string, raw []byte, libFiles map[string][]byte) (*WorkflowIR, error) {
	ext := strings.ToLower(path.Ext(sourcePath))
	cueCtx := cuecontext.New()

	schemaRoot := cueCtx.CompileString(canonicalSchemaCUE)
	if err := schemaRoot.Err(); err != nil {
		return nil, fmt.Errorf("compile canonical #Workflow schema: %w", err)
	}
	schemaDef := schemaRoot.LookupPath(cue.ParsePath("#Workflow"))
	if err := schemaDef.Err(); err != nil {
		return nil, fmt.Errorf("lookup #Workflow schema: %w", err)
	}

	var docVal cue.Value
	switch ext {
	case ".yml", ".yaml":
		normJSON, err := parseAndValidateYAML12(raw, c.opts.MaxYAMLAlias, c.opts.MaxYAMLNodes)
		if err != nil {
			return nil, err
		}
		docVal = cueCtx.CompileBytes(normJSON, cue.Filename(sourcePath))
		if err := docVal.Err(); err != nil {
			return nil, fmt.Errorf("compile normalized yaml into cue: %w", err)
		}
	case ".cue":
		val, err := compileHermeticCUE(cueCtx, sourcePath, raw, libFiles)
		if err != nil {
			return nil, err
		}
		docVal = val
	default:
		return nil, fmt.Errorf("unsupported workflow file extension %q (expected .yml, .yaml, or .cue)", ext)
	}

	unified := schemaDef.Unify(docVal)
	if err := unified.Validate(cue.Concrete(true)); err != nil {
		return nil, fmt.Errorf("schema validation failed: %w", err)
	}

	ir, err := decodeWorkflowIR(sourcePath, unified)
	if err != nil {
		return nil, err
	}

	if err := validateWorkflowSecurity(ir, c.opts.MaxIRBytes, c.opts.MaxMatrixJobs); err != nil {
		return nil, err
	}
	return ir, nil
}

// compileHermeticCUE parses and evaluates a single .cue workflow file in complete isolation,
// blocking tool/* and external/out-of-repo imports while permitting repo-local .stravin/lib/*.cue.
func compileHermeticCUE(cueCtx *cue.Context, sourcePath string, raw []byte, libFiles map[string][]byte) (cue.Value, error) {
	parsed, err := parser.ParseFile(sourcePath, raw)
	if err != nil {
		return cue.Value{}, fmt.Errorf("parse cue %q: %w", sourcePath, err)
	}
	usesLocalLib, err := validateCUEImports(sourcePath, parsed)
	if err != nil {
		return cue.Value{}, err
	}

	if !usesLocalLib {
		val := cueCtx.BuildFile(parsed)
		if err := val.Err(); err != nil {
			return cue.Value{}, fmt.Errorf("evaluate cue %q: %w", sourcePath, err)
		}
		return val, nil
	}

	// Build a pure in-memory overlay containing ONLY cue.mod, .stravin/lib/*.cue, and this single workflow file.
	const virtualRoot = "/stravin-virtual-repo"
	overlay := map[string]load.Source{
		path.Join(virtualRoot, "cue.mod", "module.cue"): load.FromString("module: \"stravin.local\"\nlanguage: {\n\tversion: \"v0.18.0\"\n}\n"),
		path.Join(virtualRoot, "workflow.cue"):          load.FromBytes(raw),
	}

	if len(libFiles) == 0 {
		return cue.Value{}, fmt.Errorf("workflow %q imports %q but no .stravin/lib/*.cue files were provided", sourcePath, LocalLibImportPath)
	}
	for name, content := range libFiles {
		libParsed, parseErr := parser.ParseFile(name, content)
		if parseErr != nil {
			return cue.Value{}, fmt.Errorf("parse lib %q: %w", name, parseErr)
		}
		if _, impErr := validateCUEImports(name, libParsed); impErr != nil {
			return cue.Value{}, impErr
		}
		overlay[path.Join(virtualRoot, "lib", path.Base(name))] = load.FromBytes(content)
	}

	cfg := &load.Config{
		Dir:        virtualRoot,
		ModuleRoot: virtualRoot,
		Overlay:    overlay,
		DataFiles:  false,
	}
	insts := load.Instances([]string{"./workflow.cue"}, cfg)
	if len(insts) != 1 {
		return cue.Value{}, fmt.Errorf("expected 1 cue instance for %q, got %d", sourcePath, len(insts))
	}
	if insts[0].Err != nil {
		return cue.Value{}, fmt.Errorf("load cue instance %q: %w", sourcePath, insts[0].Err)
	}
	val := cueCtx.BuildInstance(insts[0])
	if err := val.Err(); err != nil {
		return cue.Value{}, fmt.Errorf("build cue instance %q: %w", sourcePath, err)
	}
	return val, nil
}

func validateCUEImports(filePath string, f *ast.File) (bool, error) {
	usesLocalLib := false
	for imp := range f.ImportSpecs() {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return false, fmt.Errorf("invalid import path in %q: %w", filePath, err)
		}
		if strings.HasPrefix(impPath, "tool/") || impPath == "tool" {
			return false, fmt.Errorf("forbidden CUE tool import %q in %q: hermetic evaluation forbids tool/* packages", impPath, filePath)
		}
		if impPath == LocalLibImportPath {
			usesLocalLib = true
			continue
		}
		if _, ok := allowedStdlibCUEImports[impPath]; !ok {
			return false, fmt.Errorf("forbidden external or non-hermetic CUE import %q in %q", impPath, filePath)
		}
	}
	return usesLocalLib, nil
}

func decodeWorkflowIR(sourcePath string, val cue.Value) (*WorkflowIR, error) {
	var rawDoc map[string]any
	if err := val.Decode(&rawDoc); err != nil {
		return nil, fmt.Errorf("decode workflow document: %w", err)
	}

	ir := &WorkflowIR{
		SchemaVersion: SchemaVersion,
		SourcePath:    sourcePath,
		Name:          asString(rawDoc["name"]),
		Env:           asStringMap(rawDoc["env"]),
	}

	triggers, wfCall, err := decodeTriggers(rawDoc["on"])
	if err != nil {
		return nil, err
	}
	ir.Triggers = triggers
	ir.WorkflowCall = wfCall

	jobsRaw, ok := rawDoc["jobs"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("workflow %q missing jobs map", ir.Name)
	}
	jobKeys := make([]string, 0, len(jobsRaw))
	for k := range jobsRaw {
		jobKeys = append(jobKeys, k)
	}
	sort.Strings(jobKeys)

	for _, id := range jobKeys {
		jMap, ok := jobsRaw[id].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("job %q must be an object", id)
		}
		jobIR, err := decodeJobIR(id, jMap)
		if err != nil {
			return nil, err
		}
		ir.Jobs = append(ir.Jobs, jobIR)
	}
	return ir, nil
}

func decodeTriggers(raw any) ([]TriggerIR, *WorkflowCallIR, error) {
	switch t := raw.(type) {
	case string:
		return []TriggerIR{{Event: t}}, nil, nil
	case []any:
		out := make([]TriggerIR, 0, len(t))
		for _, item := range t {
			out = append(out, TriggerIR{Event: asString(item)})
		}
		return out, nil, nil
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		var triggers []TriggerIR
		var wfCall *WorkflowCallIR
		for _, k := range keys {
			v := t[k]
			if k == "workflow_call" {
				wfCall = decodeWorkflowCallTrigger(v)
				triggers = append(triggers, TriggerIR{Event: "workflow_call"})
				continue
			}
			tr := TriggerIR{Event: k}
			switch cfg := v.(type) {
			case map[string]any:
				tr.Branches = asStringSlice(cfg["branches"])
				tr.Paths = asStringSlice(cfg["paths"])
				tr.Types = asStringSlice(cfg["types"])
			case []any:
				for _, item := range cfg {
					if m, ok := item.(map[string]any); ok {
						if cron := asString(m["cron"]); cron != "" {
							tr.CronSchedules = append(tr.CronSchedules, cron)
						}
					}
				}
			}
			triggers = append(triggers, tr)
		}
		return triggers, wfCall, nil
	default:
		return nil, nil, fmt.Errorf("invalid trigger specification")
	}
}

func decodeWorkflowCallTrigger(raw any) *WorkflowCallIR {
	wc := &WorkflowCallIR{ExecutionWave: 4}
	m, ok := raw.(map[string]any)
	if !ok {
		return wc
	}
	if inputs, ok := m["inputs"].(map[string]any); ok {
		wc.Inputs = make(map[string]WorkflowCallInput, len(inputs))
		for k, v := range inputs {
			if im, ok := v.(map[string]any); ok {
				wc.Inputs[k] = WorkflowCallInput{
					Description: asString(im["description"]),
					Type:        asString(im["type"]),
					Required:    asBool(im["required"]),
					Default:     asString(im["default"]),
				}
			}
		}
	}
	if outputs, ok := m["outputs"].(map[string]any); ok {
		wc.Outputs = make(map[string]WorkflowCallOutput, len(outputs))
		for k, v := range outputs {
			if om, ok := v.(map[string]any); ok {
				wc.Outputs[k] = WorkflowCallOutput{
					Description: asString(om["description"]),
					Value:       asString(om["value"]),
				}
			}
		}
	}
	if secrets, ok := m["secrets"].(map[string]any); ok {
		wc.Secrets = make(map[string]WorkflowCallSecret, len(secrets))
		for k, v := range secrets {
			if sm, ok := v.(map[string]any); ok {
				wc.Secrets[k] = WorkflowCallSecret{
					Description: asString(sm["description"]),
					Required:    asBool(sm["required"]),
				}
			}
		}
	}
	return wc
}

func decodeJobIR(id string, m map[string]any) (JobIR, error) {
	job := JobIR{
		ID:             id,
		Name:           asString(m["name"]),
		Needs:          asStringOrSlice(m["needs"]),
		If:             asString(m["if"]),
		RunsOn:         asStringOrSlice(m["runs-on"]),
		RunnerPool:     asString(m["runner_pool"]),
		Env:            asStringMap(m["env"]),
		TimeoutMinutes: asInt(m["timeout-minutes"]),
	}

	if rawContainer, exists := m["container"]; exists && rawContainer != nil {
		switch c := rawContainer.(type) {
		case string:
			job.Container = c
		case map[string]any:
			job.Container = asString(c["image"])
		default:
			return JobIR{}, fmt.Errorf("job %q container must be an image string or object with image", id)
		}
		if strings.TrimSpace(job.Container) == "" {
			return JobIR{}, fmt.Errorf("job %q container image must not be empty", id)
		}
	}

	if strategy, ok := m["strategy"].(map[string]any); ok {
		job.Strategy = decodeStrategy(strategy)
	}

	if svcs, ok := m["services"].(map[string]any); ok {
		names := make([]string, 0, len(svcs))
		for k := range svcs {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			if sm, ok := svcs[name].(map[string]any); ok {
				job.Services = append(job.Services, ServiceContainerIR{
					Name:  name,
					Image: asString(sm["image"]),
					Env:   asStringMap(sm["env"]),
					Ports: asStringSlice(sm["ports"]),
				})
			}
		}
	}

	if uses := asString(m["uses"]); uses != "" {
		wcJob := &WorkflowCallJobIR{
			ExecutionWave: 4,
			Uses:          uses,
			With:          asScalarStringMap(m["with"]),
		}
		switch sec := m["secrets"].(type) {
		case string:
			if sec == "inherit" {
				wcJob.InheritSecrets = true
			}
		case map[string]any:
			wcJob.Secrets = asStringMap(sec)
		}
		job.WorkflowCall = wcJob
	}

	if stepsRaw, ok := m["steps"].([]any); ok {
		for idx, item := range stepsRaw {
			sm, ok := item.(map[string]any)
			if !ok {
				return JobIR{}, fmt.Errorf("job %q step %d must be an object", id, idx)
			}
			job.Steps = append(job.Steps, StepIR{
				ID:               asString(sm["id"]),
				Name:             asString(sm["name"]),
				If:               asString(sm["if"]),
				Uses:             asString(sm["uses"]),
				With:             asScalarStringMap(sm["with"]),
				Run:              asString(sm["run"]),
				Env:              asStringMap(sm["env"]),
				WorkingDirectory: asString(sm["working-directory"]),
				ContinueOnError:  asBool(sm["continue-on-error"]),
				TimeoutMinutes:   asInt(sm["timeout-minutes"]),
				Runtime:          StepRuntime(asString(sm["using"])),
			})
		}
	}

	return job, nil
}

func decodeStrategy(m map[string]any) *MatrixStrategyIR {
	ms := &MatrixStrategyIR{
		FailFast:    true,
		MaxParallel: asInt(m["max-parallel"]),
	}
	if ff, exists := m["fail-fast"]; exists {
		ms.FailFast = asBool(ff)
	}
	mat, ok := m["matrix"].(map[string]any)
	if !ok {
		return ms
	}
	ms.Dimensions = make(map[string][]string)
	for k, v := range mat {
		switch k {
		case "include":
			if arr, ok := v.([]any); ok {
				for _, item := range arr {
					if cm, ok := item.(map[string]any); ok {
						ms.Include = append(ms.Include, asScalarStringMap(cm))
					}
				}
			}
		case "exclude":
			if arr, ok := v.([]any); ok {
				for _, item := range arr {
					if cm, ok := item.(map[string]any); ok {
						ms.Exclude = append(ms.Exclude, asScalarStringMap(cm))
					}
				}
			}
		default:
			if arr, ok := v.([]any); ok {
				vals := make([]string, 0, len(arr))
				for _, elem := range arr {
					vals = append(vals, fmt.Sprint(elem))
				}
				ms.Dimensions[k] = vals
			}
		}
	}
	return ms
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func asStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		out = append(out, asString(item))
	}
	return out
}

func asStringOrSlice(v any) []string {
	switch x := v.(type) {
	case string:
		if x == "" {
			return nil
		}
		return []string{x}
	case []any:
		return asStringSlice(x)
	default:
		return nil
	}
}

func asStringMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		out[k] = asString(val)
	}
	return out
}

func asScalarStringMap(v any) map[string]string {
	return asStringMap(v)
}
