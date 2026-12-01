import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi, afterEach } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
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

const FULL_SHA = "e06924289ab34cd56ef7890123456789abcdef01";
const SHORT_SHA = FULL_SHA.slice(0, 7);

const samplePr: PullRequest = {
  id: "pr-182",
  tenant_id: "tenant-1",
  repo_id: "acme/widgets",
  number: 182,
  title: "feat: commit sha actions",
  description: "Adds commit link, copy SHA button, and browse tree icon.",
  state: "OPEN",
  author_id: "usr-ben",
  author_username: "benwart",
  source_branch: "feat/commit-actions",
  target_branch: "main",
  base_commit_oid: "0000000000000000000000000000000000000000",
  head_commit_oid: FULL_SHA,
  object_format: "sha1",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-11-28T10:00:00Z",
  updated_at: "2026-11-29T10:00:00Z",
};

const sampleCommit: VerifiedCommit = {
  oid: FULL_SHA,
  short_oid: SHORT_SHA,
  tree_oid: "t1",
  parent_oids: ["0000000000000000000000000000000000000000"],
  subject: "feat: add commit sha action group",
  author_name: "benwart",
  author_email: "ben@stravin.dev",
  author_time: "2026-11-29T08:30:00Z",
  committer_name: "benwart",
  committer_email: "ben@stravin.dev",
  committer_time: "2026-11-29T08:30:00Z",
  verified: true,
  verification_status: "VERIFIED",
  verification_reason: "valid signature",
};

function createClient(repoId: string): StravinApiClient {
  const prData: PullRequest = { ...samplePr, repo_id: repoId };
  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.endsWith("/diff")) {
      return new Response(JSON.stringify({ base_oid: "", head_oid: FULL_SHA, files: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({
          ref: "refs/heads/feat/commit-actions",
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
    if (url.endsWith(`/pulls/${prData.id}`)) {
      return new Response(
        JSON.stringify({ pull_request: prData, stack_members: [prData] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return new StravinApiClient({ baseUrl: "", fetchImpl });
}

describe("PRDetailView Commits tab SHA actions (#182)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("renders PR commit-scoped short-SHA and title links, copy-full-SHA button, and browse-tree link for single-org repo", async () => {
    const client = createClient("acme/widgets");

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-182"
          activeTab="commits"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const titleLink = await screen.findByRole("link", {
      name: "Feat add commit sha action group",
    });
    expect(titleLink).toHaveAttribute("href", `/acme/widgets/pulls/pr-182/commits/${FULL_SHA}`);

    const commitRow = titleLink.closest("li")!;
    const shaLink = within(commitRow).getByRole("link", { name: SHORT_SHA });
    expect(shaLink).toHaveAttribute("href", `/acme/widgets/pulls/pr-182/commits/${FULL_SHA}`);

    const copyBtn = within(commitRow).getByRole("button", { name: "Copy full commit SHA" });
    expect(copyBtn).toHaveAttribute("title", "Copy full commit SHA");

    const browseLink = within(commitRow).getByRole("link", {
      name: "Browse repository at this commit",
    });
    expect(browseLink).toHaveAttribute("title", "Browse repository at this commit");
    expect(browseLink).toHaveAttribute("href", `/acme/widgets/tree/${FULL_SHA}`);
  });

  it("uses nested-org /-/ PR commit-diff and tree URLs when repoId contains sub-organizations", async () => {
    const client = createClient("acme/eng/payments/ledger");

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/eng/payments/ledger"
          prId="pr-182"
          activeTab="commits"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const titleLink = await screen.findByRole("link", {
      name: "Feat add commit sha action group",
    });
    const commitRow = titleLink.closest("li")!;

    const shaLink = within(commitRow).getByRole("link", { name: SHORT_SHA });
    expect(shaLink).toHaveAttribute(
      "href",
      `/acme/eng/payments/ledger/-/pulls/pr-182/commits/${FULL_SHA}`,
    );

    const browseLink = within(commitRow).getByRole("link", {
      name: "Browse repository at this commit",
    });
    expect(browseLink).toHaveAttribute("href", `/acme/eng/payments/ledger/-/tree/${FULL_SHA}`);
  });

  it("copies full 40-char SHA to clipboard and shows temporary copied feedback", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const client = createClient("acme/widgets");

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-182"
          activeTab="commits"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const titleLink = await screen.findByRole("link", {
      name: "Feat add commit sha action group",
    });
    const copyBtn = within(titleLink.closest("li")!).getByRole("button", {
      name: "Copy full commit SHA",
    });
    vi.useFakeTimers();

    await act(async () => {
      fireEvent.click(copyBtn);
      await Promise.resolve();
    });

    expect(writeText).toHaveBeenCalledTimes(1);
    expect(writeText).toHaveBeenCalledWith(FULL_SHA);
    expect(copyBtn).toHaveAttribute("data-copied", "true");
    expect(copyBtn).toHaveAttribute("title", "Copied");

    act(() => {
      vi.advanceTimersByTime(1600);
    });

    expect(copyBtn).not.toHaveAttribute("data-copied", "true");
    expect(copyBtn).toHaveAttribute("title", "Copy full commit SHA");
  });

  it("renders unified CommitShaActions in PR Overview timeline commits (with browse) and Commit Signature sidebar (without browse)", async () => {
    const client = createClient("acme/widgets");

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/widgets"
          prId="pr-182"
          activeTab="overview"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const timelineItems = await screen.findAllByTestId("pr-timeline-item");
    const timelineItem = timelineItems.find((item) =>
      item.textContent?.includes("add commit sha action group"),
    )!;
    expect(timelineItem).toBeDefined();
    expect(within(timelineItem).getByRole("link", { name: SHORT_SHA })).toHaveAttribute(
      "href",
      `/acme/widgets/pulls/pr-182/commits/${FULL_SHA}`,
    );
    expect(
      within(timelineItem).getByRole("button", { name: "Copy full commit SHA" }),
    ).toBeInTheDocument();
    expect(
      within(timelineItem).getByRole("link", { name: "Browse repository at this commit" }),
    ).toHaveAttribute("href", `/acme/widgets/tree/${FULL_SHA}`);

    // Commit Signature sidebar renders HEAD pill without browse link
    const headLabel = screen.getAllByText("HEAD")[0]!;
    const sidebarRow = headLabel.parentElement!;
    expect(
      within(sidebarRow).getByRole("link", { name: SHORT_SHA, hidden: true }),
    ).toHaveAttribute("href", `/acme/widgets/pulls/pr-182/commits/${FULL_SHA}`);
    expect(
      within(sidebarRow).getByRole("button", { name: "Copy full commit SHA", hidden: true }),
    ).toBeInTheDocument();
    expect(
      within(sidebarRow).queryByRole("link", {
        name: "Browse repository at this commit",
        hidden: true,
      }),
    ).not.toBeInTheDocument();
  });
});
