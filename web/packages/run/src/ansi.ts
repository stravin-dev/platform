export interface AnsiSegment {
  text: string;
  className: string;
}

const FG_CLASSES: Record<number, string> = {
  30: "text-text-muted",
  31: "text-rivet-terracotta",
  32: "text-glacier-mint",
  33: "text-accent-index",
  34: "text-accent-review",
  35: "text-accent-review",
  36: "text-strata-teal",
  37: "text-limestone-50",
  90: "text-text-muted",
  91: "text-rivet-terracotta",
  92: "text-glacier-mint",
  93: "text-accent-index",
  94: "text-accent-review",
  95: "text-accent-review",
  96: "text-glacier-mint",
  97: "text-limestone-50",
};

// Matches CSI escape sequences like ESC[32m, ESC[1;31m, or non-SGR control codes.
const ANSI_CSI_RE = /\x1b\[([0-9;]*)([A-Za-z])/g;

/**
 * Parses ANSI SGR color/style codes into safe text segments + Tailwind classes.
 * Non-SGR escape sequences are stripped; output is rendered as plain React text nodes.
 */
export function parseAnsiSegments(input: string): AnsiSegment[] {
  if (!input) return [];

  const segments: AnsiSegment[] = [];
  let bold = false;
  let dim = false;
  let fgClass = "";
  let lastIndex = 0;

  const currentClass = () => {
    const parts: string[] = [];
    if (bold) parts.push("font-semibold");
    if (dim) parts.push("opacity-70");
    if (fgClass) parts.push(fgClass);
    return parts.join(" ");
  };

  ANSI_CSI_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = ANSI_CSI_RE.exec(input)) !== null) {
    if (match.index > lastIndex) {
      segments.push({
        text: input.slice(lastIndex, match.index),
        className: currentClass(),
      });
    }
    lastIndex = ANSI_CSI_RE.lastIndex;

    const paramsRaw = match[1] ?? "";
    const command = match[2] ?? "";
    if (command !== "m") {
      // Strip non-SGR CSI sequences safely.
      continue;
    }

    const codes = paramsRaw === "" ? [0] : paramsRaw.split(";").map((n) => Number.parseInt(n, 10));
    for (const code of codes) {
      if (Number.isNaN(code) || code === 0) {
        bold = false;
        dim = false;
        fgClass = "";
      } else if (code === 1) {
        bold = true;
      } else if (code === 2) {
        dim = true;
      } else if (code === 22) {
        bold = false;
        dim = false;
      } else if (code === 39) {
        fgClass = "";
      } else if (code in FG_CLASSES) {
        fgClass = FG_CLASSES[code] ?? "";
      }
    }
  }

  if (lastIndex < input.length) {
    segments.push({
      text: input.slice(lastIndex),
      className: currentClass(),
    });
  }

  return segments;
}

/**
 * Determines whether a runner pool executes on an External OIDC runner pool
 * rather than Stravin's managed Hosted Pool.
 */
export function isExternalRunnerPool(pool: string | undefined): boolean {
  const normalized = (pool ?? "").toLowerCase();
  return (
    normalized.includes("external") ||
    normalized.includes("oidc") ||
    normalized.includes("self-hosted") ||
    normalized.includes("byoc")
  );
}
