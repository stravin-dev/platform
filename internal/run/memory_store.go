package run

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// MemoryStore is a thread-safe in-memory Store implementation for fast tests and local mode.
type MemoryStore struct {
	mu           sync.RWMutex
	runs         map[string]WorkflowRun
	jobs         map[string]WorkflowJob
	leases       map[string]RunnerLease
	verdicts     map[string]CheckVerdict
	artifacts    map[string]Artifact
	caches       map[string]CacheEntry
	checkRevs    map[string]int64
	casBlobs     map[string]CASBlob
	casBlobIdx   map[string]string
	casActions   map[string]CASActionResult
	casActionIdx map[string]string
	secrets      map[string]StoredSecret
}

// NewMemoryStore creates an initialized MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		runs:         make(map[string]WorkflowRun),
		jobs:         make(map[string]WorkflowJob),
		leases:       make(map[string]RunnerLease),
		verdicts:     make(map[string]CheckVerdict),
		artifacts:    make(map[string]Artifact),
		caches:       make(map[string]CacheEntry),
		checkRevs:    make(map[string]int64),
		casBlobs:     make(map[string]CASBlob),
		casBlobIdx:   make(map[string]string),
		casActions:   make(map[string]CASActionResult),
		casActionIdx: make(map[string]string),
		secrets:      make(map[string]StoredSecret),
	}
}

func memKey(tenantID, id string) string {
	return tenantID + "\x00" + id
}

func (s *MemoryStore) CreateRun(_ context.Context, r WorkflowRun) (WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(r.TenantID, r.ID)
	if _, exists := s.runs[k]; exists {
		return WorkflowRun{}, fmt.Errorf("%w: run %s already exists", ErrConflict, r.ID)
	}
	if r.RunNumber <= 0 {
		maxNum := 0
		for _, existing := range s.runs {
			if existing.TenantID == r.TenantID && existing.RepoID == r.RepoID && existing.RunNumber > maxNum {
				maxNum = existing.RunNumber
			}
		}
		r.RunNumber = maxNum + 1
	}
	s.runs[k] = r
	return r, nil
}

func (s *MemoryStore) GetRun(_ context.Context, tenantID, runID string) (WorkflowRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.runs[memKey(tenantID, runID)]
	if !ok {
		return WorkflowRun{}, fmt.Errorf("%w: run %s", ErrNotFound, runID)
	}
	return r, nil
}

func (s *MemoryStore) ListRuns(_ context.Context, tenantID string, filter ListRunsFilter) ([]WorkflowRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []WorkflowRun
	for _, r := range s.runs {
		if r.TenantID != tenantID {
			continue
		}
		if filter.RepoID != "" && r.RepoID != filter.RepoID {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if filter.Offset > 0 {
		if filter.Offset >= len(out) {
			return nil, nil
		}
		out = out[filter.Offset:]
	}
	if filter.Limit > 0 && filter.Limit < len(out) {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (s *MemoryStore) UpdateRunStatus(_ context.Context, tenantID, runID string, status RunStatus, conclusion Conclusion, temporalWorkflowID, temporalRunID string) (WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, runID)
	r, ok := s.runs[k]
	if !ok {
		return WorkflowRun{}, fmt.Errorf("%w: run %s", ErrNotFound, runID)
	}
	now := time.Now().UTC()
	r.Status = status
	if conclusion != ConclusionNone {
		r.Conclusion = conclusion
	}
	if temporalWorkflowID != "" {
		r.TemporalWorkflowID = temporalWorkflowID
	}
	if temporalRunID != "" {
		r.TemporalRunID = temporalRunID
	}
	if status == RunStatusInProgress && r.StartedAt == nil {
		r.StartedAt = &now
	}
	if status == RunStatusCompleted || status == RunStatusCancelled {
		r.CompletedAt = &now
	}
	r.UpdatedAt = now
	s.runs[k] = r
	return r, nil
}

func (s *MemoryStore) CreateJobs(_ context.Context, jobs []WorkflowJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range jobs {
		s.jobs[memKey(j.TenantID, j.ID)] = cloneJob(j)
	}
	return nil
}

func (s *MemoryStore) GetJob(_ context.Context, tenantID, jobID string) (WorkflowJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j, ok := s.jobs[memKey(tenantID, jobID)]
	if !ok {
		return WorkflowJob{}, fmt.Errorf("%w: job %s", ErrNotFound, jobID)
	}
	return cloneJob(j), nil
}

func (s *MemoryStore) ListJobsByRun(_ context.Context, tenantID, runID string) ([]WorkflowJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []WorkflowJob
	for _, j := range s.jobs {
		if j.TenantID == tenantID && j.RunID == runID {
			out = append(out, cloneJob(j))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].JobKey < out[j].JobKey
	})
	return out, nil
}

func (s *MemoryStore) UpdateJob(_ context.Context, job WorkflowJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(job.TenantID, job.ID)
	if _, ok := s.jobs[k]; !ok {
		return fmt.Errorf("%w: job %s", ErrNotFound, job.ID)
	}
	job.UpdatedAt = time.Now().UTC()
	s.jobs[k] = cloneJob(job)
	return nil
}

func (s *MemoryStore) SetJobLogObjectKey(_ context.Context, tenantID, jobID, objectKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, jobID)
	j, ok := s.jobs[k]
	if !ok {
		return fmt.Errorf("%w: job %s", ErrNotFound, jobID)
	}
	j.LogObjectKey = objectKey
	j.UpdatedAt = time.Now().UTC()
	s.jobs[k] = j
	return nil
}

func (s *MemoryStore) FindQueuedJobForPool(_ context.Context, tenantID, runnerPool string, labels []string) (WorkflowJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var candidates []WorkflowJob
	for _, j := range s.jobs {
		if j.TenantID != tenantID || j.Status != JobStatusQueued {
			continue
		}
		if j.RunnerPool != runnerPool {
			continue
		}
		if !labelsSatisfied(j.Labels, labels) {
			continue
		}
		candidates = append(candidates, j)
	}
	if len(candidates) == 0 {
		return WorkflowJob{}, fmt.Errorf("%w: no queued job for pool %s", ErrNotFound, runnerPool)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})
	return cloneJob(candidates[0]), nil
}

func labelsSatisfied(required, offered []string) bool {
	if len(required) == 0 {
		return true
	}
	for _, req := range required {
		if !slices.Contains(offered, req) {
			return false
		}
	}
	return true
}

func (s *MemoryStore) CreateLease(_ context.Context, lease RunnerLease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.leases {
		if existing.TenantID == lease.TenantID && existing.JobID == lease.JobID && existing.AttemptID == lease.AttemptID {
			return fmt.Errorf("%w: lease already exists for job %s attempt %s", ErrConflict, lease.JobID, lease.AttemptID)
		}
	}
	s.leases[memKey(lease.TenantID, lease.LeaseID)] = lease
	return nil
}

func (s *MemoryStore) GetLease(_ context.Context, tenantID, leaseID string) (RunnerLease, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	l, ok := s.leases[memKey(tenantID, leaseID)]
	if !ok {
		return RunnerLease{}, fmt.Errorf("%w: lease %s", ErrNotFound, leaseID)
	}
	return l, nil
}

func (s *MemoryStore) UpdateLease(_ context.Context, lease RunnerLease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(lease.TenantID, lease.LeaseID)
	if _, ok := s.leases[k]; !ok {
		return fmt.Errorf("%w: lease %s", ErrNotFound, lease.LeaseID)
	}
	s.leases[k] = lease
	return nil
}

func (s *MemoryStore) ListActiveLeasesByRun(_ context.Context, tenantID, runID string) ([]RunnerLease, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []RunnerLease
	for _, l := range s.leases {
		if l.TenantID == tenantID && l.RunID == runID && l.State == LeaseStateActive {
			out = append(out, l)
		}
	}
	return out, nil
}

func (s *MemoryStore) RecordVerdict(_ context.Context, v CheckVerdict) error {
	v = normalizeVerdictProvenance(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verdicts[memKey(v.TenantID, v.ID)] = v
	return nil
}

func (s *MemoryStore) FindReusableVerdict(_ context.Context, key TreeOIDReuseKey) (CheckVerdict, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best CheckVerdict
	found := false
	for _, v := range s.verdicts {
		if v.TenantID != key.TenantID ||
			v.RepoID != key.RepoID ||
			v.TreeOID != key.TreeOID ||
			v.CheckName != key.CheckName ||
			v.AppID != key.AppID ||
			v.RunnerPool != key.RunnerPool {
			continue
		}
		if key.CheckBindingDigest != "" {
			if v.CheckBindingDigest != key.CheckBindingDigest || v.WorkflowSourceOID != key.WorkflowSourceOID {
				continue
			}
		} else if v.PolicyVersion != key.PolicyVersion {
			continue
		}
		if v.Conclusion != ConclusionSuccess {
			continue
		}
		if !found || v.CreatedAt.After(best.CreatedAt) {
			best = v
			found = true
		}
	}
	return best, found, nil
}

func (s *MemoryStore) ListVerdictsByRun(_ context.Context, tenantID, runID string) ([]CheckVerdict, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []CheckVerdict
	for _, v := range s.verdicts {
		if v.TenantID == tenantID && v.RunID == runID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func commitRevKey(tenantID, repoID, commitOID string) string {
	return tenantID + "\x00" + repoID + "\x00" + commitOID
}

func (s *MemoryStore) BumpCommitChecksStateRev(_ context.Context, tenantID, repoID, commitOID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := commitRevKey(tenantID, repoID, commitOID)
	s.checkRevs[k]++
	return s.checkRevs[k], nil
}

func (s *MemoryStore) ListCommitChecks(_ context.Context, tenantID, repoID, commitOID string) (CommitChecksResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rev := s.checkRevs[commitRevKey(tenantID, repoID, commitOID)]
	latest := make(map[string]CommitCheckStatus)

	for _, v := range s.verdicts {
		if v.TenantID != tenantID || v.RepoID != repoID || v.CommitOID != commitOID {
			continue
		}
		poolClass := v.RunnerPoolClass
		if poolClass == "" {
			poolClass = ClassifyRunnerPool(v.RunnerPool)
		}
		digest := v.CheckBindingDigest
		if digest == "" {
			digest = ComputeCheckBindingDigest(CheckBinding{
				AppID:           v.AppID,
				CheckName:       v.CheckName,
				RunnerPoolClass: poolClass,
				WorkflowPath:    v.WorkflowPath,
				WorkflowSource:  v.WorkflowSource,
			})
		}
		k := v.CheckName + "\x00" + digest
		status := verdictStatus(v.Conclusion)
		cand := CommitCheckStatus{
			CheckName:          v.CheckName,
			Status:             status,
			Conclusion:         v.Conclusion,
			RunID:              v.RunID,
			VerdictID:          v.ID,
			AppID:              v.AppID,
			WorkflowPath:       v.WorkflowPath,
			WorkflowSource:     v.WorkflowSource,
			WorkflowSourceOID:  v.WorkflowSourceOID,
			RunnerPool:         v.RunnerPool,
			RunnerPoolClass:    poolClass,
			TriggerEvent:       v.TriggerEvent,
			CheckBindingDigest: digest,
			ReusedFromTreeOID:  v.ReusedFromTreeOID,
			UpdatedAt:          v.CreatedAt,
		}
		prev, ok := latest[k]
		if !ok || cand.UpdatedAt.After(prev.UpdatedAt) || (cand.UpdatedAt.Equal(prev.UpdatedAt) && cand.VerdictID > prev.VerdictID) {
			latest[k] = cand
		}
	}

	// Include active non-terminal jobs (QUEUED / LEASED / IN_PROGRESS) for this commit.
	for _, j := range s.jobs {
		if j.TenantID != tenantID || j.RepoID != repoID {
			continue
		}
		if j.Status != JobStatusQueued && j.Status != JobStatusLeased && j.Status != JobStatusInProgress {
			continue
		}
		wfRun, ok := s.runs[memKey(tenantID, j.RunID)]
		if !ok || wfRun.CommitOID != commitOID {
			continue
		}
		appID := wfRun.AppID
		if appID == "" {
			appID = DefaultAppID
		}
		wfSource := NormalizeWorkflowSource(wfRun.WorkflowSource, wfRun.TriggerEvent)
		poolClass := ClassifyRunnerPool(j.RunnerPool)
		digest := ComputeCheckBindingDigest(CheckBinding{
			AppID:           appID,
			CheckName:       j.JobKey,
			RunnerPoolClass: poolClass,
			WorkflowPath:    wfRun.WorkflowPath,
			WorkflowSource:  wfSource,
		})
		conc := ConclusionQueued
		status := string(JobStatusQueued)
		if j.Status == JobStatusLeased || j.Status == JobStatusInProgress {
			conc = ConclusionInProgress
			status = string(JobStatusInProgress)
		}
		k := j.JobKey + "\x00" + digest
		cand := CommitCheckStatus{
			CheckName:          j.JobKey,
			Status:             status,
			Conclusion:         conc,
			RunID:              j.RunID,
			JobID:              j.ID,
			AppID:              appID,
			WorkflowPath:       wfRun.WorkflowPath,
			WorkflowSource:     wfSource,
			WorkflowSourceOID:  wfRun.WorkflowSourceOID,
			RunnerPool:         j.RunnerPool,
			RunnerPoolClass:    poolClass,
			TriggerEvent:       wfRun.TriggerEvent,
			CheckBindingDigest: digest,
			UpdatedAt:          j.UpdatedAt,
		}
		prev, exists := latest[k]
		if !exists || cand.UpdatedAt.After(prev.UpdatedAt) {
			latest[k] = cand
		}
	}

	checks := make([]CommitCheckStatus, 0, len(latest))
	for _, c := range latest {
		checks = append(checks, c)
	}
	sort.Slice(checks, func(i, j int) bool {
		if checks[i].CheckName != checks[j].CheckName {
			return checks[i].CheckName < checks[j].CheckName
		}
		return checks[i].CheckBindingDigest < checks[j].CheckBindingDigest
	})

	return CommitChecksResult{
		TenantID:       tenantID,
		RepoID:         repoID,
		CommitOID:      commitOID,
		ChecksStateRev: rev,
		Checks:         checks,
	}, nil
}

func (s *MemoryStore) CreateArtifact(_ context.Context, art Artifact, overwrite bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, existing := range s.artifacts {
		if existing.TenantID == art.TenantID && existing.RepoID == art.RepoID && existing.RunID == art.RunID && existing.Name == art.Name {
			if !overwrite {
				return fmt.Errorf("%w: artifact %q already exists in run %s", ErrArtifactAlreadyExists, art.Name, art.RunID)
			}
			delete(s.artifacts, k)
		}
	}
	s.artifacts[memKey(art.TenantID, art.ID)] = art
	return nil
}

func (s *MemoryStore) GetArtifact(_ context.Context, tenantID, artifactID string) (Artifact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.artifacts[memKey(tenantID, artifactID)]
	if !ok {
		return Artifact{}, fmt.Errorf("%w: artifact %s", ErrNotFound, artifactID)
	}
	return a, nil
}

func (s *MemoryStore) FinalizeArtifact(_ context.Context, tenantID, artifactID, uploadID, archiveSHA256 string, totalBytes, uncompressedBytes int64, fileCount int, manifest []ArtifactManifestEntry) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, artifactID)
	a, ok := s.artifacts[k]
	if !ok {
		return Artifact{}, fmt.Errorf("%w: artifact %s", ErrNotFound, artifactID)
	}
	if a.UploadID != uploadID {
		return Artifact{}, fmt.Errorf("%w: upload_id mismatch", ErrInvalidArgument)
	}
	a.Status = ArtifactStatusReady
	a.ArchiveSHA256 = archiveSHA256
	a.TotalBytes = totalBytes
	a.UncompressedBytes = uncompressedBytes
	a.FileCount = fileCount
	a.Manifest = append([]ArtifactManifestEntry(nil), manifest...)
	a.UpdatedAt = time.Now().UTC()
	s.artifacts[k] = a
	return a, nil
}

func (s *MemoryStore) ListArtifacts(_ context.Context, tenantID, runID, nameFilter string) ([]Artifact, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Artifact
	for _, a := range s.artifacts {
		if a.TenantID != tenantID || a.RunID != runID || a.Status != ArtifactStatusReady {
			continue
		}
		if nameFilter != "" {
			matched, err := path.Match(nameFilter, a.Name)
			if err != nil {
				if a.Name != nameFilter {
					continue
				}
			} else if !matched && a.Name != nameFilter {
				continue
			}
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) LookupCacheExact(_ context.Context, tenantID, repoID, refScope, version, primaryKey string) (CacheEntry, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.caches {
		if c.TenantID == tenantID &&
			c.RepoID == repoID &&
			c.RefScope == refScope &&
			c.Version == version &&
			c.PrimaryKey == primaryKey &&
			c.Status == CacheStatusCommitted {
			return c, true, nil
		}
	}
	return CacheEntry{}, false, nil
}

func (s *MemoryStore) LookupCachePrefix(_ context.Context, tenantID, repoID, refScope, version, keyPrefix string) (CacheEntry, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best CacheEntry
	found := false
	for _, c := range s.caches {
		if c.TenantID != tenantID ||
			c.RepoID != repoID ||
			c.RefScope != refScope ||
			c.Version != version ||
			c.Status != CacheStatusCommitted {
			continue
		}
		if !strings.HasPrefix(c.PrimaryKey, keyPrefix) {
			continue
		}
		if !found || cacheCommittedAfter(c, best) {
			best = c
			found = true
		}
	}
	return best, found, nil
}

func cacheCommittedAfter(a, b CacheEntry) bool {
	var ta, tb time.Time
	if a.CommittedAt != nil {
		ta = *a.CommittedAt
	}
	if b.CommittedAt != nil {
		tb = *b.CommittedAt
	}
	if !ta.Equal(tb) {
		return ta.After(tb)
	}
	return a.ID > b.ID
}

func (s *MemoryStore) TouchCacheAccessed(_ context.Context, tenantID, cacheID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, cacheID)
	c, ok := s.caches[k]
	if !ok {
		return nil
	}
	c.LastAccessedAt = at
	s.caches[k] = c
	return nil
}

func (s *MemoryStore) ReserveCache(_ context.Context, entry CacheEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.caches {
		if existing.TenantID == entry.TenantID &&
			existing.RepoID == entry.RepoID &&
			existing.RefScope == entry.RefScope &&
			existing.Version == entry.Version &&
			existing.PrimaryKey == entry.PrimaryKey {
			if existing.Status == CacheStatusCommitted {
				return fmt.Errorf("%w: key %q already committed", ErrCacheAlreadyExists, entry.PrimaryKey)
			}
			return fmt.Errorf("%w: key %q reservation in flight", ErrCacheReservationInFlight, entry.PrimaryKey)
		}
	}
	s.caches[memKey(entry.TenantID, entry.ID)] = entry
	return nil
}

func (s *MemoryStore) GetCacheEntry(_ context.Context, tenantID, cacheID string) (CacheEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.caches[memKey(tenantID, cacheID)]
	if !ok {
		return CacheEntry{}, fmt.Errorf("%w: cache %s", ErrNotFound, cacheID)
	}
	return c, nil
}

func (s *MemoryStore) CommitCache(_ context.Context, tenantID, cacheID, uploadID, archiveSHA256 string, totalBytes int64) (CacheEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, cacheID)
	c, ok := s.caches[k]
	if !ok {
		return CacheEntry{}, fmt.Errorf("%w: cache %s", ErrNotFound, cacheID)
	}
	if c.UploadID != uploadID {
		return CacheEntry{}, fmt.Errorf("%w: upload_id mismatch", ErrInvalidArgument)
	}
	now := time.Now().UTC()
	c.Status = CacheStatusCommitted
	c.ArchiveSHA256 = archiveSHA256
	c.TotalBytes = totalBytes
	c.CommittedAt = &now
	c.LastAccessedAt = now
	s.caches[k] = c
	return c, nil
}

func (s *MemoryStore) EvictCacheLRU(_ context.Context, tenantID, repoID string, quotaBytes int64) ([]CacheEntry, error) {
	if quotaBytes <= 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var entries []CacheEntry
	var total int64
	for _, c := range s.caches {
		if c.TenantID == tenantID && c.RepoID == repoID && c.Status == CacheStatusCommitted {
			entries = append(entries, c)
			total += c.TotalBytes
		}
	}
	if total <= quotaBytes {
		return nil, nil
	}

	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].LastAccessedAt.Equal(entries[j].LastAccessedAt) {
			return entries[i].LastAccessedAt.Before(entries[j].LastAccessedAt)
		}
		return entries[i].ID < entries[j].ID
	})

	target := (quotaBytes * 90) / 100
	var evicted []CacheEntry
	for _, e := range entries {
		if total <= target {
			break
		}
		delete(s.caches, memKey(e.TenantID, e.ID))
		total -= e.TotalBytes
		evicted = append(evicted, e)
	}
	return evicted, nil
}

func casScopeKey(tenantID, repoID, refScope, digest string) string {
	return tenantID + "\x00" + repoID + "\x00" + refScope + "\x00" + digest
}

func (s *MemoryStore) FindPresentCASBlobs(_ context.Context, tenantID, repoID string, refScopes, digests []string) ([]CASBlob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]CASBlob, 0, len(digests))
	for _, sc := range refScopes {
		for _, dg := range digests {
			mk, ok := s.casBlobIdx[casScopeKey(tenantID, repoID, sc, dg)]
			if !ok {
				continue
			}
			b, exists := s.casBlobs[mk]
			if exists && b.Status == CacheStatusCommitted {
				out = append(out, b)
			}
		}
	}
	return out, nil
}

func (s *MemoryStore) LookupCASBlob(_ context.Context, tenantID, repoID string, refScopes []string, digest string, excludeUntrusted bool) (CASBlob, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, sc := range refScopes {
		mk, ok := s.casBlobIdx[casScopeKey(tenantID, repoID, sc, digest)]
		if !ok {
			continue
		}
		b, exists := s.casBlobs[mk]
		if !exists || b.Status != CacheStatusCommitted {
			continue
		}
		if excludeUntrusted && (IsUntrustedPool(b.RunnerPool) || IsPRRefScope(b.RefScope)) {
			continue
		}
		return b, true, nil
	}
	return CASBlob{}, false, nil
}

func (s *MemoryStore) TouchCASBlobAccessed(_ context.Context, tenantID, blobID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, blobID)
	b, ok := s.casBlobs[k]
	if !ok {
		return nil
	}
	b.LastAccessedAt = at
	s.casBlobs[k] = b
	return nil
}

func (s *MemoryStore) ReserveCASBlob(_ context.Context, blob CASBlob) (CASBlob, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idxKey := casScopeKey(blob.TenantID, blob.RepoID, blob.RefScope, blob.Digest)
	if existingKey, ok := s.casBlobIdx[idxKey]; ok {
		if existing, exists := s.casBlobs[existingKey]; exists {
			return existing, existing.Status == CacheStatusCommitted, nil
		}
	}
	mk := memKey(blob.TenantID, blob.ID)
	s.casBlobs[mk] = blob
	s.casBlobIdx[idxKey] = mk
	return blob, false, nil
}

func (s *MemoryStore) CommitCASBlob(_ context.Context, tenantID, repoID, refScope, digest string, sizeBytes int64) (CASBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idxKey := casScopeKey(tenantID, repoID, refScope, digest)
	mk, ok := s.casBlobIdx[idxKey]
	if !ok {
		return CASBlob{}, fmt.Errorf("%w: cas blob %s", ErrNotFound, digest)
	}
	b, exists := s.casBlobs[mk]
	if !exists {
		return CASBlob{}, fmt.Errorf("%w: cas blob %s", ErrNotFound, digest)
	}
	now := time.Now().UTC()
	b.Status = CacheStatusCommitted
	b.SizeBytes = sizeBytes
	if b.CommittedAt == nil {
		b.CommittedAt = &now
	}
	b.LastAccessedAt = now
	s.casBlobs[mk] = b
	return b, nil
}

func (s *MemoryStore) EvictCASBlobsLRU(_ context.Context, tenantID, repoID string, quotaBytes int64) ([]CASBlob, error) {
	if quotaBytes <= 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var entries []CASBlob
	var total int64
	for _, b := range s.casBlobs {
		if b.TenantID == tenantID && b.RepoID == repoID && b.Status == CacheStatusCommitted {
			entries = append(entries, b)
			total += b.SizeBytes
		}
	}
	if total <= quotaBytes {
		return nil, nil
	}

	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].LastAccessedAt.Equal(entries[j].LastAccessedAt) {
			return entries[i].LastAccessedAt.Before(entries[j].LastAccessedAt)
		}
		return entries[i].ID < entries[j].ID
	})

	target := (quotaBytes * 90) / 100
	var evicted []CASBlob
	for _, b := range entries {
		if total <= target {
			break
		}
		delete(s.casBlobs, memKey(b.TenantID, b.ID))
		delete(s.casBlobIdx, casScopeKey(b.TenantID, b.RepoID, b.RefScope, b.Digest))
		total -= b.SizeBytes
		evicted = append(evicted, b)
	}
	return evicted, nil
}

func (s *MemoryStore) LookupCASActionResult(_ context.Context, tenantID, repoID string, refScopes []string, actionDigest string, excludeUntrusted bool) (CASActionResult, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, sc := range refScopes {
		mk, ok := s.casActionIdx[casScopeKey(tenantID, repoID, sc, actionDigest)]
		if !ok {
			continue
		}
		res, exists := s.casActions[mk]
		if !exists {
			continue
		}
		if excludeUntrusted && (IsUntrustedPool(res.RunnerPool) || IsPRRefScope(res.RefScope)) {
			continue
		}
		return cloneCASActionResult(res), true, nil
	}
	return CASActionResult{}, false, nil
}

func (s *MemoryStore) TouchCASActionAccessed(_ context.Context, tenantID, actionID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memKey(tenantID, actionID)
	res, ok := s.casActions[k]
	if !ok {
		return nil
	}
	res.LastAccessedAt = at
	s.casActions[k] = res
	return nil
}

func (s *MemoryStore) PutCASActionResult(_ context.Context, result CASActionResult) (CASActionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idxKey := casScopeKey(result.TenantID, result.RepoID, result.RefScope, result.ActionDigest)
	if existingKey, ok := s.casActionIdx[idxKey]; ok {
		if existing, exists := s.casActions[existingKey]; exists {
			result.ID = existing.ID
			result.CreatedAt = existing.CreatedAt
		}
	}
	stored := cloneCASActionResult(result)
	mk := memKey(stored.TenantID, stored.ID)
	s.casActions[mk] = stored
	s.casActionIdx[idxKey] = mk
	return cloneCASActionResult(stored), nil
}

func cloneCASActionResult(r CASActionResult) CASActionResult {
	out := r
	if r.OutputFiles != nil {
		out.OutputFiles = make([]CASActionOutputFile, len(r.OutputFiles))
		copy(out.OutputFiles, r.OutputFiles)
	}
	return out
}

func cloneJob(j WorkflowJob) WorkflowJob {
	out := j
	if j.Labels != nil {
		out.Labels = append([]string(nil), j.Labels...)
	}
	if j.Needs != nil {
		out.Needs = append([]string(nil), j.Needs...)
	}
	if j.Matrix != nil {
		out.Matrix = make(map[string]string, len(j.Matrix))
		for k, v := range j.Matrix {
			out.Matrix[k] = v
		}
	}
	if j.Outputs != nil {
		out.Outputs = make(map[string]string, len(j.Outputs))
		for k, v := range j.Outputs {
			out.Outputs[k] = v
		}
	}
	return out
}

func secretMemKey(tenantID string, scope SecretScope, scopeID, name string) string {
	return tenantID + "\x00" + string(scope) + "\x00" + scopeID + "\x00" + name
}

func (s *MemoryStore) UpsertSecret(_ context.Context, secret StoredSecret) (SecretMetadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := secretMemKey(secret.TenantID, secret.Scope, secret.ScopeID, secret.Name)
	stored := StoredSecret{
		SecretMetadata: secret.SecretMetadata,
		Ciphertext:     append([]byte(nil), secret.Ciphertext...),
	}
	if existing, ok := s.secrets[k]; ok {
		stored.ID = existing.ID
		stored.CreatedAt = existing.CreatedAt
	}
	s.secrets[k] = stored
	return stored.SecretMetadata, nil
}

func (s *MemoryStore) ListSecrets(_ context.Context, tenantID string, scope SecretScope, scopeID string) ([]SecretMetadata, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []SecretMetadata
	for _, sec := range s.secrets {
		if sec.TenantID != tenantID || sec.Scope != scope || sec.ScopeID != scopeID {
			continue
		}
		out = append(out, sec.SecretMetadata)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *MemoryStore) GetSecret(_ context.Context, tenantID string, scope SecretScope, scopeID, name string) (StoredSecret, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sec, ok := s.secrets[secretMemKey(tenantID, scope, scopeID, name)]
	if !ok {
		return StoredSecret{}, fmt.Errorf("%w: secret %s", ErrNotFound, name)
	}
	return StoredSecret{
		SecretMetadata: sec.SecretMetadata,
		Ciphertext:     append([]byte(nil), sec.Ciphertext...),
	}, nil
}

func (s *MemoryStore) DeleteSecret(_ context.Context, tenantID string, scope SecretScope, scopeID, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := secretMemKey(tenantID, scope, scopeID, name)
	if _, ok := s.secrets[k]; !ok {
		return fmt.Errorf("%w: secret %s", ErrNotFound, name)
	}
	delete(s.secrets, k)
	return nil
}
