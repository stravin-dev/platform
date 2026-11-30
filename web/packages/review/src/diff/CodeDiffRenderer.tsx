import { useCallback, useMemo } from "react";
import { PatchDiff, Virtualizer } from "@pierre/diffs/react";
import { useTheme } from "@stravin/ui";
import { buildUnifiedPatch, type DiffRendererProps } from "./registry";

const DIFF_THEMES = {
  dark: "pierre-dark",
  light: "pierre-light",
} as const;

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

/**
 * Lazy-loaded default code diff renderer powered by @pierre/diffs
 * (Shiki syntax highlighting + virtualized split/unified views).
 */
export function CodeDiffRenderer({
  file,
  viewMode,
  onComment,
}: DiffRendererProps) {
  const { resolvedTheme } = useTheme();
  const diffStyle: "split" | "unified" = viewMode === "unified" ? "unified" : "split";
  const patch = useMemo(
    () => normalizePatchForSplitLayout(buildUnifiedPatch(file)),
    [file],
  );
  const handleLineClick = useCallback(
    (lineEvent: { annotationSide?: string; lineNumber: number }) => {
      const side = lineEvent.annotationSide === "deletions" ? "old" : "new";
      onComment({
        kind: "line",
        filePath: file.path,
        line: lineEvent.lineNumber,
        side,
      });
    },
    [file.path, onComment],
  );
  const options = useMemo(
    () => ({
      diffStyle,
      theme: DIFF_THEMES,
      themeType: resolvedTheme,
      disableFileHeader: true,
      onLineClick: handleLineClick,
    }),
    [diffStyle, resolvedTheme, handleLineClick],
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
        <PatchDiff
          key={diffStyle}
          patch={patch}
          disableWorkerPool
          options={options}
        />
      </Virtualizer>
    </div>
  );
}

export default CodeDiffRenderer;
