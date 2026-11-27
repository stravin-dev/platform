import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type LogChunk,
  type RunArtifact,
  type SessionUser,
  type WorkflowJob,
} from "@stravin/ui";
import { ArtifactsPanel, DagCanvas, LogViewer, parseAnsiSegments } from "./index";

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
});
