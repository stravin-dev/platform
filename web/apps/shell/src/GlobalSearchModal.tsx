import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";

export interface GlobalSearchModalProps {
  open: boolean;
  onClose: () => void;
  onSubmitSearch: (query: string, type?: string) => void;
  activeOrg?: string | null;
  activeRepo?: string | null;
  initialQuery?: string;
}

interface SearchHelperItem {
  id: string;
  token: string;
  displayKey: string;
  displayValue?: string;
  description: string;
  kind: "scope" | "qualifier";
  replacePrefix?: RegExp;
}

const QUALIFIER_HELPERS: readonly Omit<SearchHelperItem, "id" | "kind">[] = [
  {
    token: "repo:",
    displayKey: "repo:",
    displayValue: "owner/name",
    description: "Filter by repository",
  },
  {
    token: "org:",
    displayKey: "org:",
    displayValue: "organization",
    description: "Filter by organization",
  },
  {
    token: "lang:",
    displayKey: "lang:",
    displayValue: "go",
    description: "Filter by language",
  },
  {
    token: "path:",
    displayKey: "path:",
    displayValue: "internal/web",
    description: "Filter by file path",
  },
  {
    token: "branch:",
    displayKey: "branch:",
    displayValue: "main",
    description: "Filter by branch or ref",
  },
  {
    token: "type:",
    displayKey: "type:",
    displayValue: "code|prs|actions|repos|commits|orgs|users",
    description: "Filter by result category",
  },
  {
    token: "state:",
    displayKey: "state:",
    displayValue: "open|merged|closed|draft",
    description: "Filter pull requests by state",
  },
  {
    token: "status:",
    displayKey: "status:",
    displayValue: "passed|failed|running|queued",
    description: "Filter Actions runs by status",
  },
];

function extractInlineType(query: string): string | undefined {
  const match = /(?:^|\s)type:([a-zA-Z_-]+)/i.exec(query);
  if (!match?.[1]) return undefined;
  const raw = match[1].toLowerCase();
  if (raw === "code") return "code";
  if (raw === "prs" || raw === "pr" || raw === "pull_requests" || raw === "pulls") return "prs";
  if (raw === "actions" || raw === "runs" || raw === "workflows") return "actions";
  if (raw === "repos" || raw === "repo" || raw === "repositories") return "repos";
  if (raw === "commits" || raw === "commit") return "commits";
  if (raw === "orgs" || raw === "org" || raw === "organizations") return "orgs";
  if (raw === "users" || raw === "user") return "users";
  return undefined;
}

function applyHelperToken(current: string, item: SearchHelperItem): string {
  const trimmed = current.trim();
  if (item.kind === "scope") {
    const stripped = trimmed
      .replace(/(?:^|\s)(?:repo|org):\S+/gi, "")
      .replace(/\s+/g, " ")
      .trim();
    return stripped ? `${item.token} ${stripped}` : `${item.token} `;
  }
  if (!trimmed) {
    return item.token;
  }
  return `${trimmed} ${item.token}`;
}

export function GlobalSearchModal({
  open,
  onClose,
  onSubmitSearch,
  activeOrg,
  activeRepo,
  initialQuery = "",
}: GlobalSearchModalProps) {
  const [query, setQuery] = useState(initialQuery);
  const [activeIndex, setActiveIndex] = useState<number>(-1);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) return;
    setQuery(initialQuery);
    setActiveIndex(-1);
    const id = window.requestAnimationFrame(() => {
      inputRef.current?.focus();
    });
    return () => window.cancelAnimationFrame(id);
  }, [initialQuery, open]);

  const items = useMemo<SearchHelperItem[]>(() => {
    const list: SearchHelperItem[] = [];
    if (activeOrg && activeRepo) {
      const fullName = `${activeOrg}/${activeRepo}`;
      list.push({
        id: `scope-repo-${fullName}`,
        token: `repo:${fullName}`,
        displayKey: "repo:",
        displayValue: fullName,
        description: "Search in this repository",
        kind: "scope",
      });
    }
    if (activeOrg) {
      list.push({
        id: `scope-org-${activeOrg}`,
        token: `org:${activeOrg}`,
        displayKey: "org:",
        displayValue: activeOrg,
        description: "Search in this organization",
        kind: "scope",
      });
    }
    for (const helper of QUALIFIER_HELPERS) {
      list.push({
        id: `qual-${helper.token}`,
        ...helper,
        kind: "qualifier",
      });
    }
    return list;
  }, [activeOrg, activeRepo]);

  const scopeItems = useMemo(() => items.filter((item) => item.kind === "scope"), [items]);
  const qualifierItems = useMemo(
    () => items.filter((item) => item.kind === "qualifier"),
    [items],
  );

  if (!open) {
    return null;
  }

  const submitQuery = (raw: string) => {
    const trimmed = raw.trim();
    if (!trimmed) return;
    const inlineType = extractInlineType(trimmed);
    onClose();
    onSubmitSearch(trimmed, inlineType);
  };

  const handleFormSubmit = (event: FormEvent) => {
    event.preventDefault();
    if (activeIndex >= 0 && activeIndex < items.length) {
      const selected = items[activeIndex];
      if (selected) {
        const next = applyHelperToken(query, selected);
        setQuery(next);
        setActiveIndex(-1);
        inputRef.current?.focus();
        return;
      }
    }
    submitQuery(query);
  };

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLInputElement>) => {
    if (event.key === "Escape") {
      event.preventDefault();
      onClose();
      return;
    }
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setActiveIndex((prev) => (prev + 1 >= items.length ? 0 : prev + 1));
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex((prev) => (prev <= 0 ? items.length - 1 : prev - 1));
      return;
    }
  };

  const handleSelectItem = (item: SearchHelperItem) => {
    const next = applyHelperToken(query, item);
    setQuery(next);
    setActiveIndex(-1);
    inputRef.current?.focus();
  };

  const renderRow = (item: SearchHelperItem, idx: number) => {
    const isActive = idx === activeIndex;
    return (
      <button
        key={item.id}
        type="button"
        role="option"
        aria-selected={isActive}
        onMouseEnter={() => setActiveIndex(idx)}
        onClick={() => handleSelectItem(item)}
        className={`flex w-full cursor-pointer items-center justify-between gap-3 rounded-md px-3 py-2 text-left text-xs transition-colors ${
          isActive
            ? "bg-surface-elevated text-text-primary"
            : "text-text-primary hover:bg-surface-elevated/70"
        }`}
      >
        <span className="flex min-w-0 items-center gap-2.5 font-mono">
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
          <span className="truncate">
            <span className="text-text-muted">{item.displayKey}</span>
            {item.displayValue && (
              <span
                className={
                  item.kind === "scope" ? "font-medium text-link" : "text-text-primary"
                }
              >
                {item.displayValue}
              </span>
            )}
          </span>
        </span>
        <span className="shrink-0 text-[11px] text-text-muted">{item.description}</span>
      </button>
    );
  };

  return (
    <div
      data-testid="global-search-backdrop"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
      className="fixed inset-0 z-50 flex items-start justify-center bg-canvas/70 px-3 pt-2.5 backdrop-blur-[1px]"
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Global search"
        className="w-full max-w-3xl overflow-hidden rounded-xl border border-border-subtle bg-surface shadow-2xl"
      >
        <form onSubmit={handleFormSubmit} className="border-b border-border-subtle p-2.5">
          <div className="flex items-center gap-2 rounded-lg border border-accent-fg/70 bg-canvas px-3 py-1.5 ring-1 ring-accent-fg/40">
            <svg
              viewBox="0 0 16 16"
              fill="none"
              stroke="currentColor"
              strokeWidth={1.5}
              aria-hidden="true"
              className="h-4 w-4 shrink-0 text-text-muted"
            >
              <circle cx="7" cy="7" r="4.5" />
              <path d="m10.5 10.5 3 3" strokeLinecap="round" />
            </svg>
            <input
              ref={inputRef}
              type="text"
              role="combobox"
              aria-expanded={true}
              aria-controls="global-search-helpers"
              aria-label="Search Stravin"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setActiveIndex(-1);
              }}
              onKeyDown={handleKeyDown}
              placeholder="Search code, pull requests, actions, repositories, commits, orgs, users…"
              className="min-w-0 flex-1 bg-transparent font-mono text-sm text-text-primary outline-none placeholder:font-sans placeholder:text-text-muted"
            />
            {query.length > 0 && (
              <button
                type="button"
                aria-label="Clear search query"
                onClick={() => {
                  setQuery("");
                  setActiveIndex(-1);
                  inputRef.current?.focus();
                }}
                className="inline-flex h-5 w-5 shrink-0 cursor-pointer items-center justify-center rounded-full bg-surface-elevated text-xs text-text-muted transition-colors hover:text-text-primary"
              >
                ×
              </button>
            )}
          </div>
        </form>

        <div
          id="global-search-helpers"
          role="listbox"
          aria-label="Search scopes and filters"
          className="max-h-[65vh] overflow-y-auto p-2"
        >
          {scopeItems.length > 0 && (
            <div className="mb-2 space-y-0.5 border-b border-border-subtle pb-2">
              {scopeItems.map((item, idx) => renderRow(item, idx))}
            </div>
          )}

          <div className="space-y-0.5">
            <div className="px-3 py-1 text-[11px] font-semibold text-text-muted">
              Filter helpers
            </div>
            {qualifierItems.map((item, idx) => renderRow(item, scopeItems.length + idx))}
          </div>
        </div>
      </div>
    </div>
  );
}
