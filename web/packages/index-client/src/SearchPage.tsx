import { useState, type FormEvent } from "react";
import {
  Badge,
  Button,
  EmptyState,
  Panel,
  useAuth,
  type CodeSearchHit,
  type SearchMatchLine,
} from "@stravin/ui";

export interface SearchPageProps {
  repoId?: string;
}

function HighlightedSnippet({ line }: { line: SearchMatchLine }) {
  const text = line.line_text || line.snippet || "";
  const start = Math.max(0, Math.min(line.match_start_col, text.length));
  const end = Math.max(start, Math.min(line.match_end_col, text.length));

  if (end <= start) {
    return <span className="font-mono text-xs text-text-primary">{text}</span>;
  }

  return (
    <span className="font-mono text-xs text-text-primary">
      <span>{text.slice(0, start)}</span>
      <mark className="rounded bg-accent-index/30 px-0.5 text-text-primary">
        {text.slice(start, end)}
      </mark>
      <span>{text.slice(end)}</span>
    </span>
  );
}

export function SearchPage({ repoId }: SearchPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const [query, setQuery] = useState("");
  const [pathGlob, setPathGlob] = useState("");
  const [language, setLanguage] = useState("");
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [regex, setRegex] = useState(false);
  const [scopeToRepo, setScopeToRepo] = useState(Boolean(repoId));

  const [hits, setHits] = useState<CodeSearchHit[]>([]);
  const [totalMatches, setTotalMatches] = useState(0);
  const [hasSearched, setHasSearched] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  if (!session.authenticated) {
    return (
      <EmptyState
        title="Sign in to search code"
        description="Authenticate with stravin-auth to run tenant-isolated trigram code search via stravin-index."
        action={
          <Button variant="primary" onClick={() => openAuthModal("signin")}>
            Sign in
          </Button>
        }
      />
    );
  }

  const handleSearch = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = query.trim();
    if (!trimmed) return;
    setLoading(true);
    setError(null);
    setHasSearched(true);
    try {
      const res = await client.searchCode({
        q: trimmed,
        repo_id: scopeToRepo && repoId ? repoId : undefined,
        path_glob: pathGlob.trim() || undefined,
        language: language.trim() || undefined,
        case_sensitive: caseSensitive,
        regex,
        limit: 50,
      });
      setHits(res.hits);
      setTotalMatches(res.total_match_count);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Code search failed");
      setHits([]);
      setTotalMatches(0);
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="w-full space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3">
        <div>
          <h1 className="font-display text-lg font-semibold text-text-primary">
            Code Search
          </h1>
          <p className="text-xs text-text-muted">
            Trigram full-text &amp; symbol search powered by{" "}
            <code className="font-mono text-accent-index">stravin-index</code>.
          </p>
        </div>
        <Badge variant="index">Stravin Index</Badge>
      </header>

      <Panel
        title="Search Repository Index"
        description="Search across indexed files with optional path globs, language filters, and regex matching."
      >
        <form onSubmit={handleSearch} className="space-y-3">
          <div className="flex flex-wrap gap-2">
            <label htmlFor="index-search-query" className="sr-only">
              Search query
            </label>
            <input
              id="index-search-query"
              type="search"
              required
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search symbols, functions, or literals (e.g. NewHandler)…"
              className="min-w-[16rem] flex-1 rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary outline-none focus:border-accent-index focus:ring-1 focus:ring-accent-index"
            />
            <Button type="submit" variant="primary" disabled={loading}>
              {loading ? "Searching…" : "Search"}
            </Button>
          </div>

          <div className="grid gap-3 text-xs sm:grid-cols-2 lg:grid-cols-4">
            <div>
              <label htmlFor="index-path-glob" className="block text-text-muted">
                Path glob
              </label>
              <input
                id="index-path-glob"
                value={pathGlob}
                onChange={(e) => setPathGlob(e.target.value)}
                placeholder="internal/**/*.go"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-accent-index"
              />
            </div>

            <div>
              <label htmlFor="index-language" className="block text-text-muted">
                Language
              </label>
              <input
                id="index-language"
                value={language}
                onChange={(e) => setLanguage(e.target.value)}
                placeholder="go, typescript, rust"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-accent-index"
              />
            </div>

            <div className="flex items-end gap-4 pb-1">
              <label className="flex cursor-pointer items-center gap-1.5 text-text-muted">
                <input
                  type="checkbox"
                  checked={caseSensitive}
                  onChange={(e) => setCaseSensitive(e.target.checked)}
                  className="accent-accent-index"
                />
                Case sensitive
              </label>
              <label className="flex cursor-pointer items-center gap-1.5 text-text-muted">
                <input
                  type="checkbox"
                  checked={regex}
                  onChange={(e) => setRegex(e.target.checked)}
                  className="accent-accent-index"
                />
                Regex
              </label>
            </div>

            {repoId && (
              <div className="flex items-end pb-1">
                <label className="flex cursor-pointer items-center gap-1.5 text-text-muted">
                  <input
                    type="checkbox"
                    checked={scopeToRepo}
                    onChange={(e) => setScopeToRepo(e.target.checked)}
                    className="accent-accent-index"
                  />
                  Scope to <code className="font-mono text-accent-index">{repoId}</code>
                </label>
              </div>
            )}
          </div>
        </form>
      </Panel>

      {error && (
        <p role="alert" className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg">
          {error}
        </p>
      )}

      {hasSearched && !loading && !error && (
        <div className="space-y-3">
          <div className="flex items-center justify-between text-xs text-text-muted">
            <span>
              {totalMatches} match{totalMatches === 1 ? "" : "es"} across {hits.length} file
              {hits.length === 1 ? "" : "s"}
            </span>
          </div>

          {hits.length === 0 ? (
            <EmptyState
              title="No matching code found"
              description="Try a broader trigram query or remove path/language filters."
            />
          ) : (
            hits.map((hit) => {
              const branchLabel = hit.ref_name.replace(/^refs\/heads\//, "");
              return (
              <article
                key={`${hit.repo_id}:${hit.ref_name}:${hit.path}:${hit.commit_oid}`}
                className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
              >
                <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface/70 px-3 py-2 text-xs">
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="font-mono text-accent-index">{hit.repo_id}</span>
                    <span className="text-text-muted">/</span>
                    <span className="truncate font-mono font-medium text-text-primary">
                      {hit.path}
                    </span>
                  </div>
                  <div className="flex items-center gap-2">
                    {hit.language && <Badge variant="index">{hit.language}</Badge>}
                    {branchLabel && <Badge variant="neutral">{branchLabel}</Badge>}
                  </div>
                </header>

                <ul className="divide-y divide-border-subtle/50 bg-canvas">
                  {hit.lines.map((line) => (
                    <li
                      key={`${hit.path}:${line.line_number}`}
                      className="flex items-start gap-3 px-3 py-1.5 hover:bg-surface-elevated/50"
                    >
                      <span className="w-10 shrink-0 select-none text-right font-mono text-[11px] text-text-muted">
                        {line.line_number}
                      </span>
                      <div className="min-w-0 flex-1 overflow-x-auto whitespace-pre">
                        <HighlightedSnippet line={line} />
                      </div>
                    </li>
                  ))}
                </ul>
              </article>
              );
            })
          )}
        </div>
      )}
    </div>
  );
}

export default SearchPage;
