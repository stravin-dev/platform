import type { MouseEvent as ReactMouseEvent } from "react";
import { CopyButton } from "./CopyButton";
import { buildCodePath, buildCommitPath, splitRepoSlug } from "./refUrl";

export interface CommitShaActionsProps {
  /** Full commit SHA (40- or 64-char hex). */
  oid: string;
  /** Optional pre-computed short SHA; defaults to `oid.slice(0, 7)`. */
  shortOid?: string;
  /** Optional repository slug (`"org/repo"` or nested `"org/suborg/repo"`). */
  repoId?: string;
  /** Optional org path when caller already has separate `org` and `repo` props. */
  org?: string;
  /** Optional repo name when caller already has separate `org` and `repo` props. */
  repo?: string;
  /**
   * Explicit URL for the short-SHA link.
   * Pass `null` to render a non-interactive pill segment even when `repoId`/`org`+`repo` are provided.
   * When omitted (`undefined`), derives `/commit/{oid}` if `repoId` or `org`+`repo` is valid.
   */
  commitHref?: string | null;
  /** Optional click handler for SPA navigation or button-only commit selection. */
  onCommitClick?: (e: ReactMouseEvent<HTMLAnchorElement | HTMLButtonElement>) => void;
  /** Explicit URL for the `<>` browse-repository-at-commit link. */
  browseHref?: string;
  /** When true (and `repoId` or `org`+`repo` is valid), renders the `<>` browse-tree link. */
  showBrowse?: boolean;
  /** Optional click handler for SPA navigation on the `<>` browse-tree link. */
  onBrowseClick?: (e: ReactMouseEvent<HTMLAnchorElement>) => void;
  /** Optional extra classes on the outer pill container. */
  className?: string;
}

function isPlainLeftClick(e: ReactMouseEvent): boolean {
  return !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey && e.button === 0;
}

function resolveRepo(
  repoId?: string,
  org?: string,
  repo?: string,
): { org: string; repo: string } | null {
  if (org && repo) return { org, repo };
  if (repoId) return splitRepoSlug(repoId);
  return null;
}

export function CommitShaActions({
  oid,
  shortOid,
  repoId,
  org,
  repo,
  commitHref,
  onCommitClick,
  browseHref,
  showBrowse = false,
  onBrowseClick,
  className,
}: CommitShaActionsProps) {
  const displaySha = shortOid?.trim() || oid.slice(0, 7);
  const parsedRepo = resolveRepo(repoId, org, repo);

  const resolvedCommitHref =
    commitHref === null || commitHref === ""
      ? undefined
      : (commitHref ??
        (parsedRepo ? buildCommitPath(parsedRepo.org, parsedRepo.repo, oid) : undefined));

  const resolvedBrowseHref =
    browseHref ??
    (showBrowse && parsedRepo
      ? buildCodePath(parsedRepo.org, parsedRepo.repo, "tree", oid)
      : undefined);

  return (
    <div
      className={`inline-flex shrink-0 items-center divide-x divide-border-subtle overflow-hidden rounded-md border border-border-subtle bg-canvas${
        className ? ` ${className}` : ""
      }`}
    >
      {resolvedCommitHref ? (
        <a
          href={resolvedCommitHref}
          title={oid}
          onClick={(e) => {
            e.stopPropagation();
            if (!onCommitClick || !isPlainLeftClick(e)) {
              return;
            }
            e.preventDefault();
            onCommitClick(e);
          }}
          className="inline-flex h-7 items-center px-2 font-mono text-xs text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
        >
          {displaySha}
        </a>
      ) : onCommitClick ? (
        <button
          type="button"
          title={oid}
          onClick={(e) => {
            e.stopPropagation();
            onCommitClick(e);
          }}
          className="inline-flex h-7 cursor-pointer items-center px-2 font-mono text-xs text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
        >
          {displaySha}
        </button>
      ) : (
        <span
          title={oid}
          className="inline-flex h-7 items-center px-2 font-mono text-xs text-text-muted"
        >
          {displaySha}
        </span>
      )}

      <CopyButton
        value={oid}
        iconOnly
        ariaLabel="Copy full commit SHA"
        stopPropagation
        className="h-7 w-7 text-text-muted hover:bg-surface-elevated hover:text-text-primary"
      />

      {resolvedBrowseHref && (
        <a
          href={resolvedBrowseHref}
          aria-label="Browse repository at this commit"
          title="Browse repository at this commit"
          onClick={(e) => {
            e.stopPropagation();
            if (!onBrowseClick || !isPlainLeftClick(e)) {
              return;
            }
            e.preventDefault();
            onBrowseClick(e);
          }}
          className="inline-flex h-7 w-7 items-center justify-center text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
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
            <path d="M5.5 4.5 2 8l3.5 3.5" />
            <path d="M10.5 4.5 14 8l-3.5 3.5" />
          </svg>
        </a>
      )}
    </div>
  );
}
