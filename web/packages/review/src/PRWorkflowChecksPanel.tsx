import { useEffect, useMemo, useState } from "react";
import {
  Button,
  CommitShaActions,
  ConventionalTitle,
  EmptyState,
  SelectMenu,
  type SelectMenuOption,
  type VerifiedCommit,
  type WorkflowJob,
  type WorkflowRun,
} from "@stravin/ui";
import { buildPRCommitDiffUrl } from "./PRCommitScopeControls";
import {
  buildRepoActionRunPath,
  buildRepoActionsPath,
  groupWorkflowRunsByDate,
  isFailedWorkflowRun,
  selectRunsToRerun,
} from "./prChecks";

export interface PRWorkflowChecksPanelProps {
  repoId: string;
  prNumber?: number;
  runs: WorkflowRun[];
  commits?: VerifiedCommit[];
  headCommitOid?: string;
  jobsByRunId?: Record<string, WorkflowJob[]>;
  getJobLogStreamUrl?: (jobId: string) => string;
  onRerunRun?: (runId: string, opts?: { failedOnly?: boolean }) => Promise<WorkflowRun>;
  onRunsChanged?: () => Promise<void> | void;
  buildCommitDiffUrl?: (oid: string) => string;
  onSelectCommit?: (oid: string) => void;
}

type NormalizedStatus = "success" | "failure" | "in_progress" | "queued" | "cancelled";

function normalizeRunStatus(run: WorkflowRun): NormalizedStatus {
  const status = (run.status || "").toUpperCase();
  const conclusion = (run.conclusion || "").toUpperCase();
  if (status === "IN_PROGRESS" || status === "LEASED") return "in_progress";
  if (status === "QUEUED") return "queued";
  if (status === "CANCELLED" || conclusion === "CANCELLED") return "cancelled";
  if (conclusion === "SUCCESS") return "success";
  return "failure";
}

function stripBranchPrefix(refName: string): string {
  return refName.replace(/^refs\/heads\//, "");
}

function eventVerb(triggerEvent: string): string {
  switch ((triggerEvent || "").toLowerCase()) {
    case "push":
      return "pushed";
    case "pull_request":
      return "opened";
    case "workflow_dispatch":
      return "triggered";
    case "schedule":
      return "scheduled";
    case "merge_group":
      return "queued";
    default:
      return "triggered";
  }
}

function runActor(run: WorkflowRun): string {
  return run.actor_name || run.actor_id || "system";
}

function runWorkflowLabel(run: WorkflowRun): string {
  return run.workflow_name || run.workflow_path || "Workflow";
}

function formatRunTimestamp(iso: string, now: Date = new Date()): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;

  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const startOfDate = new Date(date.getFullYear(), date.getMonth(), date.getDate());
  const dayDiff = Math.round(
    (startOfToday.getTime() - startOfDate.getTime()) / (24 * 60 * 60 * 1000),
  );

  const timeStr = date.toLocaleTimeString(undefined, {
    hour: "numeric",
    minute: "2-digit",
  });

  if (dayDiff === 0) return `Today at ${timeStr}`;
  if (dayDiff === 1) return `Yesterday at ${timeStr}`;

  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function formatRunDuration(run: WorkflowRun): string {
  const status = (run.status || "").toUpperCase();
  if (status === "QUEUED") return "Queued";
  if (status === "IN_PROGRESS" || status === "LEASED") return "Running";

  const endIso = run.completed_at;
  const startIso = run.started_at || run.created_at;
  if (!endIso || !startIso) {
    return status === "CANCELLED" ? "Cancelled" : "0s";
  }

  const startMs = Date.parse(startIso);
  const endMs = Date.parse(endIso);
  if (Number.isNaN(startMs) || Number.isNaN(endMs)) return "0s";

  const totalSec = Math.max(0, Math.round((endMs - startMs) / 1000));
  if (totalSec < 60) return `${totalSec}s`;

  const hours = Math.floor(totalSec / 3600);
  const minutes = Math.floor((totalSec % 3600) / 60);
  const seconds = totalSec % 60;

  if (hours > 0) {
    return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
  }
  return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`;
}

function RunStatusIcon({ run }: { run: WorkflowRun }) {
  const kind = normalizeRunStatus(run);

  if (kind === "success") {
    return (
      <svg
        aria-label="Success"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-strata-teal"
      >
        <circle
          cx="8"
          cy="8"
          r="7"
          fill="currentColor"
          fillOpacity="0.16"
          stroke="currentColor"
          strokeWidth="1.5"
        />
        <path
          d="M5 8.2L7.1 10.3L11.2 5.8"
          stroke="currentColor"
          strokeWidth="1.6"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    );
  }

  if (kind === "failure") {
    return (
      <svg
        aria-label="Failure"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-accent-fg"
      >
        <circle
          cx="8"
          cy="8"
          r="7"
          fill="currentColor"
          fillOpacity="0.16"
          stroke="currentColor"
          strokeWidth="1.5"
        />
        <path
          d="M5.6 5.6L10.4 10.4M10.4 5.6L5.6 10.4"
          stroke="currentColor"
          strokeWidth="1.6"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  if (kind === "cancelled") {
    return (
      <svg
        aria-label="Cancelled"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-text-muted"
      >
        <circle
          cx="8"
          cy="8"
          r="7"
          fill="currentColor"
          fillOpacity="0.14"
          stroke="currentColor"
          strokeWidth="1.5"
        />
        <path d="M8 4.8V8.6" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
        <circle cx="8" cy="11.2" r="0.9" fill="currentColor" />
      </svg>
    );
  }

  if (kind === "in_progress") {
    return (
      <svg
        aria-label="In progress"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 animate-spin text-accent-index"
      >
        <circle cx="8" cy="8" r="6.5" stroke="currentColor" strokeOpacity="0.25" strokeWidth="1.8" />
        <path
          d="M14.5 8A6.5 6.5 0 0 0 8 1.5"
          stroke="currentColor"
          strokeWidth="1.8"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  return (
    <svg
      aria-label="Queued"
      viewBox="0 0 16 16"
      fill="none"
      className="h-4 w-4 shrink-0 text-accent-index"
    >
      <circle
        cx="8"
        cy="8"
        r="6.5"
        fill="currentColor"
        fillOpacity="0.14"
        stroke="currentColor"
        strokeWidth="1.5"
      />
      <circle cx="8" cy="8" r="2.2" fill="currentColor" />
    </svg>
  );
}

function CalendarIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <rect x="2" y="3" width="12" height="11" rx="1.8" stroke="currentColor" strokeWidth="1.3" />
      <path
        d="M2 6.5H14M5.2 1.8V4M10.8 1.8V4"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
      />
    </svg>
  );
}

function ClockIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.3" />
      <path
        d="M8 4.8V8.2L10.4 9.6"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function buildCommitOptions(
  commits: readonly VerifiedCommit[],
  headCommitOid: string | undefined,
  runs: readonly WorkflowRun[],
): SelectMenuOption<string>[] {
  const seen = new Set<string>();
  const options: SelectMenuOption<string>[] = [];

  const addOption = (oid: string, subject?: string) => {
    const trimmed = oid.trim();
    if (!trimmed || seen.has(trimmed)) return;
    seen.add(trimmed);
    const shortSha = trimmed.slice(0, 7);
    const cleanSubject = (subject ?? "").trim();
    options.push({
      value: trimmed,
      label: cleanSubject ? `${shortSha} · ${cleanSubject}` : shortSha,
    });
  };

  const head = (headCommitOid ?? "").trim();
  const commitByOid = new Map<string, VerifiedCommit>();
  for (const c of commits) {
    commitByOid.set(c.oid.trim(), c);
  }
  const runTitleByOid = new Map<string, string>();
  for (const r of runs) {
    const oid = (r.commit_oid ?? "").trim();
    if (oid && r.commit_title && !runTitleByOid.has(oid)) {
      runTitleByOid.set(oid, r.commit_title);
    }
  }

  if (head) {
    const headCommit = commitByOid.get(head);
    addOption(head, headCommit?.subject || runTitleByOid.get(head));
  }

  for (const c of commits) {
    addOption(c.oid, c.subject || runTitleByOid.get(c.oid.trim()));
  }

  for (const r of runs) {
    if (r.commit_oid) {
      addOption(r.commit_oid, r.commit_title);
    }
  }

  return options;
}

export function PRWorkflowChecksPanel({
  repoId,
  prNumber,
  runs,
  commits = [],
  headCommitOid,
  onRerunRun,
  onRunsChanged,
  buildCommitDiffUrl,
  onSelectCommit,
}: PRWorkflowChecksPanelProps) {
  const actionsPath = buildRepoActionsPath(repoId);

  const commitOptions = useMemo(
    () => buildCommitOptions(commits, headCommitOid, runs),
    [commits, headCommitOid, runs],
  );

  const defaultCommitOid = useMemo(() => {
    const trimmedHead = (headCommitOid ?? "").trim();
    if (trimmedHead) return trimmedHead;
    if (commitOptions.length > 0) return commitOptions[0]!.value;
    return "";
  }, [commitOptions, headCommitOid]);

  const [selectedCommitOid, setSelectedCommitOid] = useState<string>(defaultCommitOid);
  const [rerunningMode, setRerunningMode] = useState<"failed" | "all" | null>(null);
  const [rerunError, setRerunError] = useState<string | null>(null);

  useEffect(() => {
    setSelectedCommitOid((prev) => {
      if (prev && commitOptions.some((opt) => opt.value === prev)) {
        return prev;
      }
      return defaultCommitOid;
    });
  }, [commitOptions, defaultCommitOid]);

  useEffect(() => {
    setSelectedCommitOid(defaultCommitOid);
    setRerunError(null);
  }, [defaultCommitOid]);

  const visibleRuns = useMemo(() => {
    if (!selectedCommitOid) return runs;
    return runs.filter((run) => (run.commit_oid ?? "").trim() === selectedCommitOid);
  }, [runs, selectedCommitOid]);

  const dateGroups = useMemo(() => groupWorkflowRunsByDate(visibleRuns), [visibleRuns]);
  const hasFailedRun = useMemo(() => visibleRuns.some(isFailedWorkflowRun), [visibleRuns]);

  const handleRerun = async (failedOnly: boolean) => {
    if (!onRerunRun) return;
    const targets = selectRunsToRerun(visibleRuns, failedOnly);
    if (targets.length === 0) return;

    setRerunningMode(failedOnly ? "failed" : "all");
    setRerunError(null);
    try {
      for (const run of targets) {
        await onRerunRun(run.id, { failedOnly });
      }
      await onRunsChanged?.();
    } catch (err) {
      setRerunError(err instanceof Error ? err.message : "Failed to trigger re-run");
    } finally {
      setRerunningMode(null);
    }
  };

  return (
    <section aria-label="Workflow checks" className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border-subtle bg-surface px-4 py-2.5">
        <div className="flex flex-wrap items-center gap-3">
          {commitOptions.length > 0 && (
            <SelectMenu
              ariaLabel="Select commit"
              prefix="Commit"
              menuTitle="Select pull request commit"
              value={selectedCommitOid}
              options={commitOptions}
              onChange={(nextOid) => {
                setSelectedCommitOid(nextOid);
                setRerunError(null);
              }}
            />
          )}
          <span className="text-xs font-semibold text-text-primary">
            {visibleRuns.length} workflow {visibleRuns.length === 1 ? "run" : "runs"}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {hasFailedRun && onRerunRun && (
            <div data-testid="pr-checks-rerun-controls" className="flex flex-wrap items-center gap-1.5">
              <Button
                size="sm"
                variant="secondary"
                disabled={rerunningMode !== null}
                onClick={() => void handleRerun(true)}
              >
                {rerunningMode === "failed" ? "Re-running…" : "Re-run failed jobs"}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={rerunningMode !== null}
                onClick={() => void handleRerun(false)}
              >
                {rerunningMode === "all" ? "Re-running…" : "Re-run all jobs"}
              </Button>
            </div>
          )}
          <a
            href={actionsPath}
            className="text-xs font-medium text-link hover:underline"
          >
            View Actions →
          </a>
        </div>
      </div>

      {rerunError && (
        <p
          role="alert"
          className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
        >
          {rerunError}
        </p>
      )}

      {visibleRuns.length === 0 ? (
        <div className="rounded-lg border border-border-subtle bg-surface p-6">
          <EmptyState
            title="No workflow runs for this commit"
            description="No workflow checks have run for this commit yet. Add a workflow in .stravin/workflows/ to run checks on push."
          />
        </div>
      ) : (
        <div className="space-y-4">
          {dateGroups.map((group) => (
            <div key={group.key} data-testid="checks-date-group" className="space-y-2">
              <h3 className="text-xs font-semibold text-text-muted">{group.label}</h3>
              <div className="overflow-hidden rounded-lg border border-border-subtle bg-surface">
                <ul className="divide-y divide-border-subtle">
                  {group.runs.map((run) => {
                    const wfLabel = runWorkflowLabel(run);
                    const title = run.commit_title || wfLabel;
                    const commitOid = (run.commit_oid ?? "").trim();
                    const commitDiffHref = commitOid
                      ? buildCommitDiffUrl
                        ? buildCommitDiffUrl(commitOid)
                        : prNumber !== undefined
                          ? buildPRCommitDiffUrl(repoId, String(prNumber), commitOid)
                          : undefined
                      : undefined;
                    const branch = stripBranchPrefix(run.ref_name);
                    const actor = runActor(run);
                    const runPath = buildRepoActionRunPath(repoId, run.id, prNumber);

                    return (
                      <li
                        key={run.id}
                        data-testid="pr-workflow-run"
                        className="flex flex-wrap items-center gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40 sm:flex-nowrap"
                      >
                        <div className="flex min-w-0 flex-1 items-start gap-3">
                          <div className="mt-0.5 shrink-0">
                            <RunStatusIcon run={run} />
                          </div>
                          <div className="min-w-0 flex-1">
                            <a
                              href={runPath}
                              className="block max-w-full cursor-pointer truncate text-left text-sm font-semibold text-text-primary hover:text-link"
                            >
                              <ConventionalTitle text={title} />
                            </a>
                            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-text-muted">
                              <span>
                                {wfLabel}
                                {run.run_number ? ` #${run.run_number}` : ""}: Commit
                              </span>
                              {commitOid && (
                                <CommitShaActions
                                  repoId={repoId}
                                  oid={commitOid}
                                  commitHref={commitDiffHref}
                                  onCommitClick={
                                    onSelectCommit ? () => onSelectCommit(commitOid) : undefined
                                  }
                                />
                              )}
                              <span>
                                {eventVerb(run.trigger_event)} by {actor}
                              </span>
                            </div>
                          </div>
                        </div>

                        {branch && (
                          <div className="shrink-0">
                            <span className="inline-flex max-w-[180px] truncate rounded-md border border-link/30 bg-link/10 px-2 py-0.5 font-mono text-xs text-link">
                              {branch}
                            </span>
                          </div>
                        )}

                        <div className="flex min-w-[140px] shrink-0 flex-col items-end gap-0.5 text-xs text-text-muted">
                          <span className="inline-flex items-center gap-1.5">
                            <CalendarIcon />
                            <span>{formatRunTimestamp(run.created_at)}</span>
                          </span>
                          <span className="inline-flex items-center gap-1.5 font-mono text-[11px]">
                            <ClockIcon />
                            <span>{formatRunDuration(run)}</span>
                          </span>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
