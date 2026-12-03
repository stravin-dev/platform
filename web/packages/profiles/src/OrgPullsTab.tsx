import { useCallback, useEffect, useMemo, useState, type MouseEvent as ReactMouseEvent } from "react";
import {
  Button,
  EmptyState,
  LabelsFilterMenu,
  SelectMenu,
  collectUniqueLabels,
  matchesAnyLabel,
  toggleLabelSelection,
  useAuth,
  type PRState,
  type RecentPullRequest,
  type SelectMenuOption,
  type SessionUser,
  type StravinApiClient,
  type WorkflowRun,
} from "@stravin/ui";
import {
  PullRequestListRow,
  PullRequestSidebarIcon,
  summarizeLatestCommitChecks,
  type LatestCommitCheckSummary,
  type PullRequestSidebarView,
} from "@stravin/review/list-row";

export interface OrgPullsTabProps {
  org: string;
  pulls: RecentPullRequest[];
  loading?: boolean;
  error?: string | null;
  client: StravinApiClient;
  onNavigate: (path: string) => void;
}

type SidebarView = PullRequestSidebarView;
type StateTab = "OPEN" | "CLOSED" | "MERGED" | "ALL";
type ReviewFilter = "ALL" | "READY" | "DRAFT" | "VERIFIED" | "NEEDS_REBASE";
type OrgPullSortOrder =
  | "updated_desc"
  | "created_desc"
  | "created_asc"
  | "comments_desc"
  | "title_asc"
  | "title_desc";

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

const SORT_OPTIONS: readonly SelectMenuOption<OrgPullSortOrder>[] = [
  { value: "updated_desc", label: "Recently updated" },
  { value: "created_desc", label: "Newest" },
  { value: "created_asc", label: "Oldest" },
  { value: "comments_desc", label: "Most commented" },
  { value: "title_asc", label: "Title (A-Z)" },
  { value: "title_desc", label: "Title (Z-A)" },
];

function parseTimestampMs(iso?: string): number {
  if (!iso) return 0;
  const ms = Date.parse(iso);
  return Number.isNaN(ms) ? 0 : ms;
}

function resolveAuthorLabel(pr: RecentPullRequest): string {
  const username = pr.author_username?.trim();
  if (username) return username;
  return pr.author_id?.trim() ?? "";
}

function resolvePrOwner(pr: RecentPullRequest): string {
  const owner = pr.owner_slug?.trim();
  if (owner) return owner;
  const full = pr.repo_full_name?.trim() ?? "";
  const idx = full.lastIndexOf("/");
  if (idx > 0) return full.slice(0, idx);
  return "";
}

function resolvePrRepoName(pr: RecentPullRequest): string {
  const name = pr.repo_name?.trim();
  if (name) return name;
  const full = pr.repo_full_name?.trim() ?? "";
  const idx = full.lastIndexOf("/");
  if (idx > 0 && idx < full.length - 1) return full.slice(idx + 1);
  return pr.repo_id;
}

function resolvePrRepoFullName(pr: RecentPullRequest): string {
  const full = pr.repo_full_name?.trim();
  if (full) return full;
  const owner = resolvePrOwner(pr);
  const name = resolvePrRepoName(pr);
  return owner && name ? `${owner}/${name}` : pr.repo_id;
}

function encodePathSegments(path: string): string {
  return path
    .split("/")
    .filter(Boolean)
    .map((seg) => encodeURIComponent(seg))
    .join("/");
}

function buildOrgPrPath(pr: RecentPullRequest, tab?: "checks"): string {
  const owner = resolvePrOwner(pr);
  const repo = resolvePrRepoName(pr);
  if (!owner || !repo) return "/";
  const orgUrl = encodePathSegments(owner);
  const repoUrl = encodeURIComponent(repo);
  const base = owner.includes("/")
    ? `/${orgUrl}/${repoUrl}/-/pulls`
    : `/${orgUrl}/${repoUrl}/pulls`;
  const prBase = `${base}/${encodeURIComponent(String(pr.number))}`;
  return tab ? `${prBase}/${tab}` : prBase;
}

function isAuthoredBySession(pr: RecentPullRequest, session: SessionUser): boolean {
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

function matchesSidebarView(
  pr: RecentPullRequest,
  view: SidebarView,
  session: SessionUser,
): boolean {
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
  return pr.state === "OPEN" && !authored;
}

function matchesStateTab(state: PRState, tab: StateTab): boolean {
  if (tab === "ALL") return true;
  if (tab === "OPEN") return state === "OPEN" || state === "DRAFT";
  return state === tab;
}

function isModifiedClick(event: ReactMouseEvent<HTMLAnchorElement | HTMLButtonElement>): boolean {
  return (
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey ||
    event.button !== 0
  );
}

export function OrgPullsTab({
  org,
  pulls,
  loading = false,
  error = null,
  client,
  onNavigate,
}: OrgPullsTabProps) {
  const { session } = useAuth();
  const [sidebarView, setSidebarView] = useState<SidebarView>("all");
  const [stateTab, setStateTab] = useState<StateTab>("OPEN");
  const [orgFilter, setOrgFilter] = useState<string>("ALL");
  const [repoFilter, setRepoFilter] = useState<string>("ALL");
  const [authorFilter, setAuthorFilter] = useState<string>("ALL");
  const [selectedLabels, setSelectedLabels] = useState<string[]>([]);
  const [reviewFilter, setReviewFilter] = useState<ReviewFilter>("ALL");
  const [sortOrder, setSortOrder] = useState<OrgPullSortOrder>("updated_desc");
  const [query, setQuery] = useState("");
  const [runsByRepo, setRunsByRepo] = useState<Record<string, WorkflowRun[]>>({});

  // Reset filters when navigating to a different organization
  useEffect(() => {
    setSidebarView("all");
    setStateTab("OPEN");
    setOrgFilter("ALL");
    setRepoFilter("ALL");
    setAuthorFilter("ALL");
    setSelectedLabels([]);
    setReviewFilter("ALL");
    setSortOrder("updated_desc");
    setQuery("");
  }, [org]);

  const uniqueRepoKeys = useMemo(() => {
    const keys = new Set<string>();
    for (const pr of pulls) {
      const key = resolvePrRepoFullName(pr);
      if (key) keys.add(key);
    }
    return Array.from(keys);
  }, [pulls]);

  // Best-effort fetch of workflow runs per unique repo for check fraction badges.
  useEffect(() => {
    if (
      !session.authenticated ||
      uniqueRepoKeys.length === 0 ||
      typeof client.listWorkflowRuns !== "function"
    ) {
      setRunsByRepo({});
      return;
    }

    let cancelled = false;
    void Promise.allSettled(
      uniqueRepoKeys.map(async (repoKey) => {
        const runs = await client.listWorkflowRuns(repoKey);
        return [repoKey, runs] as const;
      }),
    ).then((results) => {
      if (cancelled) return;
      const next: Record<string, WorkflowRun[]> = {};
      for (const res of results) {
        if (res.status === "fulfilled") {
          next[res.value[0]] = res.value[1];
        }
      }
      setRunsByRepo(next);
    });

    return () => {
      cancelled = true;
    };
  }, [client, session.authenticated, uniqueRepoKeys]);

  const orgOptions = useMemo<readonly SelectMenuOption<string>[]>(() => {
    const seen = new Set<string>();
    const orgs: string[] = [];
    for (const pr of pulls) {
      const owner = resolvePrOwner(pr);
      if (owner && !seen.has(owner)) {
        seen.add(owner);
        orgs.push(owner);
      }
    }
    orgs.sort((a, b) => a.localeCompare(b));
    return [
      { value: "ALL", label: "All organizations" },
      ...orgs.map((slug) => ({ value: slug, label: slug })),
    ];
  }, [pulls]);

  const repoOptions = useMemo<readonly SelectMenuOption<string>[]>(() => {
    const seen = new Set<string>();
    const repos: string[] = [];
    for (const pr of pulls) {
      const owner = resolvePrOwner(pr);
      if (orgFilter !== "ALL" && owner !== orgFilter) continue;
      const fullName = resolvePrRepoFullName(pr);
      if (fullName && !seen.has(fullName)) {
        seen.add(fullName);
        repos.push(fullName);
      }
    }
    repos.sort((a, b) => a.localeCompare(b));
    return [
      { value: "ALL", label: "All repositories" },
      ...repos.map((fullName) => ({ value: fullName, label: fullName })),
    ];
  }, [orgFilter, pulls]);

  const handleOrgFilterChange = (nextOrg: string) => {
    setOrgFilter(nextOrg);
    if (nextOrg !== "ALL" && repoFilter !== "ALL") {
      const stillMatches = pulls.some(
        (pr) =>
          resolvePrOwner(pr) === nextOrg &&
          resolvePrRepoFullName(pr) === repoFilter,
      );
      if (!stillMatches) {
        setRepoFilter("ALL");
      }
    }
  };

  const authorOptions = useMemo<readonly SelectMenuOption<string>[]>(() => {
    const seen = new Set<string>();
    const authors: string[] = [];
    for (const pr of pulls) {
      const label = resolveAuthorLabel(pr);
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
  }, [pulls]);

  const sidebarCounts = useMemo<Record<SidebarView, number>>(() => {
    const counts: Record<SidebarView, number> = {
      all: pulls.length,
      authored: 0,
      involves: 0,
      review_requests: 0,
    };
    for (const pr of pulls) {
      if (matchesSidebarView(pr, "authored", session)) counts.authored++;
      if (matchesSidebarView(pr, "involves", session)) counts.involves++;
      if (matchesSidebarView(pr, "review_requests", session)) counts.review_requests++;
    }
    return counts;
  }, [pulls, session]);

  const availableLabels = useMemo(() => collectUniqueLabels(pulls), [pulls]);

  const handleToggleLabel = useCallback((labelName: string) => {
    setSelectedLabels((prev) => toggleLabelSelection(prev, labelName));
  }, []);

  const scopedPrs = useMemo(() => {
    const q = query.trim().toLowerCase();
    return pulls.filter((pr) => {
      if (!matchesSidebarView(pr, sidebarView, session)) return false;

      const owner = resolvePrOwner(pr);
      if (orgFilter !== "ALL" && owner !== orgFilter) return false;

      const fullName = resolvePrRepoFullName(pr);
      if (repoFilter !== "ALL" && fullName !== repoFilter) return false;

      const authorLabel = resolveAuthorLabel(pr);
      if (authorFilter !== "ALL" && authorLabel !== authorFilter) return false;

      if (!matchesAnyLabel(pr.labels, selectedLabels)) return false;

      if (reviewFilter === "READY" && pr.state !== "OPEN") return false;
      if (reviewFilter === "DRAFT" && pr.state !== "DRAFT") return false;
      if (reviewFilter === "VERIFIED" && pr.head_signature_status !== "VERIFIED") return false;
      if (reviewFilter === "NEEDS_REBASE" && !pr.needs_rebase) return false;

      if (!q) return true;
      return (
        pr.title.toLowerCase().includes(q) ||
        fullName.toLowerCase().includes(q) ||
        pr.source_branch.toLowerCase().includes(q) ||
        pr.target_branch.toLowerCase().includes(q) ||
        authorLabel.toLowerCase().includes(q) ||
        (pr.description ?? "").toLowerCase().includes(q) ||
        `#${pr.number}`.includes(q) ||
        String(pr.number) === q
      );
    });
  }, [authorFilter, orgFilter, pulls, query, repoFilter, reviewFilter, selectedLabels, session, sidebarView]);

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
      if (sortOrder === "comments_desc") {
        const diff = (b.comment_count ?? 0) - (a.comment_count ?? 0);
        if (diff !== 0) return diff;
        return parseTimestampMs(b.updated_at || b.created_at) - parseTimestampMs(a.updated_at || a.created_at);
      }
      if (sortOrder === "title_asc") {
        const diff = a.title.localeCompare(b.title, undefined, {
          numeric: true,
          sensitivity: "base",
        });
        return diff !== 0 ? diff : a.number - b.number;
      }
      if (sortOrder === "title_desc") {
        const diff = b.title.localeCompare(a.title, undefined, {
          numeric: true,
          sensitivity: "base",
        });
        return diff !== 0 ? diff : b.number - a.number;
      }
      const diff =
        parseTimestampMs(b.updated_at || b.created_at) -
        parseTimestampMs(a.updated_at || a.created_at);
      return diff !== 0 ? diff : b.number - a.number;
    });
  }, [scopedPrs, sortOrder, stateTab]);

  const checkSummaryByPrId = useMemo(() => {
    const map = new Map<string, LatestCommitCheckSummary | null>();
    for (const pr of visiblePrs) {
      const repoKey = resolvePrRepoFullName(pr);
      const runs = runsByRepo[repoKey];
      if (runs && runs.length > 0) {
        map.set(pr.id, summarizeLatestCommitChecks(runs, pr));
      }
    }
    return map;
  }, [runsByRepo, visiblePrs]);

  const activeViewDef =
    SIDEBAR_VIEWS.find((v) => v.id === sidebarView) ?? SIDEBAR_VIEWS[0]!;

  const hasActiveFilters =
    sidebarView !== "all" ||
    orgFilter !== "ALL" ||
    repoFilter !== "ALL" ||
    authorFilter !== "ALL" ||
    selectedLabels.length > 0 ||
    reviewFilter !== "ALL" ||
    query.trim() !== "";

  const resetFilters = () => {
    setSidebarView("all");
    setStateTab("OPEN");
    setOrgFilter("ALL");
    setRepoFilter("ALL");
    setAuthorFilter("ALL");
    setSelectedLabels([]);
    setReviewFilter("ALL");
    setQuery("");
  };

  return (
    <div
      data-testid="org-pulls-layout"
      className="grid w-full gap-6 lg:grid-cols-[210px_minmax(0,1fr)]"
    >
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
                <span className="flex min-w-0 items-center gap-2">
                  <PullRequestSidebarIcon view={view.id} />
                  <span className="truncate">{view.label}</span>
                </span>
                <span className="shrink-0 font-mono text-xs text-text-muted">
                  {sidebarCounts[view.id]}
                </span>
              </button>
            );
          })}
        </nav>
      </aside>

      <div className="min-w-0 space-y-4">
        <header
          data-testid="org-pulls-header-row"
          className="flex min-h-8 flex-wrap items-center justify-between gap-3"
        >
          <h2 className="font-display text-lg font-semibold text-text-primary">
            {activeViewDef.heading}
          </h2>
          {hasActiveFilters && (
            <Button size="sm" variant="ghost" onClick={resetFilters}>
              Clear filters
            </Button>
          )}
        </header>

        <div>
          <input
            type="search"
            aria-label="Search pull requests"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search pull requests by title, org/repo, #number, author, branch, or description…"
            className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
          />
        </div>

        {error && (
          <p
            role="alert"
            className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3 py-2 text-xs text-danger-fg"
          >
            {error}
          </p>
        )}

        <section
          aria-label="Organization pull requests list"
          className="rounded-lg border border-border-subtle bg-surface"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5">
            <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Filter by state">
              {(
                [
                  { id: "OPEN", label: "Open", count: stateCounts.open },
                  { id: "CLOSED", label: "Closed", count: stateCounts.closed },
                  { id: "MERGED", label: "Merged", count: stateCounts.merged },
                  { id: "ALL", label: "All", count: stateCounts.all },
                ] as const
              ).map((item) => {
                const active = stateTab === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setStateTab(item.id)}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md px-2.5 py-1 text-xs transition-colors ${
                      active
                        ? "bg-surface-elevated font-semibold text-text-primary"
                        : "text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    <span>{item.label}</span>
                    <span className="font-mono text-[11px] text-text-muted">{item.count}</span>
                  </button>
                );
              })}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <SelectMenu
                ariaLabel="Filter by organization"
                prefix="Org"
                menuTitle="Filter by organization"
                value={orgFilter}
                options={orgOptions}
                onChange={handleOrgFilterChange}
              />

              <SelectMenu
                ariaLabel="Filter by repository"
                prefix="Repo"
                menuTitle="Filter by repository"
                value={repoFilter}
                options={repoOptions}
                onChange={setRepoFilter}
              />

              <SelectMenu
                ariaLabel="Filter by author"
                prefix="Author"
                menuTitle="Filter by author"
                value={authorFilter}
                options={authorOptions}
                onChange={setAuthorFilter}
              />

              <LabelsFilterMenu
                labels={availableLabels}
                selected={selectedLabels}
                onChange={setSelectedLabels}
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

          {loading && pulls.length === 0 ? (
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
                    : "No pull requests match the selected state across this organization and its sub-organizations."
                }
                action={
                  hasActiveFilters ? (
                    <Button size="sm" variant="secondary" onClick={resetFilters}>
                      Clear filters
                    </Button>
                  ) : undefined
                }
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {visiblePrs.map((pr) => {
                const fullName = resolvePrRepoFullName(pr);
                const prHref = buildOrgPrPath(pr);
                const checksHref = buildOrgPrPath(pr, "checks");
                return (
                  <PullRequestListRow
                    key={`${fullName}#${pr.id}`}
                    pr={pr}
                    repoLabel={fullName}
                    checkSummary={checkSummaryByPrId.get(pr.id) ?? null}
                    activeLabels={selectedLabels}
                    onToggleLabel={handleToggleLabel}
                    href={prHref}
                    onOpenPr={(event) => {
                      if (isModifiedClick(event)) return;
                      event.preventDefault();
                      onNavigate(prHref);
                    }}
                    checksHref={checksHref}
                    onOpenChecks={(event) => {
                      if (isModifiedClick(event)) return;
                      event.preventDefault();
                      onNavigate(checksHref);
                    }}
                    testId={`org-pr-row-${pr.number}`}
                  />
                );
              })}
            </ul>
          )}
        </section>
      </div>
    </div>
  );
}
