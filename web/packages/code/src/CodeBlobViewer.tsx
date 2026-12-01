import { useCallback, useEffect, useMemo, useRef, type MouseEvent as ReactMouseEvent } from "react";
import { getFiletypeFromFileName, type SupportedLanguages, type TokenEventBase } from "@pierre/diffs";
import { File } from "@pierre/diffs/react";
import { Badge, type RepoBlobResponse, type ResolvedTheme } from "@stravin/ui";
import { IDENTIFIER_PATTERN, extractIdentifierAtOffset } from "./fileSymbols";

const WELL_KNOWN_FILENAMES: Record<string, SupportedLanguages> = {
  makefile: "makefile",
  gnumakefile: "makefile",
  bsdmakefile: "makefile",
  dockerfile: "dockerfile",
  containerfile: "dockerfile",
  jenkinsfile: "groovy",
  vagrantfile: "ruby",
  gemfile: "ruby",
  rakefile: "ruby",
  podfile: "ruby",
  fastfile: "ruby",
  "go.mod": "go",
  "go.sum": "go",
  "go.work": "go",
  "cargo.toml": "toml",
  "cargo.lock": "toml",
  "pyproject.toml": "toml",
  "zensical.toml": "toml",
  "cmakelists.txt": "cmake",
  ".gitignore": "ini",
  ".gitattributes": "ini",
  ".gitmodules": "ini",
  ".dockerignore": "ini",
  ".npmignore": "ini",
  ".editorconfig": "ini",
  ".env": "dotenv",
  ".bashrc": "bash",
  ".bash_profile": "bash",
  ".zshrc": "zsh",
  ".zprofile": "zsh",
  ".profile": "shellscript",
  procfile: "yaml",
};

/**
 * Resolves a Shiki / @pierre/diffs language identifier from well-known filenames,
 * filename prefixes (e.g. Dockerfile.prod, .env.local), or file extensions.
 */
export function detectCodeLanguage(filePath: string): SupportedLanguages {
  const baseName = filePath.split(/[/\\]/).pop() ?? filePath;
  const lower = baseName.toLowerCase();

  const exact = WELL_KNOWN_FILENAMES[lower];
  if (exact) return exact;

  if (lower.startsWith("dockerfile.") || lower.startsWith("containerfile.")) {
    return "dockerfile";
  }
  if (lower.startsWith("makefile.") || lower.startsWith("gnumakefile.")) {
    return "makefile";
  }
  if (lower.startsWith(".env.")) {
    return "dotenv";
  }

  return getFiletypeFromFileName(filePath);
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

function isWordChar(ch: string | undefined): boolean {
  if (!ch) return false;
  const code = ch.charCodeAt(0);
  return (
    (code >= 48 && code <= 57) ||
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122) ||
    code === 95
  );
}

function buildSymbolHighlightCSS(theme: ResolvedTheme): string {
  const bg = theme === "dark" ? "rgba(212, 163, 75, 0.28)" : "rgba(217, 163, 45, 0.30)";
  const activeBg = theme === "dark" ? "rgba(212, 163, 75, 0.45)" : "rgba(217, 163, 45, 0.48)";
  const activeOutline = theme === "dark" ? "rgba(212, 163, 75, 0.85)" : "rgba(180, 128, 24, 0.85)";
  return `
mark[data-stravin-symbol-match] {
  background-color: ${bg};
  color: inherit;
  border-radius: 2px;
  padding: 0;
}
mark[data-stravin-symbol-match="active"] {
  background-color: ${activeBg};
  outline: 1px solid ${activeOutline};
}
`;
}

function getHighlightTargetRoot(container: HTMLElement): ParentNode {
  const diffsEl = container.querySelector("diffs-container");
  const shadow = diffsEl?.shadowRoot;
  if (shadow) {
    return shadow.querySelector("[data-code]") ?? shadow.querySelector("pre") ?? shadow;
  }
  return container.querySelector("pre") ?? container;
}

function unwrapSymbolHighlights(root: ParentNode): void {
  const marks = root.querySelectorAll("mark[data-stravin-symbol-match]");
  const parents = new Set<Node>();
  marks.forEach((mark) => {
    const parent = mark.parentNode;
    if (!parent) return;
    parents.add(parent);
    const text = document.createTextNode(mark.textContent ?? "");
    parent.replaceChild(text, mark);
  });
  parents.forEach((parent) => {
    if (typeof parent.normalize === "function") {
      parent.normalize();
    }
  });
}

function getLineNumberForNode(node: Node): number | null {
  let current: Node | null = node;
  while (current) {
    if (current instanceof HTMLElement) {
      const attr = current.getAttribute("data-line");
      if (attr) {
        const parsed = Number.parseInt(attr, 10);
        if (!Number.isNaN(parsed)) return parsed;
      }
    }
    current = current.parentNode;
  }
  return null;
}

function applySymbolHighlights(
  container: HTMLElement,
  symbol: string | null | undefined,
  activeLine: number | null | undefined,
  theme: ResolvedTheme,
): void {
  const targetRoot = getHighlightTargetRoot(container);
  unwrapSymbolHighlights(targetRoot);

  if (!symbol || !IDENTIFIER_PATTERN.test(symbol)) return;

  const walker = document.createTreeWalker(targetRoot, NodeFilter.SHOW_TEXT);
  const textNodes: Text[] = [];
  let current = walker.nextNode();
  while (current) {
    const parentEl = current.parentElement;
    if (
      parentEl &&
      !parentEl.closest("[data-column-number], style, script, svg") &&
      (current.nodeValue?.includes(symbol) ?? false)
    ) {
      textNodes.push(current as Text);
    }
    current = walker.nextNode();
  }

  const symbolLen = symbol.length;
  const bg = theme === "dark" ? "rgba(212, 163, 75, 0.28)" : "rgba(217, 163, 45, 0.30)";
  const activeBg = theme === "dark" ? "rgba(212, 163, 75, 0.45)" : "rgba(217, 163, 45, 0.48)";

  for (const textNode of textNodes) {
    const value = textNode.nodeValue ?? "";
    const ranges: Array<{ start: number; end: number }> = [];
    let searchFrom = 0;

    while (searchFrom <= value.length - symbolLen) {
      const idx = value.indexOf(symbol, searchFrom);
      if (idx === -1) break;
      const beforeChar = idx > 0 ? value[idx - 1] : undefined;
      const afterChar = idx + symbolLen < value.length ? value[idx + symbolLen] : undefined;
      if (!isWordChar(beforeChar) && !isWordChar(afterChar)) {
        ranges.push({ start: idx, end: idx + symbolLen });
      }
      searchFrom = idx + symbolLen;
    }

    if (ranges.length === 0) continue;

    const lineNum = getLineNumberForNode(textNode);
    const isActiveLine = activeLine != null && lineNum === activeLine;
    const frag = document.createDocumentFragment();
    let cursor = 0;

    for (const range of ranges) {
      if (range.start > cursor) {
        frag.appendChild(document.createTextNode(value.slice(cursor, range.start)));
      }
      const mark = document.createElement("mark");
      mark.setAttribute("data-stravin-symbol-match", isActiveLine ? "active" : "true");
      mark.setAttribute("data-symbol", symbol);
      mark.style.backgroundColor = isActiveLine ? activeBg : bg;
      mark.style.color = "inherit";
      mark.style.borderRadius = "2px";
      mark.textContent = value.slice(range.start, range.end);
      frag.appendChild(mark);
      cursor = range.end;
    }

    if (cursor < value.length) {
      frag.appendChild(document.createTextNode(value.slice(cursor)));
    }

    textNode.parentNode?.replaceChild(frag, textNode);
  }
}

interface CaretPositionLike {
  offsetNode: Node | null;
  offset: number;
}

type DocumentWithCaretPosition = Document & {
  caretPositionFromPoint?: (
    x: number,
    y: number,
    options?: { shadowRoots?: ShadowRoot[] },
  ) => CaretPositionLike | null;
  caretRangeFromPoint?: (x: number, y: number) => Range | null;
};

function extractSymbolAtPoint(
  clientX: number,
  clientY: number,
  shadowRoot: ShadowRoot | null | undefined,
): string | null {
  const doc = document as DocumentWithCaretPosition;

  if (typeof doc.caretPositionFromPoint === "function") {
    try {
      const pos = shadowRoot
        ? doc.caretPositionFromPoint(clientX, clientY, { shadowRoots: [shadowRoot] })
        : doc.caretPositionFromPoint(clientX, clientY);
      if (pos?.offsetNode?.nodeType === Node.TEXT_NODE) {
        const sym = extractIdentifierAtOffset(pos.offsetNode.textContent ?? "", pos.offset);
        if (sym) return sym;
      }
    } catch {
      // Fall through to caretRangeFromPoint
    }
  }

  if (typeof doc.caretRangeFromPoint === "function") {
    try {
      const range = doc.caretRangeFromPoint(clientX, clientY);
      if (range?.startContainer?.nodeType === Node.TEXT_NODE) {
        const sym = extractIdentifierAtOffset(
          range.startContainer.textContent ?? "",
          range.startOffset,
        );
        if (sym) return sym;
      }
    } catch {
      // Fall through
    }
  }

  return null;
}

export interface CodeBlobViewerProps {
  blob: RepoBlobResponse;
  rawUrl: string;
  resolvedTheme: ResolvedTheme;
  highlightedSymbol?: string | null;
  activeLine?: number | null;
  onSymbolClick?: (symbol: string, line?: number) => void;
}

export function CodeBlobViewer({
  blob,
  rawUrl,
  resolvedTheme,
  highlightedSymbol = null,
  activeLine = null,
  onSymbolClick,
}: CodeBlobViewerProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const highlightedSymbolRef = useRef<string | null>(highlightedSymbol);
  const activeLineRef = useRef<number | null>(activeLine);
  const resolvedThemeRef = useRef<ResolvedTheme>(resolvedTheme);
  const onSymbolClickRef = useRef(onSymbolClick);
  const lastHandledEventRef = useRef<Event | null>(null);

  highlightedSymbolRef.current = highlightedSymbol;
  activeLineRef.current = activeLine;
  resolvedThemeRef.current = resolvedTheme;
  onSymbolClickRef.current = onSymbolClick;

  const lang = useMemo(() => detectCodeLanguage(blob.path), [blob.path]);

  const fileContents = useMemo(
    () => ({
      name: blob.path,
      contents: blob.content ?? "",
      lang,
      cacheKey: `${blob.oid}:${blob.path}`,
    }),
    [blob.content, blob.oid, blob.path, lang],
  );

  const selectedLines = useMemo(
    () => (activeLine != null ? { start: activeLine, end: activeLine } : null),
    [activeLine],
  );

  const handleTokenClick = useCallback((props: TokenEventBase, event: MouseEvent) => {
    const callback = onSymbolClickRef.current;
    if (!callback) return;

    const selectionText = window.getSelection?.()?.toString().trim() ?? "";
    if (selectionText.length > 0 && !IDENTIFIER_PATTERN.test(selectionText)) {
      return;
    }

    const container = containerRef.current;
    const shadowRoot = container?.querySelector("diffs-container")?.shadowRoot;

    const atPoint = extractSymbolAtPoint(event.clientX, event.clientY, shadowRoot);
    const trimmedToken = props.tokenText.trim();
    const candidate = atPoint ?? (IDENTIFIER_PATTERN.test(trimmedToken) ? trimmedToken : null);
    if (!candidate) return;

    lastHandledEventRef.current = event;
    callback(candidate, props.lineNumber);
  }, []);

  const handlePostRender = useCallback(() => {
    const container = containerRef.current;
    if (!container) return;
    applySymbolHighlights(
      container,
      highlightedSymbolRef.current,
      activeLineRef.current,
      resolvedThemeRef.current,
    );
  }, []);

  const fileOptions = useMemo(
    () => ({
      themeType: resolvedTheme,
      disableFileHeader: true,
      overflow: "scroll" as const,
      unsafeCSS: buildSymbolHighlightCSS(resolvedTheme),
      onPostRender: handlePostRender,
      onTokenClick: onSymbolClick ? handleTokenClick : undefined,
    }),
    [resolvedTheme, handlePostRender, handleTokenClick, onSymbolClick],
  );

  // Re-apply full-file symbol highlights whenever the symbol, active line, or file changes
  useEffect(() => {
    const container = containerRef.current;
    if (!container || blob.is_binary || blob.is_svg) return;
    applySymbolHighlights(container, highlightedSymbol, activeLine, resolvedTheme);
  }, [highlightedSymbol, activeLine, resolvedTheme, blob.oid, blob.path, blob.content, blob.is_binary, blob.is_svg]);

  // Smoothly scroll the navigated line into view
  useEffect(() => {
    if (activeLine == null) return;
    const container = containerRef.current;
    if (!container) return;

    const shadowRoot = container.querySelector("diffs-container")?.shadowRoot;
    const lineEl =
      shadowRoot?.querySelector(`[data-line="${activeLine}"]`) ??
      container.querySelector(`[data-line="${activeLine}"]`);

    if (lineEl instanceof HTMLElement && typeof lineEl.scrollIntoView === "function") {
      lineEl.scrollIntoView({ block: "center", behavior: "smooth" });
    }
  }, [activeLine, blob.oid, blob.path]);

  const handleContainerClick = useCallback((event: ReactMouseEvent<HTMLDivElement>) => {
    const callback = onSymbolClickRef.current;
    if (!callback) return;
    if (lastHandledEventRef.current === event.nativeEvent) return;

    const selection = window.getSelection?.();
    const selectionText = selection?.toString().trim() ?? "";
    if (selectionText.length > 0 && !IDENTIFIER_PATTERN.test(selectionText)) {
      return;
    }

    const composedTarget = (event.nativeEvent.composedPath?.()[0] ?? event.target) as Node | null;
    if (
      composedTarget instanceof HTMLElement &&
      composedTarget.closest("[data-column-number], a, button")
    ) {
      return;
    }

    const container = containerRef.current;
    const shadowRoot = container?.querySelector("diffs-container")?.shadowRoot;

    let symbol = extractSymbolAtPoint(event.clientX, event.clientY, shadowRoot);

    if (!symbol && selection && selection.isCollapsed && selection.anchorNode?.nodeType === Node.TEXT_NODE) {
      symbol = extractIdentifierAtOffset(
        selection.anchorNode.textContent ?? "",
        selection.anchorOffset,
      );
    }

    if (!symbol && composedTarget instanceof HTMLElement) {
      const directText = composedTarget.textContent?.trim() ?? "";
      if (IDENTIFIER_PATTERN.test(directText)) {
        symbol = directText;
      }
    }

    if (!symbol) return;

    const lineNum = composedTarget ? getLineNumberForNode(composedTarget) : null;
    lastHandledEventRef.current = event.nativeEvent;
    callback(symbol, lineNum ?? undefined);
  }, []);

  if (blob.is_binary || blob.is_svg) {
    return (
      <div
        data-testid="binary-metadata-renderer"
        className="flex flex-col items-center justify-center gap-3 px-6 py-10 text-center"
      >
        <Badge variant="neutral">
          {blob.is_svg ? "SVG (Sandboxed Download Only)" : "Binary File"}
        </Badge>
        <p className="text-xs text-text-muted">
          {blob.is_svg
            ? "Inline SVG rendering is disabled for security. Download the raw file to inspect it locally."
            : `Binary file (${blob.content_type || "application/octet-stream"}, ${formatBytes(blob.size_bytes)}) cannot be previewed inline.`}
        </p>
        <a
          href={rawUrl}
          download={blob.name}
          rel="noopener noreferrer"
          className="inline-flex items-center rounded-md bg-strata-teal px-3 py-1.5 text-xs font-medium text-limestone-50 hover:bg-abyss-teal"
        >
          Download raw file
        </a>
      </div>
    );
  }

  return (
    <div
      ref={containerRef}
      data-testid="code-blob-viewer"
      data-language={lang}
      data-theme={resolvedTheme}
      data-highlighted-symbol={highlightedSymbol ?? ""}
      data-active-line={activeLine ?? ""}
      onClick={onSymbolClick ? handleContainerClick : undefined}
      style={{ colorScheme: resolvedTheme }}
      className="overflow-x-auto bg-canvas"
    >
      <File
        file={fileContents}
        selectedLines={selectedLines}
        disableWorkerPool
        options={fileOptions}
      />
    </div>
  );
}
