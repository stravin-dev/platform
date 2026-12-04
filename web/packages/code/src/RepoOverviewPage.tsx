import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent as ReactFormEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";
import {
  ApiError,
  Avatar,
  Badge,
  Button,
  CommitShaActions,
  ConventionalTitle,
  EmptyState,
  MarkdownContent,
  VerifiedBadge,
  apiClient,
  buildCodePath,
  buildCommitPath,
  buildCommitsPath,
  clearPersistedRepoRef,
  encodePathSegments,
  formatDocumentTitle,
  getPersistedRepoRef,
  resolveCommitDisplayMessage,
  resolveRefAndPath,
  setPersistedRepoRef,
  shortenRefName,
  useDocumentTitle,
  useOptionalAuth,
  type LanguageBreakdown,
  type RefEntry,
  type RepoBlameResponse,
  type RepoBlobResponse,
  type RepoOverviewResponse,
  type RepoReadmeResponse,
  type StravinApiClient,
  type TreeEntryWithCommit,
  type VerifiedCommit,
} from "@stravin/ui";
import { commitAuthorAvatarUrl } from "./commitAvatar";
import { SafeHtmlRenderer } from "./SafeHtmlRenderer";
import { CodeBlobViewer } from "./CodeBlobViewer";
import { FileBlameViewer } from "./FileBlameViewer";
import { FileOutlineSymbolsPanel } from "./FileOutlineSymbolsPanel";
import {
  extractCodeSymbols,
  extractMarkdownHeadings,
  findSymbolReferences,
  getBlobPanelMode,
  isMarkdownFile,
} from "./fileSymbols";
import {
  FileTreePanel,
  MAX_FILE_TREE_WIDTH,
  MIN_FILE_TREE_WIDTH,
  clampFileTreeWidth,
  clearFileTreeSessionCache,
  readStoredFileTreeWidth,
  writeStoredFileTreeWidth,
} from "./FileTreePanel";
import { GoToFileInput } from "./GoToFileInput";
import { useResolvedTheme } from "./useResolvedTheme";

export interface RepoOverviewPageProps {
  org: string;
  repo: string;
  initialRef?: string;
  initialMode?: "tree" | "blob";
  initialPath?: string;
  onNavigate?: (path: string) => void;
  onSearchRepo?: (query: string) => void;
  client?: StravinApiClient;
}

const LANGUAGE_COLORS: Record<string, string> = {
  Go: "#2A9D8F",
  TypeScript: "#5B8DEF",
  JavaScript: "#D4A34B",
  Rust: "#E06D53",
  Python: "#64C5B9",
  Markdown: "#D4A34B",
  Shell: "#E06D53",
  Makefile: "#E06D53",
  Dockerfile: "#5B8DEF",
  SQL: "#64C5B9",
  Other: "#7A8B99",
};

function languageColor(name: string): string {
  return LANGUAGE_COLORS[name] ?? "#7A8B99";
}

function formatRelativeTime(iso?: string): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return "just now";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  const diffMon = Math.floor(diffDay / 30);
  if (diffMon < 12) return `${diffMon}mo ago`;
  return `${Math.floor(diffMon / 12)}y ago`;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

function safeHttpsUrl(raw?: string): string | null {
  if (!raw) return null;
  try {
    const parsed = new URL(raw.trim());
    return parsed.protocol === "https:" ? parsed.toString() : null;
  } catch {
    return null;
  }
}

export function sortTreeEntries(entries: TreeEntryWithCommit[]): TreeEntryWithCommit[] {
  return [...entries].sort((a, b) => {
    const aDir = a.type === "tree" ? 0 : 1;
    const bDir = b.type === "tree" ? 0 : 1;
    if (aDir !== bDir) return aDir - bDir;
    return a.name.localeCompare(b.name);
  });
}

function buildCloneUrls(org: string, repo: string): { httpsUrl: string; sshUrl: string } {
  const host =
    typeof window !== "undefined" && window.location.host
      ? window.location.host
      : "stravin.dev";
  const protocol =
    typeof window !== "undefined" && window.location.protocol === "http:"
      ? "http:"
      : "https:";
  const hostname =
    typeof window !== "undefined" && window.location.hostname
      ? window.location.hostname
      : "stravin.dev";

  return {
    httpsUrl: `${protocol}//${host}/${org}/${repo}.git`,
    sshUrl: `git@${hostname}:${org}/${repo}.git`,
  };
}

export const CODE_VIEW_OPTIONS_STORAGE_KEY = "stravin.codeViewOptions";

export interface CodeViewOptions {
  showCodeFolding: boolean;
  wrapLines: boolean;
  openSymbolsOnClick: boolean;
}

export const DEFAULT_CODE_VIEW_OPTIONS: CodeViewOptions = {
  showCodeFolding: true,
  wrapLines: false,
  openSymbolsOnClick: true,
};

export function readStoredCodeViewOptions(): CodeViewOptions {
  if (typeof window === "undefined") return { ...DEFAULT_CODE_VIEW_OPTIONS };
  try {
    const raw = window.localStorage.getItem(CODE_VIEW_OPTIONS_STORAGE_KEY);
    if (!raw) return { ...DEFAULT_CODE_VIEW_OPTIONS };
    const parsed = JSON.parse(raw) as Partial<CodeViewOptions> | null;
    if (!parsed || typeof parsed !== "object") return { ...DEFAULT_CODE_VIEW_OPTIONS };
    return {
      showCodeFolding:
        typeof parsed.showCodeFolding === "boolean"
          ? parsed.showCodeFolding
          : DEFAULT_CODE_VIEW_OPTIONS.showCodeFolding,
      wrapLines:
        typeof parsed.wrapLines === "boolean"
          ? parsed.wrapLines
          : DEFAULT_CODE_VIEW_OPTIONS.wrapLines,
      openSymbolsOnClick:
        typeof parsed.openSymbolsOnClick === "boolean"
          ? parsed.openSymbolsOnClick
          : DEFAULT_CODE_VIEW_OPTIONS.openSymbolsOnClick,
    };
  } catch {
    return { ...DEFAULT_CODE_VIEW_OPTIONS };
  }
}

export function writeStoredCodeViewOptions(options: CodeViewOptions): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(CODE_VIEW_OPTIONS_STORAGE_KEY, JSON.stringify(options));
  } catch {
    // Ignore storage quota or private-mode errors
  }
}

function isEditableEventTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return (
    target.tagName === "INPUT" ||
    target.tagName === "TEXTAREA" ||
    target.tagName === "SELECT" ||
    target.isContentEditable
  );
}

function triggerFileDownload(url: string, filename: string): void {
  if (typeof document === "undefined" || !url) return;
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  anchor.rel = "noopener noreferrer";
  anchor.style.display = "none";
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
}

export function RepoOverviewPage({
  org,
  repo,
  initialRef,
  initialMode = "tree",
  initialPath = "",
  onNavigate,
  onSearchRepo,
  client: clientProp,
}: RepoOverviewPageProps) {
  const auth = useOptionalAuth();
  const client = clientProp ?? auth?.client ?? apiClient;
  const isAuthenticated = auth?.session.authenticated ?? false;
  const [overview, setOverview] = useState<RepoOverviewResponse | null>(null);
  const [activeRef, setActiveRef] = useState<string>(
    () => initialRef || getPersistedRepoRef(org, repo) || "",
  );
  const [mode, setMode] = useState<"tree" | "blob">(initialMode);
  const [currentPath, setCurrentPath] = useState<string>(initialPath);
  const [splitFileViewRoot, setSplitFileViewRoot] = useState(false);
  const [isSwitchingRef, setIsSwitchingRef] = useState(false);
  const [fileTreeVersion, setFileTreeVersion] = useState(0);
  const refSwitchSeqRef = useRef(0);
  const pendingBlameModeRef = useRef(false);
  useDocumentTitle(
    currentPath
      ? formatDocumentTitle(currentPath, `${org}/${repo}`)
      : formatDocumentTitle(`${org}/${repo}`, "Code"),
  );
  const isSplitFileView =
    mode === "blob" || (mode === "tree" && (currentPath !== "" || splitFileViewRoot));

  const [treeEntries, setTreeEntries] = useState<TreeEntryWithCommit[]>([]);
  const [treeCommit, setTreeCommit] = useState<VerifiedCommit | null>(null);
  const [fileCommit, setFileCommit] = useState<VerifiedCommit | null>(null);
  const [fileCommitLoading, setFileCommitLoading] = useState(false);
  const [blob, setBlob] = useState<RepoBlobResponse | null>(null);
  const [readme, setReadme] = useState<RepoReadmeResponse | null>(null);
  const [refs, setRefs] = useState<RefEntry[]>([]);

  const [loading, setLoading] = useState(true);
  const [contentLoading, setContentLoading] = useState(false);
  const [notFound, setNotFound] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Popovers & interactive controls
  const [refMenuOpen, setRefMenuOpen] = useState(false);
  const [refTab, setRefTab] = useState<"branch" | "tag">("branch");
  const [refSearch, setRefSearch] = useState("");
  const [cloneMenuOpen, setCloneMenuOpen] = useState(false);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [jumpToLineOpen, setJumpToLineOpen] = useState(false);
  const [jumpLineInput, setJumpLineInput] = useState("");
  const [jumpLineError, setJumpLineError] = useState<string | null>(null);
  const [viewOptions, setViewOptions] = useState<CodeViewOptions>(() =>
    readStoredCodeViewOptions(),
  );
  const [cloneProtocol, setCloneProtocol] = useState<"https" | "ssh">("https");
  const [copiedClone, setCopiedClone] = useState(false);
  const [copiedBlob, setCopiedBlob] = useState(false);
  const blobCopyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);
  const pathCopyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [goToFileOpen, setGoToFileOpen] = useState(false);
  const [fileFilter, setFileFilter] = useState("");
  const fileFilterInputRef = useRef<HTMLInputElement>(null);
  const goToFileInputRef = useRef<HTMLInputElement>(null);
  const refMenuContainerRef = useRef<HTMLDivElement>(null);
  const cloneMenuContainerRef = useRef<HTMLDivElement>(null);
  const moreMenuContainerRef = useRef<HTMLDivElement>(null);
  const jumpLineInputRef = useRef<HTMLInputElement>(null);
  const loadedRefsRef = useRef<{ key: string; refs: RefEntry[] }>({ key: "", refs: [] });
  const resolvedTheme = useResolvedTheme();

  // Desktop file tree width resize & narrow-screen drawer state (#178)
  const [sidebarWidth, setSidebarWidth] = useState<number>(() => readStoredFileTreeWidth());
  const [sidebarHeight, setSidebarHeight] = useState<number | undefined>(undefined);
  const [isResizingTree, setIsResizingTree] = useState(false);
  const [mobileTreeOpen, setMobileTreeOpen] = useState(false);
  const mobileTreeToggleRef = useRef<HTMLButtonElement>(null);
  const resizeCleanupRef = useRef<(() => void) | null>(null);

  // Outline / Symbols side panel & full-file symbol highlight state (#229)
  const [outlineSymbolsOpen, setOutlineSymbolsOpen] = useState(false);
  const [selectedSymbol, setSelectedSymbol] = useState<string | null>(null);
  const [activeBlobLine, setActiveBlobLine] = useState<number | null>(null);
  const [activeSymbolRefIndex, setActiveSymbolRefIndex] = useState(0);

  // File viewer segmented mode (Preview | Code | Blame) & lazy blame state (#293)
  const [fileViewOverride, setFileViewOverride] = useState<{
    key: string;
    mode: "preview" | "code" | "blame";
  } | null>(null);
  const [blameData, setBlameData] = useState<RepoBlameResponse | null>(null);
  const [blameLoading, setBlameLoading] = useState(false);
  const [blameError, setBlameError] = useState<string | null>(null);
  const [blameReloadToken, setBlameReloadToken] = useState(0);

  const isMarkdownBlob = Boolean(
    blob && !blob.is_binary && !blob.is_svg && isMarkdownFile(blob.path),
  );
  const blobViewKey = blob ? `${activeRef}:${blob.path}:${blob.oid}` : "";
  const defaultFileViewMode: "preview" | "code" = isMarkdownBlob ? "preview" : "code";
  const activeFileViewMode: "preview" | "code" | "blame" =
    fileViewOverride && fileViewOverride.key === blobViewKey
      ? !isMarkdownBlob && fileViewOverride.mode === "preview"
        ? "code"
        : fileViewOverride.mode
      : defaultFileViewMode;

  useEffect(() => {
    return () => {
      resizeCleanupRef.current?.();
      resizeCleanupRef.current = null;
      if (blobCopyTimerRef.current !== null) {
        clearTimeout(blobCopyTimerRef.current);
        blobCopyTimerRef.current = null;
      }
      if (pathCopyTimerRef.current !== null) {
        clearTimeout(pathCopyTimerRef.current);
        pathCopyTimerRef.current = null;
      }
    };
  }, []);

  useEffect(() => {
    if (blobCopyTimerRef.current !== null) {
      clearTimeout(blobCopyTimerRef.current);
      blobCopyTimerRef.current = null;
    }
    setCopiedBlob(false);
    setOutlineSymbolsOpen(false);
    setSelectedSymbol(null);
    setActiveBlobLine(null);
    setActiveSymbolRefIndex(0);
    setJumpToLineOpen(false);
    setJumpLineError(null);
    setBlameData(null);
    setBlameLoading(false);
    setBlameError(null);
  }, [blob?.path, activeRef]);

  useEffect(() => {
    if (
      mode !== "blob" ||
      !blob ||
      blob.is_binary ||
      blob.is_svg ||
      activeFileViewMode !== "blame"
    ) {
      return;
    }
    let cancelled = false;
    setBlameLoading(true);
    setBlameError(null);
    client
      .getFileBlame(org, repo, activeRef || blob.ref || undefined, blob.path)
      .then((res) => {
        if (!cancelled) {
          setBlameData(res);
          setBlameLoading(false);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setBlameError(err instanceof Error ? err.message : "Failed to load blame");
          setBlameLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [mode, blob, activeFileViewMode, client, org, repo, activeRef, blameReloadToken]);

  useEffect(() => {
    if (pathCopyTimerRef.current !== null) {
      clearTimeout(pathCopyTimerRef.current);
      pathCopyTimerRef.current = null;
    }
    setCopiedPath(false);
    setMoreMenuOpen(false);
  }, [currentPath, activeRef]);

  useEffect(() => {
    if (!isSplitFileView) {
      setMobileTreeOpen(false);
      setMoreMenuOpen(false);
      setJumpToLineOpen(false);
      setJumpLineError(null);
      setOutlineSymbolsOpen(false);
      setSelectedSymbol(null);
      setActiveBlobLine(null);
      setActiveSymbolRefIndex(0);
    }
  }, [isSplitFileView]);

  useEffect(() => {
    if (!mobileTreeOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMobileTreeOpen(false);
        mobileTreeToggleRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [mobileTreeOpen]);

  const handleResizePointerDown = useCallback(
    (e: ReactPointerEvent<HTMLDivElement>) => {
      e.preventDefault();
      resizeCleanupRef.current?.();

      const startX = e.clientX;
      const startWidth = sidebarWidth;
      let latestWidth = startWidth;
      setIsResizingTree(true);

      const onPointerMove = (moveEvent: PointerEvent) => {
        latestWidth = clampFileTreeWidth(startWidth + (moveEvent.clientX - startX));
        setSidebarWidth(latestWidth);
      };

      const finish = () => {
        window.removeEventListener("pointermove", onPointerMove);
        window.removeEventListener("pointerup", finish);
        window.removeEventListener("pointercancel", finish);
        resizeCleanupRef.current = null;
        setIsResizingTree(false);
        writeStoredFileTreeWidth(latestWidth);
      };

      window.addEventListener("pointermove", onPointerMove);
      window.addEventListener("pointerup", finish);
      window.addEventListener("pointercancel", finish);
      resizeCleanupRef.current = () => {
        window.removeEventListener("pointermove", onPointerMove);
        window.removeEventListener("pointerup", finish);
        window.removeEventListener("pointercancel", finish);
      };
    },
    [sidebarWidth],
  );

  const handleResizeKeyDown = useCallback(
    (e: ReactKeyboardEvent<HTMLDivElement>) => {
      const step = e.shiftKey ? 40 : 16;
      let nextWidth: number | null = null;
      if (e.key === "ArrowRight") {
        nextWidth = clampFileTreeWidth(sidebarWidth + step);
      } else if (e.key === "ArrowLeft") {
        nextWidth = clampFileTreeWidth(sidebarWidth - step);
      } else if (e.key === "Home") {
        nextWidth = MIN_FILE_TREE_WIDTH;
      } else if (e.key === "End") {
        nextWidth = MAX_FILE_TREE_WIDTH;
      }
      if (nextWidth === null) return;
      e.preventDefault();
      setSidebarWidth(nextWidth);
      writeStoredFileTreeWidth(nextWidth);
    },
    [sidebarWidth],
  );

  // Dismiss branch/tag, Clone, and More popovers on outside click, focus-out, or Escape (#58, #239)
  useEffect(() => {
    if (!refMenuOpen && !cloneMenuOpen && !moreMenuOpen) return;

    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (refMenuOpen && refMenuContainerRef.current && !refMenuContainerRef.current.contains(target)) {
        setRefMenuOpen(false);
      }
      if (cloneMenuOpen && cloneMenuContainerRef.current && !cloneMenuContainerRef.current.contains(target)) {
        setCloneMenuOpen(false);
      }
      if (moreMenuOpen && moreMenuContainerRef.current && !moreMenuContainerRef.current.contains(target)) {
        setMoreMenuOpen(false);
      }
    };

    const onFocusIn = (e: FocusEvent) => {
      const target = e.target as Node | null;
      if (refMenuOpen && refMenuContainerRef.current && !refMenuContainerRef.current.contains(target)) {
        setRefMenuOpen(false);
      }
      if (cloneMenuOpen && cloneMenuContainerRef.current && !cloneMenuContainerRef.current.contains(target)) {
        setCloneMenuOpen(false);
      }
      if (moreMenuOpen && moreMenuContainerRef.current && !moreMenuContainerRef.current.contains(target)) {
        setMoreMenuOpen(false);
      }
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setRefMenuOpen(false);
        setCloneMenuOpen(false);
        setMoreMenuOpen(false);
      }
    };

    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("focusin", onFocusIn);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("focusin", onFocusIn);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [refMenuOpen, cloneMenuOpen, moreMenuOpen]);

  // Dismiss Jump to line modal on Escape and focus input when opened
  useEffect(() => {
    if (!jumpToLineOpen) return;
    const focusTimer = setTimeout(() => {
      jumpLineInputRef.current?.focus();
      jumpLineInputRef.current?.select();
    }, 0);
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        setJumpToLineOpen(false);
        setJumpLineError(null);
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => {
      clearTimeout(focusTimer);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [jumpToLineOpen]);

  useEffect(() => {
    setSplitFileViewRoot(false);
  }, [org, repo]);

  // Sync props when route changes from shell
  useEffect(() => {
    let nextRef = initialRef || getPersistedRepoRef(org, repo) || "";
    let nextPath = initialPath;
    if (
      initialRef &&
      nextRef &&
      !nextRef.includes("/") &&
      nextPath &&
      loadedRefsRef.current.key === `${org}/${repo}` &&
      loadedRefsRef.current.refs.length > 0
    ) {
      const resolved = resolveRefAndPath(`${nextRef}/${nextPath}`, loadedRefsRef.current.refs);
      nextRef = resolved.ref;
      nextPath = resolved.path;
    }
    setActiveRef(nextRef);
    setMode(initialMode);
    setCurrentPath(nextPath);
  }, [org, repo, initialRef, initialMode, initialPath]);

  // Keyboard shortcut 't' for Go to file
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "t" || e.metaKey || e.ctrlKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      e.preventDefault();
      if (isSplitFileView) {
        setRefMenuOpen(false);
        setMoreMenuOpen(false);
        goToFileInputRef.current?.focus();
        return;
      }
      setGoToFileOpen(true);
      setTimeout(() => fileFilterInputRef.current?.focus(), 0);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isSplitFileView]);

  const syncUrl = useCallback(
    (
      nextMode: "tree" | "blob",
      nextRef: string,
      nextPath: string,
      defaultBranchOverride?: string,
    ) => {
      const url = buildCodePath(
        org,
        repo,
        nextMode,
        nextRef,
        nextPath,
        defaultBranchOverride ?? overview?.default_branch,
      );
      if (onNavigate) {
        onNavigate(url);
      } else if (typeof window !== "undefined") {
        window.history.pushState(null, "", url);
      }
    },
    [org, repo, overview?.default_branch, onNavigate],
  );

  // Load repository overview + refs + initial tree/blob/readme
  const loadOverview = useCallback(
    async (requestedRef?: string) => {
      setLoading(true);
      setError(null);
      setNotFound(false);

      try {
        const persistedRef = !requestedRef ? getPersistedRepoRef(org, repo) : undefined;
        let targetRef = requestedRef || persistedRef || "";
        let targetPath = initialPath;
        if (requestedRef && targetRef && !targetRef.includes("/") && targetPath) {
          const tail = `${targetRef}/${targetPath}`;
          const repoKey = `${org}/${repo}`;
          if (loadedRefsRef.current.key === repoKey && loadedRefsRef.current.refs.length > 0) {
            const resolved = resolveRefAndPath(tail, loadedRefsRef.current.refs);
            targetRef = resolved.ref;
            targetPath = resolved.path;
          } else if (typeof client.resolveRepoRefPath === "function") {
            try {
              const resolved = await client.resolveRepoRefPath(org, repo, tail);
              if (resolved.ref) {
                targetRef = resolved.ref;
                targetPath = resolved.path ?? "";
              }
            } catch {
              // Fall back to initial split if resolve-ref fails
            }
          } else if (typeof client.listRepoRefs === "function") {
            try {
              const listed = await client.listRepoRefs(org, repo);
              const nextRefs = listed.refs ?? [];
              loadedRefsRef.current = { key: repoKey, refs: nextRefs };
              const resolved = resolveRefAndPath(tail, nextRefs);
              targetRef = resolved.ref;
              targetPath = resolved.path;
            } catch {
              // Fall back to initial split if listRepoRefs fails
            }
          }
        }

        let data: RepoOverviewResponse;
        try {
          data = await client.getRepoOverview(org, repo, targetRef || undefined);
        } catch (overviewErr) {
          const isStalePersistedRef =
            Boolean(targetRef) &&
            (Boolean(persistedRef) ||
              shortenRefName(targetRef) === getPersistedRepoRef(org, repo));
          if (
            overviewErr instanceof ApiError &&
            overviewErr.status === 404 &&
            isStalePersistedRef
          ) {
            clearPersistedRepoRef(org, repo);
            targetRef = "";
            data = await client.getRepoOverview(org, repo, undefined);
            if (requestedRef && typeof window !== "undefined") {
              const fallbackUrl = buildCodePath(
                org,
                repo,
                initialMode,
                data.ref || data.default_branch,
                targetPath,
                data.default_branch,
              );
              window.history.replaceState(null, "", fallbackUrl);
            }
          } else {
            throw overviewErr;
          }
        }
        setOverview(data);
        const resolvedRef = data.ref || targetRef || data.default_branch || "main";
        setActiveRef(resolvedRef);
        setPersistedRepoRef(org, repo, resolvedRef, data.default_branch);
        setCurrentPath(targetPath);
        const nextRefs = data.refs ?? [];
        loadedRefsRef.current = { key: `${org}/${repo}`, refs: nextRefs };
        setRefs(nextRefs);
        setTreeCommit(data.latest_commit ?? null);

        if (initialMode === "blob" && targetPath) {
          const blobData = await client.getRepoBlob(org, repo, resolvedRef, targetPath);
          setBlob(blobData);
          setTreeEntries(sortTreeEntries(data.entries ?? []));
          setReadme(null);
        } else if (targetPath) {
          const treeData = await client.getRepoTree(org, repo, resolvedRef, targetPath);
          setTreeEntries(sortTreeEntries(treeData.entries ?? []));
          if (treeData.latest_commit) setTreeCommit(treeData.latest_commit);
          setBlob(null);
          setReadme(null);
        } else {
          setTreeEntries(sortTreeEntries(data.entries ?? []));
          setBlob(null);
          if (data.readme?.present) {
            try {
              const rm = await client.getRepoReadme(org, repo, resolvedRef);
              setReadme(rm);
            } catch {
              setReadme(null);
            }
          } else {
            setReadme(null);
          }
        }
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 401)) {
          setNotFound(true);
          setOverview(null);
        } else {
          setError(err instanceof Error ? err.message : "Failed to load repository overview");
        }
      } finally {
        setLoading(false);
      }
    },
    [client, org, repo, initialMode, initialPath],
  );

  useEffect(() => {
    void loadOverview(initialRef);
  }, [loadOverview, initialRef, isAuthenticated]);

  const hasOverview = Boolean(overview);
  const overviewDefaultBranch = overview?.default_branch;

  useEffect(() => {
    if (
      mode !== "blob" ||
      !currentPath ||
      !hasOverview ||
      isSwitchingRef ||
      typeof client.getRepoCommits !== "function"
    ) {
      setFileCommit(null);
      setFileCommitLoading(false);
      return;
    }
    let cancelled = false;
    setFileCommit(null);
    setFileCommitLoading(true);
    const refParam = activeRef || overviewDefaultBranch || undefined;
    client
      .getRepoCommits(org, repo, { ref: refParam, path: currentPath, limit: 1 })
      .then((res) => {
        if (cancelled) return;
        setFileCommit(res.commits?.[0] ?? null);
        setFileCommitLoading(false);
      })
      .catch(() => {
        if (cancelled) return;
        setFileCommit(null);
        setFileCommitLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [
    mode,
    currentPath,
    activeRef,
    overviewDefaultBranch,
    hasOverview,
    isSwitchingRef,
    org,
    repo,
    client,
  ]);

  const openTree = async (targetPath: string, targetRef = activeRef) => {
    refSwitchSeqRef.current += 1;
    pendingBlameModeRef.current = false;
    setIsSwitchingRef(false);
    setContentLoading(true);
    setError(null);
    setSplitFileViewRoot(false);
    setMode("tree");
    setCurrentPath(targetPath);
    setBlob(null);
    setGoToFileOpen(false);
    setFileFilter("");
    syncUrl("tree", targetRef, targetPath);

    try {
      const treeData = await client.getRepoTree(org, repo, targetRef || undefined, targetPath || undefined);
      setTreeEntries(sortTreeEntries(treeData.entries ?? []));
      if (treeData.latest_commit) setTreeCommit(treeData.latest_commit);

      if (!targetPath && overview?.readme?.present) {
        try {
          const rm = await client.getRepoReadme(org, repo, targetRef || undefined);
          setReadme(rm);
        } catch {
          setReadme(null);
        }
      } else {
        setReadme(null);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load directory tree");
    } finally {
      setContentLoading(false);
    }
  };

  const openBlob = async (targetPath: string, targetRef = activeRef) => {
    refSwitchSeqRef.current += 1;
    pendingBlameModeRef.current = false;
    setIsSwitchingRef(false);
    setContentLoading(true);
    setError(null);
    setSplitFileViewRoot(false);
    setMode("blob");
    setCurrentPath(targetPath);
    setGoToFileOpen(false);
    setFileFilter("");
    syncUrl("blob", targetRef, targetPath);

    try {
      const blobData = await client.getRepoBlob(org, repo, targetRef || undefined, targetPath);
      setBlob(blobData);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load file contents");
    } finally {
      setContentLoading(false);
    }
  };

  const handleSelectRef = async (nextRef: string) => {
    setRefMenuOpen(false);
    setRefSearch("");
    const currentRefName = shortenRefName(activeRef || overview?.default_branch || "main");
    if (shortenRefName(nextRef) === currentRefName) {
      return;
    }

    const switchSeq = ++refSwitchSeqRef.current;
    const keepSplitFileView = isSplitFileView;
    const targetBlobPath = mode === "blob" ? (currentPath || blob?.path || "") : "";
    const preserveBlame = Boolean(
      targetBlobPath &&
        (activeFileViewMode === "blame" || (isSwitchingRef && pendingBlameModeRef.current)),
    );
    pendingBlameModeRef.current = preserveBlame;

    clearFileTreeSessionCache();
    setIsSwitchingRef(true);
    setActiveRef(nextRef);
    setPersistedRepoRef(org, repo, nextRef, overview?.default_branch);
    setContentLoading(true);
    setError(null);
    setGoToFileOpen(false);
    setFileFilter("");
    setTreeEntries([]);
    setReadme(null);

    if (keepSplitFileView) {
      setBlob(null);
      setFileCommit(null);
      setFileCommitLoading(false);
      setBlameData(null);
      setBlameLoading(false);
      setBlameError(null);
      setFileViewOverride(null);
      setOutlineSymbolsOpen(false);
      setSelectedSymbol(null);
      setActiveBlobLine(null);
      setActiveSymbolRefIndex(0);
      if (!targetBlobPath) {
        setSplitFileViewRoot(true);
        setMode("tree");
        setCurrentPath("");
      }
    }
    if (!targetBlobPath) {
      syncUrl("tree", nextRef, "");
    }

    try {
      const overviewPromise = client.getRepoOverview(org, repo, nextRef);
      const blobPromise: Promise<RepoBlobResponse | null> = targetBlobPath
        ? client
            .getRepoBlob(org, repo, nextRef, targetBlobPath)
            .catch((blobErr: unknown) => {
              if (blobErr instanceof ApiError && blobErr.status === 404) {
                return null;
              }
              throw blobErr;
            })
        : Promise.resolve(null);

      const [data, nextBlob] = await Promise.all([overviewPromise, blobPromise]);
      if (refSwitchSeqRef.current !== switchSeq) {
        return;
      }
      pendingBlameModeRef.current = false;
      const resolvedRef = data.ref || nextRef;
      setOverview(data);
      setPersistedRepoRef(org, repo, resolvedRef, data.default_branch);
      const nextRefs = data.refs ?? [];
      loadedRefsRef.current = { key: `${org}/${repo}`, refs: nextRefs };
      setRefs(nextRefs);
      setTreeCommit(data.latest_commit ?? null);
      setTreeEntries(sortTreeEntries(data.entries ?? []));

      if (targetBlobPath && nextBlob) {
        setSplitFileViewRoot(false);
        setMode("blob");
        setCurrentPath(targetBlobPath);
        setBlob(nextBlob);
        if (preserveBlame && !nextBlob.is_binary && !nextBlob.is_svg) {
          setFileViewOverride({
            key: `${nextRef}:${nextBlob.path}:${nextBlob.oid}`,
            mode: "blame",
          });
        } else {
          setFileViewOverride(null);
        }
        syncUrl("blob", resolvedRef, targetBlobPath, data.default_branch);
      } else if (targetBlobPath) {
        setSplitFileViewRoot(true);
        setMode("tree");
        setCurrentPath("");
        setBlob(null);
        setFileViewOverride(null);
        syncUrl("tree", resolvedRef, "", data.default_branch);
      }

      setIsSwitchingRef(false);
      setFileTreeVersion((v) => v + 1);

      if (!keepSplitFileView && data.readme?.present) {
        try {
          const rm = await client.getRepoReadme(org, repo, nextRef);
          if (refSwitchSeqRef.current === switchSeq) {
            setReadme(rm);
          }
        } catch {
          if (refSwitchSeqRef.current === switchSeq) {
            setReadme(null);
          }
        }
      }
    } catch (err) {
      if (refSwitchSeqRef.current !== switchSeq) {
        return;
      }
      pendingBlameModeRef.current = false;
      setIsSwitchingRef(false);
      setError(err instanceof Error ? err.message : "Failed to switch ref");
    } finally {
      if (refSwitchSeqRef.current === switchSeq) {
        setContentLoading(false);
      }
    }
  };

  const handleOpenRefMenu = async () => {
    const nextOpen = !refMenuOpen;
    setRefMenuOpen(nextOpen);
    setCloneMenuOpen(false);
    setMoreMenuOpen(false);
    if (nextOpen && refs.length === 0) {
      try {
        const listed = await client.listRepoRefs(org, repo);
        const nextRefs = listed.refs ?? [];
        loadedRefsRef.current = { key: `${org}/${repo}`, refs: nextRefs };
        setRefs(nextRefs);
      } catch {
        // Keep existing refs list gracefully
      }
    }
  };

  const filteredRefs = useMemo(() => {
    const q = refSearch.trim().toLowerCase();
    return refs.filter((r) => {
      if (refTab === "branch" && r.kind !== "branch") return false;
      if (refTab === "tag" && r.kind !== "tag") return false;
      if (q && !r.short_name.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [refs, refTab, refSearch]);

  const visibleEntries = useMemo(() => {
    const q = fileFilter.trim().toLowerCase();
    if (!q) return treeEntries;
    return treeEntries.filter(
      (entry) =>
        entry.name.toLowerCase().includes(q) || entry.path.toLowerCase().includes(q),
    );
  }, [treeEntries, fileFilter]);

  const contributors = useMemo(() => {
    interface ContributorEntry {
      key: string;
      author_name: string;
      author_email?: string;
      author_avatar_url?: string;
    }

    const list: ContributorEntry[] = [];
    const byEmail = new Map<string, ContributorEntry>();
    const byName = new Map<string, ContributorEntry>();

    const addCommitAuthor = (
      commit?: {
        author_name?: string;
        author_email?: string;
        author_avatar_url?: string;
      } | null,
    ) => {
      const name = commit?.author_name?.trim() ?? "";
      if (!name) return;
      const email = commit?.author_email?.trim() || undefined;
      const avatarUrl = commit?.author_avatar_url?.trim() || undefined;
      const emailKey = email?.toLowerCase();
      const nameKey = name.toLowerCase();

      let existing = emailKey ? byEmail.get(emailKey) : undefined;
      if (!existing) {
        const nameMatch = byName.get(nameKey);
        if (nameMatch && (!emailKey || !nameMatch.author_email)) {
          existing = nameMatch;
        }
      }

      if (existing) {
        if (!existing.author_email && email) {
          existing.author_email = email;
          if (emailKey) byEmail.set(emailKey, existing);
        }
        if (!existing.author_avatar_url && avatarUrl) {
          existing.author_avatar_url = avatarUrl;
        }
        return;
      }

      const entry: ContributorEntry = {
        key: emailKey ? `email:${emailKey}` : `name:${nameKey}`,
        author_name: name,
        author_email: email,
        author_avatar_url: avatarUrl,
      };
      list.push(entry);
      if (emailKey) byEmail.set(emailKey, entry);
      if (!byName.has(nameKey)) byName.set(nameKey, entry);
    };

    addCommitAuthor(treeCommit);
    for (const entry of treeEntries) {
      addCommitAuthor(entry.last_commit);
    }
    return list.slice(0, 6);
  }, [treeCommit, treeEntries]);

  const blobPanelMode = useMemo(() => getBlobPanelMode(blob), [blob]);

  const markdownHeadings = useMemo(
    () => (blobPanelMode === "outline" && blob?.content ? extractMarkdownHeadings(blob.content) : []),
    [blobPanelMode, blob?.content],
  );

  const codeSymbols = useMemo(
    () => (blobPanelMode === "symbols" && blob?.content ? extractCodeSymbols(blob.content, blob.path) : []),
    [blobPanelMode, blob?.content, blob?.path],
  );

  const symbolReferences = useMemo(
    () => (selectedSymbol && blob?.content ? findSymbolReferences(blob.content, selectedSymbol) : []),
    [selectedSymbol, blob?.content],
  );

  const handleSelectSymbol = useCallback(
    (symbol: string, line?: number) => {
      const refs = blob?.content ? findSymbolReferences(blob.content, symbol) : [];
      let nextIdx = 0;
      if (line != null && refs.length > 0) {
        const matchIdx = refs.findIndex((r) => r.line === line);
        if (matchIdx >= 0) nextIdx = matchIdx;
      }
      setSelectedSymbol(symbol);
      if (viewOptions.openSymbolsOnClick) {
        setOutlineSymbolsOpen(true);
      }
      setActiveSymbolRefIndex(nextIdx);
      setActiveBlobLine(line ?? refs[nextIdx]?.line ?? null);
    },
    [blob?.content, viewOptions.openSymbolsOnClick],
  );

  const toggleViewOption = useCallback((key: keyof CodeViewOptions) => {
    setViewOptions((prev) => {
      const next: CodeViewOptions = { ...prev, [key]: !prev[key] };
      writeStoredCodeViewOptions(next);
      return next;
    });
  }, []);

  const handleCloseOutlineSymbols = useCallback(() => {
    setOutlineSymbolsOpen(false);
  }, []);

  const handleBackToAllSymbols = useCallback(() => {
    setSelectedSymbol(null);
    setActiveSymbolRefIndex(0);
  }, []);

  const handleStepReference = useCallback(
    (direction: -1 | 1) => {
      if (symbolReferences.length === 0) return;
      const nextIdx =
        (activeSymbolRefIndex + direction + symbolReferences.length) % symbolReferences.length;
      setActiveSymbolRefIndex(nextIdx);
      setActiveBlobLine(symbolReferences[nextIdx]?.line ?? null);
    },
    [symbolReferences, activeSymbolRefIndex],
  );

  const handleSelectReference = useCallback((index: number, line: number) => {
    setActiveSymbolRefIndex(index);
    setActiveBlobLine(line);
  }, []);

  const handleSelectBlobLine = useCallback(
    (line: number) => {
      if (blobViewKey) {
        setFileViewOverride({ key: blobViewKey, mode: "code" });
      }
      setActiveBlobLine(line);
      if (selectedSymbol && symbolReferences.length > 0) {
        const matchIdx = symbolReferences.findIndex((r) => r.line === line);
        if (matchIdx >= 0) {
          setActiveSymbolRefIndex(matchIdx);
        }
      }
    },
    [blobViewKey, selectedSymbol, symbolReferences],
  );

  const { httpsUrl, sshUrl } = useMemo(() => buildCloneUrls(org, repo), [org, repo]);
  const activeCloneUrl = cloneProtocol === "https" ? httpsUrl : sshUrl;

  const copyText = async (value: string, onCopied: (flag: boolean) => void) => {
    try {
      await navigator.clipboard?.writeText(value);
      onCopied(true);
      setTimeout(() => onCopied(false), 1800);
    } catch {
      onCopied(false);
    }
  };

  const handleCopyBlob = async (value: string) => {
    try {
      await navigator.clipboard?.writeText(value);
      setCopiedBlob(true);
      if (blobCopyTimerRef.current !== null) {
        clearTimeout(blobCopyTimerRef.current);
      }
      blobCopyTimerRef.current = setTimeout(() => {
        setCopiedBlob(false);
        blobCopyTimerRef.current = null;
      }, 1500);
    } catch {
      setCopiedBlob(false);
    }
  };

  const handleCopyPath = useCallback(async (value: string) => {
    try {
      await navigator.clipboard?.writeText(value);
      setCopiedPath(true);
      if (pathCopyTimerRef.current !== null) {
        clearTimeout(pathCopyTimerRef.current);
      }
      pathCopyTimerRef.current = setTimeout(() => {
        setCopiedPath(false);
        pathCopyTimerRef.current = null;
      }, 1500);
    } catch {
      setCopiedPath(false);
    }
  }, []);

  const currentDisplayRef = shortenRefName(activeRef || overview?.default_branch || "main");
  const currentRelativePath = currentPath ? currentPath.split("/").filter(Boolean).join("/") : "";
  const currentPermalinkRef = overview?.head_oid || treeCommit?.oid || currentDisplayRef;
  const currentBlobLineCount = blob?.content !== undefined ? blob.content.split("\n").length : 0;
  const canJumpToLine = Boolean(mode === "blob" && blob && !blob.is_binary && !blob.is_svg);

  const buildPermalink = useCallback(
    (targetMode: "tree" | "blob", targetPath: string) => {
      const origin = typeof window !== "undefined" ? window.location.origin : "";
      const codePath = buildCodePath(org, repo, targetMode, currentPermalinkRef, targetPath);
      return `${origin}${codePath}`;
    },
    [org, repo, currentPermalinkRef],
  );

  const handleCopyPermalink = useCallback(
    async (targetMode: "tree" | "blob", targetPath: string) => {
      try {
        await navigator.clipboard?.writeText(buildPermalink(targetMode, targetPath));
      } catch {
        // Ignore clipboard errors in restricted contexts
      }
    },
    [buildPermalink],
  );

  const handleSearchRepo = useCallback(() => {
    const scopedPrefix = `repo:${org}/${repo}`;
    if (onSearchRepo) {
      onSearchRepo(`${scopedPrefix} `);
      return;
    }
    const params = new URLSearchParams();
    params.set("q", scopedPrefix);
    const searchUrl = `/search?${params.toString()}`;
    if (onNavigate) {
      onNavigate(searchUrl);
    } else if (typeof window !== "undefined") {
      window.history.pushState(null, "", searchUrl);
    }
  }, [org, repo, onSearchRepo, onNavigate]);

  const openJumpToLineModal = useCallback(() => {
    setMoreMenuOpen(false);
    setJumpLineInput(activeBlobLine != null ? String(activeBlobLine) : "");
    setJumpLineError(null);
    setJumpToLineOpen(true);
  }, [activeBlobLine]);

  const handleJumpToLineSubmit = useCallback(
    (e: ReactFormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const trimmed = jumpLineInput.trim();
      const parsed = Number.parseInt(trimmed, 10);
      if (
        !/^\d+$/.test(trimmed) ||
        Number.isNaN(parsed) ||
        parsed < 1 ||
        parsed > currentBlobLineCount
      ) {
        setJumpLineError(`Enter a line number between 1 and ${currentBlobLineCount}.`);
        return;
      }
      setJumpLineError(null);
      setJumpToLineOpen(false);
      handleSelectBlobLine(parsed);
    },
    [jumpLineInput, currentBlobLineCount, handleSelectBlobLine],
  );

  // Keyboard shortcuts for split file/folder views (#239)
  useEffect(() => {
    if (!isSplitFileView || !overview) return;

    const onKeyDown = (e: KeyboardEvent) => {
      if (isEditableEventTarget(e.target)) return;

      const mod = e.metaKey || e.ctrlKey;
      const lowerKey = e.key.toLowerCase();

      if (!mod && !e.altKey && lowerKey === "l" && canJumpToLine) {
        e.preventDefault();
        openJumpToLineModal();
        return;
      }

      if (!mod || !e.shiftKey || e.altKey) return;

      if (lowerKey === "s" && mode === "blob" && blob) {
        e.preventDefault();
        const rawUrl = client.getRepoRawBlobUrl(org, repo, currentDisplayRef, blob.path);
        const fileName = blob.name || blob.path.split("/").pop() || "file";
        triggerFileDownload(rawUrl, fileName);
        return;
      }

      if (e.key === ">" || e.key === "." || e.code === "Period") {
        const targetPath = mode === "blob" && blob ? blob.path : currentRelativePath;
        if (targetPath) {
          e.preventDefault();
          void handleCopyPath(targetPath);
        }
        return;
      }

      if (e.key === "<" || e.key === "," || e.code === "Comma") {
        const targetMode: "tree" | "blob" = mode === "blob" && blob ? "blob" : "tree";
        const targetPath = mode === "blob" && blob ? blob.path : currentRelativePath;
        if (targetPath) {
          e.preventDefault();
          void handleCopyPermalink(targetMode, targetPath);
        }
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    isSplitFileView,
    overview,
    canJumpToLine,
    openJumpToLineModal,
    mode,
    blob,
    client,
    org,
    repo,
    currentDisplayRef,
    currentRelativePath,
    handleCopyPath,
    handleCopyPermalink,
  ]);

  if (loading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Loading {org}/{repo}…
      </div>
    );
  }

  if (notFound || !overview) {
    const returnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : `/${encodePathSegments(org)}/${encodeURIComponent(repo)}`;
    return (
      <EmptyState
        title={
          auth && !auth.session.authenticated
            ? `Repository ${org}/${repo} is private or not found`
            : `Repository ${org}/${repo} is not seeded yet`
        }
        description={
          auth && !auth.session.authenticated
            ? "If this is a private repository you have access to, sign in to view it. Otherwise, check the URL or push commits to seed it."
            : `Push commits to ${httpsUrl} or create this repository in stravin-review to browse its Git tree and README.`
        }
        action={
          <div className="flex flex-col items-center gap-3">
            {auth && !auth.session.authenticated && (
              <Button
                variant="primary"
                onClick={() => auth.openAuthModal("signin", { returnTo })}
              >
                Sign in to view private repository
              </Button>
            )}
            <div className="rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-link">
              git clone {httpsUrl}
            </div>
          </div>
        }
      />
    );
  }

  const repository = overview.repository;
  const displayRef = shortenRefName(activeRef || overview.default_branch || "main");
  const safeHomepage = safeHttpsUrl(repository.homepage_url);
  const pathSegments = currentPath ? currentPath.split("/").filter(Boolean) : [];
  const relativePath = pathSegments.join("/");
  const languages: LanguageBreakdown[] = overview.languages ?? [];
  const blobLines = blob?.content !== undefined ? blob.content.split("\n") : [];
  const blobRawUrl = blob ? client.getRepoRawBlobUrl(org, repo, displayRef, blob.path) : "";
  const blobFileName = blob ? blob.name || blob.path.split("/").pop() || "file" : "";
  const directoryDownloadUrl =
    mode === "tree" && relativePath && typeof client.getRepoDirectoryDownloadUrl === "function"
      ? client.getRepoDirectoryDownloadUrl(org, repo, displayRef, relativePath)
      : "";
  const directoryDownloadFilename = `${pathSegments[pathSegments.length - 1] || repo}.zip`;
  const canCopyBlob = Boolean(blob && !blob.is_binary && !blob.is_svg && blob.content !== undefined);
  const showRightRail = !isSplitFileView;
  const activeTreePath = isSwitchingRef
    ? ""
    : mode === "blob"
      ? (currentPath || blob?.path || "")
      : currentPath;
  const activeTreeKind: "file" | "dir" = mode === "blob" ? "file" : "dir";
  const fileTreeRootEntries = isSwitchingRef ? [] : (overview.entries ?? []);
  const fileTreeKey = `${org}/${repo}@${displayRef}:${fileTreeVersion}`;
  const mobileTreeToggleButton = (
    <button
      ref={mobileTreeToggleRef}
      type="button"
      data-testid="mobile-file-tree-toggle"
      aria-expanded={mobileTreeOpen}
      aria-controls="mobile-file-tree-drawer"
      onClick={() => setMobileTreeOpen((prev) => !prev)}
      className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-2 font-mono text-xs font-medium text-text-primary transition-colors hover:border-link hover:bg-surface-elevated lg:hidden"
    >
      <span aria-hidden="true">☰</span>
      <span>Files</span>
    </button>
  );

  const renderRefSwitcher = (fullWidth: boolean) => (
    <div
      ref={refMenuContainerRef}
      onBlur={(e) => {
        const next = e.relatedTarget as Node | null;
        if (next && !refMenuContainerRef.current?.contains(next)) {
          setRefMenuOpen(false);
        }
      }}
      className={fullWidth ? "relative min-w-0 flex-1" : "relative"}
    >
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={refMenuOpen}
        aria-label={`Switch branch or tag, current ref ${displayRef}`}
        onClick={() => void handleOpenRefMenu()}
        className={
          fullWidth
            ? "box-border flex h-8 w-full min-w-0 cursor-pointer items-center justify-between gap-2 whitespace-nowrap rounded-md border border-strata-teal/70 bg-surface px-2.5 py-0 font-mono text-xs font-medium text-text-primary transition-colors hover:border-link"
            : "box-border inline-flex h-8 cursor-pointer items-center gap-2 whitespace-nowrap rounded-md border border-strata-teal/70 bg-surface px-3 py-0 font-mono text-xs font-medium text-text-primary transition-colors hover:border-link"
        }
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <span aria-hidden="true" className="shrink-0 text-link">
            ⎇
          </span>
          <span className="truncate">{displayRef}</span>
        </span>
        <span aria-hidden="true" className="shrink-0 text-[10px] text-text-muted">
          ▾
        </span>
      </button>

      {refMenuOpen && (
        <div
          role="menu"
          aria-label="Branches and tags"
          className="absolute left-0 top-full z-20 mt-1.5 w-72 rounded-lg border border-border-subtle bg-surface p-3 shadow-2xl"
        >
          <input
            type="search"
            aria-label="Filter branches or tags"
            value={refSearch}
            onChange={(e) => setRefSearch(e.target.value)}
            placeholder="Find a branch or tag…"
            className="w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-link"
          />
          <div className="mt-2 flex border-b border-border-subtle text-xs">
            <button
              type="button"
              onClick={() => setRefTab("branch")}
              className={`flex-1 cursor-pointer border-b-2 py-1.5 font-medium ${
                refTab === "branch"
                  ? "border-strata-teal text-text-primary"
                  : "border-transparent text-text-muted"
              }`}
            >
              Branches ({overview.branch_count})
            </button>
            <button
              type="button"
              onClick={() => setRefTab("tag")}
              className={`flex-1 cursor-pointer border-b-2 py-1.5 font-medium ${
                refTab === "tag"
                  ? "border-strata-teal text-text-primary"
                  : "border-transparent text-text-muted"
              }`}
            >
              Tags ({overview.tag_count})
            </button>
          </div>
          <ul className="mt-2 max-h-52 space-y-0.5 overflow-y-auto">
            {filteredRefs.length === 0 ? (
              <li className="px-2 py-2 text-xs text-text-muted">No matching refs.</li>
            ) : (
              filteredRefs.map((item) => (
                <li key={item.name}>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => void handleSelectRef(item.short_name)}
                    className={`flex w-full cursor-pointer items-center justify-between rounded px-2 py-1.5 text-left font-mono text-xs transition-colors hover:bg-surface-elevated ${
                      item.short_name === displayRef ? "text-link" : "text-text-primary"
                    }`}
                  >
                    <span className="truncate">{item.short_name}</span>
                    {item.is_default && <Badge variant="neutral">default</Badge>}
                  </button>
                </li>
              ))
            )}
          </ul>
        </div>
      )}
    </div>
  );

  const renderMoreMenu = () => (
    <div
      ref={moreMenuContainerRef}
      onBlur={(e) => {
        const next = e.relatedTarget as Node | null;
        if (next && !moreMenuContainerRef.current?.contains(next)) {
          setMoreMenuOpen(false);
        }
      }}
      className="relative ml-auto shrink-0"
    >
      <button
        type="button"
        aria-label="More options"
        aria-haspopup="menu"
        aria-expanded={moreMenuOpen}
        onClick={() => {
          setMoreMenuOpen((prev) => !prev);
          setRefMenuOpen(false);
        }}
        className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border border-border-subtle bg-surface text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
      >
        <svg aria-hidden="true" viewBox="0 0 16 16" width="16" height="16" fill="currentColor">
          <circle cx="3.5" cy="8" r="1.25" />
          <circle cx="8" cy="8" r="1.25" />
          <circle cx="12.5" cy="8" r="1.25" />
        </svg>
      </button>

      {moreMenuOpen && (
        <div
          role="menu"
          aria-label={mode === "blob" ? "File options" : "Directory options"}
          className="absolute right-0 top-full z-20 mt-1.5 w-64 rounded-lg border border-border-subtle bg-surface py-1.5 shadow-2xl"
        >
          {mode === "blob" && blob ? (
            <>
              <div className="px-3 py-1 text-[11px] font-semibold text-text-muted">
                Raw file content
              </div>
              <a
                href={blobRawUrl}
                download={blobFileName}
                role="menuitem"
                onClick={() => setMoreMenuOpen(false)}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span>Download</span>
                <kbd className="inline-flex items-center rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] leading-none text-text-muted">
                  ⌘ ⇧ S
                </kbd>
              </a>

              {!blob.is_binary && !blob.is_svg && (
                <>
                  <div role="separator" className="my-1 border-t border-border-subtle" />
                  <button
                    type="button"
                    role="menuitem"
                    onClick={openJumpToLineModal}
                    className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
                  >
                    <span>Jump to line</span>
                    <kbd className="inline-flex items-center rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] leading-none text-text-muted">
                      L
                    </kbd>
                  </button>
                </>
              )}

              <div role="separator" className="my-1 border-t border-border-subtle" />
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  void handleCopyPath(blob.path);
                  setMoreMenuOpen(false);
                }}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span>Copy path</span>
                <kbd className="inline-flex items-center rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] leading-none text-text-muted">
                  ⌘ ⇧ &gt;
                </kbd>
              </button>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  void handleCopyPermalink("blob", blob.path);
                  setMoreMenuOpen(false);
                }}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span>Copy permalink</span>
                <kbd className="inline-flex items-center rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] leading-none text-text-muted">
                  ⌘ ⇧ &lt;
                </kbd>
              </button>

              <div role="separator" className="my-1 border-t border-border-subtle" />
              <div className="px-3 py-1 text-[11px] font-semibold text-text-muted">View options</div>
              {(
                [
                  {
                    key: "showCodeFolding" as const,
                    label: "Show code folding buttons",
                  },
                  {
                    key: "wrapLines" as const,
                    label: "Wrap lines",
                  },
                  {
                    key: "openSymbolsOnClick" as const,
                    label: "Open symbols on click",
                  },
                ] as const
              ).map((opt) => {
                const checked = viewOptions[opt.key];
                return (
                  <button
                    key={opt.key}
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={checked}
                    onClick={() => toggleViewOption(opt.key)}
                    className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
                  >
                    <span
                      aria-hidden="true"
                      className="inline-flex h-4 w-4 shrink-0 items-center justify-center text-text-muted"
                    >
                      {checked && (
                        <svg
                          viewBox="0 0 16 16"
                          width="13"
                          height="13"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="1.75"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                        >
                          <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
                        </svg>
                      )}
                    </span>
                    <span>{opt.label}</span>
                  </button>
                );
              })}
            </>
          ) : (
            <>
              {directoryDownloadUrl ? (
                <a
                  href={directoryDownloadUrl}
                  download={directoryDownloadFilename}
                  role="menuitem"
                  onClick={() => setMoreMenuOpen(false)}
                  className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
                >
                  <span>Download directory</span>
                </a>
              ) : (
                <button
                  type="button"
                  role="menuitem"
                  disabled
                  className="flex w-full cursor-not-allowed items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-muted"
                >
                  <span>Download directory</span>
                </button>
              )}
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  void handleCopyPath(relativePath);
                  setMoreMenuOpen(false);
                }}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span>Copy path</span>
                <kbd className="inline-flex items-center rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] leading-none text-text-muted">
                  ⌘ ⇧ &gt;
                </kbd>
              </button>
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  void handleCopyPermalink("tree", relativePath);
                  setMoreMenuOpen(false);
                }}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span>Copy permalink</span>
                <kbd className="inline-flex items-center rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] leading-none text-text-muted">
                  ⌘ ⇧ &lt;
                </kbd>
              </button>
            </>
          )}
        </div>
      )}
    </div>
  );

  const fileTreeSidebarControls = (
    <div data-testid="file-tree-controls" className="flex shrink-0 flex-col gap-2">
      <div className="flex items-center gap-1.5">
        {renderRefSwitcher(true)}
        <button
          type="button"
          aria-label="Search this repository"
          title="Search this repository"
          onClick={handleSearchRepo}
          className="inline-flex h-8 w-8 shrink-0 cursor-pointer items-center justify-center rounded-md border border-border-subtle bg-surface text-text-muted transition-colors hover:border-link hover:bg-surface-elevated hover:text-text-primary"
        >
          <svg
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            strokeWidth={1.5}
            aria-hidden="true"
            className="h-3.5 w-3.5"
          >
            <circle cx="7" cy="7" r="4.5" />
            <path d="m10.5 10.5 3 3" strokeLinecap="round" />
          </svg>
        </button>
      </div>
      <GoToFileInput
        org={org}
        repo={repo}
        activeRef={displayRef}
        rootEntries={overview.entries ?? []}
        currentFilePath={mode === "blob" ? activeTreePath : undefined}
        client={client}
        inputRef={goToFileInputRef}
        onFocusInput={() => {
          setRefMenuOpen(false);
          setMoreMenuOpen(false);
        }}
        onSelectFile={(nextPath) => void openBlob(nextPath)}
      />
    </div>
  );

  return (
    <div className="w-full space-y-5">
      {error && (
        <div
          role="alert"
          className="rounded-md border border-danger-fg/40 bg-danger-subtle px-4 py-2.5 text-xs text-danger-fg"
        >
          {error}
        </div>
      )}

      {/* 4-tier responsive layout: fluid main + right About rail on root overview; full-width in split file view (#229, #231) */}
      <div
        data-testid="repo-overview-layout"
        className={
          showRightRail
            ? "grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_260px] 2xl:grid-cols-[minmax(0,1fr)_300px]"
            : "grid grid-cols-1 gap-6"
        }
      >
        {/* Main Code Browser Column */}
        <div
          data-testid="repo-code-column"
          className={isSplitFileView ? "min-w-0 space-y-2" : "min-w-0 space-y-4"}
        >
          {/* Ref Switcher & Primary Toolbar (Repo Overview directory view only; split file view moves controls under Files header #363) */}
          {!isSplitFileView && (
            <div
              data-testid="repo-overview-toolbar"
              className="flex flex-wrap items-center justify-between gap-2.5"
            >
              <div className="flex flex-wrap items-center gap-3">
                {/* Branch / Tag Switcher */}
                {renderRefSwitcher(false)}

                <div className="flex items-center gap-3 text-xs text-text-muted">
                  <button
                    type="button"
                    onClick={() => {
                      const branchesUrl = `/${encodePathSegments(org)}/${encodeURIComponent(repo)}/branches`;
                      if (onNavigate) {
                        onNavigate(branchesUrl);
                      } else if (typeof window !== "undefined") {
                        window.history.pushState(null, "", branchesUrl);
                      }
                    }}
                    className="cursor-pointer transition-colors hover:text-link hover:underline"
                  >
                    <strong className="font-semibold text-text-primary">
                      {overview.branch_count}
                    </strong>{" "}
                    branch{overview.branch_count === 1 ? "" : "es"}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      const tagsUrl = `/${encodePathSegments(org)}/${encodeURIComponent(repo)}/tags`;
                      if (onNavigate) {
                        onNavigate(tagsUrl);
                      } else if (typeof window !== "undefined") {
                        window.history.pushState(null, "", tagsUrl);
                      }
                    }}
                    className="cursor-pointer transition-colors hover:text-link hover:underline"
                  >
                    <strong className="font-semibold text-text-primary">
                      {overview.tag_count}
                    </strong>{" "}
                    tag{overview.tag_count === 1 ? "" : "s"}
                  </button>
                </div>
              </div>

              <div className="flex items-center gap-2">
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    setGoToFileOpen((prev) => !prev);
                    setCloneMenuOpen(false);
                    setMoreMenuOpen(false);
                    setTimeout(() => fileFilterInputRef.current?.focus(), 0);
                  }}
                >
                  <span>Go to file</span>
                  <kbd className="inline-flex h-4 items-center justify-center rounded border border-border-subtle bg-canvas px-1 font-mono text-[10px] leading-none text-text-muted">
                    t
                  </kbd>
                </Button>

                {/* Strata Teal Clone Popover (root repository overview only) */}
                <div
                  ref={cloneMenuContainerRef}
                  onBlur={(e) => {
                    const next = e.relatedTarget as Node | null;
                    if (next && !cloneMenuContainerRef.current?.contains(next)) {
                      setCloneMenuOpen(false);
                    }
                  }}
                  className="relative"
                >
                  <Button
                    size="sm"
                    variant="secondary"
                    aria-haspopup="dialog"
                    aria-expanded={cloneMenuOpen}
                    onClick={() => {
                      setCloneMenuOpen((prev) => !prev);
                      setRefMenuOpen(false);
                    }}
                  >
                    <span>&lt;/&gt; Clone</span>
                    <span aria-hidden="true" className="text-[10px]">
                      ▾
                    </span>
                  </Button>

                  {cloneMenuOpen && (
                    <div
                      role="dialog"
                      aria-label="Clone repository"
                      className="absolute right-0 top-full z-20 mt-1.5 w-80 rounded-lg border border-border-subtle bg-surface p-3.5 shadow-2xl"
                    >
                      <div className="mb-2 flex items-center justify-between">
                        <span className="font-display text-xs font-semibold text-text-primary">
                          Clone repository
                        </span>
                        <div className="flex rounded-md border border-border-subtle bg-canvas p-0.5 text-[11px]">
                          <button
                            type="button"
                            onClick={() => setCloneProtocol("https")}
                            className={`cursor-pointer rounded px-2 py-0.5 font-medium ${
                              cloneProtocol === "https"
                                ? "bg-strata-teal text-limestone-50"
                                : "text-text-muted"
                            }`}
                          >
                            HTTPS
                          </button>
                          <button
                            type="button"
                            onClick={() => setCloneProtocol("ssh")}
                            className={`cursor-pointer rounded px-2 py-0.5 font-medium ${
                              cloneProtocol === "ssh"
                                ? "bg-strata-teal text-limestone-50"
                                : "text-text-muted"
                            }`}
                          >
                            SSH
                          </button>
                        </div>
                      </div>

                      <div className="flex items-center gap-1.5">
                        <input
                          type="text"
                          readOnly
                          aria-label="Clone URL"
                          value={activeCloneUrl}
                          className="min-w-0 flex-1 rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-[11px] text-link outline-none"
                        />
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => void copyText(activeCloneUrl, setCopiedClone)}
                        >
                          {copiedClone ? "Copied" : "Copy"}
                        </Button>
                      </div>
                      <p className="mt-2 text-[11px] text-text-muted">
                        {cloneProtocol === "https"
                          ? "Clone over stravin-edge smart HTTP v2 using a PAT or passkey session."
                          : "Clone using an SSH key registered in stravin-auth Settings."}
                      </p>
                    </div>
                  )}
                </div>
              </div>
            </div>
          )}

          {/* Go to file quick filter bar (root overview only; split file view uses inline GoToFileInput #365) */}
          {goToFileOpen && !isSplitFileView && (
            <div className="flex items-center gap-2 rounded-lg border border-strata-teal/60 bg-surface px-3 py-2">
              <span className="font-mono text-xs text-link">Go to file</span>
              <input
                ref={fileFilterInputRef}
                type="search"
                aria-label="Filter files in current directory"
                value={fileFilter}
                onChange={(e) => setFileFilter(e.target.value)}
                placeholder="Type a file or directory name…"
                className="min-w-0 flex-1 bg-transparent font-mono text-xs text-text-primary outline-none"
              />
              <Button
                size="sm"
                variant="ghost"
                onClick={() => {
                  setGoToFileOpen(false);
                  setFileFilter("");
                }}
              >
                Esc
              </Button>
            </div>
          )}

          {/* Root File Table OR Split File View (Persistent File Tree Sidebar + Path Bar + Latest File Commit + Blob Viewer) (#54, #55, #178, #231, #357) */}
          {isSplitFileView ? (
            <div className="flex flex-col lg:flex-row lg:items-start">
              <FileTreePanel
                key={fileTreeKey}
                org={org}
                repo={repo}
                activeRef={displayRef}
                currentPath={activeTreePath}
                currentPathKind={activeTreeKind}
                rootEntries={fileTreeRootEntries}
                resolvedTheme={resolvedTheme}
                onSelectFile={(nextPath) => void openBlob(nextPath)}
                client={client}
                width={sidebarWidth}
                onHeightChange={setSidebarHeight}
                controls={fileTreeSidebarControls}
              />

              <div
                role="separator"
                aria-orientation="vertical"
                aria-label="Resize file tree"
                aria-valuenow={sidebarWidth}
                aria-valuemin={MIN_FILE_TREE_WIDTH}
                aria-valuemax={MAX_FILE_TREE_WIDTH}
                tabIndex={0}
                onPointerDown={handleResizePointerDown}
                onKeyDown={handleResizeKeyDown}
                style={sidebarHeight !== undefined ? { height: `${sidebarHeight}px` } : undefined}
                className="group hidden w-4 shrink-0 cursor-col-resize select-none items-center justify-center outline-none lg:sticky lg:top-16 lg:flex lg:h-[calc(100dvh-5.25rem)]"
              >
                <span
                  aria-hidden="true"
                  className={`h-10 w-1 rounded-full transition-colors ${
                    isResizingTree
                      ? "bg-link"
                      : "bg-border-subtle group-hover:bg-link group-focus-visible:bg-link"
                  }`}
                />
              </div>

              <div
                data-testid="file-viewer-main-column"
                className="flex min-w-0 flex-1 flex-col gap-2"
              >
                {/* Top row: Path Breadcrumb + Copy button + right-aligned More (•••) menu aligned with Files tree header (#357, #361, #363, #375) */}
                <div
                  data-testid="file-viewer-path-bar"
                  className="flex min-h-8 items-center gap-2"
                >
                  <nav
                    aria-label="Repository path breadcrumb"
                    className="flex min-h-8 min-w-0 flex-wrap items-center gap-1.5 font-display text-sm font-semibold"
                  >
                    <button
                      type="button"
                      onClick={() => void openTree("")}
                      className="cursor-pointer font-semibold text-glacier-mint hover:underline"
                    >
                      {repo}
                    </button>
                    {pathSegments.map((seg, idx) => {
                      const segPath = pathSegments.slice(0, idx + 1).join("/");
                      const isLast = idx === pathSegments.length - 1;
                      return (
                        <span key={segPath} className="inline-flex items-center gap-1.5">
                          <span className="font-normal text-text-muted">/</span>
                          {isLast ? (
                            <span className="font-semibold text-text-primary">{seg}</span>
                          ) : (
                            <button
                              type="button"
                              onClick={() => void openTree(segPath)}
                              className="cursor-pointer font-semibold text-link hover:underline"
                            >
                              {seg}
                            </button>
                          )}
                        </span>
                      );
                    })}
                    {pathSegments.length > 0 && (
                      <button
                        type="button"
                        onClick={() => void handleCopyPath(relativePath)}
                        aria-label={copiedPath ? "Copied path" : "Copy path"}
                        title={copiedPath ? "Copied" : "Copy path"}
                        data-copied={copiedPath ? "true" : undefined}
                        className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
                      >
                        {copiedPath ? (
                          <svg
                            aria-hidden="true"
                            viewBox="0 0 16 16"
                            width="14"
                            height="14"
                            fill="none"
                            stroke="currentColor"
                            strokeWidth="1.75"
                            strokeLinecap="round"
                            strokeLinejoin="round"
                            className="text-strata-teal"
                          >
                            <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
                          </svg>
                        ) : (
                          <svg
                            aria-hidden="true"
                            viewBox="0 0 16 16"
                            width="14"
                            height="14"
                            fill="none"
                            stroke="currentColor"
                            strokeWidth="1.5"
                            strokeLinecap="round"
                            strokeLinejoin="round"
                          >
                            <rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.25" />
                            <path d="M10.5 5.5V4.25A1.25 1.25 0 0 0 9.25 3h-5A1.25 1.25 0 0 0 3 4.25v5A1.25 1.25 0 0 0 4.25 10.5H5.5" />
                          </svg>
                        )}
                      </button>
                    )}
                  </nav>

                  {renderMoreMenu()}
                </div>

                {/* Middle row: Single-line latest commit bar for the viewed file (#357) */}
                {mode === "blob" && fileCommitLoading && !fileCommit && (
                  <div
                    data-testid="file-latest-commit-bar"
                    data-loading="true"
                    className="flex min-h-[44px] items-center justify-between gap-3 rounded-lg border border-border-subtle bg-surface px-4 py-2 text-xs text-text-muted"
                  >
                    <span>Loading latest commit…</span>
                  </div>
                )}
                {mode === "blob" && fileCommit && (
                  <div
                    data-testid="file-latest-commit-bar"
                    className="flex min-h-[44px] items-center justify-between gap-3 rounded-lg border border-border-subtle bg-surface px-4 py-2 text-xs"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-2 overflow-hidden">
                      <Avatar
                        kind="user"
                        src={commitAuthorAvatarUrl(
                          fileCommit.author_name,
                          fileCommit.author_email,
                          fileCommit.author_avatar_url,
                        )}
                        name={fileCommit.author_name || "Unknown author"}
                        size="xs"
                      />
                      <span className="shrink-0 font-mono font-semibold text-text-primary">
                        {fileCommit.author_name}
                      </span>
                      <a
                        href={buildCommitPath(org, repo, fileCommit.oid)}
                        onClick={(e) => {
                          if (
                            !onNavigate ||
                            e.metaKey ||
                            e.ctrlKey ||
                            e.shiftKey ||
                            e.altKey ||
                            e.button !== 0
                          ) {
                            return;
                          }
                          e.preventDefault();
                          onNavigate(buildCommitPath(org, repo, fileCommit.oid));
                        }}
                        className="min-w-0 truncate text-text-muted transition-colors hover:text-link hover:underline"
                      >
                        <ConventionalTitle text={resolveCommitDisplayMessage(fileCommit).title} />
                      </a>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      <CommitShaActions
                        org={org}
                        repo={repo}
                        oid={fileCommit.oid}
                        shortOid={fileCommit.short_oid}
                        onCommitClick={
                          onNavigate
                            ? () => onNavigate(buildCommitPath(org, repo, fileCommit.oid))
                            : undefined
                        }
                      />
                      {fileCommit.author_time && (
                        <span className="shrink-0 whitespace-nowrap text-text-muted">
                          {formatRelativeTime(fileCommit.author_time)}
                        </span>
                      )}
                    </div>
                  </div>
                )}

                {mode === "blob" && blob ? (
                  <section
                    aria-label={`File viewer for ${blob.path}`}
                    className={`min-w-0 flex-1 rounded-lg border border-border-subtle bg-surface ${
                      activeFileViewMode === "blame" ? "overflow-visible" : "overflow-hidden"
                    }`}
                  >
                  <header className="flex min-h-[53px] flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border-subtle bg-surface px-4 py-2.5">
                    <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs">
                      {mobileTreeToggleButton}
                      {!blob.is_binary && !blob.is_svg && (
                        <div
                          role="group"
                          aria-label="File view mode"
                          data-testid="file-view-mode-toggle"
                          className="inline-flex h-7 shrink-0 items-stretch overflow-hidden rounded-md border border-border-subtle bg-canvas p-0.5 text-xs"
                        >
                          {isMarkdownBlob && (
                            <button
                              type="button"
                              aria-pressed={activeFileViewMode === "preview"}
                              onClick={() =>
                                setFileViewOverride({ key: blobViewKey, mode: "preview" })
                              }
                              className={`inline-flex cursor-pointer items-center rounded-[4px] px-2.5 font-medium transition-colors ${
                                activeFileViewMode === "preview"
                                  ? "bg-surface text-text-primary shadow-xs"
                                  : "text-text-muted hover:text-text-primary"
                              }`}
                            >
                              Preview
                            </button>
                          )}
                          <button
                            type="button"
                            aria-pressed={activeFileViewMode === "code"}
                            onClick={() =>
                              setFileViewOverride({ key: blobViewKey, mode: "code" })
                            }
                            className={`inline-flex cursor-pointer items-center rounded-[4px] px-2.5 font-medium transition-colors ${
                              activeFileViewMode === "code"
                                ? "bg-surface text-text-primary shadow-xs"
                                : "text-text-muted hover:text-text-primary"
                            }`}
                          >
                            Code
                          </button>
                          <button
                            type="button"
                            aria-pressed={activeFileViewMode === "blame"}
                            onClick={() =>
                              setFileViewOverride({ key: blobViewKey, mode: "blame" })
                            }
                            className={`inline-flex cursor-pointer items-center rounded-[4px] px-2.5 font-medium transition-colors ${
                              activeFileViewMode === "blame"
                                ? "bg-surface text-text-primary shadow-xs"
                                : "text-text-muted hover:text-text-primary"
                            }`}
                          >
                            Blame
                          </button>
                        </div>
                      )}
                      {!blob.is_binary && !blob.is_svg && (
                        <>
                          <span className="font-mono text-text-muted">
                            {blobLines.length} lines
                          </span>
                          <span className="text-text-muted">·</span>
                        </>
                      )}
                      <span className="font-mono text-text-muted">
                        {formatBytes(blob.size_bytes)}
                      </span>
                      {blob.truncated && <Badge variant="warning">Truncated</Badge>}
                    </div>

                  <div className="flex shrink-0 items-center gap-2">
                    <div
                      data-testid="file-blob-actions"
                      className="inline-flex h-8 shrink-0 items-stretch divide-x divide-border-subtle overflow-hidden rounded-md border border-border-subtle bg-surface"
                    >
                      <a
                        href={blobRawUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex h-full items-center px-2.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated"
                      >
                        Raw
                      </a>
                      {canCopyBlob && (
                        <button
                          type="button"
                          onClick={() => void handleCopyBlob(blob.content ?? "")}
                          aria-label="Copy raw file contents"
                          title={copiedBlob ? "Copied" : "Copy raw file contents"}
                          data-copied={copiedBlob ? "true" : undefined}
                          className="inline-flex h-full w-8 cursor-pointer items-center justify-center text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
                        >
                          {copiedBlob ? (
                            <svg
                              aria-hidden="true"
                              viewBox="0 0 16 16"
                              width="14"
                              height="14"
                              fill="none"
                              stroke="currentColor"
                              strokeWidth="1.75"
                              strokeLinecap="round"
                              strokeLinejoin="round"
                              className="text-strata-teal"
                            >
                              <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
                            </svg>
                          ) : (
                            <svg
                              aria-hidden="true"
                              viewBox="0 0 16 16"
                              width="14"
                              height="14"
                              fill="none"
                              stroke="currentColor"
                              strokeWidth="1.5"
                              strokeLinecap="round"
                              strokeLinejoin="round"
                            >
                              <rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.25" />
                              <path d="M10.5 5.5V4.25A1.25 1.25 0 0 0 9.25 3h-5A1.25 1.25 0 0 0 3 4.25v5A1.25 1.25 0 0 0 4.25 10.5H5.5" />
                            </svg>
                          )}
                        </button>
                      )}
                      <a
                        href={blobRawUrl}
                        download={blobFileName}
                        aria-label="Download file"
                        title="Download file"
                        className="inline-flex h-full w-8 items-center justify-center text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
                      >
                        <svg
                          aria-hidden="true"
                          viewBox="0 0 16 16"
                          width="14"
                          height="14"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="1.5"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                        >
                          <path d="M8 2.5v7.5" />
                          <path d="M5 7.25 8 10.25 11 7.25" />
                          <path d="M2.5 11.25v1.5A1.25 1.25 0 0 0 3.75 14h8.5a1.25 1.25 0 0 0 1.25-1.25v-1.5" />
                        </svg>
                      </a>
                    </div>

                    {blobPanelMode === "outline" && (
                      <button
                        type="button"
                        aria-label="Toggle outline"
                        aria-pressed={outlineSymbolsOpen}
                        title="Outline"
                        onClick={() => setOutlineSymbolsOpen((prev) => !prev)}
                        className={`inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border transition-colors ${
                          outlineSymbolsOpen
                            ? "border-link bg-surface-elevated text-text-primary"
                            : "border-border-subtle bg-surface text-text-muted hover:bg-surface-elevated hover:text-text-primary"
                        }`}
                      >
                        <svg
                          aria-hidden="true"
                          viewBox="0 0 16 16"
                          width="15"
                          height="15"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="1.5"
                          strokeLinecap="round"
                        >
                          <circle cx="3" cy="4" r="0.75" fill="currentColor" stroke="none" />
                          <path d="M6 4h7.5" />
                          <circle cx="3" cy="8" r="0.75" fill="currentColor" stroke="none" />
                          <path d="M6 8h7.5" />
                          <circle cx="3" cy="12" r="0.75" fill="currentColor" stroke="none" />
                          <path d="M6 12h7.5" />
                        </svg>
                      </button>
                    )}

                    {blobPanelMode === "symbols" && (
                      <button
                        type="button"
                        aria-label="Toggle symbols"
                        aria-pressed={outlineSymbolsOpen}
                        title="Symbols"
                        onClick={() => setOutlineSymbolsOpen((prev) => !prev)}
                        className={`inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border transition-colors ${
                          outlineSymbolsOpen
                            ? "border-link bg-surface-elevated text-text-primary"
                            : "border-border-subtle bg-surface text-text-muted hover:bg-surface-elevated hover:text-text-primary"
                        }`}
                      >
                        <svg
                          aria-hidden="true"
                          viewBox="0 0 16 16"
                          width="15"
                          height="15"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="1.4"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                        >
                          <rect x="2" y="2.5" width="12" height="11" rx="1.75" />
                          <path d="M6.25 6 4.25 8l2 2" />
                          <path d="M9.75 6 11.75 8l-2 2" />
                        </svg>
                      </button>
                    )}
                  </div>
                </header>

                {contentLoading ? (
                  <div className="p-6 text-center text-xs text-text-muted">Loading file…</div>
                ) : activeFileViewMode === "preview" && isMarkdownBlob ? (
                  <div
                    data-testid="markdown-preview-viewer"
                    className="bg-canvas px-6 py-5"
                  >
                    <MarkdownContent content={blob.content ?? ""} />
                  </div>
                ) : activeFileViewMode === "blame" && !blob.is_binary && !blob.is_svg ? (
                  <FileBlameViewer
                    org={org}
                    repo={repo}
                    blob={blob}
                    blame={blameData}
                    loading={blameLoading}
                    error={blameError}
                    wrapLines={viewOptions.wrapLines}
                    resolvedTheme={resolvedTheme}
                    onNavigate={onNavigate}
                    onRetry={() => setBlameReloadToken((n) => n + 1)}
                  />
                ) : (
                  <CodeBlobViewer
                    blob={blob}
                    rawUrl={blobRawUrl}
                    resolvedTheme={resolvedTheme}
                    highlightedSymbol={blobPanelMode === "symbols" ? selectedSymbol : null}
                    activeLine={activeBlobLine}
                    wrapLines={viewOptions.wrapLines}
                    showCodeFolding={viewOptions.showCodeFolding}
                    onSymbolClick={blobPanelMode === "symbols" ? handleSelectSymbol : undefined}
                  />
                )}
                </section>
              ) : mode === "blob" ? (
                <section
                  aria-label={`File viewer for ${currentPath}`}
                  className="min-w-0 flex-1 overflow-hidden rounded-lg border border-border-subtle bg-surface"
                >
                  <header className="flex min-h-[53px] flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface px-4 py-2.5">
                    <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs">
                      {mobileTreeToggleButton}
                    </div>
                  </header>
                  <div className="p-6 text-center text-xs text-text-muted">Loading file…</div>
                </section>
              ) : (
                <section
                  aria-label={
                    currentPath ? `File viewer for ${currentPath}` : `File viewer for ${org}/${repo}`
                  }
                  data-testid="file-viewer-empty-state"
                  className="min-w-0 flex-1 overflow-hidden rounded-lg border border-border-subtle bg-surface"
                >
                  <header className="flex min-h-[53px] flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface px-4 py-2.5">
                    <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs">
                      {mobileTreeToggleButton}
                    </div>
                  </header>
                  <div className="flex min-h-[240px] flex-col items-center justify-center gap-3 px-6 py-12 text-center">
                    <svg
                      aria-hidden="true"
                      viewBox="0 0 16 16"
                      width="24"
                      height="24"
                      fill="currentColor"
                      className="h-6 w-6 text-text-muted/70"
                    >
                      <path d="M2 1.75C2 .784 2.784 0 3.75 0h6.586c.464 0 .909.184 1.237.513l2.914 2.914c.329.328.513.773.513 1.237v9.586A1.75 1.75 0 0 1 13.25 16h-9.5A1.75 1.75 0 0 1 2 14.25Zm1.75-.25a.25.25 0 0 0-.25.25v12.5c0 .138.112.25.25.25h9.5a.25.25 0 0 0 .25-.25V6h-2.75A1.75 1.75 0 0 1 9 4.25V1.5Zm6.75.062V4.25c0 .138.112.25.25.25h2.688l-.011-.013-2.914-2.914-.013-.011Z" />
                    </svg>
                    <p className="text-sm font-medium text-text-primary">
                      Select a file from the tree to view its contents.
                    </p>
                  </div>
                </section>
              )}
              </div>

              {outlineSymbolsOpen && blobPanelMode !== null && (
                <FileOutlineSymbolsPanel
                  mode={blobPanelMode}
                  org={org}
                  repo={repo}
                  headings={markdownHeadings}
                  symbols={codeSymbols}
                  selectedSymbol={selectedSymbol}
                  references={symbolReferences}
                  activeRefIndex={activeSymbolRefIndex}
                  activeLine={activeBlobLine}
                  onSelectLine={handleSelectBlobLine}
                  onSelectSymbol={handleSelectSymbol}
                  onBackToAllSymbols={handleBackToAllSymbols}
                  onStepReference={handleStepReference}
                  onSelectReference={handleSelectReference}
                  onNavigate={onNavigate}
                  onClose={handleCloseOutlineSymbols}
                  height={sidebarHeight}
                />
              )}

              {mobileTreeOpen && (
                <div
                  data-testid="mobile-file-tree-overlay"
                  className="fixed inset-0 z-40 flex lg:hidden"
                >
                  <div
                    data-testid="mobile-file-tree-backdrop"
                    aria-hidden="true"
                    onClick={() => setMobileTreeOpen(false)}
                    className="fixed inset-0 bg-canvas/70 backdrop-blur-sm"
                  />
                  <div
                    id="mobile-file-tree-drawer"
                    role="dialog"
                    aria-modal="true"
                    aria-label="Repository files"
                    className="relative z-10 flex h-full w-80 max-w-[85vw] flex-col border-r border-border-subtle bg-surface shadow-2xl"
                  >
                    <FileTreePanel
                      key={`drawer:${fileTreeKey}`}
                      variant="drawer"
                      org={org}
                      repo={repo}
                      activeRef={displayRef}
                      currentPath={activeTreePath}
                      currentPathKind={activeTreeKind}
                      rootEntries={fileTreeRootEntries}
                      resolvedTheme={resolvedTheme}
                      onSelectFile={(nextPath) => {
                        setMobileTreeOpen(false);
                        if (mode !== "blob" || nextPath !== activeTreePath) {
                          void openBlob(nextPath);
                        }
                      }}
                      onCloseDrawer={() => setMobileTreeOpen(false)}
                      client={client}
                    />
                  </div>
                </div>
              )}
            </div>
          ) : (
            <section
              aria-label="Repository file tree"
              className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
            >
              {/* Latest Commit Bar */}
              {treeCommit && (
                <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface/80 px-4 py-2.5 text-xs">
                  <div className="flex min-w-0 flex-1 items-center gap-2">
                    <Avatar
                      kind="user"
                      src={commitAuthorAvatarUrl(
                        treeCommit.author_name,
                        treeCommit.author_email,
                        treeCommit.author_avatar_url,
                      )}
                      name={treeCommit.author_name || "Unknown author"}
                      size="xs"
                    />
                    <span className="shrink-0 font-mono font-semibold text-text-primary">
                      {treeCommit.author_name}
                    </span>
                    <span className="truncate text-text-primary">
                      <ConventionalTitle text={resolveCommitDisplayMessage(treeCommit).title} />
                    </span>
                  </div>

                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    <VerifiedBadge
                      status={treeCommit.verification_status}
                      keyFingerprint={treeCommit.key_fingerprint}
                      signerEmail={treeCommit.author_email}
                      compact
                    />
                    <CommitShaActions
                      org={org}
                      repo={repo}
                      oid={treeCommit.oid}
                      shortOid={treeCommit.short_oid}
                      onCommitClick={
                        onNavigate
                          ? () => onNavigate(buildCommitPath(org, repo, treeCommit.oid))
                          : undefined
                      }
                    />
                    {treeCommit.author_time && (
                      <span className="text-text-muted">
                        {formatRelativeTime(treeCommit.author_time)}
                      </span>
                    )}
                    <button
                      type="button"
                      onClick={() => {
                        const commitsUrl = buildCommitsPath(org, repo, displayRef);
                        if (onNavigate) {
                          onNavigate(commitsUrl);
                        } else if (typeof window !== "undefined") {
                          window.history.pushState(null, "", commitsUrl);
                        }
                      }}
                      className="cursor-pointer font-semibold text-text-primary transition-colors hover:text-link hover:underline"
                    >
                      {overview.total_commits} commit{overview.total_commits === 1 ? "" : "s"}
                    </button>
                  </div>
                </header>
              )}

              {/* File Tree Rows */}
              {contentLoading ? (
                <div className="p-6 text-center text-xs text-text-muted">
                  Loading directory…
                </div>
              ) : (
                <div className="divide-y divide-border-subtle">
                  {visibleEntries.length === 0 ? (
                    <div className="p-6 text-center text-xs text-text-muted">
                      {fileFilter
                        ? `No files matching "${fileFilter}".`
                        : "This directory is empty."}
                    </div>
                  ) : (
                    visibleEntries.map((entry) => {
                      const isDir = entry.type === "tree";
                      return (
                        <div
                          key={entry.path}
                          className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 px-4 py-2 text-xs transition-colors hover:bg-surface-elevated/40 md:grid-cols-[minmax(10rem,1.2fr)_minmax(0,2fr)_auto]"
                        >
                          <div className="flex min-w-0 items-center gap-2.5">
                            {isDir ? (
                              <svg
                                data-testid="repo-entry-icon-folder"
                                aria-hidden="true"
                                viewBox="0 0 16 16"
                                width="16"
                                height="16"
                                fill="currentColor"
                                className="h-4 w-4 shrink-0 text-text-muted"
                              >
                                <path d="M1.75 1A1.75 1.75 0 0 0 0 2.75v10.5C0 14.216.784 15 1.75 15h12.5A1.75 1.75 0 0 0 16 13.25v-8.5A1.75 1.75 0 0 0 14.25 3H7.5a.25.25 0 0 1-.2-.1l-.9-1.2C6.07 1.26 5.55 1 5 1H1.75Z" />
                              </svg>
                            ) : (
                              <svg
                                data-testid="repo-entry-icon-file"
                                aria-hidden="true"
                                viewBox="0 0 16 16"
                                width="16"
                                height="16"
                                fill="currentColor"
                                className="h-4 w-4 shrink-0 text-text-muted"
                              >
                                <path d="M2 1.75C2 .784 2.784 0 3.75 0h6.586c.464 0 .909.184 1.237.513l2.914 2.914c.329.328.513.773.513 1.237v9.586A1.75 1.75 0 0 1 13.25 16h-9.5A1.75 1.75 0 0 1 2 14.25Zm1.75-.25a.25.25 0 0 0-.25.25v12.5c0 .138.112.25.25.25h9.5a.25.25 0 0 0 .25-.25V6h-2.75A1.75 1.75 0 0 1 9 4.25V1.5Zm6.75.062V4.25c0 .138.112.25.25.25h2.688l-.011-.013-2.914-2.914-.013-.011Z" />
                              </svg>
                            )}
                            <button
                              type="button"
                              onClick={() =>
                                isDir
                                  ? void openTree(entry.path)
                                  : void openBlob(entry.path)
                              }
                              className="cursor-pointer truncate text-left font-mono text-text-primary hover:text-link hover:underline"
                            >
                              {entry.name}
                            </button>
                          </div>

                          <span className="hidden truncate text-text-muted md:inline">
                            {entry.last_commit?.subject ? (
                              <ConventionalTitle text={entry.last_commit.subject} />
                            ) : (
                              ""
                            )}
                          </span>

                          <span className="shrink-0 text-right text-text-muted">
                            {entry.last_commit?.author_time
                              ? formatRelativeTime(entry.last_commit.author_time)
                              : ""}
                          </span>
                        </div>
                      );
                    })
                  )}
                </div>
              )}
            </section>
          )}

          {/* Sanitized README.md Card (root tree view) */}
          {mode === "tree" && !currentPath && readme && (
            <section
              aria-label="README preview"
              className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
            >
              <header className="flex items-center justify-between gap-2 border-b border-border-subtle px-4 py-2.5">
                <span className="font-mono text-xs font-semibold text-text-primary">
                  {readme.path || "README.md"}
                </span>
              </header>
              <div className="p-5">
                <SafeHtmlRenderer
                  html={readme.sanitized_html}
                  fallbackText={readme.raw_markdown}
                />
              </div>
            </section>
          )}
        </div>

        {/* Right About Sidebar (root overview only; hidden in split file view #229, #231) */}
        {showRightRail && (
          <aside className="space-y-4">
          {/* About Card */}
          <section className="rounded-lg border border-border-subtle bg-surface p-4">
            <h2 className="font-display text-sm font-semibold text-text-primary">About</h2>
            <p className="mt-2 text-xs leading-relaxed text-text-muted">
              {repository.description || "No repository description provided."}
            </p>

            {safeHomepage && (
              <a
                href={safeHomepage}
                target="_blank"
                rel="noopener noreferrer"
                className="mt-2.5 block truncate text-xs font-medium text-link hover:underline"
              >
                {safeHomepage.replace(/^https:\/\//, "")}
              </a>
            )}

            {(repository.topics ?? []).length > 0 && (
              <div className="mt-3 flex flex-wrap gap-1.5">
                {repository.topics.map((topic) => (
                  <Badge key={topic} variant="core">
                    {topic}
                  </Badge>
                ))}
              </div>
            )}

            {(repository.license_spdx || overview.readme?.present) && (
              <ul className="mt-4 space-y-1.5 border-t border-border-subtle pt-3 text-xs text-text-muted">
                {repository.license_spdx && <li>{repository.license_spdx} license</li>}
                {overview.readme?.present && (
                  <li>
                    <button
                      type="button"
                      onClick={() => void openBlob(overview.readme.path || "README.md")}
                      className="cursor-pointer hover:text-link hover:underline"
                    >
                      {overview.readme.path || "README.md"}
                    </button>
                  </li>
                )}
              </ul>
            )}
          </section>

          {/* Contributors Card */}
          <section className="rounded-lg border border-border-subtle bg-surface p-4">
            <div className="flex items-center justify-between">
              <h2 className="font-display text-sm font-semibold text-text-primary">
                Contributors
              </h2>
              <span className="rounded-full bg-surface-elevated px-2 py-0.5 font-mono text-[10px] text-text-muted">
                {contributors.length}
              </span>
            </div>

            {contributors.length === 0 ? (
              <p className="mt-2 text-xs text-text-muted">No contributors indexed yet.</p>
            ) : (
              <div className="mt-3 flex flex-wrap items-center gap-2">
                {contributors.map((contributor) => (
                  <Avatar
                    key={contributor.key}
                    kind="user"
                    src={commitAuthorAvatarUrl(
                      contributor.author_name,
                      contributor.author_email,
                      contributor.author_avatar_url,
                    )}
                    name={contributor.author_name}
                    title={contributor.author_name}
                    size="md"
                  />
                ))}
              </div>
            )}
          </section>

          {/* Languages Card */}
          <section className="rounded-lg border border-border-subtle bg-surface p-4">
            <h2 className="font-display text-sm font-semibold text-text-primary">
              Languages
            </h2>

            {languages.length === 0 ? (
              <p className="mt-2 text-xs text-text-muted">No language statistics yet.</p>
            ) : (
              <div className="mt-3 space-y-3">
                <div className="flex h-2 w-full overflow-hidden rounded-full bg-surface-elevated">
                  {languages.map((lang) => (
                    <div
                      key={lang.name}
                      title={`${lang.name} ${lang.percentage.toFixed(1)}%`}
                      style={{
                        width: `${lang.percentage}%`,
                        backgroundColor: languageColor(lang.name),
                      }}
                    />
                  ))}
                </div>
                <ul className="grid grid-cols-2 gap-x-3 gap-y-1.5 text-xs">
                  {languages.map((lang) => (
                    <li key={lang.name} className="flex items-center justify-between gap-1.5">
                      <span className="inline-flex min-w-0 items-center gap-1.5 truncate text-text-primary">
                        <span
                          aria-hidden="true"
                          className="h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: languageColor(lang.name) }}
                        />
                        <span className="truncate">{lang.name}</span>
                      </span>
                      <span className="shrink-0 font-mono text-[11px] text-text-muted">
                        {lang.percentage.toFixed(1)}%
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </section>
          </aside>
        )}
      </div>

      {/* Jump to line modal (#239) */}
      {jumpToLineOpen && canJumpToLine && (
        <div
          data-testid="jump-to-line-overlay"
          className="fixed inset-0 z-50 flex items-start justify-center px-4 pt-24"
        >
          <div
            data-testid="jump-to-line-backdrop"
            aria-hidden="true"
            onClick={() => {
              setJumpToLineOpen(false);
              setJumpLineError(null);
            }}
            className="fixed inset-0 bg-canvas/70 backdrop-blur-sm"
          />
          <div
            role="dialog"
            aria-modal="true"
            aria-label="Jump to line"
            className="relative z-10 w-full max-w-md overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-2xl"
          >
            <div className="flex items-center justify-between border-b border-border-subtle px-4 py-3">
              <h2 className="font-display text-sm font-semibold text-text-primary">
                Jump to line
              </h2>
              <button
                type="button"
                aria-label="Close"
                onClick={() => {
                  setJumpToLineOpen(false);
                  setJumpLineError(null);
                }}
                className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
              >
                <svg
                  aria-hidden="true"
                  viewBox="0 0 16 16"
                  width="14"
                  height="14"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.6"
                  strokeLinecap="round"
                >
                  <path d="M4 4l8 8M12 4l-8 8" />
                </svg>
              </button>
            </div>
            <form onSubmit={handleJumpToLineSubmit} className="p-4">
              <div className="flex items-center gap-2">
                <input
                  ref={jumpLineInputRef}
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={blobLines.length}
                  aria-label="Line number"
                  value={jumpLineInput}
                  onChange={(e) => {
                    setJumpLineInput(e.target.value);
                    if (jumpLineError) setJumpLineError(null);
                  }}
                  placeholder={`1–${blobLines.length}`}
                  className="min-w-0 flex-1 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-link"
                />
                <Button size="sm" variant="secondary" type="submit">
                  Go
                </Button>
              </div>
              {jumpLineError && (
                <p role="alert" className="mt-2 text-xs text-danger-fg">
                  {jumpLineError}
                </p>
              )}
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
