import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type InlineComment, type PullRequest, type ReviewItem, type VerifiedCommit } from "@stravin/ui";
import {
  BinaryMetadataRenderer,
  PRDetailView,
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
    expect(onSelectPr).toHaveBeenCalledWith("101");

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
      const matched = prs.find(
        (p) => url.endsWith(`/pulls/${p.id}`) || url.endsWith(`/pulls/${p.number}`),
      );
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

  it("notifies onSelectPr with PR number on click, opens Overview tab by default, and supports legacy UUID bookmarks", async () => {
    const client = createReviewClient();
    const onSelectPr = vi.fn();

    const { rerender } = render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId={null} onSelectPr={onSelectPr} />
      </AuthProvider>,
    );

    const prButton = await screen.findByText("deep link pull requests");
    fireEvent.click(prButton.closest("button")!);
    expect(onSelectPr).toHaveBeenCalledWith("1");

    // Opens on Overview tab by default (not Files Changed)
    const overviewTab = await screen.findByRole("tab", { name: /^Overview/i });
    expect(overviewTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: /^Files Changed/i })).toHaveAttribute(
      "aria-selected",
      "false",
    );

    // Back button returns to list and notifies onSelectPr(null)
    const backBtn = await screen.findByRole("button", { name: /← Pull Requests/i });
    fireEvent.click(backBtn);
    expect(onSelectPr).toHaveBeenCalledWith(null);

    // Rerendering with legacy UUID initialPrId still opens PRDetailView directly on Overview
    rerender(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId="pr-uuid-1" onSelectPr={onSelectPr} />
      </AuthProvider>,
    );
    expect(await screen.findByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");

    // Rerendering back to initialPrId={null} (e.g. browser Back popstate) returns to the list
    rerender(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId={null} onSelectPr={onSelectPr} />
      </AuthProvider>,
    );
    expect(await screen.findByText("deep link pull requests")).toBeInTheDocument();
  });

  it("loads numeric initialPrId directly on Overview tab even for MERGED PRs not in the OPEN list", async () => {
    const mergedPr: PullRequest = {
      ...samplePr,
      id: "pr-uuid-merged-5",
      number: 5,
      title: "feat: merged direct link",
      state: "MERGED",
    };
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/pulls?") || url.endsWith("/pulls")) {
        // Default OPEN list does NOT contain the merged PR.
        return new Response(JSON.stringify({ pull_requests: [] }), {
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
      if (url.endsWith("/pulls/5")) {
        return new Response(JSON.stringify({ pull_request: mergedPr, stack_members: [mergedPr] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });
    const client = new StravinApiClient({ baseUrl: "", fetchImpl });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId="5" />
      </AuthProvider>,
    );

    expect(await screen.findByText("merged direct link")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");
  });

  it("resets active tab back to Overview when switching to a different PR", async () => {
    const secondPr: PullRequest = {
      ...samplePr,
      id: "pr-uuid-2",
      number: 2,
      title: "feat: second stacked PR",
    };
    const client = createReviewClient([samplePr, secondPr]);

    const { rerender } = render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId="1" />
      </AuthProvider>,
    );

    const filesTab = await screen.findByRole("tab", { name: /^Files Changed/i });
    fireEvent.click(filesTab);
    expect(filesTab).toHaveAttribute("aria-selected", "true");

    rerender(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" initialPrId="2" />
      </AuthProvider>,
    );

    expect(await screen.findByText("second stacked PR")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");
  });
});

describe("PRDetailView Overview & Commits tabs (#131)", () => {
  const authedSession = {
    authenticated: true,
    user_id: "user-alice",
    username: "alice",
    tenant_id: "acme",
  };

  const basePr: PullRequest = {
    id: "pr-131",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    number: 131,
    title: "feat: overview timeline and grouped commits",
    description: "Adds unified newest-first activity feed on Overview.",
    author_id: "alice",
    source_branch: "feat/overview",
    target_branch: "main",
    head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    base_commit_oid: "0000000000000000000000000000000000000000",
    object_format: "sha1",
    state: "OPEN",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-11-27T08:00:00Z",
    updated_at: "2026-11-29T10:00:00Z",
  };

  const sampleCommits: VerifiedCommit[] = [
    {
      oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      short_oid: "aaaaaaa",
      tree_oid: "t1",
      parent_oids: ["0000000000000000000000000000000000000000"],
      author_name: "alice",
      author_email: "alice@users.noreply.stravin.local",
      author_time: "2026-11-27T09:00:00Z",
      committer_name: "alice",
      committer_email: "alice@users.noreply.stravin.local",
      committer_time: "2026-11-27T09:00:00Z",
      subject: "feat: initial scaffold",
      verified: true,
      verification_status: "VERIFIED",
      verification_reason: "valid signature",
    },
    {
      oid: "cccccccccccccccccccccccccccccccccccccccc",
      short_oid: "ccccccc",
      tree_oid: "t2",
      parent_oids: ["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"],
      author_name: "bob",
      author_email: "bob@example.com",
      author_time: "2026-11-29T07:30:00Z",
      committer_name: "bob",
      committer_email: "bob@example.com",
      committer_time: "2026-11-29T07:30:00Z",
      subject: "fix: edge case handling",
      verified: false,
      verification_status: "UNVERIFIED",
      verification_reason: "unsigned",
    },
    {
      oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      short_oid: "bbbbbbb",
      tree_oid: "t3",
      parent_oids: ["cccccccccccccccccccccccccccccccccccccccc"],
      author_name: "alice",
      author_email: "alice@users.noreply.stravin.local",
      author_time: "2026-11-29T08:30:00Z",
      committer_name: "alice",
      committer_email: "alice@users.noreply.stravin.local",
      committer_time: "2026-11-29T08:30:00Z",
      subject: "refactor: polish timeline UI",
      verified: true,
      verification_status: "VERIFIED",
      verification_reason: "valid signature",
    },
  ];

  const sampleComments: InlineComment[] = [
    {
      id: "cmt-1",
      tenant_id: "acme",
      pull_request_id: "pr-131",
      thread_id: "thr-1",
      author_id: "carol",
      file_path: "web/packages/review/src/PRDetailView.tsx",
      line_number: 42,
      commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      body: "Please sort newest first here.",
      resolved: false,
      outdated: false,
      created_at: "2026-11-28T10:00:00Z",
    },
  ];

  const sampleReviews: ReviewItem[] = [
    {
      id: "rev-1",
      tenant_id: "acme",
      pull_request_id: "pr-131",
      reviewer_id: "dave",
      decision: "CHANGES_REQUESTED",
      summary: "Needs date grouping on Commits tab.",
      created_at: "2026-11-28T12:00:00Z",
    },
    {
      id: "rev-2",
      tenant_id: "acme",
      pull_request_id: "pr-131",
      reviewer_id: "erin",
      decision: "APPROVED",
      summary: "Looks great now!",
      created_at: "2026-11-29T09:00:00Z",
    },
  ];

  function createDetailClient(opts?: {
    pr?: PullRequest;
    commits?: VerifiedCommit[];
    comments?: InlineComment[];
    reviews?: ReviewItem[];
  }) {
    const prData = opts?.pr ?? basePr;
    const commitsData = opts?.commits ?? sampleCommits;
    const commentsData = opts?.comments ?? sampleComments;
    const reviewsData = opts?.reviews ?? sampleReviews;

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      if (url.includes("/diff")) {
        return new Response(JSON.stringify({ base_oid: "", head_oid: "", files: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/commits")) {
        return new Response(
          JSON.stringify({
            ref: prData.source_branch,
            total_commits: commitsData.length,
            commits: commitsData,
            has_more: false,
          }),
          {
            status: 200,
            headers: { "Content-Type": "application/json" },
          },
        );
      }
      if (url.includes("/reviews")) {
        return new Response(JSON.stringify({ reviews: reviewsData }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/threads/") && url.endsWith("/resolve") && method === "POST") {
        return new Response(JSON.stringify({ resolved: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/comments") && method === "POST") {
        const body = JSON.parse(String(init?.body ?? "{}")) as Partial<InlineComment>;
        const created: InlineComment = {
          id: "cmt-reply-1",
          tenant_id: "acme",
          pull_request_id: prData.id,
          thread_id: body.thread_id ?? "thr-new",
          author_id: body.author_id ?? "user-alice",
          file_path: body.file_path ?? "",
          line_number: body.line_number ?? 0,
          commit_oid: body.commit_oid ?? prData.head_commit_oid,
          body: body.body ?? "",
          resolved: false,
          outdated: false,
          created_at: "2026-11-29T10:05:00Z",
        };
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/comments")) {
        return new Response(JSON.stringify({ comments: commentsData }), {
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
      if (url.endsWith(`/pulls/${prData.id}`)) {
        return new Response(
          JSON.stringify({ pull_request: prData, stack_members: [prData] }),
          {
            status: 200,
            headers: { "Content-Type": "application/json" },
          },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    return new StravinApiClient({ baseUrl: "", fetchImpl });
  }

  it("renames Conversation tab to Overview and renders description -> comment form -> newest-first mixed activity feed", async () => {
    const mergedPr: PullRequest = {
      ...basePr,
      state: "MERGED",
      updated_at: "2026-11-29T10:00:00Z",
    };
    const client = createDetailClient({ pr: mergedPr });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const overviewTab = await screen.findByRole("tab", { name: /^Overview/i });
    expect(overviewTab).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Conversation/i })).not.toBeInTheDocument();

    fireEvent.click(overviewTab);

    const descriptionEl = screen.getByText("Adds unified newest-first activity feed on Overview.");
    const composerEl = screen.getByPlaceholderText(/Add your comment here, be kind/i);
    const timelineEl = screen.getByTestId("pr-overview-timeline");

    // Description appears before composer, composer appears before timeline
    expect(
      descriptionEl.compareDocumentPosition(composerEl) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      composerEl.compareDocumentPosition(timelineEl) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    const items = screen.getAllByTestId("pr-timeline-item");
    expect(items.map((el) => el.getAttribute("data-activity-id"))).toEqual([
      "state:merged",
      "review:rev-2",
      "commit:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      "commit:cccccccccccccccccccccccccccccccccccccccc",
      "review:rev-1",
      "thread:thr-1",
      "commit:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "state:opened",
    ]);

    // Check badges/content in the timeline
    expect(timelineEl).toHaveTextContent("Looks great now!");
    expect(timelineEl).toHaveTextContent("Needs date grouping on Commits tab.");
    expect(timelineEl).toHaveTextContent("Please sort newest first here.");
    expect(timelineEl).toHaveTextContent("Refactor polish timeline UI");
    expect(timelineEl).toHaveTextContent("bbbbbbb");
  });

  it("supports resolving and replying to a thread from the Overview activity feed", async () => {
    const client = createDetailClient();

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    fireEvent.click(await screen.findByRole("tab", { name: /^Overview/i }));

    const replyInput = screen.getByPlaceholderText("Reply to thread…");
    fireEvent.change(replyInput, { target: { value: "Fixed in latest commit." } });
    fireEvent.click(screen.getByRole("button", { name: "Reply" }));

    expect(await screen.findByText("Fixed in latest commit.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Resolve conversation" }));
    expect(await screen.findByRole("button", { name: "Show resolved" })).toBeInTheDocument();
  });

  it("removes Commit Verification from Commits tab and groups commits by date newest-first", async () => {
    const client = createDetailClient();

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    fireEvent.click(await screen.findByRole("tab", { name: /^Commits/i }));

    expect(screen.queryByText("Commit Verification")).not.toBeInTheDocument();

    const groups = screen.getAllByTestId("commit-date-group");
    expect(groups).toHaveLength(2);

    const groupHeaders = groups.map((g) => g.querySelector("h3")?.textContent?.trim());
    expect(groupHeaders).toEqual(["Commits on Nov 29, 2026", "Commits on Nov 27, 2026"]);

    // Within Nov 29 group, newer commit (08:30) appears before older commit (07:30)
    const nov29Text = groups[0]?.textContent ?? "";
    expect(nov29Text.indexOf("Refactor polish timeline UI")).toBeGreaterThan(-1);
    expect(nov29Text.indexOf("Fix edge case handling")).toBeGreaterThan(-1);
    expect(nov29Text.indexOf("Refactor polish timeline UI")).toBeLessThan(
      nov29Text.indexOf("Fix edge case handling"),
    );

    // Per-commit verification badges and short SHAs preserved
    expect(groups[0]).toHaveTextContent("bbbbbbb");
    expect(groups[0]).toHaveTextContent("ccccccc");
    expect(groups[0]).toHaveTextContent("Verified");
    expect(groups[0]).toHaveTextContent("Unverified");
    expect(groups[1]).toHaveTextContent("aaaaaaa");
    expect(groups[1]).toHaveTextContent("Feat initial scaffold");
  });

  it("handles identical timestamps deterministically and places undated commits last", async () => {
    const tieTime = "2026-11-29T09:00:00Z";
    const tieCommits: VerifiedCommit[] = [
      {
        ...sampleCommits[0]!,
        oid: "1111111111111111111111111111111111111111",
        short_oid: "1111111",
        author_time: tieTime,
        committer_time: tieTime,
        subject: "chore: tie commit",
      },
      {
        ...sampleCommits[1]!,
        oid: "2222222222222222222222222222222222222222",
        short_oid: "2222222",
        author_time: "",
        committer_time: "",
        subject: "chore: undated commit",
      },
    ];
    const tieReviews: ReviewItem[] = [
      {
        ...sampleReviews[1]!,
        id: "rev-tie",
        created_at: tieTime,
      },
    ];
    const client = createDetailClient({
      commits: tieCommits,
      reviews: tieReviews,
      comments: [],
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    fireEvent.click(await screen.findByRole("tab", { name: /^Overview/i }));
    const items = screen.getAllByTestId("pr-timeline-item");
    expect(items.map((el) => el.getAttribute("data-activity-id"))).toEqual([
      "review:rev-tie",
      "commit:1111111111111111111111111111111111111111",
      "state:opened",
      "commit:2222222222222222222222222222222222222222",
    ]);

    fireEvent.click(screen.getByRole("tab", { name: /^Commits/i }));
    const groups = screen.getAllByTestId("commit-date-group");
    expect(groups.map((g) => g.querySelector("h3")?.textContent?.trim())).toEqual([
      "Commits on Nov 29, 2026",
      "Commits (undated)",
    ]);
  });

  it("styles merge commits with dimmed rows and inline merge icon in PR Commits tab, Overview timeline, and commit selector (#193)", async () => {
    const mergeCommit: VerifiedCommit = {
      ...sampleCommits[2]!,
      oid: "dddddddddddddddddddddddddddddddddddddddd",
      short_oid: "ddddddd",
      parent_oids: [
        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
        "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
      ],
      subject: "feat(review): merge main into feature branch",
      author_time: "2026-11-29T09:00:00Z",
      committer_time: "2026-11-29T09:00:00Z",
    };
    const normalCommit: VerifiedCommit = {
      ...sampleCommits[1]!,
      oid: "cccccccccccccccccccccccccccccccccccccccc",
      short_oid: "ccccccc",
      parent_oids: ["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"],
      subject: "fix: edge case handling",
      author_time: "2026-11-29T07:30:00Z",
      committer_time: "2026-11-29T07:30:00Z",
    };
    const client = createDetailClient({
      commits: [mergeCommit, normalCommit],
      reviews: [],
      comments: [],
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    // 1. PR Commits tab
    fireEvent.click(await screen.findByRole("tab", { name: /^Commits/i }));
    const mergeTitle = await screen.findByText("merge main into feature branch");
    const mergeRow = mergeTitle.closest("li");
    expect(mergeRow).not.toBeNull();
    expect(mergeRow).toHaveAttribute("data-merge-commit", "true");
    expect(mergeRow?.className).toContain("opacity-65");
    expect(mergeRow?.querySelector('[data-testid="merge-commit-icon"]')).not.toBeNull();
    expect(mergeRow?.textContent).toContain("ddddddd");

    const normalTitle = screen.getByText("edge case handling");
    const normalRow = normalTitle.closest("li");
    expect(normalRow).not.toBeNull();
    expect(normalRow).not.toHaveAttribute("data-merge-commit");
    expect(normalRow?.className).not.toContain("opacity-65");
    expect(normalRow?.querySelector('[data-testid="merge-commit-icon"]')).toBeNull();

    // 2. PR Overview timeline
    fireEvent.click(screen.getByRole("tab", { name: /^Overview/i }));
    const timelineMergeRow = (
      await screen.findByText("merge main into feature branch")
    ).closest("li");
    expect(timelineMergeRow).toHaveAttribute("data-merge-commit", "true");
    expect(timelineMergeRow?.className).toContain("opacity-65");
    expect(timelineMergeRow?.querySelector('[data-testid="merge-commit-icon"]')).not.toBeNull();

    const timelineNormalRow = screen.getByText("edge case handling").closest("li");
    expect(timelineNormalRow).not.toHaveAttribute("data-merge-commit");
    expect(timelineNormalRow?.querySelector('[data-testid="merge-commit-icon"]')).toBeNull();

    // 3. Files Changed commit selector dialog
    fireEvent.click(screen.getByRole("tab", { name: /^Files Changed/i }));
    fireEvent.click(await screen.findByTestId("commit-scope-trigger"));
    const dialog = await screen.findByTestId("commit-scope-dialog");
    const selectorMergeLabel = dialog.querySelector('label[data-merge-commit="true"]');
    expect(selectorMergeLabel).not.toBeNull();
    expect(selectorMergeLabel?.className).toContain("opacity-65");
    expect(
      selectorMergeLabel?.querySelector('[data-testid="merge-commit-icon"]'),
    ).not.toBeNull();
    expect(dialog.querySelectorAll('[data-testid="merge-commit-icon"]')).toHaveLength(1);
  });

  it("promotes boilerplate merge commit body title directly with ConventionalTitle across PR Commits tab, Overview timeline, commit selector, and single-commit banner (#205)", async () => {
    const mergeCommit: VerifiedCommit = {
      ...sampleCommits[2]!,
      oid: "ffffffffffffffffffffffffffffffffffffffff",
      short_oid: "fffffff",
      parent_oids: [
        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
        "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
      ],
      subject: "Merge pull request #2 from feat/foo",
      body: "feat(code): add widget",
      author_time: "2026-11-29T09:15:00Z",
      committer_time: "2026-11-29T09:15:00Z",
    };
    const client = createDetailClient({
      commits: [mergeCommit],
      reviews: [],
      comments: [],
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    // 1. PR Commits tab
    fireEvent.click(await screen.findByRole("tab", { name: /^Commits/i }));
    const commitsTitle = await screen.findByText("add widget");
    const commitsRow = commitsTitle.closest("li");
    expect(commitsRow).toHaveAttribute("data-merge-commit", "true");
    expect(commitsRow?.className).toContain("opacity-65");
    expect(commitsRow?.querySelector('[data-testid="merge-commit-icon"]')).not.toBeNull();
    expect(commitsRow?.querySelector('[data-testid="conventional-type-pill"]')?.textContent).toBe(
      "Feat",
    );
    expect(commitsRow?.querySelector('[data-testid="conventional-scope"]')?.textContent).toBe(
      "code:",
    );
    expect(commitsRow?.textContent).not.toContain("Merge pull request #2 from feat/foo");

    // 2. PR Overview timeline
    fireEvent.click(screen.getByRole("tab", { name: /^Overview/i }));
    const timelineRow = (await screen.findByText("add widget")).closest("li");
    expect(timelineRow).toHaveAttribute("data-merge-commit", "true");
    expect(timelineRow?.querySelector('[data-testid="merge-commit-icon"]')).not.toBeNull();
    expect(timelineRow?.querySelector('[data-testid="conventional-type-pill"]')?.textContent).toBe(
      "Feat",
    );

    // 3. Files Changed commit selector & single-commit context banner
    fireEvent.click(screen.getByRole("tab", { name: /^Files Changed/i }));
    fireEvent.click(await screen.findByTestId("commit-scope-trigger"));
    const dialog = await screen.findByTestId("commit-scope-dialog");
    const selectorMergeLabel = dialog.querySelector('label[data-merge-commit="true"]');
    expect(selectorMergeLabel).not.toBeNull();
    expect(selectorMergeLabel?.textContent).toContain("add widget");
    expect(selectorMergeLabel?.textContent).not.toContain("Merge pull request #2 from feat/foo");

    const checkbox = selectorMergeLabel?.querySelector('input[type="checkbox"]');
    expect(checkbox).not.toBeNull();
    fireEvent.click(checkbox!);
    fireEvent.click(screen.getByRole("button", { name: /^Save$/i }));

    const banner = await screen.findByTestId("single-commit-banner");
    expect(banner.querySelector('[data-testid="conventional-type-pill"]')?.textContent).toBe(
      "Feat",
    );
    expect(banner.textContent).toContain("add widget");
    expect(banner.textContent).toContain("Merge pull request #2 from feat/foo");
  });

  it("displays resolved author_username and reviewer_username instead of raw usr_<uuid> across list, header, timeline, reviews, and comments", async () => {
    const rawAuthorId = "usr_01a2234b-9101-7634-83f7-392bd3c0018d";
    const rawReviewerId = "usr_01a2234b-9101-7634-83f7-392bd3c00999";
    const rawCommenterId = "usr_01a2234b-9101-7634-83f7-392bd3c00777";

    const resolvedPr: PullRequest = {
      ...basePr,
      id: "pr-133",
      number: 133,
      author_id: rawAuthorId,
      author_username: "test",
    };
    const resolvedReviews: ReviewItem[] = [
      {
        ...sampleReviews[0]!,
        id: "rev-133",
        pull_request_id: "pr-133",
        reviewer_id: rawReviewerId,
        reviewer_username: "reviewer-alice",
        decision: "APPROVED",
      },
    ];
    const resolvedComments: InlineComment[] = [
      {
        ...sampleComments[0]!,
        id: "cmt-133",
        pull_request_id: "pr-133",
        author_id: rawCommenterId,
        author_username: "commenter-bob",
      },
    ];

    // 1. PullsPage list row displays resolved username and avatar, never raw usr_<uuid>.
    const listFetch = vi.fn(async () =>
      new Response(JSON.stringify({ pull_requests: [resolvedPr] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    const listClient = new StravinApiClient({ baseUrl: "", fetchImpl: listFetch });
    const { unmount } = render(
      <AuthProvider client={listClient} initialSession={authedSession}>
        <PullsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    expect(await screen.findByText("test")).toBeInTheDocument();
    expect(screen.queryByText(rawAuthorId)).not.toBeInTheDocument();
    const listAvatar = screen.getByRole("img", { name: "test avatar" });
    expect(listAvatar).toHaveAttribute("src", "/api/v1/avatars/users/test");
    unmount();

    // 2. PRDetailView header, right rail, Overview timeline, and inline comments display resolved usernames.
    const detailClient = createDetailClient({
      pr: resolvedPr,
      reviews: resolvedReviews,
      comments: resolvedComments,
      commits: [],
    });
    render(
      <AuthProvider client={detailClient} initialSession={authedSession}>
        <PRDetailView
          repoId="hello/bar"
          prId="pr-133"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    fireEvent.click(await screen.findByRole("tab", { name: /^Overview/i }));

    expect(screen.getAllByText("test").length).toBeGreaterThanOrEqual(2);
    expect(screen.getAllByText("reviewer-alice").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("commenter-bob")).toBeInTheDocument();

    expect(screen.queryByText(rawAuthorId)).not.toBeInTheDocument();
    expect(screen.queryByText(rawReviewerId)).not.toBeInTheDocument();
    expect(screen.queryByText(rawCommenterId)).not.toBeInTheDocument();

    const avatars = screen.getAllByRole("img", { name: "test avatar" });
    expect(avatars.every((img) => img.getAttribute("src") === "/api/v1/avatars/users/test")).toBe(
      true,
    );
    const reviewerAvatars = screen.getAllByRole("img", { name: "reviewer-alice avatar" });
    expect(
      reviewerAvatars.every(
        (img) => img.getAttribute("src") === "/api/v1/avatars/users/reviewer-alice",
      ),
    ).toBe(true);
    const commenterAvatar = screen.getByRole("img", { name: "commenter-bob avatar" });
    expect(commenterAvatar).toHaveAttribute("src", "/api/v1/avatars/users/commenter-bob");
  });

  it("passes delete_source_branch: true to mergePullRequest when the Delete source branch checkbox is checked (#145)", async () => {
    const openPr: PullRequest = {
      id: "pr-145",
      tenant_id: "default",
      repo_id: "hello/bar",
      number: 145,
      title: "Delete source branch option",
      description: "Adds checkbox",
      author_id: "u1",
      author_username: "alice",
      source_branch: "feat/delete-branch",
      target_branch: "main",
      head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      base_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "UNVERIFIED",
      created_at: "2026-11-29T10:00:00Z",
      updated_at: "2026-11-29T10:00:00Z",
    };

    const client = new StravinApiClient({ baseUrl: "" });
    vi.spyOn(client, "getPullRequest").mockResolvedValue({
      pull_request: openPr,
      stack_members: [openPr],
    });
    vi.spyOn(client, "getPullRequestDiff").mockResolvedValue({
      base_oid: openPr.base_commit_oid,
      head_oid: openPr.head_commit_oid,
      files: [],
    });
    vi.spyOn(client, "listPullRequestCommits").mockResolvedValue({
      ref: openPr.source_branch,
      total_commits: 0,
      commits: [],
      has_more: false,
    });
    vi.spyOn(client, "listReviews").mockResolvedValue([]);
    vi.spyOn(client, "listComments").mockResolvedValue([]);
    vi.spyOn(client, "getCommitSignature").mockRejectedValue(new Error("none"));
    vi.spyOn(client, "evaluatePRPolicies").mockResolvedValue({
      evaluated_policy_digest: "epd_000000000000",
      base_oid: openPr.base_commit_oid,
      head_oid: openPr.head_commit_oid,
      mergeable: true,
      eligible: true,
      enforced_result: "PASSED",
      shadow_result: "NONE",
      rulesets: [],
      requirements: [],
    });
    const mergeSpy = vi.spyOn(client, "mergePullRequest").mockResolvedValue({
      merged_prs: [{ ...openPr, state: "MERGED" }],
      merge_mode: "FULL_STACK_ATOMIC",
    });

    render(
      <AuthProvider
        client={client}
        initialSession={{
          authenticated: true,
          tenant_id: "default",
          user_id: "u1",
          username: "alice",
        }}
      >
        <PRDetailView
          repoId="hello/bar"
          prId="pr-145"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checkboxes = await screen.findAllByRole("checkbox", {
      name: /Delete source branch/i,
    });
    fireEvent.click(checkboxes[0]!);

    const mergeBtns = screen.getAllByRole("button", { name: /^Merge pull request$/i });
    fireEvent.click(mergeBtns[0]!);

    await screen.findByRole("status");
    expect(mergeSpy).toHaveBeenCalledWith("hello/bar", "pr-145", {
      merge_mode: "FULL_STACK_ATOMIC",
      actor_id: "u1",
      delete_source_branch: true,
    });
  });

  it("supports controlled activeTab, onTabChange, and buildTabUrl for deep-linked PR tabs (#171)", async () => {
    const samplePr: PullRequest = {
      id: "pr-171",
      tenant_id: "default",
      repo_id: "acme/widgets",
      number: 171,
      title: "Deep-link PR tabs",
      description: "URL sync for PR tabs",
      author_id: "u1",
      author_username: "alice",
      source_branch: "feat/pr-tabs",
      target_branch: "main",
      head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      base_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "UNVERIFIED",
      created_at: "2026-11-29T10:00:00Z",
      updated_at: "2026-11-29T10:00:00Z",
    };

    const client = new StravinApiClient({ baseUrl: "" });
    vi.spyOn(client, "getPullRequest").mockResolvedValue({
      pull_request: samplePr,
      stack_members: [samplePr],
    });
    vi.spyOn(client, "getPullRequestDiff").mockResolvedValue({
      base_oid: samplePr.base_commit_oid,
      head_oid: samplePr.head_commit_oid,
      files: [],
    });
    vi.spyOn(client, "listPullRequestCommits").mockResolvedValue({
      ref: samplePr.source_branch,
      total_commits: 0,
      commits: [],
      has_more: false,
    });
    vi.spyOn(client, "listReviews").mockResolvedValue([]);
    vi.spyOn(client, "listComments").mockResolvedValue([]);
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue([]);
    vi.spyOn(client, "getCommitSignature").mockRejectedValue(new Error("none"));

    const onTabChange = vi.fn();
    const buildTabUrl = (tab: "overview" | "commits" | "checks" | "files") =>
      tab === "overview" ? "/acme/widgets/pulls/171" : `/acme/widgets/pulls/171/${tab}`;

    const { rerender } = render(
      <AuthProvider
        client={client}
        initialSession={{
          authenticated: true,
          tenant_id: "default",
          user_id: "u1",
          username: "alice",
        }}
      >
        <PRDetailView
          repoId="acme/widgets"
          prId="171"
          activeTab="files"
          onTabChange={onTabChange}
          buildTabUrl={buildTabUrl}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const filesTab = await screen.findByRole("tab", { name: /^Files Changed/i });
    expect(filesTab).toHaveAttribute("aria-selected", "true");
    expect(filesTab).toHaveAttribute("href", "/acme/widgets/pulls/171/files");
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute(
      "href",
      "/acme/widgets/pulls/171",
    );

    const checksTab = screen.getByRole("tab", { name: /^Checks/i });
    expect(checksTab).toHaveAttribute("href", "/acme/widgets/pulls/171/checks");
    fireEvent.click(checksTab);
    expect(onTabChange).toHaveBeenCalledWith("checks");

    rerender(
      <AuthProvider
        client={client}
        initialSession={{
          authenticated: true,
          tenant_id: "default",
          user_id: "u1",
          username: "alice",
        }}
      >
        <PRDetailView
          repoId="acme/widgets"
          prId="171"
          activeTab="checks"
          onTabChange={onTabChange}
          buildTabUrl={buildTabUrl}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(screen.getByRole("tab", { name: /^Checks/i })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText(/No workflow runs/i)).toBeInTheDocument();
    expect(screen.queryByText("Readiness & Policy Checks")).not.toBeInTheDocument();
  });

  it("replaces PR Overview Submit Review form with Markdown comment box, supports toolbar/safe preview, and posts conversation comments (#245)", async () => {
    const postCalls: Array<{ url: string; body: Record<string, unknown> }> = [];
    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      if (url.includes("/diff")) {
        return new Response(JSON.stringify({ base_oid: "", head_oid: "", files: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/commits")) {
        return new Response(
          JSON.stringify({ ref: basePr.source_branch, total_commits: 0, commits: [], has_more: false }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/reviews")) {
        return new Response(JSON.stringify({ reviews: sampleReviews }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/comments") && method === "POST") {
        const parsed = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        postCalls.push({ url, body: parsed });
        const created: InlineComment = {
          id: "cmt-conv-245",
          tenant_id: "acme",
          pull_request_id: basePr.id,
          thread_id: "thr-conv-245",
          author_id: String(parsed.author_id ?? "user-alice"),
          author_username: "alice",
          file_path: String(parsed.file_path ?? ""),
          line_number: Number(parsed.line_number ?? 0),
          commit_oid: "",
          body: String(parsed.body ?? ""),
          resolved: false,
          outdated: false,
          created_at: "2026-11-29T11:00:00Z",
        };
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/comments")) {
        return new Response(JSON.stringify({ comments: sampleComments }), {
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
      if (url.endsWith(`/pulls/${basePr.id}`)) {
        return new Response(JSON.stringify({ pull_request: basePr, stack_members: [basePr] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const { container } = render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-131"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    await screen.findByPlaceholderText("Add your comment here, be kind");

    // 1. Submit Review form is removed from PR Overview.
    expect(screen.queryByText("Submit Review")).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText(/Leave a review summary/i)).not.toBeInTheDocument();

    // 2. No file attachment dropzone or file input.
    expect(screen.queryByText(/Paste, drop, or click to add files/i)).not.toBeInTheDocument();
    expect(container.querySelector('input[type="file"]')).toBeNull();

    // 3. Write / Preview tabs, toolbar, and disabled Comment button when empty.
    const writeTab = screen.getByRole("tab", { name: /^Write$/i });
    const previewTab = screen.getByRole("tab", { name: /^Preview$/i });
    const commentBtn = screen.getByRole("button", { name: /^Comment$/i });
    expect(writeTab).toHaveAttribute("aria-selected", "true");
    expect(commentBtn).toBeDisabled();

    // Empty preview shows "Nothing to preview".
    fireEvent.click(previewTab);
    expect(screen.getByText("Nothing to preview")).toBeInTheDocument();
    fireEvent.click(writeTab);

    // 4. Formatting toolbar inserts Markdown syntax.
    const liveTextarea = screen.getByPlaceholderText(
      "Add your comment here, be kind",
    ) as HTMLTextAreaElement;
    fireEvent.change(liveTextarea, { target: { value: "hello" } });
    liveTextarea.setSelectionRange(0, 5);
    fireEvent.click(screen.getByRole("button", { name: /^Bold$/i }));
    expect(liveTextarea.value).toBe("**hello**");

    // 5. Safe Markdown Preview renders formatting and blocks XSS (<script> + javascript: URLs).
    const payload =
      "**Bold note** with [safe](https://stravin.dev) and [bad](javascript:alert(1)) <script>alert(1)</script>";
    fireEvent.change(liveTextarea, { target: { value: payload } });
    fireEvent.click(previewTab);

    const preview = screen.getByTestId("markdown-comment-preview");
    expect(preview.querySelector("strong")?.textContent).toBe("Bold note");
    const links = Array.from(preview.querySelectorAll("a"));
    expect(links).toHaveLength(1);
    expect(links[0]).toHaveAttribute("href", "https://stravin.dev");
    expect(preview.querySelector("script")).toBeNull();
    expect(preview.textContent).toContain("<script>alert(1)</script>");
    expect(preview.textContent).toContain("bad");

    // 6. Submitting posts conversation comment, clears textarea, resets to Write, and renders in Activity feed.
    expect(commentBtn).not.toBeDisabled();
    fireEvent.click(commentBtn);

    await screen.findByText("commented");
    expect(postCalls).toHaveLength(1);
    expect(postCalls[0]!.body).toEqual({
      author_id: "user-alice",
      body: payload,
    });
    expect(screen.getByRole("tab", { name: /^Write$/i })).toHaveAttribute("aria-selected", "true");
    expect(
      (screen.getByPlaceholderText("Add your comment here, be kind") as HTMLTextAreaElement).value,
    ).toBe("");

    const commentTimelineItem = container.querySelector('[data-activity-id="comment:cmt-conv-245"]');
    expect(commentTimelineItem).not.toBeNull();
    expect(commentTimelineItem?.querySelector("strong")?.textContent).toBe("Bold note");
    expect(commentTimelineItem?.querySelector("script")).toBeNull();
  });
});
