import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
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

interface PatchCall {
  url: string;
  method: string;
  body: Record<string, unknown>;
}

function createInlineEditClient(options?: {
  title?: string;
  description?: string;
  patchError?: { status: number; message: string };
}) {
  let pr: PullRequest = {
    id: "pr-250",
    tenant_id: "tenant-1",
    repo_id: "acme/platform",
    number: 250,
    title: options?.title ?? "chore(deps): update all non-major dependencies",
    description: options?.description ?? "Initial PR description text.",
    state: "OPEN",
    author_id: "usr-ben",
    author_username: "benwart",
    source_branch: "feat/pr-inline-edit-250",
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

  const patchCalls: PatchCall[] = [];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = (init?.method ?? "GET").toUpperCase();

    if (method === "PATCH" && url.endsWith(`/pulls/${pr.id}`)) {
      const parsedBody =
        typeof init?.body === "string"
          ? (JSON.parse(init.body) as Record<string, unknown>)
          : {};
      patchCalls.push({ url, method, body: parsedBody });

      if (options?.patchError) {
        return new Response(JSON.stringify({ error: options.patchError.message }), {
          status: options.patchError.status,
          headers: { "Content-Type": "application/json" },
        });
      }

      pr = {
        ...pr,
        ...(typeof parsedBody.title === "string" ? { title: parsedBody.title } : {}),
        ...(typeof parsedBody.description === "string"
          ? { description: parsedBody.description }
          : {}),
        updated_at: "2026-12-01T16:05:00Z",
      };
      return new Response(JSON.stringify(pr), {
        status: 200,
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
      return new Response(JSON.stringify({ comments: [] }), {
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
    pr,
    patchCalls,
  };
}

function renderPRDetail(client: StravinApiClient, prId: string) {
  return render(
    <ThemeProvider>
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/platform"
          prId={prId}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>
    </ThemeProvider>,
  );
}

describe("PRDetailView inline title and description editing (#250)", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("opens inline title input via pencil button, saves via PATCH on Save/Enter, and cancels on Escape", async () => {
    const { client, pr, patchCalls } = createInlineEditClient();
    renderPRDetail(client, pr.id);

    const editBtn = await screen.findByRole("button", { name: "Edit pull request title" });
    fireEvent.click(editBtn);

    const input = screen.getByRole("textbox", { name: "Pull request title" });
    expect(input).toHaveValue(pr.title);
    expect(input).toHaveFocus();

    const titleForm = screen.getByTestId("pr-title-edit-form");
    const saveBtn = within(titleForm).getByRole("button", { name: "Save" });
    const cancelBtn = within(titleForm).getByRole("button", { name: "Cancel" });
    expect(saveBtn).toBeEnabled();
    expect(cancelBtn).toBeEnabled();

    // Blank title disables Save.
    fireEvent.change(input, { target: { value: "   " } });
    expect(saveBtn).toBeDisabled();

    // Escape cancels cleanly without sending PATCH.
    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByTestId("pr-title-edit-form")).not.toBeInTheDocument();
    expect(patchCalls).toHaveLength(0);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "update all non-major dependencies",
    );

    // Re-open, edit, and submit via form submit (Enter / Save).
    fireEvent.click(screen.getByRole("button", { name: "Edit pull request title" }));
    const reopenedInput = screen.getByRole("textbox", { name: "Pull request title" });
    fireEvent.change(reopenedInput, {
      target: { value: "feat(review): inline edit PR title and description" },
    });
    fireEvent.submit(screen.getByTestId("pr-title-edit-form"));

    await waitFor(() => {
      expect(screen.queryByTestId("pr-title-edit-form")).not.toBeInTheDocument();
    });

    expect(patchCalls).toHaveLength(1);
    expect(patchCalls[0]).toMatchObject({
      method: "PATCH",
      url: "/api/v1/review/repos/acme%2Fplatform/pulls/pr-250",
      body: { title: "feat(review): inline edit PR title and description" },
    });
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "inline edit PR title and description",
    );
  });

  it("opens MarkdownCommentBox for description with Write/Preview, toolbar, no file attachments, Cancel/Save, and saves via PATCH", async () => {
    const { client, pr, patchCalls } = createInlineEditClient();
    renderPRDetail(client, pr.id);

    const descEditBtn = await screen.findByRole("button", {
      name: "Edit pull request description",
    });
    fireEvent.click(descEditBtn);

    const descSection = screen.getByTestId("pr-description-section");
    expect(within(descSection).getByRole("tab", { name: "Write" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(within(descSection).getByRole("tab", { name: "Preview" })).toBeInTheDocument();
    expect(within(descSection).getByRole("toolbar", { name: "Markdown formatting" })).toBeInTheDocument();
    expect(within(descSection).getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(within(descSection).getByRole("button", { name: "Save" })).toBeInTheDocument();

    // No file attachments input or dropzone hint.
    expect(descSection.querySelector('input[type="file"]')).toBeNull();
    expect(within(descSection).queryByText(/Paste, drop, or click to add files/i)).toBeNull();

    const textarea = within(descSection).getByRole("textbox", {
      name: "Pull request description",
    });
    expect(textarea).toHaveValue("Initial PR description text.");

    // Edit text and preview it.
    fireEvent.change(textarea, { target: { value: "Updated **markdown** description" } });
    fireEvent.click(within(descSection).getByRole("tab", { name: "Preview" }));
    const preview = within(descSection).getByTestId("markdown-comment-preview");
    expect(preview).toHaveTextContent("Updated markdown description");
    expect(preview.querySelector("strong")).toHaveTextContent("markdown");

    // Switch back to Write and save with Cmd+Enter.
    fireEvent.click(within(descSection).getByRole("tab", { name: "Write" }));
    const writeTextarea = within(descSection).getByRole("textbox", {
      name: "Pull request description",
    });
    fireEvent.keyDown(writeTextarea, { key: "Enter", metaKey: true });

    await waitFor(() => {
      expect(
        within(descSection).queryByRole("textbox", { name: "Pull request description" }),
      ).not.toBeInTheDocument();
    });

    expect(patchCalls).toHaveLength(1);
    expect(patchCalls[0]).toMatchObject({
      method: "PATCH",
      url: "/api/v1/review/repos/acme%2Fplatform/pulls/pr-250",
      body: { description: "Updated **markdown** description" },
    });
    expect(descSection).toHaveTextContent("Updated markdown description");
    expect(descSection.querySelector("strong")).toHaveTextContent("markdown");
  });

  it("discards description edits on Escape and Cancel without calling PATCH", async () => {
    const { client, pr, patchCalls } = createInlineEditClient();
    renderPRDetail(client, pr.id);

    const descEditBtn = await screen.findByRole("button", {
      name: "Edit pull request description",
    });
    fireEvent.click(descEditBtn);

    const descSection = screen.getByTestId("pr-description-section");
    const textarea = within(descSection).getByRole("textbox", {
      name: "Pull request description",
    });
    fireEvent.change(textarea, { target: { value: "Unsaved draft" } });
    fireEvent.keyDown(textarea, { key: "Escape" });

    expect(
      within(descSection).queryByRole("textbox", { name: "Pull request description" }),
    ).not.toBeInTheDocument();
    expect(descSection).toHaveTextContent("Initial PR description text.");
    expect(patchCalls).toHaveLength(0);

    // Also verify Cancel button discards edits.
    fireEvent.click(screen.getByRole("button", { name: "Edit pull request description" }));
    const reopened = within(descSection).getByRole("textbox", {
      name: "Pull request description",
    });
    fireEvent.change(reopened, { target: { value: "Another unsaved draft" } });
    fireEvent.click(within(descSection).getByRole("button", { name: "Cancel" }));

    expect(descSection).toHaveTextContent("Initial PR description text.");
    expect(patchCalls).toHaveLength(0);
  });

  it("preserves edit mode and displays inline error when title or description PATCH fails", async () => {
    const { client, pr } = createInlineEditClient({
      patchError: { status: 409, message: "cannot update a merged pull request" },
    });
    renderPRDetail(client, pr.id);

    // Title PATCH failure
    fireEvent.click(await screen.findByRole("button", { name: "Edit pull request title" }));
    const titleInput = screen.getByRole("textbox", { name: "Pull request title" });
    fireEvent.change(titleInput, { target: { value: "fix: attempted title" } });
    fireEvent.submit(screen.getByTestId("pr-title-edit-form"));

    const titleForm = screen.getByTestId("pr-title-edit-form");
    await waitFor(() => {
      expect(within(titleForm).getByRole("alert")).toHaveTextContent(
        "cannot update a merged pull request",
      );
    });
    expect(screen.getByRole("textbox", { name: "Pull request title" })).toHaveValue(
      "fix: attempted title",
    );

    // Description PATCH failure
    fireEvent.click(screen.getByRole("button", { name: "Edit pull request description" }));
    const descSection = screen.getByTestId("pr-description-section");
    const descTextarea = within(descSection).getByRole("textbox", {
      name: "Pull request description",
    });
    fireEvent.change(descTextarea, { target: { value: "attempted description" } });
    fireEvent.click(within(descSection).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(within(descSection).getByRole("alert")).toHaveTextContent(
        "cannot update a merged pull request",
      );
    });
    expect(
      within(descSection).getByRole("textbox", { name: "Pull request description" }),
    ).toHaveValue("attempted description");
  });
});
