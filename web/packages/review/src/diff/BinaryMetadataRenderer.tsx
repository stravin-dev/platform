import { Badge, Button } from "@stravin/ui";
import type { DiffRendererProps } from "./registry";

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

export function BinaryMetadataRenderer({
  file,
  blobUrl,
  onComment,
}: DiffRendererProps) {
  const delta = file.newSizeBytes - file.oldSizeBytes;
  const deltaLabel =
    delta === 0
      ? "0 B"
      : delta > 0
        ? `+${formatBytes(delta)}`
        : `-${formatBytes(Math.abs(delta))}`;
  const downloadOid = file.newBlobOid || file.oldBlobOid;
  const safeHref = downloadOid ? blobUrl(downloadOid) : undefined;

  return (
    <div
      data-testid="binary-metadata-renderer"
      className="flex flex-col gap-3 bg-canvas/70 p-4 text-xs text-text-muted sm:flex-row sm:items-center sm:justify-between"
    >
      <div className="space-y-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="gate">Binary</Badge>
          <span className="font-mono text-text-primary">
            {file.mimeType || "application/octet-stream"}
          </span>
          <span className="font-mono">
            {formatBytes(file.oldSizeBytes)} → {formatBytes(file.newSizeBytes)} ({deltaLabel})
          </span>
        </div>
        <div className="flex flex-wrap gap-x-4 gap-y-1 font-mono text-[11px]">
          {file.oldBlobOid && (
            <span>old: {file.oldBlobOid.slice(0, 12)}</span>
          )}
          {file.newBlobOid && (
            <span>new: {file.newBlobOid.slice(0, 12)}</span>
          )}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        {safeHref && (
          <a
            href={safeHref}
            download
            rel="noopener noreferrer"
            className="inline-flex items-center rounded-md border border-border-subtle bg-surface px-2.5 py-1 text-xs font-medium text-glacier-mint transition-colors hover:bg-slate-800"
          >
            Download blob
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

export default BinaryMetadataRenderer;
