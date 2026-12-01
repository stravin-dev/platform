import { useEffect, useMemo, useRef, useState } from "react";
import {
  Avatar,
  Button,
  ConventionalTitle,
  MergeCommitIcon,
  buildCodePath,
  isMergeCommit,
  type ReviewItem,
  type SessionUser,
  type VerifiedCommit,
} from "@stravin/ui";
import {
  commitAuthorAvatarUrl,
  commitTimestamp,
  formatRelativeTime,
  parseTimestampMs,
} from "./prTimeline";
import type { DiffFileDescriptor } from "./diff/registry";

export type PRDiffScope =
  | { kind: "all" }
  | { kind: "commit"; oid: string }
  | { kind: "range"; startOid: string; endOid: string; commitOids: string[] };

export function splitRepoSlug(repoId: string): { org: string; repo: string } | null {
  const segments = repoId.split("/").filter(Boolean);
  if (segments.length < 2) return null;
  return {
    org: segments.slice(0, -1).join("/"),
    repo: segments[segments.length - 1]!,
  };
}

export function buildPRCommitDiffUrl(repoId: string, prKey: string, sha: string): string {
  const parsed = splitRepoSlug(repoId);
  if (!parsed) {
    return `#pr-commit-${encodeURIComponent(sha)}`;
  }
  const orgUrl = parsed.org
    .split("/")
    .filter(Boolean)
    .map(encodeURIComponent)
    .join("/");
  const repoUrl = encodeURIComponent(parsed.repo);
  const base = parsed.org.includes("/")
    ? `/${orgUrl}/${repoUrl}/-/pulls`
    : `/${orgUrl}/${repoUrl}/pulls`;
  return `${base}/${encodeURIComponent(prKey)}/commits/${encodeURIComponent(sha)}`;
}

/**
 * Resolves the exclusive base OID for a range whose oldest included commit is `startOid`.
 * `commits` is ordered newest-first (matching the PR commits API).
 */
export function resolveRangeBaseOid(
  commits: readonly VerifiedCommit[],
  startOid: string,
  prBaseOid: string,
): string {
  const startIdx = commits.findIndex((c) => c.oid === startOid);
  if (startIdx >= 0) {
    const startCommit = commits[startIdx]!;
    const firstParent = startCommit.parent_oids?.[0]?.trim();
    if (firstParent) {
      return firstParent;
    }
    const olderCommit = commits[startIdx + 1];
    if (olderCommit?.oid) {
      return olderCommit.oid;
    }
  }
  return prBaseOid;
}

export function findCommitsSinceLastReview(
  commits: readonly VerifiedCommit[],
  reviews: readonly ReviewItem[],
  session: SessionUser,
): { hasPriorReview: boolean; commitOids: string[] } {
  const uid = session.user_id?.trim().toLowerCase();
  const uname = session.username?.trim().toLowerCase();
  if (!uid && !uname) {
    return { hasPriorReview: false, commitOids: [] };
  }

  let latestReviewMs = Number.NEGATIVE_INFINITY;
  let hasPriorReview = false;

  for (const rev of reviews) {
    const matchesId = Boolean(uid && rev.reviewer_id?.trim().toLowerCase() === uid);
    const matchesUser = Boolean(uname && rev.reviewer_username?.trim().toLowerCase() === uname);
    if (!matchesId && !matchesUser) continue;
    hasPriorReview = true;
    const ms = parseTimestampMs(rev.created_at);
    if (ms > latestReviewMs) {
      latestReviewMs = ms;
    }
  }

  if (!hasPriorReview || !Number.isFinite(latestReviewMs)) {
    return { hasPriorReview, commitOids: [] };
  }

  const newer = commits
    .filter((c) => {
      const ts = parseTimestampMs(commitTimestamp(c));
      return Number.isFinite(ts) && ts > latestReviewMs;
    })
    .map((c) => c.oid);

  return { hasPriorReview: true, commitOids: newer };
}

function scopeToSelectedIndices(
  scope: PRDiffScope,
  commits: readonly VerifiedCommit[],
): [number, number] | null {
  if (scope.kind === "all" || commits.length === 0) return null;
  if (scope.kind === "commit") {
    const idx = commits.findIndex((c) => c.oid === scope.oid);
    return idx >= 0 ? [idx, idx] : null;
  }
  const indices = scope.commitOids
    .map((oid) => commits.findIndex((c) => c.oid === oid))
    .filter((i) => i >= 0);
  if (indices.length === 0) return null;
  return [Math.min(...indices), Math.max(...indices)];
}

function indicesToScope(
  range: [number, number] | null,
  commits: readonly VerifiedCommit[],
): PRDiffScope {
  if (!range || commits.length === 0) {
    return { kind: "all" };
  }
  const [minIdx, maxIdx] = range;
  if (minIdx === maxIdx) {
    const commit = commits[minIdx];
    return commit ? { kind: "commit", oid: commit.oid } : { kind: "all" };
  }
  const slice = commits.slice(minIdx, maxIdx + 1);
  if (slice.length === 0) return { kind: "all" };
  const newest = slice[0]!;
  const oldest = slice[slice.length - 1]!;
  return {
    kind: "range",
    startOid: oldest.oid,
    endOid: newest.oid,
    commitOids: slice.map((c) => c.oid),
  };
}

export interface CommitScopeSelectorProps {
  commits: readonly VerifiedCommit[];
  reviews: readonly ReviewItem[];
  session: SessionUser;
  scope: PRDiffScope;
  onApplyScope: (scope: PRDiffScope) => void;
}

export function CommitScopeSelector({
  commits,
  reviews,
  session,
  scope,
  onApplyScope,
}: CommitScopeSelectorProps) {
  const [open, setOpen] = useState(false);
  const [draftRange, setDraftRange] = useState<[number, number] | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);

  const sinceReview = useMemo(
    () => findCommitsSinceLastReview(commits, reviews, session),
    [commits, reviews, session],
  );

  const openPicker = () => {
    setDraftRange(scopeToSelectedIndices(scope, commits));
    setOpen(true);
  };

  const closePicker = () => {
    setOpen(false);
  };

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };
    const onPointerDown = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("mousedown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("mousedown", onPointerDown);
    };
  }, [open]);

  const toggleCommitIndex = (idx: number) => {
    setDraftRange((prev) => {
      if (!prev) {
        return [idx, idx];
      }
      const [minIdx, maxIdx] = prev;
      if (idx >= minIdx && idx <= maxIdx) {
        if (minIdx === maxIdx) {
          return null;
        }
        if (idx === minIdx) {
          return [minIdx + 1, maxIdx];
        }
        if (idx === maxIdx) {
          return [minIdx, maxIdx - 1];
        }
        return [idx, idx];
      }
      return [Math.min(minIdx, idx), Math.max(maxIdx, idx)];
    });
  };

  const selectSinceLastReview = () => {
    if (!sinceReview.hasPriorReview || sinceReview.commitOids.length === 0) return;
    const indices = sinceReview.commitOids
      .map((oid) => commits.findIndex((c) => c.oid === oid))
      .filter((i) => i >= 0);
    if (indices.length === 0) return;
    setDraftRange([Math.min(...indices), Math.max(...indices)]);
  };

  const handleSave = () => {
    onApplyScope(indicesToScope(draftRange, commits));
    setOpen(false);
  };

  const buttonLabel =
    scope.kind === "all"
      ? "All commits"
      : scope.kind === "commit"
        ? `Commit ${scope.oid.slice(0, 7)}`
        : `${scope.commitOids.length} commits`;

  const draftIsAll = draftRange === null;
  const sinceReviewDisabled = !sinceReview.hasPriorReview || sinceReview.commitOids.length === 0;
  const sinceReviewSubtitle = !sinceReview.hasPriorReview
    ? "No previous review found"
    : sinceReview.commitOids.length === 0
      ? "No changes since your last review"
      : `${sinceReview.commitOids.length} ${sinceReview.commitOids.length === 1 ? "commit" : "commits"} since your last review`;

  return (
    <div ref={containerRef} className="relative inline-block">
      <button
        type="button"
        data-testid="commit-scope-trigger"
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => (open ? closePicker() : openPicker())}
        className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border-subtle bg-surface px-2.5 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link"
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
          className="shrink-0 text-text-muted"
        >
          <rect x="6" y="3" width="7" height="10" rx="1.25" />
          <path d="M3.5 4.5v7" />
          <path d="M1.5 6v4" />
        </svg>
        <span>{buttonLabel}</span>
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="12"
          height="12"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.75"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="shrink-0 text-text-muted"
        >
          <path d="m4.5 6.5 3.5 3.5 3.5-3.5" />
        </svg>
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Select commits to view"
          data-testid="commit-scope-dialog"
          className="absolute left-0 z-30 mt-2 w-[360px] max-w-[calc(100vw-2rem)] overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-xl"
        >
          <div className="flex items-center justify-between border-b border-border-subtle px-4 py-3">
            <h3 className="text-sm font-semibold text-text-primary">Select commits to view</h3>
            <button
              type="button"
              aria-label="Close"
              title="Close"
              onClick={closePicker}
              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
            >
              <svg
                aria-hidden="true"
                viewBox="0 0 16 16"
                width="14"
                height="14"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.75"
                strokeLinecap="round"
              >
                <path d="M4 4l8 8M12 4l-8 8" />
              </svg>
            </button>
          </div>

          <div className="border-b border-border-subtle py-1.5">
            <button
              type="button"
              onClick={() => setDraftRange(null)}
              className="flex w-full cursor-pointer items-start gap-2.5 px-4 py-2 text-left transition-colors hover:bg-surface-elevated/60"
            >
              <span className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center text-text-primary">
                {draftIsAll && (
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
                  >
                    <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
                  </svg>
                )}
              </span>
              <span className="min-w-0">
                <span className="block text-sm font-semibold text-text-primary">All commits</span>
                <span className="block text-xs text-text-muted">
                  {commits.length} {commits.length === 1 ? "commit" : "commits"}
                </span>
              </span>
            </button>

            <button
              type="button"
              disabled={sinceReviewDisabled}
              onClick={selectSinceLastReview}
              className={`flex w-full items-start gap-2.5 px-4 py-2 text-left transition-colors ${
                sinceReviewDisabled
                  ? "cursor-not-allowed opacity-50"
                  : "cursor-pointer hover:bg-surface-elevated/60"
              }`}
            >
              <span className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center" />
              <span className="min-w-0">
                <span className="block text-sm font-semibold text-text-primary">
                  Changes since your last review
                </span>
                <span className="block text-xs text-text-muted">{sinceReviewSubtitle}</span>
              </span>
            </button>
          </div>

          <div className="border-b border-border-subtle px-4 py-2">
            <p className="text-xs font-semibold text-text-muted">Select a range of commits</p>
          </div>

          <div className="max-h-64 overflow-y-auto divide-y divide-border-subtle">
            {commits.length === 0 ? (
              <p className="px-4 py-3 text-xs text-text-muted">No commits in this pull request.</p>
            ) : (
              commits.map((c, idx) => {
                const shortOid = c.short_oid || c.oid.slice(0, 7);
                const ts = commitTimestamp(c);
                const checked =
                  draftRange !== null && idx >= draftRange[0] && idx <= draftRange[1];
                const mergeCommit = isMergeCommit(c);
                return (
                  <label
                    key={c.oid}
                    data-merge-commit={mergeCommit ? "true" : undefined}
                    className={`flex cursor-pointer items-start justify-between gap-3 px-4 py-2.5 hover:bg-surface-elevated/50 ${
                      mergeCommit
                        ? "opacity-65 transition-[background-color,opacity] hover:opacity-90"
                        : "transition-colors"
                    }`}
                  >
                    <span className="flex min-w-0 flex-1 items-start gap-2.5">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleCommitIndex(idx)}
                        className="mt-1 h-4 w-4 shrink-0 cursor-pointer accent-strata-teal"
                      />
                      <span className="min-w-0">
                        <span className="block line-clamp-2 text-xs font-semibold text-text-primary">
                          {mergeCommit && <MergeCommitIcon size={13} className="mr-1" />}
                          <ConventionalTitle text={c.subject || shortOid} />
                        </span>
                        <span className="mt-0.5 block text-[11px] text-text-muted">
                          {c.author_name || "Unknown author"} committed{" "}
                          {ts ? (
                            <time dateTime={ts} title={ts}>
                              {formatRelativeTime(ts)}
                            </time>
                          ) : (
                            "recently"
                          )}
                        </span>
                      </span>
                    </span>
                    <span className="shrink-0 font-mono text-xs text-text-muted">{shortOid}</span>
                  </label>
                );
              })
            )}
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-border-subtle bg-canvas/50 px-4 py-2.5">
            <Button size="sm" variant="secondary" onClick={closePicker}>
              Cancel
            </Button>
            <Button size="sm" variant="primary" onClick={handleSave}>
              Save
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}

export interface CommitContextBannerProps {
  repoId: string;
  scope: PRDiffScope;
  commits: readonly VerifiedCommit[];
  files: readonly DiffFileDescriptor[];
  onSelectCommit: (oid: string) => void;
  onShowAllChanges: () => void;
}

export function CommitContextBanner({
  repoId,
  scope,
  commits,
  files,
  onSelectCommit,
  onShowAllChanges,
}: CommitContextBannerProps) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        clearTimeout(timerRef.current);
      }
    };
  }, []);

  const totals = useMemo(() => {
    let additions = 0;
    let deletions = 0;
    for (const f of files) {
      additions += f.additions ?? 0;
      deletions += f.deletions ?? 0;
    }
    return { additions, deletions };
  }, [files]);

  if (scope.kind === "all") {
    return null;
  }

  if (scope.kind === "range") {
    return (
      <section
        data-testid="commit-range-banner"
        className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
      >
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div className="min-w-0 space-y-0.5">
            <p className="text-sm font-semibold text-text-primary">
              Showing changes from {scope.commitOids.length}{" "}
              {scope.commitOids.length === 1 ? "commit" : "commits"}
            </p>
            <p className="font-mono text-xs text-text-muted">
              {scope.startOid.slice(0, 7)}..{scope.endOid.slice(0, 7)}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <span className="font-mono text-xs font-medium">
              <span className="text-glacier-mint">+{totals.additions}</span>{" "}
              <span className="text-rivet-terracotta">-{totals.deletions}</span>
            </span>
            <Button size="sm" variant="secondary" onClick={onShowAllChanges}>
              Show all changes
            </Button>
          </div>
        </div>
      </section>
    );
  }

  const commitIdx = commits.findIndex((c) => c.oid === scope.oid);
  const commit = commitIdx >= 0 ? commits[commitIdx] : undefined;
  const shortOid = commit?.short_oid || scope.oid.slice(0, 7);
  const ts = commit ? commitTimestamp(commit) : "";
  const authorName = commit?.author_name || "Unknown author";

  // `commits` is newest-first: Prev steps to older (index + 1), Next steps to newer (index - 1).
  const prevCommit = commitIdx >= 0 && commitIdx + 1 < commits.length ? commits[commitIdx + 1] : undefined;
  const nextCommit = commitIdx > 0 ? commits[commitIdx - 1] : undefined;

  const parsedRepo = splitRepoSlug(repoId);
  const browseFilesHref = parsedRepo
    ? buildCodePath(parsedRepo.org, parsedRepo.repo, "tree", scope.oid)
    : `#tree-${encodeURIComponent(scope.oid)}`;

  const handleCopySha = async () => {
    try {
      await navigator.clipboard?.writeText(scope.oid);
      setCopied(true);
      if (timerRef.current !== null) {
        clearTimeout(timerRef.current);
      }
      timerRef.current = setTimeout(() => {
        setCopied(false);
        timerRef.current = null;
      }, 1500);
    } catch {
      setCopied(false);
    }
  };

  return (
    <section
      data-testid="single-commit-banner"
      className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
    >
      <div className="space-y-3 px-4 py-3">
        <div className="space-y-1">
          <h3 className="text-sm font-semibold text-text-primary">
            <ConventionalTitle text={commit?.subject || `Commit ${shortOid}`} />
          </h3>
          {commit?.body && (
            <p className="whitespace-pre-wrap text-xs text-text-muted">{commit.body}</p>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="inline-flex overflow-hidden rounded-md border border-border-subtle bg-canvas">
            <button
              type="button"
              disabled={!prevCommit}
              onClick={() => prevCommit && onSelectCommit(prevCommit.oid)}
              className={`inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium transition-colors ${
                prevCommit
                  ? "cursor-pointer text-text-primary hover:bg-surface-elevated"
                  : "cursor-not-allowed text-text-muted opacity-50"
              }`}
            >
              <span aria-hidden="true">&lsaquo;</span>
              <span>Prev</span>
            </button>
            <button
              type="button"
              disabled={!nextCommit}
              onClick={() => nextCommit && onSelectCommit(nextCommit.oid)}
              className={`inline-flex items-center gap-1 border-l border-border-subtle px-2.5 py-1 text-xs font-medium transition-colors ${
                nextCommit
                  ? "cursor-pointer text-text-primary hover:bg-surface-elevated"
                  : "cursor-not-allowed text-text-muted opacity-50"
              }`}
            >
              <span>Next</span>
              <span aria-hidden="true">&rsaquo;</span>
            </button>
          </div>

          <a
            href={browseFilesHref}
            className="inline-flex items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-2.5 py-1 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated"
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
              className="text-text-muted"
            >
              <path d="M5.5 4.5 2 8l3.5 3.5" />
              <path d="M10.5 4.5 14 8l-3.5 3.5" />
            </svg>
            <span>Browse files</span>
          </a>
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle bg-canvas/40 px-4 py-2 text-xs text-text-muted">
        <div className="flex min-w-0 items-center gap-2">
          <Avatar
            kind="user"
            src={commitAuthorAvatarUrl(
              commit?.author_name,
              commit?.author_email,
              commit?.author_avatar_url,
            )}
            name={authorName}
            size="xs"
          />
          <span className="truncate">
            <span className="font-semibold text-text-primary">{authorName}</span> committed{" "}
            {ts ? (
              <time dateTime={ts} title={ts}>
                {formatRelativeTime(ts)}
              </time>
            ) : (
              "recently"
            )}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-3">
          <span className="font-mono font-medium">
            <span className="text-glacier-mint">+{totals.additions}</span>{" "}
            <span className="text-rivet-terracotta">-{totals.deletions}</span>
          </span>
          <span className="inline-flex items-center gap-1.5 font-mono">
            <span>commit</span>
            <span className="text-text-primary">{shortOid}</span>
            <button
              type="button"
              onClick={() => void handleCopySha()}
              aria-label="Copy full commit SHA"
              title={copied ? "Copied" : "Copy full commit SHA"}
              data-copied={copied ? "true" : undefined}
              className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
            >
              {copied ? (
                <svg
                  aria-hidden="true"
                  viewBox="0 0 16 16"
                  width="13"
                  height="13"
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
                  width="13"
                  height="13"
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
          </span>
        </div>
      </div>
    </section>
  );
}
