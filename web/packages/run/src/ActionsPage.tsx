import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  Badge,
  Button,
  EmptyState,
  Panel,
  useAuth,
  type WorkflowRun,
} from "@stravin/ui";
import { RunDetailView } from "./RunDetailView";

export interface ActionsPageProps {
  repoId: string;
}

const STATUS_FILTERS = ["ALL", "IN_PROGRESS", "COMPLETED", "QUEUED", "CANCELLED"] as const;

function runStatusBadge(run: WorkflowRun): { label: string; variant: "run" | "success" | "danger" | "neutral" } {
  if (run.status === "IN_PROGRESS") return { label: "Running", variant: "run" };
  if (run.status === "QUEUED") return { label: "Queued", variant: "neutral" };
  if (run.status === "CANCELLED" || run.conclusion === "CANCELLED") {
    return { label: "Cancelled", variant: "neutral" };
  }
  if (run.conclusion === "SUCCESS") return { label: "Passed", variant: "success" };
  if (run.conclusion === "FAILURE" || run.conclusion === "TIMED_OUT" || run.conclusion === "INFRA_ERROR") {
    return { label: "Failed", variant: "danger" };
  }
  return { label: run.status, variant: "neutral" };
}

export function ActionsPage({ repoId }: ActionsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const [runs, setRuns] = useState<WorkflowRun[]>([]);
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [statusFilter, setStatusFilter] = useState<string>("ALL");
  const [branchQuery, setBranchQuery] = useState("");
  const [selectedWorkflow, setSelectedWorkflow] = useState<string>("ALL");
  const [showDispatch, setShowDispatch] = useState(false);

  const [workflowPath, setWorkflowPath] = useState(".stravin/workflows/ci.cue");
  const [refName, setRefName] = useState("main");
  const [commitOid, setCommitOid] = useState("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");
  const [treeOid, setTreeOid] = useState("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");

  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadRuns = useCallback(async () => {
    if (!session.authenticated) return;
    setLoading(true);
    setError(null);
    try {
      const list = await client.listWorkflowRuns(repoId, {
        status: statusFilter === "ALL" ? undefined : statusFilter,
      });
      setRuns(list);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load workflow runs");
    } finally {
      setLoading(false);
    }
  }, [client, repoId, session.authenticated, statusFilter]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  const workflowCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const r of runs) {
      const name = r.workflow_name || r.workflow_path || "Workflow";
      counts.set(name, (counts.get(name) ?? 0) + 1);
    }
    return Array.from(counts.entries());
  }, [runs]);

  const filteredRuns = useMemo(() => {
    const q = branchQuery.trim().toLowerCase();
    return runs.filter((r) => {
      if (selectedWorkflow !== "ALL" && (r.workflow_name || r.workflow_path) !== selectedWorkflow) {
        return false;
      }
      if (!q) return true;
      return (
        r.ref_name.toLowerCase().includes(q) ||
        r.commit_oid.toLowerCase().includes(q) ||
        r.workflow_name.toLowerCase().includes(q) ||
        (r.actor_id ?? "").toLowerCase().includes(q)
      );
    });
  }, [branchQuery, runs, selectedWorkflow]);

  const handleDispatch = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const res = await client.createWorkflowRun({
        repo_id: repoId,
        workflow_path: workflowPath.trim(),
        workflow_name: workflowPath.split("/").pop()?.replace(/\.cue$/, "") || "CI",
        trigger_event: "workflow_dispatch",
        ref_name: refName.trim(),
        commit_oid: commitOid.trim(),
        tree_oid: treeOid.trim(),
        actor_id: session.user_id ?? "web-user",
      });
      setRuns((prev) => [res.run, ...prev]);
      setShowDispatch(false);
      setSelectedRunId(res.run.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to trigger workflow");
    } finally {
      setBusy(false);
    }
  };

  const handleCancelRun = async (runId: string) => {
    setBusy(true);
    setError(null);
    try {
      const res = await client.cancelWorkflowRun(runId);
      setRuns((prev) => prev.map((r) => (r.id === runId ? res.run : r)));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to cancel run");
    } finally {
      setBusy(false);
    }
  };

  if (!session.authenticated) {
    return (
      <EmptyState
        title="Sign in to view Actions & Workflows"
        description="Authenticate via stravin-auth to inspect Temporal DAG runs, stream live runner logs, and trigger workflow_dispatch runs."
        action={
          <Button variant="primary" onClick={() => openAuthModal("signin")}>
            Sign in
          </Button>
        }
      />
    );
  }

  if (selectedRunId) {
    return (
      <RunDetailView
        runId={selectedRunId}
        onBack={() => {
          setSelectedRunId(null);
          void loadRuns();
        }}
      />
    );
  }

  return (
    <div className="grid gap-5 lg:grid-cols-[220px_minmax(0,1fr)] 2xl:grid-cols-[240px_minmax(0,1fr)]">
      <aside className="space-y-4">
        <div className="rounded-lg border border-border-subtle bg-slate-900 p-3">
          <p className="px-2 pb-2 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
            Workflows
          </p>
          <ul className="space-y-1 text-xs">
            <li>
              <button
                type="button"
                onClick={() => setSelectedWorkflow("ALL")}
                className={`flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-1.5 text-left ${
                  selectedWorkflow === "ALL"
                    ? "border border-rivet-terracotta/40 bg-rivet-terracotta/15 text-limestone-50"
                    : "text-text-muted hover:bg-slate-800/40 hover:text-text-primary"
                }`}
              >
                <span>All Workflows</span>
                <span className="font-mono text-[11px]">{runs.length}</span>
              </button>
            </li>
            {workflowCounts.map(([name, count]) => (
              <li key={name}>
                <button
                  type="button"
                  onClick={() => setSelectedWorkflow(name)}
                  className={`flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-1.5 text-left ${
                    selectedWorkflow === name
                      ? "border border-rivet-terracotta/40 bg-rivet-terracotta/15 text-limestone-50"
                      : "text-text-muted hover:bg-slate-800/40 hover:text-text-primary"
                  }`}
                >
                  <span className="truncate">{name}</span>
                  <span className="font-mono text-[11px]">{count}</span>
                </button>
              </li>
            ))}
          </ul>
        </div>

        <div className="rounded-lg border border-border-subtle bg-slate-900 p-3 text-xs">
          <p className="pb-2 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
            Runner Pools
          </p>
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="flex items-center gap-1.5 text-text-primary">
                <span className="h-2 w-2 rounded-full bg-glacier-mint" />
                Hosted Pool
              </span>
              <Badge variant="core">Active</Badge>
            </div>
            <div className="flex items-center justify-between">
              <span className="flex items-center gap-1.5 text-text-primary">
                <span className="h-2 w-2 rounded-full bg-accent-review" />
                External OIDC
              </span>
              <Badge variant="review">Pull Lease</Badge>
            </div>
          </div>
        </div>
      </aside>

      <div className="min-w-0 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <input
            type="search"
            aria-label="Filter workflow runs"
            value={branchQuery}
            onChange={(e) => setBranchQuery(e.target.value)}
            placeholder="Filter workflow runs by branch, commit, or actor…"
            className="min-w-[14rem] flex-1 rounded-md border border-border-subtle bg-slate-900 px-3 py-1.5 text-xs text-text-primary outline-none focus:border-glacier-mint"
          />
          <select
            aria-label="Filter by status"
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
            className="rounded-md border border-border-subtle bg-slate-900 px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-glacier-mint"
          >
            {STATUS_FILTERS.map((s) => (
              <option key={s} value={s}>
                Status: {s}
              </option>
            ))}
          </select>
          <Button
            size="sm"
            variant="primary"
            onClick={() => setShowDispatch((prev) => !prev)}
          >
            ▶ Run workflow
          </Button>
        </div>

        {showDispatch && (
          <Panel
            title="Manual workflow_dispatch"
            description={`Trigger a Temporal workflow run on ${repoId}.`}
          >
            <form onSubmit={handleDispatch} className="grid gap-3 sm:grid-cols-2">
              <div>
                <label htmlFor="wf-path" className="block text-xs text-text-muted">
                  Workflow path
                </label>
                <input
                  id="wf-path"
                  required
                  value={workflowPath}
                  onChange={(e) => setWorkflowPath(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
                />
              </div>
              <div>
                <label htmlFor="wf-ref" className="block text-xs text-text-muted">
                  Branch / Ref
                </label>
                <input
                  id="wf-ref"
                  required
                  value={refName}
                  onChange={(e) => setRefName(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
                />
              </div>
              <div>
                <label htmlFor="wf-commit" className="block text-xs text-text-muted">
                  Commit OID
                </label>
                <input
                  id="wf-commit"
                  required
                  value={commitOid}
                  onChange={(e) => setCommitOid(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
                />
              </div>
              <div>
                <label htmlFor="wf-tree" className="block text-xs text-text-muted">
                  Tree OID
                </label>
                <input
                  id="wf-tree"
                  required
                  value={treeOid}
                  onChange={(e) => setTreeOid(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
                />
              </div>
              <div className="flex items-center gap-2 sm:col-span-2">
                <Button type="submit" size="sm" variant="primary" disabled={busy}>
                  Dispatch Run
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setShowDispatch(false)}>
                  Cancel
                </Button>
              </div>
            </form>
          </Panel>
        )}

        {error && (
          <p
            role="alert"
            className="rounded-md border border-rivet-terracotta/40 bg-rivet-terracotta/10 px-3 py-2 text-xs text-rivet-terracotta"
          >
            {error}
          </p>
        )}

        <Panel
          title="Recent Workflow Runs"
          description="Temporal DAG Engine"
          actions={<Badge variant="success">tree_oid verdict reuse enabled</Badge>}
        >
          {loading ? (
            <p className="text-xs text-text-muted">Loading workflow runs…</p>
          ) : filteredRuns.length === 0 ? (
            <EmptyState
              title="No workflow runs yet"
              description="Push commits or trigger a manual workflow_dispatch run to inspect Temporal DAG jobs and live logs."
            />
          ) : (
            <ul className="divide-y divide-border-subtle">
              {filteredRuns.map((run) => {
                const badge = runStatusBadge(run);
                const isActive = run.status === "QUEUED" || run.status === "IN_PROGRESS";
                return (
                  <li
                    key={run.id}
                    className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                  >
                    <button
                      type="button"
                      onClick={() => setSelectedRunId(run.id)}
                      className="min-w-0 flex-1 cursor-pointer text-left"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-display text-sm font-semibold text-limestone-50 hover:text-glacier-mint">
                          {run.workflow_name || run.workflow_path}
                        </span>
                        <Badge variant={badge.variant}>{badge.label}</Badge>
                      </div>
                      <p className="mt-1 font-mono text-xs text-text-muted">
                        {run.trigger_event} · <span className="text-glacier-mint">{run.ref_name}</span>{" "}
                        · {run.commit_oid.slice(0, 8)}
                      </p>
                    </button>

                    <div className="flex shrink-0 items-center gap-2">
                      {isActive && (
                        <Button
                          size="sm"
                          variant="danger"
                          disabled={busy}
                          onClick={() => void handleCancelRun(run.id)}
                        >
                          Cancel
                        </Button>
                      )}
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setSelectedRunId(run.id)}
                      >
                        Inspect DAG
                      </Button>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </Panel>
      </div>
    </div>
  );
}

export default ActionsPage;
