import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type FormEvent,
} from "react";
import {
  AlertBanner,
  ApiError,
  Avatar,
  Badge,
  Button,
  CommitShaActions,
  ConventionalTitle,
  CopyButton,
  EmptyState,
  MarkdownContent,
  MergeCommitIcon,
  Panel,
  ResponsiveDrawer,
  UnderlineTabs,
  VerifiedBadge,
  buildCodePath,
  formatDocumentTitle,
  isMergeCommit,
  resolveCommitDisplayMessage,
  shortenRefName,
  useAuth,
  useDocumentTitle,
  type CommitSignature,
  type InlineComment,
  type PullRequest,
  type PullRequestDiffOptions,
  type ReviewItem,
  type RulesetEvaluationOutcome,
  type StackMergeMode,
  type VerifiedCommit,
  type WorkflowJob,
  type WorkflowRun,
} from "@stravin/ui";
import { MarkdownCommentBox, type MarkdownCommentBoxHandle } from "./MarkdownCommentBox";
import { StandardCommentCard } from "./StandardCommentCard";
import { StackStrip } from "./StackStrip";
import { PRStatusSummaryCard } from "./PRStatusSummaryCard";
import type { BypassSubmitPayload } from "./PRBypassModal";
import { PRSidebar } from "./PRSidebar";
import { PRWorkflowChecksPanel } from "./PRWorkflowChecksPanel";
import {
  CommitContextBanner,
  CommitScopeSelector,
  buildPRCommitDiffUrl,
  resolveRangeBaseOid,
  splitRepoSlug,
  type PRDiffScope,
} from "./PRCommitScopeControls";
import { matchWorkflowRunsForPR } from "./prChecks";
import { SymbolHoverPopover } from "@stravin/index-client";
import {
  defaultDiffRendererRegistry,
  toDiffFileDescriptor,
  type CommentAnchor,
  type DiffFileDescriptor,
  type DiffRenderer,
  type DiffRendererProps,
} from "./diff/registry";
import {
  DEFAULT_PR_ACTIVITY_FILTER_STATE,
  PRActivityFilters,
  filterAndSortOverviewActivity,
  hasActiveActivityFilters,
  type PRActivityFilterState,
} from "./PRActivityFilters";
import {
  buildOverviewActivity,
  commitAuthorAvatarUrl,
  commitTimestamp,
  formatRelativeTime,
  groupCommitsByDate,
  resolveDisplayUsername,
  userAvatarUrl,
} from "./prTimeline";
import { PRActivityIcon, resolveReviewIconKind } from "./PRActivityIcons";
import { PRFilesTreeSidebar } from "./PRFilesTreeSidebar";
import { diffFileAnchorId } from "./prFilesTree";

export type PRDetailTab = "overview" | "commits" | "checks" | "files";

const rendererComponentCache = new Map<
  string,
  ComponentType<DiffRendererProps>
>();

function getLazyRendererComponent(
  renderer: DiffRenderer,
): ComponentType<DiffRendererProps> {
  const cached = rendererComponentCache.get(renderer.id);
  if (cached) return cached;
  const LazyComp = lazy(renderer.load);
  rendererComponentCache.set(renderer.id, LazyComp);
  return LazyComp;
}

function groupThreads(comments: InlineComment[]): Map<string, InlineComment[]> {
  const map = new Map<string, InlineComment[]>();
  for (const c of comments) {
    const list = map.get(c.thread_id) ?? [];
    list.push(c);
    map.set(c.thread_id, list);
  }
  return map;
}

function formatResolvedBannerText(comment?: InlineComment): string {
  const resolver = resolveDisplayUsername(
    comment?.resolved_by_username,
    comment?.resolved_by,
    "",
  );
  return resolver
    ? `This conversation was marked as resolved by ${resolver}`
    : "Marked as resolved";
}

interface ResolvedConversationBannerProps {
  threadId: string;
  label?: string;
  comment?: InlineComment;
  expanded: boolean;
  onToggleExpand: () => void;
}

function ResolvedConversationBanner({
  threadId,
  label,
  comment,
  expanded,
  onToggleExpand,
}: ResolvedConversationBannerProps) {
  return (
    <div
      data-testid={`resolved-conversation-banner-${threadId}`}
      className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle bg-surface-elevated/40 px-3 py-2 text-xs text-text-muted"
    >
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {label && <span className="font-mono text-text-secondary">{label}</span>}
        <span className="truncate">{formatResolvedBannerText(comment)}</span>
      </div>
      <Button
        size="sm"
        variant="ghost"
        aria-expanded={expanded}
        onClick={onToggleExpand}
      >
        {expanded ? "Hide resolved" : "Show resolved"}
      </Button>
    </div>
  );
}

type DiffStatBlockKind = "addition" | "deletion" | "neutral";

function computeDiffStatBlocks(
  additions: number,
  deletions: number,
): DiffStatBlockKind[] {
  const total = additions + deletions;
  let green = 0;
  let red = 0;
  if (total > 0 && total < 5) {
    green = additions;
    red = deletions;
  } else if (total >= 5) {
    green = Math.floor((additions / total) * 5);
    red = Math.floor((deletions / total) * 5);
  }
  const neutral = Math.max(0, 5 - green - red);
  return [
    ...Array<DiffStatBlockKind>(green).fill("addition"),
    ...Array<DiffStatBlockKind>(red).fill("deletion"),
    ...Array<DiffStatBlockKind>(neutral).fill("neutral"),
  ];
}

function sumDiffTotals(files: readonly DiffFileDescriptor[]): {
  additions: number;
  deletions: number;
} {
  let additions = 0;
  let deletions = 0;
  for (const f of files) {
    additions += f.additions ?? 0;
    deletions += f.deletions ?? 0;
  }
  return { additions, deletions };
}

interface SourceBranchPillProps {
  branch: string;
  href: string;
}

function PencilIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M11.25 2.25a1.77 1.77 0 0 1 2.5 2.5L5.5 13l-3.25.75L3 10.5l8.25-8.25Z" />
      <path d="m9.75 3.75 2.5 2.5" />
    </svg>
  );
}

function PullRequestClosedIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      className="h-3.5 w-3.5 shrink-0 text-status-danger"
    >
      <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <path
        d="M4.5 5.25V10.75M11.5 7.75V10.75M9.75 2.5L13.25 6M13.25 2.5L9.75 6"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
      />
    </svg>
  );
}

function PullRequestReopenIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      className="h-3.5 w-3.5 shrink-0 text-status-success"
    >
      <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <path
        d="M4.5 5.25V10.75M11.5 10.75V6.25C11.5 4.75 10.25 3.5 8.75 3.5H7.5M9.25 2L7.5 3.5L9.25 5"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function SourceBranchPill({ branch, href }: SourceBranchPillProps) {
  return (
    <span className="inline-flex items-center overflow-hidden rounded-md border border-strata-teal/35 bg-strata-teal/15 font-mono text-xs text-link">
      <a
        href={href}
        className="inline-flex items-center px-2 py-0.5 transition-colors hover:bg-strata-teal/25 hover:underline"
      >
        {shortenRefName(branch)}
      </a>
      <CopyButton
        value={branch}
        iconOnly
        ariaLabel="Copy source branch name"
        className="border-l border-strata-teal/35 px-1.5 py-0.5 text-link hover:bg-strata-teal/25"
      />
    </span>
  );
}

export interface PRDetailViewProps {
  repoId: string;
  prId: string;
  onBack: () => void;
  onSelectPr: (prId: string) => void;
  activeTab?: PRDetailTab;
  onTabChange?: (tab: PRDetailTab) => void;
  buildTabUrl?: (tab: PRDetailTab) => string;
  selectedCommitSha?: string | null;
  onSelectCommitSha?: (sha: string | null) => void;
  buildCommitDiffUrl?: (sha: string) => string;
}

export function PRDetailView({
  repoId,
  prId,
  onBack,
  onSelectPr,
  activeTab,
  onTabChange,
  buildTabUrl,
  selectedCommitSha,
  onSelectCommitSha,
  buildCommitDiffUrl,
}: PRDetailViewProps) {
  const { session, client } = useAuth();
  const [pr, setPr] = useState<PullRequest | null>(null);
  useDocumentTitle(
    pr?.title?.trim()
      ? formatDocumentTitle(pr.title, `#${pr.number || prId}`, repoId)
      : formatDocumentTitle(`PR #${prId}`, repoId),
  );
  const [stackMembers, setStackMembers] = useState<PullRequest[]>([]);
  const [files, setFiles] = useState<DiffFileDescriptor[]>([]);
  const [fullDiffTotals, setFullDiffTotals] = useState<{
    additions: number;
    deletions: number;
  } | null>(null);
  const [commits, setCommits] = useState<VerifiedCommit[]>([]);
  const [reviews, setReviews] = useState<ReviewItem[]>([]);
  const [comments, setComments] = useState<InlineComment[]>([]);
  const [, setSignature] = useState<CommitSignature | null>(null);
  const [workflowRuns, setWorkflowRuns] = useState<WorkflowRun[]>([]);
  const [runJobsById, setRunJobsById] = useState<Record<string, WorkflowJob[]>>({});

  const [internalTab, setInternalTab] = useState<PRDetailTab>(
    activeTab ?? (selectedCommitSha ? "files" : "overview"),
  );
  const tab = activeTab ?? internalTab;
  const selectTab = useCallback(
    (nextTab: PRDetailTab) => {
      if (activeTab === undefined) {
        setInternalTab(nextTab);
      }
      onTabChange?.(nextTab);
    },
    [activeTab, onTabChange],
  );
  const [diffScope, setDiffScope] = useState<PRDiffScope>(() =>
    selectedCommitSha ? { kind: "commit", oid: selectedCommitSha } : { kind: "all" },
  );
  const [diffLoading, setDiffLoading] = useState(false);
  const [viewMode, setViewMode] = useState<"split" | "unified">(() =>
    typeof window !== "undefined" && window.innerWidth < 1024 ? "unified" : "split",
  );
  const [selectedFile, setSelectedFile] = useState<string | null>(null);
  const [viewedFiles, setViewedFiles] = useState<Set<string>>(new Set());

  const handleSelectFile = useCallback((filePath: string | null) => {
    setSelectedFile(filePath);
    if (!filePath || typeof document === "undefined") return;
    const anchorId = diffFileAnchorId(filePath);
    const scrollToTarget = () => {
      const target = document.getElementById(anchorId);
      if (target && typeof target.scrollIntoView === "function") {
        target.scrollIntoView({ behavior: "smooth", block: "nearest" });
      }
    };
    if (typeof window !== "undefined" && typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(scrollToTarget);
    } else {
      scrollToTarget();
    }
  }, []);
  const [mergeMode, setMergeMode] = useState<StackMergeMode>("FULL_STACK_ATOMIC");
  const [deleteSourceBranch, setDeleteSourceBranch] = useState(false);
  const [metaDrawerOpen, setMetaDrawerOpen] = useState(false);

  const [activeAnchor, setActiveAnchor] = useState<CommentAnchor | null>(null);
  const [symbolLookup, setSymbolLookup] = useState<{
    path: string;
    symbol: string;
    line?: number;
  } | null>(null);
  const [symbolDraft, setSymbolDraft] = useState<Record<string, string>>({});
  const [commentBody, setCommentBody] = useState("");
  const [replyDrafts, setReplyDrafts] = useState<Record<string, string>>({});
  const [expandedResolvedThreads, setExpandedResolvedThreads] = useState<Set<string>>(
    () => new Set(),
  );
  const [activityFilters, setActivityFilters] = useState<PRActivityFilterState>(
    DEFAULT_PR_ACTIVITY_FILTER_STATE,
  );

  const [editingTitle, setEditingTitle] = useState(false);
  const [titleDraft, setTitleDraft] = useState("");
  const [savingTitle, setSavingTitle] = useState(false);
  const [titleError, setTitleError] = useState<string | null>(null);
  const titleInputRef = useRef<HTMLInputElement | null>(null);

  const [editingDescription, setEditingDescription] = useState(false);
  const [descriptionError, setDescriptionError] = useState<string | null>(null);
  const commentComposerRef = useRef<MarkdownCommentBoxHandle | null>(null);

  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [policyEvaluation, setPolicyEvaluation] = useState<RulesetEvaluationOutcome | null>(null);
  const [gateUnavailable, setGateUnavailable] = useState(false);

  const evaluateGateForPR = useCallback(
    async (targetPr: PullRequest) => {
      if (targetPr.state !== "OPEN" && targetPr.state !== "DRAFT") {
        setPolicyEvaluation(null);
        setGateUnavailable(false);
        return;
      }
      if (typeof client.evaluatePRPolicies !== "function") {
        setPolicyEvaluation(null);
        setGateUnavailable(false);
        return;
      }
      const rawTarget = (targetPr.target_branch || "").trim();
      const targetRef = rawTarget.startsWith("refs/") ? rawTarget : `refs/heads/${rawTarget}`;
      try {
        const outcome = await client.evaluatePRPolicies({
          repo_id: repoId,
          pr_id: targetPr.id,
          target_ref: targetRef,
          base_oid: targetPr.base_commit_oid,
          head_oid: targetPr.head_commit_oid,
          review_state_rev: targetPr.review_state_rev ?? 0,
        });
        setPolicyEvaluation(outcome);
        setGateUnavailable(false);
      } catch (err) {
        if (err instanceof ApiError) {
          if (err.status >= 500) {
            setPolicyEvaluation(null);
            setGateUnavailable(true);
            return;
          }
          setPolicyEvaluation(null);
          setGateUnavailable(false);
          return;
        }
        if (err instanceof Error && err.name === "AbortError") {
          return;
        }
        setPolicyEvaluation(null);
        setGateUnavailable(true);
      }
    },
    [client, repoId],
  );

  const loadAll = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [detail, commitsRes, reviewList, commentList, allRuns] = await Promise.all([
        client.getPullRequest(repoId, prId),
        (typeof client.listPullRequestCommits === "function"
          ? client.listPullRequestCommits(repoId, prId)
          : Promise.resolve({ ref: "", total_commits: 0, commits: [], has_more: false })
        ).catch(() => ({ ref: "", total_commits: 0, commits: [], has_more: false })),
        client.listReviews(repoId, prId).catch(() => []),
        client.listComments(repoId, prId).catch(() => []),
        (typeof client.listWorkflowRuns === "function"
          ? client.listWorkflowRuns(repoId)
          : Promise.resolve([] as WorkflowRun[])
        ).catch(() => [] as WorkflowRun[]),
      ]);
      setPr(detail.pull_request);
      setStackMembers(detail.stack_members ?? []);
      setMergeMode(detail.pull_request.stack_merge_mode || "FULL_STACK_ATOMIC");
      const prCommits = commitsRes.commits ?? [];
      setCommits(prCommits);
      setReviews(reviewList);
      setComments(commentList);

      const matchedRuns = matchWorkflowRunsForPR(
        allRuns,
        detail.pull_request,
        prCommits.map((c) => c.oid),
      );
      setWorkflowRuns(matchedRuns);
      if (matchedRuns.length > 0 && typeof client.getWorkflowRun === "function") {
        void Promise.all(
          matchedRuns.slice(0, 10).map(async (run) => {
            try {
              const res = await client.getWorkflowRun(run.id);
              return [run.id, res.jobs ?? []] as const;
            } catch {
              return [run.id, [] as WorkflowJob[]] as const;
            }
          }),
        ).then((entries) => {
          setRunJobsById(Object.fromEntries(entries));
        });
      } else {
        setRunJobsById({});
      }

      if (detail.pull_request.head_commit_oid) {
        client
          .getCommitSignature(repoId, detail.pull_request.head_commit_oid)
          .then(setSignature)
          .catch(() => setSignature(null));
      } else {
        setSignature(null);
      }

      void evaluateGateForPR(detail.pull_request);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load pull request");
    } finally {
      setLoading(false);
    }
  }, [client, evaluateGateForPR, prId, repoId]);

  useEffect(() => {
    if (activeTab === undefined) {
      setInternalTab(selectedCommitSha ? "files" : "overview");
    }
    setDeleteSourceBranch(false);
    setSelectedFile(null);
    setEditingTitle(false);
    setTitleError(null);
    setEditingDescription(false);
    setDescriptionError(null);
    setExpandedResolvedThreads(new Set());
    setActivityFilters(DEFAULT_PR_ACTIVITY_FILTER_STATE);
  }, [activeTab, repoId, prId, selectedCommitSha]);

  useEffect(() => {
    if (selectedCommitSha) {
      setDiffScope({ kind: "commit", oid: selectedCommitSha });
    } else if (selectedCommitSha === null) {
      setDiffScope((prev) => (prev.kind === "commit" ? { kind: "all" } : prev));
    }
  }, [selectedCommitSha]);

  useEffect(() => {
    if (selectedCommitSha === undefined) {
      setDiffScope({ kind: "all" });
    }
  }, [repoId, prId, selectedCommitSha]);

  const refreshWorkflowRuns = useCallback(async () => {
    if (!pr || typeof client.listWorkflowRuns !== "function") return;
    try {
      const allRuns = await client.listWorkflowRuns(repoId);
      const matchedRuns = matchWorkflowRunsForPR(
        allRuns,
        pr,
        commits.map((c) => c.oid),
      );
      setWorkflowRuns(matchedRuns);
    } catch {
      // Keep existing runs on transient refresh failure.
    }
  }, [client, commits, pr, repoId]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const diffQueryOptions = useMemo<PullRequestDiffOptions | undefined>(() => {
    if (diffScope.kind === "commit") {
      return { commit: diffScope.oid };
    }
    if (diffScope.kind === "range") {
      const baseOid = resolveRangeBaseOid(commits, diffScope.startOid, pr?.base_commit_oid ?? "");
      if (baseOid && diffScope.endOid) {
        return { baseOid, headOid: diffScope.endOid };
      }
    }
    return undefined;
  }, [commits, diffScope, pr?.base_commit_oid]);

  useEffect(() => {
    setFullDiffTotals(null);
  }, [repoId, prId]);

  useEffect(() => {
    let cancelled = false;
    setDiffLoading(true);
    void client
      .getPullRequestDiff(repoId, prId, diffQueryOptions)
      .catch(() => ({ base_oid: "", head_oid: "", files: [] }))
      .then((diffRes) => {
        if (cancelled) return;
        const mappedFiles = (diffRes.files ?? []).map(toDiffFileDescriptor);
        setFiles(mappedFiles);
        if (diffQueryOptions === undefined) {
          setFullDiffTotals(sumDiffTotals(mappedFiles));
        }
      })
      .finally(() => {
        if (!cancelled) {
          setDiffLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [client, repoId, prId, diffQueryOptions]);

  const headerDiffTotals = useMemo(
    () => fullDiffTotals ?? sumDiffTotals(files),
    [fullDiffTotals, files],
  );
  const headerDiffBlocks = useMemo(
    () => computeDiffStatBlocks(headerDiffTotals.additions, headerDiffTotals.deletions),
    [headerDiffTotals],
  );
  const parsedRepo = useMemo(() => splitRepoSlug(repoId), [repoId]);

  const resolveCommitDiffUrl = useCallback(
    (sha: string) => {
      if (buildCommitDiffUrl) return buildCommitDiffUrl(sha);
      return buildPRCommitDiffUrl(repoId, prId, sha);
    },
    [buildCommitDiffUrl, prId, repoId],
  );

  const applyDiffScope = useCallback(
    (nextScope: PRDiffScope) => {
      setDiffScope(nextScope);
      setSelectedFile(null);
      if (nextScope.kind === "commit") {
        if (onSelectCommitSha) {
          onSelectCommitSha(nextScope.oid);
        } else {
          selectTab("files");
        }
        return;
      }
      if (selectedCommitSha && onSelectCommitSha) {
        onSelectCommitSha(null);
      }
    },
    [onSelectCommitSha, selectTab, selectedCommitSha],
  );

  const inlineComments = useMemo(
    () => comments.filter((c) => Boolean(c.file_path?.trim())),
    [comments],
  );

  const conversationComments = useMemo(
    () => comments.filter((c) => !c.file_path?.trim()),
    [comments],
  );

  const threadsByFile = useMemo(() => {
    const byFile = new Map<string, Map<string, InlineComment[]>>();
    for (const c of inlineComments) {
      const fileThreads = byFile.get(c.file_path) ?? new Map<string, InlineComment[]>();
      const list = fileThreads.get(c.thread_id) ?? [];
      list.push(c);
      fileThreads.set(c.thread_id, list);
      byFile.set(c.file_path, fileThreads);
    }
    return byFile;
  }, [inlineComments]);

  const allThreads = useMemo(() => groupThreads(inlineComments), [inlineComments]);

  const overviewActivity = useMemo(
    () =>
      pr
        ? buildOverviewActivity({
            pr,
            commits,
            reviews,
            threads: allThreads,
            conversationComments,
          })
        : [],
    [pr, commits, reviews, allThreads, conversationComments],
  );

  const filteredOverviewActivity = useMemo(
    () =>
      filterAndSortOverviewActivity(overviewActivity, activityFilters, {
        userId: session.user_id,
        username: session.username,
      }),
    [overviewActivity, activityFilters, session.user_id, session.username],
  );
  const activityFiltersActive = hasActiveActivityFilters(activityFilters);

  const commitDateGroups = useMemo(() => groupCommitsByDate(commits), [commits]);

  const handleSubmitInlineComment = useCallback(
    async (anchor: CommentAnchor, body: string) => {
      const trimmed = body.trim();
      if (!trimmed || !pr) return;
      setBusy(true);
      setError(null);
      try {
        const created = await client.createComment(repoId, pr.id, {
          author_id: session.user_id ?? "anonymous",
          file_path: anchor.filePath,
          line_number: anchor.kind === "line" ? (anchor.endLine ?? anchor.line) : 0,
          commit_oid: pr.head_commit_oid,
          body: trimmed,
        });
        setComments((prev) => [...prev, created]);
        setCommentBody("");
        setActiveAnchor(null);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to post comment");
        throw err;
      } finally {
        setBusy(false);
      }
    },
    [client, pr, repoId, session.user_id],
  );

  const handleCreateComment = async (event: FormEvent) => {
    event.preventDefault();
    if (!activeAnchor || !commentBody.trim() || !pr) return;
    try {
      await handleSubmitInlineComment(activeAnchor, commentBody);
    } catch {
      // Error state already set by handleSubmitInlineComment.
    }
  };

  const handleReplyThread = async (threadId: string, filePath: string, lineNumber: number) => {
    const body = (replyDrafts[threadId] ?? "").trim();
    if (!body || !pr) return;
    setBusy(true);
    setError(null);
    try {
      const created = await client.createComment(repoId, pr.id, {
        thread_id: threadId,
        author_id: session.user_id ?? "anonymous",
        file_path: filePath,
        line_number: lineNumber,
        commit_oid: pr.head_commit_oid,
        body,
      });
      setComments((prev) => [...prev, created]);
      setReplyDrafts((prev) => ({ ...prev, [threadId]: "" }));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to reply to thread");
    } finally {
      setBusy(false);
    }
  };

  const toggleResolvedThreadExpanded = (threadId: string) => {
    setExpandedResolvedThreads((prev) => {
      const next = new Set(prev);
      if (next.has(threadId)) next.delete(threadId);
      else next.add(threadId);
      return next;
    });
  };

  const handleToggleThread = async (threadId: string, currentlyResolved: boolean) => {
    if (!pr) return;
    setBusy(true);
    setError(null);
    try {
      const res = currentlyResolved
        ? await client.unresolveThread(repoId, pr.id, threadId)
        : await client.resolveThread(repoId, pr.id, threadId);
      const nextResolved = !currentlyResolved;
      setComments((prev) =>
        prev.map((c) => {
          const key = c.thread_id || c.id;
          if (key !== threadId) return c;
          if (nextResolved) {
            return {
              ...c,
              resolved: true,
              resolved_by: res?.resolved_by ?? session.user_id,
              resolved_by_username: res?.resolved_by_username ?? session.username,
              resolved_at: res?.resolved_at ?? new Date().toISOString(),
            };
          }
          return {
            ...c,
            resolved: false,
            resolved_by: undefined,
            resolved_by_username: undefined,
            resolved_at: undefined,
          };
        }),
      );
      setExpandedResolvedThreads((prev) => {
        if (!prev.has(threadId)) return prev;
        const next = new Set(prev);
        next.delete(threadId);
        return next;
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update thread state");
    } finally {
      setBusy(false);
    }
  };

  const handleCreateConversationComment = async (body: string) => {
    if (!pr) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const created = await client.createComment(repoId, pr.id, {
        author_id: session.user_id ?? "anonymous",
        body,
      });
      setComments((prev) => [...prev, created]);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to post comment");
      throw err;
    } finally {
      setBusy(false);
    }
  };

  const handleTransitionPullRequest = async (
    action: "close" | "reopen",
    commentText: string,
    clearComment: () => void,
  ) => {
    if (!pr || busy) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    const actorId = session.user_id ?? "anonymous";
    try {
      if (commentText) {
        const created = await client.createComment(repoId, pr.id, {
          author_id: actorId,
          body: commentText,
        });
        setComments((prev) => [...prev, created]);
        clearComment();
      }
      const updated =
        action === "close"
          ? await client.closePullRequest(repoId, pr.id, { actor_id: actorId })
          : await client.reopenPullRequest(repoId, pr.id, { actor_id: actorId });
      const fallbackState = action === "close" ? "CLOSED" : "OPEN";
      const nextPr: PullRequest = {
        ...pr,
        ...updated,
        state: updated?.state ?? fallbackState,
      };
      setPr(nextPr);
      setStackMembers((prev) =>
        prev.map((member) => (member.id === nextPr.id ? { ...member, state: nextPr.state } : member)),
      );
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : action === "close"
            ? "Failed to close pull request"
            : "Failed to reopen pull request",
      );
    } finally {
      setBusy(false);
    }
  };

  const handleUpdateConversationComment = async (
    commentId: string,
    input: { body?: string; hidden_reason?: string },
  ) => {
    if (!pr) return;
    setError(null);
    setNotice(null);
    const updated = await client.updatePRComment(repoId, pr.id, commentId, input);
    setComments((prev) => prev.map((c) => (c.id === commentId ? updated : c)));
  };

  const handleDeleteConversationComment = async (commentId: string) => {
    if (!pr) return;
    setError(null);
    setNotice(null);
    await client.deletePRComment(repoId, pr.id, commentId);
    setComments((prev) => prev.filter((c) => c.id !== commentId));
  };

  const handleQuoteConversationComment = (quotedMarkdown: string) => {
    commentComposerRef.current?.appendText(quotedMarkdown);
  };

  const handleStartTitleEdit = () => {
    if (!pr) return;
    setTitleDraft(pr.title);
    setTitleError(null);
    setEditingTitle(true);
  };

  const handleCancelTitleEdit = () => {
    setEditingTitle(false);
    setTitleError(null);
    setTitleDraft(pr?.title ?? "");
  };

  const handleSaveTitle = async (event: FormEvent) => {
    event.preventDefault();
    if (!pr || savingTitle) return;
    const trimmed = titleDraft.trim();
    if (!trimmed) return;
    setSavingTitle(true);
    setTitleError(null);
    try {
      const updated = await client.updatePullRequest(repoId, pr.id, {
        title: trimmed,
      });
      const nextPr: PullRequest = {
        ...pr,
        ...updated,
        title: updated?.title ?? trimmed,
      };
      setPr(nextPr);
      setStackMembers((prev) =>
        prev.map((member) => (member.id === nextPr.id ? { ...member, title: nextPr.title } : member)),
      );
      setEditingTitle(false);
    } catch (err) {
      setTitleError(err instanceof Error ? err.message : "Failed to update pull request title");
    } finally {
      setSavingTitle(false);
    }
  };

  const handleStartDescriptionEdit = () => {
    if (!pr) return;
    setDescriptionError(null);
    setEditingDescription(true);
  };

  const handleCancelDescriptionEdit = () => {
    setEditingDescription(false);
    setDescriptionError(null);
  };

  const handleSaveDescription = async (nextDescription: string) => {
    if (!pr) return;
    setDescriptionError(null);
    try {
      const updated = await client.updatePullRequest(repoId, pr.id, {
        description: nextDescription,
      });
      const nextPr: PullRequest = {
        ...pr,
        ...updated,
        description: updated?.description ?? nextDescription,
      };
      setPr(nextPr);
      setEditingDescription(false);
    } catch (err) {
      setDescriptionError(
        err instanceof Error ? err.message : "Failed to update pull request description",
      );
      throw err;
    }
  };

  const handleMerge = async (modeOverride?: StackMergeMode) => {
    if (!pr) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const shouldDeleteSource =
        pr.state === "OPEN" &&
        Boolean(pr.source_branch) &&
        pr.source_branch !== pr.target_branch &&
        deleteSourceBranch;
      const isStackedPr = stackMembers.length > 1;
      const useGateDirectMerge =
        !isStackedPr &&
        !shouldDeleteSource &&
        Boolean(policyEvaluation && (policyEvaluation.rulesets?.length ?? 0) > 0) &&
        typeof client.executeGateMerge === "function";

      if (useGateDirectMerge && policyEvaluation) {
        const rawTarget = (pr.target_branch || "").trim();
        const targetRef = rawTarget.startsWith("refs/") ? rawTarget : `refs/heads/${rawTarget}`;
        const idemKey = `web-merge-${pr.id}-${pr.head_commit_oid.slice(0, 12)}`;
        const gateRes = await client.executeGateMerge(
          {
            repo_id: repoId,
            pr_id: pr.id,
            target_ref: targetRef,
            head_oid: pr.head_commit_oid,
            evaluated_policy_digest: policyEvaluation.evaluated_policy_digest,
            idempotency_key: idemKey,
          },
          { idempotencyKey: idemKey },
        );
        setNotice(
          `Merged PR #${pr.number} via Stravin Gate (${gateRes.merged_commit_oid.slice(0, 7)}).`,
        );
      } else {
        const res = await client.mergePullRequest(repoId, pr.id, {
          merge_mode: modeOverride ?? mergeMode,
          actor_id: session.user_id ?? "anonymous",
          ...(shouldDeleteSource ? { delete_source_branch: true } : {}),
        });
        setNotice(
          `Merged ${res.merged_prs.length} PR(s) via ${res.merge_mode}${
            res.retargeted_prs?.length ? ` · retargeted ${res.retargeted_prs.length} child PR(s)` : ""
          }.`,
        );
      }
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to merge pull request");
    } finally {
      setBusy(false);
    }
  };

  const handleBypassSubmit = async (payload: BypassSubmitPayload) => {
    if (!pr) return;
    setError(null);
    setNotice(null);
    const rawTarget = (pr.target_branch || "").trim();
    const targetRef = rawTarget.startsWith("refs/") ? rawTarget : `refs/heads/${rawTarget}`;

    if (payload.action === "enqueue") {
      const entry = await client.enqueuePR({
        repo_id: repoId,
        target_branch: rawTarget,
        target_ref: targetRef,
        pull_request_id: pr.id,
        head_commit_oid: pr.head_commit_oid,
        stack_merge_mode: mergeMode,
        enqueued_by: session.user_id ?? "web-user",
        bypass_rule_ids: payload.bypassRuleIds,
        acknowledged_rule_ids: payload.acknowledgedRuleIds,
        bypass_reason: payload.bypassReason,
        evaluated_policy_digest: payload.evaluatedPolicyDigest,
      });
      setNotice(
        `Bypassed ${payload.bypassRuleIds.length} rule(s) and added PR #${pr.number} to Merge Queue (#${entry.position}).`,
      );
      await loadAll();
      return;
    }

    const idemKey = `web-bypass-${pr.id}-${pr.head_commit_oid.slice(0, 12)}-${payload.evaluatedPolicyDigest.slice(0, 12)}`;
    const gateRes = await client.executeGateMerge(
      {
        repo_id: repoId,
        pr_id: pr.id,
        target_ref: targetRef,
        head_oid: pr.head_commit_oid,
        evaluated_policy_digest: payload.evaluatedPolicyDigest,
        bypass_rule_ids: payload.bypassRuleIds,
        acknowledged_rule_ids: payload.acknowledgedRuleIds,
        bypass_reason: payload.bypassReason,
        idempotency_key: idemKey,
      },
      { idempotencyKey: idemKey },
    );
    setNotice(
      `Bypassed ${payload.bypassRuleIds.length} rule(s) and merged PR #${pr.number} via Stravin Gate (${gateRes.merged_commit_oid.slice(0, 7)}).`,
    );
    await loadAll();
  };

  if (loading) {
    return <p className="text-sm text-text-muted">Loading pull request…</p>;
  }

  if (!pr) {
    return (
      <EmptyState
        title="Pull request not found"
        description={error ?? "Unable to load this pull request."}
        action={<Button onClick={onBack}>Back to Pull Requests</Button>}
      />
    );
  }

  const tenantId = session.tenant_id ?? pr.tenant_id ?? "default";
  const blobUrl = (oid: string) => client.blobUrl(tenantId, repoId, oid);
  const visibleFiles = selectedFile ? files.filter((f) => f.path === selectedFile) : files;
  const approvals = reviews.filter((r) => r.decision === "APPROVED").length;
  const isStacked = stackMembers.length > 1;
  const isOpenLike = pr.state === "OPEN" || pr.state === "DRAFT";

  const prAuthor = resolveDisplayUsername(pr.author_username, pr.author_id);

  const rightRailContent = (
    <PRSidebar
      client={client}
      repoId={repoId}
      pr={pr}
      session={session}
      reviews={reviews}
      onPullRequestUpdated={(updated) => setPr(updated)}
    />
  );

  return (
    <div className="w-full space-y-4 pb-16 md:pb-4">
      <div className="flex flex-wrap items-start justify-between gap-3 border-b border-border-subtle pb-4">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="ghost" onClick={onBack}>
              ← Pull Requests
            </Button>
            <Badge
              variant={
                pr.state === "MERGED"
                  ? "success"
                  : pr.state === "OPEN"
                    ? "review"
                    : "neutral"
              }
            >
              {pr.state}
            </Badge>
          </div>
          {editingTitle ? (
            <form
              onSubmit={handleSaveTitle}
              data-testid="pr-title-edit-form"
              className="mt-4 space-y-2"
            >
              <div className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <input
                  ref={titleInputRef}
                  type="text"
                  value={titleDraft}
                  disabled={savingTitle}
                  autoFocus
                  aria-label="Pull request title"
                  onChange={(e) => setTitleDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Escape" && !savingTitle) {
                      e.preventDefault();
                      handleCancelTitleEdit();
                    }
                  }}
                  className="h-9 min-w-0 flex-1 rounded-md border border-link bg-canvas px-3 text-sm font-medium text-text-primary outline-none ring-2 ring-link/30 focus:border-link focus:ring-2 focus:ring-link/40 disabled:opacity-60"
                />
                <div className="flex shrink-0 items-center gap-2">
                  <button
                    type="button"
                    disabled={savingTitle}
                    onClick={handleCancelTitleEdit}
                    className="inline-flex h-9 cursor-pointer items-center justify-center rounded-md border border-border-subtle bg-surface-elevated/60 px-3 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    Cancel
                  </button>
                  <button
                    type="submit"
                    disabled={savingTitle || titleDraft.trim().length === 0}
                    className="inline-flex h-9 cursor-pointer items-center justify-center gap-1.5 rounded-md bg-status-success-emphasis px-3 text-xs font-semibold text-white transition-colors hover:bg-status-success disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <span>{savingTitle ? "Saving…" : "Save"}</span>
                    <kbd
                      aria-hidden="true"
                      className="inline-flex h-4 min-w-4 items-center justify-center rounded border border-white/25 bg-white/10 px-1 font-sans text-[10px] leading-none text-white/90"
                    >
                      ↵
                    </kbd>
                  </button>
                </div>
              </div>
              {titleError && <AlertBanner variant="error">{titleError}</AlertBanner>}
            </form>
          ) : (
            <h1 className="mt-5 flex flex-wrap items-center gap-2 font-display text-xl font-semibold text-text-primary">
              <span>
                <ConventionalTitle text={pr.title} />{" "}
                <span className="font-mono text-base font-normal text-text-muted">
                  #{pr.number}
                </span>
              </span>
              <button
                type="button"
                onClick={handleStartTitleEdit}
                aria-label="Edit pull request title"
                title="Edit title"
                className="inline-flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
              >
                <PencilIcon />
              </button>
            </h1>
          )}
          <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-text-muted">
            <span className="inline-flex items-center gap-1.5">
              <Avatar
                kind="user"
                src={userAvatarUrl(prAuthor)}
                name={prAuthor}
                size="xs"
              />
              <span className="font-mono font-medium text-text-primary">{prAuthor}</span>
            </span>
            <span>·</span>
            <a
              href={
                parsedRepo
                  ? buildCodePath(parsedRepo.org, parsedRepo.repo, "tree", pr.target_branch)
                  : `#tree-${encodeURIComponent(shortenRefName(pr.target_branch))}`
              }
              className="inline-flex items-center rounded-md border border-strata-teal/35 bg-strata-teal/15 px-2 py-0.5 font-mono text-xs text-link transition-colors hover:bg-strata-teal/25 hover:underline"
            >
              {shortenRefName(pr.target_branch)}
            </a>
            <span aria-hidden="true">←</span>
            <SourceBranchPill
              branch={pr.source_branch}
              href={
                parsedRepo
                  ? buildCodePath(parsedRepo.org, parsedRepo.repo, "tree", pr.source_branch)
                  : `#tree-${encodeURIComponent(shortenRefName(pr.source_branch))}`
              }
            />
            <span
              data-testid="pr-header-diffstat"
              title={`${headerDiffTotals.additions} additions, ${headerDiffTotals.deletions} deletions`}
              className="inline-flex items-center gap-1.5 font-mono text-xs font-medium"
            >
              <span className="text-glacier-mint">+{headerDiffTotals.additions}</span>
              <span className="text-rivet-terracotta">-{headerDiffTotals.deletions}</span>
              <span
                aria-hidden="true"
                data-testid="pr-header-diffstat-bar"
                className="inline-flex items-center gap-0.5"
              >
                {headerDiffBlocks.map((kind, index) => (
                  <span
                    key={index}
                    data-diffstat-block={kind}
                    className={`inline-block h-2 w-2 rounded-[2px] ${
                      kind === "addition"
                        ? "bg-glacier-mint"
                        : kind === "deletion"
                          ? "bg-rivet-terracotta"
                          : "border border-border-subtle bg-surface-elevated/60"
                    }`}
                  />
                ))}
              </span>
            </span>
          </div>
        </div>

        <div className="flex items-center gap-2 lg:hidden">
          <Button size="sm" variant="ghost" onClick={() => setMetaDrawerOpen(true)}>
            Review &amp; Merge ({approvals})
          </Button>
        </div>
      </div>

      <StackStrip
        currentPr={pr}
        members={stackMembers}
        mergeMode={mergeMode}
        onSelectPr={onSelectPr}
        onMergeModeChange={setMergeMode}
      />

      {error && <AlertBanner variant="error">{error}</AlertBanner>}
      {notice && <AlertBanner variant="success">{notice}</AlertBanner>}

      <UnderlineTabs
        ariaLabel="Pull request sections"
        activeId={tab}
        accentClass="border-accent-review"
        asLinks={Boolean(buildTabUrl)}
        onSelect={selectTab}
        items={(
          [
            ["overview", "Overview"],
            ["commits", `Commits (${commits.length})`],
            ["checks", workflowRuns.length > 0 ? `Checks (${workflowRuns.length})` : "Checks"],
            ["files", `Files Changed (${files.length})`],
          ] as const
        ).map(([id, label]) => ({
          id,
          label,
          href: buildTabUrl?.(id),
        }))}
      />

      <ResponsiveDrawer
        open={metaDrawerOpen}
        onClose={() => setMetaDrawerOpen(false)}
        title={`PR #${pr.number} Details`}
        side="right"
      >
        {rightRailContent}
      </ResponsiveDrawer>

      <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_260px] 2xl:grid-cols-[minmax(0,1fr)_300px]">
        <div className="min-w-0 space-y-4">
          {tab === "overview" && (
            <>
              <PRStatusSummaryCard
                repoId={repoId}
                pr={pr}
                workflowRuns={workflowRuns}
                comments={comments}
                merging={busy}
                deleteSourceBranch={deleteSourceBranch}
                onDeleteSourceBranchChange={setDeleteSourceBranch}
                onMerge={() => void handleMerge(mergeMode)}
                onToggleThreadResolved={(threadId, resolved) =>
                  void handleToggleThread(threadId, resolved)
                }
                togglingThread={busy}
                policyEvaluation={policyEvaluation}
                gateUnavailable={gateUnavailable}
                onBypassSubmit={handleBypassSubmit}
                onRefreshPolicyEvaluation={() => evaluateGateForPR(pr)}
              />

              <div data-testid="pr-description-section">
                <Panel
                  title="Description"
                  actions={
                    !editingDescription ? (
                      <button
                        type="button"
                        onClick={handleStartDescriptionEdit}
                        aria-label="Edit pull request description"
                        title="Edit description"
                        className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
                      >
                        <PencilIcon />
                      </button>
                    ) : undefined
                  }
                >
                  {editingDescription ? (
                    <div className="space-y-2">
                      <MarkdownCommentBox
                        initialValue={pr.description ?? ""}
                        onSubmit={handleSaveDescription}
                        onCancel={handleCancelDescriptionEdit}
                        placeholder="Add a description..."
                        submitLabel="Save"
                        submittingLabel="Saving…"
                        allowEmptySubmit
                        autoFocus
                        ariaLabel="Pull request description"
                      />
                      {descriptionError && (
                        <AlertBanner variant="error">{descriptionError}</AlertBanner>
                      )}
                    </div>
                  ) : pr.description ? (
                    <MarkdownContent content={pr.description} />
                  ) : (
                    <p className="text-sm text-text-muted">No description provided.</p>
                  )}
                </Panel>
              </div>

              <section aria-label="Comments" className="space-y-2.5">
                <h2 className="text-sm font-semibold text-text-primary">Comments</h2>
                <MarkdownCommentBox
                  composerRef={commentComposerRef}
                  onSubmit={handleCreateConversationComment}
                  disabled={busy}
                  renderFooterActions={
                    pr.state === "MERGED"
                      ? undefined
                      : ({ trimmedValue, isBlank, isBusy, clear }) => {
                          const action = isOpenLike ? "close" : "reopen";
                          const label = isOpenLike
                            ? isBlank
                              ? "Close pull request"
                              : "Close with comment"
                            : isBlank
                              ? "Reopen pull request"
                              : "Reopen with comment";
                          return (
                            <button
                              type="button"
                              disabled={isBusy}
                              onClick={() => void handleTransitionPullRequest(action, trimmedValue, clear)}
                              className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border-subtle bg-surface-elevated px-3 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface disabled:cursor-not-allowed disabled:opacity-50"
                            >
                              {isOpenLike ? <PullRequestClosedIcon /> : <PullRequestReopenIcon />}
                              <span>{label}</span>
                            </button>
                          );
                        }
                  }
                />
              </section>

              <Panel
                title={
                  activityFiltersActive
                    ? `Activity (${filteredOverviewActivity.length} of ${overviewActivity.length})`
                    : `Activity (${overviewActivity.length})`
                }
                actions={
                  <PRActivityFilters
                    items={overviewActivity}
                    filters={activityFilters}
                    onChange={setActivityFilters}
                  />
                }
              >
                {overviewActivity.length === 0 ? (
                  <p className="text-xs text-text-muted">No activity recorded yet.</p>
                ) : filteredOverviewActivity.length === 0 ? (
                  <EmptyState
                    title="No activity matches the active filters"
                    description="Adjust or reset your comment and activity filters to view hidden items."
                    action={
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setActivityFilters(DEFAULT_PR_ACTIVITY_FILTER_STATE)}
                      >
                        Reset filters
                      </Button>
                    }
                  />
                ) : (
                  <ol
                    data-testid="pr-overview-timeline"
                    className="divide-y divide-border-subtle"
                  >
                    {filteredOverviewActivity.map((item) => {
                      if (item.kind === "commit") {
                        const c = item.commit;
                        const shortOid = c.short_oid || c.oid.slice(0, 7);
                        const ts = commitTimestamp(c);
                        const mergeCommit = isMergeCommit(c);
                        const display = resolveCommitDisplayMessage(c);
                        return (
                          <li
                            key={item.id}
                            data-testid="pr-timeline-item"
                            data-activity-id={item.id}
                            data-merge-commit={mergeCommit ? "true" : undefined}
                            className={`flex flex-wrap items-start justify-between gap-3 py-3 first:pt-0 last:pb-0${
                              mergeCommit ? " opacity-65 transition-opacity hover:opacity-90" : ""
                            }`}
                          >
                            <div className="flex min-w-0 flex-1 items-start gap-2.5">
                              <PRActivityIcon kind="commit" className="mt-0.5" />
                              <Avatar
                                kind="user"
                                src={commitAuthorAvatarUrl(
                                  c.author_name,
                                  c.author_email,
                                  c.author_avatar_url,
                                )}
                                name={c.author_name || "Unknown author"}
                                size="xs"
                              />
                              <div className="min-w-0 space-y-0.5">
                                <div className="flex flex-wrap items-center gap-1.5 text-xs text-text-muted">
                                  <span className="font-mono font-medium text-text-primary">
                                    {c.author_name || "Unknown author"}
                                  </span>
                                  <span>committed</span>
                                  {ts && (
                                    <time dateTime={ts} title={ts}>
                                      {formatRelativeTime(ts)}
                                    </time>
                                  )}
                                </div>
                                <p className="truncate text-sm font-medium text-text-primary">
                                  {mergeCommit && <MergeCommitIcon className="mr-1.5" />}
                                  <ConventionalTitle text={display.title || shortOid} />
                                </p>
                              </div>
                            </div>
                            <div className="flex shrink-0 items-center gap-2">
                              <VerifiedBadge
                                status={c.verification_status}
                                keyFingerprint={c.key_fingerprint}
                                signerEmail={c.author_email}
                                compact
                              />
                              <CommitShaActions
                                repoId={repoId}
                                oid={c.oid}
                                shortOid={c.short_oid}
                                commitHref={resolveCommitDiffUrl(c.oid)}
                                onCommitClick={() =>
                                  applyDiffScope({ kind: "commit", oid: c.oid })
                                }
                                showBrowse
                              />
                            </div>
                          </li>
                        );
                      }

                      if (item.kind === "review") {
                        const rev = item.review;
                        const reviewerName = resolveDisplayUsername(
                          rev.reviewer_username,
                          rev.reviewer_id,
                          "Reviewer",
                        );
                        const decisionBadge =
                          rev.decision === "APPROVED"
                            ? { variant: "success" as const, label: "Approved" }
                            : rev.decision === "CHANGES_REQUESTED"
                              ? { variant: "danger" as const, label: "Changes Requested" }
                              : { variant: "neutral" as const, label: "Commented" };
                        return (
                          <li
                            key={item.id}
                            data-testid="pr-timeline-item"
                            data-activity-id={item.id}
                            className="space-y-2 py-3 first:pt-0 last:pb-0"
                          >
                            <div className="flex flex-wrap items-center justify-between gap-2">
                              <div className="flex items-center gap-2 text-xs text-text-muted">
                                <PRActivityIcon kind={resolveReviewIconKind(rev.decision)} />
                                <Avatar
                                  kind="user"
                                  src={userAvatarUrl(reviewerName)}
                                  name={reviewerName}
                                  size="xs"
                                />
                                <span className="font-mono font-medium text-text-primary">
                                  {reviewerName}
                                </span>
                                <Badge variant={decisionBadge.variant}>
                                  {decisionBadge.label}
                                </Badge>
                              </div>
                              {rev.created_at && (
                                <time
                                  dateTime={rev.created_at}
                                  title={rev.created_at}
                                  className="text-xs text-text-muted"
                                >
                                  {formatRelativeTime(rev.created_at)}
                                </time>
                              )}
                            </div>
                            {rev.summary && (
                              <div className="rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary">
                                <MarkdownContent content={rev.summary} />
                              </div>
                            )}
                          </li>
                        );
                      }

                      if (item.kind === "comment") {
                        const comment = item.comment;
                        const threadId = comment.thread_id || comment.id;
                        const resolved = Boolean(comment.resolved);
                        const isExpanded = expandedResolvedThreads.has(threadId);
                        const commentAuthor = resolveDisplayUsername(
                          comment.author_username,
                          comment.author_id,
                          "Author",
                        );
                        return (
                          <StandardCommentCard
                            key={item.id}
                            comment={comment}
                            activityId={item.id}
                            authorLabel={commentAuthor}
                            avatarSrc={userAvatarUrl(commentAuthor)}
                            relativeTime={
                              comment.created_at
                                ? formatRelativeTime(comment.created_at)
                                : undefined
                            }
                            canMutate={Boolean(session.authenticated)}
                            disabled={busy}
                            onUpdate={handleUpdateConversationComment}
                            onDelete={handleDeleteConversationComment}
                            onQuoteReply={handleQuoteConversationComment}
                            onCopyLink={() => setNotice("Comment link copied to clipboard.")}
                            resolvedBanner={
                              resolved ? (
                                <ResolvedConversationBanner
                                  threadId={threadId}
                                  comment={comment}
                                  expanded={isExpanded}
                                  onToggleExpand={() => toggleResolvedThreadExpanded(threadId)}
                                />
                              ) : undefined
                            }
                            collapsedByResolved={resolved && !isExpanded}
                            footer={
                              <div className="flex items-center justify-end border-t border-border-subtle pt-2">
                                <Button
                                  size="sm"
                                  variant="ghost"
                                  disabled={busy}
                                  onClick={() => handleToggleThread(threadId, resolved)}
                                >
                                  {resolved ? "Unresolve conversation" : "Resolve conversation"}
                                </Button>
                              </div>
                            }
                          />
                        );
                      }

                      if (item.kind === "thread") {
                        const first = item.comments[0];
                        const resolved = Boolean(first?.resolved);
                        const isExpanded = expandedResolvedThreads.has(item.threadId);
                        const locationLabel = first?.file_path
                          ? `${first.file_path}${first.line_number ? `:${first.line_number}` : ""}`
                          : "General comment";
                        return (
                          <li
                            key={item.id}
                            data-testid="pr-timeline-item"
                            data-activity-id={item.id}
                            className="space-y-2 py-3 first:pt-0 last:pb-0"
                          >
                            {resolved && (
                              <ResolvedConversationBanner
                                threadId={item.threadId}
                                label={locationLabel}
                                comment={first}
                                expanded={isExpanded}
                                onToggleExpand={() => toggleResolvedThreadExpanded(item.threadId)}
                              />
                            )}
                            {(!resolved || isExpanded) && (
                              <div className="rounded-md border border-border-subtle bg-canvas/50 p-3 text-xs">
                                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-2">
                                  <span className="font-mono text-text-muted">
                                    {locationLabel}
                                  </span>
                                  {resolved && <Badge variant="success">Resolved</Badge>}
                                </div>
                                <ul className="mt-2 space-y-2">
                                  {item.comments.map((comment) => {
                                    const commentAuthor = resolveDisplayUsername(
                                      comment.author_username,
                                      comment.author_id,
                                      "Author",
                                    );
                                    return (
                                      <li key={comment.id} className="space-y-1">
                                        <div className="flex flex-wrap items-center justify-between gap-2">
                                          <div className="flex items-center gap-2">
                                            <Avatar
                                              kind="user"
                                              src={userAvatarUrl(commentAuthor)}
                                              name={commentAuthor}
                                              size="xs"
                                            />
                                            <span className="font-mono text-[11px] font-medium text-text-primary">
                                              {commentAuthor}
                                            </span>
                                          </div>
                                          {comment.created_at && (
                                            <time
                                              dateTime={comment.created_at}
                                              title={comment.created_at}
                                              className="text-[11px] text-text-muted"
                                            >
                                              {formatRelativeTime(comment.created_at)}
                                            </time>
                                          )}
                                        </div>
                                        <div className="pl-7 text-sm text-text-primary">
                                          <MarkdownContent content={comment.body} />
                                        </div>
                                      </li>
                                    );
                                  })}
                                </ul>
                                <div className="mt-2.5 flex gap-2">
                                  <input
                                    value={replyDrafts[item.threadId] ?? ""}
                                    onChange={(e) =>
                                      setReplyDrafts((prev) => ({
                                        ...prev,
                                        [item.threadId]: e.target.value,
                                      }))
                                    }
                                    placeholder="Reply to thread…"
                                    className="flex-1 rounded border border-border-subtle bg-canvas px-2.5 py-1 text-xs text-text-primary outline-none focus:border-link"
                                  />
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    disabled={busy}
                                    onClick={() =>
                                      handleReplyThread(
                                        item.threadId,
                                        first?.file_path ?? "",
                                        first?.line_number ?? 0,
                                      )
                                    }
                                  >
                                    Reply
                                  </Button>
                                </div>
                                <div className="mt-2.5 flex items-center justify-end border-t border-border-subtle pt-2">
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    disabled={busy}
                                    onClick={() => handleToggleThread(item.threadId, resolved)}
                                  >
                                    {resolved ? "Unresolve conversation" : "Resolve conversation"}
                                  </Button>
                                </div>
                              </div>
                            )}
                          </li>
                        );
                      }

                      const stateBadge =
                        item.event === "merged"
                          ? { variant: "success" as const, text: "merged this pull request" }
                          : item.event === "closed"
                            ? { variant: "danger" as const, text: "closed this pull request" }
                            : item.event === "reopened"
                              ? { variant: "review" as const, text: "reopened this pull request" }
                              : { variant: "review" as const, text: "opened this pull request" };
                      return (
                        <li
                          key={item.id}
                          data-testid="pr-timeline-item"
                          data-activity-id={item.id}
                          className="flex flex-wrap items-center justify-between gap-2 py-3 text-xs text-text-muted first:pt-0 last:pb-0"
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            <PRActivityIcon kind={item.event} />
                            <Avatar
                              kind="user"
                              src={userAvatarUrl(item.actor)}
                              name={item.actor}
                              size="xs"
                            />
                            <span className="font-mono font-medium text-text-primary">
                              {item.actor}
                            </span>
                            <Badge variant={stateBadge.variant}>
                              {item.event.toUpperCase()}
                            </Badge>
                            <span>{stateBadge.text}</span>
                          </div>
                          {item.timestamp && (
                            <time dateTime={item.timestamp} title={item.timestamp}>
                              {formatRelativeTime(item.timestamp)}
                            </time>
                          )}
                        </li>
                      );
                    })}
                  </ol>
                )}
              </Panel>
            </>
          )}

          {tab === "commits" && (
            <div className="space-y-4">
              {commitDateGroups.length === 0 ? (
                <Panel title="Commits (0)">
                  <p className="text-xs text-text-muted">No commits found for this pull request.</p>
                </Panel>
              ) : (
                commitDateGroups.map((group) => (
                  <section
                    key={group.key}
                    data-testid="commit-date-group"
                    className="space-y-2"
                  >
                    <h3 className="text-xs font-semibold text-text-muted">
                      {group.label}
                    </h3>
                    <div className="overflow-hidden rounded-lg border border-border-subtle bg-surface">
                      <ul className="divide-y divide-border-subtle">
                        {group.commits.map((c) => {
                          const shortOid = c.short_oid || c.oid.slice(0, 7);
                          const ts = commitTimestamp(c);
                          const commitDiffHref = resolveCommitDiffUrl(c.oid);
                          const openCommitDiff = () =>
                            applyDiffScope({ kind: "commit", oid: c.oid });
                          const mergeCommit = isMergeCommit(c);
                          const display = resolveCommitDisplayMessage(c);
                          return (
                            <li
                              key={c.oid}
                              data-merge-commit={mergeCommit ? "true" : undefined}
                              className={`flex flex-col gap-2 px-4 py-3 hover:bg-surface-elevated/35 sm:flex-row sm:items-center sm:justify-between ${
                                mergeCommit
                                  ? "opacity-65 transition-[background-color,opacity] hover:opacity-90"
                                  : "transition-colors"
                              }`}
                            >
                              <div className="min-w-0 flex-1 space-y-1">
                                <p className="truncate text-sm font-medium text-text-primary">
                                  {mergeCommit && <MergeCommitIcon className="mr-1.5" />}
                                  <a
                                    href={commitDiffHref}
                                    onClick={(e) => {
                                      if (
                                        e.metaKey ||
                                        e.ctrlKey ||
                                        e.shiftKey ||
                                        e.altKey ||
                                        e.button !== 0
                                      ) {
                                        return;
                                      }
                                      e.preventDefault();
                                      openCommitDiff();
                                    }}
                                    className="transition-colors hover:text-link hover:underline"
                                  >
                                    <ConventionalTitle text={display.title || shortOid} />
                                  </a>
                                </p>
                                <div className="flex flex-wrap items-center gap-2 text-xs text-text-muted">
                                  <Avatar
                                    kind="user"
                                    src={commitAuthorAvatarUrl(
                                      c.author_name,
                                      c.author_email,
                                      c.author_avatar_url,
                                    )}
                                    name={c.author_name || "Unknown author"}
                                    size="xs"
                                  />
                                  <span className="font-mono font-medium text-text-primary">
                                    {c.author_name || "Unknown author"}
                                  </span>
                                  {ts && (
                                    <time dateTime={ts} title={ts}>
                                      {formatRelativeTime(ts)}
                                    </time>
                                  )}
                                </div>
                              </div>
                              <div className="flex shrink-0 items-center gap-2">
                                <VerifiedBadge
                                  status={c.verification_status}
                                  keyFingerprint={c.key_fingerprint}
                                  signerEmail={c.author_email}
                                  compact
                                />
                                <CommitShaActions
                                  repoId={repoId}
                                  oid={c.oid}
                                  shortOid={c.short_oid}
                                  commitHref={commitDiffHref}
                                  onCommitClick={openCommitDiff}
                                  showBrowse
                                />
                              </div>
                            </li>
                          );
                        })}
                      </ul>
                    </div>
                  </section>
                ))
              )}
            </div>
          )}

          {tab === "checks" && (
            <div className="space-y-4">
              <PRWorkflowChecksPanel
                repoId={repoId}
                prNumber={pr.number}
                runs={workflowRuns}
                commits={commits}
                headCommitOid={pr.head_commit_oid}
                jobsByRunId={runJobsById}
                buildCommitDiffUrl={resolveCommitDiffUrl}
                onSelectCommit={(oid) => applyDiffScope({ kind: "commit", oid })}
                getJobLogStreamUrl={
                  typeof client.jobLogStreamUrl === "function"
                    ? (jobId) => client.jobLogStreamUrl(jobId)
                    : undefined
                }
                onRerunRun={
                  typeof client.rerunWorkflowRun === "function"
                    ? (runId, opts) => client.rerunWorkflowRun(runId, opts)
                    : undefined
                }
                onRunsChanged={refreshWorkflowRuns}
              />
            </div>
          )}

          {tab === "files" && (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2 text-xs text-text-muted">
                  <CommitScopeSelector
                    commits={commits}
                    reviews={reviews}
                    session={session}
                    scope={diffScope}
                    onApplyScope={applyDiffScope}
                  />
                  <span>
                    {diffLoading
                      ? "Loading diff…"
                      : `${files.length} changed ${files.length === 1 ? "file" : "files"}`}
                  </span>
                  {selectedFile && (
                    <Button size="sm" variant="ghost" onClick={() => setSelectedFile(null)}>
                      Show all files
                    </Button>
                  )}
                </div>
                <div
                  role="group"
                  aria-label="Diff layout"
                  className="hidden items-center gap-1 rounded-md border border-border-subtle bg-surface p-0.5 text-xs md:flex"
                >
                  <button
                    type="button"
                    aria-pressed={viewMode === "split"}
                    onClick={() => setViewMode("split")}
                    className={`cursor-pointer rounded px-2.5 py-1 ${
                      viewMode === "split"
                        ? "bg-surface-elevated text-text-primary"
                        : "text-text-muted"
                    }`}
                  >
                    Split
                  </button>
                  <button
                    type="button"
                    aria-pressed={viewMode === "unified"}
                    onClick={() => setViewMode("unified")}
                    className={`cursor-pointer rounded px-2.5 py-1 ${
                      viewMode === "unified"
                        ? "bg-surface-elevated text-text-primary"
                        : "text-text-muted"
                    }`}
                  >
                    Unified
                  </button>
                </div>
              </div>

              <CommitContextBanner
                repoId={repoId}
                scope={diffScope}
                commits={commits}
                files={files}
                onSelectCommit={(oid) => applyDiffScope({ kind: "commit", oid })}
                onShowAllChanges={() => applyDiffScope({ kind: "all" })}
              />

              {activeAnchor &&
                !(
                  activeAnchor.kind === "line" &&
                  !viewedFiles.has(activeAnchor.filePath) &&
                  visibleFiles.some(
                    (f) => f.path === activeAnchor.filePath && !f.isBinary,
                  )
                ) && (
                <Panel
                  title={`New comment on ${activeAnchor.filePath}${
                    activeAnchor.kind === "line" ? `:${activeAnchor.line}` : ""
                  }`}
                  actions={
                    <Button size="sm" variant="ghost" onClick={() => setActiveAnchor(null)}>
                      Cancel
                    </Button>
                  }
                >
                  <form onSubmit={handleCreateComment} className="space-y-2">
                    <textarea
                      rows={3}
                      required
                      value={commentBody}
                      onChange={(e) => setCommentBody(e.target.value)}
                      placeholder="Write an inline review comment…"
                      className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
                    />
                    <Button type="submit" variant="primary" size="sm" disabled={busy}>
                      Post comment
                    </Button>
                  </form>
                </Panel>
              )}

              <div className="grid gap-4 2xl:grid-cols-[260px_minmax(0,1fr)]">
                {files.length > 0 && (
                  <PRFilesTreeSidebar
                    files={files}
                    selectedFile={selectedFile}
                    viewedFiles={viewedFiles}
                    onSelectFile={handleSelectFile}
                  />
                )}

                <div className="min-w-0 space-y-4">
                  {visibleFiles.length === 0 ? (
                    <EmptyState
                      title="No file diffs available"
                      description="Push commits to this branch or connect stravin-review to Stravin Core GitData to render diffs."
                    />
                  ) : (
                    visibleFiles.map((file) => {
                      const renderer = defaultDiffRendererRegistry.resolve(file);
                      const RendererComp = renderer
                        ? getLazyRendererComponent(renderer)
                        : null;
                      const isViewed = viewedFiles.has(file.path);
                      const fileThreads = threadsByFile.get(file.path);

                      return (
                        <article
                          key={file.path}
                          id={diffFileAnchorId(file.path)}
                          data-file-path={file.path}
                          className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
                        >
                          <header className="flex min-h-[49px] flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-3 py-2 text-xs">
                            <div className="flex min-w-0 items-center gap-2">
                              <span className="truncate font-mono font-medium text-text-primary">
                                {file.path}
                              </span>
                              <Badge variant="neutral">{file.changeKind}</Badge>
                              {!file.isBinary && (
                                <span className="font-mono text-[11px]">
                                  <span className="text-glacier-mint">+{file.additions ?? 0}</span>{" "}
                                  <span className="text-rivet-terracotta">-{file.deletions ?? 0}</span>
                                </span>
                              )}
                            </div>
                            <div className="flex items-center gap-2">
                              {!file.isBinary && (
                                <form
                                  onSubmit={(e) => {
                                    e.preventDefault();
                                    const sym = (symbolDraft[file.path] ?? "").trim();
                                    if (!sym) return;
                                    setSymbolLookup({
                                      path: file.path,
                                      symbol: sym,
                                      line: file.hunks[0]?.newStart ?? 1,
                                    });
                                  }}
                                  className="hidden items-center gap-1 sm:flex"
                                >
                                  <input
                                    aria-label={`Inspect symbol in ${file.path}`}
                                    value={symbolDraft[file.path] ?? ""}
                                    onChange={(e) =>
                                      setSymbolDraft((prev) => ({
                                        ...prev,
                                        [file.path]: e.target.value,
                                      }))
                                    }
                                    placeholder="Symbol hover…"
                                    className="w-28 rounded border border-border-subtle bg-canvas px-2 py-0.5 font-mono text-[11px] text-text-primary outline-none focus:border-accent-index"
                                  />
                                  <button
                                    type="submit"
                                    className="cursor-pointer rounded border border-accent-index/40 bg-accent-index/15 px-2 py-0.5 text-[11px] font-medium text-accent-index hover:bg-accent-index/25"
                                  >
                                    Hover
                                  </button>
                                </form>
                              )}
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() => {
                                  const firstLine = file.hunks[0]?.newStart ?? 1;
                                  setActiveAnchor({
                                    kind: "line",
                                    filePath: file.path,
                                    line: firstLine,
                                    startLine: firstLine,
                                    endLine: firstLine,
                                    side: "new",
                                  });
                                }}
                              >
                                + Comment
                              </Button>
                              {file.newBlobOid && (
                                <a
                                  href={blobUrl(file.newBlobOid)}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="text-text-muted hover:text-glacier-mint"
                                >
                                  Raw
                                </a>
                              )}
                              <label className="flex cursor-pointer items-center gap-1 text-text-muted">
                                <input
                                  type="checkbox"
                                  checked={isViewed}
                                  onChange={() =>
                                    setViewedFiles((prev) => {
                                      const next = new Set(prev);
                                      if (next.has(file.path)) next.delete(file.path);
                                      else next.add(file.path);
                                      return next;
                                    })
                                  }
                                  className="accent-strata-teal"
                                />
                                Viewed
                              </label>
                            </div>
                          </header>

                          {!isViewed && symbolLookup && symbolLookup.path === file.path && (
                            <div className="border-b border-border-subtle bg-canvas/80 p-3">
                              <SymbolHoverPopover
                                repoId={repoId}
                                path={file.path}
                                symbol={symbolLookup.symbol}
                                line={symbolLookup.line}
                                commitOid={pr.head_commit_oid}
                                fallbackCommitOid={pr.base_commit_oid}
                                onClose={() => setSymbolLookup(null)}
                              />
                            </div>
                          )}

                          {!isViewed && RendererComp && (
                            <Suspense
                              fallback={
                                <div className="p-4 text-xs text-text-muted">
                                  Loading diff renderer…
                                </div>
                              }
                            >
                              <RendererComp
                                file={file}
                                viewMode={viewMode}
                                blobUrl={blobUrl}
                                onComment={setActiveAnchor}
                                activeAnchor={activeAnchor}
                                onCancelComment={() => setActiveAnchor(null)}
                                onSubmitComment={handleSubmitInlineComment}
                                commentSubmitting={busy}
                              />
                            </Suspense>
                          )}

                          {fileThreads && fileThreads.size > 0 && (
                            <div className="space-y-3 border-t border-border-subtle bg-canvas/50 p-3">
                              {Array.from(fileThreads.entries()).map(([threadId, items]) => {
                                const first = items[0];
                                const resolved = Boolean(first?.resolved);
                                const isExpanded = expandedResolvedThreads.has(threadId);
                                const lineLabel = first?.line_number
                                  ? `Line ${first.line_number}`
                                  : "File thread";
                                return (
                                  <div key={threadId} className="space-y-2">
                                    {resolved && (
                                      <ResolvedConversationBanner
                                        threadId={threadId}
                                        label={lineLabel}
                                        comment={first}
                                        expanded={isExpanded}
                                        onToggleExpand={() => toggleResolvedThreadExpanded(threadId)}
                                      />
                                    )}
                                    {(!resolved || isExpanded) && (
                                      <div className="rounded-md border border-border-subtle bg-surface p-3 text-xs">
                                        <div className="flex items-center justify-between gap-2 border-b border-border-subtle pb-2">
                                          <span className="font-mono text-text-muted">
                                            {lineLabel}
                                          </span>
                                          {resolved && <Badge variant="success">Resolved</Badge>}
                                        </div>
                                        <ul className="mt-2 space-y-2">
                                          {items.map((item) => {
                                            const commentAuthor = resolveDisplayUsername(
                                              item.author_username,
                                              item.author_id,
                                              "Author",
                                            );
                                            return (
                                              <li key={item.id} className="space-y-0.5">
                                                <div className="flex items-center gap-1.5 font-mono text-[11px] text-glacier-mint">
                                                  <Avatar
                                                    kind="user"
                                                    src={userAvatarUrl(commentAuthor)}
                                                    name={commentAuthor}
                                                    size="xs"
                                                  />
                                                  <span>{commentAuthor}</span>
                                                </div>
                                                <div className="text-text-primary">
                                                  <MarkdownContent content={item.body} />
                                                </div>
                                              </li>
                                            );
                                          })}
                                        </ul>
                                        <div className="mt-2 flex gap-2">
                                          <input
                                            value={replyDrafts[threadId] ?? ""}
                                            onChange={(e) =>
                                              setReplyDrafts((prev) => ({
                                                ...prev,
                                                [threadId]: e.target.value,
                                              }))
                                            }
                                            placeholder="Reply to thread…"
                                            className="flex-1 rounded border border-border-subtle bg-canvas px-2.5 py-1 text-xs text-text-primary outline-none focus:border-glacier-mint"
                                          />
                                          <Button
                                            size="sm"
                                            variant="secondary"
                                            disabled={busy}
                                            onClick={() =>
                                              handleReplyThread(
                                                threadId,
                                                file.path,
                                                first?.line_number ?? 0,
                                              )
                                            }
                                          >
                                            Reply
                                          </Button>
                                        </div>
                                        <div className="mt-2.5 flex items-center justify-end border-t border-border-subtle pt-2">
                                          <Button
                                            size="sm"
                                            variant="ghost"
                                            disabled={busy}
                                            onClick={() => handleToggleThread(threadId, resolved)}
                                          >
                                            {resolved
                                              ? "Unresolve conversation"
                                              : "Resolve conversation"}
                                          </Button>
                                        </div>
                                      </div>
                                    )}
                                  </div>
                                );
                              })}
                            </div>
                          )}
                        </article>
                      );
                    })
                  )}
                </div>
              </div>
            </div>
          )}
        </div>

        <aside className="hidden lg:block" aria-label="Pull request metadata">
          {rightRailContent}
        </aside>
      </div>

      {/* Sticky mobile bottom action bar (<768px) */}
      {isOpenLike && (
        <div className="fixed inset-x-0 bottom-0 z-20 flex h-14 items-center justify-between gap-2 border-t border-border-subtle bg-surface/95 px-3 backdrop-blur md:hidden">
          <Button
            size="sm"
            variant="secondary"
            disabled={busy}
            onClick={() => selectTab("overview")}
          >
            Review
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={
              busy ||
              pr.needs_rebase ||
              gateUnavailable ||
              Boolean(policyEvaluation && !policyEvaluation.mergeable) ||
              pr.state === "DRAFT"
            }
            onClick={() => handleMerge(mergeMode)}
          >
            {isStacked ? `Merge Stack (${stackMembers.length})` : `Merge #${pr.number}`}
          </Button>
        </div>
      )}
    </div>
  );
}
