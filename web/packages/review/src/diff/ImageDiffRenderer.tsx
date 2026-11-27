import { useEffect, useRef, useState } from "react";
import { Badge, Button } from "@stravin/ui";
import type { DiffRendererProps } from "./registry";

export type ImageDiffMode = "2-up" | "swipe" | "onion-skin" | "pixel-diff";

interface ImageDimensions {
  width: number;
  height: number;
}

interface PixelDiffSummary {
  changedPixels: number;
  totalPixels: number;
  changedPercent: number;
  status: "idle" | "computed" | "unavailable";
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

function computePixelDiff(
  beforeImg: HTMLImageElement,
  afterImg: HTMLImageElement,
  canvas: HTMLCanvasElement,
): PixelDiffSummary {
  const width = Math.max(beforeImg.naturalWidth || 1, afterImg.naturalWidth || 1);
  const height = Math.max(beforeImg.naturalHeight || 1, afterImg.naturalHeight || 1);
  canvas.width = width;
  canvas.height = height;

  const ctx = canvas.getContext("2d");
  if (!ctx) {
    return { changedPixels: 0, totalPixels: width * height, changedPercent: 0, status: "unavailable" };
  }

  const tmpBefore = document.createElement("canvas");
  tmpBefore.width = width;
  tmpBefore.height = height;
  const beforeCtx = tmpBefore.getContext("2d");

  const tmpAfter = document.createElement("canvas");
  tmpAfter.width = width;
  tmpAfter.height = height;
  const afterCtx = tmpAfter.getContext("2d");

  if (!beforeCtx || !afterCtx) {
    return { changedPixels: 0, totalPixels: width * height, changedPercent: 0, status: "unavailable" };
  }

  beforeCtx.drawImage(beforeImg, 0, 0);
  afterCtx.drawImage(afterImg, 0, 0);

  const beforeData = beforeCtx.getImageData(0, 0, width, height).data;
  const afterData = afterCtx.getImageData(0, 0, width, height).data;
  const out = ctx.createImageData(width, height);

  let changed = 0;
  const total = width * height;
  for (let i = 0; i < out.data.length; i += 4) {
    const dr = Math.abs((beforeData[i] ?? 0) - (afterData[i] ?? 0));
    const dg = Math.abs((beforeData[i + 1] ?? 0) - (afterData[i + 1] ?? 0));
    const db = Math.abs((beforeData[i + 2] ?? 0) - (afterData[i + 2] ?? 0));
    const da = Math.abs((beforeData[i + 3] ?? 0) - (afterData[i + 3] ?? 0));

    if (dr + dg + db + da > 16) {
      changed += 1;
      // Rivet Terracotta (#E06D53) highlight for changed pixels
      out.data[i] = 224;
      out.data[i + 1] = 109;
      out.data[i + 2] = 83;
      out.data[i + 3] = 255;
    } else {
      const luma = Math.round(
        0.299 * (afterData[i] ?? 0) +
          0.587 * (afterData[i + 1] ?? 0) +
          0.114 * (afterData[i + 2] ?? 0),
      );
      out.data[i] = luma;
      out.data[i + 1] = luma;
      out.data[i + 2] = luma;
      out.data[i + 3] = 72;
    }
  }

  ctx.putImageData(out, 0, 0);
  return {
    changedPixels: changed,
    totalPixels: total,
    changedPercent: total > 0 ? (changed / total) * 100 : 0,
    status: "computed",
  };
}

const MODES: { id: ImageDiffMode; label: string }[] = [
  { id: "2-up", label: "2-up" },
  { id: "swipe", label: "Swipe" },
  { id: "onion-skin", label: "Onion-Skin" },
  { id: "pixel-diff", label: "Pixel Diff" },
];

function normalizeInitialMode(viewMode: string): ImageDiffMode {
  if (
    viewMode === "2-up" ||
    viewMode === "swipe" ||
    viewMode === "onion-skin" ||
    viewMode === "pixel-diff"
  ) {
    return viewMode;
  }
  return "2-up";
}

/**
 * Lazy-loaded Phase 2 raster image diff renderer (PNG, JPEG, WebP, GIF).
 * Streams bytes strictly via stravin-web's sandboxed blob proxy.
 */
export function ImageDiffRenderer({
  file,
  viewMode,
  blobUrl,
  onComment,
}: DiffRendererProps) {
  const [mode, setMode] = useState<ImageDiffMode>(() => normalizeInitialMode(viewMode));
  const [swipePercent, setSwipePercent] = useState(50);
  const [onionOpacity, setOnionOpacity] = useState(50);
  const [beforeDims, setBeforeDims] = useState<ImageDimensions | null>(null);
  const [afterDims, setAfterDims] = useState<ImageDimensions | null>(null);
  const [pixelDiff, setPixelDiff] = useState<PixelDiffSummary>({
    changedPixels: 0,
    totalPixels: 0,
    changedPercent: 0,
    status: "idle",
  });

  const beforeImgRef = useRef<HTMLImageElement | null>(null);
  const afterImgRef = useRef<HTMLImageElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);

  const beforeSrc = file.oldBlobOid ? blobUrl(file.oldBlobOid) : "";
  const afterSrc = file.newBlobOid ? blobUrl(file.newBlobOid) : "";

  const delta = file.newSizeBytes - file.oldSizeBytes;
  const deltaLabel =
    delta === 0
      ? "0 B"
      : delta > 0
        ? `+${formatBytes(delta)}`
        : `-${formatBytes(Math.abs(delta))}`;

  useEffect(() => {
    if (mode !== "pixel-diff") return;
    const canvas = canvasRef.current;
    if (!canvas || !beforeSrc || !afterSrc) {
      setPixelDiff({ changedPixels: 0, totalPixels: 0, changedPercent: 0, status: "unavailable" });
      return;
    }

    const beforeEl = beforeImgRef.current;
    const afterEl = afterImgRef.current;
    if (
      beforeEl &&
      afterEl &&
      beforeEl.complete &&
      afterEl.complete &&
      beforeEl.naturalWidth > 0 &&
      afterEl.naturalWidth > 0
    ) {
      try {
        setPixelDiff(computePixelDiff(beforeEl, afterEl, canvas));
      } catch {
        setPixelDiff({ changedPixels: 0, totalPixels: 0, changedPercent: 0, status: "unavailable" });
      }
      return;
    }

    setPixelDiff({ changedPixels: 0, totalPixels: 0, changedPercent: 0, status: "unavailable" });
  }, [mode, beforeSrc, afterSrc, beforeDims, afterDims]);

  const recomputePixelDiff = () => {
    if (mode !== "pixel-diff") return;
    const canvas = canvasRef.current;
    const beforeEl = beforeImgRef.current;
    const afterEl = afterImgRef.current;
    if (!canvas || !beforeEl || !afterEl) return;
    if (beforeEl.naturalWidth > 0 && afterEl.naturalWidth > 0) {
      try {
        setPixelDiff(computePixelDiff(beforeEl, afterEl, canvas));
      } catch {
        setPixelDiff({ changedPixels: 0, totalPixels: 0, changedPercent: 0, status: "unavailable" });
      }
    }
  };

  return (
    <div data-testid="image-diff-renderer" className="space-y-3 bg-canvas/80 p-4 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="review">Image</Badge>
          <span className="font-mono text-text-primary">{file.mimeType}</span>
          <span className="font-mono text-text-muted">
            {formatBytes(file.oldSizeBytes)} → {formatBytes(file.newSizeBytes)} ({deltaLabel})
          </span>
        </div>

        <div
          role="tablist"
          aria-label="Image diff view modes"
          className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface p-0.5"
        >
          {MODES.map((m) => (
            <button
              key={m.id}
              type="button"
              role="tab"
              aria-selected={mode === m.id}
              onClick={() => setMode(m.id)}
              className={`cursor-pointer rounded px-2.5 py-1 text-xs font-medium transition-colors ${
                mode === m.id
                  ? "bg-slate-800 text-limestone-50"
                  : "text-text-muted hover:text-text-primary"
              }`}
            >
              {m.label}
            </button>
          ))}
        </div>
      </div>

      {mode === "2-up" && (
        <div data-testid="image-diff-2up" className="grid gap-4 md:grid-cols-2">
          <figure className="space-y-2 rounded-md border border-border-subtle bg-surface p-3">
            <figcaption className="flex items-center justify-between text-[11px] text-text-muted">
              <span className="font-semibold text-rivet-terracotta">Before</span>
              <span className="font-mono">
                {beforeDims ? `${beforeDims.width}×${beforeDims.height}` : "—"} ·{" "}
                {formatBytes(file.oldSizeBytes)}
              </span>
            </figcaption>
            {beforeSrc ? (
              <img
                src={beforeSrc}
                alt={`Before: ${file.path}`}
                onLoad={(e) =>
                  setBeforeDims({
                    width: e.currentTarget.naturalWidth,
                    height: e.currentTarget.naturalHeight,
                  })
                }
                className="max-h-96 w-full rounded border border-border-subtle bg-basalt-950 object-contain"
              />
            ) : (
              <div className="flex h-40 items-center justify-center rounded border border-dashed border-border-subtle text-text-muted">
                New image (no prior version)
              </div>
            )}
          </figure>

          <figure className="space-y-2 rounded-md border border-border-subtle bg-surface p-3">
            <figcaption className="flex items-center justify-between text-[11px] text-text-muted">
              <span className="font-semibold text-glacier-mint">After</span>
              <span className="font-mono">
                {afterDims ? `${afterDims.width}×${afterDims.height}` : "—"} ·{" "}
                {formatBytes(file.newSizeBytes)}
              </span>
            </figcaption>
            {afterSrc ? (
              <img
                src={afterSrc}
                alt={`After: ${file.path}`}
                onLoad={(e) =>
                  setAfterDims({
                    width: e.currentTarget.naturalWidth,
                    height: e.currentTarget.naturalHeight,
                  })
                }
                className="max-h-96 w-full rounded border border-border-subtle bg-basalt-950 object-contain"
              />
            ) : (
              <div className="flex h-40 items-center justify-center rounded border border-dashed border-border-subtle text-text-muted">
                Image deleted
              </div>
            )}
          </figure>
        </div>
      )}

      {mode === "swipe" && (
        <div data-testid="image-diff-swipe" className="space-y-3">
          <div className="flex items-center gap-3">
            <label htmlFor={`swipe-${file.path}`} className="font-mono text-[11px] text-text-muted">
              Swipe split: {swipePercent}%
            </label>
            <input
              id={`swipe-${file.path}`}
              aria-label="Swipe split position"
              type="range"
              min={0}
              max={100}
              value={swipePercent}
              onChange={(e) => setSwipePercent(Number(e.target.value))}
              className="flex-1 accent-strata-teal"
            />
          </div>
          <div className="relative overflow-hidden rounded-md border border-border-subtle bg-basalt-950">
            {beforeSrc && (
              <img
                src={beforeSrc}
                alt={`Before: ${file.path}`}
                className="block max-h-[28rem] w-full object-contain"
              />
            )}
            {afterSrc && (
              <img
                src={afterSrc}
                alt={`After: ${file.path}`}
                style={{ clipPath: `inset(0 ${100 - swipePercent}% 0 0)` }}
                className="pointer-events-none absolute inset-0 h-full w-full object-contain"
              />
            )}
            <div
              aria-hidden="true"
              style={{ left: `${swipePercent}%` }}
              className="pointer-events-none absolute inset-y-0 w-0.5 bg-glacier-mint shadow"
            />
          </div>
        </div>
      )}

      {mode === "onion-skin" && (
        <div data-testid="image-diff-onion" className="space-y-3">
          <div className="flex items-center gap-3">
            <label htmlFor={`onion-${file.path}`} className="font-mono text-[11px] text-text-muted">
              After opacity: {onionOpacity}%
            </label>
            <input
              id={`onion-${file.path}`}
              aria-label="Onion-skin opacity"
              type="range"
              min={0}
              max={100}
              value={onionOpacity}
              onChange={(e) => setOnionOpacity(Number(e.target.value))}
              className="flex-1 accent-strata-teal"
            />
          </div>
          <div className="relative overflow-hidden rounded-md border border-border-subtle bg-basalt-950">
            {beforeSrc && (
              <img
                src={beforeSrc}
                alt={`Before: ${file.path}`}
                className="block max-h-[28rem] w-full object-contain"
              />
            )}
            {afterSrc && (
              <img
                src={afterSrc}
                alt={`After: ${file.path}`}
                style={{ opacity: onionOpacity / 100 }}
                className="pointer-events-none absolute inset-0 h-full w-full object-contain"
              />
            )}
          </div>
        </div>
      )}

      {mode === "pixel-diff" && (
        <div data-testid="image-diff-pixel" className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-text-muted">
            <span>
              Highlighted changed pixels in{" "}
              <span className="font-mono text-rivet-terracotta">#E06D53</span>
            </span>
            <Badge variant={pixelDiff.changedPixels > 0 ? "warning" : "neutral"}>
              {pixelDiff.status === "computed"
                ? `${pixelDiff.changedPercent.toFixed(2)}% changed (${pixelDiff.changedPixels}/${pixelDiff.totalPixels} px)`
                : "Awaiting pixel comparison"}
            </Badge>
          </div>

          <div className="hidden" aria-hidden="true">
            {beforeSrc && (
              <img
                ref={beforeImgRef}
                src={beforeSrc}
                alt=""
                crossOrigin="anonymous"
                onLoad={recomputePixelDiff}
              />
            )}
            {afterSrc && (
              <img
                ref={afterImgRef}
                src={afterSrc}
                alt=""
                crossOrigin="anonymous"
                onLoad={recomputePixelDiff}
              />
            )}
          </div>

          <div className="flex items-center justify-center overflow-hidden rounded-md border border-border-subtle bg-basalt-950 p-2">
            <canvas
              ref={canvasRef}
              aria-label={`Pixel diff canvas for ${file.path}`}
              className="max-h-[28rem] max-w-full"
            />
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-border-subtle pt-3">
        {(afterSrc || beforeSrc) && (
          <a
            href={afterSrc || beforeSrc}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center rounded-md border border-border-subtle bg-surface px-2.5 py-1 text-xs font-medium text-glacier-mint transition-colors hover:bg-slate-800"
          >
            Open raw blob
          </a>
        )}
        <Button
          size="sm"
          variant="ghost"
          onClick={() => onComment({ kind: "file", filePath: file.path })}
        >
          Comment on file
        </Button>
      </div>
    </div>
  );
}

export default ImageDiffRenderer;
