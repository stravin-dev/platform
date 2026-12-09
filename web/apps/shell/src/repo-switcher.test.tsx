import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  StravinApiClient,
  type RepositoryItem,
  type RepoVisibility,
  type SessionUser,
} from "@stravin/ui";
import { App } from "./App";

function mockRepos(
  owner: string,
  specs: Array<{ name: string; visibility?: RepoVisibility }>,
): RepositoryItem[] {
  return specs.map((spec, idx) => ({
    id: `repo-${idx + 1}`,
    tenant_id: owner,
    owner_type: "org",
    owner_slug: owner,
    name: spec.name,
    full_name: `${owner}/${spec.name}`,
    description: `${spec.name} repository`,
    visibility: spec.visibility ?? "public",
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

function createStubClient(orgRepos: Record<string, RepositoryItem[]> = {}) {
  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.startsWith("/api/v1/resolve?")) {
      const params = new URLSearchParams(url.slice("/api/v1/resolve?".length));
      const path = params.get("path") ?? "";
      const parts = path.split("/").filter(Boolean);
      if (parts.length >= 2) {
        return new Response(
          JSON.stringify({
            kind: "repo",
            org: parts.slice(0, -1).join("/"),
            repo: parts[parts.length - 1],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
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

const ALICE_SESSION: SessionUser = {
  authenticated: true,
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

describe("Custom Switch repository dropdown", () => {
  beforeEach(() => {
    window.localStorage.clear();
    document.documentElement.removeAttribute("data-theme");
    window.history.pushState(null, "", "/acme/widgets");
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("opens the popover with heading, auto-focused search input, active checkmark, and public/private icons", async () => {
    const client = createStubClient({
      acme: mockRepos("acme", [
        { name: "widgets", visibility: "public" },
        { name: "secrets", visibility: "private" },
        { name: "gadgets", visibility: "public" },
      ]),
    });

    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    const trigger = await within(header).findByRole("button", {
      name: "Switch repository",
    });
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveTextContent("widgets");

    // No native <select> in header
    expect(header.querySelector("select")).toBeNull();

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");

    const menu = within(header).getByRole("menu", { name: "Switch repository" });
    expect(within(menu).getByText("Switch repository")).toBeInTheDocument();

    const searchInput = within(menu).getByRole("searchbox", {
      name: "Search repositories",
    });
    expect(searchInput).toHaveAttribute("placeholder", "Search repositories");
    expect(document.activeElement).toBe(searchInput);

    await waitFor(() => {
      expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(3);
    });

    const widgetsItem = within(menu).getByRole("menuitemradio", {
      name: "widgets",
    });
    expect(widgetsItem).toHaveAttribute("aria-checked", "true");
    expect(widgetsItem.querySelector('[data-icon="check"]')).not.toBeNull();
    expect(widgetsItem.querySelector('[data-icon="repo-public"]')).not.toBeNull();

    const secretsItem = within(menu).getByRole("menuitemradio", {
      name: "secrets",
    });
    expect(secretsItem).toHaveAttribute("aria-checked", "false");
    expect(secretsItem.querySelector('[data-icon="check"]')).toBeNull();
    expect(secretsItem.querySelector('[data-icon="repo-private"]')).not.toBeNull();
  });

  it("filters repositories by search query, shows empty state, and clears query on close", async () => {
    const client = createStubClient({
      acme: mockRepos("acme", [
        { name: "widgets", visibility: "public" },
        { name: "gadgets", visibility: "public" },
        { name: "secrets", visibility: "private" },
      ]),
    });

    render(<App client={client} initialSession={ALICE_SESSION} />);
    const header = screen.getByRole("banner");
    const trigger = await within(header).findByRole("button", {
      name: "Switch repository",
    });

    fireEvent.click(trigger);
    const menu = within(header).getByRole("menu", { name: "Switch repository" });
    await waitFor(() => {
      expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(3);
    });

    const searchInput = within(menu).getByRole("searchbox", {
      name: "Search repositories",
    });

    fireEvent.change(searchInput, { target: { value: "sec" } });
    expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(1);
    expect(
      within(menu).getByRole("menuitemradio", { name: "secrets" }),
    ).toBeInTheDocument();

    fireEvent.change(searchInput, { target: { value: "nonexistent" } });
    expect(within(menu).queryAllByRole("menuitemradio")).toHaveLength(0);
    expect(within(menu).getByText("No matching repositories")).toBeInTheDocument();

    // Closing clears query when re-opened
    fireEvent.keyDown(document, { key: "Escape" });
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();

    fireEvent.click(trigger);
    const reopenedMenu = within(header).getByRole("menu", {
      name: "Switch repository",
    });
    expect(
      within(reopenedMenu).getByRole("searchbox", {
        name: "Search repositories",
      }),
    ).toHaveValue("");
    expect(within(reopenedMenu).getAllByRole("menuitemradio")).toHaveLength(3);
  });

  it("navigates on click and on ArrowDown + Enter and closes the popover", async () => {
    const client = createStubClient({
      acme: mockRepos("acme", [
        { name: "widgets", visibility: "public" },
        { name: "gadgets", visibility: "public" },
        { name: "secrets", visibility: "private" },
      ]),
    });

    render(<App client={client} initialSession={ALICE_SESSION} />);
    const header = screen.getByRole("banner");
    const trigger = await within(header).findByRole("button", {
      name: "Switch repository",
    });

    // Click navigation
    fireEvent.click(trigger);
    const menu = within(header).getByRole("menu", { name: "Switch repository" });
    await waitFor(() => {
      expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(3);
    });

    fireEvent.click(within(menu).getByRole("menuitemradio", { name: "secrets" }));
    expect(window.location.pathname).toBe("/acme/secrets");
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();

    // Keyboard ArrowDown + Enter navigation (from active "secrets" index 2 -> wraps to index 0 "widgets")
    const trigger2 = await within(header).findByRole("button", {
      name: "Switch repository",
    });
    fireEvent.click(trigger2);
    const menu2 = within(header).getByRole("menu", { name: "Switch repository" });
    await waitFor(() => {
      expect(within(menu2).getAllByRole("menuitemradio")).toHaveLength(3);
    });
    const searchInput = within(menu2).getByRole("searchbox", {
      name: "Search repositories",
    });

    fireEvent.keyDown(searchInput, { key: "ArrowDown" });
    fireEvent.keyDown(searchInput, { key: "Enter" });
    expect(window.location.pathname).toBe("/acme/widgets");
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();

    // Keyboard ArrowDown from index 0 ("widgets") -> index 1 ("gadgets") + Enter
    const trigger3 = await within(header).findByRole("button", {
      name: "Switch repository",
    });
    fireEvent.click(trigger3);
    const menu3 = within(header).getByRole("menu", { name: "Switch repository" });
    await waitFor(() => {
      expect(within(menu3).getAllByRole("menuitemradio")).toHaveLength(3);
    });
    const searchInput3 = within(menu3).getByRole("searchbox", {
      name: "Search repositories",
    });
    fireEvent.keyDown(searchInput3, { key: "ArrowDown" });
    fireEvent.keyDown(searchInput3, { key: "Enter" });
    expect(window.location.pathname).toBe("/acme/gadgets");
  });

  it("closes on outside mousedown, Escape, blur outside, and mutually excludes sibling menus", async () => {
    const client = createStubClient({
      acme: mockRepos("acme", [{ name: "widgets" }, { name: "gadgets" }]),
    });

    render(<App client={client} initialSession={ALICE_SESSION} />);
    const header = screen.getByRole("banner");
    const repoTrigger = await within(header).findByRole("button", {
      name: "Switch repository",
    });
    const createTrigger = within(header).getByRole("button", {
      name: "Create new",
    });
    const accountTrigger = within(header).getByRole("button", {
      name: "Account menu",
    });

    // Outside click dismisses
    fireEvent.click(repoTrigger);
    expect(
      within(header).getByRole("menu", { name: "Switch repository" }),
    ).toBeInTheDocument();
    fireEvent.mouseDown(document.body);
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();

    // Escape dismisses
    fireEvent.click(repoTrigger);
    expect(
      within(header).getByRole("menu", { name: "Switch repository" }),
    ).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();

    // Blur to outside element dismisses
    fireEvent.click(repoTrigger);
    expect(
      within(header).getByRole("menu", { name: "Switch repository" }),
    ).toBeInTheDocument();
    fireEvent.blur(repoTrigger, { relatedTarget: createTrigger });
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();

    // Mutual exclusion with Create new and Account menus
    fireEvent.click(repoTrigger);
    expect(
      within(header).getByRole("menu", { name: "Switch repository" }),
    ).toBeInTheDocument();
    fireEvent.click(createTrigger);
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();
    expect(
      within(header).getByRole("menu", { name: "Create new menu" }),
    ).toBeInTheDocument();

    fireEvent.click(repoTrigger);
    expect(
      within(header).queryByRole("menu", { name: "Create new menu" }),
    ).not.toBeInTheDocument();
    expect(
      within(header).getByRole("menu", { name: "Switch repository" }),
    ).toBeInTheDocument();

    fireEvent.click(accountTrigger);
    expect(
      within(header).queryByRole("menu", { name: "Switch repository" }),
    ).not.toBeInTheDocument();
    expect(
      within(header).getByRole("menu", { name: "Account menu" }),
    ).toBeInTheDocument();

    fireEvent.click(repoTrigger);
    expect(
      within(header).queryByRole("menu", { name: "Account menu" }),
    ).not.toBeInTheDocument();
    expect(
      within(header).getByRole("menu", { name: "Switch repository" }),
    ).toBeInTheDocument();
  });

  it("includes activeRepo even if ownerRepos is empty", async () => {
    const client = createStubClient({ acme: [] });
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    fireEvent.click(
      await within(header).findByRole("button", { name: "Switch repository" }),
    );
    const menu = within(header).getByRole("menu", { name: "Switch repository" });
    const item = within(menu).getByRole("menuitemradio", { name: "widgets" });
    expect(item).toHaveAttribute("aria-checked", "true");
  });

  it("omits bottom divider lines on the list and uses border-l-link on highlighted rows", async () => {
    const client = createStubClient({
      acme: mockRepos("acme", [
        { name: "widgets", visibility: "public" },
        { name: "secrets", visibility: "private" },
      ]),
    });

    render(<App client={client} initialSession={ALICE_SESSION} />);
    const header = screen.getByRole("banner");
    fireEvent.click(
      await within(header).findByRole("button", { name: "Switch repository" }),
    );
    const menu = within(header).getByRole("menu", { name: "Switch repository" });

    await waitFor(() => {
      expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(2);
    });

    const widgetsItem = within(menu).getByRole("menuitemradio", {
      name: "widgets",
    });
    const secretsItem = within(menu).getByRole("menuitemradio", {
      name: "secrets",
    });

    const listContainer = widgetsItem.parentElement;
    expect(listContainer).not.toBeNull();
    expect(listContainer).not.toHaveClass("divide-y");
    expect(listContainer).toHaveClass("space-y-0.5");

    expect(widgetsItem).toHaveClass("rounded-md", "border-l-link");
    expect(widgetsItem).not.toHaveClass("border-link");
    expect(secretsItem).toHaveClass("rounded-md", "border-l-transparent");
    expect(secretsItem).not.toHaveClass("border-transparent");
  });

  it("syncs highlighted index to activeRepo when ownerRepos finishes loading while menu is open", async () => {
    window.history.pushState(null, "", "/acme/secrets");

    let resolveRepos: ((repos: RepositoryItem[]) => void) | undefined;
    const reposPromise = new Promise<RepositoryItem[]>((resolve) => {
      resolveRepos = resolve;
    });

    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/v1/resolve?")) {
        return new Response(
          JSON.stringify({ kind: "repo", org: "acme", repo: "secrets" }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/v1/orgs/acme/repos")) {
        const repositories = await reposPromise;
        return new Response(JSON.stringify({ repositories }), {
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
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    const trigger = await within(header).findByRole("button", {
      name: "Switch repository",
    });
    fireEvent.click(trigger);

    const menu = within(header).getByRole("menu", { name: "Switch repository" });
    expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(1);

    resolveRepos?.(
      mockRepos("acme", [
        { name: "widgets", visibility: "public" },
        { name: "gadgets", visibility: "public" },
        { name: "secrets", visibility: "private" },
      ]),
    );

    await waitFor(() => {
      expect(within(menu).getAllByRole("menuitemradio")).toHaveLength(3);
      expect(
        within(menu).getByRole("menuitemradio", { name: "secrets" }),
      ).toHaveClass("border-l-link");
    });

    const searchInput = within(menu).getByRole("searchbox", {
      name: "Search repositories",
    });
    // Highlight should have synced to active "secrets" (index 2), so ArrowDown wraps to index 0 ("widgets").
    fireEvent.keyDown(searchInput, { key: "ArrowDown" });
    fireEvent.keyDown(searchInput, { key: "Enter" });
    expect(window.location.pathname).toBe("/acme/widgets");
  });
});
