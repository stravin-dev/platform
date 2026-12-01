import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type SessionUser,
  type UnifiedSearchResponse,
} from "@stravin/ui";
import { SearchPage, SymbolHoverPopover } from "./index";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

const sampleUnifiedResponse: UnifiedSearchResponse = {
  query: "repo:acme/platform NewHandler",
  parsed: {
    text: "NewHandler",
    repo: "acme/platform",
  },
  took_ms: 42,
  counts: {
    code: 1,
    pull_requests: 1,
    actions: 1,
    repositories: 1,
    commits: 1,
    organizations: 1,
    users: 1,
  },
  code: [
    {
      repo_id: "acme/platform",
      ref_name: "refs/heads/main",
      commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      path: "internal/web/handler.go",
      language: "go",
      score: 1.0,
      lines: [
        {
          line_number: 40,
          line_text: "func NewHandler(cfg Config) (http.Handler, error) {",
          snippet: "func NewHandler(cfg Config) (http.Handler, error) {",
          match_start_col: 5,
          match_end_col: 15,
        },
      ],
    },
  ],
  pull_requests: [
    {
      id: "pr-1",
      tenant_id: "default",
      repo_id: "acme/platform",
      repo_full_name: "acme/platform",
      owner_slug: "acme",
      repo_name: "platform",
      number: 204,
      title: "feat(search): add unified search endpoint",
      description: "Adds GET /api/v1/search",
      author_id: "usr-1",
      author_username: "alice",
      source_branch: "feat/search",
      target_branch: "main",
      head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      base_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      comment_count: 3,
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    },
  ],
  actions: [
    {
      id: "run-1",
      tenant_id: "default",
      repo_id: "acme/platform",
      workflow_path: ".stravin/workflows/ci.yml",
      workflow_name: "CI",
      trigger_event: "push",
      ref_name: "refs/heads/main",
      commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      tree_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      temporal_workflow_id: "wf-1",
      temporal_run_id: "tr-1",
      actor_id: "usr-1",
      actor_name: "alice",
      run_number: 18,
      commit_title: "feat(search): wire unified search",
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    },
  ],
  repositories: [
    {
      id: "repo-1",
      tenant_id: "default",
      owner_type: "org",
      owner_slug: "acme",
      name: "platform",
      full_name: "acme/platform",
      description: "Core Stravin platform monorepo",
      topics: ["git", "search"],
      license_spdx: "Apache-2.0",
      homepage_url: "",
      visibility: "public",
      default_branch: "main",
      languages: { Go: 90000 },
      release_count: 0,
      star_count: 0,
      watch_count: 0,
      open_pr_count: 1,
      ci_status: "passing",
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    },
  ],
  commits: [
    {
      repo_full_name: "acme/platform",
      owner_slug: "acme",
      repo_name: "platform",
      oid: "1234567890abcdef1234567890abcdef12345678",
      short_oid: "1234567",
      subject: "fix(search): enforce RBAC filtering",
      author_name: "Alice",
      author_time: new Date().toISOString(),
    },
  ],
  organizations: [
    {
      id: "org-1",
      slug: "acme",
      full_path: "acme",
      display_name: "Acme Engineering",
      description: "Platform engineering org",
    },
  ],
  users: [
    {
      username: "alice",
      display_name: "Alice Engineer",
      bio: "Builds search systems",
    },
  ],
};

describe("@stravin/index-client", () => {
  it("renders unified search sidebar categories, code snippets, removable scope chips, and category switching", async () => {
    const requestedUrls: string[] = [];
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      requestedUrls.push(url);
      if (url.startsWith("/api/v1/search")) {
        return new Response(JSON.stringify(sampleUnifiedResponse), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("{}", { status: 404 });
    });

    const onNavigate = vi.fn();
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SearchPage
          initialQuery="repo:acme/platform NewHandler"
          initialType="code"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    // Inline qualifier highlighting in /search input mirror
    const searchMirror = screen.getByTestId("highlighted-search-mirror");
    expect(
      searchMirror.querySelector('[data-search-token="qualifier"][data-qualifier-key="repo"]')
        ?.textContent,
    ).toBe("repo:acme/platform");
    expect(searchMirror.querySelector('[data-search-token="text"]')?.textContent).toBe(
      "NewHandler",
    );

    // Code hit & snippet highlight
    await waitFor(() => {
      expect(screen.getByText("internal/web/handler.go")).toBeInTheDocument();
    });
    expect(screen.getByText("40")).toBeInTheDocument();
    expect(container.querySelector("mark")?.textContent).toBe("NewHandler");
    expect(screen.getByText("1 result")).toBeInTheDocument();
    expect(screen.getByText("(42 ms)")).toBeInTheDocument();
    expect(screen.getByText("in acme/platform")).toBeInTheDocument();

    // Switch to Pull requests
    fireEvent.click(screen.getByRole("button", { name: /Pull requests/i }));
    await waitFor(() => {
      expect(screen.getByText("add unified search endpoint")).toBeInTheDocument();
    });
    expect(screen.getByText("acme/platform#204")).toBeInTheDocument();

    // Switch to Actions
    fireEvent.click(screen.getByRole("button", { name: /Actions/i }));
    await waitFor(() => {
      expect(screen.getByText("wire unified search")).toBeInTheDocument();
    });
    expect(screen.getByText("CI #18")).toBeInTheDocument();

    // Switch to Repositories
    fireEvent.click(screen.getByRole("button", { name: /Repositories/i }));
    await waitFor(() => {
      expect(screen.getByText("Core Stravin platform monorepo")).toBeInTheDocument();
    });

    // Switch to Commits
    fireEvent.click(screen.getByRole("button", { name: /Commits/i }));
    await waitFor(() => {
      expect(screen.getByText("enforce RBAC filtering")).toBeInTheDocument();
    });
    expect(screen.getByText("1234567")).toBeInTheDocument();

    // Switch to Organizations & Users
    fireEvent.click(screen.getByRole("button", { name: /Organizations/i }));
    await waitFor(() => {
      expect(screen.getByText("Acme Engineering")).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: /Users/i }));
    await waitFor(() => {
      expect(screen.getByText("Alice Engineer")).toBeInTheDocument();
    });

    // Remove scope chip
    fireEvent.click(screen.getByRole("button", { name: "Remove in acme/platform filter" }));
    expect(onNavigate).toHaveBeenCalledWith("/search?q=NewHandler&type=users");
  });

  it("shows empty state with clickable links to categories that have matches", async () => {
    const emptyCodeResp: UnifiedSearchResponse = {
      ...sampleUnifiedResponse,
      code: [],
      counts: {
        ...sampleUnifiedResponse.counts,
        code: 0,
        pull_requests: 2,
        repositories: 1,
        actions: 0,
        commits: 0,
        organizations: 0,
        users: 0,
      },
    };
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      if (String(input).startsWith("/api/v1/search")) {
        return new Response(JSON.stringify(emptyCodeResp), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("{}", { status: 404 });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={{ authenticated: false }}>
        <SearchPage initialQuery="help" initialType="code" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Your search did not match any code")).toBeInTheDocument();
    });
    const prSwitchBtn = screen.getByRole("button", { name: "2 pull requests" });
    expect(prSwitchBtn).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "1 repository" })).toBeInTheDocument();

    fireEvent.click(prSwitchBtn);
    await waitFor(() => {
      expect(screen.getByText("add unified search endpoint")).toBeInTheDocument();
    });
  });

  it("loads symbol hover signature and go-to-definition locations", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/index/hover")) {
        return new Response(
          JSON.stringify({
            freshness: "EXACT",
            symbol_name: "NewHandler",
            kind: "function",
            signature: "func NewHandler(cfg Config) (http.Handler, error)",
            documentation_markdown: "Builds the stravin-web BFF handler.",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.startsWith("/api/v1/index/definition")) {
        return new Response(
          JSON.stringify({
            freshness: "EXACT",
            locations: [
              {
                repo_id: "platform",
                commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                path: "internal/web/handler.go",
                start_line: 39,
                start_col: 5,
                end_line: 39,
                end_col: 15,
                preview_line: "func NewHandler(cfg Config) (http.Handler, error) {",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 404 });
    });

    const onClose = vi.fn();
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SymbolHoverPopover
          repoId="platform"
          path="internal/web/proxy.go"
          symbol="NewHandler"
          onClose={onClose}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByText("func NewHandler(cfg Config) (http.Handler, error)"),
      ).toBeInTheDocument();
    });
    expect(screen.getByText("EXACT")).toBeInTheDocument();
    expect(screen.getByText("internal/web/handler.go:40")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Close symbol popover" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
