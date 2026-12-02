import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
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
});
