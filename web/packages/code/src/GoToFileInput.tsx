import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type RefObject,
} from "react";
import type { StravinApiClient, TreeEntryWithCommit } from "@stravin/ui";

const MAX_RENDERED_MATCHES = 50;
const MAX_DIR_FETCHES_PER_QUERY = 60;
const DIR_FETCH_CONCURRENCY = 4;

export function normalizeGoToFileQuery(raw: string): string {
  return raw.trim().replace(/^\/+/, "").toLowerCase();
}

export function shouldTraverseDirForPrefix(dirPath: string, normalizedQuery: string): boolean {
  const dir = dirPath.replace(/^\/+|\/+$/g, "").toLowerCase();
  if (!dir || !normalizedQuery) return false;
  return dir.startsWith(normalizedQuery) || normalizedQuery.startsWith(`${dir}/`);
}

export function filterFilesByPrefix(
  files: readonly string[],
  rawQuery: string,
  limit = MAX_RENDERED_MATCHES,
): string[] {
  const q = normalizeGoToFileQuery(rawQuery);
  if (!q) return [];
  const unique = new Set<string>();
  for (const file of files) {
    const clean = file.replace(/^\/+/, "");
    if (clean && clean.toLowerCase().startsWith(q)) {
      unique.add(clean);
    }
  }
  return Array.from(unique)
    .sort((a, b) => a.localeCompare(b))
    .slice(0, limit);
}

export interface GoToFileInputProps {
  org: string;
  repo: string;
  activeRef: string;
  rootEntries: TreeEntryWithCommit[];
  currentFilePath?: string;
  client: StravinApiClient;
  inputRef: RefObject<HTMLInputElement | null>;
  onSelectFile: (filePath: string) => void;
  onFocusInput?: () => void;
}

export function GoToFileInput({
  org,
  repo,
  activeRef,
  rootEntries,
  currentFilePath,
  client,
  inputRef,
  onSelectFile,
  onFocusInput,
}: GoToFileInputProps) {
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [loadingDirs, setLoadingDirs] = useState(false);
  const [cacheVersion, setCacheVersion] = useState(0);

  const containerRef = useRef<HTMLDivElement>(null);
  const cacheKey = `${org}/${repo}@${activeRef}`;
  const dirCacheRef = useRef<{ key: string; entries: Map<string, TreeEntryWithCommit[]> }>({
    key: cacheKey,
    entries: new Map(),
  });
  const listboxId = useId();

  // Keep per-repo/ref directory cache in sync with rootEntries
  if (dirCacheRef.current.key !== cacheKey) {
    dirCacheRef.current = { key: cacheKey, entries: new Map() };
  }
  dirCacheRef.current.entries.set("", rootEntries);

  useEffect(() => {
    setQuery("");
    setOpen(false);
    setActiveIndex(0);
    setLoadingDirs(false);
    setCacheVersion((v) => v + 1);
  }, [cacheKey]);

  const normalizedQuery = normalizeGoToFileQuery(query);
  const isDropdownOpen = open && normalizedQuery.length > 0;

  // Prefix-guided BFS over unloaded directories matching the typed prefix
  useEffect(() => {
    if (!isDropdownOpen) {
      setLoadingDirs(false);
      return;
    }

    let cancelled = false;
    const cache = dirCacheRef.current.entries;

    const collectPendingDirs = (): string[] => {
      const pending: string[] = [];
      const seen = new Set<string>();
      for (const entries of cache.values()) {
        for (const entry of entries) {
          if (entry.type !== "tree") continue;
          const cleanDir = entry.path.replace(/^\/+|\/+$/g, "");
          if (!cleanDir || cache.has(cleanDir) || seen.has(cleanDir)) continue;
          if (shouldTraverseDirForPrefix(cleanDir, normalizedQuery)) {
            seen.add(cleanDir);
            pending.push(cleanDir);
          }
        }
      }
      return pending;
    };

    const run = async () => {
      let fetchedCount = 0;
      let pending = collectPendingDirs();
      if (pending.length === 0) {
        setLoadingDirs(false);
        return;
      }

      setLoadingDirs(true);
      try {
        while (!cancelled && pending.length > 0 && fetchedCount < MAX_DIR_FETCHES_PER_QUERY) {
          const remaining = MAX_DIR_FETCHES_PER_QUERY - fetchedCount;
          const batch = pending.slice(0, Math.min(DIR_FETCH_CONCURRENCY, remaining));
          fetchedCount += batch.length;

          await Promise.all(
            batch.map(async (dirPath) => {
              try {
                const res = await client.getRepoTree(org, repo, activeRef || undefined, dirPath);
                if (!cancelled && dirCacheRef.current.key === cacheKey) {
                  cache.set(dirPath, res.entries ?? []);
                }
              } catch {
                // Mark empty for this query pass without poisoning future retries
                if (!cancelled && dirCacheRef.current.key === cacheKey && !cache.has(dirPath)) {
                  cache.set(dirPath, []);
                }
              }
            }),
          );

          if (!cancelled) {
            setCacheVersion((v) => v + 1);
            pending = collectPendingDirs();
          }
        }
      } finally {
        if (!cancelled) {
          setLoadingDirs(false);
        }
      }
    };

    void run();
    return () => {
      cancelled = true;
    };
  }, [isDropdownOpen, normalizedQuery, client, org, repo, activeRef, cacheKey, rootEntries]);

  const knownFiles = useMemo(() => {
    const files: string[] = [];
    for (const entries of dirCacheRef.current.entries.values()) {
      for (const entry of entries) {
        if (entry.type === "blob") {
          files.push(entry.path);
        }
      }
    }
    if (currentFilePath) {
      files.push(currentFilePath);
    }
    return files;
    // cacheVersion triggers recomputation when dirCacheRef updates
  }, [rootEntries, currentFilePath, cacheVersion]);

  const matches = useMemo(
    () => filterFilesByPrefix(knownFiles, query, MAX_RENDERED_MATCHES),
    [knownFiles, query],
  );

  useEffect(() => {
    setActiveIndex(0);
  }, [normalizedQuery]);

  useEffect(() => {
    if (matches.length > 0 && activeIndex >= matches.length) {
      setActiveIndex(0);
    }
  }, [matches.length, activeIndex]);

  // Dismiss dropdown on outside click
  useEffect(() => {
    if (!isDropdownOpen) return;
    const onMouseDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (containerRef.current && !containerRef.current.contains(target)) {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onMouseDown);
    return () => document.removeEventListener("mousedown", onMouseDown);
  }, [isDropdownOpen]);

  const handleSelect = useCallback(
    (filePath: string) => {
      setOpen(false);
      setQuery("");
      setActiveIndex(0);
      inputRef.current?.blur();
      onSelectFile(filePath);
    },
    [inputRef, onSelectFile],
  );

  const handleKeyDown = useCallback(
    (e: ReactKeyboardEvent<HTMLInputElement>) => {
      if (e.key === "ArrowDown") {
        if (matches.length === 0) return;
        e.preventDefault();
        setOpen(true);
        setActiveIndex((prev) => (prev + 1) % matches.length);
      } else if (e.key === "ArrowUp") {
        if (matches.length === 0) return;
        e.preventDefault();
        setOpen(true);
        setActiveIndex((prev) => (prev - 1 + matches.length) % matches.length);
      } else if (e.key === "Enter") {
        if (!isDropdownOpen || matches.length === 0) return;
        const target = matches[activeIndex] ?? matches[0];
        if (!target) return;
        e.preventDefault();
        handleSelect(target);
      } else if (e.key === "Escape") {
        e.preventDefault();
        setOpen(false);
        setQuery("");
        inputRef.current?.blur();
      }
    },
    [matches, isDropdownOpen, activeIndex, handleSelect, inputRef],
  );

  const activeOptionId =
    isDropdownOpen && matches[activeIndex] ? `${listboxId}-opt-${activeIndex}` : undefined;
  const matchLen = normalizedQuery.length;

  return (
    <div ref={containerRef} data-testid="go-to-file-container" className="relative">
      <div className="flex h-8 w-full items-center gap-1.5 rounded-md border border-border-subtle bg-surface px-2.5 text-xs transition-colors focus-within:border-link hover:border-link">
        <svg
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          strokeWidth={1.5}
          aria-hidden="true"
          className="h-3.5 w-3.5 shrink-0 text-text-muted"
        >
          <circle cx="7" cy="7" r="4.5" />
          <path d="m10.5 10.5 3 3" strokeLinecap="round" />
        </svg>
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-label="Go to file"
          aria-autocomplete="list"
          aria-expanded={isDropdownOpen}
          aria-controls={listboxId}
          aria-activedescendant={activeOptionId}
          placeholder="Go to file"
          value={query}
          onFocus={() => {
            onFocusInput?.();
            if (normalizeGoToFileQuery(query).length > 0) {
              setOpen(true);
            }
          }}
          onChange={(e) => {
            const next = e.target.value;
            setQuery(next);
            setOpen(normalizeGoToFileQuery(next).length > 0);
          }}
          onKeyDown={handleKeyDown}
          className="min-w-0 flex-1 bg-transparent font-mono text-xs text-text-primary outline-none placeholder:font-sans placeholder:text-text-muted"
        />
        {query.length > 0 ? (
          <button
            type="button"
            aria-label="Clear Go to file"
            onClick={() => {
              setQuery("");
              setOpen(false);
              setActiveIndex(0);
              inputRef.current?.focus();
            }}
            className="inline-flex h-4 w-4 shrink-0 cursor-pointer items-center justify-center rounded-full text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
          >
            <svg
              aria-hidden="true"
              viewBox="0 0 16 16"
              width="12"
              height="12"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.75"
              strokeLinecap="round"
            >
              <path d="M4.5 4.5l7 7M11.5 4.5l-7 7" />
            </svg>
          </button>
        ) : (
          <kbd className="inline-flex h-4 shrink-0 items-center justify-center rounded border border-border-subtle bg-canvas px-1 font-mono text-[10px] leading-none text-text-muted">
            T
          </kbd>
        )}
      </div>

      {isDropdownOpen && (
        <div
          id={listboxId}
          role="listbox"
          aria-label="Matching files"
          data-testid="go-to-file-dropdown"
          className="absolute left-0 top-full z-40 mt-1.5 max-h-80 w-[min(36rem,calc(100vw-2rem))] min-w-full overflow-y-auto rounded-lg border border-border-subtle bg-surface p-1.5 shadow-2xl"
        >
          {matches.length === 0 ? (
            <div className="px-2.5 py-2 text-xs text-text-muted">
              {loadingDirs ? "Searching files…" : "No matching files"}
            </div>
          ) : (
            <div className="space-y-0.5">
              {matches.map((filePath, idx) => {
                const isActive = idx === activeIndex;
                return (
                  <button
                    key={filePath}
                    id={`${listboxId}-opt-${idx}`}
                    type="button"
                    role="option"
                    aria-selected={isActive}
                    onMouseEnter={() => setActiveIndex(idx)}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => handleSelect(filePath)}
                    className={`flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-left transition-colors ${
                      isActive
                        ? "bg-surface-elevated ring-1 ring-inset ring-link/70"
                        : "hover:bg-surface-elevated/60"
                    }`}
                  >
                    <svg
                      aria-hidden="true"
                      viewBox="0 0 16 16"
                      width="15"
                      height="15"
                      fill="currentColor"
                      className="h-3.5 w-3.5 shrink-0 text-text-muted"
                    >
                      <path d="M2 1.75C2 .784 2.784 0 3.75 0h6.586c.464 0 .909.184 1.237.513l2.914 2.914c.329.328.513.773.513 1.237v9.586A1.75 1.75 0 0 1 13.25 16h-9.5A1.75 1.75 0 0 1 2 14.25Zm1.75-.25a.25.25 0 0 0-.25.25v12.5c0 .138.112.25.25.25h9.5a.25.25 0 0 0 .25-.25V6h-2.75A1.75 1.75 0 0 1 9 4.25V1.5Zm6.75.062V4.25c0 .138.112.25.25.25h2.688l-.011-.013-2.914-2.914-.013-.011Z" />
                    </svg>
                    <span className="min-w-0 truncate font-mono text-xs text-text-muted">
                      <strong className="font-semibold text-text-primary">
                        {filePath.slice(0, matchLen)}
                      </strong>
                      {filePath.slice(matchLen)}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
