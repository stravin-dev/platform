import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type ListRefsResponse,
  type PullRequest,
} from "@stravin/ui";
import { PullsPage } from "./PullsPage";

const authedSession = {
  authenticated: true,
  user_id: "usr_alice",
  username: "alice",
  tenant_id: "hello",
};

const createdPr: PullRequest = {
  id: "pr-new-1",
  tenant_id: "hello",
  repo_id: "hello/bar",
  number: 7,
  title: "feat: branch selector",
  description: "Uses valid repo branches",
  author_id: "usr_alice",
  author_username: "alice",
  source_branch: "feat/ui",
  target_branch: "main",
  head_commit_oid: "1111111111111111111111111111111111111111",
  base_commit_oid: "0000000000000000000000000000000000000000",
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-11-29T10:00:00Z",
  updated_at: "2026-11-29T10:00:00Z",
};

function makeClient(opts: {
  refsResponse?: ListRefsResponse | (() => Promise<ListRefsResponse>);
  onOpenPr?: (body: Record<string, unknown>) => void;
}) {
  const refUrls: string[] = [];
  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    const method = init?.method ?? "GET";

    if (url.includes("/refs")) {
      refUrls.push(url);
      const data =
        typeof opts.refsResponse === "function"
          ? await opts.refsResponse()
          : opts.refsResponse ?? {
              default_branch: "main",
              refs: [],
              branch_count: 0,
              tag_count: 0,
            };
      return new Response(JSON.stringify(data), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (method === "POST" && url.endsWith("/pulls")) {
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
      opts.onOpenPr?.(body);
      return new Response(
        JSON.stringify({
          ...createdPr,
          title: String(body.title ?? createdPr.title),
          source_branch: String(body.source_branch ?? createdPr.source_branch),
          target_branch: String(body.target_branch ?? createdPr.target_branch),
        }),
        { status: 201, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.includes("/pulls")) {
      return new Response(JSON.stringify({ pull_requests: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.includes("/diff")) {
      return new Response(JSON.stringify({ base_oid: "", head_oid: "", files: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.includes("/commits")) {
      return new Response(JSON.stringify({ commits: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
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

    return new Response(JSON.stringify({ error: "not found" }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
    refUrls,
    fetchImpl,
  };
}

describe("New Pull Request branch dropdowns (#137)", () => {
  it("fetches repo branches, pre-selects default base and distinct head, and submits selected valid branches", async () => {
    const onOpenPr = vi.fn();
    const { client, refUrls } = makeClient({
      refsResponse: {
        default_branch: "main",
        branch_count: 3,
        tag_count: 1,
        refs: [
          { name: "refs/heads/main", short_name: "main", target_oid: "aaa", kind: "branch", is_default: true },
          { name: "refs/heads/feat/ui", short_name: "feat/ui", target_oid: "bbb", kind: "branch" },
          { name: "refs/heads/release/v1", short_name: "release/v1", target_oid: "ccc", kind: "branch" },
          { name: "refs/tags/v1.0.0", short_name: "v1.0.0", target_oid: "ddd", kind: "tag" },
        ],
      },
      onOpenPr,
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.click((await screen.findAllByRole("button", { name: "New pull request" }))[0]!);

    await waitFor(() => {
      expect(refUrls).toContain("/api/v1/repos/hello/bar/refs");
    });

    const headTrigger = screen.getByRole("button", { name: "Head branch" });
    const baseTrigger = screen.getByRole("button", { name: "Base branch" });

    // Custom dropdowns, never native <select> or free-text <input>
    expect(headTrigger.tagName).toBe("BUTTON");
    expect(baseTrigger.tagName).toBe("BUTTON");
    expect(headTrigger).toHaveTextContent("feat/ui");
    expect(baseTrigger).toHaveTextContent("main");

    // Open Head dropdown: only branches appear (tags excluded)
    fireEvent.click(headTrigger);
    const headMenu = screen.getByRole("menu", { name: /head branch/i });
    const headItems = within(headMenu).getAllByRole("menuitemradio");
    expect(headItems.map((el) => el.textContent?.trim())).toEqual([
      "main",
      "feat/ui",
      "release/v1",
    ]);
    expect(within(headMenu).queryByText("v1.0.0")).not.toBeInTheDocument();

    // Select release/v1 as head branch
    fireEvent.click(within(headMenu).getByRole("menuitemradio", { name: "release/v1" }));
    expect(headTrigger).toHaveTextContent("release/v1");

    fireEvent.change(screen.getByLabelText("Title"), {
      target: { value: "chore: release v1" },
    });

    const submitBtn = screen.getByRole("button", { name: "Create Pull Request" });
    expect(submitBtn).toBeEnabled();
    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(onOpenPr).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "chore: release v1",
          source_branch: "release/v1",
          target_branch: "main",
        }),
      );
    });
  });

  it("blocks submission and shows inline guidance when head branch equals base branch", async () => {
    const onOpenPr = vi.fn();
    const { client } = makeClient({
      refsResponse: {
        default_branch: "main",
        branch_count: 2,
        tag_count: 0,
        refs: [
          { name: "refs/heads/main", short_name: "main", target_oid: "aaa", kind: "branch", is_default: true },
          { name: "refs/heads/feat/same", short_name: "feat/same", target_oid: "bbb", kind: "branch" },
        ],
      },
      onOpenPr,
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.click((await screen.findAllByRole("button", { name: "New pull request" }))[0]!);

    const headTrigger = screen.getByRole("button", { name: "Head branch" });
    await waitFor(() => {
      expect(headTrigger).toHaveTextContent("feat/same");
    });

    // Change Head branch to match Base branch (main)
    fireEvent.click(headTrigger);
    const headMenu = screen.getByRole("menu", { name: /head branch/i });
    fireEvent.click(within(headMenu).getByRole("menuitemradio", { name: "main" }));

    expect(screen.getByRole("alert")).toHaveTextContent(/different/i);
    const submitBtn = screen.getByRole("button", { name: "Create Pull Request" });
    expect(submitBtn).toBeDisabled();

    fireEvent.submit(submitBtn.closest("form")!);
    expect(onOpenPr).not.toHaveBeenCalled();
  });

  it("blocks submission and shows inline guidance when fewer than 2 branches exist", async () => {
    const onOpenPr = vi.fn();
    const { client } = makeClient({
      refsResponse: {
        default_branch: "main",
        branch_count: 1,
        tag_count: 0,
        refs: [
          { name: "refs/heads/main", short_name: "main", target_oid: "aaa", kind: "branch", is_default: true },
        ],
      },
      onOpenPr,
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.click((await screen.findAllByRole("button", { name: "New pull request" }))[0]!);

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent(/at least two branches/i);
    });
    expect(screen.getByRole("button", { name: "Create Pull Request" })).toBeDisabled();
    expect(onOpenPr).not.toHaveBeenCalled();
  });

  it("blocks submission while branches are loading", async () => {
    let resolveRefs!: (val: ListRefsResponse) => void;
    const { client } = makeClient({
      refsResponse: () =>
        new Promise<ListRefsResponse>((resolve) => {
          resolveRefs = resolve;
        }),
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.click((await screen.findAllByRole("button", { name: "New pull request" }))[0]!);

    expect(screen.getByRole("button", { name: "Create Pull Request" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Head branch" })).toBeDisabled();

    resolveRefs({
      default_branch: "main",
      branch_count: 2,
      tag_count: 0,
      refs: [
        { name: "refs/heads/main", short_name: "main", target_oid: "aaa", kind: "branch", is_default: true },
        { name: "refs/heads/dev", short_name: "dev", target_oid: "bbb", kind: "branch" },
      ],
    });

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Create Pull Request" })).toBeEnabled();
    });
  });

  it("splits nested org repoId (hello/world/bar) cleanly when fetching branches", async () => {
    const { client, refUrls } = makeClient({
      refsResponse: {
        default_branch: "trunk",
        branch_count: 2,
        tag_count: 0,
        refs: [
          { name: "refs/heads/trunk", short_name: "trunk", target_oid: "aaa", kind: "branch", is_default: true },
          { name: "refs/heads/feat/nested", short_name: "feat/nested", target_oid: "bbb", kind: "branch" },
        ],
      },
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="hello/world/bar" />
      </AuthProvider>,
    );

    fireEvent.click((await screen.findAllByRole("button", { name: "New pull request" }))[0]!);

    await waitFor(() => {
      expect(refUrls).toContain("/api/v1/repos/hello%2Fworld/bar/refs");
    });
    expect(screen.getByRole("button", { name: "Base branch" })).toHaveTextContent("trunk");
    expect(screen.getByRole("button", { name: "Head branch" })).toHaveTextContent("feat/nested");
  });

  it("omits all stacked PR inputs, references, and payload fields from the New Pull Request form (#149)", async () => {
    const onOpenPr = vi.fn();
    const { client } = makeClient({
      refsResponse: {
        default_branch: "main",
        branch_count: 2,
        tag_count: 0,
        refs: [
          { name: "refs/heads/main", short_name: "main", target_oid: "aaa", kind: "branch", is_default: true },
          { name: "refs/heads/feat/clean", short_name: "feat/clean", target_oid: "bbb", kind: "branch" },
        ],
      },
      onOpenPr,
    });

    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PullsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.click((await screen.findAllByRole("button", { name: "New pull request" }))[0]!);

    const headTrigger = screen.getByRole("button", { name: "Head branch" });
    await waitFor(() => {
      expect(headTrigger).toHaveTextContent("feat/clean");
    });

    const dialog = screen.getByRole("dialog", { name: "Open Pull Request" });
    expect(within(dialog).queryByLabelText(/stack/i)).not.toBeInTheDocument();
    expect(within(dialog).queryByText(/stack/i)).not.toBeInTheDocument();
    expect(dialog.textContent).not.toMatch(/stack|FULL_STACK_ATOMIC|BOTTOM_UP_CASCADE/i);

    fireEvent.change(within(dialog).getByLabelText("Title"), {
      target: { value: "feat: clean PR form" },
    });
    fireEvent.change(within(dialog).getByLabelText("Description"), {
      target: { value: "No stacked PR fields" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Create Pull Request" }));

    await waitFor(() => {
      expect(onOpenPr).toHaveBeenCalledTimes(1);
    });
    const payload = onOpenPr.mock.calls[0]?.[0] as Record<string, unknown>;
    expect(payload).toEqual({
      title: "feat: clean PR form",
      description: "No stacked PR fields",
      author_id: "usr_alice",
      source_branch: "feat/clean",
      target_branch: "main",
    });
    expect(payload).not.toHaveProperty("stack_merge_mode");
    expect(payload).not.toHaveProperty("stack_id");
    expect(payload).not.toHaveProperty("parent_pr_id");
  });
});
