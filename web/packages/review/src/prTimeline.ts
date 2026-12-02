import {
  defaultAvatarUrl,
  isSafeAvatarSrc,
  type InlineComment,
  type PullRequest,
  type ReviewItem,
  type VerifiedCommit,
} from "@stravin/ui";

const SAFE_USERNAME_SLUG_RE = /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/;
const NOREPLY_EMAIL_SUFFIX = "@users.noreply.stravin.local";

const UTC_DATE_FORMATTER = new Intl.DateTimeFormat("en-US", {
  month: "short",
  day: "numeric",
  year: "numeric",
  timeZone: "UTC",
});

export function parseTimestampMs(iso?: string): number {
  if (!iso) return Number.NEGATIVE_INFINITY;
  const parsed = Date.parse(iso);
  return Number.isNaN(parsed) ? Number.NEGATIVE_INFINITY : parsed;
}

export function formatRelativeTime(iso?: string): string {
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

export function resolveDisplayUsername(
  username?: string | null,
  fallbackId?: string | null,
  defaultLabel = "Unknown author",
): string {
  const resolved = (username ?? "").trim();
  if (resolved) return resolved;
  const fallback = (fallbackId ?? "").trim();
  if (fallback) return fallback;
  return defaultLabel;
}

export function userAvatarUrl(username?: string | null): string | undefined {
  const trimmed = (username ?? "").trim();
  if (SAFE_USERNAME_SLUG_RE.test(trimmed)) {
    return defaultAvatarUrl("user", trimmed);
  }
  return undefined;
}

export function commitAuthorAvatarUrl(
  authorName?: string | null,
  authorEmail?: string | null,
  authorAvatarUrl?: string | null,
): string | undefined {
  const safeExplicit = isSafeAvatarSrc(authorAvatarUrl);
  if (safeExplicit) {
    return safeExplicit;
  }

  const fromName = userAvatarUrl(authorName);
  if (fromName) {
    return fromName;
  }

  const trimmedEmail = (authorEmail ?? "").trim();
  if (trimmedEmail.toLowerCase().endsWith(NOREPLY_EMAIL_SUFFIX)) {
    const localPart = trimmedEmail.slice(0, -NOREPLY_EMAIL_SUFFIX.length);
    return userAvatarUrl(localPart);
  }

  return undefined;
}

export interface CommitDateGroup {
  key: string;
  label: string;
  sortKey: number;
  commits: VerifiedCommit[];
}

export function commitTimestamp(commit: VerifiedCommit): string {
  return commit.author_time || commit.committer_time || "";
}

function getDateBucket(iso?: string): { key: string; label: string; sortKey: number } {
  const ms = parseTimestampMs(iso);
  if (!Number.isFinite(ms)) {
    return {
      key: "undated",
      label: "Commits (undated)",
      sortKey: Number.NEGATIVE_INFINITY,
    };
  }
  const date = new Date(ms);
  const year = date.getUTCFullYear();
  const month = date.getUTCMonth();
  const day = date.getUTCDate();
  const key = `${year}-${String(month + 1).padStart(2, "0")}-${String(day).padStart(2, "0")}`;
  return {
    key,
    label: `Commits on ${UTC_DATE_FORMATTER.format(date)}`,
    sortKey: Date.UTC(year, month, day),
  };
}

export function groupCommitsByDate(commits: VerifiedCommit[]): CommitDateGroup[] {
  const byDay = new Map<string, CommitDateGroup>();

  for (const commit of commits) {
    const bucket = getDateBucket(commitTimestamp(commit));
    const existing = byDay.get(bucket.key);
    if (existing) {
      existing.commits.push(commit);
    } else {
      byDay.set(bucket.key, {
        ...bucket,
        commits: [commit],
      });
    }
  }

  const groups = Array.from(byDay.values());
  groups.sort((a, b) => {
    if (b.sortKey !== a.sortKey) return b.sortKey - a.sortKey;
    return a.key.localeCompare(b.key);
  });

  for (const group of groups) {
    group.commits.sort((a, b) => {
      const diff = parseTimestampMs(commitTimestamp(b)) - parseTimestampMs(commitTimestamp(a));
      if (diff !== 0) return diff;
      return a.oid.localeCompare(b.oid);
    });
  }

  return groups;
}

export type OverviewActivityItem =
  | {
      kind: "commit";
      id: string;
      timestamp: string;
      timestampMs: number;
      commit: VerifiedCommit;
    }
  | {
      kind: "review";
      id: string;
      timestamp: string;
      timestampMs: number;
      review: ReviewItem;
    }
  | {
      kind: "comment";
      id: string;
      timestamp: string;
      timestampMs: number;
      comment: InlineComment;
    }
  | {
      kind: "thread";
      id: string;
      timestamp: string;
      timestampMs: number;
      threadId: string;
      comments: InlineComment[];
    }
  | {
      kind: "state";
      id: string;
      timestamp: string;
      timestampMs: number;
      event: "opened" | "merged" | "closed" | "reopened";
      actor: string;
    };

const ACTIVITY_KIND_PRIORITY: Record<OverviewActivityItem["kind"], number> = {
  state: 5,
  review: 4,
  comment: 3,
  thread: 2,
  commit: 1,
};

export interface BuildOverviewActivityInput {
  pr: PullRequest;
  commits: VerifiedCommit[];
  reviews: ReviewItem[];
  threads: Map<string, InlineComment[]>;
  conversationComments?: InlineComment[];
}

export function buildOverviewActivity({
  pr,
  commits,
  reviews,
  threads,
  conversationComments = [],
}: BuildOverviewActivityInput): OverviewActivityItem[] {
  const items: OverviewActivityItem[] = [];

  const prAuthor = resolveDisplayUsername(pr.author_username, pr.author_id);

  if (pr.created_at) {
    items.push({
      kind: "state",
      id: "state:opened",
      timestamp: pr.created_at,
      timestampMs: parseTimestampMs(pr.created_at),
      event: "opened",
      actor: prAuthor,
    });
  }

  if ((pr.state === "MERGED" || pr.state === "CLOSED") && pr.updated_at) {
    const event = pr.state === "MERGED" ? "merged" : "closed";
    items.push({
      kind: "state",
      id: `state:${event}`,
      timestamp: pr.updated_at,
      timestampMs: parseTimestampMs(pr.updated_at),
      event,
      actor: prAuthor,
    });
  }

  for (const commit of commits) {
    const ts = commitTimestamp(commit);
    items.push({
      kind: "commit",
      id: `commit:${commit.oid}`,
      timestamp: ts,
      timestampMs: parseTimestampMs(ts),
      commit,
    });
  }

  for (const review of reviews) {
    items.push({
      kind: "review",
      id: `review:${review.id}`,
      timestamp: review.created_at,
      timestampMs: parseTimestampMs(review.created_at),
      review,
    });
  }

  for (const comment of conversationComments) {
    items.push({
      kind: "comment",
      id: `comment:${comment.id}`,
      timestamp: comment.created_at,
      timestampMs: parseTimestampMs(comment.created_at),
      comment,
    });
  }

  for (const [threadId, threadComments] of threads.entries()) {
    if (threadComments.length === 0) continue;
    const chronological = [...threadComments].sort((a, b) => {
      const diff = parseTimestampMs(a.created_at) - parseTimestampMs(b.created_at);
      if (diff !== 0) return diff;
      return a.id.localeCompare(b.id);
    });
    const latest = chronological[chronological.length - 1]!;
    items.push({
      kind: "thread",
      id: `thread:${threadId}`,
      timestamp: latest.created_at,
      timestampMs: parseTimestampMs(latest.created_at),
      threadId,
      comments: chronological,
    });
  }

  items.sort((a, b) => {
    if (b.timestampMs !== a.timestampMs) {
      return b.timestampMs - a.timestampMs;
    }
    const kindDiff = ACTIVITY_KIND_PRIORITY[b.kind] - ACTIVITY_KIND_PRIORITY[a.kind];
    if (kindDiff !== 0) return kindDiff;
    return a.id.localeCompare(b.id);
  });

  return items;
}
