package index

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"stravin.dev/platform/pkg/tenant"
)

// Engine manages tenant-isolated trigram search partitions and symbol tables in memory,
// with snapshot/restore serialization and constant-time tenant isolation.
type Engine struct {
	mu         sync.RWMutex
	partitions map[PartitionKey]*partitionState
}

// NewEngine creates an empty stravin-index Engine.
func NewEngine() *Engine {
	return &Engine{
		partitions: make(map[PartitionKey]*partitionState),
	}
}

// Reindex applies incremental file additions/modifications/deletions (or full replacement)
// to the caller tenant's (repo_id, ref_name) partition and updates its watermark.
func (e *Engine) Reindex(ctx context.Context, req ReindexRequest) (RepoIndexStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return RepoIndexStatus{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	repoID := strings.TrimSpace(req.RepoID)
	if repoID == "" {
		return RepoIndexStatus{}, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	refName := strings.TrimSpace(req.RefName)
	if refName == "" {
		refName = DefaultRefName
	}
	objFmt := strings.TrimSpace(req.ObjectFormat)
	if objFmt == "" {
		objFmt = DefaultObjectFormat
	}

	key := PartitionKey{TenantID: tenantID, RepoID: repoID, RefName: refName}

	e.mu.Lock()
	defer e.mu.Unlock()

	part, ok := e.partitions[key]
	if !ok || req.ReplaceAll {
		part = newPartitionState(key)
		e.partitions[key] = part
	}

	part.Status.State = JobStateIndexing
	for _, fc := range req.Files {
		normPath, pErr := normalizeRepoPath(fc.Path)
		if pErr != nil {
			part.Status.State = JobStateFailed
			return RepoIndexStatus{}, fmt.Errorf("%w: invalid file path %q", ErrInvalidArgument, fc.Path)
		}
		if fc.Deleted {
			part.removeDoc(normPath)
		} else {
			part.upsertDoc(normPath, fc.Content)
		}
	}

	if req.CommitOID != "" {
		part.Status.IndexedCommitOID = req.CommitOID
	}
	if req.TreeOID != "" {
		part.Status.IndexedTreeOID = req.TreeOID
	}
	part.Status.ObjectFormat = objFmt
	if req.FailoverEpoch > 0 {
		part.Status.FailoverEpoch = req.FailoverEpoch
	}
	if req.ULID != "" {
		part.Status.ULID = req.ULID
	}
	part.Status.State = JobStateIdle
	part.Status.FileCount = len(part.Docs)
	part.Status.TrigramShardCount = 1
	part.Status.IndexedAt = time.Now().UTC()

	return part.Status, nil
}

// GetStatus returns the committed watermark and shard statistics for a tenant's (repo_id, ref_name).
func (e *Engine) GetStatus(ctx context.Context, repoID, refName string) (RepoIndexStatus, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return RepoIndexStatus{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return RepoIndexStatus{}, fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(refName) == "" {
		refName = DefaultRefName
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	part, ok := e.partitions[PartitionKey{TenantID: tenantID, RepoID: repoID, RefName: refName}]
	if !ok || !tenant.Match(tenantID, part.Status.TenantID) {
		return RepoIndexStatus{}, fmt.Errorf("%w: index partition not found", ErrNotFound)
	}
	return part.Status, nil
}

// PurgeRepo removes all index shards and symbol tables for (tenantID, repoID) on tombstone events.
func (e *Engine) PurgeRepo(ctx context.Context, repoID string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	for k := range e.partitions {
		if tenant.Match(tenantID, k.TenantID) && k.RepoID == repoID {
			delete(e.partitions, k)
		}
	}
	return nil
}

// PurgeRef removes the index shard and symbol table for a single (tenantID, repoID, refName) partition
// when a branch is deleted.
func (e *Engine) PurgeRef(ctx context.Context, repoID, refName string) error {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}
	refName = strings.TrimSpace(refName)
	if refName == "" {
		return fmt.Errorf("%w: ref_name is required", ErrInvalidArgument)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	delete(e.partitions, PartitionKey{TenantID: tenantID, RepoID: repoID, RefName: refName})
	return nil
}

// Search performs trigram candidate filtering followed by exact substring or regex line matching,
// strictly isolated to the caller's tenant_id.
func (e *Engine) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return SearchResponse{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	query := req.Query
	if strings.TrimSpace(query) == "" {
		return SearchResponse{}, fmt.Errorf("%w: query is required", ErrInvalidArgument)
	}
	if c, cErr := otel.Meter("stravin-index").Int64Counter("stravin_index_searches_total"); cErr == nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.Bool("regex", req.Regex)))
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}

	var re *regexp.Regexp
	var queryTrigrams []trigram
	if req.Regex {
		pat := query
		if !req.CaseSensitive {
			pat = "(?i)" + pat
		}
		re, err = regexp.Compile(pat)
		if err != nil {
			return SearchResponse{}, fmt.Errorf("%w: invalid regex: %w", ErrInvalidArgument, err)
		}
		queryTrigrams = extractRegexLiteralTrigrams(query)
	} else {
		queryTrigrams = extractTrigrams(query)
	}

	repoFilter := make(map[string]struct{}, len(req.RepoIDs))
	for _, r := range req.RepoIDs {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			repoFilter[trimmed] = struct{}{}
		}
	}
	langFilter := strings.ToLower(strings.TrimSpace(req.Language))
	pathGlob := strings.TrimSpace(req.PathGlob)
	refFilter := strings.TrimSpace(req.RefName)

	e.mu.RLock()
	defer e.mu.RUnlock()

	// Deterministic partition traversal strictly restricted to tenantID.
	keys := make([]PartitionKey, 0)
	for k := range e.partitions {
		if !tenant.Match(tenantID, k.TenantID) {
			continue
		}
		if len(repoFilter) > 0 {
			if _, ok := repoFilter[k.RepoID]; !ok {
				continue
			}
		}
		if refFilter != "" && !matchesRefFilter(k.RefName, refFilter) {
			continue
		}
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b PartitionKey) int {
		if c := strings.Compare(a.RepoID, b.RepoID); c != 0 {
			return c
		}
		return strings.Compare(a.RefName, b.RefName)
	})

	lowerQuery := strings.ToLower(query)
	var hits []CodeSearchHit
	totalMatches := 0

	for _, k := range keys {
		part := e.partitions[k]
		if !tenant.Match(tenantID, part.Status.TenantID) {
			continue
		}
		candidates := part.candidatePaths(queryTrigrams)
		for _, fp := range candidates {
			doc := part.Docs[fp]
			if doc == nil {
				continue
			}
			if langFilter != "" && doc.Language != langFilter {
				continue
			}
			if pathGlob != "" && !matchPathGlob(pathGlob, doc.Path) {
				continue
			}
			matchedLines := matchDocLines(doc.Lines, query, lowerQuery, req.CaseSensitive, re)
			if len(matchedLines) == 0 {
				continue
			}
			totalMatches += len(matchedLines)
			if len(hits) < limit {
				hits = append(hits, CodeSearchHit{
					RepoID:    k.RepoID,
					RefName:   k.RefName,
					CommitOID: part.Status.IndexedCommitOID,
					Path:      doc.Path,
					Language:  doc.Language,
					Score:     float64(len(matchedLines)),
					Lines:     matchedLines,
				})
			}
		}
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if hits[i].RepoID != hits[j].RepoID {
			return hits[i].RepoID < hits[j].RepoID
		}
		if hits[i].Path != hits[j].Path {
			return hits[i].Path < hits[j].Path
		}
		return hits[i].RefName < hits[j].RefName
	})

	return SearchResponse{
		Hits:            hits,
		TotalMatchCount: totalMatches,
	}, nil
}

// Hover resolves the symbol under (path, line, col) or explicit symbol name and returns
// its signature, doc summary, and freshness metadata for PR diff hover popovers.
func (e *Engine) Hover(ctx context.Context, req SymbolPositionRequest) (HoverResponse, error) {
	part, freshness, defs, symName, err := e.resolveSymbol(ctx, req)
	if err != nil {
		return HoverResponse{}, err
	}
	if freshness == FreshnessUnindexed {
		return HoverResponse{Freshness: FreshnessUnindexed}, nil
	}
	if len(defs) == 0 {
		return HoverResponse{
			Freshness:        freshness,
			IndexedCommitOID: part.Status.IndexedCommitOID,
			SymbolName:       symName,
		}, nil
	}
	best := defs[0]
	return HoverResponse{
		Freshness:             freshness,
		IndexedCommitOID:      part.Status.IndexedCommitOID,
		SymbolName:            best.Name,
		Kind:                  best.Kind,
		Signature:             best.Signature,
		DocumentationMarkdown: best.Doc,
		Path:                  best.Path,
		Line:                  best.StartLine,
		Col:                   best.StartCol,
	}, nil
}

// GotoDefinition returns definition locations for the symbol at (path, line, col) or explicit symbol name.
func (e *Engine) GotoDefinition(ctx context.Context, req SymbolPositionRequest) (DefinitionResponse, error) {
	part, freshness, defs, _, err := e.resolveSymbol(ctx, req)
	if err != nil {
		return DefinitionResponse{}, err
	}
	if freshness == FreshnessUnindexed {
		return DefinitionResponse{Freshness: FreshnessUnindexed}, nil
	}
	locs := make([]SymbolLocation, 0, len(defs))
	for _, d := range defs {
		locs = append(locs, SymbolLocation{
			RepoID:      part.Status.RepoID,
			CommitOID:   part.Status.IndexedCommitOID,
			Path:        d.Path,
			StartLine:   d.StartLine,
			StartCol:    d.StartCol,
			EndLine:     d.EndLine,
			EndCol:      d.EndCol,
			PreviewLine: d.PreviewLine,
			Signature:   d.Signature,
		})
	}
	return DefinitionResponse{
		Freshness:        freshness,
		IndexedCommitOID: part.Status.IndexedCommitOID,
		Locations:        locs,
	}, nil
}

func (e *Engine) resolveSymbol(
	ctx context.Context,
	req SymbolPositionRequest,
) (*partitionState, IndexFreshness, []SymbolDefinition, string, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, FreshnessUnspecified, nil, "", fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	repoID := strings.TrimSpace(req.RepoID)
	if repoID == "" {
		return nil, FreshnessUnspecified, nil, "", fmt.Errorf("%w: repo_id is required", ErrInvalidArgument)
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	part, freshness := e.selectPartitionLocked(tenantID, repoID, req.RefName, req.CommitOID, req.FallbackCommitOID)
	if part == nil {
		return nil, FreshnessUnindexed, nil, "", nil
	}

	symName := strings.TrimSpace(req.Symbol)
	if symName == "" && strings.TrimSpace(req.Path) != "" {
		normPath, pErr := normalizeRepoPath(req.Path)
		if pErr != nil {
			return nil, FreshnessUnspecified, nil, "", fmt.Errorf("%w: invalid path %q", ErrInvalidArgument, req.Path)
		}
		if doc, ok := part.Docs[normPath]; ok && req.Line <= math.MaxInt32 {
			lineIdx := int(req.Line)
			if lineIdx < len(doc.Lines) {
				symName = identifierAtByteCol(doc.Lines[lineIdx], req.Col)
			}
		}
	}
	if symName == "" {
		return part, freshness, nil, "", nil
	}

	defs := part.Symbols[symName]
	if len(defs) == 0 {
		return part, freshness, nil, symName, nil
	}
	out := make([]SymbolDefinition, len(defs))
	copy(out, defs)
	return part, freshness, out, symName, nil
}

func (e *Engine) selectPartitionLocked(
	tenantID, repoID, refName, commitOID, fallbackCommitOID string,
) (*partitionState, IndexFreshness) {
	var fallback *partitionState
	var defaultPart *partitionState

	for k, p := range e.partitions {
		if !tenant.Match(tenantID, k.TenantID) || k.RepoID != repoID {
			continue
		}
		if commitOID != "" && p.Status.IndexedCommitOID == commitOID {
			return p, FreshnessExact
		}
		if fallbackCommitOID != "" && p.Status.IndexedCommitOID == fallbackCommitOID {
			fallback = p
		}
		if refName != "" && k.RefName == refName {
			defaultPart = p
		} else if defaultPart == nil && k.RefName == DefaultRefName {
			defaultPart = p
		}
	}
	if fallback != nil {
		return fallback, FreshnessStaleFallback
	}
	if defaultPart != nil {
		if commitOID == "" {
			return defaultPart, FreshnessExact
		}
		return defaultPart, FreshnessStaleFallback
	}
	return nil, FreshnessUnindexed
}

type engineSnapshot struct {
	Partitions []partitionSnapshot `json:"partitions"`
}

type partitionSnapshot struct {
	Key    PartitionKey      `json:"key"`
	Status RepoIndexStatus   `json:"status"`
	Files  map[string]string `json:"files"`
}

// Snapshot serializes all tenant-isolated partitions so the index can be persisted and restored.
func (e *Engine) Snapshot() ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	snap := engineSnapshot{
		Partitions: make([]partitionSnapshot, 0, len(e.partitions)),
	}
	for k, p := range e.partitions {
		files := make(map[string]string, len(p.Docs))
		for fp, doc := range p.Docs {
			files[fp] = doc.Content
		}
		snap.Partitions = append(snap.Partitions, partitionSnapshot{
			Key:    k,
			Status: p.Status,
			Files:  files,
		})
	}
	return json.Marshal(snap)
}

// Restore rebuilds all partitions, trigram posting lists, and symbol tables from a Snapshot payload.
func (e *Engine) Restore(data []byte) error {
	var snap engineSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("decode index snapshot: %w", err)
	}

	rebuilt := make(map[PartitionKey]*partitionState, len(snap.Partitions))
	for _, ps := range snap.Partitions {
		part := newPartitionState(ps.Key)
		for fp, content := range ps.Files {
			part.upsertDoc(fp, content)
		}
		part.Status = ps.Status
		part.Status.FileCount = len(part.Docs)
		rebuilt[ps.Key] = part
	}

	e.mu.Lock()
	e.partitions = rebuilt
	e.mu.Unlock()
	return nil
}

func matchDocLines(lines []string, query, lowerQuery string, caseSensitive bool, re *regexp.Regexp) []SearchMatchLine {
	var out []SearchMatchLine
	for i, line := range lines {
		var startCol, endCol int
		switch {
		case re != nil:
			loc := re.FindStringIndex(line)
			if loc == nil {
				continue
			}
			startCol, endCol = loc[0], loc[1]
		case caseSensitive:
			idx := strings.Index(line, query)
			if idx < 0 {
				continue
			}
			startCol, endCol = idx, idx+len(query)
		default:
			idx := strings.Index(strings.ToLower(line), lowerQuery)
			if idx < 0 {
				continue
			}
			startCol, endCol = idx, idx+len(query)
		}

		out = append(out, SearchMatchLine{
			LineNumber:    uint32(i + 1),
			LineText:      line,
			Snippet:       buildSnippet(line, startCol, endCol),
			MatchStartCol: uint32(startCol),
			MatchEndCol:   uint32(endCol),
		})
	}
	return out
}

func buildSnippet(line string, startCol, endCol int) string {
	const maxLen = 160
	if len(line) <= maxLen {
		return strings.TrimSpace(line)
	}
	left := max(startCol-40, 0)
	right := min(endCol+80, len(line))
	return strings.TrimSpace(line[left:right])
}

func matchPathGlob(glob, filePath string) bool {
	if ok, err := path.Match(glob, filePath); err == nil && ok {
		return true
	}
	if ok, err := path.Match(glob, path.Base(filePath)); err == nil && ok {
		return true
	}
	return false
}

func matchesRefFilter(partitionRef, filter string) bool {
	if partitionRef == filter {
		return true
	}
	if !strings.HasPrefix(filter, "refs/") && partitionRef == "refs/heads/"+filter {
		return true
	}
	if strings.TrimPrefix(partitionRef, "refs/heads/") == filter {
		return true
	}
	return false
}
