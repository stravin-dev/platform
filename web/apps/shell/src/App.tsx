import { Suspense, lazy, useEffect, useState } from "react";
import {
  AuthProvider,
  Badge,
  Button,
  NotificationBell,
  ResponsiveDrawer,
  StravinMark,
  useAuth,
} from "@stravin/ui";

const PullsPage = lazy(() => import("@stravin/review"));
const ActionsPage = lazy(() => import("@stravin/run"));
const MergeQueuePage = lazy(() => import("@stravin/gate"));
const SearchPage = lazy(() => import("@stravin/index-client"));
const SettingsPage = lazy(() => import("@stravin/settings"));

type RoutePath = "/pulls" | "/actions" | "/queue" | "/search" | "/settings";

const DEFAULT_REPOS = ["platform", "core", "architecture"];

function resolveRoute(pathname: string): RoutePath {
  if (pathname.startsWith("/actions")) return "/actions";
  if (pathname.startsWith("/queue")) return "/queue";
  if (pathname.startsWith("/search")) return "/search";
  if (pathname.startsWith("/settings")) return "/settings";
  return "/pulls";
}

function ShellLayout() {
  const { session, loading, signOut, openAuthModal } = useAuth();
  const [route, setRoute] = useState<RoutePath>(() =>
    resolveRoute(window.location.pathname),
  );
  const [repoId, setRepoId] = useState<string>(DEFAULT_REPOS[0] ?? "platform");
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  useEffect(() => {
    const onPopState = () => setRoute(resolveRoute(window.location.pathname));
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  const navigate = (next: RoutePath) => {
    setMobileMenuOpen(false);
    if (next === route) return;
    window.history.pushState(null, "", next);
    setRoute(next);
  };

  const orgName = session.tenant_id ?? "stravin-dev";
  const initials = (session.username ?? "ST").slice(0, 2).toUpperCase();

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
              onClick={() => navigate("/pulls")}
              className="flex cursor-pointer items-center gap-2 text-left"
            >
              <StravinMark className="h-6 w-6 shrink-0" />
              <span className="font-display text-base font-semibold tracking-tight text-limestone-50">
                Stravin
              </span>
            </button>

            <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
              /
            </span>

            <span className="hidden font-mono text-xs text-text-muted sm:inline">
              {orgName}
            </span>

            <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
              /
            </span>

            <label className="hidden items-center gap-1.5 sm:flex">
              <span className="sr-only">Select repository</span>
              <select
                aria-label="Repository selector"
                value={repoId}
                onChange={(e) => setRepoId(e.target.value)}
                className="rounded-md border border-border-subtle bg-basalt-950 px-2.5 py-1 font-mono text-xs font-semibold text-limestone-50 outline-none focus:border-glacier-mint"
              >
                {DEFAULT_REPOS.map((repo) => (
                  <option key={repo} value={repo}>
                    {repo}
                  </option>
                ))}
              </select>
            </label>
          </div>

          <div className="flex shrink-0 items-center gap-2">
            {loading ? (
              <span className="text-xs text-text-muted">Checking session…</span>
            ) : session.authenticated ? (
              <>
                <NotificationBell />
                <div className="hidden items-center gap-2 sm:flex">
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
                </div>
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
        <nav
          aria-label="Primary"
          className="flex w-full items-center gap-1 overflow-x-auto border-t border-border-subtle/60 px-3 md:px-4 lg:px-5 2xl:px-6"
        >
          <button
            type="button"
            onClick={() => navigate("/pulls")}
            aria-current={route === "/pulls" ? "page" : undefined}
            className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
              route === "/pulls"
                ? "border-accent-review text-limestone-50"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Pull Requests
          </button>
          <button
            type="button"
            onClick={() => navigate("/actions")}
            aria-current={route === "/actions" ? "page" : undefined}
            className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
              route === "/actions"
                ? "border-accent-run text-limestone-50"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Actions
          </button>
          <button
            type="button"
            onClick={() => navigate("/queue")}
            aria-current={route === "/queue" ? "page" : undefined}
            className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
              route === "/queue"
                ? "border-accent-gate text-limestone-50"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Merge Queue
          </button>
          <button
            type="button"
            onClick={() => navigate("/search")}
            aria-current={route === "/search" ? "page" : undefined}
            className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
              route === "/search"
                ? "border-accent-index text-limestone-50"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Code Search
          </button>
          <button
            type="button"
            onClick={() => navigate("/settings")}
            aria-current={route === "/settings" ? "page" : undefined}
            className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
              route === "/settings"
                ? "border-strata-teal text-limestone-50"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Settings
          </button>
        </nav>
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
              value={repoId}
              onChange={(e) => setRepoId(e.target.value)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-2 font-mono text-xs text-glacier-mint"
            >
              {DEFAULT_REPOS.map((repo) => (
                <option key={repo} value={repo}>
                  {session.tenant_id ?? "stravin-dev"}/{repo}
                </option>
              ))}
            </select>
          </div>
          <div className="flex flex-col gap-1">
            <Button
              variant={route === "/pulls" ? "secondary" : "ghost"}
              onClick={() => navigate("/pulls")}
              className="justify-start"
            >
              Pull Requests
            </Button>
            <Button
              variant={route === "/actions" ? "secondary" : "ghost"}
              onClick={() => navigate("/actions")}
              className="justify-start"
            >
              Actions
            </Button>
            <Button
              variant={route === "/queue" ? "secondary" : "ghost"}
              onClick={() => navigate("/queue")}
              className="justify-start"
            >
              Merge Queue
            </Button>
            <Button
              variant={route === "/search" ? "secondary" : "ghost"}
              onClick={() => navigate("/search")}
              className="justify-start"
            >
              Code Search
            </Button>
            <Button
              variant={route === "/settings" ? "secondary" : "ghost"}
              onClick={() => navigate("/settings")}
              className="justify-start"
            >
              Settings
            </Button>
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
          {route === "/pulls" ? (
            <PullsPage repoId={repoId} />
          ) : route === "/actions" ? (
            <ActionsPage repoId={repoId} />
          ) : route === "/queue" ? (
            <MergeQueuePage repoId={repoId} />
          ) : route === "/search" ? (
            <SearchPage repoId={repoId} />
          ) : (
            <SettingsPage repoId={repoId} />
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
