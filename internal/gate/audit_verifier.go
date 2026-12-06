package gate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"stravin.dev/platform/pkg/id"
)

const (
	// DefaultVerifierInterval is the hourly incremental verification cadence (ADR-0007 §4.3).
	DefaultVerifierInterval = time.Hour

	// DefaultVerifierPageSize bounds per-query row fetches when scanning (last_verified_seq, checkpoint_seq].
	DefaultVerifierPageSize = 500
)

// ScopeOwnersResolver optionally resolves owner/admin principal IDs to receive high-priority
// governance and audit verification alerts via stravin-notify.
type ScopeOwnersResolver func(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) []string

// AuditVerificationFailure describes a single detected chain or checkpoint integrity violation.
type AuditVerificationFailure struct {
	ChainID      string           `json:"chain_id"`
	TableName    AuditTableName   `json:"table_name,omitempty"`
	ScopeType    RulesetScopeType `json:"scope_type,omitempty"`
	ScopeID      string           `json:"scope_id,omitempty"`
	ExpectedSeq  int64            `json:"expected_seq,omitempty"`
	ActualSeq    int64            `json:"actual_seq,omitempty"`
	ExpectedHash string           `json:"expected_hash,omitempty"`
	ActualHash   string           `json:"actual_hash,omitempty"`
	Reason       string           `json:"reason"`
}

// AuditVerificationReport summarizes one incremental or full-genesis verification pass.
type AuditVerificationReport struct {
	TenantID      string                     `json:"tenant_id"`
	Mode          string                     `json:"mode"` // incremental | genesis
	CheckpointID  string                     `json:"checkpoint_id,omitempty"`
	MerkleRoot    string                     `json:"merkle_root,omitempty"`
	ChainsChecked int                        `json:"chains_checked"`
	RowsVerified  int                        `json:"rows_verified"`
	Passed        bool                       `json:"passed"`
	Failures      []AuditVerificationFailure `json:"failures,omitempty"`
	VerifiedAt    time.Time                  `json:"verified_at"`
}

// AuditVerifierConfig configures the hourly incremental and compliance-export audit verifier.
type AuditVerifierConfig struct {
	Interval       time.Duration
	PageSize       int
	Events         *GateEventPublisher
	OwnersResolver ScopeOwnersResolver
	Logger         *slog.Logger
	Now            func() time.Time
}

// AuditVerifier verifies audit hash chains incrementally over (last_verified_seq, checkpoint_seq]
// against the latest KMS-signed S3 Object Lock Merkle checkpoint (ADR-0007 §4.3), and provides
// an explicit full-genesis recomputation helper for compliance exports and operator audits.
type AuditVerifier struct {
	store          AuditStore
	signer         KMSSigner
	objectLock     ObjectLockStore
	events         *GateEventPublisher
	ownersResolver ScopeOwnersResolver
	interval       time.Duration
	pageSize       int
	logger         *slog.Logger
	now            func() time.Time
}

// NewAuditVerifier constructs an AuditVerifier.
func NewAuditVerifier(store AuditStore, signer KMSSigner, objectLock ObjectLockStore, cfg AuditVerifierConfig) *AuditVerifier {
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultVerifierInterval
	}
	pageSize := cfg.PageSize
	if pageSize <= 0 {
		pageSize = DefaultVerifierPageSize
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &AuditVerifier{
		store:          store,
		signer:         signer,
		objectLock:     objectLock,
		events:         cfg.Events,
		ownersResolver: cfg.OwnersResolver,
		interval:       interval,
		pageSize:       pageSize,
		logger:         logger,
		now:            nowFn,
	}
}

// Start runs the hourly incremental verifier loop across all tenants until ctx is canceled.
func (v *AuditVerifier) Start(ctx context.Context) error {
	ticker := time.NewTicker(v.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if _, err := v.VerifyAllTenantsIncremental(ctx); err != nil {
				v.logger.ErrorContext(ctx, "scheduled audit verifier cycle failed", "err", err)
			}
		}
	}
}

// VerifyAllTenantsIncremental runs VerifyTenantIncremental for every tenant with audit chains.
func (v *AuditVerifier) VerifyAllTenantsIncremental(ctx context.Context) ([]*AuditVerificationReport, error) {
	tenants, err := v.store.ListAuditTenants(ctx)
	if err != nil {
		return nil, err
	}
	reports := make([]*AuditVerificationReport, 0, len(tenants))
	for _, tid := range tenants {
		rep, vErr := v.VerifyTenantIncremental(ctx, tid)
		if vErr != nil {
			return reports, vErr
		}
		reports = append(reports, rep)
	}
	return reports, nil
}

// VerifyTenantIncremental checks strictly (last_verified_seq, checkpoint_seq] for every chain
// anchored in the tenant's latest Object Lock checkpoint, advancing last_verified_seq,
// last_verified_hash, last_verified_at, and last_checkpoint_id in one batched store update.
// Never performs a full-table scan. Emits high-priority gate.audit.verification_failed on any violation.
func (v *AuditVerifier) VerifyTenantIncremental(ctx context.Context, tenantID string) (*AuditVerificationReport, error) {
	return v.verifyTenant(ctx, tenantID, false)
}

// VerifyTenantFromGenesis performs a full recomputation from genesis (seq = 1) for explicit
// compliance exports and operator-requested audits (ADR-0007 §4.3).
func (v *AuditVerifier) VerifyTenantFromGenesis(ctx context.Context, tenantID string) (*AuditVerificationReport, error) {
	return v.verifyTenant(ctx, tenantID, true)
}

func (v *AuditVerifier) verifyTenant(ctx context.Context, tenantID string, fullGenesis bool) (*AuditVerificationReport, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}
	if v.store == nil || v.signer == nil || v.objectLock == nil {
		return nil, fmt.Errorf("%w: store, signer, and objectLock are required", ErrInvalidArgument)
	}
	mode := "incremental"
	if fullGenesis {
		mode = "genesis"
	}
	now := v.now().UTC().Truncate(time.Microsecond)
	report := &AuditVerificationReport{
		TenantID:   tenantID,
		Mode:       mode,
		Passed:     true,
		VerifiedAt: now,
	}

	cp, err := v.objectLock.GetLatestCheckpoint(ctx, tenantID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return report, nil
		}
		return nil, fmt.Errorf("load latest checkpoint: %w", err)
	}
	report.CheckpointID = cp.Payload.CheckpointID
	report.MerkleRoot = cp.Payload.MerkleRoot

	if err := VerifyCheckpointManifest(ctx, v.signer, cp); err != nil {
		report.Passed = false
		report.Failures = append(report.Failures, AuditVerificationFailure{
			ChainID:      "checkpoint:" + cp.Payload.CheckpointID,
			ExpectedHash: cp.Payload.MerkleRoot,
			Reason:       err.Error(),
		})
		v.emitVerificationFailed(ctx, report)
		return report, nil
	}

	heads, err := v.store.ListAuditChainHeads(ctx, tenantID, "", "")
	if err != nil {
		return nil, fmt.Errorf("list audit chain heads: %w", err)
	}
	headByID := make(map[string]*AuditChainHead, len(heads))
	for _, h := range heads {
		headByID[h.ID] = h
	}

	var updates []AuditChainVerificationUpdate
	for _, entry := range cp.Payload.Chains {
		report.ChainsChecked++
		head := headByID[entry.ChainID]

		var startSeq int64
		startHash := ComputeGenesisHash(tenantID, entry.ChainID)
		if !fullGenesis && head != nil && head.LastVerifiedSeq > 0 {
			startSeq = head.LastVerifiedSeq
			startHash = head.LastVerifiedHash
		}

		if entry.ToSeq < startSeq {
			report.Passed = false
			report.Failures = append(report.Failures, AuditVerificationFailure{
				ChainID:      entry.ChainID,
				TableName:    entry.TableName,
				ScopeType:    entry.ScopeType,
				ScopeID:      entry.ScopeID,
				ExpectedSeq:  startSeq,
				ActualSeq:    entry.ToSeq,
				ExpectedHash: startHash,
				ActualHash:   entry.HeadHash,
				Reason:       "checkpoint sequence rolled back below last_verified_seq",
			})
			continue
		}

		if entry.ToSeq == startSeq {
			if startHash != entry.HeadHash {
				report.Passed = false
				report.Failures = append(report.Failures, AuditVerificationFailure{
					ChainID:      entry.ChainID,
					TableName:    entry.TableName,
					ScopeType:    entry.ScopeType,
					ScopeID:      entry.ScopeID,
					ExpectedSeq:  entry.ToSeq,
					ActualSeq:    startSeq,
					ExpectedHash: entry.HeadHash,
					ActualHash:   startHash,
					Reason:       "last_verified_hash disagrees with anchored checkpoint head_hash",
				})
				continue
			}
			updates = append(updates, AuditChainVerificationUpdate{
				ChainID:          entry.ChainID,
				LastVerifiedSeq:  entry.ToSeq,
				LastVerifiedHash: entry.HeadHash,
				LastVerifiedAt:   now,
				LastCheckpointID: cp.Payload.CheckpointID,
			})
			continue
		}

		rowsChecked, fail := v.verifyChainRange(ctx, tenantID, entry, startSeq, startHash)
		report.RowsVerified += rowsChecked
		if fail != nil {
			report.Passed = false
			report.Failures = append(report.Failures, *fail)
			continue
		}
		updates = append(updates, AuditChainVerificationUpdate{
			ChainID:          entry.ChainID,
			LastVerifiedSeq:  entry.ToSeq,
			LastVerifiedHash: entry.HeadHash,
			LastVerifiedAt:   now,
			LastCheckpointID: cp.Payload.CheckpointID,
		})
	}

	if !fullGenesis && len(updates) > 0 {
		if err := v.store.UpdateAuditChainHeadsVerification(ctx, tenantID, updates); err != nil {
			return nil, fmt.Errorf("update chain verification cursors: %w", err)
		}
	}

	if !report.Passed {
		v.emitVerificationFailed(ctx, report)
	}
	return report, nil
}

func (v *AuditVerifier) verifyChainRange(
	ctx context.Context,
	tenantID string,
	entry CheckpointChainEntry,
	startSeq int64,
	startHash string,
) (int, *AuditVerificationFailure) {
	cursor := startSeq
	expectedSeq := startSeq + 1
	expectedPrev := startHash
	rowsChecked := 0

	for cursor < entry.ToSeq {
		switch entry.TableName {
		case AuditTableRuleEvaluations:
			rows, err := v.store.ListRuleEvaluationsInRange(ctx, tenantID, entry.ScopeID, entry.ChainPartition, cursor, entry.ToSeq, v.pageSize)
			if err != nil {
				return rowsChecked, &AuditVerificationFailure{
					ChainID:     entry.ChainID,
					TableName:   entry.TableName,
					ScopeType:   entry.ScopeType,
					ScopeID:     entry.ScopeID,
					ExpectedSeq: expectedSeq,
					Reason:      fmt.Sprintf("query rule_evaluations range: %v", err),
				}
			}
			if len(rows) == 0 {
				return rowsChecked, &AuditVerificationFailure{
					ChainID:      entry.ChainID,
					TableName:    entry.TableName,
					ScopeType:    entry.ScopeType,
					ScopeID:      entry.ScopeID,
					ExpectedSeq:  entry.ToSeq,
					ActualSeq:    cursor,
					ExpectedHash: entry.HeadHash,
					ActualHash:   expectedPrev,
					Reason:       "missing or deleted rule_evaluations rows before checkpoint_seq",
				}
			}
			for _, row := range rows {
				rowsChecked++
				if row.ChainSeq != expectedSeq {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:     entry.ChainID,
						TableName:   entry.TableName,
						ScopeType:   entry.ScopeType,
						ScopeID:     entry.ScopeID,
						ExpectedSeq: expectedSeq,
						ActualSeq:   row.ChainSeq,
						Reason:      "rule_evaluations chain_seq gap or out-of-order row",
					}
				}
				if row.PrevEventHash != expectedPrev {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:      entry.ChainID,
						TableName:    entry.TableName,
						ScopeType:    entry.ScopeType,
						ScopeID:      entry.ScopeID,
						ExpectedSeq:  row.ChainSeq,
						ActualSeq:    row.ChainSeq,
						ExpectedHash: expectedPrev,
						ActualHash:   row.PrevEventHash,
						Reason:       "rule_evaluations prev_event_hash link broken",
					}
				}
				canon, err := CanonicalRuleEvaluationPayload(row)
				if err != nil {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:     entry.ChainID,
						TableName:   entry.TableName,
						ScopeType:   entry.ScopeType,
						ScopeID:     entry.ScopeID,
						ExpectedSeq: row.ChainSeq,
						ActualSeq:   row.ChainSeq,
						Reason:      fmt.Sprintf("canonicalize rule_evaluations row: %v", err),
					}
				}
				wantHash := ComputeChainedEventHash(expectedPrev, canon)
				if row.EventHash != wantHash {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:      entry.ChainID,
						TableName:    entry.TableName,
						ScopeType:    entry.ScopeType,
						ScopeID:      entry.ScopeID,
						ExpectedSeq:  row.ChainSeq,
						ActualSeq:    row.ChainSeq,
						ExpectedHash: wantHash,
						ActualHash:   row.EventHash,
						Reason:       "rule_evaluations row content tampered (event_hash mismatch)",
					}
				}
				expectedPrev = row.EventHash
				cursor = row.ChainSeq
				expectedSeq++
			}

		case AuditTableRulesetAuditLog:
			rows, err := v.store.ListRulesetAuditLogInRange(ctx, tenantID, entry.ScopeType, entry.ScopeID, cursor, entry.ToSeq, v.pageSize)
			if err != nil {
				return rowsChecked, &AuditVerificationFailure{
					ChainID:     entry.ChainID,
					TableName:   entry.TableName,
					ScopeType:   entry.ScopeType,
					ScopeID:     entry.ScopeID,
					ExpectedSeq: expectedSeq,
					Reason:      fmt.Sprintf("query ruleset_audit_log range: %v", err),
				}
			}
			if len(rows) == 0 {
				return rowsChecked, &AuditVerificationFailure{
					ChainID:      entry.ChainID,
					TableName:    entry.TableName,
					ScopeType:    entry.ScopeType,
					ScopeID:      entry.ScopeID,
					ExpectedSeq:  entry.ToSeq,
					ActualSeq:    cursor,
					ExpectedHash: entry.HeadHash,
					ActualHash:   expectedPrev,
					Reason:       "missing or deleted ruleset_audit_log rows before checkpoint_seq",
				}
			}
			for _, row := range rows {
				rowsChecked++
				if row.ChainSeq != expectedSeq {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:     entry.ChainID,
						TableName:   entry.TableName,
						ScopeType:   entry.ScopeType,
						ScopeID:     entry.ScopeID,
						ExpectedSeq: expectedSeq,
						ActualSeq:   row.ChainSeq,
						Reason:      "ruleset_audit_log chain_seq gap or out-of-order row",
					}
				}
				if row.PrevEventHash != expectedPrev {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:      entry.ChainID,
						TableName:    entry.TableName,
						ScopeType:    entry.ScopeType,
						ScopeID:      entry.ScopeID,
						ExpectedSeq:  row.ChainSeq,
						ActualSeq:    row.ChainSeq,
						ExpectedHash: expectedPrev,
						ActualHash:   row.PrevEventHash,
						Reason:       "ruleset_audit_log prev_event_hash link broken",
					}
				}
				canon, err := CanonicalRulesetAuditLogPayload(row)
				if err != nil {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:     entry.ChainID,
						TableName:   entry.TableName,
						ScopeType:   entry.ScopeType,
						ScopeID:     entry.ScopeID,
						ExpectedSeq: row.ChainSeq,
						ActualSeq:   row.ChainSeq,
						Reason:      fmt.Sprintf("canonicalize ruleset_audit_log row: %v", err),
					}
				}
				wantHash := ComputeChainedEventHash(expectedPrev, canon)
				if row.EventHash != wantHash {
					return rowsChecked, &AuditVerificationFailure{
						ChainID:      entry.ChainID,
						TableName:    entry.TableName,
						ScopeType:    entry.ScopeType,
						ScopeID:      entry.ScopeID,
						ExpectedSeq:  row.ChainSeq,
						ActualSeq:    row.ChainSeq,
						ExpectedHash: wantHash,
						ActualHash:   row.EventHash,
						Reason:       "ruleset_audit_log row content tampered (event_hash mismatch)",
					}
				}
				expectedPrev = row.EventHash
				cursor = row.ChainSeq
				expectedSeq++
			}

		default:
			return rowsChecked, &AuditVerificationFailure{
				ChainID:   entry.ChainID,
				TableName: entry.TableName,
				Reason:    fmt.Sprintf("unsupported audit table %q", entry.TableName),
			}
		}
	}

	if expectedPrev != entry.HeadHash {
		return rowsChecked, &AuditVerificationFailure{
			ChainID:      entry.ChainID,
			TableName:    entry.TableName,
			ScopeType:    entry.ScopeType,
			ScopeID:      entry.ScopeID,
			ExpectedSeq:  entry.ToSeq,
			ActualSeq:    cursor,
			ExpectedHash: entry.HeadHash,
			ActualHash:   expectedPrev,
			Reason:       "computed chain head_hash does not match anchored checkpoint head_hash",
		}
	}
	return rowsChecked, nil
}

func (v *AuditVerifier) emitVerificationFailed(ctx context.Context, report *AuditVerificationReport) {
	if v.events == nil || report == nil {
		return
	}
	var owners []string
	if v.ownersResolver != nil {
		owners = v.ownersResolver(ctx, report.TenantID, RulesetScopeOrg, report.TenantID)
	}
	rawID, _ := id.NewID()
	evtID := "evt_avf_" + rawID
	payload := AuditVerificationFailedPayload{
		Priority:            EventPriorityHigh,
		Title:               fmt.Sprintf("Audit chain verification failed (%d violation(s))", len(report.Failures)),
		BodySnippet:         fmt.Sprintf("Audit %s verification against checkpoint %s detected %d integrity failure(s).", report.Mode, report.CheckpointID, len(report.Failures)),
		ThreadKey:           fmt.Sprintf("%s:audit:verification_failed:%s", report.TenantID, report.CheckpointID),
		CheckpointID:        report.CheckpointID,
		MerkleRoot:          report.MerkleRoot,
		Mode:                report.Mode,
		FailureCount:        len(report.Failures),
		Failures:            report.Failures,
		CandidatePrincipals: owners,
		VerifiedAt:          report.VerifiedAt,
	}
	if err := v.events.Publish(ctx, EventAuditVerificationFailed, evtID, report.TenantID, "", "svc:stravin-gate", payload); err != nil {
		v.logger.ErrorContext(ctx, "failed to publish audit.verification_failed event", "tenant_id", report.TenantID, "err", err)
	}
}
