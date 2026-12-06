package gate

import (
	"fmt"
	"strings"
)

const (
	// SelectorDefaultBranch dynamically resolves to the repository's current default branch.
	SelectorDefaultBranch = "~DEFAULT_BRANCH"
	// SelectorAll matches every branch, tag, or repository depending on selector context.
	SelectorAll = "~ALL"

	maxWildmatchPatternLen = 512
)

// ValidateWildmatchPattern checks that a wildmatch pattern is syntactically valid and bounded.
func ValidateWildmatchPattern(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("%w: pattern cannot be empty", ErrInvalidArgument)
	}
	if len(pattern) > maxWildmatchPatternLen {
		return fmt.Errorf("%w: pattern exceeds %d bytes", ErrInvalidArgument, maxWildmatchPatternLen)
	}
	if strings.ContainsAny(pattern, "\x00\r\n") {
		return fmt.Errorf("%w: pattern contains control characters", ErrInvalidArgument)
	}
	inClass := false
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 >= len(pattern) {
				return fmt.Errorf("%w: trailing backslash in pattern %q", ErrInvalidArgument, pattern)
			}
			i++
		case '[':
			if !inClass {
				inClass = true
				if i+1 < len(pattern) && (pattern[i+1] == '!' || pattern[i+1] == '^') {
					i++
				}
				if i+1 < len(pattern) && pattern[i+1] == ']' {
					i++
				}
			}
		case ']':
			inClass = false
		}
	}
	if inClass {
		return fmt.Errorf("%w: unclosed character class in pattern %q", ErrInvalidArgument, pattern)
	}
	return nil
}

// Wildmatch matches text against a gitignore-style wildmatch pattern in O(len(pattern)*len(text)) time:
//   - '*' matches any sequence of characters except '/'
//   - '**' matches any sequence of characters including '/' (and '**/' matches zero or more directories)
//   - '?' matches any single character except '/'
//   - '[abc]' / '[!a-z]' matches a single character class (never '/')
func Wildmatch(pattern, text string) bool {
	if pattern == "" {
		return text == ""
	}
	tokens := compileWildmatchTokens(pattern)
	if len(tokens) == 0 {
		return text == ""
	}
	n := len(text)
	// dp[j] = whether prefix of pattern matches text[:j]
	dp := make([]bool, n+1)
	dp[0] = true

	for _, tok := range tokens {
		next := make([]bool, n+1)
		switch tok.kind {
		case wmDoubleStarSlash:
			// Matches zero directories, or any prefix ending with '/'.
			for j := 0; j <= n; j++ {
				if dp[j] {
					next[j] = true
					for k := j; k < n; k++ {
						if text[k] == '/' {
							next[k+1] = true
						}
					}
				}
			}
		case wmDoubleStar:
			seen := false
			for j := 0; j <= n; j++ {
				if dp[j] {
					seen = true
				}
				if seen {
					next[j] = true
				}
			}
		case wmStar:
			for j := 0; j <= n; j++ {
				if !dp[j] {
					continue
				}
				next[j] = true
				for k := j; k < n && text[k] != '/'; k++ {
					next[k+1] = true
				}
			}
		case wmQuestion:
			for j := 0; j < n; j++ {
				if dp[j] && text[j] != '/' {
					next[j+1] = true
				}
			}
		case wmClass:
			for j := 0; j < n; j++ {
				if dp[j] && text[j] != '/' && tok.matchClass(text[j]) {
					next[j+1] = true
				}
			}
		case wmLiteral:
			for j := 0; j < n; j++ {
				if dp[j] && text[j] == tok.lit {
					next[j+1] = true
				}
			}
		}
		dp = next
	}
	return dp[n]
}

type wmKind uint8

const (
	wmLiteral wmKind = iota
	wmQuestion
	wmStar
	wmDoubleStar
	wmDoubleStarSlash
	wmClass
)

type wmToken struct {
	kind   wmKind
	lit    byte
	negate bool
	ranges [][2]byte
}

func (t wmToken) matchClass(c byte) bool {
	matched := false
	for _, r := range t.ranges {
		if c >= r[0] && c <= r[1] {
			matched = true
			break
		}
	}
	if t.negate {
		return !matched
	}
	return matched
}

func compileWildmatchTokens(pattern string) []wmToken {
	tokens := make([]wmToken, 0, len(pattern))
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) {
				i++
				tokens = append(tokens, wmToken{kind: wmLiteral, lit: pattern[i]})
			}
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				for i+1 < len(pattern) && pattern[i+1] == '*' {
					i++
				}
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					i++
					tokens = append(tokens, wmToken{kind: wmDoubleStarSlash})
				} else {
					tokens = append(tokens, wmToken{kind: wmDoubleStar})
				}
			} else {
				tokens = append(tokens, wmToken{kind: wmStar})
			}
		case '?':
			tokens = append(tokens, wmToken{kind: wmQuestion})
		case '[':
			tok, end, ok := parseClassToken(pattern, i)
			if ok {
				tokens = append(tokens, tok)
				i = end
			} else {
				tokens = append(tokens, wmToken{kind: wmLiteral, lit: '['})
			}
		default:
			tokens = append(tokens, wmToken{kind: wmLiteral, lit: pattern[i]})
		}
	}
	return tokens
}

func parseClassToken(pattern string, start int) (wmToken, int, bool) {
	i := start + 1
	if i >= len(pattern) {
		return wmToken{}, start, false
	}
	tok := wmToken{kind: wmClass}
	if pattern[i] == '!' || pattern[i] == '^' {
		tok.negate = true
		i++
	}
	first := true
	for i < len(pattern) {
		if pattern[i] == ']' && !first {
			return tok, i, true
		}
		first = false
		lo := pattern[i]
		if i+2 < len(pattern) && pattern[i+1] == '-' && pattern[i+2] != ']' {
			hi := pattern[i+2]
			if lo > hi {
				lo, hi = hi, lo
			}
			tok.ranges = append(tok.ranges, [2]byte{lo, hi})
			i += 3
		} else {
			tok.ranges = append(tok.ranges, [2]byte{lo, lo})
			i++
		}
	}
	return wmToken{}, start, false
}

// NormalizeRefPattern normalizes a branch or tag ref selector pattern per ADR-0007 §1.4.
// Special selectors (~DEFAULT_BRANCH, ~ALL) are preserved verbatim.
func NormalizeRefPattern(category RulesetCategory, raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("%w: ref pattern cannot be empty", ErrInvalidArgument)
	}
	if p == SelectorAll {
		return SelectorAll, nil
	}
	if p == SelectorDefaultBranch {
		if category != RulesetCategoryBranch {
			return "", fmt.Errorf("%w: %s is only valid for branch rulesets", ErrInvalidArgument, SelectorDefaultBranch)
		}
		return SelectorDefaultBranch, nil
	}
	if strings.Contains(p, "..") {
		return "", fmt.Errorf("%w: ref pattern %q must not contain '..'", ErrInvalidArgument, raw)
	}

	switch category {
	case RulesetCategoryBranch:
		if strings.HasPrefix(p, "refs/tags/") {
			return "", fmt.Errorf("%w: branch ruleset pattern %q must not target refs/tags/", ErrInvalidArgument, raw)
		}
		if !strings.HasPrefix(p, "refs/heads/") {
			p = "refs/heads/" + strings.TrimPrefix(p, "/")
		}
	case RulesetCategoryTag:
		if strings.HasPrefix(p, "refs/heads/") {
			return "", fmt.Errorf("%w: tag ruleset pattern %q must not target refs/heads/", ErrInvalidArgument, raw)
		}
		if !strings.HasPrefix(p, "refs/tags/") {
			p = "refs/tags/" + strings.TrimPrefix(p, "/")
		}
	case RulesetCategoryPush:
		return "", fmt.Errorf("%w: push rulesets apply to all refs and do not accept ref patterns", ErrInvalidArgument)
	default:
		return "", fmt.Errorf("%w: unsupported target_category %q", ErrInvalidArgument, category)
	}

	if err := ValidateWildmatchPattern(p); err != nil {
		return "", err
	}
	return p, nil
}

// NormalizeTargetRef converts a branch/tag name or qualified ref to its canonical full ref.
func NormalizeTargetRef(category RulesetCategory, ref string) string {
	r := strings.TrimSpace(ref)
	if r == "" {
		return ""
	}
	switch category {
	case RulesetCategoryBranch:
		if strings.HasPrefix(r, "refs/") {
			return r
		}
		return "refs/heads/" + strings.TrimPrefix(r, "/")
	case RulesetCategoryTag:
		if strings.HasPrefix(r, "refs/") {
			return r
		}
		return "refs/tags/" + strings.TrimPrefix(r, "/")
	default:
		return r
	}
}

// RelativeRepoPath returns the repository's path relative to owningOrgPath (ADR-0007 §1.4).
// Returns ("", false) when repoFullPath is not under owningOrgPath.
func RelativeRepoPath(owningOrgPath, repoFullPath string) (string, bool) {
	org := strings.Trim(strings.TrimSpace(owningOrgPath), "/")
	repo := strings.Trim(strings.TrimSpace(repoFullPath), "/")
	if repo == "" {
		return "", false
	}
	if org == "" {
		return repo, true
	}
	prefix := org + "/"
	if !strings.HasPrefix(repo, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(repo, prefix)
	if rel == "" {
		return "", false
	}
	return rel, true
}
