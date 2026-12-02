import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type BackendDiffResponse,
  type InlineComment,
  type PullRequest,
  type VerifiedCommit,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";

const authedSession = {
  authenticated: true,
  user_id: "usr_alice",
  username: "alice",
  tenant_id: "acme",
};

const HEAD_OID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";

const basePr: PullRequest = {
  id: "pr-261",
  tenant_id: "acme",
  repo_id: "acme/widgets",
  number: 261,
  title: "feat: GitHub-style resolve conversations",
  description: "Adds resolve/unresolve controls with collapsed banners.",
  author_id: "usr_alice",
  author_username: "alice",
  source_branch: "feat/resolve-conversations",
  target_branch: "main",
  head_commit_oid: HEAD_OID,
  base_commit_oid: "0000000000000000000000000000000000000000",
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-12-01T08:00:00Z",
  updated_at: "2026-12-01T10:00:00Z",
};

const baseCommits: VerifiedCommit[] = [
  {
    oid: HEAD_OID,
    short_oid: HEAD_OID.slice(0, 7),
    tree_oid: "cccccccccccccccccccccccccccccccccccccccc",
    parent_oids: ["0000000000000000000000000000000000000000"],
    subject: "feat: resolve conversations",
    author_name: "alice",
    author_email: "alice@acme.dev",
    author_time: "2026-12-01T09:30:00Z",
    committer_name: "alice",
    committer_email: "alice@acme.dev",
    committer_time: "2026-12-01T09:30:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
];

const baseDiff: BackendDiffResponse = {
  base_oid: "0000000000000000000000000000000000000000",
  head_oid: HEAD_OID,
  files: [
    {
      path: "src/app.tsx",
      change_kind: "MODIFIED",
      mime_type: "text/plain",
      is_binary: false,
      old_size_bytes: 100,
      new_size_bytes: 120,
      additions: 2,
      deletions: 1,
      hunks: [
        {
          old_start: 40,
          old_lines: 3,
          new_start: 40,
          new_lines: 4,
          header: "@@ -40,3 +40,4 @@",
          lines: [
            { kind: "context", content: "const x = 1;", old_line: 40, new_line: 40 },
            { kind: "add", content: "const y = 2;", new_line: 42 },
          ],
        },
      ],
    },
  ],
};

function makeClient(
  initialComments: InlineComment[],
  options?: { resolvedByUsername?: string; resolvedBy?: string },
) {
  const resolveCalls: string[] = [];
  const unresolveCalls: string[] = [];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    const method = (init?.method ?? "GET").toUpperCase();

    if (url.includes("/threads/") && url.endsWith("/resolve") && method === "POST") {
      const threadId = url.split("/threads/")[1]?.replace(/\/resolve$/, "") ?? "";
      resolveCalls.push(threadId);
      return new Response(
        JSON.stringify({
          thread_id: threadId,
          resolved: true,
          updated: 1,
          resolved_by: options?.resolvedBy ?? "usr_alice",
          resolved_by_username: options?.resolvedByUsername ?? "alice",
          resolved_at: "2026-12-01T10:15:00Z",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.includes("/threads/") && url.endsWith("/unresolve") && method === "POST") {
      const threadId = url.split("/threads/")[1]?.replace(/\/unresolve$/, "") ?? "";
      unresolveCalls.push(threadId);
      return new Response(
        JSON.stringify({
          thread_id: threadId,
          resolved: false,
          updated: 1,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.includes("/diff")) {
      return new Response(JSON.stringify(baseDiff), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/commits")) {
      return new Response(
        JSON.stringify({
          ref: basePr.source_branch,
          total_commits: baseCommits.length,
          commits: baseCommits,
          has_more: false,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/reviews")) {
      return new Response(JSON.stringify({ reviews: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/comments")) {
      return new Response(JSON.stringify({ comments: initialComments }), {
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
    if (url.includes("/run/runs")) {
      return new Response(JSON.stringify({ runs: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith(`/pulls/${basePr.id}`)) {
      return new Response(
        JSON.stringify({ pull_request: basePr, stack_members: [basePr] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
    resolveCalls,
    unresolveCalls,
  };
}

describe("PR GitHub-style Resolve/Unresolve conversations (#261)", () => {
  it("collapses inline thread and conversation comment on resolve, toggles Show/Hide resolved, unresolves, and syncs PRStatusSummaryCard live", async () => {
    const initialComments: InlineComment[] = [
      {
        id: "cmt-conv-1",
        tenant_id: "acme",
        pull_request_id: basePr.id,
        thread_id: "thr-conv-1",
        author_id: "usr_bob",
        author_username: "bob",
        file_path: "",
        line_number: 0,
        commit_oid: "",
        body: "General conversation feedback on PR overview.",
        resolved: false,
        outdated: false,
        created_at: "2026-12-01T09:40:00Z",
      },
      {
        id: "cmt-inline-1",
        tenant_id: "acme",
        pull_request_id: basePr.id,
        thread_id: "thr-inline-1",
        author_id: "usr_carol",
        author_username: "carol",
        file_path: "src/app.tsx",
        line_number: 42,
        commit_oid: HEAD_OID,
        body: "Consider simplifying this diff line.",
        resolved: false,
        outdated: false,
        created_at: "2026-12-01T09:45:00Z",
      },
    ];

    const { client, resolveCalls, unresolveCalls } = makeClient(initialComments);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId={basePr.id}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    // Wait for both conversations to render in the Overview Activity feed.
    expect(await screen.findByText("General conversation feedback on PR overview.")).toBeInTheDocument();
    expect(screen.getByText("Consider simplifying this diff line.")).toBeInTheDocument();

    // Status card starts in warning state (2 unresolved).
    const commentsBar = screen.getByTestId("pr-status-bar-comments");
    expect(commentsBar).toHaveAttribute("data-bar-state", "warning");

    // Expand Comments drawer in PRStatusSummaryCard to watch live counts.
    const statusCard = screen.getByTestId("pr-status-summary-card");
    fireEvent.click(within(statusCard).getByRole("button", { name: /^Comments$/i }));
    const commentsDrawer = screen.getByTestId("pr-status-drawer-comments");
    expect(within(commentsDrawer).getByText(/2 unresolved · 0 resolved/i)).toBeInTheDocument();

    // 1. Resolve the inline thread from the Overview Activity feed.
    const timeline = screen.getByTestId("pr-overview-timeline");
    const inlineItem = timeline.querySelector('[data-activity-id="thread:thr-inline-1"]') as HTMLElement;
    expect(inlineItem).toBeTruthy();
    fireEvent.click(within(inlineItem).getByRole("button", { name: "Resolve conversation" }));

    await waitFor(() => {
      expect(resolveCalls).toContain("thr-inline-1");
    });

    // Inline thread collapses to single-line banner with resolver name and "Show resolved".
    const inlineBanner = screen.getByTestId("resolved-conversation-banner-thr-inline-1");
    expect(inlineBanner).toHaveTextContent("This conversation was marked as resolved by alice");
    expect(within(inlineBanner).getByRole("button", { name: "Show resolved" })).toBeInTheDocument();
    expect(within(inlineItem).queryByText("Consider simplifying this diff line.")).not.toBeInTheDocument();

    // Status bar is still warning (1 unresolved · 1 resolved) with both resolved and unresolved segments.
    expect(commentsBar).toHaveAttribute("data-bar-state", "warning");
    expect(within(commentsDrawer).getByText(/1 unresolved · 1 resolved/i)).toBeInTheDocument();

    // 2. Resolve the PR conversation comment too -> all conversations resolved -> bar turns green ("success").
    const convItem = timeline.querySelector('[data-activity-id="comment:cmt-conv-1"]') as HTMLElement;
    expect(convItem).toBeTruthy();
    fireEvent.click(within(convItem).getByRole("button", { name: "Resolve conversation" }));

    await waitFor(() => {
      expect(resolveCalls).toContain("thr-conv-1");
    });

    const convBanner = screen.getByTestId("resolved-conversation-banner-thr-conv-1");
    expect(convBanner).toHaveTextContent("This conversation was marked as resolved by alice");
    expect(within(convItem).queryByText("General conversation feedback on PR overview.")).not.toBeInTheDocument();

    expect(commentsBar).toHaveAttribute("data-bar-state", "success");
    expect(within(commentsDrawer).getByText(/0 unresolved · 2 resolved/i)).toBeInTheDocument();

    // 3. Click "Show resolved" on the conversation comment -> expands body, switches to "Hide resolved", shows "Unresolve conversation".
    fireEvent.click(within(convBanner).getByRole("button", { name: "Show resolved" }));
    expect(within(convBanner).getByRole("button", { name: "Hide resolved" })).toBeInTheDocument();
    expect(within(convItem).getByText("General conversation feedback on PR overview.")).toBeInTheDocument();
    expect(within(convItem).getByRole("button", { name: "Unresolve conversation" })).toBeInTheDocument();

    // Click "Hide resolved" -> collapses again.
    fireEvent.click(within(convBanner).getByRole("button", { name: "Hide resolved" }));
    expect(within(convBanner).getByRole("button", { name: "Show resolved" })).toBeInTheDocument();
    expect(within(convItem).queryByText("General conversation feedback on PR overview.")).not.toBeInTheDocument();

    // 4. Expand again and click "Unresolve conversation" -> reopens and updates PRStatusSummaryCard live.
    fireEvent.click(within(convBanner).getByRole("button", { name: "Show resolved" }));
    fireEvent.click(within(convItem).getByRole("button", { name: "Unresolve conversation" }));

    await waitFor(() => {
      expect(unresolveCalls).toContain("thr-conv-1");
    });

    expect(screen.queryByTestId("resolved-conversation-banner-thr-conv-1")).not.toBeInTheDocument();
    expect(within(convItem).getByText("General conversation feedback on PR overview.")).toBeInTheDocument();
    expect(within(convItem).getByRole("button", { name: "Resolve conversation" })).toBeInTheDocument();
    expect(commentsBar).toHaveAttribute("data-bar-state", "warning");
    expect(within(commentsDrawer).getByText(/1 unresolved · 1 resolved/i)).toBeInTheDocument();
  });

  it("renders fallback banner text when resolver name is unknown and supports Files Changed diff threads", async () => {
    const initialComments: InlineComment[] = [
      {
        id: "cmt-file-1",
        tenant_id: "acme",
        pull_request_id: basePr.id,
        thread_id: "thr-file-1",
        author_id: "usr_carol",
        author_username: "carol",
        file_path: "src/app.tsx",
        line_number: 42,
        commit_oid: HEAD_OID,
        body: "Diff thread body for Files Changed tab.",
        resolved: true,
        outdated: false,
        created_at: "2026-12-01T09:45:00Z",
      },
    ];

    const { client, unresolveCalls } = makeClient(initialComments);

    render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId="acme/widgets"
            prId={basePr.id}
            activeTab="files"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    const banner = await screen.findByTestId("resolved-conversation-banner-thr-file-1");
    expect(banner).toHaveTextContent("Marked as resolved");
    expect(screen.queryByText("Diff thread body for Files Changed tab.")).not.toBeInTheDocument();

    fireEvent.click(within(banner).getByRole("button", { name: "Show resolved" }));
    expect(screen.getByText("Diff thread body for Files Changed tab.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Unresolve conversation" }));
    await waitFor(() => {
      expect(unresolveCalls).toContain("thr-file-1");
    });
    expect(screen.queryByTestId("resolved-conversation-banner-thr-file-1")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Resolve conversation" })).toBeInTheDocument();
  });
});
