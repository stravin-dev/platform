export function PullsPage() {
  return (
    <section className="mx-auto max-w-6xl space-y-4">
      <header className="flex items-center justify-between border-b border-border-subtle pb-4">
        <div>
          <h1 className="font-display text-xl font-semibold text-text-primary">
            Pull Requests
          </h1>
          <p className="text-sm text-text-muted">
            Stravin Review workspace — stacked PRs, verified commit badges, and virtualized diffs.
          </p>
        </div>
        <span className="rounded-md bg-accent-review/15 px-2.5 py-1 font-mono text-xs text-accent-review">
          @stravin/review
        </span>
      </header>
      <div className="rounded-lg border border-border-subtle bg-surface p-6 text-sm text-text-muted">
        No pull requests loaded yet. Connect to <code className="font-mono text-glacier-mint">stravin-review</code> via{" "}
        <code className="font-mono text-glacier-mint">stravin-web</code> BFF.
      </div>
    </section>
  );
}

export default PullsPage;
