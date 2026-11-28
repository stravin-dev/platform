import { Suspense, lazy, useCallback, useEffect, useRef, useState } from "react";
import {
  AuthProvider,
  Badge,
  Button,
  NotificationBell,
  ResponsiveDrawer,
  StravinMark,
  useAuth,
} from "@stravin/ui";
import { parseRoute, type ParsedRoute, type RepoTabKind } from "./router";

const RepoOverviewPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.RepoOverviewPage })),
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

const DEFAULT_REPOS = ["platform", "core", "architecture"];

function ShellLayout() {
  const { session, loading, signOut, openAuthModal } = useAuth();
  const defaultOrg = session.tenant_id ?? "stravin-dev";
  const [selectedRepo, setSelectedRepo] = useState<string>(DEFAULT_REPOS[0] ?? "platform");
  const [locationPath, setLocationPath] = useState<string>(
    () => window.location.pathname + window.location.search,
  );
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [createMenuOpen, setCreateMenuOpen] = useState(false);
  const createMenuRef = useRef<HTMLDivElement>(null);

  const parsed: ParsedRoute = parseRoute(locationPath, defaultOrg, selectedRepo);

  const activeOrg =
    parsed.kind === "org"
      ? parsed.org
      : parsed.kind === "code" || parsed.kind === "repo-tab"
        ? parsed.org
        : defaultOrg;

  const activeRepo =
    parsed.kind === "code" || parsed.kind === "repo-tab"
      ? parsed.repo
      : selectedRepo;

  useEffect(() => {
    if (parsed.kind === "code" || parsed.kind === "repo-tab") {
      setSelectedRepo(parsed.repo);
    }
  }, [parsed]);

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

  const navigateRepoTab = (tab: "code" | RepoTabKind) => {
    if (tab === "code") {
      navigate(`/${encodeURIComponent(activeOrg)}/${encodeURIComponent(activeRepo)}`);
    } else {
      navigate(`/${encodeURIComponent(activeOrg)}/${encodeURIComponent(activeRepo)}/${tab}`);
    }
  };

  const handleSelectRepo = (nextRepo: string) => {
    setSelectedRepo(nextRepo);
    navigate(`/${encodeURIComponent(activeOrg)}/${encodeURIComponent(nextRepo)}`);
  };

  const initials = (session.username ?? "ST").slice(0, 2).toUpperCase();
  const isRepoSurface = parsed.kind === "code" || parsed.kind === "repo-tab";
  const activeRepoTab: "code" | RepoTabKind | null =
    parsed.kind === "code"
      ? "code"
      : parsed.kind === "repo-tab"
        ? parsed.tab
        : null;

  const repoOptions = DEFAULT_REPOS.includes(activeRepo)
    ? DEFAULT_REPOS
    : [activeRepo, ...DEFAULT_REPOS];

  return (
    <div className="min-h-screen w-full bg-canvas text-text-primary">
      {/* 4-tier full-width responsive header: <768px (px-3), 768-1023px (md:px-4), 1024-1439px (lg:px-5), >=1440px (2xl:px-6) */}
      <header className="sticky top-0 z-30 w-full border-b border-border-subtle bg-slate-900/95 backdrop-blur">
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

            <button
              type="button"
              onClick={() => navigate(`/${encodeURIComponent(activeOrg)}/${encodeURIComponent(activeRepo)}`)}
              className="flex cursor-pointer items-center gap-2 text-left"
            >
              <StravinMark className="h-6 w-6 shrink-0" />
              <span className="font-display text-base font-semibold tracking-tight text-limestone-50">
                Stravin
              </span>
            </button>

            {parsed.kind === "user" ? (
              <>
                <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
                  /
                </span>
                <span className="hidden font-mono text-xs font-semibold text-limestone-50 sm:inline">
                  @{parsed.username}
                </span>
              </>
            ) : (
              <>
                <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
                  /
                </span>

                <button
                  type="button"
                  onClick={() => navigate(`/${encodeURIComponent(activeOrg)}`)}
                  className="hidden cursor-pointer font-mono text-xs text-text-muted transition-colors hover:text-glacier-mint sm:inline"
                >
                  {activeOrg}
                </button>

                {isRepoSurface && (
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
                        className="rounded-md border border-border-subtle bg-basalt-950 px-2.5 py-1 font-mono text-xs font-semibold text-limestone-50 outline-none focus:border-glacier-mint"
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
              </>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-2">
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
                    className="inline-flex h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-border-subtle bg-surface px-2 font-mono text-xs font-semibold text-limestone-50 transition-colors hover:border-glacier-mint/60 hover:bg-slate-800"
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
                      className="absolute right-0 z-40 mt-1.5 w-48 rounded-lg border border-border-subtle bg-slate-900 py-1 shadow-xl"
                    >
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => navigate("/new")}
                        className="flex w-full cursor-pointer items-center px-3 py-2 text-left text-xs text-limestone-50 hover:bg-slate-800"
                      >
                        New repository
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => navigate("/orgs/new")}
                        className="flex w-full cursor-pointer items-center px-3 py-2 text-left text-xs text-limestone-50 hover:bg-slate-800"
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
                  className="hidden cursor-pointer items-center gap-2 rounded-md px-1.5 py-1 transition-colors hover:bg-slate-800/70 sm:flex"
                  title="Open user profile"
                >
                  <span
                    aria-hidden="true"
                    className="inline-flex h-7 w-7 items-center justify-center rounded-full border border-glacier-mint/50 bg-abyss-teal/40 font-mono text-[11px] font-semibold text-limestone-50"
                  >
                    {initials}
                  </span>
                  <span className="font-mono text-xs text-limestone-50">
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
                  ? "border-strata-teal text-limestone-50"
                  : "border-transparent text-text-muted hover:text-text-primary"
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
                  ? "border-accent-review text-limestone-50"
                  : "border-transparent text-text-muted hover:text-text-primary"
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
                  ? "border-accent-run text-limestone-50"
                  : "border-transparent text-text-muted hover:text-text-primary"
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
                  ? "border-accent-gate text-limestone-50"
                  : "border-transparent text-text-muted hover:text-text-primary"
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
                  ? "border-accent-index text-limestone-50"
                  : "border-transparent text-text-muted hover:text-text-primary"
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
                  ? "border-strata-teal text-limestone-50"
                  : "border-transparent text-text-muted hover:text-text-primary"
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
          <div>
            <label htmlFor="mobile-repo" className="block text-xs font-medium text-text-muted">
              Repository
            </label>
            <select
              id="mobile-repo"
              value={activeRepo}
              onChange={(e) => handleSelectRepo(e.target.value)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-2 font-mono text-xs text-glacier-mint"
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
            <hr className="my-2 border-border-subtle" />
            <Button
              variant={parsed.kind === "org" ? "secondary" : "ghost"}
              onClick={() => navigate(`/${encodeURIComponent(activeOrg)}`)}
              className="justify-start"
            >
              Org: @{activeOrg}
            </Button>
            {session.authenticated && session.username && (
              <>
                <Button
                  variant={parsed.kind === "user" ? "secondary" : "ghost"}
                  onClick={() => navigate(`/u/${encodeURIComponent(session.username ?? "")}`)}
                  className="justify-start"
                >
                  Profile: @{session.username}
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
          {parsed.kind === "new-repo" ? (
            <CreateRepoPage defaultOwner={parsed.defaultOwner} onNavigate={navigate} />
          ) : parsed.kind === "new-org" ? (
            <CreateOrgPage onNavigate={navigate} />
          ) : parsed.kind === "accept-invitation" ? (
            <AcceptInvitationPage token={parsed.token} onNavigate={navigate} />
          ) : parsed.kind === "user" ? (
            <UserProfilePage username={parsed.username} onNavigate={navigate} />
          ) : parsed.kind === "org" ? (
            <OrgProfilePage org={parsed.org} onNavigate={navigate} />
          ) : parsed.kind === "code" ? (
            <RepoOverviewPage
              org={parsed.org}
              repo={parsed.repo}
              initialRef={parsed.ref}
              initialMode={parsed.mode}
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

export function App() {
  return (
    <AuthProvider>
      <ShellLayout />
    </AuthProvider>
  );
}
