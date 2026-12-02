import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type InlineComment,
  type PullRequest,
  type ReviewItem,
  type SessionUser,
} from "@stravin/ui";
import { MarkdownCommentBox } from "./MarkdownCommentBox";
import { PRDetailView } from "./PRDetailView";

const authedSession: SessionUser = {
  authenticated: true,
  user_id: "usr-ben",
  username: "benwart",
  tenant_id: "tenant-1",
};

describe("PRDetailView Markdown alert admonitions", () => {
  it("renders GitHub alerts in PR description, review summary, and comments with zero XSS sinks", async () => {
    const pr: PullRequest = {
      id: "pr-247",
      tenant_id: "tenant-1",
      repo_id: "stravin-dev/platform",
      number: 247,
      title: "feat(web): support GitHub Markdown alert admonitions",
      description: [
        "> [!NOTE]",
        "> This PR body was truncated due to platform limits.",
        "",
        "This PR contains the following updates.",
      ].join("\n"),
      state: "OPEN",
      author_id: "usr-ben",
      author_username: "benwart",
      source_branch: "feat/markdown-alerts-247",
      target_branch: "main",
      base_commit_oid: "0000000000000000000000000000000000000000",
      head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      object_format: "sha1",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      created_at: "2026-12-01T10:00:00Z",
      updated_at: "2026-12-01T10:00:00Z",
    };

    const reviews: ReviewItem[] = [
      {
        id: "rev-1",
        tenant_id: "tenant-1",
        pull_request_id: pr.id,
        reviewer_id: "usr-alice",
        reviewer_username: "alice",
        decision: "COMMENTED",
        summary: "> [!WARNING]\n> Double-check **sanitization** rules.",
        created_at: "2026-12-01T11:00:00Z",
      },
    ];

    const comments: InlineComment[] = [
      {
        id: "cmt-1",
        tenant_id: "tenant-1",
        pull_request_id: pr.id,
        thread_id: "thr-1",
        author_id: "usr-bob",
        author_username: "bob",
        file_path: "web/packages/ui/src/MarkdownAlert.tsx",
        line_number: 10,
        commit_oid: pr.head_commit_oid,
        body: "> [!tip]\n> Use [safe docs](https://stravin.dev) and never <script>alert(1)</script> [xss](javascript:alert(1)).",
        resolved: false,
        outdated: false,
        created_at: "2026-12-01T12:00:00Z",
      },
    ];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/diff")) {
        return new Response(
          JSON.stringify({
            base_oid: pr.base_commit_oid,
            head_oid: pr.head_commit_oid,
            files: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/commits") && !url.includes("/signature")) {
        return new Response(
          JSON.stringify({
            ref: pr.source_branch,
            total_commits: 0,
            commits: [],
            has_more: false,
          }),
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
        return new Response(
          JSON.stringify({ pull_request: pr, stack_members: [pr] }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const { container } = render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId={pr.repo_id}
            prId={pr.id}
            onBack={() => {}}
            onSelectPr={() => {}}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    expect(
      await screen.findByText("This PR body was truncated due to platform limits."),
    ).toBeInTheDocument();

    expect(container.querySelector('[data-markdown-alert="note"]')).not.toBeNull();
    expect(container.querySelector('[data-markdown-alert="warning"]')).not.toBeNull();
    expect(container.querySelector('[data-markdown-alert="tip"]')).not.toBeNull();
    expect(container.querySelector("script")).toBeNull();

    const safeLink = screen.getByRole("link", { name: "safe docs" });
    expect(safeLink).toHaveAttribute("href", "https://stravin.dev");
    expect(screen.queryByRole("link", { name: "xss" })).toBeNull();
  });

  const ALERT_CASES = [
    ["NOTE", "note", "Note"],
    ["TIP", "tip", "Tip"],
    ["IMPORTANT", "important", "Important"],
    ["WARNING", "warning", "Warning"],
    ["CAUTION", "caution", "Caution"],
  ] as const;

  it.each(ALERT_CASES)(
    "renders > [!%s] as a styled %s alert callout in MarkdownCommentBox Preview (#260)",
    (tag, expectedType, expectedTitle) => {
      render(<MarkdownCommentBox onSubmit={vi.fn()} />);

      const textarea = screen.getByLabelText("Comment body");
      fireEvent.change(textarea, {
        target: {
          value: `> [!${tag}]\n> Background information for ${expectedType}.`,
        },
      });
      fireEvent.click(screen.getByRole("tab", { name: "Preview" }));

      const preview = screen.getByTestId("markdown-comment-preview");
      const alert = preview.querySelector(`[data-markdown-alert="${expectedType}"]`);
      expect(alert).not.toBeNull();
      expect(within(preview).getByText(expectedTitle)).toBeInTheDocument();
      expect(
        within(preview).getByText(`Background information for ${expectedType}.`),
      ).toBeInTheDocument();
      expect(preview.textContent).not.toContain(`[!${tag}]`);
      expect(preview.querySelector("blockquote")).toBeNull();
    },
  );

  it("renders posted conversation comments with all 5 GitHub alert types in the PR Overview Activity feed (#260)", async () => {
    const pr: PullRequest = {
      id: "pr-260",
      tenant_id: "tenant-1",
      repo_id: "stravin-dev/platform",
      number: 260,
      title: "fix(review): render alerts in comment Preview and Activity feed",
      description: "Overview body.",
      state: "OPEN",
      author_id: "usr-ben",
      author_username: "benwart",
      source_branch: "fix/comment-preview-alerts-260",
      target_branch: "main",
      base_commit_oid: "0000000000000000000000000000000000000000",
      head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      object_format: "sha1",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      created_at: "2026-12-01T10:00:00Z",
      updated_at: "2026-12-01T10:00:00Z",
    };

    const postedComments: InlineComment[] = [];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.includes("/diff")) {
        return new Response(
          JSON.stringify({
            base_oid: pr.base_commit_oid,
            head_oid: pr.head_commit_oid,
            files: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/commits") && !url.includes("/signature")) {
        return new Response(
          JSON.stringify({
            ref: pr.source_branch,
            total_commits: 0,
            commits: [],
            has_more: false,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/reviews")) {
        return new Response(JSON.stringify({ reviews: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/comments") && method === "POST") {
        const parsed = JSON.parse(String(init?.body ?? "{}")) as {
          author_id?: string;
          body: string;
        };
        const created: InlineComment = {
          id: `cmt-conv-${postedComments.length + 1}`,
          tenant_id: "tenant-1",
          pull_request_id: pr.id,
          thread_id: "",
          author_id: parsed.author_id ?? authedSession.user_id ?? "usr-ben",
          author_username: "benwart",
          file_path: "",
          line_number: 0,
          commit_oid: "",
          body: parsed.body,
          resolved: false,
          outdated: false,
          created_at: "2026-12-01T17:00:00Z",
        };
        postedComments.push(created);
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/comments")) {
        return new Response(JSON.stringify({ comments: postedComments }), {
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
        return new Response(
          JSON.stringify({ pull_request: pr, stack_members: [pr] }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const { container } = render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId={pr.repo_id}
            prId={pr.id}
            onBack={() => {}}
            onSelectPr={() => {}}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    const textarea = await screen.findByPlaceholderText(
      "Add your comment here, be kind",
    );

    const allAlertsBody = [
      ...ALERT_CASES.map(
        ([tag, type]) => `> [!${tag}]\n> Activity feed ${type} body.`,
      ),
      "",
      "> [!NOTE]",
      "> Safe [link](https://stravin.dev) and <script>alert(1)</script> [bad](javascript:alert(1)).",
    ].join("\n\n");

    fireEvent.change(textarea, { target: { value: allAlertsBody } });

    // Verify Preview renders all 5 alerts before submitting.
    fireEvent.click(screen.getByRole("tab", { name: "Preview" }));
    const preview = screen.getByTestId("markdown-comment-preview");
    for (const [tag, expectedType, expectedTitle] of ALERT_CASES) {
      expect(
        preview.querySelector(`[data-markdown-alert="${expectedType}"]`),
      ).not.toBeNull();
      expect(within(preview).getAllByText(expectedTitle).length).toBeGreaterThan(0);
      expect(preview.textContent).not.toContain(`[!${tag}]`);
    }
    expect(preview.querySelector("script")).toBeNull();

    // Post the conversation comment and verify the Activity feed renders all 5 alerts.
    fireEvent.click(screen.getByRole("button", { name: /^Comment$/i }));

    await screen.findByText("commented");
    const commentTimelineItem = container.querySelector(
      '[data-activity-id="comment:cmt-conv-1"]',
    ) as HTMLElement | null;
    expect(commentTimelineItem).not.toBeNull();
    for (const [tag, expectedType, expectedTitle] of ALERT_CASES) {
      expect(
        commentTimelineItem?.querySelector(`[data-markdown-alert="${expectedType}"]`),
      ).not.toBeNull();
      expect(
        within(commentTimelineItem!).getAllByText(expectedTitle).length,
      ).toBeGreaterThan(0);
      expect(commentTimelineItem?.textContent).not.toContain(`[!${tag}]`);
    }
    expect(commentTimelineItem?.querySelector("script")).toBeNull();
    expect(
      within(commentTimelineItem!).getByRole("link", { name: "link" }),
    ).toHaveAttribute("href", "https://stravin.dev");
    expect(
      within(commentTimelineItem!).queryByRole("link", { name: "bad" }),
    ).toBeNull();
  });
});
