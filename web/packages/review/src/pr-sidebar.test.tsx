import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  type PullRequest,
  type RepoAssignableResponse,
  type RepoLabel,
  type SessionUser,
  type StravinApiClient,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import { PRSidebar } from "./PRSidebar";

const BASE_SESSION: SessionUser = {
  authenticated: true,
  tenant_id: "acme",
  user_id: "usr_alice",
  username: "alice",
  email: "alice@acme.dev",
  role: "write",
};

const BASE_PR: PullRequest = {
  id: "pr_267",
  tenant_id: "acme",
  repo_id: "acme/platform",
  number: 42,
  title: "feat(review): sidebar pickers",
  description: "Replace sidebar cards.",
  author_id: "usr_alice",
  author_username: "alice",
  source_branch: "feat/sidebar",
  target_branch: "main",
  head_commit_oid: "aaaa1111bbbb2222cccc3333dddd4444eeee5555",
  base_commit_oid: "0000111122223333444455556666777788889999",
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  reviewers: [],
  assignees: [],
  labels: [],
  created_at: "2026-12-01T10:00:00Z",
  updated_at: "2026-12-01T10:05:00Z",
};

const WRITE_ASSIGNABLE: RepoAssignableResponse = {
  users: [
    {
      id: "usr_alice",
      username: "alice",
      display_name: "Alice Dev",
      avatar_url: "/api/v1/avatars/users/alice",
      role: "write",
    },
    {
      id: "usr_bob",
      username: "bob",
      display_name: "Bob Maintainer",
      avatar_url: "/api/v1/avatars/users/bob",
      role: "maintainer",
    },
  ],
  teams: [
    {
      id: "team_core",
      org_id: "org_acme",
      org_full_path: "acme",
      slug: "core-eng",
      name: "Core Engineering",
      role: "write",
    },
  ],
};

const REPO_LABELS: RepoLabel[] = [
  { name: "accessibility", color: "#ec4899", description: "Barrier affecting people with disabilities" },
  { name: "bug", color: "#d73a4a", description: "Something isn't working" },
  { name: "dependencies", color: "#6e7681", description: "Pull requests that update a dependency file" },
  { name: "documentation", color: "#0075ca", description: "Improvements or additions to documentation" },
  { name: "enhancement", color: "#a2eeef", description: "New feature or request" },
];

function createSidebarMockClient(overrides?: Partial<StravinApiClient>) {
  let currentPR: PullRequest = { ...BASE_PR };
  const updatePullRequest = vi.fn(async (_repoId: string, _prId: string, patch: Record<string, unknown>) => {
    currentPR = {
      ...currentPR,
      ...(patch.reviewers !== undefined ? { reviewers: patch.reviewers as PullRequest["reviewers"] } : {}),
      ...(patch.assignees !== undefined ? { assignees: patch.assignees as PullRequest["assignees"] } : {}),
      ...(patch.labels !== undefined ? { labels: patch.labels as PullRequest["labels"] } : {}),
    };
    return currentPR;
  });

  const client = {
    getPullRequest: vi.fn(async () => ({ pull_request: currentPR, stack_members: [currentPR] })),
    listReviews: vi.fn(async () => []),
    listComments: vi.fn(async () => []),
    getPullRequestDiff: vi.fn(async () => ({
      base_oid: currentPR.base_commit_oid,
      head_oid: currentPR.head_commit_oid,
      files: [],
    })),
    listPullRequestCommits: vi.fn(async () => ({
      ref: currentPR.source_branch,
      total_commits: 0,
      commits: [],
      has_more: false,
    })),
    getCommitSignature: vi.fn(async () => ({
      id: "sig_1",
      tenant_id: "acme",
      repo_id: "acme/platform",
      commit_oid: currentPR.head_commit_oid,
      status: "VERIFIED",
      verified_at: "2026-12-01T10:00:00Z",
    })),
    listRuns: vi.fn(async () => []),
    listRepoRefs: vi.fn(async () => ({ refs: [] })),
    listRepoAssignable: vi.fn(async () => WRITE_ASSIGNABLE),
    listRepoLabels: vi.fn(async () => ({ labels: REPO_LABELS })),
    updatePullRequest,
    blobUrl: vi.fn(() => "/api/v1/blobs/test"),
    ...overrides,
  } as unknown as StravinApiClient;

  return { client, updatePullRequest };
}

function renderPRDetail(client: StravinApiClient, session: SessionUser = BASE_SESSION) {
  return render(
    <AuthProvider client={client} initialSession={session}>
      <PRDetailView repoId="acme/platform" prId="pr_267" onBack={vi.fn()} onSelectPr={vi.fn()} />
    </AuthProvider>,
  );
}

describe("PRSidebar (#267)", () => {
  it("replaces previous right sidebar cards in PRDetailView with Stravin bordered Reviewers, Assignees, and Labels cards", async () => {
    const { client } = createSidebarMockClient();
    renderPRDetail(client);

    await screen.findByText("sidebar pickers");

    // Previous right sidebar cards are removed
    expect(screen.queryByText("Commit Signature")).not.toBeInTheDocument();
    expect(screen.queryByText("Merge Box")).not.toBeInTheDocument();
    expect(screen.queryByText("No reviews submitted yet.")).not.toBeInTheDocument();

    const aside = screen.getByLabelText("Pull request metadata");
    const reviewersCard = within(aside).getByTestId("pr-sidebar-reviewers");
    const assigneesCard = within(aside).getByTestId("pr-sidebar-assignees");
    const labelsCard = within(aside).getByTestId("pr-sidebar-labels");

    // Stravin bordered card styling on all three cards
    for (const card of [reviewersCard, assigneesCard, labelsCard]) {
      expect(card.className).toContain("rounded-lg");
      expect(card.className).toContain("border");
      expect(card.className).toContain("border-border-subtle");
      expect(card.className).toContain("bg-surface");
      expect(card.className).toContain("p-4");
    }

    expect(within(reviewersCard).getByText("No reviewers")).toBeInTheDocument();
    expect(await within(assigneesCard).findByText("assign yourself")).toBeInTheDocument();
    expect(within(labelsCard).getByText("None yet")).toBeInTheDocument();
  });

  it("filters and toggles write-eligible user and team reviewers in the Reviewers popover", async () => {
    const { client, updatePullRequest } = createSidebarMockClient();
    let prState: PullRequest = { ...BASE_PR };
    const { rerender } = render(
      <PRSidebar
        client={client}
        repoId="acme/platform"
        pr={prState}
        session={BASE_SESSION}
        onPullRequestUpdated={(updated) => {
          prState = updated;
          rerender(
            <PRSidebar
              client={client}
              repoId="acme/platform"
              pr={prState}
              session={BASE_SESSION}
              onPullRequestUpdated={vi.fn()}
            />,
          );
        }}
      />,
    );

    await waitFor(() => expect(client.listRepoAssignable).toHaveBeenCalledWith("acme/platform"));

    fireEvent.click(screen.getByRole("button", { name: "Configure reviewers" }));
    const popover = screen.getByTestId("reviewers-popover");
    expect(within(popover).getByText("Request reviewers")).toBeInTheDocument();

    // Only write-eligible users & teams appear (no read-only users)
    expect(within(popover).getByText("bob")).toBeInTheDocument();
    expect(within(popover).getByText("acme/core-eng")).toBeInTheDocument();
    expect(within(popover).queryByText("readonly-user")).not.toBeInTheDocument();

    // Filter by search input
    const search = within(popover).getByPlaceholderText("Type or choose a user or team");
    fireEvent.change(search, { target: { value: "core-eng" } });
    expect(within(popover).queryByText("bob")).not.toBeInTheDocument();
    expect(within(popover).getByText("acme/core-eng")).toBeInTheDocument();

    // Toggle team reviewer
    fireEvent.click(within(popover).getByRole("menuitemcheckbox", { name: /acme\/core-eng/i }));
    await waitFor(() =>
      expect(updatePullRequest).toHaveBeenCalledWith(
        "acme/platform",
        "pr_267",
        expect.objectContaining({
          reviewers: [
            expect.objectContaining({ kind: "team", id: "team_core", slug: "acme/core-eng" }),
          ],
        }),
      ),
    );
  });

  it("supports assign yourself and searchable Assignees popover for write-eligible users only", async () => {
    const { client, updatePullRequest } = createSidebarMockClient();
    let prState: PullRequest = { ...BASE_PR };
    const handleUpdate = (updated: PullRequest) => {
      prState = updated;
      rerender(
        <PRSidebar
          client={client}
          repoId="acme/platform"
          pr={prState}
          session={BASE_SESSION}
          onPullRequestUpdated={handleUpdate}
        />,
      );
    };

    const { rerender } = render(
      <PRSidebar
        client={client}
        repoId="acme/platform"
        pr={prState}
        session={BASE_SESSION}
        onPullRequestUpdated={handleUpdate}
      />,
    );

    await waitFor(() => expect(screen.getByRole("button", { name: "assign yourself" })).toBeInTheDocument());

    // Quick link assigns current user
    fireEvent.click(screen.getByRole("button", { name: "assign yourself" }));
    await waitFor(() =>
      expect(updatePullRequest).toHaveBeenCalledWith(
        "acme/platform",
        "pr_267",
        expect.objectContaining({
          assignees: [expect.objectContaining({ id: "usr_alice", username: "alice" })],
        }),
      ),
    );

    // Open assignees popover and filter to bob
    fireEvent.click(screen.getByRole("button", { name: "Configure assignees" }));
    const popover = screen.getByTestId("assignees-popover");
    expect(
      within(popover).getByText("Assign up to 10 people to this pull request"),
    ).toBeInTheDocument();
    // Teams must NOT appear in Assignees picker
    expect(within(popover).queryByText("acme/core-eng")).not.toBeInTheDocument();

    const filterInput = within(popover).getByPlaceholderText("Filter assignees");
    fireEvent.change(filterInput, { target: { value: "bob" } });
    expect(within(popover).queryByText("alice")).not.toBeInTheDocument();
    fireEvent.click(within(popover).getByRole("menuitemcheckbox", { name: /bob/i }));

    await waitFor(() =>
      expect(updatePullRequest).toHaveBeenLastCalledWith(
        "acme/platform",
        "pr_267",
        expect.objectContaining({
          assignees: [
            expect.objectContaining({ id: "usr_alice", username: "alice" }),
            expect.objectContaining({ id: "usr_bob", username: "bob" }),
          ],
        }),
      ),
    );
  });

  it("hides assign yourself link when current user does not have write access", async () => {
    const { client } = createSidebarMockClient();
    const readOnlySession: SessionUser = {
      ...BASE_SESSION,
      user_id: "usr_reader",
      username: "readonly-user",
      role: "read",
    };

    render(
      <PRSidebar
        client={client}
        repoId="acme/platform"
        pr={BASE_PR}
        session={readOnlySession}
        onPullRequestUpdated={vi.fn()}
      />,
    );

    await waitFor(() => expect(client.listRepoAssignable).toHaveBeenCalled());
    expect(screen.queryByRole("button", { name: "assign yourself" })).not.toBeInTheDocument();
    expect(screen.getByText("No one")).toBeInTheDocument();
  });

  it("filters and toggles labels with Selected labels and Suggestions sections and renders colored pills", async () => {
    const { client, updatePullRequest } = createSidebarMockClient();
    let prState: PullRequest = {
      ...BASE_PR,
      labels: [{ name: "dependencies", color: "#6e7681", description: "Pull requests that update a dependency file" }],
    };

    const handleUpdate = (updated: PullRequest) => {
      prState = updated;
      rerender(
        <PRSidebar
          client={client}
          repoId="acme/platform"
          pr={prState}
          session={BASE_SESSION}
          onPullRequestUpdated={handleUpdate}
        />,
      );
    };

    const { rerender } = render(
      <PRSidebar
        client={client}
        repoId="acme/platform"
        pr={prState}
        session={BASE_SESSION}
        onPullRequestUpdated={handleUpdate}
      />,
    );

    await waitFor(() => expect(client.listRepoLabels).toHaveBeenCalledWith("acme/platform"));
    expect(screen.getByText("dependencies")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Configure labels" }));
    const popover = screen.getByTestId("labels-popover");
    expect(within(popover).getByText("Apply labels to this pull request")).toBeInTheDocument();
    expect(within(popover).getByText("Selected labels")).toBeInTheDocument();
    expect(within(popover).getByText("Suggestions")).toBeInTheDocument();

    const filterInput = within(popover).getByPlaceholderText("Filter labels");
    fireEvent.change(filterInput, { target: { value: "bug" } });
    expect(within(popover).getByText("Something isn't working")).toBeInTheDocument();

    fireEvent.click(within(popover).getByRole("menuitemcheckbox", { name: /bug/i }));
    await waitFor(() =>
      expect(updatePullRequest).toHaveBeenCalledWith(
        "acme/platform",
        "pr_267",
        expect.objectContaining({
          labels: expect.arrayContaining([
            expect.objectContaining({ name: "dependencies" }),
            expect.objectContaining({ name: "bug", color: "#d73a4a" }),
          ]),
        }),
      ),
    );
  });
});
