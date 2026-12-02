import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type InlineComment,
  type PullRequest,
  type ReviewItem,
  type VerifiedCommit,
  type WorkflowRun,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import { PRStatusSummaryCard } from "./PRStatusSummaryCard";

const authedSession = {
  authenticated: true,
  user_id: "user-alice",
  username: "alice",
  tenant_id: "acme",
};

const HEAD_OID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const OLDER_OID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";

const basePr: PullRequest = {
  id: "pr-246",
  tenant_id: "acme",
  repo_id: "acme/widgets",
  number: 246,
  title: "feat: add PR status summary card",
  description: "Adds a high-level status card above the description.",
  author_id: "user-alice",
  author_username: "alice",
  source_branch: "feat/status-card",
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
    parent_oids: [OLDER_OID],
    subject: "feat: add status summary card",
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
  {
    oid: OLDER_OID,
    short_oid: OLDER_OID.slice(0, 7),
    tree_oid: "dddddddddddddddddddddddddddddddddddddddd",
    parent_oids: ["0000000000000000000000000000000000000000"],
    subject: "chore: initial scaffold",
    author_name: "alice",
    author_email: "alice@acme.dev",
    author_time: "2026-12-01T08:30:00Z",
    committer_name: "alice",
    committer_email: "alice@acme.dev",
    committer_time: "2026-12-01T08:30:00Z",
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
    workflow_name: "CI / Build & Test",
    trigger_event: "pull_request",
    ref_name: "refs/heads/feat/status-card",
    commit_oid: HEAD_OID,
    commit_title: "feat: add status summary card",
    tree_oid: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
    status: "COMPLETED",
    conclusion: "SUCCESS",
    temporal_workflow_id: "wf-1",
    temporal_run_id: "tr-1",
    actor_id: "user-alice",
    actor_name: "alice",
    run_number: 1,
    created_at: "2026-12-01T09:35:00Z",
    started_at: "2026-12-01T09:35:00Z",
    completed_at: "2026-12-01T09:39:00Z",
    updated_at: "2026-12-01T09:39:00Z",
    ...overrides,
  };
}

function makeComment(overrides: Partial<InlineComment>): InlineComment {
  return {
    id: "comment-1",
    tenant_id: "acme",
    thread_id: "thread-1",
    pull_request_id: basePr.id,
    author_id: "user-bob",
    author_username: "bob",
    file_path: "src/app.tsx",
    line_number: 42,
    commit_oid: HEAD_OID,
    body: "Please add a unit test for this branch.",
    resolved: false,
    outdated: false,
    created_at: "2026-12-01T09:40:00Z",
    ...overrides,
  };
}

function createDetailClient(opts: {
  pr?: PullRequest;
  commits?: VerifiedCommit[];
  runs?: WorkflowRun[];
  comments?: InlineComment[];
  reviews?: ReviewItem[];
}) {
  const pr = opts.pr ?? basePr;
  const commits = opts.commits ?? baseCommits;
  const runs = opts.runs ?? [];
  const comments = opts.comments ?? [];
  const reviews = opts.reviews ?? [];
  const mergeCalls: Array<{ url: string; body: unknown }> = [];

  const jsonResponse = (payload: unknown, status = 200) =>
    new Response(JSON.stringify(payload), {
      status,
      headers: { "Content-Type": "application/json" },
    });

  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    const method = (init?.method ?? "GET").toUpperCase();

    if (url.includes("/merge") && method === "POST") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      mergeCalls.push({ url, body });
      return jsonResponse({
        merged_prs: [pr.id],
        merge_mode: "FULL_STACK_ATOMIC",
      });
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return jsonResponse({
        ref: pr.source_branch,
        total_commits: commits.length,
        commits,
        has_more: false,
      });
    }
    if (url.includes("/diff")) {
      return jsonResponse({
        base_oid: pr.base_commit_oid,
        head_oid: pr.head_commit_oid,
        files: [],
      });
    }
    if (url.includes("/reviews")) {
      return jsonResponse({ reviews });
    }
    if (url.includes("/comments")) {
      return jsonResponse({ comments });
    }
    if (url.includes("/signature")) {
      return jsonResponse({ status: "VERIFIED" });
    }
    if (url.includes("/merge-queue")) {
      return jsonResponse({ entries: [] });
    }
    if (url.includes("/runs/")) {
      return jsonResponse({ run: runs[0] ?? makeRun({}), jobs: [] });
    }
    if (url.includes("/runs")) {
      return jsonResponse({ runs });
    }
    if (url.includes(`/pulls/${pr.id}`) || url.includes(`/pulls/${pr.number}`)) {
      return jsonResponse({ pull_request: pr, stack_members: [pr] });
    }
    return jsonResponse({ error: `unexpected ${url}` }, 404);
  });

  const client = new StravinApiClient({
    baseUrl: "",
    fetchImpl: fetchImpl as unknown as typeof fetch,
  });

  return { client, mergeCalls };
}

describe("PRStatusSummaryCard", () => {
  it("renders above the Description section on PR Overview and wires the Merge button", async () => {
    const passingRun = makeRun({ id: "run-pass" });
    const { client, mergeCalls } = createDetailClient({ runs: [passingRun] });

    render(
      <AuthProvider initialSession={authedSession} client={client}>
        <PRDetailView
          repoId="acme/widgets"
          prId={basePr.id}
          onBack={() => {}}
          onSelectPr={() => {}}
        />
      </AuthProvider>,
    );

    const card = await screen.findByTestId("pr-status-summary-card");
    const descriptionHeading = screen.getByText("Description");

    expect(
      card.compareDocumentPosition(descriptionHeading) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    expect(within(card).getByText("Ready to merge")).toBeInTheDocument();
    expect(
      within(card).getByText("All requirements are met - merge the pull request."),
    ).toBeInTheDocument();

    const mergeButton = within(card).getByRole("button", { name: "Merge pull request" });
    fireEvent.click(mergeButton);

    await waitFor(() => {
      expect(mergeCalls).toHaveLength(1);
    });
  });

  it("color-codes the Checks bar for passing, pending, failing, and empty latest-commit runs", () => {
    const olderFailedRun = makeRun({
      id: "run-older-fail",
      commit_oid: OLDER_OID,
      conclusion: "FAILURE",
    });

    const { rerender } = render(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[olderFailedRun]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    // Latest commit has 0 runs -> empty striped bar, still ready to merge
    expect(screen.getByTestId("pr-status-bar-checks")).toHaveAttribute("data-bar-state", "empty");
    expect(screen.getByText("Ready to merge")).toBeInTheDocument();

    // All latest-commit checks passing -> green bar
    rerender(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[makeRun({ id: "run-pass", conclusion: "SUCCESS" }), olderFailedRun]}
        comments={[]}
        onMerge={() => {}}
      />,
    );
    const greenBar = screen.getByTestId("pr-status-bar-checks");
    expect(greenBar).toHaveAttribute("data-bar-state", "success");
    expect(within(greenBar).getByTestId("pr-status-segment-passed")).toBeInTheDocument();

    // Pending/running check -> yellow/amber bar + "Checks in progress"
    rerender(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[
          makeRun({
            id: "run-running",
            status: "IN_PROGRESS",
            conclusion: "",
            completed_at: undefined,
          }),
        ]}
        comments={[]}
        onMerge={() => {}}
      />,
    );
    const pendingBar = screen.getByTestId("pr-status-bar-checks");
    expect(pendingBar).toHaveAttribute("data-bar-state", "warning");
    expect(within(pendingBar).getByTestId("pr-status-segment-pending")).toBeInTheDocument();
    expect(screen.getByText("Checks in progress")).toBeInTheDocument();

    // Failed check -> red bar + "Checks failing"
    rerender(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[
          makeRun({ id: "run-pass", conclusion: "SUCCESS", workflow_name: "Lint" }),
          makeRun({ id: "run-fail", conclusion: "FAILURE", workflow_name: "Test" }),
        ]}
        comments={[]}
        onMerge={() => {}}
      />,
    );
    const failBar = screen.getByTestId("pr-status-bar-checks");
    expect(failBar).toHaveAttribute("data-bar-state", "failure");
    expect(within(failBar).getByTestId("pr-status-segment-failed")).toBeInTheDocument();
    expect(within(failBar).getByTestId("pr-status-segment-passed")).toBeInTheDocument();
    expect(screen.getByText("Checks failing")).toBeInTheDocument();
  });

  it("expands Checks to list latest-commit runs with status, duration, and ?pr= link", () => {
    const latestRun = makeRun({
      id: "run-latest",
      workflow_name: "CI / Build & Test",
      trigger_event: "pull_request",
      started_at: "2026-12-01T09:35:00Z",
      completed_at: "2026-12-01T09:39:00Z",
    });
    const olderRun = makeRun({
      id: "run-old",
      commit_oid: OLDER_OID,
      workflow_name: "Old Commit Workflow",
    });

    render(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[latestRun, olderRun]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    const checksToggle = screen.getByRole("button", { name: /Checks/i });
    expect(checksToggle).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(checksToggle);
    expect(checksToggle).toHaveAttribute("aria-expanded", "true");

    const runLink = screen.getByRole("link", { name: /CI \/ Build & Test \(pull_request\)/i });
    expect(runLink).toHaveAttribute("href", "/acme/widgets/actions/runs/run-latest?pr=246");
    expect(runLink).toHaveTextContent("Successful in 4m");
    expect(screen.queryByText(/Old Commit Workflow/i)).not.toBeInTheDocument();

    // Clicking again collapses the drawer
    fireEvent.click(checksToggle);
    expect(checksToggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("link", { name: /CI \/ Build & Test/i })).not.toBeInTheDocument();
  });

  it("shows empty state in expanded Checks when no latest-commit runs exist", () => {
    render(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /Checks/i }));
    expect(screen.getByText("No checks yet")).toBeInTheDocument();
    expect(
      screen.getByText("Workflow runs for the latest commit will appear here."),
    ).toBeInTheDocument();
  });

  it("renders Comments empty state and populated thread summary with bar colors", () => {
    const { rerender } = render(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    expect(screen.getByTestId("pr-status-bar-comments")).toHaveAttribute("data-bar-state", "empty");

    const commentsToggle = screen.getByRole("button", { name: /Comments/i });
    fireEvent.click(commentsToggle);
    expect(commentsToggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("No comments yet")).toBeInTheDocument();
    expect(screen.getByText("Comments and review threads will appear here.")).toBeInTheDocument();

    // Unresolved thread -> warning bar + thread summary in drawer
    const unresolved = makeComment({
      id: "c-1",
      thread_id: "t-1",
      resolved: false,
      body: "Handle nil pointer here.",
    });
    const resolved = makeComment({
      id: "c-2",
      thread_id: "t-2",
      author_username: "carol",
      resolved: true,
      body: "Looks clean after refactor.",
    });

    rerender(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[]}
        comments={[unresolved, resolved]}
        onMerge={() => {}}
      />,
    );

    const mixedCommentsBar = screen.getByTestId("pr-status-bar-comments");
    expect(mixedCommentsBar).toHaveAttribute("data-bar-state", "warning");
    expect(within(mixedCommentsBar).getByTestId("pr-status-segment-unresolved")).toBeInTheDocument();
    expect(within(mixedCommentsBar).getByTestId("pr-status-segment-resolved")).toBeInTheDocument();
    expect(screen.getByText(/Handle nil pointer here\./)).toBeInTheDocument();
    expect(screen.getByText(/bob/)).toBeInTheDocument();

    // All resolved -> green bar
    rerender(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[]}
        comments={[{ ...unresolved, resolved: true }, resolved]}
        onMerge={() => {}}
      />,
    );
    expect(screen.getByTestId("pr-status-bar-comments")).toHaveAttribute(
      "data-bar-state",
      "success",
    );
  });

  it("always renders Approvals as empty with no chevron even when approvals exist", () => {
    render(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={basePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    expect(screen.getByText("Approvals")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approvals/i })).not.toBeInTheDocument();
    expect(screen.getByTestId("pr-status-bar-approvals")).toHaveAttribute(
      "data-bar-state",
      "empty",
    );
  });

  it("renders merged and closed banners without a merge button", () => {
    const { rerender } = render(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={{ ...basePr, state: "MERGED" }}
        workflowRuns={[]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    expect(screen.getByText("Pull request merged")).toBeInTheDocument();
    expect(screen.getByText("Changes have been merged into main.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Merge pull request" })).not.toBeInTheDocument();

    rerender(
      <PRStatusSummaryCard
        repoId="acme/widgets"
        pr={{ ...basePr, state: "CLOSED" }}
        workflowRuns={[]}
        comments={[]}
        onMerge={() => {}}
      />,
    );

    expect(screen.getByText("Pull request closed")).toBeInTheDocument();
    expect(screen.getByText("This pull request is closed.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Merge pull request" })).not.toBeInTheDocument();
  });
});
