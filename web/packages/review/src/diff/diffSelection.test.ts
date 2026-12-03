import { describe, expect, it } from "vitest";
import type { DiffFileDescriptor, LineAnchor } from "./registry";
import {
  extractContiguousAddedLines,
  formatSuggestionBlock,
  getAnnotationTarget,
  normalizeSelectedLineRange,
  toSelectedLineRange,
} from "./diffSelection";

const MULTI_HUNK_FILE: DiffFileDescriptor = {
  path: "src/math.ts",
  changeKind: "modify",
  mimeType: "text/plain",
  extension: "ts",
  isBinary: false,
  oldSizeBytes: 200,
  newSizeBytes: 240,
  additions: 5,
  deletions: 2,
  hunks: [
    {
      oldStart: 1,
      oldLines: 4,
      newStart: 1,
      newLines: 5,
      header: "@@ -1,4 +1,5 @@",
      lines: [
        " export function add(a: number, b: number) {",
        "-  return a + b;",
        "+  const sum = a + b;",
        "+  return sum;",
        " }",
        " export const ZERO = 0;",
      ],
    },
    {
      oldStart: 20,
      oldLines: 3,
      newStart: 21,
      newLines: 5,
      header: "@@ -20,3 +21,5 @@",
      lines: [
        " export function sub(a: number, b: number) {",
        "-  return a - b;",
        "+  const diff = a - b;",
        "+  // log diff",
        "+  return diff;",
        " }",
      ],
    },
  ],
};

const PATCH_ONLY_ADDED_FILE: DiffFileDescriptor = {
  path: "src/new.ts",
  changeKind: "add",
  mimeType: "text/plain",
  extension: "ts",
  isBinary: false,
  oldSizeBytes: 0,
  newSizeBytes: 60,
  additions: 3,
  deletions: 0,
  hunks: [],
  unifiedPatch: [
    "diff --git a/src/new.ts b/src/new.ts",
    "new file mode 100644",
    "--- /dev/null",
    "+++ b/src/new.ts",
    "@@ -0,0 +1,3 @@",
    "+const first = 1;",
    "+const second = 2;",
    "+const third = first + second;",
    "",
  ].join("\n"),
};

describe("diffSelection helpers (#351)", () => {
  describe("normalizeSelectedLineRange & toSelectedLineRange", () => {
    it("normalizes single-line selection on additions side", () => {
      const anchor = normalizeSelectedLineRange("src/math.ts", {
        start: 3,
        end: 3,
        side: "additions",
      });
      expect(anchor).toEqual({
        kind: "line",
        filePath: "src/math.ts",
        line: 3,
        startLine: 3,
        endLine: 3,
        side: "new",
      });
      expect(toSelectedLineRange(anchor)).toEqual({
        start: 3,
        end: 3,
        side: "additions",
      });
    });

    it("normalizes reversed (bottom-to-top) multi-line range so startLine <= endLine and line === endLine", () => {
      const anchor = normalizeSelectedLineRange("src/math.ts", {
        start: 5,
        end: 2,
        side: "additions",
      });
      expect(anchor).toEqual({
        kind: "line",
        filePath: "src/math.ts",
        line: 5,
        startLine: 2,
        endLine: 5,
        side: "new",
      });
      expect(getAnnotationTarget(anchor)).toEqual({
        lineNumber: 5,
        side: "additions",
      });
    });

    it("maps deletions side to old and back to deletions", () => {
      const anchor = normalizeSelectedLineRange("src/math.ts", {
        start: 2,
        end: 2,
        side: "deletions",
      });
      expect(anchor.side).toBe("old");
      expect(getAnnotationTarget(anchor)).toEqual({
        lineNumber: 2,
        side: "deletions",
      });
      expect(toSelectedLineRange(anchor)).toEqual({
        start: 2,
        end: 2,
        side: "deletions",
      });
    });

    it("preserves cross-side selection endSide", () => {
      const anchor = normalizeSelectedLineRange("src/math.ts", {
        start: 2,
        side: "deletions",
        end: 4,
        endSide: "additions",
      });
      expect(anchor.side).toBe("old");
      expect(anchor.endSide).toBe("new");
      expect(getAnnotationTarget(anchor)).toEqual({
        lineNumber: 4,
        side: "additions",
      });
      expect(toSelectedLineRange(anchor)).toEqual({
        start: 2,
        side: "deletions",
        end: 4,
        endSide: "additions",
      });
    });

    it("returns null from toSelectedLineRange when anchor is null", () => {
      expect(toSelectedLineRange(null)).toBeNull();
    });
  });

  describe("extractContiguousAddedLines", () => {
    it("extracts a single added line without leading '+'", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 2,
        startLine: 2,
        endLine: 2,
        side: "new",
      };
      expect(extractContiguousAddedLines(MULTI_HUNK_FILE, anchor)).toEqual([
        "  const sum = a + b;",
      ]);
    });

    it("extracts a multi-line contiguous block of added lines", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 24,
        startLine: 22,
        endLine: 24,
        side: "new",
      };
      expect(extractContiguousAddedLines(MULTI_HUNK_FILE, anchor)).toEqual([
        "  const diff = a - b;",
        "  // log diff",
        "  return diff;",
      ]);
    });

    it("parses unifiedPatch when file.hunks is empty", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/new.ts",
        line: 3,
        startLine: 2,
        endLine: 3,
        side: "new",
      };
      expect(extractContiguousAddedLines(PATCH_ONLY_ADDED_FILE, anchor)).toEqual([
        "const second = 2;",
        "const third = first + second;",
      ]);
    });

    it("rejects selection containing a context line", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 3,
        startLine: 1,
        endLine: 3,
        side: "new",
      };
      expect(extractContiguousAddedLines(MULTI_HUNK_FILE, anchor)).toBeNull();
    });

    it("rejects selection on the deletions (old) side", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 2,
        startLine: 2,
        endLine: 2,
        side: "old",
      };
      expect(extractContiguousAddedLines(MULTI_HUNK_FILE, anchor)).toBeNull();
    });

    it("rejects cross-side selection spanning deletions and additions", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 3,
        startLine: 2,
        endLine: 3,
        side: "old",
        endSide: "new",
      };
      expect(extractContiguousAddedLines(MULTI_HUNK_FILE, anchor)).toBeNull();
    });

    it("rejects non-contiguous selection spanning across hunks", () => {
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 22,
        startLine: 2,
        endLine: 22,
        side: "new",
      };
      expect(extractContiguousAddedLines(MULTI_HUNK_FILE, anchor)).toBeNull();
    });

    it("rejects additions separated by a deletion line in the same hunk", () => {
      const interleavedFile: DiffFileDescriptor = {
        ...MULTI_HUNK_FILE,
        hunks: [
          {
            oldStart: 1,
            oldLines: 1,
            newStart: 1,
            newLines: 2,
            header: "@@ -1,1 +1,2 @@",
            lines: ["+line one", "-removed", "+line two"],
          },
        ],
      };
      const anchor: LineAnchor = {
        kind: "line",
        filePath: "src/math.ts",
        line: 2,
        startLine: 1,
        endLine: 2,
        side: "new",
      };
      expect(extractContiguousAddedLines(interleavedFile, anchor)).toBeNull();
    });
  });

  describe("formatSuggestionBlock", () => {
    it("wraps lines in a fenced suggestion code block", () => {
      expect(formatSuggestionBlock(["const x = 1;", "const y = 2;"])).toBe(
        "```suggestion\nconst x = 1;\nconst y = 2;\n```",
      );
    });
  });
});
