package index_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stravin.dev/platform/internal/index"
	"stravin.dev/platform/pkg/events"
	"stravin.dev/platform/pkg/tenant"
)

func TestTrigramIndex_IncrementalAndSnapshot(t *testing.T) {
	idx := index.NewEngine()
	ctxA := tenant.WithTenant(context.Background(), "tenant-a")

	_, err := idx.Reindex(ctxA, index.ReindexRequest{
		RepoID:       "acme/core",
		RefName:      "refs/heads/main",
		CommitOID:    "1111111111111111111111111111111111111111",
		TreeOID:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ObjectFormat: "sha1",
		Files: []index.FileChange{
			{
				Path:    "pkg/server/router.go",
				Content: "package server\n\n// HandleRequest routes incoming HTTP traffic.\nfunc HandleRequest(path string) error {\n\treturn nil\n}\n",
			},
			{
				Path:    "assets/logo.bin",
				Content: "PNG\x00\x01\x02binary-content-HandleRequest",
			},
		},
	})
	if err != nil {
		t.Fatalf("Reindex initial: %v", err)
	}

	// Binary file must be skipped; Go file must match.
	res, err := idx.Search(ctxA, index.SearchRequest{Query: "HandleRequest"})
	if err != nil {
		t.Fatalf("Search initial: %v", err)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "pkg/server/router.go" {
		t.Fatalf("expected 1 hit in pkg/server/router.go, got %+v", res.Hits)
	}

	// Oversized (>1 MiB) file must be skipped per core-index.md.
	oversized := strings.Repeat("HandleRequest\n", 100_000) // ~1.4 MiB
	_, err = idx.Reindex(ctxA, index.ReindexRequest{
		RepoID:    "acme/core",
		RefName:   "refs/heads/main",
		CommitOID: "2222222222222222222222222222222222222222",
		Files: []index.FileChange{
			{Path: "huge.txt", Content: oversized},
			{
				Path:    "pkg/server/router.go",
				Content: "package server\n\n// DispatchRequest routes incoming traffic.\nfunc DispatchRequest(path string) error {\n\treturn nil\n}\n",
			},
		},
	})
	if err != nil {
		t.Fatalf("Reindex update: %v", err)
	}

	// Old token must no longer match after incremental update.
	oldRes, err := idx.Search(ctxA, index.SearchRequest{Query: "HandleRequest"})
	if err != nil {
		t.Fatalf("Search old token: %v", err)
	}
	if len(oldRes.Hits) != 0 {
		t.Fatalf("expected 0 hits for replaced token, got %+v", oldRes.Hits)
	}

	// New token must match.
	newRes, err := idx.Search(ctxA, index.SearchRequest{Query: "DispatchRequest"})
	if err != nil {
		t.Fatalf("Search new token: %v", err)
	}
	if len(newRes.Hits) != 1 || newRes.Hits[0].CommitOID != "2222222222222222222222222222222222222222" {
		t.Fatalf("expected 1 hit at new commit, got %+v", newRes.Hits)
	}

	// Snapshot and restore into a fresh Engine.
	snap, err := idx.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := index.NewEngine()
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	snapRes, err := restored.Search(ctxA, index.SearchRequest{Query: "DispatchRequest"})
	if err != nil {
		t.Fatalf("Search restored: %v", err)
	}
	if len(snapRes.Hits) != 1 || snapRes.Hits[0].Path != "pkg/server/router.go" {
		t.Fatalf("expected restored search hit, got %+v", snapRes.Hits)
	}

	// Delete file incrementally.
	_, err = restored.Reindex(ctxA, index.ReindexRequest{
		RepoID:    "acme/core",
		RefName:   "refs/heads/main",
		CommitOID: "3333333333333333333333333333333333333333",
		Files: []index.FileChange{
			{Path: "pkg/server/router.go", Deleted: true},
		},
	})
	if err != nil {
		t.Fatalf("Reindex delete: %v", err)
	}
	afterDel, err := restored.Search(ctxA, index.SearchRequest{Query: "DispatchRequest"})
	if err != nil {
		t.Fatalf("Search after delete: %v", err)
	}
	if len(afterDel.Hits) != 0 {
		t.Fatalf("expected 0 hits after delete, got %+v", afterDel.Hits)
	}
}

func TestTrigramIndex_SearchRegexCaseAndTenantIsolation(t *testing.T) {
	idx := index.NewEngine()
	ctxA := tenant.WithTenant(context.Background(), "tenant-a")
	ctxB := tenant.WithTenant(context.Background(), "tenant-b")

	_, err := idx.Reindex(ctxA, index.ReindexRequest{
		RepoID:    "shared-name",
		RefName:   "refs/heads/main",
		CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Files: []index.FileChange{
			{Path: "secret.go", Content: "package secret\nconst TenantAToken = \"alpha-99\"\n"},
		},
	})
	if err != nil {
		t.Fatalf("Reindex tenant-a: %v", err)
	}
	_, err = idx.Reindex(ctxB, index.ReindexRequest{
		RepoID:    "shared-name",
		RefName:   "refs/heads/main",
		CommitOID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Files: []index.FileChange{
			{Path: "secret.go", Content: "package secret\nconst TenantBToken = \"beta-42\"\n"},
		},
	})
	if err != nil {
		t.Fatalf("Reindex tenant-b: %v", err)
	}

	// Tenant A cannot see Tenant B's code.
	resA, err := idx.Search(ctxA, index.SearchRequest{Query: "TenantBToken"})
	if err != nil {
		t.Fatalf("Search tenant-a for tenant-b token: %v", err)
	}
	if len(resA.Hits) != 0 {
		t.Fatalf("tenant isolation breach: tenant-a saw %+v", resA.Hits)
	}

	// Regex & case sensitivity checks on Tenant A.
	regexRes, err := idx.Search(ctxA, index.SearchRequest{
		Query:         `TenantAToken\s*=\s*"alpha-[0-9]+"`,
		Regex:         true,
		CaseSensitive: true,
		Language:      "go",
		PathGlob:      "*.go",
	})
	if err != nil {
		t.Fatalf("Search regex: %v", err)
	}
	if len(regexRes.Hits) != 1 || len(regexRes.Hits[0].Lines) != 1 {
		t.Fatalf("expected 1 regex hit, got %+v", regexRes.Hits)
	}

	caseMiss, err := idx.Search(ctxA, index.SearchRequest{
		Query:         "tenantatoken",
		CaseSensitive: true,
	})
	if err != nil {
		t.Fatalf("Search case sensitive miss: %v", err)
	}
	if len(caseMiss.Hits) != 0 {
		t.Fatalf("expected 0 hits on case-sensitive mismatch, got %+v", caseMiss.Hits)
	}
}

func TestSymbolHoverAndGotoDefinition_GoAndTypeScript(t *testing.T) {
	idx := index.NewEngine()
	ctx := tenant.WithTenant(context.Background(), "acme")

	goDef := strings.Join([]string{
		"package billing",
		"",
		"// CalculateInvoice computes the monthly total for a tenant.",
		"func CalculateInvoice(seats int, rate float64) float64 {",
		"\treturn float64(seats) * rate",
		"}",
		"",
		"// InvoiceSummary holds totals.",
		"type InvoiceSummary struct {",
		"\tTotal float64",
		"}",
	}, "\n")

	goCaller := strings.Join([]string{
		"package billing",
		"",
		"func run() float64 {",
		"\treturn CalculateInvoice(10, 5.0)",
		"}",
	}, "\n")

	tsFile := strings.Join([]string{
		"/** Formats a currency amount in USD. */",
		"export function formatCurrency(amount: number): string {",
		"  return `$${amount.toFixed(2)}`;",
		"}",
		"",
		"export interface UserProfile {",
		"  id: string;",
		"}",
		"",
		"const label = formatCurrency(42);",
	}, "\n")

	baseOID := "1111111111111111111111111111111111111111"
	_, err := idx.Reindex(ctx, index.ReindexRequest{
		RepoID:    "acme/app",
		RefName:   "refs/heads/main",
		CommitOID: baseOID,
		Files: []index.FileChange{
			{Path: "billing/calc.go", Content: goDef},
			{Path: "billing/run.go", Content: goCaller},
			{Path: "web/format.ts", Content: tsFile},
		},
	})
	if err != nil {
		t.Fatalf("Reindex: %v", err)
	}

	// Hover on CalculateInvoice in billing/run.go at line 3 (0-based), col 10 (inside CalculateInvoice).
	hover, err := idx.Hover(ctx, index.SymbolPositionRequest{
		RepoID:    "acme/app",
		CommitOID: baseOID,
		Path:      "billing/run.go",
		Line:      3,
		Col:       10,
	})
	if err != nil {
		t.Fatalf("Hover Go symbol: %v", err)
	}
	if hover.Freshness != index.FreshnessExact {
		t.Fatalf("expected EXACT freshness, got %s", hover.Freshness)
	}
	if hover.SymbolName != "CalculateInvoice" {
		t.Fatalf("expected symbol CalculateInvoice, got %q", hover.SymbolName)
	}
	if !strings.Contains(hover.Signature, "func CalculateInvoice(seats int, rate float64) float64") {
		t.Fatalf("unexpected Go signature: %q", hover.Signature)
	}
	if !strings.Contains(hover.DocumentationMarkdown, "computes the monthly total") {
		t.Fatalf("unexpected Go doc: %q", hover.DocumentationMarkdown)
	}

	// GotoDefinition for Go symbol with stale fallback when PR head_oid isn't indexed yet.
	def, err := idx.GotoDefinition(ctx, index.SymbolPositionRequest{
		RepoID:            "acme/app",
		CommitOID:         "9999999999999999999999999999999999999999",
		FallbackCommitOID: baseOID,
		Path:              "billing/run.go",
		Line:              3,
		Col:               10,
	})
	if err != nil {
		t.Fatalf("GotoDefinition fallback: %v", err)
	}
	if def.Freshness != index.FreshnessStaleFallback {
		t.Fatalf("expected STALE_FALLBACK freshness, got %s", def.Freshness)
	}
	if def.IndexedCommitOID != baseOID {
		t.Fatalf("expected indexed_commit_oid=%s, got %s", baseOID, def.IndexedCommitOID)
	}
	if len(def.Locations) != 1 || def.Locations[0].Path != "billing/calc.go" || def.Locations[0].StartLine != 3 {
		t.Fatalf("unexpected definition locations: %+v", def.Locations)
	}

	// Hover on TypeScript function call at line 9 (0-based), col 16.
	tsHover, err := idx.Hover(ctx, index.SymbolPositionRequest{
		RepoID:    "acme/app",
		CommitOID: baseOID,
		Path:      "web/format.ts",
		Line:      9,
		Col:       16,
	})
	if err != nil {
		t.Fatalf("Hover TS symbol: %v", err)
	}
	if tsHover.SymbolName != "formatCurrency" || !strings.Contains(tsHover.Signature, "export function formatCurrency(amount: number): string") {
		t.Fatalf("unexpected TS hover: %+v", tsHover)
	}
	if !strings.Contains(tsHover.DocumentationMarkdown, "Formats a currency amount") {
		t.Fatalf("unexpected TS doc: %q", tsHover.DocumentationMarkdown)
	}

	// Python & Rust symbol hover/definition checks.
	pyFile := strings.Join([]string{
		"def compute_score(x: int) -> int:",
		`    """Computes normalized score."""`,
		"    return x * 2",
		"",
		"val = compute_score(5)",
	}, "\n")
	rsFile := strings.Join([]string{
		"/// Holds parsed index shard metadata.",
		"pub struct ShardHeader {",
		"    pub count: u32,",
		"}",
		"fn inspect(h: ShardHeader) {}",
	}, "\n")
	_, err = idx.Reindex(ctx, index.ReindexRequest{
		RepoID:    "acme/app",
		RefName:   "refs/heads/main",
		CommitOID: baseOID,
		Files: []index.FileChange{
			{Path: "ml/score.py", Content: pyFile},
			{Path: "core/shard.rs", Content: rsFile},
		},
	})
	if err != nil {
		t.Fatalf("Reindex py/rs: %v", err)
	}
	pyHover, err := idx.Hover(ctx, index.SymbolPositionRequest{
		RepoID: "acme/app", CommitOID: baseOID, Path: "ml/score.py", Line: 4, Col: 8,
	})
	if err != nil || pyHover.SymbolName != "compute_score" || !strings.Contains(pyHover.DocumentationMarkdown, "normalized score") {
		t.Fatalf("unexpected Python hover: err=%v resp=%+v", err, pyHover)
	}
	rsDef, err := idx.GotoDefinition(ctx, index.SymbolPositionRequest{
		RepoID: "acme/app", CommitOID: baseOID, Path: "core/shard.rs", Line: 4, Col: 16,
	})
	if err != nil || len(rsDef.Locations) != 1 || rsDef.Locations[0].StartLine != 1 {
		t.Fatalf("unexpected Rust definition: err=%v resp=%+v", err, rsDef)
	}
}

func TestIngestor_JetStreamRefUpdatedFailoverAndTombstone(t *testing.T) {
	eng := index.NewEngine()
	src := index.NewMemoryCoreSource()
	src.SetSnapshot("acme", "repo-1", "1111111111111111111111111111111111111111", []index.FileChange{
		{Path: "main.go", Content: "package main\nfunc Alpha() {}\n"},
	})
	src.SetSnapshot("acme", "repo-1", "2222222222222222222222222222222222222222", []index.FileChange{
		{Path: "main.go", Content: "package main\nfunc Beta() {}\n"},
	})

	ing := index.NewIngestor(eng, src)
	ctx := context.Background()

	// 1. Initial ref.updated at epoch 1.
	p1, _ := json.Marshal(index.RefUpdatedPayload{
		Ref:           "refs/heads/main",
		OID:           "1111111111111111111111111111111111111111",
		ObjectFormat:  "sha1",
		FailoverEpoch: 1,
		ULID:          "01J00000000000000000000001",
	})
	if err := ing.HandleEnvelope(ctx, events.Envelope{
		EventID:   "evt-1",
		EventType: index.EventRefUpdated,
		TenantID:  "acme",
		RepoID:    "repo-1",
		Payload:   p1,
	}); err != nil {
		t.Fatalf("HandleEnvelope ref.updated 1: %v", err)
	}

	// 2. Failover rewind at epoch 2 must supersede epoch 1 even with lower ULID.
	p2, _ := json.Marshal(index.RefUpdatedPayload{
		Ref:           "refs/heads/main",
		PrevOID:       "1111111111111111111111111111111111111111",
		OID:           "2222222222222222222222222222222222222222",
		ObjectFormat:  "sha1",
		FailoverEpoch: 2,
		ULID:          "01J00000000000000000000000",
	})
	if err := ing.HandleEnvelope(ctx, events.Envelope{
		EventID:   "evt-2",
		EventType: index.EventRefUpdated,
		TenantID:  "acme",
		RepoID:    "repo-1",
		Payload:   p2,
	}); err != nil {
		t.Fatalf("HandleEnvelope ref.updated 2: %v", err)
	}

	ctxA := tenant.WithTenant(ctx, "acme")
	res, err := eng.Search(ctxA, index.SearchRequest{Query: "Beta"})
	if err != nil || len(res.Hits) != 1 {
		t.Fatalf("expected Beta indexed after failover epoch 2, err=%v hits=%+v", err, res.Hits)
	}

	// 3. Tombstone repo.deleted must purge all shards for (acme, repo-1).
	if err := ing.HandleEnvelope(ctx, events.Envelope{
		EventID:   "evt-3",
		EventType: index.EventRepoDeleted,
		TenantID:  "acme",
		RepoID:    "repo-1",
	}); err != nil {
		t.Fatalf("HandleEnvelope repo.deleted: %v", err)
	}
	afterPurge, err := eng.Search(ctxA, index.SearchRequest{Query: "Beta"})
	if err != nil || len(afterPurge.Hits) != 0 {
		t.Fatalf("expected 0 hits after tombstone purge, err=%v hits=%+v", err, afterPurge.Hits)
	}
}

func TestIngestor_HandleCoreRelayEnvelopeWithDataAndRefName(t *testing.T) {
	eng := index.NewEngine()
	ing := index.NewIngestor(eng, nil)

	raw := []byte(`{
		"event_id": "evt_01M8G5EK4J40QWFJPVMVVX8BQ7",
		"event_type": "core.ref.updated",
		"schema_version": "1.0",
		"occurred_at": "2026-11-28T04:00:00Z",
		"tenant_id": "acme",
		"repo_id": "demo",
		"data": {
			"ref_name": "refs/heads/main",
			"oid": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"prev_oid": "0000000000000000000000000000000000000000",
			"ulid": "01M8G5EK4J40QWFJPVMVVX8BQ7",
			"epoch": 3
		}
	}`)
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal relay envelope: %v", err)
	}
	if err := ing.HandleEnvelope(context.Background(), env); err != nil {
		t.Fatalf("HandleEnvelope(core relay) error: %v", err)
	}
	status, err := eng.GetStatus(tenant.WithTenant(context.Background(), "acme"), "demo", "refs/heads/main")
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if status.IndexedCommitOID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || status.FailoverEpoch != 3 {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestHTTPHandler_ReindexSearchHoverDefinitionAndTenantGuard(t *testing.T) {
	eng := index.NewEngine()
	h := index.NewHandler(eng)

	// Missing X-Stravin-Tenant-ID must be rejected with 400.
	req := httptest.NewRequest(http.MethodGet, "/v1/index/search?q=Hello", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without tenant header, got %d", rec.Code)
	}

	// Reindex via POST /v1/index/repos/{repo}/reindex.
	body, _ := json.Marshal(index.ReindexRequest{
		RefName:   "refs/heads/main",
		CommitOID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Files: []index.FileChange{
			{
				Path:    "greeter.go",
				Content: "package greet\n\n// HelloWorld greets a user.\nfunc HelloWorld(name string) string {\n\treturn name\n}\n",
			},
		},
	})
	reindexReq := httptest.NewRequest(http.MethodPost, "/v1/index/repos/my-repo/reindex", bytes.NewReader(body))
	reindexReq.Header.Set(tenant.HeaderName, "acme")
	reindexRec := httptest.NewRecorder()
	h.ServeHTTP(reindexRec, reindexReq)
	if reindexRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reindex, got %d: %s", reindexRec.Code, reindexRec.Body.String())
	}

	// Search via GET /v1/index/search.
	searchReq := httptest.NewRequest(http.MethodGet, "/v1/index/search?q=HelloWorld", nil)
	searchReq.Header.Set(tenant.HeaderName, "acme")
	searchRec := httptest.NewRecorder()
	h.ServeHTTP(searchRec, searchReq)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on search, got %d: %s", searchRec.Code, searchRec.Body.String())
	}
	var sResp index.SearchResponse
	if err := json.Unmarshal(searchRec.Body.Bytes(), &sResp); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if len(sResp.Hits) != 1 || sResp.Hits[0].RepoID != "my-repo" {
		t.Fatalf("unexpected search hits: %+v", sResp.Hits)
	}

	// Hover via GET /v1/index/hover.
	hoverReq := httptest.NewRequest(http.MethodGet, "/v1/index/hover?repo_id=my-repo&commit_oid=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&path=greeter.go&line=3&col=6", nil)
	hoverReq.Header.Set(tenant.HeaderName, "acme")
	hoverRec := httptest.NewRecorder()
	h.ServeHTTP(hoverRec, hoverReq)
	if hoverRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on hover, got %d: %s", hoverRec.Code, hoverRec.Body.String())
	}
	var hResp index.HoverResponse
	if err := json.Unmarshal(hoverRec.Body.Bytes(), &hResp); err != nil {
		t.Fatalf("decode hover response: %v", err)
	}
	if hResp.SymbolName != "HelloWorld" {
		t.Fatalf("expected HelloWorld hover, got %+v", hResp)
	}

	// Definition via GET /v1/index/definition.
	defReq := httptest.NewRequest(http.MethodGet, "/v1/index/definition?repo_id=my-repo&commit_oid=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&path=greeter.go&line=3&col=6", nil)
	defReq.Header.Set(tenant.HeaderName, "acme")
	defRec := httptest.NewRecorder()
	h.ServeHTTP(defRec, defReq)
	if defRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on definition, got %d: %s", defRec.Code, defRec.Body.String())
	}
	var dResp index.DefinitionResponse
	if err := json.Unmarshal(defRec.Body.Bytes(), &dResp); err != nil {
		t.Fatalf("decode definition response: %v", err)
	}
	if len(dResp.Locations) != 1 || dResp.Locations[0].StartLine != 3 {
		t.Fatalf("unexpected definition response: %+v", dResp)
	}
}
