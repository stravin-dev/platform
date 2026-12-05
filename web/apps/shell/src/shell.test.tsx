import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  StravinApiClient,
  clearPersistedRepoRefs,
  getPersistedRepoRef,
  setPersistedRepoRef,
  type RepositoryItem,
} from "@stravin/ui";
import { App } from "./App";

function mockRepos(owner: string, names: string[]): RepositoryItem[] {
  return names.map((name, idx) => ({
    id: `repo-${idx + 1}`,
    tenant_id: owner,
    owner_type: "org",
    owner_slug: owner,
    name,
    full_name: `${owner}/${name}`,
    description: `${name} repository`,
    visibility: "public",
    default_branch: "main",
    languages: { Go: 1000 },
    topics: [],
    license_spdx: "Apache-2.0",
    homepage_url: "",
    release_count: 0,
    watch_count: 0,
    star_count: 0,
    open_pr_count: 0,
    ci_status: "passing",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-02T00:00:00Z",
  }));
}

function createStubClient(
  orgRepos: Record<string, RepositoryItem[]> = {},
  resolveMap: Record<
    string,
    | { kind: "user"; username: string; canonical_path?: string }
    | { kind: "org"; org: string; redirect?: boolean; canonical_path?: string }
    | { kind: "repo"; org: string; repo: string }
  > = {},
) {
  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.startsWith("/api/v1/resolve?")) {
      const params = new URLSearchParams(url.slice("/api/v1/resolve?".length));
      const path = params.get("path") ?? "";
      const hit = resolveMap[path];
      if (hit) {
        return new Response(JSON.stringify(hit), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    }
    const matchOrgRepos = url.match(/\/api\/v1\/orgs\/([^/?]+)\/repos/);
    if (matchOrgRepos) {
      const org = decodeURIComponent(matchOrgRepos[1] ?? "");
      return new Response(
        JSON.stringify({ repositories: orgRepos[org] ?? [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    const matchUserRepos = url.match(/\/api\/v1\/users\/([^/?]+)\/repos/);
    if (matchUserRepos) {
      return new Response(
        JSON.stringify({ repositories: [] }),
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

describe("Shell header, owner linking (#52), repo nav (#56), and theme toggle (#57)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearPersistedRepoRefs();
    document.documentElement.removeAttribute("data-theme");
    window.history.pushState(null, "", "/");
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("unifies header org and username link styling, formatting, and navigation (#52)", async () => {
    const client = createStubClient(
      { acme: mockRepos("acme", ["widgets"]) },
      {
        alice: { kind: "user", username: "alice", canonical_path: "alice" },
        acme: { kind: "org", org: "acme", canonical_path: "acme", redirect: false },
      },
    );

    // Render on legacy user profile route /u/alice -> canonicalizes to /alice with zero /u/ hrefs
    window.history.pushState(null, "", "/u/alice");
    const { unmount } = render(
      <App client={client} initialSession={{ authenticated: false }} />,
    );

    const header = screen.getByRole("banner");
    const userLink = within(header).getByRole("link", { name: "alice" });
    expect(userLink).toHaveAttribute("href", "/alice");
    expect(window.location.pathname).toBe("/alice");
    const userClassName = userLink.className;

    // Clicking user link keeps SPA navigation on /alice
    fireEvent.click(userLink);
    expect(window.location.pathname).toBe("/alice");
    unmount();

    // Render on org route /acme
    window.history.pushState(null, "", "/acme");
    const { unmount: unmountOrg } = render(
      <App client={client} initialSession={{ authenticated: false }} />,
    );
    const orgHeader = screen.getByRole("banner");
    const orgLink = await within(orgHeader).findByRole("link", { name: "acme" });
    expect(orgLink).toHaveAttribute("href", "/acme");
    expect(orgLink.className).toBe(userClassName);
    unmountOrg();

    // Render on repo route /acme/widgets and click org link -> navigates to /acme
    window.history.pushState(null, "", "/acme/widgets");
    render(<App client={client} initialSession={{ authenticated: false }} />);
    const repoHeader = screen.getByRole("banner");
    const repoOrgLink = await within(repoHeader).findByRole("link", { name: "acme" });
    expect(repoOrgLink).toHaveAttribute("href", "/acme");
    expect(repoOrgLink.className).toBe(userClassName);

    fireEvent.click(repoOrgLink);
    expect(window.location.pathname).toBe("/acme");
  });

  it("resolves bare /{username} to UserProfilePage, bare /{org} to OrgProfilePage, and redirects legacy /u/{username} (#94)", async () => {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/v1/resolve?")) {
        const params = new URLSearchParams(url.slice("/api/v1/resolve?".length));
        const path = params.get("path") ?? "";
        if (path === "alice") {
          return new Response(
            JSON.stringify({ kind: "user", username: "alice", canonical_path: "alice" }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (path === "acme") {
          return new Response(
            JSON.stringify({ kind: "org", org: "acme", canonical_path: "acme", redirect: false }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/v1/users/alice") {
        return new Response(
          JSON.stringify({
            id: "u_alice",
            username: "alice",
            display_name: "Alice Developer",
            bio: "Builds distributed systems",
            company: "",
            location: "",
            website_url: "",
            avatar_url: "",
            follower_count: 1,
            following_count: 0,
            repo_count: 0,
            organizations: [],
            pinned_repo_ids: [],
            created_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.startsWith("/api/v1/users/alice/repos")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/v1/users/alice/contributions")) {
        return new Response(
          JSON.stringify({ username: "alice", total_count: 0, days: [] }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url === "/api/v1/orgs/acme") {
        return new Response(
          JSON.stringify({
            id: "o_acme",
            slug: "acme",
            full_path: "acme",
            depth: 0,
            display_name: "Acme Corporation",
            description: "Anvil engineering",
            is_personal: false,
            member_count: 2,
            team_count: 1,
            pinned_repo_ids: [],
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.startsWith("/api/v1/orgs/acme/repos")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/v1/orgs/acme/members")) {
        return new Response(JSON.stringify({ members: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/v1/orgs/acme/teams")) {
        return new Response(JSON.stringify({ teams: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/v1/orgs/acme/children")) {
        return new Response(JSON.stringify({ organizations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });

    // 1. Bare /alice resolves to UserProfilePage with header breadcrumb linking to /alice
    window.history.pushState(null, "", "/alice");
    const { container, unmount } = render(
      <App client={client} initialSession={{ authenticated: false }} />,
    );
    expect(await screen.findByText("Alice Developer")).toBeInTheDocument();
    expect(screen.getByText("@alice")).toBeInTheDocument();
    const header = screen.getByRole("banner");
    expect(within(header).getByRole("link", { name: "alice" })).toHaveAttribute("href", "/alice");
    for (const a of Array.from(container.querySelectorAll("a"))) {
      expect(a.getAttribute("href") ?? "").not.toContain("/u/");
    }
    unmount();

    // 2. Bare /acme resolves to OrgProfilePage with header breadcrumb linking to /acme
    window.history.pushState(null, "", "/acme");
    const { unmount: unmountOrg } = render(
      <App client={client} initialSession={{ authenticated: false }} />,
    );
    const orgHeader = screen.getByRole("banner");
    expect(await within(orgHeader).findByRole("link", { name: "acme" })).toHaveAttribute("href", "/acme");
    expect(await within(orgHeader).findByRole("link", { name: "Overview" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    unmountOrg();

    // 3. Legacy /u/alice?tab=repositories replaces history to /alice?tab=repositories and renders UserProfilePage
    window.history.pushState(null, "", "/u/alice?tab=repositories");
    render(<App client={client} initialSession={{ authenticated: false }} />);
    expect(await screen.findByText("Alice Developer")).toBeInTheDocument();
    expect(window.location.pathname + window.location.search).toBe("/alice?tab=repositories");
  });

  it("splits nested org paths into individually linked canonical breadcrumb segments with zero /o/ hrefs", async () => {
    const client = createStubClient(
      {
        "acme/eng/payments": mockRepos("acme/eng/payments", ["core"]),
      },
      {
        "acme/eng": { kind: "org", org: "acme/eng", canonical_path: "acme/eng", redirect: false },
        "acme/old-eng": { kind: "org", org: "acme/eng", canonical_path: "acme/eng", redirect: true },
        "acme/eng/api": { kind: "repo", org: "acme/eng", repo: "api" },
      },
    );

    // Incoming legacy /o/hello/world canonicalizes URL to /hello/world and emits zero /o/ links
    window.history.pushState(null, "", "/o/hello/world");
    const { unmount } = render(
      <App client={client} initialSession={{ authenticated: false }} />,
    );

    const subOrgHeader = screen.getByRole("banner");
    const helloLink = within(subOrgHeader).getByRole("link", { name: "hello" });
    const worldLink = within(subOrgHeader).getByRole("link", { name: "world" });
    expect(helloLink).toHaveAttribute("href", "/hello");
    expect(worldLink).toHaveAttribute("href", "/hello/world");
    expect(window.location.pathname).toBe("/hello/world");
    expect(within(subOrgHeader).queryByRole("link", { name: "hello/world" })).not.toBeInTheDocument();
    expect(within(subOrgHeader).getAllByText("/", { selector: "span" })).toHaveLength(1);

    // Clicking parent org segment navigates to /hello
    fireEvent.click(helloLink);
    expect(window.location.pathname).toBe("/hello");
    unmount();

    // 3-level sub-org repo route -> [StravinMark] [OrgAvatar] acme / eng / payments / [repo-switcher]
    window.history.pushState(null, "", "/acme/eng/payments/core/-/tree/main");
    const { unmount: unmountDeep } = render(
      <App client={client} initialSession={{ authenticated: false }} />,
    );

    const deepHeader = screen.getByRole("banner");
    const acmeLink = within(deepHeader).getByRole("link", { name: "acme" });
    const engLink = within(deepHeader).getByRole("link", { name: "eng" });
    const paymentsLink = within(deepHeader).getByRole("link", { name: "payments" });

    expect(acmeLink).toHaveAttribute("href", "/acme");
    expect(engLink).toHaveAttribute("href", "/acme/eng");
    expect(paymentsLink).toHaveAttribute("href", "/acme/eng/payments");
    expect(
      within(deepHeader).getByRole("button", { name: "Switch repository" }),
    ).toBeInTheDocument();
    expect(within(deepHeader).getAllByText("/", { selector: "span" })).toHaveLength(3);

    // Clicking intermediate parent segment navigates to /acme/eng (resolved as org via /api/v1/resolve)
    fireEvent.click(engLink);
    expect(window.location.pathname).toBe("/acme/eng");
    await waitFor(() => {
      expect(within(deepHeader).queryByRole("link", { name: "payments" })).not.toBeInTheDocument();
      expect(within(deepHeader).getByRole("link", { name: "eng" })).toHaveAttribute("href", "/acme/eng");
    });

    // Clicking root parent segment navigates to /acme
    fireEvent.click(within(deepHeader).getByRole("link", { name: "acme" }));
    expect(window.location.pathname).toBe("/acme");
    unmountDeep();

    // Redirect alias bare path /acme/old-eng replaces URL to /acme/eng
    window.history.pushState(null, "", "/acme/old-eng");
    render(<App client={client} initialSession={{ authenticated: false }} />);
    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/eng");
    });
  });

  it("hides org/repo navigation and selectors outside user/org/repo routes (#56)", () => {
    const client = createStubClient();
    const nonOwnerRoutes = ["/", "/new", "/orgs/new", "/invitations/tok_123", "/search", "/settings"];

    for (const route of nonOwnerRoutes) {
      window.history.pushState(null, "", route);
      const { unmount } = render(
        <App client={client} initialSession={{ authenticated: false }} />,
      );

      const header = screen.getByRole("banner");
      expect(
        within(header).queryByRole("button", { name: "Switch repository" }),
      ).not.toBeInTheDocument();
      expect(
        within(header).queryByRole("navigation", { name: "Primary" }),
      ).not.toBeInTheDocument();
      expect(within(header).queryByText("stravin-dev")).not.toBeInTheDocument();
      expect(within(header).queryByText("platform")).not.toBeInTheDocument();

      // Open mobile navigation drawer and verify no repo selector or org link exists
      fireEvent.click(
        within(header).getByRole("button", { name: "Open navigation menu" }),
      );
      expect(screen.queryByRole("group", { name: "Repository" })).not.toBeInTheDocument();
      expect(screen.queryByText(/Org:/i)).not.toBeInTheDocument();

      unmount();
    }
  });

  it("populates repo selector strictly from real fetched repos for the active owner (#56)", async () => {
    const client = createStubClient({
      acme: mockRepos("acme", ["widgets", "gadgets"]),
    });

    window.history.pushState(null, "", "/acme/widgets");
    render(<App client={client} initialSession={{ authenticated: false }} />);

    const trigger = await screen.findByRole("button", { name: "Switch repository" });
    fireEvent.click(trigger);

    const menu = screen.getByRole("menu", { name: "Switch repository" });
    await waitFor(() => {
      const items = within(menu)
        .getAllByRole("menuitemradio")
        .map((item) => item.textContent?.trim());
      expect(items).toEqual(["widgets", "gadgets"]);
    });

    const itemTexts = within(menu)
      .getAllByRole("menuitemradio")
      .map((item) => item.textContent?.trim());
    expect(itemTexts).not.toContain("platform");
    expect(itemTexts).not.toContain("core");
    expect(itemTexts).not.toContain("architecture");
  });

  it("renders the 3-state theme toggle in the top header and updates html data-theme (#57)", () => {
    const client = createStubClient();
    window.history.pushState(null, "", "/");

    render(<App client={client} initialSession={{ authenticated: false }} />);

    const header = screen.getByRole("banner");
    const toggle = within(header).getByRole("button", {
      name: "Switch to light mode",
    });
    fireEvent.click(toggle);
    expect(document.documentElement).toHaveAttribute("data-theme", "light");

    const toDark = within(header).getByRole("button", {
      name: "Switch to dark mode",
    });
    fireEvent.click(toDark);
    expect(document.documentElement).toHaveAttribute("data-theme", "dark");
  });

  it("passes canonical org/repo identifier to repo tabs for top-level and nested orgs (#109)", async () => {
    const requestedUrls: string[] = [];
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      requestedUrls.push(url);
      if (url.includes("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/v1/run/runs")) {
        return new Response(JSON.stringify({ runs: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/queues/")) {
        return new Response(
          JSON.stringify({
            repo_id: "hello/bar",
            target_branch: "main",
            paused: false,
            entries: [],
            active_batches: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/overview")) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/orgs/") || url.includes("/users/")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const authedSession = {
      authenticated: true,
      user_id: "usr_alice",
      username: "alice",
      tenant_id: "acme",
    };

    const cases: Array<{ route: string; expectedUrlPart: string }> = [
      { route: "/hello/bar/pulls", expectedUrlPart: "/api/v1/review/repos/hello%2Fbar/pulls" },
      { route: "/hello/bar/actions", expectedUrlPart: "/api/v1/run/runs?repo_id=hello%2Fbar" },
      { route: "/hello/world/bar/-/pulls", expectedUrlPart: "/api/v1/review/repos/hello%2Fworld%2Fbar/pulls" },
      { route: "/hello/world/bar/-/actions", expectedUrlPart: "/api/v1/run/runs?repo_id=hello%2Fworld%2Fbar" },
    ];

    for (const tc of cases) {
      requestedUrls.length = 0;
      window.history.pushState(null, "", tc.route);
      const { unmount } = render(<App client={client} initialSession={authedSession} />);
      await waitFor(
        () => {
          expect(requestedUrls.some((u) => u.includes(tc.expectedUrlPart))).toBe(true);
        },
        { timeout: 5000 },
      );
      unmount();
    }

    // Legacy/direct /queue routes fall back to repo overview without calling Merge Queue gate API (#305)
    for (const queueRoute of ["/hello/bar/queue", "/hello/world/bar/-/queue"]) {
      requestedUrls.length = 0;
      window.history.pushState(null, "", queueRoute);
      const { unmount } = render(<App client={client} initialSession={authedSession} />);
      const nav = screen.getByRole("navigation", { name: "Primary" });
      expect(within(nav).getAllByRole("link").map((b) => b.textContent)).toEqual([
        "Code",
        "Pull Requests",
        "Actions",
        "Settings",
      ]);
      expect(within(nav).queryByRole("link", { name: "Merge Queue" })).toBeNull();
      expect(within(nav).getByRole("link", { name: "Code" })).toHaveAttribute(
        "aria-current",
        "page",
      );
      await waitFor(() => {
        expect(requestedUrls.length).toBeGreaterThan(0);
      });
      expect(requestedUrls.some((u) => u.includes("/api/v1/gate/"))).toBe(false);
      unmount();
    }
  });

  it("deep-links PR detail URLs on click, back, popstate, create, and direct refresh for top-level and nested orgs (#129)", async () => {
    const samplePr = {
      id: "pr-42",
      tenant_id: "acme",
      repo_id: "acme/widgets",
      number: 42,
      title: "feat: deep link PR view",
      description: "Preserves PR view across reload",
      author_id: "usr_alice",
      source_branch: "feat/pr-links",
      target_branch: "main",
      head_commit_oid: "1111111111111111111111111111111111111111",
      base_commit_oid: "0000000000000000000000000000000000000000",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      created_at: "2026-11-27T00:00:00Z",
      updated_at: "2026-11-27T00:00:00Z",
    };
    const createdPr = {
      ...samplePr,
      id: "pr-99",
      number: 99,
      title: "feat: created PR deep link",
      source_branch: "feat/new-link",
    };
    const allPrs = [samplePr];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      if (method === "POST" && url.endsWith("/pulls")) {
        allPrs.push(createdPr);
        return new Response(JSON.stringify(createdPr), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/pulls?") || url.endsWith("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: allPrs }), {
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
      if (url.includes("/refs")) {
        return new Response(
          JSON.stringify({
            default_branch: "main",
            branch_count: 2,
            tag_count: 0,
            refs: [
              { name: "refs/heads/main", short_name: "main", target_oid: "000", kind: "branch", is_default: true },
              { name: "refs/heads/feat/new-link", short_name: "feat/new-link", target_oid: "111", kind: "branch" },
            ],
          }),
          {
            status: 200,
            headers: { "Content-Type": "application/json" },
          },
        );
      }
      if (url.includes("/signature")) {
        return new Response(JSON.stringify({ status: "VERIFIED" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      const matched = allPrs.find(
        (p) => url.endsWith(`/pulls/${p.id}`) || url.endsWith(`/pulls/${p.number}`),
      );
      if (matched) {
        return new Response(JSON.stringify({ pull_request: matched, stack_members: [matched] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/overview")) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/orgs/") || url.includes("/users/")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const authedSession = {
      authenticated: true,
      user_id: "usr_alice",
      username: "alice",
      tenant_id: "acme",
    };

    // 1. Start on PR list, click PR -> URL updates to /acme/widgets/pulls/42 and opens Overview tab
    window.history.pushState(null, "", "/acme/widgets/pulls");
    const { unmount } = render(<App client={client} initialSession={authedSession} />);
    const prRow = await screen.findByText("deep link PR view");
    fireEvent.click(prRow.closest("button")!);
    expect(window.location.pathname).toBe("/acme/widgets/pulls/42");
    expect(await screen.findByRole("tab", { name: /^Overview/i })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    // 2. Click Back -> URL returns to /acme/widgets/pulls
    const backButton = await screen.findByRole("button", { name: /← Pull Requests/i });
    fireEvent.click(backButton);
    expect(window.location.pathname).toBe("/acme/widgets/pulls");
    expect(await screen.findByText("deep link PR view")).toBeInTheDocument();

    // 3. Browser Forward/Back popstate syncs selected PR cleanly
    act(() => {
      window.history.pushState(null, "", "/acme/widgets/pulls/42");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(await screen.findByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();

    act(() => {
      window.history.pushState(null, "", "/acme/widgets/pulls");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: /← Pull Requests/i })).not.toBeInTheDocument();
      expect(screen.getByText("deep link PR view")).toBeInTheDocument();
    });

    // 4. Creating a new PR updates the address bar to its numeric deep link
    fireEvent.click(screen.getByRole("button", { name: "New pull request" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Head branch" })).toHaveTextContent("feat/new-link");
    });
    fireEvent.change(screen.getByLabelText("Title"), {
      target: { value: "feat: created PR deep link" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create Pull Request" }));
    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/widgets/pulls/99");
    });
    unmount();

    // 5. Direct refresh on top-level numeric deep link renders PR detail view on Overview tab
    window.history.pushState(null, "", "/acme/widgets/pulls/42");
    const { unmount: unmountDirect } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();
    expect(await screen.findByText("deep link PR view")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");
    unmountDirect();

    // 5b. Direct refresh on legacy UUID deep link still renders PR detail view on Overview tab
    window.history.pushState(null, "", "/acme/widgets/pulls/pr-42");
    const { unmount: unmountLegacy } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();
    expect(await screen.findByText("deep link PR view")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");
    unmountLegacy();

    // 6. Direct refresh on nested org numeric deep link renders PR detail view on Overview tab
    window.history.pushState(null, "", "/acme/eng/widgets/pulls/42");
    const { unmount: unmountNested } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("button", { name: /← Pull Requests/i })).toBeInTheDocument();
    expect(await screen.findByText("deep link PR view")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");
    fireEvent.click(screen.getByRole("button", { name: /← Pull Requests/i }));
    expect(window.location.pathname).toBe("/acme/eng/widgets/-/pulls");
    unmountNested();
  });

  it("syncs Actions run detail selection with browser history and supports direct deep links (#167)", async () => {
    const sampleRun = {
      id: "run_123",
      tenant_id: "acme",
      repo_id: "acme/widgets",
      workflow_path: ".stravin/workflows/ci.cue",
      workflow_name: "CI",
      trigger_event: "push",
      ref_name: "refs/heads/main",
      commit_oid: "1111111111111111111111111111111111111111",
      tree_oid: "2222222222222222222222222222222222222222",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      temporal_workflow_id: "wf-123",
      temporal_run_id: "tr-123",
      actor_id: "usr_alice",
      actor_name: "Alice",
      run_number: 7,
      commit_title: "feat: actions deep link",
      created_at: "2026-11-28T10:00:00Z",
      started_at: "2026-11-28T10:00:05Z",
      completed_at: "2026-11-28T10:01:05Z",
      updated_at: "2026-11-28T10:01:05Z",
    };

    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/v1/run/runs?")) {
        return new Response(JSON.stringify({ runs: [sampleRun] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/v1/run/runs/run_123") {
        return new Response(JSON.stringify({ run: sampleRun, jobs: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/v1/run/runs/run_123/artifacts") {
        return new Response(JSON.stringify({ artifacts: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/overview")) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/orgs/") || url.includes("/users/")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const authedSession = {
      authenticated: true,
      user_id: "usr_alice",
      username: "alice",
      tenant_id: "acme",
    };

    // 1. Start on Actions list, click run -> URL updates to /acme/widgets/actions/runs/run_123
    window.history.pushState(null, "", "/acme/widgets/actions");
    const { unmount } = render(<App client={client} initialSession={authedSession} />);
    const runLink = await screen.findByRole("link", { name: "Feat actions deep link" });
    expect(runLink).toHaveAttribute("href", "/acme/widgets/actions/runs/run_123");
    fireEvent.click(runLink);
    expect(window.location.pathname).toBe("/acme/widgets/actions/runs/run_123");
    expect(await screen.findByRole("button", { name: /← Actions/i })).toBeInTheDocument();

    // 2. Click Back -> URL returns to /acme/widgets/actions
    fireEvent.click(screen.getByRole("button", { name: /← Actions/i }));
    expect(window.location.pathname).toBe("/acme/widgets/actions");
    expect(await screen.findByRole("link", { name: "Feat actions deep link" })).toBeInTheDocument();

    // 3. Browser Forward/Back popstate syncs run detail view cleanly
    act(() => {
      window.history.pushState(null, "", "/acme/widgets/actions/runs/run_123");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(await screen.findByRole("button", { name: /← Actions/i })).toBeInTheDocument();

    act(() => {
      window.history.pushState(null, "", "/acme/widgets/actions");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: /← Actions/i })).not.toBeInTheDocument();
      expect(screen.getByRole("link", { name: "Feat actions deep link" })).toBeInTheDocument();
    });
    unmount();

    // 4. Direct mount on single-org deep link renders RunDetailView
    window.history.pushState(null, "", "/acme/widgets/actions/runs/run_123");
    const { unmount: unmountDirect } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("button", { name: /← Actions/i })).toBeInTheDocument();
    expect(await screen.findByText(/run_123/)).toBeInTheDocument();
    unmountDirect();

    // 5. Direct mount on nested-org deep link renders RunDetailView and Back returns to /-/actions
    window.history.pushState(null, "", "/acme/eng/widgets/actions/runs/run_123");
    const { unmount: unmountNested } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("button", { name: /← Actions/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /← Actions/i }));
    expect(window.location.pathname).toBe("/acme/eng/widgets/-/actions");
    unmountNested();

    // 6. Opening a run with ?pr=42 shows ← Pull Request #42 and navigates back to PR Checks tab (#194)
    window.history.pushState(null, "", "/acme/widgets/actions/runs/run_123?pr=42");
    const { unmount: unmountPrOrigin } = render(<App client={client} initialSession={authedSession} />);
    const prBackBtn = await screen.findByRole("button", { name: "← Pull Request #42" });
    expect(screen.queryByRole("button", { name: "← Actions" })).not.toBeInTheDocument();
    fireEvent.click(prBackBtn);
    expect(window.location.pathname).toBe("/acme/widgets/pulls/42/checks");
    expect(window.location.search).toBe("");
    unmountPrOrigin();

    // 7. Nested-org run with ?pr=42 returns to /-/pulls/42/checks (#194)
    window.history.pushState(null, "", "/acme/eng/widgets/-/actions/runs/run_123?pr=42");
    const { unmount: unmountNestedPr } = render(<App client={client} initialSession={authedSession} />);
    const nestedPrBackBtn = await screen.findByRole("button", { name: "← Pull Request #42" });
    fireEvent.click(nestedPrBackBtn);
    expect(window.location.pathname).toBe("/acme/eng/widgets/-/pulls/42/checks");
    unmountNestedPr();

    // 8. Invalid ?pr= value falls back to ← Actions (#194)
    window.history.pushState(null, "", "/acme/widgets/actions/runs/run_123?pr=invalid");
    const { unmount: unmountBadPr } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("button", { name: "← Actions" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "← Actions" }));
    expect(window.location.pathname).toBe("/acme/widgets/actions");
    unmountBadPr();
  });

  it("syncs PR tab navigation with browser history and supports direct deep links (#171)", async () => {
    const samplePr = {
      id: "pr-42",
      tenant_id: "acme",
      repo_id: "acme/widgets",
      number: 42,
      title: "feat: PR tab deep links",
      description: "URL-synced PR tabs",
      author_id: "usr_alice",
      author_username: "alice",
      source_branch: "feat/pr-tabs",
      target_branch: "main",
      head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      base_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      created_at: "2026-11-29T10:00:00Z",
      updated_at: "2026-11-29T10:00:00Z",
    };

    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.endsWith("/diff")) {
        return new Response(
          JSON.stringify({ base_oid: samplePr.base_commit_oid, head_oid: samplePr.head_commit_oid, files: [] }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/commits")) {
        return new Response(
          JSON.stringify({ ref: samplePr.source_branch, total_commits: 0, commits: [], has_more: false }),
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
      if (url.includes("/signatures/")) {
        return new Response(JSON.stringify({ status: "VERIFIED" }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/run/repos/") && url.endsWith("/runs")) {
        return new Response(JSON.stringify({ runs: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/pulls/42") || url.endsWith("/pulls/pr-42")) {
        return new Response(JSON.stringify({ pull_request: samplePr, stack_members: [samplePr] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: [samplePr] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/overview")) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/orgs/") || url.includes("/users/")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const authedSession = {
      authenticated: true,
      user_id: "usr_alice",
      username: "alice",
      tenant_id: "acme",
    };

    // 1. Mount on PR Overview, click Commits -> Checks -> Files -> Overview and verify pushState URLs
    window.history.pushState(null, "", "/acme/widgets/pulls/42");
    const { unmount } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("tab", { name: /^Commits/i }));
    expect(window.location.pathname).toBe("/acme/widgets/pulls/42/commits");
    expect(screen.getByRole("tab", { name: /^Commits/i })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("tab", { name: /^Checks/i }));
    expect(window.location.pathname).toBe("/acme/widgets/pulls/42/checks");
    expect(screen.getByRole("tab", { name: /^Checks/i })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("tab", { name: /^Files Changed/i }));
    expect(window.location.pathname).toBe("/acme/widgets/pulls/42/files");
    expect(screen.getByRole("tab", { name: /^Files Changed/i })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("tab", { name: /^Overview/i }));
    expect(window.location.pathname).toBe("/acme/widgets/pulls/42");
    expect(screen.getByRole("tab", { name: /^Overview/i })).toHaveAttribute("aria-selected", "true");

    // 2. Browser Back/Forward (popstate) switches between PR tabs cleanly
    act(() => {
      window.history.pushState(null, "", "/acme/widgets/pulls/42/files");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.getByRole("tab", { name: /^Files Changed/i })).toHaveAttribute("aria-selected", "true");

    act(() => {
      window.history.pushState(null, "", "/acme/widgets/pulls/42/checks");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.getByRole("tab", { name: /^Checks/i })).toHaveAttribute("aria-selected", "true");
    unmount();

    // 3. Direct mount on /files, /checks, /commits, and nested-org /files opens directly to that tab
    const directCases: Array<{ path: string; tabName: RegExp }> = [
      { path: "/acme/widgets/pulls/42/files", tabName: /^Files Changed/i },
      { path: "/acme/widgets/pulls/42/checks", tabName: /^Checks/i },
      { path: "/acme/widgets/pulls/42/commits", tabName: /^Commits/i },
      { path: "/acme/eng/widgets/pulls/42/files", tabName: /^Files Changed/i },
    ];
    for (const tc of directCases) {
      window.history.pushState(null, "", tc.path);
      const { unmount: unmountCase } = render(<App client={client} initialSession={authedSession} />);
      expect(await screen.findByRole("tab", { name: tc.tabName })).toHaveAttribute("aria-selected", "true");
      unmountCase();
    }

    // 4. Direct mount on PR commit-scoped deep-link opens Files Changed scoped to that commit,
    //    and popstate transitions cleanly back to unscoped Files Changed.
    const commitSha = "3489f0b1234567890abcdef1234567890abcdef1";
    window.history.pushState(null, "", `/acme/widgets/pulls/42/commits/${commitSha}`);
    const { unmount: unmountCommit } = render(<App client={client} initialSession={authedSession} />);
    expect(await screen.findByRole("tab", { name: /^Files Changed/i })).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByTestId("commit-scope-trigger")).toHaveTextContent("Commit 3489f0b");

    act(() => {
      window.history.pushState(null, "", "/acme/widgets/pulls/42/files");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() => {
      expect(screen.getByTestId("commit-scope-trigger")).toHaveTextContent("All commits");
    });
    unmountCommit();
  });

  it("renders Public, Private, and Internal visibility badges next to the repo selector on repo routes (#209)", async () => {
    const baseRepos = mockRepos("acme", ["public-repo", "private-repo", "internal-repo"]);
    const repos: RepositoryItem[] = [
      { ...baseRepos[0]!, visibility: "public" },
      { ...baseRepos[1]!, visibility: "private" },
      { ...baseRepos[2]!, visibility: "internal" },
    ];
    const client = createStubClient(
      { acme: repos },
      {
        "acme/public-repo": { kind: "repo", org: "acme", repo: "public-repo" },
        "acme/private-repo": { kind: "repo", org: "acme", repo: "private-repo" },
        "acme/internal-repo": { kind: "repo", org: "acme", repo: "internal-repo" },
      },
    );

    const cases: Array<{ repo: string; expectedLabel: string }> = [
      { repo: "public-repo", expectedLabel: "Public" },
      { repo: "private-repo", expectedLabel: "Private" },
      { repo: "internal-repo", expectedLabel: "Internal" },
    ];

    for (const tc of cases) {
      window.history.pushState(null, "", `/acme/${tc.repo}`);
      const { unmount } = render(
        <App client={client} initialSession={{ authenticated: false }} />,
      );

      const header = screen.getByRole("banner");
      const switcherBtn = await within(header).findByRole("button", {
        name: "Switch repository",
      });
      const badge = await within(header).findByTestId("header-repo-visibility");
      expect(badge).toHaveTextContent(tc.expectedLabel);
      // Verify badge is rendered directly after the repo switcher control in the header breadcrumb row
      const switcherContainer = switcherBtn.parentElement;
      const badgeContainer = badge.parentElement;
      expect(switcherContainer?.nextElementSibling).toBe(badgeContainer);

      unmount();
    }
  });

  it("falls back to repo overview metadata for visibility badge on direct deep link when not in ownerRepos (#209)", async () => {
    const fallbackRepo = mockRepos("acme", ["deep-linked"])[0]!;
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/v1/resolve?")) {
        return new Response(
          JSON.stringify({ kind: "repo", org: "acme", repo: "deep-linked" }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/orgs/acme/repos") || url.includes("/users/acme/repos")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/v1/repos/acme/deep-linked/overview")) {
        return new Response(
          JSON.stringify({
            repository: { ...fallbackRepo, visibility: "public" },
            ref: "main",
            default_branch: "main",
            branch_count: 1,
            tag_count: 0,
            refs: [],
            total_commits: 1,
            entries: [],
            languages: [],
            readme: { present: false },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    window.history.pushState(null, "", "/acme/deep-linked");
    render(<App client={client} initialSession={{ authenticated: false }} />);

    const header = screen.getByRole("banner");
    const badge = await within(header).findByTestId("header-repo-visibility");
    expect(badge).toHaveTextContent("Public");
  });

  it("hides header visibility badge on non-repository routes and when visibility is unknown (#209)", async () => {
    const client = createStubClient(
      { acme: mockRepos("acme", ["widgets"]) },
      {
        alice: { kind: "user", username: "alice", canonical_path: "alice" },
        acme: { kind: "org", org: "acme", canonical_path: "acme", redirect: false },
      },
    );

    const nonRepoRoutes = ["/", "/search", "/settings", "/alice", "/acme"];
    for (const route of nonRepoRoutes) {
      window.history.pushState(null, "", route);
      const { unmount } = render(
        <App client={client} initialSession={{ authenticated: false }} />,
      );
      const header = screen.getByRole("banner");
      expect(within(header).queryByTestId("header-repo-visibility")).not.toBeInTheDocument();
      unmount();
    }

    // Repo route where repo is absent from ownerRepos and overview 404s -> badge stays hidden
    const emptyClient = createStubClient(
      {},
      { "acme/unknown": { kind: "repo", org: "acme", repo: "unknown" } },
    );
    window.history.pushState(null, "", "/acme/unknown");
    render(<App client={emptyClient} initialSession={{ authenticated: false }} />);
    const header = screen.getByRole("banner");
    await within(header).findByRole("button", { name: "Switch repository" });
    expect(within(header).queryByTestId("header-repo-visibility")).not.toBeInTheDocument();
  });
});

describe("Persist selected branch across repo sections (#240)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    clearPersistedRepoRefs();
    window.history.pushState(null, "", "/");
  });

  afterEach(() => {
    clearPersistedRepoRefs();
    vi.restoreAllMocks();
  });

  function createRepoBranchStubClient() {
    const repoCatalog: Record<string, RepositoryItem[]> = {
      acme: mockRepos("acme", ["widgets", "gadgets"]),
      otherorg: mockRepos("otherorg", ["tools"]),
    };
    const refsByRepo: Record<string, Array<{ name: string; short_name: string; target_oid: string; kind: "branch" | "tag"; is_default?: boolean }>> = {
      "acme/widgets": [
        { name: "refs/heads/main", short_name: "main", target_oid: "1111111", kind: "branch", is_default: true },
        { name: "refs/heads/feat/lsm-pack", short_name: "feat/lsm-pack", target_oid: "2222222", kind: "branch" },
        { name: "refs/heads/release/v2", short_name: "release/v2", target_oid: "3333333", kind: "branch" },
      ],
      "acme/gadgets": [
        { name: "refs/heads/main", short_name: "main", target_oid: "4444444", kind: "branch", is_default: true },
      ],
      "otherorg/tools": [
        { name: "refs/heads/main", short_name: "main", target_oid: "5555555", kind: "branch", is_default: true },
      ],
    };

    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();

      if (url.startsWith("/api/v1/resolve?")) {
        const params = new URLSearchParams(url.slice("/api/v1/resolve?".length));
        const path = params.get("path") ?? "";
        const [org, repo] = path.split("/");
        if (org && repo && refsByRepo[`${org}/${repo}`]) {
          return new Response(JSON.stringify({ kind: "repo", org, repo }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
      }

      const matchOrgRepos = url.match(/\/api\/v1\/orgs\/([^/?]+)\/repos/);
      if (matchOrgRepos) {
        const org = decodeURIComponent(matchOrgRepos[1] ?? "");
        return new Response(JSON.stringify({ repositories: repoCatalog[org] ?? [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      const matchResolveRef = url.match(/\/api\/v1\/repos\/([^/]+)\/([^/]+)\/resolve-ref\?(.+)/);
      if (matchResolveRef) {
        const org = decodeURIComponent(matchResolveRef[1] ?? "");
        const repo = decodeURIComponent(matchResolveRef[2] ?? "");
        const tail = new URLSearchParams(matchResolveRef[3] ?? "").get("path") ?? "";
        const repoRefs = refsByRepo[`${org}/${repo}`] ?? [];
        const matched = repoRefs.find(
          (r) => tail === r.short_name || tail.startsWith(`${r.short_name}/`),
        );
        const ref = matched ? matched.short_name : tail.split("/")[0] ?? "";
        const path = matched
          ? tail.slice(matched.short_name.length).replace(/^\/+/, "")
          : tail.split("/").slice(1).join("/");
        return new Response(JSON.stringify({ ref, path }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      const matchOverview = url.match(/\/api\/v1\/repos\/([^/]+)\/([^/]+)\/overview(?:\?(.*))?$/);
      if (matchOverview) {
        const org = decodeURIComponent(matchOverview[1] ?? "");
        const repo = decodeURIComponent(matchOverview[2] ?? "");
        const refParam = new URLSearchParams(matchOverview[3] ?? "").get("ref") || "main";
        const repoRefs = refsByRepo[`${org}/${repo}`] ?? [];
        return new Response(
          JSON.stringify({
            repository: {
              id: `${org}-${repo}`,
              tenant_id: org,
              owner_type: "org",
              owner_slug: org,
              name: repo,
              full_name: `${org}/${repo}`,
              description: `${repo} repository`,
              visibility: "public",
              default_branch: "main",
              languages: { Go: 1000 },
              topics: [],
              license_spdx: "Apache-2.0",
              homepage_url: "",
              release_count: 0,
              watch_count: 0,
              star_count: 0,
              open_pr_count: 0,
              ci_status: "passing",
              created_at: "2026-01-01T00:00:00Z",
              updated_at: "2026-01-02T00:00:00Z",
            },
            ref: refParam,
            default_branch: "main",
            head_oid: "1111111",
            branch_count: repoRefs.length,
            tag_count: 0,
            total_commits: 5,
            refs: repoRefs,
            entries: [
              {
                name: "README.md",
                path: "README.md",
                mode: "100644",
                type: "blob",
                oid: "blob-readme",
                size_bytes: 24,
              },
            ],
            readme: { present: false, path: "" },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      const matchBlob = url.match(/\/api\/v1\/repos\/([^/]+)\/([^/]+)\/blob\?(.+)/);
      if (matchBlob) {
        const params = new URLSearchParams(matchBlob[3] ?? "");
        const ref = params.get("ref") || "main";
        const path = params.get("path") || "README.md";
        return new Response(
          JSON.stringify({
            ref,
            path,
            oid: "blob-readme",
            size_bytes: 24,
            is_binary: false,
            content: `# ${ref}\nHello from ${ref}\n`,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url.includes("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (url.includes("/runs") || url.includes("/workflows")) {
        return new Response(JSON.stringify({ runs: [], workflows: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      return new Response(JSON.stringify({ error: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      });
    });

    return new StravinApiClient({ baseUrl: "", fetchImpl });
  }

  it("keeps selected non-default branch in file view when clicking Code tab", async () => {
    const client = createRepoBranchStubClient();
    window.history.pushState(null, "", "/acme/widgets/blob/main/README.md");
    render(<App client={client} initialSession={{ authenticated: false }} />);

    // Wait for file view branch selector to render on main
    const branchTrigger = await screen.findByRole("button", {
      name: /Switch branch or tag, current ref main/i,
    });
    fireEvent.click(branchTrigger);

    // Switch to non-default branch feat/lsm-pack
    const featureOption = await screen.findByRole("menuitem", { name: /feat\/lsm-pack/i });
    fireEvent.click(featureOption);

    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/widgets/blob/feat/lsm-pack/README.md");
      expect(getPersistedRepoRef("acme", "widgets")).toBe("feat/lsm-pack");
    });

    // Click Code nav tab -> should navigate to /acme/widgets/tree/feat/lsm-pack, NOT /acme/widgets
    const nav = screen.getByRole("navigation", { name: "Primary" });
    fireEvent.click(within(nav).getByRole("link", { name: "Code" }));

    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/widgets/tree/feat/lsm-pack");
    });
  });

  it("preserves selected branch across file view -> Pull Requests -> Actions -> Code", async () => {
    const client = createRepoBranchStubClient();
    window.history.pushState(null, "", "/acme/widgets/blob/feat/lsm-pack/README.md");
    render(<App client={client} initialSession={{ authenticated: false }} />);

    await waitFor(() => {
      expect(getPersistedRepoRef("acme", "widgets")).toBe("feat/lsm-pack");
    });

    const nav = screen.getByRole("navigation", { name: "Primary" });
    fireEvent.click(within(nav).getByRole("link", { name: "Pull Requests" }));
    expect(window.location.pathname).toBe("/acme/widgets/pulls");

    fireEvent.click(within(nav).getByRole("link", { name: "Actions" }));
    expect(window.location.pathname).toBe("/acme/widgets/actions");

    fireEvent.click(within(nav).getByRole("link", { name: "Code" }));
    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/widgets/tree/feat/lsm-pack");
    });
  });

  it("deep-linking to an explicit ref URL overrides stored ref and updates it", async () => {
    setPersistedRepoRef("acme", "widgets", "feat/lsm-pack", "main");
    const client = createRepoBranchStubClient();
    window.history.pushState(null, "", "/acme/widgets/blob/release/v2/README.md");
    render(<App client={client} initialSession={{ authenticated: false }} />);

    await waitFor(() => {
      expect(getPersistedRepoRef("acme", "widgets")).toBe("release/v2");
    });

    const nav = screen.getByRole("navigation", { name: "Primary" });
    fireEvent.click(within(nav).getByRole("link", { name: "Code" }));
    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/widgets/tree/release/v2");
    });
  });

  it("does not leak selected branch when switching to another repository", async () => {
    setPersistedRepoRef("acme", "widgets", "feat/lsm-pack", "main");
    const client = createRepoBranchStubClient();
    window.history.pushState(null, "", "/acme/gadgets/pulls");
    render(<App client={client} initialSession={{ authenticated: false }} />);

    const nav = screen.getByRole("navigation", { name: "Primary" });
    fireEvent.click(within(nav).getByRole("link", { name: "Code" }));

    await waitFor(() => {
      expect(window.location.pathname).toBe("/acme/gadgets");
    });
    expect(getPersistedRepoRef("acme", "gadgets")).toBeUndefined();
    expect(getPersistedRepoRef("acme", "widgets")).toBe("feat/lsm-pack");
  });
});

describe("Unified shell header & attached tab navigation (#287)", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  function createUnifiedNavStubClient() {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/v1/resolve?")) {
        const params = new URLSearchParams(url.slice("/api/v1/resolve?".length));
        const path = params.get("path") ?? "";
        if (path === "alice" || path === "bob") {
          return new Response(
            JSON.stringify({ kind: "user", username: path, canonical_path: path }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (path === "acme" || path === "acme/eng") {
          return new Response(
            JSON.stringify({ kind: "org", org: path, canonical_path: path, redirect: false }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (path === "acme/widgets") {
          return new Response(
            JSON.stringify({ kind: "repo", org: "acme", repo: "widgets" }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
      }
      if (url.endsWith("/api/v1/orgs/acme") || url.endsWith("/api/v1/orgs/acme%2Feng")) {
        const isNested = url.includes("acme%2Feng");
        return new Response(
          JSON.stringify({
            id: isNested ? "org_eng" : "org_acme",
            tenant_id: "acme",
            slug: isNested ? "eng" : "acme",
            full_path: isNested ? "acme/eng" : "acme",
            display_name: isNested ? "Acme Eng" : "Acme Corp",
            description: "Engineering org",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            member_count: 1,
            team_count: 1,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/users/alice") || url.endsWith("/api/v1/users/bob")) {
        const u = url.endsWith("/alice") ? "alice" : "bob";
        return new Response(
          JSON.stringify({
            principal_id: `u_${u}`,
            tenant_id: "default",
            username: u,
            display_name: u === "alice" ? "Alice Dev" : "Bob Dev",
            bio: "Builder",
            company: "",
            location: "",
            website_url: "",
            avatar_url: "",
            pinned_repo_ids: [],
            follower_count: 1,
            following_count: 1,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/contributions")) {
        return new Response(JSON.stringify({ total_contributions: 0, days: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/overview")) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/repos")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/members")) {
        return new Response(JSON.stringify({ members: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/teams")) {
        return new Response(JSON.stringify({ teams: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/invitations")) {
        return new Response(JSON.stringify({ invitations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/children") || url.includes("/orgs")) {
        return new Response(JSON.stringify({ organizations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    return new StravinApiClient({ baseUrl: "", fetchImpl });
  }

  it("renders attached tab bar in shell <header> on Org and Org Settings routes without duplicate in-page chrome", async () => {
    const client = createUnifiedNavStubClient();
    const authedSession = { authenticated: true, username: "alice", role: "admin" };

    window.history.pushState(null, "", "/acme");
    render(<App client={client} initialSession={authedSession} />);

    const header = screen.getByRole("banner");
    expect(await within(header).findByRole("link", { name: "acme" })).toHaveAttribute("href", "/acme");

    const nav = within(header).getByRole("navigation", { name: "Primary" });
    expect(nav.className).toContain("border-t border-border-subtle/60");
    expect(within(nav).getAllByRole("link").map((b) => b.textContent)).toEqual([
      "Overview",
      "Organizations",
      "Repositories",
      "Pull Requests",
      "People",
      "Settings",
    ]);
    expect(within(nav).queryByRole("link", { name: "Teams" })).toBeNull();
    expect(within(nav).getByRole("link", { name: "Overview" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // Wait for OrgProfilePage content and verify no duplicate in-page header or tab nav
    const main = screen.getByRole("main");
    await waitFor(() => {
      expect(within(main).queryByText(/Loading organization/i)).toBeNull();
    });
    expect(main.querySelector("header")).toBeNull();
    expect(within(main).queryByRole("navigation", { name: "Organization sections" })).toBeNull();

    // Clicking shell Repositories tab updates URL & active state
    fireEvent.click(within(nav).getByRole("link", { name: "Repositories" }));
    expect(window.location.pathname + window.location.search).toBe("/acme?tab=repositories");
    expect(within(nav).getByRole("link", { name: "Repositories" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // Clicking shell Settings tab navigates to /acme/-/settings, keeps org breadcrumb & shell tabs, and omits in-page header/context switcher
    fireEvent.click(within(nav).getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe("/acme/-/settings");
    expect(within(header).getByRole("link", { name: "acme" })).toHaveAttribute("href", "/acme");
    expect(within(nav).getByRole("link", { name: "Settings" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    await waitFor(() => {
      expect(within(main).getByRole("navigation", { name: "Organization settings navigation" })).toBeInTheDocument();
    });
    expect(main.querySelector("header")).toBeNull();
    expect(within(main).queryByRole("navigation", { name: "Organization sections" })).toBeNull();
    expect(within(main).queryByRole("button", { name: /Switch settings context/i })).toBeNull();
  });

  it("renders attached tab bar and username breadcrumb in shell <header> on User Profile and User Settings routes", async () => {
    const client = createUnifiedNavStubClient();
    const authedSession = { authenticated: true, username: "alice", role: "member" };

    // Own profile: includes Settings tab
    window.history.pushState(null, "", "/alice");
    const { unmount } = render(<App client={client} initialSession={authedSession} />);

    const header = screen.getByRole("banner");
    expect(await within(header).findByRole("link", { name: "alice" })).toHaveAttribute("href", "/alice");

    const nav = within(header).getByRole("navigation", { name: "Primary" });
    expect(nav.className).toContain("border-t border-border-subtle/60");
    expect(within(nav).getAllByRole("link").map((b) => b.textContent)).toEqual([
      "Overview",
      "Repositories",
      "Activity",
      "Settings",
    ]);
    expect(within(nav).getByRole("link", { name: "Overview" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // UserProfilePage keeps profile sidebar but has no duplicate in-page tab nav
    const main = screen.getByRole("main");
    expect(await within(main).findByText("Alice Dev")).toBeInTheDocument();
    expect(within(main).queryByRole("navigation", { name: "User profile sections" })).toBeNull();

    // Clicking shell Repositories tab updates URL and renders repo search
    fireEvent.click(within(nav).getByRole("link", { name: "Repositories" }));
    expect(window.location.pathname + window.location.search).toBe("/alice?tab=repositories");
    expect(within(nav).getByRole("link", { name: "Repositories" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // Clicking shell Settings tab navigates to /settings, keeps Stravin / alice breadcrumb and shell user tabs
    fireEvent.click(within(nav).getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe("/settings");
    expect(within(header).getByRole("link", { name: "alice" })).toHaveAttribute("href", "/alice");
    expect(within(nav).getByRole("link", { name: "Settings" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    await waitFor(() => {
      expect(
        within(main).getAllByRole("navigation", { name: "User settings navigation" }).length,
      ).toBeGreaterThan(0);
    });
    expect(main.querySelector("header")).toBeNull();
    expect(within(main).queryByRole("button", { name: /Switch settings context/i })).toBeNull();
    unmount();

    // Viewing another user's profile omits Settings tab
    window.history.pushState(null, "", "/bob");
    render(<App client={client} initialSession={authedSession} />);
    const bobHeader = screen.getByRole("banner");
    expect(await within(bobHeader).findByRole("link", { name: "bob" })).toHaveAttribute("href", "/bob");
    const bobNav = within(bobHeader).getByRole("navigation", { name: "Primary" });
    expect(within(bobNav).getAllByRole("link").map((b) => b.textContent)).toEqual([
      "Overview",
      "Repositories",
      "Activity",
    ]);
  });

  it("supports native modifier-click and middle-click on Repo, Org, and User section tabs (#378)", async () => {
    const client = createUnifiedNavStubClient();
    const authedSession = { authenticated: true, username: "alice", role: "admin" };

    const assertModifierClicksDoNotHijack = (
      link: HTMLElement,
      expectedPath: string,
      activeTab: HTMLElement,
    ) => {
      const modifierCases: Array<MouseEventInit> = [
        { metaKey: true, button: 0 },
        { ctrlKey: true, button: 0 },
        { shiftKey: true, button: 0 },
        { altKey: true, button: 0 },
        { button: 1 },
      ];
      for (const init of modifierCases) {
        const ev = new MouseEvent("click", {
          bubbles: true,
          cancelable: true,
          ...init,
        });
        fireEvent(link, ev);
        expect(ev.defaultPrevented).toBe(false);
        expect(window.location.pathname + window.location.search).toBe(expectedPath);
        expect(activeTab).toHaveAttribute("aria-current", "page");
      }
    };

    const assertPrimaryClickNavigates = (link: HTMLElement, expectedNextPath: string) => {
      const ev = new MouseEvent("click", {
        bubbles: true,
        cancelable: true,
        button: 0,
      });
      fireEvent(link, ev);
      expect(ev.defaultPrevented).toBe(true);
      expect(window.location.pathname + window.location.search).toBe(expectedNextPath);
    };

    // 1. Repository section tabs (top-level org) + mobile drawer
    window.history.pushState(null, "", "/acme/widgets");
    const { unmount: unmountRepo } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const repoHeader = screen.getByRole("banner");
    const repoNav = await within(repoHeader).findByRole("navigation", { name: "Primary" });

    const codeTab = within(repoNav).getByRole("link", { name: "Code" });
    const pullsTab = within(repoNav).getByRole("link", { name: "Pull Requests" });
    const actionsTab = within(repoNav).getByRole("link", { name: "Actions" });
    const repoSettingsTab = within(repoNav).getByRole("link", { name: "Settings" });

    expect(codeTab.tagName).toBe("A");
    expect(codeTab).toHaveAttribute("href", "/acme/widgets");
    expect(pullsTab).toHaveAttribute("href", "/acme/widgets/pulls");
    expect(actionsTab).toHaveAttribute("href", "/acme/widgets/actions");
    expect(repoSettingsTab).toHaveAttribute("href", "/acme/widgets/settings");
    expect(codeTab).toHaveAttribute("aria-current", "page");

    assertModifierClicksDoNotHijack(pullsTab, "/acme/widgets", codeTab);

    // Check mobile drawer repo section links too
    fireEvent.click(within(repoHeader).getByRole("button", { name: "Open navigation menu" }));
    const drawer = screen.getByRole("dialog", { name: "Stravin Navigation" });
    const drawerPullsLink = within(drawer).getByRole("link", { name: "Pull Requests" });
    expect(drawerPullsLink).toHaveAttribute("href", "/acme/widgets/pulls");
    assertModifierClicksDoNotHijack(drawerPullsLink, "/acme/widgets", codeTab);

    // Primary click navigates in-app
    assertPrimaryClickNavigates(pullsTab, "/acme/widgets/pulls");
    expect(pullsTab).toHaveAttribute("aria-current", "page");
    unmountRepo();

    // 2. Repository section tabs (nested org uses /-/<tab>)
    window.history.pushState(null, "", "/acme/eng/api");
    const { unmount: unmountNestedRepo } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const nestedRepoNav = await within(screen.getByRole("banner")).findByRole("navigation", {
      name: "Primary",
    });
    expect(within(nestedRepoNav).getByRole("link", { name: "Code" })).toHaveAttribute(
      "href",
      "/acme/eng/api",
    );
    expect(within(nestedRepoNav).getByRole("link", { name: "Pull Requests" })).toHaveAttribute(
      "href",
      "/acme/eng/api/-/pulls",
    );
    expect(within(nestedRepoNav).getByRole("link", { name: "Actions" })).toHaveAttribute(
      "href",
      "/acme/eng/api/-/actions",
    );
    expect(within(nestedRepoNav).getByRole("link", { name: "Settings" })).toHaveAttribute(
      "href",
      "/acme/eng/api/-/settings",
    );
    unmountNestedRepo();

    // 3. Organization section tabs (top-level org)
    window.history.pushState(null, "", "/acme");
    const { unmount: unmountOrg } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const orgHeader = screen.getByRole("banner");
    expect(await within(orgHeader).findByRole("link", { name: "acme" })).toHaveAttribute(
      "href",
      "/acme",
    );
    const orgNav = within(orgHeader).getByRole("navigation", { name: "Primary" });

    const orgOverview = within(orgNav).getByRole("link", { name: "Overview" });
    const orgOrgs = within(orgNav).getByRole("link", { name: "Organizations" });
    const orgRepos = within(orgNav).getByRole("link", { name: "Repositories" });
    const orgPulls = within(orgNav).getByRole("link", { name: "Pull Requests" });
    const orgPeople = within(orgNav).getByRole("link", { name: "People" });
    const orgSettings = within(orgNav).getByRole("link", { name: "Settings" });

    expect(orgOverview).toHaveAttribute("href", "/acme");
    expect(orgOrgs).toHaveAttribute("href", "/acme?tab=organizations");
    expect(orgRepos).toHaveAttribute("href", "/acme?tab=repositories");
    expect(orgPulls).toHaveAttribute("href", "/acme?tab=pulls");
    expect(orgPeople).toHaveAttribute("href", "/acme?tab=people");
    expect(orgSettings).toHaveAttribute("href", "/acme/-/settings");
    expect(orgOverview).toHaveAttribute("aria-current", "page");

    assertModifierClicksDoNotHijack(orgRepos, "/acme", orgOverview);
    assertPrimaryClickNavigates(orgRepos, "/acme?tab=repositories");
    expect(orgRepos).toHaveAttribute("aria-current", "page");
    unmountOrg();

    // 4. User section tabs (own profile with Settings)
    window.history.pushState(null, "", "/alice");
    const { unmount: unmountUser } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const userHeader = screen.getByRole("banner");
    expect(await within(userHeader).findByRole("link", { name: "alice" })).toHaveAttribute(
      "href",
      "/alice",
    );
    const userNav = within(userHeader).getByRole("navigation", { name: "Primary" });

    const userOverview = within(userNav).getByRole("link", { name: "Overview" });
    const userRepos = within(userNav).getByRole("link", { name: "Repositories" });
    const userActivity = within(userNav).getByRole("link", { name: "Activity" });
    const userSettings = within(userNav).getByRole("link", { name: "Settings" });

    expect(userOverview).toHaveAttribute("href", "/alice");
    expect(userRepos).toHaveAttribute("href", "/alice?tab=repositories");
    expect(userActivity).toHaveAttribute("href", "/alice?tab=activity");
    expect(userSettings).toHaveAttribute("href", "/settings");
    expect(userOverview).toHaveAttribute("aria-current", "page");

    assertModifierClicksDoNotHijack(userActivity, "/alice", userOverview);
    assertPrimaryClickNavigates(userActivity, "/alice?tab=activity");
    expect(userActivity).toHaveAttribute("aria-current", "page");
    unmountUser();
  });
});

describe("Header icon-only brand & org/user avatars (#290)", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  function createHeaderAvatarStubClient() {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/v1/resolve?")) {
        const params = new URLSearchParams(url.slice("/api/v1/resolve?".length));
        const path = params.get("path") ?? "";
        if (path === "alice" || path === "bob") {
          return new Response(
            JSON.stringify({ kind: "user", username: path, canonical_path: path }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (
          path === "acme" ||
          path === "acme/eng" ||
          path === "acme/eng/payments" ||
          path === "hello" ||
          path === "hello/world"
        ) {
          return new Response(
            JSON.stringify({ kind: "org", org: path, canonical_path: path, redirect: false }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (path === "test/files-for-me") {
          return new Response(
            JSON.stringify({ kind: "repo", org: "test", repo: "files-for-me", canonical_path: path }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (path === "alice/my-repo") {
          return new Response(
            JSON.stringify({ kind: "repo", org: "alice", repo: "my-repo", canonical_path: path }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
        if (path === "acme/platform") {
          return new Response(
            JSON.stringify({ kind: "repo", org: "acme", repo: "platform", canonical_path: path }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          );
        }
      }
      if (url.endsWith("/api/v1/orgs/acme")) {
        return new Response(
          JSON.stringify({
            id: "org_acme",
            tenant_id: "acme",
            slug: "acme",
            full_path: "acme",
            display_name: "Acme Corp",
            description: "Acme engineering",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/orgs/acme?v=org1",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            member_count: 1,
            team_count: 1,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/orgs/acme%2Feng")) {
        return new Response(
          JSON.stringify({
            id: "org_eng",
            tenant_id: "acme",
            slug: "eng",
            full_path: "acme/eng",
            display_name: "Acme Eng",
            description: "Nested org",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/orgs/acme%2Feng?v=eng1",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            member_count: 1,
            team_count: 1,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/orgs/acme%2Feng%2Fpayments")) {
        return new Response(
          JSON.stringify({
            id: "org_payments",
            tenant_id: "acme",
            slug: "payments",
            full_path: "acme/eng/payments",
            display_name: "Payments Team",
            description: "Deep nested org",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/orgs/acme%2Feng%2Fpayments?v=pay1",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            member_count: 1,
            team_count: 1,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/orgs/hello")) {
        return new Response(
          JSON.stringify({
            id: "org_hello",
            tenant_id: "hello",
            slug: "hello",
            full_path: "hello",
            display_name: "Hello Org",
            description: "Root org",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/orgs/hello?v=hello1",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            member_count: 1,
            team_count: 1,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld")) {
        return new Response(
          JSON.stringify({
            id: "org_world",
            tenant_id: "hello",
            slug: "world",
            full_path: "hello/world",
            display_name: "World Suborg",
            description: "Child org",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/orgs/hello%2Fworld?v=world1",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            member_count: 1,
            team_count: 1,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (
        url.endsWith("/api/v1/orgs/missing-org") ||
        url.endsWith("/api/v1/orgs/missing-parent") ||
        url.endsWith("/api/v1/orgs/missing-parent%2Fmissing-child")
      ) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.endsWith("/api/v1/orgs/test")) {
        return new Response(
          JSON.stringify({
            id: "org_test",
            tenant_id: "default",
            slug: "test",
            full_path: "test",
            display_name: "Test User",
            description: "",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/orgs/test",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            is_personal: true,
            member_count: 1,
            team_count: 0,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/orgs/alice")) {
        return new Response(
          JSON.stringify({
            id: "org_alice",
            tenant_id: "default",
            slug: "alice",
            full_path: "alice",
            display_name: "Alice Dev",
            description: "",
            verified_domain: "",
            domain_verified: false,
            avatar_url: "/api/v1/avatars/users/alice?v=alice2",
            website_url: "",
            location: "",
            pinned_repo_ids: [],
            is_personal: true,
            member_count: 1,
            team_count: 0,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/users/test")) {
        return new Response(
          JSON.stringify({
            principal_id: "u_test",
            tenant_id: "default",
            username: "test",
            display_name: "Test User",
            bio: "",
            company: "",
            location: "",
            website_url: "",
            avatar_url: "/api/v1/avatars/users/test?v=u1",
            pinned_repo_ids: [],
            follower_count: 0,
            following_count: 0,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/users/alice")) {
        return new Response(
          JSON.stringify({
            principal_id: "u_alice",
            tenant_id: "default",
            username: "alice",
            display_name: "Alice Dev",
            bio: "",
            company: "",
            location: "",
            website_url: "",
            avatar_url: "/api/v1/avatars/users/alice?v=alice2",
            pinned_repo_ids: [],
            follower_count: 0,
            following_count: 0,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/v1/users/bob")) {
        return new Response(
          JSON.stringify({
            principal_id: "u_bob",
            tenant_id: "default",
            username: "bob",
            display_name: "Bob Builder",
            bio: "",
            company: "",
            location: "",
            website_url: "",
            avatar_url: "/api/v1/avatars/users/bob?v=bob1",
            pinned_repo_ids: [],
            follower_count: 0,
            following_count: 0,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-01-01T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/overview")) {
        return new Response(JSON.stringify({ error: "not found" }), {
          status: 404,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/repos")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/contributions")) {
        return new Response(JSON.stringify({ total_contributions: 0, days: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/members")) {
        return new Response(JSON.stringify({ members: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/teams")) {
        return new Response(JSON.stringify({ teams: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/invitations")) {
        return new Response(JSON.stringify({ invitations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/children") || url.includes("/orgs")) {
        return new Response(JSON.stringify({ organizations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    return new StravinApiClient({ baseUrl: "", fetchImpl });
  }

  it("shows 'Stravin' text beside StravinMark on dashboard and non-owner pages (#298)", () => {
    const client = createHeaderAvatarStubClient();
    for (const route of ["/", "/search", "/new", "/orgs/new"]) {
      window.history.pushState(null, "", route);
      const { unmount } = render(<App client={client} initialSession={{ authenticated: false }} />);

      const header = screen.getByRole("banner");
      const homeLink = within(header).getByRole("link", { name: "Stravin" });
      expect(homeLink).toHaveAttribute("href", "/");
      expect(homeLink.querySelector("svg")).not.toBeNull();
      expect(within(homeLink).getByText("Stravin")).toBeInTheDocument();
      expect(within(header).queryByText("/", { selector: "span" })).not.toBeInTheDocument();
      unmount();
    }
  });

  it("keeps icon-only StravinMark home link without 'Stravin' text on org, repo, and user pages (#298)", async () => {
    const client = createHeaderAvatarStubClient();
    const authedSession = { authenticated: true, username: "alice", role: "admin" };

    // 1. Org page
    window.history.pushState(null, "", "/acme");
    const { unmount: unmountOrg } = render(<App client={client} initialSession={authedSession} />);
    const orgHeader = screen.getByRole("banner");
    expect(await within(orgHeader).findByRole("link", { name: "acme" })).toHaveAttribute("href", "/acme");
    const orgHomeLink = within(orgHeader).getByRole("link", { name: "Stravin" });
    expect(orgHomeLink.querySelector("svg")).not.toBeNull();
    expect(orgHomeLink.textContent?.trim()).toBe("");
    expect(within(orgHeader).queryByText("Stravin")).not.toBeInTheDocument();
    unmountOrg();

    // 2. Repo page
    window.history.pushState(null, "", "/acme/eng/api/-/pulls");
    const { container: repoContainer, unmount: unmountRepo } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const repoHeader = repoContainer.querySelector("header") as HTMLElement;
    expect(repoHeader).not.toBeNull();
    const repoHomeLink = within(repoHeader).getByRole("link", { name: "Stravin" });
    expect(repoHomeLink.querySelector("svg")).not.toBeNull();
    expect(repoHomeLink.textContent?.trim()).toBe("");
    expect(within(repoHeader).queryByText("Stravin")).not.toBeInTheDocument();
    unmountRepo();

    // 3. User page
    window.history.pushState(null, "", "/alice");
    const { unmount: unmountUser } = render(<App client={client} initialSession={authedSession} />);
    const userHeader = screen.getByRole("banner");
    expect(await within(userHeader).findByRole("link", { name: "alice" })).toHaveAttribute("href", "/alice");
    const userHomeLink = within(userHeader).getByRole("link", { name: "Stravin" });
    expect(userHomeLink.querySelector("svg")).not.toBeNull();
    expect(userHomeLink.textContent?.trim()).toBe("");
    expect(within(userHeader).queryByText("Stravin")).not.toBeInTheDocument();
    unmountUser();
  });

  it("renders org avatar beside org name on org overview, org settings, and repo pages (including nested orgs)", async () => {
    const client = createHeaderAvatarStubClient();
    const authedSession = { authenticated: true, username: "alice", role: "admin" };

    // 1. Org overview
    window.history.pushState(null, "", "/acme");
    const { unmount } = render(<App client={client} initialSession={authedSession} />);
    const header = screen.getByRole("banner");
    expect(await within(header).findByRole("link", { name: "acme" })).toHaveAttribute("href", "/acme");
    expect(within(header).queryByText("Stravin")).not.toBeInTheDocument();
    expect(within(header).queryByText("/", { selector: "span" })).not.toBeInTheDocument();

    await waitFor(() => {
      const orgAvatar = header.querySelector('[data-avatar-kind="org"]') as HTMLImageElement | null;
      expect(orgAvatar).not.toBeNull();
      expect(orgAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme?v=org1");
      expect(orgAvatar).toHaveAttribute("alt", "Acme Corp avatar");
    });

    // 2. Org settings
    const nav = within(header).getByRole("navigation", { name: "Primary" });
    fireEvent.click(within(nav).getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe("/acme/-/settings");
    expect(within(header).queryByText("/", { selector: "span" })).not.toBeInTheDocument();
    const settingsOrgAvatar = header.querySelector('[data-avatar-kind="org"]') as HTMLImageElement | null;
    expect(settingsOrgAvatar).not.toBeNull();
    expect(settingsOrgAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme?v=org1");
    unmount();

    // 3. Nested org repo page: [StravinMark] [acme-avatar] acme / [eng-avatar] eng / [repo-switcher]
    window.history.pushState(null, "", "/acme/eng/api/-/pulls");
    const { container: nestedContainer, unmount: unmountNested } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const nestedHeader = nestedContainer.querySelector("header") as HTMLElement;
    expect(nestedHeader).not.toBeNull();
    const acmeSegLink = within(nestedHeader).getByRole("link", { name: "acme" });
    const engSegLink = within(nestedHeader).getByRole("link", { name: "eng" });
    expect(acmeSegLink).toHaveAttribute("href", "/acme");
    expect(engSegLink).toHaveAttribute("href", "/acme/eng");
    // Only 2 '/' separators: acme / eng and eng / repo-switcher (no leading '/')
    expect(within(nestedHeader).getAllByText("/", { selector: "span" })).toHaveLength(2);
    await waitFor(() => {
      const nestedAvatars = nestedHeader.querySelectorAll('[data-avatar-kind="org"]');
      expect(nestedAvatars).toHaveLength(2);
      const acmeAvatar = acmeSegLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      const engAvatar = engSegLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      expect(acmeAvatar).not.toBeNull();
      expect(acmeAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme?v=org1");
      expect(acmeAvatar).toHaveAttribute("alt", "Acme Corp avatar");
      expect(engAvatar).not.toBeNull();
      expect(engAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme%2Feng?v=eng1");
      expect(engAvatar).toHaveAttribute("alt", "Acme Eng avatar");
    });
    unmountNested();

    // 4. Graceful deterministic fallback when getOrgProfile returns 404
    window.history.pushState(null, "", "/missing-org/demo/pulls");
    const { container: fallbackContainer, unmount: unmountFallback } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const fallbackHeader = fallbackContainer.querySelector("header") as HTMLElement;
    expect(fallbackHeader).not.toBeNull();
    const fallbackAvatar = fallbackHeader.querySelector(
      '[data-avatar-kind="org"]',
    ) as HTMLImageElement | null;
    expect(fallbackAvatar).not.toBeNull();
    expect(fallbackAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/missing-org");
    expect(within(fallbackHeader).getAllByText("/", { selector: "span" })).toHaveLength(1);
    unmountFallback();
  });

  it("renders each organization layer's own squircle avatar beside its segment name for nested sub-orgs (#314)", async () => {
    const client = createHeaderAvatarStubClient();
    const authedSession = { authenticated: true, username: "alice", role: "admin" };

    // 1. Sub-org page /hello/world -> [hello-avatar] hello / [world-avatar] world
    window.history.pushState(null, "", "/hello/world");
    const { container: subOrgContainer, unmount: unmountSubOrg } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const subOrgHeader = subOrgContainer.querySelector("header") as HTMLElement;
    const helloLink = await within(subOrgHeader).findByRole("link", { name: "hello" });
    const worldLink = await within(subOrgHeader).findByRole("link", { name: "world" });
    expect(helloLink).toHaveAttribute("href", "/hello");
    expect(worldLink).toHaveAttribute("href", "/hello/world");

    await waitFor(() => {
      const orgAvatars = subOrgHeader.querySelectorAll('[data-avatar-kind="org"]');
      expect(orgAvatars).toHaveLength(2);
      const helloAvatar = helloLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      const worldAvatar = worldLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      expect(helloAvatar).not.toBeNull();
      expect(helloAvatar).toHaveClass("rounded-md");
      expect(helloAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/hello?v=hello1");
      expect(helloAvatar).toHaveAttribute("alt", "Hello Org avatar");
      expect(worldAvatar).not.toBeNull();
      expect(worldAvatar).toHaveClass("rounded-md");
      expect(worldAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/hello%2Fworld?v=world1");
      expect(worldAvatar).toHaveAttribute("alt", "World Suborg avatar");
    });
    unmountSubOrg();

    // 2. Deeply nested sub-org repo /acme/eng/payments/core/-/tree/main -> avatars beside acme, eng, and payments
    window.history.pushState(null, "", "/acme/eng/payments/core/-/tree/main");
    const { container: deepContainer, unmount: unmountDeep } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const deepHeader = deepContainer.querySelector("header") as HTMLElement;
    const acmeLink = within(deepHeader).getByRole("link", { name: "acme" });
    const engLink = within(deepHeader).getByRole("link", { name: "eng" });
    const paymentsLink = within(deepHeader).getByRole("link", { name: "payments" });

    await waitFor(() => {
      const orgAvatars = deepHeader.querySelectorAll('[data-avatar-kind="org"]');
      expect(orgAvatars).toHaveLength(3);
      const acmeAvatar = acmeLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      const engAvatar = engLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      const paymentsAvatar = paymentsLink.parentElement?.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      expect(acmeAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme?v=org1");
      expect(acmeAvatar).toHaveAttribute("alt", "Acme Corp avatar");
      expect(engAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme%2Feng?v=eng1");
      expect(engAvatar).toHaveAttribute("alt", "Acme Eng avatar");
      expect(paymentsAvatar).toHaveAttribute(
        "src",
        "/api/v1/avatars/orgs/acme%2Feng%2Fpayments?v=pay1",
      );
      expect(paymentsAvatar).toHaveAttribute("alt", "Payments Team avatar");
    });
    unmountDeep();

    // 3. Missing/404 nested org profiles fall back cleanly to deterministic per-layer seeds
    window.history.pushState(null, "", "/missing-parent/missing-child/repo/-/pulls");
    const { container: missingContainer, unmount: unmountMissing } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const missingHeader = missingContainer.querySelector("header") as HTMLElement;
    const parentLink = within(missingHeader).getByRole("link", { name: "missing-parent" });
    const childLink = within(missingHeader).getByRole("link", { name: "missing-child" });
    const parentAvatar = parentLink.parentElement?.querySelector(
      '[data-avatar-kind="org"]',
    ) as HTMLImageElement | null;
    const childAvatar = childLink.parentElement?.querySelector(
      '[data-avatar-kind="org"]',
    ) as HTMLImageElement | null;
    expect(parentAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/missing-parent");
    expect(parentAvatar).toHaveAttribute("alt", "missing-parent avatar");
    expect(childAvatar).toHaveAttribute(
      "src",
      "/api/v1/avatars/orgs/missing-parent%2Fmissing-child",
    );
    expect(childAvatar).toHaveAttribute("alt", "missing-child avatar");
    unmountMissing();
  });

  it("renders user avatar beside username on user profile and user settings pages", async () => {
    const client = createHeaderAvatarStubClient();
    const authedSession = {
      authenticated: true,
      username: "alice",
      avatar_url: "/api/v1/avatars/users/alice?v=session1",
      role: "member",
    };

    // 1. Own user profile uses session.avatar_url immediately, then picks up profile metadata
    window.history.pushState(null, "", "/alice");
    const { unmount } = render(<App client={client} initialSession={authedSession} />);
    const header = screen.getByRole("banner");
    expect(await within(header).findByRole("link", { name: "alice" })).toHaveAttribute(
      "href",
      "/alice",
    );
    expect(within(header).queryByText("/", { selector: "span" })).not.toBeInTheDocument();

    await waitFor(() => {
      const userAvatars = header.querySelectorAll('[data-avatar-kind="user"]');
      const ownerAvatar = userAvatars[0] as HTMLImageElement | undefined;
      expect(ownerAvatar).toBeDefined();
      expect(ownerAvatar).toHaveAttribute("src", "/api/v1/avatars/users/alice?v=alice2");
      expect(ownerAvatar).toHaveAttribute("alt", "Alice Dev avatar");
    });

    // 2. User settings keeps user avatar beside username
    const nav = within(header).getByRole("navigation", { name: "Primary" });
    fireEvent.click(within(nav).getByRole("link", { name: "Settings" }));
    expect(window.location.pathname).toBe("/settings");
    expect(within(header).queryByText("/", { selector: "span" })).not.toBeInTheDocument();
    const settingsOwnerAvatar = header.querySelector(
      '[data-avatar-kind="user"]',
    ) as HTMLImageElement | null;
    expect(settingsOwnerAvatar).not.toBeNull();
    expect(settingsOwnerAvatar).toHaveAttribute("src", "/api/v1/avatars/users/alice?v=alice2");
    unmount();

    // 3. Another user's profile fetches getUserProfile and displays their avatar
    window.history.pushState(null, "", "/bob");
    const { unmount: unmountBob } = render(<App client={client} initialSession={authedSession} />);
    const bobHeader = screen.getByRole("banner");
    expect(await within(bobHeader).findByRole("link", { name: "bob" })).toHaveAttribute(
      "href",
      "/bob",
    );
    expect(within(bobHeader).queryByText("/", { selector: "span" })).not.toBeInTheDocument();
    await waitFor(() => {
      const bobAvatar = bobHeader.querySelector(
        '[data-avatar-kind="user"]',
      ) as HTMLImageElement | null;
      expect(bobAvatar).not.toBeNull();
      expect(bobAvatar).toHaveAttribute("src", "/api/v1/avatars/users/bob?v=bob1");
      expect(bobAvatar).toHaveAttribute("alt", "Bob Builder avatar");
    });
    unmountBob();
  });

  it("renders round user avatar for personal user org repos and squircle org avatar for regular org repos (#297)", async () => {
    const client = createHeaderAvatarStubClient();
    const authedSession = {
      authenticated: true,
      username: "alice",
      avatar_url: "/api/v1/avatars/users/alice?v=session1",
      role: "member",
    };

    // 1. Personal user org repo (/test/files-for-me where is_personal: true) -> round user avatar
    window.history.pushState(null, "", "/test/files-for-me");
    const { container: personalContainer, unmount: unmountPersonal } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const personalHeader = personalContainer.querySelector("header") as HTMLElement;
    expect(await within(personalHeader).findByRole("link", { name: "test" })).toHaveAttribute(
      "href",
      "/test",
    );
    await waitFor(() => {
      expect(personalHeader.querySelector('[data-avatar-kind="org"]')).toBeNull();
      const ownerAvatar = personalHeader.querySelector(
        '[data-avatar-kind="user"]',
      ) as HTMLImageElement | null;
      expect(ownerAvatar).not.toBeNull();
      expect(ownerAvatar).toHaveClass("rounded-full");
      expect(ownerAvatar).toHaveAttribute("src", "/api/v1/avatars/users/test?v=u1");
      expect(ownerAvatar).toHaveAttribute("alt", "Test User avatar");
    });
    unmountPersonal();

    // 2. Signed-in user's own personal org repo (/alice/my-repo) -> round user avatar immediately
    window.history.pushState(null, "", "/alice/my-repo");
    const { container: selfContainer, unmount: unmountSelf } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const selfHeader = selfContainer.querySelector("header") as HTMLElement;
    expect(await within(selfHeader).findByRole("link", { name: "alice" })).toHaveAttribute(
      "href",
      "/alice",
    );
    await waitFor(() => {
      expect(selfHeader.querySelector('[data-avatar-kind="org"]')).toBeNull();
      const ownerAvatar = selfHeader.querySelector(
        '[data-avatar-kind="user"]',
      ) as HTMLImageElement | null;
      expect(ownerAvatar).not.toBeNull();
      expect(ownerAvatar).toHaveClass("rounded-full");
      expect(ownerAvatar).toHaveAttribute("src", "/api/v1/avatars/users/alice?v=alice2");
      expect(ownerAvatar).toHaveAttribute("alt", "Alice Dev avatar");
    });
    unmountSelf();

    // 3. Regular (non-personal) org repo (/acme/platform) -> squircle org avatar
    window.history.pushState(null, "", "/acme/platform");
    const { container: regularContainer, unmount: unmountRegular } = render(
      <App client={client} initialSession={authedSession} />,
    );
    const regularHeader = regularContainer.querySelector("header") as HTMLElement;
    expect(await within(regularHeader).findByRole("link", { name: "acme" })).toHaveAttribute(
      "href",
      "/acme",
    );
    await waitFor(() => {
      const orgAvatar = regularHeader.querySelector(
        '[data-avatar-kind="org"]',
      ) as HTMLImageElement | null;
      expect(orgAvatar).not.toBeNull();
      expect(orgAvatar).toHaveClass("rounded-md");
      expect(orgAvatar).not.toHaveClass("rounded-full");
      expect(orgAvatar).toHaveAttribute("src", "/api/v1/avatars/orgs/acme?v=org1");
      expect(orgAvatar).toHaveAttribute("alt", "Acme Corp avatar");
    });
    unmountRegular();
  });

  it("shows Organizations tab between Overview and Repositories for layers 1-3 and hides it at layer 4 (#325)", async () => {
    const fetchImpl: typeof fetch = async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/v1/resolve?path=")) {
        const pathParam = decodeURIComponent(url.split("path=")[1]?.split("&")[0] ?? "");
        return new Response(
          JSON.stringify({ kind: "org", org: pathParam, canonical_path: pathParam }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/v1/orgs/resolve?path=")) {
        const pathParam = decodeURIComponent(url.split("path=")[1]?.split("&")[0] ?? "");
        return new Response(
          JSON.stringify({ canonical_path: pathParam, redirect: false }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/children")) {
        return new Response(JSON.stringify({ organizations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/repos")) {
        return new Response(JSON.stringify({ repositories: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/pulls")) {
        return new Response(JSON.stringify({ pull_requests: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/members")) {
        return new Response(JSON.stringify({ members: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/teams")) {
        return new Response(JSON.stringify({ teams: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/invitations")) {
        return new Response(JSON.stringify({ invitations: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.includes("/api/v1/orgs/")) {
        const encoded = url.split("/api/v1/orgs/")[1]?.split("?")[0] ?? "acme";
        const fullPath = decodeURIComponent(encoded);
        const parts = fullPath.split("/").filter(Boolean);
        return new Response(
          JSON.stringify({
            id: `org_${parts.join("_")}`,
            tenant_id: "default",
            slug: parts[parts.length - 1] ?? fullPath,
            full_path: fullPath,
            depth: Math.max(0, parts.length - 1),
            display_name: parts[parts.length - 1] ?? fullPath,
            description: "",
            verified_domain: "",
            domain_verified: false,
            location: "",
            website_url: "",
            avatar_url: "",
            pinned_repo_ids: [],
            is_personal: false,
            member_count: 1,
            team_count: 0,
            created_at: "2026-11-01T00:00:00Z",
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };

    const client = new StravinApiClient({ baseUrl: "", fetchImpl });
    const authedSession = { authenticated: true, username: "alice", role: "admin" };

    // Layers 1, 2, 3 (depths 0, 1, 2) show Organizations between Overview and Repositories
    for (const orgPath of ["/acme", "/acme/eng", "/acme/eng/payments"]) {
      window.history.pushState(null, "", orgPath);
      const { unmount } = render(<App client={client} initialSession={authedSession} />);
      const header = screen.getByRole("banner");
      await waitFor(() => {
        const nav = within(header).getByRole("navigation", { name: "Primary" });
        expect(within(nav).getAllByRole("link").map((b) => b.textContent)).toEqual([
          "Overview",
          "Organizations",
          "Repositories",
          "Pull Requests",
          "People",
          "Settings",
        ]);
      });
      unmount();
    }

    // Layer 4 (depth 3) hides Organizations tab
    window.history.pushState(null, "", "/acme/eng/payments/clearing");
    const { unmount: unmountL4 } = render(<App client={client} initialSession={authedSession} />);
    const l4Header = screen.getByRole("banner");
    await waitFor(() => {
      const nav = within(l4Header).getByRole("navigation", { name: "Primary" });
      expect(within(nav).getAllByRole("link").map((b) => b.textContent)).toEqual([
        "Overview",
        "Repositories",
        "Pull Requests",
        "People",
        "Settings",
      ]);
    });
    unmountL4();
  });
});
