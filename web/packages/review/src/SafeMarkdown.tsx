import { Fragment, type ReactNode } from "react";

const SAFE_LINK_PROTOCOL_RE = /^https?:\/\//i;

export function isSafeMarkdownUrl(raw: string): boolean {
  const trimmed = raw.trim();
  if (!SAFE_LINK_PROTOCOL_RE.test(trimmed)) {
    return false;
  }
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

const INLINE_TOKEN_RE =
  /(`[^`\n]+`)|(\[([^\]\n]+)\]\(([^)\s]+)\))|(\*\*([^*\n]+)\*\*)|(__([^_\n]+)__)|(~~([^~\n]+)~~)|(\*([^*\n]+)\*)|((?:^|(?<=[\s([{"']))_([^_\n]+)_(?=$|[\s.,!?;:)\]}"']))/g;

function renderInline(text: string, keyPrefix: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  const re = new RegExp(INLINE_TOKEN_RE.source, "g");

  while ((match = re.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const key = `${keyPrefix}-${match.index}`;

    if (match[1]) {
      nodes.push(
        <code
          key={key}
          className="rounded bg-surface-elevated px-1 py-0.5 font-mono text-[0.85em] text-text-primary"
        >
          {match[1].slice(1, -1)}
        </code>,
      );
    } else if (match[2] && match[3] !== undefined && match[4] !== undefined) {
      const label = match[3];
      const href = match[4];
      if (isSafeMarkdownUrl(href)) {
        nodes.push(
          <a
            key={key}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="text-link underline hover:opacity-80"
          >
            {label}
          </a>,
        );
      } else {
        nodes.push(label);
      }
    } else if (match[5] && match[6] !== undefined) {
      nodes.push(<strong key={key}>{match[6]}</strong>);
    } else if (match[7] && match[8] !== undefined) {
      nodes.push(<strong key={key}>{match[8]}</strong>);
    } else if (match[9] && match[10] !== undefined) {
      nodes.push(<del key={key}>{match[10]}</del>);
    } else if (match[11] && match[12] !== undefined) {
      nodes.push(<em key={key}>{match[12]}</em>);
    } else if (match[13] && match[14] !== undefined) {
      nodes.push(<em key={key}>{match[14]}</em>);
    } else {
      nodes.push(match[0]);
    }

    lastIndex = re.lastIndex;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

type MarkdownBlock =
  | { kind: "heading"; level: number; text: string }
  | { kind: "code"; lang: string; code: string }
  | { kind: "blockquote"; lines: string[] }
  | { kind: "ul"; items: Array<{ text: string; checked?: boolean }> }
  | { kind: "ol"; items: string[] }
  | { kind: "paragraph"; lines: string[] };

const HEADING_RE = /^(#{1,6})\s+(.+)$/;
const FENCE_RE = /^```([a-zA-Z0-9_-]*)\s*$/;
const BLOCKQUOTE_RE = /^>\s?(.*)$/;
const TASK_ITEM_RE = /^[-*+]\s+\[([ xX])\]\s+(.*)$/;
const UL_ITEM_RE = /^[-*+]\s+(.*)$/;
const OL_ITEM_RE = /^\d+\.\s+(.*)$/;

function isBlockStart(line: string): boolean {
  return (
    HEADING_RE.test(line) ||
    FENCE_RE.test(line) ||
    BLOCKQUOTE_RE.test(line) ||
    UL_ITEM_RE.test(line) ||
    OL_ITEM_RE.test(line)
  );
}

function parseBlocks(markdown: string): MarkdownBlock[] {
  const lines = markdown.replace(/\r\n?/g, "\n").split("\n");
  const blocks: MarkdownBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i] ?? "";
    if (line.trim() === "") {
      i++;
      continue;
    }

    const fenceMatch = FENCE_RE.exec(line);
    if (fenceMatch) {
      const lang = fenceMatch[1] ?? "";
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !(lines[i] ?? "").startsWith("```")) {
        codeLines.push(lines[i] ?? "");
        i++;
      }
      if (i < lines.length) i++;
      blocks.push({ kind: "code", lang, code: codeLines.join("\n") });
      continue;
    }

    const headingMatch = HEADING_RE.exec(line);
    if (headingMatch) {
      blocks.push({
        kind: "heading",
        level: headingMatch[1]!.length,
        text: headingMatch[2]!.trim(),
      });
      i++;
      continue;
    }

    if (BLOCKQUOTE_RE.test(line)) {
      const quoteLines: string[] = [];
      while (i < lines.length) {
        const qm = BLOCKQUOTE_RE.exec(lines[i] ?? "");
        if (!qm) break;
        quoteLines.push(qm[1] ?? "");
        i++;
      }
      blocks.push({ kind: "blockquote", lines: quoteLines });
      continue;
    }

    if (UL_ITEM_RE.test(line)) {
      const items: Array<{ text: string; checked?: boolean }> = [];
      while (i < lines.length) {
        const cur = lines[i] ?? "";
        const tm = TASK_ITEM_RE.exec(cur);
        if (tm) {
          items.push({ checked: tm[1]!.toLowerCase() === "x", text: tm[2] ?? "" });
          i++;
          continue;
        }
        const um = UL_ITEM_RE.exec(cur);
        if (!um) break;
        items.push({ text: um[1] ?? "" });
        i++;
      }
      blocks.push({ kind: "ul", items });
      continue;
    }

    if (OL_ITEM_RE.test(line)) {
      const items: string[] = [];
      while (i < lines.length) {
        const om = OL_ITEM_RE.exec(lines[i] ?? "");
        if (!om) break;
        items.push(om[1] ?? "");
        i++;
      }
      blocks.push({ kind: "ol", items });
      continue;
    }

    const paraLines: string[] = [];
    while (i < lines.length) {
      const cur = lines[i] ?? "";
      if (cur.trim() === "" || (paraLines.length > 0 && isBlockStart(cur))) {
        break;
      }
      paraLines.push(cur);
      i++;
    }
    blocks.push({ kind: "paragraph", lines: paraLines });
  }

  return blocks;
}

export interface SafeMarkdownProps {
  content: string;
  className?: string;
}

/**
 * Pure-React Markdown renderer with zero dangerouslySetInnerHTML sinks.
 * Raw HTML is rendered as escaped text; only http:/https: links are clickable.
 */
export function SafeMarkdown({ content, className }: SafeMarkdownProps) {
  const blocks = parseBlocks(content);

  return (
    <div className={`space-y-2 text-sm text-text-primary ${className ?? ""}`.trim()}>
      {blocks.map((block, idx) => {
        const key = `md-${idx}`;
        switch (block.kind) {
          case "heading": {
            const headingClasses =
              block.level === 1
                ? "text-lg font-semibold"
                : block.level === 2
                  ? "text-base font-semibold"
                  : "text-sm font-semibold";
            const children = renderInline(block.text, key);
            if (block.level === 1) return <h1 key={key} className={headingClasses}>{children}</h1>;
            if (block.level === 2) return <h2 key={key} className={headingClasses}>{children}</h2>;
            if (block.level === 3) return <h3 key={key} className={headingClasses}>{children}</h3>;
            if (block.level === 4) return <h4 key={key} className={headingClasses}>{children}</h4>;
            if (block.level === 5) return <h5 key={key} className={headingClasses}>{children}</h5>;
            return <h6 key={key} className={headingClasses}>{children}</h6>;
          }
          case "code":
            return (
              <pre
                key={key}
                data-lang={block.lang || undefined}
                className="overflow-x-auto rounded-md border border-border-subtle bg-surface-elevated/70 p-2.5 font-mono text-xs text-text-primary"
              >
                <code>{block.code}</code>
              </pre>
            );
          case "blockquote":
            return (
              <blockquote
                key={key}
                className="border-l-2 border-border-subtle pl-3 text-text-muted"
              >
                {block.lines.map((line, lIdx) => (
                  <p key={`${key}-q-${lIdx}`}>{renderInline(line, `${key}-q-${lIdx}`)}</p>
                ))}
              </blockquote>
            );
          case "ul":
            return (
              <ul key={key} className="list-disc space-y-1 pl-5">
                {block.items.map((item, iIdx) => (
                  <li
                    key={`${key}-li-${iIdx}`}
                    className={item.checked !== undefined ? "list-none -ml-5 flex items-start gap-2" : undefined}
                  >
                    {item.checked !== undefined && (
                      <input
                        type="checkbox"
                        checked={item.checked}
                        readOnly
                        disabled
                        className="mt-1 h-3.5 w-3.5 rounded border-border-subtle"
                      />
                    )}
                    <span>{renderInline(item.text, `${key}-li-${iIdx}`)}</span>
                  </li>
                ))}
              </ul>
            );
          case "ol":
            return (
              <ol key={key} className="list-decimal space-y-1 pl-5">
                {block.items.map((item, iIdx) => (
                  <li key={`${key}-ol-${iIdx}`}>{renderInline(item, `${key}-ol-${iIdx}`)}</li>
                ))}
              </ol>
            );
          case "paragraph":
            return (
              <p key={key} className="whitespace-pre-wrap break-words">
                {block.lines.map((line, lIdx) => (
                  <Fragment key={`${key}-p-${lIdx}`}>
                    {lIdx > 0 && <br />}
                    {renderInline(line, `${key}-p-${lIdx}`)}
                  </Fragment>
                ))}
              </p>
            );
        }
      })}
    </div>
  );
}
