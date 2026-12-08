import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  SSO_RETURN_TO_STORAGE_KEY,
  type DashboardResponse,
  type RepoOverviewResponse,
  type SessionUser,
  type StravinApiClient,
  type WorkflowRun,
} from "@stravin/ui";
import { App } from "./App";

const PUBLIC_DASHBOARD: DashboardResponse = {
  authenticated: false,
  repositories: [
    {
      id: "repo_pub_1",
      tenant_id: "default",
      owner_type: "org",
      owner_slug: "acme",
      name: "public-sdk",
      full_name: "acme/public-sdk",
      description: "Public Stravin SDK",
      topics: [],
      license_spdx: "Apache-2.0",
      homepage_url: "",
      visibility: "public",
      default_branch: "main",
      languages: { Go: 12000 },
      release_count: 1,
      star_count: 12,
      watch_count: 3,
      open_pr_count: 1,
      ci_status: "passing",
      updated_at: "2026-11-28T10:00:00Z",
      created_at: "2026-11-01T10:00:00Z",
    },
    {
      id: "repo_pub_2",
      tenant_id: "default",
      owner_type: "user",
      owner_slug: "alice",
      name: "cli-tools",
      full_name: "alice/cli-tools",
      description: "CLI helpers",
      topics: [],
      license_spdx: "MIT",
      homepage_url: "",
      visibility: "public",
      default_branch: "main",
      languages: { TypeScript: 8000 },
      release_count: 0,
      star_count: 4,
      watch_count: 1,
      open_pr_count: 0,
      ci_status: "none",
      updated_at: "2026-11-27T10:00:00Z",
      created_at: "2026-11-01T10:00:00Z",
    },
  ],
  pull_requests: [
    {
      id: "pr_pub_1",
      tenant_id: "default",
      repo_id: "acme/public-sdk",
      repo_full_name: "acme/public-sdk",
      owner_slug: "acme",
      repo_name: "public-sdk",
      number: 7,
      title: "Add streaming client",
      description: "",
      author_id: "u_alice",
      source_branch: "feat/stream",
      target_branch: "main",
      head_commit_oid: "aaaa",
      base_commit_oid: "bbbb",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      created_at: "2026-11-28T09:00:00Z",
      updated_at: "2026-11-28T11:00:00Z",
    },
  ],
  organizations: [],
  public_organizations: [
    {
      id: "org_acme",
      slug: "acme",
      full_path: "acme",
      display_name: "Acme Corp",
      description: "Open engineering org",
    },
  ],
  public_users: [
    {
      username: "alice",
      display_name: "Alice Engineer",
      bio: "Systems architect",
    },
  ],
};

const AUTH_DASHBOARD: DashboardResponse = {
  authenticated: true,
  repositories: [
    ...PUBLIC_DASHBOARD.repositories,
    {
      id: "repo_priv_1",
      tenant_id: "default",
      owner_type: "org",
      owner_slug: "acme/platform",
      name: "private-core",
      full_name: "acme/platform/private-core",
      description: "Internal platform core",
      topics: [],
      license_spdx: "",
      homepage_url: "",
      visibility: "private",
      default_branch: "main",
      languages: { Go: 50000 },
      release_count: 0,
      star_count: 0,
      watch_count: 2,
      open_pr_count: 1,
      ci_status: "passing",
      updated_at: "2026-11-28T12:00:00Z",
      created_at: "2026-11-01T10:00:00Z",
    },
  ],
  pull_requests: [
    {
      ...PUBLIC_DASHBOARD.pull_requests[0]!,
      id: "pr_priv_1",
      repo_id: "acme/platform/private-core",
      repo_full_name: "acme/platform/private-core",
      owner_slug: "acme/platform",
      repo_name: "private-core",
      number: 42,
      title: "Harden auth middleware",
    },
  ],
  organizations: [
    {
      org_id: "org_acme",
      slug: "acme",
      full_path: "acme",
      display_name: "Acme Corp",
      domain_verified: false,
      role: "owner",
      visibility: "public",
    },
    {
      org_id: "org_platform",
      slug: "platform",
      full_path: "acme/platform",
      display_name: "Acme Platform",
      domain_verified: false,
      role: "admin",
      visibility: "private",
    },
  ],
  public_repositories: PUBLIC_DASHBOARD.repositories,
  public_organizations: PUBLIC_DASHBOARD.public_organizations,
  public_users: PUBLIC_DASHBOARD.public_users,
};

function makePublicOverview(): RepoOverviewResponse {
  return {
    repository: PUBLIC_DASHBOARD.repositories[0]!,
    ref: "main",
    default_branch: "main",
    head_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    branch_count: 1,
    tag_count: 0,
    refs: [],
    total_commits: 1,
    entries: [
      {
        name: "README.md",
        path: "README.md",
        mode: "100644",
        type: "blob",
        oid: "1111111111111111111111111111111111111111",
        size_bytes: 12,
      },
    ],
    languages: [{ name: "Go", bytes: 12000, percentage: 100 }],
    readme: { present: false },
  };
}

function createMockClient(opts?: {
  authenticated?: boolean;
  onLogin?: () => void;
}) {
  let authed = opts?.authenticated ?? false;

  const client = {
    getMe: vi.fn(async (): Promise<SessionUser> =>
      authed
        ? {
            authenticated: true,
            user_id: "u_alice",
            username: "alice",
            tenant_id: "default",
            role: "owner",
          }
        : { authenticated: false },
    ),
    logout: vi.fn(async () => {
      authed = false;
      return { revoked: true };
    }),
    loginWithPassword: vi.fn(async () => {
      authed = true;
      opts?.onLogin?.();
      return {
        principal: { id: "u_alice", username: "alice" },
        session: { id: "s_1", tenant_id: "default" },
      };
    }),
    listSSOProviders: vi.fn(async () => []),
    getDashboard: vi.fn(async () => (authed ? AUTH_DASHBOARD : PUBLIC_DASHBOARD)),
    listOrgRepos: vi.fn(async () => []),
    listUserRepos: vi.fn(async () => []),
    listNotifications: vi.fn(async () => ({ items: [], unread_count: 0 })),
    listSSHKeys: vi.fn(async () => []),
    listGPGKeys: vi.fn(async () => []),
    listPATs: vi.fn(async () => []),
    getNotificationPreferences: vi.fn(async () => ({
      email_enabled: false,
      web_enabled: true,
      digest_cadence: "NONE",
      quiet_hours: { enabled: false, start_hour: 22, end_hour: 8, timezone: "UTC" },
    })),
    getRepoOverview: vi.fn(async (org: string, repo: string) => {
      if (org === "acme" && repo === "public-sdk") {
        return makePublicOverview();
      }
      if (org === "acme" && repo === "private-core" && authed) {
        return {
          ...makePublicOverview(),
          repository: AUTH_DASHBOARD.repositories[2]!,
        };
      }
      throw new ApiError(404, "not found");
    }),
    getRepoReadme: vi.fn(async () => ({
      ref: "main",
      path: "README.md",
      oid: "1111",
      size_bytes: 12,
      raw_markdown: "# Public SDK",
      sanitized_html: "<h1>Public SDK</h1>",
    })),
  } as unknown as StravinApiClient;

  return client;
}

afterEach(() => {
  cleanup();
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});

describe("Dashboard, Public Visitor Landing Page, and Login Redirects (#71)", () => {
  it("renders the 3-column logged-in Dashboard with filterable repos, PRs, orgs, and explore", async () => {
    window.history.replaceState(null, "", "/");
    const client = createMockClient({ authenticated: true });

    render(
      <App
        client={client}
        initialSession={{ authenticated: true, user_id: "u_alice", username: "alice", role: "owner" }}
      />,
    );

    expect(await screen.findByText(/Good (morning|afternoon|evening), alice/)).toBeInTheDocument();
    expect(screen.getByText("Top repositories")).toBeInTheDocument();
    expect(screen.getByText("Pull requests")).toBeInTheDocument();
    expect(screen.getByText("Harden auth middleware")).toBeInTheDocument();
    const yourOrgsHeading = screen.getByText("Your organizations");
    expect(yourOrgsHeading).toBeInTheDocument();
    const yourOrgsLinks = screen.getAllByRole("link", { name: "acme/platform" });
    expect(yourOrgsLinks.some((link) => link.getAttribute("href") === "/acme/platform")).toBe(
      true,
    );
    expect(screen.getByText("Explore")).toBeInTheDocument();

    // Instant repo filter narrows the repository list
    const filterInput = screen.getByLabelText("Filter repositories");
    fireEvent.change(filterInput, { target: { value: "private-core" } });

    expect(screen.getByText("acme/platform/private-core")).toBeInTheDocument();
    expect(screen.queryByText("alice/cli-tools")).not.toBeInTheDocument();
  });

  it("renders the 3-column Public Visitor Landing Page when logged out with zero login wall for public repos", async () => {
    window.history.replaceState(null, "", "/");
    const client = createMockClient({ authenticated: false });

    render(<App client={client} initialSession={{ authenticated: false }} />);

    expect(await screen.findByText("Explore Stravin")).toBeInTheDocument();
    expect(screen.getByText("Welcome to Stravin")).toBeInTheDocument();
    expect(screen.getByText("Public pull requests")).toBeInTheDocument();
    expect(screen.getByText("Add streaming client")).toBeInTheDocument();
    expect(screen.getByText("Public organizations")).toBeInTheDocument();
    expect(screen.getByText("Acme Corp")).toBeInTheDocument();
    expect(screen.getByText("Alice Engineer")).toBeInTheDocument();

    // Clicking a public repository navigates directly without login
    const repoLink = screen.getByRole("link", { name: "public-sdk" });
    fireEvent.click(repoLink);

    expect(window.location.pathname).toBe("/acme/public-sdk");
    expect(await screen.findByText("README.md")).toBeInTheDocument();
  });

  it("preserves returnTo redirect when signing in from a private repo or protected page", async () => {
    window.history.replaceState(null, "", "/acme/private-core");
    const client = createMockClient({ authenticated: false });

    render(<App client={client} initialSession={{ authenticated: false }} />);

    const signInPrivateBtn = await screen.findByRole("button", {
      name: "Sign in to view private repository",
    });
    fireEvent.click(signInPrivateBtn);

    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password1234" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/private-core");
      expect(screen.getByText("README.md")).toBeInTheDocument();
    });
  });

  it("preserves current repo route (including query and hash) on header Sign In (#465)", async () => {
    window.history.replaceState(null, "", "/acme/public-sdk?view=tree#readme");
    const client = createMockClient({ authenticated: false });

    render(<App client={client} initialSession={{ authenticated: false }} />);

    // Public repo loads cleanly while logged out
    expect(await screen.findByText("README.md")).toBeInTheDocument();

    // Direct Sign In from top header (no explicit returnTo) preserves current route
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password1234" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/public-sdk");
      expect(window.location.search).toBe("?view=tree");
      expect(window.location.hash).toBe("#readme");
      expect(screen.getByText("README.md")).toBeInTheDocument();
    });
  });

  it("stays on / Dashboard when signing in from / with no redirect target (#465)", async () => {
    window.history.replaceState(null, "", "/");
    const client = createMockClient({ authenticated: false });

    render(<App client={client} initialSession={{ authenticated: false }} />);

    expect(await screen.findByText("Explore Stravin")).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: "Sign in" })[0]!);
    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password1234" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      expect(window.location.pathname).toBe("/");
      expect(screen.getByText(/Good (morning|afternoon|evening), alice/)).toBeInTheDocument();
    });
  });

  it("restores persisted returnTo on /auth/sso/callback and clears sessionStorage (#465)", async () => {
    window.sessionStorage.setItem(
      SSO_RETURN_TO_STORAGE_KEY,
      "/acme/public-sdk?tab=code#top",
    );
    window.history.replaceState(null, "", "/auth/sso/callback?code=abc&state=xyz");
    const client = createMockClient({ authenticated: true });

    render(<App client={client} initialSession={{ authenticated: false }} />);

    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/public-sdk");
      expect(window.location.search).toBe("?tab=code");
      expect(window.location.hash).toBe("#top");
      expect(window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY)).toBeNull();
      expect(screen.getByText("README.md")).toBeInTheDocument();
    });
  });

  it("falls back to / Dashboard on /auth/sso/callback when stored returnTo is missing or unsafe (#465)", async () => {
    window.sessionStorage.setItem(SSO_RETURN_TO_STORAGE_KEY, "https://evil.com/phish");
    window.history.replaceState(null, "", "/auth/sso/callback?code=abc");
    const client = createMockClient({ authenticated: true });

    render(<App client={client} initialSession={{ authenticated: false }} />);

    await waitFor(() => {
      expect(window.location.pathname).toBe("/");
      expect(window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY)).toBeNull();
      expect(screen.getByText(/Good (morning|afternoon|evening), alice/)).toBeInTheDocument();
    });
  });

  it("renders nested orgs in Your organizations with muted parent prefix, wbr boundary, bold leaf, and canonical href", async () => {
    window.history.replaceState(null, "", "/");
    const client = createMockClient({ authenticated: true });
    (client.getDashboard as ReturnType<typeof vi.fn>).mockResolvedValue({
      ...AUTH_DASHBOARD,
      organizations: [
        {
          org_id: "org_hello_world",
          slug: "world",
          full_path: "hello/world",
          display_name: "World Team",
          domain_verified: false,
          role: "owner",
          visibility: "private",
        },
      ],
    });

    render(
      <App
        client={client}
        initialSession={{ authenticated: true, user_id: "u_alice", username: "alice", role: "owner" }}
      />,
    );

    const orgLink = await screen.findByRole("link", { name: "hello/world" });
    expect(orgLink).toHaveAttribute("href", "/hello/world");
    expect(orgLink).toHaveClass("min-w-0", "flex-1");

    const mutedParent = orgLink.querySelector("span.font-normal.text-text-muted");
    expect(mutedParent).toHaveTextContent("hello/");
    expect(mutedParent?.nextElementSibling?.tagName).toBe("WBR");

    const boldLeaf = orgLink.querySelector("span.font-semibold");
    expect(boldLeaf).toHaveTextContent("world");

    const roleBadge = orgLink.parentElement?.querySelector("span.shrink-0.self-start");
    expect(roleBadge).toHaveTextContent("owner");
  });

  it("emits bare /{username} links with zero /u/ hrefs across anonymous and authenticated dashboards (#94)", async () => {
    window.history.replaceState(null, "", "/");
    const anonClient = createMockClient({ authenticated: false });
    const { container: anonContainer, unmount } = render(
      <App client={anonClient} initialSession={{ authenticated: false }} />,
    );

    const anonUserLink = await screen.findByRole("link", { name: "Alice Engineer" });
    expect(anonUserLink).toHaveAttribute("href", "/alice");
    for (const a of Array.from(anonContainer.querySelectorAll("a"))) {
      expect(a.getAttribute("href") ?? "").not.toContain("/u/");
    }
    unmount();

    const authClient = createMockClient({ authenticated: true });
    const { container: authContainer } = render(
      <App
        client={authClient}
        initialSession={{ authenticated: true, user_id: "u_alice", username: "alice", role: "owner" }}
      />,
    );

    expect(await screen.findByText(/Good (morning|afternoon|evening), alice/)).toBeInTheDocument();
    const links = Array.from(authContainer.querySelectorAll("a")).map(
      (a) => a.getAttribute("href") ?? "",
    );
    expect(links).toContain("/alice");
    for (const href of links) {
      expect(href).not.toContain("/u/");
    }
  });

  it("renders repo-style PR rows with status icon, badges, author avatar, relative time, latest-commit checks, activity counts, and no repo filter controls (#185)", async () => {
    window.history.replaceState(null, "", "/");
    const client = createMockClient({ authenticated: true });
    const dashboardData: DashboardResponse = {
      ...AUTH_DASHBOARD,
      pull_requests: [
        {
          ...AUTH_DASHBOARD.pull_requests[0]!,
          id: "pr_priv_42",
          repo_id: "acme/platform/private-core",
          repo_full_name: "acme/platform/private-core",
          owner_slug: "acme/platform",
          repo_name: "private-core",
          number: 42,
          title: "Harden auth middleware",
          description: "Closes #12, Fixes #34",
          author_id: "u_alice",
          author_username: "alice",
          head_commit_oid: "head-sha-42",
          state: "OPEN",
          stack_id: "stack_1",
          stack_position: 2,
          needs_rebase: true,
          comment_count: 5,
          created_at: "2026-11-28T09:00:00Z",
          updated_at: "2026-11-28T11:00:00Z",
        },
        {
          ...PUBLIC_DASHBOARD.pull_requests[0]!,
          id: "pr_pub_7",
          repo_id: "acme/public-sdk",
          repo_full_name: "acme/public-sdk",
          owner_slug: "acme",
          repo_name: "public-sdk",
          number: 7,
          title: "Draft streaming client",
          description: "WIP without closing keywords",
          author_id: "u_bob",
          author_username: "bob",
          head_commit_oid: "head-sha-7",
          state: "DRAFT",
          stack_id: undefined,
          needs_rebase: false,
          comment_count: 0,
          created_at: "2026-11-29T09:00:00Z",
          updated_at: "2026-11-29T10:00:00Z",
        },
      ],
    };
    (client.getDashboard as ReturnType<typeof vi.fn>).mockResolvedValue(dashboardData);

    const makeRun = (overrides: Partial<WorkflowRun>): WorkflowRun => ({
      id: "run-1",
      tenant_id: "default",
      repo_id: "acme/platform/private-core",
      workflow_path: ".stravin/workflows/ci.cue",
      workflow_name: "CI",
      trigger_event: "push",
      ref_name: "refs/heads/feat/stream",
      commit_oid: "head-sha-42",
      tree_oid: "tree-1",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      temporal_workflow_id: "wf-1",
      temporal_run_id: "tr-1",
      actor_id: "u_alice",
      created_at: "2026-11-28T10:00:00Z",
      updated_at: "2026-11-28T10:01:00Z",
      ...overrides,
    });

    const listWorkflowRuns = vi.fn(async (repoId: string): Promise<WorkflowRun[]> => {
      if (repoId === "acme/platform/private-core") {
        return [
          // Older commit failure -- must be excluded from latest-commit check fraction
          makeRun({
            id: "old-fail",
            workflow_name: "CI",
            commit_oid: "older-sha-42",
            conclusion: "FAILURE",
            created_at: "2026-11-28T08:00:00Z",
          }),
          makeRun({
            id: "latest-ci",
            workflow_name: "CI",
            commit_oid: "head-sha-42",
            conclusion: "SUCCESS",
            created_at: "2026-11-28T10:00:00Z",
          }),
          makeRun({
            id: "latest-lint",
            workflow_name: "Lint",
            commit_oid: "head-sha-42",
            conclusion: "SUCCESS",
            created_at: "2026-11-28T10:01:00Z",
          }),
        ];
      }
      return [];
    });
    (client as unknown as { listWorkflowRuns: typeof listWorkflowRuns }).listWorkflowRuns =
      listWorkflowRuns;

    render(
      <App
        client={client}
        initialSession={{ authenticated: true, user_id: "u_alice", username: "alice", role: "owner" }}
      />,
    );

    const row42 = await screen.findByTestId("pr-row-42");
    expect(within(row42).getByLabelText("Open pull request")).toBeInTheDocument();

    const titleLink42 = within(row42).getByRole("link", { name: "Harden auth middleware" });
    expect(titleLink42).toHaveAttribute("href", "/acme/platform/private-core/-/pulls/42");
    expect(within(row42).getByText("Stack #2")).toBeInTheDocument();
    expect(within(row42).getByText("Needs rebase")).toBeInTheDocument();

    // Subtitle metadata: repo full name, #number, author avatar + display username, relative verb
    expect(within(row42).getByText("acme/platform/private-core #42")).toBeInTheDocument();
    expect(within(row42).getByText("alice")).toBeInTheDocument();
    expect(within(row42).getByRole("img", { name: "alice avatar" })).toBeInTheDocument();
    expect(within(row42).getByText(/^opened /)).toBeInTheDocument();

    // Far-right linked issues and comment counts
    expect(within(row42).getByLabelText("2 linked issues")).toHaveTextContent("2");
    expect(within(row42).getByLabelText("5 comments")).toHaveTextContent("5");

    // Latest-commit-only check fraction (2/2, excluding older-sha failure) links to /checks
    const checksLink = await within(row42).findByRole("link", {
      name: "Checks: 2 of 2 passed",
    });
    expect(checksLink).toHaveTextContent("2/2");
    expect(checksLink).toHaveAttribute(
      "href",
      "/acme/platform/private-core/-/pulls/42/checks",
    );

    // Draft row #7: draft icon, drafted verb, zero activity counts, no check fraction
    const row7 = screen.getByTestId("pr-row-7");
    expect(within(row7).getByLabelText("Draft pull request")).toBeInTheDocument();
    expect(within(row7).getByRole("link", { name: "Draft streaming client" })).toHaveAttribute(
      "href",
      "/acme/public-sdk/pulls/7",
    );
    expect(within(row7).getByText(/^drafted /)).toBeInTheDocument();
    expect(within(row7).queryByLabelText(/linked issue/i)).not.toBeInTheDocument();
    expect(within(row7).queryByLabelText(/comment/i)).not.toBeInTheDocument();
    expect(within(row7).queryByRole("link", { name: /Checks:/i })).not.toBeInTheDocument();

    // Confirm NO repo-page filter sidebar / search / state tabs / dropdown toolbar on dashboard
    expect(
      screen.queryByRole("complementary", { name: "Pull request views" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Search pull requests")).not.toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Filter by state" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Filter by author")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Filter by reviews")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Sort pull requests")).not.toBeInTheDocument();

    // Clicking the check fraction navigates directly to the PR /checks URL
    fireEvent.click(checksLink);
    expect(window.location.pathname).toBe("/acme/platform/private-core/-/pulls/42/checks");
  });
});
