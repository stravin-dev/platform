import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from "react";
import {
  AuthProvider,
  Badge,
  Button,
  EmptyState,
  NotificationBell,
  Panel,
  ResponsiveDrawer,
  StravinMark,
  ThemeProvider,
  ThemeToggle,
  useAuth,
  type RepositoryItem,
  type SessionUser,
  type StravinApiClient,
} from "@stravin/ui";
import {
  encodePathSegments,
  parseRoute,
  type ParsedRoute,
  type RepoTabKind,
} from "./router";

const RepoOverviewPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.RepoOverviewPage })),
);
const CommitLogPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.CommitLogPage })),
);
const UserProfilePage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.UserProfilePage })),
);
const OrgProfilePage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.OrgProfilePage })),
);
const CreateRepoPage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.CreateRepoPage })),
);
const CreateOrgPage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.CreateOrgPage })),
);
const AcceptInvitationPage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.AcceptInvitationPage })),
);
const PullsPage = lazy(() => import("@stravin/review"));
const ActionsPage = lazy(() => import("@stravin/run"));
const MergeQueuePage = lazy(() => import("@stravin/gate"));
const SearchPage = lazy(() => import("@stravin/index-client"));
const SettingsPage = lazy(() => import("@stravin/settings"));

const OWNER_LINK_CLASS =
  "hidden cursor-pointer font-mono text-xs font-semibold text-text-primary transition-colors hover:text-accent-fg sm:inline";

function HomePage({ onNavigate }: { onNavigate: (path: string) => void }) {
  const { session, loading, client, openAuthModal } = useAuth();
  const [repos, setRepos] = useState<RepositoryItem[]>([]);
  const [reposLoading, setReposLoading] = useState(false);

  useEffect(() => {
    if (!session.authenticated || !session.username) {
      setRepos([]);
      return;
    }
    let active = true;
    setReposLoading(true);
    client
      .listUserRepos(session.username)
      .then((list) => {
        if (active) setRepos(list);
      })
      .catch(() => {
        if (active) setRepos([]);
      })
      .finally(() => {
        if (active) setReposLoading(false);
      });
    return () => {
      active = false;
    };
  }, [client, session.authenticated, session.username]);

  if (loading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Loading workspace…
      </div>
    );
  }

  if (!session.authenticated) {
    return (
      <div className="mx-auto max-w-2xl py-10">
        <EmptyState
          title="Welcome to Stravin"
          description="Sign in or create an account to browse your repositories, open pull requests, run workflows, and search code."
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
      </div>
    );
  }

  return (
    <div className="w-full space-y-5">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle pb-4">
        <div>
          <h1 className="font-display text-lg font-semibold text-text-primary">
            Repositories
          </h1>
          <p className="text-xs text-text-muted">
            Signed in as <span className="font-mono text-text-primary">{session.username}</span>
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="primary" onClick={() => onNavigate("/new")}>
            New repository
          </Button>
          <Button size="sm" variant="ghost" onClick={() => onNavigate("/orgs/new")}>
            New organization
          </Button>
          {session.username && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => onNavigate(`/u/${encodeURIComponent(session.username ?? "")}`)}
            >
              View profile
            </Button>
          )}
        </div>
      </header>

      <Panel
        title="Your Repositories"
        actions={<Badge variant="neutral">{repos.length}</Badge>}
      >
        {reposLoading ? (
          <p className="text-xs text-text-muted">Loading repositories…</p>
        ) : repos.length === 0 ? (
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
            {repos.map((repo) => {
              const ownerSlug = repo.owner_slug || session.username || "";
              const path = `/${encodeURIComponent(ownerSlug)}/${encodeURIComponent(repo.name)}`;
              return (
                <li
                  key={repo.id}
                  className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                >
                  <div className="min-w-0">
                    <a
                      href={path}
                      onClick={(e) => {
                        if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey && e.button === 0) {
                          e.preventDefault();
                          onNavigate(path);
                        }
                      }}
                      className="font-mono text-sm font-semibold text-link transition-colors hover:text-accent-fg hover:underline"
                    >
                      {repo.full_name || `${ownerSlug}/${repo.name}`}
                    </a>
                    {repo.description && (
                      <p className="mt-0.5 text-xs text-text-muted">{repo.description}</p>
                    )}
                  </div>
                  <Badge variant="neutral">
                    {repo.visibility === "private" ? "Private" : "Public"}
                  </Badge>
                </li>
              );
            })}
          </ul>
        )}
      </Panel>
    </div>
  );
}

function ShellLayout() {
  const { session, loading, client, signOut, openAuthModal } = useAuth();
  const [locationPath, setLocationPath] = useState<string>(
    () => window.location.pathname + window.location.search,
  );
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [createMenuOpen, setCreateMenuOpen] = useState(false);
  const [ownerRepos, setOwnerRepos] = useState<RepositoryItem[]>([]);
  const createMenuRef = useRef<HTMLDivElement>(null);

  const parsed: ParsedRoute = parseRoute(locationPath);

  const isRepoSurface =
    parsed.kind === "code" || parsed.kind === "commits" || parsed.kind === "repo-tab";
  const activeOrg =
    parsed.kind === "org" ||
    parsed.kind === "code" ||
    parsed.kind === "commits" ||
    parsed.kind === "repo-tab"
      ? parsed.org
      : null;
  const activeRepo = isRepoSurface ? parsed.repo : null;

  const activeRepoTab: "code" | RepoTabKind | null =
    parsed.kind === "code" || parsed.kind === "commits"
      ? "code"
      : parsed.kind === "repo-tab"
        ? parsed.tab
        : null;

  useEffect(() => {
    if (!isRepoSurface || !activeOrg) {
      setOwnerRepos([]);
      return;
    }
    let active = true;
    client
      .listOrgRepos(activeOrg)
      .then((list) => {
        if (active) setOwnerRepos(list);
      })
      .catch(() =>
        client
          .listUserRepos(activeOrg)
          .then((list) => {
            if (active) setOwnerRepos(list);
          })
          .catch(() => {
            if (active) setOwnerRepos([]);
          }),
      );
    return () => {
      active = false;
    };
  }, [activeOrg, client, isRepoSurface]);

  useEffect(() => {
    const onPopState = () =>
      setLocationPath(window.location.pathname + window.location.search);
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  useEffect(() => {
    if (!createMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        createMenuRef.current &&
        !createMenuRef.current.contains(e.target as Node)
      ) {
        setCreateMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setCreateMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [createMenuOpen]);

  const navigate = useCallback((nextPath: string) => {
    setMobileMenuOpen(false);
    setCreateMenuOpen(false);
    const current = window.location.pathname + window.location.search;
    if (nextPath !== current) {
      window.history.pushState(null, "", nextPath);
    }
    setLocationPath(nextPath);
  }, []);

  const handleLinkClick = useCallback(
    (e: ReactMouseEvent<HTMLAnchorElement>, path: string) => {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
        return;
      }
      e.preventDefault();
      navigate(path);
    },
    [navigate],
  );

  useEffect(() => {
    if (parsed.kind !== "org" || typeof client.resolveOrgPath !== "function") {
      return;
    }
    let active = true;
    client
      .resolveOrgPath(parsed.org)
      .then((res) => {
        if (!active || !res.redirect || !res.canonical_path) return;
        if (res.canonical_path.toLowerCase() === parsed.org.toLowerCase()) return;
        const encoded = encodePathSegments(res.canonical_path);
        const target =
          parsed.initialTab === "settings"
            ? res.canonical_path.includes("/")
              ? `/${encoded}/-/org/settings`
              : `/${encoded}/-/settings`
            : `/${encoded}`;
        window.history.replaceState(null, "", target);
        setLocationPath(target);
      })
      .catch(() => {
        // Ignore resolution errors; OrgProfilePage will display 404/error state.
      });
    return () => {
      active = false;
    };
  }, [client, parsed]);

  const navigateRepoTab = (tab: "code" | RepoTabKind) => {
    if (!activeOrg || !activeRepo) return;
    const orgUrl = encodePathSegments(activeOrg);
    const repoUrl = encodeURIComponent(activeRepo);
    if (tab === "code") {
      navigate(`/${orgUrl}/${repoUrl}`);
    } else if (activeOrg.includes("/")) {
      navigate(`/${orgUrl}/${repoUrl}/-/${tab}`);
    } else {
      navigate(`/${orgUrl}/${repoUrl}/${tab}`);
    }
  };

  const handleSelectRepo = (nextRepo: string) => {
    if (!activeOrg || !nextRepo) return;
    navigate(`/${encodePathSegments(activeOrg)}/${encodeURIComponent(nextRepo)}`);
  };

  const repoOptions = useMemo(() => {
    if (!isRepoSurface || !activeRepo) return [];
    const names = ownerRepos.map((r) => r.name);
    if (!names.includes(activeRepo)) {
      return [activeRepo, ...names];
    }
    return names;
  }, [activeRepo, isRepoSurface, ownerRepos]);

  const ownerSegment =
    parsed.kind === "user"
      ? {
          label: parsed.username,
          href: `/u/${encodeURIComponent(parsed.username)}`,
        }
      : activeOrg
        ? {
            label: activeOrg,
            href: activeOrg.includes("/")
              ? `/o/${encodePathSegments(activeOrg)}`
              : `/${encodePathSegments(activeOrg)}`,
          }
        : null;

  const initials = (session.username ?? "ST").slice(0, 2).toUpperCase();

  return (
    <div className="min-h-screen w-full bg-canvas text-text-primary">
      {/* 4-tier full-width responsive header: <768px (px-3), 768-1023px (md:px-4), 1024-1439px (lg:px-5), >=1440px (2xl:px-6) */}
      <header className="sticky top-0 z-30 w-full border-b border-border-subtle bg-surface/95 backdrop-blur">
        <div className="flex w-full items-center justify-between gap-3 px-3 py-2.5 md:px-4 lg:px-5 2xl:px-6">
          <div className="flex min-w-0 items-center gap-2.5">
            <button
              type="button"
              aria-label="Open navigation menu"
              onClick={() => setMobileMenuOpen(true)}
              className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border border-border-subtle text-text-muted hover:text-text-primary md:hidden"
            >
              ☰
            </button>

            <a
              href="/"
              onClick={(e) => handleLinkClick(e, "/")}
              className="flex cursor-pointer items-center gap-2 text-left"
            >
              <StravinMark className="h-6 w-6 shrink-0" />
              <span className="font-display text-base font-semibold tracking-tight text-text-primary">
                Stravin
              </span>
            </a>

            {ownerSegment && (
              <>
                <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
                  /
                </span>
                <a
                  href={ownerSegment.href}
                  onClick={(e) => handleLinkClick(e, ownerSegment.href)}
                  className={OWNER_LINK_CLASS}
                >
                  {ownerSegment.label}
                </a>
              </>
            )}

            {isRepoSurface && activeRepo && (
              <>
                <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
                  /
                </span>

                <label className="hidden items-center gap-1.5 sm:flex">
                  <span className="sr-only">Select repository</span>
                  <select
                    aria-label="Repository selector"
                    value={activeRepo}
                    onChange={(e) => handleSelectRepo(e.target.value)}
                    className="rounded-md border border-border-subtle bg-canvas px-2.5 py-1 font-mono text-xs font-semibold text-text-primary outline-none focus:border-link"
                  >
                    {repoOptions.map((repo) => (
                      <option key={repo} value={repo}>
                        {repo}
                      </option>
                    ))}
                  </select>
                </label>
              </>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <ThemeToggle />
            {loading ? (
              <span className="text-xs text-text-muted">Checking session…</span>
            ) : session.authenticated ? (
              <>
                <div ref={createMenuRef} className="relative">
                  <button
                    type="button"
                    aria-label="Create new"
                    aria-haspopup="menu"
                    aria-expanded={createMenuOpen}
                    onClick={() => setCreateMenuOpen((prev) => !prev)}
                    className="inline-flex h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-border-subtle bg-canvas px-2 font-mono text-xs font-semibold text-text-primary transition-colors hover:border-accent-fg/60 hover:bg-surface-elevated"
                    title="Create new repository or organization"
                  >
                    <span aria-hidden="true">+</span>
                    <span aria-hidden="true" className="text-[10px] text-text-muted">
                      ▾
                    </span>
                  </button>
                  {createMenuOpen && (
                    <div
                      role="menu"
                      aria-label="Create new menu"
                      className="absolute right-0 z-40 mt-1.5 w-48 rounded-lg border border-border-subtle bg-surface py-1 shadow-xl"
                    >
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => navigate("/new")}
                        className="flex w-full cursor-pointer items-center px-3 py-2 text-left text-xs text-text-primary hover:bg-surface-elevated"
                      >
                        New repository
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => navigate("/orgs/new")}
                        className="flex w-full cursor-pointer items-center px-3 py-2 text-left text-xs text-text-primary hover:bg-surface-elevated"
                      >
                        New organization
                      </button>
                    </div>
                  )}
                </div>
                <NotificationBell />
                <button
                  type="button"
                  onClick={() => {
                    if (session.username) {
                      navigate(`/u/${encodeURIComponent(session.username)}`);
                    }
                  }}
                  className="hidden cursor-pointer items-center gap-2 rounded-md px-1.5 py-1 transition-colors hover:bg-surface-elevated sm:flex"
                  title="Open user profile"
                >
                  <span
                    aria-hidden="true"
                    className="inline-flex h-7 w-7 items-center justify-center rounded-full border border-strata-teal/50 bg-strata-teal/20 font-mono text-[11px] font-semibold text-text-primary"
                  >
                    {initials}
                  </span>
                  <span className="font-mono text-xs text-text-primary">
                    {session.username}
                  </span>
                  {session.role && <Badge variant="gate">{session.role}</Badge>}
                </button>
                <Button size="sm" variant="ghost" onClick={() => void signOut()}>
                  Sign out
                </Button>
              </>
            ) : (
              <>
                <Button size="sm" variant="ghost" onClick={() => openAuthModal("signin")}>
                  Sign in
                </Button>
                <Button size="sm" variant="primary" onClick={() => openAuthModal("signup")}>
                  Sign up
                </Button>
              </>
            )}
          </div>
        </div>

        {/* Repository tab bar with product-layer 2px underlines */}
        {isRepoSurface && (
          <nav
            aria-label="Primary"
            className="flex w-full items-center gap-1 overflow-x-auto border-t border-border-subtle/60 px-3 md:px-4 lg:px-5 2xl:px-6"
          >
            <button
              type="button"
              onClick={() => navigateRepoTab("code")}
              aria-current={activeRepoTab === "code" ? "page" : undefined}
              className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                activeRepoTab === "code"
                  ? "border-strata-teal text-text-primary"
                  : "border-transparent text-text-muted hover:text-accent-fg"
              }`}
            >
              Code
            </button>
            <button
              type="button"
              onClick={() => navigateRepoTab("pulls")}
              aria-current={activeRepoTab === "pulls" ? "page" : undefined}
              className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                activeRepoTab === "pulls"
                  ? "border-accent-review text-text-primary"
                  : "border-transparent text-text-muted hover:text-accent-fg"
              }`}
            >
              Pull Requests
            </button>
            <button
              type="button"
              onClick={() => navigateRepoTab("actions")}
              aria-current={activeRepoTab === "actions" ? "page" : undefined}
              className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                activeRepoTab === "actions"
                  ? "border-accent-run text-text-primary"
                  : "border-transparent text-text-muted hover:text-accent-fg"
              }`}
            >
              Actions
            </button>
            <button
              type="button"
              onClick={() => navigateRepoTab("queue")}
              aria-current={activeRepoTab === "queue" ? "page" : undefined}
              className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                activeRepoTab === "queue"
                  ? "border-accent-gate text-text-primary"
                  : "border-transparent text-text-muted hover:text-accent-fg"
              }`}
            >
              Merge Queue
            </button>
            <button
              type="button"
              onClick={() => navigateRepoTab("search")}
              aria-current={activeRepoTab === "search" ? "page" : undefined}
              className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                activeRepoTab === "search"
                  ? "border-accent-index text-text-primary"
                  : "border-transparent text-text-muted hover:text-accent-fg"
              }`}
            >
              Code Search
            </button>
            <button
              type="button"
              onClick={() => navigateRepoTab("settings")}
              aria-current={activeRepoTab === "settings" ? "page" : undefined}
              className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                activeRepoTab === "settings"
                  ? "border-strata-teal text-text-primary"
                  : "border-transparent text-text-muted hover:text-accent-fg"
              }`}
            >
              Settings
            </button>
          </nav>
        )}
      </header>

      <ResponsiveDrawer
        open={mobileMenuOpen}
        onClose={() => setMobileMenuOpen(false)}
        title="Stravin Navigation"
      >
        <div className="space-y-4">
          {isRepoSurface && activeOrg && activeRepo && (
            <>
              <div>
                <label htmlFor="mobile-repo" className="block text-xs font-medium text-text-muted">
                  Repository
                </label>
                <select
                  id="mobile-repo"
                  value={activeRepo}
                  onChange={(e) => handleSelectRepo(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-2 font-mono text-xs text-link"
                >
                  {repoOptions.map((repo) => (
                    <option key={repo} value={repo}>
                      {activeOrg}/{repo}
                    </option>
                  ))}
                </select>
              </div>
              <div className="flex flex-col gap-1">
                <Button
                  variant={activeRepoTab === "code" ? "secondary" : "ghost"}
                  onClick={() => navigateRepoTab("code")}
                  className="justify-start"
                >
                  Code
                </Button>
                <Button
                  variant={activeRepoTab === "pulls" ? "secondary" : "ghost"}
                  onClick={() => navigateRepoTab("pulls")}
                  className="justify-start"
                >
                  Pull Requests
                </Button>
                <Button
                  variant={activeRepoTab === "actions" ? "secondary" : "ghost"}
                  onClick={() => navigateRepoTab("actions")}
                  className="justify-start"
                >
                  Actions
                </Button>
                <Button
                  variant={activeRepoTab === "queue" ? "secondary" : "ghost"}
                  onClick={() => navigateRepoTab("queue")}
                  className="justify-start"
                >
                  Merge Queue
                </Button>
                <Button
                  variant={activeRepoTab === "search" ? "secondary" : "ghost"}
                  onClick={() => navigateRepoTab("search")}
                  className="justify-start"
                >
                  Code Search
                </Button>
                <Button
                  variant={activeRepoTab === "settings" ? "secondary" : "ghost"}
                  onClick={() => navigateRepoTab("settings")}
                  className="justify-start"
                >
                  Settings
                </Button>
              </div>
              <hr className="my-2 border-border-subtle" />
            </>
          )}

          <div className="flex flex-col gap-1">
            {activeOrg && (
              <Button
                variant={parsed.kind === "org" ? "secondary" : "ghost"}
                onClick={() => navigate(`/${encodeURIComponent(activeOrg)}`)}
                className="justify-start"
              >
                Org: {activeOrg}
              </Button>
            )}
            <Button
              variant={parsed.kind === "home" ? "secondary" : "ghost"}
              onClick={() => navigate("/")}
              className="justify-start"
            >
              Home
            </Button>
            <Button
              variant={parsed.kind === "search" ? "secondary" : "ghost"}
              onClick={() => navigate("/search")}
              className="justify-start"
            >
              Code Search
            </Button>
            <Button
              variant={parsed.kind === "settings" ? "secondary" : "ghost"}
              onClick={() => navigate("/settings")}
              className="justify-start"
            >
              Settings
            </Button>
            {session.authenticated && session.username && (
              <>
                <Button
                  variant={parsed.kind === "user" ? "secondary" : "ghost"}
                  onClick={() => navigate(`/u/${encodeURIComponent(session.username ?? "")}`)}
                  className="justify-start"
                >
                  Profile: {session.username}
                </Button>
                <Button
                  variant={parsed.kind === "new-repo" ? "secondary" : "ghost"}
                  onClick={() => navigate("/new")}
                  className="justify-start"
                >
                  + New Repository
                </Button>
                <Button
                  variant={parsed.kind === "new-org" ? "secondary" : "ghost"}
                  onClick={() => navigate("/orgs/new")}
                  className="justify-start"
                >
                  + New Organization
                </Button>
              </>
            )}
          </div>
        </div>
      </ResponsiveDrawer>

      <main className="w-full px-3 py-5 md:px-4 lg:px-5 2xl:px-6">
        <Suspense
          fallback={
            <div className="w-full text-sm text-text-muted">
              Loading module…
            </div>
          }
        >
          {parsed.kind === "home" ? (
            <HomePage onNavigate={navigate} />
          ) : parsed.kind === "search" ? (
            <SearchPage />
          ) : parsed.kind === "settings" ? (
            <SettingsPage />
          ) : parsed.kind === "new-repo" ? (
            <CreateRepoPage defaultOwner={parsed.defaultOwner} onNavigate={navigate} />
          ) : parsed.kind === "new-org" ? (
            <CreateOrgPage onNavigate={navigate} />
          ) : parsed.kind === "accept-invitation" ? (
            <AcceptInvitationPage token={parsed.token} onNavigate={navigate} />
          ) : parsed.kind === "user" ? (
            <UserProfilePage username={parsed.username} onNavigate={navigate} />
          ) : parsed.kind === "org" ? (
            <OrgProfilePage
              org={parsed.org}
              initialTab={parsed.initialTab}
              onNavigate={navigate}
            />
          ) : parsed.kind === "code" ? (
            <RepoOverviewPage
              org={parsed.org}
              repo={parsed.repo}
              initialRef={parsed.ref}
              initialMode={parsed.mode}
              initialPath={parsed.path}
              onNavigate={navigate}
            />
          ) : parsed.kind === "commits" ? (
            <CommitLogPage
              org={parsed.org}
              repo={parsed.repo}
              initialRef={parsed.ref}
              initialPath={parsed.path}
              onNavigate={navigate}
            />
          ) : parsed.tab === "pulls" ? (
            <PullsPage repoId={parsed.repo} />
          ) : parsed.tab === "actions" ? (
            <ActionsPage repoId={parsed.repo} />
          ) : parsed.tab === "queue" ? (
            <MergeQueuePage repoId={parsed.repo} />
          ) : parsed.tab === "search" ? (
            <SearchPage repoId={parsed.repo} />
          ) : (
            <SettingsPage repoId={parsed.repo} />
          )}
        </Suspense>
      </main>
    </div>
  );
}

export interface AppProps {
  client?: StravinApiClient;
  initialSession?: SessionUser;
}

export function App({ client, initialSession }: AppProps = {}) {
  return (
    <ThemeProvider>
      <AuthProvider client={client} initialSession={initialSession}>
        <ShellLayout />
      </AuthProvider>
    </ThemeProvider>
  );
}
