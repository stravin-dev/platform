// Package runner implements the static Go stravin-runner agent (CGO_ENABLED=0):
// file-based step commands (STRAVIN_OUTPUT, STRAVIN_ENV with deny-list, STRAVIN_PATH, STRAVIN_STATE),
// pluggable StepRuntime tiers (composite, digest-pinned oci, sandboxed wasm),
// Phase 1 pull-lease/heartbeat/cancel-poll worker, and stravin-runner local loopback server.
package runner

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// deniedEnvKeys blocks sensitive loader, runtime, and runner-control variables from
// being mutated via STRAVIN_ENV (ADR-0005 & run-artifacts-cache.md Section 4.1).
var deniedEnvKeys = map[string]struct{}{
	"LD_PRELOAD":            {},
	"LD_LIBRARY_PATH":       {},
	"DYLD_INSERT_LIBRARIES": {},
	"DYLD_LIBRARY_PATH":     {},
	"NODE_OPTIONS":          {},
	"PYTHONSTARTUP":         {},
	"PYTHONPATH":            {},
	"PERL5OPT":              {},
	"RUBYOPT":               {},
	"BASH_ENV":              {},
	"ENV":                   {},
	"STRAVIN_RUNTIME_TOKEN": {},
	"STRAVIN_RUNTIME_URL":   {},
	"STRAVIN_CACHE_URL":     {},
	"STRAVIN_OUTPUT":        {},
	"STRAVIN_ENV":           {},
	"STRAVIN_PATH":          {},
	"STRAVIN_STATE":         {},
}

// IsDeniedEnvKey reports whether key is blocked from mutation via STRAVIN_ENV.
func IsDeniedEnvKey(key string) bool {
	_, blocked := deniedEnvKeys[strings.ToUpper(strings.TrimSpace(key))]
	return blocked
}

// CommandFiles holds per-step temporary file paths for file-based step commands.
type CommandFiles struct {
	Dir    string
	Output string
	Env    string
	Path   string
	State  string
}

// NewCommandFiles creates a temporary directory with empty STRAVIN_* command files.
func NewCommandFiles() (*CommandFiles, error) {
	dir, err := os.MkdirTemp("", "stravin-step-*")
	if err != nil {
		return nil, fmt.Errorf("create step command dir: %w", err)
	}
	cf := &CommandFiles{
		Dir:    dir,
		Output: filepath.Join(dir, "output"),
		Env:    filepath.Join(dir, "env"),
		Path:   filepath.Join(dir, "path"),
		State:  filepath.Join(dir, "state"),
	}
	for _, p := range []string{cf.Output, cf.Env, cf.Path, cf.State} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			_ = os.RemoveAll(dir)
			return nil, fmt.Errorf("init command file %s: %w", p, err)
		}
	}
	return cf, nil
}

// Cleanup removes the temporary directory and all command files.
func (cf *CommandFiles) Cleanup() {
	if cf != nil && cf.Dir != "" {
		_ = os.RemoveAll(cf.Dir)
	}
}

// EnvVars returns the STRAVIN_* environment bindings for a step process.
func (cf *CommandFiles) EnvVars() map[string]string {
	return map[string]string{
		"STRAVIN_OUTPUT": cf.Output,
		"STRAVIN_ENV":    cf.Env,
		"STRAVIN_PATH":   cf.Path,
		"STRAVIN_STATE":  cf.State,
	}
}

// ParseKeyValueFile parses KEY=VALUE and KEY<<DELIMITER multiline entries from path.
func ParseKeyValueFile(path string) (map[string]string, error) {
	f, err := os.Open(path) //#nosec G304 -- temp file created by runner
	if err != nil {
		return nil, fmt.Errorf("open command file: %w", err)
	}
	defer func() { _ = f.Close() }()

	res := make(map[string]string)
	scanner := bufio.NewScanner(f)
	// Allow values up to 1 MiB.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if key, delim, ok := strings.Cut(line, "<<"); ok && strings.TrimSpace(key) != "" && delim != "" {
			var lines []string
			for scanner.Scan() {
				next := scanner.Text()
				if next == delim {
					break
				}
				lines = append(lines, next)
			}
			res[strings.TrimSpace(key)] = strings.Join(lines, "\n")
			continue
		}
		if key, val, ok := strings.Cut(line, "="); ok && strings.TrimSpace(key) != "" {
			res[strings.TrimSpace(key)] = val
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan command file: %w", err)
	}
	return res, nil
}

// ParseEnvFile parses STRAVIN_ENV and splits entries into accepted values and denied keys.
func ParseEnvFile(path string) (accepted map[string]string, denied []string, err error) {
	raw, err := ParseKeyValueFile(path)
	if err != nil {
		return nil, nil, err
	}
	accepted = make(map[string]string, len(raw))
	for k, v := range raw {
		if IsDeniedEnvKey(k) {
			denied = append(denied, k)
			continue
		}
		accepted[k] = v
	}
	return accepted, denied, nil
}

// ParsePathFile parses newline-delimited directory paths from STRAVIN_PATH.
func ParsePathFile(path string) ([]string, error) {
	data, err := os.ReadFile(path) //#nosec G304 -- temp file created by runner
	if err != nil {
		return nil, fmt.Errorf("read path file: %w", err)
	}
	var dirs []string
	for _, line := range strings.Split(string(data), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			dirs = append(dirs, trimmed)
		}
	}
	return dirs, nil
}

// MaskSecrets replaces non-empty secret values with "***" before streaming logs.
func MaskSecrets(text string, secrets []string) string {
	out := text
	for _, s := range secrets {
		if len(s) >= 4 {
			out = strings.ReplaceAll(out, s, "***")
		}
	}
	return out
}
