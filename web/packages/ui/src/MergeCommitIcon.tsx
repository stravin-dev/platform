export interface MergeCommitLike {
  parent_oids?: readonly string[] | null;
}

/**
 * Returns true when a commit has more than one parent OID (a Git merge commit).
 */
export function isMergeCommit(commit?: MergeCommitLike | null): boolean {
  return (commit?.parent_oids?.length ?? 0) > 1;
}

export interface MergeCommitIconProps {
  size?: number;
  className?: string;
}

/**
 * Inline outline git-merge SVG icon for merge commit rows.
 */
export function MergeCommitIcon({ size = 15, className = "" }: MergeCommitIconProps) {
  return (
    <svg
      role="img"
      aria-label="Merge commit"
      data-testid="merge-commit-icon"
      viewBox="0 0 16 16"
      width={size}
      height={size}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      className={
        className
          ? `inline-block shrink-0 align-[-0.18em] text-text-muted ${className}`
          : "inline-block shrink-0 align-[-0.18em] text-text-muted"
      }
    >
      <title>Merge commit</title>
      <circle cx="4.5" cy="3.5" r="1.75" />
      <circle cx="4.5" cy="12.5" r="1.75" />
      <circle cx="11.5" cy="8.5" r="1.75" />
      <path d="M4.5 5.25v5.5" />
      <path d="M4.5 5.25c0 2 1.5 3.25 3.75 3.25H9.75" />
    </svg>
  );
}
