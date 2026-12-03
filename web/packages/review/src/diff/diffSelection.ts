import type { AnnotationSide, SelectedLineRange } from "@pierre/diffs";
import type { DiffFileDescriptor, DiffHunk, LineAnchor } from "./registry";

const HUNK_HEADER_RE = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

function toAnchorSide(side?: AnnotationSide): "old" | "new" {
  return side === "deletions" ? "old" : "new";
}

function toPierreSide(side: "old" | "new"): AnnotationSide {
  return side === "old" ? "deletions" : "additions";
}

export function normalizeSelectedLineRange(
  filePath: string,
  range: SelectedLineRange,
): LineAnchor {
  const startSide = toAnchorSide(range.side);
  const rawEndSide = toAnchorSide(range.endSide ?? range.side);

  if (startSide === rawEndSide) {
    const startLine = Math.min(range.start, range.end);
    const endLine = Math.max(range.start, range.end);
    return {
      kind: "line",
      filePath,
      line: endLine,
      startLine,
      endLine,
      side: startSide,
    };
  }

  return {
    kind: "line",
    filePath,
    line: range.end,
    startLine: range.start,
    endLine: range.end,
    side: startSide,
    endSide: rawEndSide,
  };
}

export function toSelectedLineRange(anchor: LineAnchor | null): SelectedLineRange | null {
  if (!anchor) return null;
  const start = anchor.startLine ?? anchor.line;
  const end = anchor.endLine ?? anchor.line;
  const side = toPierreSide(anchor.side);
  if (anchor.endSide && anchor.endSide !== anchor.side) {
    return {
      start,
      end,
      side,
      endSide: toPierreSide(anchor.endSide),
    };
  }
  return {
    start: Math.min(start, end),
    end: Math.max(start, end),
    side,
  };
}

export function getAnnotationTarget(anchor: LineAnchor): {
  lineNumber: number;
  side: AnnotationSide;
} {
  if (anchor.endSide && anchor.endSide !== anchor.side) {
    return {
      lineNumber: anchor.endLine ?? anchor.line,
      side: toPierreSide(anchor.endSide),
    };
  }
  const lineNumber = Math.max(anchor.startLine ?? anchor.line, anchor.endLine ?? anchor.line);
  return {
    lineNumber,
    side: toPierreSide(anchor.side),
  };
}

function parseHunksFromUnifiedPatch(patch: string): DiffHunk[] {
  const hunks: DiffHunk[] = [];
  let current: DiffHunk | null = null;

  for (const rawLine of patch.replace(/\r\n/g, "\n").split("\n")) {
    const match = HUNK_HEADER_RE.exec(rawLine);
    if (match) {
      current = {
        oldStart: Number(match[1]),
        oldLines: match[2] !== undefined ? Number(match[2]) : 1,
        newStart: Number(match[3]),
        newLines: match[4] !== undefined ? Number(match[4]) : 1,
        header: rawLine,
        lines: [],
      };
      hunks.push(current);
      continue;
    }
    if (!current) continue;
    if (
      rawLine.startsWith("+") ||
      rawLine.startsWith("-") ||
      rawLine.startsWith(" ") ||
      rawLine.startsWith("\\")
    ) {
      current.lines.push(rawLine);
    }
  }

  return hunks;
}

function getFileHunks(file: DiffFileDescriptor): DiffHunk[] {
  if (file.hunks.length > 0) {
    return file.hunks;
  }
  if (file.unifiedPatch) {
    return parseHunksFromUnifiedPatch(file.unifiedPatch);
  }
  return [];
}

/**
 * Returns the selected added code lines (without leading `+`) ONLY when the
 * selection is a contiguous block of addition-only lines within a single hunk
 * on the new side. Returns null otherwise.
 */
export function extractContiguousAddedLines(
  file: DiffFileDescriptor,
  anchor: LineAnchor,
): string[] | null {
  if (anchor.side !== "new" || (anchor.endSide && anchor.endSide !== "new")) {
    return null;
  }

  const startLine = Math.min(anchor.startLine ?? anchor.line, anchor.endLine ?? anchor.line);
  const endLine = Math.max(anchor.startLine ?? anchor.line, anchor.endLine ?? anchor.line);
  if (startLine < 1 || endLine < startLine) {
    return null;
  }

  const expectedCount = endLine - startLine + 1;

  for (const hunk of getFileHunks(file)) {
    let newLine = hunk.newStart;
    const collected: string[] = [];
    let broken = false;

    for (const line of hunk.lines) {
      if (line.startsWith("\\")) {
        continue;
      }
      if (line.startsWith("-")) {
        if (collected.length > 0 && collected.length < expectedCount) {
          broken = true;
          break;
        }
        continue;
      }

      const lineNo = newLine;
      newLine += 1;

      if (line.startsWith("+")) {
        if (lineNo >= startLine && lineNo <= endLine) {
          collected.push(line.slice(1));
        }
      } else if (lineNo >= startLine && lineNo <= endLine) {
        broken = true;
        break;
      }
    }

    if (!broken && collected.length === expectedCount) {
      return collected;
    }
  }

  return null;
}

export function formatSuggestionBlock(lines: readonly string[]): string {
  return `\`\`\`suggestion\n${lines.join("\n")}\n\`\`\``;
}
