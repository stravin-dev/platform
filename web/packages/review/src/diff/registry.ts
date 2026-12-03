import type { ComponentType } from "react";
import type { BackendDiffFile } from "@stravin/ui";

export interface DiffHunk {
  oldStart: number;
  oldLines: number;
  newStart: number;
  newLines: number;
  header: string;
  lines: string[];
}

export interface DiffFileDescriptor {
  path: string;
  oldPath?: string;
  changeKind: "add" | "modify" | "delete" | "rename";
  mimeType: string;
  extension: string;
  isBinary: boolean;
  oldBlobOid?: string;
  newBlobOid?: string;
  oldSizeBytes: number;
  newSizeBytes: number;
  additions?: number;
  deletions?: number;
  hunks: DiffHunk[];
  unifiedPatch?: string;
}

export interface LineAnchor {
  kind: "line";
  filePath: string;
  line: number;
  startLine?: number;
  endLine?: number;
  side: "old" | "new";
  endSide?: "old" | "new";
}

export interface RegionAnchor {
  kind: "region";
  filePath: string;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface FileAnchor {
  kind: "file";
  filePath: string;
}

export type CommentAnchor = LineAnchor | RegionAnchor | FileAnchor;

export interface DiffRendererProps {
  file: DiffFileDescriptor;
  viewMode: string;
  blobUrl: (blobOid: string) => string;
  onComment: (anchor: CommentAnchor) => void;
  activeAnchor?: CommentAnchor | null;
  onCancelComment?: () => void;
  onSubmitComment?: (anchor: CommentAnchor, body: string) => Promise<void> | void;
  commentSubmitting?: boolean;
}

export interface DiffRenderer {
  id: string;
  priority: number;
  matches: (file: DiffFileDescriptor) => boolean;
  capabilities: {
    inlineComments: "line" | "region" | "file-only";
    viewModes: string[];
  };
  load: () => Promise<{ default: ComponentType<DiffRendererProps> }>;
}

/**
 * Priority-ordered registry of lazy-loaded diff renderers per ADR-0004.
 * Higher priority values win; fallback renderers use low priority.
 */
export class DiffRendererRegistry {
  private readonly renderers: DiffRenderer[] = [];

  register(renderer: DiffRenderer): void {
    const idx = this.renderers.findIndex((r) => r.id === renderer.id);
    if (idx >= 0) {
      this.renderers[idx] = renderer;
    } else {
      this.renderers.push(renderer);
    }
    this.renderers.sort((a, b) => b.priority - a.priority);
  }

  resolve(file: DiffFileDescriptor): DiffRenderer | undefined {
    return this.renderers.find((r) => r.matches(file));
  }

  list(): readonly DiffRenderer[] {
    return this.renderers;
  }
}

const SAFE_RASTER_IMAGE_MIMES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
]);

const SAFE_RASTER_IMAGE_EXTENSIONS = new Set([
  "png",
  "jpg",
  "jpeg",
  "webp",
  "gif",
]);

export function isSafeRasterImage(file: DiffFileDescriptor): boolean {
  const mime = (file.mimeType || "").toLowerCase().split(";")[0]?.trim() ?? "";
  const ext = (file.extension || "").toLowerCase();
  if (mime === "image/svg+xml" || ext === "svg") {
    return false;
  }
  if (SAFE_RASTER_IMAGE_MIMES.has(mime)) {
    return true;
  }
  return file.isBinary && SAFE_RASTER_IMAGE_EXTENSIONS.has(ext);
}

export const imageDiffRenderer: DiffRenderer = {
  id: "image-diff",
  priority: 150,
  matches: isSafeRasterImage,
  capabilities: {
    inlineComments: "region",
    viewModes: ["2-up", "swipe", "onion-skin", "pixel-diff"],
  },
  load: () => import("./ImageDiffRenderer"),
};

export const codeDiffRenderer: DiffRenderer = {
  id: "code-diff",
  priority: 100,
  matches: (file) => !file.isBinary,
  capabilities: {
    inlineComments: "line",
    viewModes: ["split", "unified"],
  },
  load: () => import("./CodeDiffRenderer"),
};

export const binaryMetadataRenderer: DiffRenderer = {
  id: "binary-metadata",
  priority: 10,
  matches: () => true,
  capabilities: {
    inlineComments: "file-only",
    viewModes: ["metadata"],
  },
  load: () => import("./BinaryMetadataRenderer"),
};

export function createDefaultDiffRendererRegistry(): DiffRendererRegistry {
  const registry = new DiffRendererRegistry();
  registry.register(imageDiffRenderer);
  registry.register(codeDiffRenderer);
  registry.register(binaryMetadataRenderer);
  return registry;
}

export const defaultDiffRendererRegistry = createDefaultDiffRendererRegistry();

function extractExtension(filePath: string): string {
  const base = filePath.split("/").pop() ?? filePath;
  const dot = base.lastIndexOf(".");
  return dot > 0 ? base.slice(dot + 1).toLowerCase() : "";
}

function normalizeChangeKind(raw: string): DiffFileDescriptor["changeKind"] {
  const lower = raw.toLowerCase();
  if (lower === "add" || lower === "added") return "add";
  if (lower === "delete" || lower === "deleted") return "delete";
  if (lower === "rename" || lower === "renamed") return "rename";
  return "modify";
}

function formatLinePrefix(kind: string): string {
  const lower = kind.toLowerCase();
  if (lower === "add" || lower === "addition" || lower === "+") return "+";
  if (lower === "delete" || lower === "deletion" || lower === "-") return "-";
  return " ";
}

function decodeBase64Patch(raw: string): string {
  try {
    if (raw.startsWith("diff --git") || raw.startsWith("--- ") || raw.startsWith("@@ ")) {
      return raw;
    }
    return atob(raw);
  } catch {
    return raw;
  }
}

export function toDiffFileDescriptor(entry: BackendDiffFile): DiffFileDescriptor {
  return {
    path: entry.path,
    oldPath: entry.old_path,
    changeKind: normalizeChangeKind(entry.change_kind),
    mimeType: entry.mime_type || (entry.is_binary ? "application/octet-stream" : "text/plain"),
    extension: extractExtension(entry.path),
    isBinary: entry.is_binary,
    oldBlobOid: entry.old_blob_oid,
    newBlobOid: entry.new_blob_oid,
    oldSizeBytes: entry.old_size_bytes,
    newSizeBytes: entry.new_size_bytes,
    additions: entry.additions,
    deletions: entry.deletions,
    hunks: (entry.hunks ?? []).map((h) => ({
      oldStart: h.old_start,
      oldLines: h.old_lines,
      newStart: h.new_start,
      newLines: h.new_lines,
      header:
        h.header ||
        `@@ -${h.old_start},${h.old_lines} +${h.new_start},${h.new_lines} @@`,
      lines: (h.lines ?? []).map((l) => {
        const prefix = formatLinePrefix(l.kind);
        return l.content.startsWith(prefix) ? l.content : `${prefix}${l.content}`;
      }),
    })),
    unifiedPatch: entry.unified_patch ? decodeBase64Patch(entry.unified_patch) : undefined,
  };
}

export function buildUnifiedPatch(file: DiffFileDescriptor): string {
  if (file.unifiedPatch && file.unifiedPatch.trim().length > 0) {
    return file.unifiedPatch;
  }
  const oldHeader = file.changeKind === "add" ? "/dev/null" : `a/${file.oldPath ?? file.path}`;
  const newHeader = file.changeKind === "delete" ? "/dev/null" : `b/${file.path}`;
  const out: string[] = [
    `diff --git a/${file.oldPath ?? file.path} b/${file.path}`,
    `--- ${oldHeader}`,
    `+++ ${newHeader}`,
  ];
  for (const hunk of file.hunks) {
    out.push(
      hunk.header ||
        `@@ -${hunk.oldStart},${hunk.oldLines} +${hunk.newStart},${hunk.newLines} @@`,
    );
    for (const line of hunk.lines) {
      out.push(line);
    }
  }
  return `${out.join("\n")}\n`;
}
