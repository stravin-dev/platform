import type { RepoBlobResponse } from "@stravin/ui";

export type BlobPanelMode = "outline" | "symbols";

export interface MarkdownHeading {
  text: string;
  level: number;
  line: number;
}

export type CodeSymbolKind =
  | "function"
  | "method"
  | "class"
  | "struct"
  | "interface"
  | "type"
  | "enum"
  | "const"
  | "var"
  | "module"
  | "trait";

export interface CodeSymbol {
  name: string;
  kind: CodeSymbolKind;
  line: number;
}

export interface SymbolReference {
  line: number;
  column: number;
  lineText: string;
  matchStart: number;
  matchEnd: number;
}

export interface TrimmedReferenceSnippet {
  before: string;
  match: string;
  after: string;
}

const MARKDOWN_EXTENSIONS = new Set(["md", "mdx", "markdown", "mdown", "mkd", "mkdn"]);

export const IDENTIFIER_PATTERN = /^[A-Za-z_][A-Za-z0-9_]*$/;

const IGNORED_KEYWORDS = new Set([
  "if",
  "else",
  "elif",
  "for",
  "while",
  "do",
  "switch",
  "case",
  "default",
  "break",
  "continue",
  "return",
  "throw",
  "try",
  "catch",
  "finally",
  "new",
  "delete",
  "typeof",
  "instanceof",
  "in",
  "of",
  "void",
  "yield",
  "await",
  "async",
  "import",
  "export",
  "from",
  "as",
  "pass",
  "raise",
  "with",
  "match",
  "loop",
  "defer",
  "go",
  "select",
  "goto",
  "sizeof",
]);

function isWordChar(ch: string | undefined): boolean {
  if (!ch) return false;
  const code = ch.charCodeAt(0);
  return (
    (code >= 48 && code <= 57) || // 0-9
    (code >= 65 && code <= 90) || // A-Z
    (code >= 97 && code <= 122) || // a-z
    code === 95 // _
  );
}

export function isMarkdownFile(filePath: string): boolean {
  const baseName = filePath.split(/[/\\]/).pop() ?? filePath;
  const dotIndex = baseName.lastIndexOf(".");
  if (dotIndex <= 0 || dotIndex === baseName.length - 1) return false;
  const ext = baseName.slice(dotIndex + 1).toLowerCase();
  return MARKDOWN_EXTENSIONS.has(ext);
}

export function getBlobPanelMode(blob: RepoBlobResponse | null | undefined): BlobPanelMode | null {
  if (!blob || blob.is_binary || blob.is_svg || blob.content === undefined) {
    return null;
  }
  return isMarkdownFile(blob.path) ? "outline" : "symbols";
}

function stripTrailingHeadingHashes(raw: string): string {
  let end = raw.length;
  while (end > 0 && /\s/.test(raw[end - 1]!)) {
    end -= 1;
  }
  const hashEnd = end;
  while (end > 0 && raw.charCodeAt(end - 1) === 35) {
    end -= 1;
  }
  if (end === hashEnd || end === 0 || !/\s/.test(raw[end - 1]!)) {
    return raw;
  }
  while (end > 0 && /\s/.test(raw[end - 1]!)) {
    end -= 1;
  }
  return raw.slice(0, end);
}

function stripMarkdownLinks(input: string, requireBang: boolean): string {
  const prefix = requireBang ? "![" : "[";
  let result = "";
  let cursor = 0;
  let pos = 0;

  while (pos < input.length) {
    const open = input.indexOf(prefix, pos);
    if (open === -1) break;
    const textStart = open + prefix.length;
    const closeBracket = input.indexOf("]", textStart);
    if (closeBracket === -1) break;

    if (
      input.charCodeAt(closeBracket + 1) !== 40 ||
      (!requireBang && closeBracket === textStart)
    ) {
      pos = closeBracket + 1;
      continue;
    }

    const closeParen = input.indexOf(")", closeBracket + 2);
    if (closeParen === -1) break;

    result += input.slice(cursor, open) + input.slice(textStart, closeBracket);
    cursor = closeParen + 1;
    pos = cursor;
  }

  return cursor === 0 ? input : result + input.slice(cursor);
}

function parseAtxHeading(line: string): { level: number; rawText: string } | null {
  let idx = 0;
  while (idx < 3 && idx < line.length && /\s/.test(line[idx]!)) {
    idx += 1;
  }
  const hashStart = idx;
  while (idx < line.length && line.charCodeAt(idx) === 35) {
    idx += 1;
  }
  const level = idx - hashStart;
  if (level < 1 || level > 6) return null;

  if (idx < line.length) {
    if (!/\s/.test(line[idx]!)) return null;
    while (idx < line.length && /\s/.test(line[idx]!)) {
      idx += 1;
    }
  }
  return { level, rawText: line.slice(idx) };
}

function cleanMarkdownHeadingText(raw: string): string {
  const withoutHashes = stripTrailingHeadingHashes(raw);
  const withoutImages = stripMarkdownLinks(withoutHashes, true);
  const withoutLinks = stripMarkdownLinks(withoutImages, false);
  return withoutLinks
    .replace(/`([^`]+)`/g, "$1")
    .replace(/(\*\*|__)(.*?)\1/g, "$2")
    .replace(/(\*|_)(.*?)\1/g, "$2")
    .replace(/~~(.*?)~~/g, "$1")
    .trim();
}

/**
 * Extracts ATX headings (`#`..`######`) from Markdown content while ignoring
 * lines inside fenced code blocks (``` or ~~~).
 */
export function extractMarkdownHeadings(content: string): MarkdownHeading[] {
  if (!content) return [];
  const lines = content.split(/\r?\n/);
  const headings: MarkdownHeading[] = [];
  let fenceChar: "`" | "~" | null = null;
  let fenceLen = 0;

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i] ?? "";
    const trimmed = line.trimStart();

    if (fenceChar === null) {
      const openFence = trimmed.match(/^(`{3,}|~{3,})/);
      if (openFence) {
        const marker = openFence[1] ?? "";
        fenceChar = marker[0] as "`" | "~";
        fenceLen = marker.length;
        continue;
      }
    } else {
      const closeRegex = new RegExp(`^${fenceChar}{${fenceLen},}\\s*$`);
      if (closeRegex.test(trimmed)) {
        fenceChar = null;
        fenceLen = 0;
      }
      continue;
    }

    const parsed = parseAtxHeading(line);
    if (!parsed) continue;

    const text = cleanMarkdownHeadingText(parsed.rawText);
    if (!text) continue;

    headings.push({
      text,
      level: parsed.level,
      line: i + 1,
    });
  }

  return headings;
}

function fileExtension(filePath: string): string {
  const baseName = filePath.split(/[/\\]/).pop() ?? filePath;
  const dotIndex = baseName.lastIndexOf(".");
  if (dotIndex <= 0 || dotIndex === baseName.length - 1) return "";
  return baseName.slice(dotIndex + 1).toLowerCase();
}

interface SymbolRule {
  pattern: RegExp;
  kind: CodeSymbolKind;
  nameGroup?: number;
}

const TS_JS_RULES: SymbolRule[] = [
  { pattern: /^\s*(?:export\s+(?:default\s+)?)?(?:async\s+)?function\s*\*?\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "function" },
  { pattern: /^\s*(?:export\s+(?:default\s+)?)?(?:abstract\s+)?class\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "class" },
  { pattern: /^\s*(?:export\s+)?interface\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "interface" },
  { pattern: /^\s*(?:export\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]*>)?\s*=/, kind: "type" },
  { pattern: /^\s*(?:export\s+)?(?:const\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "enum" },
  { pattern: /^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_][A-Za-z0-9_]*)\s*=>/, kind: "function" },
  { pattern: /^\s*export\s+(?:const|let|var)\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "const" },
  { pattern: /^\s*(?:const|let|var)\s+([A-Z][A-Z0-9_]{2,})\s*(?::[^=]+)?=/, kind: "const" },
  { pattern: /^\s+(?:public|private|protected|static|readonly|override|async|\s)*([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]*>)?\s*\([^)]*\)\s*(?::\s*[^={]+)?\{/, kind: "method" },
];

const PYTHON_RULES: SymbolRule[] = [
  { pattern: /^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "class", nameGroup: 2 },
  { pattern: /^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(/, kind: "function", nameGroup: 2 },
  { pattern: /^([A-Z][A-Z0-9_]{1,})\s*(?::[^=]+)?=/, kind: "const", nameGroup: 1 },
];

const GO_RULES: SymbolRule[] = [
  { pattern: /^\s*func\s+\([^)]+\)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s*\(/, kind: "method" },
  { pattern: /^\s*func\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s*\(/, kind: "function" },
  { pattern: /^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s+struct\b/, kind: "struct" },
  { pattern: /^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\s+interface\b/, kind: "interface" },
  { pattern: /^\s*type\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "type" },
  { pattern: /^\s*const\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "const" },
  { pattern: /^\s*var\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "var" },
];

const RUST_RULES: SymbolRule[] = [
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?(?:const\s+)?(?:extern\s+"[^"]+"\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "function" },
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "struct" },
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "enum" },
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?(?:unsafe\s+)?trait\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "trait" },
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?type\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "type" },
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?mod\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "module" },
  { pattern: /^\s*(?:pub(?:\([^)]*\))?\s+)?(?:const|static)\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "const" },
];

const C_LIKE_RULES: SymbolRule[] = [
  { pattern: /^\s*(?:public|private|protected|internal|static|final|abstract|sealed|partial|\s)*class\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "class" },
  { pattern: /^\s*(?:public|private|protected|internal|static|final|abstract|\s)*interface\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "interface" },
  { pattern: /^\s*(?:typedef\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "struct" },
  { pattern: /^\s*(?:public|private|protected|internal|\s)*enum\s+(?:class\s+)?([A-Za-z_][A-Za-z0-9_]*)\b/, kind: "enum" },
  { pattern: /^\s*(?:public|private|protected|internal|static|virtual|override|async|inline|extern|constexpr|\s)*(?:[A-Za-z_][A-Za-z0-9_:<>*&[\],\s]*)\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*(?:const\s*)?(?:\{|$)/, kind: "function" },
];

const RUBY_RULES: SymbolRule[] = [
  { pattern: /^\s*class\s+([A-Za-z_][A-Za-z0-9_:]*)/, kind: "class" },
  { pattern: /^\s*module\s+([A-Za-z_][A-Za-z0-9_:]*)/, kind: "module" },
  { pattern: /^\s*def\s+(?:self\.)?([A-Za-z_][A-Za-z0-9_!?]*)/, kind: "function" },
];

const SHELL_RULES: SymbolRule[] = [
  { pattern: /^\s*function\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:\(\s*\))?\s*\{?/, kind: "function" },
  { pattern: /^\s*([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*\)\s*\{/, kind: "function" },
];

const GENERIC_RULES: SymbolRule[] = [
  ...TS_JS_RULES,
  ...PYTHON_RULES,
  ...GO_RULES,
  ...RUST_RULES,
];

function rulesForFile(filePath: string): { rules: SymbolRule[]; isPython: boolean } {
  const ext = fileExtension(filePath);
  switch (ext) {
    case "ts":
    case "tsx":
    case "js":
    case "jsx":
    case "mjs":
    case "cjs":
    case "mts":
    case "cts":
      return { rules: TS_JS_RULES, isPython: false };
    case "py":
    case "pyi":
      return { rules: PYTHON_RULES, isPython: true };
    case "go":
      return { rules: GO_RULES, isPython: false };
    case "rs":
      return { rules: RUST_RULES, isPython: false };
    case "c":
    case "h":
    case "cc":
    case "cpp":
    case "cxx":
    case "hpp":
    case "java":
    case "cs":
    case "kt":
    case "swift":
      return { rules: C_LIKE_RULES, isPython: false };
    case "rb":
      return { rules: RUBY_RULES, isPython: false };
    case "sh":
    case "bash":
    case "zsh":
      return { rules: SHELL_RULES, isPython: false };
    default:
      return { rules: GENERIC_RULES, isPython: false };
  }
}

/**
 * Extracts symbol declarations (functions, methods, classes, structs,
 * interfaces, types, enums, constants, variables) from a source file.
 */
export function extractCodeSymbols(content: string, filePath: string): CodeSymbol[] {
  if (!content) return [];
  const { rules, isPython } = rulesForFile(filePath);
  const lines = content.split(/\r?\n/);
  const symbols: CodeSymbol[] = [];
  const seen = new Set<string>();
  let inBlockComment = false;

  for (let i = 0; i < lines.length; i++) {
    const rawLine = lines[i] ?? "";
    const trimmed = rawLine.trim();

    if (!trimmed) continue;

    if (!isPython) {
      if (inBlockComment) {
        if (trimmed.includes("*/")) {
          inBlockComment = false;
        }
        continue;
      }
      if (trimmed.startsWith("/*")) {
        if (!trimmed.includes("*/")) {
          inBlockComment = true;
        }
        continue;
      }
      if (trimmed.startsWith("//") || trimmed.startsWith("*")) continue;
    } else if (trimmed.startsWith("#")) {
      continue;
    }

    for (const rule of rules) {
      const match = rawLine.match(rule.pattern);
      if (!match) continue;

      const name = match[rule.nameGroup ?? 1];
      if (!name || IGNORED_KEYWORDS.has(name)) continue;

      let kind = rule.kind;
      if (isPython && kind === "function" && (match[1]?.length ?? 0) > 0) {
        kind = "method";
      }

      const key = `${i + 1}:${name}`;
      if (seen.has(key)) break;
      seen.add(key);

      symbols.push({
        name,
        kind,
        line: i + 1,
      });
      break;
    }
  }

  return symbols;
}

/**
 * Finds all whole-word occurrences of `symbol` across `content`.
 */
export function findSymbolReferences(content: string, symbol: string): SymbolReference[] {
  if (!content || !symbol || !IDENTIFIER_PATTERN.test(symbol)) return [];

  const lines = content.split(/\r?\n/);
  const refs: SymbolReference[] = [];
  const symbolLen = symbol.length;

  for (let i = 0; i < lines.length; i++) {
    const lineText = lines[i] ?? "";
    let searchFrom = 0;

    while (searchFrom <= lineText.length - symbolLen) {
      const idx = lineText.indexOf(symbol, searchFrom);
      if (idx === -1) break;

      const beforeChar = idx > 0 ? lineText[idx - 1] : undefined;
      const afterChar = idx + symbolLen < lineText.length ? lineText[idx + symbolLen] : undefined;

      if (!isWordChar(beforeChar) && !isWordChar(afterChar)) {
        refs.push({
          line: i + 1,
          column: idx + 1,
          lineText,
          matchStart: idx,
          matchEnd: idx + symbolLen,
        });
      }

      searchFrom = idx + symbolLen;
    }
  }

  return refs;
}

/**
 * Extracts the whole-word identifier (`[A-Za-z_][A-Za-z0-9_]*`) covering `offset`
 * in `text`, or returns `null` if the offset is not on an identifier.
 */
export function extractIdentifierAtOffset(text: string, offset: number): string | null {
  if (!text || offset < 0 || offset > text.length) return null;

  let pos = offset;
  if (pos === text.length || !isWordChar(text[pos])) {
    if (pos > 0 && isWordChar(text[pos - 1])) {
      pos -= 1;
    } else {
      return null;
    }
  }

  let start = pos;
  while (start > 0 && isWordChar(text[start - 1])) {
    start -= 1;
  }

  let end = pos + 1;
  while (end < text.length && isWordChar(text[end])) {
    end += 1;
  }

  const candidate = text.slice(start, end);
  return IDENTIFIER_PATTERN.test(candidate) ? candidate : null;
}

/**
 * Trims a line around a symbol match so reference list rows stay compact and
 * always keep the highlighted token visible.
 */
export function trimReferenceSnippet(
  lineText: string,
  matchStart: number,
  matchEnd: number,
  maxLength = 64,
): TrimmedReferenceSnippet {
  const leadingSpaces = lineText.length - lineText.trimStart().length;
  const trimmed = lineText.trim();
  const relStart = Math.max(0, matchStart - leadingSpaces);
  const relEnd = Math.min(trimmed.length, Math.max(relStart, matchEnd - leadingSpaces));

  if (trimmed.length <= maxLength) {
    return {
      before: trimmed.slice(0, relStart),
      match: trimmed.slice(relStart, relEnd),
      after: trimmed.slice(relEnd),
    };
  }

  const matchLen = relEnd - relStart;
  const contextBudget = Math.max(8, maxLength - matchLen);
  const beforeBudget = Math.floor(contextBudget * 0.45);
  let sliceStart = Math.max(0, relStart - beforeBudget);
  let sliceEnd = Math.min(trimmed.length, sliceStart + maxLength);
  if (sliceEnd < relEnd) {
    sliceEnd = relEnd;
    sliceStart = Math.max(0, sliceEnd - maxLength);
  }

  const prefix = sliceStart > 0 ? "…" : "";
  const suffix = sliceEnd < trimmed.length ? "…" : "";

  return {
    before: prefix + trimmed.slice(sliceStart, relStart),
    match: trimmed.slice(relStart, relEnd),
    after: trimmed.slice(relEnd, sliceEnd) + suffix,
  };
}
