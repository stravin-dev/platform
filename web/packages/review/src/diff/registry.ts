import type { ComponentType } from "react";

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
  hunks: DiffHunk[];
}

export interface LineAnchor {
  kind: "line";
  filePath: string;
  line: number;
  side: "old" | "new";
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
