import { useEffect, useMemo, useState, type MouseEvent as ReactMouseEvent } from "react";
import {
  Avatar,
  Badge,
  Button,
  ConventionalTitle,
  EmptyState,
  OrgPathLabel,
  Panel,
  StravinMark,
  useAuth,
  type DashboardResponse,
  type RecentPullRequest,
  type RepositoryItem,
  type WorkflowRun,
} from "@stravin/ui";
import {
  PullRequestListRow,
  summarizeLatestCommitChecks,
  type LatestCommitCheckSummary,
} from "@stravin/review/list-row";
import { buildPullsPath, encodePathSegments, type PRTabKind } from "./router";

export interface DashboardPageProps {
  onNavigate: (path: string) => void;
}

function timeGreeting(date = new Date()): string {
  const hour = date.getHours();
  if (hour < 12) return "Good morning";
  if (hour < 18) return "Good afternoon";
  return "Good evening";
}

function repoHref(repo: RepositoryItem, fallbackOwner = ""): string {
  const owner = repo.owner_slug || fallbackOwner;
  return `/${encodePathSegments(owner)}/${encodeURIComponent(repo.name)}`;
}

function ownerHref(repo: RepositoryItem, fallbackOwner = ""): string {
  const owner = repo.owner_slug || fallbackOwner;
  return `/${encodePathSegments(owner)}`;
}

function orgHref(fullPath: string): string {
  return `/${encodePathSegments(fullPath)}`;
}

function prHref(pr: RecentPullRequest, tab?: PRTabKind): string {
  const owner = pr.owner_slug;
  const repo = pr.repo_name || pr.repo_id;
  if (!owner) {
    return "/";
  }
  return buildPullsPath(owner, repo, String(pr.number), tab);
}

function prRepoKey(pr: RecentPullRequest): string {
  if (pr.repo_full_name) return pr.repo_full_name;
  if (pr.owner_slug && pr.repo_name) return `${pr.owner_slug}/${pr.repo_name}`;
  return pr.repo_id;
}

const EMPTY_DASHBOARD: DashboardResponse = {
  authenticated: false,
  repositories: [],
  pull_requests: [],
  organizations: [],
  public_repositories: [],
  public_organizations: [],
  public_users: [],
};

export function DashboardPage({ onNavigate }: DashboardPageProps) {
  const { session, loading: authLoading, client, openAuthModal } = useAuth();
  const [data, setData] = useState<DashboardResponse>(EMPTY_DASHBOARD);
  const [dataLoading, setDataLoading] = useState(true);
  const [repoFilter, setRepoFilter] = useState("");
  const [runsByRepo, setRunsByRepo] = useState<Record<string, WorkflowRun[]>>({});

  useEffect(() => {
    if (authLoading) return;
    let active = true;
    setDataLoading(true);

    const load = async () => {
      if (typeof client.getDashboard === "function") {
        const res = await client.getDashboard();
        if (active) {
          setData({
            authenticated: Boolean(res.authenticated),
            repositories: res.repositories ?? [],
            pull_requests: res.pull_requests ?? [],
            organizations: res.organizations ?? [],
            public_repositories: res.public_repositories ?? [],
            public_organizations: res.public_organizations ?? [],
            public_users: res.public_users ?? [],
          });
        }
        return;
      }

      // Graceful fallback for lightweight mock clients without getDashboard
      if (session.authenticated && session.username && typeof client.listUserRepos === "function") {
        const repos = await client.listUserRepos(session.username);
        if (active) {
          setData({
            ...EMPTY_DASHBOARD,
            authenticated: true,
            repositories: repos,
          });
        }
        return;
      }

      if (active) {
        setData({
          ...EMPTY_DASHBOARD,
          authenticated: Boolean(session.authenticated),
        });
      }
    };

    load()
      .catch(() => {
        if (active) {
          setData({
            ...EMPTY_DASHBOARD,
            authenticated: Boolean(session.authenticated),
          });
        }
      })
      .finally(() => {
        if (active) setDataLoading(false);
      });

    return () => {
      active = false;
    };
  }, [authLoading, client, session.authenticated, session.username]);

  useEffect(() => {
    if (
      !session.authenticated ||
      data.pull_requests.length === 0 ||
      typeof client.listWorkflowRuns !== "function"
    ) {
      setRunsByRepo({});
      return;
    }

    const repoKeys = Array.from(
      new Set(data.pull_requests.map(prRepoKey).filter((key) => key.length > 0)),
    );
    if (repoKeys.length === 0) {
      setRunsByRepo({});
      return;
    }

    let active = true;
    void Promise.all(
      repoKeys.map(async (repoKey) => {
        try {
          const runs = await client.listWorkflowRuns(repoKey);
          return [repoKey, runs] as const;
        } catch {
          return [repoKey, [] as WorkflowRun[]] as const;
        }
      }),
    ).then((entries) => {
      if (!active) return;
      const next: Record<string, WorkflowRun[]> = {};
      for (const [repoKey, runs] of entries) {
        next[repoKey] = runs;
      }
      setRunsByRepo(next);
    });

    return () => {
      active = false;
    };
  }, [client, data.pull_requests, session.authenticated]);

  const checkSummaryByPrId = useMemo(() => {
    const map = new Map<string, LatestCommitCheckSummary | null>();
    for (const pr of data.pull_requests) {
      const runs = runsByRepo[prRepoKey(pr)];
      if (!runs || runs.length === 0) continue;
      map.set(pr.id, summarizeLatestCommitChecks(runs, pr));
    }
    return map;
  }, [data.pull_requests, runsByRepo]);

  const handleLinkClick = (e: ReactMouseEvent<HTMLElement>, path: string) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
      return;
    }
    e.preventDefault();
    onNavigate(path);
  };

  const filteredRepos = useMemo(() => {
    const q = repoFilter.trim().toLowerCase();
    if (!q) return data.repositories;
    return data.repositories.filter((repo) => {
      const label = (repo.full_name || `${repo.owner_slug}/${repo.name}`).toLowerCase();
      return label.includes(q) || (repo.description ?? "").toLowerCase().includes(q);
    });
  }, [data.repositories, repoFilter]);

  if (authLoading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Loading workspace…
      </div>
    );
  }

  const isAuthenticated = session.authenticated;
  const username = session.username ?? "";

  if (!isAuthenticated) {
    return (
      <div className="grid w-full grid-cols-1 gap-5 lg:grid-cols-[17rem_minmax(0,1fr)_18rem]">
        {/* Left sidebar: Welcome CTA + filterable public repositories */}
        <aside className="space-y-4">
          <div className="rounded-lg border border-border-subtle bg-surface p-4 shadow-sm">
            <div className="flex items-center gap-2.5">
              <StravinMark className="h-6 w-6 shrink-0" />
              <h2 className="font-display text-sm font-semibold text-text-primary">
                Welcome to Stravin
              </h2>
            </div>
            <p className="mt-2 text-xs leading-relaxed text-text-muted">
              Browse public repositories, pull requests, organizations, and profiles — or sign in
              to access your private workspaces.
            </p>
            <div className="mt-3 flex flex-wrap gap-2">
              <Button size="sm" variant="primary" onClick={() => openAuthModal("signin")}>
                Sign in
              </Button>
              <Button size="sm" variant="ghost" onClick={() => openAuthModal("signup")}>
                Sign up
              </Button>
            </div>
          </div>

          <Panel
            title="Public repositories"
            actions={<Badge variant="neutral">{data.repositories.length}</Badge>}
          >
            <div className="space-y-3">
              <input
                type="search"
                aria-label="Filter public repositories"
                value={repoFilter}
                onChange={(e) => setRepoFilter(e.target.value)}
                placeholder="Find a public repository…"
                className="w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 text-xs text-text-primary placeholder:text-text-muted/70 outline-none focus:border-link focus:ring-1 focus:ring-link"
              />
              {dataLoading ? (
                <p className="text-xs text-text-muted">Loading public repositories…</p>
              ) : filteredRepos.length === 0 ? (
                <p className="text-xs text-text-muted">No matching public repositories.</p>
              ) : (
                <ul className="space-y-1.5">
                  {filteredRepos.slice(0, 12).map((repo) => {
                    const href = repoHref(repo);
                    return (
                      <li key={repo.id || href} className="flex items-center justify-between gap-2">
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="truncate font-mono text-xs font-medium text-link transition-colors hover:text-accent-fg hover:underline"
                        >
                          {repo.full_name || `${repo.owner_slug}/${repo.name}`}
                        </a>
                        <Badge variant="neutral">Public</Badge>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          </Panel>
        </aside>

        {/* Center column: Explore Stravin + Public repositories directory + Public PRs */}
        <section className="min-w-0 space-y-5">
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border-subtle bg-surface px-4 py-3.5">
            <div>
              <h1 className="font-display text-lg font-semibold text-text-primary">
                Explore Stravin
              </h1>
              <p className="text-xs text-text-muted">
                Public repositories, open pull requests, and community profiles.
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="primary" onClick={() => openAuthModal("signup")}>
                Sign up
              </Button>
              <Button size="sm" variant="ghost" onClick={() => openAuthModal("signin")}>
                Sign in
              </Button>
            </div>
          </div>

          <Panel
            title="Public repositories"
            actions={<Badge variant="neutral">{filteredRepos.length}</Badge>}
          >
            {dataLoading ? (
              <p className="text-xs text-text-muted">Loading public repositories…</p>
            ) : filteredRepos.length === 0 ? (
              <EmptyState
                title="No public repositories yet"
                description="Sign in to create the first public repository on this Stravin instance."
                action={
                  <Button size="sm" variant="primary" onClick={() => openAuthModal("signin")}>
                    Sign in
                  </Button>
                }
              />
            ) : (
              <ul className="divide-y divide-border-subtle">
                {filteredRepos.map((repo) => {
                  const href = repoHref(repo);
                  const ownerUrl = ownerHref(repo);
                  return (
                    <li
                      key={repo.id || href}
                      className="flex flex-wrap items-start justify-between gap-3 py-3 first:pt-0 last:pb-0"
                    >
                      <div className="min-w-0 space-y-1">
                        <div className="flex flex-wrap items-center gap-1 font-mono text-sm">
                          <a
                            href={ownerUrl}
                            onClick={(e) => handleLinkClick(e, ownerUrl)}
                            className="text-text-muted transition-colors hover:text-link hover:underline"
                          >
                            {repo.owner_slug}
                          </a>
                          <span aria-hidden="true" className="text-text-muted/60">
                            /
                          </span>
                          <a
                            href={href}
                            onClick={(e) => handleLinkClick(e, href)}
                            className="font-semibold text-link transition-colors hover:text-accent-fg hover:underline"
                          >
                            {repo.name}
                          </a>
                        </div>
                        {repo.description?.trim() && (
                          <p className="text-xs text-text-muted">{repo.description.trim()}</p>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        {repo.default_branch && (
                          <span className="font-mono text-[11px] text-text-muted">
                            {repo.default_branch}
                          </span>
                        )}
                        <Badge variant="neutral">Public</Badge>
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </Panel>

          {data.pull_requests.length > 0 && (
            <Panel
              title="Public pull requests"
              actions={<Badge variant="review">{data.pull_requests.length}</Badge>}
            >
              <ul className="divide-y divide-border-subtle">
                {data.pull_requests.map((pr) => {
                  const href = prHref(pr);
                  return (
                    <li
                      key={pr.id}
                      className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0"
                    >
                      <div className="min-w-0">
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="text-sm font-medium text-text-primary transition-colors hover:text-link hover:underline"
                        >
                          <ConventionalTitle text={pr.title} />
                        </a>
                        <p className="mt-0.5 font-mono text-xs text-text-muted">
                          {pr.repo_full_name} #{pr.number} · {pr.source_branch} → {pr.target_branch}
                        </p>
                      </div>
                      <Badge variant="review">{pr.state}</Badge>
                    </li>
                  );
                })}
              </ul>
            </Panel>
          )}
        </section>

        {/* Right sidebar: Public organizations + People / Profiles */}
        <aside className="space-y-4">
          <Panel
            title="Public organizations"
            actions={<Badge variant="neutral">{data.public_organizations.length}</Badge>}
          >
            {dataLoading ? (
              <p className="text-xs text-text-muted">Loading organizations…</p>
            ) : data.public_organizations.length === 0 ? (
              <p className="text-xs text-text-muted">No public organizations yet.</p>
            ) : (
              <ul className="space-y-2.5">
                {data.public_organizations.map((org) => {
                  const fullPath = org.full_path || org.slug;
                  const href = orgHref(fullPath);
                  return (
                    <li key={org.id} className="flex items-start gap-2.5 min-w-0">
                      <Avatar
                        kind="org"
                        src={org.avatar_url}
                        seed={fullPath}
                        name={org.display_name || fullPath}
                        size="sm"
                        className="mt-0.5"
                      />
                      <div className="min-w-0 flex-1">
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="block font-mono text-xs font-semibold text-link transition-colors hover:text-accent-fg hover:underline"
                        >
                          <OrgPathLabel path={fullPath} />
                        </a>
                        {org.display_name && org.display_name !== fullPath && (
                          <p className="truncate text-[11px] text-text-muted">
                            {org.display_name}
                          </p>
                        )}
                        {org.description && (
                          <p className="mt-0.5 line-clamp-2 text-xs text-text-muted">
                            {org.description}
                          </p>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </Panel>

          <Panel
            title="People"
            actions={<Badge variant="neutral">{data.public_users.length}</Badge>}
          >
            {dataLoading ? (
              <p className="text-xs text-text-muted">Loading profiles…</p>
            ) : data.public_users.length === 0 ? (
              <p className="text-xs text-text-muted">No public profiles yet.</p>
            ) : (
              <ul className="space-y-2.5">
                {data.public_users.map((user) => {
                  const href = `/${encodeURIComponent(user.username)}`;
                  return (
                    <li key={user.username} className="flex items-start gap-2.5 min-w-0">
                      <Avatar
                        kind="user"
                        src={user.avatar_url}
                        seed={user.username}
                        name={user.display_name || user.username}
                        size="sm"
                        className="mt-0.5"
                      />
                      <div className="min-w-0 flex-1">
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="block truncate text-xs font-semibold text-text-primary transition-colors hover:text-link hover:underline"
                        >
                          {user.display_name || user.username}
                        </a>
                        <p className="truncate font-mono text-[11px] text-text-muted">
                          @{user.username}
                        </p>
                        {user.bio && (
                          <p className="mt-0.5 line-clamp-2 text-xs text-text-muted">{user.bio}</p>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </Panel>
        </aside>
      </div>
    );
  }

  // Logged-in 3-column Dashboard
  const profilePath = `/${encodeURIComponent(username)}`;

  return (
    <div className="grid w-full grid-cols-1 gap-5 lg:grid-cols-[17rem_minmax(0,1fr)_18rem]">
      {/* Left sidebar: Account card, Nav links, Top repositories with instant filter + New button */}
      <aside className="space-y-4">
        <div className="rounded-lg border border-border-subtle bg-surface p-4">
          <a
            href={profilePath}
            onClick={(e) => handleLinkClick(e, profilePath)}
            className="flex items-center gap-2.5 text-left transition-colors hover:text-link"
          >
            <Avatar
              kind="user"
              src={session.avatar_url}
              seed={username}
              name={username || "ST"}
              size="md"
              className="border-strata-teal/50"
            />
            <div className="min-w-0">
              <p className="truncate font-mono text-sm font-semibold text-text-primary">
                @{username}
              </p>
              <p className="text-[11px] text-text-muted">View profile</p>
            </div>
          </a>

          <nav aria-label="Dashboard navigation" className="mt-3 flex flex-col gap-1 border-t border-border-subtle pt-3">
            <a
              href="/"
              onClick={(e) => handleLinkClick(e, "/")}
              className="rounded-md bg-surface-elevated px-2.5 py-1.5 text-xs font-medium text-text-primary"
            >
              Home
            </a>
            <a
              href="/search"
              onClick={(e) => handleLinkClick(e, "/search")}
              className="rounded-md px-2.5 py-1.5 text-xs font-medium text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
            >
              Search
            </a>
          </nav>
        </div>

        <Panel
          title="Top repositories"
          actions={
            <Button size="sm" variant="primary" onClick={() => onNavigate("/new")}>
              + New
            </Button>
          }
        >
          <div className="space-y-3">
            <input
              type="search"
              aria-label="Filter repositories"
              value={repoFilter}
              onChange={(e) => setRepoFilter(e.target.value)}
              placeholder="Find a repository…"
              className="w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 text-xs text-text-primary placeholder:text-text-muted/70 outline-none focus:border-link focus:ring-1 focus:ring-link"
            />
            {dataLoading ? (
              <p className="text-xs text-text-muted">Loading repositories…</p>
            ) : filteredRepos.length === 0 ? (
              <p className="text-xs text-text-muted">No repositories match.</p>
            ) : (
              <ul className="space-y-1.5">
                {filteredRepos.slice(0, 15).map((repo) => {
                  const href = repoHref(repo, username);
                  return (
                    <li key={repo.id || href} className="flex items-center justify-between gap-2">
                      <a
                        href={href}
                        onClick={(e) => handleLinkClick(e, href)}
                        className="truncate font-mono text-xs font-medium text-link transition-colors hover:text-accent-fg hover:underline"
                      >
                        {repo.full_name || `${repo.owner_slug || username}/${repo.name}`}
                      </a>
                      <Badge variant="neutral">
                        {repo.visibility === "private" ? "Private" : "Public"}
                      </Badge>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        </Panel>
      </aside>

      {/* Center column: Time-aware greeting + quick actions + Pull requests + Recent repositories */}
      <section className="min-w-0 space-y-5">
        <div className="rounded-lg border border-border-subtle bg-surface px-4 py-4">
          <h1 className="font-display text-lg font-semibold text-text-primary">
            {timeGreeting()}, {username}
          </h1>
          <p className="mt-0.5 text-xs text-text-muted">
            Jump into your repositories, open pull requests, and organizations.
          </p>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button size="sm" variant="primary" onClick={() => onNavigate("/new")}>
              New repository
            </Button>
            <Button size="sm" variant="ghost" onClick={() => onNavigate("/orgs/new")}>
              New organization
            </Button>
            <Button size="sm" variant="ghost" onClick={() => onNavigate("/search")}>
              Search
            </Button>
            {username && (
              <Button size="sm" variant="ghost" onClick={() => onNavigate(profilePath)}>
                Your profile
              </Button>
            )}
          </div>
        </div>

        <Panel
          title="Pull requests"
          actions={<Badge variant="review">{data.pull_requests.length}</Badge>}
        >
          {dataLoading ? (
            <p className="text-xs text-text-muted">Loading pull requests…</p>
          ) : data.pull_requests.length === 0 ? (
            <p className="text-xs text-text-muted">
              No open pull requests across your accessible repositories.
            </p>
          ) : (
            <ul className="-m-4 divide-y divide-border-subtle overflow-hidden rounded-b-lg">
              {data.pull_requests.map((pr) => {
                const href = prHref(pr);
                const checksHref = prHref(pr, "checks");
                return (
                  <PullRequestListRow
                    key={pr.id}
                    pr={pr}
                    repoLabel={pr.repo_full_name || prRepoKey(pr)}
                    checkSummary={checkSummaryByPrId.get(pr.id) ?? null}
                    href={href}
                    onOpenPr={(e) => handleLinkClick(e, href)}
                    checksHref={checksHref}
                    onOpenChecks={(e) => handleLinkClick(e, checksHref)}
                  />
                );
              })}
            </ul>
          )}
        </Panel>

        <Panel
          title="Recent repositories"
          actions={<Badge variant="neutral">{filteredRepos.length}</Badge>}
        >
          {dataLoading ? (
            <p className="text-xs text-text-muted">Loading repositories…</p>
          ) : filteredRepos.length === 0 ? (
            <EmptyState
              title="No repositories yet"
              description="Create your first repository or organization to get started."
              action={
                <Button size="sm" variant="primary" onClick={() => onNavigate("/new")}>
                  Create repository
                </Button>
              }
            />
          ) : (
            <ul className="divide-y divide-border-subtle">
              {filteredRepos.map((repo) => {
                const href = repoHref(repo, username);
                const ownerUrl = ownerHref(repo, username);
                return (
                  <li
                    key={repo.id || href}
                    className="flex flex-wrap items-start justify-between gap-3 py-3 first:pt-0 last:pb-0"
                  >
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-1 font-mono text-sm">
                        <a
                          href={ownerUrl}
                          onClick={(e) => handleLinkClick(e, ownerUrl)}
                          className="text-text-muted transition-colors hover:text-link hover:underline"
                        >
                          {repo.owner_slug || username}
                        </a>
                        <span aria-hidden="true" className="text-text-muted/60">
                          /
                        </span>
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="font-semibold text-link transition-colors hover:text-accent-fg hover:underline"
                        >
                          {repo.name}
                        </a>
                      </div>
                      {repo.description?.trim() && (
                        <p className="text-xs text-text-muted">{repo.description.trim()}</p>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {repo.default_branch && (
                        <span className="font-mono text-[11px] text-text-muted">
                          {repo.default_branch}
                        </span>
                      )}
                      <Badge variant="neutral">
                        {repo.visibility === "private" ? "Private" : "Public"}
                      </Badge>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </Panel>
      </section>

      {/* Right sidebar: Your organizations + Explore */}
      <aside className="space-y-4">
        <Panel
          title="Your organizations"
          actions={<Badge variant="neutral">{data.organizations.length}</Badge>}
        >
          {dataLoading ? (
            <p className="text-xs text-text-muted">Loading organizations…</p>
          ) : data.organizations.length === 0 ? (
            <div className="space-y-2">
              <p className="text-xs text-text-muted">You are not in any organizations yet.</p>
              <Button size="sm" variant="ghost" onClick={() => onNavigate("/orgs/new")}>
                Create organization
              </Button>
            </div>
          ) : (
            <ul className="space-y-2">
              {data.organizations.map((org) => {
                const fullPath = org.full_path || org.slug;
                const href = orgHref(fullPath);
                return (
                  <li key={org.org_id} className="flex items-start justify-between gap-2">
                    <a
                      href={href}
                      onClick={(e) => handleLinkClick(e, href)}
                      className="flex min-w-0 flex-1 items-start gap-2 font-mono text-xs font-semibold text-link transition-colors hover:text-accent-fg hover:underline"
                    >
                      <Avatar
                        kind={org.is_personal ? "user" : "org"}
                        src={org.avatar_url}
                        seed={fullPath}
                        name={org.display_name || fullPath}
                        alt=""
                        size="xs"
                        className="mt-0.5"
                      />
                      <OrgPathLabel path={fullPath} />
                    </a>
                    {org.role && (
                      <Badge variant="neutral" className="shrink-0 self-start">
                        {org.role}
                      </Badge>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </Panel>

        <Panel title="Explore">
          <div className="space-y-4">
            {data.public_organizations.length > 0 && (
              <div>
                <h3 className="text-[11px] font-semibold uppercase tracking-wide text-text-muted">
                  Public organizations
                </h3>
                <ul className="mt-1.5 space-y-1.5">
                  {data.public_organizations.slice(0, 6).map((org) => {
                    const fullPath = org.full_path || org.slug;
                    const href = orgHref(fullPath);
                    return (
                      <li key={org.id} className="min-w-0">
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="flex items-start gap-2 font-mono text-xs font-semibold text-link transition-colors hover:text-accent-fg hover:underline"
                        >
                          <Avatar
                            kind="org"
                            src={org.avatar_url}
                            seed={fullPath}
                            name={org.display_name || fullPath}
                            alt=""
                            size="xs"
                            className="mt-0.5"
                          />
                          <OrgPathLabel path={fullPath} />
                        </a>
                      </li>
                    );
                  })}
                </ul>
              </div>
            )}

            {data.public_users.length > 0 && (
              <div>
                <h3 className="text-[11px] font-semibold uppercase tracking-wide text-text-muted">
                  People
                </h3>
                <ul className="mt-1.5 space-y-1.5">
                  {data.public_users.slice(0, 6).map((user) => {
                    const href = `/${encodeURIComponent(user.username)}`;
                    return (
                      <li key={user.username} className="truncate">
                        <a
                          href={href}
                          onClick={(e) => handleLinkClick(e, href)}
                          className="inline-flex max-w-full items-center gap-2 text-xs text-text-primary transition-colors hover:text-link hover:underline"
                        >
                          <Avatar
                            kind="user"
                            src={user.avatar_url}
                            seed={user.username}
                            name={user.display_name || user.username}
                            alt=""
                            size="xs"
                          />
                          <span className="truncate">
                            {user.display_name || user.username}{" "}
                            <span className="font-mono text-text-muted">@{user.username}</span>
                          </span>
                        </a>
                      </li>
                    );
                  })}
                </ul>
              </div>
            )}

            {data.public_organizations.length === 0 && data.public_users.length === 0 && (
              <p className="text-xs text-text-muted">No public directory entries yet.</p>
            )}
          </div>
        </Panel>
      </aside>
    </div>
  );
}
