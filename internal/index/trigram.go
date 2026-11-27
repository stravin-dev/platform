package index

import (
	"slices"
	"sort"
	"strings"
)

// trigram represents a 3-byte ASCII/UTF-8 lowercase sequence packed into uint32.
type trigram uint32

func makeTrigram(a, b, c byte) trigram {
	return trigram(a)<<16 | trigram(b)<<8 | trigram(c)
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// extractTrigrams returns the deduplicated set of lowercase 3-byte trigrams in text.
func extractTrigrams(text string) []trigram {
	n := len(text)
	if n < 3 {
		return nil
	}
	seen := make(map[trigram]struct{}, min(n, 256))
	out := make([]trigram, 0, min(n, 256))
	for i := 0; i <= n-3; i++ {
		tg := makeTrigram(asciiLower(text[i]), asciiLower(text[i+1]), asciiLower(text[i+2]))
		if _, ok := seen[tg]; !ok {
			seen[tg] = struct{}{}
			out = append(out, tg)
		}
	}
	return out
}

// extractRegexLiteralTrigrams extracts trigrams from literal runs inside a regex pattern
// to accelerate candidate filtering without missing matches.
func extractRegexLiteralTrigrams(pattern string) []trigram {
	// Skip trigram filtering when top-level alternation is present to avoid false negatives.
	if strings.Contains(pattern, "|") {
		return nil
	}
	var literals []string
	var cur strings.Builder
	escaped := false
	inClass := false
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		if escaped {
			switch ch {
			case 'd', 'D', 'w', 'W', 's', 'S', 'b', 'B', 'A', 'z', 'Z':
				if cur.Len() >= 3 {
					literals = append(literals, cur.String())
				}
				cur.Reset()
			default:
				cur.WriteByte(ch)
			}
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if inClass {
			if ch == ']' {
				inClass = false
			}
			continue
		}
		switch ch {
		case '[':
			inClass = true
			if cur.Len() >= 3 {
				literals = append(literals, cur.String())
			}
			cur.Reset()
		case '.', '*', '+', '?', '(', ')', '{', '}', '^', '$':
			// If ? or * follows the previous literal byte, that byte is optional.
			if (ch == '?' || ch == '*') && cur.Len() > 0 {
				s := cur.String()
				cur.Reset()
				cur.WriteString(s[:len(s)-1])
			}
			if cur.Len() >= 3 {
				literals = append(literals, cur.String())
			}
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() >= 3 {
		literals = append(literals, cur.String())
	}

	seen := make(map[trigram]struct{})
	var out []trigram
	for _, lit := range literals {
		for _, tg := range extractTrigrams(lit) {
			if _, ok := seen[tg]; !ok {
				seen[tg] = struct{}{}
				out = append(out, tg)
			}
		}
	}
	return out
}

// indexedDoc stores a single indexed file's lines, trigrams, and extracted symbols.
type indexedDoc struct {
	Path     string             `json:"path"`
	Language string             `json:"language"`
	Content  string             `json:"content"`
	Lines    []string           `json:"-"`
	Trigrams []trigram          `json:"-"`
	Symbols  []SymbolDefinition `json:"-"`
}

// partitionState holds the isolated trigram postings and symbol tables for one (tenant, repo, ref).
type partitionState struct {
	Status   RepoIndexStatus
	Docs     map[string]*indexedDoc          // path -> doc
	Postings map[trigram]map[string]struct{} // trigram -> set of paths
	Symbols  map[string][]SymbolDefinition   // symbol_name -> definitions
}

func newPartitionState(key PartitionKey) *partitionState {
	return &partitionState{
		Status: RepoIndexStatus{
			TenantID:          key.TenantID,
			RepoID:            key.RepoID,
			RefName:           key.RefName,
			ObjectFormat:      DefaultObjectFormat,
			State:             JobStateIdle,
			TrigramShardCount: 1,
		},
		Docs:     make(map[string]*indexedDoc),
		Postings: make(map[trigram]map[string]struct{}),
		Symbols:  make(map[string][]SymbolDefinition),
	}
}

func (p *partitionState) removeDoc(filePath string) {
	old, ok := p.Docs[filePath]
	if !ok {
		return
	}
	for _, tg := range old.Trigrams {
		if set, exists := p.Postings[tg]; exists {
			delete(set, filePath)
			if len(set) == 0 {
				delete(p.Postings, tg)
			}
		}
	}
	for _, sym := range old.Symbols {
		defs := p.Symbols[sym.Name]
		filtered := defs[:0]
		for _, d := range defs {
			if d.Path != filePath {
				filtered = append(filtered, d)
			}
		}
		if len(filtered) == 0 {
			delete(p.Symbols, sym.Name)
		} else {
			p.Symbols[sym.Name] = filtered
		}
	}
	delete(p.Docs, filePath)
}

func (p *partitionState) upsertDoc(filePath, content string) {
	p.removeDoc(filePath)
	if len(content) > MaxBlobBytes || isBinaryContent(content) {
		return
	}
	lang := detectLanguage(filePath)
	lines := strings.Split(content, "\n")
	tgs := extractTrigrams(content)
	syms := ExtractSymbols(filePath, lang, lines)

	doc := &indexedDoc{
		Path:     filePath,
		Language: lang,
		Content:  content,
		Lines:    lines,
		Trigrams: tgs,
		Symbols:  syms,
	}
	p.Docs[filePath] = doc
	for _, tg := range tgs {
		set, ok := p.Postings[tg]
		if !ok {
			set = make(map[string]struct{})
			p.Postings[tg] = set
		}
		set[filePath] = struct{}{}
	}
	for _, sym := range syms {
		p.Symbols[sym.Name] = append(p.Symbols[sym.Name], sym)
	}
}

// candidatePaths intersects posting lists for the given trigrams, returning sorted candidate file paths.
// If trigrams is empty, returns all document paths in the partition.
func (p *partitionState) candidatePaths(tgs []trigram) []string {
	if len(tgs) == 0 {
		out := make([]string, 0, len(p.Docs))
		for fp := range p.Docs {
			out = append(out, fp)
		}
		sort.Strings(out)
		return out
	}

	// Start with the smallest posting list for fast intersection.
	lists := make([]map[string]struct{}, 0, len(tgs))
	for _, tg := range tgs {
		set, ok := p.Postings[tg]
		if !ok || len(set) == 0 {
			return nil
		}
		lists = append(lists, set)
	}
	slices.SortFunc(lists, func(a, b map[string]struct{}) int {
		return len(a) - len(b)
	})

	var out []string
	for fp := range lists[0] {
		present := true
		for _, other := range lists[1:] {
			if _, ok := other[fp]; !ok {
				present = false
				break
			}
		}
		if present {
			out = append(out, fp)
		}
	}
	sort.Strings(out)
	return out
}
