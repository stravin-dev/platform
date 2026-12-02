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

export interface TagsPageProps {
  org: string;
  repo: string;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

export function TagsPage({
  org,
  repo,
  onNavigate,
  client: clientProp,
}: TagsPageProps) {
  const auth = useOptionalAuth();
  const client = clientProp ?? auth?.client ?? apiClient;
  useDocumentTitle(formatDocumentTitle(`${org}/${repo}`, "Tags"));

  const [tags, setTags] = useState<RefEntry[]>([]);
  const [filter, setFilter] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [confirmingTag, setConfirmingTag] = useState<string | null>(null);
  const [deletingTag, setDeletingTag] = useState<string | null>(null);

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

  const loadTags = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const listed = await client.listRepoRefs(org, repo);
      const tagRefs = (listed.refs ?? []).filter((r) => r.kind === "tag");
      setTags(tagRefs);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load tags");
    } finally {
      setLoading(false);
    }
  }, [client, org, repo]);

  useEffect(() => {
    void loadTags();
  }, [loadTags]);

  const sortedTags = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return [...tags]
      .filter((t) => (!q ? true : t.short_name.toLowerCase().includes(q)))
      .sort((a, b) => a.short_name.localeCompare(b.short_name));
  }, [tags, filter]);

  const handleDeleteTag = async (tagName: string) => {
    setDeletingTag(tagName);
    setError(null);
    setNotice(null);
    try {
      await client.deleteRepoTag(`${org}/${repo}`, tagName);
      setTags((prev) => prev.filter((t) => t.short_name !== tagName));
      if (getPersistedRepoRef(org, repo) === shortenRefName(tagName)) {
        clearPersistedRepoRef(org, repo);
      }
      setConfirmingTag(null);
      setNotice(`Deleted tag ${tagName}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : `Failed to delete tag ${tagName}`);
      setConfirmingTag(null);
    } finally {
      setDeletingTag(null);
    }
  };

  const persistedRef = usePersistedRepoRef(org, repo);
  const repoBaseUrl = `/${encodePathSegments(org)}/${encodeURIComponent(repo)}`;
  const backToCodeUrl = persistedRef
    ? buildCodePath(org, repo, "tree", persistedRef)
    : repoBaseUrl;

  return (
    <div className="w-full space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border-subtle pb-3">
        <div className="flex items-center gap-2.5">
          <Button size="sm" variant="ghost" onClick={() => navigateTo(backToCodeUrl)}>
            ← {org}/{repo}
          </Button>
          <h1 className="font-display text-lg font-semibold text-text-primary">Tags</h1>
          <Badge variant="neutral">{tags.length}</Badge>
        </div>

        <input
          type="search"
          aria-label="Filter tags"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Filter tags…"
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
        <div className="py-10 text-center text-sm text-text-muted">Loading tags…</div>
      ) : sortedTags.length === 0 ? (
        <EmptyState
          title={filter ? `No tags matching "${filter}"` : "No tags found"}
          description={
            filter
              ? "Try a different tag name filter."
              : "Push a tag to this repository to see it listed here."
          }
        />
      ) : (
        <section
          aria-label="Repository tags"
          className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
        >
          <ul className="divide-y divide-border-subtle">
            {sortedTags.map((tag) => {
              const isConfirming = confirmingTag === tag.short_name;
              const isDeleting = deletingTag === tag.short_name;
              const tagTreeUrl = buildCodePath(org, repo, "tree", tag.short_name || tag.name);

              return (
                <li
                  key={tag.name || tag.short_name}
                  className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-xs transition-colors hover:bg-surface-elevated/40"
                >
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={() => {
                        setPersistedRepoRef(org, repo, tag.short_name || tag.name);
                        navigateTo(tagTreeUrl);
                      }}
                      className="cursor-pointer truncate font-mono font-semibold text-link hover:underline"
                    >
                      {tag.short_name}
                    </button>
                    {tag.target_oid && (
                      <CommitShaActions
                        org={org}
                        repo={repo}
                        oid={tag.target_oid}
                        showBrowse
                        onCommitClick={
                          onNavigate
                            ? () => navigateTo(buildCommitPath(org, repo, tag.target_oid))
                            : undefined
                        }
                        onBrowseClick={
                          onNavigate
                            ? () => navigateTo(buildCodePath(org, repo, "tree", tag.target_oid))
                            : undefined
                        }
                      />
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    {isConfirming ? (
                      <>
                        <Button
                          size="sm"
                          variant="danger"
                          disabled={isDeleting}
                          onClick={() => void handleDeleteTag(tag.short_name)}
                        >
                          {isDeleting ? "Deleting…" : "Confirm delete"}
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={isDeleting}
                          onClick={() => setConfirmingTag(null)}
                        >
                          Cancel
                        </Button>
                      </>
                    ) : (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={deletingTag !== null}
                        aria-label={`Delete tag ${tag.short_name}`}
                        onClick={() => {
                          setError(null);
                          setNotice(null);
                          setConfirmingTag(tag.short_name);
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
