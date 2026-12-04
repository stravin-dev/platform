import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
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

const FILE_TREE_HOST_UNSAFE_CSS = `
:host {
  min-width: 0;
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
  currentPathKind?: "file" | "dir";
  rootEntries: TreeEntryWithCommit[];
  resolvedTheme: ResolvedTheme;
  onSelectFile: (filePath: string) => void;
  client: StravinApiClient;
  variant?: "sidebar" | "drawer";
  width?: number;
  collapsible?: boolean;
  collapsed?: boolean;
  onCollapsedChange?: (collapsed: boolean) => void;
  onHeightChange?: (height: number) => void;
  onCloseDrawer?: () => void;
  controls?: ReactNode;
}

function dirsToExpandOf(targetPath: string, kind: "file" | "dir"): string[] {
  const parts = targetPath.split("/").filter(Boolean);
  const limit = kind === "dir" ? parts.length : parts.length - 1;
  const dirs: string[] = [];
  for (let i = 0; i < limit; i += 1) {
    dirs.push(parts.slice(0, i + 1).join("/"));
  }
  return dirs;
}

function trimSlashes(value: string): string {
  let start = 0;
  let end = value.length;
  while (start < end && value.charCodeAt(start) === 47) start += 1;
  while (end > start && value.charCodeAt(end - 1) === 47) end -= 1;
  return value.slice(start, end);
}

function trimTrailingSlashes(value: string): string {
  let end = value.length;
  while (end > 0 && value.charCodeAt(end - 1) === 47) end -= 1;
  return value.slice(0, end);
}

function toTreePath(entry: TreeEntryWithCommit): string {
  const clean = trimSlashes(entry.path);
  return entry.type === "tree" ? `${clean}/` : clean;
}

interface FileTreeSessionState {
  expandedDirs: Set<string>;
  loadedDirs: Set<string>;
  knownPaths: Set<string>;
}

const fileTreeSessionCache = new Map<string, FileTreeSessionState>();

function buildFileTreeCacheKey(org: string, repo: string, activeRef: string): string {
  return `${org}/${repo}@${activeRef}`;
}

function getOrCreateFileTreeSessionState(key: string): FileTreeSessionState {
  let state = fileTreeSessionCache.get(key);
  if (!state) {
    state = {
      expandedDirs: new Set<string>(),
      loadedDirs: new Set<string>([""]),
      knownPaths: new Set<string>(),
    };
    fileTreeSessionCache.set(key, state);
  }
  return state;
}

export function clearFileTreeSessionCache(): void {
  fileTreeSessionCache.clear();
}

function buildInitialTreePaths(
  rootEntries: TreeEntryWithCommit[],
  currentPath: string,
  currentPathKind: "file" | "dir",
  knownPaths: ReadonlySet<string>,
): string[] {
  const set = new Set<string>();
  for (const entry of rootEntries) {
    set.add(toTreePath(entry));
  }
  for (const path of knownPaths) {
    set.add(path);
  }
  const cleanCurrent = trimSlashes(currentPath);
  if (cleanCurrent) {
    set.add(currentPathKind === "dir" ? `${cleanCurrent}/` : cleanCurrent);
  }
  return Array.from(set);
}

function buildInitialExpandedPaths(
  currentPath: string,
  currentPathKind: "file" | "dir",
  expandedDirs: ReadonlySet<string>,
): string[] {
  const set = new Set<string>(expandedDirs);
  for (const dir of dirsToExpandOf(currentPath, currentPathKind)) {
    set.add(dir);
  }
  return Array.from(set);
}

export function FileTreePanel({
  org,
  repo,
  activeRef,
  currentPath,
  currentPathKind = "file",
  rootEntries,
  resolvedTheme,
  onSelectFile,
  client,
  variant = "sidebar",
  width,
  collapsible = false,
  collapsed: collapsedProp,
  onCollapsedChange,
  onHeightChange,
  onCloseDrawer,
  controls,
}: FileTreePanelProps) {
  const [internalCollapsed, setInternalCollapsed] = useState(false);
  const collapsed = collapsible ? (collapsedProp ?? internalCollapsed) : false;
  const setCollapsed = useCallback(
    (next: boolean) => {
      if (!collapsible) return;
      if (collapsedProp === undefined) {
        setInternalCollapsed(next);
      }
      onCollapsedChange?.(next);
    },
    [collapsible, collapsedProp, onCollapsedChange],
  );

  const [loadingDir, setLoadingDir] = useState<string | null>(null);
  const [panelHeight, setPanelHeight] = useState<number | null>(null);
  const asideRef = useRef<HTMLElement | null>(null);
  const onHeightChangeRef = useRef(onHeightChange);
  onHeightChangeRef.current = onHeightChange;
  const cacheKey = buildFileTreeCacheKey(org, repo, activeRef);
  const cacheKeyRef = useRef(cacheKey);
  cacheKeyRef.current = cacheKey;
  const prevCacheKeyRef = useRef(cacheKey);
  const inFlightDirsRef = useRef<Set<string>>(new Set());
  const currentPathRef = useRef(currentPath);
  currentPathRef.current = currentPath;
  const currentPathKindRef = useRef(currentPathKind);
  currentPathKindRef.current = currentPathKind;
  const onSelectFileRef = useRef(onSelectFile);
  onSelectFileRef.current = onSelectFile;
  const variantRef = useRef(variant);
  variantRef.current = variant;

  const sessionState = getOrCreateFileTreeSessionState(cacheKey);

  const initialPaths = useMemo(
    () => buildInitialTreePaths(rootEntries, currentPath, currentPathKind, sessionState.knownPaths),
    [rootEntries, currentPath, currentPathKind, sessionState],
  );

  const initialExpandedPaths = useMemo(
    () => buildInitialExpandedPaths(currentPath, currentPathKind, sessionState.expandedDirs),
    [currentPath, currentPathKind, sessionState],
  );

  const loadDirectoryRef = useRef<(dirPath: string) => Promise<void>>(async () => {});

  const handleSelectionChange = useCallback((selectedPaths: readonly string[]) => {
    const target = selectedPaths[0];
    if (!target) return;
    if (target.endsWith("/")) {
      const cleanDir = trimTrailingSlashes(target);
      void loadDirectoryRef.current(cleanDir);
      return;
    }
    if (
      variantRef.current === "drawer" ||
      currentPathKindRef.current === "dir" ||
      target !== currentPathRef.current
    ) {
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
    initialSelectedPaths: currentPath && currentPathKind === "file" ? [currentPath] : [],
    flattenEmptyDirectories: true,
    search: false,
    unsafeCSS: FILE_TREE_HOST_UNSAFE_CSS,
    onSelectionChange: handleSelectionChange,
  });

  const loadDirectory = useCallback(
    async (rawDirPath: string) => {
      const dirPath = trimSlashes(rawDirPath);
      if (!dirPath) return;
      const requestCacheKey = buildFileTreeCacheKey(org, repo, activeRef);
      const targetSession = getOrCreateFileTreeSessionState(requestCacheKey);
      const inFlightKey = `${requestCacheKey}::${dirPath}`;
      if (targetSession.loadedDirs.has(dirPath) || inFlightDirsRef.current.has(inFlightKey)) {
        return;
      }
      inFlightDirsRef.current.add(inFlightKey);
      setLoadingDir(dirPath);
      try {
        const res = await client.getRepoTree(org, repo, activeRef || undefined, dirPath);
        targetSession.loadedDirs.add(dirPath);
        const treePaths = (res.entries ?? []).map((entry) => toTreePath(entry));
        for (const p of treePaths) {
          targetSession.knownPaths.add(p);
        }
        if (cacheKeyRef.current === requestCacheKey) {
          const ops = treePaths
            .filter((p) => !model.getItem(trimTrailingSlashes(p)))
            .map((path) => ({ type: "add" as const, path }));
          if (ops.length > 0) {
            model.batch(ops);
          }
        }
      } catch {
        // Leave directory retryable if a transient fetch fails
      } finally {
        inFlightDirsRef.current.delete(inFlightKey);
        setLoadingDir((prev) => (prev === dirPath ? null : prev));
      }
    },
    [activeRef, client, model, org, repo],
  );
  loadDirectoryRef.current = loadDirectory;

  // Reset tree model when switching repo or ref (preserve per-key state across file navigation)
  useEffect(() => {
    if (prevCacheKeyRef.current === cacheKey) {
      return;
    }
    prevCacheKeyRef.current = cacheKey;
    const nextSession = getOrCreateFileTreeSessionState(cacheKey);
    model.resetPaths(
      buildInitialTreePaths(rootEntries, currentPath, currentPathKind, nextSession.knownPaths),
      {
        initialExpandedPaths: buildInitialExpandedPaths(
          currentPath,
          currentPathKind,
          nextSession.expandedDirs,
        ),
      },
    );
  }, [cacheKey]); // eslint-disable-line react-hooks/exhaustive-deps

  // Ensure ancestors (and target dir when currentPathKind === "dir") are expanded, lazy-loaded, and file is selected
  useEffect(() => {
    const cleanCurrent = trimSlashes(currentPath);
    if (!cleanCurrent) return;
    const activeSession = getOrCreateFileTreeSessionState(cacheKeyRef.current);
    const treePath = currentPathKind === "dir" ? `${cleanCurrent}/` : cleanCurrent;
    activeSession.knownPaths.add(treePath);
    if (!model.getItem(cleanCurrent)) {
      model.add(treePath);
    }
    const dirs = dirsToExpandOf(cleanCurrent, currentPathKind);
    for (const dir of dirs) {
      activeSession.expandedDirs.add(dir);
      const item = model.getItem(dir);
      if (item && isDirectoryHandle(item) && !item.isExpanded()) {
        item.expand();
      }
      void loadDirectory(dir);
    }
    if (currentPathKind === "file") {
      for (const selected of model.getSelectedPaths()) {
        if (selected !== cleanCurrent) {
          model.getItem(selected)?.deselect();
        }
      }
      const fileItem = model.getItem(cleanCurrent);
      if (fileItem && !fileItem.isSelected()) {
        fileItem.select();
      }
    } else {
      for (const selected of model.getSelectedPaths()) {
        model.getItem(selected)?.deselect();
      }
    }
  }, [currentPath, currentPathKind, loadDirectory, model]);

  // Persist user expand/collapse state and lazy-fetch subdirectories on expansion
  useEffect(() => {
    return model.subscribe(() => {
      const activeSession = getOrCreateFileTreeSessionState(cacheKeyRef.current);
      const count = model.getVisibleCount();
      const rows = model.getVisibleRows(0, count);
      for (const row of rows) {
        if (row.kind !== "directory") continue;
        const cleanDir = trimTrailingSlashes(row.path);
        if (!cleanDir) continue;
        if (row.isExpanded) {
          activeSession.expandedDirs.add(cleanDir);
          if (!activeSession.loadedDirs.has(cleanDir)) {
            void loadDirectory(cleanDir);
          }
        } else {
          activeSession.expandedDirs.delete(cleanDir);
        }
      }
      for (const dir of Array.from(activeSession.expandedDirs)) {
        const item = model.getItem(dir);
        if (item && isDirectoryHandle(item) && !item.isExpanded()) {
          activeSession.expandedDirs.delete(dir);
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
        <header className="flex min-h-[53px] items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-3 py-2.5">
          <span className="truncate font-display text-sm font-semibold text-text-primary">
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
        className="hidden min-h-8 items-center lg:sticky lg:top-16 lg:mr-4 lg:flex"
      >
        <button
          type="button"
          onClick={() => setCollapsed(false)}
          aria-label="Expand file tree"
          title="Show file tree"
          className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-border-subtle bg-surface px-2.5 font-display text-xs font-semibold text-text-muted transition-colors hover:border-link hover:text-text-primary"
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
      className="hidden shrink-0 flex-col gap-2 lg:sticky lg:top-16 lg:flex lg:h-[calc(100dvh-5.25rem)]"
    >
      <header
        data-testid="file-tree-header"
        className="flex min-h-8 shrink-0 items-center justify-between gap-2 px-1"
      >
        <span className="truncate font-display text-sm font-semibold text-text-primary">
          Files
        </span>
        <div className="flex items-center gap-2">
          {loadingDir && (
            <span className="font-mono text-[10px] text-text-muted">Loading…</span>
          )}
          {collapsible && (
            <button
              type="button"
              onClick={() => setCollapsed(true)}
              aria-label="Collapse file tree"
              title="Hide file tree"
              className="cursor-pointer rounded px-1.5 py-0.5 font-mono text-xs text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
            >
              ◂
            </button>
          )}
        </div>
      </header>
      {controls}
      <div
        data-testid="file-tree-box"
        className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-lg border border-border-subtle bg-surface"
      >
        <div
          data-testid="file-tree-scroll"
          className="min-h-0 min-w-0 flex-1 overflow-y-auto overflow-x-hidden p-1"
        >
          <FileTree model={model} style={treeStyle} />
        </div>
      </div>
    </aside>
  );
}
