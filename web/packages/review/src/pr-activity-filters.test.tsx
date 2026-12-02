import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type InlineComment,
  type PullRequest,
  type ReviewItem,
  type VerifiedCommit,
} from "@stravin/ui";
import {
  DEFAULT_PR_ACTIVITY_FILTER_STATE,
  PRActivityFilters,
  countUnresolvedActivityItems,
  extractActivityCommentAuthors,
  filterAndSortOverviewActivity,
  hasActiveFunnelFilters,
  isBotOrAIAuthor,
  type PRActivityFilterState,
} from "./PRActivityFilters";
import { PRDetailView } from "./PRDetailView";
import { buildOverviewActivity, type OverviewActivityItem } from "./prTimeline";

const authedSession = {
  authenticated: true,
  user_id: "usr_alice",
  username: "alice",
  tenant_id: "acme",
};

const HEAD_OID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";

const basePr: PullRequest = {
  id: "pr-277",
  tenant_id: "acme",
  repo_id: "acme/widgets",
  number: 277,
  title: "feat: activity filters and sort controls",
  description: "Adds segmented quick filters, funnel menu, and sort menu.",
  author_id: "usr_alice",
  author_username: "alice",
  source_branch: "feat/pr-activity-filters-277",
  target_branch: "main",
  head_commit_oid: HEAD_OID,
  base_commit_oid: "0000000000000000000000000000000000000000",
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-12-01T08:00:00Z",
  updated_at: "2026-12-01T12:00:00Z",
};

const baseCommits: VerifiedCommit[] = [
  {
    oid: HEAD_OID,
    short_oid: HEAD_OID.slice(0, 7),
    tree_oid: "cccccccccccccccccccccccccccccccccccccccc",
    parent_oids: ["0000000000000000000000000000000000000000"],
    subject: "feat: add activity toolbar",
    author_name: "alice",
    author_email: "alice@acme.dev",
    author_time: "2026-12-01T09:00:00Z",
    committer_name: "alice",
    committer_email: "alice@acme.dev",
    committer_time: "2026-12-01T09:00:00Z",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid signature",
  },
];

const baseReviews: ReviewItem[] = [
  {
    id: "rev-bob",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    reviewer_id: "usr_bob",
    reviewer_username: "bob",
    decision: "APPROVED",
    summary: "Looks solid overall.",
    created_at: "2026-12-01T11:30:00Z",
  },
  {
    id: "rev-alice",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    reviewer_id: "usr_alice",
    reviewer_username: "alice",
    decision: "COMMENTED",
    summary: "Self-review notes.",
    created_at: "2026-12-01T09:30:00Z",
  },
];

type ExtendedComment = InlineComment & {
  hidden?: boolean;
  principal_type?: string;
};

const sampleComments: ExtendedComment[] = [
  {
    id: "c-unresolved",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    thread_id: "th-unresolved",
    author_id: "usr_bob",
    author_username: "bob",
    file_path: "src/app.tsx",
    line_number: 42,
    commit_oid: HEAD_OID,
    body: "Please guard against null here.",
    resolved: false,
    outdated: false,
    created_at: "2026-12-01T10:00:00Z",
  },
  {
    id: "c-resolved",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    thread_id: "th-resolved",
    author_id: "usr_alice",
    author_username: "alice",
    file_path: "",
    line_number: 0,
    commit_oid: HEAD_OID,
    body: "Fixed in latest commit.",
    resolved: true,
    resolved_by: "usr_alice",
    resolved_by_username: "alice",
    resolved_at: "2026-12-01T10:20:00Z",
    outdated: false,
    created_at: "2026-12-01T10:15:00Z",
  },
  {
    id: "c-outdated",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    thread_id: "th-outdated",
    author_id: "usr_carol",
    author_username: "carol",
    file_path: "src/legacy.ts",
    line_number: 12,
    commit_oid: "1111111111111111111111111111111111111111",
    body: "Old line reference.",
    resolved: false,
    outdated: true,
    created_at: "2026-12-01T10:30:00Z",
  },
  {
    id: "c-hidden",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    thread_id: "th-hidden",
    author_id: "usr_bob",
    author_username: "bob",
    file_path: "",
    line_number: 0,
    commit_oid: HEAD_OID,
    body: "Off-topic spam note.",
    resolved: true,
    outdated: false,
    hidden: true,
    created_at: "2026-12-01T10:45:00Z",
  },
  {
    id: "c-bot",
    tenant_id: "acme",
    pull_request_id: "pr-277",
    thread_id: "th-bot",
    author_id: "bot_reviewer",
    author_username: "stravin-ai[bot]",
    file_path: "",
    line_number: 0,
    commit_oid: HEAD_OID,
    body: "Automated lint summary passed.",
    resolved: true,
    outdated: false,
    principal_type: "bot",
    created_at: "2026-12-01T11:00:00Z",
  },
];

function buildSampleActivity(): OverviewActivityItem[] {
  const inline = sampleComments.filter((c) => Boolean(c.file_path.trim()));
  const conversation = sampleComments.filter((c) => !c.file_path.trim());
  const threads = new Map<string, InlineComment[]>();
  for (const c of inline) {
    const list = threads.get(c.thread_id) ?? [];
    list.push(c);
    threads.set(c.thread_id, list);
  }
  return buildOverviewActivity({
    pr: basePr,
    commits: baseCommits,
    reviews: baseReviews,
    threads,
    conversationComments: conversation,
  });
}

function makeClient(
  comments: InlineComment[],
  reviews: ReviewItem[] = baseReviews,
  commits: VerifiedCommit[] = baseCommits,
) {
  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.endsWith(`/pulls/${basePr.id}`)) {
      return new Response(
        JSON.stringify({ pull_request: basePr, stack_members: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/commits") && !url.includes("/signatures/")) {
      return new Response(
        JSON.stringify({
          ref: basePr.source_branch,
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
    if (url.includes("/diff")) {
      return new Response(
        JSON.stringify({ base_oid: basePr.base_commit_oid, head_oid: HEAD_OID, files: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/runs")) {
      return new Response(JSON.stringify([]), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/signatures/")) {
      return new Response(JSON.stringify(null), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return new StravinApiClient({ baseUrl: "/api", fetchImpl });
}

describe("PRActivityFilters pure helpers", () => {
  it("detects bot and AI authors accurately without flagging humans", () => {
    expect(isBotOrAIAuthor("dependabot[bot]")).toBe(true);
    expect(isBotOrAIAuthor("renovate")).toBe(true);
    expect(isBotOrAIAuthor("stravin-bot")).toBe(true);
    expect(isBotOrAIAuthor("review-agent")).toBe(true);
    expect(isBotOrAIAuthor("helper", "bot_123")).toBe(true);
    expect(isBotOrAIAuthor("helper", "usr_123", "agent")).toBe(true);
    expect(isBotOrAIAuthor("alice", "usr_alice", "user")).toBe(false);
    expect(isBotOrAIAuthor("robotic", "usr_robotic", "user")).toBe(false);
    expect(isBotOrAIAuthor("benwart")).toBe(false);
  });

  it("counts unresolved comment threads and extracts distinct comment/review authors", () => {
    const items = buildSampleActivity();
    expect(countUnresolvedActivityItems(items)).toBe(2);

    const authors = extractActivityCommentAuthors(items);
    expect(authors.map((a) => a.username)).toEqual([
      "alice",
      "bob",
      "carol",
      "stravin-ai[bot]",
    ]);
  });

  it("filters by quickFilter (all, unresolved, mine)", () => {
    const items = buildSampleActivity();
    const user = { userId: "usr_alice", username: "alice" };

    const all = filterAndSortOverviewActivity(items, DEFAULT_PR_ACTIVITY_FILTER_STATE, user);
    expect(all.length).toBe(items.length);

    const unresolved = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, quickFilter: "unresolved" },
      user,
    );
    expect(unresolved.map((i) => i.id)).toEqual(["thread:th-outdated", "thread:th-unresolved"]);

    const mine = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, quickFilter: "mine" },
      user,
    );
    expect(mine.map((i) => i.id)).toEqual(["comment:c-resolved", "review:rev-alice"]);
  });

  it("filters by each funnel toggle and author filter", () => {
    const items = buildSampleActivity();
    const user = { userId: "usr_alice", username: "alice" };

    const noResolved = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, showResolved: false },
      user,
    );
    expect(noResolved.map((i) => i.id)).not.toContain("comment:c-resolved");
    expect(noResolved.map((i) => i.id)).toContain("thread:th-unresolved");

    const noOutdated = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, showOutdated: false },
      user,
    );
    expect(noOutdated.map((i) => i.id)).not.toContain("thread:th-outdated");

    const noHidden = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, showHidden: false },
      user,
    );
    expect(noHidden.map((i) => i.id)).not.toContain("comment:c-hidden");

    const noBots = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, showBotComments: false },
      user,
    );
    expect(noBots.map((i) => i.id)).not.toContain("comment:c-bot");

    const byBob = filterAndSortOverviewActivity(
      items,
      { ...DEFAULT_PR_ACTIVITY_FILTER_STATE, authorFilter: "bob" },
      user,
    );
    expect(byBob.map((i) => i.id)).toEqual([
      "review:rev-bob",
      "comment:c-hidden",
      "thread:th-unresolved",
    ]);

    expect(hasActiveFunnelFilters(DEFAULT_PR_ACTIVITY_FILTER_STATE)).toBe(false);
    expect(
      hasActiveFunnelFilters({ ...DEFAULT_PR_ACTIVITY_FILTER_STATE, showBotComments: false }),
    ).toBe(true);
    expect(
      hasActiveFunnelFilters({ ...DEFAULT_PR_ACTIVITY_FILTER_STATE, authorFilter: "bob" }),
    ).toBe(true);
  });

  it("sorts newest first and oldest first", () => {
    const items = buildSampleActivity();
    const newest = filterAndSortOverviewActivity(items, {
      ...DEFAULT_PR_ACTIVITY_FILTER_STATE,
      sortOrder: "newest",
    });
    const oldest = filterAndSortOverviewActivity(items, {
      ...DEFAULT_PR_ACTIVITY_FILTER_STATE,
      sortOrder: "oldest",
    });

    expect(newest[0]?.id).toBe("review:rev-bob");
    expect(newest[newest.length - 1]?.id).toBe("state:opened");

    expect(oldest[0]?.id).toBe("state:opened");
    expect(oldest[oldest.length - 1]?.id).toBe("review:rev-bob");
  });
});

describe("PRActivityFilters component", () => {
  it("renders segmented pills with unresolved count badge and toggles funnel/sort menus", () => {
    const items = buildSampleActivity();
    let currentState: PRActivityFilterState = { ...DEFAULT_PR_ACTIVITY_FILTER_STATE };
    const handleChange = vi.fn((next: PRActivityFilterState) => {
      currentState = next;
    });

    const { rerender } = render(
      <PRActivityFilters items={items} filters={currentState} onChange={handleChange} />,
    );

    const unresolvedBtn = screen.getByRole("button", { name: /Unresolved/i });
    expect(within(unresolvedBtn).getByText("2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Mine" }));
    expect(handleChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ quickFilter: "mine" }),
    );

    // Open funnel menu
    const funnelBtn = screen.getByRole("button", { name: "Filter comments" });
    fireEvent.click(funnelBtn);
    expect(screen.getByRole("menuitemcheckbox", { name: "Show resolved comments" })).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(screen.getByRole("menuitemcheckbox", { name: "Show outdated comments" })).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(screen.getByRole("menuitemcheckbox", { name: "Show hidden comments" })).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(
      screen.getByRole("menuitemcheckbox", { name: "Show AI and bot comments" }),
    ).toHaveAttribute("aria-checked", "true");
    expect(screen.getByText("Filter comments by author")).toBeInTheDocument();

    // Toggle bot comments off
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "Show AI and bot comments" }));
    expect(handleChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ showBotComments: false }),
    );

    // Re-render with active funnel filter -> active indicator dot should appear
    rerender(
      <PRActivityFilters
        items={items}
        filters={{ ...DEFAULT_PR_ACTIVITY_FILTER_STATE, showBotComments: false }}
        onChange={handleChange}
      />,
    );
    expect(screen.getByTestId("activity-filter-active-indicator")).toBeInTheDocument();

    // Escape closes funnel menu
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByText("Show resolved comments")).not.toBeInTheDocument();

    // Outside click closes funnel menu
    fireEvent.click(funnelBtn);
    expect(screen.getByText("Show resolved comments")).toBeInTheDocument();
    fireEvent.mouseDown(document.body);
    expect(screen.queryByText("Show resolved comments")).not.toBeInTheDocument();

    // Author filter toggles on and clears on second click
    fireEvent.click(funnelBtn);
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "bob" }));
    expect(handleChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ authorFilter: "bob" }),
    );
    rerender(
      <PRActivityFilters
        items={items}
        filters={{ ...DEFAULT_PR_ACTIVITY_FILTER_STATE, authorFilter: "bob" }}
        onChange={handleChange}
      />,
    );
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "bob" }));
    expect(handleChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ authorFilter: null }),
    );
    fireEvent.keyDown(document, { key: "Escape" });

    // Open sort menu and select Oldest first
    const sortBtn = screen.getByRole("button", { name: "Sort activity" });
    fireEvent.click(sortBtn);
    expect(screen.getByRole("menuitemradio", { name: "Newest first" })).toHaveAttribute(
      "aria-checked",
      "true",
    );
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Oldest first" }));
    expect(handleChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ sortOrder: "oldest" }),
    );
    // Sort menu closes after selection
    expect(screen.queryByRole("menuitemradio", { name: "Oldest first" })).not.toBeInTheDocument();
  });

  it("omits unresolved count badge when unresolved count is 0", () => {
    const resolvedOnly = buildOverviewActivity({
      pr: basePr,
      commits: baseCommits,
      reviews: [],
      threads: new Map(),
      conversationComments: [sampleComments[1]!],
    });
    render(
      <PRActivityFilters
        items={resolvedOnly}
        filters={DEFAULT_PR_ACTIVITY_FILTER_STATE}
        onChange={vi.fn()}
      />,
    );
    const unresolvedBtn = screen.getByRole("button", { name: "Unresolved" });
    expect(unresolvedBtn).toHaveTextContent("Unresolved");
    expect(screen.queryByTestId("unresolved-count-badge")).not.toBeInTheDocument();
  });
});

describe("PRDetailView Overview Activity filter & sort integration", () => {
  it("filters and reorders the PR Overview timeline and resets from empty state", async () => {
    const client = makeClient(sampleComments, baseReviews, baseCommits);

    render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={authedSession}>
          <PRDetailView
            repoId="acme/widgets"
            prId={basePr.id}
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("pr-overview-timeline")).toBeInTheDocument();
    });

    const getTimelineIds = () =>
      within(screen.getByTestId("pr-overview-timeline"))
        .getAllByTestId("pr-timeline-item")
        .map((el) => el.getAttribute("data-activity-id"));

    // Default order is Newest first
    const initialIds = getTimelineIds();
    expect(initialIds[0]).toBe("review:rev-bob");
    expect(initialIds[initialIds.length - 1]).toBe("state:opened");

    // Switch sort to Oldest first
    fireEvent.click(screen.getByRole("button", { name: "Sort activity" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Oldest first" }));

    const oldestIds = getTimelineIds();
    expect(oldestIds[0]).toBe("state:opened");
    expect(oldestIds[oldestIds.length - 1]).toBe("review:rev-bob");

    // Click Unresolved quick filter
    fireEvent.click(screen.getByRole("button", { name: /Unresolved/i }));
    expect(getTimelineIds()).toEqual(["thread:th-unresolved", "thread:th-outdated"]);

    // Click Mine quick filter
    fireEvent.click(screen.getByRole("button", { name: "Mine" }));
    expect(getTimelineIds()).toEqual(["review:rev-alice", "comment:c-resolved"]);

    // Combine Mine + filter by author "bob" -> 0 items -> shows empty state with Reset filters
    fireEvent.click(screen.getByRole("button", { name: "Filter comments" }));
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "bob" }));

    expect(screen.queryByTestId("pr-overview-timeline")).not.toBeInTheDocument();
    expect(screen.getByText(/No activity matches/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Reset filters" }));

    // Restores all items in default Newest first order
    await waitFor(() => {
      expect(screen.getByTestId("pr-overview-timeline")).toBeInTheDocument();
    });
    expect(getTimelineIds()).toEqual(initialIds);
  });
});
