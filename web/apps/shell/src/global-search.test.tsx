import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { StravinApiClient, type SessionUser } from "@stravin/ui";
import { App } from "./App";
import { buildLegacyRepoSearchRedirect, parseRoute } from "./router";

const ALICE_SESSION: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

function createSearchStubClient() {
  const fetchImpl = vi.fn<typeof fetch>(async (input) => {
    const url = String(input);
    if (url.startsWith("/api/v1/dashboard")) {
      return new Response(
        JSON.stringify({
          authenticated: true,
          repositories: [],
          pull_requests: [],
          organizations: [],
          public_organizations: [],
          public_users: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.startsWith("/api/v1/search")) {
      return new Response(
        JSON.stringify({
          query: "",
          parsed: { text: "" },
          took_ms: 5,
          counts: {
            code: 0,
            pull_requests: 0,
            actions: 0,
            repositories: 0,
            commits: 0,
            organizations: 0,
            users: 0,
          },
          code: [],
          pull_requests: [],
          actions: [],
          repositories: [],
          commits: [],
          organizations: [],
          users: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.startsWith("/api/v1/orgs/") && url.endsWith("/repos")) {
      return new Response(JSON.stringify({ repositories: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.startsWith("/api/v1/notify/inbox")) {
      return new Response(JSON.stringify({ items: [], unread_count: 0 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
  });

  return new StravinApiClient({ fetchImpl });
}

describe("Global header search bar, modal overlay, and repo Code Search tab removal (#204)", () => {
  it("opens the global search modal via header button or '/' shortcut and ignores '/' inside inputs", () => {
    window.history.pushState(null, "", "/");
    const client = createSearchStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    // Persistent search trigger in top header
    const trigger = screen.getByRole("button", { name: "Search Stravin (Press / to search)" });
    expect(trigger).toBeInTheDocument();

    // Pressing '/' inside an input must NOT open the modal
    const repoFilter = screen.getByLabelText("Filter repositories");
    fireEvent.keyDown(repoFilter, { key: "/" });
    expect(screen.queryByRole("dialog", { name: "Global search" })).not.toBeInTheDocument();

    // Pressing '/' on document body opens the modal
    fireEvent.keyDown(document.body, { key: "/" });
    expect(screen.getByRole("dialog", { name: "Global search" })).toBeInTheDocument();

    // Escape closes the modal
    fireEvent.keyDown(screen.getByRole("combobox", { name: "Search Stravin" }), { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Global search" })).not.toBeInTheDocument();

    // Clicking the header trigger opens the modal
    fireEvent.click(trigger);
    expect(screen.getByRole("dialog", { name: "Global search" })).toBeInTheDocument();

    // Clicking outside backdrop closes the modal
    fireEvent.mouseDown(screen.getByTestId("global-search-backdrop"));
    expect(screen.queryByRole("dialog", { name: "Global search" })).not.toBeInTheDocument();
  });

  it("shows repo & org scope helpers, omits Copilot/help links, and submits to /search", () => {
    window.history.pushState(null, "", "/acme/platform/pulls");
    const client = createSearchStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    fireEvent.click(screen.getByRole("button", { name: "Search Stravin (Press / to search)" }));
    const dialog = screen.getByRole("dialog", { name: "Global search" });

    // Context-aware scope helpers
    expect(within(dialog).getByText("Search in this repository")).toBeInTheDocument();
    expect(within(dialog).getByText("Search in this organization")).toBeInTheDocument();

    // Explicitly NO Copilot section and NO help/feedback links
    expect(within(dialog).queryByText(/Copilot/i)).not.toBeInTheDocument();
    expect(within(dialog).queryByText(/Search syntax tips/i)).not.toBeInTheDocument();
    expect(within(dialog).queryByText(/Give feedback/i)).not.toBeInTheDocument();

    // Clicking scope helper populates the input
    fireEvent.click(within(dialog).getByText("Search in this repository"));
    const input = within(dialog).getByRole("combobox", { name: "Search Stravin" });
    expect(input).toHaveValue("repo:acme/platform ");

    // Clear button clears the query
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear search query" }));
    expect(input).toHaveValue("");

    // Type query and submit -> navigates to /search?q=...&type=prs
    fireEvent.change(input, { target: { value: "repo:acme/platform type:prs auth" } });

    // Inline syntax highlighting in modal search input mirror
    const modalQualifiers = dialog.querySelectorAll('[data-search-token="qualifier"]');
    expect(Array.from(modalQualifiers).map((el) => el.textContent)).toEqual([
      "repo:acme/platform",
      "type:prs",
    ]);
    const modalTexts = dialog.querySelectorAll('[data-search-token="text"]');
    expect(Array.from(modalTexts).map((el) => el.textContent)).toEqual(["auth"]);

    fireEvent.submit(input.closest("form")!);

    expect(screen.queryByRole("dialog", { name: "Global search" })).not.toBeInTheDocument();
    expect(window.location.pathname).toBe("/search");
    const params = new URLSearchParams(window.location.search);
    expect(params.get("q")).toBe("repo:acme/platform type:prs auth");
    expect(params.get("type")).toBe("prs");

    // Top-header search bar displays the active query with inline filter highlighting
    const headerQuery = screen.getByTestId("header-search-query");
    expect(
      Array.from(headerQuery.querySelectorAll('[data-search-token="qualifier"]')).map(
        (el) => el.textContent,
      ),
    ).toEqual(["repo:acme/platform", "type:prs"]);
    expect(
      Array.from(headerQuery.querySelectorAll('[data-search-token="text"]')).map(
        (el) => el.textContent,
      ),
    ).toEqual(["auth"]);
  });

  it("removes Code Search tab from desktop and mobile repo tab menus", () => {
    window.history.pushState(null, "", "/acme/platform/pulls");
    const client = createSearchStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const nav = screen.getByRole("navigation", { name: "Primary" });
    expect(within(nav).getByRole("button", { name: "Code" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Pull Requests" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Actions" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Merge Queue" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Settings" })).toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "Code Search" })).not.toBeInTheDocument();
  });

  it("redirects legacy /{org}/{repo}/search and nested-org /-/search to /search?q=repo:...&type=code", async () => {
    expect(parseRoute("/acme/platform/search")).toEqual({
      kind: "repo-search-redirect",
      org: "acme",
      repo: "platform",
    });
    expect(parseRoute("/acme/eng/platform/-/search?q=NewHandler")).toEqual({
      kind: "repo-search-redirect",
      org: "acme/eng",
      repo: "platform",
      query: "NewHandler",
    });
    expect(buildLegacyRepoSearchRedirect("acme", "platform")).toBe(
      "/search?q=repo%3Aacme%2Fplatform&type=code",
    );
    expect(parseRoute("/search?q=repo:acme/platform+auth&type=actions")).toEqual({
      kind: "search",
      query: "repo:acme/platform auth",
      searchType: "actions",
    });

    window.history.pushState(null, "", "/acme/platform/search");
    const client = createSearchStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    await waitFor(() => {
      expect(window.location.pathname).toBe("/search");
      const params = new URLSearchParams(window.location.search);
      expect(params.get("q")).toBe("repo:acme/platform");
      expect(params.get("type")).toBe("code");
    });
  });
});
