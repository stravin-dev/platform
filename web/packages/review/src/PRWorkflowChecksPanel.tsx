import { useEffect, useState } from "react";
import {
  Badge,
  Button,
  Panel,
  type LogChunk,
  type WorkflowJob,
  type WorkflowRun,
} from "@stravin/ui";
import {
  buildRepoActionRunPath,
  buildRepoActionsPath,
  formatCheckDuration,
  workflowCheckBadge,
} from "./prChecks";
import { formatRelativeTime } from "./prTimeline";

export interface PRWorkflowChecksPanelProps {
  repoId: string;
  runs: WorkflowRun[];
  jobsByRunId: Record<string, WorkflowJob[]>;
  getJobLogStreamUrl?: (jobId: string) => string;
}

interface JobLogPreviewProps {
  streamUrl: string;
}

function JobLogPreview({ streamUrl }: JobLogPreviewProps) {
  const [chunks, setChunks] = useState<LogChunk[]>([]);
  const [status, setStatus] = useState<"connecting" | "live" | "eof" | "error">("connecting");

  useEffect(() => {
    setChunks([]);
    setStatus("connecting");

    if (typeof EventSource === "undefined") {
      setStatus("eof");
      return;
    }

    const es = new EventSource(streamUrl, { withCredentials: true });
    const onOpen = () => setStatus("live");
    const onLog = (evt: MessageEvent) => {
      try {
        const parsed = JSON.parse(String(evt.data)) as LogChunk;
        setStatus("live");
        setChunks((prev) => [...prev, parsed]);
      } catch {
        // Ignore malformed SSE frame.
      }
    };
    const onEof = () => {
      setStatus("eof");
      es.close();
    };
    const onError = () => {
      setStatus((prev) => (prev === "eof" ? "eof" : "error"));
    };

    es.addEventListener("open", onOpen);
    es.addEventListener("log", onLog as EventListener);
    es.addEventListener("eof", onEof);
    es.addEventListener("error", onError);

    return () => {
      es.close();
    };
  }, [streamUrl]);

  return (
    <div
      data-testid="job-log-preview"
      className="mt-2 overflow-hidden rounded-md border border-border-subtle bg-canvas"
    >
      <div className="flex items-center justify-between border-b border-border-subtle px-2.5 py-1.5 text-[11px] text-text-muted">
        <span>
          {status === "live"
            ? "Live log stream"
            : status === "error"
              ? "Log stream unavailable"
              : status === "connecting"
                ? "Connecting to log stream…"
                : "Log preview"}
        </span>
        <a
          href={streamUrl}
          target="_blank"
          rel="noopener noreferrer"
          className="font-mono text-link hover:underline"
        >
          Raw logs
        </a>
      </div>
      <div className="max-h-48 overflow-auto p-2.5 font-mono text-[11px] text-text-primary">
        {chunks.length === 0 ? (
          <p className="text-text-muted">
            {status === "connecting"
              ? "Waiting for log output…"
              : "No log lines received yet."}
          </p>
        ) : (
          chunks.map((c) => (
            <div key={`${c.step_id}-${c.sequence}`} className="whitespace-pre-wrap break-all">
              {c.data}
            </div>
          ))
        )}
      </div>
    </div>
  );
}

export function PRWorkflowChecksPanel({
  repoId,
  runs,
  jobsByRunId,
  getJobLogStreamUrl,
}: PRWorkflowChecksPanelProps) {
  const [expandedJobId, setExpandedJobId] = useState<string | null>(null);
  const actionsPath = buildRepoActionsPath(repoId);

  return (
    <Panel
      title="Workflow Checks"
      description="Stravin Actions runs for this pull request"
      actions={
        <a
          href={actionsPath}
          className="text-xs font-medium text-link hover:underline"
        >
          View Actions →
        </a>
      }
    >
      {runs.length === 0 ? (
        <p className="text-xs text-text-muted">
          No workflow checks have run for this branch yet. Add a workflow in{" "}
          <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px] text-text-primary">
            .stravin/workflows/
          </code>{" "}
          to run checks on push.
        </p>
      ) : (
        <ul className="divide-y divide-border-subtle">
          {runs.map((run) => {
            const badge = workflowCheckBadge(run.status, run.conclusion);
            const runJobs = jobsByRunId[run.id] ?? [];
            const ts = run.completed_at || run.started_at || run.created_at;
            const duration = formatCheckDuration(run.started_at, run.completed_at);
            const title = run.workflow_name || run.workflow_path || "Workflow";
            const showPathSubtitle =
              Boolean(run.workflow_path) && run.workflow_path !== title;
            const runPath = buildRepoActionRunPath(repoId, run.id);

            return (
              <li
                key={run.id}
                data-testid="pr-workflow-run"
                className="space-y-2.5 py-3 first:pt-0 last:pb-0"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <a
                        href={runPath}
                        className="font-display text-sm font-semibold text-text-primary transition-colors hover:text-link hover:underline"
                      >
                        {title}
                      </a>
                      <Badge variant={badge.variant}>{badge.label}</Badge>
                      {showPathSubtitle && (
                        <span className="truncate font-mono text-[11px] text-text-muted">
                          {run.workflow_path}
                        </span>
                      )}
                    </div>
                    <p className="font-mono text-xs text-text-muted">
                      {run.trigger_event || "push"} ·{" "}
                      <span className="text-link">{run.ref_name}</span>
                      {run.commit_oid ? ` · ${run.commit_oid.slice(0, 7)}` : ""}
                      {duration ? ` · ${duration}` : ""}
                      {ts ? (
                        <>
                          {" · "}
                          <time dateTime={ts} title={ts}>
                            {formatRelativeTime(ts)}
                          </time>
                        </>
                      ) : null}
                    </p>
                  </div>

                  <a
                    href={runPath}
                    className="shrink-0 rounded-md border border-border-subtle bg-surface px-2.5 py-1 text-xs font-medium text-link transition-colors hover:bg-surface-elevated"
                  >
                    Details
                  </a>
                </div>

                {runJobs.length > 0 && (
                  <ul className="space-y-1.5 rounded-md border border-border-subtle bg-surface-elevated/30 p-2.5">
                    {runJobs.map((job) => {
                      const jobBadge = workflowCheckBadge(job.status, job.conclusion);
                      const jobDuration = formatCheckDuration(
                        job.started_at,
                        job.completed_at,
                      );
                      const isExpanded = expandedJobId === job.id;
                      const streamUrl = getJobLogStreamUrl
                        ? getJobLogStreamUrl(job.id)
                        : null;

                      return (
                        <li key={job.id} className="text-xs">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex min-w-0 flex-wrap items-center gap-2">
                              <span className="font-mono font-medium text-text-primary">
                                {job.name || job.job_key}
                              </span>
                              <Badge variant={jobBadge.variant}>{jobBadge.label}</Badge>
                              {job.reused_from_tree_oid && (
                                <Badge variant="success">reused</Badge>
                              )}
                              {jobDuration && (
                                <span className="font-mono text-[11px] text-text-muted">
                                  {jobDuration}
                                </span>
                              )}
                            </div>

                            {streamUrl && (
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() =>
                                  setExpandedJobId((prev) =>
                                    prev === job.id ? null : job.id,
                                  )
                                }
                              >
                                {isExpanded ? "Hide logs" : "Logs"}
                              </Button>
                            )}
                          </div>

                          {isExpanded && streamUrl && (
                            <JobLogPreview streamUrl={streamUrl} />
                          )}
                        </li>
                      );
                    })}
                  </ul>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </Panel>
  );
}
