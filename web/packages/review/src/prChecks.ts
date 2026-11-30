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

const LINKED_ISSUE_RE = /\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s*:?\s+#(\d+)\b/gi;

export function countLinkedIssues(description?: string | null): number {
  if (!description) return 0;
  const uniqueIssues = new Set<number>();
  for (const match of description.matchAll(LINKED_ISSUE_RE)) {
    const num = Number(match[1]);
    if (Number.isInteger(num) && num > 0) {
      uniqueIssues.add(num);
    }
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
): WorkflowRun[] {
  const headOid = (pr.head_commit_oid ?? "").trim();
  const sourceBranch = (pr.source_branch ?? "").trim();
  const fullBranchRef = sourceBranch ? `refs/heads/${sourceBranch}` : "";

  const matched = runs.filter((run) => {
    if (headOid && run.commit_oid === headOid) {
      return true;
    }
    if (sourceBranch && (run.ref_name === sourceBranch || run.ref_name === fullBranchRef)) {
      return true;
    }
    return false;
  });

  return matched.sort((a, b) => runSortTimestamp(b) - runSortTimestamp(a));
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

export function buildRepoActionRunPath(repoId: string, runId: string): string {
  const base = buildRepoActionsPath(repoId);
  const trimmedRunId = runId.trim();
  if (!trimmedRunId) {
    return base;
  }
  return `${base}/runs/${encodeURIComponent(trimmedRunId)}`;
}
