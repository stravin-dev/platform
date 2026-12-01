import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import type { FileTreeDirectoryHandle, FileTreeItemHandle } from "@pierre/trees";
import { FileTree, useFileTree } from "@pierre/trees/react";
import type { ResolvedTheme, StravinApiClient, TreeEntryWithCommit } from "@stravin/ui";

function isDirectoryHandle(item: FileTreeItemHandle): item is FileTreeDirectoryHandle {
  return item.isDirectory();
}

export const MIN_FILE_TREE_WIDTH = 180;
export const MAX_FILE_TREE_WIDTH = 520;
export const DEFAULT_FILE_TREE_WIDTH = 260;
export const FILE_TREE_WIDTH_STORAGE_KEY = "stravin.fileTreeWidth";

export const MIN_FILE_TREE_HEIGHT = 200;
export const FILE_TREE_STICKY_TOP = 64; // matches lg:top-16 (4rem)
export const FILE_TREE_BOTTOM_MARGIN = 20; // matches <main> py-5 / lg:px-5 (1.25rem)

export function computeFileTreeHeight(
  topOffset: number,
  viewportHeight: number,
  options?: {
    stickyTop?: number;
    bottomMargin?: number;
    minHeight?: number;
  },
): number {
  const stickyTop = options?.stickyTop ?? FILE_TREE_STICKY_TOP;
  const bottomMargin = options?.bottomMargin ?? FILE_TREE_BOTTOM_MARGIN;
  const minHeight = options?.minHeight ?? MIN_FILE_TREE_HEIGHT;
  if (!Number.isFinite(viewportHeight) || viewportHeight <= 0) {
    return minHeight;
  }
  const safeTop = Number.isFinite(topOffset) ? Math.max(stickyTop, topOffset) : stickyTop;
  const available = Math.floor(viewportHeight - safeTop - bottomMargin);
  return Math.max(minHeight, available);
}

const FILE_TREE_SEARCH_UNSAFE_CSS = `
:host {
  min-width: 0;
  max-width: 100%;
  box-sizing: border-box;
}
[data-file-tree-search-container] {
  min-width: 0;
  width: 100%;
  max-width: 100%;
  box-sizing: border-box;
  padding-inline: var(--trees-padding-inline);
}
[data-file-tree-search-input] {
  min-width: 0;
  width: 100%;
  max-width: 100%;
  box-sizing: border-box;
}
`;

export function clampFileTreeWidth(width: number): number {
  if (!Number.isFinite(width)) return DEFAULT_FILE_TREE_WIDTH;
  return Math.min(MAX_FILE_TREE_WIDTH, Math.max(MIN_FILE_TREE_WIDTH, Math.round(width)));
}

export function readStoredFileTreeWidth(): number {
  try {
    if (typeof window === "undefined" || !window.localStorage) {
      return DEFAULT_FILE_TREE_WIDTH;
    }
    const raw = window.localStorage.getItem(FILE_TREE_WIDTH_STORAGE_KEY);
    if (!raw) return DEFAULT_FILE_TREE_WIDTH;
    const parsed = Number(raw);
    return Number.isFinite(parsed) ? clampFileTreeWidth(parsed) : DEFAULT_FILE_TREE_WIDTH;
  } catch {
    return DEFAULT_FILE_TREE_WIDTH;
  }
}

export function writeStoredFileTreeWidth(width: number): void {
  try {
    if (typeof window === "undefined" || !window.localStorage) return;
    window.localStorage.setItem(FILE_TREE_WIDTH_STORAGE_KEY, String(clampFileTreeWidth(width)));
  } catch {
    // Ignore storage quota or privacy-mode errors
  }
}

export interface FileTreePanelProps {
  org: string;
  repo: string;
  activeRef: string;
  currentPath: string;
  rootEntries: TreeEntryWithCommit[];
  resolvedTheme: ResolvedTheme;
  onSelectFile: (filePath: string) => void;
  client: StravinApiClient;
  variant?: "sidebar" | "drawer";
  width?: number;
  collapsed?: boolean;
  onCollapsedChange?: (collapsed: boolean) => void;
  onHeightChange?: (height: number) => void;
  onCloseDrawer?: () => void;
}

function ancestorDirsOf(filePath: string): string[] {
  const parts = filePath.split("/").filter(Boolean);
  const dirs: string[] = [];
  for (let i = 0; i < parts.length - 1; i += 1) {
    dirs.push(parts.slice(0, i + 1).join("/"));
  }
  return dirs;
}

function toTreePath(entry: TreeEntryWithCommit): string {
  const clean = entry.path.replace(/^\/+|\/+$/g, "");
  return entry.type === "tree" ? `${clean}/` : clean;
}

export function FileTreePanel({
  org,
  repo,
  activeRef,
  currentPath,
  rootEntries,
  resolvedTheme,
  onSelectFile,
  client,
  variant = "sidebar",
  width,
  collapsed: collapsedProp,
  onCollapsedChange,
  onHeightChange,
  onCloseDrawer,
}: FileTreePanelProps) {
  const [internalCollapsed, setInternalCollapsed] = useState(false);
  const collapsed = collapsedProp ?? internalCollapsed;
  const setCollapsed = useCallback(
    (next: boolean) => {
      if (collapsedProp === undefined) {
        setInternalCollapsed(next);
      }
      onCollapsedChange?.(next);
    },
    [collapsedProp, onCollapsedChange],
  );

  const [loadingDir, setLoadingDir] = useState<string | null>(null);
  const [panelHeight, setPanelHeight] = useState<number | null>(null);
  const asideRef = useRef<HTMLElement | null>(null);
  const onHeightChangeRef = useRef(onHeightChange);
  onHeightChangeRef.current = onHeightChange;
  const loadedDirsRef = useRef<Set<string>>(new Set([""]));
  const inFlightDirsRef = useRef<Set<string>>(new Set());
  const currentPathRef = useRef(currentPath);
  currentPathRef.current = currentPath;
  const onSelectFileRef = useRef(onSelectFile);
  onSelectFileRef.current = onSelectFile;
  const variantRef = useRef(variant);
  variantRef.current = variant;

  const initialPaths = useMemo(() => {
    const set = new Set<string>();
    for (const entry of rootEntries) {
      set.add(toTreePath(entry));
    }
    if (currentPath) {
      set.add(currentPath);
    }
    return Array.from(set);
  }, [rootEntries, currentPath]);

  const initialExpandedPaths = useMemo(
    () => ancestorDirsOf(currentPath),
    [currentPath],
  );

  const loadDirectoryRef = useRef<(dirPath: string) => Promise<void>>(async () => {});

  const handleSelectionChange = useCallback((selectedPaths: readonly string[]) => {
    const target = selectedPaths[0];
    if (!target) return;
    if (target.endsWith("/")) {
      const cleanDir = target.replace(/\/+$/, "");
      void loadDirectoryRef.current(cleanDir);
      return;
    }
    if (variantRef.current === "drawer" || target !== currentPathRef.current) {
      onSelectFileRef.current(target);
    }
  }, []);

  const { model } = useFileTree({
    id:
      variant === "drawer"
        ? `stravin-tree-drawer-${org}-${repo}`
        : `stravin-tree-${org}-${repo}`,
    paths: initialPaths,
    initialExpandedPaths,
    initialSelectedPaths: currentPath ? [currentPath] : [],
    flattenEmptyDirectories: false,
    search: true,
    unsafeCSS: FILE_TREE_SEARCH_UNSAFE_CSS,
    onSelectionChange: handleSelectionChange,
  });

  const loadDirectory = useCallback(
    async (rawDirPath: string) => {
      const dirPath = rawDirPath.replace(/^\/+|\/+$/g, "");
      if (!dirPath) return;
      if (loadedDirsRef.current.has(dirPath) || inFlightDirsRef.current.has(dirPath)) {
        return;
      }
      inFlightDirsRef.current.add(dirPath);
      setLoadingDir(dirPath);
      try {
        const res = await client.getRepoTree(org, repo, activeRef || undefined, dirPath);
        loadedDirsRef.current.add(dirPath);
        const ops = (res.entries ?? [])
          .map((entry) => toTreePath(entry))
          .filter((p) => !model.getItem(p.replace(/\/+$/, "")))
          .map((path) => ({ type: "add" as const, path }));
        if (ops.length > 0) {
          model.batch(ops);
        }
      } catch {
        // Leave directory retryable if a transient fetch fails
      } finally {
        inFlightDirsRef.current.delete(dirPath);
        setLoadingDir((prev) => (prev === dirPath ? null : prev));
      }
    },
    [activeRef, client, model, org, repo],
  );
  loadDirectoryRef.current = loadDirectory;

  // Reset loaded directory cache when repo or ref changes
  useEffect(() => {
    loadedDirsRef.current = new Set([""]);
    inFlightDirsRef.current = new Set();
    model.resetPaths(initialPaths, {
      initialExpandedPaths: ancestorDirsOf(currentPath),
    });
  }, [org, repo, activeRef]); // eslint-disable-line react-hooks/exhaustive-deps

  // Ensure ancestors of currentPath are expanded, lazy-loaded, and currentPath is selected
  useEffect(() => {
    if (!currentPath) return;
    if (!model.getItem(currentPath)) {
      model.add(currentPath);
    }
    const ancestors = ancestorDirsOf(currentPath);
    for (const dir of ancestors) {
      const item = model.getItem(dir);
      if (item && isDirectoryHandle(item) && !item.isExpanded()) {
        item.expand();
      }
      void loadDirectory(dir);
    }
    const fileItem = model.getItem(currentPath);
    if (fileItem && !fileItem.isSelected()) {
      fileItem.select();
    }
  }, [currentPath, loadDirectory, model]);

  // Lazy-fetch subdirectories when the user expands a folder in the tree
  useEffect(() => {
    return model.subscribe(() => {
      const count = model.getVisibleCount();
      const rows = model.getVisibleRows(0, count);
      for (const row of rows) {
        if (row.kind === "directory" && row.isExpanded) {
          const cleanDir = row.path.replace(/\/+$/, "");
          if (cleanDir && !loadedDirsRef.current.has(cleanDir)) {
            void loadDirectory(cleanDir);
          }
        }
      }
    });
  }, [loadDirectory, model]);

  // Dynamically fit the desktop sidebar between its viewport top offset and the page bottom margin (#226)
  useEffect(() => {
    if (variant !== "sidebar" || collapsed || typeof window === "undefined") {
      return;
    }

    let rafId: number | null = null;
    let lastMeasuredHeight: number | null = null;

    const measure = () => {
      rafId = null;
      const el = asideRef.current;
      if (!el) return;
      const nextHeight = computeFileTreeHeight(el.getBoundingClientRect().top, window.innerHeight);
      if (nextHeight === lastMeasuredHeight) return;
      lastMeasuredHeight = nextHeight;
      setPanelHeight(nextHeight);
      onHeightChangeRef.current?.(nextHeight);
    };

    const scheduleMeasure = () => {
      if (rafId !== null) return;
      if (typeof window.requestAnimationFrame === "function") {
        rafId = window.requestAnimationFrame(measure);
      } else {
        measure();
      }
    };

    measure();
    window.addEventListener("scroll", scheduleMeasure, { passive: true });
    window.addEventListener("resize", scheduleMeasure, { passive: true });

    let observer: ResizeObserver | null = null;
    if (typeof ResizeObserver !== "undefined") {
      observer = new ResizeObserver(scheduleMeasure);
      if (document.body) {
        observer.observe(document.body);
      }
      if (asideRef.current?.parentElement) {
        observer.observe(asideRef.current.parentElement);
      }
    }

    return () => {
      if (rafId !== null && typeof window.cancelAnimationFrame === "function") {
        window.cancelAnimationFrame(rafId);
      }
      window.removeEventListener("scroll", scheduleMeasure);
      window.removeEventListener("resize", scheduleMeasure);
      observer?.disconnect();
    };
  }, [variant, collapsed, currentPath]);

  const treeStyle = useMemo<CSSProperties>(
    () =>
      ({
        height: "100%",
        width: "100%",
        minWidth: 0,
        colorScheme: resolvedTheme,
        "--trees-padding-inline-override": "8px",
        "--trees-bg-override": "var(--color-surface)",
        "--trees-bg-muted-override": "var(--color-canvas)",
        "--trees-fg-override": "var(--color-text-primary)",
        "--trees-fg-muted-override": "var(--color-text-muted)",
        "--trees-border-color-override": "var(--color-border-subtle)",
        "--trees-accent-override": "var(--color-link)",
        "--trees-focus-ring-color-override": "var(--color-link)",
        "--trees-selected-bg-override": "var(--color-surface)",
        "--trees-selected-fg-override": "var(--color-link)",
        "--trees-selected-focused-border-color-override": "var(--color-link)",
        "--trees-search-bg-override": "var(--color-canvas)",
        "--trees-input-bg-override": "var(--color-canvas)",
        "--trees-search-fg-override": "var(--color-text-primary)",
        "--trees-border-radius-override": "0px",
      }) as CSSProperties,
    [resolvedTheme],
  );

  if (variant === "drawer") {
    return (
      <div
        data-testid="mobile-file-tree-panel"
        data-theme={resolvedTheme}
        className="flex h-full flex-col overflow-hidden bg-surface"
      >
        <header className="flex items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-3 py-2.5">
          <span className="truncate font-mono text-xs font-semibold text-text-primary">
            Files
          </span>
          <div className="flex items-center gap-2">
            {loadingDir && (
              <span className="font-mono text-[10px] text-text-muted">Loading…</span>
            )}
            <button
              type="button"
              onClick={onCloseDrawer}
              aria-label="Close file tree"
              title="Close file tree"
              className="cursor-pointer rounded px-1.5 py-0.5 font-mono text-xs text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
            >
              ✕
            </button>
          </div>
        </header>
        <div
          data-testid="mobile-file-tree-scroll"
          className="min-h-0 min-w-0 flex-1 overflow-y-auto overflow-x-hidden p-1"
        >
          <FileTree model={model} style={treeStyle} />
        </div>
      </div>
    );
  }

  if (collapsed) {
    return (
      <div
        data-testid="file-tree-panel"
        data-collapsed="true"
        data-theme={resolvedTheme}
        className="hidden items-start lg:sticky lg:top-16 lg:mr-4 lg:flex"
      >
        <button
          type="button"
          onClick={() => setCollapsed(false)}
          aria-label="Expand file tree"
          title="Show file tree"
          className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-border-subtle bg-surface px-2.5 py-2 font-mono text-xs text-text-muted transition-colors hover:border-link hover:text-text-primary"
        >
          <span aria-hidden="true">▸</span>
          <span>Files</span>
        </button>
      </div>
    );
  }

  const resolvedWidth = clampFileTreeWidth(width ?? DEFAULT_FILE_TREE_WIDTH);

  return (
    <aside
      ref={asideRef}
      aria-label="Repository file tree sidebar"
      data-testid="file-tree-panel"
      data-collapsed="false"
      data-theme={resolvedTheme}
      style={{
        width: `${resolvedWidth}px`,
        ...(panelHeight !== null ? { height: `${panelHeight}px` } : {}),
      }}
      className="hidden shrink-0 flex-col overflow-hidden rounded-lg border border-border-subtle bg-surface lg:sticky lg:top-16 lg:flex lg:h-[calc(100dvh-5.25rem)]"
    >
      <header className="flex items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-3 py-2">
        <span className="truncate font-mono text-xs font-semibold text-text-primary">
          Files
        </span>
        <div className="flex items-center gap-2">
          {loadingDir && (
            <span className="font-mono text-[10px] text-text-muted">Loading…</span>
          )}
          <button
            type="button"
            onClick={() => setCollapsed(true)}
            aria-label="Collapse file tree"
            title="Hide file tree"
            className="cursor-pointer rounded px-1.5 py-0.5 font-mono text-xs text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
          >
            ◂
          </button>
        </div>
      </header>
      <div
        data-testid="file-tree-scroll"
        className="min-h-0 min-w-0 flex-1 overflow-y-auto overflow-x-hidden p-1"
      >
        <FileTree model={model} style={treeStyle} />
      </div>
    </aside>
  );
}
