import type { MouseEvent as ReactMouseEvent } from "react";
import {
  Avatar,
  Badge,
  ConventionalTitle,
  LabelPill,
  type PRState,
  type PullRequest,
} from "@stravin/ui";
import {
  countLinkedIssues,
  summarizeLatestCommitChecks,
  type LatestCommitCheckSummary,
} from "./prChecks";
import {
  formatRelativeTime,
  resolveDisplayUsername,
  userAvatarUrl,
} from "./prTimeline";

export { summarizeLatestCommitChecks, type LatestCommitCheckSummary };

export type PullRequestSidebarView = "all" | "authored" | "involves" | "review_requests";

export function PullRequestSidebarIcon({ view }: { view: PullRequestSidebarView }) {
  const cls = "h-4 w-4 shrink-0";
  switch (view) {
    case "all":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="4.5" cy="3.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="4.5" cy="12.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <circle cx="11.5" cy="12.5" r="1.5" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M4.5 5V11M11.5 11V6.25C11.5 4.8 10.35 3.5 8.9 3.5H7.75M9.25 2L7.75 3.5L9.25 5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "authored":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="5.25" r="2.75" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M3 13.5C3.4 10.9 5.45 9.5 8 9.5C10.55 9.5 12.6 10.9 13 13.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "involves":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="2.25" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M10.25 8V8.75C10.25 9.75 11 10.5 12 10.5C13 10.5 13.75 9.6 13.75 8C13.75 4.82 11.18 2.25 8 2.25C4.82 2.25 2.25 4.82 2.25 8C2.25 11.18 4.82 13.75 8 13.75C9.3 13.75 10.5 13.32 11.45 12.6"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "review_requests":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <path
            d="M1.75 8C2.9 5.35 5.25 3.75 8 3.75C10.75 3.75 13.1 5.35 14.25 8C13.1 10.65 10.75 12.25 8 12.25C5.25 12.25 2.9 10.65 1.75 8Z"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinejoin="round"
          />
          <circle cx="8" cy="8" r="2" stroke="currentColor" strokeWidth="1.3" />
        </svg>
      );
  }
}

export interface PullRequestListRowProps {
  pr: PullRequest;
  checkSummary?: LatestCommitCheckSummary | null;
  /** Optional repository prefix (e.g. `org/repo`) shown before `#number` on cross-repo lists. */
  repoLabel?: string;
  /** When set, the PR title renders as an `<a>` link; otherwise a `<button>`. */
  href?: string;
  onOpenPr?: (event: ReactMouseEvent<HTMLAnchorElement | HTMLButtonElement>) => void;
  /** When set, the checks fraction renders as an `<a>` link; otherwise a `<button>`. */
  checksHref?: string;
  onOpenChecks?: (event: ReactMouseEvent<HTMLAnchorElement | HTMLButtonElement>) => void;
  /** Currently active label filter names (case-insensitive) for highlighting selected label pills. */
  activeLabels?: readonly string[];
  /** When set, clicking a label pill toggles that label in the active filter without opening the PR. */
  onToggleLabel?: (labelName: string) => void;
  testId?: string;
}

function prStateAction(pr: PullRequest): {
  verb: "opened" | "merged" | "closed" | "drafted";
  iso: string;
} {
  if (pr.state === "MERGED") {
    return { verb: "merged", iso: pr.updated_at || pr.created_at };
  }
  if (pr.state === "CLOSED") {
    return { verb: "closed", iso: pr.updated_at || pr.created_at };
  }
  if (pr.state === "DRAFT") {
    return { verb: "drafted", iso: pr.created_at };
  }
  return { verb: "opened", iso: pr.created_at };
}

export function PRStatusIcon({ state }: { state: PRState }) {
  if (state === "MERGED") {
    return (
      <svg
        aria-label="Merged pull request"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-accent-review"
      >
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="11.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path
          d="M4.5 5.25V10.75M4.5 5.25C4.5 8 7.5 8.5 9.75 10.6"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  if (state === "CLOSED") {
    return (
      <svg
        aria-label="Closed pull request"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-rivet-terracotta"
      >
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path
          d="M4.5 5.25V10.75M11.5 7.75V10.75M9.75 2.5L13.25 6M13.25 2.5L9.75 6"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  if (state === "DRAFT") {
    return (
      <svg
        aria-label="Draft pull request"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-text-muted"
      >
        <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
        <path
          d="M4.5 5.25V10.75M11.5 6.5V10.75"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeDasharray="2 2"
          strokeLinecap="round"
        />
      </svg>
    );
  }

  return (
    <svg
      aria-label="Open pull request"
      viewBox="0 0 16 16"
      fill="none"
      className="h-4 w-4 shrink-0 text-glacier-mint"
    >
      <circle cx="4.5" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="4.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <circle cx="11.5" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.5" />
      <path
        d="M4.5 5.25V10.75M11.5 10.75V6.25C11.5 4.75 10.25 3.5 8.75 3.5H7.5M9.25 2L7.5 3.5L9.25 5"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function LatestChecksFraction({
  summary,
  href,
  onClick,
}: {
  summary: LatestCommitCheckSummary;
  href?: string;
  onClick?: (event: ReactMouseEvent<HTMLAnchorElement | HTMLButtonElement>) => void;
}) {
  const colorClass =
    summary.state === "success"
      ? "text-glacier-mint"
      : summary.state === "failure"
        ? "text-rivet-terracotta"
        : summary.state === "pending"
          ? "text-accent-index"
          : "text-text-muted";

  const sharedClass = `inline-flex cursor-pointer items-center gap-1 rounded px-1 py-0.5 font-mono text-[11px] font-medium transition-colors hover:bg-surface-elevated ${colorClass}`;
  const ariaLabel = `Checks: ${summary.passed} of ${summary.total} passed`;
  const title = `Latest commit checks: ${summary.passed}/${summary.total} passed`;

  const content = (
    <>
      {summary.state === "success" ? (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
          <path
            d="M3.5 8.3L6.6 11.4L12.6 4.8"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      ) : summary.state === "failure" ? (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
          <path
            d="M4.2 4.2L11.8 11.8M11.8 4.2L4.2 11.8"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
          />
        </svg>
      ) : (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
          <circle cx="8" cy="8" r="5" stroke="currentColor" strokeWidth="1.5" />
          <circle cx="8" cy="8" r="2" fill="currentColor" />
        </svg>
      )}
      <span>
        {summary.passed}/{summary.total}
      </span>
    </>
  );

  if (href) {
    return (
      <a
        href={href}
        onClick={onClick}
        aria-label={ariaLabel}
        title={title}
        className={sharedClass}
      >
        {content}
      </a>
    );
  }

  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={ariaLabel}
      title={title}
      className={sharedClass}
    >
      {content}
    </button>
  );
}

export function LinkedIssuesIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="8" cy="8" r="1.6" fill="currentColor" />
    </svg>
  );
}

export function CommentsIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5 shrink-0">
      <path
        d="M2.5 3.75C2.5 3.06 3.06 2.5 3.75 2.5H12.25C12.94 2.5 13.5 3.06 13.5 3.75V9.75C13.5 10.44 12.94 11 12.25 11H6.5L3.5 13.5V11H3.75C3.06 11 2.5 10.44 2.5 9.75V3.75Z"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinejoin="round"
      />
    </svg>
  );
}

const TITLE_CLASS =
  "max-w-full cursor-pointer truncate text-left text-sm font-semibold text-text-primary transition-colors hover:text-link";

export function PullRequestListRow({
  pr,
  checkSummary = null,
  repoLabel,
  href,
  onOpenPr,
  checksHref,
  onOpenChecks,
  activeLabels,
  onToggleLabel,
  testId,
}: PullRequestListRowProps) {
  const authorLabel = resolveDisplayUsername(pr.author_username, pr.author_id, "");
  const { verb, iso } = prStateAction(pr);
  const relTime = formatRelativeTime(iso);
  const linkedIssues = countLinkedIssues(pr.description);
  const commentCount = pr.comment_count ?? 0;
  const activeLabelSet = activeLabels?.length
    ? new Set(activeLabels.map((name) => name.trim().toLowerCase()))
    : null;
  const labels = pr.labels ?? [];

  return (
    <li
      data-testid={testId ?? `pr-row-${pr.number}`}
      className="flex items-start justify-between gap-4 px-4 py-3 transition-colors hover:bg-surface-elevated/40"
    >
      <div className="flex min-w-0 flex-1 items-start gap-3">
        <div className="mt-0.5 shrink-0">
          <PRStatusIcon state={pr.state} />
        </div>

        <div className="min-w-0 flex-1">
          <div data-testid="pr-title-row" className="flex flex-wrap items-center gap-2">
            {href ? (
              <a href={href} onClick={onOpenPr} className={TITLE_CLASS}>
                <ConventionalTitle text={pr.title} />
              </a>
            ) : (
              <button type="button" onClick={onOpenPr} className={TITLE_CLASS}>
                <ConventionalTitle text={pr.title} />
              </button>
            )}
            {pr.stack_id && (
              <Badge variant="review">
                Stack {pr.stack_position ? `#${pr.stack_position}` : "linked"}
              </Badge>
            )}
            {pr.needs_rebase && <Badge variant="warning">Needs rebase</Badge>}
          </div>

          <div
            data-testid="pr-meta-row"
            className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-text-muted"
          >
            <span className="font-mono text-[11px]">
              {repoLabel ? `${repoLabel} ` : ""}#{pr.number}
            </span>
            {authorLabel && (
              <>
                <span aria-hidden="true">·</span>
                <span className="inline-flex items-center gap-1.5">
                  <span>by</span>
                  <Avatar
                    kind="user"
                    src={userAvatarUrl(authorLabel)}
                    name={authorLabel}
                    size="xs"
                  />
                  <span className="text-text-primary">{authorLabel}</span>
                </span>
              </>
            )}
            <span>
              {verb} {relTime}
            </span>
            {checkSummary && (
              <>
                <span aria-hidden="true">·</span>
                <LatestChecksFraction
                  summary={checkSummary}
                  href={checksHref}
                  onClick={onOpenChecks}
                />
              </>
            )}
          </div>

          {labels.length > 0 && (
            <div
              data-testid="pr-labels-row"
              className="mt-2 flex flex-wrap items-center gap-2"
            >
              {labels.map((lbl) => (
                <LabelPill
                  key={lbl.name.toLowerCase()}
                  label={lbl}
                  selected={activeLabelSet?.has(lbl.name.trim().toLowerCase()) ?? false}
                  onClick={
                    onToggleLabel
                      ? (event) => {
                          event.stopPropagation();
                          onToggleLabel(lbl.name);
                        }
                      : undefined
                  }
                />
              ))}
            </div>
          )}
        </div>
      </div>

      {(linkedIssues > 0 || commentCount > 0) && (
        <div className="flex shrink-0 items-center gap-3 pt-0.5 text-xs text-text-muted">
          {linkedIssues > 0 && (
            <span
              aria-label={`${linkedIssues} linked ${linkedIssues === 1 ? "issue" : "issues"}`}
              title={`${linkedIssues} linked ${linkedIssues === 1 ? "issue" : "issues"}`}
              className="inline-flex items-center gap-1 font-mono text-[11px]"
            >
              <LinkedIssuesIcon />
              <span>{linkedIssues}</span>
            </span>
          )}
          {commentCount > 0 && (
            <span
              aria-label={`${commentCount} ${commentCount === 1 ? "comment" : "comments"}`}
              title={`${commentCount} ${commentCount === 1 ? "comment" : "comments"}`}
              className="inline-flex items-center gap-1 font-mono text-[11px]"
            >
              <CommentsIcon />
              <span>{commentCount}</span>
            </span>
          )}
        </div>
      )}
    </li>
  );
}
