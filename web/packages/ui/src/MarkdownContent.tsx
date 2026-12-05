import { Fragment, useMemo, type ReactNode } from "react";
import { MarkdownAlert, parseMarkdownAlertType } from "./MarkdownAlert";

const HEADING_RE = /^(#{1,6})\s+(.*)$/;
const ORDERED_LIST_RE = /^\d+\.\s+(.*)$/;
const TASK_LIST_RE = /^[-*+]\s+\[([ xX])\]\s+(.*)$/;
const UNORDERED_LIST_RE = /^[-*+]\s+(.*)$/;
const HR_RE = /^(?:---+|\*\*\*+|___+)$/;
const FENCE_RE = /^```([a-zA-Z0-9_+-]*)\s*$/;

const HEADING_CLASSES: Record<number, string> = {
  1: "mb-2.5 mt-1 border-b border-border-subtle pb-1.5 font-display text-lg font-bold text-text-primary",
  2: "mb-2 mt-4 border-b border-border-subtle/70 pb-1 font-display text-base font-semibold text-text-primary",
  3: "mb-1.5 mt-3 font-display text-sm font-semibold text-text-primary",
  4: "mb-1 mt-2.5 font-display text-sm font-semibold text-text-primary",
  5: "mb-1 mt-2 font-display text-xs font-semibold text-text-primary",
  6: "mb-1 mt-2 font-display text-xs font-semibold text-text-muted",
};

/**
 * Strictly validates Markdown link URLs, allowing only http: and https: schemes
 * and rejecting javascript:, data:, vbscript:, control characters, and protocol-relative URLs.
 */
export function isSafeMarkdownHref(raw: string): boolean {
  const cleaned = raw.replace(/[\u0000-\u001f\u007f]/g, "").trim();
  if (!cleaned || cleaned.startsWith("//")) {
    return false;
  }
  try {
    const parsed = new URL(cleaned);
    return (
      (parsed.protocol === "https:" || parsed.protocol === "http:") &&
      parsed.hostname.length > 0
    );
  } catch {
    return false;
  }
}

const INLINE_TOKEN_PATTERN =
  "`([^`]+)`|\\[([^\\]]+)\\]\\(([^)\\s]+)\\)|\\*\\*([^*]+)\\*\\*|(?<![\\w])__([^_]+)__(?![\\w])|~~([^~]+)~~|\\*([^*]+)\\*|(?<![\\w])_([^_]+)_(?![\\w])";

const MAX_INLINE_DEPTH = 4;

function renderInlineMarkdown(
  text: string,
  keyPrefix: string,
  depth = 0,
): ReactNode[] {
  if (depth >= MAX_INLINE_DEPTH) {
    return [text];
  }
  const out: ReactNode[] = [];
  const tokenRe = new RegExp(INLINE_TOKEN_PATTERN, "g");
  let lastIndex = 0;
  let tokenIdx = 0;

  let match: RegExpExecArray | null;
  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      out.push(text.slice(lastIndex, match.index));
    }

    const key = `${keyPrefix}-i${tokenIdx++}`;
    if (match[1] !== undefined) {
      out.push(
        <code
          key={key}
          className="rounded bg-canvas/90 px-1.5 py-0.5 font-mono text-xs text-link"
        >
          {match[1]}
        </code>,
      );
    } else if (match[2] !== undefined && match[3] !== undefined) {
      const label = match[2];
      const href = match[3].trim();
      if (isSafeMarkdownHref(href)) {
        out.push(
          <a
            key={key}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="text-link underline-offset-2 hover:underline"
          >
            {renderInlineMarkdown(label, key, depth + 1)}
          </a>,
        );
      } else {
        out.push(
          <Fragment key={key}>
            {renderInlineMarkdown(label, key, depth + 1)}
          </Fragment>,
        );
      }
    } else if (match[4] !== undefined) {
      out.push(
        <strong key={key} className="font-semibold">
          {renderInlineMarkdown(match[4], key, depth + 1)}
        </strong>,
      );
    } else if (match[5] !== undefined) {
      out.push(
        <strong key={key} className="font-semibold">
          {renderInlineMarkdown(match[5], key, depth + 1)}
        </strong>,
      );
    } else if (match[6] !== undefined) {
      out.push(
        <del key={key}>{renderInlineMarkdown(match[6], key, depth + 1)}</del>,
      );
    } else if (match[7] !== undefined) {
      out.push(
        <em key={key}>{renderInlineMarkdown(match[7], key, depth + 1)}</em>,
      );
    } else if (match[8] !== undefined) {
      out.push(
        <em key={key}>{renderInlineMarkdown(match[8], key, depth + 1)}</em>,
      );
    }

    lastIndex = tokenRe.lastIndex;
  }

  if (lastIndex < text.length) {
    out.push(text.slice(lastIndex));
  }
  return out;
}

function stripQuotePrefix(line: string): string {
  const trimmedStart = line.trimStart();
  if (!trimmedStart.startsWith(">")) return line;
  const after = trimmedStart.slice(1);
  return after.startsWith(" ") ? after.slice(1) : after;
}

function renderMarkdownBlocks(markdown: string, keyPrefix: string): ReactNode[] {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n");
  const blocks: ReactNode[] = [];
  let i = 0;
  let blockIdx = 0;

  while (i < lines.length) {
    const line = lines[i] ?? "";
    const trimmed = line.trim();

    if (trimmed === "") {
      i++;
      continue;
    }

    const key = `${keyPrefix}-b${blockIdx++}`;

    // Fenced code block
    const fenceMatch = FENCE_RE.exec(trimmed);
    if (fenceMatch) {
      const lang = fenceMatch[1]?.toLowerCase() ?? "";
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !(lines[i] ?? "").trim().startsWith("```")) {
        codeLines.push(lines[i] ?? "");
        i++;
      }
      if (i < lines.length) {
        i++; // skip closing fence
      }
      if (lang === "suggestion") {
        blocks.push(
          <div
            key={key}
            data-testid="markdown-suggestion-block"
            className="my-2.5 overflow-hidden rounded-lg border border-status-success/35 bg-canvas"
          >
            <div className="border-b border-status-success/25 bg-status-success/10 px-3 py-1 text-[11px] font-semibold text-status-success">
              Suggested change
            </div>
            <pre className="overflow-x-auto p-3 font-mono text-xs leading-relaxed text-text-primary">
              <code className="language-suggestion">{codeLines.join("\n")}</code>
            </pre>
          </div>,
        );
      } else {
        blocks.push(
          <pre
            key={key}
            className="my-2.5 overflow-x-auto rounded-lg border border-border-subtle bg-canvas p-3 font-mono text-xs leading-relaxed text-link"
          >
            <code className={lang ? `language-${lang}` : undefined}>
              {codeLines.join("\n")}
            </code>
          </pre>,
        );
      }
      continue;
    }

    // Horizontal rule
    if (HR_RE.test(trimmed)) {
      blocks.push(<hr key={key} className="my-3 border-border-subtle" />);
      i++;
      continue;
    }

    // Heading
    const headingMatch = HEADING_RE.exec(trimmed);
    if (headingMatch?.[1] && headingMatch[2] !== undefined) {
      const level = headingMatch[1].length;
      const cls = HEADING_CLASSES[level] ?? HEADING_CLASSES[4];
      const children = renderInlineMarkdown(headingMatch[2].trim(), key);
      if (level === 1) blocks.push(<h1 key={key} className={cls}>{children}</h1>);
      else if (level === 2) blocks.push(<h2 key={key} className={cls}>{children}</h2>);
      else if (level === 3) blocks.push(<h3 key={key} className={cls}>{children}</h3>);
      else if (level === 4) blocks.push(<h4 key={key} className={cls}>{children}</h4>);
      else if (level === 5) blocks.push(<h5 key={key} className={cls}>{children}</h5>);
      else blocks.push(<h6 key={key} className={cls}>{children}</h6>);
      i++;
      continue;
    }

    // Blockquote or GitHub Alert admonition
    if (trimmed.startsWith(">")) {
      const quoteLines: string[] = [];
      while (i < lines.length && (lines[i] ?? "").trimStart().startsWith(">")) {
        quoteLines.push(stripQuotePrefix(lines[i] ?? ""));
        i++;
      }

      const firstNonEmptyIdx = quoteLines.findIndex((ql) => ql.trim() !== "");
      const alertType =
        firstNonEmptyIdx >= 0
          ? parseMarkdownAlertType(quoteLines[firstNonEmptyIdx] ?? "")
          : null;

      if (alertType) {
        const bodyMarkdown = quoteLines.slice(firstNonEmptyIdx + 1).join("\n");
        const alertChildren = renderMarkdownBlocks(bodyMarkdown, key);
        blocks.push(
          <MarkdownAlert key={key} type={alertType}>
            {alertChildren}
          </MarkdownAlert>,
        );
      } else {
        const quoteChildren = renderMarkdownBlocks(quoteLines.join("\n"), key);
        blocks.push(
          <blockquote
            key={key}
            className="my-2.5 border-l-2 border-strata-teal/70 pl-3.5 text-sm italic text-text-muted [&>*:first-child]:mt-0 [&>*:last-child]:mb-0"
          >
            {quoteChildren}
          </blockquote>,
        );
      }
      continue;
    }

    // Unordered list (including GFM task list checkboxes)
    if (UNORDERED_LIST_RE.test(trimmed)) {
      const items: ReactNode[] = [];
      let liIdx = 0;
      while (i < lines.length) {
        const curTrimmed = (lines[i] ?? "").trim();
        const tm = TASK_LIST_RE.exec(curTrimmed);
        if (tm?.[1] !== undefined && tm[2] !== undefined) {
          const liKey = `${key}-li${liIdx++}`;
          const checked = tm[1].toLowerCase() === "x";
          items.push(
            <li
              key={liKey}
              className="list-none -ml-5 flex items-start gap-2 leading-relaxed"
            >
              <input
                type="checkbox"
                checked={checked}
                readOnly
                disabled
                className="mt-1 h-3.5 w-3.5 rounded border-border-subtle"
              />
              <span>{renderInlineMarkdown(tm[2].trim(), liKey)}</span>
            </li>,
          );
          i++;
          continue;
        }
        const m = UNORDERED_LIST_RE.exec(curTrimmed);
        if (!m?.[1]) break;
        const liKey = `${key}-li${liIdx++}`;
        items.push(
          <li key={liKey} className="leading-relaxed">
            {renderInlineMarkdown(m[1].trim(), liKey)}
          </li>,
        );
        i++;
      }
      blocks.push(
        <ul
          key={key}
          className="my-2 list-disc space-y-1 pl-5 text-sm text-text-primary"
        >
          {items}
        </ul>,
      );
      continue;
    }

    // Ordered list
    if (ORDERED_LIST_RE.test(trimmed)) {
      const items: ReactNode[] = [];
      let liIdx = 0;
      while (i < lines.length) {
        const m = ORDERED_LIST_RE.exec((lines[i] ?? "").trim());
        if (!m?.[1]) break;
        const liKey = `${key}-li${liIdx++}`;
        items.push(
          <li key={liKey} className="leading-relaxed">
            {renderInlineMarkdown(m[1].trim(), liKey)}
          </li>,
        );
        i++;
      }
      blocks.push(
        <ol
          key={key}
          className="my-2 list-decimal space-y-1 pl-5 text-sm text-text-primary"
        >
          {items}
        </ol>,
      );
      continue;
    }

    // Paragraph (consecutive non-block lines)
    const paraLines: string[] = [];
    while (i < lines.length) {
      const nextRaw = lines[i] ?? "";
      const nextTrimmed = nextRaw.trim();
      if (
        nextTrimmed === "" ||
        FENCE_RE.test(nextTrimmed) ||
        HR_RE.test(nextTrimmed) ||
        HEADING_RE.test(nextTrimmed) ||
        nextTrimmed.startsWith(">") ||
        UNORDERED_LIST_RE.test(nextTrimmed) ||
        ORDERED_LIST_RE.test(nextTrimmed)
      ) {
        break;
      }
      paraLines.push(nextTrimmed);
      i++;
    }
    blocks.push(
      <p key={key} className="my-2 text-sm leading-relaxed text-text-primary">
        {renderInlineMarkdown(paraLines.join(" "), key)}
      </p>,
    );
  }

  return blocks;
}

export interface MarkdownContentProps {
  content: string;
  className?: string;
}

/**
 * Renders Markdown (including GitHub Alert admonitions) directly into React elements
 * with zero raw HTML injection sinks (`dangerouslySetInnerHTML` is never used).
 */
export function MarkdownContent({
  content,
  className = "",
}: MarkdownContentProps) {
  const blocks = useMemo(() => renderMarkdownBlocks(content, "md"), [content]);

  if (blocks.length === 0) {
    return null;
  }

  return (
    <div
      className={`min-w-0 break-words [&>*:first-child]:mt-0 [&>*:last-child]:mb-0 ${className}`.trim()}
    >
      {blocks}
    </div>
  );
}
