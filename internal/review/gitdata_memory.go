package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type inMemoryGitRepo struct {
	defaultBranch string
	headOID       string
	treeOID       string
	refs          []RefEntry
	commits       []CommitEntry
	pathCommits   map[string]CommitSummary
	rootEntries   []TreeEntry
	blobs         map[string][]byte
	changedPaths  map[string][]ChangedPath
}

// InMemoryGitDataClient is a thread-safe in-memory GitDataClient supporting InitRepo and read RPCs for tests.
type InMemoryGitDataClient struct {
	mu    sync.RWMutex
	repos map[string]*inMemoryGitRepo
}

// NewInMemoryGitDataClient creates an empty InMemoryGitDataClient.
func NewInMemoryGitDataClient() *InMemoryGitDataClient {
	return &InMemoryGitDataClient{
		repos: make(map[string]*inMemoryGitRepo),
	}
}

func validateInMemoryKey(tenantID, repoID string) (string, error) {
	if tenantID == "" || repoID == "" {
		return "", status.Error(codes.InvalidArgument, "gitdata: tenant_id and repo_id are required")
	}
	if strings.Contains(tenantID, "/") || strings.Contains(repoID, "/") {
		return "", status.Error(codes.InvalidArgument, "gitdata: tenant_id and repo_id must not contain '/'")
	}
	return tenantID + "/" + repoID, nil
}

func shortHexHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:40]
}

// InitRepo creates an initial commit with the requested files if the repository is uninitialized.
func (m *InMemoryGitDataClient) InitRepo(_ context.Context, req *InitRepoRequest) (*InitRepoResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: InitRepo request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.repos[key]; exists {
		return nil, status.Error(codes.AlreadyExists, "repository already initialized")
	}

	branch := strings.TrimSpace(req.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	authorName := strings.TrimSpace(req.AuthorName)
	if authorName == "" {
		authorName = "Stravin"
	}
	authorEmail := strings.TrimSpace(req.AuthorEmail)
	if authorEmail == "" {
		authorEmail = "noreply@stravin.local"
	}
	commitMsg := strings.TrimSpace(req.CommitMessage)
	if commitMsg == "" {
		commitMsg = "Initial commit"
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	blobs := make(map[string][]byte, len(req.Files))
	entries := make([]TreeEntry, 0, len(req.Files))
	treeParts := []string{key, branch}

	for _, f := range req.Files {
		cleanPath := strings.TrimPrefix(path.Clean(f.Path), "/")
		if cleanPath == "" || cleanPath == "." {
			continue
		}
		blobOID := shortHexHash("blob", cleanPath, string(f.Content))
		blobs[blobOID] = append([]byte(nil), f.Content...)
		entries = append(entries, TreeEntry{
			Name:      path.Base(cleanPath),
			Path:      cleanPath,
			Mode:      "100644",
			Type:      "blob",
			OID:       blobOID,
			SizeBytes: uint64(len(f.Content)),
		})
		treeParts = append(treeParts, cleanPath, blobOID)
	}

	treeOID := shortHexHash(append([]string{"tree"}, treeParts...)...)
	commitOID := shortHexHash("commit", treeOID, authorName, authorEmail, commitMsg)
	shortOID := commitOID[:7]

	pathCommits := make(map[string]CommitSummary, len(entries))
	summary := CommitSummary{
		OID:        commitOID,
		ShortOID:   shortOID,
		Subject:    commitMsg,
		AuthorName: authorName,
		AuthorTime: nowStr,
	}
	for _, e := range entries {
		pathCommits[e.Path] = summary
	}

	m.repos[key] = &inMemoryGitRepo{
		defaultBranch: branch,
		headOID:       commitOID,
		treeOID:       treeOID,
		refs: []RefEntry{{
			Name:      "refs/heads/" + branch,
			ShortName: branch,
			TargetOID: commitOID,
			Kind:      "branch",
			IsDefault: true,
		}},
		commits: []CommitEntry{{
			OID:            commitOID,
			ShortOID:       shortOID,
			TreeOID:        treeOID,
			ParentOIDs:     []string{},
			AuthorName:     authorName,
			AuthorEmail:    authorEmail,
			AuthorTime:     nowStr,
			CommitterName:  authorName,
			CommitterEmail: authorEmail,
			CommitterTime:  nowStr,
			Subject:        commitMsg,
		}},
		pathCommits: pathCommits,
		rootEntries: entries,
		blobs:       blobs,
	}

	return &InitRepoResponse{
		DefaultBranch: branch,
		CommitOID:     commitOID,
		TreeOID:       treeOID,
	}, nil
}

// GetDiff returns an empty diff response for in-memory tests.
func (m *InMemoryGitDataClient) GetDiff(_ context.Context, req *GetDiffRequest) (*GetDiffResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: GetDiff request is nil")
	}
	if _, err := validateInMemoryKey(req.TenantID, req.RepoID); err != nil {
		return nil, err
	}
	return &GetDiffResponse{BaseOID: req.BaseOID, HeadOID: req.HeadOID}, nil
}

// GetBlob returns stored blob bytes for (TenantID, RepoID, BlobOID).
func (m *InMemoryGitDataClient) GetBlob(_ context.Context, req *GetBlobRequest) ([]byte, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: GetBlob request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	repo, ok := m.repos[key]
	if !ok {
		return nil, ErrNotFound
	}
	raw, ok := repo.blobs[req.BlobOID]
	if !ok {
		return nil, ErrNotFound
	}
	if req.MaxBytes > 0 && uint64(len(raw)) > req.MaxBytes {
		return nil, fmt.Errorf("gitdata GetBlob: stream exceeded max_bytes (%d)", req.MaxBytes)
	}
	return append([]byte(nil), raw...), nil
}

// ListTree returns stored tree entries for (TenantID, RepoID).
func (m *InMemoryGitDataClient) ListTree(_ context.Context, req *ListTreeRequest) (*ListTreeResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: ListTree request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	repo, ok := m.repos[key]
	if !ok {
		return &ListTreeResponse{Entries: []TreeEntry{}}, nil
	}
	if req.Path != "" {
		return &ListTreeResponse{TreeOID: repo.treeOID, Entries: []TreeEntry{}}, nil
	}
	entries := append([]TreeEntry(nil), repo.rootEntries...)
	return &ListTreeResponse{
		TreeOID: repo.treeOID,
		Entries: entries,
	}, nil
}

// ListRefs returns stored refs for (TenantID, RepoID).
func (m *InMemoryGitDataClient) ListRefs(_ context.Context, req *ListRefsRequest) (*ListRefsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: ListRefs request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	repo, ok := m.repos[key]
	if !ok {
		return &ListRefsResponse{DefaultBranch: "main", Refs: []RefEntry{}}, nil
	}
	refs := append([]RefEntry(nil), repo.refs...)
	return &ListRefsResponse{
		DefaultBranch: repo.defaultBranch,
		HeadOID:       repo.headOID,
		Refs:          refs,
		BranchCount:   uint32(len(refs)),
	}, nil
}

// GetCommitLog returns stored commits for (TenantID, RepoID).
func (m *InMemoryGitDataClient) GetCommitLog(_ context.Context, req *GetCommitLogRequest) (*GetCommitLogResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: GetCommitLog request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	repo, ok := m.repos[key]
	if !ok {
		return &GetCommitLogResponse{Commits: []CommitEntry{}}, nil
	}
	commits := append([]CommitEntry(nil), repo.commits...)
	if req.Limit > 0 && uint32(len(commits)) > req.Limit {
		commits = commits[:req.Limit]
	}
	resp := &GetCommitLogResponse{
		TotalCommits: uint64(len(repo.commits)),
		Commits:      commits,
	}
	if req.IncludePathLastCommits {
		cp := make(map[string]CommitSummary, len(repo.pathCommits))
		for k, v := range repo.pathCommits {
			cp[k] = v
		}
		resp.TreePathCommits = cp
	}
	return resp, nil
}

// MergeRefs synthesizes a deterministic merge commit OID in memory for unit tests.
func (m *InMemoryGitDataClient) MergeRefs(_ context.Context, req *MergeRefsRequest) (*MergeRefsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: MergeRefs request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	baseBranch := NormalizeBranch(req.BaseRef)
	headBranch := NormalizeBranch(req.HeadRef)
	if baseBranch == "" || headBranch == "" {
		return nil, status.Error(codes.InvalidArgument, "gitdata: base_ref and head_ref are required")
	}
	strategy := strings.ToLower(strings.TrimSpace(req.Strategy))
	if strategy == "" {
		strategy = "merge"
	}
	baseRef := "refs/heads/" + baseBranch
	headRef := "refs/heads/" + headBranch
	mergeOID := shortHexHash("merge", key, baseRef, headRef, strategy, req.CommitMessage)

	m.mu.Lock()
	defer m.mu.Unlock()
	var prevBaseOID, headOID string
	if repo, ok := m.repos[key]; ok {
		for i := range repo.refs {
			switch repo.refs[i].Name {
			case baseRef:
				prevBaseOID = repo.refs[i].TargetOID
				repo.refs[i].TargetOID = mergeOID
				if repo.refs[i].IsDefault {
					repo.headOID = mergeOID
				}
			case headRef:
				headOID = repo.refs[i].TargetOID
			}
		}
		if req.DeleteSourceBranch {
			filtered := repo.refs[:0]
			for _, ref := range repo.refs {
				if ref.Name != headRef {
					filtered = append(filtered, ref)
				}
			}
			repo.refs = filtered
		}
	}
	return &MergeRefsResponse{
		MergeCommitOID:  mergeOID,
		BaseRef:         baseRef,
		PreviousBaseOID: prevBaseOID,
		HeadOID:         headOID,
		Strategy:        strategy,
	}, nil
}

// DeleteRef removes a ref from the in-memory repository for unit tests.
func (m *InMemoryGitDataClient) DeleteRef(_ context.Context, req *DeleteRefRequest) (*DeleteRefResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: DeleteRef request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	rawRef := strings.TrimSpace(req.RefName)
	if rawRef == "" {
		return nil, status.Error(codes.InvalidArgument, "gitdata: ref_name is required")
	}
	fullRef := rawRef
	hasRefsPrefix := strings.HasPrefix(rawRef, "refs/")
	shortRef := NormalizeBranch(rawRef)
	if !hasRefsPrefix {
		fullRef = "refs/heads/" + shortRef
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	repo, ok := m.repos[key]
	if !ok {
		return nil, status.Error(codes.NotFound, "repository not found")
	}
	for i, ref := range repo.refs {
		matched := ref.Name == fullRef || (!hasRefsPrefix && ref.Kind != "tag" && ref.ShortName == shortRef)
		if matched {
			if req.ExpectedOID != "" && ref.TargetOID != req.ExpectedOID {
				return nil, status.Error(codes.FailedPrecondition, "ref OID mismatch")
			}
			prevOID := ref.TargetOID
			refName := ref.Name
			repo.refs = append(repo.refs[:i], repo.refs[i+1:]...)
			return &DeleteRefResponse{
				Deleted:     true,
				RefName:     refName,
				PreviousOID: prevOID,
			}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "ref not found")
}

// SetChangedPaths seeds ListChangedPaths responses for (tenantID, repoID, baseOID, headOID) in tests.
func (m *InMemoryGitDataClient) SetChangedPaths(tenantID, repoID, baseOID, headOID string, paths []ChangedPath) {
	key, err := validateInMemoryKey(tenantID, repoID)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	repo, ok := m.repos[key]
	if !ok {
		repo = &inMemoryGitRepo{
			defaultBranch: "main",
			blobs:         make(map[string][]byte),
			pathCommits:   make(map[string]CommitSummary),
		}
		m.repos[key] = repo
	}
	if repo.changedPaths == nil {
		repo.changedPaths = make(map[string][]ChangedPath)
	}
	cp := make([]ChangedPath, len(paths))
	copy(cp, paths)
	repo.changedPaths[baseOID+".."+headOID] = cp
}

// ListChangedPaths returns stored changed paths for (TenantID, RepoID, BaseOID, HeadOID),
// enforcing MaxPaths (default 100,000) with fail-closed ErrCodeownersDiffTooLarge.
func (m *InMemoryGitDataClient) ListChangedPaths(_ context.Context, req *ListChangedPathsRequest) ([]ChangedPath, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "gitdata: ListChangedPaths request is nil")
	}
	key, err := validateInMemoryKey(req.TenantID, req.RepoID)
	if err != nil {
		return nil, err
	}
	maxPaths := int(req.MaxPaths)
	if maxPaths <= 0 {
		maxPaths = DefaultMaxChangedPaths
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	repo, ok := m.repos[key]
	if !ok || repo.changedPaths == nil {
		return []ChangedPath{}, nil
	}
	paths := repo.changedPaths[req.BaseOID+".."+req.HeadOID]
	if len(paths) > maxPaths {
		return nil, fmt.Errorf("%w: changed paths %d exceeds max_paths %d", ErrCodeownersDiffTooLarge, len(paths), maxPaths)
	}
	out := make([]ChangedPath, len(paths))
	copy(out, paths)
	return out, nil
}
