import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import type { PullRequest } from "@stravin/ui";
import {
  BinaryMetadataRenderer,
  StackStrip,
  createDefaultDiffRendererRegistry,
  type DiffFileDescriptor,
} from "./index";

const sampleTextFile: DiffFileDescriptor = {
  path: "internal/web/handler.go",
  changeKind: "modify",
  mimeType: "text/x-go",
  extension: "go",
  isBinary: false,
  oldSizeBytes: 1200,
  newSizeBytes: 1400,
  hunks: [
    {
      oldStart: 1,
      oldLines: 1,
      newStart: 1,
      newLines: 2,
      header: "@@ -1,1 +1,2 @@",
      lines: [" package web", "+// comment"],
    },
  ],
};

const sampleBinaryFile: DiffFileDescriptor = {
  path: "assets/logo.png",
  changeKind: "modify",
  mimeType: "image/png",
  extension: "png",
  isBinary: true,
  oldBlobOid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  newBlobOid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  oldSizeBytes: 4096,
  newSizeBytes: 6144,
  hunks: [],
};

describe("DiffRendererRegistry", () => {
  it("selects CodeDiffRenderer for text files and BinaryMetadataRenderer for binary files", () => {
    const registry = createDefaultDiffRendererRegistry();

    const codeMatch = registry.resolve(sampleTextFile);
    expect(codeMatch?.id).toBe("code-diff");
    expect(codeMatch?.capabilities.viewModes).toEqual(["split", "unified"]);

    const binMatch = registry.resolve(sampleBinaryFile);
    expect(binMatch?.id).toBe("binary-metadata");
    expect(binMatch?.capabilities.inlineComments).toBe("file-only");
  });
});

describe("BinaryMetadataRenderer", () => {
  it("shows MIME type, byte sizes, blob OIDs, safe BFF download link, and file comment trigger", () => {
    const onComment = vi.fn();
    render(
      <BinaryMetadataRenderer
        file={sampleBinaryFile}
        viewMode="metadata"
        blobUrl={(oid) => `/api/v1/repos/default/platform/blobs/${oid}`}
        onComment={onComment}
      />,
    );

    expect(screen.getByText("image/png")).toBeInTheDocument();
    expect(screen.getByText(/4\.0 KiB → 6\.0 KiB/)).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Download blob" });
    expect(link).toHaveAttribute(
      "href",
      "/api/v1/repos/default/platform/blobs/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    );

    fireEvent.click(screen.getByRole("button", { name: "Comment on file" }));
    expect(onComment).toHaveBeenCalledWith({
      kind: "file",
      filePath: "assets/logo.png",
    });
  });
});

describe("StackStrip", () => {
  const basePr = (overrides: Partial<PullRequest>): PullRequest => ({
    id: "pr-1",
    tenant_id: "default",
    repo_id: "platform",
    number: 101,
    title: "feat: base auth",
    description: "",
    author_id: "user-1",
    source_branch: "feat/auth",
    target_branch: "main",
    head_commit_oid: "1111111111111111111111111111111111111111",
    base_commit_oid: "0000000000000000000000000000000000000000",
    object_format: "sha1",
    state: "OPEN",
    stack_id: "stk-1",
    stack_position: 1,
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-11-27T00:00:00Z",
    updated_at: "2026-11-27T00:00:00Z",
    ...overrides,
  });

  it("renders stacked PRs in position order, navigates on click, and updates merge mode", () => {
    const pr1 = basePr({ id: "pr-1", number: 101, stack_position: 1, title: "Base Auth" });
    const pr2 = basePr({
      id: "pr-2",
      number: 102,
      stack_position: 2,
      title: "Auth UI",
      parent_pull_request_id: "pr-1",
    });
    const onSelectPr = vi.fn();
    const onMergeModeChange = vi.fn();

    render(
      <StackStrip
        currentPr={pr2}
        members={[pr2, pr1]}
        mergeMode="FULL_STACK_ATOMIC"
        onSelectPr={onSelectPr}
        onMergeModeChange={onMergeModeChange}
      />,
    );

    expect(screen.getByText("Stack 2/2")).toBeInTheDocument();
    expect(screen.getByText("#101")).toBeInTheDocument();
    expect(screen.getByText("#102")).toBeInTheDocument();

    fireEvent.click(screen.getByText("#101").closest("button")!);
    expect(onSelectPr).toHaveBeenCalledWith("pr-1");

    fireEvent.change(screen.getByLabelText("Stack merge mode"), {
      target: { value: "BOTTOM_UP_CASCADE" },
    });
    expect(onMergeModeChange).toHaveBeenCalledWith("BOTTOM_UP_CASCADE");
  });
});
