import { useCallback, useEffect, useId, useRef, useState, type FormEvent } from "react";
import {
  Badge,
  Button,
  EmptyState,
  VerifiedBadge,
  useAuth,
  type PullRequest,
  type StackMergeMode,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";

export interface PullsPageProps {
  repoId?: string;
}

const STATE_FILTERS = ["OPEN", "DRAFT", "MERGED", "CLOSED", "ALL"] as const;
type StateFilter = (typeof STATE_FILTERS)[number];

export function PullsPage({ repoId = "demo-repo" }: PullsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const [stateFilter, setStateFilter] = useState<StateFilter>("OPEN");
  const [query, setQuery] = useState("");
  const [prs, setPrs] = useState<PullRequest[]>([]);
  const [selectedPrId, setSelectedPrId] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // New PR dialog state
  const [createOpen, setCreateOpen] = useState(false);
  const createDialogRef = useRef<HTMLDialogElement>(null);
  const createTitleId = useId();
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [sourceBranch, setSourceBranch] = useState("");
  const [targetBranch, setTargetBranch] = useState("main");
  const [stackMergeMode, setStackMergeMode] = useState<StackMergeMode>("FULL_STACK_ATOMIC");
  const [creating, setCreating] = useState(false);

  useEffect(() => {
    const dialog = createDialogRef.current;
    if (!dialog) return;
    if (createOpen && !dialog.open) {
      if (typeof dialog.showModal === "function") dialog.showModal();
      else dialog.setAttribute("open", "");
    } else if (!createOpen && dialog.open) {
      if (typeof dialog.close === "function") dialog.close();
      else dialog.removeAttribute("open");
    }
  }, [createOpen]);

  const loadPulls = useCallback(async () => {
    if (!session.authenticated) return;
    setLoading(true);
    setError(null);
    try {
      const list = await client.listPullRequests(repoId, stateFilter);
      setPrs(list);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load pull requests");
    } finally {
      setLoading(false);
    }
  }, [client, repoId, session.authenticated, stateFilter]);

  useEffect(() => {
    setSelectedPrId(null);
  }, [repoId]);

  useEffect(() => {
    void loadPulls();
  }, [loadPulls]);

  const handleOpenPr = async (event: FormEvent) => {
    event.preventDefault();
    setCreating(true);
    setError(null);
    try {
      const created = await client.openPullRequest(repoId, {
        title: title.trim(),
        description: description.trim(),
        author_id: session.user_id ?? "anonymous",
        source_branch: sourceBranch.trim(),
        target_branch: targetBranch.trim(),
        stack_merge_mode: stackMergeMode,
      });
      setCreateOpen(false);
      setTitle("");
      setDescription("");
      setSourceBranch("");
      setSelectedPrId(created.id);
      await loadPulls();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to open pull request");
    } finally {
      setCreating(false);
    }
  };

  if (!session.authenticated) {
    return (
      <EmptyState
        title="Sign in to review pull requests"
        description="Create an account or sign in via stravin-auth to browse stacked PRs, inspect virtualized @pierre/diffs code diffs, and post inline reviews."
        action={
          <div className="flex flex-wrap items-center justify-center gap-2">
            <Button variant="primary" onClick={() => openAuthModal("signup")}>
              Sign up
            </Button>
            <Button variant="ghost" onClick={() => openAuthModal("signin")}>
              Sign in
            </Button>
          </div>
        }
      />
    );
  }

  if (selectedPrId) {
    return (
      <PRDetailView
        repoId={repoId}
        prId={selectedPrId}
        onBack={() => {
          setSelectedPrId(null);
          void loadPulls();
        }}
        onSelectPr={setSelectedPrId}
      />
    );
  }

  const filtered = prs.filter((pr) => {
    if (!query.trim()) return true;
    const q = query.trim().toLowerCase();
    return (
      pr.title.toLowerCase().includes(q) ||
      pr.source_branch.toLowerCase().includes(q) ||
      pr.target_branch.toLowerCase().includes(q) ||
      `#${pr.number}`.includes(q)
    );
  });

  return (
    <section className="w-full space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <input
          type="search"
          aria-label="Filter pull requests"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Filter by title, branch, or #number…"
          className="min-w-[14rem] flex-1 rounded-md border border-border-subtle bg-slate-900 px-3 py-1.5 font-mono text-xs text-text-primary placeholder:text-text-muted/70 outline-none focus:border-glacier-mint"
        />

        <div className="flex flex-wrap items-center gap-2">
          <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Filter by state">
            {STATE_FILTERS.map((state) => (
              <button
                key={state}
                type="button"
                onClick={() => setStateFilter(state)}
                className={`cursor-pointer rounded-md border px-2.5 py-1 font-mono text-xs transition-colors ${
                  stateFilter === state
                    ? "border-accent-review bg-accent-review/15 text-limestone-50"
                    : "border-border-subtle bg-slate-900 text-text-muted hover:text-text-primary"
                }`}
              >
                {state}
              </button>
            ))}
          </div>

          <Button size="sm" variant="secondary" onClick={() => setCreateOpen(true)}>
            + New Pull Request
          </Button>
        </div>
      </div>

      {error && (
        <p role="alert" className="rounded-md border border-rivet-terracotta/40 bg-rivet-terracotta/10 px-3 py-2 text-xs text-rivet-terracotta">
          {error}
        </p>
      )}

      {loading ? (
        <p className="text-xs text-text-muted">Loading pull requests…</p>
      ) : filtered.length === 0 ? (
        <EmptyState
          title="No matching pull requests"
          description="Open a new pull request or switch the state filter to inspect merged or closed PRs."
          action={
            <Button variant="secondary" onClick={() => setCreateOpen(true)}>
              New Pull Request
            </Button>
          }
        />
      ) : (
        <div className="overflow-hidden rounded-lg border border-border-subtle bg-slate-900">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-slate-900/90 px-4 py-2.5 text-xs">
            <div className="flex items-center gap-2">
              <span className="font-semibold text-limestone-50">
                {filtered.length}{" "}
                {stateFilter === "ALL" ? "" : `${stateFilter.charAt(0) + stateFilter.slice(1).toLowerCase()} `}
                Pull {filtered.length === 1 ? "Request" : "Requests"}
              </span>
              <span className="font-mono text-text-muted">· {repoId}</span>
            </div>
            <span className="text-[11px] text-text-muted">
              Stacked PRs · Verified signatures
            </span>
          </div>
          <ul className="divide-y divide-border-subtle">
            {filtered.map((pr) => (
              <li key={pr.id}>
                <button
                  type="button"
                  onClick={() => setSelectedPrId(pr.id)}
                  className="flex w-full cursor-pointer flex-wrap items-center justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-slate-800/50"
                >
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge
                        variant={
                          pr.state === "MERGED"
                            ? "success"
                            : pr.state === "OPEN"
                              ? "core"
                              : "neutral"
                        }
                      >
                        {pr.state}
                      </Badge>
                      <span className="truncate text-sm font-medium text-limestone-50">
                        {pr.title}
                      </span>
                      {pr.stack_id && (
                        <Badge variant="review">
                          Stack {pr.stack_position ? `#${pr.stack_position}` : "linked"}
                        </Badge>
                      )}
                      {pr.needs_rebase && <Badge variant="warning">Needs rebase</Badge>}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-text-muted">
                      <span>#{pr.number}</span>
                      <span>·</span>
                      <span className="text-glacier-mint">{pr.source_branch}</span>
                      <span aria-hidden="true">→</span>
                      <span>{pr.target_branch}</span>
                      <span>· {pr.stack_merge_mode}</span>
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    <VerifiedBadge status={pr.head_signature_status} compact />
                  </div>
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}

      <dialog
        ref={createDialogRef}
        aria-labelledby={createTitleId}
        onClose={() => setCreateOpen(false)}
        onClick={(e) => {
          if (e.target === createDialogRef.current) setCreateOpen(false);
        }}
        className="m-auto w-[min(32rem,94vw)] rounded-xl border border-slate-800 bg-slate-900 p-0 text-text-primary shadow-2xl"
      >
        <form onSubmit={handleOpenPr} className="space-y-3 p-6">
          <div className="flex items-center justify-between">
            <h1 id={createTitleId} className="font-display text-base font-semibold text-limestone-50">
              Open Pull Request
            </h1>
            <Button size="sm" variant="ghost" onClick={() => setCreateOpen(false)}>
              Close
            </Button>
          </div>
          <div>
            <label htmlFor="pr-title" className="block text-xs font-medium text-text-muted">
              Title
            </label>
            <input
              id="pr-title"
              required
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="feat(auth): add passkey verification"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
            />
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="pr-source" className="block text-xs font-medium text-text-muted">
                Source branch
              </label>
              <input
                id="pr-source"
                required
                value={sourceBranch}
                onChange={(e) => setSourceBranch(e.target.value)}
                placeholder="feat/auth-ui"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
            <div>
              <label htmlFor="pr-target" className="block text-xs font-medium text-text-muted">
                Target branch (base)
              </label>
              <input
                id="pr-target"
                required
                value={targetBranch}
                onChange={(e) => setTargetBranch(e.target.value)}
                placeholder="main"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
          </div>
          <div>
            <label htmlFor="pr-merge-mode" className="block text-xs font-medium text-text-muted">
              Stack merge mode
            </label>
            <select
              id="pr-merge-mode"
              value={stackMergeMode}
              onChange={(e) => setStackMergeMode(e.target.value as StackMergeMode)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
            >
              <option value="FULL_STACK_ATOMIC">FULL_STACK_ATOMIC</option>
              <option value="BOTTOM_UP_CASCADE">BOTTOM_UP_CASCADE</option>
            </select>
          </div>
          <div>
            <label htmlFor="pr-desc" className="block text-xs font-medium text-text-muted">
              Description
            </label>
            <textarea
              id="pr-desc"
              rows={3}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setCreateOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={creating}>
              {creating ? "Opening…" : "Create Pull Request"}
            </Button>
          </div>
        </form>
      </dialog>
    </section>
  );
}

export default PullsPage;
