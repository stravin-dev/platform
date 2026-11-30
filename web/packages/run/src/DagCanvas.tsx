import { useMemo } from "react";
import { Badge, type WorkflowJob } from "@stravin/ui";
import { isExternalRunnerPool } from "./ansi";

export interface DagCanvasProps {
  jobs: WorkflowJob[];
  selectedJobId: string | null;
  onSelectJob: (jobId: string) => void;
  temporalWorkflowId?: string;
}

interface DagStage {
  depth: number;
  jobs: WorkflowJob[];
}

function computeTopologicalStages(jobs: WorkflowJob[]): DagStage[] {
  const byKey = new Map<string, WorkflowJob>();
  for (const job of jobs) {
    byKey.set(job.job_key, job);
  }

  const depthMap = new Map<string, number>();
  const visiting = new Set<string>();

  const getDepth = (jobKey: string): number => {
    const cached = depthMap.get(jobKey);
    if (cached !== undefined) return cached;
    if (visiting.has(jobKey)) return 0; // Guard against malformed cycles.
    visiting.add(jobKey);

    const job = byKey.get(jobKey);
    let maxParent = -1;
    for (const dep of job?.needs ?? []) {
      if (byKey.has(dep)) {
        maxParent = Math.max(maxParent, getDepth(dep));
      }
    }
    visiting.delete(jobKey);
    const depth = maxParent + 1;
    depthMap.set(jobKey, depth);
    return depth;
  };

  const buckets = new Map<number, WorkflowJob[]>();
  for (const job of jobs) {
    const d = getDepth(job.job_key);
    const list = buckets.get(d) ?? [];
    list.push(job);
    buckets.set(d, list);
  }

  return Array.from(buckets.entries())
    .sort(([a], [b]) => a - b)
    .map(([depth, stageJobs]) => ({ depth, jobs: stageJobs }));
}

function formatJobDuration(job: WorkflowJob): string {
  if (job.reused_from_tree_oid) return "0s";
  if (!job.started_at) return "–";
  const start = new Date(job.started_at).getTime();
  const end = job.completed_at ? new Date(job.completed_at).getTime() : Date.now();
  const secs = Math.max(0, Math.round((end - start) / 1000));
  if (secs < 60) return `${secs}s`;
  const mins = Math.floor(secs / 60);
  return `${mins}m ${String(secs % 60).padStart(2, "0")}s`;
}

function statusDotClass(job: WorkflowJob): string {
  if (job.reused_from_tree_oid || job.conclusion === "SUCCESS") return "bg-glacier-mint";
  if (
    job.conclusion === "FAILURE" ||
    job.conclusion === "INFRA_ERROR" ||
    job.conclusion === "EXTERNAL_INFRA_ERROR" ||
    job.conclusion === "TIMED_OUT"
  ) {
    return "bg-rivet-terracotta";
  }
  if (job.status === "IN_PROGRESS" || job.status === "LEASED") {
    return "bg-accent-index animate-pulse";
  }
  return "bg-text-muted/60";
}

export function DagCanvas({
  jobs,
  selectedJobId,
  onSelectJob,
  temporalWorkflowId,
}: DagCanvasProps) {
  const stages = useMemo(() => computeTopologicalStages(jobs), [jobs]);

  const edges = useMemo(() => {
    const coords = new Map<string, { col: number; row: number; job: WorkflowJob }>();
    stages.forEach((stage, col) => {
      stage.jobs.forEach((job, row) => {
        coords.set(job.job_key, { col, row, job });
      });
    });

    const out: {
      id: string;
      fromCol: number;
      fromRow: number;
      toCol: number;
      toRow: number;
      active: boolean;
      passed: boolean;
    }[] = [];

    for (const job of jobs) {
      const target = coords.get(job.job_key);
      if (!target) continue;
      for (const dep of job.needs ?? []) {
        const src = coords.get(dep);
        if (!src) continue;
        out.push({
          id: `${dep}->${job.job_key}`,
          fromCol: src.col,
          fromRow: src.row,
          toCol: target.col,
          toRow: target.row,
          active: job.id === selectedJobId || job.status === "IN_PROGRESS",
          passed: src.job.conclusion === "SUCCESS" || Boolean(src.job.reused_from_tree_oid),
        });
      }
    }
    return out;
  }, [jobs, selectedJobId, stages]);

  if (jobs.length === 0) {
    return (
      <div className="rounded-lg border border-border-subtle bg-surface p-4 text-xs text-text-muted">
        No jobs scheduled for this workflow run yet.
      </div>
    );
  }

  const colWidth = 256;
  const colGap = 56;
  const rowHeight = 96;
  const rowGap = 16;
  const maxRows = Math.max(...stages.map((s) => s.jobs.length), 1);
  const svgWidth = stages.length * colWidth + Math.max(0, stages.length - 1) * colGap;
  const svgHeight = maxRows * rowHeight + Math.max(0, maxRows - 1) * rowGap;

  return (
    <section
      aria-label="Temporal Workflow DAG"
      className="rounded-lg border border-border-subtle bg-surface"
    >
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-2.5 text-xs">
        <div className="flex items-center gap-2">
          <span className="font-display font-semibold text-text-primary">
            Temporal Workflow DAG
          </span>
          {temporalWorkflowId && (
            <span className="font-mono text-[11px] text-text-muted">
              {temporalWorkflowId}
            </span>
          )}
        </div>
        <span className="text-[11px] text-text-muted">
          Click any job node to inspect live streaming logs
        </span>
      </header>

      <div className="overflow-x-auto p-4">
        <div
          className="relative"
          style={{ minWidth: `${svgWidth}px`, minHeight: `${svgHeight}px` }}
        >
          {/* Dependency edges layer */}
          <svg
            aria-hidden="true"
            width={svgWidth}
            height={svgHeight}
            className="pointer-events-none absolute inset-0 hidden md:block"
          >
            {edges.map((edge) => {
              const x1 = edge.fromCol * (colWidth + colGap) + colWidth;
              const y1 = edge.fromRow * (rowHeight + rowGap) + rowHeight / 2;
              const x2 = edge.toCol * (colWidth + colGap);
              const y2 = edge.toRow * (rowHeight + rowGap) + rowHeight / 2;
              const midX = (x1 + x2) / 2;
              const stroke = edge.active
                ? "var(--color-accent-review)"
                : edge.passed
                  ? "var(--color-strata-teal)"
                  : "var(--color-border-subtle)";
              return (
                <path
                  key={edge.id}
                  d={`M ${x1} ${y1} C ${midX} ${y1}, ${midX} ${y2}, ${x2} ${y2}`}
                  fill="none"
                  stroke={stroke}
                  strokeWidth={2}
                  strokeDasharray={edge.active || !edge.passed ? "5 4" : undefined}
                />
              );
            })}
          </svg>

          {/* Topological stage columns */}
          <div className="relative flex flex-col gap-4 md:flex-row md:gap-14">
            {stages.map((stage) => (
              <div
                key={stage.depth}
                data-testid={`dag-stage-${stage.depth}`}
                className="flex flex-col gap-4 md:w-64 md:shrink-0"
              >
                {stage.jobs.map((job) => {
                  const selected = job.id === selectedJobId;
                  const external = isExternalRunnerPool(job.runner_pool);
                  return (
                    <button
                      key={job.id}
                      type="button"
                      data-testid={`dag-job-${job.job_key}`}
                      onClick={() => onSelectJob(job.id)}
                      aria-pressed={selected}
                      className={`flex h-24 w-full cursor-pointer flex-col justify-between rounded-lg border p-3 text-left transition-colors ${
                        selected
                          ? "border-accent-review/70 bg-surface-elevated ring-1 ring-accent-review/30"
                          : "border-border-subtle bg-canvas/75 hover:border-border-subtle hover:bg-surface-elevated"
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            aria-hidden="true"
                            className={`h-2 w-2 shrink-0 rounded-full ${statusDotClass(job)}`}
                          />
                          <span className="truncate font-mono text-xs font-semibold text-text-primary">
                            {job.name || job.job_key}
                          </span>
                        </div>
                        <span className="shrink-0 font-mono text-[11px] text-text-muted">
                          {formatJobDuration(job)}
                        </span>
                      </div>

                      <div className="flex flex-wrap items-center justify-between gap-1.5">
                        {job.reused_from_tree_oid ? (
                          <Badge variant="success">tree_oid reused</Badge>
                        ) : (
                          <Badge variant={external ? "review" : "core"}>
                            {external ? "External OIDC" : "Hosted"}
                          </Badge>
                        )}
                        <span className="truncate font-mono text-[10px] text-text-muted">
                          {job.region || job.runner_pool || "hosted-default"}
                        </span>
                      </div>
                    </button>
                  );
                })}
              </div>
            ))}
          </div>
        </div>
      </div>
    </section>
  );
}
