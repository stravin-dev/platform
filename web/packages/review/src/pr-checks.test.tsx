import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type PullRequest,
  type WorkflowJob,
  type WorkflowRun,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import { PRWorkflowChecksPanel } from "./PRWorkflowChecksPanel";
import { buildRepoActionRunPath } from "./prChecks";

const authedSession = {
  authenticated: true,
  user_id: "user-alice",
  username: "alice",
  tenant_id: "acme",
};

const basePr: PullRequest = {
  id: "pr-152",
  tenant_id: "acme",
  repo_id: "acme/widgets",
  number: 152,
  title: "feat: show workflow checks on PR Checks tab",
  description: "Displays stravin-run workflow runs and jobs on the Checks tab.",
  author_id: "alice",
  source_branch: "feat/pr-checks",
  target_branch: "main",
  head_commit_oid: "1111111111111111111111111111111111111111",
  base_commit_oid: "0000000000000000000000000000000000000000",
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-11-29T08:00:00Z",
  updated_at: "2026-11-29T10:00:00Z",
};

function makeRun(overrides: Partial<WorkflowRun>): WorkflowRun {
  return {
    id: "run-1",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    workflow_path: ".stravin/workflows/ci.cue",
    workflow_name: "CI",
    trigger_event: "push",
    ref_name: "refs/heads/feat/pr-checks",
    commit_oid: basePr.head_commit_oid,
    tree_oid: "tttttttttttttttttttttttttttttttttttttttt",
    status: "COMPLETED",
    conclusion: "SUCCESS",
    temporal_workflow_id: "wf-1",
    temporal_run_id: "tr-1",
    actor_id: "alice",
    created_at: "2026-11-29T09:00:00Z",
    started_at: "2026-11-29T09:00:05Z",
    completed_at: "2026-11-29T09:01:20Z",
    updated_at: "2026-11-29T09:01:20Z",
    ...overrides,
  };
}

function makeJob(overrides: Partial<WorkflowJob>): WorkflowJob {
  return {
    id: "job-1",
    tenant_id: "acme",
    run_id: "run-1",
    repo_id: "acme/widgets",
    job_key: "test",
    name: "Unit Tests",
    runner_pool: "hosted-default",
    status: "COMPLETED",
    conclusion: "SUCCESS",
    attempt: 1,
    created_at: "2026-11-29T09:00:05Z",
    started_at: "2026-11-29T09:00:10Z",
    completed_at: "2026-11-29T09:01:15Z",
    updated_at: "2026-11-29T09:01:15Z",
    ...overrides,
  };
}

function createPRChecksClient(opts: {
  pr?: PullRequest;
  runs?: WorkflowRun[];
  jobsByRunId?: Record<string, WorkflowJob[]>;
  failRuns?: boolean;
}) {
  const pr = opts.pr ?? basePr;
  const runs = opts.runs ?? [];
  const jobsByRunId = opts.jobsByRunId ?? {};

  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();

    if (url.includes("/api/v1/run/runs?")) {
      if (opts.failRuns) {
        return new Response(JSON.stringify({ error: "run service unavailable" }), {
          status: 503,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ runs }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    const runDetailMatch = url.match(/\/api\/v1\/run\/runs\/([^/?]+)$/);
    if (runDetailMatch) {
      const runId = decodeURIComponent(runDetailMatch[1]!);
      const run = runs.find((r) => r.id === runId);
      return new Response(
        JSON.stringify({ run, jobs: jobsByRunId[runId] ?? [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.includes("/diff")) {
      return new Response(JSON.stringify({ base_oid: "", head_oid: "", files: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({ ref: pr.source_branch, total_commits: 0, commits: [], has_more: false }),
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

  return new StravinApiClient({ baseUrl: "", fetchImpl });
}

describe("PRDetailView Workflow Checks tab (#152)", () => {
  it("matches runs by head_commit_oid and head branch ref, sorts newest-first, ignores unrelated runs, and shows count on Checks tab", async () => {
    const runs: WorkflowRun[] = [
      makeRun({
        id: "run-by-bare-branch",
        workflow_name: "Lint Workflow",
        workflow_path: ".stravin/workflows/lint.cue",
        ref_name: "feat/pr-checks",
        commit_oid: "2222222222222222222222222222222222222222",
        status: "COMPLETED",
        conclusion: "FAILURE",
        created_at: "2026-11-29T09:05:00Z",
      }),
      makeRun({
        id: "run-by-commit",
        workflow_name: "CI Build",
        workflow_path: ".stravin/workflows/ci.cue",
        ref_name: "refs/heads/some-other-ref",
        commit_oid: basePr.head_commit_oid,
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-29T09:15:00Z",
      }),
      makeRun({
        id: "run-by-refs-heads",
        workflow_name: "Security Scan",
        workflow_path: ".stravin/workflows/security.cue",
        ref_name: "refs/heads/feat/pr-checks",
        commit_oid: "3333333333333333333333333333333333333333",
        status: "IN_PROGRESS",
        conclusion: "",
        created_at: "2026-11-29T09:20:00Z",
      }),
      makeRun({
        id: "run-unrelated",
        workflow_name: "Unrelated Main Deploy",
        workflow_path: ".stravin/workflows/deploy.cue",
        ref_name: "refs/heads/main",
        commit_oid: "9999999999999999999999999999999999999999",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        created_at: "2026-11-29T09:30:00Z",
      }),
    ];

    const jobsByRunId: Record<string, WorkflowJob[]> = {
      "run-by-commit": [
        makeJob({
          id: "job-build",
          run_id: "run-by-commit",
          name: "Build & Test",
          status: "COMPLETED",
          conclusion: "SUCCESS",
        }),
      ],
      "run-by-bare-branch": [
        makeJob({
          id: "job-lint",
          run_id: "run-by-bare-branch",
          name: "ESLint",
          status: "COMPLETED",
          conclusion: "FAILURE",
        }),
      ],
      "run-by-refs-heads": [
        makeJob({
          id: "job-sec",
          run_id: "run-by-refs-heads",
          name: "Dependency Audit",
          status: "IN_PROGRESS",
          conclusion: "",
        }),
      ],
    };

    const client = createPRChecksClient({ runs, jobsByRunId });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-152"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checksTab = await screen.findByRole("tab", { name: "Checks (3)" });
    fireEvent.click(checksTab);

    expect(await screen.findByText("Workflow Checks")).toBeInTheDocument();
    expect(screen.getByText("Readiness & Policy Checks")).toBeInTheDocument();

    // Unrelated run must not be shown
    expect(screen.queryByText("Unrelated Main Deploy")).not.toBeInTheDocument();

    // Verify newest-first ordering
    const runItems = screen.getAllByTestId("pr-workflow-run");
    expect(runItems).toHaveLength(3);
    expect(runItems[0]).toHaveTextContent("Security Scan");
    expect(runItems[0]).toHaveTextContent("RUNNING");
    expect(runItems[1]).toHaveTextContent("CI Build");
    expect(runItems[1]).toHaveTextContent("SUCCEEDED");
    expect(runItems[2]).toHaveTextContent("Lint Workflow");
    expect(runItems[2]).toHaveTextContent("FAILED");

    // Verify jobs are displayed
    await waitFor(() => {
      expect(screen.getByText("Build & Test")).toBeInTheDocument();
      expect(screen.getByText("ESLint")).toBeInTheDocument();
      expect(screen.getByText("Dependency Audit")).toBeInTheDocument();
    });

    // Verify link to repo Actions tab
    const actionsLink = screen.getByRole("link", { name: /Actions/i });
    expect(actionsLink).toHaveAttribute("href", "/acme/widgets/actions");

    // Verify per-run links point to each specific Action run detail page
    expect(within(runItems[0]!).getByRole("link", { name: "Details" })).toHaveAttribute(
      "href",
      "/acme/widgets/actions/runs/run-by-refs-heads",
    );
    expect(within(runItems[0]!).getByRole("link", { name: "Security Scan" })).toHaveAttribute(
      "href",
      "/acme/widgets/actions/runs/run-by-refs-heads",
    );
    expect(within(runItems[1]!).getByRole("link", { name: "Details" })).toHaveAttribute(
      "href",
      "/acme/widgets/actions/runs/run-by-commit",
    );
    expect(within(runItems[2]!).getByRole("link", { name: "Details" })).toHaveAttribute(
      "href",
      "/acme/widgets/actions/runs/run-by-bare-branch",
    );
  });

  it("renders QUEUED runs, nested org Actions links, and expandable job log previews", async () => {
    const nestedPr: PullRequest = {
      ...basePr,
      repo_id: "acme/platform/widgets",
    };
    const runs: WorkflowRun[] = [
      makeRun({
        id: "run-queued",
        repo_id: "acme/platform/widgets",
        workflow_name: "Release Check",
        workflow_path: ".stravin/workflows/release.cue",
        status: "QUEUED",
        conclusion: "",
      }),
    ];
    const jobsByRunId: Record<string, WorkflowJob[]> = {
      "run-queued": [
        makeJob({
          id: "job-release",
          run_id: "run-queued",
          repo_id: "acme/platform/widgets",
          name: "Package Check",
          status: "QUEUED",
          conclusion: "",
        }),
      ],
    };

    const client = createPRChecksClient({ pr: nestedPr, runs, jobsByRunId });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/platform/widgets"
          prId="pr-152"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checksTab = await screen.findByRole("tab", { name: "Checks (1)" });
    fireEvent.click(checksTab);

    expect(await screen.findByText("Release Check")).toBeInTheDocument();
    expect(screen.getAllByText("QUEUED").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByRole("link", { name: /Actions/i })).toHaveAttribute(
      "href",
      "/acme/platform/widgets/-/actions",
    );
    const queuedRunItem = screen.getByTestId("pr-workflow-run");
    expect(within(queuedRunItem).getByRole("link", { name: "Details" })).toHaveAttribute(
      "href",
      "/acme/platform/widgets/-/actions/runs/run-queued",
    );
    expect(within(queuedRunItem).getByRole("link", { name: "Release Check" })).toHaveAttribute(
      "href",
      "/acme/platform/widgets/-/actions/runs/run-queued",
    );

    const logsButton = await screen.findByRole("button", { name: "Logs" });
    fireEvent.click(logsButton);

    const preview = await screen.findByTestId("job-log-preview");
    expect(preview).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Raw logs" })).toHaveAttribute(
      "href",
      "/api/v1/run/jobs/job-release/logs/stream",
    );

    fireEvent.click(screen.getByRole("button", { name: "Hide logs" }));
    expect(screen.queryByTestId("job-log-preview")).not.toBeInTheDocument();
  });

  it("renders a clean empty hint and plain Checks tab label when no matching runs exist", async () => {
    const client = createPRChecksClient({ runs: [] });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-152"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const checksTab = await screen.findByRole("tab", { name: "Checks" });
    fireEvent.click(checksTab);

    expect(
      await screen.findByText(/No workflow checks have run for this branch yet/i),
    ).toBeInTheDocument();
    expect(screen.getByText("Readiness & Policy Checks")).toBeInTheDocument();
  });

  it("degrades gracefully when listWorkflowRuns fails or is absent on a mock client", async () => {
    const failingClient = createPRChecksClient({ failRuns: true });

    const { unmount } = render(
      <AuthProvider client={failingClient} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-152"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(
      await screen.findByText("show workflow checks on PR Checks tab"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Checks" }));
    expect(screen.getByText("Readiness & Policy Checks")).toBeInTheDocument();
    unmount();

    // Client without listWorkflowRuns method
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
          prId="pr-152"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(
      await screen.findByText("show workflow checks on PR Checks tab"),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Checks" }));
    expect(screen.getByText("Readiness & Policy Checks")).toBeInTheDocument();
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
});

describe("PRWorkflowChecksPanel per-run deep links (#172)", () => {
  it("links per-run details and title to /hello/bar/actions/runs/run_123 while keeping header link on /hello/bar/actions", () => {
    render(
      <PRWorkflowChecksPanel
        repoId="hello/bar"
        runs={[makeRun({ id: "run_123", repo_id: "hello/bar", workflow_name: "CI" })]}
        jobsByRunId={{}}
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
    expect(within(runItem).getByRole("link", { name: "Details" })).toHaveAttribute(
      "href",
      "/hello/bar/actions/runs/run_123",
    );
  });

  it("links per-run details and title to /hello/world/bar/-/actions/runs/run_123 for nested orgs", () => {
    render(
      <PRWorkflowChecksPanel
        repoId="hello/world/bar"
        runs={[makeRun({ id: "run_123", repo_id: "hello/world/bar", workflow_name: "CI" })]}
        jobsByRunId={{}}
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
    expect(within(runItem).getByRole("link", { name: "Details" })).toHaveAttribute(
      "href",
      "/hello/world/bar/-/actions/runs/run_123",
    );
  });
});
