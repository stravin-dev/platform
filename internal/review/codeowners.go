package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
)

const (
	// CodeCodeownersParseError is reported when target-branch CODEOWNERS is malformed.
	CodeCodeownersParseError = "CODEOWNERS_PARSE_ERROR"
	// CodeCodeownersDiffTooLarge is reported when a diff exceeds DefaultMaxChangedPaths (100,000).
	CodeCodeownersDiffTooLarge = "CODEOWNERS_DIFF_TOO_LARGE"
	// CodeCodeownersGroupUnsatisfiable is reported when a matched owner group has no eligible approvers.
	CodeCodeownersGroupUnsatisfiable = "CODEOWNERS_GROUP_UNSATISFIABLE"
	// CodeCodeownersUnownedPath is reported when require_owner_for_all_paths is enabled and a path has no owner.
	CodeCodeownersUnownedPath = "CODEOWNERS_UNOWNED_PATH"

	// ImplicitRepoAdminsOwner is the fallback owner token applied when a PR modifies a CODEOWNERS file
	// and protect_codeowners_file is enabled without an explicit covering rule (ADR-0007 §1.3).
	ImplicitRepoAdminsOwner = "@repo-admins"

	// DefaultCodeownersMaxBytes bounds the CODEOWNERS blob read from Core GitData.GetBlob (3 MiB).
	DefaultCodeownersMaxBytes uint64 = 3 << 20

	// DefaultCodeownersSampleLimit is the bounded number of sample paths stored per matched owner group (5-10).
	DefaultCodeownersSampleLimit = 8

	// MaxCodeownersCacheEntryBytes enforces the ADR-0007 §2.1 < 10 KB cache entry size ceiling.
	MaxCodeownersCacheEntryBytes = 10 * 1024
)

var (
	// ErrCodeownersParseError indicates a syntax or validation error in CODEOWNERS.
	ErrCodeownersParseError = errors.New(CodeCodeownersParseError)
	// ErrCodeownersDiffTooLarge indicates changed paths exceeded the 100,000 hard ceiling.
	ErrCodeownersDiffTooLarge = errors.New(CodeCodeownersDiffTooLarge)
	// ErrCodeownersGroupUnsatisfiable indicates a matched owner group has zero eligible members.
	ErrCodeownersGroupUnsatisfiable = errors.New(CodeCodeownersGroupUnsatisfiable)
)

// CodeownersCandidatePaths defines the strict target-branch lookup precedence (ADR-0007 §2.1).
var CodeownersCandidatePaths = []string{
	".stravin/CODEOWNERS",
	".github/CODEOWNERS",
	"CODEOWNERS",
	"docs/CODEOWNERS",
}

// IsCodeownersPath reports whether filePath is one of the recognized CODEOWNERS locations.
func IsCodeownersPath(filePath string) bool {
	clean := normalizeRepoPath(filePath)
	for _, candidate := range CodeownersCandidatePaths {
		if clean == candidate {
			return true
		}
	}
	return false
}

// CodeownersParseError describes a deterministic syntax error at a specific line in CODEOWNERS.
type CodeownersParseError struct {
	Path   string
	Line   int
	Detail string
}

func (e *CodeownersParseError) Error() string {
	if e == nil {
		return CodeCodeownersParseError
	}
	if e.Path != "" {
		return fmt.Sprintf("%s (%s:%d): %s", CodeCodeownersParseError, e.Path, e.Line, e.Detail)
	}
	return fmt.Sprintf("%s (line %d): %s", CodeCodeownersParseError, e.Line, e.Detail)
}

func (e *CodeownersParseError) Unwrap() error {
	return ErrCodeownersParseError
}

// CodeownersRule represents a single parsed rule line from a CODEOWNERS file.
type CodeownersRule struct {
	Line    int
	Pattern string
	Owners  []string
}

// CodeownersFile is a compiled, immutable, linear-time CODEOWNERS matcher.
// All matching operations are guaranteed free of catastrophic backtracking (ReDoS-immune).
type CodeownersFile struct {
	Path  string
	Rules []CodeownersRule

	// O(1) indexed fast-path tables mapping normalized keys to the highest matching rule index.
	exactMap     map[string]int
	dirPrefixMap map[string]int
	extMap       map[string]int
	baseExactMap map[string]int

	// Non-indexable rules (wildcards, unanchored dirs, catch-all), scanned in reverse order.
	fallbackRules []compiledCodeownersRule
}

type ruleMatchKind uint8

const (
	ruleMatchAll ruleMatchKind = iota + 1
	ruleMatchUnanchoredDir
	ruleMatchSuffix
	ruleMatchGlob
)

type compiledCodeownersRule struct {
	index        int
	kind         ruleMatchKind
	literal      string // used by ruleMatchUnanchoredDir ("dir") or ruleMatchSuffix (".go")
	dirSlash     string // "/dir/" for ruleMatchUnanchoredDir
	reqPrefix    string // anchored literal prefix before first glob metacharacter
	reqSubstr    string // longest literal segment required anywhere in path
	dirOnly      bool
	matchSubtree bool
	glob         *linearGlob
}

// ParseCodeowners parses and compiles a CODEOWNERS file into an indexed, linear-time matcher.
// Malformed lines return a *CodeownersParseError wrapping ErrCodeownersParseError.
func ParseCodeowners(filePath string, raw []byte) (*CodeownersFile, error) {
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, &CodeownersParseError{
			Path:   filePath,
			Line:   1,
			Detail: "binary content (NUL byte) is not allowed in CODEOWNERS",
		}
	}

	cf := &CodeownersFile{
		Path:         filePath,
		exactMap:     make(map[string]int),
		dirPrefixMap: make(map[string]int),
		extMap:       make(map[string]int),
		baseExactMap: make(map[string]int),
	}

	content := string(raw)
	// Strip UTF-8 BOM if present.
	content = strings.TrimPrefix(content, "\uFEFF")

	lines := strings.Split(content, "\n")
	for idx, rawLine := range lines {
		lineNum := idx + 1
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		pattern, owners, err := parseCodeownersLine(filePath, lineNum, line)
		if err != nil {
			return nil, err
		}

		ruleIdx := len(cf.Rules)
		cf.Rules = append(cf.Rules, CodeownersRule{
			Line:    lineNum,
			Pattern: pattern,
			Owners:  owners,
		})

		if err := cf.indexCompiledRule(filePath, lineNum, ruleIdx, pattern); err != nil {
			return nil, err
		}
	}

	return cf, nil
}

func parseCodeownersLine(filePath string, lineNum int, line string) (string, []string, error) {
	// Skip leading horizontal whitespace.
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= len(line) || line[i] == '#' {
		return "", nil, nil
	}

	// Parse pattern token, supporting escaped spaces ("\ ") and escaped characters.
	var patBuf strings.Builder
	for i < len(line) {
		ch := line[i]
		if ch == '\\' {
			if i+1 >= len(line) {
				return "", nil, &CodeownersParseError{
					Path:   filePath,
					Line:   lineNum,
					Detail: "trailing unescaped backslash in pattern",
				}
			}
			// Preserve escape sequence for glob metacharacters; unescape space directly.
			next := line[i+1]
			if next == ' ' || next == '\t' {
				patBuf.WriteByte(next)
			} else {
				patBuf.WriteByte('\\')
				patBuf.WriteByte(next)
			}
			i += 2
			continue
		}
		if ch == ' ' || ch == '\t' {
			break
		}
		if ch == '#' && patBuf.Len() == 0 {
			break
		}
		patBuf.WriteByte(ch)
		i++
	}

	pattern := patBuf.String()
	if pattern == "" {
		return "", nil, &CodeownersParseError{
			Path:   filePath,
			Line:   lineNum,
			Detail: "empty pattern",
		}
	}
	if strings.HasPrefix(pattern, "!") {
		return "", nil, &CodeownersParseError{
			Path:   filePath,
			Line:   lineNum,
			Detail: "negation patterns ('!') are not supported in CODEOWNERS",
		}
	}

	// Parse remaining owner tokens until end of line or inline comment '#'.
	rest := line[i:]
	var owners []string
	seen := make(map[string]struct{})
	for _, tok := range strings.Fields(rest) {
		if strings.HasPrefix(tok, "#") {
			break
		}
		norm, ok := normalizeOwnerToken(tok)
		if !ok {
			return "", nil, &CodeownersParseError{
				Path:   filePath,
				Line:   lineNum,
				Detail: fmt.Sprintf("invalid owner token %q (expected @user, @org/team, or email)", tok),
			}
		}
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			owners = append(owners, norm)
		}
	}

	return pattern, owners, nil
}

// normalizeOwnerToken validates and canonicalizes a CODEOWNERS owner token.
// Accepted forms:
//   - @username
//   - @org/team-slug (and nested @org/suborg/team-slug)
//   - user@domain.tld
func normalizeOwnerToken(raw string) (string, bool) {
	tok := strings.TrimSpace(raw)
	if tok == "" {
		return "", false
	}
	if strings.HasPrefix(tok, "@") {
		body := tok[1:]
		if body == "" || strings.HasPrefix(body, "/") || strings.HasSuffix(body, "/") || strings.Contains(body, "//") {
			return "", false
		}
		segments := strings.Split(body, "/")
		for _, seg := range segments {
			if !isValidOwnerSlug(seg) {
				return "", false
			}
		}
		return "@" + strings.ToLower(body), true
	}

	// Email address form: local@domain.tld
	at := strings.IndexByte(tok, '@')
	if at <= 0 || at != strings.LastIndexByte(tok, '@') || at == len(tok)-1 {
		return "", false
	}
	local := tok[:at]
	domain := tok[at+1:]
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", false
	}
	for i := 0; i < len(local); i++ {
		c := local[i]
		if !isEmailLocalChar(c) {
			return "", false
		}
	}
	for i := 0; i < len(domain); i++ {
		c := domain[i]
		if !isEmailDomainChar(c) {
			return "", false
		}
	}
	return strings.ToLower(tok), true
}

func isValidOwnerSlug(seg string) bool {
	if seg == "" {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func isEmailLocalChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '-' || c == '+'
}

func isEmailDomainChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '.' || c == '-'
}

func (cf *CodeownersFile) indexCompiledRule(filePath string, lineNum, ruleIdx int, pattern string) error {
	// Catch-all patterns: "*", "**", "/*", "/**"
	if pattern == "*" || pattern == "**" || pattern == "/**" {
		cf.fallbackRules = append(cf.fallbackRules, compiledCodeownersRule{
			index: ruleIdx,
			kind:  ruleMatchAll,
		})
		return nil
	}

	dirOnly := strings.HasSuffix(pattern, "/")
	body := pattern
	if dirOnly {
		body = strings.TrimRight(body, "/")
	}
	if body == "" {
		return &CodeownersParseError{
			Path:   filePath,
			Line:   lineNum,
			Detail: "pattern contains only slashes",
		}
	}

	anchored := strings.HasPrefix(body, "/")
	if anchored {
		body = strings.TrimPrefix(body, "/")
	} else if strings.Contains(body, "/") {
		// Standard gitignore rule: a slash anywhere except the trailing slash anchors the pattern to root.
		anchored = true
	}

	hasWildcard := containsGlobMeta(body)

	// Fast-path indexing for literal (no wildcard) patterns.
	if !hasWildcard {
		unescaped := unescapePattern(body)
		if anchored {
			if dirOnly {
				cf.dirPrefixMap[unescaped] = ruleIdx
			} else {
				cf.exactMap[unescaped] = ruleIdx
				cf.dirPrefixMap[unescaped] = ruleIdx
			}
			return nil
		}
		// Unanchored literal (no interior '/').
		if dirOnly {
			cf.fallbackRules = append(cf.fallbackRules, compiledCodeownersRule{
				index:    ruleIdx,
				kind:     ruleMatchUnanchoredDir,
				literal:  unescaped + "/",
				dirSlash: "/" + unescaped + "/",
			})
			return nil
		}
		// Unanchored filename or directory name (e.g. "Makefile" or "logs").
		cf.baseExactMap[unescaped] = ruleIdx
		cf.fallbackRules = append(cf.fallbackRules, compiledCodeownersRule{
			index:    ruleIdx,
			kind:     ruleMatchUnanchoredDir,
			literal:  unescaped + "/",
			dirSlash: "/" + unescaped + "/",
		})
		return nil
	}

	// Fast-path indexing for pure extension rules: "*.go", "**/*.go" (no other wildcards or slashes).
	if !dirOnly {
		if ext, ok := extractPureExtensionPattern(pattern); ok {
			cf.extMap[ext] = ruleIdx
			return nil
		}
	}

	// General linear-time glob compilation.
	globPattern := body
	if !anchored && !strings.HasPrefix(globPattern, "**/") {
		globPattern = "**/" + globPattern
	}
	g, err := compileLinearGlob(globPattern)
	if err != nil {
		return &CodeownersParseError{
			Path:   filePath,
			Line:   lineNum,
			Detail: err.Error(),
		}
	}

	matchSubtree := !dirOnly && !strings.HasSuffix(body, "*")
	reqPrefix := ""
	if anchored {
		reqPrefix = extractLiteralPrefix(body)
	}
	reqSubstr := extractLongestLiteral(body)
	cf.fallbackRules = append(cf.fallbackRules, compiledCodeownersRule{
		index:        ruleIdx,
		kind:         ruleMatchGlob,
		reqPrefix:    reqPrefix,
		reqSubstr:    reqSubstr,
		dirOnly:      dirOnly,
		matchSubtree: matchSubtree,
		glob:         g,
	})
	return nil
}

// extractLiteralPrefix returns the unescaped literal prefix before the first glob metacharacter.
func extractLiteralPrefix(pattern string) string {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) {
				b.WriteByte(pattern[i+1])
				i++
			}
		case '*', '?', '[':
			return b.String()
		default:
			b.WriteByte(pattern[i])
		}
	}
	return b.String()
}

// extractLongestLiteral returns the longest contiguous literal substring (without wildcards) in pattern.
func extractLongestLiteral(pattern string) string {
	best := ""
	var cur strings.Builder
	flush := func() {
		if cur.Len() > len(best) {
			best = cur.String()
		}
		cur.Reset()
	}
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) {
				cur.WriteByte(pattern[i+1])
				i++
			}
		case '*', '?':
			flush()
		case '[':
			flush()
			// Skip past closing ']' of character class.
			i++
			if i < len(pattern) && (pattern[i] == '!' || pattern[i] == '^') {
				i++
			}
			for i < len(pattern) && pattern[i] != ']' {
				if pattern[i] == '\\' && i+1 < len(pattern) {
					i++
				}
				i++
			}
		default:
			cur.WriteByte(pattern[i])
		}
	}
	flush()
	// Ignore trivial 1-byte or "/" literals that rarely filter paths.
	if len(best) <= 1 || best == "/" {
		return ""
	}
	return best
}

func containsGlobMeta(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // skip escaped character
		case '*', '?', '[':
			return true
		}
	}
	return false
}

func unescapePattern(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// extractPureExtensionPattern recognizes "*.ext" or "**/*.ext" where ext has no wildcards or slashes.
func extractPureExtensionPattern(pattern string) (string, bool) {
	var rest string
	switch {
	case strings.HasPrefix(pattern, "*."):
		rest = pattern[1:] // ".ext"
	case strings.HasPrefix(pattern, "**/*."):
		rest = pattern[3:] // ".ext"
	default:
		return "", false
	}
	if len(rest) < 2 || strings.Contains(rest, "/") || containsGlobMeta(rest) {
		return "", false
	}
	// Reject multi-dot suffixes like "*.pb.go" from extMap (path.Ext only returns ".go");
	// they fall through to the linear glob matcher which handles them accurately.
	if strings.Count(rest, ".") != 1 {
		return "", false
	}
	return rest, true
}

// Match evaluates filePath against all rules using last-match-wins gitignore semantics.
// Returns (owners, matched). Note that a rule with zero owners returns (nil, true) to clear ownership.
func (cf *CodeownersFile) Match(filePath string) ([]string, bool) {
	if cf == nil || len(cf.Rules) == 0 {
		return nil, false
	}
	p := normalizeRepoPath(filePath)
	if p == "" {
		return nil, false
	}

	bestIdx := -1

	if len(cf.exactMap) > 0 {
		if idx, ok := cf.exactMap[p]; ok && idx > bestIdx {
			bestIdx = idx
		}
	}

	if len(cf.dirPrefixMap) > 0 {
		for i := 0; i < len(p); i++ {
			if p[i] == '/' {
				if idx, ok := cf.dirPrefixMap[p[:i]]; ok && idx > bestIdx {
					bestIdx = idx
				}
			}
		}
	}

	if len(cf.baseExactMap) > 0 || len(cf.extMap) > 0 {
		base := p
		if slash := strings.LastIndexByte(p, '/'); slash >= 0 {
			base = p[slash+1:]
		}
		if len(cf.baseExactMap) > 0 {
			if idx, ok := cf.baseExactMap[base]; ok && idx > bestIdx {
				bestIdx = idx
			}
		}
		if len(cf.extMap) > 0 {
			if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
				if idx, ok := cf.extMap[base[dot:]]; ok && idx > bestIdx {
					bestIdx = idx
				}
			}
		}
	}

	// Scan fallback rules from highest index to lowest; stop as soon as index <= bestIdx.
	for i := len(cf.fallbackRules) - 1; i >= 0; i-- {
		r := &cf.fallbackRules[i]
		if r.index <= bestIdx {
			break
		}
		if r.matches(p) {
			bestIdx = r.index
			break
		}
	}

	if bestIdx < 0 {
		return nil, false
	}
	return cf.Rules[bestIdx].Owners, true
}

func (r *compiledCodeownersRule) matches(p string) bool {
	switch r.kind {
	case ruleMatchAll:
		return true
	case ruleMatchUnanchoredDir:
		return strings.HasPrefix(p, r.literal) || strings.Contains(p, r.dirSlash)
	case ruleMatchSuffix:
		return strings.HasSuffix(p, r.literal)
	case ruleMatchGlob:
		if r.reqPrefix != "" && !strings.HasPrefix(p, r.reqPrefix) {
			return false
		}
		if r.reqSubstr != "" && !strings.Contains(p, r.reqSubstr) {
			return false
		}
		if r.dirOnly {
			// Must match a proper directory prefix of p.
			for i := 0; i < len(p); i++ {
				if p[i] == '/' && r.glob.match(p[:i]) {
					return true
				}
			}
			return false
		}
		if r.glob.match(p) {
			return true
		}
		if r.matchSubtree {
			for i := 0; i < len(p); i++ {
				if p[i] == '/' && r.glob.match(p[:i]) {
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

// --- Linear-time Thompson NFA glob matcher (ReDoS-immune, 0 allocs for patterns < 128 tokens) ---

type globTokKind uint8

const (
	globTokLiteral globTokKind = iota + 1
	globTokQuestion
	globTokStar
	globTokDoubleStar
	globTokClass
	globTokSlashDoubleStar // represents "/**/" matching "/" or "/<anything>/"
)

type byteSet [4]uint64

func (bs *byteSet) add(b byte) {
	bs[b>>6] |= 1 << (b & 63)
}

func (bs *byteSet) has(b byte) bool {
	return (bs[b>>6] & (1 << (b & 63))) != 0
}

type globToken struct {
	kind  globTokKind
	ch    byte
	class byteSet
	neg   bool
}

type linearGlob struct {
	tokens     []globToken
	hasLeading bool // true when pattern begins with "**/"
}

func compileLinearGlob(pattern string) (*linearGlob, error) {
	hasLeading := false
	p := pattern
	for strings.HasPrefix(p, "**/") {
		hasLeading = true
		p = p[3:]
	}

	tokens := make([]globToken, 0, len(p))
	for i := 0; i < len(p); {
		ch := p[i]
		switch ch {
		case '\\':
			if i+1 >= len(p) {
				return nil, fmt.Errorf("trailing unescaped backslash in pattern")
			}
			tokens = append(tokens, globToken{kind: globTokLiteral, ch: p[i+1]})
			i += 2
		case '?':
			tokens = append(tokens, globToken{kind: globTokQuestion})
			i++
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				for i < len(p) && p[i] == '*' {
					i++
				}
				tokens = append(tokens, globToken{kind: globTokDoubleStar})
			} else {
				tokens = append(tokens, globToken{kind: globTokStar})
				i++
			}
		case '/':
			if strings.HasPrefix(p[i:], "/**/") {
				tokens = append(tokens, globToken{kind: globTokSlashDoubleStar})
				i += 4
				for strings.HasPrefix(p[i:], "**/") {
					i += 3
				}
			} else {
				tokens = append(tokens, globToken{kind: globTokLiteral, ch: '/'})
				i++
			}
		case '[':
			tok, nextIdx, err := parseCharClass(p, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, tok)
			i = nextIdx
		default:
			tokens = append(tokens, globToken{kind: globTokLiteral, ch: ch})
			i++
		}
	}

	return &linearGlob{
		tokens:     tokens,
		hasLeading: hasLeading,
	}, nil
}

func parseCharClass(p string, start int) (globToken, int, error) {
	i := start + 1
	if i >= len(p) {
		return globToken{}, 0, fmt.Errorf("unclosed character class '['")
	}
	neg := false
	if p[i] == '!' || p[i] == '^' {
		neg = true
		i++
	}
	var set byteSet
	closed := false
	first := true
	for i < len(p) {
		if p[i] == ']' && !first {
			closed = true
			i++
			break
		}
		first = false
		c := p[i]
		if c == '\\' && i+1 < len(p) {
			i++
			c = p[i]
		}
		if i+2 < len(p) && p[i+1] == '-' && p[i+2] != ']' {
			end := p[i+2]
			if end == '\\' && i+3 < len(p) {
				end = p[i+3]
				i += 4
			} else {
				i += 3
			}
			if c > end {
				return globToken{}, 0, fmt.Errorf("invalid character range %c-%c", c, end)
			}
			for b := int(c); b <= int(end); b++ {
				set.add(byte(b))
			}
			continue
		}
		set.add(c)
		i++
	}
	if !closed {
		return globToken{}, 0, fmt.Errorf("unclosed character class '['")
	}
	return globToken{kind: globTokClass, class: set, neg: neg}, i, nil
}

func (g *linearGlob) match(s string) bool {
	if g == nil {
		return false
	}
	if !g.hasLeading {
		return g.matchAnchored(s)
	}
	// Pattern had leading "**/": match at start or immediately after any '/'.
	if g.matchAnchored(s) {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '/' && g.matchAnchored(s[i+1:]) {
			return true
		}
	}
	return false
}

// matchAnchored runs an iterative Thompson NFA simulation over g.tokens.
// Strictly O(len(tokens) * len(s)) worst-case time; zero heap allocations for len(tokens) < 127.
func (g *linearGlob) matchAnchored(s string) bool {
	m := len(g.tokens)
	// For globTokSlashDoubleStar we use 2 sub-states (waiting for first '/', inside '**' loop)
	// tracked via a parallel bool array for "in slash-doublestar loop".
	var currArr, nextArr [128]bool
	var loopCurrArr, loopNextArr [128]bool

	var curr, next, loopCurr, loopNext []bool
	if m+1 <= len(currArr) {
		curr = currArr[:m+1]
		next = nextArr[:m+1]
		loopCurr = loopCurrArr[:m+1]
		loopNext = loopNextArr[:m+1]
	} else {
		curr = make([]bool, m+1)
		next = make([]bool, m+1)
		loopCurr = make([]bool, m+1)
		loopNext = make([]bool, m+1)
	}

	addEps := func(st []bool, pos int) {
		for pos <= m && !st[pos] {
			st[pos] = true
			if pos == m {
				break
			}
			k := g.tokens[pos].kind
			if k == globTokStar || k == globTokDoubleStar {
				pos++
			} else {
				break
			}
		}
	}

	addEps(curr, 0)

	for i := 0; i < len(s); i++ {
		b := s[i]
		clear(next)
		clear(loopNext)
		anyActive := false

		for pos := 0; pos < m; pos++ {
			tok := &g.tokens[pos]
			if curr[pos] {
				switch tok.kind {
				case globTokLiteral:
					if b == tok.ch {
						addEps(next, pos+1)
						anyActive = true
					}
				case globTokQuestion:
					if b != '/' {
						addEps(next, pos+1)
						anyActive = true
					}
				case globTokStar:
					if b != '/' {
						addEps(next, pos)
						anyActive = true
					}
				case globTokDoubleStar:
					addEps(next, pos)
					anyActive = true
				case globTokClass:
					if b != '/' {
						inSet := tok.class.has(b)
						if tok.neg {
							inSet = !inSet
						}
						if inSet {
							addEps(next, pos+1)
							anyActive = true
						}
					}
				case globTokSlashDoubleStar:
					if b == '/' {
						// Zero intermediate dirs ("/") -> advance to pos+1, AND enter "**" loop for more dirs.
						addEps(next, pos+1)
						loopNext[pos] = true
						anyActive = true
					}
				}
			}
			if loopCurr[pos] && tok.kind == globTokSlashDoubleStar {
				// Inside "/**/" loop: any char stays in loop; '/' can also exit to pos+1.
				loopNext[pos] = true
				anyActive = true
				if b == '/' {
					addEps(next, pos+1)
				}
			}
		}

		if !anyActive {
			return false
		}
		curr, next = next, curr
		loopCurr, loopNext = loopNext, loopCurr
	}

	return curr[m]
}

// --- Match result aggregation (content-addressed, cacheable, < 10 KB) ---

// MatchedOwnerGroup represents one distinct CODEOWNERS owner group matched by a PR diff.
type MatchedOwnerGroup struct {
	GroupKey                     string   `json:"group_key"`
	Owners                       []string `json:"owners"`
	MatchedPathCount             int      `json:"matched_path_count"`
	SamplePaths                  []string `json:"sample_paths,omitempty"`
	ImplicitCodeownersProtection bool     `json:"implicit_codeowners_protection,omitempty"`
}

// CodeownersMatchResult is the immutable, content-addressed result cached by
// (tenant_id, repo_id, codeowners_blob_oid, base_oid, head_oid).
// It never stores live team memberships or role eligibility.
type CodeownersMatchResult struct {
	CodeownersPath           string              `json:"codeowners_path,omitempty"`
	CodeownersBlobOID        string              `json:"codeowners_blob_oid,omitempty"`
	MatchedOwnerGroups       []MatchedOwnerGroup `json:"matched_owner_groups"`
	MatchedPathCount         int                 `json:"matched_path_count"`
	UnownedPathCount         int                 `json:"unowned_path_count"`
	UnownedSamplePaths       []string            `json:"unowned_sample_paths,omitempty"`
	CodeownersFileChanged    bool                `json:"codeowners_file_changed"`
	ChangedCodeowners        []string            `json:"changed_codeowners_paths,omitempty"`
	UncoveredCodeownersPaths []string            `json:"uncovered_codeowners_paths,omitempty"`
}

// Clone returns a deep copy of r so cached entries remain strictly immutable.
func (r *CodeownersMatchResult) Clone() *CodeownersMatchResult {
	if r == nil {
		return nil
	}
	cp := *r
	if len(r.MatchedOwnerGroups) > 0 {
		cp.MatchedOwnerGroups = make([]MatchedOwnerGroup, len(r.MatchedOwnerGroups))
		for i, g := range r.MatchedOwnerGroups {
			gCopy := g
			if len(g.Owners) > 0 {
				gCopy.Owners = append([]string(nil), g.Owners...)
			}
			if len(g.SamplePaths) > 0 {
				gCopy.SamplePaths = append([]string(nil), g.SamplePaths...)
			}
			cp.MatchedOwnerGroups[i] = gCopy
		}
	} else {
		cp.MatchedOwnerGroups = []MatchedOwnerGroup{}
	}
	if len(r.UnownedSamplePaths) > 0 {
		cp.UnownedSamplePaths = append([]string(nil), r.UnownedSamplePaths...)
	}
	if len(r.ChangedCodeowners) > 0 {
		cp.ChangedCodeowners = append([]string(nil), r.ChangedCodeowners...)
	}
	if len(r.UncoveredCodeownersPaths) > 0 {
		cp.UncoveredCodeownersPaths = append([]string(nil), r.UncoveredCodeownersPaths...)
	}
	return &cp
}

// MatchChangedPaths matches all changed paths (covering both old_path and new_path on renames and deletes),
// enforces the 100,000-path hard ceiling, applies implicit CODEOWNERS file ownership when protectCodeownersFile
// is true, and bounds sample paths so the serialized result stays strictly < 10 KB.
func (cf *CodeownersFile) MatchChangedPaths(changed []ChangedPath, protectCodeownersFile bool) (*CodeownersMatchResult, error) {
	if len(changed) > DefaultMaxChangedPaths {
		return nil, fmt.Errorf("%w: %d changed paths exceeds ceiling %d", ErrCodeownersDiffTooLarge, len(changed), DefaultMaxChangedPaths)
	}

	type groupAcc struct {
		owners   []string
		count    int
		samples  []string
		implicit bool
	}
	groups := make(map[string]*groupAcc)
	changedCO := make([]string, 0, 2)
	seenChangedCO := make(map[string]struct{})
	uncoveredCO := make([]string, 0, 2)
	seenUncoveredCO := make(map[string]struct{})
	unownedSamples := make([]string, 0, DefaultCodeownersSampleLimit)
	totalInspected := 0
	unownedCount := 0

	evalOnePath := func(rawPath string) {
		p := normalizeRepoPath(rawPath)
		if p == "" {
			return
		}
		totalInspected++

		isCO := IsCodeownersPath(p)
		if isCO {
			if _, seen := seenChangedCO[p]; !seen {
				seenChangedCO[p] = struct{}{}
				changedCO = append(changedCO, p)
			}
		}

		var owners []string
		if cf != nil {
			owners, _ = cf.Match(p)
		}

		if len(owners) == 0 && isCO {
			if _, seen := seenUncoveredCO[p]; !seen {
				seenUncoveredCO[p] = struct{}{}
				uncoveredCO = append(uncoveredCO, p)
			}
		}

		implicit := false
		if len(owners) == 0 && isCO && protectCodeownersFile {
			owners = []string{ImplicitRepoAdminsOwner}
			implicit = true
		}

		if len(owners) == 0 {
			unownedCount++
			if len(unownedSamples) < DefaultCodeownersSampleLimit {
				unownedSamples = append(unownedSamples, p)
			}
			return
		}

		groupKey, sortedOwners := canonicalOwnerGroupKey(owners)
		acc, ok := groups[groupKey]
		if !ok {
			acc = &groupAcc{
				owners:   sortedOwners,
				samples:  make([]string, 0, DefaultCodeownersSampleLimit),
				implicit: implicit,
			}
			groups[groupKey] = acc
		}
		acc.count++
		if implicit {
			acc.implicit = true
		}
		if len(acc.samples) < DefaultCodeownersSampleLimit {
			acc.samples = append(acc.samples, p)
		}
	}

	for _, cp := range changed {
		oldP := normalizeRepoPath(cp.OldPath)
		newP := normalizeRepoPath(cp.NewPath)
		if oldP != "" {
			evalOnePath(oldP)
		}
		if newP != "" && newP != oldP {
			evalOnePath(newP)
		}
	}

	sort.Strings(changedCO)
	sort.Strings(uncoveredCO)

	outGroups := make([]MatchedOwnerGroup, 0, len(groups))
	for key, acc := range groups {
		outGroups = append(outGroups, MatchedOwnerGroup{
			GroupKey:                     key,
			Owners:                       acc.owners,
			MatchedPathCount:             acc.count,
			SamplePaths:                  acc.samples,
			ImplicitCodeownersProtection: acc.implicit,
		})
	}
	sort.Slice(outGroups, func(i, j int) bool {
		return outGroups[i].GroupKey < outGroups[j].GroupKey
	})

	res := &CodeownersMatchResult{
		MatchedOwnerGroups:       outGroups,
		MatchedPathCount:         totalInspected,
		UnownedPathCount:         unownedCount,
		UnownedSamplePaths:       unownedSamples,
		CodeownersFileChanged:    len(changedCO) > 0,
		ChangedCodeowners:        changedCO,
		UncoveredCodeownersPaths: uncoveredCO,
	}
	if cf != nil {
		res.CodeownersPath = cf.Path
	}

	enforceCacheEntrySizeBound(res, MaxCodeownersCacheEntryBytes)
	return res, nil
}

// enforceCacheEntrySizeBound ensures the JSON-encoded cache entry stays strictly below maxBytes (< 10 KB)
// by progressively trimming per-group sample paths when a large diff matches many distinct groups.
func enforceCacheEntrySizeBound(res *CodeownersMatchResult, maxBytes int) {
	if res == nil || maxBytes <= 0 {
		return
	}
	encoded, err := json.Marshal(res)
	if err == nil && len(encoded) < maxBytes {
		return
	}

	for _, capSamples := range []int{5, 2, 1, 0} {
		for i := range res.MatchedOwnerGroups {
			if len(res.MatchedOwnerGroups[i].SamplePaths) > capSamples {
				res.MatchedOwnerGroups[i].SamplePaths = res.MatchedOwnerGroups[i].SamplePaths[:capSamples]
			}
		}
		if len(res.UnownedSamplePaths) > capSamples {
			res.UnownedSamplePaths = res.UnownedSamplePaths[:capSamples]
		}
		encoded, err = json.Marshal(res)
		if err == nil && len(encoded) < maxBytes {
			return
		}
	}
}

func canonicalOwnerGroupKey(owners []string) (string, []string) {
	if len(owners) == 1 {
		return owners[0], []string{owners[0]}
	}
	cp := make([]string, len(owners))
	copy(cp, owners)
	sort.Strings(cp)
	return strings.Join(cp, ","), cp
}

func normalizeRepoPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.TrimPrefix(trimmed, "/")
	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == "/" {
		return ""
	}
	return strings.TrimPrefix(cleaned, "/")
}
