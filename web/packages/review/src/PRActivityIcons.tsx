import type { OverviewActivityItem } from "./prTimeline";

export type PRActivityIconKind =
  | "commit"
  | "opened"
  | "merged"
  | "closed"
  | "reopened"
  | "review-approved"
  | "review-changes-requested"
  | "review-commented";

export interface PRActivityIconProps {
  kind: PRActivityIconKind;
  className?: string;
}

export function resolveReviewIconKind(decision?: string | null): PRActivityIconKind {
  if (decision === "APPROVED") return "review-approved";
  if (decision === "CHANGES_REQUESTED") return "review-changes-requested";
  return "review-commented";
}

export function resolveActivityIconKind(item: OverviewActivityItem): PRActivityIconKind | null {
  switch (item.kind) {
    case "commit":
      return "commit";
    case "state":
      return item.event;
    case "review":
      return resolveReviewIconKind(item.review.decision);
    case "comment":
    case "thread":
      return null;
  }
}

const BADGE_CLASSES: Record<PRActivityIconKind, string> = {
  commit: "text-text-muted",
  opened: "border border-status-success/25 bg-status-success/15 text-status-success",
  reopened: "border border-status-success/25 bg-status-success/15 text-status-success",
  merged: "border border-status-merged/25 bg-status-merged/15 text-status-merged",
  closed: "border border-status-danger/25 bg-status-danger/15 text-status-danger",
  "review-approved": "border border-status-success/25 bg-status-success/15 text-status-success",
  "review-changes-requested": "border border-status-danger/25 bg-status-danger/15 text-status-danger",
  "review-commented": "border border-border-subtle bg-surface-elevated text-text-muted",
};

function renderEventSvg(kind: PRActivityIconKind) {
  switch (kind) {
    case "commit":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
        >
          <path
            d="M1.25 8H5M11 8H14.75"
            stroke="currentColor"
            strokeWidth="1.6"
            strokeLinecap="round"
          />
          <circle cx="8" cy="8" r="3" stroke="currentColor" strokeWidth="1.6" />
        </svg>
      );

    case "opened":
    case "reopened":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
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

    case "merged":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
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

    case "closed":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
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

    case "review-approved":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
        >
          <path
            d="M3.5 8.5L6.5 11.5L12.5 4.75"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );

    case "review-changes-requested":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
        >
          <path
            d="M4.25 4.25L11.75 11.75M11.75 4.25L4.25 11.75"
            stroke="currentColor"
            strokeWidth="1.75"
            strokeLinecap="round"
          />
        </svg>
      );

    case "review-commented":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="none"
          className="h-4 w-4 shrink-0"
        >
          <path
            d="M2.75 3.75A1.25 1.25 0 0 1 4 2.5h8a1.25 1.25 0 0 1 1.25 1.25v6A1.25 1.25 0 0 1 12 11H6.5L3.75 13.5V11H4a1.25 1.25 0 0 1-1.25-1.25v-6Z"
            stroke="currentColor"
            strokeWidth="1.4"
            strokeLinejoin="round"
          />
        </svg>
      );
  }
}

export function PRActivityIcon({ kind, className }: PRActivityIconProps) {
  return (
    <span
      aria-hidden="true"
      data-testid={`pr-activity-icon-${kind}`}
      className={`inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-full ${BADGE_CLASSES[kind]}${className ? ` ${className}` : ""}`}
    >
      {renderEventSvg(kind)}
    </span>
  );
}
