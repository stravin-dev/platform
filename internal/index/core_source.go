package index

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"stravin.dev/platform/internal/review"
	"stravin.dev/platform/pkg/tenant"
)

const (
	// DefaultCoreMaxBlobBytes caps individual fetched blobs at 512 KiB.
	DefaultCoreMaxBlobBytes uint64 = 512 << 10
	// DefaultCoreMaxTotalBytes caps total indexed text bytes per branch snapshot at 32 MiB.
	DefaultCoreMaxTotalBytes uint64 = 32 << 20
	// DefaultCoreMaxFiles caps the maximum number of indexed files per branch snapshot.
	DefaultCoreMaxFiles = 5000
	// DefaultCoreMaxTreeDepth caps recursive subtree traversal depth.
	DefaultCoreMaxTreeDepth = 32
)

// CoreGitDataClient is the minimal subset of Stravin Core's GitData gRPC API needed by stravin-index.
type CoreGitDataClient interface {
	ListTree(ctx context.Context, req *review.ListTreeRequest) (*review.ListTreeResponse, error)
	GetBlob(ctx context.Context, req *review.GetBlobRequest) ([]byte, error)
	ListRefs(ctx context.Context, req *review.ListRefsRequest) (*review.ListRefsResponse, error)
}

// BranchRef represents a branch reference and its tip commit OID in Stravin Core.
type BranchRef struct {
	RefName   string
	CommitOID string
	IsDefault bool
}

// BranchRefLister enumerates branch refs for a repository in Stravin Core.
type BranchRefLister interface {
	ListBranchRefs(ctx context.Context, coreTenantID, coreRepoID string) ([]BranchRef, error)
}

// CoreGitSourceConfig tunes blob and tree limits for CoreGitSource.
type CoreGitSourceConfig struct {
	MaxBlobBytes  uint64
	MaxTotalBytes uint64
	MaxFiles      int
	MaxTreeDepth  int
}

// CoreGitSource fetches repository trees, blobs, and branch refs from Stravin Core GitData gRPC.
type CoreGitSource struct {
	client        CoreGitDataClient
	maxBlobBytes  uint64
	maxTotalBytes uint64
	maxFiles      int
	maxTreeDepth  int
}

// NewCoreGitSource creates a CoreGitSource backed by a Core GitData gRPC client.
func NewCoreGitSource(client CoreGitDataClient, cfgs ...CoreGitSourceConfig) *CoreGitSource {
	s := &CoreGitSource{
		client:        client,
		maxBlobBytes:  DefaultCoreMaxBlobBytes,
		maxTotalBytes: DefaultCoreMaxTotalBytes,
		maxFiles:      DefaultCoreMaxFiles,
		maxTreeDepth:  DefaultCoreMaxTreeDepth,
	}
	if len(cfgs) > 0 {
		cfg := cfgs[0]
		if cfg.MaxBlobBytes > 0 {
			s.maxBlobBytes = cfg.MaxBlobBytes
		}
		if cfg.MaxTotalBytes > 0 {
			s.maxTotalBytes = cfg.MaxTotalBytes
		}
		if cfg.MaxFiles > 0 {
			s.maxFiles = cfg.MaxFiles
		}
		if cfg.MaxTreeDepth > 0 {
			s.maxTreeDepth = cfg.MaxTreeDepth
		}
	}
	return s
}

// FetchChanges satisfies CoreSource by fetching a full tree snapshot at newOID (replaceAll=true).
func (s *CoreGitSource) FetchChanges(ctx context.Context, coreTenantID, coreRepoID, _, newOID string) ([]FileChange, bool, error) {
	files, err := s.FetchTreeFiles(ctx, coreTenantID, coreRepoID, newOID)
	if err != nil {
		return nil, false, err
	}
	return files, true, nil
}

type pendingBlob struct {
	path      string
	oid       string
	sizeBytes uint64
}

// FetchTreeFiles recursively enumerates the commit tree in Core and fetches UTF-8 non-binary text blobs
// within configured per-file, total-byte, and file-count caps.
func (s *CoreGitSource) FetchTreeFiles(ctx context.Context, coreTenantID, coreRepoID, commitOID string) ([]FileChange, error) {
	if s == nil || s.client == nil {
		return nil, fmt.Errorf("%w: core gitdata client is not configured", ErrInvalidArgument)
	}
	coreTenantID = strings.TrimSpace(coreTenantID)
	coreRepoID = strings.TrimSpace(coreRepoID)
	commitOID = strings.TrimSpace(commitOID)
	if coreTenantID == "" || coreRepoID == "" || commitOID == "" {
		return nil, fmt.Errorf("%w: core_tenant_id, core_repo_id, and commit_oid are required", ErrInvalidArgument)
	}

	coreCtx := tenant.WithTenant(ctx, coreTenantID)
	seenPaths := make(map[string]struct{})
	seenTrees := make(map[string]struct{})
	blobs := make([]pendingBlob, 0)

	if err := s.walkTree(coreCtx, coreTenantID, coreRepoID, commitOID, "", "", 0, seenPaths, seenTrees, &blobs); err != nil {
		if isCoreNotFound(err) {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return nil, err
	}

	files := make([]FileChange, 0, min(len(blobs), s.maxFiles))
	var totalBytes uint64
	for _, b := range blobs {
		if len(files) >= s.maxFiles || totalBytes >= s.maxTotalBytes {
			break
		}
		if b.sizeBytes > s.maxBlobBytes {
			continue
		}
		data, err := s.client.GetBlob(coreCtx, &review.GetBlobRequest{
			TenantID: coreTenantID,
			RepoID:   coreRepoID,
			BlobOID:  b.oid,
			MaxBytes: s.maxBlobBytes,
		})
		if err != nil {
			if isSkippableBlobError(err) {
				continue
			}
			return nil, fmt.Errorf("fetch blob %s (%s): %w", b.path, b.oid, err)
		}
		if uint64(len(data)) > s.maxBlobBytes {
			continue
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			continue
		}
		if totalBytes+uint64(len(data)) > s.maxTotalBytes {
			break
		}
		totalBytes += uint64(len(data))
		files = append(files, FileChange{
			Path:    b.path,
			Content: string(data),
			Deleted: false,
		})
	}
	return files, nil
}

func (s *CoreGitSource) walkTree(
	coreCtx context.Context,
	coreTenantID, coreRepoID, commitOID, treeOID, prefix string,
	depth int,
	seenPaths, seenTrees map[string]struct{},
	blobs *[]pendingBlob,
) error {
	if depth > s.maxTreeDepth || len(*blobs) >= s.maxFiles {
		return nil
	}
	req := &review.ListTreeRequest{
		TenantID:  coreTenantID,
		RepoID:    coreRepoID,
		Recursive: true,
	}
	if treeOID != "" {
		req.TreeOID = treeOID
	} else {
		req.CommitOID = commitOID
		req.Path = prefix
	}

	resp, err := s.client.ListTree(coreCtx, req)
	if err != nil {
		return fmt.Errorf("list tree (%s/%s): %w", coreTenantID, coreRepoID, err)
	}
	if resp == nil {
		return nil
	}

	var subtrees []struct {
		path string
		oid  string
	}
	blobPrefixes := make(map[string]struct{})

	for _, entry := range resp.Entries {
		entryPath := strings.TrimSpace(entry.Path)
		if entryPath == "" {
			if prefix != "" {
				entryPath = path.Join(prefix, entry.Name)
			} else {
				entryPath = entry.Name
			}
		} else if prefix != "" && !strings.HasPrefix(entryPath, prefix+"/") && entryPath != prefix {
			entryPath = path.Join(prefix, entryPath)
		}

		normPath, pErr := normalizeRepoPath(entryPath)
		if pErr != nil || isGitMetadataPath(normPath) {
			continue
		}

		entryType := strings.ToLower(strings.TrimSpace(entry.Type))
		switch entryType {
		case "tree", "dir":
			if entry.OID != "" {
				subtrees = append(subtrees, struct {
					path string
					oid  string
				}{path: normPath, oid: entry.OID})
			}
		case "blob", "file", "":
			if entry.OID == "" {
				continue
			}
			if _, dup := seenPaths[normPath]; dup {
				continue
			}
			seenPaths[normPath] = struct{}{}
			if dir := path.Dir(normPath); dir != "." {
				for d := dir; d != "." && d != "/"; d = path.Dir(d) {
					blobPrefixes[d] = struct{}{}
				}
			}
			*blobs = append(*blobs, pendingBlob{
				path:      normPath,
				oid:       entry.OID,
				sizeBytes: entry.SizeBytes,
			})
			if len(*blobs) >= s.maxFiles {
				return nil
			}
		}
	}

	// If ListTree did not flatten subtrees (e.g. non-recursive response), recurse into unexpanded trees.
	for _, st := range subtrees {
		if len(*blobs) >= s.maxFiles {
			break
		}
		if _, alreadyExpanded := blobPrefixes[st.path]; alreadyExpanded {
			continue
		}
		treeKey := st.oid + "\x00" + st.path
		if _, visited := seenTrees[treeKey]; visited {
			continue
		}
		seenTrees[treeKey] = struct{}{}
		if err := s.walkTree(coreCtx, coreTenantID, coreRepoID, commitOID, st.oid, st.path, depth+1, seenPaths, seenTrees, blobs); err != nil {
			return err
		}
	}
	return nil
}

// ListBranchRefs enumerates all refs/heads/* branches and their tip commit OIDs from Core.
func (s *CoreGitSource) ListBranchRefs(ctx context.Context, coreTenantID, coreRepoID string) ([]BranchRef, error) {
	if s == nil || s.client == nil {
		return nil, fmt.Errorf("%w: core gitdata client is not configured", ErrInvalidArgument)
	}
	coreTenantID = strings.TrimSpace(coreTenantID)
	coreRepoID = strings.TrimSpace(coreRepoID)
	if coreTenantID == "" || coreRepoID == "" {
		return nil, fmt.Errorf("%w: core_tenant_id and core_repo_id are required", ErrInvalidArgument)
	}

	coreCtx := tenant.WithTenant(ctx, coreTenantID)
	var out []BranchRef
	seenRefs := make(map[string]struct{})
	cursor := ""

	for range 100 {
		resp, err := s.client.ListRefs(coreCtx, &review.ListRefsRequest{
			TenantID: coreTenantID,
			RepoID:   coreRepoID,
			Prefix:   "refs/heads/",
			Limit:    200,
			Cursor:   cursor,
		})
		if err != nil {
			if isCoreNotFound(err) {
				return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
			}
			return nil, fmt.Errorf("list refs (%s/%s): %w", coreTenantID, coreRepoID, err)
		}
		if resp == nil {
			break
		}
		for _, r := range resp.Refs {
			refName := strings.TrimSpace(r.Name)
			if refName == "" && strings.TrimSpace(r.ShortName) != "" {
				refName = "refs/heads/" + strings.TrimSpace(r.ShortName)
			}
			if !strings.HasPrefix(refName, "refs/heads/") || isZeroOID(r.TargetOID) {
				continue
			}
			if _, dup := seenRefs[refName]; dup {
				continue
			}
			seenRefs[refName] = struct{}{}
			out = append(out, BranchRef{
				RefName:   refName,
				CommitOID: strings.TrimSpace(r.TargetOID),
				IsDefault: r.IsDefault,
			})
		}
		next := strings.TrimSpace(resp.NextCursor)
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return out, nil
}

func isGitMetadataPath(normPath string) bool {
	return normPath == ".git" ||
		strings.HasPrefix(normPath, ".git/") ||
		strings.Contains(normPath, "/.git/") ||
		strings.HasSuffix(normPath, "/.git")
}

func isCoreNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, review.ErrNotFound) {
		return true
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.NotFound {
		return true
	}
	return false
}

func isSkippableBlobError(err error) bool {
	if err == nil {
		return false
	}
	if isCoreNotFound(err) {
		return true
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.ResourceExhausted {
		return true
	}
	return strings.Contains(err.Error(), "exceeded max_bytes")
}
