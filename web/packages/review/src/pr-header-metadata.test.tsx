import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type PullRequest,
  type SessionUser,
  type VerifiedCommit,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";

const authedSession: SessionUser = {
  authenticated: true,
  user_id: "usr-ben",
  username: "benwart",
  tenant_id: "tenant-1",
};

const sampleCommit: VerifiedCommit = {
  oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  short_oid: "aaaaaaa",
  tree_oid: "t1",
  parent_oids: ["0000000000000000000000000000000000000000"],
  subject: "feat: first commit",
  author_name: "benwart",
  author_email: "ben@stravin.dev",
  author_time: "2026-11-30T10:00:00Z",
  committer_name: "benwart",
  committer_email: "ben@stravin.dev",
  committer_time: "2026-11-30T10:00:00Z",
  verified: true,
  verification_status: "VERIFIED",
  verification_reason: "valid signature",
};

interface DiffFileFixture {
  path: string;
  additions: number;
  deletions: number;
}

function createClient(options: {
  repoId: string;
  sourceBranch?: string;
  targetBranch?: string;
  fullDiffFiles?: DiffFileFixture[];
  commitDiffFiles?: DiffFileFixture[];
}): { client: StravinApiClient; pr: PullRequest } {
  const pr: PullRequest = {
    id: "pr-199",
    tenant_id: "tenant-1",
    repo_id: options.repoId,
    number: 199,
    title: "feat(review): PR header branch links and diffstat",
    description: "Updates PR detail header metadata strip.",
    state: "OPEN",
    author_id: "usr-ben",
    author_username: "benwart",
    source_branch: options.sourceBranch ?? "crew/stravin-bot/feat-188-conventional-commit-titles",
    target_branch: options.targetBranch ?? "main",
    base_commit_oid: "0000000000000000000000000000000000000000",
    head_commit_oid: sampleCommit.oid,
    object_format: "sha1",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-11-30T10:00:00Z",
    updated_at: "2026-11-30T10:00:00Z",
  };

  const fullFiles = options.fullDiffFiles ?? [
    { path: "web/packages/review/src/PRDetailView.tsx", additions: 500, deletions: 40 },
    { path: "web/packages/review/src/pr-header-metadata.test.tsx", additions: 59, deletions: 11 },
  ];
  const commitFiles = options.commitDiffFiles ?? [
    { path: "web/packages/review/src/PRDetailView.tsx", additions: 10, deletions: 2 },
  ];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/diff")) {
      const files = url.includes("commit=") ? commitFiles : fullFiles;
      return new Response(
        JSON.stringify({
          base_oid: pr.base_commit_oid,
          head_oid: pr.head_commit_oid,
          files: files.map((f) => ({
            path: f.path,
            old_path: f.path,
            change_kind: "modify",
            additions: f.additions,
            deletions: f.deletions,
            patch: "@@ -1,1 +1,1 @@\n-old\n+new\n",
          })),
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({
          ref: pr.source_branch,
          total_commits: 1,
          commits: [sampleCommit],
          has_more: false,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.endsWith("/reviews")) {
      return new Response(JSON.stringify({ reviews: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith("/comments")) {
      return new Response(JSON.stringify({ comments: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/runs")) {
      return new Response(JSON.stringify({ runs: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith("/signature")) {
      return new Response(JSON.stringify({ status: "VERIFIED" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.endsWith(`/pulls/${pr.id}`)) {
      return new Response(
        JSON.stringify({ pull_request: pr, stack_members: [pr] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return { client: new StravinApiClient({ baseUrl: "", fetchImpl }), pr };
}

describe("PRDetailView header metadata (#199)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("renders target <- source linked branches and +/- diffstat with 5-block bar for standard repos", async () => {
    const { client, pr } = createClient({ repoId: "acme/platform" });

    render(
      <ThemeProvider>
        <AuthProvider initialSession={authedSession} client={client}>
          <PRDetailView repoId={pr.repo_id} prId={pr.id} onBack={() => {}} onSelectPr={() => {}} />
        </AuthProvider>
      </ThemeProvider>,
    );

    const targetLink = await screen.findByRole("link", { name: "main" });
    const sourceLink = screen.getByRole("link", {
      name: "crew/stravin-bot/feat-188-conventional-commit-titles",
    });

    expect(targetLink).toHaveAttribute("href", "/acme/platform/tree/main");
    expect(sourceLink).toHaveAttribute(
      "href",
      "/acme/platform/tree/crew/stravin-bot/feat-188-conventional-commit-titles",
    );

    // Target branch appears before the ← arrow, which appears before source branch.
    const arrow = screen.getByText("←");
    expect(
      Boolean(targetLink.compareDocumentPosition(arrow) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
    expect(
      Boolean(arrow.compareDocumentPosition(sourceLink) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);

    // Header shows +559 -51 and 5-block diffstat bar (4 addition, 0 deletion, 1 neutral) instead of "N files changed".
    const diffstat = await screen.findByTestId("pr-header-diffstat");
    expect(diffstat).toHaveTextContent("+559");
    expect(diffstat).toHaveTextContent("-51");
    expect(screen.queryByText(/2 files changed/i)).not.toBeInTheDocument();

    const blocks = screen
      .getByTestId("pr-header-diffstat-bar")
      .querySelectorAll("[data-diffstat-block]");
    expect(blocks).toHaveLength(5);
    expect(Array.from(blocks).map((b) => b.getAttribute("data-diffstat-block"))).toEqual([
      "addition",
      "addition",
      "addition",
      "addition",
      "neutral",
    ]);

    // Tab bar keeps the "Files Changed (N)" badge.
    expect(screen.getByRole("tab", { name: "Files Changed (2)" })).toBeInTheDocument();
  });

  it("builds nested-org /-/tree/{branch} links and strips refs/heads/ prefixes", async () => {
    const { client, pr } = createClient({
      repoId: "acme/platform/core",
      targetBranch: "refs/heads/main",
      sourceBranch: "refs/heads/feat/nested-branch",
    });

    render(
      <ThemeProvider>
        <AuthProvider initialSession={authedSession} client={client}>
          <PRDetailView repoId={pr.repo_id} prId={pr.id} onBack={() => {}} onSelectPr={() => {}} />
        </AuthProvider>
      </ThemeProvider>,
    );

    const targetLink = await screen.findByRole("link", { name: "main" });
    const sourceLink = screen.getByRole("link", { name: "feat/nested-branch" });

    expect(targetLink).toHaveAttribute("href", "/acme/platform/core/-/tree/main");
    expect(sourceLink).toHaveAttribute(
      "href",
      "/acme/platform/core/-/tree/feat/nested-branch",
    );
  });

  it("copies source branch name to clipboard and shows temporary copied feedback", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const { client, pr } = createClient({
      repoId: "acme/platform",
      sourceBranch: "feat/copy-me",
    });

    render(
      <ThemeProvider>
        <AuthProvider initialSession={authedSession} client={client}>
          <PRDetailView repoId={pr.repo_id} prId={pr.id} onBack={() => {}} onSelectPr={() => {}} />
        </AuthProvider>
      </ThemeProvider>,
    );

    const copyBtn = await screen.findByRole("button", { name: "Copy source branch name" });
    expect(copyBtn).not.toHaveAttribute("data-copied");

    vi.useFakeTimers();
    await act(async () => {
      fireEvent.click(copyBtn);
    });

    expect(writeText).toHaveBeenCalledWith("feat/copy-me");
    expect(copyBtn).toHaveAttribute("data-copied", "true");
    expect(copyBtn).toHaveAttribute("title", "Copied");

    act(() => {
      vi.advanceTimersByTime(1600);
    });
    expect(copyBtn).not.toHaveAttribute("data-copied");
    expect(copyBtn).toHaveAttribute("title", "Copy source branch name");
  });

  it("keeps full PR diffstat in the header when Files Changed is scoped to a single commit", async () => {
    const { client, pr } = createClient({
      repoId: "acme/platform",
      fullDiffFiles: [{ path: "a.ts", additions: 100, deletions: 20 }],
      commitDiffFiles: [{ path: "a.ts", additions: 5, deletions: 1 }],
    });

    render(
      <ThemeProvider>
        <AuthProvider initialSession={authedSession} client={client}>
          <PRDetailView repoId={pr.repo_id} prId={pr.id} onBack={() => {}} onSelectPr={() => {}} />
        </AuthProvider>
      </ThemeProvider>,
    );

    const diffstat = await screen.findByTestId("pr-header-diffstat");
    expect(diffstat).toHaveTextContent("+100");
    expect(diffstat).toHaveTextContent("-20");

    // Switch to Commits tab and click commit SHA to scope diff to single commit.
    fireEvent.click(screen.getByRole("tab", { name: "Commits (1)" }));
    const commitLinks = await screen.findAllByRole("link", { name: sampleCommit.short_oid });
    fireEvent.click(commitLinks[0]!);

    // Wait for single-commit banner to appear, confirming scoped diff loaded.
    await screen.findByTestId("single-commit-banner");

    // PR header diffstat still reflects the full PR (+100 -20), not the single commit (+5 -1).
    expect(screen.getByTestId("pr-header-diffstat")).toHaveTextContent("+100");
    expect(screen.getByTestId("pr-header-diffstat")).toHaveTextContent("-20");
  });

  it("renders PR state badge in the header without a duplicate signature VerifiedBadge (#201)", async () => {
    const { client, pr } = createClient({ repoId: "acme/platform" });

    render(
      <AuthProvider initialSession={authedSession} client={client}>
        <PRDetailView repoId={pr.repo_id} prId={pr.id} onBack={() => {}} onSelectPr={() => {}} />
      </AuthProvider>,
    );

    const backButton = await screen.findByRole("button", { name: "← Pull Requests" });
    const headerBadgeRow = backButton.parentElement!;

    expect(within(headerBadgeRow).getByText("OPEN")).toBeInTheDocument();
    expect(
      within(headerBadgeRow).queryByText(/^(Verified|Unverified|Invalid Sig|Unknown Key|Key Expired|Email Mismatch)$/i),
    ).not.toBeInTheDocument();

    // Sidebar Commit Signature panel remains intact.
    const signatureHeadings = screen.getAllByText("Commit Signature");
    expect(signatureHeadings.length).toBeGreaterThan(0);
    for (const heading of signatureHeadings) {
      const signaturePanel = heading.closest("section") ?? heading.parentElement!.parentElement!;
      expect(within(signaturePanel).getByText("Verified")).toBeInTheDocument();
    }
  });

  it("applies symmetric vertical spacing between the back/status row and PR title (#221)", async () => {
    const { client, pr } = createClient({ repoId: "acme/platform" });

    render(
      <ThemeProvider>
        <AuthProvider initialSession={authedSession} client={client}>
          <PRDetailView repoId={pr.repo_id} prId={pr.id} onBack={() => {}} onSelectPr={() => {}} />
        </AuthProvider>
      </ThemeProvider>,
    );

    const heading = await screen.findByRole("heading", { level: 1 });
    const headerColumn = heading.parentElement!;
    const metadataRow = heading.nextElementSibling as HTMLElement;

    expect(headerColumn).not.toHaveClass("space-y-2");
    expect(heading).toHaveClass("mt-5");
    expect(metadataRow).toHaveClass("mt-2");
  });
});
