import { useEffect, useRef, useState, type ReactNode } from "react";
import { Avatar, MarkdownContent, type InlineComment } from "@stravin/ui";
import { MarkdownCommentBox } from "./MarkdownCommentBox";

export const COMMENT_HIDE_REASONS = [
  "Spam",
  "Abuse",
  "Off-topic",
  "Outdated",
  "Duplicate",
  "Resolved",
  "Low quality",
] as const;

export type CommentHideReason = (typeof COMMENT_HIDE_REASONS)[number];

export interface StandardCommentCardProps {
  comment: InlineComment;
  activityId: string;
  authorLabel: string;
  avatarSrc?: string;
  relativeTime?: string;
  canMutate?: boolean;
  disabled?: boolean;
  onUpdate: (
    commentId: string,
    input: { body?: string; hidden_reason?: string },
  ) => Promise<void>;
  onDelete: (commentId: string) => Promise<void>;
  onQuoteReply: (body: string) => void;
  onCopyLink?: (url: string) => void;
  resolvedBanner?: ReactNode;
  collapsedByResolved?: boolean;
  footer?: ReactNode;
}

export function formatQuotedMarkdown(body: string): string {
  const lines = body.replace(/\r\n/g, "\n").split("\n");
  return `${lines.map((line) => `> ${line}`).join("\n")}\n\n`;
}

function PencilIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
      <path d="M11.013 1.427a1.75 1.75 0 0 1 2.474 0l1.086 1.086a1.75 1.75 0 0 1 0 2.474l-8.61 8.61c-.21.21-.47.364-.756.445l-3.251.93a.75.75 0 0 1-.927-.928l.929-3.25c.081-.286.235-.547.445-.758l8.61-8.61Zm.176 4.823L9.75 4.81l-6.286 6.287a.253.253 0 0 0-.064.108l-.558 1.953 1.953-.558a.253.253 0 0 0 .108-.064Zm1.238-3.763a.25.25 0 0 0-.354 0L10.811 3.75l1.439 1.44 1.263-1.263a.25.25 0 0 0 0-.354Z" />
    </svg>
  );
}

function MoreDotsIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
      <path d="M8 9a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3ZM1.5 9a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3Zm13 0a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3Z" />
    </svg>
  );
}

function QuoteIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
      <path d="M1.75 2.5h10.5a.75.75 0 0 1 0 1.5H1.75a.75.75 0 0 1 0-1.5Zm4 5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5Zm0 5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5ZM2.5 7.75v6a.75.75 0 0 1-1.5 0v-6a.75.75 0 0 1 1.5 0Z" />
    </svg>
  );
}

function LinkIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
      <path d="m7.775 3.275 1.25-1.25a3.5 3.5 0 1 1 4.95 4.95l-2.5 2.5a3.5 3.5 0 0 1-4.95 0 .751.751 0 0 1 .018-1.042.751.751 0 0 1 1.042-.018 1.998 1.998 0 0 0 2.83 0l2.5-2.5a2.002 2.002 0 0 0-2.83-2.83l-1.25 1.25a.751.751 0 0 1-1.042-.018.751.751 0 0 1-.018-1.042Zm-4.69 9.64a1.998 1.998 0 0 0 2.83 0l1.25-1.25a.751.751 0 0 1 1.042.018.751.751 0 0 1 .018 1.042l-1.25 1.25a3.5 3.5 0 1 1-4.95-4.95l2.5-2.5a3.5 3.5 0 0 1 4.95 0 .751.751 0 0 1-.018 1.042.751.751 0 0 1-1.042.018 1.998 1.998 0 0 0-2.83 0l-2.5 2.5a1.998 1.998 0 0 0 0 2.83Z" />
    </svg>
  );
}

function EyeOffIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
      <path d="M.143 2.31a.75.75 0 0 1 1.047-.167l14.5 10.5a.75.75 0 1 1-.88 1.214l-2.248-1.628C11.346 13.19 9.792 14 8 14c-1.981 0-3.67-.992-4.933-2.078C1.797 10.832.88 9.404.33 8.43a.88.88 0 0 1 0-.86c.351-.622.87-1.416 1.563-2.18L.31 3.357a.75.75 0 0 1-.167-1.047Zm3.063 4.022A12.1 12.1 0 0 0 1.85 8c.462.78 1.24 1.894 2.277 2.785C5.21 11.716 6.535 12.5 8 12.5c1.19 0 2.288-.516 3.225-1.25l-1.576-1.142a2.75 2.75 0 0 1-3.757-3.757Zm4.82-.987A2.75 2.75 0 0 1 10.75 8c0 .234-.03.46-.084.677l2.228 1.614A11.8 11.8 0 0 0 14.15 8c-.462-.78-1.24-1.894-2.277-2.785C10.79 4.284 9.465 3.5 8 3.5c-.86 0-1.676.269-2.425.687l1.39 1.006c.33-.094.68-.148 1.06-.148Z" />
    </svg>
  );
}

function TrashIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
      <path d="M11 1.75V3h2.25a.75.75 0 0 1 0 1.5H2.75a.75.75 0 0 1 0-1.5H5V1.75C5 .784 5.784 0 6.75 0h2.5C10.216 0 11 .784 11 1.75ZM4.496 6.675l.66 6.6a.25.25 0 0 0 .249.225h5.19a.25.25 0 0 0 .249-.225l.66-6.6a.75.75 0 0 1 1.492.149l-.66 6.6A1.748 1.748 0 0 1 10.595 15h-5.19a1.75 1.75 0 0 1-1.741-1.575l-.66-6.6a.75.75 0 1 1 1.492-.15ZM6.5 1.75V3h3V1.75a.25.25 0 0 0-.25-.25h-2.5a.25.25 0 0 0-.25.25Z" />
    </svg>
  );
}

function ChevronRightIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 16 16" width="12" height="12" fill="currentColor">
      <path d="M6.22 3.22a.75.75 0 0 1 1.06 0l4.25 4.25a.75.75 0 0 1 0 1.06l-4.25 4.25a.751.751 0 0 1-1.042-.018.751.751 0 0 1-.018-1.042L9.94 8 6.22 4.28a.75.75 0 0 1 0-1.06Z" />
    </svg>
  );
}

export function StandardCommentCard({
  comment,
  activityId,
  authorLabel,
  avatarSrc,
  relativeTime,
  canMutate = true,
  disabled = false,
  onUpdate,
  onDelete,
  onQuoteReply,
  onCopyLink,
  resolvedBanner,
  collapsedByResolved = false,
  footer,
}: StandardCommentCardProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [hideSubmenuOpen, setHideSubmenuOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [revealHidden, setRevealHidden] = useState(false);
  const [submittingAction, setSubmittingAction] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const menuContainerRef = useRef<HTMLDivElement | null>(null);

  const isHidden = Boolean(comment.hidden_reason?.trim());
  const isBusy = disabled || submittingAction;

  useEffect(() => {
    if (!menuOpen) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (
        menuContainerRef.current &&
        !menuContainerRef.current.contains(event.target as Node)
      ) {
        setMenuOpen(false);
        setHideSubmenuOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setMenuOpen(false);
        setHideSubmenuOpen(false);
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [menuOpen]);

  const closeMenus = () => {
    setMenuOpen(false);
    setHideSubmenuOpen(false);
  };

  const handleStartEdit = () => {
    closeMenus();
    setConfirmingDelete(false);
    setActionError(null);
    setEditing(true);
  };

  const handleSaveEdit = async (nextBody: string) => {
    setActionError(null);
    setSubmittingAction(true);
    try {
      await onUpdate(comment.id, { body: nextBody });
      setEditing(false);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "Failed to update comment");
      throw err;
    } finally {
      setSubmittingAction(false);
    }
  };

  const handleHideReason = async (reason: string) => {
    closeMenus();
    setActionError(null);
    setSubmittingAction(true);
    try {
      await onUpdate(comment.id, { hidden_reason: reason });
      setRevealHidden(false);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "Failed to hide comment");
    } finally {
      setSubmittingAction(false);
    }
  };

  const handleUnhide = async () => {
    closeMenus();
    setActionError(null);
    setSubmittingAction(true);
    try {
      await onUpdate(comment.id, { hidden_reason: "" });
      setRevealHidden(false);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "Failed to unhide comment");
    } finally {
      setSubmittingAction(false);
    }
  };

  const handleConfirmDelete = async () => {
    setActionError(null);
    setSubmittingAction(true);
    try {
      await onDelete(comment.id);
      setConfirmingDelete(false);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "Failed to delete comment");
    } finally {
      setSubmittingAction(false);
    }
  };

  const handleQuote = () => {
    closeMenus();
    onQuoteReply(formatQuotedMarkdown(comment.body));
  };

  const handleCopy = () => {
    closeMenus();
    const url = `${window.location.origin}${window.location.pathname}#comment-${comment.id}`;
    if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(url).catch(() => undefined);
    }
    onCopyLink?.(url);
  };

  return (
    <li
      id={`comment-${comment.id}`}
      data-testid="pr-timeline-item"
      data-activity-id={activityId}
      data-comment-kind="conversation"
      className="space-y-2 py-3 first:pt-0 last:pb-0"
    >
      {resolvedBanner}
      {!collapsedByResolved && (
        <div className="space-y-2 rounded-md border border-border-subtle bg-canvas/50 p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-xs text-text-muted">
          <Avatar kind="user" src={avatarSrc} name={authorLabel} size="xs" />
          <span className="font-mono font-medium text-text-primary">{authorLabel}</span>
          <span>commented</span>
          {comment.created_at && (
            <time
              dateTime={comment.created_at}
              title={comment.created_at}
              className="text-xs text-text-muted"
            >
              {relativeTime ?? comment.created_at}
            </time>
          )}
          {comment.updated_at && (
            <span className="text-[11px] text-text-muted" title={comment.updated_at}>
              · edited
            </span>
          )}
        </div>

        <div ref={menuContainerRef} className="relative flex items-center gap-1">
          {canMutate && !editing && (
            <button
              type="button"
              aria-label="Edit comment"
              title="Edit comment"
              disabled={isBusy}
              onClick={handleStartEdit}
              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-50"
            >
              <PencilIcon />
            </button>
          )}

          <button
            type="button"
            aria-label="Comment options"
            title="Comment options"
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            disabled={isBusy}
            onClick={() => {
              setMenuOpen((prev) => {
                if (prev) setHideSubmenuOpen(false);
                return !prev;
              });
            }}
            className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-50"
          >
            <MoreDotsIcon />
          </button>

          {menuOpen && (
            <div
              role="menu"
              aria-label="Comment actions"
              className="absolute right-0 top-8 z-30 w-48 rounded-lg border border-border-subtle bg-surface py-1 shadow-lg"
            >
              <button
                type="button"
                role="menuitem"
                onClick={handleQuote}
                className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
              >
                <span className="flex items-center gap-2">
                  <QuoteIcon />
                  <span>Quote reply</span>
                </span>
                <kbd className="rounded border border-border-subtle px-1 py-0.5 font-mono text-[10px] text-text-muted">
                  R
                </kbd>
              </button>

              <button
                type="button"
                role="menuitem"
                onClick={handleCopy}
                className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
              >
                <LinkIcon />
                <span>Copy link</span>
              </button>

              {canMutate && (
                <>
                  <div role="separator" className="my-1 border-t border-border-subtle" />

                  <button
                    type="button"
                    role="menuitem"
                    onClick={handleStartEdit}
                    className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                  >
                    <PencilIcon />
                    <span>Edit</span>
                  </button>

                  {isHidden ? (
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => void handleUnhide()}
                      className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                    >
                      <EyeOffIcon />
                      <span>Unhide</span>
                    </button>
                  ) : (
                    <div
                      className="relative"
                      onMouseEnter={() => setHideSubmenuOpen(true)}
                      onMouseLeave={() => setHideSubmenuOpen(false)}
                    >
                      <button
                        type="button"
                        role="menuitem"
                        aria-haspopup="menu"
                        aria-expanded={hideSubmenuOpen}
                        onClick={() => setHideSubmenuOpen((prev) => !prev)}
                        className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                      >
                        <span className="flex items-center gap-2">
                          <EyeOffIcon />
                          <span>Hide</span>
                        </span>
                        <ChevronRightIcon />
                      </button>

                      {hideSubmenuOpen && (
                        <div
                          role="menu"
                          aria-label="Hide comment reason"
                          className="absolute right-full top-0 z-40 mr-1 w-52 rounded-lg border border-border-subtle bg-surface py-1 shadow-lg"
                        >
                          {COMMENT_HIDE_REASONS.map((reason) => (
                            <button
                              key={reason}
                              type="button"
                              role="menuitem"
                              onClick={() => void handleHideReason(reason)}
                              className="flex w-full cursor-pointer items-center px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                            >
                              {reason}
                            </button>
                          ))}
                          <div className="mt-1 border-t border-border-subtle px-3 py-1.5 text-[11px] text-text-muted">
                            The reason will be displayed to others.
                          </div>
                        </div>
                      )}
                    </div>
                  )}

                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      closeMenus();
                      setActionError(null);
                      setConfirmingDelete(true);
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs text-status-danger hover:bg-status-danger/10"
                  >
                    <TrashIcon />
                    <span>Delete</span>
                  </button>
                </>
              )}
            </div>
          )}
        </div>
      </div>

      {confirmingDelete && (
        <div
          role="alertdialog"
          aria-label="Confirm delete comment"
          className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-status-danger/40 bg-status-danger/10 px-3 py-2 text-xs"
        >
          <span className="text-text-primary">Delete this comment? This cannot be undone.</span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              disabled={isBusy}
              onClick={() => setConfirmingDelete(false)}
              className="cursor-pointer rounded-md border border-border-subtle bg-surface px-2.5 py-1 text-xs font-medium text-text-primary hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-50"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={isBusy}
              onClick={() => void handleConfirmDelete()}
              className="cursor-pointer rounded-md bg-status-danger-emphasis px-2.5 py-1 text-xs font-semibold text-white hover:bg-status-danger disabled:cursor-not-allowed disabled:opacity-50"
            >
              {submittingAction ? "Deleting…" : "Confirm delete"}
            </button>
          </div>
        </div>
      )}

      {actionError && (
        <p
          role="alert"
          className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3 py-1.5 text-xs text-danger-fg"
        >
          {actionError}
        </p>
      )}

      {editing ? (
        <MarkdownCommentBox
          initialValue={comment.body}
          onSubmit={handleSaveEdit}
          onCancel={() => {
            setEditing(false);
            setActionError(null);
          }}
          submitLabel="Save"
          submittingLabel="Saving…"
          ariaLabel="Edit comment body"
          autoFocus
        />
      ) : isHidden ? (
        <div className="space-y-2 rounded-md border border-border-subtle bg-surface-elevated/30 px-3 py-2">
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-text-muted">
            <span>This comment was marked as {comment.hidden_reason}.</span>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setRevealHidden((prev) => !prev)}
                className="cursor-pointer font-medium text-link hover:underline"
              >
                {revealHidden ? "Hide comment" : "Show comment"}
              </button>
              {canMutate && (
                <button
                  type="button"
                  disabled={isBusy}
                  onClick={() => void handleUnhide()}
                  className="cursor-pointer font-medium text-text-secondary hover:text-text-primary hover:underline disabled:cursor-not-allowed disabled:opacity-50"
                >
                  Unhide
                </button>
              )}
            </div>
          </div>
          {revealHidden && (
            <div className="border-t border-border-subtle pt-2">
              <MarkdownContent content={comment.body} />
            </div>
          )}
        </div>
      ) : (
        <div className="rounded-md border border-border-subtle bg-canvas px-3 py-2">
          <MarkdownContent content={comment.body} />
        </div>
      )}
          {footer}
        </div>
      )}
    </li>
  );
}
