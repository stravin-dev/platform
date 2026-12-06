package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// ChainPartitionForEventID computes the deterministic 16-way chain partition fnv64a(event_id) % 16 (ADR-0007 §4.3).
func ChainPartitionForEventID(eventID string) int16 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(eventID))
	return int16(h.Sum64() % AuditChainCount)
}

// EvalChainID returns the canonical chain_id for a repository's evaluation chain partition.
func EvalChainID(repoID string, partition int16) string {
	return fmt.Sprintf("eval:%s:%d", strings.TrimSpace(repoID), partition)
}

// ConfigChainID returns the canonical chain_id for a scope's ruleset audit log chain.
func ConfigChainID(scopeType RulesetScopeType, scopeID string) string {
	return fmt.Sprintf("config:%s:%s", scopeType, strings.TrimSpace(scopeID))
}

// ComputeGenesisHash returns SHA-256("stravin-audit-v1" || tenant_id || chain_id) (ADR-0007 §4.3).
func ComputeGenesisHash(tenantID, chainID string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(AuditGenesisPrefix))
	_, _ = h.Write([]byte(tenantID))
	_, _ = h.Write([]byte(chainID))
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeChainedEventHash returns SHA-256(prev_event_hash || JCS(row_without_hash_fields)) (ADR-0007 §4.3).
func ComputeChainedEventHash(prevEventHash string, canonicalRowJSON []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(prevEventHash))
	_, _ = h.Write(canonicalRowJSON)
	return hex.EncodeToString(h.Sum(nil))
}

// CanonicalizeJSON transforms any valid JSON document into RFC 8785 JCS canonical form:
// - Object keys sorted by UTF-16 code units
// - No insignificant whitespace
// - Strings escaped per RFC 8785 §3.2.2.2 (no HTML escaping of <, >, &)
// - Numbers formatted per ES6 / RFC 8785 §3.2.2.3 (-0 normalized to 0)
func CanonicalizeJSON(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, fmt.Errorf("decode json for JCS: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing data in json for JCS")
	}
	var buf bytes.Buffer
	if err := writeJCSValue(&buf, val); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CanonicalizeValue marshals v to JSON and returns its RFC 8785 JCS canonical bytes.
func CanonicalizeValue(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal value for JCS: %w", err)
	}
	return CanonicalizeJSON(raw)
}

func writeJCSValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		writeJCSString(buf, x)
	case json.Number:
		return writeJCSNumber(buf, x)
	case float64:
		return writeJCSFloat(buf, x)
	case []any:
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJCSValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			return compareUTF16(keys[i], keys[j]) < 0
		})
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJCSString(buf, k)
			buf.WriteByte(':')
			if err := writeJCSValue(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unsupported JCS value type %T", v)
	}
	return nil
}

// compareUTF16 compares two UTF-8 strings by their UTF-16 code unit sequence (RFC 8785 §3.2.3).
func compareUTF16(a, b string) int {
	if a == b {
		return 0
	}
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	n := len(ua)
	if len(ub) < n {
		n = len(ub)
	}
	for i := 0; i < n; i++ {
		if ua[i] != ub[i] {
			if ua[i] < ub[i] {
				return -1
			}
			return 1
		}
	}
	if len(ua) < len(ub) {
		return -1
	}
	return 1
}

// writeJCSString escapes strings strictly per RFC 8785 §3.2.2.2 (no unnecessary HTML escaping).
func writeJCSString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r >= 0 && r < 0x20 {
				_, _ = fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

func writeJCSNumber(buf *bytes.Buffer, n json.Number) error {
	s := n.String()
	// Exact integer fast-path for int64 values without exponent or decimal point.
	if !strings.ContainsAny(s, ".eE") {
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			if iv == 0 {
				buf.WriteByte('0')
				return nil
			}
			buf.WriteString(strconv.FormatInt(iv, 10))
			return nil
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("parse JCS number %q: %w", s, err)
	}
	return writeJCSFloat(buf, f)
}

func writeJCSFloat(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("non-finite number not allowed in JCS")
	}
	if f == 0 {
		buf.WriteByte('0')
		return nil
	}
	// ES6 Number.prototype.toString() formatting:
	// Use fixed notation for 1e-6 <= |f| < 1e21, exponential notation otherwise.
	abs := math.Abs(f)
	if abs >= 1e-6 && abs < 1e21 {
		s := strconv.FormatFloat(f, 'f', -1, 64)
		buf.WriteString(s)
		return nil
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	// Strip leading zeros in exponent (e.g. "1e+07" -> "1e+7", "1e-07" -> "1e-7").
	if idx := strings.IndexByte(s, 'e'); idx >= 0 && idx+2 < len(s) {
		mantissa := s[:idx]
		sign := s[idx+1 : idx+2]
		exp := strings.TrimLeft(s[idx+2:], "0")
		if exp == "" {
			exp = "0"
		}
		buf.WriteString(mantissa)
		buf.WriteByte('e')
		buf.WriteString(sign)
		buf.WriteString(exp)
		return nil
	}
	buf.WriteString(s)
	return nil
}

// CanonicalRuleEvaluationPayload computes the RFC 8785 JCS bytes of a RuleEvaluationRecord
// excluding prev_event_hash, event_hash, and tombstoned_at.
// occurred_at is normalized to UTC microsecond precision to match Postgres TIMESTAMPTZ round-trips,
// and ruleset_results_json is canonicalized via JCS so Postgres JSONB key reordering never breaks verification.
func CanonicalRuleEvaluationPayload(r *RuleEvaluationRecord) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil RuleEvaluationRecord", ErrInvalidArgument)
	}
	resultsCanon, err := CanonicalizeJSON(r.RulesetResultsJSON)
	if err != nil {
		return nil, fmt.Errorf("canonicalize ruleset_results_json: %w", err)
	}
	var resultsVal any
	dec := json.NewDecoder(bytes.NewReader(resultsCanon))
	dec.UseNumber()
	if err := dec.Decode(&resultsVal); err != nil {
		return nil, fmt.Errorf("decode canonical ruleset_results_json: %w", err)
	}

	payload := map[string]any{
		"tenant_id":               r.TenantID,
		"id":                      r.ID,
		"org_id":                  r.OrgID,
		"repo_id":                 r.RepoID,
		"target_category":         string(r.TargetCategory),
		"target_ref":              r.TargetRef,
		"event_kind":              string(r.EventKind),
		"decision_id":             r.DecisionID,
		"source":                  string(r.Source),
		"pull_request_id":         r.PullRequestID,
		"pr_number":               r.PRNumber,
		"base_commit_oid":         r.BaseCommitOID,
		"head_commit_oid":         r.HeadCommitOID,
		"merged_commit_oid":       r.MergedCommitOID,
		"actor_id":                r.ActorID,
		"actor_kind":              string(r.ActorKind),
		"pr_author_id":            r.PRAuthorID,
		"pr_initiator_id":         r.PRInitiatorID,
		"last_pusher_id":          r.LastPusherID,
		"enforced_result":         string(r.EnforcedResult),
		"shadow_result":           string(r.ShadowResult),
		"bypass_used":             r.BypassUsed,
		"exempt_used":             r.ExemptUsed,
		"evaluated_policy_digest": r.EvaluatedPolicyDigest,
		"ruleset_results_json":    resultsVal,
		"chain_partition":         r.ChainPartition,
		"chain_seq":               r.ChainSeq,
		"trace_id":                r.TraceID,
		"occurred_at":             normalizeAuditTimestamp(r.OccurredAt),
	}
	return CanonicalizeValue(payload)
}

// CanonicalRulesetAuditLogPayload computes the RFC 8785 JCS bytes of a RulesetAuditLogRecord
// excluding prev_event_hash, event_hash, and tombstoned_at.
func CanonicalRulesetAuditLogPayload(r *RulesetAuditLogRecord) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil RulesetAuditLogRecord", ErrInvalidArgument)
	}
	beforeVal, err := decodeCanonicalJSONValue(r.BeforeJSON)
	if err != nil {
		return nil, fmt.Errorf("canonicalize before_json: %w", err)
	}
	afterVal, err := decodeCanonicalJSONValue(r.AfterJSON)
	if err != nil {
		return nil, fmt.Errorf("canonicalize after_json: %w", err)
	}

	payload := map[string]any{
		"tenant_id":      r.TenantID,
		"id":             r.ID,
		"action":         string(r.Action),
		"actor_id":       r.ActorID,
		"actor_kind":     string(r.ActorKind),
		"scope_type":     string(r.ScopeType),
		"scope_id":       r.ScopeID,
		"ruleset_id":     r.RulesetID,
		"before_json":    beforeVal,
		"after_json":     afterVal,
		"policy_version": r.PolicyVersion,
		"bundle_sha256":  r.BundleSHA256,
		"dedup_id":       r.DedupID,
		"chain_seq":      r.ChainSeq,
		"trace_id":       r.TraceID,
		"occurred_at":    normalizeAuditTimestamp(r.OccurredAt),
	}
	return CanonicalizeValue(payload)
}

func decodeCanonicalJSONValue(raw json.RawMessage) (any, error) {
	canon, err := CanonicalizeJSON(raw)
	if err != nil {
		return nil, err
	}
	var val any
	dec := json.NewDecoder(bytes.NewReader(canon))
	dec.UseNumber()
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	return val, nil
}

func normalizeAuditTimestamp(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

// LinkRuleEvaluationBatch assigns contiguous chain_seq, prev_event_hash, and event_hash
// starting from head for a deduplicated slice of RuleEvaluationRecord candidates.
func LinkRuleEvaluationBatch(head *AuditChainHead, candidates []*RuleEvaluationRecord) ([]*RuleEvaluationRecord, error) {
	if head == nil {
		return nil, fmt.Errorf("%w: nil chain head", ErrInvalidArgument)
	}
	seq := head.HeadSeq
	prevHash := head.HeadHash
	linked := make([]*RuleEvaluationRecord, len(candidates))
	for i, c := range candidates {
		cp := *c
		cp.OccurredAt = cp.OccurredAt.UTC().Truncate(time.Microsecond)
		if cp.ShadowResult == "" {
			cp.ShadowResult = ShadowResultNone
		}
		if cp.ActorKind == "" {
			cp.ActorKind = AuditActorHuman
		}
		if len(bytes.TrimSpace(cp.RulesetResultsJSON)) == 0 {
			cp.RulesetResultsJSON = json.RawMessage(`{}`)
		}
		seq++
		cp.ChainSeq = seq
		cp.PrevEventHash = prevHash
		canon, err := CanonicalRuleEvaluationPayload(&cp)
		if err != nil {
			return nil, err
		}
		cp.EventHash = ComputeChainedEventHash(prevHash, canon)
		prevHash = cp.EventHash
		linked[i] = &cp
	}
	return linked, nil
}

// LinkRulesetAuditLogBatch assigns contiguous chain_seq, prev_event_hash, and event_hash
// starting from head for a deduplicated slice of RulesetAuditLogRecord candidates.
func LinkRulesetAuditLogBatch(head *AuditChainHead, candidates []*RulesetAuditLogRecord) ([]*RulesetAuditLogRecord, error) {
	if head == nil {
		return nil, fmt.Errorf("%w: nil chain head", ErrInvalidArgument)
	}
	seq := head.HeadSeq
	prevHash := head.HeadHash
	linked := make([]*RulesetAuditLogRecord, len(candidates))
	for i, c := range candidates {
		cp := *c
		cp.OccurredAt = cp.OccurredAt.UTC().Truncate(time.Microsecond)
		if cp.ActorKind == "" {
			cp.ActorKind = AuditActorHuman
		}
		if len(bytes.TrimSpace(cp.BeforeJSON)) == 0 {
			cp.BeforeJSON = json.RawMessage(`{}`)
		}
		if len(bytes.TrimSpace(cp.AfterJSON)) == 0 {
			cp.AfterJSON = json.RawMessage(`{}`)
		}
		seq++
		cp.ChainSeq = seq
		cp.PrevEventHash = prevHash
		canon, err := CanonicalRulesetAuditLogPayload(&cp)
		if err != nil {
			return nil, err
		}
		cp.EventHash = ComputeChainedEventHash(prevHash, canon)
		prevHash = cp.EventHash
		linked[i] = &cp
	}
	return linked, nil
}

// VerifyRuleEvaluationChain validates full hash-chain continuity from genesis across rows ordered by chain_seq.
func VerifyRuleEvaluationChain(tenantID, repoID string, partition int16, rows []*RuleEvaluationRecord) error {
	chainID := EvalChainID(repoID, partition)
	expectedPrev := ComputeGenesisHash(tenantID, chainID)
	for i, row := range rows {
		wantSeq := int64(i + 1)
		if row.ChainSeq != wantSeq {
			return fmt.Errorf("%w: chain %s seq mismatch at index %d: got %d want %d", ErrAuditChainIntegrity, chainID, i, row.ChainSeq, wantSeq)
		}
		if row.PrevEventHash != expectedPrev {
			return fmt.Errorf("%w: chain %s seq %d prev_event_hash mismatch", ErrAuditChainIntegrity, chainID, row.ChainSeq)
		}
		canon, err := CanonicalRuleEvaluationPayload(row)
		if err != nil {
			return fmt.Errorf("%w: chain %s seq %d canonicalize: %w", ErrAuditChainIntegrity, chainID, row.ChainSeq, err)
		}
		wantHash := ComputeChainedEventHash(expectedPrev, canon)
		if row.EventHash != wantHash {
			return fmt.Errorf("%w: chain %s seq %d event_hash mismatch: got %s want %s", ErrAuditChainIntegrity, chainID, row.ChainSeq, row.EventHash, wantHash)
		}
		expectedPrev = row.EventHash
	}
	return nil
}

// VerifyRulesetAuditLogChain validates full hash-chain continuity from genesis across scope config rows ordered by chain_seq.
func VerifyRulesetAuditLogChain(tenantID string, scopeType RulesetScopeType, scopeID string, rows []*RulesetAuditLogRecord) error {
	chainID := ConfigChainID(scopeType, scopeID)
	expectedPrev := ComputeGenesisHash(tenantID, chainID)
	for i, row := range rows {
		wantSeq := int64(i + 1)
		if row.ChainSeq != wantSeq {
			return fmt.Errorf("%w: chain %s seq mismatch at index %d: got %d want %d", ErrAuditChainIntegrity, chainID, i, row.ChainSeq, wantSeq)
		}
		if row.PrevEventHash != expectedPrev {
			return fmt.Errorf("%w: chain %s seq %d prev_event_hash mismatch", ErrAuditChainIntegrity, chainID, row.ChainSeq)
		}
		canon, err := CanonicalRulesetAuditLogPayload(row)
		if err != nil {
			return fmt.Errorf("%w: chain %s seq %d canonicalize: %w", ErrAuditChainIntegrity, chainID, row.ChainSeq, err)
		}
		wantHash := ComputeChainedEventHash(expectedPrev, canon)
		if row.EventHash != wantHash {
			return fmt.Errorf("%w: chain %s seq %d event_hash mismatch: got %s want %s", ErrAuditChainIntegrity, chainID, row.ChainSeq, row.EventHash, wantHash)
		}
		expectedPrev = row.EventHash
	}
	return nil
}
