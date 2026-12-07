import { useMemo, useState, type CSSProperties } from "react";
import {
  Button,
  shortenRefName,
  type InlineComment,
  type PullRequest,
  type RulesetEvaluationOutcome,
  type WorkflowRun,
} from "@stravin/ui";
import { buildRepoActionRunPath, formatCheckDuration } from "./prChecks";
import { resolveDisplayUsername } from "./prTimeline";
import { PRMergeRequirementsChecklist } from "./PRMergeRequirementsChecklist";
import {
  PRBypassModal,
  analyzeBypassEligibility,
  formatDisabledBypassExplanation,
  formatRuleAuthorityCopy,
  type BypassSubmitPayload,
} from "./PRBypassModal";

export interface PRStatusSummaryCardProps {
  repoId: string;
  pr: PullRequest;
  workflowRuns: readonly WorkflowRun[];
  comments: readonly InlineComment[];
  onMerge: () => void;
  merging?: boolean;
  onToggleThreadResolved?: (threadId: string, currentlyResolved: boolean) => void;
  togglingThread?: boolean;
  deleteSourceBranch?: boolean;
  onDeleteSourceBranchChange?: (checked: boolean) => void;
  policyEvaluation?: RulesetEvaluationOutcome | null;
  gateUnavailable?: boolean;
  onBypassSubmit?: (payload: BypassSubmitPayload) => Promise<void>;
  onRefreshPolicyEvaluation?: () => Promise<void>;
}

type ExpandedSection = "checks" | "comments" | null;
type CheckOutcome = "passed" | "pending" | "failed" | "neutral";
type BarState = "empty" | "success" | "warning" | "failure";
type BannerKind = "ready" | "in_progress" | "failing" | "merged" | "closed";

interface ProgressSegment {
  id: string;
  count: number;
  className: string;
}

interface CommentThreadSummary {
  threadId: string;
  author: string;
  body: string;
  fileLocation: string | null;
  resolved: boolean;
  replyCount: number;
}

const EMPTY_TRACK_STYLE: CSSProperties = {
  backgroundImage:
    "repeating-linear-gradient(-45deg, transparent, transparent 3px, color-mix(in srgb, var(--color-text-muted) 22%, transparent) 3px, color-mix(in srgb, var(--color-text-muted) 22%, transparent) 5px)",
};

function runTimestamp(run: WorkflowRun): number {
  const raw = run.created_at || run.started_at || run.updated_at || "";
  const parsed = Date.parse(raw);
  return Number.isNaN(parsed) ? 0 : parsed;
}

function filterLatestCommitRuns(
  runs: readonly WorkflowRun[],
  headCommitOid: string | undefined,
): WorkflowRun[] {
  const head = (headCommitOid ?? "").trim();
  const sorted = [...runs].sort((a, b) => runTimestamp(b) - runTimestamp(a));
  if (head) {
    return sorted.filter((run) => (run.commit_oid ?? "").trim() === head);
  }
  const latestCommit = (sorted[0]?.commit_oid ?? "").trim();
  if (!latestCommit) {
    return sorted;
  }
  return sorted.filter((run) => (run.commit_oid ?? "").trim() === latestCommit);
}

function classifyCheckRun(run: WorkflowRun): CheckOutcome {
  const status = (run.status || "").toUpperCase();
  const conclusion = (run.conclusion || "").toUpperCase();
  if (status === "QUEUED" || status === "IN_PROGRESS" || status === "LEASED") {
    return "pending";
  }
  if (status === "CANCELLED" || conclusion === "CANCELLED" || conclusion === "SKIPPED") {
    return "neutral";
  }
  if (conclusion === "SUCCESS") {
    return "passed";
  }
  if (
    status === "FAILED" ||
    conclusion === "FAILURE" ||
    conclusion === "TIMED_OUT" ||
    conclusion === "INFRA_ERROR" ||
    conclusion === "EXTERNAL_INFRA_ERROR"
  ) {
    return "failed";
  }
  return "neutral";
}

function formatCheckRunStatusText(run: WorkflowRun): string {
  const status = (run.status || "").toUpperCase();
  const outcome = classifyCheckRun(run);
  const duration = formatCheckDuration(run.started_at || run.created_at, run.completed_at);

  if (status === "QUEUED") return "Queued";
  if (status === "IN_PROGRESS" || status === "LEASED") return "In progress";
  if (outcome === "passed") {
    return duration ? `Successful in ${duration}` : "Successful";
  }
  if (outcome === "failed") {
    return duration ? `Failed in ${duration}` : "Failed";
  }
  if (status === "CANCELLED" || (run.conclusion || "").toUpperCase() === "CANCELLED") {
    return "Cancelled";
  }
  return run.conclusion || run.status || "Completed";
}

function formatRunDisplayName(run: WorkflowRun): string {
  const baseName = run.workflow_name || run.workflow_path || "Workflow";
  const event = (run.trigger_event || "").trim();
  return event ? `${baseName} (${event})` : baseName;
}

export function summarizeCommentThreads(comments: readonly InlineComment[]): {
  threads: CommentThreadSummary[];
  resolvedCount: number;
  unresolvedCount: number;
} {
  const grouped = new Map<string, InlineComment[]>();
  for (const comment of comments) {
    const key = comment.thread_id || comment.id;
    const list = grouped.get(key) ?? [];
    list.push(comment);
    grouped.set(key, list);
  }

  const threads: CommentThreadSummary[] = [];
  let resolvedCount = 0;
  let unresolvedCount = 0;

  for (const [threadId, items] of grouped.entries()) {
    const first = items[0]!;
    const resolved = Boolean(first.resolved);
    if (resolved) {
      resolvedCount++;
    } else {
      unresolvedCount++;
    }
    const fileLocation = first.file_path
      ? `${first.file_path}${first.line_number ? `:${first.line_number}` : ""}`
      : null;
    threads.push({
      threadId,
      author: resolveDisplayUsername(first.author_username, first.author_id, "Author"),
      body: first.body,
      fileLocation,
      resolved,
      replyCount: Math.max(0, items.length - 1),
    });
  }

  threads.sort((a, b) => Number(a.resolved) - Number(b.resolved));
  return { threads, resolvedCount, unresolvedCount };
}

function resolveBannerState(
  pr: PullRequest,
  checkCounts: { failed: number; pending: number },
  gateState: { unavailable: boolean; blocked: boolean },
): { kind: BannerKind; title: string; subtitle: string } {
  if (pr.state === "MERGED") {
    return {
      kind: "merged",
      title: "Pull request merged",
      subtitle: `Changes have been merged into ${shortenRefName(pr.target_branch)}.`,
    };
  }
  if (pr.state === "CLOSED") {
    return {
      kind: "closed",
      title: "Pull request closed",
      subtitle: "This pull request is closed.",
    };
  }
  if (gateState.unavailable) {
    return {
      kind: "in_progress",
      title: "Merging unavailable",
      subtitle: "Merging is temporarily unavailable.",
    };
  }
  if (gateState.blocked) {
    return {
      kind: "failing",
      title: "Requirements not met",
      subtitle: "Resolve required ruleset checks and approvals before merging.",
    };
  }
  if (checkCounts.failed > 0) {
    return {
      kind: "failing",
      title: "Checks failing",
      subtitle: "Some checks on the latest commit failed.",
    };
  }
  if (checkCounts.pending > 0) {
    return {
      kind: "in_progress",
      title: "Checks in progress",
      subtitle: "Checks are running on the latest commit.",
    };
  }
  return {
    kind: "ready",
    title: "Ready to merge",
    subtitle: "All requirements are met - merge the pull request.",
  };
}

function BannerStatusIcon({ kind }: { kind: BannerKind }) {
  if (kind === "ready") {
    return (
      <span
        aria-hidden="true"
        className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-status-success/15"
      >
        <span className="flex h-6 w-6 items-center justify-center rounded-full bg-status-success-emphasis text-white">
          <svg viewBox="0 0 16 16" fill="none" className="h-3.5 w-3.5">
            <path
              d="M3.5 8.2 6.5 11.2 12.5 4.8"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        </span>
      </span>
    );
  }

  if (kind === "in_progress") {
    return (
      <span
        aria-hidden="true"
        className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-status-warning/15"
      >
        <span className="flex h-6 w-6 items-center justify-center rounded-full bg-status-warning-emphasis text-white">
          <svg viewBox="0 0 16 16" fill="none" className="h-3.5 w-3.5">
            <circle cx="8" cy="8" r="5" stroke="currentColor" strokeWidth="1.75" />
            <path
              d="M8 5.2V8l2 1.2"
              stroke="currentColor"
              strokeWidth="1.75"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        </span>
      </span>
    );
  }

  if (kind === "failing") {
    return (
      <span
        aria-hidden="true"
        className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-status-danger/15"
      >
        <span className="flex h-6 w-6 items-center justify-center rounded-full bg-status-danger-emphasis text-white">
          <svg viewBox="0 0 16 16" fill="none" className="h-3.5 w-3.5">
            <path
              d="M5 5l6 6M11 5l-6 6"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
            />
          </svg>
        </span>
      </span>
    );
  }

  if (kind === "merged") {
    return (
      <span
        aria-hidden="true"
        className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-status-merged/15"
      >
        <span className="flex h-6 w-6 items-center justify-center rounded-full bg-status-merged-emphasis text-white">
          <svg viewBox="0 0 16 16" fill="none" className="h-3.5 w-3.5">
            <circle cx="5" cy="4.5" r="1.5" stroke="currentColor" strokeWidth="1.6" />
            <circle cx="5" cy="11.5" r="1.5" stroke="currentColor" strokeWidth="1.6" />
            <circle cx="11" cy="11.5" r="1.5" stroke="currentColor" strokeWidth="1.6" />
            <path
              d="M5 6v4M5 6c0 2.5 2 3.5 4.5 4"
              stroke="currentColor"
              strokeWidth="1.6"
              strokeLinecap="round"
            />
          </svg>
        </span>
      </span>
    );
  }

  return (
    <span
      aria-hidden="true"
      className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-status-danger/15"
    >
      <span className="flex h-6 w-6 items-center justify-center rounded-full bg-status-danger-emphasis/90 text-white">
        <svg viewBox="0 0 16 16" fill="none" className="h-3.5 w-3.5">
          <path
            d="M5 5l6 6M11 5l-6 6"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
          />
        </svg>
      </span>
    </span>
  );
}

function ChevronIcon({ expanded }: { expanded: boolean }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      className={`h-3.5 w-3.5 shrink-0 text-text-muted transition-transform ${
        expanded ? "rotate-90" : ""
      }`}
    >
      <path
        d="M6 3.75 10.25 8 6 12.25"
        stroke="currentColor"
        strokeWidth="1.75"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function SegmentedProgressBar({
  testId,
  state,
  segments,
}: {
  testId: string;
  state: BarState;
  segments: readonly ProgressSegment[];
}) {
  const total = segments.reduce((sum, seg) => sum + seg.count, 0);

  if (state === "empty" || total === 0) {
    return (
      <div
        data-testid={testId}
        data-bar-state="empty"
        style={EMPTY_TRACK_STYLE}
        className="h-2 w-full rounded-full border border-border-subtle bg-canvas/50"
      />
    );
  }

  return (
    <div
      data-testid={testId}
      data-bar-state={state}
      className="flex h-2 w-full overflow-hidden rounded-full bg-surface-elevated"
    >
      {segments
        .filter((seg) => seg.count > 0)
        .map((seg) => (
          <div
            key={seg.id}
            data-testid={`pr-status-segment-${seg.id}`}
            style={{ width: `${(seg.count / total) * 100}%` }}
            className={`h-full ${seg.className}`}
          />
        ))}
    </div>
  );
}

function CheckRowIcon({ outcome }: { outcome: CheckOutcome }) {
  if (outcome === "passed") {
    return (
      <svg aria-hidden="true" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-status-success">
        <path
          d="M3.5 8.5 6.5 11.5 12.5 4.5"
          stroke="currentColor"
          strokeWidth="1.8"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    );
  }
  if (outcome === "failed") {
    return (
      <svg aria-hidden="true" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-status-danger">
        <path
          d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5"
          stroke="currentColor"
          strokeWidth="1.8"
          strokeLinecap="round"
        />
      </svg>
    );
  }
  if (outcome === "pending") {
    return (
      <span
        aria-hidden="true"
        className="inline-block h-3 w-3 shrink-0 rounded-full bg-status-warning ring-2 ring-status-warning/25"
      />
    );
  }
  return (
    <span
      aria-hidden="true"
      className="inline-block h-3 w-3 shrink-0 rounded-full bg-text-muted/50"
    />
  );
}

export function PRStatusSummaryCard({
  repoId,
  pr,
  workflowRuns,
  comments,
  onMerge,
  merging = false,
  onToggleThreadResolved,
  togglingThread = false,
  deleteSourceBranch = false,
  onDeleteSourceBranchChange,
  policyEvaluation = null,
  gateUnavailable = false,
  onBypassSubmit,
  onRefreshPolicyEvaluation,
}: PRStatusSummaryCardProps) {
  const [expandedSection, setExpandedSection] = useState<ExpandedSection>(null);
  const [bypassModalOpen, setBypassModalOpen] = useState(false);

  const bypassSummary = useMemo(
    () => analyzeBypassEligibility(policyEvaluation),
    [policyEvaluation],
  );

  const latestRuns = useMemo(
    () => filterLatestCommitRuns(workflowRuns, pr.head_commit_oid),
    [workflowRuns, pr.head_commit_oid],
  );

  const checkCounts = useMemo(() => {
    let passed = 0;
    let pending = 0;
    let failed = 0;
    let neutral = 0;
    for (const run of latestRuns) {
      const outcome = classifyCheckRun(run);
      if (outcome === "passed") passed++;
      else if (outcome === "pending") pending++;
      else if (outcome === "failed") failed++;
      else neutral++;
    }
    return { passed, pending, failed, neutral, total: latestRuns.length };
  }, [latestRuns]);

  const checksBarState: BarState =
    checkCounts.total === 0
      ? "empty"
      : checkCounts.failed > 0
        ? "failure"
        : checkCounts.pending > 0
          ? "warning"
          : "success";

  const checksSegments = useMemo<ProgressSegment[]>(
    () => [
      { id: "passed", count: checkCounts.passed, className: "bg-status-success" },
      { id: "pending", count: checkCounts.pending, className: "bg-status-warning" },
      { id: "failed", count: checkCounts.failed, className: "bg-status-danger" },
      { id: "neutral", count: checkCounts.neutral, className: "bg-text-muted/40" },
    ],
    [checkCounts],
  );

  const commentSummary = useMemo(() => summarizeCommentThreads(comments), [comments]);

  const commentsBarState: BarState =
    commentSummary.threads.length === 0
      ? "empty"
      : commentSummary.unresolvedCount > 0
        ? "warning"
        : "success";

  const commentsSegments = useMemo<ProgressSegment[]>(
    () => [
      { id: "resolved", count: commentSummary.resolvedCount, className: "bg-status-success" },
      { id: "unresolved", count: commentSummary.unresolvedCount, className: "bg-status-warning" },
    ],
    [commentSummary],
  );

  const approvalCounts = useMemo(() => {
    let passed = 0;
    let failed = 0;
    for (const rs of policyEvaluation?.rulesets ?? []) {
      if (rs.enforcement !== "active") continue;
      for (const rule of rs.rules ?? []) {
        if (
          rule.rule_type !== "pull_request_approvals" &&
          rule.rule_type !== "code_owners_review"
        ) {
          continue;
        }
        if (rule.result === "PASS") passed++;
        else failed++;
      }
    }
    return { passed, failed, total: passed + failed };
  }, [policyEvaluation]);

  const approvalsBarState: BarState =
    approvalCounts.total === 0
      ? "empty"
      : approvalCounts.failed > 0
        ? "failure"
        : "success";

  const approvalsSegments = useMemo<ProgressSegment[]>(
    () => [
      { id: "approvals-passed", count: approvalCounts.passed, className: "bg-status-success" },
      { id: "approvals-failed", count: approvalCounts.failed, className: "bg-status-danger" },
    ],
    [approvalCounts],
  );

  const activePolicyBlocked = Boolean(policyEvaluation && !policyEvaluation.mergeable);
  const banner = resolveBannerState(pr, checkCounts, {
    unavailable: gateUnavailable,
    blocked: activePolicyBlocked,
  });
  const isOpenLike = pr.state === "OPEN" || pr.state === "DRAFT";
  const mergeDisabled =
    merging || pr.needs_rebase || gateUnavailable || activePolicyBlocked || pr.state === "DRAFT";

  const toggleSection = (section: Exclude<ExpandedSection, null>) => {
    setExpandedSection((prev) => (prev === section ? null : section));
  };

  return (
    <section
      data-testid="pr-status-summary-card"
      aria-label="Pull request status summary"
      className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
    >
      <div className="flex flex-wrap items-center justify-between gap-4 border-b border-border-subtle px-4 py-3.5">
        <div className="flex min-w-0 items-center gap-3">
          <BannerStatusIcon kind={banner.kind} />
          <div className="min-w-0">
            <h2 className="text-sm font-semibold text-text-primary">{banner.title}</h2>
            <p className="text-xs text-text-muted">{banner.subtitle}</p>
          </div>
        </div>

        {isOpenLike && (
          <div className="flex flex-wrap items-center gap-3">
            {pr.state === "OPEN" &&
              Boolean(pr.source_branch) &&
              pr.source_branch !== pr.target_branch &&
              onDeleteSourceBranchChange && (
                <label className="flex cursor-pointer items-center gap-1.5 text-xs text-text-primary">
                  <input
                    type="checkbox"
                    checked={deleteSourceBranch}
                    disabled={merging}
                    onChange={(e) => onDeleteSourceBranchChange(e.target.checked)}
                    className="h-3.5 w-3.5 cursor-pointer rounded border-border-subtle accent-strata-teal"
                  />
                  <span>Delete source branch</span>
                </label>
              )}
            <button
              type="button"
              disabled={mergeDisabled}
              onClick={onMerge}
              className="shrink-0 cursor-pointer rounded-md border border-status-success/25 bg-status-success-emphasis px-3.5 py-2 text-xs font-semibold text-white shadow-sm transition-colors hover:bg-status-success disabled:cursor-not-allowed disabled:opacity-50"
            >
              Merge pull request
            </button>
            {pr.state === "OPEN" && !gateUnavailable && bypassSummary.bypassFeatureVisible && (
              <Button
                size="sm"
                variant="danger"
                data-testid="merge-box-bypass-button"
                disabled={
                  !bypassSummary.canOpenBypassModal ||
                  merging ||
                  pr.needs_rebase ||
                  !onBypassSubmit
                }
                onClick={() => setBypassModalOpen(true)}
              >
                Bypass rules…
              </Button>
            )}
          </div>
        )}
      </div>

      <div className="grid grid-cols-1 divide-y divide-border-subtle md:grid-cols-3 md:divide-x md:divide-y-0">
        <button
          type="button"
          aria-expanded={expandedSection === "checks"}
          onClick={() => toggleSection("checks")}
          className={`flex w-full cursor-pointer flex-col gap-2 px-4 py-3 text-left transition-colors hover:bg-surface-elevated/40 focus:outline-none ${
            expandedSection === "checks" ? "ring-2 ring-inset ring-accent-review" : ""
          }`}
        >
          <div className="flex w-full items-center justify-between gap-2">
            <span className="text-xs font-semibold text-text-primary">Checks</span>
            <ChevronIcon expanded={expandedSection === "checks"} />
          </div>
          <SegmentedProgressBar
            testId="pr-status-bar-checks"
            state={checksBarState}
            segments={checksSegments}
          />
        </button>

        <button
          type="button"
          aria-expanded={expandedSection === "comments"}
          onClick={() => toggleSection("comments")}
          className={`flex w-full cursor-pointer flex-col gap-2 px-4 py-3 text-left transition-colors hover:bg-surface-elevated/40 focus:outline-none ${
            expandedSection === "comments" ? "ring-2 ring-inset ring-accent-review" : ""
          }`}
        >
          <div className="flex w-full items-center justify-between gap-2">
            <span className="text-xs font-semibold text-text-primary">Comments</span>
            <ChevronIcon expanded={expandedSection === "comments"} />
          </div>
          <SegmentedProgressBar
            testId="pr-status-bar-comments"
            state={commentsBarState}
            segments={commentsSegments}
          />
        </button>

        <div className="flex w-full flex-col gap-2 px-4 py-3">
          <div className="flex w-full items-center justify-between gap-2">
            <span className="text-xs font-semibold text-text-primary">Approvals</span>
          </div>
          <SegmentedProgressBar
            testId="pr-status-bar-approvals"
            state={approvalsBarState}
            segments={approvalsSegments}
          />
        </div>
      </div>

      {isOpenLike && (
        <PRMergeRequirementsChecklist
          evaluation={policyEvaluation}
          gateUnavailable={gateUnavailable}
          workflowRuns={latestRuns}
        />
      )}

      {pr.state === "OPEN" && !gateUnavailable && bypassSummary.bypassFeatureVisible && (
        <div
          data-testid="merge-box-bypass-footer"
          className="border-t border-border-subtle bg-danger-subtle/15 px-4 py-2.5 text-xs"
        >
          {bypassSummary.canOpenBypassModal ? (
            <div className="space-y-1">
              <p className="font-semibold text-danger-fg">Break-glass bypass available</p>
              <ul className="space-y-0.5 text-[11px] text-text-muted">
                {bypassSummary.modalRules.map((entry) => (
                  <li key={`${entry.ruleset.ruleset_id}:${entry.rule.rule_id}`}>
                    {formatRuleAuthorityCopy(entry)}
                  </li>
                ))}
              </ul>
            </div>
          ) : (
            <ul
              data-testid="merge-box-bypass-disabled-reason"
              className="space-y-1 text-[11px] text-danger-fg"
            >
              {bypassSummary.blockingRules.map((entry) => (
                <li key={`${entry.ruleset.ruleset_id}:${entry.rule.rule_id}`}>
                  {formatDisabledBypassExplanation(entry)}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {policyEvaluation && onBypassSubmit && (
        <PRBypassModal
          open={bypassModalOpen}
          onClose={() => setBypassModalOpen(false)}
          evaluation={policyEvaluation}
          headCommitOid={pr.head_commit_oid}
          prNumber={pr.number}
          onSubmit={onBypassSubmit}
          onRefreshEvaluation={onRefreshPolicyEvaluation ?? (async () => {})}
        />
      )}

      {expandedSection === "checks" && (
        <div
          data-testid="pr-status-drawer-checks"
          className="border-t border-border-subtle bg-canvas/30"
        >
          {latestRuns.length === 0 ? (
            <div className="px-4 py-4">
              <p className="text-sm font-semibold text-text-primary">No checks yet</p>
              <p className="mt-1 text-xs text-text-muted">
                Workflow runs for the latest commit will appear here.
              </p>
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {latestRuns.map((run) => {
                const outcome = classifyCheckRun(run);
                const runHref = buildRepoActionRunPath(repoId, run.id, pr.number);
                return (
                  <li key={run.id}>
                    <a
                      href={runHref}
                      className="flex items-center justify-between gap-3 px-4 py-2.5 text-xs transition-colors hover:bg-surface-elevated/40"
                    >
                      <span className="flex min-w-0 items-center gap-2.5">
                        <CheckRowIcon outcome={outcome} />
                        <span className="truncate font-medium text-text-primary">
                          {formatRunDisplayName(run)}
                        </span>
                        <span className="shrink-0 text-text-muted">
                          {formatCheckRunStatusText(run)}
                        </span>
                      </span>
                      <span aria-hidden="true" className="shrink-0 text-text-muted">
                        •••
                      </span>
                    </a>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}

      {expandedSection === "comments" && (
        <div
          data-testid="pr-status-drawer-comments"
          className="border-t border-border-subtle bg-canvas/30"
        >
          {commentSummary.threads.length === 0 ? (
            <div className="px-4 py-4">
              <p className="text-sm font-semibold text-text-primary">No comments yet</p>
              <p className="mt-1 text-xs text-text-muted">
                Comments and review threads will appear here.
              </p>
            </div>
          ) : (
            <div className="divide-y divide-border-subtle">
              <div className="flex items-center justify-between px-4 py-2 text-[11px] text-text-muted">
                <span>
                  {commentSummary.unresolvedCount} unresolved · {commentSummary.resolvedCount}{" "}
                  resolved
                </span>
              </div>
              <ul className="divide-y divide-border-subtle">
                {commentSummary.threads.map((thread) => (
                  <li
                    key={thread.threadId}
                    className="flex items-center justify-between gap-3 px-4 py-2.5 text-xs"
                  >
                    <div className="flex min-w-0 items-center gap-2.5">
                      <span
                        aria-hidden="true"
                        className={`inline-block h-2 w-2 shrink-0 rounded-full ${
                          thread.resolved ? "bg-status-success" : "bg-status-warning"
                        }`}
                      />
                      <span className="shrink-0 font-mono font-medium text-text-primary">
                        {thread.author}
                      </span>
                      {thread.fileLocation && (
                        <span className="shrink-0 font-mono text-[11px] text-text-muted">
                          {thread.fileLocation}
                        </span>
                      )}
                      <span className="truncate text-text-muted">{thread.body}</span>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      <span className="text-[11px] text-text-muted">
                        {thread.resolved ? "Resolved" : "Open"}
                        {thread.replyCount > 0 ? ` · +${thread.replyCount}` : ""}
                      </span>
                      {onToggleThreadResolved && (
                        <button
                          type="button"
                          disabled={togglingThread}
                          onClick={() => onToggleThreadResolved(thread.threadId, thread.resolved)}
                          className="cursor-pointer rounded border border-border-subtle bg-surface px-2 py-0.5 text-[11px] font-medium text-text-secondary transition-colors hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          {thread.resolved ? "Unresolve" : "Resolve"}
                        </button>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
