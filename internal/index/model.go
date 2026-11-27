// Package index implements stravin-index: tenant-isolated incremental trigram full-text search,
// PR diff symbol hover / go-to-definition, and STRAVIN_CORE JetStream ingestion.
package index

import (
	"errors"
	"path"
	"strings"
	"time"
)

const (
	// MaxBlobBytes is the default 1 MiB ceiling for text/symbol indexing (core-index.md Section 6).
	MaxBlobBytes = 1 << 20
	// DefaultSearchLimit caps search hits when limit is omitted.
	DefaultSearchLimit = 50
	// MaxSearchLimit is the hard cap on returned search hits.
	MaxSearchLimit = 500
	// DefaultRefName is used when a reindex request omits ref_name.
	DefaultRefName = "refs/heads/main"
	// DefaultObjectFormat is the default Git object hash format.
	DefaultObjectFormat = "sha1"
)

// IndexFreshness reports how closely an index query matched the requested commit_oid (review-index.md).
type IndexFreshness string

const (
	FreshnessUnspecified   IndexFreshness = "UNSPECIFIED"
	FreshnessExact         IndexFreshness = "EXACT"
	FreshnessStaleFallback IndexFreshness = "STALE_FALLBACK"
	FreshnessUnindexed     IndexFreshness = "UNINDEXED"
)

// IndexJobState tracks the lifecycle state of a repository index partition.
type IndexJobState string

const (
	JobStateUnspecified  IndexJobState = "UNSPECIFIED"
	JobStateIdle         IndexJobState = "IDLE"
	JobStateIndexing     IndexJobState = "INDEXING"
	JobStateFailed       IndexJobState = "FAILED"
	JobStatePendingPurge IndexJobState = "PENDING_PURGE"
)

// Domain sentinel errors mapped to canonical HTTP status codes.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrNotFound         = errors.New("not found")
	ErrPermissionDenied = errors.New("permission denied")
)

// PartitionKey strictly partitions trigram postings and symbol tables by (tenant_id, repo_id, ref).
type PartitionKey struct {
	TenantID string `json:"tenant_id"`
	RepoID   string `json:"repo_id"`
	RefName  string `json:"ref_name"`
}

// RepoIndexStatus reports the committed watermark and shard statistics for a partition.
type RepoIndexStatus struct {
	TenantID          string        `json:"tenant_id"`
	RepoID            string        `json:"repo_id"`
	RefName           string        `json:"ref_name"`
	IndexedCommitOID  string        `json:"indexed_commit_oid"`
	IndexedTreeOID    string        `json:"indexed_tree_oid,omitempty"`
	ObjectFormat      string        `json:"object_format"`
	FailoverEpoch     uint64        `json:"failover_epoch"`
	ULID              string        `json:"ulid,omitempty"`
	State             IndexJobState `json:"state"`
	FileCount         int           `json:"file_count"`
	TrigramShardCount int           `json:"trigram_shard_count"`
	IndexedAt         time.Time     `json:"indexed_at"`
}

// FileChange represents an added, modified, or deleted file in an incremental reindex batch.
type FileChange struct {
	Path    string `json:"path"`
	Content string `json:"content,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

// ReindexRequest updates or seeds a tenant's (repo_id, ref_name) partition.
type ReindexRequest struct {
	RepoID        string       `json:"repo_id"`
	RefName       string       `json:"ref_name,omitempty"`
	CommitOID     string       `json:"commit_oid"`
	TreeOID       string       `json:"tree_oid,omitempty"`
	ObjectFormat  string       `json:"object_format,omitempty"`
	FailoverEpoch uint64       `json:"failover_epoch,omitempty"`
	ULID          string       `json:"ulid,omitempty"`
	ReplaceAll    bool         `json:"replace_all,omitempty"`
	Files         []FileChange `json:"files"`
}

// SearchRequest queries the tenant's trigram inverted index.
type SearchRequest struct {
	Query         string   `json:"query"`
	RepoIDs       []string `json:"repo_ids,omitempty"`
	RefName       string   `json:"ref_name,omitempty"`
	PathGlob      string   `json:"path_glob,omitempty"`
	Language      string   `json:"language,omitempty"`
	CaseSensitive bool     `json:"case_sensitive,omitempty"`
	Regex         bool     `json:"regex,omitempty"`
	Limit         int      `json:"limit,omitempty"`
}

// SearchMatchLine describes a single matching line inside a CodeSearchHit.
type SearchMatchLine struct {
	LineNumber    uint32 `json:"line_number"`
	LineText      string `json:"line_text"`
	Snippet       string `json:"snippet"`
	MatchStartCol uint32 `json:"match_start_col"`
	MatchEndCol   uint32 `json:"match_end_col"`
}

// CodeSearchHit represents one matching file in a search response.
type CodeSearchHit struct {
	RepoID    string            `json:"repo_id"`
	RefName   string            `json:"ref_name"`
	CommitOID string            `json:"commit_oid"`
	Path      string            `json:"path"`
	Language  string            `json:"language"`
	Score     float64           `json:"score"`
	Lines     []SearchMatchLine `json:"lines"`
}

// SearchResponse returns ranked code search matches strictly scoped to the caller's tenant.
type SearchResponse struct {
	Hits            []CodeSearchHit `json:"hits"`
	TotalMatchCount int             `json:"total_match_count"`
}

// SymbolPositionRequest addresses a cursor position (0-based line, 0-based UTF-8 byte col)
// or explicit symbol name for PR diff hover and go-to-definition.
type SymbolPositionRequest struct {
	RepoID            string `json:"repo_id"`
	RefName           string `json:"ref_name,omitempty"`
	CommitOID         string `json:"commit_oid,omitempty"`
	FallbackCommitOID string `json:"fallback_commit_oid,omitempty"`
	Path              string `json:"path,omitempty"`
	Line              uint32 `json:"line"`
	Col               uint32 `json:"col"`
	Symbol            string `json:"symbol,omitempty"`
}

// SymbolDefinition represents an extracted language symbol in a repository partition.
type SymbolDefinition struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Language    string `json:"language"`
	Signature   string `json:"signature"`
	Doc         string `json:"doc,omitempty"`
	Path        string `json:"path"`
	StartLine   uint32 `json:"start_line"`
	StartCol    uint32 `json:"start_col"`
	EndLine     uint32 `json:"end_line"`
	EndCol      uint32 `json:"end_col"`
	PreviewLine string `json:"preview_line"`
}

// SymbolLocation identifies a symbol definition target (0-based line & UTF-8 byte col).
type SymbolLocation struct {
	RepoID      string `json:"repo_id"`
	CommitOID   string `json:"commit_oid"`
	Path        string `json:"path"`
	StartLine   uint32 `json:"start_line"`
	StartCol    uint32 `json:"start_col"`
	EndLine     uint32 `json:"end_line"`
	EndCol      uint32 `json:"end_col"`
	PreviewLine string `json:"preview_line"`
	Signature   string `json:"signature,omitempty"`
}

// HoverResponse returns symbol signature, doc summary, and freshness metadata for PR diff popovers.
type HoverResponse struct {
	Freshness             IndexFreshness `json:"freshness"`
	IndexedCommitOID      string         `json:"indexed_commit_oid,omitempty"`
	SymbolName            string         `json:"symbol_name,omitempty"`
	Kind                  string         `json:"kind,omitempty"`
	Signature             string         `json:"signature,omitempty"`
	DocumentationMarkdown string         `json:"documentation_markdown,omitempty"`
	Path                  string         `json:"path,omitempty"`
	Line                  uint32         `json:"line,omitempty"`
	Col                   uint32         `json:"col,omitempty"`
}

// DefinitionResponse returns go-to-definition locations and freshness metadata.
type DefinitionResponse struct {
	Freshness        IndexFreshness   `json:"freshness"`
	IndexedCommitOID string           `json:"indexed_commit_oid,omitempty"`
	Locations        []SymbolLocation `json:"locations"`
}

// normalizeRepoPath enforces repo-relative POSIX paths with no leading / or ./ (review-index.md Section 6).
func normalizeRepoPath(p string) (string, error) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimPrefix(cleaned, "/")
	cleaned = path.Clean(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrInvalidArgument
	}
	return cleaned, nil
}

// detectLanguage maps a file path extension to a canonical language identifier.
func detectLanguage(filePath string) string {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".go":
		return "go"
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".proto":
		return "protobuf"
	case ".sql":
		return "sql"
	case ".yml", ".yaml":
		return "yaml"
	case ".cue":
		return "cue"
	case ".json":
		return "json"
	case ".md":
		return "markdown"
	default:
		return "text"
	}
}

// isBinaryContent returns true when content contains NUL bytes (fast binary heuristic).
func isBinaryContent(s string) bool {
	return strings.IndexByte(s, 0) >= 0
}
