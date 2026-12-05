import { useMemo, useState, type MouseEvent as ReactMouseEvent } from "react";
import {
  trimReferenceSnippet,
  type BlobPanelMode,
  type CodeSymbol,
  type CodeSymbolKind,
  type MarkdownHeading,
  type SymbolReference,
} from "./fileSymbols";

export interface FileOutlineSymbolsPanelProps {
  mode: BlobPanelMode;
  org: string;
  repo: string;
  headings: MarkdownHeading[];
  symbols: CodeSymbol[];
  selectedSymbol: string | null;
  references: SymbolReference[];
  activeRefIndex: number;
  activeLine: number | null;
  onSelectLine: (line: number) => void;
  onSelectSymbol: (symbol: string, line?: number) => void;
  onBackToAllSymbols: () => void;
  onStepReference: (direction: -1 | 1) => void;
  onSelectReference?: (index: number, line: number) => void;
  onNavigate?: (path: string) => void;
  onClose: () => void;
  height?: number;
}

const SYMBOL_KIND_BADGE: Record<CodeSymbolKind, { label: string; className: string }> = {
  function: { label: "fn", className: "text-strata-teal" },
  method: { label: "m", className: "text-strata-teal" },
  class: { label: "C", className: "text-status-warning" },
  struct: { label: "S", className: "text-status-warning" },
  interface: { label: "I", className: "text-link" },
  type: { label: "T", className: "text-link" },
  enum: { label: "E", className: "text-status-warning" },
  trait: { label: "Tr", className: "text-link" },
  module: { label: "M", className: "text-text-muted" },
  const: { label: "K", className: "text-text-muted" },
  var: { label: "V", className: "text-text-muted" },
};

function CloseIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
    >
      <path d="M4 4l8 8M12 4l-8 8" />
    </svg>
  );
}

export function FileOutlineSymbolsPanel({
  mode,
  org,
  repo,
  headings,
  symbols,
  selectedSymbol,
  references,
  activeRefIndex,
  activeLine,
  onSelectLine,
  onSelectSymbol,
  onBackToAllSymbols,
  onStepReference,
  onSelectReference,
  onNavigate,
  onClose,
  height,
}: FileOutlineSymbolsPanelProps) {
  const [symbolFilter, setSymbolFilter] = useState("");
  const [inFileExpanded, setInFileExpanded] = useState(true);

  const minHeadingLevel = useMemo(() => {
    if (headings.length === 0) return 1;
    return headings.reduce((min, h) => Math.min(min, h.level), headings[0]?.level ?? 1);
  }, [headings]);

  const filteredSymbols = useMemo(() => {
    const q = symbolFilter.trim().toLowerCase();
    if (!q) return symbols;
    return symbols.filter(
      (sym) => sym.name.toLowerCase().includes(q) || sym.kind.toLowerCase().includes(q),
    );
  }, [symbols, symbolFilter]);

  const panelStyle = height !== undefined ? { maxHeight: `${height}px` } : undefined;

  if (mode === "outline") {
    return (
      <aside
        data-testid="file-outline-panel"
        aria-label="Outline"
        style={panelStyle}
        className="mt-4 flex max-h-[calc(100dvh-5.25rem)] w-full shrink-0 flex-col overflow-hidden rounded-lg border border-border-subtle bg-surface lg:sticky lg:top-16 lg:ml-4 lg:mt-0 lg:w-72 xl:w-80"
      >
        <header className="flex items-center justify-between gap-2 px-4 py-3">
          <h2 className="font-display text-sm font-semibold text-text-primary">Outline</h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close outline"
            title="Close outline"
            className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
          >
            <CloseIcon />
          </button>
        </header>

        <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
          {headings.length === 0 ? (
            <p className="px-2 py-3 text-xs text-text-muted">No headings found in this document.</p>
          ) : (
            <ul className="space-y-0.5">
              {headings.map((heading) => {
                const depth = Math.max(0, heading.level - minHeadingLevel);
                const isActive = activeLine === heading.line;
                return (
                  <li key={`${heading.line}-${heading.text}`}>
                    <button
                      type="button"
                      data-heading-level={heading.level}
                      data-heading-depth={depth}
                      onClick={() => onSelectLine(heading.line)}
                      style={{ paddingLeft: `${depth * 14 + 10}px` }}
                      className={`block w-full cursor-pointer rounded-md py-1.5 pr-2 text-left text-xs leading-snug transition-colors ${
                        isActive
                          ? "bg-surface-elevated font-medium text-text-primary"
                          : "text-text-secondary hover:bg-surface-elevated/60 hover:text-text-primary"
                      }`}
                    >
                      {heading.text}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </aside>
    );
  }

  // Code Symbols mode — Symbol Detail view
  if (selectedSymbol) {
    const refCountLabel = `${references.length} ${references.length === 1 ? "Reference" : "References"}`;
    const searchHref = `/search?q=${encodeURIComponent(`${selectedSymbol} repo:${org}/${repo}`)}`;

    const handleSearchClick = (e: ReactMouseEvent<HTMLAnchorElement>) => {
      if (!onNavigate) return;
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
      e.preventDefault();
      onNavigate(searchHref);
    };

    return (
      <aside
        data-testid="file-symbols-panel"
        data-symbols-view="detail"
        aria-label="Symbol details"
        style={panelStyle}
        className="mt-4 flex max-h-[calc(100dvh-5.25rem)] w-full shrink-0 flex-col overflow-hidden rounded-lg border border-border-subtle bg-surface lg:sticky lg:top-16 lg:ml-4 lg:mt-0 lg:w-72 xl:w-80"
      >
        <div className="px-4 py-3">
          <div className="flex items-center justify-between gap-2">
            <button
              type="button"
              onClick={onBackToAllSymbols}
              className="inline-flex cursor-pointer items-center gap-1.5 text-xs font-medium text-text-muted transition-colors hover:text-text-primary"
            >
              <span aria-hidden="true">←</span>
              <span>All symbols</span>
            </button>
            <button
              type="button"
              onClick={onClose}
              aria-label="Close symbols"
              title="Close symbols"
              className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
            >
              <CloseIcon />
            </button>
          </div>
          <div
            data-testid="selected-symbol-name"
            className="mt-2 break-all font-mono text-sm font-semibold text-text-primary"
          >
            {selectedSymbol}
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 border-t border-border-subtle px-4 py-2 text-xs">
          <div className="flex items-center gap-2">
            <span className="font-semibold text-text-primary">{refCountLabel}</span>
            <span className="text-text-muted">Search</span>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              aria-label="Previous reference"
              title="Previous reference"
              disabled={references.length === 0}
              onClick={() => onStepReference(-1)}
              className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40"
            >
              <svg
                aria-hidden="true"
                viewBox="0 0 16 16"
                width="12"
                height="12"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.75"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M4 10l4-4 4 4" />
              </svg>
            </button>
            <button
              type="button"
              aria-label="Next reference"
              title="Next reference"
              disabled={references.length === 0}
              onClick={() => onStepReference(1)}
              className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40"
            >
              <svg
                aria-hidden="true"
                viewBox="0 0 16 16"
                width="12"
                height="12"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.75"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M4 6l4 4 4-4" />
              </svg>
            </button>
          </div>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto border-t border-border-subtle">
          <button
            type="button"
            aria-expanded={inFileExpanded}
            onClick={() => setInFileExpanded((prev) => !prev)}
            className="flex w-full cursor-pointer items-center gap-1.5 px-4 py-2 text-left text-xs font-medium text-text-muted transition-colors hover:bg-surface-elevated/50 hover:text-text-primary"
          >
            <svg
              aria-hidden="true"
              viewBox="0 0 16 16"
              width="12"
              height="12"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.75"
              strokeLinecap="round"
              strokeLinejoin="round"
              className={`transition-transform ${inFileExpanded ? "rotate-0" : "-rotate-90"}`}
            >
              <path d="M4 6l4 4 4-4" />
            </svg>
            <span>In this file</span>
          </button>

          {inFileExpanded && (
            <div className="pb-2">
              {references.length === 0 ? (
                <p className="px-4 py-2 text-xs text-text-muted">No references in this file.</p>
              ) : (
                <ul className="space-y-0.5 px-2">
                  {references.map((ref, index) => {
                    const snippet = trimReferenceSnippet(ref.lineText, ref.matchStart, ref.matchEnd);
                    const isActive = index === activeRefIndex;
                    return (
                      <li key={`${ref.line}:${ref.column}`}>
                        <button
                          type="button"
                          data-reference-line={ref.line}
                          onClick={() => {
                            if (onSelectReference) {
                              onSelectReference(index, ref.line);
                            } else {
                              onSelectLine(ref.line);
                            }
                          }}
                          className={`flex w-full cursor-pointer items-baseline gap-2.5 rounded-md px-2 py-1 text-left font-mono text-xs transition-colors ${
                            isActive
                              ? "bg-surface-elevated text-text-primary"
                              : "text-text-secondary hover:bg-surface-elevated/60 hover:text-text-primary"
                          }`}
                        >
                          <span className="w-6 shrink-0 text-right text-[11px] text-text-muted">
                            {ref.line}
                          </span>
                          <span className="min-w-0 flex-1 truncate">
                            <span>{snippet.before}</span>
                            <mark className="rounded-sm bg-status-warning/25 px-0.5 text-inherit">
                              {snippet.match}
                            </mark>
                            <span>{snippet.after}</span>
                          </span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          )}
        </div>

        <div className="border-t border-border-subtle px-4 py-2.5">
          <a
            href={searchHref}
            onClick={handleSearchClick}
            className="inline-flex items-center gap-2 text-xs font-medium text-text-primary transition-colors hover:text-link hover:underline"
          >
            <svg
              aria-hidden="true"
              viewBox="0 0 16 16"
              width="14"
              height="14"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.6"
              strokeLinecap="round"
              strokeLinejoin="round"
              className="shrink-0 text-text-muted"
            >
              <circle cx="7" cy="7" r="4.5" />
              <path d="M10.5 10.5 14 14" />
            </svg>
            <span>Search for this symbol</span>
          </a>
        </div>
      </aside>
    );
  }

  // Code Symbols mode — All symbols view
  return (
    <aside
      data-testid="file-symbols-panel"
      data-symbols-view="list"
      aria-label="Symbols"
      style={panelStyle}
      className="mt-4 flex max-h-[calc(100dvh-5.25rem)] w-full shrink-0 flex-col overflow-hidden rounded-lg border border-border-subtle bg-surface lg:sticky lg:top-16 lg:ml-4 lg:mt-0 lg:w-72 xl:w-80"
    >
      <header className="flex items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
        <h2 className="font-display text-sm font-semibold text-text-primary">Symbols</h2>
        <button
          type="button"
          onClick={onClose}
          aria-label="Close symbols"
          title="Close symbols"
          className="inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
        >
          <CloseIcon />
        </button>
      </header>

      {symbols.length > 0 && (
        <div className="border-b border-border-subtle px-3 py-2">
          <input
            type="search"
            aria-label="Filter symbols"
            value={symbolFilter}
            onChange={(e) => setSymbolFilter(e.target.value)}
            placeholder="Filter symbols…"
            className="w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1 font-mono text-xs text-text-primary outline-none focus:border-link"
          />
        </div>
      )}

      <div className="min-h-0 flex-1 overflow-y-auto px-2 py-2">
        {filteredSymbols.length === 0 ? (
          <p className="px-2 py-3 text-xs text-text-muted">
            {symbols.length === 0
              ? "No symbols found in this file."
              : `No symbols matching "${symbolFilter}".`}
          </p>
        ) : (
          <ul className="space-y-0.5">
            {filteredSymbols.map((sym) => {
              const badge = SYMBOL_KIND_BADGE[sym.kind];
              return (
                <li key={`${sym.line}:${sym.name}`}>
                  <button
                    type="button"
                    data-symbol-name={sym.name}
                    data-symbol-kind={sym.kind}
                    onClick={() => onSelectSymbol(sym.name, sym.line)}
                    className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-surface-elevated"
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <span
                        title={sym.kind}
                        className={`inline-flex w-5 shrink-0 justify-center rounded bg-surface-elevated px-1 py-0.5 font-mono text-[10px] font-semibold ${badge.className}`}
                      >
                        {badge.label}
                      </span>
                      <span className="truncate font-mono text-text-primary">{sym.name}</span>
                    </span>
                    <span className="shrink-0 font-mono text-[11px] text-text-muted">
                      L{sym.line}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </aside>
  );
}
