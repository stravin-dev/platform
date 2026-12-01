export type ConventionalCommitType =
  | "feat"
  | "fix"
  | "docs"
  | "style"
  | "refactor"
  | "perf"
  | "test"
  | "build"
  | "ci"
  | "chore"
  | "revert";

export interface ParsedConventionalCommitTitle {
  type: ConventionalCommitType;
  label: string;
  scope: string | null;
  breaking: boolean;
  description: string;
}

const CONVENTIONAL_TITLE_RE =
  /^(feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert)(?:\(([^)\r\n]+)\))?(!)?:\s+(.+)$/i;

const TYPE_LABELS: Record<ConventionalCommitType, string> = {
  feat: "Feat",
  fix: "Fix",
  docs: "Docs",
  style: "Style",
  refactor: "Refactor",
  perf: "Perf",
  test: "Test",
  build: "Build",
  ci: "CI",
  chore: "Chore",
  revert: "Revert",
};

const TYPE_PILL_CLASSES: Record<ConventionalCommitType, string> = {
  fix: "border-[var(--cc-fix-border)] bg-[var(--cc-fix-bg)] text-[var(--cc-fix-fg)]",
  feat: "border-[var(--cc-feat-border)] bg-[var(--cc-feat-bg)] text-[var(--cc-feat-fg)]",
  docs: "border-[var(--cc-docs-border)] bg-[var(--cc-docs-bg)] text-[var(--cc-docs-fg)]",
  refactor:
    "border-[var(--cc-refactor-border)] bg-[var(--cc-refactor-bg)] text-[var(--cc-refactor-fg)]",
  perf: "border-[var(--cc-perf-border)] bg-[var(--cc-perf-bg)] text-[var(--cc-perf-fg)]",
  test: "border-[var(--cc-test-border)] bg-[var(--cc-test-bg)] text-[var(--cc-test-fg)]",
  ci: "border-[var(--cc-ci-border)] bg-[var(--cc-ci-bg)] text-[var(--cc-ci-fg)]",
  build:
    "border-[var(--cc-build-border)] bg-[var(--cc-build-bg)] text-[var(--cc-build-fg)]",
  chore:
    "border-[var(--cc-chore-border)] bg-[var(--cc-chore-bg)] text-[var(--cc-chore-fg)]",
  style:
    "border-[var(--cc-style-border)] bg-[var(--cc-style-bg)] text-[var(--cc-style-fg)]",
  revert:
    "border-[var(--cc-revert-border)] bg-[var(--cc-revert-bg)] text-[var(--cc-revert-fg)]",
};

/**
 * Parses a commit subject or pull request title following Conventional Commits 1.0.0.
 * Returns null when the input does not match the specification.
 */
export function parseConventionalCommitTitle(
  raw: string,
): ParsedConventionalCommitTitle | null {
  const match = CONVENTIONAL_TITLE_RE.exec(raw);
  if (!match) return null;

  const [, rawType, rawScope, rawBreaking, rawDescription] = match;
  if (!rawType || !rawDescription) return null;

  const type = rawType.toLowerCase() as ConventionalCommitType;
  const scope = rawScope !== undefined ? rawScope.trim() : null;
  if (rawScope !== undefined && !scope) return null;

  const description = rawDescription.trim();
  if (!description) return null;

  return {
    type,
    label: TYPE_LABELS[type],
    scope,
    breaking: rawBreaking === "!",
    description,
  };
}

export interface ConventionalTitleProps {
  text: string;
  className?: string;
}

/**
 * Renders Conventional Commit titles with a colored type pill, muted scope, and primary description.
 * Non-conventional titles render verbatim as plain text.
 */
export function ConventionalTitle({ text, className = "" }: ConventionalTitleProps) {
  const parsed = parseConventionalCommitTitle(text);
  if (!parsed) {
    return <>{text}</>;
  }

  return (
    <span
      title={text}
      data-conventional-type={parsed.type}
      data-breaking={parsed.breaking ? "true" : undefined}
      className={className ? `inline ${className}` : "inline"}
    >
      <span
        data-testid="conventional-type-pill"
        className={`mr-1 inline-flex items-center rounded-full border px-[0.55em] py-[0.1em] align-[0.06em] font-sans text-[0.78em] font-semibold leading-[1.25] tracking-[0.01em] ${TYPE_PILL_CLASSES[parsed.type]}`}
      >
        {parsed.label}
        {parsed.breaking ? "!" : ""}
      </span>{" "}
      {parsed.scope && (
        <>
          <span
            data-testid="conventional-scope"
            className="mr-0.5 font-medium text-text-muted"
          >
            {parsed.scope}:
          </span>{" "}
        </>
      )}
      <span data-testid="conventional-description">{parsed.description}</span>
    </span>
  );
}
