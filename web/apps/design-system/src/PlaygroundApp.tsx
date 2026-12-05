import { useEffect, useMemo, useRef, useState } from "react";
import { Badge, Button, CopyButton, StravinMark } from "@stravin/ui";
import {
  applyPlaygroundTheme,
  observeAutoHeight,
  parsePlaygroundParams,
  subscribeParentTheme,
  type PlaygroundTheme,
} from "./bridge";
import {
  STORIES,
  getStoriesByCategory,
  getStoryById,
} from "./stories/registry";

type ViewportPreset = "full" | "tablet" | "mobile";

const VIEWPORT_OPTIONS: readonly {
  id: ViewportPreset;
  label: string;
  maxWidthClass: string;
}[] = [
  { id: "mobile", label: "Mobile 390px", maxWidthClass: "max-w-[min(390px,100%)]" },
  { id: "tablet", label: "Tablet 768px", maxWidthClass: "max-w-[min(768px,100%)]" },
  { id: "full", label: "Full", maxWidthClass: "w-full" },
];

export interface PlaygroundAppProps {
  initialSearch?: string;
}

function resolveInitialTheme(queryTheme: PlaygroundTheme | null): PlaygroundTheme {
  if (queryTheme) return queryTheme;
  if (typeof document !== "undefined") {
    const existing = document.documentElement.getAttribute("data-theme");
    if (existing === "light" || existing === "dark") {
      return existing;
    }
  }
  return "dark";
}

export function PlaygroundApp({ initialSearch }: PlaygroundAppProps) {
  const initialParams = useMemo(
    () =>
      parsePlaygroundParams(
        initialSearch ?? (typeof window !== "undefined" ? window.location.search : ""),
      ),
    [initialSearch],
  );

  const defaultStory = STORIES[0]!;
  const initialStory = getStoryById(initialParams.storyId) ?? defaultStory;

  const [activeStoryId, setActiveStoryId] = useState<string>(initialStory.id);
  const [theme, setTheme] = useState<PlaygroundTheme>(() =>
    resolveInitialTheme(initialParams.theme),
  );
  const [viewport, setViewport] = useState<ViewportPreset>("full");
  const [filterQuery, setFilterQuery] = useState("");
  const [catalogOpen, setCatalogOpen] = useState(false);

  const rootRef = useRef<HTMLDivElement>(null);
  const activeStory = getStoryById(activeStoryId) ?? defaultStory;
  const StoryComponent = activeStory.render;
  const embed = initialParams.embed;
  const showViewportToggle = Boolean(activeStory.supportsViewport);

  useEffect(() => {
    applyPlaygroundTheme(theme);
  }, [theme]);

  useEffect(() => {
    return subscribeParentTheme((nextTheme) => {
      setTheme(nextTheme);
    });
  }, []);

  useEffect(() => {
    if (!embed) return;
    return observeAutoHeight(rootRef.current, activeStory.id);
  }, [embed, activeStory.id, theme, viewport]);

  useEffect(() => {
    if (!catalogOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setCatalogOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [catalogOpen]);

  const handleSelectStory = (storyId: string) => {
    setActiveStoryId(storyId);
    setViewport("full");
    setCatalogOpen(false);
    if (typeof window !== "undefined" && !embed) {
      const url = new URL(window.location.href);
      url.searchParams.set("story", storyId);
      window.history.replaceState(null, "", url.toString());
    }
  };

  const toggleTheme = () => {
    setTheme((prev) => (prev === "dark" ? "light" : "dark"));
  };

  const viewportSpec =
    VIEWPORT_OPTIONS.find((item) => item.id === viewport) ?? VIEWPORT_OPTIONS[2]!;

  const canvasFrame = (
    <div
      data-testid="story-viewport-frame"
      data-viewport={showViewportToggle ? viewport : "full"}
      className={
        showViewportToggle && viewport !== "full"
          ? `@container relative mx-auto min-h-[360px] w-full ${viewportSpec.maxWidthClass} transform-gpu overflow-x-hidden rounded-lg border border-dashed border-strata-teal/50 p-2 transition-[max-width]`
          : "@container relative w-full max-w-full overflow-x-hidden"
      }
    >
      <StoryComponent embed={embed} />
    </div>
  );

  const toolbarControls = (
    <div className="flex max-w-full flex-wrap items-center gap-1.5">
      {showViewportToggle && (
        <div
          role="group"
          aria-label="Viewport width"
          className="inline-flex max-w-full flex-wrap items-center rounded-md border border-border-subtle bg-canvas p-0.5"
        >
          {VIEWPORT_OPTIONS.map((option) => (
            <button
              key={option.id}
              type="button"
              aria-pressed={viewport === option.id}
              onClick={() => setViewport(option.id)}
              className={`cursor-pointer rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                viewport === option.id
                  ? "bg-surface-elevated text-text-primary"
                  : "text-text-muted hover:text-text-primary"
              }`}
            >
              {option.label}
            </button>
          ))}
        </div>
      )}
      <Button
        size="sm"
        variant="ghost"
        onClick={toggleTheme}
        aria-label={`Switch to ${theme === "dark" ? "light" : "dark"} theme`}
        data-testid="playground-theme-toggle"
      >
        {theme === "dark" ? "Light" : "Dark"}
      </Button>
    </div>
  );

  if (embed) {
    return (
      <div
        ref={rootRef}
        data-testid="playground-embed-root"
        data-story-id={activeStory.id}
        data-theme={theme}
        className="w-full bg-canvas p-3 text-text-primary"
      >
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-2.5">
          <div className="flex min-w-0 items-center gap-2">
            <span className="truncate font-display text-sm font-semibold text-text-primary">
              {activeStory.title}
            </span>
            <Badge variant="core">{activeStory.id}</Badge>
          </div>
          {toolbarControls}
        </div>
        {canvasFrame}
      </div>
    );
  }

  const groupedStories = useMemo(() => {
    const q = filterQuery.trim().toLowerCase();
    return getStoriesByCategory()
      .map((group) => ({
        ...group,
        stories: q
          ? group.stories.filter(
              (story) =>
                story.title.toLowerCase().includes(q) ||
                story.id.toLowerCase().includes(q) ||
                story.category.toLowerCase().includes(q),
            )
          : group.stories,
      }))
      .filter((group) => group.stories.length > 0);
  }, [filterQuery]);

  const embedQuery = `?story=${activeStory.id}&embed=1&theme=${theme}`;

  const catalogContent = (
    <>
      <div className="mb-4 flex items-center gap-2.5">
        <StravinMark className="h-6 w-6 shrink-0" />
        <div className="min-w-0">
          <h1 className="truncate font-display text-sm font-semibold text-text-primary">
            Stravin UI
          </h1>
          <p className="truncate text-[11px] text-text-muted">
            Design System Playground
          </p>
        </div>
      </div>

      <input
        type="search"
        aria-label="Filter stories"
        value={filterQuery}
        onChange={(event) => setFilterQuery(event.target.value)}
        placeholder="Filter stories…"
        className="mb-4 box-border h-8 w-full rounded-md border border-border-subtle bg-canvas px-2.5 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
      />

      <nav aria-label="Story list" className="space-y-4">
        {groupedStories.map((group) => (
          <div key={group.category} className="space-y-1">
            <p className="px-2 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
              {group.category}
            </p>
            <ul className="space-y-0.5">
              {group.stories.map((story) => {
                const isActive = story.id === activeStory.id;
                return (
                  <li key={story.id}>
                    <button
                      type="button"
                      aria-current={isActive ? "page" : undefined}
                      onClick={() => handleSelectStory(story.id)}
                      className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 text-left text-xs transition-colors ${
                        isActive
                          ? "border-accent-fg/40 bg-accent-fg-subtle font-semibold text-text-primary"
                          : "border-transparent text-text-muted hover:bg-surface-elevated/60 hover:text-text-primary"
                      }`}
                    >
                      <span className="truncate">{story.title}</span>
                    </button>
                  </li>
                );
              })}
            </ul>
          </div>
        ))}
      </nav>
    </>
  );

  return (
    <div
      ref={rootRef}
      data-testid="playground-catalog-root"
      data-story-id={activeStory.id}
      data-theme={theme}
      className="flex min-h-screen w-full flex-col bg-canvas text-text-primary lg:flex-row"
    >
      <div className="flex items-center justify-between gap-3 border-b border-border-subtle bg-surface px-4 py-2.5 lg:hidden">
        <div className="flex min-w-0 items-center gap-2">
          <StravinMark className="h-5 w-5 shrink-0" />
          <span className="truncate font-display text-sm font-semibold text-text-primary">
            Stravin UI
          </span>
        </div>
        <button
          type="button"
          onClick={() => setCatalogOpen(true)}
          aria-expanded={catalogOpen}
          aria-haspopup="dialog"
          className="flex min-h-8 min-w-0 max-w-[65%] cursor-pointer items-center justify-between gap-2 rounded-md border border-border-subtle bg-canvas px-2.5 py-1 text-left text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated"
        >
          <span className="truncate">Stories: {activeStory.title}</span>
          <span aria-hidden="true" className="shrink-0 text-text-muted">
            ▾
          </span>
        </button>
      </div>

      {catalogOpen && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label="Stories"
          className="fixed inset-0 z-50 flex flex-col bg-surface text-text-primary lg:hidden"
        >
          <div className="flex items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
            <Button size="sm" variant="ghost" onClick={() => setCatalogOpen(false)}>
              ← Back
            </Button>
            <span className="min-w-0 truncate font-display text-sm font-semibold text-text-primary">
              Stories
            </span>
            <span className="w-14 shrink-0" aria-hidden="true" />
          </div>
          <div className="flex-1 overflow-y-auto p-4">{catalogContent}</div>
        </div>
      )}

      <aside
        aria-label="Design system catalog"
        className="hidden w-64 shrink-0 border-r border-border-subtle bg-surface p-4 lg:block"
      >
        {catalogContent}
      </aside>

      <main className="min-w-0 flex-1 p-3 sm:p-6">
        <div className="mx-auto max-w-5xl min-w-0 space-y-5">
          <header className="flex flex-wrap items-start justify-between gap-3 border-b border-border-subtle pb-4">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="break-words font-display text-xl font-semibold text-text-primary">
                  {activeStory.title}
                </h2>
                <Badge variant="core">{activeStory.id}</Badge>
              </div>
              <p className="break-words text-xs text-text-muted">{activeStory.description}</p>
            </div>
            <div className="flex max-w-full flex-wrap items-center gap-2">
              <CopyButton
                value={embedQuery}
                label="Copy embed query"
                copiedLabel="Copied!"
                size="sm"
                variant="ghost"
              />
              {toolbarControls}
            </div>
          </header>

          {canvasFrame}
        </div>
      </main>
    </div>
  );
}
