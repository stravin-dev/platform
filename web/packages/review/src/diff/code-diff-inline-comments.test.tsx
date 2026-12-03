import "@testing-library/jest-dom/vitest";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type BackendDiffFile,
  type InlineComment,
  type PullRequest,
} from "@stravin/ui";
import { PRDetailView } from "../PRDetailView";
import { CodeDiffRenderer } from "./CodeDiffRenderer";
import type { DiffFileDescriptor, LineAnchor } from "./registry";

beforeAll(() => {
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class ResizeObserver {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
  if (typeof globalThis.IntersectionObserver === "undefined") {
    globalThis.IntersectionObserver = class IntersectionObserver {
      readonly root = null;
      readonly rootMargin = "";
      readonly thresholds = [];
      observe() {}
      unobserve() {}
      disconnect() {}
      takeRecords() {
        return [];
      }
    };
  }
});

afterEach(() => {
  cleanup();
});

const SAMPLE_DIFF_FILE: DiffFileDescriptor = {
  path: "src/calc.ts",
  changeKind: "modify",
  mimeType: "text/plain",
  extension: "ts",
  isBinary: false,
  oldSizeBytes: 80,
  newSizeBytes: 120,
  additions: 2,
  deletions: 1,
  hunks: [
    {
      oldStart: 1,
      oldLines: 3,
      newStart: 1,
      newLines: 4,
      header: "@@ -1,3 +1,4 @@",
      lines: [
        " export function calc(x: number) {",
        "-  return x + 1;",
        "+  const doubled = x * 2;",
        "+  return doubled + 1;",
        " }",
      ],
    },
  ],
};

function getShadowPre(container: HTMLElement): HTMLElement | null {
  const host = container.querySelector("diffs-container");
  return host?.shadowRoot?.querySelector("pre[data-diff]") ?? null;
}

describe("CodeDiffRenderer inline selection, composer & Suggest change (#351)", () => {
  it("enables line selection, highlights selected range, and renders inline MarkdownCommentBox below last selected row", async () => {
    const onComment = vi.fn();
    const onCancel = vi.fn();
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const activeAnchor: LineAnchor = {
      kind: "line",
      filePath: "src/calc.ts",
      line: 3,
      startLine: 2,
      endLine: 3,
      side: "new",
    };

    const { container } = render(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_DIFF_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={onComment}
          activeAnchor={activeAnchor}
          onCancelComment={onCancel}
          onSubmitComment={onSubmit}
        />
      </ThemeProvider>,
    );

    await waitFor(() => {
      const pre = getShadowPre(container);
      expect(pre).not.toBeNull();
      expect(pre).toHaveAttribute("data-interactive-line-numbers", "");
    });

    // Annotation slot is anchored directly below the last selected row (line 3, additions side)
    const composer = await screen.findByTestId("inline-diff-comment-box");
    expect(composer).toHaveAttribute("data-anchor-line", "3");
    expect(composer).toHaveAttribute("data-anchor-side", "additions");
    const slotWrapper = composer.closest("[slot]");
    expect(slotWrapper).toHaveAttribute("slot", "annotation-additions-3");

    // Shadow DOM contains the matching <slot> for annotation-additions-3 and selected lines
    await waitFor(() => {
      const pre = getShadowPre(container)!;
      expect(pre.querySelector('slot[name="annotation-additions-3"]')).not.toBeNull();
      expect(pre.querySelectorAll("[data-selected-line]").length).toBeGreaterThan(0);
    });

    // Suggest change button is visible for contiguous additions-only range (lines 2..3)
    const suggestBtn = within(composer).getByRole("button", { name: "Suggest change" });
    fireEvent.click(suggestBtn);

    const textarea = within(composer).getByRole("textbox", { name: /Inline comment/i });
    expect(textarea).toHaveValue(
      "```suggestion\n  const doubled = x * 2;\n  return doubled + 1;\n```",
    );

    // Switch to Preview tab and verify suggestion block renders safely
    fireEvent.click(within(composer).getByRole("tab", { name: "Preview" }));
    const preview = within(composer).getByTestId("markdown-comment-preview");
    expect(within(preview).getByText("Suggested change")).toBeInTheDocument();
    expect(preview.textContent).toContain("const doubled = x * 2;");
    expect(preview.textContent).toContain("return doubled + 1;");

    // Switch back to Write and submit
    fireEvent.click(within(composer).getByRole("tab", { name: "Write" }));
    fireEvent.click(within(composer).getByRole("button", { name: "Comment" }));

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledWith(
        activeAnchor,
        "```suggestion\n  const doubled = x * 2;\n  return doubled + 1;\n```",
      );
    });
  });

  it("hides Suggest change button when selection includes context lines or deletions", async () => {
    const mixedAnchor: LineAnchor = {
      kind: "line",
      filePath: "src/calc.ts",
      line: 2,
      startLine: 1,
      endLine: 2,
      side: "new",
    };

    const { rerender } = render(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_DIFF_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
          activeAnchor={mixedAnchor}
          onCancelComment={vi.fn()}
          onSubmitComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const composerMixed = await screen.findByTestId("inline-diff-comment-box");
    expect(within(composerMixed).queryByRole("button", { name: "Suggest change" })).toBeNull();

    const deletionAnchor: LineAnchor = {
      kind: "line",
      filePath: "src/calc.ts",
      line: 2,
      startLine: 2,
      endLine: 2,
      side: "old",
    };

    rerender(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_DIFF_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
          activeAnchor={deletionAnchor}
          onCancelComment={vi.fn()}
          onSubmitComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const composerDel = await screen.findByTestId("inline-diff-comment-box");
    expect(composerDel).toHaveAttribute("data-anchor-side", "deletions");
    expect(within(composerDel).queryByRole("button", { name: "Suggest change" })).toBeNull();
  });

  it("calls onCancelComment when Cancel is clicked", async () => {
    const onCancel = vi.fn();
    render(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_DIFF_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
          activeAnchor={{
            kind: "line",
            filePath: "src/calc.ts",
            line: 2,
            startLine: 2,
            endLine: 2,
            side: "new",
          }}
          onCancelComment={onCancel}
          onSubmitComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const composer = await screen.findByTestId("inline-diff-comment-box");
    fireEvent.click(within(composer).getByRole("button", { name: "Cancel" }));
    expect(onCancel).toHaveBeenCalledTimes(1);
  });

  it("appends suggestion block after existing comment text and anchors on the last row of the file", async () => {
    const lastLineAnchor: LineAnchor = {
      kind: "line",
      filePath: "src/calc.ts",
      line: 4,
      startLine: 4,
      endLine: 4,
      side: "new",
    };

    const { container, rerender } = render(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_DIFF_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
          activeAnchor={lastLineAnchor}
          onCancelComment={vi.fn()}
          onSubmitComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const composerAtBottom = await screen.findByTestId("inline-diff-comment-box");
    expect(composerAtBottom.closest("[slot]")).toHaveAttribute("slot", "annotation-additions-4");
    await waitFor(() => {
      const pre = getShadowPre(container)!;
      expect(pre.querySelector('slot[name="annotation-additions-4"]')).not.toBeNull();
    });

    // Switch to single added line 2 and verify Suggest change appends after existing text
    rerender(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_DIFF_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
          activeAnchor={{
            kind: "line",
            filePath: "src/calc.ts",
            line: 2,
            startLine: 2,
            endLine: 2,
            side: "new",
          }}
          onCancelComment={vi.fn()}
          onSubmitComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const composer = await screen.findByTestId("inline-diff-comment-box");
    const textarea = within(composer).getByRole("textbox", { name: /Inline comment/i });
    fireEvent.change(textarea, { target: { value: "Consider simplifying:" } });
    fireEvent.click(within(composer).getByRole("button", { name: "Suggest change" }));

    expect(textarea).toHaveValue(
      "Consider simplifying:\n\n```suggestion\n  const doubled = x * 2;\n```",
    );
  });
});

function createPRClientWithComments(
  files: BackendDiffFile[],
  initialComments: InlineComment[] = [],
) {
  const pr: PullRequest = {
    id: "pr-351",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    number: 351,
    title: "feat: inline diff comments",
    description: "Test PR",
    author_id: "alice",
    source_branch: "feat/inline-comments",
    target_branch: "main",
    head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    base_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    object_format: "sha1",
    state: "OPEN",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-12-02T08:00:00Z",
    updated_at: "2026-12-02T10:00:00Z",
  };

  const postedPayloads: Array<Record<string, unknown>> = [];
  const comments: InlineComment[] = [...initialComments];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    const method = (init?.method ?? "GET").toUpperCase();
    if (url.includes("/diff")) {
      return new Response(
        JSON.stringify({
          base_oid: pr.base_commit_oid,
          head_oid: pr.head_commit_oid,
          files,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({ ref: pr.source_branch, total_commits: 0, commits: [], has_more: false }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/reviews")) {
      return new Response(JSON.stringify({ reviews: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/comments") && method === "POST") {
      const payload = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      postedPayloads.push(payload);
      const created: InlineComment = {
        id: `c-${comments.length + 1}`,
        tenant_id: "acme",
        pull_request_id: pr.id,
        thread_id: `thr-${comments.length + 1}`,
        author_id: String(payload.author_id ?? "user-alice"),
        author_username: "alice",
        file_path: String(payload.file_path ?? ""),
        line_number: Number(payload.line_number ?? 0),
        commit_oid: String(payload.commit_oid ?? pr.head_commit_oid),
        body: String(payload.body ?? ""),
        resolved: false,
        outdated: false,
        created_at: "2026-12-02T10:05:00Z",
      };
      comments.push(created);
      return new Response(JSON.stringify(created), {
        status: 201,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/comments")) {
      return new Response(JSON.stringify({ comments }), {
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
    if (url.includes("/api/v1/run/runs")) {
      return new Response(JSON.stringify({ runs: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes(`/pulls/${pr.id}`) || url.includes(`/pulls/${pr.number}`)) {
      return new Response(JSON.stringify({ pull_request: pr, stack_members: [pr] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ error: `unexpected ${url}` }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
    postedPayloads,
  };
}

describe("PRDetailView Files Changed inline comment composer (#351)", () => {
  it("opens inline MarkdownCommentBox in CodeDiffRenderer, posts comment, and keeps existing threads", async () => {
    const existingComment: InlineComment = {
      id: "c-existing",
      tenant_id: "acme",
      pull_request_id: "pr-351",
      thread_id: "thr-existing",
      author_id: "bob",
      author_username: "bob",
      file_path: "src/calc.ts",
      line_number: 2,
      commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      body: "Existing inline note",
      resolved: false,
      outdated: false,
      created_at: "2026-12-02T09:00:00Z",
    };

    const { client, postedPayloads } = createPRClientWithComments(
      [
        {
          path: "src/calc.ts",
          change_kind: "modify",
          mime_type: "text/plain",
          is_binary: false,
          old_size_bytes: 80,
          new_size_bytes: 120,
          additions: 2,
          deletions: 1,
          hunks: [
            {
              old_start: 1,
              old_lines: 3,
              new_start: 1,
              new_lines: 4,
              header: "@@ -1,3 +1,4 @@",
              lines: [
                { kind: "context", content: "export function calc(x: number) {" },
                { kind: "delete", content: "  return x + 1;" },
                { kind: "add", content: "  const doubled = x * 2;" },
                { kind: "add", content: "  return doubled + 1;" },
                { kind: "context", content: "}" },
              ],
            },
          ],
        },
      ],
      [existingComment],
    );

    render(
      <ThemeProvider defaultPreference="dark">
        <AuthProvider
          client={client}
          initialSession={{
            authenticated: true,
            user_id: "user-alice",
            username: "alice",
            tenant_id: "acme",
          }}
        >
          <PRDetailView
            repoId="acme/widgets"
            prId="pr-351"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    fireEvent.click(await screen.findByRole("tab", { name: /Files Changed \(1\)/ }));

    // Existing inline thread is still displayed
    expect(await screen.findByText("Existing inline note")).toBeInTheDocument();

    // Clicking "+ Comment" on the file opens the inline composer inside CodeDiffRenderer (not a separate top panel)
    fireEvent.click(screen.getByRole("button", { name: "+ Comment" }));

    const composer = await screen.findByTestId("inline-diff-comment-box");
    expect(screen.queryByText(/^New comment on src\/calc\.ts/)).toBeNull();

    const textarea = within(composer).getByRole("textbox", { name: /Inline comment/i });
    fireEvent.change(textarea, { target: { value: "Looks **great**!" } });
    fireEvent.click(within(composer).getByRole("button", { name: "Comment" }));

    await waitFor(() => {
      expect(postedPayloads).toHaveLength(1);
    });
    expect(postedPayloads[0]).toMatchObject({
      author_id: "user-alice",
      file_path: "src/calc.ts",
      line_number: 1,
      body: "Looks **great**!",
    });

    await waitFor(() => {
      expect(screen.queryByTestId("inline-diff-comment-box")).toBeNull();
    });
    expect(await screen.findByText("great")).toBeInTheDocument();
  });
});
