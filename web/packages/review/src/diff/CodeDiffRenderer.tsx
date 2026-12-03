import { useCallback, useMemo, useRef, useState } from "react";
import type { DiffLineAnnotation, SelectedLineRange } from "@pierre/diffs";
import { PatchDiff, Virtualizer } from "@pierre/diffs/react";
import { useTheme } from "@stravin/ui";
import {
  MarkdownCommentBox,
  type MarkdownCommentBoxHandle,
} from "../MarkdownCommentBox";
import {
  extractContiguousAddedLines,
  formatSuggestionBlock,
  getAnnotationTarget,
  normalizeSelectedLineRange,
  toSelectedLineRange,
} from "./diffSelection";
import {
  buildUnifiedPatch,
  type DiffFileDescriptor,
  type DiffRendererProps,
  type LineAnchor,
} from "./registry";

const DIFF_THEMES = {
  dark: "pierre-dark",
  light: "pierre-light",
} as const;

interface InlineComposerAnnotation {
  kind: "composer";
  anchor: LineAnchor;
}

/**
 * Strips `new file mode` / `deleted file mode` git header lines before the first
 * hunk so @pierre/diffs treats added and deleted files as two-sided diffs when
 * `diffStyle: "split"` is requested (otherwise @pierre/diffs omits the empty
 * column and forces `data-diff-type="single"`).
 */
function normalizePatchForSplitLayout(patch: string): string {
  const lines = patch.split("\n");
  const out: string[] = [];
  let inHeader = true;

  for (const line of lines) {
    if (inHeader && line.startsWith("@@ ")) {
      inHeader = false;
    }
    if (
      inHeader &&
      (line.startsWith("new file mode") || line.startsWith("deleted file mode"))
    ) {
      continue;
    }
    out.push(line);
  }

  return out.join("\n");
}

function formatLineRangeLabel(anchor: LineAnchor): string {
  const start = anchor.startLine ?? anchor.line;
  const end = anchor.endLine ?? anchor.line;
  if (start !== end) {
    return `Commenting on lines ${Math.min(start, end)}–${Math.max(start, end)}`;
  }
  return `Commenting on line ${end}`;
}

interface InlineDiffCommentComposerProps {
  file: DiffFileDescriptor;
  anchor: LineAnchor;
  disabled: boolean;
  onCancel: () => void;
  onSubmit: (anchor: LineAnchor, body: string) => Promise<void> | void;
}

function InlineDiffCommentComposer({
  file,
  anchor,
  disabled,
  onCancel,
  onSubmit,
}: InlineDiffCommentComposerProps) {
  const composerRef = useRef<MarkdownCommentBoxHandle | null>(null);
  const target = getAnnotationTarget(anchor);
  const suggestedLines = useMemo(
    () => extractContiguousAddedLines(file, anchor),
    [file, anchor],
  );

  const handleInsertSuggestion = useCallback(() => {
    if (!suggestedLines) return;
    composerRef.current?.appendText(formatSuggestionBlock(suggestedLines));
  }, [suggestedLines]);

  const handleSubmit = useCallback(
    async (body: string) => {
      await onSubmit(anchor, body);
    },
    [anchor, onSubmit],
  );

  return (
    <div
      data-testid="inline-diff-comment-box"
      data-anchor-line={target.lineNumber}
      data-anchor-side={target.side}
      className="border-y border-border-subtle bg-surface/95 p-3 font-sans text-text-primary shadow-sm"
    >
      <div className="mb-2 flex items-center justify-between gap-2 text-xs text-text-muted">
        <span className="font-mono">{formatLineRangeLabel(anchor)}</span>
      </div>
      <MarkdownCommentBox
        composerRef={composerRef}
        autoFocus
        disabled={disabled}
        ariaLabel="Inline comment body"
        placeholder="Write an inline review comment…"
        submitLabel="Comment"
        onCancel={onCancel}
        onSubmit={handleSubmit}
        renderFooterActions={({ isBusy }) =>
          suggestedLines ? (
            <button
              type="button"
              disabled={isBusy}
              onClick={handleInsertSuggestion}
              className="cursor-pointer rounded-md border border-border-subtle bg-surface-elevated/60 px-3 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-50"
            >
              Suggest change
            </button>
          ) : null
        }
      />
    </div>
  );
}

/**
 * Lazy-loaded default code diff renderer powered by @pierre/diffs
 * (Shiki syntax highlighting + virtualized split/unified views).
 */
export function CodeDiffRenderer({
  file,
  viewMode,
  onComment,
  activeAnchor,
  onCancelComment,
  onSubmitComment,
  commentSubmitting = false,
}: DiffRendererProps) {
  const { resolvedTheme } = useTheme();
  const diffStyle: "split" | "unified" = viewMode === "unified" ? "unified" : "split";
  const isControlled = activeAnchor !== undefined;
  const [localAnchor, setLocalAnchor] = useState<LineAnchor | null>(null);

  const fileLineAnchor = useMemo<LineAnchor | null>(() => {
    if (isControlled) {
      if (activeAnchor && activeAnchor.kind === "line" && activeAnchor.filePath === file.path) {
        return activeAnchor;
      }
      return null;
    }
    return localAnchor;
  }, [isControlled, activeAnchor, file.path, localAnchor]);

  const patch = useMemo(
    () => normalizePatchForSplitLayout(buildUnifiedPatch(file)),
    [file],
  );

  const selectedLines = useMemo(
    () => toSelectedLineRange(fileLineAnchor),
    [fileLineAnchor],
  );

  const handleLineSelected = useCallback(
    (range: SelectedLineRange | null) => {
      if (!range) {
        if (!isControlled) {
          setLocalAnchor(null);
        }
        onCancelComment?.();
        return;
      }
      const nextAnchor = normalizeSelectedLineRange(file.path, range);
      if (!isControlled) {
        setLocalAnchor(nextAnchor);
      }
      onComment(nextAnchor);
    },
    [file.path, isControlled, onCancelComment, onComment],
  );

  const handleCancel = useCallback(() => {
    if (!isControlled) {
      setLocalAnchor(null);
    }
    onCancelComment?.();
  }, [isControlled, onCancelComment]);

  const handleSubmit = useCallback(
    async (anchor: LineAnchor, body: string) => {
      if (onSubmitComment) {
        await onSubmitComment(anchor, body);
      }
      if (!isControlled) {
        setLocalAnchor(null);
      }
    },
    [isControlled, onSubmitComment],
  );

  const lineAnnotations = useMemo<DiffLineAnnotation<InlineComposerAnnotation>[]>(() => {
    if (!fileLineAnchor) return [];
    const target = getAnnotationTarget(fileLineAnchor);
    return [
      {
        side: target.side,
        lineNumber: target.lineNumber,
        metadata: { kind: "composer", anchor: fileLineAnchor },
      },
    ];
  }, [fileLineAnchor]);

  const renderAnnotation = useCallback(
    (annotation: DiffLineAnnotation<InlineComposerAnnotation>) => {
      if (annotation.metadata.kind !== "composer") return null;
      return (
        <InlineDiffCommentComposer
          file={file}
          anchor={annotation.metadata.anchor}
          disabled={commentSubmitting}
          onCancel={handleCancel}
          onSubmit={handleSubmit}
        />
      );
    },
    [file, commentSubmitting, handleCancel, handleSubmit],
  );

  const options = useMemo(
    () => ({
      diffStyle,
      theme: DIFF_THEMES,
      themeType: resolvedTheme,
      disableFileHeader: true,
      enableLineSelection: true,
      onLineSelected: handleLineSelected,
    }),
    [diffStyle, resolvedTheme, handleLineSelected],
  );

  return (
    <div
      data-testid="code-diff-renderer"
      data-theme={resolvedTheme}
      data-view-mode={diffStyle}
      style={{ colorScheme: resolvedTheme }}
      className="overflow-x-auto bg-canvas"
    >
      <Virtualizer>
        <PatchDiff<InlineComposerAnnotation>
          key={diffStyle}
          patch={patch}
          disableWorkerPool
          options={options}
          selectedLines={selectedLines}
          lineAnnotations={lineAnnotations}
          renderAnnotation={renderAnnotation}
        />
      </Virtualizer>
    </div>
  );
}

export default CodeDiffRenderer;
