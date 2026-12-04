package index

import (
	"math"
	"regexp"
	"strings"
)

var (
	// Go symbols: func, method, type (struct/interface/alias), const.
	reGoFunc  = regexp.MustCompile(`^\s*func\s+(?:\([^)]+\)\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]+\])?\s*\(`)
	reGoType  = regexp.MustCompile(`^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s+(struct|interface|\S+)`)
	reGoConst = regexp.MustCompile(`^\s*const\s+([A-Za-z_][A-Za-z0-9_]*)\b`)

	// TypeScript / JavaScript symbols: function, class, interface, type, enum, exported const.
	reTSFunc      = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]+>)?\s*\(`)
	reTSClass     = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reTSInterface = regexp.MustCompile(`^\s*(?:export\s+)?interface\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reTSType      = regexp.MustCompile(`^\s*(?:export\s+)?type\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]+>)?\s*=`)
	reTSEnum      = regexp.MustCompile(`^\s*(?:export\s+)?(?:const\s+)?enum\s+([A-Za-z_$][A-Za-z0-9_$]*)\b`)
	reTSConst     = regexp.MustCompile(`^\s*(?:export\s+)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=`)

	// Python symbols: def, async def, class, module-level UPPER_CONST.
	rePyFunc  = regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	rePyClass = regexp.MustCompile(`^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	rePyConst = regexp.MustCompile(`^([A-Z][A-Z0-9_]{2,})\s*(?::[^=]+)?=`)

	// Rust symbols: fn, struct, enum, trait, type, const.
	reRsFunc   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\(`)
	reRsStruct = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reRsEnum   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reRsTrait  = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?trait\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reRsType   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	reRsConst  = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?const\s+([A-Za-z_][A-Za-z0-9_]*)\s*:`)
)

// ExtractSymbols parses lightweight symbol definitions (Go, TypeScript/JS, Python, Rust)
// with 0-based line and UTF-8 byte column coordinates (review-index.md Section 6).
func ExtractSymbols(filePath, language string, lines []string) []SymbolDefinition {
	switch language {
	case "go":
		return extractGoSymbols(filePath, lines)
	case "typescript", "javascript":
		return extractTSSymbols(filePath, language, lines)
	case "python":
		return extractPythonSymbols(filePath, lines)
	case "rust":
		return extractRustSymbols(filePath, lines)
	default:
		return nil
	}
}

func extractGoSymbols(filePath string, lines []string) []SymbolDefinition {
	var out []SymbolDefinition
	for i, line := range lines {
		var name, kind string
		switch {
		case reGoFunc.MatchString(line):
			m := reGoFunc.FindStringSubmatch(line)
			name = m[1]
			kind = "function"
			if strings.HasPrefix(strings.TrimSpace(line), "func (") {
				kind = "method"
			}
		case reGoType.MatchString(line):
			m := reGoType.FindStringSubmatch(line)
			name = m[1]
			switch m[2] {
			case "struct":
				kind = "struct"
			case "interface":
				kind = "interface"
			default:
				kind = "type"
			}
		case reGoConst.MatchString(line):
			m := reGoConst.FindStringSubmatch(line)
			name = m[1]
			kind = "const"
		default:
			continue
		}
		out = append(out, buildSymbol(filePath, "go", name, kind, lines, i, extractSlashDoc(lines, i)))
	}
	return out
}

func extractTSSymbols(filePath, language string, lines []string) []SymbolDefinition {
	var out []SymbolDefinition
	for i, line := range lines {
		var name, kind string
		switch {
		case reTSFunc.MatchString(line):
			name, kind = reTSFunc.FindStringSubmatch(line)[1], "function"
		case reTSClass.MatchString(line):
			name, kind = reTSClass.FindStringSubmatch(line)[1], "class"
		case reTSInterface.MatchString(line):
			name, kind = reTSInterface.FindStringSubmatch(line)[1], "interface"
		case reTSType.MatchString(line):
			name, kind = reTSType.FindStringSubmatch(line)[1], "type"
		case reTSEnum.MatchString(line):
			name, kind = reTSEnum.FindStringSubmatch(line)[1], "enum"
		case reTSConst.MatchString(line):
			name, kind = reTSConst.FindStringSubmatch(line)[1], "const"
		default:
			continue
		}
		doc := extractJSDoc(lines, i)
		if doc == "" {
			doc = extractSlashDoc(lines, i)
		}
		out = append(out, buildSymbol(filePath, language, name, kind, lines, i, doc))
	}
	return out
}

func extractPythonSymbols(filePath string, lines []string) []SymbolDefinition {
	var out []SymbolDefinition
	for i, line := range lines {
		var name, kind string
		switch {
		case rePyFunc.MatchString(line):
			name, kind = rePyFunc.FindStringSubmatch(line)[1], "function"
		case rePyClass.MatchString(line):
			name, kind = rePyClass.FindStringSubmatch(line)[1], "class"
		case rePyConst.MatchString(line):
			name, kind = rePyConst.FindStringSubmatch(line)[1], "const"
		default:
			continue
		}
		doc := extractPythonDoc(lines, i)
		out = append(out, buildSymbol(filePath, "python", name, kind, lines, i, doc))
	}
	return out
}

func extractRustSymbols(filePath string, lines []string) []SymbolDefinition {
	var out []SymbolDefinition
	for i, line := range lines {
		var name, kind string
		switch {
		case reRsFunc.MatchString(line):
			name, kind = reRsFunc.FindStringSubmatch(line)[1], "function"
		case reRsStruct.MatchString(line):
			name, kind = reRsStruct.FindStringSubmatch(line)[1], "struct"
		case reRsEnum.MatchString(line):
			name, kind = reRsEnum.FindStringSubmatch(line)[1], "enum"
		case reRsTrait.MatchString(line):
			name, kind = reRsTrait.FindStringSubmatch(line)[1], "trait"
		case reRsType.MatchString(line):
			name, kind = reRsType.FindStringSubmatch(line)[1], "type"
		case reRsConst.MatchString(line):
			name, kind = reRsConst.FindStringSubmatch(line)[1], "const"
		default:
			continue
		}
		out = append(out, buildSymbol(filePath, "rust", name, kind, lines, i, extractSlashDoc(lines, i)))
	}
	return out
}

func buildSymbol(filePath, language, name, kind string, lines []string, lineIdx int, doc string) SymbolDefinition {
	rawLine := lines[lineIdx]
	sig := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawLine), "{"))
	startCol := strings.Index(rawLine, name)
	if startCol < 0 {
		startCol = 0
	}
	endCol := startCol + len(name)
	return SymbolDefinition{
		Name:        name,
		Kind:        kind,
		Language:    language,
		Signature:   sig,
		Doc:         doc,
		Path:        filePath,
		StartLine:   uint32(lineIdx),
		StartCol:    uint32(startCol),
		EndLine:     uint32(lineIdx),
		EndCol:      uint32(endCol),
		PreviewLine: strings.TrimSpace(rawLine),
	}
}

func extractSlashDoc(lines []string, lineIdx int) string {
	var collected []string
	for i := lineIdx - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if after, ok := strings.CutPrefix(trimmed, "///"); ok {
			collected = append(collected, strings.TrimSpace(after))
			continue
		}
		if after, ok := strings.CutPrefix(trimmed, "//"); ok {
			collected = append(collected, strings.TrimSpace(after))
			continue
		}
		break
	}
	if len(collected) == 0 {
		return ""
	}
	for l, r := 0, len(collected)-1; l < r; l, r = l+1, r-1 {
		collected[l], collected[r] = collected[r], collected[l]
	}
	return strings.Join(collected, "\n")
}

func extractJSDoc(lines []string, lineIdx int) string {
	if lineIdx <= 0 {
		return ""
	}
	end := lineIdx - 1
	trimmedEnd := strings.TrimSpace(lines[end])
	if !strings.HasSuffix(trimmedEnd, "*/") {
		return ""
	}
	start := end
	for start >= 0 {
		if strings.HasPrefix(strings.TrimSpace(lines[start]), "/*") {
			break
		}
		start--
	}
	if start < 0 {
		return ""
	}
	var parts []string
	for i := start; i <= end; i++ {
		s := strings.TrimSpace(lines[i])
		s = strings.TrimPrefix(s, "/**")
		s = strings.TrimPrefix(s, "/*")
		s = strings.TrimSuffix(s, "*/")
		s = strings.TrimPrefix(s, "*")
		s = strings.TrimSpace(s)
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func extractPythonDoc(lines []string, lineIdx int) string {
	// Check inline docstring on the next line first.
	if lineIdx+1 < len(lines) {
		next := strings.TrimSpace(lines[lineIdx+1])
		for _, quote := range []string{`"""`, `'''`} {
			if after, ok := strings.CutPrefix(next, quote); ok {
				if body, closed := strings.CutSuffix(after, quote); closed {
					return strings.TrimSpace(body)
				}
				return strings.TrimSpace(after)
			}
		}
	}
	// Fallback to preceding # comments.
	var collected []string
	for i := lineIdx - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if after, ok := strings.CutPrefix(trimmed, "#"); ok {
			collected = append(collected, strings.TrimSpace(after))
			continue
		}
		break
	}
	for l, r := 0, len(collected)-1; l < r; l, r = l+1, r-1 {
		collected[l], collected[r] = collected[r], collected[l]
	}
	return strings.Join(collected, "\n")
}

// identifierAtByteCol extracts the identifier token covering 0-based UTF-8 byte offset col in line.
func identifierAtByteCol(line string, col uint32) string {
	if len(line) == 0 {
		return ""
	}
	var idx int
	if col > math.MaxInt32 {
		idx = len(line) - 1
	} else {
		idx = int(col)
		if idx >= len(line) {
			idx = len(line) - 1
		}
	}
	if !isIdentByte(line[idx]) {
		// Allow cursor positioned immediately after an identifier.
		if idx > 0 && isIdentByte(line[idx-1]) {
			idx--
		} else {
			return ""
		}
	}
	start := idx
	for start > 0 && isIdentByte(line[start-1]) {
		start--
	}
	end := idx + 1
	for end < len(line) && isIdentByte(line[end]) {
		end++
	}
	return line[start:end]
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '$'
}
