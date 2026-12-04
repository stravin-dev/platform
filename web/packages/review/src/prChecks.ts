import type { PullRequest, WorkflowRun } from "@stravin/ui";

export type CheckBadgeVariant = "run" | "success" | "danger" | "warning" | "neutral";

export interface CheckBadge {
  label: string;
  variant: CheckBadgeVariant;
}

export type LatestCommitCheckState = "success" | "failure" | "pending" | "neutral";

export interface LatestCommitCheckSummary {
  passed: number;
  total: number;
  failed: number;
  pending: number;
  state: LatestCommitCheckState;
}

const LINKED_ISSUE_KEYWORD_RE = /\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\b/gi;

function isWordCharCode(code: number): boolean {
  return (
    (code >= 48 && code <= 57) || // 0-9
    (code >= 65 && code <= 90) || // A-Z
    (code >= 97 && code <= 122) || // a-z
    code === 95 // _
  );
}

export function countLinkedIssues(description?: string | null): number {
  if (!description) return 0;
  const uniqueIssues = new Set<number>();
  const len = description.length;
  LINKED_ISSUE_KEYWORD_RE.lastIndex = 0;

  let match: RegExpExecArray | null;
  while ((match = LINKED_ISSUE_KEYWORD_RE.exec(description)) !== null) {
    let i = match.index + match[0].length;
    const afterKeyword = i;
    while (i < len && /\s/.test(description[i]!)) {
      i += 1;
    }
    const hadSpaceBeforeColon = i > afterKeyword;

    if (i < len && description.charCodeAt(i) === 58) {
      i += 1;
      const afterColon = i;
      while (i < len && /\s/.test(description[i]!)) {
        i += 1;
      }
      if (i === afterColon) {
        LINKED_ISSUE_KEYWORD_RE.lastIndex = i;
        continue;
      }
    } else if (!hadSpaceBeforeColon) {
      continue;
    }

    if (i >= len || description.charCodeAt(i) !== 35) {
      LINKED_ISSUE_KEYWORD_RE.lastIndex = i;
      continue;
    }
    i += 1;

    const digitStart = i;
    while (i < len && description.charCodeAt(i) >= 48 && description.charCodeAt(i) <= 57) {
      i += 1;
    }
    if (i === digitStart || (i < len && isWordCharCode(description.charCodeAt(i)))) {
      LINKED_ISSUE_KEYWORD_RE.lastIndex = i;
      continue;
    }

    const num = Number(description.slice(digitStart, i));
    if (Number.isInteger(num) && num > 0) {
      uniqueIssues.add(num);
    }
    LINKED_ISSUE_KEYWORD_RE.lastIndex = i;
  }

  return uniqueIssues.size;
}

function runSortTimestamp(run: WorkflowRun): number {
  const raw = run.created_at || run.started_at || run.updated_at || "";
  const parsed = Date.parse(raw);
  return Number.isNaN(parsed) ? 0 : parsed;
}

function workflowRunIdentity(run: WorkflowRun): string {
  return (run.workflow_name || run.workflow_path || run.id).trim().toLowerCase();
}

export function summarizeLatestCommitChecks(
  runs: readonly WorkflowRun[],
  pr: Pick<PullRequest, "head_commit_oid" | "source_branch">,
): LatestCommitCheckSummary | null {
  const headOid = (pr.head_commit_oid ?? "").trim();
  let matchingRuns: WorkflowRun[];

  if (headOid) {
    matchingRuns = runs.filter((run) => (run.commit_oid ?? "").trim() === headOid);
  } else {
    const sourceBranch = (pr.source_branch ?? "").trim();
    if (!sourceBranch) return null;
    const fullBranchRef = `refs/heads/${sourceBranch}`;
    const branchRuns = runs
      .filter((run) => run.ref_name === sourceBranch || run.ref_name === fullBranchRef)
      .sort((a, b) => runSortTimestamp(b) - runSortTimestamp(a));
    if (branchRuns.length === 0) return null;
    const latestCommit = (branchRuns[0]!.commit_oid ?? "").trim();
    matchingRuns = latestCommit
      ? branchRuns.filter((run) => (run.commit_oid ?? "").trim() === latestCommit)
      : branchRuns;
  }

  if (matchingRuns.length === 0) return null;

  const sorted = [...matchingRuns].sort((a, b) => runSortTimestamp(b) - runSortTimestamp(a));
  const latestByWorkflow = new Map<string, WorkflowRun>();
  for (const run of sorted) {
    const key = workflowRunIdentity(run);
    if (!latestByWorkflow.has(key)) {
      latestByWorkflow.set(key, run);
    }
  }

  let passed = 0;
  let failed = 0;
  let pending = 0;

  for (const run of latestByWorkflow.values()) {
    const status = (run.status || "").toUpperCase();
    const conclusion = (run.conclusion || "").toUpperCase();
    if (status === "QUEUED" || status === "IN_PROGRESS") {
      pending++;
    } else if (conclusion === "SUCCESS") {
      passed++;
    } else if (
      conclusion === "FAILURE" ||
      conclusion === "TIMED_OUT" ||
      conclusion === "INFRA_ERROR" ||
      conclusion === "EXTERNAL_INFRA_ERROR"
    ) {
      failed++;
    }
  }

  const total = latestByWorkflow.size;
  let state: LatestCommitCheckState = "neutral";
  if (failed > 0) {
    state = "failure";
  } else if (pending > 0) {
    state = "pending";
  } else if (passed === total && total > 0) {
    state = "success";
  }

  return { passed, total, failed, pending, state };
}

export function matchWorkflowRunsForPR(
  runs: WorkflowRun[],
  pr: Pick<PullRequest, "head_commit_oid" | "source_branch">,
  commitOids?: readonly string[],
): WorkflowRun[] {
  const headOid = (pr.head_commit_oid ?? "").trim();
  const sourceBranch = (pr.source_branch ?? "").trim();
  const fullBranchRef = sourceBranch ? `refs/heads/${sourceBranch}` : "";
  const commitSet =
    commitOids && commitOids.length > 0
      ? new Set(commitOids.map((oid) => oid.trim()).filter(Boolean))
      : null;

  const matched = runs.filter((run) => {
    const runCommit = (run.commit_oid ?? "").trim();
    if (headOid && runCommit === headOid) {
      return true;
    }
    if (commitSet && runCommit && commitSet.has(runCommit)) {
      return true;
    }
    if (sourceBranch && (run.ref_name === sourceBranch || run.ref_name === fullBranchRef)) {
      return true;
    }
    return false;
  });

  return matched.sort((a, b) => {
    const timeDiff = runSortTimestamp(b) - runSortTimestamp(a);
    if (timeDiff !== 0) return timeDiff;
    const numDiff = (b.run_number ?? 0) - (a.run_number ?? 0);
    if (numDiff !== 0) return numDiff;
    return b.id.localeCompare(a.id);
  });
}

export interface WorkflowRunDateGroup {
  key: string;
  label: string;
  sortKey: number;
  runs: WorkflowRun[];
}

export function isFailedWorkflowRun(run: WorkflowRun): boolean {
  const status = (run.status || "").toUpperCase();
  const conclusion = (run.conclusion || "").toUpperCase();
  if (status === "FAILED") {
    return true;
  }
  return (
    conclusion === "FAILURE" ||
    conclusion === "TIMED_OUT" ||
    conclusion === "INFRA_ERROR" ||
    conclusion === "EXTERNAL_INFRA_ERROR"
  );
}

export function groupWorkflowRunsByDate(
  runs: readonly WorkflowRun[],
  now: Date = new Date(),
): WorkflowRunDateGroup[] {
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const byDay = new Map<string, WorkflowRunDateGroup>();

  const sorted = [...runs].sort((a, b) => {
    const timeDiff = runSortTimestamp(b) - runSortTimestamp(a);
    if (timeDiff !== 0) return timeDiff;
    const numDiff = (b.run_number ?? 0) - (a.run_number ?? 0);
    if (numDiff !== 0) return numDiff;
    return b.id.localeCompare(a.id);
  });

  for (const run of sorted) {
    const raw = run.created_at || run.started_at || run.updated_at || "";
    const parsed = new Date(raw);
    let key: string;
    let label: string;
    let sortKey: number;

    if (!raw || Number.isNaN(parsed.getTime())) {
      key = "undated";
      label = "Undated";
      sortKey = Number.NEGATIVE_INFINITY;
    } else {
      const startOfDate = new Date(parsed.getFullYear(), parsed.getMonth(), parsed.getDate());
      const dayDiff = Math.round(
        (startOfToday.getTime() - startOfDate.getTime()) / (24 * 60 * 60 * 1000),
      );
      key = `${parsed.getFullYear()}-${String(parsed.getMonth() + 1).padStart(2, "0")}-${String(parsed.getDate()).padStart(2, "0")}`;
      sortKey = startOfDate.getTime();
      if (dayDiff === 0) {
        label = "Today";
      } else if (dayDiff === 1) {
        label = "Yesterday";
      } else {
        label = parsed.toLocaleDateString(undefined, {
          month: "short",
          day: "numeric",
          year: "numeric",
        });
      }
    }

    const existing = byDay.get(key);
    if (existing) {
      existing.runs.push(run);
    } else {
      byDay.set(key, { key, label, sortKey, runs: [run] });
    }
  }

  return Array.from(byDay.values()).sort((a, b) => b.sortKey - a.sortKey);
}

export function selectRunsToRerun(
  runs: readonly WorkflowRun[],
  failedOnly: boolean,
): WorkflowRun[] {
  const sorted = [...runs].sort((a, b) => {
    const timeDiff = runSortTimestamp(b) - runSortTimestamp(a);
    if (timeDiff !== 0) return timeDiff;
    const numDiff = (b.run_number ?? 0) - (a.run_number ?? 0);
    if (numDiff !== 0) return numDiff;
    return b.id.localeCompare(a.id);
  });

  const selectedByWorkflow = new Map<string, WorkflowRun>();
  for (const run of sorted) {
    if (failedOnly && !isFailedWorkflowRun(run)) {
      continue;
    }
    const key = workflowRunIdentity(run);
    if (!selectedByWorkflow.has(key)) {
      selectedByWorkflow.set(key, run);
    }
  }
  return Array.from(selectedByWorkflow.values());
}

export function workflowCheckBadge(status: string, conclusion?: string): CheckBadge {
  const normalizedStatus = (status || "").toUpperCase();
  const normalizedConclusion = (conclusion || "").toUpperCase();

  if (normalizedStatus === "IN_PROGRESS" || normalizedStatus === "LEASED") {
    return { label: "RUNNING", variant: "run" };
  }
  if (normalizedStatus === "QUEUED") {
    return { label: "QUEUED", variant: "neutral" };
  }
  if (normalizedStatus === "CANCELLED" || normalizedConclusion === "CANCELLED") {
    return { label: "CANCELLED", variant: "neutral" };
  }
  if (normalizedConclusion === "SUCCESS") {
    return { label: "SUCCEEDED", variant: "success" };
  }
  if (
    normalizedConclusion === "FAILURE" ||
    normalizedConclusion === "TIMED_OUT" ||
    normalizedConclusion === "INFRA_ERROR" ||
    normalizedConclusion === "EXTERNAL_INFRA_ERROR"
  ) {
    return { label: "FAILED", variant: "danger" };
  }
  if (normalizedConclusion === "SKIPPED") {
    return { label: "SKIPPED", variant: "neutral" };
  }
  return { label: normalizedConclusion || normalizedStatus || "UNKNOWN", variant: "neutral" };
}

export function formatCheckDuration(startedAt?: string, completedAt?: string): string | null {
  if (!startedAt || !completedAt) return null;
  const startMs = Date.parse(startedAt);
  const endMs = Date.parse(completedAt);
  if (Number.isNaN(startMs) || Number.isNaN(endMs) || endMs < startMs) {
    return null;
  }
  const totalSeconds = Math.round((endMs - startMs) / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const remMinutes = minutes % 60;
  return remMinutes > 0 ? `${hours}h ${remMinutes}m` : `${hours}h`;
}

export function buildRepoActionsPath(repoId: string): string {
  const segments = repoId
    .split("/")
    .map((s) => s.trim())
    .filter(Boolean)
    .map((s) => encodeURIComponent(s));

  if (segments.length >= 3) {
    return `/${segments.join("/")}/-/actions`;
  }
  if (segments.length === 2) {
    return `/${segments.join("/")}/actions`;
  }
  return "/actions";
}

export function buildRepoActionRunPath(
  repoId: string,
  runId: string,
  prNumber?: number,
): string {
  const base = buildRepoActionsPath(repoId);
  const trimmedRunId = runId.trim();
  if (!trimmedRunId) {
    return base;
  }
  const runPath = `${base}/runs/${encodeURIComponent(trimmedRunId)}`;
  if (typeof prNumber === "number" && Number.isInteger(prNumber) && prNumber > 0) {
    return `${runPath}?pr=${prNumber}`;
  }
  return runPath;
}
