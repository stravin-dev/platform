import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  Avatar,
  Badge,
  Button,
  buildCommitPath,
  encodePathSegments,
  type BlameCommit,
  type RepoBlameResponse,
  type RepoBlobResponse,
  type ResolvedTheme,
} from "@stravin/ui";
import { commitAuthorAvatarUrl } from "./commitAvatar";

export interface FileBlameViewerProps {
  org: string;
  repo: string;
  blob: RepoBlobResponse;
  blame: RepoBlameResponse | null;
  loading: boolean;
  error: string | null;
  wrapLines?: boolean;
  resolvedTheme: ResolvedTheme;
  onNavigate?: (path: string) => void;
  onRetry?: () => void;
}

/**
 * 10-step age heat scale from oldest (0) to newest (9).
 */
export const BLAME_AGE_COLORS_DARK: readonly string[] = [
  "#25303b",
  "#243b47",
  "#224854",
  "#1f5662",
  "#1d6570",
  "#1b747d",
  "#1e8589",
  "#249694",
  "#2da89f",
  "#38bdb0",
];

export const BLAME_AGE_COLORS_LIGHT: readonly string[] = [
  "#cbd5e1",
  "#b5ced6",
  "#9ec7cc",
  "#86bfc1",
  "#6eb6b5",
  "#56ada9",
  "#3fa29c",
  "#2d968e",
  "#1f8980",
  "#137a70",
];

/**
 * Maps a commit timestamp into a 0..9 age bucket across [minMs, maxMs] (0 = oldest, 9 = newest).
 */
export function computeBlameAgeBucket(
  timestampMs: number,
  minMs: number,
  maxMs: number,
): number {
  if (!Number.isFinite(timestampMs) || !Number.isFinite(minMs) || !Number.isFinite(maxMs)) {
    return 5;
  }
  if (maxMs <= minMs) {
    return 9;
  }
  const ratio = Math.max(0, Math.min(1, (timestampMs - minMs) / (maxMs - minMs)));
  return Math.min(9, Math.floor(ratio * 10));
}

/**
 * Formats a commit timestamp as a human-readable relative time (e.g., "4 days ago", "2 months ago").
 */
export function formatBlameRelativeTime(iso?: string, nowMs = Date.now()): string {
  if (!iso) return "";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 60) return "just now";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return diffMin === 1 ? "1 minute ago" : `${diffMin} minutes ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return diffHr === 1 ? "1 hour ago" : `${diffHr} hours ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return diffDay === 1 ? "1 day ago" : `${diffDay} days ago`;
  const diffMon = Math.floor(diffDay / 30);
  if (diffMon < 12) return diffMon === 1 ? "1 month ago" : `${diffMon} months ago`;
  const diffYr = Math.floor(diffMon / 12);
  return diffYr === 1 ? "1 year ago" : `${diffYr} years ago`;
}

function buildPullRequestPath(org: string, repo: string, prNumber: number): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const sep = org.includes("/") ? "/-/" : "/";
  return `/${orgUrl}/${repoUrl}${sep}pulls/${prNumber}`;
}

function splitBlobLines(content?: string): string[] {
  if (!content) return [];
  const trimmed = content.endsWith("\n") ? content.slice(0, -1) : content;
  if (trimmed === "") return [""];
  return trimmed.split("\n");
}

function splitCommitMessage(commit: BlameCommit): { subject: string; body: string } {
  const full = (commit.message || commit.subject || "").trim();
  const subject = (commit.subject || full.split("\n")[0] || "").trim();
  if (!full) return { subject: "", body: "" };
  const idx = full.indexOf("\n");
  if (idx < 0) return { subject, body: "" };
  return { subject, body: full.slice(idx + 1).trim() };
}

const CODE_KEYWORDS = new Set([
  "async",
  "await",
  "break",
  "case",
  "catch",
  "class",
  "const",
  "continue",
  "default",
  "defer",
  "def",
  "else",
  "enum",
  "export",
  "extends",
  "false",
  "finally",
  "fn",
  "for",
  "from",
  "func",
  "function",
  "go",
  "if",
  "impl",
  "import",
  "in",
  "interface",
  "let",
  "map",
  "match",
  "mut",
  "new",
  "nil",
  "null",
  "package",
  "private",
  "protected",
  "pub",
  "public",
  "range",
  "return",
  "select",
  "static",
  "struct",
  "switch",
  "this",
  "throw",
  "trait",
  "true",
  "try",
  "type",
  "undefined",
  "use",
  "var",
  "void",
  "while",
]);

const CODE_TOKEN_RE =
  /(\/\/.*$|\/\*.*?\*\/|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`|\b\d+(?:\.\d+)?\b|\b[A-Za-z_][A-Za-z0-9_]*\b)/g;

function highlightCodeLine(line: string, lineKey: string): ReactNode[] {
  if (!line) return [" "];
  // Handle full-line hash comments (Python, YAML, Shell, Markdown headings)
  const trimmedStart = line.trimStart();
  if (trimmedStart.startsWith("#")) {
    return [
      <span key={`${lineKey}-c`} className="text-text-muted italic">
        {line}
      </span>,
    ];
  }

  const out: ReactNode[] = [];
  const re = new RegExp(CODE_TOKEN_RE.source, "g");
  let lastIndex = 0;
  let tokenIdx = 0;
  let match: RegExpExecArray | null;

  while ((match = re.exec(line)) !== null) {
    if (match.index > lastIndex) {
      out.push(line.slice(lastIndex, match.index));
    }
    const token = match[0];
    const key = `${lineKey}-t${tokenIdx++}`;
    if (token.startsWith("//") || token.startsWith("/*")) {
      out.push(
        <span key={key} className="text-text-muted italic">
          {token}
        </span>,
      );
    } else if (token.startsWith('"') || token.startsWith("'") || token.startsWith("`")) {
      out.push(
        <span key={key} className="text-strata-teal">
          {token}
        </span>,
      );
    } else if (/^\d/.test(token)) {
      out.push(
        <span key={key} className="text-status-warning">
          {token}
        </span>,
      );
    } else if (CODE_KEYWORDS.has(token)) {
      out.push(
        <span key={key} className="font-medium text-link">
          {token}
        </span>,
      );
    } else {
      out.push(<Fragment key={key}>{token}</Fragment>);
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < line.length) {
    out.push(line.slice(lastIndex));
  }
  return out;
}

export function FileBlameViewer({
  org,
  repo,
  blob,
  blame,
  loading,
  error,
  wrapLines = false,
  resolvedTheme,
  onNavigate,
  onRetry,
}: FileBlameViewerProps) {
  const [openPopoverIndex, setOpenPopoverIndex] = useState<number | null>(null);
  const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearCloseTimer, [clearCloseTimer]);

  const openPopover = useCallback(
    (idx: number) => {
      clearCloseTimer();
      setOpenPopoverIndex(idx);
    },
    [clearCloseTimer],
  );

  const scheduleClosePopover = useCallback(
    (idx: number) => {
      clearCloseTimer();
      closeTimerRef.current = setTimeout(() => {
        setOpenPopoverIndex((cur) => (cur === idx ? null : cur));
      }, 120);
    },
    [clearCloseTimer],
  );

  const lines = useMemo(() => splitBlobLines(blob.content), [blob.content]);
  const palette = resolvedTheme === "dark" ? BLAME_AGE_COLORS_DARK : BLAME_AGE_COLORS_LIGHT;

  const { minTs, maxTs } = useMemo(() => {
    const hunks = blame?.hunks ?? [];
    let min = Number.POSITIVE_INFINITY;
    let max = Number.NEGATIVE_INFINITY;
    for (const h of hunks) {
      const ts = Date.parse(h.commit.committed_at);
      if (!Number.isNaN(ts)) {
        if (ts < min) min = ts;
        if (ts > max) max = ts;
      }
    }
    if (!Number.isFinite(min) || !Number.isFinite(max)) {
      return { minTs: 0, maxTs: 0 };
    }
    return { minTs: min, maxTs: max };
  }, [blame]);

  if (loading) {
    return (
      <div
        data-testid="file-blame-loading"
        className="p-6 text-center text-xs text-text-muted"
      >
        Loading blame…
      </div>
    );
  }

  if (error) {
    return (
      <div
        data-testid="file-blame-error"
        className="flex flex-col items-center justify-center gap-2.5 px-6 py-8 text-center"
      >
        <p className="text-xs text-text-muted">Failed to load blame: {error}</p>
        {onRetry && (
          <Button variant="secondary" size="sm" onClick={onRetry}>
            Retry
          </Button>
        )}
      </div>
    );
  }

  if (blob.is_binary || blame?.is_binary) {
    return (
      <div
        data-testid="file-blame-binary"
        className="flex flex-col items-center justify-center gap-2 px-6 py-8 text-center"
      >
        <Badge variant="neutral">Binary File</Badge>
        <p className="text-xs text-text-muted">Git blame is not available for binary files.</p>
      </div>
    );
  }

  const hunks = blame?.hunks ?? [];
  if (hunks.length === 0) {
    return (
      <div
        data-testid="file-blame-empty"
        className="p-6 text-center text-xs text-text-muted"
      >
        No blame information available for this file.
      </div>
    );
  }

  return (
    <div data-testid="file-blame-viewer" className="bg-canvas text-xs">
      {/* Compact Older -> Newer 10-step age heat legend */}
      <div
        data-testid="blame-age-legend"
        className="flex items-center justify-end gap-2 border-b border-border-subtle bg-surface/60 px-4 py-1.5 text-[11px] text-text-muted"
      >
        <span>Older</span>
        <div
          className="inline-flex items-center gap-0.5"
          aria-label="Commit age color scale from older to newer"
        >
          {palette.map((color, bucketIdx) => (
            <span
              key={bucketIdx}
              data-testid={`blame-legend-step-${bucketIdx}`}
              className="inline-block h-2.5 w-2.5 rounded-[2px]"
              style={{ backgroundColor: color }}
            />
          ))}
        </div>
        <span>Newer</span>
      </div>

      {/* Contiguous blame hunks */}
      <div className="divide-y divide-border-subtle">
        {hunks.map((hunk, idx) => {
          const commit = hunk.commit;
          const ts = Date.parse(commit.committed_at);
          const bucket = computeBlameAgeBucket(ts, minTs, maxTs);
          const barColor = palette[bucket] ?? palette[5]!;
          const relTime = formatBlameRelativeTime(commit.committed_at);
          const displayAuthor = commit.author_username || commit.author_name || "Unknown";
          const avatarUrl = commitAuthorAvatarUrl(
            commit.author_username || commit.author_name,
            commit.author_email,
            commit.author_avatar_url,
          );
          const commitHref = buildCommitPath(org, repo, commit.sha);
          const prHref = commit.pr ? buildPullRequestPath(org, repo, commit.pr.number) : null;
          const { subject, body } = splitCommitMessage(commit);
          const isPopoverOpen = openPopoverIndex === idx;
          const hunkLines = lines.slice(Math.max(0, hunk.start_line - 1), hunk.end_line);

          return (
            <div
              key={`${commit.sha}-${hunk.start_line}-${hunk.end_line}`}
              data-testid="blame-hunk"
              data-age-bucket={bucket}
              className="flex items-stretch"
            >
              {/* Age indicator vertical bar */}
              <div
                data-testid="blame-age-bar"
                className="w-[3px] shrink-0"
                style={{ backgroundColor: barColor }}
                aria-hidden="true"
              />

              {/* Commit metadata column */}
              <div
                className="relative flex w-[260px] shrink-0 items-start gap-2 border-r border-border-subtle bg-surface/40 px-3 py-1.5 sm:w-[320px]"
                onMouseEnter={() => openPopover(idx)}
                onMouseLeave={() => scheduleClosePopover(idx)}
              >
                <span className="w-[82px] shrink-0 truncate pt-0.5 text-[11px] text-text-muted">
                  {relTime}
                </span>
                <div className="mt-0.5 shrink-0">
                  <Avatar kind="user" size="xs" name={displayAuthor} src={avatarUrl} />
                </div>
                <a
                  href={commitHref}
                  onClick={(e) => {
                    if (onNavigate) {
                      e.preventDefault();
                      onNavigate(commitHref);
                    }
                  }}
                  onFocus={() => openPopover(idx)}
                  onBlur={() => scheduleClosePopover(idx)}
                  className="min-w-0 flex-1 truncate pt-0.5 font-medium text-text-primary transition-colors hover:text-link hover:underline focus:outline-none focus:underline"
                >
                  {subject || commit.short_sha}
                </a>

                {/* Commit Hover Popover */}
                {isPopoverOpen && (
                  <div
                    role="dialog"
                    aria-label={`Commit details for ${commit.short_sha}`}
                    data-testid="blame-commit-popover"
                    onMouseEnter={() => openPopover(idx)}
                    onMouseLeave={() => scheduleClosePopover(idx)}
                    className="absolute left-3 top-full z-30 mt-1 w-[340px] max-w-[90vw] rounded-lg border border-border-subtle bg-surface-elevated p-3 text-xs shadow-lg"
                  >
                    <p className="font-semibold text-text-primary break-words">
                      {subject || commit.short_sha}
                    </p>
                    {body && (
                      <p className="mt-1.5 whitespace-pre-wrap break-words text-[11px] leading-relaxed text-text-muted">
                        {body}
                      </p>
                    )}

                    <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-border-subtle/70 pt-2 font-mono text-[11px]">
                      <div className="flex items-center gap-1.5">
                        {commit.additions !== undefined && (
                          <span className="font-semibold text-status-success">
                            +{commit.additions}
                          </span>
                        )}
                        {commit.deletions !== undefined && (
                          <span className="font-semibold text-status-danger">
                            -{commit.deletions}
                          </span>
                        )}
                      </div>
                      <a
                        href={commitHref}
                        onClick={(e) => {
                          if (onNavigate) {
                            e.preventDefault();
                            onNavigate(commitHref);
                          }
                        }}
                        className="text-text-muted hover:text-link hover:underline"
                      >
                        {commit.short_sha}
                      </a>
                    </div>

                    {commit.pr && prHref && (
                      <div className="mt-2 flex items-center gap-1.5 border-t border-border-subtle/70 pt-2">
                        <svg
                          aria-hidden="true"
                          viewBox="0 0 16 16"
                          width="13"
                          height="13"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="1.5"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          className="shrink-0 text-strata-teal"
                        >
                          <circle cx="4.5" cy="3.5" r="1.5" />
                          <circle cx="4.5" cy="12.5" r="1.5" />
                          <circle cx="11.5" cy="12.5" r="1.5" />
                          <path d="M4.5 5v6" />
                          <path d="M11.5 11V7a2.5 2.5 0 0 0-2.5-2.5H6" />
                        </svg>
                        <a
                          href={prHref}
                          onClick={(e) => {
                            if (onNavigate) {
                              e.preventDefault();
                              onNavigate(prHref);
                            }
                          }}
                          className="min-w-0 flex-1 truncate font-medium text-text-primary hover:text-link hover:underline"
                        >
                          {commit.pr.title}
                        </a>
                        <a
                          href={prHref}
                          onClick={(e) => {
                            if (onNavigate) {
                              e.preventDefault();
                              onNavigate(prHref);
                            }
                          }}
                          className="shrink-0 font-mono text-[11px] text-link hover:underline"
                        >
                          #{commit.pr.number}
                        </a>
                      </div>
                    )}

                    <div className="mt-2 flex items-center gap-2 border-t border-border-subtle/70 pt-2 text-[11px] text-text-muted">
                      <Avatar kind="user" size="xs" name={displayAuthor} src={avatarUrl} />
                      <span className="truncate">
                        <span className="font-medium text-text-primary">{displayAuthor}</span>{" "}
                        committed {relTime}
                      </span>
                    </div>
                  </div>
                )}
              </div>

              {/* Code lines column */}
              <div className={wrapLines ? "min-w-0 flex-1 py-1" : "min-w-0 flex-1 overflow-x-auto py-1"}>
                <div className="font-mono text-[12px] leading-5">
                  {hunkLines.map((lineText, lineOffset) => {
                    const lineNumber = hunk.start_line + lineOffset;
                    return (
                      <div
                        key={lineNumber}
                        data-line={lineNumber}
                        className="flex items-start px-2 hover:bg-surface/50"
                      >
                        <span className="w-10 shrink-0 select-none pr-3 text-right text-text-muted/70">
                          {lineNumber}
                        </span>
                        <code
                          className={
                            wrapLines
                              ? "min-w-0 flex-1 whitespace-pre-wrap break-all text-text-primary"
                              : "min-w-0 flex-1 whitespace-pre text-text-primary"
                          }
                        >
                          {highlightCodeLine(lineText, `${hunk.start_line}-${lineNumber}`)}
                        </code>
                      </div>
                    );
                  })}
                </div>
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
