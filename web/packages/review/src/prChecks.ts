import type { PullRequest, WorkflowRun } from "@stravin/ui";

export type CheckBadgeVariant = "run" | "success" | "danger" | "warning" | "neutral";

export interface CheckBadge {
  label: string;
  variant: CheckBadgeVariant;
}

function runSortTimestamp(run: WorkflowRun): number {
  const raw = run.created_at || run.started_at || run.updated_at || "";
  const parsed = Date.parse(raw);
  return Number.isNaN(parsed) ? 0 : parsed;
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
