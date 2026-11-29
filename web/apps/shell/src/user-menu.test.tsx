import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { StravinApiClient, type SessionUser } from "@stravin/ui";
import { App } from "./App";

function createAuthStubClient() {
  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.includes("/api/v1/auth/logout")) {
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/api/v1/dashboard")) {
      return new Response(
        JSON.stringify({
          user: { username: "alice", display_name: "Alice" },
          repositories: [],
          organizations: [],
          pull_requests: [],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(JSON.stringify({}), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    fetchImpl,
    client: new StravinApiClient({ baseUrl: "", fetchImpl }),
  };
}

const ALICE_SESSION: SessionUser = {
  authenticated: true,
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

describe("Header user account dropdown menu", () => {
  beforeEach(() => {
    window.localStorage.clear();
    document.documentElement.removeAttribute("data-theme");
    window.history.pushState(null, "", "/");
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("does not render a top-level Sign out button while the account menu is closed", () => {
    const { client } = createAuthStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    expect(
      within(header).queryByRole("button", { name: "Sign out" }),
    ).not.toBeInTheDocument();
    expect(
      within(header).queryByRole("menuitem", { name: "Sign out" }),
    ).not.toBeInTheDocument();

    const trigger = within(header).getByRole("button", { name: "Account menu" });
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveTextContent("AL");
    expect(trigger).toHaveTextContent("alice");
  });

  it("opens the account dropdown with supported navigation, appearance, and sign out options", () => {
    const { client } = createAuthStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    const trigger = within(header).getByRole("button", { name: "Account menu" });
    fireEvent.click(trigger);

    expect(trigger).toHaveAttribute("aria-expanded", "true");
    const menu = within(header).getByRole("menu", { name: "Account menu" });

    expect(within(menu).getByText("alice")).toBeInTheDocument();
    expect(within(menu).getByText("alice@stravin.dev")).toBeInTheDocument();
    expect(within(menu).getByText("admin")).toBeInTheDocument();

    expect(within(menu).getByRole("menuitem", { name: "Dashboard" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Profile" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Repositories" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Organizations" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Code Search" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Settings" })).toBeInTheDocument();
    expect(within(menu).getByRole("group", { name: "Appearance" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Sign out" })).toBeInTheDocument();
  });

  it("falls back to 'Signed in' subtitle when session has no email", () => {
    const { client } = createAuthStubClient();
    render(
      <App
        client={client}
        initialSession={{ authenticated: true, username: "bob" }}
      />,
    );

    const header = screen.getByRole("banner");
    fireEvent.click(within(header).getByRole("button", { name: "Account menu" }));
    const menu = within(header).getByRole("menu", { name: "Account menu" });
    expect(within(menu).getByText("Signed in")).toBeInTheDocument();
  });

  it("navigates to expected routes and closes the menu when menu items are clicked", () => {
    const { client } = createAuthStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    const openMenu = () => {
      fireEvent.click(within(header).getByRole("button", { name: "Account menu" }));
      return within(header).getByRole("menu", { name: "Account menu" });
    };

    fireEvent.click(within(openMenu()).getByRole("menuitem", { name: "Profile" }));
    expect(window.location.pathname + window.location.search).toBe("/u/alice");
    expect(within(header).queryByRole("menu", { name: "Account menu" })).not.toBeInTheDocument();

    fireEvent.click(within(openMenu()).getByRole("menuitem", { name: "Repositories" }));
    expect(window.location.pathname + window.location.search).toBe("/u/alice?tab=repositories");

    fireEvent.click(within(openMenu()).getByRole("menuitem", { name: "Organizations" }));
    expect(window.location.pathname + window.location.search).toBe("/u/alice");

    fireEvent.click(within(openMenu()).getByRole("menuitem", { name: "Code Search" }));
    expect(window.location.pathname).toBe("/search");

    fireEvent.click(within(openMenu()).getByRole("menuitem", { name: "Settings" }));
    expect(window.location.pathname).toBe("/settings");

    fireEvent.click(within(openMenu()).getByRole("menuitem", { name: "Dashboard" }));
    expect(window.location.pathname).toBe("/");
  });

  it("switches theme via the inline Appearance selector", () => {
    const { client } = createAuthStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    fireEvent.click(within(header).getByRole("button", { name: "Account menu" }));
    const menu = within(header).getByRole("menu", { name: "Account menu" });
    const appearance = within(menu).getByRole("group", { name: "Appearance" });

    fireEvent.click(within(appearance).getByRole("button", { name: "Light" }));
    expect(document.documentElement).toHaveAttribute("data-theme", "light");

    fireEvent.click(within(appearance).getByRole("button", { name: "Dark" }));
    expect(document.documentElement).toHaveAttribute("data-theme", "dark");

    fireEvent.click(within(appearance).getByRole("button", { name: "System" }));
    expect(window.localStorage.getItem("stravin-theme")).toBe("system");
  });

  it("calls signOut and closes the menu when Sign out is clicked", async () => {
    const { client, fetchImpl } = createAuthStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    fireEvent.click(within(header).getByRole("button", { name: "Account menu" }));
    const menu = within(header).getByRole("menu", { name: "Account menu" });

    fireEvent.click(within(menu).getByRole("menuitem", { name: "Sign out" }));

    expect(
      within(header).queryByRole("menu", { name: "Account menu" }),
    ).not.toBeInTheDocument();

    await waitFor(() => {
      expect(
        fetchImpl.mock.calls.some(([input]) =>
          String(input).includes("/api/v1/auth/logout"),
        ),
      ).toBe(true);
    });
  });

  it("dismisses the dropdown on outside mousedown, Escape key, blur outside, and mutually excludes create menu", () => {
    const { client } = createAuthStubClient();
    render(<App client={client} initialSession={ALICE_SESSION} />);

    const header = screen.getByRole("banner");
    const accountTrigger = within(header).getByRole("button", { name: "Account menu" });
    const createTrigger = within(header).getByRole("button", { name: "Create new" });

    // Outside click dismisses
    fireEvent.click(accountTrigger);
    expect(within(header).getByRole("menu", { name: "Account menu" })).toBeInTheDocument();
    fireEvent.mouseDown(document.body);
    expect(within(header).queryByRole("menu", { name: "Account menu" })).not.toBeInTheDocument();

    // Escape dismisses
    fireEvent.click(accountTrigger);
    expect(within(header).getByRole("menu", { name: "Account menu" })).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(within(header).queryByRole("menu", { name: "Account menu" })).not.toBeInTheDocument();

    // Blur to element outside container dismisses
    fireEvent.click(accountTrigger);
    expect(within(header).getByRole("menu", { name: "Account menu" })).toBeInTheDocument();
    fireEvent.blur(accountTrigger, { relatedTarget: createTrigger });
    expect(within(header).queryByRole("menu", { name: "Account menu" })).not.toBeInTheDocument();

    // Opening create menu closes account menu and vice versa
    fireEvent.click(accountTrigger);
    expect(within(header).getByRole("menu", { name: "Account menu" })).toBeInTheDocument();
    fireEvent.click(createTrigger);
    expect(within(header).queryByRole("menu", { name: "Account menu" })).not.toBeInTheDocument();
    expect(within(header).getByRole("menu", { name: "Create new menu" })).toBeInTheDocument();

    fireEvent.click(accountTrigger);
    expect(within(header).queryByRole("menu", { name: "Create new menu" })).not.toBeInTheDocument();
    expect(within(header).getByRole("menu", { name: "Account menu" })).toBeInTheDocument();
  });
});
