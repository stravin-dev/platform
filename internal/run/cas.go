package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"stravin.dev/platform/pkg/id"
)

// Content-addressed (CAS) build cache guardrails and limits (stravin-dev/platform#462).
const (
	MaxCASFindMissingDigests = 512
	MaxCASActionOutputFiles  = 1024
	casEvictConcurrency      = 4
	casEvictTimeout          = 30 * time.Second
)

// CASDigest identifies a content-addressed blob by its lowercase hex SHA-256 digest and byte size.
type CASDigest struct {
	Hash      string `json:"hash"`
	SizeBytes int64  `json:"size_bytes"`
}

// CASBlob represents a content-addressed blob metadata row in run.cas_blobs.
type CASBlob struct {
	ID             string      `json:"blob_id"`
	TenantID       string      `json:"tenant_id"`
	RepoID         string      `json:"repo_id"`
	RefScope       string      `json:"ref_scope"`
	RunnerPool     string      `json:"runner_pool"`
	Digest         string      `json:"digest"`
	SizeBytes      int64       `json:"size_bytes"`
	Status         CacheStatus `json:"status"`
	S3Key          string      `json:"s3_key,omitempty"`
	LastAccessedAt time.Time   `json:"last_accessed_at"`
	CommittedAt    *time.Time  `json:"committed_at,omitempty"`
	CreatedAt      time.Time   `json:"created_at"`
}

// CASActionOutputFile records one output artifact digest produced by a cached build action.
type CASActionOutputFile struct {
	Path         string `json:"path"`
	Digest       string `json:"digest"`
	SizeBytes    int64  `json:"size_bytes"`
	IsExecutable bool   `json:"is_executable,omitempty"`
}

// CASActionResult maps an action digest (command + input root) to its cached output digests.
type CASActionResult struct {
	ID              string                `json:"action_id"`
	TenantID        string                `json:"tenant_id"`
	RepoID          string                `json:"repo_id"`
	RefScope        string                `json:"ref_scope"`
	RunnerPool      string                `json:"runner_pool"`
	ActionDigest    string                `json:"action_digest"`
	CommandDigest   string                `json:"command_digest"`
	InputRootDigest string                `json:"input_root_digest"`
	PlatformHash    string                `json:"platform_hash,omitempty"`
	OutputFiles     []CASActionOutputFile `json:"output_files"`
	StdoutDigest    string                `json:"stdout_digest,omitempty"`
	StderrDigest    string                `json:"stderr_digest,omitempty"`
	ExitCode        int                   `json:"exit_code"`
	LastAccessedAt  time.Time             `json:"last_accessed_at"`
	CreatedAt       time.Time             `json:"created_at"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

// ValidateSHA256Digest checks that raw is a canonical 64-character lowercase hexadecimal SHA-256 digest.
func ValidateSHA256Digest(raw string) error {
	if len(raw) != 64 {
		return fmt.Errorf("%w: digest must be 64 lowercase hex characters", ErrInvalidArgument)
	}
	for i := range len(raw) {
		c := raw[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: digest must be 64 lowercase hex characters", ErrInvalidArgument)
		}
	}
	return nil
}

// ComputeCASActionDigest derives the canonical SHA-256 action digest from command, input root, and platform hashes.
func ComputeCASActionDigest(commandDigest, inputRootDigest, platformHash string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(commandDigest))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(inputRootDigest))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(platformHash))
	return hex.EncodeToString(h.Sum(nil))
}

func casScopeHash(refScope string) string {
	sum := sha256.Sum256([]byte(refScope))
	return hex.EncodeToString(sum[:8])
}

func casPoolViolatesIsolation(callerPool, entryPool, entryScope string) bool {
	return IsProtectedPool(callerPool) && (IsUntrustedPool(entryPool) || IsPRRefScope(entryScope))
}

func validateCacheWriteScope(claims RuntimeTokenClaims) error {
	if strings.TrimSpace(claims.RefScope) == "" {
		return fmt.Errorf("%w: token missing ref_scope", ErrPermissionDenied)
	}
	if IsUntrustedPool(claims.RunnerPool) {
		if claims.RefScope == claims.DefaultRefScope ||
			strings.HasPrefix(claims.RefScope, "refs/stravin/gate/") ||
			!IsPRRefScope(claims.RefScope) {
			return fmt.Errorf("%w: untrusted-pr pool cannot write to scope %q",
				ErrPoolIsolationViolation, claims.RefScope)
		}
	}
	return nil
}

func validateCASOutputPath(p string) error {
	if p == "" || len(p) > 1024 || strings.ContainsAny(p, "\\\x00") ||
		strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return fmt.Errorf("%w: invalid output file path %q", ErrInvalidArgument, p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: invalid output file path segment in %q", ErrInvalidArgument, p)
		}
	}
	return nil
}

// FindMissingCASBlobsInput requests a batch existence check for up to MaxCASFindMissingDigests digests.
type FindMissingCASBlobsInput struct {
	Digests []CASDigest `json:"digests"`
}

// FindMissingCASBlobsResult returns the subset of requested digests not present in allowed read scopes.
type FindMissingCASBlobsResult struct {
	MissingDigests []CASDigest `json:"missing_digests"`
}

// FindMissingCASBlobs checks blob existence in a single batched store query with strict scope/pool isolation.
func (s *Service) FindMissingCASBlobs(ctx context.Context, claims RuntimeTokenClaims, in FindMissingCASBlobsInput) (FindMissingCASBlobsResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:read"); err != nil {
		return FindMissingCASBlobsResult{}, err
	}
	if len(in.Digests) == 0 {
		return FindMissingCASBlobsResult{}, fmt.Errorf("%w: digests must not be empty", ErrInvalidArgument)
	}
	if len(in.Digests) > MaxCASFindMissingDigests {
		return FindMissingCASBlobsResult{}, fmt.Errorf("%w: digest batch size %d exceeds limit %d",
			ErrInvalidArgument, len(in.Digests), MaxCASFindMissingDigests)
	}

	uniqueHashes := make([]string, 0, len(in.Digests))
	uniqueDigests := make([]CASDigest, 0, len(in.Digests))
	seen := make(map[string]struct{}, len(in.Digests))
	for _, d := range in.Digests {
		if err := ValidateSHA256Digest(d.Hash); err != nil {
			return FindMissingCASBlobsResult{}, err
		}
		if d.SizeBytes < 0 {
			return FindMissingCASBlobsResult{}, fmt.Errorf("%w: size_bytes must be non-negative", ErrInvalidArgument)
		}
		if d.SizeBytes > MaxSingleCacheBytes {
			return FindMissingCASBlobsResult{}, fmt.Errorf("%w: blob exceeds 5 GiB limit", ErrPayloadTooLarge)
		}
		if _, dup := seen[d.Hash]; dup {
			continue
		}
		seen[d.Hash] = struct{}{}
		uniqueHashes = append(uniqueHashes, d.Hash)
		uniqueDigests = append(uniqueDigests, d)
	}

	scopes := AllowedCacheReadScopes(claims)
	if len(scopes) == 0 {
		return FindMissingCASBlobsResult{MissingDigests: uniqueDigests}, nil
	}

	presentRows, err := s.store.FindPresentCASBlobs(ctx, claims.TenantID, claims.RepoID, scopes, uniqueHashes)
	if err != nil {
		return FindMissingCASBlobsResult{}, err
	}

	present := make(map[string]struct{}, len(presentRows))
	for _, b := range presentRows {
		if casPoolViolatesIsolation(claims.RunnerPool, b.RunnerPool, b.RefScope) {
			continue
		}
		present[b.Digest] = struct{}{}
	}

	missing := make([]CASDigest, 0, len(uniqueDigests))
	for _, d := range uniqueDigests {
		if _, ok := present[d.Hash]; !ok {
			missing = append(missing, d)
		}
	}
	return FindMissingCASBlobsResult{MissingDigests: missing}, nil
}

// PresignCASBlobUploadInput reserves a content-addressed blob and requests a direct-to-storage presigned PUT URL.
type PresignCASBlobUploadInput struct {
	SizeBytes int64 `json:"size_bytes"`
}

// PresignCASBlobUploadResult returns a direct presigned PUT URL or indicates the blob is already committed.
type PresignCASBlobUploadResult struct {
	Digest        string     `json:"digest"`
	SizeBytes     int64      `json:"size_bytes"`
	RefScope      string     `json:"ref_scope"`
	AlreadyExists bool       `json:"already_exists"`
	Mode          string     `json:"mode,omitempty"`
	UploadURL     string     `json:"upload_url,omitempty"`
	URLExpiresAt  *time.Time `json:"url_expires_at,omitempty"`
}

// PresignCASBlobUpload reserves a CAS blob in the caller's own ref_scope and mints a direct presigned PUT URL.
func (s *Service) PresignCASBlobUpload(ctx context.Context, claims RuntimeTokenClaims, digest string, in PresignCASBlobUploadInput) (PresignCASBlobUploadResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:write"); err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	if err := validateCacheWriteScope(claims); err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	if err := ValidateSHA256Digest(digest); err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	if in.SizeBytes < 0 {
		return PresignCASBlobUploadResult{}, fmt.Errorf("%w: size_bytes must be non-negative", ErrInvalidArgument)
	}
	if in.SizeBytes > MaxSingleCacheBytes {
		return PresignCASBlobUploadResult{}, fmt.Errorf("%w: blob exceeds 5 GiB limit", ErrPayloadTooLarge)
	}
	if err := validateKeySegment("tenant_id", claims.TenantID); err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	if err := validateObjectKey(claims.RepoID); err != nil {
		return PresignCASBlobUploadResult{}, fmt.Errorf("%w: invalid repo_id", ErrInvalidArgument)
	}

	blobUUID, err := id.NewID()
	if err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	now := time.Now().UTC()
	s3Key := fmt.Sprintf("tenants/%s/repos/%s/cas/%s/%s", claims.TenantID, claims.RepoID, casScopeHash(claims.RefScope), digest)
	if err := validateObjectKey(s3Key); err != nil {
		return PresignCASBlobUploadResult{}, err
	}

	blob := CASBlob{
		ID:             "casb_" + blobUUID,
		TenantID:       claims.TenantID,
		RepoID:         claims.RepoID,
		RefScope:       claims.RefScope,
		RunnerPool:     claims.RunnerPool,
		Digest:         digest,
		SizeBytes:      in.SizeBytes,
		Status:         CacheStatusPending,
		S3Key:          s3Key,
		LastAccessedAt: now,
		CreatedAt:      now,
	}
	stored, alreadyCommitted, err := s.store.ReserveCASBlob(ctx, blob)
	if err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	if alreadyCommitted {
		return PresignCASBlobUploadResult{
			Digest:        stored.Digest,
			SizeBytes:     stored.SizeBytes,
			RefScope:      stored.RefScope,
			AlreadyExists: true,
		}, nil
	}

	uploadURL, exp, err := s.blobs.MintUploadURL(ctx, stored.S3Key, MaxUploadURLTTL)
	if err != nil {
		return PresignCASBlobUploadResult{}, err
	}
	return PresignCASBlobUploadResult{
		Digest:       stored.Digest,
		SizeBytes:    stored.SizeBytes,
		RefScope:     stored.RefScope,
		Mode:         s.blobs.Mode(),
		UploadURL:    uploadURL,
		URLExpiresAt: &exp,
	}, nil
}

// CommitCASBlobInput marks a previously reserved CAS blob as committed after direct-to-storage PUT.
type CommitCASBlobInput struct {
	SizeBytes int64 `json:"size_bytes"`
}

// CommitCASBlob publishes a CAS blob as readable in the caller's own ref_scope and schedules async LRU eviction.
func (s *Service) CommitCASBlob(ctx context.Context, claims RuntimeTokenClaims, digest string, in CommitCASBlobInput) (CASBlob, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:write"); err != nil {
		return CASBlob{}, err
	}
	if err := validateCacheWriteScope(claims); err != nil {
		return CASBlob{}, err
	}
	if err := ValidateSHA256Digest(digest); err != nil {
		return CASBlob{}, err
	}
	if in.SizeBytes < 0 {
		return CASBlob{}, fmt.Errorf("%w: size_bytes must be non-negative", ErrInvalidArgument)
	}
	if in.SizeBytes > MaxSingleCacheBytes {
		return CASBlob{}, fmt.Errorf("%w: blob exceeds 5 GiB limit", ErrPayloadTooLarge)
	}

	committed, err := s.store.CommitCASBlob(ctx, claims.TenantID, claims.RepoID, claims.RefScope, digest, in.SizeBytes)
	if err != nil {
		return CASBlob{}, err
	}
	s.scheduleCASLRUEviction(claims.TenantID, claims.RepoID)
	return committed, nil
}

// CASBlobDownloadResult returns a short-lived direct presigned GET URL for a committed CAS blob.
type CASBlobDownloadResult struct {
	Digest       string    `json:"digest"`
	SizeBytes    int64     `json:"size_bytes"`
	RefScope     string    `json:"ref_scope"`
	DownloadURL  string    `json:"download_url"`
	URLExpiresAt time.Time `json:"url_expires_at"`
}

// GetCASBlobDownloadURL resolves a committed CAS blob across allowed read scopes and mints a direct presigned GET URL.
func (s *Service) GetCASBlobDownloadURL(ctx context.Context, claims RuntimeTokenClaims, digest string) (CASBlobDownloadResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:read"); err != nil {
		return CASBlobDownloadResult{}, err
	}
	if err := ValidateSHA256Digest(digest); err != nil {
		return CASBlobDownloadResult{}, err
	}
	scopes := AllowedCacheReadScopes(claims)
	if len(scopes) == 0 {
		return CASBlobDownloadResult{}, fmt.Errorf("%w: cas blob %s", ErrNotFound, digest)
	}

	blob, ok, err := s.store.LookupCASBlob(ctx, claims.TenantID, claims.RepoID, scopes, digest, IsProtectedPool(claims.RunnerPool))
	if err != nil {
		return CASBlobDownloadResult{}, err
	}
	if !ok || casPoolViolatesIsolation(claims.RunnerPool, blob.RunnerPool, blob.RefScope) {
		return CASBlobDownloadResult{}, fmt.Errorf("%w: cas blob %s", ErrNotFound, digest)
	}

	_ = s.store.TouchCASBlobAccessed(ctx, blob.TenantID, blob.ID, time.Now().UTC())
	dlURL, exp, err := s.blobs.MintDownloadURL(ctx, blob.S3Key, MaxDownloadURLTTL)
	if err != nil {
		return CASBlobDownloadResult{}, err
	}
	return CASBlobDownloadResult{
		Digest:       blob.Digest,
		SizeBytes:    blob.SizeBytes,
		RefScope:     blob.RefScope,
		DownloadURL:  dlURL,
		URLExpiresAt: exp,
	}, nil
}

// PutCASActionResultInput stores an action-result mapping keyed by action digest (command + input root).
type PutCASActionResultInput struct {
	CommandDigest   string                `json:"command_digest"`
	InputRootDigest string                `json:"input_root_digest"`
	PlatformHash    string                `json:"platform_hash,omitempty"`
	OutputFiles     []CASActionOutputFile `json:"output_files"`
	StdoutDigest    string                `json:"stdout_digest,omitempty"`
	StderrDigest    string                `json:"stderr_digest,omitempty"`
	ExitCode        int                   `json:"exit_code"`
}

// GetCASActionResult looks up a cached action result across allowed read scopes with pool isolation.
func (s *Service) GetCASActionResult(ctx context.Context, claims RuntimeTokenClaims, actionDigest string) (CASActionResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:read"); err != nil {
		return CASActionResult{}, err
	}
	if err := ValidateSHA256Digest(actionDigest); err != nil {
		return CASActionResult{}, err
	}
	scopes := AllowedCacheReadScopes(claims)
	if len(scopes) == 0 {
		return CASActionResult{}, fmt.Errorf("%w: action result %s", ErrNotFound, actionDigest)
	}

	res, ok, err := s.store.LookupCASActionResult(ctx, claims.TenantID, claims.RepoID, scopes, actionDigest, IsProtectedPool(claims.RunnerPool))
	if err != nil {
		return CASActionResult{}, err
	}
	if !ok || casPoolViolatesIsolation(claims.RunnerPool, res.RunnerPool, res.RefScope) {
		return CASActionResult{}, fmt.Errorf("%w: action result %s", ErrNotFound, actionDigest)
	}

	_ = s.store.TouchCASActionAccessed(ctx, res.TenantID, res.ID, time.Now().UTC())
	return res, nil
}

// PutCASActionResult persists an action-result mapping in the caller's own ref_scope.
func (s *Service) PutCASActionResult(ctx context.Context, claims RuntimeTokenClaims, actionDigest string, in PutCASActionResultInput) (CASActionResult, error) {
	if err := verifyTokenTenancy(ctx, claims, "cache:write"); err != nil {
		return CASActionResult{}, err
	}
	if err := validateCacheWriteScope(claims); err != nil {
		return CASActionResult{}, err
	}
	if err := ValidateSHA256Digest(actionDigest); err != nil {
		return CASActionResult{}, err
	}
	if err := ValidateSHA256Digest(in.CommandDigest); err != nil {
		return CASActionResult{}, fmt.Errorf("%w: invalid command_digest", ErrInvalidArgument)
	}
	if err := ValidateSHA256Digest(in.InputRootDigest); err != nil {
		return CASActionResult{}, fmt.Errorf("%w: invalid input_root_digest", ErrInvalidArgument)
	}
	if in.StdoutDigest != "" {
		if err := ValidateSHA256Digest(in.StdoutDigest); err != nil {
			return CASActionResult{}, fmt.Errorf("%w: invalid stdout_digest", ErrInvalidArgument)
		}
	}
	if in.StderrDigest != "" {
		if err := ValidateSHA256Digest(in.StderrDigest); err != nil {
			return CASActionResult{}, fmt.Errorf("%w: invalid stderr_digest", ErrInvalidArgument)
		}
	}
	if len(in.OutputFiles) > MaxCASActionOutputFiles {
		return CASActionResult{}, fmt.Errorf("%w: output_files count %d exceeds limit %d",
			ErrInvalidArgument, len(in.OutputFiles), MaxCASActionOutputFiles)
	}
	for _, f := range in.OutputFiles {
		if err := validateCASOutputPath(f.Path); err != nil {
			return CASActionResult{}, err
		}
		if err := ValidateSHA256Digest(f.Digest); err != nil {
			return CASActionResult{}, fmt.Errorf("%w: invalid output file digest for %q", ErrInvalidArgument, f.Path)
		}
		if f.SizeBytes < 0 {
			return CASActionResult{}, fmt.Errorf("%w: negative size_bytes for %q", ErrInvalidArgument, f.Path)
		}
	}

	actionUUID, err := id.NewID()
	if err != nil {
		return CASActionResult{}, err
	}
	now := time.Now().UTC()
	files := make([]CASActionOutputFile, len(in.OutputFiles))
	copy(files, in.OutputFiles)

	res := CASActionResult{
		ID:              "casa_" + actionUUID,
		TenantID:        claims.TenantID,
		RepoID:          claims.RepoID,
		RefScope:        claims.RefScope,
		RunnerPool:      claims.RunnerPool,
		ActionDigest:    actionDigest,
		CommandDigest:   in.CommandDigest,
		InputRootDigest: in.InputRootDigest,
		PlatformHash:    strings.TrimSpace(in.PlatformHash),
		OutputFiles:     files,
		StdoutDigest:    in.StdoutDigest,
		StderrDigest:    in.StderrDigest,
		ExitCode:        in.ExitCode,
		LastAccessedAt:  now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	return s.store.PutCASActionResult(ctx, res)
}

func (s *Service) effectiveCASQuota() int64 {
	if s.casQuota > 0 {
		return s.casQuota
	}
	return s.cacheQuota
}

func (s *Service) scheduleCASLRUEviction(tenantID, repoID string) {
	quota := s.effectiveCASQuota()
	if quota <= 0 || s.casEvictSem == nil {
		return
	}
	select {
	case s.casEvictSem <- struct{}{}:
	default:
		// Another async eviction is already queued/running; skip duplicate work.
		return
	}
	s.casEvictWG.Add(1)
	go func() {
		defer s.casEvictWG.Done()
		defer func() { <-s.casEvictSem }()

		evictCtx, cancel := context.WithTimeout(context.Background(), casEvictTimeout)
		defer cancel()

		evicted, err := s.store.EvictCASBlobsLRU(evictCtx, tenantID, repoID, quota)
		if err != nil {
			slog.Warn("async CAS LRU eviction failed", "tenant_id", tenantID, "repo_id", repoID, "err", err)
			return
		}
		for _, b := range evicted {
			if delErr := s.blobs.DeleteObject(evictCtx, b.S3Key); delErr != nil {
				slog.Warn("failed to delete evicted CAS blob object", "tenant_id", tenantID, "digest", b.Digest, "err", delErr)
			}
		}
	}()
}

// WaitBackground waits for in-flight async background tasks (such as CAS LRU eviction) to finish.
func (s *Service) WaitBackground() {
	s.casEvictWG.Wait()
}
