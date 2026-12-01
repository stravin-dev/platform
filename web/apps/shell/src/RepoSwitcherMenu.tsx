import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import type { RepositoryItem, RepoVisibility } from "@stravin/ui";
import { encodePathSegments } from "./router";

export interface RepoSwitcherEntry {
  name: string;
  visibility: RepoVisibility;
}

export interface RepoSwitcherMenuProps {
  activeOrg: string;
  activeRepo: string;
  ownerRepos: readonly RepositoryItem[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onNavigate: (path: string) => void;
}

export function buildRepoSwitcherEntries(
  ownerRepos: readonly RepositoryItem[],
  activeRepo: string,
): RepoSwitcherEntry[] {
  const seen = new Set<string>();
  const entries: RepoSwitcherEntry[] = [];

  for (const repo of ownerRepos) {
    if (!repo.name || seen.has(repo.name)) continue;
    seen.add(repo.name);
    entries.push({
      name: repo.name,
      visibility:
        repo.visibility === "private" || repo.visibility === "internal"
          ? repo.visibility
          : "public",
    });
  }

  if (activeRepo && !seen.has(activeRepo)) {
    entries.unshift({ name: activeRepo, visibility: "public" });
  }

  return entries;
}

export function RepoVisibilityIcon({ visibility }: { visibility: RepoVisibility }) {
  if (visibility === "private") {
    return (
      <svg
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.5}
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        data-icon="repo-private"
        className="h-4 w-4 shrink-0 text-text-muted"
      >
        <rect x="3.5" y="7" width="9" height="6.5" rx="1.25" />
        <path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2" />
      </svg>
    );
  }

  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      data-icon="repo-public"
      className="h-4 w-4 shrink-0 text-text-muted"
    >
      <path d="M3 2.75A1.25 1.25 0 0 1 4.25 1.5h8.25v11.25H4.25A1.25 1.25 0 0 0 3 14V2.75Z" />
      <path d="M3 14a1.25 1.25 0 0 1 1.25-1.25h8.25V14.5H4.25A1.25 1.25 0 0 1 3 14Z" />
      <path d="M6 5h4" />
    </svg>
  );
}

export function RepoSwitcherMenu({
  activeOrg,
  activeRepo,
  ownerRepos,
  open,
  onOpenChange,
  onNavigate,
}: RepoSwitcherMenuProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState("");
  const [highlightedIndex, setHighlightedIndex] = useState(0);

  const entries = useMemo(
    () => buildRepoSwitcherEntries(ownerRepos, activeRepo),
    [ownerRepos, activeRepo],
  );

  const filteredEntries = useMemo(() => {
    const trimmed = query.trim().toLowerCase();
    if (!trimmed) return entries;
    return entries.filter((entry) => entry.name.toLowerCase().includes(trimmed));
  }, [entries, query]);

  useEffect(() => {
    if (!open) {
      setQuery("");
      return;
    }

    const activeIdx = entries.findIndex((entry) => entry.name === activeRepo);
    setHighlightedIndex(activeIdx >= 0 ? activeIdx : 0);
    searchInputRef.current?.focus();
    // Only reset search/focus when open state or activeRepo changes, not on callback identity changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, activeRepo]);

  useEffect(() => {
    if (!open) return;

    const onPointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        onOpenChange(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        onOpenChange(false);
      }
    };

    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open, onOpenChange]);

  useEffect(() => {
    if (query.trim().length > 0) {
      setHighlightedIndex(0);
    } else if (filteredEntries.length > 0 && highlightedIndex >= filteredEntries.length) {
      setHighlightedIndex(0);
    }
  }, [query, filteredEntries.length, highlightedIndex]);

  const handleBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    const nextTarget = event.relatedTarget as Node | null;
    if (open && nextTarget && !event.currentTarget.contains(nextTarget)) {
      onOpenChange(false);
    }
  };

  const selectRepo = (repoName: string) => {
    onOpenChange(false);
    onNavigate(`/${encodePathSegments(activeOrg)}/${encodeURIComponent(repoName)}`);
  };

  const handleMenuKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape") {
      event.preventDefault();
      onOpenChange(false);
      return;
    }

    if (filteredEntries.length === 0) return;

    if (event.key === "ArrowDown") {
      event.preventDefault();
      setHighlightedIndex((prev) => (prev + 1) % filteredEntries.length);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setHighlightedIndex(
        (prev) => (prev - 1 + filteredEntries.length) % filteredEntries.length,
      );
    } else if (event.key === "Enter") {
      const target = filteredEntries[highlightedIndex];
      if (target) {
        event.preventDefault();
        selectRepo(target.name);
      }
    }
  };

  return (
    <div
      ref={containerRef}
      className="relative hidden sm:block"
      onBlur={handleBlur}
    >
      <button
        type="button"
        aria-label="Switch repository"
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => onOpenChange(!open)}
        className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-2.5 py-1 font-mono text-xs font-semibold text-text-primary transition-colors hover:border-link/60 hover:bg-surface-elevated"
      >
        <span className="max-w-44 truncate">{activeRepo}</span>
        <span aria-hidden="true" className="text-[10px] text-text-muted">
          ▾
        </span>
      </button>

      {open && (
        <div
          role="menu"
          aria-label="Switch repository"
          onKeyDown={handleMenuKeyDown}
          className="absolute left-0 top-full z-40 mt-1.5 w-72 rounded-lg border border-border-subtle bg-surface p-3 shadow-2xl"
        >
          <div className="mb-2 text-xs font-semibold text-text-primary">
            Switch repository
          </div>

          <div className="relative mb-2">
            <svg
              viewBox="0 0 16 16"
              fill="none"
              stroke="currentColor"
              strokeWidth={1.5}
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden="true"
              className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-text-muted"
            >
              <circle cx="7" cy="7" r="4.5" />
              <path d="m10.5 10.5 3 3" />
            </svg>
            <input
              ref={searchInputRef}
              type="search"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder="Search repositories"
              aria-label="Search repositories"
              className="w-full rounded-md border border-border-subtle bg-canvas py-1.5 pl-8 pr-2.5 text-xs text-text-primary outline-none placeholder:text-text-muted/70 focus:border-link focus:ring-1 focus:ring-link"
            />
          </div>

          {filteredEntries.length === 0 ? (
            <div className="px-2 py-3 text-center text-xs text-text-muted">
              No matching repositories
            </div>
          ) : (
            <div className="max-h-72 overflow-y-auto space-y-0.5">
              {filteredEntries.map((entry, idx) => {
                const isActive = entry.name === activeRepo;
                const isHighlighted = idx === highlightedIndex;
                return (
                  <button
                    key={entry.name}
                    type="button"
                    role="menuitemradio"
                    aria-checked={isActive}
                    onMouseEnter={() => setHighlightedIndex(idx)}
                    onClick={() => selectRepo(entry.name)}
                    className={`flex w-full cursor-pointer items-center gap-2 rounded-md border-l-2 px-2 py-2 text-left text-xs transition-colors hover:bg-surface-elevated ${
                      isHighlighted
                        ? "border-l-link bg-surface-elevated"
                        : "border-l-transparent"
                    } ${isActive ? "font-semibold text-link" : "text-text-primary"}`}
                  >
                    <span
                      aria-hidden="true"
                      className="inline-flex h-4 w-4 shrink-0 items-center justify-center"
                    >
                      {isActive && (
                        <svg
                          viewBox="0 0 16 16"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth={1.75}
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          data-icon="check"
                          className="h-3.5 w-3.5 text-link"
                        >
                          <path d="M3.25 8.5 6.5 11.75 12.75 4.5" />
                        </svg>
                      )}
                    </span>
                    <RepoVisibilityIcon visibility={entry.visibility} />
                    <span className="min-w-0 flex-1 truncate font-mono">
                      {entry.name}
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
