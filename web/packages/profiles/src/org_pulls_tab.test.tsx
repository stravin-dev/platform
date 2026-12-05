import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  AuthProvider,
  type OrganizationView,
  type RecentPullRequest,
  type SessionUser,
  type StravinApiClient,
} from "@stravin/ui";
import { OrgProfilePage } from "./OrgProfilePage";

afterEach(() => {
  cleanup();
});

const SESSION: SessionUser = {
  authenticated: true,
  tenant_id: "default",
  user_id: "usr_alice",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

const ROOT_ORG: OrganizationView = {
  id: "org_acme",
  tenant_id: "default",
  depth: 0,
  full_path: "acme",
  ancestor_ids: [],
  slug: "acme",
  display_name: "Acme Corp",
  description: "Root organization",
  verified_domain: "acme.dev",
  domain_verified: true,
  location: "Seattle",
  website_url: "https://acme.dev",
  avatar_url: "",
  pinned_repo_ids: [],
  is_personal: false,
  member_count: 2,
  team_count: 1,
  created_at: "2026-11-01T00:00:00Z",
  updated_at: "2026-11-27T00:00:00Z",
};

function makeOrgPr(overrides: Partial<RecentPullRequest> = {}): RecentPullRequest {
  return {
    id: "pr-1",
    tenant_id: "default",
    repo_id: "acme/docs",
    repo_full_name: "acme/docs",
    owner_slug: "acme",
    repo_name: "docs",
    number: 1,
    title: "feat(docs): publish quickstart",
    description: "Quickstart guide. Closes #10.",
    author_id: "usr_alice",
    author_username: "alice",
    source_branch: "feat/quickstart",
    target_branch: "main",
    head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    base_commit_oid: "0000000000000000000000000000000000000000",
    object_format: "sha1",
    state: "OPEN",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    comment_count: 2,
    created_at: "2026-11-28T10:00:00Z",
    updated_at: "2026-11-29T10:00:00Z",
    ...overrides,
  };
}

const SAMPLE_ORG_PRS: RecentPullRequest[] = [
  makeOrgPr({
    id: "pr-root-1",
    number: 11,
    owner_slug: "acme",
    repo_name: "docs",
    repo_full_name: "acme/docs",
    repo_id: "acme/docs",
    title: "Zebra docs update",
    author_id: "usr_alice",
    author_username: "alice",
    state: "OPEN",
    comment_count: 1,
    updated_at: "2026-11-29T12:00:00Z",
  }),
  makeOrgPr({
    id: "pr-child-1",
    number: 22,
    owner_slug: "acme/eng",
    repo_name: "api",
    repo_full_name: "acme/eng/api",
    repo_id: "acme/eng/api",
    title: "Alpha API refactor",
    author_id: "usr_bob",
    author_username: "bob",
    state: "OPEN",
    comment_count: 7,
    updated_at: "2026-11-29T11:00:00Z",
  }),
  makeOrgPr({
    id: "pr-grandchild-1",
    number: 33,
    owner_slug: "acme/eng/core",
    repo_name: "runtime",
    repo_full_name: "acme/eng/core/runtime",
    repo_id: "acme/eng/core/runtime",
    title: "Middle runtime fix",
    author_id: "usr_alice",
    author_username: "alice",
    state: "OPEN",
    comment_count: 3,
    updated_at: "2026-11-29T10:00:00Z",
  }),
  makeOrgPr({
    id: "pr-child-merged",
    number: 44,
    owner_slug: "acme/eng",
    repo_name: "cli",
    repo_full_name: "acme/eng/cli",
    repo_id: "acme/eng/cli",
    title: "Merged CLI command",
    author_id: "usr_bob",
    author_username: "bob",
    state: "MERGED",
    comment_count: 0,
    updated_at: "2026-11-29T09:00:00Z",
  }),
];

function makeClient(pulls: RecentPullRequest[]): StravinApiClient {
  return {
    getOrgProfile: vi.fn().mockResolvedValue(ROOT_ORG),
    listOrgRepos: vi.fn().mockResolvedValue([]),
    listOrgPullRequests: vi.fn().mockResolvedValue(pulls),
    listOrgMembers: vi.fn().mockResolvedValue([]),
    listOrgTeams: vi.fn().mockResolvedValue([]),
    listOrgInvitations: vi.fn().mockResolvedValue([]),
    listOrgChildren: vi.fn().mockResolvedValue([]),
    listWorkflowRuns: vi.fn().mockResolvedValue([]),
  } as unknown as StravinApiClient;
}

describe("Organization Pull Requests tab (#223)", () => {
  it("omits duplicate in-page header and tab bar when rendering OrgProfilePage (#287)", async () => {
    const client = makeClient(SAMPLE_ORG_PRS);
    render(
      <AuthProvider client={client} initialSession={SESSION}>
        <OrgProfilePage org="acme" initialTab="pulls" client={client} />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("org-pr-row-11")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
    expect(screen.queryByText("Organization")).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Organization sections" })).toBeNull();
  });

  it("displays recursive sub-org PRs with full org/repo labels, filters by Org & Repo, and sorts by Title", async () => {
    const onNavigate = vi.fn();
    const client = makeClient(SAMPLE_ORG_PRS);
    render(
      <AuthProvider client={client} initialSession={SESSION}>
        <OrgProfilePage org="acme" initialTab="pulls" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    // Wait for recursive open PRs to render with full org/repo labels
    const rootRow = await screen.findByTestId("org-pr-row-11");
    const childRow = screen.getByTestId("org-pr-row-22");
    const grandchildRow = screen.getByTestId("org-pr-row-33");

    expect(within(rootRow).getByText("acme/docs #11")).toBeInTheDocument();
    expect(within(childRow).getByText("acme/eng/api #22")).toBeInTheDocument();
    expect(within(grandchildRow).getByText("acme/eng/core/runtime #33")).toBeInTheDocument();

    const getRowIds = () =>
      screen
        .getAllByTestId(/^org-pr-row-/)
        .map((el) => el.getAttribute("data-testid"));

    // Sort by Title (A-Z)
    fireEvent.click(screen.getByRole("button", { name: /Sort pull requests/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Title (A-Z)" }));
    expect(getRowIds()).toEqual(["org-pr-row-22", "org-pr-row-33", "org-pr-row-11"]);

    // Sort by Title (Z-A)
    fireEvent.click(screen.getByRole("button", { name: /Sort pull requests/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Title (Z-A)" }));
    expect(getRowIds()).toEqual(["org-pr-row-11", "org-pr-row-33", "org-pr-row-22"]);

    // Filter by Organization -> acme/eng
    fireEvent.click(screen.getByRole("button", { name: /Filter by organization/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "acme/eng" }));
    expect(getRowIds()).toEqual(["org-pr-row-22"]);

    // Verify Repository filter options are narrowed to acme/eng repos
    fireEvent.click(screen.getByRole("button", { name: /Filter by repository/i }));
    const repoMenuItems = screen
      .getAllByRole("menuitemradio")
      .map((el) => el.textContent?.trim());
    expect(repoMenuItems).toEqual(["All repositories", "acme/eng/api", "acme/eng/cli"]);

    // Select acme/eng/cli and switch state to All to see merged PR
    fireEvent.click(screen.getByRole("menuitemradio", { name: "acme/eng/cli" }));
    fireEvent.click(screen.getByRole("button", { name: /^All\s*1$/i }));
    expect(getRowIds()).toEqual(["org-pr-row-44"]);

    // Clicking a nested sub-org PR navigates using nested /-/pulls/{number} path
    fireEvent.click(within(screen.getByTestId("org-pr-row-44")).getByRole("link", { name: /Merged CLI command/i }));
    expect(onNavigate).toHaveBeenCalledWith("/acme/eng/cli/-/pulls/44");
  });

  it("matches outer layout, vertical spacing, and heading row height (min-h-8) with RepositoriesListView (#310)", async () => {
    const client = makeClient(SAMPLE_ORG_PRS);
    const { unmount } = render(
      <AuthProvider client={client} initialSession={SESSION}>
        <OrgProfilePage org="acme" initialTab="pulls" client={client} />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("org-pr-row-11")).toBeInTheDocument();
    const pullsLayout = screen.getByTestId("org-pulls-layout");
    const pullsHeaderRow = screen.getByTestId("org-pulls-header-row");
    const pullsMainColumn = pullsHeaderRow.parentElement;

    expect(pullsLayout).toHaveClass("@container", "relative", "w-full", "min-w-0");
    expect(pullsLayout.querySelector(".grid")).toHaveClass(
      "grid",
      "w-full",
      "min-w-0",
      "gap-6",
      "@4xl:grid-cols-[220px_minmax(0,1fr)]",
    );
    expect(pullsMainColumn).toHaveClass("min-w-0", "space-y-4");
    expect(pullsHeaderRow).toHaveClass(
      "flex",
      "min-h-8",
      "flex-wrap",
      "items-center",
      "justify-between",
      "gap-3",
    );

    const pullsLayoutClass = pullsLayout.className;
    const pullsMainClass = pullsMainColumn?.className;
    const pullsHeaderClass = pullsHeaderRow.className;

    unmount();

    render(
      <AuthProvider client={client} initialSession={SESSION}>
        <OrgProfilePage org="acme" initialTab="repositories" client={client} />
      </AuthProvider>,
    );

    const reposSection = await screen.findByRole("region", { name: "Organization repositories" });
    const reposHeaderRow = within(reposSection).getByTestId("repos-header-row");
    const reposMainColumn = reposHeaderRow.parentElement;

    expect(reposSection.className).toBe(pullsLayoutClass);
    expect(reposMainColumn?.className).toBe(pullsMainClass);
    expect(reposHeaderRow.className).toBe(pullsHeaderClass);
  });

  it("renders PR label pills and filters org PRs with multi-select OR semantics (#311)", async () => {
    const labeledPrs: RecentPullRequest[] = [
      makeOrgPr({
        id: "pr-org-bug",
        number: 101,
        owner_slug: "acme",
        repo_name: "docs",
        repo_full_name: "acme/docs",
        repo_id: "acme/docs",
        title: "fix(docs): broken link",
        state: "OPEN",
        labels: [{ name: "bug", color: "#d73a4a" }],
        updated_at: "2026-11-29T12:00:00Z",
      }),
      makeOrgPr({
        id: "pr-org-enh",
        number: 102,
        owner_slug: "acme/eng",
        repo_name: "api",
        repo_full_name: "acme/eng/api",
        repo_id: "acme/eng/api",
        title: "feat(api): add metrics",
        state: "OPEN",
        labels: [{ name: "enhancement", color: "#a2eeef" }],
        updated_at: "2026-11-29T11:00:00Z",
      }),
      makeOrgPr({
        id: "pr-org-unlabeled",
        number: 103,
        owner_slug: "acme/eng/core",
        repo_name: "runtime",
        repo_full_name: "acme/eng/core/runtime",
        repo_id: "acme/eng/core/runtime",
        title: "chore(runtime): tidy deps",
        state: "OPEN",
        labels: [],
        updated_at: "2026-11-29T10:00:00Z",
      }),
    ];

    const client = makeClient(labeledPrs);
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client} initialSession={SESSION}>
        <OrgProfilePage org="acme" initialTab="pulls" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const bugRow = await screen.findByTestId("org-pr-row-101");
    const bugTitleRow = within(bugRow).getByTestId("pr-title-row");
    const bugMetaRow = within(bugRow).getByTestId("pr-meta-row");
    const bugLabelsRow = within(bugRow).getByTestId("pr-labels-row");
    expect(within(bugTitleRow).queryByRole("button", { name: "bug" })).not.toBeInTheDocument();
    expect(within(bugLabelsRow).getByRole("button", { name: "bug" })).toBeInTheDocument();
    expect(
      bugTitleRow.compareDocumentPosition(bugMetaRow) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      bugMetaRow.compareDocumentPosition(bugLabelsRow) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(bugMetaRow).toHaveClass("mt-1.5");
    expect(bugLabelsRow).toHaveClass("mt-2", "flex", "flex-wrap", "items-center", "gap-2");
    expect(
      within(screen.getByTestId("org-pr-row-102")).getByRole("button", { name: "enhancement" }),
    ).toBeInTheDocument();
    expect(
      within(screen.getByTestId("org-pr-row-103")).queryByTestId("pr-labels-row"),
    ).not.toBeInTheDocument();

    const getRowIds = () =>
      screen.getAllByTestId(/^org-pr-row-/).map((el) => el.getAttribute("data-testid"));
    expect(getRowIds()).toEqual(["org-pr-row-101", "org-pr-row-102", "org-pr-row-103"]);

    // Select 1 label -> filters to PR #101
    const labelsTrigger = screen.getByRole("button", { name: /Filter by labels/i });
    fireEvent.click(labelsTrigger);
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "bug" }));
    expect(labelsTrigger).toHaveTextContent("Labels:bug");
    expect(getRowIds()).toEqual(["org-pr-row-101"]);

    // Select 2nd label -> OR semantics shows PR #101 and PR #102, hides PR #103
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "enhancement" }));
    expect(labelsTrigger).toHaveTextContent("Labels:2 selected");
    expect(getRowIds()).toEqual(["org-pr-row-101", "org-pr-row-102"]);

    // Clear filters resets selection
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(labelsTrigger).toHaveTextContent("Labels:All");
    expect(getRowIds()).toEqual(["org-pr-row-101", "org-pr-row-102", "org-pr-row-103"]);

    // Clicking a label pill on an org PR row toggles the filter without navigating
    fireEvent.click(
      within(screen.getByTestId("org-pr-row-102")).getByRole("button", { name: "enhancement" }),
    );
    expect(onNavigate).not.toHaveBeenCalled();
    expect(labelsTrigger).toHaveTextContent("Labels:enhancement");
    expect(getRowIds()).toEqual(["org-pr-row-102"]);
  });

  it("renders a sidebar filter icon for every left-column Pull request view (#340)", async () => {
    const client = makeClient(SAMPLE_ORG_PRS);
    render(
      <AuthProvider client={client} initialSession={SESSION}>
        <OrgProfilePage org="acme" initialTab="pulls" client={client} />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("org-pr-row-11")).toBeInTheDocument();
    await waitFor(() => {
      expect(client.listWorkflowRuns).toHaveBeenCalled();
    });

    const sidebar = screen.getByRole("complementary", { name: "Pull request views" });
    const buttons = within(sidebar).getAllByRole("button");
    expect(buttons).toHaveLength(4);

    for (const button of buttons) {
      const icon = button.querySelector("svg");
      expect(icon).not.toBeNull();
      expect(icon).toHaveAttribute("aria-hidden", "true");
      expect(icon).toHaveClass("h-4", "w-4", "shrink-0");
      expect(icon?.parentElement).toHaveClass("flex", "min-w-0", "items-center", "gap-2");
    }

    // Active vs inactive color styling and click switching remain intact
    const allBtn = within(sidebar).getByRole("button", { name: /Pull requests/i });
    const authoredBtn = within(sidebar).getByRole("button", { name: /Authored by me/i });
    expect(allBtn).toHaveAttribute("aria-current", "page");
    expect(allBtn).toHaveClass("text-text-primary");
    expect(authoredBtn).not.toHaveAttribute("aria-current");
    expect(authoredBtn).toHaveClass("text-text-muted");

    fireEvent.click(authoredBtn);
    expect(authoredBtn).toHaveAttribute("aria-current", "page");
    expect(authoredBtn).toHaveClass("text-text-primary");
    expect(allBtn).toHaveClass("text-text-muted");
  });
});
