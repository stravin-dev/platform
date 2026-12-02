import { useCallback, useEffect, useState } from "react";
import {
  Badge,
  Button,
  CommitShaActions,
  EmptyState,
  Panel,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type BatchState,
  type MergeQueueEntry,
  type QueuePriority,
  type QueueStatus,
} from "@stravin/ui";

export interface MergeQueuePageProps {
  repoId: string;
  initialBranch?: string;
  initialQueue?: QueueStatus;
}

const PRIORITY_BADGE: Record<QueuePriority, "danger" | "warning" | "gate" | "neutral"> = {
  emergency: "danger",
  high: "warning",
  normal: "gate",
  low: "neutral",
};

const BATCH_BADGE: Record<BatchState, "run" | "success" | "danger" | "neutral"> = {
  BUILDING: "run",
  PASSED: "success",
  FAILED: "danger",
  CANCELLED: "neutral",
};

export function MergeQueuePage({
  repoId,
  initialBranch = "main",
  initialQueue,
}: MergeQueuePageProps) {
  const { session, client, openAuthModal } = useAuth();
  useDocumentTitle(formatDocumentTitle(repoId, "Merge Queue"));
  const [branch, setBranch] = useState(initialBranch);
  const [queue, setQueue] = useState<QueueStatus | null>(initialQueue ?? null);
  const [loading, setLoading] = useState(!initialQueue);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadQueue = useCallback(async () => {
    if (!session.authenticated || initialQueue) return;
    setLoading(true);
    setError(null);
    try {
      setQueue(await client.getQueue(repoId, branch));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load merge queue");
    } finally {
      setLoading(false);
    }
  }, [branch, client, initialQueue, repoId, session.authenticated]);

  useEffect(() => {
    void loadQueue();
  }, [loadQueue]);

  const handleEvict = async (entry: MergeQueueEntry) => {
    setBusy(true);
    setError(null);
    try {
      await client.evictQueueEntry(entry.id, "USER_DEQUEUED");
      setQueue((prev) =>
        prev
          ? { ...prev, entries: prev.entries.filter((e) => e.id !== entry.id) }
          : prev,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to evict queue entry");
    } finally {
      setBusy(false);
    }
  };

  const handleResume = async () => {
    setBusy(true);
    setError(null);
    try {
      await client.resumeQueue(repoId, branch);
      setQueue((prev) => (prev ? { ...prev, paused: false, pause_reason: "" } : prev));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to resume queue");
    } finally {
      setBusy(false);
    }
  };

  if (!session.authenticated) {
    return (
      <EmptyState
        title="Sign in to view Stravin Gate Merge Queue"
        description="Authenticate via stravin-auth to inspect serialized merge queues, speculative batches, and tree_oid verdict inheritance."
        action={
          <Button variant="primary" onClick={() => openAuthModal("signin")}>
            Sign in
          </Button>
        }
      />
    );
  }

  const entries = queue?.entries ?? [];
  const batches = queue?.active_batches ?? [];

  return (
    <div className="w-full space-y-5">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle pb-3">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="font-display text-lg font-semibold text-text-primary">
              Merge Queue
            </h1>
            <Badge variant="gate">Stravin Gate</Badge>
            {queue?.paused && <Badge variant="warning">Paused</Badge>}
          </div>
          <p className="mt-0.5 text-xs text-text-muted">
            Serialized Temporal merge queue with speculative batch builds and tree_oid verdict reuse.
          </p>
        </div>

        <div className="flex items-center gap-2">
          <label className="flex items-center gap-1.5 text-xs text-text-muted">
            <span>Target branch</span>
            <input
              aria-label="Target branch"
              value={branch}
              onChange={(e) => setBranch(e.target.value)}
              className="box-border h-8 w-32 rounded-md border border-border-subtle bg-canvas px-2.5 py-0 font-mono text-xs text-link outline-none focus:border-link"
            />
          </label>
          <Button size="sm" variant="ghost" disabled={loading} onClick={() => void loadQueue()}>
            Refresh
          </Button>
          {queue?.paused && (
            <Button size="sm" variant="primary" disabled={busy} onClick={() => void handleResume()}>
              Resume Queue
            </Button>
          )}
        </div>
      </header>

      {queue?.paused && queue.pause_reason && (
        <div
          role="status"
          className="rounded-md border border-accent-index/40 bg-accent-index/10 px-3 py-2 text-xs text-accent-index"
        >
          Queue paused: {queue.pause_reason}
        </div>
      )}

      {error && (
        <p
          role="alert"
          className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
        >
          {error}
        </p>
      )}

      {/* Speculative Batch Grouping Cards */}
      <section aria-label="Speculative Batches" className="space-y-3">
        <div className="flex items-center justify-between">
          <h2 className="font-display text-sm font-semibold text-text-primary">
            Speculative Batches
          </h2>
          <Badge variant="gate">{batches.length} active</Badge>
        </div>

        {batches.length === 0 ? (
          <div className="rounded-lg border border-border-subtle bg-surface p-4 text-xs text-text-muted">
            No active speculative batches for <span className="font-mono text-link">{branch}</span>.
          </div>
        ) : (
          <div className="grid gap-4 md:grid-cols-2">
            {batches.map((batch) => {
              const reused = batch.reused_checks ?? [];
              const scheduled = batch.scheduled_checks ?? [];
              return (
                <article
                  key={batch.id}
                  data-testid={`speculative-batch-${batch.id}`}
                  className="rounded-lg border border-border-subtle bg-surface p-4 text-xs space-y-3"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <span className="font-mono font-semibold text-text-primary">
                        {batch.id}
                      </span>
                      <Badge variant={BATCH_BADGE[batch.state] ?? "neutral"}>
                        {batch.state}
                      </Badge>
                    </div>
                    <span className="font-mono text-[11px] text-text-muted">
                      {(batch.queue_entry_ids ?? []).length} queued PRs
                    </span>
                  </div>

                  <div className="space-y-1 font-mono text-[11px] text-text-muted">
                    <p>
                      Ref: <span className="text-link">{batch.speculative_ref}</span>
                    </p>
                    <p>
                      tree_oid:{" "}
                      <span className="text-text-primary">
                        {batch.speculative_tree_oid.slice(0, 12)}
                      </span>{" "}
                      · policy {batch.policy_version}
                    </p>
                  </div>

                  <div className="flex flex-wrap gap-1.5">
                    {reused.map((check) => (
                      <Badge key={`reused-${check}`} variant="success">
                        tree_oid reused: {check}
                      </Badge>
                    ))}
                    {scheduled.map((check) => (
                      <Badge key={`sched-${check}`} variant="run">
                        running: {check}
                      </Badge>
                    ))}
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      {/* FIFO / Priority Queue Entries */}
      <Panel
        title="Queued Pull Requests"
        description="Ordered by priority lane (emergency > high > normal > low) then FIFO position."
        actions={<Badge variant="neutral">{entries.length} entries</Badge>}
      >
        {loading ? (
          <p className="text-xs text-text-muted">Loading merge queue…</p>
        ) : entries.length === 0 ? (
          <EmptyState
            title="Merge queue is empty"
            description={`Enqueue an approved pull request targeting ${branch} to start speculative validation.`}
          />
        ) : (
          <ul className="divide-y divide-border-subtle">
            {entries.map((entry) => (
              <li
                key={entry.id}
                data-testid={`queue-entry-${entry.id}`}
                className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0 text-xs"
              >
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono font-semibold text-link">
                      #{entry.position}
                    </span>
                    <span className="font-mono font-semibold text-text-primary">
                      {entry.pull_request_id}
                    </span>
                    <Badge variant={PRIORITY_BADGE[entry.priority] ?? "gate"}>
                      {entry.priority || "normal"}
                    </Badge>
                    <Badge
                      variant={
                        entry.state === "TESTING"
                          ? "run"
                          : entry.state === "MERGED"
                            ? "success"
                            : entry.state === "EVICTED"
                              ? "danger"
                              : "neutral"
                      }
                    >
                      {entry.state}
                    </Badge>
                    {entry.stack_merge_mode && (
                      <Badge variant="review">{entry.stack_merge_mode}</Badge>
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-text-muted">
                    <span>commit</span>
                    <CommitShaActions repoId={repoId} oid={entry.head_commit_oid} />
                    {entry.tree_oid && <span>· tree_oid {entry.tree_oid.slice(0, 8)}</span>}
                    {entry.speculative_batch_id && (
                      <span>· batch {entry.speculative_batch_id}</span>
                    )}
                  </div>
                </div>

                {(entry.state === "QUEUED" || entry.state === "TESTING") && (
                  <Button
                    size="sm"
                    variant="danger"
                    disabled={busy}
                    onClick={() => void handleEvict(entry)}
                  >
                    Evict
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </Panel>
    </div>
  );
}

export default MergeQueuePage;
