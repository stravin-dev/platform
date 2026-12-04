import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type PullRequest,
  type VerifiedCommit,
  type WorkflowRun,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import { PRWorkflowChecksPanel } from "./PRWorkflowChecksPanel";
import { buildRepoActionRunPath, countLinkedIssues } from "./prChecks";

const authedSession = {
  authenticated: true,
  user_id: "user-alice",
  username: "alice",
  tenant_id: "acme",
};

const HEAD_OID = "1111111111111111111111111111111111111111";
const OLDER_OID = "2222222222222222222222222222222222222222";

const basePr: PullRequest = {
  id: "pr-191",
  tenant_id: "acme",
  repo_id: "acme/widgets",
  number: 191,
  title: "feat: upgrade PR Checks tab to Actions-style list",
  description: "Shows Actions-style runs per commit with re-run controls.",
  author_id: "alice",
  source_branch: "feat/pr-checks",
  target_branch: "main",
  head_commit_oid: HEAD_OID,
  base_commit_oid: "0000000000000000000000000000000000000000",
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-11-29T08:00:00Z",
  updated_at: "2026-11-29T10:00:00Z",
};

const baseCommits: VerifiedCommit[] = [
  {
    oid: HEAD_OID,
    short_oid: HEAD_OID.slice(0, 7),
    tree_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    parent_oids: [OLDER_OID],
    subject: "feat(review): add commit selector to checks",
    author_name: "alice",
    author_email: "alice@acme.dev",
    author_time: "2026-11-30T10:00:00Z",
    committer_name: "alice",
    committer_email: "alice@acme.dev",
    committer_time: "2026-11-30T10:00:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
  {
    oid: OLDER_OID,
    short_oid: OLDER_OID.slice(0, 7),
    tree_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    parent_oids: ["0000000000000000000000000000000000000000"],
    subject: "chore: initial checks scaffold",
    author_name: "alice",
    author_email: "alice@acme.dev",
    author_time: "2026-11-29T09:00:00Z",
    committer_name: "alice",
    committer_email: "alice@acme.dev",
    committer_time: "2026-11-29T09:00:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
];

function makeRun(overrides: Partial<WorkflowRun>): WorkflowRun {
  return {
    id: "run-1",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    workflow_path: ".stravin/workflows/ci.cue",
    workflow_name: "CI",
    trigger_event: "push",
    ref_name: "refs/heads/feat/pr-checks",
    commit_oid: HEAD_OID,
    commit_title: "feat(review): add commit selector to checks",
    tree_oid: "tttttttttttttttttttttttttttttttttttttttt",
    status: "COMPLETED",
    conclusion: "SUCCESS",
    temporal_workflow_id: "wf-1",
    temporal_run_id: "tr-1",
    actor_id: "user-alice",
    actor_name: "alice",
    run_number: 1,
    created_at: "2026-11-30T10:05:00Z",
    started_at: "2026-11-30T10:05:05Z",
    completed_at: "2026-11-30T10:06:20Z",
    updated_at: "2026-11-30T10:06:20Z",
    ...overrides,
  };
}

function createPRChecksClient(opts: {
  pr?: PullRequest;
  commits?: VerifiedCommit[];
  runs?: WorkflowRun[];
  failRuns?: boolean;
  onRerun?: (runId: string, body: { failed_only?: boolean }) => WorkflowRun;
}) {
  const pr = opts.pr ?? basePr;
  const commits = opts.commits ?? baseCommits;
  const mutableRuns = [...(opts.runs ?? [])];
  const rerunCalls: Array<{ runId: string; failedOnly: boolean }> = [];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    const method = (init?.method ?? "GET").toUpperCase();

    const rerunMatch = url.match(/\/api\/v1\/run\/runs\/([^/?]+)\/rerun$/);
    if (rerunMatch && method === "POST") {
      const runId = decodeURIComponent(rerunMatch[1]!);
      const parsedBody = init?.body ? (JSON.parse(String(init.body)) as { failed_only?: boolean }) : {};
      const failedOnly = Boolean(parsedBody.failed_only);
      rerunCalls.push({ runId, failedOnly });
      const created = opts.onRerun
        ? opts.onRerun(runId, parsedBody)
        : makeRun({
            id: `rerun-${rerunCalls.length}`,
            run_number: 100 + rerunCalls.length,
            status: "QUEUED",
            conclusion: "",
            created_at: new Date(Date.parse("2026-11-30T12:00:00Z") + rerunCalls.length * 1000).toISOString(),
          });
      mutableRuns.unshift(created);
      return new Response(JSON.stringify({ run: created, jobs: [] }), {
        status: 201,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.includes("/api/v1/run/runs?")) {
      if (opts.failRuns) {
        return new Response(JSON.stringify({ error: "run service unavailable" }), {
          status: 503,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ runs: mutableRuns }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    const runDetailMatch = url.match(/\/api\/v1\/run\/runs\/([^/?]+)$/);
    if (runDetailMatch) {
      const runId = decodeURIComponent(runDetailMatch[1]!);
      const run = mutableRuns.find((r) => r.id === runId);
      return new Response(JSON.stringify({ run, jobs: [] }), {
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
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({
          ref: pr.source_branch,
          total_commits: commits.length,
          commits,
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
    if (url.includes(`/pulls/${pr.id}`) || url.includes(`/pulls/${pr.number}`)) {
      return new Response(JSON.stringify({ pull_request: pr, stack_members: [pr] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ error: `unexpected ${url}` }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
    rerunCalls,
  };
}

describe("PRDetailView Workflow Checks tab (#191)", () => {
  it("defaults to latest commit, shows all re-runs in execution order with date grouping and no Actions filters, and switches commits", async () => {
    const runs: WorkflowRun[] = [
      makeRun({
        id: "run-head-2",
        workflow_name: "CI",
        run_number: 12,
        commit_oid: HEAD_OID,
        commit_title: "feat(review): add commit selector to checks",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-30T11:00:00Z",
        started_at: "2026-11-30T11:00:05Z",
        completed_at: "2026-11-30T11:01:20Z",
      }),
      makeRun({
        id: "run-head-1",
        workflow_name: "CI",
        run_number: 11,
        commit_oid: HEAD_OID,
        commit_title: "feat(review): add commit selector to checks",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-29T18:00:00Z",
        started_at: "2026-11-29T18:00:02Z",
        completed_at: "2026-11-29T18:00:45Z",
      }),
      makeRun({
        id: "run-older-1",
        workflow_name: "Lint",
        workflow_path: ".stravin/workflows/lint.cue",
        run_number: 9,
        commit_oid: OLDER_OID,
        commit_title: "chore: initial checks scaffold",
        status: "COMPLETED",
        conclusion: "FAILURE",
        created_at: "2026-11-29T09:10:00Z",
        started_at: "2026-11-29T09:10:02Z",
        completed_at: "2026-11-29T09:10:30Z",
      }),
      makeRun({
        id: "run-unrelated",
        workflow_name: "Main Deploy",
        ref_name: "refs/heads/main",
        commit_oid: "9999999999999999999999999999999999999999",
        created_at: "2026-11-30T12:00:00Z",
      }),
    ];

    const { client } = createPRChecksClient({ runs });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-191"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checksTab = await screen.findByRole("tab", { name: "Checks (3)" });
    fireEvent.click(checksTab);

    // Latest commit is selected by default; both re-runs for HEAD_OID render in execution order.
    const commitSelect = await screen.findByRole("button", { name: "Select commit" });
    expect(commitSelect).toHaveTextContent("1111111 · feat(review): add commit selector to checks");

    const runItems = screen.getAllByTestId("pr-workflow-run");
    expect(runItems).toHaveLength(2);
    expect(runItems[0]).toHaveTextContent("CI #12");
    expect(runItems[1]).toHaveTextContent("CI #11");
    expect(screen.queryByText("Main Deploy")).not.toBeInTheDocument();
    expect(screen.queryByText("Lint #9")).not.toBeInTheDocument();

    // Two distinct dates -> two date groups.
    expect(screen.getAllByTestId("checks-date-group")).toHaveLength(2);

    // No Actions page filter controls rendered.
    expect(screen.queryByLabelText("Search runs")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Filter by workflow" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Filter by event" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Filter by status" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Filter by branch" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Filter by actor" })).not.toBeInTheDocument();

    // All runs on HEAD_OID succeeded -> re-run controls must be hidden.
    expect(screen.queryByTestId("pr-checks-rerun-controls")).not.toBeInTheDocument();

    // Per-run deep links point to each specific run with PR return context (#194),
    // and each row renders a CommitShaActions pill linking to the PR commit-scoped diff.
    const firstLink = within(runItems[0]!).getByRole("link", {
      name: /add commit selector to checks/i,
    });
    expect(firstLink).toHaveAttribute("href", "/acme/widgets/actions/runs/run-head-2?pr=191");
    const firstShaLink = within(runItems[0]!).getByRole("link", { name: HEAD_OID.slice(0, 7) });
    expect(firstShaLink).toHaveAttribute(
      "href",
      `/acme/widgets/pulls/pr-191/commits/${HEAD_OID}`,
    );
    expect(
      within(runItems[0]!).getByRole("button", { name: "Copy full commit SHA" }),
    ).toBeInTheDocument();
    expect(
      within(runItems[0]!).queryByRole("link", { name: "Browse repository at this commit" }),
    ).not.toBeInTheDocument();

    const secondLink = within(runItems[1]!).getByRole("link", {
      name: /add commit selector to checks/i,
    });
    expect(secondLink).toHaveAttribute("href", "/acme/widgets/actions/runs/run-head-1?pr=191");

    // Switch to the earlier commit via SelectMenu.
    fireEvent.click(commitSelect);
    const olderOption = await screen.findByRole("menuitemradio", {
      name: /2222222 · chore: initial checks scaffold/i,
    });
    fireEvent.click(olderOption);

    const olderItems = screen.getAllByTestId("pr-workflow-run");
    expect(olderItems).toHaveLength(1);
    expect(olderItems[0]).toHaveTextContent("Lint #9");
    expect(
      within(olderItems[0]!).getByRole("link", { name: /initial checks scaffold/i }),
    ).toHaveAttribute("href", "/acme/widgets/actions/runs/run-older-1?pr=191");
    expect(
      within(olderItems[0]!).getByRole("link", { name: OLDER_OID.slice(0, 7) }),
    ).toHaveAttribute("href", `/acme/widgets/pulls/pr-191/commits/${OLDER_OID}`);

    // Earlier commit has a failed run -> re-run controls appear.
    expect(screen.getByTestId("pr-checks-rerun-controls")).toBeInTheDocument();
  });

  it("triggers Re-run failed jobs and Re-run all jobs and refreshes the list immediately", async () => {
    const runs: WorkflowRun[] = [
      makeRun({
        id: "run-ci-pass",
        workflow_name: "CI",
        run_number: 5,
        commit_oid: HEAD_OID,
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-30T10:10:00Z",
      }),
      makeRun({
        id: "run-lint-fail-2",
        workflow_name: "Lint",
        workflow_path: ".stravin/workflows/lint.cue",
        run_number: 4,
        commit_oid: HEAD_OID,
        status: "COMPLETED",
        conclusion: "FAILURE",
        created_at: "2026-11-30T10:08:00Z",
      }),
      makeRun({
        id: "run-lint-fail-1",
        workflow_name: "Lint",
        workflow_path: ".stravin/workflows/lint.cue",
        run_number: 3,
        commit_oid: HEAD_OID,
        status: "COMPLETED",
        conclusion: "FAILURE",
        created_at: "2026-11-30T10:05:00Z",
      }),
    ];

    const { client, rerunCalls } = createPRChecksClient({
      runs,
      onRerun: (runId, body) =>
        makeRun({
          id: `rerun-${runId}-${body.failed_only ? "failed" : "all"}`,
          workflow_name: runId.includes("lint") ? "Lint" : "CI",
          run_number: runId.includes("lint") ? 6 : 7,
          commit_oid: HEAD_OID,
          status: "QUEUED",
          conclusion: "",
          created_at: "2026-11-30T11:30:00Z",
        }),
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-191"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checksTab = await screen.findByRole("tab", { name: "Checks (3)" });
    fireEvent.click(checksTab);

    const rerunFailedBtn = await screen.findByRole("button", { name: "Re-run failed jobs" });
    fireEvent.click(rerunFailedBtn);

    await waitFor(() => {
      expect(rerunCalls).toEqual([{ runId: "run-lint-fail-2", failedOnly: true }]);
    });

    // List refreshes and shows the new queued execution alongside prior runs (now 4 runs).
    await waitFor(() => {
      expect(screen.getAllByTestId("pr-workflow-run")).toHaveLength(4);
    });
    expect(screen.getAllByTestId("pr-workflow-run")[0]).toHaveTextContent("Lint #6");

    // Now click Re-run all jobs -> triggers latest run of each workflow (Lint + CI) with failedOnly: false.
    rerunCalls.length = 0;
    const rerunAllBtn = screen.getByRole("button", { name: "Re-run all jobs" });
    fireEvent.click(rerunAllBtn);

    await waitFor(() => {
      expect(rerunCalls).toHaveLength(2);
      expect(rerunCalls.every((c) => c.failedOnly === false)).toBe(true);
    });
  });

  it("hides re-run controls when runs are pending or empty, and shows empty state cleanly", async () => {
    const { client } = createPRChecksClient({ runs: [] });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-191"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checksTab = await screen.findByRole("tab", { name: "Checks" });
    fireEvent.click(checksTab);

    expect(await screen.findByText(/No workflow runs for this commit/i)).toBeInTheDocument();
    expect(screen.queryByTestId("pr-checks-rerun-controls")).not.toBeInTheDocument();
    expect(screen.queryByText("Readiness & Policy Checks")).not.toBeInTheDocument();
  });

  it("degrades gracefully when listWorkflowRuns fails or is absent on a mock client", async () => {
    const { client: failingClient } = createPRChecksClient({ failRuns: true });

    const { unmount } = render(
      <AuthProvider client={failingClient} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-191"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(
      await screen.findByText("upgrade PR Checks tab to Actions-style list"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Checks" }));
    expect(await screen.findByText(/No workflow runs for this commit/i)).toBeInTheDocument();
    expect(screen.queryByText("Readiness & Policy Checks")).not.toBeInTheDocument();
    unmount();

    const minimalClient = {
      getPullRequest: vi.fn().mockResolvedValue({ pull_request: basePr, stack_members: [basePr] }),
      getPullRequestDiff: vi.fn().mockResolvedValue({ base_oid: "", head_oid: "", files: [] }),
      listReviews: vi.fn().mockResolvedValue([]),
      listComments: vi.fn().mockResolvedValue([]),
      getCommitSignature: vi.fn().mockResolvedValue({ status: "VERIFIED" }),
    } as unknown as StravinApiClient;

    render(
      <AuthProvider client={minimalClient} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-191"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(
      await screen.findByText("upgrade PR Checks tab to Actions-style list"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Checks" }));
    expect(await screen.findByText(/No workflow runs for this commit/i)).toBeInTheDocument();
    expect(screen.queryByText("Readiness & Policy Checks")).not.toBeInTheDocument();
  });
});

describe("buildRepoActionRunPath (#172)", () => {
  it("builds top-level and nested-org Action run detail paths", () => {
    expect(buildRepoActionRunPath("hello/bar", "run_123")).toBe(
      "/hello/bar/actions/runs/run_123",
    );
    expect(buildRepoActionRunPath("hello/world/bar", "run_123")).toBe(
      "/hello/world/bar/-/actions/runs/run_123",
    );
  });

  it("trims and URI-encodes runId and falls back to actions path when empty", () => {
    expect(buildRepoActionRunPath("hello/bar", "  run/123 456  ")).toBe(
      "/hello/bar/actions/runs/run%2F123%20456",
    );
    expect(buildRepoActionRunPath("hello/bar", "")).toBe("/hello/bar/actions");
    expect(buildRepoActionRunPath("hello/world/bar", "   ")).toBe(
      "/hello/world/bar/-/actions",
    );
  });
  it("appends ?pr=<number> when a valid positive PR number is provided (#194)", () => {
    expect(buildRepoActionRunPath("hello/bar", "run_123", 42)).toBe(
      "/hello/bar/actions/runs/run_123?pr=42",
    );
    expect(buildRepoActionRunPath("hello/world/bar", "run_123", 42)).toBe(
      "/hello/world/bar/-/actions/runs/run_123?pr=42",
    );
    expect(buildRepoActionRunPath("hello/bar", "run_123", 0)).toBe(
      "/hello/bar/actions/runs/run_123",
    );
    expect(buildRepoActionRunPath("hello/bar", "run_123", -5)).toBe(
      "/hello/bar/actions/runs/run_123",
    );
    expect(buildRepoActionRunPath("hello/bar", "run_123", 1.5)).toBe(
      "/hello/bar/actions/runs/run_123",
    );
    expect(buildRepoActionRunPath("hello/bar", "", 42)).toBe("/hello/bar/actions");
  });
});

describe("PRWorkflowChecksPanel per-run deep links (#172, #191)", () => {
  it("links run title to /hello/bar/actions/runs/run_123 while keeping header link on /hello/bar/actions", () => {
    render(
      <PRWorkflowChecksPanel
        repoId="hello/bar"
        runs={[
          makeRun({
            id: "run_123",
            repo_id: "hello/bar",
            workflow_name: "CI",
            commit_title: "",
          }),
        ]}
      />,
    );

    expect(screen.getByRole("link", { name: /View Actions/i })).toHaveAttribute(
      "href",
      "/hello/bar/actions",
    );
    const runItem = screen.getByTestId("pr-workflow-run");
    expect(within(runItem).getByRole("link", { name: "CI" })).toHaveAttribute(
      "href",
      "/hello/bar/actions/runs/run_123",
    );
  });

  it("links run title to /hello/world/bar/-/actions/runs/run_123 for nested orgs", () => {
    render(
      <PRWorkflowChecksPanel
        repoId="hello/world/bar"
        runs={[
          makeRun({
            id: "run_123",
            repo_id: "hello/world/bar",
            workflow_name: "CI",
            commit_title: "",
          }),
        ]}
      />,
    );

    expect(screen.getByRole("link", { name: /View Actions/i })).toHaveAttribute(
      "href",
      "/hello/world/bar/-/actions",
    );
    const runItem = screen.getByTestId("pr-workflow-run");
    expect(within(runItem).getByRole("link", { name: "CI" })).toHaveAttribute(
      "href",
      "/hello/world/bar/-/actions/runs/run_123",
    );
  });

  it("appends ?pr=<number> to run links when prNumber is provided (#194)", () => {
    const { rerender } = render(
      <PRWorkflowChecksPanel
        repoId="hello/bar"
        prNumber={42}
        runs={[
          makeRun({
            id: "run_123",
            repo_id: "hello/bar",
            workflow_name: "CI",
            commit_title: "",
          }),
        ]}
      />,
    );

    expect(screen.getByRole("link", { name: /View Actions/i })).toHaveAttribute(
      "href",
      "/hello/bar/actions",
    );
    expect(
      within(screen.getByTestId("pr-workflow-run")).getByRole("link", { name: "CI" }),
    ).toHaveAttribute("href", "/hello/bar/actions/runs/run_123?pr=42");

    rerender(
      <PRWorkflowChecksPanel
        repoId="hello/world/bar"
        prNumber={42}
        runs={[
          makeRun({
            id: "run_123",
            repo_id: "hello/world/bar",
            workflow_name: "CI",
            commit_title: "",
          }),
        ]}
      />,
    );

    expect(
      within(screen.getByTestId("pr-workflow-run")).getByRole("link", { name: "CI" }),
    ).toHaveAttribute("href", "/hello/world/bar/-/actions/runs/run_123?pr=42");
  });

  it("counts linked issues accurately including long whitespace inputs", () => {
    expect(countLinkedIssues(null)).toBe(0);
    expect(
      countLinkedIssues(
        "Closes #12, fixes: #34, resolved : #56, closes #12, fixes:#78, fixes #90abc",
      ),
    ).toBe(3);

    const start = performance.now();
    expect(countLinkedIssues(`fixes${" ".repeat(50_000)}not-an-issue`)).toBe(0);
    expect(countLinkedIssues(`fixes:${" ".repeat(50_000)}#42`)).toBe(1);
    expect(performance.now() - start).toBeLessThan(200);
  });
});
