import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type FormEvent,
  type MouseEvent as ReactMouseEvent,
} from "react";
import {
  Avatar,
  Badge,
  Button,
  ConventionalTitle,
  EmptyState,
  HighlightedSearchInput,
  HighlightedSearchQuery,
  buildCodePath,
  buildCommitPath,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type CodeSearchHit,
  type PRState,
  type RecentPullRequest,
  type RepositoryItem,
  type SearchCategory,
  type SearchCommit,
  type SearchMatchLine,
  type SearchOrganization,
  type UnifiedSearchResponse,
  type WorkflowRun,
  type PublicUserSummary,
} from "@stravin/ui";

export interface SearchPageProps {
  initialQuery?: string;
  initialType?: SearchCategory;
  onNavigate?: (path: string) => void;
}

interface CategoryDef {
  id: SearchCategory;
  label: string;
  singular: string;
  plural: string;
  countKey: keyof UnifiedSearchResponse["counts"];
}

const CATEGORIES: readonly CategoryDef[] = [
  { id: "code", label: "Code", singular: "code match", plural: "code matches", countKey: "code" },
  { id: "prs", label: "Pull requests", singular: "pull request", plural: "pull requests", countKey: "pull_requests" },
  { id: "actions", label: "Actions", singular: "workflow run", plural: "workflow runs", countKey: "actions" },
  { id: "repos", label: "Repositories", singular: "repository", plural: "repositories", countKey: "repositories" },
  { id: "commits", label: "Commits", singular: "commit", plural: "commits", countKey: "commits" },
  { id: "orgs", label: "Organizations", singular: "organization", plural: "organizations", countKey: "organizations" },
  { id: "users", label: "Users", singular: "user", plural: "users", countKey: "users" },
];

function splitFullName(fullName: string): { org: string; repo: string } | null {
  const trimmed = fullName.trim().replace(/^\/+|\/+$/g, "");
  const idx = trimmed.lastIndexOf("/");
  if (idx <= 0 || idx >= trimmed.length - 1) return null;
  return { org: trimmed.slice(0, idx), repo: trimmed.slice(idx + 1) };
}

function buildPrUrl(org: string, repo: string, prNumber: number | string): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const base = org.includes("/")
    ? `/${orgUrl}/${repoUrl}/-/pulls`
    : `/${orgUrl}/${repoUrl}/pulls`;
  return `${base}/${encodeURIComponent(String(prNumber))}`;
}

function buildRunUrl(org: string, repo: string, runId: string): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const base = org.includes("/")
    ? `/${orgUrl}/${repoUrl}/-/actions`
    : `/${orgUrl}/${repoUrl}/actions`;
  return `${base}/runs/${encodeURIComponent(runId)}`;
}

function buildSearchUrl(query: string, type: SearchCategory): string {
  const params = new URLSearchParams();
  if (query.trim()) params.set("q", query.trim());
  params.set("type", type);
  return `/search?${params.toString()}`;
}

function removeQualifierFromQuery(query: string, keys: readonly string[]): string {
  const pattern = new RegExp(`(?:^|\\s)(?:${keys.join("|")}):(?:"[^"]*"|\\S+)`, "gi");
  return query.replace(pattern, " ").replace(/\s+/g, " ").trim();
}

function upsertQualifierInQuery(query: string, key: string, value: string): string {
  const cleaned = removeQualifierFromQuery(query, [key]);
  const formatted = /\s/.test(value) ? `${key}:"${value}"` : `${key}:${value}`;
  return cleaned ? `${formatted} ${cleaned}` : formatted;
}

function formatRelativeTime(iso: string): string {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (diffSec < 60) return "just now";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  return new Date(ms).toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function primaryLanguage(repo: RepositoryItem): string | null {
  if (!repo.languages) return null;
  let best: string | null = null;
  let bestBytes = -1;
  for (const [lang, bytes] of Object.entries(repo.languages)) {
    if (bytes > bestBytes) {
      best = lang;
      bestBytes = bytes;
    }
  }
  return best;
}

function HighlightedSnippet({ line }: { line: SearchMatchLine }) {
  const text = line.line_text || line.snippet || "";
  const start = Math.max(0, Math.min(line.match_start_col, text.length));
  const end = Math.max(start, Math.min(line.match_end_col, text.length));

  if (end <= start) {
    return <span className="font-mono text-xs text-text-primary">{text}</span>;
  }

  return (
    <span className="font-mono text-xs text-text-primary">
      <span>{text.slice(0, start)}</span>
      <mark className="rounded bg-accent-index/30 px-0.5 text-text-primary">
        {text.slice(start, end)}
      </mark>
      <span>{text.slice(end)}</span>
    </span>
  );
}

function CategoryIcon({ category }: { category: SearchCategory }) {
  const cls = "h-4 w-4 shrink-0";
  switch (category) {
    case "code":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <path d="M5.5 4.5 2 8l3.5 3.5M10.5 4.5 14 8l-3.5 3.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "prs":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <circle cx="4.5" cy="3.5" r="1.75" />
          <circle cx="4.5" cy="12.5" r="1.75" />
          <circle cx="11.5" cy="12.5" r="1.75" />
          <path d="M4.5 5.25v5.5M11.5 10.75V6.5a2 2 0 0 0-2-2H8" strokeLinecap="round" />
        </svg>
      );
    case "actions":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="6" />
          <path d="M6.75 5.5 10.75 8l-4 2.5v-5Z" fill="currentColor" stroke="none" />
        </svg>
      );
    case "repos":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <path d="M3 2.75A1.25 1.25 0 0 1 4.25 1.5h7.5A1.25 1.25 0 0 1 13 2.75v10.5a1.25 1.25 0 0 1-1.25 1.25h-7.5A1.25 1.25 0 0 1 3 13.25V2.75Z" />
          <path d="M5.5 5h5M5.5 8h5M5.5 11h3" strokeLinecap="round" />
        </svg>
      );
    case "commits":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="2.75" />
          <path d="M1.5 8h3.75M10.75 8h3.75" strokeLinecap="round" />
        </svg>
      );
    case "orgs":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <path d="M2.5 13.5V4a1 1 0 0 1 1-1h5a1 1 0 0 1 1 1v9.5M9.5 6.5h3a1 1 0 0 1 1 1v6M1.5 13.5h13" strokeLinecap="round" />
        </svg>
      );
    case "users":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className={cls}>
          <circle cx="8" cy="5.5" r="2.75" />
          <path d="M2.75 13.75a5.25 5.25 0 0 1 10.5 0" strokeLinecap="round" />
        </svg>
      );
  }
}

function PRStateIcon({ state }: { state: PRState }) {
  if (state === "MERGED") {
    return (
      <svg aria-label="Merged pull request" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-accent-review">
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="11.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path d="M4.5 5.25V10.75M4.5 5.25C4.5 8 7.5 8.5 9.75 10.6" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      </svg>
    );
  }
  if (state === "CLOSED") {
    return (
      <svg aria-label="Closed pull request" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-rivet-terracotta">
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path d="M4.5 5.25V10.75M11.5 7.75V10.75M9.75 2.5L13.25 6M13.25 2.5L9.75 6" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      </svg>
    );
  }
  if (state === "DRAFT") {
    return (
      <svg aria-label="Draft pull request" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-text-muted">
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path d="M4.5 5.25V10.75M11.5 6.5V10.75" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2 2" strokeLinecap="round" />
      </svg>
    );
  }
  return (
    <svg aria-label="Open pull request" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-glacier-mint">
      <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <path d="M4.5 5.25V10.75M11.5 10.75V6.25C11.5 4.75 10.25 3.5 8.75 3.5H7.5M9.25 2L7.5 3.5L9.25 5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function ActionStatusIcon({ run }: { run: WorkflowRun }) {
  if (run.status === "IN_PROGRESS") {
    return (
      <svg aria-label="In progress" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 animate-spin text-accent-index">
        <circle cx="8" cy="8" r="6.5" stroke="currentColor" strokeOpacity="0.25" strokeWidth="1.8" />
        <path d="M14.5 8A6.5 6.5 0 0 0 8 1.5" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
      </svg>
    );
  }
  if (run.status === "QUEUED") {
    return (
      <svg aria-label="Queued" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-text-muted">
        <circle cx="8" cy="8" r="6.5" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="8" cy="8" r="2.2" fill="currentColor" />
      </svg>
    );
  }
  if (run.status === "CANCELLED" || run.conclusion === "CANCELLED") {
    return (
      <svg aria-label="Cancelled" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-text-muted">
        <circle cx="8" cy="8" r="7" fill="currentColor" fillOpacity="0.14" stroke="currentColor" strokeWidth="1.5" />
        <path d="M8 4.8V8.6" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
        <circle cx="8" cy="11.2" r="0.9" fill="currentColor" />
      </svg>
    );
  }
  if (run.conclusion === "SUCCESS") {
    return (
      <svg aria-label="Success" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-strata-teal">
        <circle cx="8" cy="8" r="7" fill="currentColor" fillOpacity="0.16" stroke="currentColor" strokeWidth="1.5" />
        <path d="M5 8.2L7.1 10.3L11.2 5.8" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  return (
    <svg aria-label="Failure" viewBox="0 0 16 16" fill="none" className="h-4 w-4 shrink-0 text-accent-fg">
      <circle cx="8" cy="8" r="7" fill="currentColor" fillOpacity="0.16" stroke="currentColor" strokeWidth="1.5" />
      <path d="M5.6 5.6L10.4 10.4M10.4 5.6L5.6 10.4" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
    </svg>
  );
}

export function SearchPage({
  initialQuery = "",
  initialType = "code",
  onNavigate,
}: SearchPageProps) {
  const { client } = useAuth();
  const [queryInput, setQueryInput] = useState(initialQuery);
  const [executedQuery, setExecutedQuery] = useState(initialQuery);
  useDocumentTitle(formatDocumentTitle(executedQuery, "Search"));
  const [activeCategory, setActiveCategory] = useState<SearchCategory>(initialType);
  const [repoVisibilityFilter, setRepoVisibilityFilter] = useState<"all" | "public" | "private">("all");
  const [response, setResponse] = useState<UnifiedSearchResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setQueryInput(initialQuery);
    setExecutedQuery(initialQuery);
  }, [initialQuery]);

  useEffect(() => {
    setActiveCategory(initialType);
  }, [initialType]);

  const executeSearch = useCallback(
    async (q: string, category: SearchCategory) => {
      const trimmed = q.trim();
      if (!trimmed) {
        setResponse(null);
        setError(null);
        setLoading(false);
        return;
      }
      setLoading(true);
      setError(null);
      try {
        const res = await client.unifiedSearch(trimmed, category);
        setResponse(res);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Search failed");
        setResponse(null);
      } finally {
        setLoading(false);
      }
    },
    [client],
  );

  useEffect(() => {
    void executeSearch(executedQuery, activeCategory);
  }, [executedQuery, activeCategory, executeSearch]);

  const navigateTo = useCallback(
    (path: string, event?: ReactMouseEvent<HTMLAnchorElement>) => {
      if (event) {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) {
          return;
        }
        event.preventDefault();
      }
      if (onNavigate) {
        onNavigate(path);
      } else if (typeof window !== "undefined") {
        window.history.pushState(null, "", path);
        window.dispatchEvent(new PopStateEvent("popstate"));
      }
    },
    [onNavigate],
  );

  const commitQuery = useCallback(
    (nextQuery: string, nextCategory: SearchCategory = activeCategory) => {
      const trimmed = nextQuery.trim();
      setQueryInput(trimmed);
      setExecutedQuery(trimmed);
      setActiveCategory(nextCategory);
      if (onNavigate) {
        onNavigate(buildSearchUrl(trimmed, nextCategory));
      }
    },
    [activeCategory, onNavigate],
  );

  const handleSubmit = (event: FormEvent) => {
    event.preventDefault();
    commitQuery(queryInput, activeCategory);
  };

  const handleSwitchCategory = (cat: SearchCategory) => {
    setActiveCategory(cat);
    if (onNavigate && executedQuery.trim()) {
      onNavigate(buildSearchUrl(executedQuery, cat));
    }
  };

  const handleRemoveScopeChip = (keys: readonly string[]) => {
    const next = removeQualifierFromQuery(executedQuery, keys);
    commitQuery(next, activeCategory);
  };

  const handleApplyFacet = (key: string, value: string) => {
    const next = upsertQualifierInQuery(executedQuery, key, value);
    commitQuery(next, activeCategory);
  };

  const scopeChips = useMemo(() => {
    const p = response?.parsed;
    if (!p) return [];
    const chips: Array<{ id: string; label: string; removeKeys: string[] }> = [];
    if (p.repo) chips.push({ id: "repo", label: `in ${p.repo}`, removeKeys: ["repo"] });
    if (p.org) chips.push({ id: "org", label: `org:${p.org}`, removeKeys: ["org", "owner"] });
    if (p.lang) chips.push({ id: "lang", label: `lang:${p.lang}`, removeKeys: ["lang", "language"] });
    if (p.path) chips.push({ id: "path", label: `path:${p.path}`, removeKeys: ["path"] });
    if (p.branch) chips.push({ id: "branch", label: `branch:${p.branch}`, removeKeys: ["branch", "ref"] });
    if (p.state) chips.push({ id: "state", label: `state:${p.state}`, removeKeys: ["state", "is"] });
    if (p.status) chips.push({ id: "status", label: `status:${p.status}`, removeKeys: ["status"] });
    return chips;
  }, [response]);

  const filteredRepos = useMemo(() => {
    const repos = response?.repositories ?? [];
    if (repoVisibilityFilter === "all") return repos;
    return repos.filter((r) => r.visibility === repoVisibilityFilter);
  }, [repoVisibilityFilter, response]);

  const activeCategoryDef =
    CATEGORIES.find((c) => c.id === activeCategory) ?? CATEGORIES[0]!;

  const activeResultCount = useMemo(() => {
    if (!response) return 0;
    if (activeCategory === "repos") return filteredRepos.length;
    return response.counts[activeCategoryDef.countKey] ?? 0;
  }, [activeCategory, activeCategoryDef, filteredRepos.length, response]);

  const otherCategoryMatches = useMemo(() => {
    if (!response) return [];
    return CATEGORIES.filter(
      (cat) => cat.id !== activeCategory && (response.counts[cat.countKey] ?? 0) > 0,
    ).map((cat) => ({
      category: cat,
      count: response.counts[cat.countKey] ?? 0,
    }));
  }, [activeCategory, response]);

  // Contextual facets derived from returned items
  const codeFacets = useMemo(() => {
    const langs = new Map<string, number>();
    const repos = new Map<string, number>();
    const branches = new Map<string, number>();
    for (const hit of response?.code ?? []) {
      if (hit.language) langs.set(hit.language, (langs.get(hit.language) ?? 0) + 1);
      if (hit.repo_id) repos.set(hit.repo_id, (repos.get(hit.repo_id) ?? 0) + 1);
      const b = hit.ref_name.replace(/^refs\/heads\//, "");
      if (b) branches.set(b, (branches.get(b) ?? 0) + 1);
    }
    return {
      langs: [...langs.entries()].sort((a, b) => b[1] - a[1]),
      repos: [...repos.entries()].sort((a, b) => b[1] - a[1]),
      branches: [...branches.entries()].sort((a, b) => b[1] - a[1]),
    };
  }, [response]);

  const prRepoFacets = useMemo(() => {
    const repos = new Map<string, number>();
    for (const pr of response?.pull_requests ?? []) {
      const fn = pr.repo_full_name || pr.repo_id;
      if (fn) repos.set(fn, (repos.get(fn) ?? 0) + 1);
    }
    return [...repos.entries()].sort((a, b) => b[1] - a[1]);
  }, [response]);

  const actionRepoFacets = useMemo(() => {
    const repos = new Map<string, number>();
    for (const r of response?.actions ?? []) {
      if (r.repo_id) repos.set(r.repo_id, (repos.get(r.repo_id) ?? 0) + 1);
    }
    return [...repos.entries()].sort((a, b) => b[1] - a[1]);
  }, [response]);

  const repoLanguageFacets = useMemo(() => {
    const langs = new Map<string, number>();
    for (const repo of response?.repositories ?? []) {
      const lang = primaryLanguage(repo);
      if (lang) langs.set(lang, (langs.get(lang) ?? 0) + 1);
    }
    return [...langs.entries()].sort((a, b) => b[1] - a[1]);
  }, [response]);

  const renderCodeRow = (hit: CodeSearchHit) => {
    const branchLabel = hit.ref_name.replace(/^refs\/heads\//, "") || "main";
    const coords = splitFullName(hit.repo_id);
    const fileHref = coords
      ? buildCodePath(coords.org, coords.repo, "blob", branchLabel, hit.path)
      : undefined;

    return (
      <article
        key={`${hit.repo_id}:${hit.ref_name}:${hit.path}:${hit.commit_oid}`}
        className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
      >
        <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface/70 px-3 py-2 text-xs">
          <div className="flex min-w-0 items-center gap-1.5 font-mono">
            {fileHref ? (
              <a
                href={fileHref}
                onClick={(e) => navigateTo(fileHref, e)}
                className="flex min-w-0 items-center gap-1.5 text-link hover:underline"
              >
                <span className="shrink-0 text-accent-index">{hit.repo_id}</span>
                <span className="text-text-muted">/</span>
                <span className="truncate font-medium">{hit.path}</span>
              </a>
            ) : (
              <>
                <span className="text-accent-index">{hit.repo_id}</span>
                <span className="text-text-muted">/</span>
                <span className="truncate font-medium text-text-primary">{hit.path}</span>
              </>
            )}
          </div>
          <div className="flex items-center gap-1.5">
            {hit.language && <Badge variant="index">{hit.language}</Badge>}
            {branchLabel && <Badge variant="neutral">{branchLabel}</Badge>}
          </div>
        </header>

        <ul className="divide-y divide-border-subtle/50 bg-canvas">
          {hit.lines.map((line) => (
            <li
              key={`${hit.path}:${line.line_number}`}
              className="flex items-start gap-3 px-3 py-1.5 hover:bg-surface-elevated/50"
            >
              <span className="w-10 shrink-0 select-none text-right font-mono text-[11px] text-text-muted">
                {line.line_number}
              </span>
              <div className="min-w-0 flex-1 overflow-x-auto whitespace-pre">
                <HighlightedSnippet line={line} />
              </div>
            </li>
          ))}
        </ul>
      </article>
    );
  };

  const renderPullRequestRow = (pr: RecentPullRequest) => {
    const repoLabel =
      pr.repo_full_name ||
      (pr.owner_slug && pr.repo_name ? `${pr.owner_slug}/${pr.repo_name}` : pr.repo_id);
    const coords =
      pr.owner_slug && pr.repo_name
        ? { org: pr.owner_slug, repo: pr.repo_name }
        : splitFullName(repoLabel);
    const href = coords ? buildPrUrl(coords.org, coords.repo, pr.number || pr.id) : undefined;
    const author = pr.author_username || pr.author_id || "unknown";
    const commentCount = pr.comment_count ?? 0;

    return (
      <div
        key={pr.id}
        className="flex items-start gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
      >
        <div className="pt-0.5">
          <PRStateIcon state={pr.state} />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-2">
            {href ? (
              <a
                href={href}
                onClick={(e) => navigateTo(href, e)}
                className="text-sm font-semibold text-text-primary hover:text-link hover:underline"
              >
                <ConventionalTitle text={pr.title} />
              </a>
            ) : (
              <span className="text-sm font-semibold text-text-primary">
                <ConventionalTitle text={pr.title} />
              </span>
            )}
            <Badge variant={pr.state === "MERGED" ? "review" : "neutral"}>{pr.state}</Badge>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-muted">
            <span className="font-mono text-text-primary/80">
              {repoLabel}#{pr.number}
            </span>
            <span>·</span>
            <span>opened by {author}</span>
            <span>·</span>
            <span>{formatRelativeTime(pr.updated_at || pr.created_at)}</span>
            {commentCount > 0 && (
              <>
                <span>·</span>
                <span>
                  {commentCount} comment{commentCount === 1 ? "" : "s"}
                </span>
              </>
            )}
          </div>
        </div>
      </div>
    );
  };

  const renderActionRow = (run: WorkflowRun) => {
    const coords = splitFullName(run.repo_id);
    const href = coords ? buildRunUrl(coords.org, coords.repo, run.id) : undefined;
    const branch = run.ref_name.replace(/^refs\/heads\//, "");
    const title = run.commit_title || run.workflow_name || run.workflow_path || "Workflow run";
    const workflowLabel = run.workflow_name || run.workflow_path || "Workflow";
    const actor = run.actor_name || run.actor_id || "system";

    return (
      <div
        key={run.id}
        className="flex items-start gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
      >
        <div className="pt-0.5">
          <ActionStatusIcon run={run} />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            {href ? (
              <a
                href={href}
                onClick={(e) => navigateTo(href, e)}
                className="text-sm font-semibold text-text-primary hover:text-link hover:underline"
              >
                <ConventionalTitle text={title} />
              </a>
            ) : (
              <span className="text-sm font-semibold text-text-primary">
                <ConventionalTitle text={title} />
              </span>
            )}
            {branch && <Badge variant="neutral">{branch}</Badge>}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-muted">
            <span className="font-medium text-text-primary/80">
              {workflowLabel}
              {run.run_number ? ` #${run.run_number}` : ""}
            </span>
            <span>·</span>
            <span className="font-mono">{run.repo_id}</span>
            <span>·</span>
            <span>by {actor}</span>
            <span>·</span>
            <span>{formatRelativeTime(run.created_at)}</span>
          </div>
        </div>
      </div>
    );
  };

  const renderRepoRow = (repo: RepositoryItem) => {
    const fullName = repo.full_name || `${repo.owner_slug}/${repo.name}`;
    const href = `/${encodePathSegments(repo.owner_slug)}/${encodeURIComponent(repo.name)}`;
    const lang = primaryLanguage(repo);

    return (
      <div
        key={repo.id || fullName}
        className="flex items-start justify-between gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
      >
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <a
              href={href}
              onClick={(e) => navigateTo(href, e)}
              className="font-mono text-sm font-semibold text-link hover:underline"
            >
              {fullName}
            </a>
            <Badge variant={repo.visibility === "private" ? "neutral" : "gate"}>
              {repo.visibility}
            </Badge>
          </div>
          {repo.description && (
            <p className="mt-1 text-xs text-text-muted">{repo.description}</p>
          )}
          <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-text-muted">
            {lang && <span className="font-mono text-text-primary/80">{lang}</span>}
            {repo.updated_at && <span>Updated {formatRelativeTime(repo.updated_at)}</span>}
          </div>
        </div>
      </div>
    );
  };

  const renderCommitRow = (commit: SearchCommit) => {
    const href = buildCommitPath(commit.owner_slug, commit.repo_name, commit.oid);
    return (
      <div
        key={`${commit.repo_full_name}:${commit.oid}`}
        className="flex items-start justify-between gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
      >
        <div className="min-w-0 flex-1">
          <a
            href={href}
            onClick={(e) => navigateTo(href, e)}
            className="text-sm font-semibold text-text-primary hover:text-link hover:underline"
          >
            <ConventionalTitle text={commit.subject} />
          </a>
          <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-muted">
            <span className="font-mono text-text-primary/80">{commit.repo_full_name}</span>
            <span>·</span>
            <span>{commit.author_name}</span>
            {commit.author_time && (
              <>
                <span>·</span>
                <span>committed {formatRelativeTime(commit.author_time)}</span>
              </>
            )}
          </div>
        </div>
        <a
          href={href}
          onClick={(e) => navigateTo(href, e)}
          className="shrink-0 rounded border border-border-subtle bg-canvas px-2 py-1 font-mono text-xs text-link hover:border-accent-fg/60"
        >
          {commit.short_oid || commit.oid.slice(0, 7)}
        </a>
      </div>
    );
  };

  const renderOrgRow = (org: SearchOrganization) => {
    const href = `/${encodePathSegments(org.full_path || org.slug)}`;
    return (
      <div
        key={org.id || org.full_path}
        className="flex items-start gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
      >
        <Avatar
          kind="org"
          src={org.avatar_url}
          seed={org.full_path || org.slug}
          name={org.display_name || org.slug}
          size="md"
        />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-2">
            <a
              href={href}
              onClick={(e) => navigateTo(href, e)}
              className="text-sm font-semibold text-link hover:underline"
            >
              {org.display_name || org.slug}
            </a>
            <span className="font-mono text-xs text-text-muted">{org.full_path || org.slug}</span>
          </div>
          {org.description && (
            <p className="mt-1 text-xs text-text-muted">{org.description}</p>
          )}
        </div>
      </div>
    );
  };

  const renderUserRow = (user: PublicUserSummary) => {
    const href = `/${encodeURIComponent(user.username)}`;
    return (
      <div
        key={user.username}
        className="flex items-start gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
      >
        <Avatar
          kind="user"
          src={user.avatar_url}
          seed={user.username}
          name={user.display_name || user.username}
          size="md"
        />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-2">
            <a
              href={href}
              onClick={(e) => navigateTo(href, e)}
              className="text-sm font-semibold text-link hover:underline"
            >
              {user.display_name || user.username}
            </a>
            <span className="font-mono text-xs text-text-muted">@{user.username}</span>
          </div>
          {user.bio && <p className="mt-1 text-xs text-text-muted">{user.bio}</p>}
        </div>
      </div>
    );
  };

  const renderEmptyCategoryState = () => (
    <div className="rounded-lg border border-border-subtle bg-surface px-6 py-10 text-center">
      <h2 className="font-display text-base font-semibold text-text-primary">
        Your search did not match any {activeCategoryDef.label.toLowerCase()}
      </h2>
      {executedQuery.trim() && (
        <p className="mt-1.5 font-mono text-xs">
          <HighlightedSearchQuery query={executedQuery.trim()} />
        </p>
      )}
      {otherCategoryMatches.length > 0 ? (
        <p className="mt-2 text-xs text-text-muted">
          However we found{" "}
          {otherCategoryMatches.map((entry, idx) => {
            const label =
              entry.count === 1 ? entry.category.singular : entry.category.plural;
            const sep =
              idx === 0
                ? ""
                : idx === otherCategoryMatches.length - 1
                  ? " and "
                  : ", ";
            return (
              <span key={entry.category.id}>
                {sep}
                <button
                  type="button"
                  onClick={() => handleSwitchCategory(entry.category.id)}
                  className="cursor-pointer font-medium text-link hover:underline"
                >
                  {entry.count} {label}
                </button>
              </span>
            );
          })}{" "}
          matching your query.
        </p>
      ) : (
        <p className="mt-2 text-xs text-text-muted">
          Try a broader query or remove active scope filters.
        </p>
      )}
    </div>
  );

  return (
    <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)]">
      <aside aria-label="Filter by" className="space-y-5">
        <div className="space-y-1.5">
          <p className="px-3 text-xs font-semibold text-text-primary">Filter by</p>
          <nav aria-label="Search categories" className="flex flex-wrap gap-1 lg:flex-col lg:gap-0.5">
            {CATEGORIES.map((cat) => {
              const count = response ? (response.counts[cat.countKey] ?? 0) : 0;
              const isActive = activeCategory === cat.id;
              return (
                <button
                  key={cat.id}
                  type="button"
                  aria-current={isActive ? "page" : undefined}
                  onClick={() => handleSwitchCategory(cat.id)}
                  className={`flex cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left text-xs font-medium transition-colors lg:w-full ${
                    isActive
                      ? "border border-accent-fg/40 bg-accent-fg-subtle text-text-primary"
                      : "text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  }`}
                >
                  <span className="flex items-center gap-2">
                    <CategoryIcon category={cat.id} />
                    <span>{cat.label}</span>
                  </span>
                  <span className="rounded-full bg-surface-elevated px-1.5 py-0.5 font-mono text-[11px] text-text-muted">
                    {count}
                  </span>
                </button>
              );
            })}
          </nav>
        </div>

        {/* Contextual facet filters */}
        {response && activeCategory === "code" && (
          <div className="space-y-4 border-t border-border-subtle pt-4">
            {codeFacets.langs.length > 0 && (
              <div className="space-y-1">
                <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Languages
                </p>
                {codeFacets.langs.slice(0, 6).map(([lang, count]) => (
                  <button
                    key={lang}
                    type="button"
                    onClick={() => handleApplyFacet("lang", lang)}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  >
                    <span className="truncate font-mono">{lang}</span>
                    <span className="font-mono text-[11px]">{count}</span>
                  </button>
                ))}
              </div>
            )}
            {codeFacets.repos.length > 0 && (
              <div className="space-y-1">
                <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Repositories
                </p>
                {codeFacets.repos.slice(0, 6).map(([repo, count]) => (
                  <button
                    key={repo}
                    type="button"
                    onClick={() => handleApplyFacet("repo", repo)}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  >
                    <span className="truncate font-mono">{repo}</span>
                    <span className="font-mono text-[11px]">{count}</span>
                  </button>
                ))}
              </div>
            )}
            {codeFacets.branches.length > 0 && (
              <div className="space-y-1">
                <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Branches
                </p>
                {codeFacets.branches.slice(0, 5).map(([branch, count]) => (
                  <button
                    key={branch}
                    type="button"
                    onClick={() => handleApplyFacet("branch", branch)}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  >
                    <span className="truncate font-mono">{branch}</span>
                    <span className="font-mono text-[11px]">{count}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {response && activeCategory === "prs" && (
          <div className="space-y-4 border-t border-border-subtle pt-4">
            <div className="space-y-1">
              <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                State
              </p>
              {(["open", "merged", "closed", "draft"] as const).map((st) => (
                <button
                  key={st}
                  type="button"
                  onClick={() => handleApplyFacet("state", st)}
                  className={`flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs capitalize transition-colors ${
                    response.parsed.state === st
                      ? "bg-surface-elevated font-medium text-text-primary"
                      : "text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  }`}
                >
                  <span>{st}</span>
                </button>
              ))}
            </div>
            {prRepoFacets.length > 0 && (
              <div className="space-y-1">
                <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Repositories
                </p>
                {prRepoFacets.slice(0, 6).map(([repo, count]) => (
                  <button
                    key={repo}
                    type="button"
                    onClick={() => handleApplyFacet("repo", repo)}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  >
                    <span className="truncate font-mono">{repo}</span>
                    <span className="font-mono text-[11px]">{count}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {response && activeCategory === "actions" && (
          <div className="space-y-4 border-t border-border-subtle pt-4">
            <div className="space-y-1">
              <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                Status
              </p>
              {(["passed", "failed", "running", "queued", "cancelled"] as const).map((st) => (
                <button
                  key={st}
                  type="button"
                  onClick={() => handleApplyFacet("status", st)}
                  className={`flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs capitalize transition-colors ${
                    response.parsed.status === st
                      ? "bg-surface-elevated font-medium text-text-primary"
                      : "text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  }`}
                >
                  <span>{st}</span>
                </button>
              ))}
            </div>
            {actionRepoFacets.length > 0 && (
              <div className="space-y-1">
                <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Repositories
                </p>
                {actionRepoFacets.slice(0, 6).map(([repo, count]) => (
                  <button
                    key={repo}
                    type="button"
                    onClick={() => handleApplyFacet("repo", repo)}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  >
                    <span className="truncate font-mono">{repo}</span>
                    <span className="font-mono text-[11px]">{count}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {response && activeCategory === "repos" && (
          <div className="space-y-4 border-t border-border-subtle pt-4">
            <div className="space-y-1">
              <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                Visibility
              </p>
              {(["all", "public", "private"] as const).map((vis) => (
                <button
                  key={vis}
                  type="button"
                  onClick={() => setRepoVisibilityFilter(vis)}
                  className={`flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs capitalize transition-colors ${
                    repoVisibilityFilter === vis
                      ? "bg-surface-elevated font-medium text-text-primary"
                      : "text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  }`}
                >
                  <span>{vis}</span>
                </button>
              ))}
            </div>
            {repoLanguageFacets.length > 0 && (
              <div className="space-y-1">
                <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                  Languages
                </p>
                {repoLanguageFacets.slice(0, 6).map(([lang, count]) => (
                  <button
                    key={lang}
                    type="button"
                    onClick={() => handleApplyFacet("lang", lang)}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-3 py-1 text-left text-xs text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                  >
                    <span className="truncate font-mono">{lang}</span>
                    <span className="font-mono text-[11px]">{count}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}
      </aside>

      <section aria-label="Search results" className="min-w-0 space-y-4">
        <form onSubmit={handleSubmit} className="flex flex-wrap gap-2">
          <label htmlFor="unified-search-input" className="sr-only">
            Search Stravin
          </label>
          <HighlightedSearchInput
            id="unified-search-input"
            value={queryInput}
            onChange={(e) => setQueryInput(e.target.value)}
            placeholder="Search with qualifiers (e.g. repo:org/name lang:go state:open query)…"
            containerClassName="min-w-[16rem] flex-1 rounded-md border border-border-subtle bg-canvas px-3 py-2 focus-within:border-accent-fg focus-within:ring-1 focus-within:ring-accent-fg"
          />
          <Button type="submit" variant="primary" disabled={loading}>
            {loading ? "Searching…" : "Search"}
          </Button>
        </form>

        {error && (
          <p
            role="alert"
            className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
          >
            {error}
          </p>
        )}

        {!executedQuery.trim() && !loading && (
          <EmptyState
            title="Search across Stravin"
            description="Search code, pull requests, Actions runs, repositories, commits, organizations, and users. Use qualifiers like repo:, org:, lang:, path:, state:, or status:."
          />
        )}

        {executedQuery.trim() && response && !loading && !error && (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3">
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="font-semibold text-text-primary">
                  {activeResultCount} result{activeResultCount === 1 ? "" : "s"}
                </span>
                <span className="text-text-muted">({response.took_ms} ms)</span>
                {scopeChips.map((chip) => (
                  <span
                    key={chip.id}
                    className="inline-flex items-center gap-1 rounded-full border border-border-subtle bg-surface-elevated px-2.5 py-0.5 font-mono text-[11px] text-text-primary"
                  >
                    <span>{chip.label}</span>
                    <button
                      type="button"
                      aria-label={`Remove ${chip.label} filter`}
                      onClick={() => handleRemoveScopeChip(chip.removeKeys)}
                      className="ml-0.5 cursor-pointer text-text-muted hover:text-text-primary"
                    >
                      ×
                    </button>
                  </span>
                ))}
              </div>
            </div>

            {activeResultCount === 0 ? (
              renderEmptyCategoryState()
            ) : activeCategory === "code" ? (
              <div className="space-y-3">{response.code.map(renderCodeRow)}</div>
            ) : (
              <div className="divide-y divide-border-subtle overflow-hidden rounded-lg border border-border-subtle bg-surface">
                {activeCategory === "prs" && response.pull_requests.map(renderPullRequestRow)}
                {activeCategory === "actions" && response.actions.map(renderActionRow)}
                {activeCategory === "repos" && filteredRepos.map(renderRepoRow)}
                {activeCategory === "commits" && response.commits.map(renderCommitRow)}
                {activeCategory === "orgs" && response.organizations.map(renderOrgRow)}
                {activeCategory === "users" && response.users.map(renderUserRow)}
              </div>
            )}
          </>
        )}
      </section>
    </div>
  );
}

export default SearchPage;
