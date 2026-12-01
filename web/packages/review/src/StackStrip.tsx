import {
  Badge,
  ConventionalTitle,
  type PullRequest,
  type StackMergeMode,
} from "@stravin/ui";

export interface StackStripProps {
  currentPr: PullRequest;
  members: PullRequest[];
  mergeMode: StackMergeMode;
  onSelectPr: (prId: string) => void;
  onMergeModeChange?: (mode: StackMergeMode) => void;
}

const STATE_LABEL: Record<PullRequest["state"], string> = {
  OPEN: "Ready",
  DRAFT: "Draft",
  MERGED: "Merged",
  CLOSED: "Closed",
};

export function StackStrip({
  currentPr,
  members,
  mergeMode,
  onSelectPr,
  onMergeModeChange,
}: StackStripProps) {
  if (members.length <= 1) {
    return null;
  }

  const ordered = [...members].sort(
    (a, b) => (a.stack_position ?? 0) - (b.stack_position ?? 0) || a.number - b.number,
  );
  const currentIndex = ordered.findIndex((m) => m.id === currentPr.id);
  const positionLabel =
    currentIndex >= 0
      ? `Stack ${currentIndex + 1}/${ordered.length}`
      : `Stack (${ordered.length} PRs)`;

  return (
    <nav
      aria-label="Stacked Pull Requests"
      data-testid="stack-strip"
      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border-subtle bg-surface px-3 py-2"
    >
      <div className="flex min-w-0 flex-1 items-center gap-2 overflow-x-auto">
        <Badge variant="review" className="shrink-0">
          {positionLabel}
        </Badge>
        <ol className="flex items-center gap-1.5 text-xs">
          {ordered.map((member, idx) => {
            const isCurrent = member.id === currentPr.id;
            return (
              <li key={member.id} className="flex items-center gap-1.5">
                {idx > 0 && (
                  <span aria-hidden="true" className="text-text-muted">
                    →
                  </span>
                )}
                <button
                  type="button"
                  aria-current={isCurrent ? "step" : undefined}
                  onClick={() => onSelectPr(String(member.number))}
                  className={`inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 font-mono text-xs transition-colors ${
                    isCurrent
                      ? "border-accent-review bg-accent-review/15 text-text-primary"
                      : "border-border-subtle bg-canvas text-text-muted hover:border-link hover:text-text-primary"
                  }`}
                >
                  <span className="opacity-70">
                    {idx + 1}/{ordered.length}
                  </span>
                  <span className="font-semibold">#{member.number}</span>
                  <span className="max-w-[11rem] truncate font-sans">
                    <ConventionalTitle text={member.title} />
                  </span>
                  <span className="text-[10px] opacity-80">
                    {isCurrent ? "Current" : STATE_LABEL[member.state]}
                  </span>
                </button>
              </li>
            );
          })}
        </ol>
      </div>

      <div className="flex shrink-0 items-center gap-2">
        {currentPr.needs_rebase && <Badge variant="warning">Needs rebase</Badge>}
        {onMergeModeChange ? (
          <label className="flex items-center gap-1.5 text-xs text-text-muted">
            <span className="sr-only">Stack merge mode</span>
            <select
              aria-label="Stack merge mode"
              value={mergeMode}
              onChange={(e) => onMergeModeChange(e.target.value as StackMergeMode)}
              className="rounded-md border border-border-subtle bg-canvas px-2 py-1 font-mono text-[11px] text-text-primary outline-none focus:border-link"
            >
              <option value="FULL_STACK_ATOMIC">FULL_STACK_ATOMIC</option>
              <option value="BOTTOM_UP_CASCADE">BOTTOM_UP_CASCADE</option>
            </select>
          </label>
        ) : (
          <Badge variant="gate">{mergeMode}</Badge>
        )}
      </div>
    </nav>
  );
}
