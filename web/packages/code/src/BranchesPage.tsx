import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Badge,
  Button,
  CommitShaActions,
  EmptyState,
  apiClient,
  buildCodePath,
  buildCommitPath,
  clearPersistedRepoRef,
  encodePathSegments,
  formatDocumentTitle,
  getPersistedRepoRef,
  setPersistedRepoRef,
  shortenRefName,
  useDocumentTitle,
  useOptionalAuth,
  usePersistedRepoRef,
  type RefEntry,
  type StravinApiClient,
} from "@stravin/ui";

export interface BranchesPageProps {
  org: string;
  repo: string;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

export function BranchesPage({
  org,
  repo,
  onNavigate,
  client: clientProp,
}: BranchesPageProps) {
  const auth = useOptionalAuth();
  const client = clientProp ?? auth?.client ?? apiClient;
  useDocumentTitle(formatDocumentTitle(`${org}/${repo}`, "Branches"));

  const [branches, setBranches] = useState<RefEntry[]>([]);
  const [defaultBranch, setDefaultBranch] = useState<string>("main");
  const [filter, setFilter] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [confirmingBranch, setConfirmingBranch] = useState<string | null>(null);
  const [deletingBranch, setDeletingBranch] = useState<string | null>(null);

  const navigateTo = useCallback(
    (url: string) => {
      if (onNavigate) {
        onNavigate(url);
      } else if (typeof window !== "undefined") {
        window.history.pushState(null, "", url);
      }
    },
    [onNavigate],
  );

  const loadBranches = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const listed = await client.listRepoRefs(org, repo);
      const resolvedDefault = listed.default_branch || "main";
      setDefaultBranch(resolvedDefault);
      const branchRefs = (listed.refs ?? []).filter((r) => r.kind === "branch");
      setBranches(branchRefs);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load branches");
    } finally {
      setLoading(false);
    }
  }, [client, org, repo]);

  useEffect(() => {
    void loadBranches();
  }, [loadBranches]);

  const sortedBranches = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return [...branches]
      .filter((b) => (!q ? true : b.short_name.toLowerCase().includes(q)))
      .sort((a, b) => {
        const aDef = a.is_default || a.short_name === defaultBranch ? 0 : 1;
        const bDef = b.is_default || b.short_name === defaultBranch ? 0 : 1;
        if (aDef !== bDef) return aDef - bDef;
        return a.short_name.localeCompare(b.short_name);
      });
  }, [branches, defaultBranch, filter]);

  const handleDeleteBranch = async (branchName: string) => {
    setDeletingBranch(branchName);
    setError(null);
    setNotice(null);
    try {
      await client.deleteRepoBranch(`${org}/${repo}`, branchName);
      setBranches((prev) => prev.filter((b) => b.short_name !== branchName));
      if (getPersistedRepoRef(org, repo) === shortenRefName(branchName)) {
        clearPersistedRepoRef(org, repo);
      }
      setConfirmingBranch(null);
      setNotice(`Deleted branch ${branchName}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : `Failed to delete branch ${branchName}`);
      setConfirmingBranch(null);
    } finally {
      setDeletingBranch(null);
    }
  };

  const persistedRef = usePersistedRepoRef(org, repo);
  const repoBaseUrl = `/${encodePathSegments(org)}/${encodeURIComponent(repo)}`;
  const backToCodeUrl = persistedRef
    ? buildCodePath(org, repo, "tree", persistedRef, "", defaultBranch)
    : repoBaseUrl;

  return (
    <div className="w-full space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle pb-3">
        <div className="flex items-center gap-2.5">
          <Button size="sm" variant="ghost" onClick={() => navigateTo(backToCodeUrl)}>
            ← {org}/{repo}
          </Button>
          <h1 className="font-display text-lg font-semibold text-text-primary">Branches</h1>
          <Badge variant="neutral">{branches.length}</Badge>
        </div>

        <input
          type="search"
          aria-label="Filter branches"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Filter branches…"
          className="box-border h-8 w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-0 text-xs text-text-primary outline-none focus:border-link"
        />
      </div>

      {error && (
        <div
          role="alert"
          className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-4 py-2.5 text-xs text-accent-fg"
        >
          {error}
        </div>
      )}

      {notice && (
        <div
          role="status"
          className="rounded-md border border-strata-teal/40 bg-strata-teal/15 px-4 py-2.5 text-xs text-link"
        >
          {notice}
        </div>
      )}

      {loading ? (
        <div className="py-10 text-center text-sm text-text-muted">Loading branches…</div>
      ) : sortedBranches.length === 0 ? (
        <EmptyState
          title={filter ? `No branches matching "${filter}"` : "No branches found"}
          description={
            filter
              ? "Try a different branch name filter."
              : "Push a branch to this repository to see it listed here."
          }
        />
      ) : (
        <section
          aria-label="Repository branches"
          className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
        >
          <ul className="divide-y divide-border-subtle">
            {sortedBranches.map((branch) => {
              const isDefault = Boolean(branch.is_default || branch.short_name === defaultBranch);
              const isConfirming = confirmingBranch === branch.short_name;
              const isDeleting = deletingBranch === branch.short_name;
              const branchTreeUrl = isDefault
                ? repoBaseUrl
                : buildCodePath(org, repo, "tree", branch.short_name || branch.name);

              return (
                <li
                  key={branch.name || branch.short_name}
                  className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-xs transition-colors hover:bg-surface-elevated/40"
                >
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={() => {
                        setPersistedRepoRef(
                          org,
                          repo,
                          branch.short_name || branch.name,
                          defaultBranch,
                        );
                        navigateTo(branchTreeUrl);
                      }}
                      className="cursor-pointer truncate font-mono font-semibold text-link hover:underline"
                    >
                      {branch.short_name}
                    </button>
                    {isDefault && <Badge variant="neutral">default</Badge>}
                    {branch.target_oid && (
                      <CommitShaActions
                        org={org}
                        repo={repo}
                        oid={branch.target_oid}
                        showBrowse
                        onCommitClick={
                          onNavigate
                            ? () => navigateTo(buildCommitPath(org, repo, branch.target_oid))
                            : undefined
                        }
                        onBrowseClick={
                          onNavigate
                            ? () => navigateTo(buildCodePath(org, repo, "tree", branch.target_oid))
                            : undefined
                        }
                      />
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    {isDefault ? (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled
                        title="Cannot delete default branch"
                        aria-label={`Delete branch ${branch.short_name}`}
                      >
                        Delete
                      </Button>
                    ) : isConfirming ? (
                      <>
                        <Button
                          size="sm"
                          variant="danger"
                          disabled={isDeleting}
                          onClick={() => void handleDeleteBranch(branch.short_name)}
                        >
                          {isDeleting ? "Deleting…" : "Confirm delete"}
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={isDeleting}
                          onClick={() => setConfirmingBranch(null)}
                        >
                          Cancel
                        </Button>
                      </>
                    ) : (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={deletingBranch !== null}
                        aria-label={`Delete branch ${branch.short_name}`}
                        onClick={() => {
                          setError(null);
                          setNotice(null);
                          setConfirmingBranch(branch.short_name);
                        }}
                      >
                        Delete
                      </Button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        </section>
      )}
    </div>
  );
}
