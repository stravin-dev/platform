import { useMemo, useState, type ReactNode } from "react";
import {
  Avatar,
  Badge,
  Button,
  EmptyState,
  SelectMenu,
  useAuth,
  type OrganizationView,
  type SelectMenuOption,
  type SessionUser,
} from "@stravin/ui";
import { formatRelativeTime } from "./helpers";

export type SubOrgSidebarFilter =
  | "all"
  | "direct"
  | "nested"
  | "admin"
  | "with_repos";

export type SubOrgSortOrder = "recent_commits" | "name";

interface SidebarFilterDef {
  id: SubOrgSidebarFilter;
  label: string;
  heading: string;
}

const SIDEBAR_FILTERS: readonly SidebarFilterDef[] = [
  { id: "all", label: "All", heading: "All organizations" },
  { id: "direct", label: "Direct children", heading: "Direct children" },
  { id: "nested", label: "Nested sub-orgs", heading: "Nested sub-organizations" },
  { id: "admin", label: "Admin access", heading: "Admin access" },
  { id: "with_repos", label: "With repositories", heading: "Organizations with repositories" },
];

const SUBORG_SORT_OPTIONS: readonly SelectMenuOption<SubOrgSortOrder>[] = [
  { value: "recent_commits", label: "Most recent commits" },
  { value: "name", label: "Name" },
];

export function resolveSubOrgDepth(org: OrganizationView, fallbackDepth = 1): number {
  if (typeof org.depth === "number" && !Number.isNaN(org.depth)) {
    return org.depth;
  }
  const fullPath = org.full_path?.trim();
  if (fullPath) {
    const parts = fullPath.split("/").filter(Boolean);
    if (parts.length > 0) {
      return parts.length - 1;
    }
  }
  return fallbackDepth;
}

function trimTrailingSlashes(value: string): string {
  let end = value.length;
  while (end > 0 && value.charCodeAt(end - 1) === 47) end -= 1;
  return value.slice(0, end);
}

export function resolveSubOrgRelativePath(
  org: OrganizationView,
  parentFullPath: string,
): string {
  const fullPath = (org.full_path || "").trim();
  const normalizedParent = trimTrailingSlashes(parentFullPath.trim());
  if (fullPath && normalizedParent) {
    const prefix = `${normalizedParent.toLowerCase()}/`;
    if (fullPath.toLowerCase().startsWith(prefix)) {
      return fullPath.slice(prefix.length);
    }
  }
  return fullPath || org.slug;
}

function parseTimestampMs(iso?: string): number {
  if (!iso) return 0;
  const ms = Date.parse(iso);
  return Number.isNaN(ms) ? 0 : ms;
}

export function sortSubOrgs(
  orgs: readonly OrganizationView[],
  sortOrder: SubOrgSortOrder,
): OrganizationView[] {
  return [...orgs].sort((a, b) => {
    const nameA = (a.display_name || a.slug).trim();
    const nameB = (b.display_name || b.slug).trim();
    if (sortOrder === "name") {
      const cmp = nameA.localeCompare(nameB, undefined, { sensitivity: "base" });
      if (cmp !== 0) return cmp;
      return (a.full_path || a.slug).localeCompare(b.full_path || b.slug);
    }
    const tsA = parseTimestampMs(a.last_commit_at || a.updated_at);
    const tsB = parseTimestampMs(b.last_commit_at || b.updated_at);
    if (tsB !== tsA) return tsB - tsA;
    return nameA.localeCompare(nameB, undefined, { sensitivity: "base" });
  });
}

function hasSubOrgAdminAccess(
  org: OrganizationView,
  session: SessionUser,
  canAdmin: boolean,
): boolean {
  const viewerRole = (org.viewer_role ?? "").trim().toLowerCase();
  if (viewerRole) {
    return viewerRole === "admin" || viewerRole === "owner";
  }
  if (canAdmin) return true;
  if (!session.authenticated) return false;
  const sessionRole = (session.role ?? "").trim().toLowerCase();
  return sessionRole === "admin" || sessionRole === "owner";
}

function matchesSubOrgSidebarFilter(
  org: OrganizationView,
  filter: SubOrgSidebarFilter,
  parentDepth: number,
  session: SessionUser,
  canAdmin: boolean,
): boolean {
  const depth = resolveSubOrgDepth(org, parentDepth + 1);
  switch (filter) {
    case "all":
      return true;
    case "direct":
      return depth === parentDepth + 1;
    case "nested":
      return depth > parentDepth + 1;
    case "admin":
      return hasSubOrgAdminAccess(org, session, canAdmin);
    case "with_repos":
      return (org.repo_count ?? 0) > 0;
  }
}

function SubOrgFilterIcon({ filter }: { filter: SubOrgSidebarFilter }) {
  const cls = "h-4 w-4 shrink-0";
  switch (filter) {
    case "all":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <rect x="2.25" y="2.25" width="4.75" height="4.75" rx="1" stroke="currentColor" strokeWidth="1.3" />
          <rect x="9" y="2.25" width="4.75" height="4.75" rx="1" stroke="currentColor" strokeWidth="1.3" />
          <rect x="2.25" y="9" width="4.75" height="4.75" rx="1" stroke="currentColor" strokeWidth="1.3" />
          <rect x="9" y="9" width="4.75" height="4.75" rx="1" stroke="currentColor" strokeWidth="1.3" />
        </svg>
      );
    case "direct":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="4" cy="4" r="1.75" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="12" cy="12" r="1.75" stroke="currentColor" strokeWidth="1.3" />
          <path d="M4 5.75V12H10.25" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "nested":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="3.5" cy="3.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="8" cy="8" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="12.5" cy="12.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <path d="M3.5 5V8H6.5M8 9.5V12.5H11" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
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
    case "with_repos":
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
  }
}

export interface SubOrgListRowProps {
  org: OrganizationView;
  parentFullPath: string;
  parentDepth: number;
  onSelectOrg: (org: OrganizationView) => void;
}

export function SubOrgListRow({
  org,
  parentFullPath,
  parentDepth,
  onSelectOrg,
}: SubOrgListRowProps) {
  const displayName = org.display_name?.trim() || org.slug;
  const fullPath = org.full_path?.trim() || `${parentFullPath}/${org.slug}`;
  const relativePath = resolveSubOrgRelativePath(org, parentFullPath);
  const depth = resolveSubOrgDepth(org, parentDepth + 1);
  const isNested = depth > parentDepth + 1;
  const description = org.description?.trim() ?? "";
  const repoCount = org.repo_count ?? 0;

  return (
    <li
      data-testid={`sub-org-row-${org.slug}`}
      className="flex flex-col justify-between gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40 sm:flex-row sm:items-center"
    >
      <div className="flex min-w-0 flex-1 items-start gap-3">
        <div className="mt-0.5 shrink-0">
          <Avatar
            kind="org"
            src={org.avatar_url}
            seed={fullPath}
            name={displayName}
            size="sm"
          />
        </div>
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => onSelectOrg(org)}
              className="cursor-pointer truncate font-mono text-sm font-semibold text-glacier-mint hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link"
            >
              {displayName}
            </button>
            {isNested && (
              <Badge variant="neutral" data-testid={`sub-org-path-${org.slug}`}>
                {relativePath}
              </Badge>
            )}
          </div>
          {description && (
            <p className="text-sm text-text-muted">{description}</p>
          )}
          <div className="flex flex-wrap items-center gap-3 text-xs text-text-muted">
            <span>
              {repoCount} {repoCount === 1 ? "repository" : "repositories"}
            </span>
            {org.last_commit_at ? (
              <span>Last commit {formatRelativeTime(org.last_commit_at)}</span>
            ) : org.updated_at ? (
              <span>Updated {formatRelativeTime(org.updated_at)}</span>
            ) : null}
            <span>{isNested ? `Nested · Depth ${depth}` : `Depth ${depth}`}</span>
          </div>
        </div>
      </div>

      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
        <Badge variant="neutral">Depth {depth}</Badge>
      </div>
    </li>
  );
}

export interface SubOrgListContainerProps {
  orgs: readonly OrganizationView[];
  parentFullPath: string;
  parentDepth: number;
  header?: ReactNode;
  emptyTitle?: string;
  emptyDescription?: string;
  emptyAction?: ReactNode;
  onSelectOrg: (org: OrganizationView) => void;
  testId?: string;
}

export function SubOrgListContainer({
  orgs,
  parentFullPath,
  parentDepth,
  header,
  emptyTitle = "No sub-organizations yet",
  emptyDescription = "Create a sub-organization to organize teams and repositories under this organization.",
  emptyAction,
  onSelectOrg,
  testId = "sub-orgs-list-card",
}: SubOrgListContainerProps) {
  return (
    <div
      data-testid={testId}
      className="rounded-lg border border-border-subtle bg-surface"
    >
      {header}
      {orgs.length === 0 ? (
        <div className="p-6">
          <EmptyState
            title={emptyTitle}
            description={emptyDescription}
            action={emptyAction}
          />
        </div>
      ) : (
        <ul className="divide-y divide-border-subtle">
          {orgs.map((org) => (
            <SubOrgListRow
              key={org.id}
              org={org}
              parentFullPath={parentFullPath}
              parentDepth={parentDepth}
              onSelectOrg={onSelectOrg}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

export interface SubOrgsListViewProps {
  orgs: readonly OrganizationView[];
  parentFullPath: string;
  parentDepth: number;
  sectionLabel?: string;
  searchPlaceholder?: string;
  emptyDescription?: string;
  canCreateSubOrg?: boolean;
  canAdmin?: boolean;
  showSidebar?: boolean;
  listCardTestId?: string;
  createFormSlot?: ReactNode;
  onSelectOrg: (org: OrganizationView) => void;
  onCreateSubOrg?: () => void;
}

export function SubOrgsListView({
  orgs,
  parentFullPath,
  parentDepth,
  sectionLabel = "Sub-organizations",
  searchPlaceholder = "Find an organization…",
  emptyDescription = "Create a sub-organization to get started in this organization.",
  canCreateSubOrg = false,
  canAdmin = false,
  showSidebar = true,
  listCardTestId = "sub-orgs-list-card",
  createFormSlot,
  onSelectOrg,
  onCreateSubOrg,
}: SubOrgsListViewProps) {
  const { session } = useAuth();
  const [sidebarFilter, setSidebarFilter] = useState<SubOrgSidebarFilter>("all");
  const [query, setQuery] = useState("");
  const [showNested, setShowNested] = useState(true);
  const [sortOrder, setSortOrder] = useState<SubOrgSortOrder>("recent_commits");

  const sidebarCounts = useMemo<Record<SubOrgSidebarFilter, number>>(() => {
    const counts: Record<SubOrgSidebarFilter, number> = {
      all: orgs.length,
      direct: 0,
      nested: 0,
      admin: 0,
      with_repos: 0,
    };
    for (const org of orgs) {
      if (matchesSubOrgSidebarFilter(org, "direct", parentDepth, session, canAdmin)) counts.direct++;
      if (matchesSubOrgSidebarFilter(org, "nested", parentDepth, session, canAdmin)) counts.nested++;
      if (matchesSubOrgSidebarFilter(org, "admin", parentDepth, session, canAdmin)) counts.admin++;
      if (matchesSubOrgSidebarFilter(org, "with_repos", parentDepth, session, canAdmin)) counts.with_repos++;
    }
    return counts;
  }, [canAdmin, orgs, parentDepth, session]);

  const filteredOrgs = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = orgs.filter((org) => {
      if (showSidebar && !matchesSubOrgSidebarFilter(org, sidebarFilter, parentDepth, session, canAdmin)) {
        return false;
      }
      const depth = resolveSubOrgDepth(org, parentDepth + 1);
      if (!showNested && depth > parentDepth + 1) {
        return false;
      }
      if (q) {
        const relPath = resolveSubOrgRelativePath(org, parentFullPath);
        const hay = `${org.display_name} ${org.slug} ${org.full_path ?? ""} ${relPath} ${org.description ?? ""}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
    return sortSubOrgs(list, sortOrder);
  }, [canAdmin, orgs, parentDepth, parentFullPath, query, session, showNested, showSidebar, sidebarFilter, sortOrder]);

  const hasActiveFilters =
    (showSidebar && sidebarFilter !== "all") ||
    query.trim() !== "" ||
    !showNested;

  const resetFilters = () => {
    setSidebarFilter("all");
    setQuery("");
    setShowNested(true);
  };

  const handleSelectSidebarFilter = (next: SubOrgSidebarFilter) => {
    setSidebarFilter(next);
    if (next === "nested" && !showNested) {
      setShowNested(true);
    }
  };

  const handleToggleShowNested = (nextChecked: boolean) => {
    setShowNested(nextChecked);
    if (!nextChecked && sidebarFilter === "nested") {
      setSidebarFilter("all");
    }
  };

  const activeFilterDef =
    SIDEBAR_FILTERS.find((f) => f.id === sidebarFilter) ?? SIDEBAR_FILTERS[0]!;

  const orgCountLabel = hasActiveFilters
    ? `${filteredOrgs.length} of ${orgs.length} ${orgs.length === 1 ? "organization" : "organizations"}`
    : `${orgs.length} ${orgs.length === 1 ? "organization" : "organizations"}`;

  const listHeader = (
    <div
      data-testid="sub-orgs-list-header"
      className="flex flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5"
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-xs font-semibold text-text-primary">
          {orgCountLabel}
        </span>
        {hasActiveFilters && (
          <Button size="sm" variant="ghost" onClick={resetFilters}>
            Clear filters
          </Button>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-text-muted hover:text-text-primary">
          <input
            type="checkbox"
            checked={showNested}
            onChange={(e) => handleToggleShowNested(e.target.checked)}
            className="h-3.5 w-3.5 cursor-pointer rounded border-border-subtle accent-strata-teal"
          />
          <span>Show nested</span>
        </label>
        <SelectMenu
          ariaLabel="Sort organizations"
          prefix="Sort"
          menuTitle="Select order"
          align="right"
          value={sortOrder}
          options={SUBORG_SORT_OPTIONS}
          onChange={setSortOrder}
        />
      </div>
    </div>
  );

  const mainColumn = (
    <div className="min-w-0 space-y-4">
      <div
        data-testid="sub-orgs-header-row"
        className="flex min-h-8 flex-wrap items-center justify-between gap-3"
      >
        <h2
          data-testid="sub-orgs-section-heading"
          className="font-display text-lg font-semibold text-text-primary"
        >
          {showSidebar ? activeFilterDef.heading : sectionLabel}
        </h2>
        {canCreateSubOrg && onCreateSubOrg && (
          <Button size="sm" variant="primary" onClick={onCreateSubOrg}>
            New sub-organization
          </Button>
        )}
      </div>

      {createFormSlot}

      <div data-testid="sub-orgs-toolbar">
        <input
          type="search"
          aria-label="Find an organization"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder={searchPlaceholder}
          className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
        />
      </div>

      <SubOrgListContainer
        orgs={filteredOrgs}
        parentFullPath={parentFullPath}
        parentDepth={parentDepth}
        testId={listCardTestId}
        header={listHeader}
        emptyTitle={hasActiveFilters ? "No matching organizations" : "No sub-organizations yet"}
        emptyDescription={
          hasActiveFilters
            ? "Try adjusting or clearing your search and filter selections."
            : emptyDescription
        }
        emptyAction={
          hasActiveFilters ? (
            <Button size="sm" variant="ghost" onClick={resetFilters}>
              Clear filters
            </Button>
          ) : canCreateSubOrg && onCreateSubOrg ? (
            <Button size="sm" variant="primary" onClick={onCreateSubOrg}>
              New sub-organization
            </Button>
          ) : undefined
        }
        onSelectOrg={onSelectOrg}
      />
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
        aria-label="Organization filters"
        data-testid="sub-orgs-filter-sidebar"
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
                onClick={() => handleSelectSidebarFilter(item.id)}
                className={`flex cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left text-sm transition-colors lg:w-full ${
                  active
                    ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                    : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <SubOrgFilterIcon filter={item.id} />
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
