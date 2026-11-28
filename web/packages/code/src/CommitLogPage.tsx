import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  ApiError,
  Badge,
  Button,
  EmptyState,
  VerifiedBadge,
  apiClient,
  type RepoCommitsResponse,
  type StravinApiClient,
  type VerifiedCommit,
} from "@stravin/ui";

export interface CommitLogPageProps {
  org: string;
  repo: string;
  initialRef?: string;
  initialPath?: string;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

const COMMIT_PAGE_SIZE = 30;
const AVATAR_COLORS = ["#2A9D8F", "#5B8DEF", "#D4A34B", "#E06D53", "#64C5B9", "#7A8B99"];

function avatarBg(seed: string): string {
  let hash = 0;
  for (let i = 0; i < seed.length; i += 1) {
    hash = (hash * 31 + seed.charCodeAt(i)) >>> 0;
  }
  return AVATAR_COLORS[hash % AVATAR_COLORS.length] ?? "#2A9D8F";
}

function initialsFor(name: string): string {
  const cleaned = name.trim();
  if (!cleaned) return "ST";
  const parts = cleaned.split(/[\s_-]+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0]?.[0] ?? ""}${parts[1]?.[0] ?? ""}`.toUpperCase();
  }
  return cleaned.slice(0, 2).toUpperCase();
}

function formatRelativeTime(iso?: string): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return "just now";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  const diffMon = Math.floor(diffDay / 30);
  if (diffMon < 12) return `${diffMon}mo ago`;
  return `${Math.floor(diffMon / 12)}y ago`;
}

export function CommitLogPage({
  org,
  repo,
  initialRef,
  initialPath = "",
  onNavigate,
  client = apiClient,
}: CommitLogPageProps) {
  const [data, setData] = useState<RepoCommitsResponse | null>(null);
  const [limit, setLimit] = useState(COMMIT_PAGE_SIZE);
  const [pathInput, setPathInput] = useState(initialPath);
  const [appliedPath, setAppliedPath] = useState(initialPath);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [notFound, setNotFound] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copiedOid, setCopiedOid] = useState<string | null>(null);
  const [expandedBodies, setExpandedBodies] = useState<Record<string, boolean>>({});

  useEffect(() => {
    setPathInput(initialPath);
    setAppliedPath(initialPath);
    setLimit(COMMIT_PAGE_SIZE);
  }, [org, repo, initialRef, initialPath]);

  const loadCommits = useCallback(
    async (requestedLimit: number, requestedPath: string, isLoadMore: boolean) => {
      if (isLoadMore) {
        setLoadingMore(true);
      } else {
        setLoading(true);
      }
      setError(null);
      setNotFound(false);

      try {
        const res = await client.getRepoCommits(org, repo, {
          ref: initialRef || undefined,
          path: requestedPath || undefined,
          limit: requestedLimit,
        });
        setData(res);
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) {
          setNotFound(true);
          setData(null);
        } else {
          setError(err instanceof Error ? err.message : "Failed to load commit history");
        }
      } finally {
        setLoading(false);
        setLoadingMore(false);
      }
    },
    [client, initialRef, org, repo],
  );

  useEffect(() => {
    void loadCommits(limit, appliedPath, limit > COMMIT_PAGE_SIZE);
  }, [appliedPath, limit, loadCommits]);

  const navigateTo = useCallback(
    (target: string) => {
      if (onNavigate) {
        onNavigate(target);
      } else if (typeof window !== "undefined") {
        window.history.pushState(null, "", target);
      }
    },
    [onNavigate],
  );

  const handleApplyPath = (e: FormEvent) => {
    e.preventDefault();
    const trimmed = pathInput.trim();
    setLimit(COMMIT_PAGE_SIZE);
    setAppliedPath(trimmed);
  };

  const handleClearPath = () => {
    setPathInput("");
    setLimit(COMMIT_PAGE_SIZE);
    setAppliedPath("");
  };

  const copyOid = async (oid: string) => {
    try {
      await navigator.clipboard?.writeText(oid);
      setCopiedOid(oid);
      setTimeout(() => {
        setCopiedOid((prev) => (prev === oid ? null : prev));
      }, 1800);
    } catch {
      setCopiedOid(null);
    }
  };

  const toggleBody = (oid: string) => {
    setExpandedBodies((prev) => ({ ...prev, [oid]: !prev[oid] }));
  };

  if (loading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Loading commit history for {org}/{repo}…
      </div>
    );
  }

  if (notFound) {
    return (
      <EmptyState
        title={`Repository ${org}/${repo} not found`}
        description="This repository does not exist or you do not have access to view its commit history."
        action={
          <Button
            size="sm"
            variant="ghost"
            onClick={() => navigateTo(`/${encodeURIComponent(org)}/${encodeURIComponent(repo)}`)}
          >
            Back to repository
          </Button>
        }
      />
    );
  }

  const displayRef = data?.ref || initialRef || "main";
  const commits: VerifiedCommit[] = data?.commits ?? [];
  const totalCommits = data?.total_commits ?? commits.length;

  return (
    <div className="w-full space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle pb-3">
        <div className="flex flex-wrap items-center gap-2.5">
          <Button
            size="sm"
            variant="ghost"
            onClick={() =>
              navigateTo(
                initialRef
                  ? `/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/tree/${encodeURIComponent(displayRef)}`
                  : `/${encodeURIComponent(org)}/${encodeURIComponent(repo)}`,
              )
            }
          >
            ← Code
          </Button>
          <h1 className="font-display text-base font-semibold text-text-primary">
            Commits
          </h1>
          <Badge variant="core">{displayRef}</Badge>
          <span className="font-mono text-xs text-text-muted">
            {totalCommits} commit{totalCommits === 1 ? "" : "s"}
          </span>
        </div>

        <form onSubmit={handleApplyPath} className="flex flex-wrap items-center gap-2">
          <input
            type="search"
            aria-label="Filter commits by path"
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            placeholder="Filter by path (e.g. cmd/main.go)"
            className="w-60 rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-link"
          />
          <Button size="sm" variant="secondary" type="submit">
            Filter
          </Button>
          {appliedPath && (
            <Button size="sm" variant="ghost" type="button" onClick={handleClearPath}>
              Clear
            </Button>
          )}
        </form>
      </header>

      {error && (
        <div
          role="alert"
          className="rounded-md border border-rivet-terracotta/50 bg-rivet-terracotta/15 px-4 py-2.5 text-xs text-rivet-terracotta"
        >
          {error}
        </div>
      )}

      {commits.length === 0 ? (
        <EmptyState
          title="No commits found"
          description={
            appliedPath
              ? `No commits on ${displayRef} touch "${appliedPath}".`
              : `No commits recorded on ${displayRef} yet.`
          }
        />
      ) : (
        <section
          aria-label="Commit history"
          className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
        >
          <ul className="divide-y divide-border-subtle">
            {commits.map((commit) => {
              const shortOid = commit.short_oid || commit.oid.slice(0, 7);
              const isExpanded = Boolean(expandedBodies[commit.oid]);
              return (
                <li
                  key={commit.oid}
                  className="flex flex-col gap-2 px-4 py-3 transition-colors hover:bg-surface-elevated/35 sm:flex-row sm:items-start sm:justify-between"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-sm text-text-primary">
                        {commit.subject}
                      </span>
                      {commit.body && (
                        <button
                          type="button"
                          aria-expanded={isExpanded}
                          aria-label={`Toggle commit message body for ${shortOid}`}
                          onClick={() => toggleBody(commit.oid)}
                          className="cursor-pointer rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-text-muted hover:text-text-primary"
                        >
                          …
                        </button>
                      )}
                    </div>

                    {isExpanded && commit.body && (
                      <pre className="whitespace-pre-wrap rounded-md border border-border-subtle bg-canvas p-2.5 font-mono text-xs text-text-muted">
                        {commit.body}
                      </pre>
                    )}

                    <div className="flex flex-wrap items-center gap-2 text-xs text-text-muted">
                      <span
                        aria-hidden="true"
                        className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-full font-mono text-[10px] font-semibold text-basalt-950"
                        style={{ backgroundColor: avatarBg(commit.author_name || "stravin") }}
                      >
                        {initialsFor(commit.author_name || "ST")}
                      </span>
                      <span className="font-mono font-medium text-text-primary">
                        {commit.author_name}
                      </span>
                      {commit.author_time && (
                        <time dateTime={commit.author_time} title={commit.author_time}>
                          {formatRelativeTime(commit.author_time)}
                        </time>
                      )}
                    </div>
                  </div>

                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    <VerifiedBadge
                      status={commit.verification_status}
                      keyFingerprint={commit.key_fingerprint}
                      signerEmail={commit.author_email}
                      compact
                    />
                    <button
                      type="button"
                      onClick={() => void copyOid(commit.oid)}
                      aria-label={`Copy commit SHA ${shortOid}`}
                      title={commit.oid}
                      className="cursor-pointer rounded border border-border-subtle bg-canvas px-2 py-1 font-mono text-xs text-link transition-colors hover:border-link"
                    >
                      {copiedOid === commit.oid ? "Copied" : shortOid}
                    </button>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        navigateTo(
                          `/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/tree/${encodeURIComponent(commit.oid)}`,
                        )
                      }
                    >
                      Browse
                    </Button>
                  </div>
                </li>
              );
            })}
          </ul>
        </section>
      )}

      {data?.has_more && (
        <div className="flex justify-center pt-1">
          <Button
            size="sm"
            variant="secondary"
            disabled={loadingMore}
            onClick={() => setLimit((prev) => prev + COMMIT_PAGE_SIZE)}
          >
            {loadingMore ? "Loading more…" : "Load more commits"}
          </Button>
        </div>
      )}
    </div>
  );
}
