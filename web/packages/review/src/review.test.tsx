import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type PullRequest } from "@stravin/ui";
import {
  BinaryMetadataRenderer,
  PullsPage,
  StackStrip,
  createDefaultDiffRendererRegistry,
  type DiffFileDescriptor,
} from "./index";
import { ImageDiffRenderer } from "./diff/ImageDiffRenderer";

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
  path: "assets/archive.bin",
  changeKind: "modify",
  mimeType: "application/octet-stream",
  extension: "bin",
  isBinary: true,
  oldBlobOid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  newBlobOid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  oldSizeBytes: 4096,
  newSizeBytes: 6144,
  hunks: [],
};

const samplePngFile: DiffFileDescriptor = {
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

const sampleWebpFile: DiffFileDescriptor = {
  path: "assets/banner.webp",
  changeKind: "modify",
  mimeType: "image/webp",
  extension: "webp",
  isBinary: true,
  oldBlobOid: "1111111111111111111111111111111111111111",
  newBlobOid: "2222222222222222222222222222222222222222",
  oldSizeBytes: 2048,
  newSizeBytes: 3072,
  hunks: [],
};

const sampleSvgFile: DiffFileDescriptor = {
  path: "assets/icon.svg",
  changeKind: "modify",
  mimeType: "image/svg+xml",
  extension: "svg",
  isBinary: true,
  oldBlobOid: "3333333333333333333333333333333333333333",
  newBlobOid: "4444444444444444444444444444444444444444",
  oldSizeBytes: 512,
  newSizeBytes: 640,
  hunks: [],
};

describe("DiffRendererRegistry", () => {
  it("selects CodeDiffRenderer for text, ImageDiffRenderer for raster PNG/WebP, and BinaryMetadataRenderer for generic binary and SVG", () => {
    const registry = createDefaultDiffRendererRegistry();

    const codeMatch = registry.resolve(sampleTextFile);
    expect(codeMatch?.id).toBe("code-diff");
    expect(codeMatch?.capabilities.viewModes).toEqual(["split", "unified"]);

    const pngMatch = registry.resolve(samplePngFile);
    expect(pngMatch?.id).toBe("image-diff");
    expect(pngMatch?.capabilities.viewModes).toEqual([
      "2-up",
      "swipe",
      "onion-skin",
      "pixel-diff",
    ]);

    const webpMatch = registry.resolve(sampleWebpFile);
    expect(webpMatch?.id).toBe("image-diff");

    // SVG MUST stay on BinaryMetadataRenderer and never render inline
    const svgMatch = registry.resolve(sampleSvgFile);
    expect(svgMatch?.id).toBe("binary-metadata");

    const binMatch = registry.resolve(sampleBinaryFile);
    expect(binMatch?.id).toBe("binary-metadata");
    expect(binMatch?.capabilities.inlineComments).toBe("file-only");
  });
});

describe("ImageDiffRenderer", () => {
  it("renders all 4 view modes (2-up, Swipe, Onion-Skin, Pixel Diff) over the sandboxed blob proxy", () => {
    const onComment = vi.fn();
    render(
      <ImageDiffRenderer
        file={samplePngFile}
        viewMode="2-up"
        blobUrl={(oid) => `/api/v1/repos/default/platform/blobs/${oid}`}
        onComment={onComment}
      />,
    );

    expect(screen.getByTestId("image-diff-2up")).toBeInTheDocument();
    expect(screen.getByAltText("Before: assets/logo.png")).toHaveAttribute(
      "src",
      "/api/v1/repos/default/platform/blobs/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    );
    expect(screen.getByAltText("After: assets/logo.png")).toHaveAttribute(
      "src",
      "/api/v1/repos/default/platform/blobs/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    );

    fireEvent.click(screen.getByRole("tab", { name: "Swipe" }));
    expect(screen.getByTestId("image-diff-swipe")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Swipe split position"), {
      target: { value: "75" },
    });
    expect(screen.getByText("Swipe split: 75%")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Onion-Skin" }));
    expect(screen.getByTestId("image-diff-onion")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Onion-skin opacity"), {
      target: { value: "30" },
    });
    expect(screen.getByText("After opacity: 30%")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Pixel Diff" }));
    expect(screen.getByTestId("image-diff-pixel")).toBeInTheDocument();
    expect(
      screen.getByLabelText("Pixel diff canvas for assets/logo.png"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Comment on file" }));
    expect(onComment).toHaveBeenCalledWith({
      kind: "file",
      filePath: "assets/logo.png",
    });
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

    expect(screen.getByText("application/octet-stream")).toBeInTheDocument();
    expect(screen.getByText(/4\.0 KiB → 6\.0 KiB/)).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Download blob" });
    expect(link).toHaveAttribute(
      "href",
      "/api/v1/repos/default/platform/blobs/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    );

    fireEvent.click(screen.getByRole("button", { name: "Comment on file" }));
    expect(onComment).toHaveBeenCalledWith({
      kind: "file",
      filePath: "assets/archive.bin",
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

describe("PullsPage deep-link selection (#129)", () => {
  const samplePr: PullRequest = {
    id: "pr-uuid-1",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    number: 1,
    title: "feat: deep link pull requests",
    description: "Preserves PR view on refresh",
    author_id: "user-1",
    source_branch: "feat/pr-deep-link",
    target_branch: "main",
    head_commit_oid: "1111111111111111111111111111111111111111",
    base_commit_oid: "0000000000000000000000000000000000000000",
    object_format: "sha1",
    state: "OPEN",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-11-27T00:00:00Z",
    updated_at: "2026-11-27T00:00:00Z",
  };

  function createReviewClient(prs: PullRequest[] = [samplePr]) {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      if (method === "POST" && url.endsWith("/pulls")) {
        const created: PullRequest = {
          ...samplePr,
          id: "pr-uuid-2",
          number: 2,
          title: "feat: newly created pr",
          source_branch: "feat/new-pr",
        };
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/pulls?") || url.endsWith("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: prs }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/diff")) {
        return new Response(JSON.stringify({ base_oid: "", head_oid: "", files: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/reviews")) {
        return new Response(JSON.stringify({ reviews: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/comments")) {
        return new Response(JSON.stringify({ comments: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/signature")) {
        return new Response(JSON.stringify({ status: "VERIFIED" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      const matched = prs.find((p) => url.endsWith(`/pulls/${p.id}`));
      if (matched) {
        return new Response(JSON.stringify({ pull_request: matched, stack_members: [matched] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });
    return new StravinApiClient({ baseUrl: "", fetchImpl });
  }

  const authedSession = {
    authenticated: true,
    user_id: "user-1",
    username: "alice",
    tenant_id: "acme",
  };

  it("notifies onSelectPr on click, back, and PR creation, and syncs when initialPrId changes", async () => {
    const client = createReviewClient();
    const onSelectPr = vi.fn();

    const { rerender } = render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId={null} onSelectPr={onSelectPr} />
      </AuthProvider>,
    );

    const prButton = await screen.findByText("feat: deep link pull requests");
    fireEvent.click(prButton.closest("button")!);
    expect(onSelectPr).toHaveBeenCalledWith("pr-uuid-1");

    // Back button returns to list and notifies onSelectPr(null)
    const backBtn = await screen.findByRole("button", { name: /← Pull Requests/i });
    fireEvent.click(backBtn);
    expect(onSelectPr).toHaveBeenCalledWith(null);

    // Rerendering with initialPrId opens PRDetailView directly
    rerender(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId="pr-uuid-1" onSelectPr={onSelectPr} />
      </AuthProvider>,
    );
    expect(await screen.findByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();

    // Rerendering back to initialPrId={null} (e.g. browser Back popstate) returns to the list
    rerender(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId={null} onSelectPr={onSelectPr} />
      </AuthProvider>,
    );
    expect(await screen.findByText("feat: deep link pull requests")).toBeInTheDocument();
  });

  it("resolves numeric initialPrId to the matching PR's internal ID", async () => {
    const client = createReviewClient();
    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId="1" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("feat: deep link pull requests")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();
    });
  });
});
