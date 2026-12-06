import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type LogChunk,
  type RunArtifact,
  type SessionUser,
  type WorkflowJob,
  type WorkflowRun,
} from "@stravin/ui";
import { ActionsPage, ArtifactsPanel, DagCanvas, LogViewer, RunDetailView, parseAnsiSegments } from "./index";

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

const sampleJobs: WorkflowJob[] = [
  {
    id: "job-1",
    tenant_id: "default",
    run_id: "run-1",
    repo_id: "core",
    job_key: "lint-and-vet",
    name: "lint-and-vet",
    runner_pool: "hosted-default",
    needs: [],
    status: "COMPLETED",
    conclusion: "SUCCESS",
    attempt: 1,
    reused_from_tree_oid: true,
    created_at: "2026-11-27T00:00:00Z",
    updated_at: "2026-11-27T00:00:00Z",
  },
  {
    id: "job-2",
    tenant_id: "default",
    run_id: "run-1",
    repo_id: "core",
    job_key: "unit-tests",
    name: "unit-tests",
    runner_pool: "hosted-default",
    needs: ["lint-and-vet"],
    status: "COMPLETED",
    conclusion: "SUCCESS",
    attempt: 1,
    created_at: "2026-11-27T00:00:00Z",
    updated_at: "2026-11-27T00:00:42Z",
  },
  {
    id: "job-3",
    tenant_id: "default",
    run_id: "run-1",
    repo_id: "core",
    job_key: "integration-floci",
    name: "integration-floci",
    runner_pool: "external-oidc-arm64",
    region: "arm64-04",
    needs: ["lint-and-vet"],
    status: "IN_PROGRESS",
    conclusion: "",
    attempt: 1,
    created_at: "2026-11-27T00:00:00Z",
    updated_at: "2026-11-27T00:01:04Z",
  },
];

describe("@stravin/run", () => {
  it("renders topological DAG stages, tree_oid reused pill, and Hosted vs External OIDC badges", () => {
    const onSelect = vi.fn();
    render(
      <DagCanvas
        jobs={sampleJobs}
        selectedJobId="job-3"
        onSelectJob={onSelect}
        temporalWorkflowId="wf_run_01J9X4M8"
      />,
    );

    expect(screen.getByTestId("dag-stage-0")).toContainElement(
      screen.getByTestId("dag-job-lint-and-vet"),
    );
    expect(screen.getByTestId("dag-stage-1")).toContainElement(
      screen.getByTestId("dag-job-integration-floci"),
    );

    expect(screen.getByText("tree_oid reused")).toBeInTheDocument();
    expect(screen.getByText("Hosted")).toBeInTheDocument();
    expect(screen.getByText("External OIDC")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("dag-job-unit-tests"));
    expect(onSelect).toHaveBeenCalledWith("job-2");
  });

  it("uses neutral/cool selection styling on passing/queued DAG nodes and reserves terracotta for failures", () => {
    const jobsWithFailureAndQueued: WorkflowJob[] = [
      ...sampleJobs,
      {
        id: "job-4",
        tenant_id: "default",
        run_id: "run-1",
        repo_id: "core",
        job_key: "e2e-suite",
        name: "e2e-suite",
        runner_pool: "hosted-default",
        needs: ["unit-tests"],
        status: "COMPLETED",
        conclusion: "FAILURE",
        attempt: 1,
        created_at: "2026-11-27T00:00:00Z",
        updated_at: "2026-11-27T00:01:30Z",
      },
      {
        id: "job-5",
        tenant_id: "default",
        run_id: "run-1",
        repo_id: "core",
        job_key: "deploy-staging",
        name: "deploy-staging",
        runner_pool: "hosted-default",
        needs: ["integration-floci"],
        status: "QUEUED",
        conclusion: "",
        attempt: 1,
        created_at: "2026-11-27T00:00:00Z",
        updated_at: "2026-11-27T00:01:30Z",
      },
    ];

    const { container } = render(
      <DagCanvas
        jobs={jobsWithFailureAndQueued}
        selectedJobId="job-2"
        onSelectJob={vi.fn()}
      />,
    );

    // Selected passing node uses cool/neutral highlight, never red/orange terracotta
    const selectedPassingNode = screen.getByTestId("dag-job-unit-tests");
    expect(selectedPassingNode).toHaveAttribute("aria-pressed", "true");
    expect(selectedPassingNode.className).not.toContain("border-accent-fg");
    expect(selectedPassingNode.className).not.toContain("bg-accent-fg-subtle");
    expect(selectedPassingNode.className).not.toContain("rivet-terracotta");
    expect(selectedPassingNode.className).toContain("border-accent-review");
    expect(selectedPassingNode.className).toContain("bg-surface-elevated");

    // In-progress job dot uses non-red amber token instead of rivet-terracotta
    const inProgressDot = screen
      .getByTestId("dag-job-integration-floci")
      .querySelector("span.rounded-full");
    expect(inProgressDot).not.toBeNull();
    expect(inProgressDot?.className).toContain("bg-accent-index");
    expect(inProgressDot?.className).not.toContain("bg-rivet-terracotta");

    // Failed job dot retains rivet-terracotta failure indicator
    const failedDot = screen
      .getByTestId("dag-job-e2e-suite")
      .querySelector("span.rounded-full");
    expect(failedDot).not.toBeNull();
    expect(failedDot?.className).toContain("bg-rivet-terracotta");

    // SVG edges use theme CSS variables and no hardcoded terracotta/hex strokes
    const edgeStrokes = Array.from(container.querySelectorAll("svg path")).map((p) =>
      p.getAttribute("stroke"),
    );
    expect(edgeStrokes).toContain("var(--color-accent-review)");
    expect(edgeStrokes).toContain("var(--color-strata-teal)");
    expect(edgeStrokes).toContain("var(--color-border-subtle)");
    expect(edgeStrokes).not.toContain("#E06D53");
    expect(edgeStrokes).not.toContain("#2A9D8F");
    expect(edgeStrokes).not.toContain("#252D38");
  });

  it("renders active RunDetailView status badge without terracotta failure styling", () => {
    const activeRun: WorkflowRun = {
      id: "run-active-1",
      tenant_id: "default",
      repo_id: "acme/demo",
      workflow_path: ".stravin/workflows/ci.yml",
      workflow_name: "CI",
      trigger_event: "push",
      ref_name: "refs/heads/main",
      commit_oid: "abcdef1234567890abcdef1234567890abcdef12",
      tree_oid: "1111111111111111111111111111111111111111",
      status: "IN_PROGRESS",
      conclusion: "",
      temporal_workflow_id: "wf-active-1",
      temporal_run_id: "tr-active-1",
      actor_id: "usr-alice",
      created_at: "2026-11-28T10:00:00Z",
      updated_at: "2026-11-28T10:00:05Z",
    };

    const client = new StravinApiClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RunDetailView
          runId={activeRun.id}
          onBack={vi.fn()}
          initialRun={activeRun}
          initialJobs={sampleJobs}
          initialLogChunks={[]}
          initialArtifacts={[]}
        />
      </AuthProvider>,
    );

    const statusBadge = screen.getByText(/Running · 2\/3 jobs/);
    expect(statusBadge.className).not.toContain("text-accent-fg");
    expect(statusBadge.className).not.toContain("bg-accent-fg-subtle");
    expect(statusBadge.className).toContain("text-accent-index");
  });

  it("parses ANSI SGR codes safely into React spans without HTML injection", () => {
    const segs = parseAnsiSegments("\x1b[32mPASS\x1b[0m <script>alert(1)</script>");
    expect(segs).toHaveLength(2);
    expect(segs[0]).toEqual({ text: "PASS", className: "text-glacier-mint" });
    expect(segs[1]?.text).toBe(" <script>alert(1)</script>");

    const chunks: LogChunk[] = [
      {
        sequence: 1,
        step_id: "Run integration suite",
        data: "\x1b[32mPASS:\x1b[0m <img src=x onerror=alert(1)>",
        timestamp: "2026-11-27T15:34:14.882Z",
      },
    ];
    const client = new StravinApiClient();
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <LogViewer job={sampleJobs[2]!} initialChunks={chunks} />
      </AuthProvider>,
    );

    expect(screen.getByText("PASS:")).toHaveClass("text-glacier-mint");
    expect(screen.getByText(/<img src=x onerror=alert\(1\)>/)).toBeInTheDocument();
    expect(container.querySelector("img")).toBeNull();
  });

  it("streams step logs over EventSource, deduplicates sequences, and closes cleanly on eof", async () => {
    type Listener = (evt: MessageEvent) => void;
    const listeners: Record<string, Listener[]> = {};
    const closeSpy = vi.fn();
    let capturedUrl = "";
    let capturedInit: EventSourceInit | undefined;

    class MockEventSource {
      constructor(url: string | URL, init?: EventSourceInit) {
        capturedUrl = String(url);
        capturedInit = init;
      }
      addEventListener(type: string, cb: Listener) {
        listeners[type] = [...(listeners[type] ?? []), cb];
      }
      close() {
        closeSpy();
      }
    }

    vi.stubGlobal("EventSource", MockEventSource);
    try {
      const client = new StravinApiClient();
      render(
        <AuthProvider client={client} initialSession={signedInSession}>
          <LogViewer job={sampleJobs[1]!} />
        </AuthProvider>,
      );

      expect(capturedUrl).toBe("/api/v1/run/jobs/job-2/logs/stream");
      expect(capturedInit).toEqual({ withCredentials: true });
      expect(screen.getByText("Connecting to live log stream…")).toBeInTheDocument();

      // Emit open + two log chunks (plus a duplicate sequence 1) + eof.
      const chunk1: LogChunk = {
        sequence: 1,
        step_id: "checkout",
        data: "Checked out main\n",
        timestamp: "2026-11-29T10:00:01.000Z",
      };
      const chunk2: LogChunk = {
        sequence: 2,
        step_id: "test",
        data: "PASS internal/run\n",
        timestamp: "2026-11-29T10:00:02.000Z",
      };
      act(() => {
        for (const cb of listeners.open ?? []) {
          cb(new MessageEvent("open"));
        }
        for (const payload of [chunk1, chunk1, chunk2]) {
          for (const cb of listeners.log ?? []) {
            cb(new MessageEvent("log", { data: JSON.stringify(payload) }));
          }
        }
      });

      await waitFor(() => {
        expect(screen.getByText("● Live")).toBeInTheDocument();
        expect(screen.getByText("PASS internal/run")).toBeInTheDocument();
      });
      // Step "checkout" deduplicated to 1 line instead of 2.
      expect(screen.getByText("checkout")).toBeInTheDocument();
      expect(screen.getAllByText("1 line")).toHaveLength(2);

      act(() => {
        for (const cb of listeners.eof ?? []) {
          cb(new MessageEvent("eof", { data: "{}" }));
        }
      });
      await waitFor(() => {
        expect(screen.getByText("Stream complete")).toBeInTheDocument();
      });
      expect(closeSpy).toHaveBeenCalledTimes(1);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("lists run artifacts with SHA-256 digests and download links", () => {
    const artifacts: RunArtifact[] = [
      {
        artifact_id: "art-1",
        tenant_id: "default",
        repo_id: "core",
        run_id: "run-1",
        job_id: "job-3",
        name: "coverage-report",
        archive_format: "tar.zst",
        status: "READY",
        archive_sha256: "e3b0c44298fc1c149afbf4c8996fb924",
        total_bytes: 20480,
        file_count: 4,
        expires_at: "2026-12-30T00:00:00Z",
        created_at: "2026-11-27T00:00:00Z",
      },
    ];
    const client = new StravinApiClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ArtifactsPanel runId="run-1" initialArtifacts={artifacts} />
      </AuthProvider>,
    );

    expect(screen.getByText("coverage-report")).toBeInTheDocument();
    expect(screen.getByText(/sha256:e3b0c44298fc1c149afbf4c8996fb924/)).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Download" });
    expect(link).toHaveAttribute("href", "/api/v1/run/artifacts/art-1/download");
  });

  it("renders rich ActionsPage table with sidebar, filters, metadata, duration, and RunDetailView navigation", async () => {
    const sampleRuns: WorkflowRun[] = [
      {
        id: "run-1",
        tenant_id: "default",
        repo_id: "acme/demo",
        workflow_path: ".stravin/workflows/ci.yml",
        workflow_name: "CI",
        trigger_event: "push",
        ref_name: "refs/heads/main",
        commit_oid: "abcdef1234567890abcdef1234567890abcdef12",
        tree_oid: "1111111111111111111111111111111111111111",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        temporal_workflow_id: "wf-1",
        temporal_run_id: "tr-1",
        actor_id: "usr-alice",
        run_number: 12,
        commit_title: "feat(run): upgrade actions table",
        actor_name: "Alice Dev",
        created_at: "2026-11-28T10:00:00Z",
        started_at: "2026-11-28T10:00:05Z",
        completed_at: "2026-11-28T10:03:50Z",
        updated_at: "2026-11-28T10:03:50Z",
      },
      {
        id: "run-2",
        tenant_id: "default",
        repo_id: "acme/demo",
        workflow_path: ".stravin/workflows/release.yml",
        workflow_name: "Release",
        trigger_event: "pull_request",
        ref_name: "refs/heads/feat/table-ui",
        commit_oid: "9876543210fedcba9876543210fedcba98765432",
        tree_oid: "2222222222222222222222222222222222222222",
        status: "IN_PROGRESS",
        conclusion: "",
        temporal_workflow_id: "wf-2",
        temporal_run_id: "tr-2",
        actor_id: "usr-bob",
        run_number: 0,
        commit_title: "",
        actor_name: "Bob Ops",
        created_at: "2026-11-28T11:00:00Z",
        started_at: "2026-11-28T11:00:02Z",
        updated_at: "2026-11-28T11:01:00Z",
      },
      {
        id: "run-3",
        tenant_id: "default",
        repo_id: "acme/demo",
        workflow_path: ".stravin/workflows/ci.yml",
        workflow_name: "CI",
        trigger_event: "workflow_dispatch",
        ref_name: "refs/heads/release/v1",
        commit_oid: "1234567890abcdef1234567890abcdef12345678",
        tree_oid: "3333333333333333333333333333333333333333",
        status: "COMPLETED",
        conclusion: "FAILURE",
        temporal_workflow_id: "wf-3",
        temporal_run_id: "tr-3",
        actor_id: "usr-carol",
        run_number: 13,
        commit_title: "fix(db): handle timeout",
        actor_name: "",
        created_at: "2026-11-28T12:00:00Z",
        started_at: "2026-11-28T12:00:00Z",
        completed_at: "2026-11-28T12:00:03Z",
        updated_at: "2026-11-28T12:00:03Z",
      },
    ];

    const client = new StravinApiClient();
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue(sampleRuns);
    vi.spyOn(client, "getWorkflowRun").mockResolvedValue({
      run: sampleRuns[0]!,
      jobs: sampleJobs,
    });
    vi.spyOn(client, "listRunArtifacts").mockResolvedValue([]);

    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage repoId="acme/demo" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("3 workflow runs")).toBeInTheDocument();
    });

    // Rich row rendering: commit title, #run_number, 7-char SHA, event verb, stripped branch pill, duration
    const row1 = screen.getByTestId("workflow-run-row-run-1");
    expect(within(row1).getByTestId("conventional-type-pill")).toHaveTextContent("Feat");
    expect(within(row1).getByTestId("conventional-scope")).toHaveTextContent("run:");
    expect(within(row1).getByTestId("conventional-description")).toHaveTextContent(
      "upgrade actions table",
    );
    expect(within(row1).getByText(/CI #12: Commit/)).toBeInTheDocument();
    expect(within(row1).getByText("abcdef1")).toBeInTheDocument();
    expect(within(row1).getByText(/pushed by Alice Dev/)).toBeInTheDocument();
    expect(within(row1).getByText("main")).toBeInTheDocument();
    expect(within(row1).getByText("3m 45s")).toBeInTheDocument();

    // Row with run_number=0 and empty commit_title falls back to workflow_name and omits #0
    const row2 = screen.getByTestId("workflow-run-row-run-2");
    expect(within(row2).getByText("Release")).toBeInTheDocument();
    expect(within(row2).queryByText(/#0/)).toBeNull();
    expect(within(row2).getByText("feat/table-ui")).toBeInTheDocument();
    expect(within(row2).getByText(/opened by Bob Ops/)).toBeInTheDocument();
    expect(within(row2).getByText("Running")).toBeInTheDocument();

    // Row 3 shows 3s duration and actor_id fallback
    const row3 = screen.getByTestId("workflow-run-row-run-3");
    expect(within(row3).getByText("3s")).toBeInTheDocument();
    expect(within(row3).getByText(/triggered by usr-carol/)).toBeInTheDocument();

    // Sidebar workflow filtering
    const sidebar = screen.getByLabelText("Workflow navigation");
    fireEvent.click(within(sidebar).getByRole("button", { name: /^Release/ }));
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Release" })).toBeInTheDocument();
    expect(screen.queryByText(/Showing runs (for|from)/)).toBeNull();
    expect(screen.queryByTestId("workflow-run-row-run-1")).toBeNull();
    expect(screen.getByTestId("workflow-run-row-run-2")).toBeInTheDocument();

    // Reset via sidebar All workflows
    fireEvent.click(within(sidebar).getByRole("button", { name: /^All workflows/ }));
    expect(screen.getByText("3 workflow runs")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "All workflows" })).toBeInTheDocument();
    expect(screen.queryByText(/Showing runs (for|from)/)).toBeNull();

    // Custom SelectMenu filter controls replace all native <select> elements
    expect(container.querySelectorAll("select")).toHaveLength(0);

    const selectFilterOption = (filterLabel: string, optionLabel: string) => {
      fireEvent.click(screen.getByRole("button", { name: filterLabel }));
      const menu = screen.getByRole("menu", { name: filterLabel });
      fireEvent.click(within(menu).getByRole("menuitemradio", { name: optionLabel }));
    };

    // Dropdown filters: Workflow, Event, Status, Branch, Actor
    selectFilterOption("Filter by workflow", "Release");
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByTestId("workflow-run-row-run-2")).toBeInTheDocument();
    selectFilterOption("Filter by workflow", "All");

    selectFilterOption("Filter by event", "push");
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByTestId("workflow-run-row-run-1")).toBeInTheDocument();
    selectFilterOption("Filter by event", "All");

    selectFilterOption("Filter by status", "Failure");
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByTestId("workflow-run-row-run-3")).toBeInTheDocument();
    selectFilterOption("Filter by status", "All");

    selectFilterOption("Filter by branch", "feat/table-ui");
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByTestId("workflow-run-row-run-2")).toBeInTheDocument();
    selectFilterOption("Filter by branch", "All");

    selectFilterOption("Filter by actor", "Alice Dev");
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByTestId("workflow-run-row-run-1")).toBeInTheDocument();
    selectFilterOption("Filter by actor", "All");

    // Search filter
    fireEvent.change(screen.getByLabelText("Search runs"), { target: { value: "timeout" } });
    expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    expect(screen.getByTestId("workflow-run-row-run-3")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Search runs"), { target: { value: "" } });

    // Overflow menu on active run shows Cancel run
    const activeRow = screen.getByTestId("workflow-run-row-run-2");
    fireEvent.click(within(activeRow).getByRole("button", { name: /More actions/ }));
    expect(screen.getByRole("menuitem", { name: "View run details" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Cancel run" })).toBeInTheDocument();

    // Clicking title opens RunDetailView
    const firstRow = screen.getByTestId("workflow-run-row-run-1");
    fireEvent.click(within(firstRow).getByRole("button", { name: "Feat run: upgrade actions table" }));
    await waitFor(() => {
      expect(client.getWorkflowRun).toHaveBeenCalledWith("run-1");
    });
  });

  it("supports controlled selectedRunId, onSelectRun callbacks, and accessible run links (#167)", async () => {
    const sampleRun: WorkflowRun = {
      id: "run-42",
      tenant_id: "default",
      repo_id: "acme/demo",
      workflow_path: ".stravin/workflows/ci.yml",
      workflow_name: "CI",
      trigger_event: "push",
      ref_name: "refs/heads/main",
      commit_oid: "abcdef1234567890abcdef1234567890abcdef12",
      tree_oid: "1111111111111111111111111111111111111111",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      temporal_workflow_id: "wf-42",
      temporal_run_id: "tr-42",
      actor_id: "usr-alice",
      run_number: 42,
      commit_title: "feat(run): deep link support",
      actor_name: "Alice Dev",
      created_at: "2026-11-28T10:00:00Z",
      started_at: "2026-11-28T10:00:05Z",
      completed_at: "2026-11-28T10:01:05Z",
      updated_at: "2026-11-28T10:01:05Z",
    };

    const client = new StravinApiClient();
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue([sampleRun]);
    vi.spyOn(client, "getWorkflowRun").mockResolvedValue({
      run: sampleRun,
      jobs: sampleJobs,
    });
    vi.spyOn(client, "listRunArtifacts").mockResolvedValue([]);

    const onSelectRun = vi.fn();
    const { rerender } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage
          repoId="acme/demo"
          selectedRunId={null}
          onSelectRun={onSelectRun}
          buildRunUrl={(id) => `/acme/demo/actions/runs/${encodeURIComponent(id)}`}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("1 workflow runs")).toBeInTheDocument();
    });

    // Run title renders as a link when buildRunUrl is provided and triggers onSelectRun on click
    const runLink = screen.getByRole("link", { name: "Feat run: deep link support" });
    expect(runLink).toHaveAttribute("href", "/acme/demo/actions/runs/run-42");
    fireEvent.click(runLink);
    expect(onSelectRun).toHaveBeenCalledWith("run-42");

    // Overflow menu "View run details" also triggers onSelectRun
    onSelectRun.mockClear();
    const row = screen.getByTestId("workflow-run-row-run-42");
    fireEvent.click(within(row).getByRole("button", { name: /More actions/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "View run details" }));
    expect(onSelectRun).toHaveBeenCalledWith("run-42");

    // Passing selectedRunId immediately renders RunDetailView and Back calls onSelectRun(null)
    onSelectRun.mockClear();
    rerender(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage
          repoId="acme/demo"
          selectedRunId="run-42"
          onSelectRun={onSelectRun}
          buildRunUrl={(id) => `/acme/demo/actions/runs/${encodeURIComponent(id)}`}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(client.getWorkflowRun).toHaveBeenCalledWith("run-42");
    });
    const backBtn = await screen.findByRole("button", { name: /← Actions/i });
    fireEvent.click(backBtn);
    expect(onSelectRun).toHaveBeenCalledWith(null);
  });

  it("renders PR back button and invokes onBackFromRun when PR return context is provided (#194)", async () => {
    const sampleRun: WorkflowRun = {
      id: "run-42",
      tenant_id: "acme",
      repo_id: "acme/demo",
      workflow_path: ".stravin/workflows/ci.cue",
      workflow_name: "CI",
      trigger_event: "pull_request",
      ref_name: "refs/heads/feat/pr-back",
      commit_oid: "abcdef1234567890abcdef1234567890abcdef12",
      tree_oid: "1111111111111111111111111111111111111111",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      temporal_workflow_id: "wf-42",
      temporal_run_id: "tr-42",
      actor_id: "usr-alice",
      run_number: 42,
      commit_title: "feat(run): PR back link",
      actor_name: "Alice Dev",
      created_at: "2026-11-28T10:00:00Z",
      started_at: "2026-11-28T10:00:05Z",
      completed_at: "2026-11-28T10:01:05Z",
      updated_at: "2026-11-28T10:01:05Z",
    };

    const client = new StravinApiClient();
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue([sampleRun]);
    vi.spyOn(client, "getWorkflowRun").mockResolvedValue({
      run: sampleRun,
      jobs: sampleJobs,
    });
    vi.spyOn(client, "listRunArtifacts").mockResolvedValue([]);

    const onSelectRun = vi.fn();
    const onBackFromRun = vi.fn();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage
          repoId="acme/demo"
          selectedRunId="run-42"
          onSelectRun={onSelectRun}
          backLabel="← Pull Request #42"
          emptyBackLabel="← Back to Pull Request #42"
          onBackFromRun={onBackFromRun}
        />
      </AuthProvider>,
    );

    const prBackBtn = await screen.findByRole("button", { name: "← Pull Request #42" });
    expect(screen.queryByRole("button", { name: "← Actions" })).not.toBeInTheDocument();
    fireEvent.click(prBackBtn);
    expect(onBackFromRun).toHaveBeenCalledTimes(1);
    expect(onSelectRun).not.toHaveBeenCalled();
    unmount();

    // Error / not-found state uses emptyBackLabel and invokes onBackFromRun
    vi.spyOn(client, "getWorkflowRun").mockRejectedValue(new Error("run not found"));
    const onBackFromMissing = vi.fn();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage
          repoId="acme/demo"
          selectedRunId="run-missing"
          onSelectRun={onSelectRun}
          backLabel="← Pull Request #42"
          emptyBackLabel="← Back to Pull Request #42"
          onBackFromRun={onBackFromMissing}
        />
      </AuthProvider>,
    );

    const emptyBackBtn = await screen.findByRole("button", {
      name: "← Back to Pull Request #42",
    });
    fireEvent.click(emptyBackBtn);
    expect(onBackFromMissing).toHaveBeenCalledTimes(1);
  });

  it("renders CommitShaActions pill in ActionsPage rows and RunDetailView without browse link (#202)", async () => {
    const commitOid = "deadbeef1234567890abcdef1234567890abcdef";
    const run: WorkflowRun = {
      id: "run-sha-202",
      tenant_id: "t1",
      repo_id: "acme/demo",
      workflow_path: ".stravin/workflows/ci.yml",
      workflow_name: "CI",
      trigger_event: "push",
      ref_name: "refs/heads/main",
      commit_oid: commitOid,
      tree_oid: "tree-202",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      temporal_workflow_id: "wf-202",
      temporal_run_id: "tr-202",
      actor_id: "usr-alice",
      created_at: "2026-11-30T10:00:00Z",
      updated_at: "2026-11-30T10:01:00Z",
    };

    const client = new StravinApiClient({
      baseUrl: "",
      fetchImpl: vi.fn(async () =>
        new Response(JSON.stringify({ runs: [run] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    });

    const onSelectRun = vi.fn();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage repoId="acme/demo" onSelectRun={onSelectRun} />
      </AuthProvider>,
    );

    const shaLink = await screen.findByRole("link", { name: "deadbee" });
    expect(shaLink).toHaveAttribute("href", `/acme/demo/commit/${commitOid}`);
    const copyBtn = screen.getByRole("button", { name: "Copy full commit SHA" });
    expect(
      screen.queryByRole("link", { name: "Browse repository at this commit" }),
    ).not.toBeInTheDocument();

    fireEvent.click(copyBtn);
    expect(onSelectRun).not.toHaveBeenCalled();
    unmount();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RunDetailView
          runId={run.id}
          repoId="acme/demo"
          onBack={vi.fn()}
          initialRun={run}
          initialJobs={[]}
        />
      </AuthProvider>,
    );

    expect(screen.getByRole("link", { name: "deadbee" })).toHaveAttribute(
      "href",
      `/acme/demo/commit/${commitOid}`,
    );
    expect(screen.getByRole("button", { name: "Copy full commit SHA" })).toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: "Browse repository at this commit" }),
    ).not.toBeInTheDocument();
  });

  it("renders Run workflow button with unified h-8 toolbar height (#219)", async () => {
    const client = new StravinApiClient({
      baseUrl: "",
      fetchImpl: vi.fn(async () =>
        new Response(JSON.stringify({ runs: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage repoId="acme/demo" />
      </AuthProvider>,
    );

    const runWorkflowBtn = await screen.findByRole("button", { name: "Run workflow" });
    expect(runWorkflowBtn).toHaveClass(
      "h-8",
      "box-border",
      "inline-flex",
      "items-center",
      "border",
    );
  });

  it("renders a 16x16 sidebar filter icon for All workflows and every workflow item (#346)", async () => {
    const runs: WorkflowRun[] = [
      {
        id: "run-icon-1",
        tenant_id: "default",
        repo_id: "acme/demo",
        workflow_path: ".stravin/workflows/ci.cue",
        workflow_name: "CI",
        trigger_event: "push",
        ref_name: "refs/heads/main",
        commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        tree_oid: "1111111111111111111111111111111111111111",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        temporal_workflow_id: "wf-icon-1",
        temporal_run_id: "tr-icon-1",
        actor_id: "usr-alice",
        created_at: "2026-12-02T10:00:00Z",
        updated_at: "2026-12-02T10:01:00Z",
      },
      {
        id: "run-icon-2",
        tenant_id: "default",
        repo_id: "acme/demo",
        workflow_path: ".stravin/workflows/release.cue",
        workflow_name: "Release",
        trigger_event: "workflow_dispatch",
        ref_name: "refs/heads/main",
        commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
        tree_oid: "2222222222222222222222222222222222222222",
        status: "COMPLETED",
        conclusion: "SUCCESS",
        temporal_workflow_id: "wf-icon-2",
        temporal_run_id: "tr-icon-2",
        actor_id: "usr-alice",
        created_at: "2026-12-02T11:00:00Z",
        updated_at: "2026-12-02T11:01:00Z",
      },
    ];

    const client = new StravinApiClient();
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue(runs);

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage repoId="acme/demo" />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("workflow-run-row-run-icon-1")).toBeInTheDocument();

    const sidebar = screen.getByRole("complementary", { name: "Workflow navigation" });
    const buttons = within(sidebar).getAllByRole("button");
    expect(buttons).toHaveLength(3);

    for (const button of buttons) {
      const icon = button.querySelector("svg");
      expect(icon).not.toBeNull();
      expect(icon).toHaveAttribute("aria-hidden", "true");
      expect(icon).toHaveAttribute("viewBox", "0 0 16 16");
      expect(icon).toHaveClass("h-4", "w-4", "shrink-0");
      expect(icon?.parentElement).toHaveClass("flex", "min-w-0", "items-center", "gap-2");
    }

    const allBtn = within(sidebar).getByRole("button", { name: /All workflows/i });
    const ciBtn = within(sidebar).getByRole("button", { name: /CI/i });
    const releaseBtn = within(sidebar).getByRole("button", { name: /Release/i });

    expect(allBtn).toHaveAttribute("aria-current", "page");
    expect(allBtn).toHaveClass("text-text-primary");
    expect(ciBtn).not.toHaveAttribute("aria-current");
    expect(ciBtn).toHaveClass("text-text-muted");
    expect(releaseBtn).not.toHaveAttribute("aria-current");
    expect(releaseBtn).toHaveClass("text-text-muted");

    fireEvent.click(ciBtn);
    expect(ciBtn).toHaveAttribute("aria-current", "page");
    expect(ciBtn).toHaveClass("text-text-primary");
    expect(allBtn).not.toHaveAttribute("aria-current");
    expect(allBtn).toHaveClass("text-text-muted");
    expect(screen.getByTestId("workflow-run-row-run-icon-1")).toBeInTheDocument();
    expect(screen.queryByTestId("workflow-run-row-run-icon-2")).not.toBeInTheDocument();
  });

  it("shows workflow onboarding copy and primary action when no workflows are configured (#408)", async () => {
    const client = new StravinApiClient();
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue([]);
    vi.spyOn(client, "getRepoTree").mockRejectedValue(new Error("not found"));
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage repoId="acme/demo" onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(await screen.findByText("No workflows configured")).toBeInTheDocument();
    expect(screen.getByText(/\.stravin\/workflows\/\*\.yml/)).toBeInTheDocument();
    expect(screen.queryByText(/trigger a manual workflow_dispatch run/i)).not.toBeInTheDocument();

    const setupLink = screen.getByRole("link", { name: "Set up a workflow" });
    expect(setupLink).toHaveAttribute("href", "/acme/demo");
    fireEvent.click(setupLink);
    expect(onNavigate).toHaveBeenCalledWith("/acme/demo");
  });

  it("distinguishes configured workflows with zero runs from zero workflows and offers Run workflow action (#408)", async () => {
    const client = new StravinApiClient();
    vi.spyOn(client, "listWorkflowRuns").mockResolvedValue([]);
    vi.spyOn(client, "getRepoTree").mockResolvedValue({
      ref: "main",
      path: ".stravin/workflows",
      entries: [
        {
          name: "ci.yml",
          path: ".stravin/workflows/ci.yml",
          mode: "100644",
          type: "blob",
          oid: "1111111111111111111111111111111111111111",
          size_bytes: 256,
        },
      ],
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <ActionsPage repoId="acme/demo" />
      </AuthProvider>,
    );

    expect(await screen.findByText("No workflow runs yet")).toBeInTheDocument();
    expect(screen.getByText(/Push commits or trigger a manual workflow_dispatch run/i)).toBeInTheDocument();
    expect(screen.queryByText("No workflows configured")).not.toBeInTheDocument();

    const sidebar = screen.getByRole("complementary", { name: "Workflow navigation" });
    expect(within(sidebar).getByRole("button", { name: /ci/i })).toBeInTheDocument();
    expect(within(sidebar).queryByText("No workflows yet")).not.toBeInTheDocument();

    const runsSection = screen.getByRole("region", { name: "Workflow runs" });
    const runAction = within(runsSection).getByRole("button", { name: "Run workflow" });
    fireEvent.click(runAction);
    expect(screen.getByText("Manual workflow_dispatch")).toBeInTheDocument();
  });
});
