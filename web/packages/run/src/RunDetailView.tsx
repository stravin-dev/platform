import { useCallback, useEffect, useState } from "react";
import {
  Badge,
  Button,
  CommitShaActions,
  EmptyState,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type LogChunk,
  type RunArtifact,
  type WorkflowJob,
  type WorkflowRun,
} from "@stravin/ui";
import { DagCanvas } from "./DagCanvas";
import { LogViewer } from "./LogViewer";
import { ArtifactsPanel } from "./ArtifactsPanel";

export interface RunDetailViewProps {
  runId: string;
  repoId?: string;
  onBack: () => void;
  backLabel?: string;
  emptyBackLabel?: string;
  initialRun?: WorkflowRun;
  initialJobs?: WorkflowJob[];
  initialLogChunks?: LogChunk[];
  initialArtifacts?: RunArtifact[];
}

export function RunDetailView({
  runId,
  repoId,
  onBack,
  backLabel = "← Actions",
  emptyBackLabel = "← Back to Actions",
  initialRun,
  initialJobs,
  initialLogChunks,
  initialArtifacts,
}: RunDetailViewProps) {
  const { client } = useAuth();
  const [run, setRun] = useState<WorkflowRun | null>(initialRun ?? null);
  useDocumentTitle(
    formatDocumentTitle(
      run?.workflow_name?.trim() || run?.workflow_path?.trim() || null,
      `Run #${runId}`,
      repoId,
    ),
  );
  const [jobs, setJobs] = useState<WorkflowJob[]>(initialJobs ?? []);
  const [selectedJobId, setSelectedJobId] = useState<string | null>(
    initialJobs?.[0]?.id ?? null,
  );
  const [loading, setLoading] = useState(!initialRun);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadRun = useCallback(async () => {
    if (initialRun) return;
    setLoading(true);
    setError(null);
    try {
      const res = await client.getWorkflowRun(runId);
      setRun(res.run);
      const list = res.jobs ?? [];
      setJobs(list);
      setSelectedJobId((prev) => prev ?? list[0]?.id ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load workflow run");
    } finally {
      setLoading(false);
    }
  }, [client, initialRun, runId]);

  useEffect(() => {
    void loadRun();
  }, [loadRun]);

  const handleCancel = async () => {
    if (!run) return;
    setBusy(true);
    setError(null);
    try {
      const res = await client.cancelWorkflowRun(run.id);
      setRun(res.run);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to cancel run");
    } finally {
      setBusy(false);
    }
  };

  if (loading) {
    return <p className="text-sm text-text-muted">Loading workflow run…</p>;
  }

  if (!run) {
    return (
      <EmptyState
        title="Workflow run not found"
        description={error ?? "Unable to load this workflow run."}
        action={<Button onClick={onBack}>{emptyBackLabel}</Button>}
      />
    );
  }

  const reusedCount = jobs.filter((j) => j.reused_from_tree_oid).length;
  const completedCount = jobs.filter((j) => j.status === "COMPLETED").length;
  const selectedJob = jobs.find((j) => j.id === selectedJobId) ?? jobs[0] ?? null;
  const isActive = run.status === "QUEUED" || run.status === "IN_PROGRESS";

  return (
    <div className="w-full space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3 border-b border-border-subtle pb-4">
        <div className="min-w-0 space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="ghost" onClick={onBack}>
              {backLabel}
            </Button>
            <Badge
              variant={
                run.conclusion === "SUCCESS"
                  ? "success"
                  : run.conclusion === "FAILURE"
                    ? "danger"
                    : isActive
                      ? "warning"
                      : "neutral"
              }
            >
              {run.status === "IN_PROGRESS"
                ? `Running · ${completedCount}/${jobs.length} jobs`
                : run.conclusion || run.status}
            </Badge>
            {reusedCount > 0 && (
              <Badge variant="success">
                {reusedCount} {reusedCount === 1 ? "job" : "jobs"} reused via tree_oid
              </Badge>
            )}
          </div>
          <h1 className="font-display text-lg font-semibold text-text-primary">
            {run.workflow_name || run.workflow_path}{" "}
            <span className="font-mono text-sm font-normal text-text-muted">
              {run.id.slice(0, 12)}
            </span>
          </h1>
          <div className="flex flex-wrap items-center gap-1.5 font-mono text-xs text-text-muted">
            <span>
              Triggered by {run.actor_id || "system"} on {run.trigger_event} ·{" "}
              <span className="text-link">{run.ref_name}</span>
            </span>
            {run.commit_oid && (
              <>
                <span>·</span>
                <CommitShaActions
                  repoId={repoId ?? run.repo_id}
                  oid={run.commit_oid}
                />
              </>
            )}
          </div>
        </div>

        <div className="flex items-center gap-2">
          {isActive && (
            <Button size="sm" variant="danger" disabled={busy} onClick={handleCancel}>
              Cancel run
            </Button>
          )}
        </div>
      </div>

      {error && (
        <p
          role="alert"
          className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
        >
          {error}
        </p>
      )}

      <DagCanvas
        jobs={jobs}
        selectedJobId={selectedJob?.id ?? null}
        onSelectJob={setSelectedJobId}
        temporalWorkflowId={run.temporal_workflow_id}
      />

      {selectedJob && (
        <LogViewer job={selectedJob} initialChunks={initialLogChunks} />
      )}

      <ArtifactsPanel runId={run.id} initialArtifacts={initialArtifacts} />
    </div>
  );
}
