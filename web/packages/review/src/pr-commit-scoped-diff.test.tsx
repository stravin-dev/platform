import "@testing-library/jest-dom/vitest";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

beforeAll(() => {
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class ResizeObserver {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
  if (typeof globalThis.IntersectionObserver === "undefined") {
    globalThis.IntersectionObserver = class IntersectionObserver {
      root = null;
      rootMargin = "";
      thresholds = [];
      observe() {}
      unobserve() {}
      disconnect() {}
      takeRecords() {
        return [];
      }
    };
  }
});
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type BackendDiffResponse,
  type PullRequest,
  type ReviewItem,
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

const BASE_SHA = "0000000000000000000000000000000000000000";
const SHA_1 = "1111111111111111111111111111111111111111";
const SHA_2 = "2222222222222222222222222222222222222222";
const SHA_3 = "3489f0b333333333333333333333333333333333";

const samplePr: PullRequest = {
  id: "pr-186",
  tenant_id: "tenant-1",
  repo_id: "acme/widgets",
  number: 186,
  title: "feat: commit-scoped PR diff",
  description: "Adds commit selector and context banner.",
  state: "OPEN",
  author_id: "usr-ben",
  author_username: "benwart",
  source_branch: "feat/commit-diff",
  target_branch: "main",
  base_commit_oid: BASE_SHA,
  head_commit_oid: SHA_3,
  object_format: "sha1",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-11-28T10:00:00Z",
  updated_at: "2026-11-29T12:00:00Z",
};

// Newest-first (matching backend ListPRCommits).
const sampleCommits: VerifiedCommit[] = [
  {
    oid: SHA_3,
    short_oid: SHA_3.slice(0, 7),
    tree_oid: "t3",
    parent_oids: [SHA_2],
    subject: "fix(code,web): viewport-height scrollable file tree",
    body: "Ensures long directory trees scroll independently.",
    author_name: "benwart",
    author_email: "ben@stravin.dev",
    author_time: "2026-11-29T12:00:00Z",
    committer_name: "benwart",
    committer_email: "ben@stravin.dev",
    committer_time: "2026-11-29T12:00:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
  {
    oid: SHA_2,
    short_oid: SHA_2.slice(0, 7),
    tree_oid: "t2",
    parent_oids: [SHA_1],
    subject: "feat(review): add commit picker dialog",
    author_name: "alice",
    author_email: "alice@stravin.dev",
    author_time: "2026-11-29T10:00:00Z",
    committer_name: "alice",
    committer_email: "alice@stravin.dev",
    committer_time: "2026-11-29T10:00:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
  {
    oid: SHA_1,
    short_oid: SHA_1.slice(0, 7),
    tree_oid: "t1",
    parent_oids: [BASE_SHA],
    subject: "chore: scaffold diff scope state",
    author_name: "benwart",
    author_email: "ben@stravin.dev",
    author_time: "2026-11-29T08:00:00Z",
    committer_name: "benwart",
    committer_email: "ben@stravin.dev",
    committer_time: "2026-11-29T08:00:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
];

function createScopedDiffClient(options?: { reviews?: ReviewItem[] }) {
  const diffUrls: string[] = [];
  const reviews = options?.reviews ?? [];

  const diffByQuery = (url: string): BackendDiffResponse => {
    const qIdx = url.indexOf("?");
    const params = new URLSearchParams(qIdx >= 0 ? url.slice(qIdx + 1) : "");
    const commit = params.get("commit");
    const baseOid = params.get("base_oid");
    const headOid = params.get("head_oid");

    if (commit === SHA_3) {
      return {
        base_oid: SHA_2,
        head_oid: SHA_3,
        files: [
          {
            path: "web/packages/code/src/code.test.tsx",
            change_kind: "modify",
            mime_type: "text/plain",
            is_binary: false,
            old_size_bytes: 100,
            new_size_bytes: 562,
            additions: 473,
            deletions: 11,
            hunks: [],
          },
        ],
      };
    }
    if (commit === SHA_2) {
      return {
        base_oid: SHA_1,
        head_oid: SHA_2,
        files: [
          {
            path: "web/packages/review/src/PRCommitScopeControls.tsx",
            change_kind: "add",
            mime_type: "text/plain",
            is_binary: false,
            old_size_bytes: 0,
            new_size_bytes: 300,
            additions: 80,
            deletions: 0,
            hunks: [],
          },
        ],
      };
    }
    if (commit === SHA_1) {
      return {
        base_oid: BASE_SHA,
        head_oid: SHA_1,
        files: [
          {
            path: "internal/review/service.go",
            change_kind: "modify",
            mime_type: "text/plain",
            is_binary: false,
            old_size_bytes: 100,
            new_size_bytes: 140,
            additions: 15,
            deletions: 2,
            hunks: [],
          },
        ],
      };
    }
    if (baseOid && headOid) {
      return {
        base_oid: baseOid,
        head_oid: headOid,
        files: [
          {
            path: "web/packages/review/src/PRCommitScopeControls.tsx",
            change_kind: "add",
            mime_type: "text/plain",
            is_binary: false,
            old_size_bytes: 0,
            new_size_bytes: 300,
            additions: 80,
            deletions: 0,
            hunks: [],
          },
          {
            path: "web/packages/code/src/code.test.tsx",
            change_kind: "modify",
            mime_type: "text/plain",
            is_binary: false,
            old_size_bytes: 100,
            new_size_bytes: 562,
            additions: 473,
            deletions: 11,
            hunks: [],
          },
        ],
      };
    }
    return {
      base_oid: BASE_SHA,
      head_oid: SHA_3,
      files: [
        {
          path: "internal/review/service.go",
          change_kind: "modify",
          mime_type: "text/plain",
          is_binary: false,
          old_size_bytes: 100,
          new_size_bytes: 140,
          additions: 15,
          deletions: 2,
          hunks: [],
        },
        {
          path: "web/packages/review/src/PRCommitScopeControls.tsx",
          change_kind: "add",
          mime_type: "text/plain",
          is_binary: false,
          old_size_bytes: 0,
          new_size_bytes: 300,
          additions: 80,
          deletions: 0,
          hunks: [],
        },
        {
          path: "web/packages/code/src/code.test.tsx",
          change_kind: "modify",
          mime_type: "text/plain",
          is_binary: false,
          old_size_bytes: 100,
          new_size_bytes: 562,
          additions: 473,
          deletions: 11,
          hunks: [],
        },
      ],
    };
  };

  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/diff")) {
      diffUrls.push(url);
      return new Response(JSON.stringify(diffByQuery(url)), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({
          ref: "refs/heads/feat/commit-diff",
          total_commits: sampleCommits.length,
          commits: sampleCommits,
          has_more: false,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.endsWith("/reviews")) {
      return new Response(JSON.stringify({ reviews }), {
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
    if (url.endsWith("/pulls/pr-186")) {
      return new Response(
        JSON.stringify({ pull_request: samplePr, stack_members: [samplePr] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
    diffUrls,
  };
}

describe("PRDetailView commit-scoped Files Changed viewer (#186)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("opens commit selector dialog, supports Cancel/Save, single-commit banner, Prev/Next, Browse files, and copy SHA", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const { client, diffUrls } = createScopedDiffClient();
    render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId="acme/widgets"
            prId="pr-186"
            activeTab="files"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    const trigger = await screen.findByTestId("commit-scope-trigger");
    expect(trigger).toHaveTextContent("All commits");
    await screen.findByText("3 changed files");

    // Open picker and verify "No previous review found" disabled option + Cancel discards selection
    fireEvent.click(trigger);
    const dialog = screen.getByTestId("commit-scope-dialog");
    expect(within(dialog).getByText("Select commits to view")).toBeInTheDocument();
    const sinceReviewBtn = within(dialog).getByRole("button", {
      name: /Changes since your last review/i,
    });
    expect(sinceReviewBtn).toBeDisabled();
    expect(within(dialog).getByText("No previous review found")).toBeInTheDocument();

    const checkboxes = within(dialog).getAllByRole("checkbox");
    expect(checkboxes).toHaveLength(3);
    fireEvent.click(checkboxes[0]!);
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByTestId("commit-scope-dialog")).not.toBeInTheDocument();
    expect(trigger).toHaveTextContent("All commits");

    // Re-open, select newest commit (SHA_3), and Save
    fireEvent.click(trigger);
    const dialog2 = screen.getByTestId("commit-scope-dialog");
    fireEvent.click(within(dialog2).getAllByRole("checkbox")[0]!);
    fireEvent.click(within(dialog2).getByRole("button", { name: "Save" }));

    expect(trigger).toHaveTextContent("Commit 3489f0b");
    const banner = await screen.findByTestId("single-commit-banner");
    expect(within(banner).getByText("viewport-height scrollable file tree")).toBeInTheDocument();
    expect(within(banner).getByText(sampleCommits[0]!.body!)).toBeInTheDocument();
    expect(within(banner).getByRole("link", { name: /Browse files/i })).toHaveAttribute(
      "href",
      `/acme/widgets/tree/${SHA_3}`,
    );

    await waitFor(() => {
      expect(diffUrls.some((u) => u.includes(`commit=${SHA_3}`))).toBe(true);
    });
    expect(within(banner).getByText("+473")).toBeInTheDocument();
    expect(within(banner).getByText("-11")).toBeInTheDocument();

    // At newest commit: Next is disabled, Prev is enabled
    const prevBtn = within(banner).getByRole("button", { name: /Prev/i });
    const nextBtn = within(banner).getByRole("button", { name: /Next/i });
    expect(prevBtn).not.toBeDisabled();
    expect(nextBtn).toBeDisabled();

    // Copy full SHA button works
    const copyBtn = within(banner).getByRole("button", { name: "Copy full commit SHA" });
    await act(async () => {
      fireEvent.click(copyBtn);
      await Promise.resolve();
    });
    expect(writeText).toHaveBeenCalledWith(SHA_3);
    expect(copyBtn).toHaveAttribute("data-copied", "true");

    // Step Prev -> SHA_2, then Prev -> SHA_1 (where Prev is disabled, Next is enabled)
    fireEvent.click(prevBtn);
    await waitFor(() => {
      expect(trigger).toHaveTextContent(`Commit ${SHA_2.slice(0, 7)}`);
    });
    expect(
      within(screen.getByTestId("single-commit-banner")).getByText("add commit picker dialog"),
    ).toBeInTheDocument();

    fireEvent.click(within(screen.getByTestId("single-commit-banner")).getByRole("button", { name: /Prev/i }));
    await waitFor(() => {
      expect(trigger).toHaveTextContent(`Commit ${SHA_1.slice(0, 7)}`);
    });
    const oldestBanner = screen.getByTestId("single-commit-banner");
    expect(within(oldestBanner).getByRole("button", { name: /Prev/i })).toBeDisabled();
    expect(within(oldestBanner).getByRole("button", { name: /Next/i })).not.toBeDisabled();
  });

  it("supports contiguous multi-commit range selection and Show all changes reset", async () => {
    const { client, diffUrls } = createScopedDiffClient();
    render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId="acme/widgets"
            prId="pr-186"
            activeTab="files"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    const trigger = await screen.findByTestId("commit-scope-trigger");
    await screen.findByText("3 changed files");

    fireEvent.click(trigger);
    const dialog = screen.getByTestId("commit-scope-dialog");
    const checkboxes = within(dialog).getAllByRole("checkbox");
    // Select SHA_3 (index 0) and SHA_2 (index 1) -> contiguous 2-commit range (base = SHA_1, head = SHA_3)
    fireEvent.click(checkboxes[0]!);
    fireEvent.click(checkboxes[1]!);
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(trigger).toHaveTextContent("2 commits");
    const rangeBanner = await screen.findByTestId("commit-range-banner");
    expect(within(rangeBanner).getByText("Showing changes from 2 commits")).toBeInTheDocument();

    await waitFor(() => {
      expect(
        diffUrls.some((u) => u.includes(`base_oid=${SHA_1}`) && u.includes(`head_oid=${SHA_3}`)),
      ).toBe(true);
    });

    fireEvent.click(within(rangeBanner).getByRole("button", { name: "Show all changes" }));
    expect(trigger).toHaveTextContent("All commits");
    expect(screen.queryByTestId("commit-range-banner")).not.toBeInTheDocument();
  });

  it("enables Changes since your last review when current user has an earlier review", async () => {
    const priorReview: ReviewItem = {
      id: "rev-1",
      tenant_id: "tenant-1",
      pull_request_id: "pr-186",
      reviewer_id: "usr-ben",
      reviewer_username: "benwart",
      decision: "COMMENTED",
      summary: "Looks good so far",
      created_at: "2026-11-29T09:00:00Z", // before SHA_2 (10:00) and SHA_3 (12:00)
    };
    const { client } = createScopedDiffClient({ reviews: [priorReview] });

    render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId="acme/widgets"
            prId="pr-186"
            activeTab="files"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    const trigger = await screen.findByTestId("commit-scope-trigger");
    await screen.findByText("3 changed files");

    fireEvent.click(trigger);
    const dialog = screen.getByTestId("commit-scope-dialog");
    const sinceReviewBtn = within(dialog).getByRole("button", {
      name: /Changes since your last review/i,
    });
    expect(sinceReviewBtn).not.toBeDisabled();
    fireEvent.click(sinceReviewBtn);
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(trigger).toHaveTextContent("2 commits");
  });

  it("navigates from Commits tab commit title or short-SHA link directly to commit-scoped Files Changed view", async () => {
    const { client, diffUrls } = createScopedDiffClient();
    render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId="acme/widgets"
            prId="pr-186"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    fireEvent.click(await screen.findByRole("tab", { name: /^Commits/i }));
    const titleLink = await screen.findByRole("link", {
      name: "Feat review: add commit picker dialog",
    });
    expect(titleLink).toHaveAttribute("href", `/acme/widgets/pulls/pr-186/commits/${SHA_2}`);

    fireEvent.click(titleLink);

    expect(screen.getByRole("tab", { name: /^Files Changed/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByTestId("commit-scope-trigger")).toHaveTextContent(
      `Commit ${SHA_2.slice(0, 7)}`,
    );
    await waitFor(() => {
      expect(diffUrls.some((u) => u.includes(`commit=${SHA_2}`))).toBe(true);
    });
  });
});
