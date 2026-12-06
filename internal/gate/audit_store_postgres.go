package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var _ AuditStore = (*PostgresStore)(nil)

const auditChainHeadCols = `
	tenant_id, id, table_name, scope_type, scope_id, chain_partition,
	hash_alg, head_seq, head_hash,
	lease_owner, lease_token, lease_expires_at,
	last_verified_seq, last_verified_hash, last_verified_at, last_checkpoint_id,
	updated_at`

func scanAuditChainHead(row pgx.Row) (*AuditChainHead, error) {
	var h AuditChainHead
	var tableName, scopeType string
	var leaseExpires, lastVerified sql.NullTime
	err := row.Scan(
		&h.TenantID, &h.ID, &tableName, &scopeType, &h.ScopeID, &h.ChainPartition,
		&h.HashAlg, &h.HeadSeq, &h.HeadHash,
		&h.LeaseOwner, &h.LeaseToken, &leaseExpires,
		&h.LastVerifiedSeq, &h.LastVerifiedHash, &lastVerified, &h.LastCheckpointID,
		&h.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	h.TableName = AuditTableName(tableName)
	h.ScopeType = RulesetScopeType(scopeType)
	if leaseExpires.Valid {
		t := leaseExpires.Time.UTC()
		h.LeaseExpiresAt = &t
	}
	if lastVerified.Valid {
		t := lastVerified.Time.UTC()
		h.LastVerifiedAt = &t
	}
	return &h, nil
}

// AcquireAuditChainLease atomically initializes (if absent) and acquires or renews the fenced
// single-writer lease on gate.audit_chain_heads without advisory locks (Geo-Ready compatible).
func (s *PostgresStore) AcquireAuditChainLease(ctx context.Context, req AcquireChainLeaseRequest) (*AuditChainHead, error) {
	if strings.TrimSpace(req.Chain.TenantID) == "" || strings.TrimSpace(req.Chain.ScopeID) == "" || strings.TrimSpace(req.LeaseOwner) == "" {
		return nil, fmt.Errorf("%w: tenant_id, scope_id, and lease_owner are required", ErrInvalidArgument)
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ttl := req.LeaseTTL
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	expiresAt := now.Add(ttl)
	chainID := req.Chain.ChainID()
	genesis := ComputeGenesisHash(req.Chain.TenantID, chainID)

	row := s.pool.QueryRow(ctx, `
		INSERT INTO gate.audit_chain_heads (
			tenant_id, id, table_name, scope_type, scope_id, chain_partition,
			hash_alg, head_seq, head_hash,
			lease_owner, lease_token, lease_expires_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, 0, $8, $9, 1, $10, $11)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			lease_token = CASE
				WHEN gate.audit_chain_heads.lease_owner = EXCLUDED.lease_owner AND gate.audit_chain_heads.lease_token > 0
					THEN gate.audit_chain_heads.lease_token
				ELSE gate.audit_chain_heads.lease_token + 1
			END,
			lease_owner = EXCLUDED.lease_owner,
			lease_expires_at = EXCLUDED.lease_expires_at,
			updated_at = EXCLUDED.updated_at
		WHERE gate.audit_chain_heads.lease_owner = EXCLUDED.lease_owner
		   OR gate.audit_chain_heads.lease_expires_at IS NULL
		   OR gate.audit_chain_heads.lease_expires_at <= $11
		RETURNING `+auditChainHeadCols,
		req.Chain.TenantID, chainID, string(req.Chain.TableName), string(req.Chain.ScopeType),
		req.Chain.ScopeID, req.Chain.ChainPartition, AuditHashAlgSHA256, genesis,
		req.LeaseOwner, expiresAt, now,
	)
	head, err := scanAuditChainHead(row)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: active lease held by another appender on chain %s", ErrAuditLeaseConflict, chainID)
	}
	return head, err
}

// CommitRuleEvaluationBatch executes the single-writer batched commit for one evaluation chain:
// 1. Reads chain head & verifies lease_owner + lease_token
// 2. Batch-deduplicates candidates against committed decision_ids BEFORE hashing
// 3. Links only new rows in Go via linkFn
// 4. Executes ONE multi-row UNNEST INSERT into gate.rule_evaluations
// 5. Executes ONE fenced UPDATE on gate.audit_chain_heads
func (s *PostgresStore) CommitRuleEvaluationBatch(
	ctx context.Context,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RuleEvaluationRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error),
) (*AuditBatchCommitResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	res, err := commitRuleEvaluationBatchTx(ctx, tx, chain, leaseOwner, leaseToken, candidates, linkFn)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

func commitRuleEvaluationBatchTx(
	ctx context.Context,
	tx pgTxRunner,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RuleEvaluationRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error),
) (*AuditBatchCommitResult, error) {
	chainID := chain.ChainID()
	head, err := queryAuditChainHeadTx(ctx, tx, chain.TenantID, chainID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: chain head %s not found", ErrAuditLeaseConflict, chainID)
		}
		return nil, err
	}
	if head.LeaseOwner != leaseOwner || head.LeaseToken != leaseToken {
		return nil, fmt.Errorf("%w: lease mismatch on chain %s", ErrAuditLeaseConflict, chainID)
	}

	// Collect unique decision_ids in the batch for one O(1) pre-hash dedup query.
	decisionIDs := make([]string, 0, len(candidates))
	seenReq := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		if c == nil || c.DecisionID == "" {
			continue
		}
		if _, dup := seenReq[c.DecisionID]; !dup {
			seenReq[c.DecisionID] = struct{}{}
			decisionIDs = append(decisionIDs, c.DecisionID)
		}
	}

	committed := make(map[string]struct{}, len(decisionIDs))
	if len(decisionIDs) > 0 {
		rows, qErr := tx.Query(ctx, `
			SELECT decision_id FROM gate.rule_evaluations
			WHERE tenant_id = $1 AND decision_id = ANY($2)`,
			chain.TenantID, decisionIDs,
		)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var decID string
			if sErr := rows.Scan(&decID); sErr != nil {
				rows.Close()
				return nil, sErr
			}
			committed[decID] = struct{}{}
		}
		if rErr := rows.Err(); rErr != nil {
			rows.Close()
			return nil, rErr
		}
		rows.Close()
	}

	seenBatch := make(map[string]struct{}, len(candidates))
	newCandidates := make([]*RuleEvaluationRecord, 0, len(candidates))
	deduped := 0
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if c.DecisionID != "" {
			if _, exists := committed[c.DecisionID]; exists {
				deduped++
				continue
			}
			if _, dup := seenBatch[c.DecisionID]; dup {
				deduped++
				continue
			}
			seenBatch[c.DecisionID] = struct{}{}
		}
		newCandidates = append(newCandidates, c)
	}

	if len(newCandidates) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	linked, err := linkFn(head, newCandidates)
	if err != nil {
		return nil, err
	}
	if len(linked) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	// ONE multi-row UNNEST INSERT into gate.rule_evaluations.
	p := buildRuleEvaluationsBatchParams(linked)
	if _, err := tx.Exec(ctx, `
		INSERT INTO gate.rule_evaluations (
			tenant_id, id, org_id, repo_id, target_category, target_ref, event_kind,
			decision_id, source, pull_request_id, pr_number,
			base_commit_oid, head_commit_oid, merged_commit_oid,
			actor_id, actor_kind, pr_author_id, pr_initiator_id, last_pusher_id,
			enforced_result, shadow_result, bypass_used, exempt_used,
			evaluated_policy_digest, ruleset_results_json,
			chain_partition, chain_seq, prev_event_hash, event_hash,
			trace_id, occurred_at
		)
		SELECT
			$1, u.id, u.org_id, u.repo_id, u.target_category, u.target_ref, u.event_kind,
			u.decision_id, u.source, u.pull_request_id, u.pr_number,
			u.base_commit_oid, u.head_commit_oid, u.merged_commit_oid,
			u.actor_id, u.actor_kind, u.pr_author_id, u.pr_initiator_id, u.last_pusher_id,
			u.enforced_result, u.shadow_result, u.bypass_used, u.exempt_used,
			u.evaluated_policy_digest, u.ruleset_results_json::jsonb,
			u.chain_partition, u.chain_seq, u.prev_event_hash, u.event_hash,
			u.trace_id, u.occurred_at
		FROM UNNEST(
			$2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[],
			$8::text[], $9::text[], $10::text[], $11::bigint[],
			$12::text[], $13::text[], $14::text[],
			$15::text[], $16::text[], $17::text[], $18::text[], $19::text[],
			$20::text[], $21::text[], $22::boolean[], $23::boolean[],
			$24::text[], $25::text[],
			$26::smallint[], $27::bigint[], $28::text[], $29::text[],
			$30::text[], $31::timestamptz[]
		) AS u(
			id, org_id, repo_id, target_category, target_ref, event_kind,
			decision_id, source, pull_request_id, pr_number,
			base_commit_oid, head_commit_oid, merged_commit_oid,
			actor_id, actor_kind, pr_author_id, pr_initiator_id, last_pusher_id,
			enforced_result, shadow_result, bypass_used, exempt_used,
			evaluated_policy_digest, ruleset_results_json,
			chain_partition, chain_seq, prev_event_hash, event_hash,
			trace_id, occurred_at
		)`,
		chain.TenantID,
		p.ids, p.orgIDs, p.repoIDs, p.targetCategories, p.targetRefs, p.eventKinds,
		p.decisionIDs, p.sources, p.prIDs, p.prNumbers,
		p.baseOIDs, p.headOIDs, p.mergedOIDs,
		p.actorIDs, p.actorKinds, p.prAuthorIDs, p.prInitiatorIDs, p.lastPusherIDs,
		p.enforcedResults, p.shadowResults, p.bypassUsed, p.exemptUsed,
		p.policyDigests, p.resultsJSON,
		p.chainPartitions, p.chainSeqs, p.prevHashes, p.eventHashes,
		p.traceIDs, p.occurredAts,
	); err != nil {
		return nil, err
	}

	// ONE fenced UPDATE on gate.audit_chain_heads.
	last := linked[len(linked)-1]
	tag, err := tx.Exec(ctx, `
		UPDATE gate.audit_chain_heads
		SET head_seq = $6, head_hash = $7, updated_at = $8
		WHERE tenant_id = $1 AND id = $2
		  AND lease_owner = $3 AND lease_token = $4
		  AND head_seq = $5`,
		chain.TenantID, chainID, leaseOwner, leaseToken, head.HeadSeq,
		last.ChainSeq, last.EventHash, time.Now().UTC(),
	)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, fmt.Errorf("%w: fenced head update affected %d rows for chain %s", ErrAuditLeaseConflict, tag.RowsAffected(), chainID)
	}

	return &AuditBatchCommitResult{
		Inserted:    len(linked),
		Deduped:     deduped,
		NewHeadSeq:  last.ChainSeq,
		NewHeadHash: last.EventHash,
	}, nil
}

// CommitRulesetAuditLogBatch executes the single-writer batched commit for one scope's config audit chain.
func (s *PostgresStore) CommitRulesetAuditLogBatch(
	ctx context.Context,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RulesetAuditLogRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RulesetAuditLogRecord) ([]*RulesetAuditLogRecord, error),
) (*AuditBatchCommitResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	res, err := commitRulesetAuditLogBatchTx(ctx, tx, chain, leaseOwner, leaseToken, candidates, linkFn)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

func commitRulesetAuditLogBatchTx(
	ctx context.Context,
	tx pgTxRunner,
	chain AuditChainKey,
	leaseOwner string,
	leaseToken int64,
	candidates []*RulesetAuditLogRecord,
	linkFn func(head *AuditChainHead, newCandidates []*RulesetAuditLogRecord) ([]*RulesetAuditLogRecord, error),
) (*AuditBatchCommitResult, error) {
	chainID := chain.ChainID()
	head, err := queryAuditChainHeadTx(ctx, tx, chain.TenantID, chainID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: chain head %s not found", ErrAuditLeaseConflict, chainID)
		}
		return nil, err
	}
	if head.LeaseOwner != leaseOwner || head.LeaseToken != leaseToken {
		return nil, fmt.Errorf("%w: lease mismatch on chain %s", ErrAuditLeaseConflict, chainID)
	}

	dedupIDs := make([]string, 0, len(candidates))
	seenReq := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		if c == nil || c.DedupID == "" {
			continue
		}
		if _, dup := seenReq[c.DedupID]; !dup {
			seenReq[c.DedupID] = struct{}{}
			dedupIDs = append(dedupIDs, c.DedupID)
		}
	}

	committed := make(map[string]struct{}, len(dedupIDs))
	if len(dedupIDs) > 0 {
		rows, qErr := tx.Query(ctx, `
			SELECT dedup_id FROM gate.ruleset_audit_log
			WHERE tenant_id = $1 AND dedup_id = ANY($2)`,
			chain.TenantID, dedupIDs,
		)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var did string
			if sErr := rows.Scan(&did); sErr != nil {
				rows.Close()
				return nil, sErr
			}
			committed[did] = struct{}{}
		}
		if rErr := rows.Err(); rErr != nil {
			rows.Close()
			return nil, rErr
		}
		rows.Close()
	}

	seenBatch := make(map[string]struct{}, len(candidates))
	newCandidates := make([]*RulesetAuditLogRecord, 0, len(candidates))
	deduped := 0
	for _, c := range candidates {
		if c == nil {
			continue
		}
		if c.DedupID != "" {
			if _, exists := committed[c.DedupID]; exists {
				deduped++
				continue
			}
			if _, dup := seenBatch[c.DedupID]; dup {
				deduped++
				continue
			}
			seenBatch[c.DedupID] = struct{}{}
		}
		newCandidates = append(newCandidates, c)
	}

	if len(newCandidates) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	linked, err := linkFn(head, newCandidates)
	if err != nil {
		return nil, err
	}
	if len(linked) == 0 {
		return &AuditBatchCommitResult{
			Inserted:    0,
			Deduped:     deduped,
			NewHeadSeq:  head.HeadSeq,
			NewHeadHash: head.HeadHash,
		}, nil
	}

	p := buildRulesetAuditLogBatchParams(linked)
	if _, err := tx.Exec(ctx, `
		INSERT INTO gate.ruleset_audit_log (
			tenant_id, id, action, actor_id, actor_kind,
			scope_type, scope_id, ruleset_id,
			before_json, after_json, policy_version, bundle_sha256, dedup_id,
			chain_seq, prev_event_hash, event_hash, trace_id, occurred_at
		)
		SELECT
			$1, u.id, u.action, u.actor_id, u.actor_kind,
			u.scope_type, u.scope_id, u.ruleset_id,
			u.before_json::jsonb, u.after_json::jsonb, u.policy_version, u.bundle_sha256, u.dedup_id,
			u.chain_seq, u.prev_event_hash, u.event_hash, u.trace_id, u.occurred_at
		FROM UNNEST(
			$2::text[], $3::text[], $4::text[], $5::text[],
			$6::text[], $7::text[], $8::text[],
			$9::text[], $10::text[], $11::bigint[], $12::text[], $13::text[],
			$14::bigint[], $15::text[], $16::text[], $17::text[], $18::timestamptz[]
		) AS u(
			id, action, actor_id, actor_kind,
			scope_type, scope_id, ruleset_id,
			before_json, after_json, policy_version, bundle_sha256, dedup_id,
			chain_seq, prev_event_hash, event_hash, trace_id, occurred_at
		)`,
		chain.TenantID,
		p.ids, p.actions, p.actorIDs, p.actorKinds,
		p.scopeTypes, p.scopeIDs, p.rulesetIDs,
		p.beforeJSONs, p.afterJSONs, p.policyVersions, p.bundleSHAs, p.dedupIDs,
		p.chainSeqs, p.prevHashes, p.eventHashes, p.traceIDs, p.occurredAts,
	); err != nil {
		return nil, err
	}

	last := linked[len(linked)-1]
	tag, err := tx.Exec(ctx, `
		UPDATE gate.audit_chain_heads
		SET head_seq = $6, head_hash = $7, updated_at = $8
		WHERE tenant_id = $1 AND id = $2
		  AND lease_owner = $3 AND lease_token = $4
		  AND head_seq = $5`,
		chain.TenantID, chainID, leaseOwner, leaseToken, head.HeadSeq,
		last.ChainSeq, last.EventHash, time.Now().UTC(),
	)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, fmt.Errorf("%w: fenced head update affected %d rows for chain %s", ErrAuditLeaseConflict, tag.RowsAffected(), chainID)
	}

	return &AuditBatchCommitResult{
		Inserted:    len(linked),
		Deduped:     deduped,
		NewHeadSeq:  last.ChainSeq,
		NewHeadHash: last.EventHash,
	}, nil
}

func queryAuditChainHeadTx(ctx context.Context, tx pgTxRunner, tenantID, chainID string) (*AuditChainHead, error) {
	rows, err := tx.Query(ctx, `
		SELECT head_seq, head_hash, lease_owner, lease_token
		FROM gate.audit_chain_heads
		WHERE tenant_id = $1 AND id = $2`,
		tenantID, chainID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if rErr := rows.Err(); rErr != nil {
			return nil, rErr
		}
		return nil, ErrNotFound
	}
	var head AuditChainHead
	head.TenantID = tenantID
	head.ID = chainID
	head.HashAlg = AuditHashAlgSHA256
	if err := rows.Scan(&head.HeadSeq, &head.HeadHash, &head.LeaseOwner, &head.LeaseToken); err != nil {
		return nil, err
	}
	return &head, rows.Err()
}

type ruleEvalBatchParams struct {
	ids              []string
	orgIDs           []string
	repoIDs          []string
	targetCategories []string
	targetRefs       []string
	eventKinds       []string
	decisionIDs      []string
	sources          []string
	prIDs            []string
	prNumbers        []int64
	baseOIDs         []string
	headOIDs         []string
	mergedOIDs       []string
	actorIDs         []string
	actorKinds       []string
	prAuthorIDs      []string
	prInitiatorIDs   []string
	lastPusherIDs    []string
	enforcedResults  []string
	shadowResults    []string
	bypassUsed       []bool
	exemptUsed       []bool
	policyDigests    []string
	resultsJSON      []string
	chainPartitions  []int16
	chainSeqs        []int64
	prevHashes       []string
	eventHashes      []string
	traceIDs         []string
	occurredAts      []time.Time
}

func buildRuleEvaluationsBatchParams(rows []*RuleEvaluationRecord) ruleEvalBatchParams {
	n := len(rows)
	p := ruleEvalBatchParams{
		ids:              make([]string, n),
		orgIDs:           make([]string, n),
		repoIDs:          make([]string, n),
		targetCategories: make([]string, n),
		targetRefs:       make([]string, n),
		eventKinds:       make([]string, n),
		decisionIDs:      make([]string, n),
		sources:          make([]string, n),
		prIDs:            make([]string, n),
		prNumbers:        make([]int64, n),
		baseOIDs:         make([]string, n),
		headOIDs:         make([]string, n),
		mergedOIDs:       make([]string, n),
		actorIDs:         make([]string, n),
		actorKinds:       make([]string, n),
		prAuthorIDs:      make([]string, n),
		prInitiatorIDs:   make([]string, n),
		lastPusherIDs:    make([]string, n),
		enforcedResults:  make([]string, n),
		shadowResults:    make([]string, n),
		bypassUsed:       make([]bool, n),
		exemptUsed:       make([]bool, n),
		policyDigests:    make([]string, n),
		resultsJSON:      make([]string, n),
		chainPartitions:  make([]int16, n),
		chainSeqs:        make([]int64, n),
		prevHashes:       make([]string, n),
		eventHashes:      make([]string, n),
		traceIDs:         make([]string, n),
		occurredAts:      make([]time.Time, n),
	}
	for i, r := range rows {
		p.ids[i] = r.ID
		p.orgIDs[i] = r.OrgID
		p.repoIDs[i] = r.RepoID
		p.targetCategories[i] = string(r.TargetCategory)
		p.targetRefs[i] = r.TargetRef
		p.eventKinds[i] = string(r.EventKind)
		p.decisionIDs[i] = r.DecisionID
		p.sources[i] = string(r.Source)
		p.prIDs[i] = r.PullRequestID
		p.prNumbers[i] = r.PRNumber
		p.baseOIDs[i] = r.BaseCommitOID
		p.headOIDs[i] = r.HeadCommitOID
		p.mergedOIDs[i] = r.MergedCommitOID
		p.actorIDs[i] = r.ActorID
		p.actorKinds[i] = string(r.ActorKind)
		p.prAuthorIDs[i] = r.PRAuthorID
		p.prInitiatorIDs[i] = r.PRInitiatorID
		p.lastPusherIDs[i] = r.LastPusherID
		p.enforcedResults[i] = string(r.EnforcedResult)
		p.shadowResults[i] = string(r.ShadowResult)
		p.bypassUsed[i] = r.BypassUsed
		p.exemptUsed[i] = r.ExemptUsed
		p.policyDigests[i] = r.EvaluatedPolicyDigest
		if len(r.RulesetResultsJSON) == 0 {
			p.resultsJSON[i] = "{}"
		} else {
			p.resultsJSON[i] = string(r.RulesetResultsJSON)
		}
		p.chainPartitions[i] = r.ChainPartition
		p.chainSeqs[i] = r.ChainSeq
		p.prevHashes[i] = r.PrevEventHash
		p.eventHashes[i] = r.EventHash
		p.traceIDs[i] = r.TraceID
		p.occurredAts[i] = r.OccurredAt.UTC().Truncate(time.Microsecond)
	}
	return p
}

type rulesetAuditLogBatchParams struct {
	ids            []string
	actions        []string
	actorIDs       []string
	actorKinds     []string
	scopeTypes     []string
	scopeIDs       []string
	rulesetIDs     []string
	beforeJSONs    []string
	afterJSONs     []string
	policyVersions []int64
	bundleSHAs     []string
	dedupIDs       []string
	chainSeqs      []int64
	prevHashes     []string
	eventHashes    []string
	traceIDs       []string
	occurredAts    []time.Time
}

func buildRulesetAuditLogBatchParams(rows []*RulesetAuditLogRecord) rulesetAuditLogBatchParams {
	n := len(rows)
	p := rulesetAuditLogBatchParams{
		ids:            make([]string, n),
		actions:        make([]string, n),
		actorIDs:       make([]string, n),
		actorKinds:     make([]string, n),
		scopeTypes:     make([]string, n),
		scopeIDs:       make([]string, n),
		rulesetIDs:     make([]string, n),
		beforeJSONs:    make([]string, n),
		afterJSONs:     make([]string, n),
		policyVersions: make([]int64, n),
		bundleSHAs:     make([]string, n),
		dedupIDs:       make([]string, n),
		chainSeqs:      make([]int64, n),
		prevHashes:     make([]string, n),
		eventHashes:    make([]string, n),
		traceIDs:       make([]string, n),
		occurredAts:    make([]time.Time, n),
	}
	for i, r := range rows {
		p.ids[i] = r.ID
		p.actions[i] = string(r.Action)
		p.actorIDs[i] = r.ActorID
		p.actorKinds[i] = string(r.ActorKind)
		p.scopeTypes[i] = string(r.ScopeType)
		p.scopeIDs[i] = r.ScopeID
		p.rulesetIDs[i] = r.RulesetID
		if len(r.BeforeJSON) == 0 {
			p.beforeJSONs[i] = "{}"
		} else {
			p.beforeJSONs[i] = string(r.BeforeJSON)
		}
		if len(r.AfterJSON) == 0 {
			p.afterJSONs[i] = "{}"
		} else {
			p.afterJSONs[i] = string(r.AfterJSON)
		}
		p.policyVersions[i] = r.PolicyVersion
		p.bundleSHAs[i] = r.BundleSHA256
		p.dedupIDs[i] = r.DedupID
		p.chainSeqs[i] = r.ChainSeq
		p.prevHashes[i] = r.PrevEventHash
		p.eventHashes[i] = r.EventHash
		p.traceIDs[i] = r.TraceID
		p.occurredAts[i] = r.OccurredAt.UTC().Truncate(time.Microsecond)
	}
	return p
}

func (s *PostgresStore) GetAuditChainHead(ctx context.Context, tenantID, chainID string) (*AuditChainHead, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+auditChainHeadCols+` FROM gate.audit_chain_heads WHERE tenant_id = $1 AND id = $2`, tenantID, chainID)
	return scanAuditChainHead(row)
}

func (s *PostgresStore) ListAuditTenants(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT tenant_id
		FROM gate.audit_chain_heads
		ORDER BY tenant_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var tid string
		if scanErr := rows.Scan(&tid); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, tid)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListAuditChainHeads(ctx context.Context, tenantID string, tableName AuditTableName, scopeID string) ([]*AuditChainHead, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+auditChainHeadCols+`
		FROM gate.audit_chain_heads
		WHERE tenant_id = $1
		  AND ($2 = '' OR table_name = $2)
		  AND ($3 = '' OR scope_id = $3)
		ORDER BY id ASC`,
		tenantID, string(tableName), scopeID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*AuditChainHead
	for rows.Next() {
		h, scanErr := scanAuditChainHead(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListRuleEvaluationsByChain(ctx context.Context, tenantID, repoID string, chainPartition int16, afterSeq int64, limit int) ([]*RuleEvaluationRecord, error) {
	return s.ListRuleEvaluationsInRange(ctx, tenantID, repoID, chainPartition, afterSeq, 0, limit)
}

func (s *PostgresStore) ListRuleEvaluationsInRange(ctx context.Context, tenantID, repoID string, chainPartition int16, afterSeq, upToSeq int64, limit int) ([]*RuleEvaluationRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `
		SELECT
			tenant_id, id, org_id, repo_id, target_category, target_ref, event_kind,
			decision_id, source, pull_request_id, pr_number,
			base_commit_oid, head_commit_oid, merged_commit_oid,
			actor_id, actor_kind, pr_author_id, pr_initiator_id, last_pusher_id,
			enforced_result, shadow_result, bypass_used, exempt_used,
			evaluated_policy_digest, ruleset_results_json,
			chain_partition, chain_seq, prev_event_hash, event_hash,
			trace_id, occurred_at, tombstoned_at
		FROM gate.rule_evaluations
		WHERE tenant_id = $1
		  AND repo_id = $2
		  AND chain_partition = $3
		  AND chain_seq > $4
		  AND ($5 <= 0 OR chain_seq <= $5)
		ORDER BY chain_seq ASC
		LIMIT $6`,
		tenantID, repoID, chainPartition, afterSeq, upToSeq, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*RuleEvaluationRecord
	for rows.Next() {
		var r RuleEvaluationRecord
		var cat, kind, src, actorKind, enforced, shadow string
		var resultsRaw []byte
		var tomb sql.NullTime
		if err := rows.Scan(
			&r.TenantID, &r.ID, &r.OrgID, &r.RepoID, &cat, &r.TargetRef, &kind,
			&r.DecisionID, &src, &r.PullRequestID, &r.PRNumber,
			&r.BaseCommitOID, &r.HeadCommitOID, &r.MergedCommitOID,
			&r.ActorID, &actorKind, &r.PRAuthorID, &r.PRInitiatorID, &r.LastPusherID,
			&enforced, &shadow, &r.BypassUsed, &r.ExemptUsed,
			&r.EvaluatedPolicyDigest, &resultsRaw,
			&r.ChainPartition, &r.ChainSeq, &r.PrevEventHash, &r.EventHash,
			&r.TraceID, &r.OccurredAt, &tomb,
		); err != nil {
			return nil, err
		}
		r.TargetCategory = RulesetCategory(cat)
		r.EventKind = AuditEventKind(kind)
		r.Source = AuditSource(src)
		r.ActorKind = AuditActorKind(actorKind)
		r.EnforcedResult = AuditEnforcedResult(enforced)
		r.ShadowResult = ShadowResult(shadow)
		r.RulesetResultsJSON = json.RawMessage(resultsRaw)
		r.OccurredAt = r.OccurredAt.UTC()
		if tomb.Valid {
			t := tomb.Time.UTC()
			r.TombstonedAt = &t
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListRulesetAuditLogByScope(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq int64, limit int) ([]*RulesetAuditLogRecord, error) {
	return s.ListRulesetAuditLogInRange(ctx, tenantID, scopeType, scopeID, afterSeq, 0, limit)
}

func (s *PostgresStore) ListRulesetAuditLogInRange(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq, upToSeq int64, limit int) ([]*RulesetAuditLogRecord, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `
		SELECT
			tenant_id, id, action, actor_id, actor_kind,
			scope_type, scope_id, ruleset_id,
			before_json, after_json, policy_version, bundle_sha256, dedup_id,
			chain_seq, prev_event_hash, event_hash, trace_id, occurred_at, tombstoned_at
		FROM gate.ruleset_audit_log
		WHERE tenant_id = $1
		  AND scope_type = $2
		  AND scope_id = $3
		  AND chain_seq > $4
		  AND ($5 <= 0 OR chain_seq <= $5)
		ORDER BY chain_seq ASC
		LIMIT $6`,
		tenantID, string(scopeType), scopeID, afterSeq, upToSeq, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*RulesetAuditLogRecord
	for rows.Next() {
		var r RulesetAuditLogRecord
		var action, actorKind, sType string
		var beforeRaw, afterRaw []byte
		var tomb sql.NullTime
		if err := rows.Scan(
			&r.TenantID, &r.ID, &action, &r.ActorID, &actorKind,
			&sType, &r.ScopeID, &r.RulesetID,
			&beforeRaw, &afterRaw, &r.PolicyVersion, &r.BundleSHA256, &r.DedupID,
			&r.ChainSeq, &r.PrevEventHash, &r.EventHash, &r.TraceID, &r.OccurredAt, &tomb,
		); err != nil {
			return nil, err
		}
		r.Action = AuditConfigAction(action)
		r.ActorKind = AuditActorKind(actorKind)
		r.ScopeType = RulesetScopeType(sType)
		r.BeforeJSON = json.RawMessage(beforeRaw)
		r.AfterJSON = json.RawMessage(afterRaw)
		r.OccurredAt = r.OccurredAt.UTC()
		if tomb.Valid {
			t := tomb.Time.UTC()
			r.TombstonedAt = &t
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

// UpdateAuditChainHeadsVerification advances last_verified_seq, last_verified_hash, last_verified_at,
// and last_checkpoint_id across multiple chains in ONE batched UNNEST SQL statement (zero N+1).
func (s *PostgresStore) UpdateAuditChainHeadsVerification(ctx context.Context, tenantID string, updates []AuditChainVerificationUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	ids := make([]string, len(updates))
	seqs := make([]int64, len(updates))
	hashes := make([]string, len(updates))
	verifiedAts := make([]time.Time, len(updates))
	checkpointIDs := make([]string, len(updates))
	for i, u := range updates {
		ts := u.LastVerifiedAt.UTC()
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		ids[i] = u.ChainID
		seqs[i] = u.LastVerifiedSeq
		hashes[i] = u.LastVerifiedHash
		verifiedAts[i] = ts
		checkpointIDs[i] = u.LastCheckpointID
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE gate.audit_chain_heads AS h
		SET last_verified_seq = v.last_verified_seq,
		    last_verified_hash = v.last_verified_hash,
		    last_verified_at = v.last_verified_at,
		    last_checkpoint_id = v.last_checkpoint_id,
		    updated_at = v.last_verified_at
		FROM UNNEST($2::text[], $3::bigint[], $4::text[], $5::timestamptz[], $6::text[])
		  AS v(id, last_verified_seq, last_verified_hash, last_verified_at, last_checkpoint_id)
		WHERE h.tenant_id = $1
		  AND h.id = v.id
		  AND h.last_verified_seq <= v.last_verified_seq`,
		tenantID, ids, seqs, hashes, verifiedAts, checkpointIDs,
	)
	return err
}

func (s *PostgresStore) UpsertAuditRetentionPolicy(ctx context.Context, p *AuditRetentionPolicy) error {
	if p == nil || p.TenantID == "" || p.ScopeID == "" {
		return fmt.Errorf("%w: tenant_id and scope_id are required", ErrInvalidArgument)
	}
	years := p.RetentionYears
	if years == 0 {
		years = DefaultAuditRetentionYears
	}
	if years < MinAuditRetentionYears || years > MaxAuditRetentionYears {
		return fmt.Errorf("%w: retention_years must be between %d and %d", ErrInvalidArgument, MinAuditRetentionYears, MaxAuditRetentionYears)
	}
	pid := p.ID
	if pid == "" {
		pid = fmt.Sprintf("%s:%s", p.ScopeType, p.ScopeID)
	}
	now := time.Now().UTC()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO gate.audit_retention_policies (
			tenant_id, id, scope_type, scope_id, retention_years,
			audit_all_passed_pushes, legal_hold, legal_hold_reason, legal_hold_by, legal_hold_at,
			tombstoned, tombstoned_at, updated_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			retention_years = EXCLUDED.retention_years,
			audit_all_passed_pushes = EXCLUDED.audit_all_passed_pushes,
			legal_hold = EXCLUDED.legal_hold,
			legal_hold_reason = EXCLUDED.legal_hold_reason,
			legal_hold_by = EXCLUDED.legal_hold_by,
			legal_hold_at = EXCLUDED.legal_hold_at,
			tombstoned = EXCLUDED.tombstoned,
			tombstoned_at = EXCLUDED.tombstoned_at,
			updated_by = EXCLUDED.updated_by,
			updated_at = EXCLUDED.updated_at`,
		p.TenantID, pid, string(p.ScopeType), p.ScopeID, years,
		p.AuditAllPassedPushes, p.LegalHold, p.LegalHoldReason, p.LegalHoldBy, p.LegalHoldAt,
		p.Tombstoned, p.TombstonedAt, p.UpdatedBy, now, now,
	)
	return err
}

func (s *PostgresStore) GetAuditRetentionPolicy(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string) (*AuditRetentionPolicy, error) {
	var p AuditRetentionPolicy
	var sType string
	var legalAt, tombAt sql.NullTime
	err := s.pool.QueryRow(ctx, `
		SELECT
			tenant_id, id, scope_type, scope_id, retention_years,
			audit_all_passed_pushes, legal_hold, legal_hold_reason, legal_hold_by, legal_hold_at,
			tombstoned, tombstoned_at, updated_by, created_at, updated_at
		FROM gate.audit_retention_policies
		WHERE tenant_id = $1 AND scope_type = $2 AND scope_id = $3
		LIMIT 1`,
		tenantID, string(scopeType), scopeID,
	).Scan(
		&p.TenantID, &p.ID, &sType, &p.ScopeID, &p.RetentionYears,
		&p.AuditAllPassedPushes, &p.LegalHold, &p.LegalHoldReason, &p.LegalHoldBy, &legalAt,
		&p.Tombstoned, &tombAt, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.ScopeType = RulesetScopeType(sType)
	if legalAt.Valid {
		t := legalAt.Time.UTC()
		p.LegalHoldAt = &t
	}
	if tombAt.Valid {
		t := tombAt.Time.UTC()
		p.TombstonedAt = &t
	}
	return &p, nil
}

func (s *PostgresStore) ListUnchainedLandedDecisions(ctx context.Context, tenantID string, limit int) ([]*MergeDecision, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `
		SELECT
			tenant_id, id, repo_id, pr_id, queue_entry_id, target_ref,
			expected_base_oid, evaluated_head_oid, result_oid, merged_commit_oid,
			evaluated_policy_digest, enforced_result, shadow_result, status,
			actor_id, abort_reason, created_at, updated_at
		FROM gate.merge_decisions
		WHERE tenant_id = $1 AND status = 'LANDED' AND audit_chained_at IS NULL
		ORDER BY created_at ASC, id ASC
		LIMIT $2`,
		tenantID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*MergeDecision
	for rows.Next() {
		var d MergeDecision
		var status string
		if err := rows.Scan(
			&d.TenantID, &d.ID, &d.RepoID, &d.PRID, &d.QueueEntryID, &d.TargetRef,
			&d.ExpectedBaseOID, &d.EvaluatedHeadOID, &d.ResultOID, &d.MergedCommitOID,
			&d.EvaluatedPolicyDigest, &d.EnforcedResult, &d.ShadowResult, &status,
			&d.ActorID, &d.AbortReason, &d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, err
		}
		d.Status = MergeDecisionStatus(status)
		out = append(out, &d)
	}
	return out, rows.Err()
}

func (s *PostgresStore) MarkMergeDecisionsAuditChained(ctx context.Context, tenantID string, decisionIDs []string, chainedAt time.Time) error {
	if len(decisionIDs) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE gate.merge_decisions
		SET audit_chained_at = $3
		WHERE tenant_id = $1 AND id = ANY($2) AND audit_chained_at IS NULL`,
		tenantID, decisionIDs, chainedAt.UTC(),
	)
	return err
}

// EnsureMonthlyPartition creates a monthly range partition for table covering monthStart.
func (s *PostgresStore) EnsureMonthlyPartition(ctx context.Context, table AuditTableName, monthStart time.Time) error {
	ddl, err := MonthlyPartitionDDL(table, monthStart)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, ddl)
	return err
}
