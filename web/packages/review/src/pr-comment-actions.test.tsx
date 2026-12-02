import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type InlineComment,
  type PullRequest,
  type ReviewItem,
  type SessionUser,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import { COMMENT_HIDE_REASONS } from "./StandardCommentCard";

const authedSession: SessionUser = {
  authenticated: true,
  user_id: "usr-ben",
  username: "benwart",
  tenant_id: "tenant-1",
};

interface ApiCall {
  url: string;
  method: string;
  body?: Record<string, unknown>;
}

function createCommentActionsClient(options?: {
  comments?: InlineComment[];
  reviews?: ReviewItem[];
}) {
  const pr: PullRequest = {
    id: "pr-270",
    tenant_id: "tenant-1",
    repo_id: "acme/platform",
    number: 270,
    title: "Add standard PR comment actions",
    description: "Initial PR description.",
    state: "OPEN",
    author_id: "usr-ben",
    author_username: "benwart",
    source_branch: "feat/pr-comment-edit-delete-270",
    target_branch: "main",
    base_commit_oid: "0000000000000000000000000000000000000000",
    head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    object_format: "sha1",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-12-01T16:00:00Z",
    updated_at: "2026-12-01T16:00:00Z",
  };

  let comments: InlineComment[] = options?.comments ?? [
    {
      id: "cmt-conv-1",
      tenant_id: "tenant-1",
      pull_request_id: pr.id,
      thread_id: "thr-conv-1",
      author_id: "usr-ben",
      author_username: "benwart",
      file_path: "",
      line_number: 0,
      commit_oid: "",
      body: "Line one\nLine two",
      resolved: false,
      outdated: false,
      created_at: "2026-12-01T16:05:00Z",
    },
    {
      id: "cmt-inline-1",
      tenant_id: "tenant-1",
      pull_request_id: pr.id,
      thread_id: "thr-inline-1",
      author_id: "usr-reviewer",
      author_username: "alice",
      file_path: "internal/review/http.go",
      line_number: 42,
      commit_oid: pr.head_commit_oid,
      body: "Inline diff comment that must stay immutable",
      resolved: false,
      outdated: false,
      created_at: "2026-12-01T16:06:00Z",
    },
  ];

  const reviews: ReviewItem[] = options?.reviews ?? [
    {
      id: "rev-1",
      tenant_id: "tenant-1",
      pull_request_id: pr.id,
      reviewer_id: "usr-reviewer",
      reviewer_username: "alice",
      decision: "APPROVED",
      summary: "LGTM review verdict",
      created_at: "2026-12-01T16:07:00Z",
    },
  ];

  const calls: ApiCall[] = [];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = (init?.method ?? "GET").toUpperCase();

    const commentMatch = url.match(/\/comments\/([^/?#]+)$/);
    const matchedCommentId = commentMatch?.[1];
    if (matchedCommentId && method === "PATCH") {
      const commentId = decodeURIComponent(matchedCommentId);
      const parsedBody =
        typeof init?.body === "string"
          ? (JSON.parse(init.body) as Record<string, unknown>)
          : {};
      calls.push({ url, method, body: parsedBody });
      const existing = comments.find((c) => c.id === commentId);
      if (!existing) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      const updated: InlineComment = {
        ...existing,
        ...(typeof parsedBody.body === "string" ? { body: parsedBody.body } : {}),
        ...(typeof parsedBody.hidden_reason === "string"
          ? { hidden_reason: parsedBody.hidden_reason }
          : {}),
        updated_at: "2026-12-01T16:10:00Z",
      };
      comments = comments.map((c) => (c.id === commentId ? updated : c));
      return new Response(JSON.stringify(updated), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (matchedCommentId && method === "DELETE") {
      const commentId = decodeURIComponent(matchedCommentId);
      calls.push({ url, method });
      comments = comments.filter((c) => c.id !== commentId);
      return new Response(null, { status: 204 });
    }

    if (url.includes("/diff")) {
      return new Response(
        JSON.stringify({ base_oid: pr.base_commit_oid, head_oid: pr.head_commit_oid, files: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({ ref: pr.source_branch, total_commits: 0, commits: [], has_more: false }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.endsWith("/reviews")) {
      return new Response(JSON.stringify({ reviews }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith("/comments")) {
      return new Response(JSON.stringify({ comments }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/runs")) {
      return new Response(JSON.stringify({ runs: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith("/signature")) {
      return new Response(JSON.stringify({ status: "VERIFIED" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith(`/pulls/${pr.id}`)) {
      return new Response(JSON.stringify({ pull_request: pr, stack_members: [pr] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  const client = new StravinApiClient({ baseUrl: "", fetchImpl: fetchImpl as typeof fetch });
  return { client, calls, pr };
}

function renderPR(client: StravinApiClient) {
  return render(
    <ThemeProvider>
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/platform"
          prId="pr-270"
          onBack={() => undefined}
          onSelectPr={() => undefined}
        />
      </AuthProvider>
    </ThemeProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("PR standard conversation comment actions (#270)", () => {
  it("renders edit pencil and options menu ONLY on standard conversation comments, not review verdicts or inline threads", async () => {
    const { client } = createCommentActionsClient();
    renderPR(client);

    await waitFor(() => {
      expect(screen.getByText(/Line one/)).toBeInTheDocument();
    });

    const timeline = screen.getByTestId("pr-overview-timeline");
    const items = within(timeline).getAllByTestId("pr-timeline-item");
    // PR opened + 1 conversation comment + 1 inline thread + 1 review verdict
    expect(items).toHaveLength(4);

    // Exactly 1 Edit comment button and 1 Comment options button in the entire Activity timeline
    expect(within(timeline).getAllByRole("button", { name: "Edit comment" })).toHaveLength(1);
    expect(within(timeline).getAllByRole("button", { name: "Comment options" })).toHaveLength(1);

    const convItem = timeline.querySelector('[data-comment-kind="conversation"]') as HTMLElement;
    expect(convItem).not.toBeNull();
    expect(within(convItem).getByRole("button", { name: "Edit comment" })).toBeInTheDocument();
    expect(within(convItem).getByRole("button", { name: "Comment options" })).toBeInTheDocument();

    // Review verdict and inline review thread items have NO edit/delete controls
    for (const item of items) {
      if (item === convItem) continue;
      expect(within(item).queryByRole("button", { name: "Edit comment" })).not.toBeInTheDocument();
      expect(within(item).queryByRole("button", { name: "Comment options" })).not.toBeInTheDocument();
    }
  });

  it("edits a standard conversation comment inline via PATCH and renders updated Markdown", async () => {
    const { client, calls } = createCommentActionsClient();
    renderPR(client);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Edit comment" })).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Edit comment" }));

    const editor = screen.getByLabelText("Edit comment body") as HTMLTextAreaElement;
    expect(editor.value).toBe("Line one\nLine two");
    fireEvent.change(editor, { target: { value: "Updated **markdown** body" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(calls).toHaveLength(1);
    });
    expect(calls[0]?.method).toBe("PATCH");
    expect(calls[0]?.url).toContain("/comments/cmt-conv-1");
    expect(calls[0]?.body).toEqual({ body: "Updated **markdown** body" });

    await waitFor(() => {
      expect(screen.getByText("markdown")).toBeInTheDocument();
    });
  });

  it("deletes a standard conversation comment after confirmation and removes it from Activity", async () => {
    const { client, calls } = createCommentActionsClient();
    renderPR(client);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Comment options" })).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Comment options" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Delete" }));

    const dialog = screen.getByRole("alertdialog", { name: "Confirm delete comment" });
    expect(dialog).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm delete" }));

    await waitFor(() => {
      expect(calls).toHaveLength(1);
    });
    expect(calls[0]?.method).toBe("DELETE");
    expect(calls[0]?.url).toContain("/comments/cmt-conv-1");

    await waitFor(() => {
      expect(screen.queryByText(/Line one/)).not.toBeInTheDocument();
    });
  });

  it("supports Quote reply (populates and focuses bottom composer) and Copy link", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const { client } = createCommentActionsClient();
    renderPR(client);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Comment options" })).toBeInTheDocument();
    });

    // Quote reply
    fireEvent.click(screen.getByRole("button", { name: "Comment options" }));
    fireEvent.click(screen.getByRole("menuitem", { name: /Quote reply/ }));

    const composer = screen.getByLabelText("Comment body") as HTMLTextAreaElement;
    expect(composer.value).toBe("> Line one\n> Line two\n\n");
    expect(document.activeElement).toBe(composer);

    // Copy link
    fireEvent.click(screen.getByRole("button", { name: "Comment options" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Copy link" }));

    expect(writeText).toHaveBeenCalledWith(
      `${window.location.origin}${window.location.pathname}#comment-cmt-conv-1`,
    );
  });

  it("hides a conversation comment with selected reason, supports Show comment toggle and Unhide", async () => {
    const { client, calls } = createCommentActionsClient();
    renderPR(client);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Comment options" })).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Comment options" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Hide" }));

    const submenu = screen.getByRole("menu", { name: "Hide comment reason" });
    for (const reason of COMMENT_HIDE_REASONS) {
      expect(within(submenu).getByRole("menuitem", { name: reason })).toBeInTheDocument();
    }

    fireEvent.click(within(submenu).getByRole("menuitem", { name: "Off-topic" }));

    await waitFor(() => {
      expect(calls).toHaveLength(1);
    });
    expect(calls[0]?.method).toBe("PATCH");
    expect(calls[0]?.body).toEqual({ hidden_reason: "Off-topic" });

    await waitFor(() => {
      expect(screen.getByText("This comment was marked as Off-topic.")).toBeInTheDocument();
    });
    expect(screen.queryByText(/Line one/)).not.toBeInTheDocument();

    // Local toggle reveals body without unhiding
    fireEvent.click(screen.getByRole("button", { name: "Show comment" }));
    expect(screen.getByText(/Line one/)).toBeInTheDocument();

    // Unhide clears hidden_reason via PATCH
    fireEvent.click(screen.getByRole("button", { name: "Unhide" }));
    await waitFor(() => {
      expect(calls).toHaveLength(2);
    });
    expect(calls[1]?.body).toEqual({ hidden_reason: "" });
    await waitFor(() => {
      expect(screen.queryByText("This comment was marked as Off-topic.")).not.toBeInTheDocument();
    });
  });
});
