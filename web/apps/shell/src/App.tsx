import { Suspense, lazy, useEffect, useState } from "react";

const PullsPage = lazy(() => import("@stravin/review"));
const SettingsPage = lazy(() => import("@stravin/settings"));

type RoutePath = "/pulls" | "/settings";

function resolveRoute(pathname: string): RoutePath {
  return pathname.startsWith("/settings") ? "/settings" : "/pulls";
}

export function App() {
  const [route, setRoute] = useState<RoutePath>(() =>
    resolveRoute(window.location.pathname),
  );

  useEffect(() => {
    const onPopState = () => setRoute(resolveRoute(window.location.pathname));
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  const navigate = (next: RoutePath) => {
    if (next === route) return;
    window.history.pushState(null, "", next);
    setRoute(next);
  };

  return (
    <div className="min-h-screen bg-canvas text-text-primary">
      <header className="border-b border-border-subtle bg-surface">
        <div className="mx-auto flex max-w-6xl items-center justify-between px-4 py-3">
          <div className="flex items-center gap-3">
            <span className="inline-block h-2.5 w-2.5 rounded-xs bg-rivet-terracotta" />
            <span className="font-display text-base font-semibold tracking-tight text-limestone-50">
              Stravin
            </span>
          </div>
          <nav aria-label="Primary" className="flex items-center gap-2 text-sm">
            <button
              type="button"
              onClick={() => navigate("/pulls")}
              className={`rounded-md px-3 py-1.5 transition-colors ${
                route === "/pulls"
                  ? "bg-slate-800 text-glacier-mint"
                  : "text-text-muted hover:text-text-primary"
              }`}
            >
              Pull Requests
            </button>
            <button
              type="button"
              onClick={() => navigate("/settings")}
              className={`rounded-md px-3 py-1.5 transition-colors ${
                route === "/settings"
                  ? "bg-slate-800 text-glacier-mint"
                  : "text-text-muted hover:text-text-primary"
              }`}
            >
              Settings
            </button>
          </nav>
        </div>
      </header>
      <main className="px-4 py-6">
        <Suspense
          fallback={
            <div className="mx-auto max-w-6xl text-sm text-text-muted">
              Loading module…
            </div>
          }
        >
          {route === "/pulls" ? <PullsPage /> : <SettingsPage />}
        </Suspense>
      </main>
    </div>
  );
}
