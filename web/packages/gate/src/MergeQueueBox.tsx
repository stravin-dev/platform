import { useCallback, useEffect, useState } from "react";
import {
  Badge,
  Button,
  Panel,
  useAuth,
  type BranchPolicy,
  type MergeQueueEntry,
  type QueueStatus,
  type StackMergeMode,
} from "@stravin/ui";

export interface MergeQueueBoxProps {
  repoId: string;
  pullRequestId: string;
  prNumber: number;
  targetBranch: string;
  headCommitOid: string;
  treeOid?: string;
  approvals: number;
  isOpenLike: boolean;
  isStacked?: boolean;
  stackId?: string;
  stackCount?: number;
  mergeMode?: StackMergeMode;
  needsRebase?: boolean;
  initialPolicy?: BranchPolicy | null;
  initialQueue?: QueueStatus | null;
}

export function MergeQueueBox({
  repoId,
  pullRequestId,
  prNumber,
  targetBranch,
  headCommitOid,
  treeOid,
  approvals,
  isOpenLike,
  isStacked = false,
  stackId,
  stackCount = 1,
  mergeMode = "FULL_STACK_ATOMIC",
  needsRebase = false,
  initialPolicy,
  initialQueue,
}: MergeQueueBoxProps) {
  const { session, client } = useAuth();
  const [policy, setPolicy] = useState<BranchPolicy | null>(initialPolicy ?? null);
  const [queueEntry, setQueueEntry] = useState<MergeQueueEntry | null>(() => {
    return (
      initialQueue?.entries.find(
        (e) =>
          e.pull_request_id === pullRequestId &&
          (e.state === "QUEUED" || e.state === "TESTING"),
      ) ?? null
    );
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const loadGateState = useCallback(async () => {
    if (initialPolicy !== undefined || initialQueue !== undefined) return;
    if (!session.authenticated) return;
    try {
      const [pol, q] = await Promise.all([
        client.getBranchPolicy(repoId, targetBranch).catch(() => null),
        client.getQueue(repoId, targetBranch).catch(() => null),
      ]);
      setPolicy(pol);
      const found =
        q?.entries.find(
          (e) =>
            e.pull_request_id === pullRequestId &&
            (e.state === "QUEUED" || e.state === "TESTING"),
        ) ?? null;
      setQueueEntry(found);
    } catch {
      // Gate service optional in degraded local dev.
    }
  }, [client, initialPolicy, initialQueue, pullRequestId, repoId, session.authenticated, targetBranch]);

  useEffect(() => {
    void loadGateState();
  }, [loadGateState]);

  const handleEnqueue = async () => {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const entry = await client.enqueuePR({
        repo_id: repoId,
        target_branch: targetBranch,
        pull_request_id: pullRequestId,
        head_commit_oid: headCommitOid,
        tree_oid: treeOid,
        stack_id: stackId,
        stack_merge_mode: mergeMode,
        enqueued_by: session.user_id ?? "web-user",
      });
      setQueueEntry(entry);
      setNotice(`Enqueued PR #${prNumber} at position #${entry.position}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to enqueue in Merge Queue");
    } finally {
      setBusy(false);
    }
  };

  const handleEvict = async () => {
    if (!queueEntry) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await client.evictQueueEntry(queueEntry.id, "USER_DEQUEUED");
      setQueueEntry(null);
      setNotice(`Removed PR #${prNumber} from Merge Queue.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to dequeue PR");
    } finally {
      setBusy(false);
    }
  };

  const requiredApprovals = policy?.required_approvals ?? 0;
  const approvalsMet = approvals >= requiredApprovals;

  return (
    <Panel
      title="Stravin Gate"
      actions={
        queueEntry ? (
          <Badge variant="success">Queued #{queueEntry.position}</Badge>
        ) : (
          <Badge variant="gate">{targetBranch}</Badge>
        )
      }
    >
      <div className="space-y-3 text-xs">
        {policy ? (
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-text-muted">Approvals</span>
              <Badge variant={approvalsMet ? "success" : "warning"}>
                {approvals}/{requiredApprovals}
              </Badge>
            </div>

            {policy.require_signed_commits && (
              <div className="flex items-center justify-between">
                <span className="text-text-muted">Signed commits</span>
                <Badge variant="core">Required</Badge>
              </div>
            )}

            {policy.required_checks.length > 0 && (
              <div className="space-y-1">
                <p className="text-[11px] font-medium text-text-muted">
                  Required Checks (app_id-bound)
                </p>
                <ul className="space-y-1">
                  {policy.required_checks.map((chk) => (
                    <li
                      key={`${chk.app_id}:${chk.check_name}`}
                      className="flex items-center justify-between gap-2 rounded border border-border-subtle bg-basalt-950/60 px-2 py-1 font-mono text-[11px]"
                    >
                      <span className="truncate text-text-primary">{chk.check_name}</span>
                      <span className="shrink-0 text-text-muted">{chk.app_id}</span>
                    </li>
                  ))}
                </ul>
              </div>
            )}

            {policy.allow_tree_oid_reuse && (
              <p className="font-mono text-[11px] text-glacier-mint">
                ✓ tree_oid verdict reuse enabled
              </p>
            )}
          </div>
        ) : (
          <p className="text-text-muted">
            No branch protection policy configured for <span className="font-mono">{targetBranch}</span>.
          </p>
        )}

        {error && (
          <p role="alert" className="text-rivet-terracotta">
            {error}
          </p>
        )}
        {notice && (
          <p role="status" className="text-glacier-mint">
            {notice}
          </p>
        )}

        {isOpenLike && (
          <div className="flex flex-col gap-2 pt-1">
            {queueEntry ? (
              <Button size="sm" variant="danger" disabled={busy} onClick={() => void handleEvict()}>
                Dequeue (#{queueEntry.position})
              </Button>
            ) : (
              <Button
                size="sm"
                variant="primary"
                disabled={busy || needsRebase}
                onClick={() => void handleEnqueue()}
              >
                {isStacked && mergeMode === "FULL_STACK_ATOMIC"
                  ? `Enqueue Full Stack (${stackCount} PRs)`
                  : "Enqueue in Merge Queue"}
              </Button>
            )}
          </div>
        )}
      </div>
    </Panel>
  );
}
