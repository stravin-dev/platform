import { useMemo, useState } from "react";
import {
  Badge,
  Button,
  EmptyState,
  SelectMenu,
  useAuth,
  type RepositoryItem,
  type SelectMenuOption,
  type SessionUser,
} from "@stravin/ui";
import { formatRelativeTime, languageColor, primaryLanguageOf } from "./helpers";

export type RepoSidebarFilter =
  | "all"
  | "contributed"
  | "admin"
  | "public"
  | "private"
  | "sources"
  | "forks"
  | "archived"
  | "templates";

export type RepoSortOrder = "updated" | "name" | "stars";

export interface RepositoriesListViewProps {
  repos: readonly RepositoryItem[];
  sectionLabel?: string;
  searchPlaceholder?: string;
  emptyDescription?: string;
  canCreateRepo?: boolean;
  canAdmin?: boolean;
  showSidebar?: boolean;
  pinnedRepoIds?: readonly string[];
  canPinRepos?: boolean;
  pinningRepoId?: string | null;
  maxPinnedRepos?: number;
  parentOrgPath?: string;
  allowSubOrgReposToggle?: boolean;
  showSubOrgRepos?: boolean;
  onToggleSubOrgRepos?: (next: boolean) => void;
  onSelectRepo: (repo: RepositoryItem) => void;
  onCreateRepo?: () => void;
  onTogglePin?: (repo: RepositoryItem, nextPinned: boolean) => void | Promise<void>;
}

function trimSlashes(value: string): string {
  let start = 0;
  let end = value.length;
  while (start < end && value.charCodeAt(start) === 47) start += 1;
  while (end > start && value.charCodeAt(end - 1) === 47) end -= 1;
  return value.slice(start, end);
}

export function resolveRepoOwnerPath(repo: RepositoryItem, fallbackOwner = ""): string {
  const ownerSlug = trimSlashes((repo.owner_slug || "").trim());
  if (ownerSlug) return ownerSlug;
  const fullName = trimSlashes((repo.full_name || "").trim());
  const lastSlash = fullName.lastIndexOf("/");
  if (lastSlash > 0) {
    return fullName.slice(0, lastSlash);
  }
  return trimSlashes(fallbackOwner.trim());
}

export function resolveRepoRelativeSubOrgPath(
  repo: RepositoryItem,
  parentOrgPath?: string,
): string {
  const normalizedParent = trimSlashes((parentOrgPath || "").trim());
  if (!normalizedParent) return "";
  const ownerPath = resolveRepoOwnerPath(repo);
  if (!ownerPath) return "";
  const prefix = `${normalizedParent.toLowerCase()}/`;
  if (ownerPath.toLowerCase().startsWith(prefix)) {
    return ownerPath.slice(prefix.length);
  }
  return "";
}

interface SidebarFilterDef {
  id: RepoSidebarFilter;
  label: string;
  heading: string;
}

const SIDEBAR_FILTERS: readonly SidebarFilterDef[] = [
  { id: "all", label: "All", heading: "All repositories" },
  { id: "contributed", label: "Contributed by me", heading: "Contributed by me" },
  { id: "admin", label: "Admin access", heading: "Admin access" },
  { id: "public", label: "Public", heading: "Public repositories" },
  { id: "private", label: "Private", heading: "Private repositories" },
  { id: "sources", label: "Sources", heading: "Sources" },
  { id: "forks", label: "Forks", heading: "Forks" },
  { id: "archived", label: "Archived", heading: "Archived repositories" },
  { id: "templates", label: "Templates", heading: "Templates" },
];

const REPO_SORT_OPTIONS: readonly SelectMenuOption<RepoSortOrder>[] = [
  { value: "updated", label: "Last updated" },
  { value: "name", label: "Name" },
  { value: "stars", label: "Stars" },
];

function hasAdminAccess(
  repo: RepositoryItem,
  session: SessionUser,
  canAdmin: boolean,
): boolean {
  if (repo.permissions?.admin !== undefined) {
    return Boolean(repo.permissions.admin);
  }
  const explicitRole = (repo.role ?? repo.permission ?? "").trim().toLowerCase();
  if (explicitRole) {
    return explicitRole === "admin" || explicitRole === "owner";
  }
  if (canAdmin) return true;
  if (!session.authenticated) return false;

  const sessionRole = (session.role ?? "").trim().toLowerCase();
  if (sessionRole === "admin" || sessionRole === "owner") {
    return true;
  }
  const username = session.username?.trim().toLowerCase();
  return Boolean(username && repo.owner_slug.trim().toLowerCase() === username);
}

function isContributedBySession(
  repo: RepositoryItem,
  session: SessionUser,
): boolean {
  if (repo.contributed_by_me !== undefined) {
    return Boolean(repo.contributed_by_me);
  }
  if (!session.authenticated) return false;
  const username = session.username?.trim().toLowerCase();
  if (!username) return false;

  if (Array.isArray(repo.contributors)) {
    return repo.contributors.some((c) => c.trim().toLowerCase() === username);
  }
  return repo.owner_slug.trim().toLowerCase() === username;
}

function matchesRepoSidebarFilter(
  repo: RepositoryItem,
  filter: RepoSidebarFilter,
  session: SessionUser,
  canAdmin: boolean,
): boolean {
  switch (filter) {
    case "all":
      return true;
    case "contributed":
      return isContributedBySession(repo, session);
    case "admin":
      return hasAdminAccess(repo, session, canAdmin);
    case "public":
      return repo.visibility === "public";
    case "private":
      return repo.visibility === "private";
    case "sources":
      return !repo.is_fork;
    case "forks":
      return Boolean(repo.is_fork);
    case "archived":
      return Boolean(repo.archived);
    case "templates":
      return Boolean(repo.is_template);
  }
}

function RepoFilterIcon({ filter }: { filter: RepoSidebarFilter }) {
  const cls = "h-4 w-4 shrink-0";
  switch (filter) {
    case "all":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <path
            d="M2.5 7.25L8 2.5L13.5 7.25V13.25H9.75V9.5H6.25V13.25H2.5V7.25Z"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "contributed":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="5.25" r="2.75" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M3 13.5C3.4 10.9 5.45 9.5 8 9.5C10.55 9.5 12.6 10.9 13 13.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "admin":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="2.25" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M8 2V3.5M8 12.5V14M2 8H3.5M12.5 8H14M3.76 3.76L4.82 4.82M11.18 11.18L12.24 12.24M12.24 3.76L11.18 4.82M4.82 11.18L3.76 12.24"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "public":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <path
            d="M3.25 2.5H12.75V12.5H4.75C3.92 12.5 3.25 11.83 3.25 11V2.5Z"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinejoin="round"
          />
          <path
            d="M3.25 11C3.25 10.17 3.92 9.5 4.75 9.5H12.75M6 5.5H10"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "private":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <rect
            x="3.25"
            y="7.25"
            width="9.5"
            height="6.5"
            rx="1.5"
            stroke="currentColor"
            strokeWidth="1.3"
          />
          <path
            d="M5.5 7.25V5.25C5.5 3.87 6.62 2.75 8 2.75C9.38 2.75 10.5 3.87 10.5 5.25V7.25"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "sources":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <path
            d="M6.5 9.5L9.5 6.5M5.25 10.75L4.1 11.9C3.16 12.84 3.16 14.36 4.1 15.3"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
          <path
            d="M6.75 11.25L5.4 12.6C4.4 13.6 2.8 13.6 1.8 12.6C0.8 11.6 0.8 10 1.8 9L4.25 6.55C5.25 5.55 6.85 5.55 7.85 6.55M9.25 4.75L10.6 3.4C11.6 2.4 13.2 2.4 14.2 3.4C15.2 4.4 15.2 6 14.2 7L11.75 9.45C10.75 10.45 9.15 10.45 8.15 9.45"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "forks":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="4.5" cy="3.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="11.5" cy="3.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="8" cy="12.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M4.5 5V6.75C4.5 7.85 5.4 8.75 6.5 8.75H9.5C10.6 8.75 11.5 7.85 11.5 6.75V5M8 8.75V11"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "archived":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <rect
            x="2"
            y="2.75"
            width="12"
            height="3"
            rx="0.8"
            stroke="currentColor"
            strokeWidth="1.3"
          />
          <path
            d="M3.25 5.75V12.5C3.25 13.05 3.7 13.5 4.25 13.5H11.75C12.3 13.5 12.75 13.05 12.75 12.5V5.75M6.5 8.75H9.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "templates":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <rect
            x="2.5"
            y="2.5"
            width="11"
            height="11"
            rx="1.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeDasharray="2.5 2"
          />
          <path
            d="M5.5 6H10.5M5.5 8.5H8.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
  }
}

const DEFAULT_MAX_PINNED_REPOS = 4;

function isRepoPinned(repo: RepositoryItem, pinnedSet: ReadonlySet<string>): boolean {
  return (
    pinnedSet.has(repo.id) ||
    pinnedSet.has(repo.full_name) ||
    pinnedSet.has(repo.name)
  );
}

function PinIcon({ pinned }: { pinned: boolean }) {
  if (pinned) {
    return (
      <svg
        viewBox="0 0 16 16"
        fill="currentColor"
        aria-hidden="true"
        data-testid="pin-icon-filled"
        className="h-4 w-4 shrink-0"
      >
        <path d="M9.828.722a.5.5 0 0 1 .354.146l4.95 4.95a.5.5 0 0 1 0 .707c-.48.48-1.072.588-1.503.588-.177 0-.335-.018-.46-.039l-3.134 3.134a5.927 5.927 0 0 1 .16 1.013c.046.702-.032 1.687-.72 2.375a.5.5 0 0 1-.707 0l-2.829-2.828-3.182 3.182c-.195.195-1.219.902-1.414.707-.195-.195.512-1.22.707-1.414l3.182-3.182-2.828-2.829a.5.5 0 0 1 0-.707c.688-.688 1.673-.767 2.375-.72a5.922 5.922 0 0 1 1.013.16l3.134-3.133a2.772 2.772 0 0 1-.04-.461c0-.43.108-1.022.589-1.503a.5.5 0 0 1 .353-.146Z" />
      </svg>
    );
  }
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      data-testid="pin-icon-outline"
      className="h-4 w-4 shrink-0"
    >
      <path
        d="M9.75 1.75L14.25 6.25C13.6 6.75 12.9 6.85 12.25 6.7L9.3 9.65C9.6 10.45 9.45 11.4 8.75 12.1L3.9 7.25C4.6 6.55 5.55 6.4 6.35 6.7L9.3 3.75C9.15 3.1 9.25 2.4 9.75 1.75Z"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinejoin="round"
      />
      <path
        d="M6.3 9.7L2.5 13.5"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function RepositoriesListView({
  repos,
  sectionLabel = "Repositories",
  searchPlaceholder = "Find a repository…",
  emptyDescription = "Create a repository to get started.",
  canCreateRepo = false,
  canAdmin = false,
  showSidebar = true,
  pinnedRepoIds,
  canPinRepos = false,
  pinningRepoId = null,
  maxPinnedRepos = DEFAULT_MAX_PINNED_REPOS,
  parentOrgPath,
  allowSubOrgReposToggle = false,
  showSubOrgRepos,
  onToggleSubOrgRepos,
  onSelectRepo,
  onCreateRepo,
  onTogglePin,
}: RepositoriesListViewProps) {
  const { session } = useAuth();
  const [sidebarFilter, setSidebarFilter] = useState<RepoSidebarFilter>("all");
  const [repoQuery, setRepoQuery] = useState("");
  const [repoLang, setRepoLang] = useState("");
  const [repoSort, setRepoSort] = useState<RepoSortOrder>("updated");
  const [internalShowSubOrgRepos, setInternalShowSubOrgRepos] = useState(true);

  const effectiveShowSubOrgRepos = showSubOrgRepos ?? internalShowSubOrgRepos;
  const handleToggleSubOrgRepos = (next: boolean) => {
    if (onToggleSubOrgRepos) {
      onToggleSubOrgRepos(next);
    } else {
      setInternalShowSubOrgRepos(next);
    }
  };

  const pinnedSet = useMemo(() => new Set(pinnedRepoIds ?? []), [pinnedRepoIds]);
  const pinnedCount = pinnedRepoIds?.length ?? 0;
  const showPinControls = Boolean(canPinRepos && onTogglePin);

  const scopedRepos = useMemo(() => {
    if (!allowSubOrgReposToggle || effectiveShowSubOrgRepos) {
      return repos;
    }
    return repos.filter((r) => resolveRepoRelativeSubOrgPath(r, parentOrgPath) === "");
  }, [allowSubOrgReposToggle, effectiveShowSubOrgRepos, parentOrgPath, repos]);

  const availableLanguages = useMemo(() => {
    const set = new Set<string>();
    for (const r of scopedRepos) {
      const lang = primaryLanguageOf(r);
      if (lang) set.add(lang);
    }
    return Array.from(set).sort((a, b) => a.localeCompare(b));
  }, [scopedRepos]);

  const sidebarCounts = useMemo<Record<RepoSidebarFilter, number>>(() => {
    const counts: Record<RepoSidebarFilter, number> = {
      all: scopedRepos.length,
      contributed: 0,
      admin: 0,
      public: 0,
      private: 0,
      sources: 0,
      forks: 0,
      archived: 0,
      templates: 0,
    };
    for (const repo of scopedRepos) {
      if (matchesRepoSidebarFilter(repo, "contributed", session, canAdmin)) counts.contributed++;
      if (matchesRepoSidebarFilter(repo, "admin", session, canAdmin)) counts.admin++;
      if (matchesRepoSidebarFilter(repo, "public", session, canAdmin)) counts.public++;
      if (matchesRepoSidebarFilter(repo, "private", session, canAdmin)) counts.private++;
      if (matchesRepoSidebarFilter(repo, "sources", session, canAdmin)) counts.sources++;
      if (matchesRepoSidebarFilter(repo, "forks", session, canAdmin)) counts.forks++;
      if (matchesRepoSidebarFilter(repo, "archived", session, canAdmin)) counts.archived++;
      if (matchesRepoSidebarFilter(repo, "templates", session, canAdmin)) counts.templates++;
    }
    return counts;
  }, [canAdmin, scopedRepos, session]);

  const filteredRepos = useMemo(() => {
    const q = repoQuery.trim().toLowerCase();
    const list = scopedRepos.filter((r) => {
      if (showSidebar && !matchesRepoSidebarFilter(r, sidebarFilter, session, canAdmin)) {
        return false;
      }
      if (repoLang && primaryLanguageOf(r).toLowerCase() !== repoLang.toLowerCase()) {
        return false;
      }
      if (q) {
        const hay = `${r.name} ${r.full_name} ${r.owner_slug} ${r.description}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });

    return [...list].sort((a, b) => {
      if (repoSort === "name") return a.name.localeCompare(b.name);
      if (repoSort === "stars") return b.star_count - a.star_count;
      return Date.parse(b.updated_at) - Date.parse(a.updated_at);
    });
  }, [canAdmin, repoLang, repoQuery, repoSort, scopedRepos, session, showSidebar, sidebarFilter]);

  const hasActiveFilters =
    (showSidebar && sidebarFilter !== "all") ||
    repoQuery.trim() !== "" ||
    repoLang !== "";

  const resetFilters = () => {
    setSidebarFilter("all");
    setRepoQuery("");
    setRepoLang("");
  };

  const activeFilterDef =
    SIDEBAR_FILTERS.find((f) => f.id === sidebarFilter) ?? SIDEBAR_FILTERS[0]!;

  const repoCountLabel = hasActiveFilters
    ? `${filteredRepos.length} of ${scopedRepos.length} ${scopedRepos.length === 1 ? "repository" : "repositories"}`
    : `${scopedRepos.length} ${scopedRepos.length === 1 ? "repository" : "repositories"}`;

  const mainColumn = (
    <div className="min-w-0 space-y-4">
      <div
        data-testid="repos-header-row"
        className="flex min-h-8 flex-wrap items-center justify-between gap-3"
      >
        <h2
          data-testid="repos-section-heading"
          className="font-display text-lg font-semibold text-text-primary"
        >
          {showSidebar ? activeFilterDef.heading : "All repositories"}
        </h2>
        {canCreateRepo && onCreateRepo && (
          <Button size="sm" variant="primary" onClick={onCreateRepo}>
            New repository
          </Button>
        )}
      </div>

      <div data-testid="repos-toolbar">
        <input
          type="search"
          aria-label="Find a repository"
          value={repoQuery}
          onChange={(e) => setRepoQuery(e.target.value)}
          placeholder={searchPlaceholder}
          className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
        />
      </div>

      <div
        data-testid="repos-list-card"
        className="rounded-lg border border-border-subtle bg-surface"
      >
        <div
          data-testid="repos-list-header"
          className="flex flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5"
        >
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-semibold text-text-primary">
              {repoCountLabel}
            </span>
            {hasActiveFilters && (
              <Button size="sm" variant="ghost" onClick={resetFilters}>
                Clear filters
              </Button>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-3">
            {allowSubOrgReposToggle && (
              <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-text-muted hover:text-text-primary">
                <input
                  type="checkbox"
                  checked={effectiveShowSubOrgRepos}
                  onChange={(e) => handleToggleSubOrgRepos(e.target.checked)}
                  className="h-3.5 w-3.5 cursor-pointer rounded border-border-subtle accent-strata-teal"
                />
                <span>Show nested</span>
              </label>
            )}
            <SelectMenu
              ariaLabel="Filter by language"
              prefix="Language"
              menuTitle="Select language"
              value={repoLang}
              options={[
                { value: "", label: "All languages" },
                ...availableLanguages.map((lang) => ({ value: lang, label: lang })),
              ]}
              onChange={setRepoLang}
            />
            <SelectMenu
              ariaLabel="Sort repositories"
              prefix="Sort"
              menuTitle="Select order"
              align="right"
              value={repoSort}
              options={REPO_SORT_OPTIONS}
              onChange={setRepoSort}
            />
          </div>
        </div>

        {filteredRepos.length === 0 ? (
          <div className="p-6">
            <EmptyState
              title={hasActiveFilters ? "No matching repositories" : "No repositories yet"}
              description={
                hasActiveFilters
                  ? "Try adjusting or clearing your search and filter selections."
                  : emptyDescription
              }
              action={
                hasActiveFilters ? (
                  <Button size="sm" variant="ghost" onClick={resetFilters}>
                    Clear filters
                  </Button>
                ) : canCreateRepo && onCreateRepo ? (
                  <Button size="sm" variant="primary" onClick={onCreateRepo}>
                    New repository
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : (
          <ul className="divide-y divide-border-subtle">
            {filteredRepos.map((repo) => {
              const lang = primaryLanguageOf(repo);
              const relativeSubOrgPath = resolveRepoRelativeSubOrgPath(repo, parentOrgPath);
              const isSubOrg = relativeSubOrgPath !== "";
              const visibilityLabel =
                repo.visibility === "private"
                  ? "Private"
                  : repo.visibility === "internal"
                    ? "Internal"
                    : "Public";
              const isPinned = isRepoPinned(repo, pinnedSet);
              const isPinning = pinningRepoId === repo.id;
              const pinLimitReached = !isPinned && pinnedCount >= maxPinnedRepos;
              const pinTitle = pinLimitReached
                ? `Up to ${maxPinnedRepos} repositories can be pinned`
                : isPinned
                  ? "Unpin from organization overview"
                  : "Pin to organization overview";
              return (
                <li
                  key={repo.id}
                  data-testid={`repo-row-${repo.name}`}
                  className="flex flex-col justify-between gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40 sm:flex-row sm:items-center"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        onClick={() => onSelectRepo(repo)}
                        className="cursor-pointer font-mono text-sm font-semibold text-glacier-mint hover:underline"
                      >
                        {repo.name}
                      </button>
                      {relativeSubOrgPath && (
                        <Badge
                          variant="neutral"
                          data-testid={`repo-suborg-path-${repo.name}`}
                        >
                          {relativeSubOrgPath}
                        </Badge>
                      )}
                      <Badge variant="neutral">{visibilityLabel}</Badge>
                      {repo.is_template && <Badge variant="neutral">Template</Badge>}
                      {repo.archived && <Badge variant="neutral">Archived</Badge>}
                      {repo.is_fork && <Badge variant="neutral">Fork</Badge>}
                    </div>
                    {repo.description?.trim() && (
                      <p className="text-sm text-text-muted">{repo.description.trim()}</p>
                    )}
                    <div className="flex flex-wrap items-center gap-3 text-xs text-text-muted">
                      {lang && (
                        <span className="inline-flex items-center gap-1.5">
                          <span
                            aria-hidden="true"
                            className="h-2.5 w-2.5 rounded-full"
                            style={{ backgroundColor: languageColor(lang) }}
                          />
                          {lang}
                        </span>
                      )}
                      <span
                        aria-label={`${repo.star_count} ${repo.star_count === 1 ? "star" : "stars"}`}
                        className="inline-flex items-center gap-1 font-mono text-[11px]"
                      >
                        <svg
                          viewBox="0 0 16 16"
                          fill="none"
                          aria-hidden="true"
                          className="h-3.5 w-3.5 shrink-0"
                        >
                          <path
                            d="M8 2.25L9.75 5.8L13.65 6.37L10.82 9.12L11.49 13L8 11.17L4.51 13L5.18 9.12L2.35 6.37L6.25 5.8L8 2.25Z"
                            stroke="currentColor"
                            strokeWidth="1.3"
                            strokeLinejoin="round"
                          />
                        </svg>
                        <span>{repo.star_count}</span>
                      </span>
                      {repo.license_spdx && <span>{repo.license_spdx}</span>}
                      <span>Updated {formatRelativeTime(repo.updated_at)}</span>
                    </div>
                  </div>

                  <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                    <Badge variant="review">
                      {repo.open_pr_count} PR{repo.open_pr_count === 1 ? "" : "s"}
                    </Badge>
                    {repo.ci_status === "passing" && (
                      <Badge variant="success">Run: Passing</Badge>
                    )}
                    {repo.ci_status === "running" && (
                      <Badge variant="run">Run: Active</Badge>
                    )}
                    {repo.ci_status === "failing" && (
                      <Badge variant="danger">Run: Failing</Badge>
                    )}
                    {showPinControls && onTogglePin && !isSubOrg && (
                      <button
                        type="button"
                        data-testid={`repo-pin-toggle-${repo.name}`}
                        aria-pressed={isPinned}
                        aria-label={isPinned ? `Unpin ${repo.name}` : `Pin ${repo.name}`}
                        title={pinTitle}
                        disabled={isPinning || pinLimitReached}
                        onClick={(e) => {
                          e.stopPropagation();
                          void onTogglePin(repo, !isPinned);
                        }}
                        className={`inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md border transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link ${
                          isPinned
                            ? "cursor-pointer border-accent-fg/40 bg-accent-fg-subtle/60 text-accent-fg hover:bg-accent-fg-subtle disabled:cursor-not-allowed disabled:opacity-50"
                            : "cursor-pointer border-transparent text-text-muted hover:border-border-subtle hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40"
                        }`}
                      >
                        <PinIcon pinned={isPinned} />
                      </button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </div>
  );

  if (!showSidebar) {
    return (
      <section aria-label={sectionLabel} className="w-full">
        {mainColumn}
      </section>
    );
  }

  return (
    <section
      aria-label={sectionLabel}
      className="grid w-full gap-6 lg:grid-cols-[210px_minmax(0,1fr)]"
    >
      <aside
        aria-label="Repository filters"
        data-testid="repos-filter-sidebar"
        className="space-y-2"
      >
        <nav className="flex flex-wrap gap-1.5 lg:flex-col lg:gap-0.5">
          {SIDEBAR_FILTERS.map((item) => {
            const active = sidebarFilter === item.id;
            return (
              <button
                key={item.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => setSidebarFilter(item.id)}
                className={`flex cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left text-sm transition-colors lg:w-full ${
                  active
                    ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                    : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <RepoFilterIcon filter={item.id} />
                  <span className="truncate">{item.label}</span>
                </span>
                <span className="shrink-0 font-mono text-xs text-text-muted">
                  {sidebarCounts[item.id]}
                </span>
              </button>
            );
          })}
        </nav>
      </aside>

      {mainColumn}
    </section>
  );
}
