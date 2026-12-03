import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type PullRequest,
  type WorkflowRun,
} from "@stravin/ui";
import { PullsPage } from "./PullsPage";
import { countLinkedIssues, summarizeLatestCommitChecks } from "./prChecks";

const authedSession = {
  authenticated: true,
  user_id: "usr_alice",
  username: "alice",
  tenant_id: "acme",
};

function makePr(overrides: Partial<PullRequest> = {}): PullRequest {
  return {
    id: "pr-1",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    number: 1,
    title: "feat: upgrade pull requests list",
    description: "Improves layout. Closes #12, Fixes #34.",
    author_id: "usr_alice",
    author_username: "alice",
    source_branch: "feat/pr-list",
    target_branch: "main",
    head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    base_commit_oid: "0000000000000000000000000000000000000000",
    object_format: "sha1",
    state: "OPEN",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    comment_count: 5,
    created_at: "2026-11-28T10:00:00Z",
    updated_at: "2026-11-29T12:00:00Z",
    ...overrides,
  };
}

function makeRun(overrides: Partial<WorkflowRun> = {}): WorkflowRun {
  return {
    id: "run-1",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    workflow_path: ".stravin/workflows/ci.cue",
    workflow_name: "CI",
    trigger_event: "push",
    ref_name: "refs/heads/feat/pr-list",
    commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    tree_oid: "tttttttttttttttttttttttttttttttttttttttt",
    status: "COMPLETED",
    conclusion: "SUCCESS",
    temporal_workflow_id: "wf-1",
    temporal_run_id: "tr-1",
    actor_id: "usr_alice",
    created_at: "2026-11-29T09:00:00Z",
    started_at: "2026-11-29T09:00:05Z",
    completed_at: "2026-11-29T09:01:00Z",
    updated_at: "2026-11-29T09:01:00Z",
    ...overrides,
  };
}

function createPullsListClient(prs: PullRequest[], runs: WorkflowRun[] = []) {
  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();

    if (url.includes("/api/v1/run/runs")) {
      return new Response(JSON.stringify({ runs }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/pulls?") || url.endsWith("/pulls")) {
      return new Response(JSON.stringify({ pull_requests: prs }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/diff")) {
      return new Response(JSON.stringify({ base_oid: "", head_oid: "", files: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/commits")) {
      return new Response(JSON.stringify({ commits: [], total_commits: 0, has_more: false }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/reviews")) {
      return new Response(JSON.stringify({ reviews: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/comments")) {
      return new Response(JSON.stringify({ comments: [] }), {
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
    const matched = prs.find(
      (p) => url.endsWith(`/pulls/${p.id}`) || url.endsWith(`/pulls/${p.number}`),
    );
    if (matched) {
      return new Response(JSON.stringify({ pull_request: matched, stack_members: [matched] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ error: `unexpected ${url}` }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return new StravinApiClient({ baseUrl: "", fetchImpl });
}

describe("summarizeLatestCommitChecks (#179)", () => {
  it("excludes runs from older commit SHAs on the same branch and deduplicates by workflow name", () => {
    const pr = makePr({
      head_commit_oid: "newhead000000000000000000000000000000000",
      source_branch: "feat/pr-list",
    });

    const runs: WorkflowRun[] = [
      // Older commit on same branch (failed) -- MUST BE EXCLUDED
      makeRun({
        id: "old-fail",
        workflow_name: "CI",
        commit_oid: "oldhead000000000000000000000000000000000",
        ref_name: "refs/heads/feat/pr-list",
        status: "COMPLETED",
        conclusion: "FAILURE",
        created_at: "2026-11-29T08:00:00Z",
      }),
      // Older commit separate workflow -- MUST BE EXCLUDED
      makeRun({
        id: "old-e2e",
        workflow_name: "E2E",
        commit_oid: "oldhead000000000000000000000000000000000",
        ref_name: "refs/heads/feat/pr-list",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-29T08:05:00Z",
      }),
      // Earlier attempt on latest commit (failed) -- superseded by newer retry below
      makeRun({
        id: "new-ci-attempt-1",
        workflow_name: "CI",
        commit_oid: "newhead000000000000000000000000000000000",
        status: "COMPLETED",
        conclusion: "FAILURE",
        created_at: "2026-11-29T09:00:00Z",
      }),
      // Latest attempt on latest commit (succeeded)
      makeRun({
        id: "new-ci-attempt-2",
        workflow_name: "CI",
        commit_oid: "newhead000000000000000000000000000000000",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-29T09:10:00Z",
      }),
      // Second workflow on latest commit (succeeded)
      makeRun({
        id: "new-lint",
        workflow_name: "Lint",
        workflow_path: ".stravin/workflows/lint.cue",
        commit_oid: "newhead000000000000000000000000000000000",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-29T09:08:00Z",
      }),
    ];

    const summary = summarizeLatestCommitChecks(runs, pr);
    expect(summary).toEqual({
      passed: 2,
      total: 2,
      failed: 0,
      pending: 0,
      state: "success",
    });
  });

  it("reports failure when any latest-commit workflow failed and pending when running", () => {
    const pr = makePr({ head_commit_oid: "head111" });
    expect(
      summarizeLatestCommitChecks(
        [
          makeRun({ id: "r1", workflow_name: "CI", commit_oid: "head111", conclusion: "SUCCESS" }),
          makeRun({ id: "r2", workflow_name: "Lint", commit_oid: "head111", conclusion: "FAILURE" }),
        ],
        pr,
      ),
    ).toEqual({ passed: 1, total: 2, failed: 1, pending: 0, state: "failure" });

    expect(
      summarizeLatestCommitChecks(
        [
          makeRun({ id: "r1", workflow_name: "CI", commit_oid: "head111", conclusion: "SUCCESS" }),
          makeRun({
            id: "r2",
            workflow_name: "Lint",
            commit_oid: "head111",
            status: "IN_PROGRESS",
            conclusion: "",
          }),
        ],
        pr,
      ),
    ).toEqual({ passed: 1, total: 2, failed: 0, pending: 1, state: "pending" });
  });

  it("returns null when no runs match the latest head commit", () => {
    const pr = makePr({ head_commit_oid: "head999" });
    const runs = [makeRun({ commit_oid: "other111", ref_name: "refs/heads/feat/pr-list" })];
    expect(summarizeLatestCommitChecks(runs, pr)).toBeNull();
  });
});

describe("countLinkedIssues (#179)", () => {
  it("counts unique Closes/Fixes/Resolves issue references case-insensitively", () => {
    expect(countLinkedIssues("Closes #12, Fixes #34")).toBe(2);
    expect(countLinkedIssues("closes #12 and FIXES #12 and Resolves: #179")).toBe(2);
    expect(countLinkedIssues("Mentions #12 without closing keyword")).toBe(0);
    expect(countLinkedIssues("")).toBe(0);
  });
});

describe("PullsPage layout upgrade (#179)", () => {
  const samplePrs: PullRequest[] = [
    makePr({
      id: "pr-1",
      number: 10,
      title: "feat: open PR by alice",
      description: "Closes #12, Fixes #34",
      author_id: "usr_alice",
      author_username: "alice",
      state: "OPEN",
      head_commit_oid: "head-open-10",
      comment_count: 5,
      created_at: "2026-11-28T10:00:00Z",
      updated_at: "2026-11-29T12:00:00Z",
    }),
    makePr({
      id: "pr-2",
      number: 11,
      title: "wip: draft PR by bob",
      description: "Draft work mentioning @alice",
      author_id: "usr_bob",
      author_username: "bob",
      state: "DRAFT",
      head_commit_oid: "head-draft-11",
      comment_count: 0,
      created_at: "2026-11-29T08:00:00Z",
      updated_at: "2026-11-29T09:00:00Z",
    }),
    makePr({
      id: "pr-3",
      number: 9,
      title: "feat: open PR needing review",
      description: "Resolves #179",
      author_id: "usr_carol",
      author_username: "carol",
      state: "OPEN",
      head_commit_oid: "head-open-9",
      comment_count: 2,
      created_at: "2026-11-27T08:00:00Z",
      updated_at: "2026-11-29T15:00:00Z",
    }),
    makePr({
      id: "pr-4",
      number: 8,
      title: "fix: merged PR by alice",
      description: "Merged fix",
      author_id: "usr_alice",
      author_username: "alice",
      state: "MERGED",
      head_commit_oid: "head-merged-8",
      comment_count: 1,
      created_at: "2026-11-25T08:00:00Z",
      updated_at: "2026-11-26T08:00:00Z",
    }),
    makePr({
      id: "pr-5",
      number: 7,
      title: "chore: closed PR by bob",
      description: "Abandoned",
      author_id: "usr_bob",
      author_username: "bob",
      state: "CLOSED",
      head_commit_oid: "head-closed-7",
      comment_count: 0,
      created_at: "2026-11-24T08:00:00Z",
      updated_at: "2026-11-24T12:00:00Z",
    }),
  ];

  const sampleRuns: WorkflowRun[] = [
    // Older commit failure on pr-10 -- must NOT appear in fraction
    makeRun({
      id: "run-old-fail",
      workflow_name: "CI",
      ref_name: "refs/heads/feat/pr-list",
      commit_oid: "older-sha-for-pr-10",
      status: "COMPLETED",
      conclusion: "FAILURE",
      created_at: "2026-11-29T07:00:00Z",
    }),
    // Latest commit runs for pr-10 (2/2 passing)
    makeRun({
      id: "run-10-ci",
      workflow_name: "CI",
      commit_oid: "head-open-10",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      created_at: "2026-11-29T10:00:00Z",
    }),
    makeRun({
      id: "run-10-lint",
      workflow_name: "Lint",
      commit_oid: "head-open-10",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      created_at: "2026-11-29T10:01:00Z",
    }),
    // Latest commit runs for pr-9 (1/2 failed)
    makeRun({
      id: "run-9-ci",
      workflow_name: "CI",
      commit_oid: "head-open-9",
      status: "COMPLETED",
      conclusion: "SUCCESS",
    }),
    makeRun({
      id: "run-9-sec",
      workflow_name: "Security",
      commit_oid: "head-open-9",
      status: "COMPLETED",
      conclusion: "FAILURE",
    }),
  ];

  it("renders two-column layout with sidebar filters, state count tabs, custom SelectMenus, and zero native <select>", async () => {
    const client = createPullsListClient(samplePrs, sampleRuns);
    const { container } = render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    expect(await screen.findByText("open PR by alice")).toBeInTheDocument();

    // Zero native <select> elements
    expect(container.querySelectorAll("select")).toHaveLength(0);

    // Sidebar views exist
    const sidebar = screen.getByRole("complementary", { name: "Pull request views" });
    expect(within(sidebar).getByRole("button", { name: /Pull requests/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Authored by me/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Involves me/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Review requests/i })).toBeInTheDocument();

    // State filter tabs show live counts: Open (3: 2 OPEN + 1 DRAFT), Closed (1), Merged (1)
    const stateGroup = screen.getByRole("group", { name: "Filter by state" });
    expect(within(stateGroup).getByRole("button", { name: /Open\s*3/i })).toBeInTheDocument();
    expect(within(stateGroup).getByRole("button", { name: /Closed\s*1/i })).toBeInTheDocument();
    expect(within(stateGroup).getByRole("button", { name: /Merged\s*1/i })).toBeInTheDocument();

    // Click "Authored by me" -> shows only alice's open PR
    fireEvent.click(within(sidebar).getByRole("button", { name: /Authored by me/i }));
    expect(screen.getByRole("heading", { name: "Authored by me" })).toBeInTheDocument();
    expect(screen.getByText("open PR by alice")).toBeInTheDocument();
    expect(screen.queryByText("open PR needing review")).not.toBeInTheDocument();
    expect(screen.queryByText("wip: draft PR by bob")).not.toBeInTheDocument();

    // Click "Review requests" -> shows open PR authored by someone else (carol)
    fireEvent.click(within(sidebar).getByRole("button", { name: /Review requests/i }));
    expect(screen.getByRole("heading", { name: "Review requests" })).toBeInTheDocument();
    expect(screen.getByText("open PR needing review")).toBeInTheDocument();
    expect(screen.queryByText("open PR by alice")).not.toBeInTheDocument();

    // Back to "Pull requests" and switch to "All" state to verify all 4 status icons
    fireEvent.click(within(sidebar).getByRole("button", { name: /Pull requests/i }));
    fireEvent.click(within(stateGroup).getByRole("button", { name: /All\s*5/i }));

    expect(screen.getAllByLabelText("Open pull request")).toHaveLength(2);
    expect(screen.getByLabelText("Draft pull request")).toBeInTheDocument();
    expect(screen.getByLabelText("Merged pull request")).toBeInTheDocument();
    expect(screen.getByLabelText("Closed pull request")).toBeInTheDocument();
  });

  it("displays latest-commit check fractions, linked issues & comment counts, and opens Checks tab on fraction click", async () => {
    const client = createPullsListClient(samplePrs, sampleRuns);
    const onSelectPr = vi.fn();
    const onSelectPrTab = vi.fn();

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage
          repoId="acme/widgets"
          onSelectPr={onSelectPr}
          onSelectPrTab={onSelectPrTab}
        />
      </AuthProvider>,
    );

    expect(await screen.findByText("open PR by alice")).toBeInTheDocument();

    const row10 = screen.getByTestId("pr-row-10");
    // Latest-commit-only checks: 2/2 (older commit failure excluded)
    const checksBtn10 = within(row10).getByRole("button", { name: "Checks: 2 of 2 passed" });
    expect(checksBtn10).toHaveTextContent("2/2");

    // Linked issues (Closes #12, Fixes #34 -> 2) and comments (5)
    expect(within(row10).getByLabelText("2 linked issues")).toHaveTextContent("2");
    expect(within(row10).getByLabelText("5 comments")).toHaveTextContent("5");

    // Row 11 (draft, 0 linked issues, 0 comments, no runs) shows neither activity icon nor check fraction
    const row11 = screen.getByTestId("pr-row-11");
    expect(within(row11).queryByLabelText(/linked issue/i)).not.toBeInTheDocument();
    expect(within(row11).queryByLabelText(/comment/i)).not.toBeInTheDocument();
    expect(within(row11).queryByRole("button", { name: /Checks:/i })).not.toBeInTheDocument();

    // Row 9 shows 1/2 failing check fraction
    const row9 = screen.getByTestId("pr-row-9");
    expect(within(row9).getByRole("button", { name: "Checks: 1 of 2 passed" })).toHaveTextContent("1/2");

    // Clicking check fraction navigates to PR Checks tab
    fireEvent.click(checksBtn10);
    expect(onSelectPrTab).toHaveBeenCalledWith("checks");
    expect(onSelectPr).toHaveBeenCalledWith("10");

    await waitFor(() => {
      expect(screen.getByRole("tab", { name: /^Checks/i })).toHaveAttribute("aria-selected", "true");
    });
  });

  it("filters by Author and sorts via custom SelectMenu dropdowns", async () => {
    const client = createPullsListClient(samplePrs, sampleRuns);
    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    expect(await screen.findByText("open PR by alice")).toBeInTheDocument();

    // Default sort is Updated (pr-9 updated at 15:00, pr-10 at 12:00, pr-11 at 09:00)
    const getRowTitles = () =>
      screen.getAllByTestId(/^pr-row-/).map((el) => el.getAttribute("data-testid"));
    expect(getRowTitles()).toEqual(["pr-row-9", "pr-row-10", "pr-row-11"]);

    // Switch Sort to Oldest
    fireEvent.click(screen.getByRole("button", { name: /Sort pull requests/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: /Oldest/i }));
    expect(getRowTitles()).toEqual(["pr-row-9", "pr-row-10", "pr-row-11"]);

    // Switch Sort to Newest (created_at desc: pr-11 Nov 29, pr-10 Nov 28, pr-9 Nov 27)
    fireEvent.click(screen.getByRole("button", { name: /Sort pull requests/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: /Newest/i }));
    expect(getRowTitles()).toEqual(["pr-row-11", "pr-row-10", "pr-row-9"]);

    // Filter Author to alice
    fireEvent.click(screen.getByRole("button", { name: /Filter by author/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: /^alice$/i }));
    expect(getRowTitles()).toEqual(["pr-row-10"]);
  });

  it("renders conventional PR titles with type pill, scope, and description while preserving non-conventional titles (#188)", async () => {
    const prs: PullRequest[] = [
      {
        ...samplePrs[0]!,
        id: "pr-cc-1",
        number: 201,
        title: "fix(code,web): viewport-height scrollable and resizable file viewer tree",
      },
      {
        ...samplePrs[2]!,
        id: "pr-plain-1",
        number: 202,
        title: "Update onboarding documentation",
      },
    ];
    const client = createPullsListClient(prs, []);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    const ccRow = await screen.findByTestId("pr-row-201");
    expect(within(ccRow).getByTestId("conventional-type-pill")).toHaveTextContent("Fix");
    expect(within(ccRow).getByTestId("conventional-scope")).toHaveTextContent("code,web:");
    expect(within(ccRow).getByTestId("conventional-description")).toHaveTextContent(
      "viewport-height scrollable and resizable file viewer tree",
    );

    const plainRow = screen.getByTestId("pr-row-202");
    expect(within(plainRow).getByText("Update onboarding documentation")).toBeInTheDocument();
    expect(within(plainRow).queryByTestId("conventional-type-pill")).not.toBeInTheDocument();
  });

  it("renders New pull request button with unified h-8 toolbar height (#219)", async () => {
    const client = createPullsListClient([makePr()], []);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    const newPrBtn = await screen.findByRole("button", { name: "New pull request" });
    expect(newPrBtn).toHaveClass("h-8", "box-border", "inline-flex", "items-center", "border");
  });

  it("sorts pull requests alphabetically by Title (A-Z) and Title (Z-A) (#223)", async () => {
    const prs: PullRequest[] = [
      makePr({ id: "pr-z", number: 1, title: "Zebra migration", updated_at: "2026-11-29T12:00:00Z" }),
      makePr({ id: "pr-a", number: 2, title: "alpha cleanup", updated_at: "2026-11-29T11:00:00Z" }),
      makePr({ id: "pr-m", number: 3, title: "Middle feature", updated_at: "2026-11-29T10:00:00Z" }),
    ];
    const client = createPullsListClient(prs, []);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    await screen.findByTestId("pr-row-1");
    const getRowIds = () =>
      screen
        .getAllByTestId(/^pr-row-/)
        .map((el) => el.getAttribute("data-testid"));

    // Sort by Title (A-Z)
    fireEvent.click(screen.getByRole("button", { name: /Sort pull requests/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Title (A-Z)" }));
    expect(getRowIds()).toEqual(["pr-row-2", "pr-row-3", "pr-row-1"]);

    // Sort by Title (Z-A)
    fireEvent.click(screen.getByRole("button", { name: /Sort pull requests/i }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Title (Z-A)" }));
    expect(getRowIds()).toEqual(["pr-row-1", "pr-row-3", "pr-row-2"]);
  });

  it("renders PR label pills, filters with multi-select OR semantics, and toggles via pill click (#311)", async () => {
    const onSelectPr = vi.fn();
    const prs: PullRequest[] = [
      makePr({
        id: "pr-bug",
        number: 10,
        title: "fix: null pointer",
        labels: [{ name: "bug", color: "#d73a4a", description: "Something isn't working" }],
      }),
      makePr({
        id: "pr-docs",
        number: 11,
        title: "docs: update README",
        labels: [{ name: "documentation", color: "#0075ca" }],
      }),
      makePr({
        id: "pr-none",
        number: 12,
        title: "chore: cleanup",
        labels: [],
      }),
    ];
    const client = createPullsListClient(prs, []);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" onSelectPr={onSelectPr} />
      </AuthProvider>,
    );

    const bugRow = await screen.findByTestId("pr-row-10");
    const docsRow = screen.getByTestId("pr-row-11");
    expect(within(bugRow).getByRole("button", { name: "bug" })).toBeInTheDocument();
    expect(within(docsRow).getByRole("button", { name: "documentation" })).toBeInTheDocument();

    const getRowIds = () =>
      screen.getAllByTestId(/^pr-row-/).map((el) => el.getAttribute("data-testid"));
    expect(getRowIds()).toEqual(["pr-row-12", "pr-row-11", "pr-row-10"]);

    // Select 1 label from Labels dropdown -> only PR #10 matches
    const labelsTrigger = screen.getByRole("button", { name: /Filter by labels/i });
    fireEvent.click(labelsTrigger);
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "bug" }));
    expect(labelsTrigger).toHaveTextContent("Labels:bug");
    expect(getRowIds()).toEqual(["pr-row-10"]);

    // Select 2nd label -> OR semantics shows PR #10 AND PR #11, hides PR #12
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "documentation" }));
    expect(labelsTrigger).toHaveTextContent("Labels:2 selected");
    expect(getRowIds()).toEqual(["pr-row-11", "pr-row-10"]);

    // Clear via Clear filters button resets label filter
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(labelsTrigger).toHaveTextContent("Labels:All");
    expect(getRowIds()).toEqual(["pr-row-12", "pr-row-11", "pr-row-10"]);

    // Clicking a label pill on a PR row toggles that label filter without opening the PR
    fireEvent.click(within(screen.getByTestId("pr-row-10")).getByRole("button", { name: "bug" }));
    expect(onSelectPr).not.toHaveBeenCalled();
    expect(labelsTrigger).toHaveTextContent("Labels:bug");
    expect(getRowIds()).toEqual(["pr-row-10"]);

    // Clicking the active label pill again removes the filter
    fireEvent.click(within(screen.getByTestId("pr-row-10")).getByRole("button", { name: "bug" }));
    expect(labelsTrigger).toHaveTextContent("Labels:All");
    expect(getRowIds()).toEqual(["pr-row-12", "pr-row-11", "pr-row-10"]);
  });

  it("renders PR labels on a dedicated row below title and metadata with generous spacing (#320)", async () => {
    const prs: PullRequest[] = [
      makePr({
        id: "pr-labeled",
        number: 20,
        title: "feat: dedicated labels line",
        labels: [
          { name: "bug", color: "#d73a4a" },
          { name: "documentation", color: "#0075ca" },
        ],
      }),
      makePr({
        id: "pr-unlabeled",
        number: 21,
        title: "chore: no labels",
        labels: [],
      }),
    ];
    const client = createPullsListClient(prs, []);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    const labeledRow = await screen.findByTestId("pr-row-20");
    const titleRow = within(labeledRow).getByTestId("pr-title-row");
    const metaRow = within(labeledRow).getByTestId("pr-meta-row");
    const labelsRow = within(labeledRow).getByTestId("pr-labels-row");

    // Labels are not inline inside the title container
    expect(within(titleRow).queryByRole("button", { name: "bug" })).not.toBeInTheDocument();
    expect(within(titleRow).queryByRole("button", { name: "documentation" })).not.toBeInTheDocument();

    // Labels render inside their dedicated row below title and metadata
    expect(within(labelsRow).getByRole("button", { name: "bug" })).toBeInTheDocument();
    expect(within(labelsRow).getByRole("button", { name: "documentation" })).toBeInTheDocument();
    expect(titleRow.compareDocumentPosition(metaRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(metaRow.compareDocumentPosition(labelsRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Generous vertical and horizontal spacing classes
    expect(metaRow).toHaveClass("mt-1.5");
    expect(labelsRow).toHaveClass("mt-2", "flex", "flex-wrap", "items-center", "gap-2");

    // Unlabeled PR omits the dedicated labels row
    const unlabeledRow = screen.getByTestId("pr-row-21");
    expect(within(unlabeledRow).queryByTestId("pr-labels-row")).not.toBeInTheDocument();
  });

  it("renders a sidebar filter icon for every left-column Pull request view (#340)", async () => {
    const client = createPullsListClient(samplePrs, []);

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="acme/widgets" />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("pr-row-10")).toBeInTheDocument();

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

    const allBtn = within(sidebar).getByRole("button", { name: /Pull requests/i });
    const reviewBtn = within(sidebar).getByRole("button", { name: /Review requests/i });
    expect(allBtn).toHaveAttribute("aria-current", "page");
    expect(allBtn).toHaveClass("text-text-primary");
    expect(reviewBtn).not.toHaveAttribute("aria-current");
    expect(reviewBtn).toHaveClass("text-text-muted");

    fireEvent.click(reviewBtn);
    expect(reviewBtn).toHaveAttribute("aria-current", "page");
    expect(reviewBtn).toHaveClass("text-text-primary");
    expect(allBtn).toHaveClass("text-text-muted");
  });
});
