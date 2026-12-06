package gate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stravin.dev/platform/internal/notify"
	"stravin.dev/platform/internal/webhooks"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

type publishedGateEvent struct {
	Subject  string
	Envelope events.Envelope
}

type recordingEventPublisher struct {
	mu     sync.Mutex
	events []publishedGateEvent
}

func (p *recordingEventPublisher) Publish(_ context.Context, subject string, env events.Envelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, publishedGateEvent{Subject: subject, Envelope: env})
	return nil
}

func (p *recordingEventPublisher) byType(eventType string) []publishedGateEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []publishedGateEvent
	for _, e := range p.events {
		if e.Envelope.EventType == eventType {
			out = append(out, e)
		}
	}
	return out
}

// countingAuditStore wraps AuditStore to prove strict (last_verified_seq, checkpoint_seq]
// incremental range reads (0 re-reads of already-verified rows) and single batched updates (0 N+1).
type countingAuditStore struct {
	AuditStore
	mu                  sync.Mutex
	evalRangeCalls      [][2]int64
	evalSeqsRead        []int64
	configRangeCalls    [][2]int64
	configSeqsRead      []int64
	verificationUpdates int
}

func (c *countingAuditStore) resetCounts() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evalRangeCalls = nil
	c.evalSeqsRead = nil
	c.configRangeCalls = nil
	c.configSeqsRead = nil
	c.verificationUpdates = 0
}

func (c *countingAuditStore) ListRuleEvaluationsInRange(ctx context.Context, tenantID, repoID string, chainPartition int16, afterSeq, upToSeq int64, limit int) ([]*RuleEvaluationRecord, error) {
	rows, err := c.AuditStore.ListRuleEvaluationsInRange(ctx, tenantID, repoID, chainPartition, afterSeq, upToSeq, limit)
	c.mu.Lock()
	c.evalRangeCalls = append(c.evalRangeCalls, [2]int64{afterSeq, upToSeq})
	for _, r := range rows {
		c.evalSeqsRead = append(c.evalSeqsRead, r.ChainSeq)
	}
	c.mu.Unlock()
	return rows, err
}

func (c *countingAuditStore) ListRulesetAuditLogInRange(ctx context.Context, tenantID string, scopeType RulesetScopeType, scopeID string, afterSeq, upToSeq int64, limit int) ([]*RulesetAuditLogRecord, error) {
	rows, err := c.AuditStore.ListRulesetAuditLogInRange(ctx, tenantID, scopeType, scopeID, afterSeq, upToSeq, limit)
	c.mu.Lock()
	c.configRangeCalls = append(c.configRangeCalls, [2]int64{afterSeq, upToSeq})
	for _, r := range rows {
		c.configSeqsRead = append(c.configSeqsRead, r.ChainSeq)
	}
	c.mu.Unlock()
	return rows, err
}

func (c *countingAuditStore) UpdateAuditChainHeadsVerification(ctx context.Context, tenantID string, updates []AuditChainVerificationUpdate) error {
	c.mu.Lock()
	c.verificationUpdates++
	c.mu.Unlock()
	return c.AuditStore.UpdateAuditChainHeadsVerification(ctx, tenantID, updates)
}

func TestMerkleCheckpointPQCManifestObjectLockAndIncrementalVerifier(t *testing.T) {
	ctx := context.Background()
	memStore := NewMemoryStore()
	counted := &countingAuditStore{AuditStore: memStore}
	pub := &recordingEventPublisher{}
	gatePub := NewGateEventPublisher(pub)

	baseTime := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	now := baseTime
	clock := func() time.Time { return now }

	appender := NewAuditAppender(memStore, AuditAppenderConfig{
		FlushInterval: 5 * time.Millisecond,
		Events:        gatePub,
		Now:           clock,
	})
	defer appender.Close()

	for i := 1; i <= 3; i++ {
		rec := &RuleEvaluationRecord{
			TenantID:              "acme",
			ID:                    idForPartition(0, i),
			OrgID:                 "org_acme",
			RepoID:                "monorepo",
			TargetCategory:        RulesetCategoryBranch,
			TargetRef:             "refs/heads/main",
			EventKind:             AuditEventPRMerge,
			DecisionID:            "dec_" + string(rune('0'+i)),
			Source:                AuditSourceGate,
			ActorID:               "usr_alice",
			ActorKind:             AuditActorHuman,
			EnforcedResult:        AuditEnforcedPassed,
			ShadowResult:          ShadowResultNone,
			EvaluatedPolicyDigest: "epd_1234",
			RulesetResultsJSON:    json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
			OccurredAt:            baseTime.Add(time.Duration(i) * time.Second),
		}
		if err := appender.EnqueueRuleEvaluation(ctx, rec, nil); err != nil {
			t.Fatalf("EnqueueRuleEvaluation(%d): %v", i, err)
		}
	}
	if err := appender.EnqueueConfigMutation(ctx, &RulesetAuditLogRecord{
		TenantID:      "acme",
		ID:            "ral_1",
		Action:        AuditActionCreate,
		ActorID:       "usr_admin",
		ActorKind:     AuditActorHuman,
		ScopeType:     RulesetScopeRepo,
		ScopeID:       "monorepo",
		RulesetID:     "rs_1",
		BeforeJSON:    json.RawMessage(`{}`),
		AfterJSON:     json.RawMessage(`{"enforcement":"active"}`),
		PolicyVersion: 1,
		DedupID:       "dedup_1",
		OccurredAt:    baseTime,
	}, nil); err != nil {
		t.Fatalf("EnqueueConfigMutation: %v", err)
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	signer := NewLocalKMSSigner()
	lockStore := NewMemoryObjectLockStore()
	checkpointJob := NewAuditCheckpointJob(counted, signer, lockStore, AuditCheckpointJobConfig{
		HashAlg: AuditHashAlgSHA256,
		Events:  gatePub,
		Now:     clock,
	})

	cp1, err := checkpointJob.CheckpointTenant(ctx, "acme")
	if err != nil {
		t.Fatalf("CheckpointTenant(1): %v", err)
	}
	if cp1 == nil {
		t.Fatalf("expected non-nil checkpoint")
	}
	if cp1.Payload.HashAlg != AuditHashAlgSHA256 || cp1.Payload.SigAlg != SigAlgEdDSA || cp1.Payload.KMSKeyID == "" {
		t.Fatalf("missing PQC crypto-agility fields in manifest: %+v", cp1.Payload)
	}
	if cp1.Payload.ChainCount != 2 || len(cp1.Payload.Chains) != 2 {
		t.Fatalf("expected 2 chains (rule_evaluations + ruleset_audit_log), got %d", cp1.Payload.ChainCount)
	}
	if cp1.RetainUntil == nil || cp1.RetainUntil.Year() != baseTime.Year()+DefaultAuditRetentionYears {
		t.Fatalf("expected 7-year compliance retention, got %v", cp1.RetainUntil)
	}

	// Verify WORM Object Lock rejects overwrite of anchored checkpoint key.
	err = lockStore.PutLockedObject(ctx, ObjectLockPutRequest{
		TenantID:    "acme",
		Key:         cp1.ObjectKey,
		Body:        []byte(`{"tampered":true}`),
		LockMode:    ObjectLockModeCompliance,
		RetainUntil: *cp1.RetainUntil,
	})
	if !errors.Is(err, ErrObjectLocked) {
		t.Fatalf("expected ErrObjectLocked on overwrite, got %v", err)
	}

	// Verify audit.checkpoint event was emitted.
	if len(pub.byType(EventAuditCheckpoint)) != 1 {
		t.Fatalf("expected 1 audit.checkpoint event, got %d", len(pub.byType(EventAuditCheckpoint)))
	}

	// Run incremental verifier Pass 1: reads strictly (0, 3] for eval chain and (0, 1] for config chain.
	verifier := NewAuditVerifier(counted, signer, lockStore, AuditVerifierConfig{
		Events: gatePub,
		Now:    clock,
	})
	counted.resetCounts()
	rep1, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantIncremental(1): %v", err)
	}
	if !rep1.Passed || rep1.RowsVerified != 4 || rep1.ChainsChecked != 2 {
		t.Fatalf("unexpected pass 1 report: %+v", rep1)
	}
	if counted.verificationUpdates != 1 {
		t.Fatalf("expected 1 batched verification update (zero N+1), got %d", counted.verificationUpdates)
	}

	// Verify head cursors were updated.
	evalHead, err := memStore.GetAuditChainHead(ctx, "acme", EvalChainID("monorepo", 0))
	if err != nil {
		t.Fatalf("GetAuditChainHead: %v", err)
	}
	if evalHead.LastVerifiedSeq != 3 || evalHead.LastVerifiedHash != evalHead.HeadHash || evalHead.LastCheckpointID != cp1.Payload.CheckpointID || evalHead.LastVerifiedAt == nil {
		t.Fatalf("head verification cursor not updated: %+v", evalHead)
	}

	// Run incremental verifier Pass 2 with no new rows: must read 0 rows!
	counted.resetCounts()
	rep2, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantIncremental(2): %v", err)
	}
	if !rep2.Passed || rep2.RowsVerified != 0 || len(counted.evalRangeCalls) != 0 || len(counted.configRangeCalls) != 0 {
		t.Fatalf("expected 0 row reads on already-verified checkpoint, got rows=%d evalCalls=%v configCalls=%v", rep2.RowsVerified, counted.evalRangeCalls, counted.configRangeCalls)
	}

	// Rotate KMS key, append rows 4 and 5, anchor checkpoint 2, and verify strictly (3, 5] with 0 re-reads of 1..3!
	now = baseTime.Add(5 * time.Minute)
	newKeyID, err := signer.RotateTenantKey("acme")
	if err != nil {
		t.Fatalf("RotateTenantKey: %v", err)
	}
	for i := 4; i <= 5; i++ {
		rec := &RuleEvaluationRecord{
			TenantID:              "acme",
			ID:                    idForPartition(0, i),
			OrgID:                 "org_acme",
			RepoID:                "monorepo",
			TargetCategory:        RulesetCategoryBranch,
			TargetRef:             "refs/heads/main",
			EventKind:             AuditEventPRMerge,
			DecisionID:            "dec_" + string(rune('0'+i)),
			Source:                AuditSourceGate,
			ActorID:               "usr_bob",
			ActorKind:             AuditActorHuman,
			EnforcedResult:        AuditEnforcedPassed,
			ShadowResult:          ShadowResultNone,
			EvaluatedPolicyDigest: "epd_5678",
			RulesetResultsJSON:    json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
			OccurredAt:            now.Add(time.Duration(i) * time.Second),
		}
		if err := appender.EnqueueRuleEvaluation(ctx, rec, nil); err != nil {
			t.Fatalf("EnqueueRuleEvaluation(%d): %v", i, err)
		}
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush(2): %v", err)
	}

	cp2, err := checkpointJob.CheckpointTenant(ctx, "acme")
	if err != nil {
		t.Fatalf("CheckpointTenant(2): %v", err)
	}
	if cp2.Payload.PrevCheckpointID != cp1.Payload.CheckpointID || cp2.Payload.KMSKeyID != newKeyID {
		t.Fatalf("expected chained checkpoint with rotated key, got prev=%q key=%q", cp2.Payload.PrevCheckpointID, cp2.Payload.KMSKeyID)
	}
	// Historical checkpoint 1 must still verify after KMS key rotation.
	if err := VerifyCheckpointManifest(ctx, signer, cp1); err != nil {
		t.Fatalf("historical checkpoint failed verification after key rotation: %v", err)
	}

	counted.resetCounts()
	rep3, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantIncremental(3): %v", err)
	}
	if !rep3.Passed || rep3.RowsVerified != 2 {
		t.Fatalf("expected strictly 2 new rows verified, got %+v", rep3)
	}
	if len(counted.evalRangeCalls) != 1 || counted.evalRangeCalls[0] != [2]int64{3, 5} {
		t.Fatalf("expected single range read (3, 5], got %v", counted.evalRangeCalls)
	}
	for _, seq := range counted.evalSeqsRead {
		if seq <= 3 {
			t.Fatalf("incremental verifier re-read already-verified seq %d", seq)
		}
	}
	if len(counted.configRangeCalls) != 0 {
		t.Fatalf("expected 0 config range reads (unchanged chain), got %v", counted.configRangeCalls)
	}
}

func TestTamperDetectionAgainstAnchoredCheckpointEmitsHighPriorityAlert(t *testing.T) {
	ctx := context.Background()
	memStore := NewMemoryStore()
	pub := &recordingEventPublisher{}
	gatePub := NewGateEventPublisher(pub)

	appender := NewAuditAppender(memStore, AuditAppenderConfig{
		FlushInterval: 5 * time.Millisecond,
		Events:        gatePub,
	})
	defer appender.Close()

	for i := 1; i <= 3; i++ {
		rec := &RuleEvaluationRecord{
			TenantID:           "acme",
			ID:                 idForPartition(0, i),
			RepoID:             "monorepo",
			TargetCategory:     RulesetCategoryBranch,
			TargetRef:          "refs/heads/main",
			EventKind:          AuditEventPRMerge,
			DecisionID:         "dec_tamper_" + string(rune('0'+i)),
			Source:             AuditSourceGate,
			ActorID:            "usr_alice",
			ActorKind:          AuditActorHuman,
			EnforcedResult:     AuditEnforcedPassed,
			ShadowResult:       ShadowResultNone,
			RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[]}`),
		}
		if err := appender.EnqueueRuleEvaluation(ctx, rec, nil); err != nil {
			t.Fatalf("EnqueueRuleEvaluation: %v", err)
		}
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	signer := NewLocalKMSSigner()
	lockStore := NewMemoryObjectLockStore()
	checkpointJob := NewAuditCheckpointJob(memStore, signer, lockStore, AuditCheckpointJobConfig{Events: gatePub})
	cp, err := checkpointJob.CheckpointTenant(ctx, "acme")
	if err != nil {
		t.Fatalf("CheckpointTenant: %v", err)
	}

	// Simulate a malicious DB admin tampering with a single gate.rule_evaluations row (seq 2).
	key := entityKey("acme", EvalChainID("monorepo", 0))
	memStore.mu.Lock()
	memStore.ruleEvaluations[key][1].ActorID = "usr_forged"
	memStore.mu.Unlock()

	verifier := NewAuditVerifier(memStore, signer, lockStore, AuditVerifierConfig{
		Events: gatePub,
		OwnersResolver: func(_ context.Context, _ string, _ RulesetScopeType, _ string) []string {
			return []string{"usr_sec_owner"}
		},
	})
	rep, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantIncremental: %v", err)
	}
	if rep.Passed || len(rep.Failures) != 1 {
		t.Fatalf("expected verification failure on tampered row, got %+v", rep)
	}
	if rep.Failures[0].ExpectedSeq != 2 {
		t.Fatalf("expected failure at seq 2, got %+v", rep.Failures[0])
	}

	// Verify last_verified_seq did NOT advance.
	head, err := memStore.GetAuditChainHead(ctx, "acme", EvalChainID("monorepo", 0))
	if err != nil {
		t.Fatalf("GetAuditChainHead: %v", err)
	}
	if head.LastVerifiedSeq != 0 {
		t.Fatalf("last_verified_seq must not advance on failure, got %d", head.LastVerifiedSeq)
	}

	// Verify high-priority gate.audit.verification_failed event was emitted.
	failEvents := pub.byType(EventAuditVerificationFailed)
	if len(failEvents) != 1 {
		t.Fatalf("expected 1 audit.verification_failed event, got %d", len(failEvents))
	}
	var payload AuditVerificationFailedPayload
	if err := json.Unmarshal(failEvents[0].Envelope.Payload, &payload); err != nil {
		t.Fatalf("unmarshal verification_failed payload: %v", err)
	}
	if payload.Priority != EventPriorityHigh || payload.CheckpointID != cp.Payload.CheckpointID || payload.FailureCount != 1 {
		t.Fatalf("unexpected verification_failed payload: %+v", payload)
	}

	// Even if attacker re-hashes rows 2..3 in Postgres to make internal links consistent,
	// the anchored S3 Object Lock checkpoint head_hash STILL catches the rewrite!
	memStore.mu.Lock()
	rows := memStore.ruleEvaluations[key]
	prevHash := rows[0].EventHash
	for i := 1; i < len(rows); i++ {
		rows[i].PrevEventHash = prevHash
		canon, _ := CanonicalRuleEvaluationPayload(rows[i])
		rows[i].EventHash = ComputeChainedEventHash(prevHash, canon)
		prevHash = rows[i].EventHash
	}
	memStore.mu.Unlock()

	repRehashed, err := verifier.VerifyTenantIncremental(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantIncremental(rehashed): %v", err)
	}
	if repRehashed.Passed || len(repRehashed.Failures) != 1 || !strings.Contains(repRehashed.Failures[0].Reason, "anchored checkpoint head_hash") {
		t.Fatalf("expected anchored checkpoint mismatch after DB re-hash, got %+v", repRehashed)
	}

	// Verify explicit full-genesis compliance export catches the same tampering.
	repGenesis, err := verifier.VerifyTenantFromGenesis(ctx, "acme")
	if err != nil {
		t.Fatalf("VerifyTenantFromGenesis: %v", err)
	}
	if repGenesis.Passed || repGenesis.Mode != "genesis" {
		t.Fatalf("expected genesis verification failure, got %+v", repGenesis)
	}
}

func TestDisableMergeReenableProducesChainedAuditAndFiresDowngradeToWebhooksAndNotify(t *testing.T) {
	ctx := tenant.WithTenant(context.Background(), "acme")
	memStore := NewMemoryStore()
	pub := &recordingEventPublisher{}
	gatePub := NewGateEventPublisher(pub)

	appender := NewAuditAppender(memStore, AuditAppenderConfig{
		FlushInterval: 5 * time.Millisecond,
		Events:        gatePub,
	})
	defer appender.Close()

	svc := NewService(
		memStore,
		WithEventPublisher(pub),
		WithTerminalAuditSink(appender),
		WithConfigAuditSink(appender),
		WithScopeOwnersResolver(func(_ context.Context, _ string, _ RulesetScopeType, _ string) []string {
			return []string{"usr_owner"}
		}),
	)

	// 1. Create active branch ruleset.
	created, err := svc.CreateRuleset(ctx, CreateRulesetInput{
		ScopeType:      RulesetScopeRepo,
		ScopeID:        "monorepo",
		Name:           "protect-main",
		TargetCategory: RulesetCategoryBranch,
		Enforcement:    EnforcementActive,
		RefSelector:    RefSelector{Include: []string{"refs/heads/main"}},
		Rules: []RulesetRule{
			{RuleType: RuleDeletion, Params: json.RawMessage(`{}`)},
		},
		ActorID: "usr_admin",
	})
	if err != nil {
		t.Fatalf("CreateRuleset: %v", err)
	}

	// 2. Disable ruleset (active -> disabled): must fire ruleset.enforcement_downgraded.
	disabled := EnforcementDisabled
	resDisabled, err := svc.UpdateRuleset(ctx, UpdateRulesetInput{
		ScopeType:       RulesetScopeRepo,
		ScopeID:         "monorepo",
		RulesetID:       created.Ruleset.ID,
		ExpectedVersion: created.Ruleset.PolicyVersion,
		Enforcement:     &disabled,
		ActorID:         "usr_rogue_admin",
	})
	if err != nil {
		t.Fatalf("UpdateRuleset(disable): %v", err)
	}

	// 3. Land a merge while disabled (recorded in gate.rule_evaluations).
	appender.RecordLandedMerge(ctx, &MergeDecision{
		ID:                    "dec_window_merge",
		TenantID:              "acme",
		RepoID:                "monorepo",
		PRID:                  "pr_99",
		TargetRef:             "refs/heads/main",
		ExpectedBaseOID:       "aaa",
		EvaluatedHeadOID:      "bbb",
		MergedCommitOID:       "ccc",
		EvaluatedPolicyDigest: "epd_none",
		EnforcedResult:        "PASSED",
		ShadowResult:          "NONE",
		Status:                MergeDecisionLanded,
		ActorID:               "usr_rogue_admin",
	}, nil)

	// 4. Re-enable ruleset (disabled -> active): should NOT fire downgrade (upgrade only).
	active := EnforcementActive
	if _, err := svc.UpdateRuleset(ctx, UpdateRulesetInput{
		ScopeType:       RulesetScopeRepo,
		ScopeID:         "monorepo",
		RulesetID:       created.Ruleset.ID,
		ExpectedVersion: resDisabled.Ruleset.PolicyVersion,
		Enforcement:     &active,
		ActorID:         "usr_rogue_admin",
	}); err != nil {
		t.Fatalf("UpdateRuleset(re-enable): %v", err)
	}

	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Verify chained gate.ruleset_audit_log rows capture CREATE -> DISABLE -> RE-ENABLE.
	configRows, err := memStore.ListRulesetAuditLogByScope(ctx, "acme", RulesetScopeRepo, "monorepo", 0, 10)
	if err != nil {
		t.Fatalf("ListRulesetAuditLogByScope: %v", err)
	}
	if len(configRows) != 3 {
		t.Fatalf("expected 3 chained config audit rows, got %d", len(configRows))
	}
	if err := VerifyRulesetAuditLogChain("acme", RulesetScopeRepo, "monorepo", configRows); err != nil {
		t.Fatalf("VerifyRulesetAuditLogChain failed: %v", err)
	}

	// Verify exactly 1 ruleset.enforcement_downgraded event fired (for disable, not create or re-enable).
	downgrades := pub.byType(EventRulesetEnforcementDowngraded)
	if len(downgrades) != 1 {
		t.Fatalf("expected 1 ruleset.enforcement_downgraded event, got %d", len(downgrades))
	}

	// Wire event end-to-end into stravin-webhooks and stravin-notify!
	var webhookHits int
	var webhookPriority string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits++
		webhookPriority = r.Header.Get("X-Stravin-Priority")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	whSvc, err := webhooks.NewService(
		webhooks.NewMemoryStore(),
		webhooks.WithSSRFConfig(webhooks.SSRFConfig{AllowPrivateNetworks: true, RequireHTTPS: false}),
	)
	if err != nil {
		t.Fatalf("webhooks.NewService: %v", err)
	}
	if _, err := whSvc.CreateEndpoint(ctx, webhooks.CreateEndpointInput{
		RepoID: "monorepo",
		URL:    srv.URL,
		Events: []string{"*"},
	}); err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
	whConsumer := webhooks.NewEventConsumer(whSvc, nil)

	rawEvt, err := json.Marshal(downgrades[0].Envelope)
	if err != nil {
		t.Fatalf("marshal downgrade envelope: %v", err)
	}
	if err := whConsumer.HandleMessage(ctx, downgrades[0].Subject, rawEvt); err != nil {
		t.Fatalf("webhooks.HandleMessage: %v", err)
	}
	if webhookHits != 1 || webhookPriority != "high" {
		t.Fatalf("expected 1 high-priority webhook delivery, got hits=%d priority=%q", webhookHits, webhookPriority)
	}

	// Wire same event into stravin-notify (even with quiet hours + daily digest + mute, high-priority alert delivers!).
	notifySvc, err := notify.NewService(
		notify.NewMemoryStore(),
		notify.WithAccessChecker(allowAllAccessChecker{}),
	)
	if err != nil {
		t.Fatalf("notify.NewService: %v", err)
	}
	if _, err := notifySvc.UpdatePreferences(ctx, "usr_owner", notify.Preferences{
		RepoID:        "monorepo",
		DefaultLevel:  notify.NotificationLevelMute,
		DigestCadence: notify.DigestCadenceDaily,
		QuietHours: notify.QuietHours{
			Enabled:             true,
			StartLocal:          "00:00",
			EndLocal:            "00:00",
			Timezone:            "UTC",
			AllowSecurityAlerts: true,
		},
		Channels: map[notify.ChannelKind]bool{
			notify.ChannelInApp: true,
			notify.ChannelEmail: true,
		},
	}); err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}
	notifyConsumer := notify.NewEventConsumer(notifySvc, nil)
	if err := notifyConsumer.HandleMessage(ctx, downgrades[0].Subject, rawEvt); err != nil {
		t.Fatalf("notify.HandleMessage: %v", err)
	}
	items, unread, err := notifySvc.ListInbox(ctx, "usr_owner", notify.InboxItemStateUnread, 10)
	if err != nil || len(items) != 1 || unread != 1 {
		t.Fatalf("expected 1 unread high-priority alert for usr_owner, got len=%d unread=%d err=%v", len(items), unread, err)
	}
	if items[0].TriggerType != EventRulesetEnforcementDowngraded {
		t.Fatalf("unexpected trigger type %q", items[0].TriggerType)
	}
}

func TestS3ObjectLockAndAWSKMSAdaptersWireFormatAndCrossTenantIsolation(t *testing.T) {
	ctx := context.Background()

	// Test S3ObjectLockStore wire format (COMPLIANCE header, Content-MD5, SigV4).
	var gotLockMode, gotRetainUntil, gotMD5, gotAuth string
	objects := make(map[string][]byte)
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			gotLockMode = r.Header.Get("x-amz-object-lock-mode")
			gotRetainUntil = r.Header.Get("x-amz-object-lock-retain-until-date")
			gotMD5 = r.Header.Get("Content-MD5")
			gotAuth = r.Header.Get("Authorization")
			body, _ := io.ReadAll(r.Body)
			key := strings.TrimPrefix(r.URL.Path, "/audit-bucket/")
			objects[key] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			if r.URL.Query().Get("list-type") == "2" {
				prefix := r.URL.Query().Get("prefix")
				var b strings.Builder
				b.WriteString(`<ListBucketResult>`)
				for k := range objects {
					if strings.HasPrefix(k, prefix) {
						b.WriteString(`<Contents><Key>` + k + `</Key></Contents>`)
					}
				}
				b.WriteString(`</ListBucketResult>`)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(b.String()))
				return
			}
			key := strings.TrimPrefix(r.URL.Path, "/audit-bucket/")
			if body, ok := objects[key]; ok {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(body)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s3Srv.Close()

	// Test AWSKMSSigner wire format (TrentService.Sign & Verify with PQC alg).
	var gotKMSTarget, gotKMSAlg string
	kmsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKMSTarget = r.Header.Get("X-Amz-Target")
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotKMSAlg = req["SigningAlgorithm"]
		if gotKMSTarget == "TrentService.Sign" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"KeyId":            req["KeyId"],
				"SigningAlgorithm": req["SigningAlgorithm"],
				"Signature":        base64.StdEncoding.EncodeToString([]byte("mock-ml-dsa-sig")),
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"SignatureValid": true})
	}))
	defer kmsSrv.Close()

	s3Store, err := NewS3ObjectLockStore(S3ObjectLockStoreConfig{
		Endpoint:       s3Srv.URL,
		Bucket:         "audit-bucket",
		Region:         "us-east-1",
		AccessKey:      "AKIA_TEST",
		SecretKey:      "SECRET_TEST",
		ForcePathStyle: true,
	})
	if err != nil {
		t.Fatalf("NewS3ObjectLockStore: %v", err)
	}
	kmsSigner, err := NewAWSKMSSigner(AWSKMSSignerConfig{
		Endpoint:         kmsSrv.URL,
		Region:           "us-east-1",
		AccessKey:        "AKIA_TEST",
		SecretKey:        "SECRET_TEST",
		SigningAlgorithm: "ML_DSA_65",
		KeyIDResolver: func(_ context.Context, tenantID string) (string, error) {
			return "alias/stravin-audit-" + tenantID, nil
		},
	})
	if err != nil {
		t.Fatalf("NewAWSKMSSigner: %v", err)
	}

	memStore := NewMemoryStore()
	appender := NewAuditAppender(memStore, AuditAppenderConfig{FlushInterval: 5 * time.Millisecond})
	defer appender.Close()
	if err := appender.EnqueueRuleEvaluation(ctx, &RuleEvaluationRecord{
		TenantID:           "tenant-a",
		ID:                 idForPartition(0, 1),
		RepoID:             "repo-a",
		TargetCategory:     RulesetCategoryBranch,
		TargetRef:          "refs/heads/main",
		EventKind:          AuditEventPRMerge,
		DecisionID:         "dec_a1",
		Source:             AuditSourceGate,
		ActorID:            "usr_a",
		ActorKind:          AuditActorHuman,
		EnforcedResult:     AuditEnforcedPassed,
		RulesetResultsJSON: json.RawMessage(`{}`),
	}, nil); err != nil {
		t.Fatalf("EnqueueRuleEvaluation: %v", err)
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	job := NewAuditCheckpointJob(memStore, kmsSigner, s3Store, AuditCheckpointJobConfig{HashAlg: AuditHashAlgSHA384})
	cp, err := job.CheckpointTenant(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("CheckpointTenant: %v", err)
	}
	if gotLockMode != ObjectLockModeCompliance || gotRetainUntil == "" || gotMD5 == "" || !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("missing S3 Object Lock / SigV4 headers: mode=%q retain=%q md5=%q auth=%q", gotLockMode, gotRetainUntil, gotMD5, gotAuth)
	}
	if gotKMSTarget != "TrentService.Sign" || gotKMSAlg != "ML_DSA_65" || cp.Payload.HashAlg != AuditHashAlgSHA384 {
		t.Fatalf("unexpected KMS PQC headers: target=%q alg=%q hash=%q", gotKMSTarget, gotKMSAlg, cp.Payload.HashAlg)
	}

	// Cross-tenant isolation: tenant-b cannot read tenant-a's checkpoint object!
	if _, err := s3Store.GetObject(ctx, "tenant-b", cp.ObjectKey); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for cross-tenant GetObject, got %v", err)
	}
	if _, err := s3Store.GetLatestCheckpoint(ctx, "tenant-b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for tenant-b latest checkpoint, got %v", err)
	}
}

func TestDetectRulesetDowngradeAllTriggersAndBypassExemptEvents(t *testing.T) {
	ctx := context.Background()
	memStore := NewMemoryStore()
	pub := &recordingEventPublisher{}
	gatePub := NewGateEventPublisher(pub)

	// 1. Test DetectRulesetDowngrade triggers: protect_codeowners_file off, bypass list growth, exempt added, delete.
	trueVal := true
	falseVal := false
	before := &Ruleset{
		ID:          "rs_1",
		Enforcement: EnforcementActive,
		Rules: []RulesetRule{
			{
				ID:       "r_co",
				RuleType: RuleCodeOwnersReview,
				Params:   mustJSON(t, CodeOwnersReviewParams{ProtectCodeownersFile: &trueVal}),
			},
			{
				ID:       "r_pr",
				RuleType: RulePullRequestApprovals,
				Params:   json.RawMessage(`{"min_approvals":1,"bypass_actors":[{"actor_type":"org_role","actor_ref":"owner","bypass_mode":"always"}]}`),
			},
		},
	}
	after := &Ruleset{
		ID:          "rs_1",
		Enforcement: EnforcementEvaluate,
		Rules: []RulesetRule{
			{
				ID:       "r_co",
				RuleType: RuleCodeOwnersReview,
				Params:   mustJSON(t, CodeOwnersReviewParams{ProtectCodeownersFile: &falseVal}),
			},
			{
				ID:       "r_pr",
				RuleType: RulePullRequestApprovals,
				Params:   json.RawMessage(`{"min_approvals":1,"bypass_actors":[{"actor_type":"org_role","actor_ref":"owner","bypass_mode":"always"},{"actor_type":"app","actor_ref":"app_bot","bypass_mode":"exempt"}]}`),
			},
		},
	}
	reasons := DetectRulesetDowngrade(before, after)
	want := map[DowngradeReason]bool{
		DowngradeEnforcementWeakened:  true,
		DowngradeProtectCodeownersOff: true,
		DowngradeBypassListGrown:      true,
		DowngradeExemptAdded:          true,
	}
	for _, r := range reasons {
		delete(want, r)
	}
	if len(want) != 0 {
		t.Fatalf("missing downgrade reasons: %v (got %v)", want, reasons)
	}
	if delReasons := DetectRulesetDowngrade(before, nil); len(delReasons) != 1 || delReasons[0] != DowngradeRulesetDeleted {
		t.Fatalf("expected DowngradeRulesetDeleted, got %v", delReasons)
	}

	// 2. Test rule.evaluated, rule.bypassed, and rule.exempted emitted by AuditAppender after commit.
	appender := NewAuditAppender(memStore, AuditAppenderConfig{
		FlushInterval: 5 * time.Millisecond,
		Events:        gatePub,
	})
	defer appender.Close()

	if err := appender.EnqueueRuleEvaluation(ctx, &RuleEvaluationRecord{
		TenantID:           "acme",
		ID:                 idForPartition(0, 10),
		RepoID:             "monorepo",
		TargetCategory:     RulesetCategoryBranch,
		TargetRef:          "refs/heads/main",
		EventKind:          AuditEventPRMerge,
		DecisionID:         "dec_bypass_1",
		Source:             AuditSourceGate,
		ActorID:            "usr_admin",
		ActorKind:          AuditActorHuman,
		EnforcedResult:     AuditEnforcedBypassed,
		BypassUsed:         true,
		RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[{"rule_id":"r_1","rule_type":"pull_request_approvals","result":"BYPASSED","bypass_actor_id":"usr_admin","bypass_mode":"always","bypass_reason":"Sev-1 hotfix"}]}`),
	}, nil); err != nil {
		t.Fatalf("EnqueueRuleEvaluation(bypass): %v", err)
	}
	if err := appender.EnqueueRuleEvaluation(ctx, &RuleEvaluationRecord{
		TenantID:           "acme",
		ID:                 idForPartition(0, 11),
		RepoID:             "monorepo",
		TargetCategory:     RulesetCategoryBranch,
		TargetRef:          "refs/heads/main",
		EventKind:          AuditEventDirectPush,
		DecisionID:         "dec_exempt_1",
		Source:             AuditSourceCore,
		ActorID:            "app_release",
		ActorKind:          AuditActorApp,
		EnforcedResult:     AuditEnforcedExempt,
		ExemptUsed:         true,
		RulesetResultsJSON: json.RawMessage(`{"rulesets":[],"rule_outcomes":[{"rule_id":"r_2","rule_type":"update","result":"EXEMPT","bypass_actor_id":"app_release","bypass_mode":"exempt","bypass_reason":"release automation"}]}`),
	}, nil); err != nil {
		t.Fatalf("EnqueueRuleEvaluation(exempt): %v", err)
	}
	if err := appender.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	if len(pub.byType(EventRuleEvaluated)) != 2 {
		t.Fatalf("expected 2 rule.evaluated events, got %d", len(pub.byType(EventRuleEvaluated)))
	}
	if len(pub.byType(EventRuleBypassed)) != 1 {
		t.Fatalf("expected 1 rule.bypassed event, got %d", len(pub.byType(EventRuleBypassed)))
	}
	if len(pub.byType(EventRuleExempted)) != 1 {
		t.Fatalf("expected 1 rule.exempted event, got %d", len(pub.byType(EventRuleExempted)))
	}
}

type allowAllAccessChecker struct{}

func (allowAllAccessChecker) FilterAuthorized(_ context.Context, _, _, _ string, ids []string) ([]string, error) {
	return ids, nil
}

func idForPartition(target int16, n int) string {
	for i := n * 100; ; i++ {
		cand := "ev_p_" + string(rune('a'+(i%26))) + "_" + time.Unix(int64(i), 0).UTC().Format("150405")
		if ChainPartitionForEventID(cand) == target {
			return cand
		}
	}
}
