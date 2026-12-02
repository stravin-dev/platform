import { useEffect, useMemo, useRef, useState } from "react";
import {
  Avatar,
  type InlineComment,
  type ReviewItem,
} from "@stravin/ui";
import {
  resolveDisplayUsername,
  userAvatarUrl,
  type OverviewActivityItem,
} from "./prTimeline";

export type PRActivityQuickFilter = "all" | "unresolved" | "mine";
export type PRActivitySortOrder = "newest" | "oldest";

export interface PRActivityFilterState {
  quickFilter: PRActivityQuickFilter;
  showResolved: boolean;
  showOutdated: boolean;
  showHidden: boolean;
  showBotComments: boolean;
  authorFilter: string | null;
  sortOrder: PRActivitySortOrder;
}

export interface PRActivityCurrentUser {
  userId?: string;
  username?: string;
}

export interface PRActivityAuthorOption {
  key: string;
  username: string;
  avatarUrl?: string;
}

export const DEFAULT_PR_ACTIVITY_FILTER_STATE: PRActivityFilterState = {
  quickFilter: "all",
  showResolved: true,
  showOutdated: true,
  showHidden: true,
  showBotComments: true,
  authorFilter: null,
  sortOrder: "newest",
};

const KNOWN_BOT_NAMES_RE =
  /^(dependabot|renovate|codecov|snyk|mergify|copilot|claude|codex|kiro|stravin-bot|stravin-ai)(?:[._-]|\[bot\]|$)/i;
const BOT_OR_AGENT_TOKEN_RE = /(?:^|[-_.])(bot|agent)(?:$|[-_.])/i;
const BOT_PRINCIPAL_TYPES = new Set(["bot", "agent", "ai", "app"]);
const BOT_PRINCIPAL_ID_PREFIXES = ["bot_", "agent_", "ai_"];

const ACTIVITY_KIND_PRIORITY: Record<OverviewActivityItem["kind"], number> = {
  state: 5,
  review: 4,
  comment: 3,
  thread: 2,
  commit: 1,
};

interface OptionalAuthorMeta {
  principal_type?: string;
  author_type?: string;
  reviewer_type?: string;
  is_bot?: boolean;
  hidden?: boolean;
  is_hidden?: boolean;
  minimized?: boolean;
}

function readOptionalMeta(record: unknown): OptionalAuthorMeta {
  return (record ?? {}) as OptionalAuthorMeta;
}

export function isBotOrAIAuthor(
  username?: string | null,
  principalId?: string | null,
  principalType?: string | null,
): boolean {
  const normalizedType = (principalType ?? "").trim().toLowerCase();
  if (normalizedType && BOT_PRINCIPAL_TYPES.has(normalizedType)) {
    return true;
  }

  const normalizedId = (principalId ?? "").trim().toLowerCase();
  if (
    normalizedId &&
    BOT_PRINCIPAL_ID_PREFIXES.some((prefix) => normalizedId.startsWith(prefix))
  ) {
    return true;
  }

  const normalizedName = (username ?? "").trim().toLowerCase();
  if (!normalizedName) return false;
  if (normalizedName.endsWith("[bot]")) return true;
  if (KNOWN_BOT_NAMES_RE.test(normalizedName)) return true;
  return BOT_OR_AGENT_TOKEN_RE.test(normalizedName);
}

function isCommentByBot(comment: InlineComment): boolean {
  const meta = readOptionalMeta(comment);
  if (meta.is_bot) return true;
  return isBotOrAIAuthor(
    comment.author_username,
    comment.author_id,
    meta.principal_type ?? meta.author_type,
  );
}

function isReviewByBot(review: ReviewItem): boolean {
  const meta = readOptionalMeta(review);
  if (meta.is_bot) return true;
  return isBotOrAIAuthor(
    review.reviewer_username,
    review.reviewer_id,
    meta.principal_type ?? meta.reviewer_type,
  );
}

function isHiddenRecord(record: unknown): boolean {
  const meta = readOptionalMeta(record);
  return Boolean(meta.hidden || meta.is_hidden || meta.minimized);
}

function isItemResolved(item: OverviewActivityItem): boolean {
  if (item.kind === "comment") return Boolean(item.comment.resolved);
  if (item.kind === "thread") return Boolean(item.comments[0]?.resolved);
  return false;
}

function isItemOutdated(item: OverviewActivityItem): boolean {
  if (item.kind === "comment") return Boolean(item.comment.outdated);
  if (item.kind === "thread") return item.comments.some((c) => Boolean(c.outdated));
  return false;
}

function isItemHidden(item: OverviewActivityItem): boolean {
  if (item.kind === "comment") return isHiddenRecord(item.comment);
  if (item.kind === "thread") return item.comments.some((c) => isHiddenRecord(c));
  if (item.kind === "review") return isHiddenRecord(item.review);
  return false;
}

function isItemByBot(item: OverviewActivityItem): boolean {
  if (item.kind === "comment") return isCommentByBot(item.comment);
  if (item.kind === "review") return isReviewByBot(item.review);
  if (item.kind === "thread") {
    const first = item.comments[0];
    return Boolean(first && isCommentByBot(first));
  }
  return false;
}

function matchesUser(
  authorId: string | undefined,
  authorUsername: string | undefined,
  user: PRActivityCurrentUser,
): boolean {
  const targetId = user.userId?.trim().toLowerCase();
  const targetName = user.username?.trim().toLowerCase();
  if (!targetId && !targetName) return false;
  if (targetId && authorId?.trim().toLowerCase() === targetId) return true;
  if (targetName && authorUsername?.trim().toLowerCase() === targetName) return true;
  return false;
}

function isItemAuthoredByCurrentUser(
  item: OverviewActivityItem,
  user?: PRActivityCurrentUser | null,
): boolean {
  if (!user) return false;
  if (item.kind === "review") {
    return matchesUser(item.review.reviewer_id, item.review.reviewer_username, user);
  }
  if (item.kind === "comment") {
    return matchesUser(item.comment.author_id, item.comment.author_username, user);
  }
  if (item.kind === "thread") {
    return item.comments.some((c) => matchesUser(c.author_id, c.author_username, user));
  }
  return false;
}

function matchesAuthorFilter(item: OverviewActivityItem, authorFilter: string): boolean {
  const target = authorFilter.trim().toLowerCase();
  if (!target) return true;
  if (item.kind === "comment") {
    const name = resolveDisplayUsername(
      item.comment.author_username,
      item.comment.author_id,
      "Author",
    );
    return name.toLowerCase() === target;
  }
  if (item.kind === "review") {
    const name = resolveDisplayUsername(
      item.review.reviewer_username,
      item.review.reviewer_id,
      "Reviewer",
    );
    return name.toLowerCase() === target;
  }
  if (item.kind === "thread") {
    return item.comments.some((c) => {
      const name = resolveDisplayUsername(c.author_username, c.author_id, "Author");
      return name.toLowerCase() === target;
    });
  }
  return false;
}

export function hasActiveFunnelFilters(filters: PRActivityFilterState): boolean {
  return (
    !filters.showResolved ||
    !filters.showOutdated ||
    !filters.showHidden ||
    !filters.showBotComments ||
    filters.authorFilter !== null
  );
}

export function hasActiveActivityFilters(filters: PRActivityFilterState): boolean {
  return filters.quickFilter !== "all" || hasActiveFunnelFilters(filters);
}

export function countUnresolvedActivityItems(
  items: readonly OverviewActivityItem[],
): number {
  let count = 0;
  for (const item of items) {
    if (
      (item.kind === "comment" || item.kind === "thread") &&
      !isItemResolved(item)
    ) {
      count += 1;
    }
  }
  return count;
}

export function extractActivityCommentAuthors(
  items: readonly OverviewActivityItem[],
): PRActivityAuthorOption[] {
  const byKey = new Map<string, PRActivityAuthorOption>();

  const register = (username?: string | null, fallbackId?: string | null) => {
    const resolved = resolveDisplayUsername(username, fallbackId, "");
    if (!resolved) return;
    const key = resolved.toLowerCase();
    if (!byKey.has(key)) {
      byKey.set(key, {
        key,
        username: resolved,
        avatarUrl: userAvatarUrl(resolved),
      });
    }
  };

  for (const item of items) {
    if (item.kind === "comment") {
      register(item.comment.author_username, item.comment.author_id);
    } else if (item.kind === "review") {
      register(item.review.reviewer_username, item.review.reviewer_id);
    } else if (item.kind === "thread") {
      for (const comment of item.comments) {
        register(comment.author_username, comment.author_id);
      }
    }
  }

  return Array.from(byKey.values()).sort((a, b) =>
    a.username.localeCompare(b.username, undefined, { sensitivity: "base" }),
  );
}

export function filterAndSortOverviewActivity(
  items: readonly OverviewActivityItem[],
  filters: PRActivityFilterState,
  currentUser?: PRActivityCurrentUser | null,
): OverviewActivityItem[] {
  const filtered = items.filter((item) => {
    if (filters.quickFilter === "unresolved") {
      if ((item.kind !== "comment" && item.kind !== "thread") || isItemResolved(item)) {
        return false;
      }
    } else if (filters.quickFilter === "mine") {
      if (!isItemAuthoredByCurrentUser(item, currentUser)) {
        return false;
      }
    }

    if (!filters.showResolved && isItemResolved(item)) return false;
    if (!filters.showOutdated && isItemOutdated(item)) return false;
    if (!filters.showHidden && isItemHidden(item)) return false;
    if (!filters.showBotComments && isItemByBot(item)) return false;
    if (filters.authorFilter && !matchesAuthorFilter(item, filters.authorFilter)) {
      return false;
    }

    return true;
  });

  const sorted = [...filtered];
  sorted.sort((a, b) => {
    if (a.timestampMs !== b.timestampMs) {
      return filters.sortOrder === "oldest"
        ? a.timestampMs - b.timestampMs
        : b.timestampMs - a.timestampMs;
    }
    const kindDiff = ACTIVITY_KIND_PRIORITY[b.kind] - ACTIVITY_KIND_PRIORITY[a.kind];
    if (kindDiff !== 0) return kindDiff;
    return a.id.localeCompare(b.id);
  });

  return sorted;
}

function CheckIcon({ visible }: { visible: boolean }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={`h-3.5 w-3.5 shrink-0 ${visible ? "opacity-100" : "opacity-0"}`}
    >
      <path d="M3.25 8.5 6.5 11.75 12.75 4.5" />
    </svg>
  );
}

function FilterLinesIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
      strokeLinecap="round"
      className="h-4 w-4"
    >
      <path d="M2.5 4h11" />
      <path d="M4.75 8h6.5" />
      <path d="M7 12h2" />
    </svg>
  );
}

function SortIcon({ direction }: { direction: "desc" | "asc" }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
      strokeLinecap="round"
      strokeLinejoin="round"
      className="h-4 w-4 shrink-0"
    >
      <path d="M2.5 4h6" />
      <path d="M2.5 8h4.5" />
      <path d="M2.5 12h3" />
      {direction === "desc" ? (
        <>
          <path d="M11.5 3.5v9" />
          <path d="M9 10l2.5 2.5L14 10" />
        </>
      ) : (
        <>
          <path d="M11.5 12.5v-9" />
          <path d="M9 6l2.5-2.5L14 6" />
        </>
      )}
    </svg>
  );
}

export interface PRActivityFiltersProps {
  items: readonly OverviewActivityItem[];
  filters: PRActivityFilterState;
  onChange: (next: PRActivityFilterState) => void;
}

type OpenMenu = "filter" | "sort" | null;

export function PRActivityFilters({
  items,
  filters,
  onChange,
}: PRActivityFiltersProps) {
  const [openMenu, setOpenMenu] = useState<OpenMenu>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const filterTriggerRef = useRef<HTMLButtonElement | null>(null);
  const sortTriggerRef = useRef<HTMLButtonElement | null>(null);

  const unresolvedCount = useMemo(
    () => countUnresolvedActivityItems(items),
    [items],
  );
  const authors = useMemo(() => extractActivityCommentAuthors(items), [items]);
  const funnelActive = hasActiveFunnelFilters(filters);

  useEffect(() => {
    if (!openMenu) return;

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        const trigger =
          openMenu === "filter" ? filterTriggerRef.current : sortTriggerRef.current;
        setOpenMenu(null);
        trigger?.focus();
      }
    };

    const onPointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpenMenu(null);
      }
    };

    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("mousedown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("mousedown", onPointerDown);
    };
  }, [openMenu]);

  const setQuickFilter = (quickFilter: PRActivityQuickFilter) => {
    onChange({ ...filters, quickFilter });
  };

  const toggleFunnelFlag = (
    key: "showResolved" | "showOutdated" | "showHidden" | "showBotComments",
  ) => {
    onChange({ ...filters, [key]: !filters[key] });
  };

  const toggleAuthor = (username: string) => {
    const isSame =
      filters.authorFilter !== null &&
      filters.authorFilter.toLowerCase() === username.toLowerCase();
    onChange({
      ...filters,
      authorFilter: isSame ? null : username,
    });
  };

  const selectSortOrder = (sortOrder: PRActivitySortOrder) => {
    onChange({ ...filters, sortOrder });
    setOpenMenu(null);
    sortTriggerRef.current?.focus();
  };

  const segmentClass = (active: boolean) =>
    `inline-flex h-full cursor-pointer items-center gap-1.5 rounded px-2.5 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link ${
      active
        ? "bg-surface-elevated font-semibold text-text-primary shadow-xs"
        : "font-medium text-text-muted hover:text-text-primary"
    }`;

  return (
    <div
      ref={containerRef}
      data-testid="pr-activity-filters"
      className="flex flex-wrap items-center gap-2"
    >
      <div
        role="group"
        aria-label="Quick activity filters"
        className="inline-flex h-8 items-center rounded-md border border-border-subtle bg-canvas p-0.5"
      >
        <button
          type="button"
          aria-pressed={filters.quickFilter === "all"}
          onClick={() => setQuickFilter("all")}
          className={segmentClass(filters.quickFilter === "all")}
        >
          All
        </button>

        {filters.quickFilter === "mine" && (
          <span aria-hidden="true" className="mx-0.5 h-3.5 w-px bg-border-subtle" />
        )}

        <button
          type="button"
          aria-pressed={filters.quickFilter === "unresolved"}
          onClick={() => setQuickFilter("unresolved")}
          className={segmentClass(filters.quickFilter === "unresolved")}
        >
          <span>Unresolved</span>
          {unresolvedCount > 0 && (
            <span
              data-testid="unresolved-count-badge"
              className="inline-flex min-w-4 items-center justify-center rounded-full bg-surface-elevated px-1.5 py-0.5 font-mono text-[11px] font-medium leading-none text-text-primary"
            >
              {unresolvedCount}
            </span>
          )}
        </button>

        {filters.quickFilter === "all" && (
          <span aria-hidden="true" className="mx-0.5 h-3.5 w-px bg-border-subtle" />
        )}

        <button
          type="button"
          aria-pressed={filters.quickFilter === "mine"}
          onClick={() => setQuickFilter("mine")}
          className={segmentClass(filters.quickFilter === "mine")}
        >
          Mine
        </button>
      </div>

      <span aria-hidden="true" className="h-4 w-px bg-border-subtle" />

      <div className="relative">
        <button
          ref={filterTriggerRef}
          type="button"
          aria-label="Filter comments"
          aria-haspopup="menu"
          aria-expanded={openMenu === "filter"}
          onClick={() => setOpenMenu((prev) => (prev === "filter" ? null : "filter"))}
          className={`relative inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link ${
            funnelActive || openMenu === "filter"
              ? "border-link/60 bg-surface-elevated text-text-primary"
              : "border-border-subtle bg-surface text-text-muted hover:bg-surface-elevated hover:text-text-primary"
          }`}
        >
          <FilterLinesIcon />
          {funnelActive && (
            <span
              data-testid="activity-filter-active-indicator"
              aria-hidden="true"
              className="absolute -right-0.5 -top-0.5 h-2 w-2 rounded-full bg-link ring-2 ring-surface"
            />
          )}
        </button>

        {openMenu === "filter" && (
          <div
            role="menu"
            aria-label="Filter comments"
            className="absolute right-0 z-30 mt-1.5 w-64 rounded-lg border border-border-subtle bg-surface py-1.5 shadow-lg"
          >
            <button
              type="button"
              role="menuitemcheckbox"
              aria-checked={filters.showResolved}
              onClick={() => toggleFunnelFlag("showResolved")}
              className="flex w-full cursor-pointer items-center gap-2.5 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
            >
              <CheckIcon visible={filters.showResolved} />
              <span>Show resolved comments</span>
            </button>

            <button
              type="button"
              role="menuitemcheckbox"
              aria-checked={filters.showOutdated}
              onClick={() => toggleFunnelFlag("showOutdated")}
              className="flex w-full cursor-pointer items-center gap-2.5 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
            >
              <CheckIcon visible={filters.showOutdated} />
              <span>Show outdated comments</span>
            </button>

            <button
              type="button"
              role="menuitemcheckbox"
              aria-checked={filters.showHidden}
              onClick={() => toggleFunnelFlag("showHidden")}
              className="flex w-full cursor-pointer items-center gap-2.5 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
            >
              <CheckIcon visible={filters.showHidden} />
              <span>Show hidden comments</span>
            </button>

            <button
              type="button"
              role="menuitemcheckbox"
              aria-checked={filters.showBotComments}
              onClick={() => toggleFunnelFlag("showBotComments")}
              className="flex w-full cursor-pointer items-center gap-2.5 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
            >
              <CheckIcon visible={filters.showBotComments} />
              <span>Show AI and bot comments</span>
            </button>

            <div className="my-1.5 border-t border-border-subtle" />

            <div className="px-3 py-1 text-[11px] font-semibold text-text-muted">
              Filter comments by author
            </div>

            {authors.length === 0 ? (
              <div className="px-3 py-1.5 text-xs text-text-muted">
                No comment authors yet
              </div>
            ) : (
              <div className="max-h-52 overflow-y-auto">
                {authors.map((author) => {
                  const selected =
                    filters.authorFilter !== null &&
                    filters.authorFilter.toLowerCase() === author.key;
                  return (
                    <button
                      key={author.key}
                      type="button"
                      role="menuitemcheckbox"
                      aria-label={author.username}
                      aria-checked={selected}
                      onClick={() => toggleAuthor(author.username)}
                      className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                    >
                      <CheckIcon visible={selected} />
                      <Avatar
                        kind="user"
                        src={author.avatarUrl}
                        name={author.username}
                        size="xs"
                      />
                      <span className="truncate font-mono">{author.username}</span>
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </div>

      <div className="relative">
        <button
          ref={sortTriggerRef}
          type="button"
          aria-label="Sort activity"
          aria-haspopup="menu"
          aria-expanded={openMenu === "sort"}
          onClick={() => setOpenMenu((prev) => (prev === "sort" ? null : "sort"))}
          className={`inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link ${
            openMenu === "sort"
              ? "border-link/60 bg-surface-elevated text-text-primary"
              : "border-border-subtle bg-surface text-text-muted hover:bg-surface-elevated hover:text-text-primary"
          }`}
        >
          <SortIcon direction={filters.sortOrder === "oldest" ? "asc" : "desc"} />
        </button>

        {openMenu === "sort" && (
          <div
            role="menu"
            aria-label="Sort activity"
            className="absolute right-0 z-30 mt-1.5 w-48 rounded-lg border border-border-subtle bg-surface py-1.5 shadow-lg"
          >
            <button
              type="button"
              role="menuitemradio"
              aria-checked={filters.sortOrder === "newest"}
              onClick={() => selectSortOrder("newest")}
              className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
            >
              <CheckIcon visible={filters.sortOrder === "newest"} />
              <SortIcon direction="desc" />
              <span>Newest first</span>
            </button>

            <button
              type="button"
              role="menuitemradio"
              aria-checked={filters.sortOrder === "oldest"}
              onClick={() => selectSortOrder("oldest")}
              className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
            >
              <CheckIcon visible={filters.sortOrder === "oldest"} />
              <SortIcon direction="asc" />
              <span>Oldest first</span>
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
