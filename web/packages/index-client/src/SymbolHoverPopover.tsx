import { useEffect, useState } from "react";
import {
  Badge,
  Button,
  useAuth,
  type SymbolDefinitionResponse,
  type SymbolHoverResponse,
  type SymbolLocation,
} from "@stravin/ui";

export interface SymbolHoverPopoverProps {
  repoId: string;
  path: string;
  symbol: string;
  line?: number;
  col?: number;
  commitOid?: string;
  fallbackCommitOid?: string;
  onClose: () => void;
  onSelectLocation?: (loc: SymbolLocation) => void;
}

export function SymbolHoverPopover({
  repoId,
  path,
  symbol,
  line,
  col,
  commitOid,
  fallbackCommitOid,
  onClose,
  onSelectLocation,
}: SymbolHoverPopoverProps) {
  const { client } = useAuth();
  const [hover, setHover] = useState<SymbolHoverResponse | null>(null);
  const [definition, setDefinition] = useState<SymbolDefinitionResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    setLoading(true);
    setError(null);

    const params = {
      repo_id: repoId,
      path,
      symbol: symbol.trim() || undefined,
      line,
      col,
      commit_oid: commitOid,
      fallback_commit_oid: fallbackCommitOid,
    };

    Promise.all([
      client.getSymbolHover(params),
      client.getSymbolDefinition(params).catch(() => null),
    ])
      .then(([hoverRes, defRes]) => {
        if (!active) return;
        setHover(hoverRes);
        setDefinition(defRes);
      })
      .catch((err) => {
        if (!active) return;
        setError(err instanceof Error ? err.message : "Symbol lookup unavailable");
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, [client, col, commitOid, fallbackCommitOid, line, path, repoId, symbol]);

  return (
    <div
      role="dialog"
      aria-label={`Symbol intelligence for ${symbol || path}`}
      data-testid="symbol-hover-popover"
      className="rounded-lg border border-accent-index/60 bg-slate-900 p-3 text-xs shadow-xl"
    >
      <div className="flex items-center justify-between gap-2 border-b border-border-subtle pb-2">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="index">Stravin Index</Badge>
          <span className="font-mono font-semibold text-limestone-50">
            {hover?.symbol_name || symbol || "Symbol"}
          </span>
          {hover?.kind && <Badge variant="neutral">{hover.kind}</Badge>}
          {hover?.freshness && hover.freshness !== "UNSPECIFIED" && (
            <Badge variant={hover.freshness === "EXACT" ? "success" : "warning"}>
              {hover.freshness}
            </Badge>
          )}
        </div>
        <Button size="sm" variant="ghost" onClick={onClose} aria-label="Close symbol popover">
          Close
        </Button>
      </div>

      <div className="mt-2.5 space-y-2.5">
        {loading ? (
          <p className="text-text-muted">Querying stravin-index…</p>
        ) : error ? (
          <p className="text-text-muted">{error}</p>
        ) : hover?.freshness === "UNINDEXED" || (!hover?.signature && !(definition?.locations.length)) ? (
          <p className="text-text-muted">
            No indexed symbol definition found for <code className="font-mono">{symbol || path}</code>.
          </p>
        ) : (
          <>
            {hover?.signature && (
              <pre className="overflow-x-auto rounded border border-border-subtle bg-basalt-950 px-2.5 py-2 font-mono text-[11px] text-accent-index">
                {hover.signature}
              </pre>
            )}
            {hover?.documentation_markdown && (
              <p className="whitespace-pre-wrap text-text-muted">
                {hover.documentation_markdown}
              </p>
            )}
            {definition && definition.locations.length > 0 && (
              <div className="space-y-1.5 border-t border-border-subtle pt-2">
                <p className="font-semibold text-text-muted">Go to definition</p>
                <ul className="space-y-1">
                  {definition.locations.map((loc, idx) => (
                    <li
                      key={`${loc.repo_id}:${loc.path}:${loc.start_line}:${idx}`}
                      className="flex flex-wrap items-center justify-between gap-2 rounded border border-border-subtle bg-canvas px-2 py-1.5"
                    >
                      <div className="min-w-0">
                        <span className="font-mono text-accent-index">
                          {loc.path}:{loc.start_line + 1}
                        </span>
                        {loc.preview_line && (
                          <p className="truncate font-mono text-[11px] text-text-muted">
                            {loc.preview_line}
                          </p>
                        )}
                      </div>
                      {onSelectLocation && (
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => onSelectLocation(loc)}
                        >
                          Jump
                        </Button>
                      )}
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
