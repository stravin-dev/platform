import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertBanner,
  ApiError,
  Badge,
  Button,
  EmptyState,
  FilterSidebar,
  Panel,
  SearchFilterBar,
  SectionHeader,
  SelectMenu,
  TwoColumnFilterLayout,
  useAuth,
  type AuditActorKind,
  type AuditEnforcedResult,
  type ChainVerificationStatus,
  type RuleInsightEntry,
  type RuleInsightsExportFormat,
  type RuleInsightsFilter,
  type RuleInsightsResponse,
  type RulesetAuditLogEntry,
  type RulesetCategory,
  type RulesetScopeType,
  type ShadowResult,
  type StravinApiClient,
} from "@stravin/ui";

export type RuleInsightsSavedView =
  | "all"
  | "bypasses"
  | "exemptions"
  | "failures"
  | "push_rejections"
  | "evaluate"
  | "config_changes";

export interface RuleInsightsPageProps {
  scopeType: RulesetScopeType;
  scopeId: string;
  scopeLabel?: string;
  client?: StravinApiClient;
  onNavigate?: (path: string) => void;
}

const SAVED_VIEWS: { id: RuleInsightsSavedView; label: string }[] = [
  { id: "all", label: "All" },
  { id: "bypasses", label: "Bypasses" },
  { id: "exemptions", label: "Exemptions" },
  { id: "failures", label: "Failures" },
  { id: "push_rejections", label: "Push rejections" },
  { id: "evaluate", label: "Evaluate" },
  { id: "config_changes", label: "Config changes" },
];

const CATEGORY_OPTIONS = [
  { value: "", label: "All categories" },
  { value: "branch", label: "Branch" },
  { value: "tag", label: "Tag" },
  { value: "push", label: "Push" },
];

const RESULT_OPTIONS = [
  { value: "", label: "All results" },
  { value: "PASSED", label: "PASSED" },
  { value: "FAILED", label: "FAILED" },
  { value: "BYPASSED", label: "BYPASSED" },
  { value: "EXEMPT", label: "EXEMPT" },
  { value: "DEFERRED", label: "DEFERRED" },
];

const SHADOW_OPTIONS = [
  { value: "", label: "All evaluate states" },
  { value: "EVALUATE_PASSED", label: "EVALUATE_PASSED" },
  { value: "EVALUATE_FAILED", label: "EVALUATE_FAILED" },
];

const ACTOR_KIND_OPTIONS = [
  { value: "", label: "All actors" },
  { value: "human", label: "Human" },
  { value: "agent", label: "Agent" },
  { value: "app", label: "App" },
  { value: "service", label: "Service" },
];

const TIME_RANGE_OPTIONS = [
  { value: "", label: "Any time" },
  { value: "24h", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
  { value: "30d", label: "Last 30 days" },
];

function computeSinceISO(range: string): string | undefined {
  if (!range) return undefined;
  const now = Date.now();
  const msMap: Record<string, number> = {
    "24h": 24 * 60 * 60 * 1000,
    "7d": 7 * 24 * 60 * 60 * 1000,
    "30d": 30 * 24 * 60 * 60 * 1000,
  };
  const delta = msMap[range];
  return delta ? new Date(now - delta).toISOString() : undefined;
}

function formatShortDigest(entry: RuleInsightEntry): string {
  if (entry.policy_digest_short) return entry.policy_digest_short;
  const raw = entry.evaluated_policy_digest?.trim() ?? "";
  if (!raw) return "—";
  const hex = raw.replace(/^epd_/, "");
  return `epd_${hex.slice(0, 12)}`;
}

function formatTimestamp(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toISOString().replace("T", " ").replace(/\.\d+Z$/, " UTC");
}

function enforcedResultVariant(result: string): "success" | "danger" | "warning" | "neutral" {
  switch (result) {
    case "PASSED":
      return "success";
    case "BYPASSED":
    case "FAILED":
      return "danger";
    case "DEFERRED":
      return "warning";
    default:
      return "neutral";
  }
}

function isDowngradeAction(action: string): boolean {
  return (
    action === "DELETE" ||
    action === "ENFORCEMENT_CHANGE" ||
    action === "BYPASS_LIST_CHANGE"
  );
}

function triggerFileDownload(content: string, contentType: string, filename: string): void {
  if (typeof window === "undefined" || typeof document === "undefined") return;
  if (typeof URL.createObjectURL !== "function") return;
  const blob = new Blob([content], { type: contentType });
  const href = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = href;
  link.download = filename;
  link.style.display = "none";
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  URL.revokeObjectURL(href);
}

function VerificationBadge({ verification }: { verification: ChainVerificationStatus | null }) {
  if (!verification) return null;
  if (verification.status === "failed") {
    return (
      <Badge variant="danger" data-testid="rule-insights-verification-badge">
        Verification failed
      </Badge>
    );
  }
  if (verification.status === "verified" && verification.checkpoint_id) {
    const shortCkpt =
      verification.checkpoint_id.length > 16
        ? `${verification.checkpoint_id.slice(0, 16)}…`
        : verification.checkpoint_id;
    const verifiedAtLabel = verification.last_verified_at
      ? formatTimestamp(verification.last_verified_at)
      : "";
    return (
      <Badge
        variant="success"
        data-testid="rule-insights-verification-badge"
        title={`Checkpoint ${verification.checkpoint_id} · Verified ${verifiedAtLabel}`}
      >
        {`Chain verified · checkpoint ${shortCkpt}${verifiedAtLabel ? ` · ${verifiedAtLabel}` : ""}`}
      </Badge>
    );
  }
  return (
    <Badge variant="neutral" data-testid="rule-insights-verification-badge">
      Verification pending
    </Badge>
  );
}

export function RuleInsightsPage({
  scopeType,
  scopeId,
  scopeLabel,
  client: injectedClient,
}: RuleInsightsPageProps) {
  const auth = useAuth();
  const client = injectedClient ?? auth.client;

  const [savedView, setSavedView] = useState<RuleInsightsSavedView>("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [category, setCategory] = useState<RulesetCategory | "">("");
  const [enforcedResult, setEnforcedResult] = useState<AuditEnforcedResult | "">("");
  const [shadowResult, setShadowResult] = useState<ShadowResult | "">("");
  const [actorKind, setActorKind] = useState<AuditActorKind | "">("");
  const [timeRange, setTimeRange] = useState("");

  const [data, setData] = useState<RuleInsightsResponse | null>(null);
  const [entries, setEntries] = useState<RuleInsightEntry[]>([]);
  const [configChanges, setConfigChanges] = useState<RulesetAuditLogEntry[]>([]);
  const [nextCursor, setNextCursor] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<{ status?: number; message: string } | null>(null);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [exporting, setExporting] = useState<RuleInsightsExportFormat | null>(null);
  const [exportNotice, setExportNotice] = useState<string | null>(null);

  const activeFilter = useMemo<RuleInsightsFilter>(() => {
    const f: RuleInsightsFilter = {
      view: savedView === "config_changes" ? "config_changes" : "evaluations",
      limit: 50,
    };
    if (searchQuery.trim()) f.q = searchQuery.trim();
    if (category) f.category = category;
    if (enforcedResult) f.enforced_result = enforcedResult;
    if (shadowResult) f.shadow_result = shadowResult;
    if (actorKind) f.actor_kind = actorKind;
    const since = computeSinceISO(timeRange);
    if (since) f.since = since;

    switch (savedView) {
      case "bypasses":
        f.bypass_used = true;
        break;
      case "exemptions":
        f.exempt_used = true;
        break;
      case "failures":
        f.enforced_result = "FAILED";
        break;
      case "push_rejections":
        f.event_kind = "push_rejected";
        break;
      case "evaluate":
        if (!f.shadow_result) f.shadow_result = "EVALUATE_FAILED";
        break;
      default:
        break;
    }
    return f;
  }, [savedView, searchQuery, category, enforcedResult, shadowResult, actorKind, timeRange]);

  const fetchInsights = useCallback(
    async (cursor?: string) => {
      const isAppend = Boolean(cursor);
      if (isAppend) {
        setLoadingMore(true);
      } else {
        setLoading(true);
        setError(null);
      }
      try {
        const res = await client.getRuleInsights(scopeType, scopeId, {
          ...activeFilter,
          ...(cursor ? { cursor } : {}),
        });
        setData(res);
        setNextCursor(res.next_cursor ?? "");
        if (res.view === "config_changes") {
          const rows = res.config_changes ?? [];
          setConfigChanges((prev) => (isAppend ? [...prev, ...rows] : rows));
        } else {
          const rows = res.entries ?? [];
          setEntries((prev) => (isAppend ? [...prev, ...rows] : rows));
        }
      } catch (err) {
        if (err instanceof ApiError) {
          setError({ status: err.status, message: err.message });
        } else {
          setError({
            message: err instanceof Error ? err.message : "Failed to load Rule Insights",
          });
        }
      } finally {
        setLoading(false);
        setLoadingMore(false);
      }
    },
    [client, scopeType, scopeId, activeFilter],
  );

  useEffect(() => {
    void fetchInsights();
  }, [fetchInsights]);

  const handleExport = useCallback(
    async (format: RuleInsightsExportFormat) => {
      setExporting(format);
      setExportNotice(null);
      try {
        const result = await client.exportRuleInsights(scopeType, scopeId, format, activeFilter);
        triggerFileDownload(result.content, result.contentType, result.filename);
        const ckpt = result.checkpointId ? ` (checkpoint ${result.checkpointId})` : "";
        setExportNotice(`Exported ${result.filename}${ckpt}`);
      } catch (err) {
        setError({
          status: err instanceof ApiError ? err.status : undefined,
          message: err instanceof Error ? err.message : `Failed to export ${format.toUpperCase()}`,
        });
      } finally {
        setExporting(null);
      }
    },
    [client, scopeType, scopeId, activeFilter],
  );

  const displayScope = scopeLabel || scopeId;
  const headingTitle =
    scopeType === "org" ? `Rule Insights · ${displayScope}` : `Rule Insights · ${displayScope}`;

  const sidebar = (
    <FilterSidebar
      ariaLabel="Rule Insights views"
      data-testid="rule-insights-sidebar"
      activeId={savedView}
      onSelect={(id) => {
        setSavedView(id as RuleInsightsSavedView);
        setExpandedId(null);
      }}
      groups={[
        {
          label: "Compliance Views",
          items: SAVED_VIEWS.map((v) => ({ id: v.id, label: v.label })),
        },
      ]}
    />
  );

  return (
    <div className="w-full space-y-4" data-testid="rule-insights-page">
      <div className="space-y-1.5">
        <SectionHeader
          as="h1"
          title={headingTitle}
          badge={<VerificationBadge verification={data?.verification ?? null} />}
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                disabled={exporting !== null || Boolean(error?.status === 403)}
                onClick={() => void handleExport("csv")}
                data-testid="rule-insights-export-csv"
              >
                {exporting === "csv" ? "Exporting CSV…" : "Export CSV"}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={exporting !== null || Boolean(error?.status === 403)}
                onClick={() => void handleExport("json")}
                data-testid="rule-insights-export-json"
              >
                {exporting === "json" ? "Exporting JSON…" : "Export JSON"}
              </Button>
            </div>
          }
        />
        <p className="text-sm text-text-muted">
          Tamper-evident, hash-chained compliance audit log of terminal rule decisions and policy
          changes. Routine passing pushes to unprotected branches live in the cold audit archive
          unless enabled.
        </p>
      </div>

      {data?.verification.status === "failed" && (
        <AlertBanner variant="error" data-testid="rule-insights-verification-error">
          Audit chain verification failed
          {data.verification.failure_reason ? `: ${data.verification.failure_reason}` : "."}
        </AlertBanner>
      )}

      {exportNotice && (
        <AlertBanner variant="info" data-testid="rule-insights-export-notice">
          {exportNotice}
        </AlertBanner>
      )}

      {error && (
        <AlertBanner variant="error" data-testid="rule-insights-error">
          {error.status === 403
            ? "Access denied: audit:view permission is required to read or export Rule Insights."
            : error.message}
        </AlertBanner>
      )}

      <TwoColumnFilterLayout
        sidebar={sidebar}
        ariaLabel="Rule Insights audit log"
        sidebarTitle="Views"
        data-testid="rule-insights-layout"
      >
        <div className="space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <div className="min-w-[220px] flex-1">
              <SearchFilterBar
                value={searchQuery}
                onChange={setSearchQuery}
                placeholder="Search PR, commit, actor, ruleset, bypass reason…"
                ariaLabel="Filter Rule Insights"
              />
            </div>
            {savedView !== "config_changes" && (
              <>
                <SelectMenu
                  ariaLabel="Category filter"
                  value={category}
                  onChange={(v) => setCategory(v as RulesetCategory | "")}
                  options={CATEGORY_OPTIONS}
                />
                <SelectMenu
                  ariaLabel="Result filter"
                  value={enforcedResult}
                  onChange={(v) => setEnforcedResult(v as AuditEnforcedResult | "")}
                  options={RESULT_OPTIONS}
                />
                <SelectMenu
                  ariaLabel="Evaluate filter"
                  value={shadowResult}
                  onChange={(v) => setShadowResult(v as ShadowResult | "")}
                  options={SHADOW_OPTIONS}
                />
                <SelectMenu
                  ariaLabel="Actor kind filter"
                  value={actorKind}
                  onChange={(v) => setActorKind(v as AuditActorKind | "")}
                  options={ACTOR_KIND_OPTIONS}
                />
              </>
            )}
            <SelectMenu
              ariaLabel="Time range filter"
              value={timeRange}
              onChange={setTimeRange}
              options={TIME_RANGE_OPTIONS}
            />
          </div>

          {loading ? (
            <Panel>
              <p className="py-8 text-center text-sm text-text-muted">
                Loading Rule Insights…
              </p>
            </Panel>
          ) : savedView === "config_changes" ? (
            configChanges.length === 0 ? (
              <EmptyState
                title="No configuration changes found"
                description="Policy mutations such as ruleset edits, enforcement changes, and bypass-list updates appear here."
              />
            ) : (
              <Panel className="overflow-hidden p-0">
                <div
                  tabIndex={0}
                  role="region"
                  aria-label="Configuration audit log table"
                  className="overflow-x-auto"
                >
                  <table className="w-full border-collapse text-left text-sm">
                    <caption className="sr-only">
                      Ruleset configuration audit log
                    </caption>
                    <thead className="border-b border-border-subtle bg-surface-elevated/60 text-xs uppercase tracking-wide text-text-muted">
                      <tr>
                        <th scope="col" className="px-4 py-2.5">Action</th>
                        <th scope="col" className="px-4 py-2.5">Scope</th>
                        <th scope="col" className="px-4 py-2.5">Ruleset</th>
                        <th scope="col" className="px-4 py-2.5">Actor</th>
                        <th scope="col" className="px-4 py-2.5">Chain</th>
                        <th scope="col" className="px-4 py-2.5">Time</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-border-subtle">
                      {configChanges.map((cfg) => (
                        <tr key={cfg.id} className="hover:bg-surface-elevated/40">
                          <td className="px-4 py-2.5">
                            <Badge variant={isDowngradeAction(cfg.action) ? "danger" : "neutral"}>
                              {cfg.action}
                            </Badge>
                          </td>
                          <td className="px-4 py-2.5 font-mono text-xs text-text-muted">
                            {cfg.scope_type}:{cfg.scope_id}
                          </td>
                          <td className="px-4 py-2.5 font-mono text-xs">
                            {cfg.ruleset_id || "—"} (v{cfg.policy_version})
                          </td>
                          <td className="px-4 py-2.5 font-mono text-xs">
                            {cfg.actor_id} ({cfg.actor_kind})
                          </td>
                          <td className="px-4 py-2.5 font-mono text-xs text-text-muted">
                            seq:{cfg.chain_seq} · {cfg.event_hash.slice(0, 12)}
                          </td>
                          <td className="px-4 py-2.5 font-mono text-xs text-text-muted">
                            {formatTimestamp(cfg.occurred_at)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </Panel>
            )
          ) : entries.length === 0 ? (
            <EmptyState
              title="No rule evaluations match these filters"
              description="Adjust your view or filter criteria to inspect chained merges, queue lands, bypasses, and push rejections."
            />
          ) : (
            <Panel className="overflow-hidden p-0">
              <div
                tabIndex={0}
                role="region"
                aria-label="Rule Insights evaluations table"
                className="overflow-x-auto"
              >
                <table className="w-full border-collapse text-left text-sm">
                  <caption className="sr-only">
                    Chained terminal rule evaluation audit log
                  </caption>
                  <thead className="border-b border-border-subtle bg-surface-elevated/60 text-xs uppercase tracking-wide text-text-muted">
                    <tr>
                      <th scope="col" className="px-4 py-2.5">Event / Ref</th>
                      <th scope="col" className="px-4 py-2.5">Category</th>
                      <th scope="col" className="px-4 py-2.5">Result</th>
                      <th scope="col" className="px-4 py-2.5">Actor</th>
                      <th scope="col" className="px-4 py-2.5">Policy Digest</th>
                      <th scope="col" className="px-4 py-2.5">Occurred</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-border-subtle">
                    {entries.map((entry) => {
                      const isExpanded = expandedId === entry.id;
                      const shortDigest = formatShortDigest(entry);
                      return (
                        <Fragment key={entry.id}>
                          <tr
                            className="hover:bg-surface-elevated/40"
                            data-testid={`rule-insight-row-${entry.id}`}
                          >
                            <td className="px-4 py-2.5">
                              <button
                                type="button"
                                aria-expanded={isExpanded}
                                aria-controls={`evidence-${entry.id}`}
                                onClick={() =>
                                  setExpandedId(isExpanded ? null : entry.id)
                                }
                                className="flex cursor-pointer flex-col text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-link"
                              >
                                <span className="font-medium text-text-primary">
                                  {entry.event_kind}
                                  {entry.pr_number ? ` · PR #${entry.pr_number}` : ""}
                                </span>
                                <span className="font-mono text-xs text-text-muted">
                                  {entry.repo_id} · {entry.target_ref}
                                </span>
                              </button>
                            </td>
                            <td className="px-4 py-2.5">
                              <Badge variant="neutral">{entry.target_category}</Badge>
                            </td>
                            <td className="px-4 py-2.5">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <Badge variant={enforcedResultVariant(entry.enforced_result)}>
                                  {entry.enforced_result === "EXEMPT"
                                    ? "Exempt (automation)"
                                    : entry.enforced_result}
                                </Badge>
                                {entry.shadow_result !== "NONE" && (
                                  <Badge variant="neutral">{entry.shadow_result}</Badge>
                                )}
                              </div>
                            </td>
                            <td className="px-4 py-2.5 font-mono text-xs">
                              {entry.actor_id} ({entry.actor_kind})
                            </td>
                            <td className="px-4 py-2.5 font-mono text-xs text-text-muted">
                              {shortDigest}
                            </td>
                            <td className="px-4 py-2.5 font-mono text-xs text-text-muted">
                              {formatTimestamp(entry.occurred_at)}
                            </td>
                          </tr>
                          {isExpanded && (
                            <tr
                              id={`evidence-${entry.id}`}
                              data-testid={`rule-insight-detail-${entry.id}`}
                              className="bg-surface-elevated/30"
                            >
                              <td colSpan={6} className="px-4 py-4">
                                <div className="grid gap-4 lg:grid-cols-2">
                                  <div className="space-y-3">
                                    <h3 className="text-xs font-semibold uppercase tracking-wide text-text-muted">
                                      Rulesets &amp; Rule Outcomes
                                    </h3>
                                    {entry.rulesets.length > 0 && (
                                      <div className="flex flex-wrap gap-1.5">
                                        {entry.rulesets.map((rs) => (
                                          <Badge
                                            key={`${rs.ruleset_id}@${rs.policy_version}`}
                                            variant="neutral"
                                          >
                                            {rs.name || rs.ruleset_id} · v{rs.policy_version} ({rs.enforcement})
                                          </Badge>
                                        ))}
                                      </div>
                                    )}
                                    {entry.rule_outcomes.length === 0 ? (
                                      <p className="text-xs text-text-muted">
                                        No individual rule outcomes recorded.
                                      </p>
                                    ) : (
                                      <ul className="space-y-2">
                                        {entry.rule_outcomes.map((ro, idx) => (
                                          <li
                                            key={`${ro.rule_id}-${idx}`}
                                            className="rounded border border-border-subtle bg-surface p-2.5 text-xs"
                                          >
                                            <div className="flex items-center justify-between gap-2">
                                              <span className="font-mono font-semibold text-text-primary">
                                                {ro.rule_type || ro.rule_id}
                                              </span>
                                              <Badge variant={enforcedResultVariant(ro.result)}>
                                                {ro.result}
                                              </Badge>
                                            </div>
                                            {ro.bypass_reason && (
                                              <p className="mt-1 text-text-primary">
                                                Bypass ({ro.bypass_mode || "always"} by{" "}
                                                <span className="font-mono">
                                                  {ro.bypass_actor_id || entry.actor_id}
                                                </span>
                                                ): {ro.bypass_reason}
                                              </p>
                                            )}
                                            {ro.unmet_requirements &&
                                              ro.unmet_requirements.length > 0 && (
                                                <p className="mt-1 text-text-muted">
                                                  {ro.unmet_requirements.join("; ")}
                                                </p>
                                              )}
                                            {ro.approvers && ro.approvers.length > 0 && (
                                              <p className="mt-1 font-mono text-text-muted">
                                                Approvers:{" "}
                                                {ro.approvers
                                                  .map(
                                                    (a) =>
                                                      `${a.actor_id} (${a.role_at_evaluation}, ${a.actor_kind})`,
                                                  )
                                                  .join(", ")}
                                              </p>
                                            )}
                                          </li>
                                        ))}
                                      </ul>
                                    )}
                                  </div>

                                  <div className="space-y-2 font-mono text-xs">
                                    <h3 className="font-sans text-xs font-semibold uppercase tracking-wide text-text-muted">
                                      Cryptographic Evidence &amp; Provenance
                                    </h3>
                                    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 rounded border border-border-subtle bg-surface p-3">
                                      <dt className="text-text-muted">decision_id</dt>
                                      <dd className="break-all text-text-primary">{entry.decision_id}</dd>
                                      <dt className="text-text-muted">commits</dt>
                                      <dd className="break-all text-text-primary">
                                        {entry.head_commit_oid || "—"} → {entry.merged_commit_oid || "—"}
                                      </dd>
                                      <dt className="text-text-muted">policy_digest</dt>
                                      <dd className="break-all text-text-primary">
                                        {shortDigest}
                                      </dd>
                                      <dt className="text-text-muted">actors</dt>
                                      <dd className="break-all text-text-primary">
                                        author={entry.pr_author_id || "—"} · initiator={entry.pr_initiator_id || "—"} · pusher={entry.last_pusher_id || "—"}
                                      </dd>
                                      <dt className="text-text-muted">chain</dt>
                                      <dd className="break-all text-text-primary">
                                        partition {entry.chain_partition}:seq {entry.chain_seq}
                                      </dd>
                                      <dt className="text-text-muted">event_hash</dt>
                                      <dd className="break-all text-text-primary">{entry.event_hash}</dd>
                                      <dt className="text-text-muted">prev_event_hash</dt>
                                      <dd className="break-all text-text-primary">{entry.prev_event_hash}</dd>
                                      {entry.trace_id && (
                                        <>
                                          <dt className="text-text-muted">trace_id</dt>
                                          <dd className="break-all text-text-primary">{entry.trace_id}</dd>
                                        </>
                                      )}
                                    </dl>
                                  </div>
                                </div>
                              </td>
                            </tr>
                          )}
                        </Fragment>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </Panel>
          )}

          {nextCursor && (
            <div className="flex justify-center">
              <Button
                variant="secondary"
                size="sm"
                disabled={loadingMore}
                onClick={() => void fetchInsights(nextCursor)}
                data-testid="rule-insights-load-more"
              >
                {loadingMore ? "Loading…" : "Load more"}
              </Button>
            </div>
          )}
        </div>
      </TwoColumnFilterLayout>
    </div>
  );
}
