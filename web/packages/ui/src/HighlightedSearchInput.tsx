import {
  forwardRef,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  type InputHTMLAttributes,
  type MutableRefObject,
  type UIEvent,
} from "react";

export const SEARCH_QUALIFIER_KEYS = [
  "repo",
  "org",
  "lang",
  "path",
  "branch",
  "state",
  "status",
  "type",
] as const;

export type SearchQualifierKey = (typeof SEARCH_QUALIFIER_KEYS)[number];

const KNOWN_QUALIFIER_SET: ReadonlySet<string> = new Set(SEARCH_QUALIFIER_KEYS);

export type SearchQueryToken =
  | {
      kind: "qualifier";
      raw: string;
      /** Exact prefix including optional `-`, original-case key, and `:`, e.g. `repo:` or `-lang:`. */
      prefix: string;
      /** Normalized lowercase qualifier key. */
      key: SearchQualifierKey;
      /** Exact value slice after `:` (may include surrounding quotes or be empty while typing). */
      value: string;
      negated: boolean;
    }
  | {
      kind: "text";
      raw: string;
    }
  | {
      kind: "whitespace";
      raw: string;
    };

const QUALIFIER_PREFIX_RE = /^(-)?([a-zA-Z]+):/;

/**
 * Tokenizes a Stravin search query into exact character-preserving tokens
 * (`qualifier`, `text`, `whitespace`) so joining `token.raw` always reproduces `raw`.
 */
export function tokenizeSearchQuery(raw: string): SearchQueryToken[] {
  if (!raw) return [];

  const tokens: SearchQueryToken[] = [];
  let i = 0;

  while (i < raw.length) {
    // 1. Whitespace run
    if (/\s/.test(raw[i]!)) {
      const start = i;
      while (i < raw.length && /\s/.test(raw[i]!)) {
        i += 1;
      }
      tokens.push({ kind: "whitespace", raw: raw.slice(start, i) });
      continue;
    }

    // 2. Check for known qualifier at token boundary
    const slice = raw.slice(i);
    const match = QUALIFIER_PREFIX_RE.exec(slice);
    const rawKey = match?.[2]?.toLowerCase();

    if (match && rawKey && KNOWN_QUALIFIER_SET.has(rawKey)) {
      const prefix = match[0];
      const negated = Boolean(match[1]);
      const valStart = i + prefix.length;
      let valEnd = valStart;

      if (valStart < raw.length && raw[valStart] === '"') {
        // Quoted value: advance past opening quote to matching unescaped closing quote or end.
        valEnd = valStart + 1;
        while (valEnd < raw.length) {
          if (raw[valEnd] === "\\" && valEnd + 1 < raw.length) {
            valEnd += 2;
            continue;
          }
          if (raw[valEnd] === '"') {
            valEnd += 1;
            break;
          }
          valEnd += 1;
        }
      } else {
        while (valEnd < raw.length && !/\s/.test(raw[valEnd]!)) {
          valEnd += 1;
        }
      }

      const value = raw.slice(valStart, valEnd);
      tokens.push({
        kind: "qualifier",
        raw: raw.slice(i, valEnd),
        prefix,
        key: rawKey as SearchQualifierKey,
        value,
        negated,
      });
      i = valEnd;
      continue;
    }

    // 3. Plain text token up to next whitespace
    const start = i;
    while (i < raw.length && !/\s/.test(raw[i]!)) {
      i += 1;
    }
    tokens.push({ kind: "text", raw: raw.slice(start, i) });
  }

  return tokens;
}

export interface HighlightedSearchQueryProps {
  query: string;
  className?: string;
}

/**
 * Renders a search query with inline syntax highlighting for known filter qualifiers.
 * Preserves exact character advance widths (no horizontal padding/margins on tokens)
 * so it can also act as a pixel-aligned mirror layer behind `<HighlightedSearchInput>`.
 */
export function HighlightedSearchQuery({
  query,
  className = "",
}: HighlightedSearchQueryProps) {
  const tokens = useMemo(() => tokenizeSearchQuery(query), [query]);

  return (
    <span className={className ? `whitespace-pre ${className}` : "whitespace-pre"}>
      {tokens.map((token, idx) => {
        if (token.kind === "whitespace") {
          return (
            <span key={idx} data-search-token="whitespace">
              {token.raw}
            </span>
          );
        }
        if (token.kind === "qualifier") {
          return (
            <span
              key={idx}
              data-search-token="qualifier"
              data-qualifier-key={token.key}
              data-qualifier-negated={token.negated ? "true" : undefined}
              className="rounded-[3px] bg-[var(--search-qualifier-bg)]"
            >
              <span
                data-search-token-part="key"
                className="text-[var(--search-qualifier-key)]"
              >
                {token.prefix}
              </span>
              {token.value && (
                <span
                  data-search-token-part="value"
                  className="text-[var(--search-qualifier-value)]"
                >
                  {token.value}
                </span>
              )}
            </span>
          );
        }
        return (
          <span key={idx} data-search-token="text" className="text-text-primary">
            {token.raw}
          </span>
        );
      })}
    </span>
  );
}

export interface HighlightedSearchInputProps
  extends Omit<InputHTMLAttributes<HTMLInputElement>, "type" | "value"> {
  value: string;
  /** Optional classes for the outer wrapper container (e.g., sizing, border, background, padding). */
  containerClassName?: string;
}

/**
 * Native `<input type="text">` layered directly over a scroll-synchronized
 * `<HighlightedSearchQuery>` mirror for zero-latency inline filter syntax highlighting.
 */
export const HighlightedSearchInput = forwardRef<
  HTMLInputElement,
  HighlightedSearchInputProps
>(function HighlightedSearchInput(
  {
    value,
    containerClassName = "",
    className = "",
    onScroll,
    onInput,
    onKeyUp,
    onClick,
    onSelect,
    ...rest
  },
  forwardedRef,
) {
  const localInputRef = useRef<HTMLInputElement | null>(null);
  const mirrorRef = useRef<HTMLDivElement | null>(null);

  const setInputRef = useCallback(
    (node: HTMLInputElement | null) => {
      localInputRef.current = node;
      if (typeof forwardedRef === "function") {
        forwardedRef(node);
      } else if (forwardedRef) {
        (forwardedRef as MutableRefObject<HTMLInputElement | null>).current = node;
      }
    },
    [forwardedRef],
  );

  const syncScroll = useCallback(() => {
    if (localInputRef.current && mirrorRef.current) {
      mirrorRef.current.scrollLeft = localInputRef.current.scrollLeft;
    }
  }, []);

  useEffect(() => {
    syncScroll();
  }, [value, syncScroll]);

  const handleScroll = useCallback(
    (event: UIEvent<HTMLInputElement>) => {
      syncScroll();
      onScroll?.(event);
    },
    [onScroll, syncScroll],
  );

  const typographyClasses = className
    ? `font-mono text-sm leading-5 ${className}`
    : "font-mono text-sm leading-5";

  return (
    <div className={containerClassName ? `relative flex items-center ${containerClassName}` : "relative flex min-w-0 flex-1 items-center"}>
      <div className="relative min-w-0 flex-1 overflow-hidden">
        <div
          ref={mirrorRef}
          aria-hidden="true"
          data-testid="highlighted-search-mirror"
          className={`pointer-events-none absolute inset-0 overflow-hidden whitespace-pre select-none ${typographyClasses}`}
        >
          <HighlightedSearchQuery query={value} />
        </div>
        <input
          {...rest}
          ref={setInputRef}
          type="text"
          value={value}
          onScroll={handleScroll}
          onInput={(event) => {
            syncScroll();
            onInput?.(event);
          }}
          onKeyUp={(event) => {
            syncScroll();
            onKeyUp?.(event);
          }}
          onClick={(event) => {
            syncScroll();
            onClick?.(event);
          }}
          onSelect={(event) => {
            syncScroll();
            onSelect?.(event);
          }}
          className={`relative z-10 block w-full min-w-0 bg-transparent p-0 text-transparent caret-text-primary outline-none selection:bg-link/30 placeholder:font-sans placeholder:text-text-muted ${typographyClasses}`}
        />
      </div>
    </div>
  );
});
