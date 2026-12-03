import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type MouseEvent as ReactMouseEvent,
} from "react";
import {
  Button,
  CommitShaActions,
  ConventionalTitle,
  EmptyState,
  Panel,
  SelectMenu,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type SelectMenuOption,
  type WorkflowRun,
} from "@stravin/ui";
import { RunDetailView } from "./RunDetailView";

export interface ActionsPageProps {
  repoId: string;
  selectedRunId?: string | null;
  onSelectRun?: (runId: string | null) => void;
  buildRunUrl?: (runId: string) => string;
  backLabel?: string;
  emptyBackLabel?: string;
  onBackFromRun?: () => void;
}

type NormalizedStatus = "success" | "failure" | "in_progress" | "queued" | "cancelled";

const STATUS_LABELS: Record<NormalizedStatus, string> = {
  success: "Success",
  failure: "Failure",
  in_progress: "In progress",
  queued: "Queued",
  cancelled: "Cancelled",
};

function normalizeRunStatus(run: WorkflowRun): NormalizedStatus {
  if (run.status === "IN_PROGRESS") return "in_progress";
  if (run.status === "QUEUED") return "queued";
  if (run.status === "CANCELLED" || run.conclusion === "CANCELLED") return "cancelled";
  if (run.conclusion === "SUCCESS") return "success";
  return "failure";
}

function stripBranchPrefix(refName: string): string {
  return refName.replace(/^refs\/heads\//, "");
}

function eventVerb(triggerEvent: string): string {
  switch (triggerEvent.toLowerCase()) {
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
  if (run.status === "QUEUED") return "Queued";
  if (run.status === "IN_PROGRESS") return "Running";

  const endIso = run.completed_at;
  const startIso = run.started_at || run.created_at;
  if (!endIso || !startIso) {
    return run.status === "CANCELLED" ? "Cancelled" : "0s";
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
        <circle cx="8" cy="8" r="7" fill="currentColor" fillOpacity="0.16" stroke="currentColor" strokeWidth="1.5" />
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
        className="h-4 w-4 shrink-0 text-danger-fg"
      >
        <circle cx="8" cy="8" r="7" fill="currentColor" fillOpacity="0.16" stroke="currentColor" strokeWidth="1.5" />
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
        <circle cx="8" cy="8" r="7" fill="currentColor" fillOpacity="0.14" stroke="currentColor" strokeWidth="1.5" />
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
      <circle cx="8" cy="8" r="6.5" fill="currentColor" fillOpacity="0.14" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="8" cy="8" r="2.2" fill="currentColor" />
    </svg>
  );
}

function CalendarIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <rect x="2" y="3" width="12" height="11" rx="1.8" stroke="currentColor" strokeWidth="1.3" />
      <path d="M2 6.5H14M5.2 1.8V4M10.8 1.8V4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
    </svg>
  );
}

function ClockIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.3" />
      <path d="M8 4.8V8.2L10.4 9.6" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function MoreIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="currentColor" aria-hidden="true" className="h-4 w-4">
      <circle cx="3.5" cy="8" r="1.25" />
      <circle cx="8" cy="8" r="1.25" />
      <circle cx="12.5" cy="8" r="1.25" />
    </svg>
  );
}

type ActionsSidebarIconKind = "all" | "workflow";

function ActionsSidebarIcon({ kind }: { kind: ActionsSidebarIconKind }) {
  const cls = "h-4 w-4 shrink-0";
  switch (kind) {
    case "all":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="5.75" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M6.75 5.5L10.75 8L6.75 10.5V5.5Z"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "workflow":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <rect
            x="2"
            y="2.5"
            width="4.25"
            height="4.25"
            rx="1"
            stroke="currentColor"
            strokeWidth="1.3"
          />
          <rect
            x="9.75"
            y="2.5"
            width="4.25"
            height="4.25"
            rx="1"
            stroke="currentColor"
            strokeWidth="1.3"
          />
          <rect
            x="9.75"
            y="9.25"
            width="4.25"
            height="4.25"
            rx="1"
            stroke="currentColor"
            strokeWidth="1.3"
          />
          <path
            d="M6.25 4.625H9.75M4.125 6.75V11.375H9.75"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
  }
}

export function ActionsPage({
  repoId,
  selectedRunId: controlledRunId,
  onSelectRun,
  buildRunUrl,
  backLabel,
  emptyBackLabel,
  onBackFromRun,
}: ActionsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const [runs, setRuns] = useState<WorkflowRun[]>([]);
  const [internalSelectedRunId, setInternalSelectedRunId] = useState<string | null>(
    () => controlledRunId ?? null,
  );
  const isControlled = controlledRunId !== undefined && onSelectRun !== undefined;
  const activeRunId = isControlled ? controlledRunId : internalSelectedRunId;
  useDocumentTitle(activeRunId ? null : formatDocumentTitle(repoId, "Actions"));

  useEffect(() => {
    setInternalSelectedRunId(controlledRunId ?? null);
  }, [repoId, controlledRunId]);

  const selectRun = useCallback(
    (nextRunId: string | null) => {
      if (!isControlled) {
        setInternalSelectedRunId(nextRunId);
      }
      onSelectRun?.(nextRunId);
    },
    [isControlled, onSelectRun],
  );

  const handleRunLinkClick = useCallback(
    (e: ReactMouseEvent<HTMLAnchorElement>, runId: string) => {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
        return;
      }
      e.preventDefault();
      selectRun(runId);
    },
    [selectRun],
  );

  const [selectedWorkflow, setSelectedWorkflow] = useState<string>("ALL");
  const [searchQuery, setSearchQuery] = useState("");
  const [eventFilter, setEventFilter] = useState<string>("ALL");
  const [statusFilter, setStatusFilter] = useState<string>("ALL");
  const [branchFilter, setBranchFilter] = useState<string>("ALL");
  const [actorFilter, setActorFilter] = useState<string>("ALL");
  const [autoRefresh, setAutoRefresh] = useState(false);

  const [openMenuRunId, setOpenMenuRunId] = useState<string | null>(null);
  const menuContainerRef = useRef<HTMLDivElement | null>(null);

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
      const list = await client.listWorkflowRuns(repoId);
      setRuns(list);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load workflow runs");
    } finally {
      setLoading(false);
    }
  }, [client, repoId, session.authenticated]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  useEffect(() => {
    if (!autoRefresh || !session.authenticated || activeRunId) return;
    const id = window.setInterval(() => {
      void loadRuns();
    }, 30_000);
    return () => window.clearInterval(id);
  }, [activeRunId, autoRefresh, loadRuns, session.authenticated]);

  useEffect(() => {
    if (!openMenuRunId) return;
    const handlePointerDown = (e: MouseEvent) => {
      if (menuContainerRef.current && !menuContainerRef.current.contains(e.target as Node)) {
        setOpenMenuRunId(null);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpenMenuRunId(null);
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [openMenuRunId]);

  const workflowCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const r of runs) {
      const name = runWorkflowLabel(r);
      counts.set(name, (counts.get(name) ?? 0) + 1);
    }
    return Array.from(counts.entries());
  }, [runs]);

  const distinctOptions = useMemo(() => {
    const workflows = new Set<string>();
    const events = new Set<string>();
    const statuses = new Set<NormalizedStatus>();
    const branches = new Set<string>();
    const actors = new Set<string>();

    for (const r of runs) {
      workflows.add(runWorkflowLabel(r));
      if (r.trigger_event) events.add(r.trigger_event);
      statuses.add(normalizeRunStatus(r));
      const branch = stripBranchPrefix(r.ref_name);
      if (branch) branches.add(branch);
      actors.add(runActor(r));
    }

    return {
      workflows: Array.from(workflows).sort((a, b) => a.localeCompare(b)),
      events: Array.from(events).sort((a, b) => a.localeCompare(b)),
      statuses: Array.from(statuses),
      branches: Array.from(branches).sort((a, b) => a.localeCompare(b)),
      actors: Array.from(actors).sort((a, b) => a.localeCompare(b)),
    };
  }, [runs]);

  const filterOptions = useMemo(() => {
    const toOptions = (values: string[]): readonly SelectMenuOption<string>[] => [
      { value: "ALL", label: "All" },
      ...values.map((v) => ({ value: v, label: v })),
    ];

    return {
      workflows: toOptions(distinctOptions.workflows),
      events: toOptions(distinctOptions.events),
      statuses: [
        { value: "ALL", label: "All" },
        ...distinctOptions.statuses.map((st) => ({ value: st, label: STATUS_LABELS[st] })),
      ] as readonly SelectMenuOption<string>[],
      branches: toOptions(distinctOptions.branches),
      actors: toOptions(distinctOptions.actors),
    };
  }, [distinctOptions]);

  const filteredRuns = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return runs.filter((r) => {
      if (selectedWorkflow !== "ALL" && runWorkflowLabel(r) !== selectedWorkflow) {
        return false;
      }
      if (eventFilter !== "ALL" && r.trigger_event !== eventFilter) {
        return false;
      }
      if (statusFilter !== "ALL" && normalizeRunStatus(r) !== statusFilter) {
        return false;
      }
      if (branchFilter !== "ALL" && stripBranchPrefix(r.ref_name) !== branchFilter) {
        return false;
      }
      if (actorFilter !== "ALL" && runActor(r) !== actorFilter) {
        return false;
      }
      if (!q) return true;
      return (
        (r.commit_title ?? "").toLowerCase().includes(q) ||
        r.workflow_name.toLowerCase().includes(q) ||
        r.workflow_path.toLowerCase().includes(q) ||
        r.commit_oid.toLowerCase().includes(q) ||
        r.ref_name.toLowerCase().includes(q) ||
        (r.actor_name ?? "").toLowerCase().includes(q) ||
        (r.actor_id ?? "").toLowerCase().includes(q)
      );
    });
  }, [
    actorFilter,
    branchFilter,
    eventFilter,
    runs,
    searchQuery,
    selectedWorkflow,
    statusFilter,
  ]);

  const hasActiveFilters =
    selectedWorkflow !== "ALL" ||
    eventFilter !== "ALL" ||
    statusFilter !== "ALL" ||
    branchFilter !== "ALL" ||
    actorFilter !== "ALL" ||
    searchQuery.trim() !== "";

  const resetFilters = () => {
    setSelectedWorkflow("ALL");
    setEventFilter("ALL");
    setStatusFilter("ALL");
    setBranchFilter("ALL");
    setActorFilter("ALL");
    setSearchQuery("");
  };

  const handleDispatch = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const res = await client.createWorkflowRun({
        repo_id: repoId,
        workflow_path: workflowPath.trim(),
        workflow_name: workflowPath.split("/").pop()?.replace(/\.(cue|ya?ml)$/, "") || "CI",
        trigger_event: "workflow_dispatch",
        ref_name: refName.trim(),
        commit_oid: commitOid.trim(),
        tree_oid: treeOid.trim(),
        actor_id: session.user_id ?? "web-user",
        actor_name: session.username || undefined,
      });
      setRuns((prev) => [res.run, ...prev]);
      setShowDispatch(false);
      selectRun(res.run.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to trigger workflow");
    } finally {
      setBusy(false);
    }
  };

  const handleCancelRun = async (runId: string) => {
    setBusy(true);
    setError(null);
    setOpenMenuRunId(null);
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

  if (activeRunId) {
    return (
      <RunDetailView
        key={activeRunId}
        runId={activeRunId}
        repoId={repoId}
        backLabel={backLabel}
        emptyBackLabel={emptyBackLabel}
        onBack={() => {
          if (onBackFromRun) {
            onBackFromRun();
            return;
          }
          selectRun(null);
          void loadRuns();
        }}
      />
    );
  }

  return (
    <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)]">
      <aside aria-label="Workflow navigation" className="space-y-4">
        <div className="space-y-1">
          <button
            type="button"
            aria-current={selectedWorkflow === "ALL" ? "page" : undefined}
            onClick={() => setSelectedWorkflow("ALL")}
            className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left text-sm transition-colors ${
              selectedWorkflow === "ALL"
                ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
            }`}
          >
            <span className="flex min-w-0 items-center gap-2">
              <ActionsSidebarIcon kind="all" />
              <span className="truncate">All workflows</span>
            </span>
            <span className="shrink-0 font-mono text-xs text-text-muted">{runs.length}</span>
          </button>
        </div>

        <div className="space-y-1.5">
          <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
            Workflows
          </p>
          {workflowCounts.length === 0 ? (
            <p className="px-3 text-xs text-text-muted">No workflows yet</p>
          ) : (
            <ul className="space-y-0.5 text-sm">
              {workflowCounts.map(([name, count]) => (
                <li key={name}>
                  <button
                    type="button"
                    aria-current={selectedWorkflow === name ? "page" : undefined}
                    onClick={() => setSelectedWorkflow(name)}
                    className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left transition-colors ${
                      selectedWorkflow === name
                        ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                        : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <ActionsSidebarIcon kind="workflow" />
                      <span className="truncate">{name}</span>
                    </span>
                    <span className="shrink-0 font-mono text-xs text-text-muted">{count}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </aside>

      <div className="min-w-0 space-y-4">
        <header className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="min-w-0 font-display text-lg font-semibold text-text-primary">
            {selectedWorkflow === "ALL" ? "All workflows" : selectedWorkflow}
          </h2>
          <Button
            size="sm"
            variant="primary"
            onClick={() => setShowDispatch((prev) => !prev)}
          >
            Run workflow
          </Button>
        </header>

        <div>
          <input
            type="search"
            aria-label="Search runs"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder="Search runs by commit title, workflow, SHA, branch, or actor…"
            className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
          />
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
            className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3 py-2 text-xs text-danger-fg"
          >
            {error}
          </p>
        )}

        <section
          aria-label="Workflow runs"
          className="rounded-lg border border-border-subtle bg-surface"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5">
            <div className="flex flex-wrap items-center gap-3">
              <span className="text-xs font-semibold text-text-primary">
                {filteredRuns.length} workflow runs
              </span>
              <button
                type="button"
                role="switch"
                aria-checked={autoRefresh}
                onClick={() => setAutoRefresh((prev) => !prev)}
                className={`inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors ${
                  autoRefresh
                    ? "border-strata-teal/50 bg-strata-teal/15 text-strata-teal"
                    : "border-border-subtle bg-canvas text-text-muted hover:text-text-primary"
                }`}
              >
                <span
                  className={`h-1.5 w-1.5 rounded-full ${
                    autoRefresh ? "bg-strata-teal" : "bg-text-muted/60"
                  }`}
                />
                Auto-refresh: 30s
              </button>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <SelectMenu
                ariaLabel="Filter by workflow"
                prefix="Workflow"
                menuTitle="Filter by workflow"
                value={selectedWorkflow}
                options={filterOptions.workflows}
                onChange={setSelectedWorkflow}
              />

              <SelectMenu
                ariaLabel="Filter by event"
                prefix="Event"
                menuTitle="Filter by event"
                value={eventFilter}
                options={filterOptions.events}
                onChange={setEventFilter}
              />

              <SelectMenu
                ariaLabel="Filter by status"
                prefix="Status"
                menuTitle="Filter by status"
                value={statusFilter}
                options={filterOptions.statuses}
                onChange={setStatusFilter}
              />

              <SelectMenu
                ariaLabel="Filter by branch"
                prefix="Branch"
                menuTitle="Filter by branch"
                align="right"
                value={branchFilter}
                options={filterOptions.branches}
                onChange={setBranchFilter}
              />

              <SelectMenu
                ariaLabel="Filter by actor"
                prefix="Actor"
                menuTitle="Filter by actor"
                align="right"
                value={actorFilter}
                options={filterOptions.actors}
                onChange={setActorFilter}
              />
            </div>
          </div>

          {loading && runs.length === 0 ? (
            <p className="px-4 py-8 text-center text-xs text-text-muted">
              Loading workflow runs…
            </p>
          ) : filteredRuns.length === 0 ? (
            <div className="p-6">
              <EmptyState
                title={hasActiveFilters ? "No matching workflow runs" : "No workflow runs yet"}
                description={
                  hasActiveFilters
                    ? "Try adjusting or clearing your search and filter selections."
                    : "Push commits or trigger a manual workflow_dispatch run to inspect Temporal DAG jobs and live logs."
                }
                action={
                  hasActiveFilters ? (
                    <Button size="sm" variant="ghost" onClick={resetFilters}>
                      Clear filters
                    </Button>
                  ) : undefined
                }
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {filteredRuns.map((run) => {
                const wfLabel = runWorkflowLabel(run);
                const title = run.commit_title || wfLabel;
                const branch = stripBranchPrefix(run.ref_name);
                const actor = runActor(run);
                const isActive = run.status === "QUEUED" || run.status === "IN_PROGRESS";
                const isMenuOpen = openMenuRunId === run.id;

                return (
                  <li
                    key={run.id}
                    data-testid={`workflow-run-row-${run.id}`}
                    className="flex flex-wrap items-center gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40 sm:flex-nowrap"
                  >
                    <div className="flex min-w-0 flex-1 items-start gap-3">
                      <div className="mt-0.5 shrink-0">
                        <RunStatusIcon run={run} />
                      </div>
                      <div className="min-w-0 flex-1">
                        {buildRunUrl ? (
                          <a
                            href={buildRunUrl(run.id)}
                            onClick={(e) => handleRunLinkClick(e, run.id)}
                            className="block max-w-full cursor-pointer truncate text-left text-sm font-semibold text-text-primary hover:text-link"
                          >
                            <ConventionalTitle text={title} />
                          </a>
                        ) : (
                          <button
                            type="button"
                            onClick={() => selectRun(run.id)}
                            className="block max-w-full cursor-pointer truncate text-left text-sm font-semibold text-text-primary hover:text-link"
                          >
                            <ConventionalTitle text={title} />
                          </button>
                        )}
                        <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-text-muted">
                          <span>
                            {wfLabel}
                            {run.run_number ? ` #${run.run_number}` : ""}: Commit
                          </span>
                          {run.commit_oid && (
                            <CommitShaActions repoId={repoId} oid={run.commit_oid} />
                          )}
                          <span>
                            {eventVerb(run.trigger_event)} by {actor}
                          </span>
                        </div>
                      </div>
                    </div>

                    <div className="shrink-0">
                      <span className="inline-flex max-w-[180px] truncate rounded-md border border-link/30 bg-link/10 px-2 py-0.5 font-mono text-xs text-link">
                        {branch}
                      </span>
                    </div>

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

                    <div
                      className="relative shrink-0"
                      ref={isMenuOpen ? menuContainerRef : undefined}
                    >
                      <button
                        type="button"
                        aria-label={`More actions for run ${run.run_number || run.id}`}
                        aria-haspopup="menu"
                        aria-expanded={isMenuOpen}
                        onClick={() => setOpenMenuRunId(isMenuOpen ? null : run.id)}
                        className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
                      >
                        <MoreIcon />
                      </button>

                      {isMenuOpen && (
                        <div
                          role="menu"
                          className="absolute right-0 top-full z-20 mt-1 w-44 rounded-md border border-border-subtle bg-surface py-1 shadow-lg"
                        >
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => {
                              setOpenMenuRunId(null);
                              selectRun(run.id);
                            }}
                            className="block w-full cursor-pointer px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                          >
                            View run details
                          </button>
                          {isActive && (
                            <button
                              type="button"
                              role="menuitem"
                              disabled={busy}
                              onClick={() => void handleCancelRun(run.id)}
                              className="block w-full cursor-pointer px-3 py-1.5 text-left text-xs text-danger-fg hover:bg-surface-elevated disabled:opacity-50"
                            >
                              Cancel run
                            </button>
                          )}
                        </div>
                      )}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      </div>
    </div>
  );
}

export default ActionsPage;
