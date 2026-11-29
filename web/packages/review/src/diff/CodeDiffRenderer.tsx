import { useMemo } from "react";
import { PatchDiff, Virtualizer } from "@pierre/diffs/react";
import { useTheme } from "@stravin/ui";
import { buildUnifiedPatch, type DiffRendererProps } from "./registry";

const DIFF_THEMES = {
  dark: "pierre-dark",
  light: "pierre-light",
} as const;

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
  const patch = useMemo(() => buildUnifiedPatch(file), [file]);
  const diffStyle = viewMode === "unified" ? "unified" : "split";

  return (
    <div
      data-testid="code-diff-renderer"
      data-theme={resolvedTheme}
      style={{ colorScheme: resolvedTheme }}
      className="overflow-x-auto bg-canvas"
    >
      <Virtualizer>
        <PatchDiff
          patch={patch}
          disableWorkerPool
          options={{
            diffStyle,
            theme: DIFF_THEMES,
            themeType: resolvedTheme,
            disableFileHeader: true,
            onLineClick: (lineEvent) => {
              const side = lineEvent.annotationSide === "deletions" ? "old" : "new";
              onComment({
                kind: "line",
                filePath: file.path,
                line: lineEvent.lineNumber,
                side,
              });
            },
          }}
        />
      </Virtualizer>
    </div>
  );
}

export default CodeDiffRenderer;
