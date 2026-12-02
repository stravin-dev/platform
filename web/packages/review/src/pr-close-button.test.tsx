import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type InlineComment,
  type PRState,
  type PullRequest,
  type SessionUser,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";

const authedSession: SessionUser = {
  authenticated: true,
  user_id: "usr-ben",
  username: "benwart",
  tenant_id: "tenant-1",
};

interface ApiCall {
  method: string;
  url: string;
  body?: Record<string, unknown>;
}

function createCloseButtonTestClient(options?: {
  initialState?: PRState;
  closeDelay?: Promise<void>;
}) {
  let pr: PullRequest = {
    id: "pr-265",
    tenant_id: "tenant-1",
    repo_id: "acme/platform",
    number: 265,
    title: "feat(review): add close pull request button",
    description: "PR description for close/reopen testing.",
    state: options?.initialState ?? "OPEN",
    author_id: "usr-ben",
    author_username: "benwart",
    source_branch: "feat/pr-close-button-265",
    target_branch: "main",
    base_commit_oid: "0000000000000000000000000000000000000000",
    head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    object_format: "sha1",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-12-01T16:00:00Z",
    updated_at: "2026-12-01T16:00:00Z",
  };

  const comments: InlineComment[] = [];
  const calls: ApiCall[] = [];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = (init?.method ?? "GET").toUpperCase();
    const parsedBody =
      typeof init?.body === "string"
        ? (JSON.parse(init.body) as Record<string, unknown>)
        : undefined;

    if (method === "POST" && url.endsWith(`/pulls/${pr.id}/close`)) {
      calls.push({ method, url, body: parsedBody });
      if (options?.closeDelay) {
        await options.closeDelay;
      }
      pr = { ...pr, state: "CLOSED", updated_at: "2026-12-01T17:00:00Z" };
      return new Response(JSON.stringify(pr), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (method === "POST" && url.endsWith(`/pulls/${pr.id}/reopen`)) {
      calls.push({ method, url, body: parsedBody });
      pr = { ...pr, state: "OPEN", updated_at: "2026-12-01T17:05:00Z" };
      return new Response(JSON.stringify(pr), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (method === "POST" && url.endsWith(`/pulls/${pr.id}/comments`)) {
      calls.push({ method, url, body: parsedBody });
      const created: InlineComment = {
        id: `comment-${comments.length + 1}`,
        tenant_id: pr.tenant_id,
        pull_request_id: pr.id,
        thread_id: `thread-${comments.length + 1}`,
        author_id: String(parsedBody?.author_id ?? "usr-ben"),
        author_username: "benwart",
        file_path: "",
        line_number: 0,
        commit_oid: pr.head_commit_oid,
        body: String(parsedBody?.body ?? ""),
        resolved: false,
        outdated: false,
        created_at: "2026-12-01T17:00:00Z",
      };
      comments.push(created);
      return new Response(JSON.stringify(created), {
        status: 201,
        headers: { "Content-Type": "application/json" },
      });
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
      return new Response(JSON.stringify({ reviews: [] }), {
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

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
    calls,
  };
}

function renderPRDetail(client: StravinApiClient) {
  return render(
    <ThemeProvider>
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/platform"
          prId="pr-265"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>
    </ThemeProvider>,
  );
}

describe("PRDetailView Close / Reopen pull request button (#265)", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders Close pull request immediately left of Comment on an open PR and closes the PR on click", async () => {
    const { client, calls } = createCloseButtonTestClient({ initialState: "OPEN" });
    renderPRDetail(client);

    const commentBox = await screen.findByTestId("markdown-comment-box");
    const closeBtn = within(commentBox).getByRole("button", { name: "Close pull request" });
    const commentBtn = within(commentBox).getByRole("button", { name: "Comment" });

    // Close pull request appears immediately before Comment in the footer.
    expect(closeBtn.nextElementSibling).toBe(commentBtn);

    fireEvent.click(closeBtn);

    await waitFor(() => {
      expect(within(commentBox).getByRole("button", { name: "Reopen pull request" })).toBeInTheDocument();
    });

    expect(calls).toHaveLength(1);
    expect(calls[0]?.method).toBe("POST");
    expect(calls[0]?.url).toContain("/api/v1/review/repos/acme%2Fplatform/pulls/pr-265/close");
    expect(screen.getAllByText("CLOSED").length).toBeGreaterThan(0);
  });

  it("switches to Close with comment when text is typed, posts comment, clears input, and closes PR", async () => {
    const { client, calls } = createCloseButtonTestClient({ initialState: "OPEN" });
    renderPRDetail(client);

    const commentBox = await screen.findByTestId("markdown-comment-box");
    const textarea = within(commentBox).getByRole("textbox", { name: "Comment body" });

    fireEvent.change(textarea, { target: { value: "Closing in favor of #270." } });

    const closeWithCommentBtn = within(commentBox).getByRole("button", {
      name: "Close with comment",
    });
    fireEvent.click(closeWithCommentBtn);

    await waitFor(() => {
      expect(within(commentBox).getByRole("button", { name: "Reopen pull request" })).toBeInTheDocument();
    });

    expect(calls.map((c) => c.url)).toEqual([
      "/api/v1/review/repos/acme%2Fplatform/pulls/pr-265/comments",
      "/api/v1/review/repos/acme%2Fplatform/pulls/pr-265/close",
    ]);
    expect(calls[0]?.body).toMatchObject({
      author_id: "usr-ben",
      body: "Closing in favor of #270.",
    });
    expect(textarea).toHaveValue("");
    expect(screen.getByText("Closing in favor of #270.")).toBeInTheDocument();
    expect(screen.getAllByText("CLOSED").length).toBeGreaterThan(0);
  });

  it("renders Reopen pull request on a closed PR and switches to Reopen with comment when text is typed", async () => {
    const { client, calls } = createCloseButtonTestClient({ initialState: "CLOSED" });
    renderPRDetail(client);

    const commentBox = await screen.findByTestId("markdown-comment-box");
    expect(within(commentBox).getByRole("button", { name: "Reopen pull request" })).toBeInTheDocument();

    const textarea = within(commentBox).getByRole("textbox", { name: "Comment body" });
    fireEvent.change(textarea, { target: { value: "Reopening after rebase." } });

    const reopenWithCommentBtn = within(commentBox).getByRole("button", {
      name: "Reopen with comment",
    });
    fireEvent.click(reopenWithCommentBtn);

    await waitFor(() => {
      expect(within(commentBox).getByRole("button", { name: "Close pull request" })).toBeInTheDocument();
    });

    expect(calls.map((c) => c.url)).toEqual([
      "/api/v1/review/repos/acme%2Fplatform/pulls/pr-265/comments",
      "/api/v1/review/repos/acme%2Fplatform/pulls/pr-265/reopen",
    ]);
    expect(textarea).toHaveValue("");
    expect(screen.getByText("Reopening after rebase.")).toBeInTheDocument();
    expect(screen.getByText("OPEN")).toBeInTheDocument();
  });

  it("reopens a closed PR without posting a comment when comment box is empty", async () => {
    const { client, calls } = createCloseButtonTestClient({ initialState: "CLOSED" });
    renderPRDetail(client);

    const commentBox = await screen.findByTestId("markdown-comment-box");
    const reopenBtn = within(commentBox).getByRole("button", { name: "Reopen pull request" });
    fireEvent.click(reopenBtn);

    await waitFor(() => {
      expect(within(commentBox).getByRole("button", { name: "Close pull request" })).toBeInTheDocument();
    });

    expect(calls).toHaveLength(1);
    expect(calls[0]?.url).toContain("/api/v1/review/repos/acme%2Fplatform/pulls/pr-265/reopen");
  });

  it("omits Close/Reopen button on a merged PR", async () => {
    const { client } = createCloseButtonTestClient({ initialState: "MERGED" });
    renderPRDetail(client);

    const commentBox = await screen.findByTestId("markdown-comment-box");
    expect(within(commentBox).getByRole("button", { name: "Comment" })).toBeInTheDocument();
    expect(
      within(commentBox).queryByRole("button", { name: /Close|Reopen/i }),
    ).not.toBeInTheDocument();
  });

  it("disables the button while closing is in flight to prevent duplicate requests", async () => {
    let resolveClose!: () => void;
    const closeDelay = new Promise<void>((resolve) => {
      resolveClose = resolve;
    });
    const { client, calls } = createCloseButtonTestClient({
      initialState: "OPEN",
      closeDelay,
    });
    renderPRDetail(client);

    const commentBox = await screen.findByTestId("markdown-comment-box");
    const closeBtn = within(commentBox).getByRole("button", { name: "Close pull request" });

    fireEvent.click(closeBtn);
    await waitFor(() => {
      expect(closeBtn).toBeDisabled();
    });

    fireEvent.click(closeBtn);
    expect(calls).toHaveLength(1);

    resolveClose();
    await waitFor(() => {
      expect(within(commentBox).getByRole("button", { name: "Reopen pull request" })).toBeInTheDocument();
    });
  });
});
