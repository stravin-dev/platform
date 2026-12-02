import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type InlineComment,
  type PRState,
  type PullRequest,
  type ReviewItem,
  type SessionUser,
  type VerifiedCommit,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import {
  PRActivityIcon,
  resolveActivityIconKind,
  resolveReviewIconKind,
  type PRActivityIconKind,
} from "./PRActivityIcons";

const authedSession: SessionUser = {
  authenticated: true,
  user_id: "usr-ben",
  username: "benwart",
  tenant_id: "tenant-1",
};

interface MockPrFixtureOptions {
  state?: PRState;
  commits?: VerifiedCommit[];
  reviews?: ReviewItem[];
  comments?: InlineComment[];
}

function createActivityIconsTestClient(options: MockPrFixtureOptions = {}) {
  const pr: PullRequest = {
    id: "pr-275",
    tenant_id: "tenant-1",
    repo_id: "acme/platform",
    number: 275,
    title: "feat(review): add event icons to PR activity timeline",
    description: "Verify timeline event icons.",
    state: options.state ?? "OPEN",
    author_id: "usr-ben",
    author_username: "benwart",
    source_branch: "feat/pr-activity-icons-275",
    target_branch: "main",
    base_commit_oid: "0000000000000000000000000000000000000000",
    head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    object_format: "sha1",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-12-01T15:00:00Z",
    updated_at: "2026-12-01T17:00:00Z",
  };

  const commits = options.commits ?? [];
  const reviews = options.reviews ?? [];
  const comments = options.comments ?? [];

  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/diff")) {
      return new Response(
        JSON.stringify({ base_oid: pr.base_commit_oid, head_oid: pr.head_commit_oid, files: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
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
      return new Response(JSON.stringify({ reviews }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/comments")) {
      return new Response(JSON.stringify({ comments }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/workflows/runs")) {
      return new Response(JSON.stringify({ runs: [] }), {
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
    if (url.includes("/pulls/")) {
      return new Response(JSON.stringify({ pull_request: pr, stack_members: [pr] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({}), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });

  const client = new StravinApiClient({
    baseUrl: "http://localhost:8080",
    fetchImpl: fetchImpl as unknown as typeof fetch,
  });

  return { client, pr };
}

function renderPRDetail(client: StravinApiClient, prId = "pr-275") {
  return render(
    <ThemeProvider>
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/platform"
          prId={prId}
          onBack={() => {}}
          onSelectPr={() => {}}
        />
      </AuthProvider>
    </ThemeProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("PRActivityIcon helper", () => {
  const allKinds: PRActivityIconKind[] = [
    "commit",
    "opened",
    "merged",
    "closed",
    "reopened",
    "review-approved",
    "review-changes-requested",
    "review-commented",
  ];

  it.each(allKinds)("renders accessible 16x16 SVG for %s", (kind) => {
    render(<PRActivityIcon kind={kind} />);
    const icon = screen.getByTestId(`pr-activity-icon-${kind}`);
    expect(icon).toHaveAttribute("aria-hidden", "true");
    const svg = icon.querySelector("svg");
    expect(svg).not.toBeNull();
    expect(svg).toHaveAttribute("aria-hidden", "true");
    expect(svg).toHaveAttribute("width", "16");
    expect(svg).toHaveAttribute("height", "16");
  });

  it("renders horizontal git-commit node SVG (--o--) for commit kind", () => {
    render(<PRActivityIcon kind="commit" />);
    const icon = screen.getByTestId("pr-activity-icon-commit");
    expect(icon.querySelector("circle")).not.toBeNull();
    expect(icon.querySelector("path")).not.toBeNull();
  });

  it("maps review decisions and returns null for comment/thread items", () => {
    expect(resolveReviewIconKind("APPROVED")).toBe("review-approved");
    expect(resolveReviewIconKind("CHANGES_REQUESTED")).toBe("review-changes-requested");
    expect(resolveReviewIconKind("COMMENTED")).toBe("review-commented");

    expect(
      resolveActivityIconKind({
        kind: "state",
        id: "state:reopened",
        timestamp: "2026-12-01T16:00:00Z",
        timestampMs: Date.parse("2026-12-01T16:00:00Z"),
        event: "reopened",
        actor: "benwart",
      }),
    ).toBe("reopened");

    expect(
      resolveActivityIconKind({
        kind: "comment",
        id: "comment:c1",
        timestamp: "2026-12-01T16:00:00Z",
        timestampMs: Date.parse("2026-12-01T16:00:00Z"),
        comment: {
          id: "c1",
          tenant_id: "tenant-1",
          pull_request_id: "pr-275",
          thread_id: "t1",
          author_id: "usr-ben",
          author_username: "benwart",
          file_path: "",
          line_number: 0,
          commit_oid: "aaa",
          body: "Standard comment",
          resolved: false,
          outdated: false,
          created_at: "2026-12-01T16:00:00Z",
        },
      }),
    ).toBeNull();
  });
});

describe("PRDetailView Activity timeline icons (#275)", () => {
  it("renders commit, opened, merged, and review icons while omitting icons on standard comments", async () => {
    const commit: VerifiedCommit = {
      oid: "1111111111111111111111111111111111111111",
      short_oid: "1111111",
      tree_oid: "2222222222222222222222222222222222222222",
      author_name: "benwart",
      author_email: "benwart@users.noreply.stravin.local",
      author_time: "2026-12-01T15:30:00Z",
      committer_name: "benwart",
      committer_email: "benwart@users.noreply.stravin.local",
      committer_time: "2026-12-01T15:30:00Z",
      subject: "feat(review): add timeline icons",
      parent_oids: ["0000000000000000000000000000000000000000"],
      verified: true,
      verification_status: "VERIFIED",
      verification_reason: "valid signature",
    };

    const reviews: ReviewItem[] = [
      {
        id: "rev-approved",
        tenant_id: "tenant-1",
        pull_request_id: "pr-275",
        reviewer_id: "usr-alice",
        reviewer_username: "alice",
        decision: "APPROVED",
        summary: "Looks great!",
        created_at: "2026-12-01T16:00:00Z",
      },
      {
        id: "rev-changes",
        tenant_id: "tenant-1",
        pull_request_id: "pr-275",
        reviewer_id: "usr-bob",
        reviewer_username: "bob",
        decision: "CHANGES_REQUESTED",
        summary: "Please adjust spacing.",
        created_at: "2026-12-01T15:45:00Z",
      },
      {
        id: "rev-commented",
        tenant_id: "tenant-1",
        pull_request_id: "pr-275",
        reviewer_id: "usr-carol",
        reviewer_username: "carol",
        decision: "COMMENTED",
        summary: "Left a note.",
        created_at: "2026-12-01T15:40:00Z",
      },
    ];

    const comments: InlineComment[] = [
      {
        id: "comment-conv-1",
        tenant_id: "tenant-1",
        pull_request_id: "pr-275",
        thread_id: "thread-conv-1",
        author_id: "usr-ben",
        author_username: "benwart",
        file_path: "",
        line_number: 0,
        commit_oid: commit.oid,
        body: "This is a standard PR conversation comment.",
        resolved: false,
        outdated: false,
        created_at: "2026-12-01T16:15:00Z",
      },
    ];

    const { client } = createActivityIconsTestClient({
      state: "MERGED",
      commits: [commit],
      reviews,
      comments,
    });

    renderPRDetail(client);

    const timeline = await screen.findByTestId("pr-overview-timeline");
    const items = within(timeline).getAllByTestId("pr-timeline-item");

    const byActivityId = (id: string) => {
      const match = items.find((el) => el.getAttribute("data-activity-id") === id);
      expect(match, `expected timeline item ${id}`).toBeDefined();
      return match!;
    };

    expect(
      within(byActivityId(`commit:${commit.oid}`)).getByTestId("pr-activity-icon-commit"),
    ).toBeInTheDocument();
    expect(
      within(byActivityId("state:opened")).getByTestId("pr-activity-icon-opened"),
    ).toBeInTheDocument();
    expect(
      within(byActivityId("state:merged")).getByTestId("pr-activity-icon-merged"),
    ).toBeInTheDocument();
    expect(
      within(byActivityId("review:rev-approved")).getByTestId("pr-activity-icon-review-approved"),
    ).toBeInTheDocument();
    expect(
      within(byActivityId("review:rev-changes")).getByTestId(
        "pr-activity-icon-review-changes-requested",
      ),
    ).toBeInTheDocument();
    expect(
      within(byActivityId("review:rev-commented")).getByTestId("pr-activity-icon-review-commented"),
    ).toBeInTheDocument();

    const commentRow = byActivityId("comment:comment-conv-1");
    expect(commentRow.querySelector('[data-testid^="pr-activity-icon-"]')).toBeNull();
  });

  it("renders closed event icon for CLOSED pull requests", async () => {
    const { client } = createActivityIconsTestClient({ state: "CLOSED" });
    renderPRDetail(client);

    const timeline = await screen.findByTestId("pr-overview-timeline");
    const items = within(timeline).getAllByTestId("pr-timeline-item");
    const closedRow = items.find((el) => el.getAttribute("data-activity-id") === "state:closed");
    expect(closedRow).toBeDefined();
    expect(within(closedRow!).getByTestId("pr-activity-icon-closed")).toBeInTheDocument();
  });
});
