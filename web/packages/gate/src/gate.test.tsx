import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type BranchPolicy,
  type QueueStatus,
  type SessionUser,
} from "@stravin/ui";
import { MergeQueueBox, MergeQueuePage } from "./index";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
  expires_at: "2026-12-01T00:00:00Z",
};

const sampleQueue: QueueStatus = {
  repo_id: "core",
  target_branch: "main",
  paused: false,
  entries: [
    {
      id: "qe-1",
      tenant_id: "default",
      repo_id: "core",
      target_branch: "main",
      pull_request_id: "pr-418",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      head_commit_oid: "3d9e0a1111111111111111111111111111111111",
      tree_oid: "9a1c4f0000000000000000000000000000000000",
      speculative_batch_id: "batch-12",
      policy_version: "pol_v4",
      priority: "high",
      position: 1,
      state: "TESTING",
      infra_retry_count: 0,
      enqueued_by: "usr-1",
      enqueued_at: "2026-11-27T00:00:00Z",
      updated_at: "2026-11-27T00:00:00Z",
    },
    {
      id: "qe-2",
      tenant_id: "default",
      repo_id: "core",
      target_branch: "main",
      pull_request_id: "pr-416",
      stack_merge_mode: "BOTTOM_UP_CASCADE",
      head_commit_oid: "7e2b910000000000000000000000000000000000",
      policy_version: "pol_v4",
      priority: "normal",
      position: 2,
      state: "QUEUED",
      infra_retry_count: 0,
      enqueued_by: "usr-2",
      enqueued_at: "2026-11-27T00:01:00Z",
      updated_at: "2026-11-27T00:01:00Z",
    },
  ],
  active_batches: [
    {
      id: "batch-12",
      tenant_id: "default",
      repo_id: "core",
      target_branch: "main",
      policy_version: "pol_v4",
      base_commit_oid: "f482025000000000000000000000000000000000",
      speculative_ref: "refs/stravin/gate/b12",
      speculative_commit_oid: "9a1c4f0000000000000000000000000000000000",
      speculative_tree_oid: "5b0f319000000000000000000000000000000000",
      state: "BUILDING",
      queue_entry_ids: ["qe-1", "qe-2"],
      reused_checks: ["lint-and-vet"],
      scheduled_checks: ["integration-floci"],
      created_at: "2026-11-27T00:00:00Z",
      updated_at: "2026-11-27T00:00:00Z",
    },
  ],
};

describe("@stravin/gate", () => {
  it("renders speculative batches, stack indicators, tree_oid reuse, and evicts an entry", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      if (String(input).includes("/api/v1/gate/queues/entries/qe-1") && init?.method === "DELETE") {
        return new Response(JSON.stringify({ id: "qe-1", state: "EVICTED" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify(sampleQueue), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <MergeQueuePage repoId="core" initialQueue={sampleQueue} />
      </AuthProvider>,
    );

    expect(screen.getByTestId("speculative-batch-batch-12")).toBeInTheDocument();
    expect(screen.getByText("tree_oid reused: lint-and-vet")).toBeInTheDocument();
    expect(screen.getByText("FULL_STACK_ATOMIC")).toBeInTheDocument();
    expect(screen.getByText("BOTTOM_UP_CASCADE")).toBeInTheDocument();

    const evictButtons = screen.getAllByRole("button", { name: "Evict" });
    fireEvent.click(evictButtons[0]!);

    await waitFor(() => {
      expect(screen.queryByTestId("queue-entry-qe-1")).not.toBeInTheDocument();
    });
  });

  it("renders PR MergeQueueBox with app_id-bound checks and enqueues the PR", async () => {
    const policy: BranchPolicy = {
      repo_id: "core",
      branch_pattern: "main",
      require_signed_commits: true,
      require_linear_history: true,
      required_approvals: 2,
      required_checks: [{ app_id: "stravin-run", check_name: "integration-floci" }],
      allow_tree_oid_reuse: true,
      merge_queue_enabled: true,
      default_stack_merge_mode: "FULL_STACK_ATOMIC",
      max_batch_size: 4,
    };

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      if (String(input) === "/api/v1/gate/queues/entries" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            ...sampleQueue.entries[0],
            id: "qe-99",
            pull_request_id: "pr-500",
            position: 1,
            state: "QUEUED",
          }),
          { status: 201, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <MergeQueueBox
          repoId="core"
          pullRequestId="pr-500"
          prNumber={500}
          targetBranch="main"
          headCommitOid="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
          approvals={2}
          isOpenLike={true}
          initialPolicy={policy}
          initialQueue={{ ...sampleQueue, entries: [] }}
        />
      </AuthProvider>,
    );

    expect(screen.getByText("integration-floci")).toBeInTheDocument();
    expect(screen.getByText("stravin-run")).toBeInTheDocument();
    expect(screen.getByText("2/2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Enqueue in Merge Queue" }));

    expect(await screen.findByText("Queued #1")).toBeInTheDocument();
  });

  it("aligns Merge Queue Target branch input and Refresh button to unified h-8 height (#219)", () => {
    const client = new StravinApiClient({ fetchImpl: vi.fn() });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <MergeQueuePage repoId="core" initialQueue={sampleQueue} />
      </AuthProvider>,
    );

    const targetBranchInput = screen.getByRole("textbox", { name: "Target branch" });
    const refreshBtn = screen.getByRole("button", { name: "Refresh" });
    expect(targetBranchInput).toHaveClass("h-8", "box-border");
    expect(refreshBtn).toHaveClass("h-8", "box-border", "inline-flex", "items-center");
  });
});
