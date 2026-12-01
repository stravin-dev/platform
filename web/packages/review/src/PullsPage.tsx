import { useCallback, useEffect, useId, useMemo, useRef, useState, type FormEvent } from "react";
import {
  Avatar,
  Badge,
  Button,
  EmptyState,
  SelectMenu,
  useAuth,
  type PRState,
  type PullRequest,
  type RefEntry,
  type SelectMenuOption,
  type SessionUser,
  type WorkflowRun,
} from "@stravin/ui";
import { PRDetailView, type PRDetailTab } from "./PRDetailView";
import {
  countLinkedIssues,
  summarizeLatestCommitChecks,
  type LatestCommitCheckSummary,
} from "./prChecks";
import {
  formatRelativeTime,
  parseTimestampMs,
  resolveDisplayUsername,
  userAvatarUrl,
} from "./prTimeline";

export interface PullsPageProps {
  repoId?: string;
  initialPrId?: string | null;
  onSelectPr?: (prId: string | null) => void;
  activePrTab?: PRDetailTab;
  onSelectPrTab?: (tab: PRDetailTab) => void;
  buildPrTabUrl?: (prId: string, tab: PRDetailTab) => string;
  activePrCommitSha?: string | null;
  onSelectPrCommitSha?: (sha: string | null) => void;
  buildPrCommitUrl?: (prId: string, sha: string) => string;
}

type SidebarView = "all" | "authored" | "involves" | "review_requests";
type StateTab = "OPEN" | "CLOSED" | "MERGED" | "ALL";
type ReviewFilter = "ALL" | "READY" | "DRAFT" | "VERIFIED" | "NEEDS_REBASE";
type SortOrder = "updated_desc" | "created_desc" | "created_asc";

interface SidebarViewDef {
  id: SidebarView;
  label: string;
  heading: string;
}

const SIDEBAR_VIEWS: readonly SidebarViewDef[] = [
  { id: "all", label: "Pull requests", heading: "All pull requests" },
  { id: "authored", label: "Authored by me", heading: "Authored by me" },
  { id: "involves", label: "Involves me", heading: "Involves me" },
  { id: "review_requests", label: "Review requests", heading: "Review requests" },
];

const REVIEW_FILTER_OPTIONS: readonly SelectMenuOption<ReviewFilter>[] = [
  { value: "ALL", label: "All" },
  { value: "READY", label: "Ready for review" },
  { value: "DRAFT", label: "Drafts" },
  { value: "VERIFIED", label: "Verified signature" },
  { value: "NEEDS_REBASE", label: "Needs rebase" },
];

const SORT_OPTIONS: readonly SelectMenuOption<SortOrder>[] = [
  { value: "updated_desc", label: "Updated" },
  { value: "created_desc", label: "Newest" },
  { value: "created_asc", label: "Oldest" },
];

function splitRepoId(
  repoId: string,
  fallbackOrg?: string,
): { org: string; repo: string } | null {
  const trimmed = repoId.trim().replace(/^\/+|\/+$/g, "");
  if (!trimmed) return null;
  const lastSlash = trimmed.lastIndexOf("/");
  if (lastSlash > 0 && lastSlash < trimmed.length - 1) {
    return {
      org: trimmed.slice(0, lastSlash),
      repo: trimmed.slice(lastSlash + 1),
    };
  }
  const org = fallbackOrg?.trim();
  if (org) {
    return { org, repo: trimmed };
  }
  return null;
}

function selectDefaultPrBranches(
  refs: readonly RefEntry[],
  defaultBranchHint?: string,
): { branches: string[]; baseBranch: string; headBranch: string } {
  const seen = new Set<string>();
  const branches: string[] = [];
  let flaggedDefault = "";

  for (const ref of refs) {
    if (ref.kind !== "branch") continue;
    const name = ref.short_name?.trim();
    if (!name || seen.has(name)) continue;
    seen.add(name);
    branches.push(name);
    if (ref.is_default && !flaggedDefault) {
      flaggedDefault = name;
    }
  }

  const hint = defaultBranchHint?.trim() ?? "";
  const baseBranch =
    (hint && seen.has(hint) ? hint : "") ||
    flaggedDefault ||
    (seen.has("main") ? "main" : "") ||
    (branches[0] ?? "");

  const headBranch = branches.find((name) => name !== baseBranch) ?? "";

  return { branches, baseBranch, headBranch };
}

function isAuthoredBySession(pr: PullRequest, session: SessionUser): boolean {
  if (session.user_id && pr.author_id === session.user_id) {
    return true;
  }
  if (
    session.username &&
    pr.author_username &&
    pr.author_username.trim().toLowerCase() === session.username.trim().toLowerCase()
  ) {
    return true;
  }
  return false;
}

function matchesSidebarView(pr: PullRequest, view: SidebarView, session: SessionUser): boolean {
  if (view === "all") return true;
  const authored = isAuthoredBySession(pr, session);
  if (view === "authored") return authored;
  if (view === "involves") {
    if (authored) return true;
    const username = session.username?.trim().toLowerCase();
    if (!username) return false;
    const mention = `@${username}`;
    return (
      pr.title.toLowerCase().includes(mention) ||
      (pr.description ?? "").toLowerCase().includes(mention)
    );
  }
  // review_requests: open PRs authored by others needing review
  return pr.state === "OPEN" && !authored;
}

function matchesStateTab(state: PRState, tab: StateTab): boolean {
  if (tab === "ALL") return true;
  if (tab === "OPEN") return state === "OPEN" || state === "DRAFT";
  return state === tab;
}

function prStateAction(pr: PullRequest): { verb: "opened" | "merged" | "closed"; iso: string } {
  if (pr.state === "MERGED") {
    return { verb: "merged", iso: pr.updated_at || pr.created_at };
  }
  if (pr.state === "CLOSED") {
    return { verb: "closed", iso: pr.updated_at || pr.created_at };
  }
  return { verb: "opened", iso: pr.created_at };
}

function PRStatusIcon({ state }: { state: PRState }) {
  if (state === "MERGED") {
    return (
      <svg
        aria-label="Merged pull request"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-accent-review"
      >
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="11.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path
          d="M4.5 5.25V10.75M4.5 5.25C4.5 8 7.5 8.5 9.75 10.6"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  if (state === "CLOSED") {
    return (
      <svg
        aria-label="Closed pull request"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-rivet-terracotta"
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

  if (state === "DRAFT") {
    return (
      <svg
        aria-label="Draft pull request"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-text-muted"
      >
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path
          d="M4.5 5.25V10.75M11.5 6.5V10.75"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeDasharray="2 2"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  return (
    <svg
      aria-label="Open pull request"
      viewBox="0 0 16 16"
      fill="none"
      className="h-4 w-4 shrink-0 text-glacier-mint"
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

function LatestChecksFraction({
  summary,
  onClick,
}: {
  summary: LatestCommitCheckSummary;
  onClick: () => void;
}) {
  const colorClass =
    summary.state === "success"
      ? "text-glacier-mint"
      : summary.state === "failure"
        ? "text-rivet-terracotta"
        : summary.state === "pending"
          ? "text-accent-index"
          : "text-text-muted";

  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={`Checks: ${summary.passed} of ${summary.total} passed`}
      title={`Latest commit checks: ${summary.passed}/${summary.total} passed`}
      className={`inline-flex cursor-pointer items-center gap-1 rounded px-1 py-0.5 font-mono text-[11px] font-medium transition-colors hover:bg-surface-elevated ${colorClass}`}
    >
      {summary.state === "success" ? (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
          <path
            d="M3.5 8.3L6.6 11.4L12.6 4.8"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      ) : summary.state === "failure" ? (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
          <path
            d="M4.2 4.2L11.8 11.8M11.8 4.2L4.2 11.8"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
          />
        </svg>
      ) : (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
          <circle cx="8" cy="8" r="5" stroke="currentColor" strokeWidth="1.5" />
          <circle cx="8" cy="8" r="2" fill="currentColor" />
        </svg>
      )}
      <span>
        {summary.passed}/{summary.total}
      </span>
    </button>
  );
}

function LinkedIssuesIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="8" cy="8" r="1.6" fill="currentColor" />
    </svg>
  );
}

function CommentsIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <path
        d="M2.5 3.75C2.5 3.06 3.06 2.5 3.75 2.5H12.25C12.94 2.5 13.5 3.06 13.5 3.75V9.75C13.5 10.44 12.94 11 12.25 11H6.5L3.5 13.5V11H3.75C3.06 11 2.5 10.44 2.5 9.75V3.75Z"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function PullsPage({
  repoId = "demo-repo",
  initialPrId = null,
  onSelectPr,
  activePrTab,
  onSelectPrTab,
  buildPrTabUrl,
  activePrCommitSha,
  onSelectPrCommitSha,
  buildPrCommitUrl,
}: PullsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const [sidebarView, setSidebarView] = useState<SidebarView>("all");
  const [stateTab, setStateTab] = useState<StateTab>("OPEN");
  const [authorFilter, setAuthorFilter] = useState<string>("ALL");
  const [reviewFilter, setReviewFilter] = useState<ReviewFilter>("ALL");
  const [sortOrder, setSortOrder] = useState<SortOrder>("updated_desc");
  const [query, setQuery] = useState("");
  const [prs, setPrs] = useState<PullRequest[]>([]);
  const [workflowRuns, setWorkflowRuns] = useState<WorkflowRun[]>([]);
  const [selectedPrId, setSelectedPrId] = useState<string | null>(() => initialPrId ?? null);
  const [localPrTab, setLocalPrTab] = useState<PRDetailTab | undefined>(undefined);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // New PR dialog state
  const [createOpen, setCreateOpen] = useState(false);
  const createDialogRef = useRef<HTMLDialogElement>(null);
  const createTitleId = useId();
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [sourceBranch, setSourceBranch] = useState("");
  const [targetBranch, setTargetBranch] = useState("");
  const [branches, setBranches] = useState<string[]>([]);
  const [branchesLoading, setBranchesLoading] = useState(false);
  const [branchesError, setBranchesError] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);

  useEffect(() => {
    const dialog = createDialogRef.current;
    if (!dialog) return;
    if (createOpen && !dialog.open) {
      if (typeof dialog.showModal === "function") dialog.showModal();
      else dialog.setAttribute("open", "");
    } else if (!createOpen && dialog.open) {
      if (typeof dialog.close === "function") dialog.close();
      else dialog.removeAttribute("open");
    }
  }, [createOpen]);

  useEffect(() => {
    if (!createOpen || !session.authenticated) return;
    const parsed = splitRepoId(repoId, session.tenant_id);
    if (!parsed) {
      setBranches([]);
      setSourceBranch("");
      setTargetBranch("");
      setBranchesLoading(false);
      setBranchesError("Repository path could not be resolved.");
      return;
    }

    let cancelled = false;
    setBranchesLoading(true);
    setBranchesError(null);
    setBranches([]);
    setSourceBranch("");
    setTargetBranch("");

    void client
      .listRepoRefs(parsed.org, parsed.repo)
      .then((res) => {
        if (cancelled) return;
        const selected = selectDefaultPrBranches(res.refs ?? [], res.default_branch);
        setBranches(selected.branches);
        setTargetBranch(selected.baseBranch);
        setSourceBranch(selected.headBranch);
      })
      .catch((err) => {
        if (cancelled) return;
        setBranches([]);
        setSourceBranch("");
        setTargetBranch("");
        setBranchesError(
          err instanceof Error ? err.message : "Failed to load repository branches",
        );
      })
      .finally(() => {
        if (!cancelled) setBranchesLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [client, createOpen, repoId, session.authenticated, session.tenant_id]);

  const branchOptions = useMemo<readonly SelectMenuOption<string>[]>(
    () => branches.map((name) => ({ value: name, label: name })),
    [branches],
  );

  const branchValidationMessage = useMemo(() => {
    if (branchesLoading) return "Loading repository branches…";
    if (branchesError) return branchesError;
    if (branches.length === 0) {
      return "No branches found in this repository. Push at least two branches to open a pull request.";
    }
    if (branches.length < 2) {
      return "At least two branches are required to open a pull request.";
    }
    if (!branches.includes(sourceBranch) || !branches.includes(targetBranch)) {
      return "Select valid head and base branches from this repository.";
    }
    if (sourceBranch === targetBranch) {
      return "Head branch and base branch must be different.";
    }
    return null;
  }, [branches, branchesError, branchesLoading, sourceBranch, targetBranch]);

  const canSubmitPr = !creating && branchValidationMessage === null;

  const loadPulls = useCallback(async () => {
    if (!session.authenticated) return;
    setLoading(true);
    setError(null);
    try {
      const list = await client.listPullRequests(repoId, "ALL");
      setPrs(list);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load pull requests");
    } finally {
      setLoading(false);
    }
  }, [client, repoId, session.authenticated]);

  const loadWorkflowRuns = useCallback(async () => {
    if (!session.authenticated) return;
    try {
      const runs = await client.listWorkflowRuns(repoId);
      setWorkflowRuns(runs);
    } catch {
      // Non-fatal: PR list remains functional even if stravin-run is unavailable.
      setWorkflowRuns([]);
    }
  }, [client, repoId, session.authenticated]);

  useEffect(() => {
    setSelectedPrId(initialPrId ?? null);
    setLocalPrTab(undefined);
  }, [repoId, initialPrId]);

  useEffect(() => {
    void loadPulls();
    void loadWorkflowRuns();
  }, [loadPulls, loadWorkflowRuns]);

  const selectPr = useCallback(
    (nextPrId: string | null, tab?: PRDetailTab) => {
      setLocalPrTab(tab);
      if (tab) {
        onSelectPrTab?.(tab);
      }
      setSelectedPrId(nextPrId);
      onSelectPr?.(nextPrId);
    },
    [onSelectPr, onSelectPrTab],
  );

  const handleOpenPr = async (event: FormEvent) => {
    event.preventDefault();
    if (!canSubmitPr) return;
    setCreating(true);
    setError(null);
    try {
      const created = await client.openPullRequest(repoId, {
        title: title.trim(),
        description: description.trim(),
        author_id: session.user_id ?? "anonymous",
        source_branch: sourceBranch,
        target_branch: targetBranch,
      });
      setCreateOpen(false);
      setTitle("");
      setDescription("");
      setSourceBranch("");
      selectPr(String(created.number));
      await loadPulls();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to open pull request");
    } finally {
      setCreating(false);
    }
  };

  const sidebarCounts = useMemo<Record<SidebarView, number>>(() => {
    const counts: Record<SidebarView, number> = {
      all: prs.length,
      authored: 0,
      involves: 0,
      review_requests: 0,
    };
    for (const pr of prs) {
      if (matchesSidebarView(pr, "authored", session)) counts.authored++;
      if (matchesSidebarView(pr, "involves", session)) counts.involves++;
      if (matchesSidebarView(pr, "review_requests", session)) counts.review_requests++;
    }
    return counts;
  }, [prs, session]);

  const authorOptions = useMemo<readonly SelectMenuOption<string>[]>(() => {
    const seen = new Set<string>();
    const authors: string[] = [];
    for (const pr of prs) {
      const label = resolveDisplayUsername(pr.author_username, pr.author_id, "");
      if (label && !seen.has(label)) {
        seen.add(label);
        authors.push(label);
      }
    }
    authors.sort((a, b) => a.localeCompare(b));
    return [
      { value: "ALL", label: "All authors" },
      ...authors.map((name) => ({ value: name, label: name })),
    ];
  }, [prs]);

  const scopedPrs = useMemo(() => {
    const q = query.trim().toLowerCase();
    return prs.filter((pr) => {
      if (!matchesSidebarView(pr, sidebarView, session)) return false;

      const authorLabel = resolveDisplayUsername(pr.author_username, pr.author_id, "");
      if (authorFilter !== "ALL" && authorLabel !== authorFilter) return false;

      if (reviewFilter === "READY" && pr.state !== "OPEN") return false;
      if (reviewFilter === "DRAFT" && pr.state !== "DRAFT") return false;
      if (reviewFilter === "VERIFIED" && pr.head_signature_status !== "VERIFIED") return false;
      if (reviewFilter === "NEEDS_REBASE" && !pr.needs_rebase) return false;

      if (!q) return true;
      return (
        pr.title.toLowerCase().includes(q) ||
        pr.source_branch.toLowerCase().includes(q) ||
        pr.target_branch.toLowerCase().includes(q) ||
        authorLabel.toLowerCase().includes(q) ||
        (pr.description ?? "").toLowerCase().includes(q) ||
        `#${pr.number}`.includes(q) ||
        String(pr.number) === q
      );
    });
  }, [authorFilter, prs, query, reviewFilter, session, sidebarView]);

  const stateCounts = useMemo(() => {
    let open = 0;
    let closed = 0;
    let merged = 0;
    for (const pr of scopedPrs) {
      if (pr.state === "OPEN" || pr.state === "DRAFT") open++;
      else if (pr.state === "CLOSED") closed++;
      else if (pr.state === "MERGED") merged++;
    }
    return { open, closed, merged, all: scopedPrs.length };
  }, [scopedPrs]);

  const visiblePrs = useMemo(() => {
    const byState = scopedPrs.filter((pr) => matchesStateTab(pr.state, stateTab));
    return [...byState].sort((a, b) => {
      if (sortOrder === "created_desc") {
        const diff = parseTimestampMs(b.created_at) - parseTimestampMs(a.created_at);
        return diff !== 0 ? diff : b.number - a.number;
      }
      if (sortOrder === "created_asc") {
        const diff = parseTimestampMs(a.created_at) - parseTimestampMs(b.created_at);
        return diff !== 0 ? diff : a.number - b.number;
      }
      const diff =
        parseTimestampMs(b.updated_at || b.created_at) -
        parseTimestampMs(a.updated_at || a.created_at);
      return diff !== 0 ? diff : b.number - a.number;
    });
  }, [scopedPrs, sortOrder, stateTab]);

  const checkSummaryByPrId = useMemo(() => {
    const map = new Map<string, LatestCommitCheckSummary | null>();
    if (workflowRuns.length === 0) return map;
    for (const pr of visiblePrs) {
      map.set(pr.id, summarizeLatestCommitChecks(workflowRuns, pr));
    }
    return map;
  }, [visiblePrs, workflowRuns]);

  const activeViewDef =
    SIDEBAR_VIEWS.find((v) => v.id === sidebarView) ?? SIDEBAR_VIEWS[0]!;

  const hasActiveFilters =
    sidebarView !== "all" ||
    authorFilter !== "ALL" ||
    reviewFilter !== "ALL" ||
    query.trim() !== "";

  const resetFilters = () => {
    setSidebarView("all");
    setStateTab("OPEN");
    setAuthorFilter("ALL");
    setReviewFilter("ALL");
    setQuery("");
  };

  if (!session.authenticated) {
    return (
      <EmptyState
        title="Sign in to review pull requests"
        description="Create an account or sign in via stravin-auth to browse stacked PRs, inspect virtualized @pierre/diffs code diffs, and post inline reviews."
        action={
          <div className="flex flex-wrap items-center justify-center gap-2">
            <Button variant="primary" onClick={() => openAuthModal("signup")}>
              Sign up
            </Button>
            <Button variant="ghost" onClick={() => openAuthModal("signin")}>
              Sign in
            </Button>
          </div>
        }
      />
    );
  }

  if (selectedPrId) {
    return (
      <PRDetailView
        repoId={repoId}
        prId={selectedPrId}
        activeTab={activePrTab ?? localPrTab}
        onTabChange={(tab) => {
          setLocalPrTab(tab);
          onSelectPrTab?.(tab);
        }}
        buildTabUrl={buildPrTabUrl ? (tab) => buildPrTabUrl(selectedPrId, tab) : undefined}
        selectedCommitSha={activePrCommitSha}
        onSelectCommitSha={(sha) => {
          if (sha) {
            setLocalPrTab("files");
          }
          onSelectPrCommitSha?.(sha);
        }}
        buildCommitDiffUrl={
          buildPrCommitUrl ? (sha) => buildPrCommitUrl(selectedPrId, sha) : undefined
        }
        onBack={() => {
          selectPr(null);
          void loadPulls();
          void loadWorkflowRuns();
        }}
        onSelectPr={(id) => selectPr(id)}
      />
    );
  }

  return (
    <div className="grid gap-6 lg:grid-cols-[210px_minmax(0,1fr)]">
      <aside aria-label="Pull request views" className="space-y-2">
        <nav className="flex flex-wrap gap-1.5 lg:flex-col lg:gap-0.5">
          {SIDEBAR_VIEWS.map((view) => {
            const active = sidebarView === view.id;
            return (
              <button
                key={view.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => setSidebarView(view.id)}
                className={`flex cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left text-sm transition-colors lg:w-full ${
                  active
                    ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                    : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                }`}
              >
                <span className="truncate">{view.label}</span>
                <span className="shrink-0 font-mono text-xs text-text-muted">
                  {sidebarCounts[view.id]}
                </span>
              </button>
            );
          })}
        </nav>
      </aside>

      <div className="min-w-0 space-y-4">
        <header className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="font-display text-lg font-semibold text-text-primary">
            {activeViewDef.heading}
          </h2>
          <Button size="sm" variant="primary" onClick={() => setCreateOpen(true)}>
            New pull request
          </Button>
        </header>

        <div>
          <input
            type="search"
            aria-label="Search pull requests"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search pull requests by title, #number, author, branch, or description…"
            className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
          />
        </div>

        {error && (
          <p
            role="alert"
            className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
          >
            {error}
          </p>
        )}

        <section
          aria-label="Pull requests list"
          className="rounded-lg border border-border-subtle bg-surface"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5">
            <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Filter by state">
              {(
                [
                  { id: "OPEN", label: "Open", count: stateCounts.open },
                  { id: "CLOSED", label: "Closed", count: stateCounts.closed },
                  { id: "MERGED", label: "Merged", count: stateCounts.merged },
                  { id: "ALL", label: "All", count: stateCounts.all },
                ] as const
              ).map((tab) => {
                const active = stateTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setStateTab(tab.id)}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md px-2.5 py-1 text-xs transition-colors ${
                      active
                        ? "bg-surface-elevated font-semibold text-text-primary"
                        : "text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    <span>{tab.label}</span>
                    <span className="font-mono text-[11px] text-text-muted">{tab.count}</span>
                  </button>
                );
              })}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <SelectMenu
                ariaLabel="Filter by author"
                prefix="Author"
                menuTitle="Filter by author"
                value={authorFilter}
                options={authorOptions}
                onChange={setAuthorFilter}
              />

              <SelectMenu
                ariaLabel="Filter by reviews"
                prefix="Reviews"
                menuTitle="Filter by review status"
                value={reviewFilter}
                options={REVIEW_FILTER_OPTIONS}
                onChange={setReviewFilter}
              />

              <SelectMenu
                ariaLabel="Sort pull requests"
                prefix="Sort"
                menuTitle="Sort pull requests"
                align="right"
                value={sortOrder}
                options={SORT_OPTIONS}
                onChange={setSortOrder}
              />
            </div>
          </div>

          {loading && prs.length === 0 ? (
            <p className="px-4 py-8 text-center text-xs text-text-muted">
              Loading pull requests…
            </p>
          ) : visiblePrs.length === 0 ? (
            <div className="p-6">
              <EmptyState
                title="No matching pull requests"
                description={
                  hasActiveFilters
                    ? "Try adjusting or clearing your search and filter selections."
                    : "Open a new pull request or switch the state tab to inspect merged or closed PRs."
                }
                action={
                  hasActiveFilters ? (
                    <Button size="sm" variant="ghost" onClick={resetFilters}>
                      Clear filters
                    </Button>
                  ) : (
                    <Button size="sm" variant="secondary" onClick={() => setCreateOpen(true)}>
                      New pull request
                    </Button>
                  )
                }
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {visiblePrs.map((pr) => {
                const authorLabel = resolveDisplayUsername(pr.author_username, pr.author_id, "");
                const { verb, iso } = prStateAction(pr);
                const relTime = formatRelativeTime(iso);
                const checkSummary = checkSummaryByPrId.get(pr.id) ?? null;
                const linkedIssues = countLinkedIssues(pr.description);
                const commentCount = pr.comment_count ?? 0;

                return (
                  <li
                    key={pr.id}
                    data-testid={`pr-row-${pr.number}`}
                    className="flex items-start justify-between gap-4 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
                  >
                    <div className="flex min-w-0 flex-1 items-start gap-3">
                      <div className="mt-0.5 shrink-0">
                        <PRStatusIcon state={pr.state} />
                      </div>

                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <button
                            type="button"
                            onClick={() => selectPr(String(pr.number))}
                            className="max-w-full cursor-pointer truncate text-left text-sm font-semibold text-text-primary transition-colors hover:text-link"
                          >
                            {pr.title}
                          </button>
                          {pr.stack_id && (
                            <Badge variant="review">
                              Stack {pr.stack_position ? `#${pr.stack_position}` : "linked"}
                            </Badge>
                          )}
                          {pr.needs_rebase && <Badge variant="warning">Needs rebase</Badge>}
                        </div>

                        <div className="flex flex-wrap items-center gap-1.5 text-xs text-text-muted">
                          <span className="font-mono text-[11px]">#{pr.number}</span>
                          {authorLabel && (
                            <>
                              <span aria-hidden="true">·</span>
                              <span className="inline-flex items-center gap-1.5">
                                <span>by</span>
                                <Avatar
                                  kind="user"
                                  src={userAvatarUrl(authorLabel)}
                                  name={authorLabel}
                                  size="xs"
                                />
                                <span className="text-text-primary">{authorLabel}</span>
                              </span>
                            </>
                          )}
                          <span>
                            {verb} {relTime}
                          </span>
                          {checkSummary && (
                            <>
                              <span aria-hidden="true">·</span>
                              <LatestChecksFraction
                                summary={checkSummary}
                                onClick={() => selectPr(String(pr.number), "checks")}
                              />
                            </>
                          )}
                        </div>
                      </div>
                    </div>

                    {(linkedIssues > 0 || commentCount > 0) && (
                      <div className="flex shrink-0 items-center gap-3 pt-0.5 text-xs text-text-muted">
                        {linkedIssues > 0 && (
                          <span
                            aria-label={`${linkedIssues} linked ${linkedIssues === 1 ? "issue" : "issues"}`}
                            title={`${linkedIssues} linked ${linkedIssues === 1 ? "issue" : "issues"}`}
                            className="inline-flex items-center gap-1 font-mono text-[11px]"
                          >
                            <LinkedIssuesIcon />
                            <span>{linkedIssues}</span>
                          </span>
                        )}
                        {commentCount > 0 && (
                          <span
                            aria-label={`${commentCount} ${commentCount === 1 ? "comment" : "comments"}`}
                            title={`${commentCount} ${commentCount === 1 ? "comment" : "comments"}`}
                            className="inline-flex items-center gap-1 font-mono text-[11px]"
                          >
                            <CommentsIcon />
                            <span>{commentCount}</span>
                          </span>
                        )}
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      </div>

      <dialog
        ref={createDialogRef}
        aria-labelledby={createTitleId}
        onClose={() => setCreateOpen(false)}
        onClick={(e) => {
          if (e.target === createDialogRef.current) setCreateOpen(false);
        }}
        className="m-auto w-[min(32rem,94vw)] overflow-visible rounded-xl border border-border-subtle bg-surface p-0 text-text-primary shadow-2xl"
      >
        <form onSubmit={handleOpenPr} className="space-y-3 p-6">
          <div className="flex items-center justify-between">
            <h1 id={createTitleId} className="font-display text-base font-semibold text-text-primary">
              Open Pull Request
            </h1>
            <Button size="sm" variant="ghost" onClick={() => setCreateOpen(false)}>
              Close
            </Button>
          </div>
          <div>
            <label htmlFor="pr-title" className="block text-xs font-medium text-text-muted">
              Title
            </label>
            <input
              id="pr-title"
              required
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="feat(auth): add passkey verification"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="pr-source" className="block text-xs font-medium text-text-muted">
                Head branch
              </label>
              <SelectMenu
                id="pr-source"
                ariaLabel="Head branch"
                menuTitle="Select head branch"
                value={sourceBranch}
                options={branchOptions}
                onChange={setSourceBranch}
                disabled={branchesLoading || branches.length === 0}
                placeholder={branchesLoading ? "Loading branches…" : "Select branch"}
                fullWidth
                className="mt-1 font-mono"
              />
            </div>
            <div>
              <label htmlFor="pr-target" className="block text-xs font-medium text-text-muted">
                Base branch
              </label>
              <SelectMenu
                id="pr-target"
                ariaLabel="Base branch"
                menuTitle="Select base branch"
                value={targetBranch}
                options={branchOptions}
                onChange={setTargetBranch}
                disabled={branchesLoading || branches.length === 0}
                placeholder={branchesLoading ? "Loading branches…" : "Select branch"}
                fullWidth
                className="mt-1 font-mono"
              />
            </div>
          </div>
          {branchValidationMessage &&
            (branchesLoading ? (
              <p role="status" className="text-xs text-text-muted">
                {branchValidationMessage}
              </p>
            ) : (
              <p
                role="alert"
                className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
              >
                {branchValidationMessage}
              </p>
            ))}
          <div>
            <label htmlFor="pr-desc" className="block text-xs font-medium text-text-muted">
              Description
            </label>
            <textarea
              id="pr-desc"
              rows={3}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setCreateOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={!canSubmitPr}>
              {creating ? "Opening…" : "Create Pull Request"}
            </Button>
          </div>
        </form>
      </dialog>
    </div>
  );
}

export default PullsPage;
