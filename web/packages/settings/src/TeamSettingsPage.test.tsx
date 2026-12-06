import "@testing-library/jest-dom/vitest";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import { TeamSettingsPage } from "./TeamSettingsPage";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-team-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "benwart",
  email: "ben@stravin.dev",
  role: "admin",
  expires_at: "2026-12-31T00:00:00Z",
};

function makeTeamSettingsClient() {
  let teamState: Record<string, unknown> = {
    id: "team-core",
    org_id: "org-1",
    slug: "core-eng",
    name: "Core Engineering",
    description: "Owns Stravin Core and storage.",
    settings: {},
    member_count: 2,
    created_at: "2026-11-01T00:00:00Z",
  };
  let teamMembers = [
    {
      team_id: "team-core",
      principal_id: "usr-1",
      username: "benwart",
      display_name: "Ben Wart",
      role: "maintainer",
      created_at: "2026-10-01T00:00:00Z",
    },
    {
      team_id: "team-core",
      principal_id: "usr-2",
      username: "alice",
      display_name: "Alice Lin",
      role: "member",
      created_at: "2026-10-02T00:00:00Z",
    },
  ];
  const bindings = [
    {
      id: "bind-1",
      tenant_id: "default",
      team_id: "team-core",
      target_type: "repo",
      target_id: "acme/platform",
      role: "write",
      created_at: "2026-12-01T00:00:00Z",
    },
  ];

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";

    if (url.endsWith("/teams") && method === "GET") {
      return new Response(
        JSON.stringify({
          teams: [
            teamState,
            {
              id: "team-eng",
              org_id: "org-1",
              slug: "engineering",
              name: "Engineering",
              description: "Parent engineering org team.",
              member_count: 10,
              created_at: "2026-10-01T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.includes("/teams/") && !url.includes("/members") && !url.includes("/bindings") && method === "PATCH") {
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
      const nextSettings =
        body.settings && typeof body.settings === "object"
          ? {
              ...((teamState.settings as Record<string, unknown>) ?? {}),
              ...(body.settings as Record<string, unknown>),
            }
          : teamState.settings;
      teamState = { ...teamState, ...body, settings: nextSettings };
      return new Response(JSON.stringify(teamState), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.includes("/teams/") && !url.includes("/members") && !url.includes("/bindings") && method === "DELETE") {
      return new Response(null, { status: 204 });
    }

    if (url.includes("/teams/") && url.endsWith("/members") && method === "GET") {
      return new Response(JSON.stringify({ members: teamMembers }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.includes("/teams/") && url.includes("/members/") && method === "PUT") {
      const username = decodeURIComponent(url.split("/members/")[1] ?? "");
      const body = init?.body ? (JSON.parse(String(init.body)) as { role?: string }) : {};
      const role = body.role === "maintainer" ? "maintainer" : "member";
      const existing = teamMembers.find((m) => m.username === username);
      if (existing) {
        existing.role = role;
      } else {
        teamMembers = [
          ...teamMembers,
          {
            team_id: "team-core",
            principal_id: `usr-${username}`,
            username,
            display_name: username,
            role,
            created_at: "2026-12-01T00:00:00Z",
          },
        ];
      }
      return new Response(null, { status: 204 });
    }

    if (url.includes("/teams/") && url.includes("/members/") && method === "DELETE") {
      const username = decodeURIComponent(url.split("/members/")[1] ?? "");
      teamMembers = teamMembers.filter((m) => m.username !== username);
      return new Response(null, { status: 204 });
    }

    if (url.endsWith("/members") && method === "GET") {
      return new Response(
        JSON.stringify({
          members: [
            {
              org_id: "org-1",
              principal_id: "usr-1",
              username: "benwart",
              display_name: "Ben Wart",
              role: "owner",
              visibility: "public",
              created_at: "2026-10-01T00:00:00Z",
            },
            {
              org_id: "org-1",
              principal_id: "usr-2",
              username: "alice",
              display_name: "Alice Lin",
              role: "member",
              visibility: "public",
              created_at: "2026-10-02T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.endsWith("/repos") && method === "GET") {
      return new Response(
        JSON.stringify({
          repositories: [
            {
              id: "repo-1",
              tenant_id: "default",
              owner_type: "org",
              owner_slug: "acme",
              name: "platform",
              full_name: "acme/platform",
              description: "Platform repo",
              topics: [],
              license_spdx: "Apache-2.0",
              homepage_url: "",
              visibility: "private",
              default_branch: "main",
              languages: {},
              release_count: 0,
              star_count: 0,
              watch_count: 0,
              open_pr_count: 0,
              ci_status: "passing",
              updated_at: "2026-12-01T00:00:00Z",
              created_at: "2026-11-01T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.endsWith("/bindings") && method === "GET") {
      return new Response(JSON.stringify({ bindings }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.endsWith("/bindings") && method === "POST") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const created = {
        id: "bind-2",
        tenant_id: "default",
        team_id: "team-core",
        target_type: body.target_type ?? "repo",
        target_id: body.target_id ?? "acme/core",
        role: body.role ?? "read",
        created_at: "2026-12-01T00:00:00Z",
      };
      return new Response(JSON.stringify(created), {
        status: 201,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.includes("/bindings/") && method === "DELETE") {
      return new Response(null, { status: 204 });
    }

    return new Response(JSON.stringify({}), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });

  return {
    client: new StravinApiClient({ fetchImpl: fetchMock }),
    fetchMock,
  };
}

describe("TeamSettingsPage", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("renders header, parent org link, and team-specific grouped sidebar navigation", async () => {
    const { client } = makeTeamSettingsClient();
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme/eng" team="core-eng" onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(screen.getByRole("heading", { name: /acme\/eng \/ core-eng/i })).toBeInTheDocument();
    expect(screen.getByText("Team")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Switch settings context/i })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: /Back to acme\/eng/i }));
    expect(onNavigate).toHaveBeenCalledWith("/acme/eng?tab=teams");

    const nav = screen.getByRole("navigation", { name: /Team settings navigation/i });
    expect(within(nav).getByText("Access")).toBeInTheDocument();
    expect(within(nav).getByText("Code review & notifications")).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "General" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(within(nav).getByRole("button", { name: "Members" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Repositories" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Code review" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Notifications" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Danger Zone" })).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByLabelText("Team name")).toHaveValue("Core Engineering");
    });
  });

  it("keeps General Save button disabled until a field changes and re-disables after saving", async () => {
    const { client } = makeTeamSettingsClient();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByLabelText("Team name")).toHaveValue("Core Engineering");
    });

    const saveButton = screen.getByRole("button", { name: /Save general settings/i });
    expect(saveButton).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Description"), {
      target: { value: "Updated team charter" },
    });
    expect(saveButton).toBeEnabled();

    fireEvent.click(screen.getByLabelText(/Secret/i));
    fireEvent.click(screen.getByLabelText("Parent team"));
    fireEvent.click(screen.getByRole("menuitemradio", { name: /engineering/i }));

    fireEvent.click(saveButton);
    await waitFor(() => {
      expect(saveButton).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(/Team general settings saved/i);
    });
  });

  it("manages team members and repository role bindings", async () => {
    const { client, fetchMock } = makeTeamSettingsClient();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    const nav = screen.getByRole("navigation", { name: /Team settings navigation/i });

    // Members
    fireEvent.click(within(nav).getByRole("button", { name: "Members" }));
    await waitFor(() => {
      expect(screen.getByText("@benwart")).toBeInTheDocument();
    });

    const addMemberBtn = screen.getByRole("button", { name: /Add member/i });
    expect(addMemberBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Member username"), { target: { value: "charlie" } });
    fireEvent.click(screen.getByLabelText("Role"));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Maintainer" }));
    expect(addMemberBtn).toBeEnabled();
    fireEvent.click(addMemberBtn);

    await waitFor(() => {
      expect(screen.getByText("@charlie")).toBeInTheDocument();
      expect(addMemberBtn).toBeDisabled();
    });

    // Repositories
    fireEvent.click(within(nav).getByRole("button", { name: "Repositories" }));
    await waitFor(() => {
      expect(screen.getByText("acme/platform")).toBeInTheDocument();
    });

    const addRepoBtn = screen.getByRole("button", { name: /Add repository/i });
    expect(addRepoBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Repository"), { target: { value: "acme/core" } });
    fireEvent.click(screen.getByLabelText("Permission"));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Admin" }));
    expect(addRepoBtn).toBeEnabled();
    fireEvent.click(addRepoBtn);

    await waitFor(() => {
      expect(screen.getByText("acme/core")).toBeInTheDocument();
    });
    expect(
      fetchMock.mock.calls.some(
        ([url, init]) => String(url).endsWith("/bindings") && init?.method === "POST",
      ),
    ).toBe(true);
  });

  it("tracks dirty state on Code review and Notifications Save buttons", async () => {
    const { client } = makeTeamSettingsClient();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    const nav = screen.getByRole("navigation", { name: /Team settings navigation/i });

    // Code review
    fireEvent.click(within(nav).getByRole("button", { name: "Code review" }));
    const saveCodeReview = screen.getByRole("button", { name: /Save code review settings/i });
    expect(saveCodeReview).toBeDisabled();

    fireEvent.click(screen.getByLabelText(/Enable auto assignment/i));
    fireEvent.click(screen.getByLabelText(/Load balance/i));
    fireEvent.change(screen.getByLabelText(/How many team members/i), { target: { value: "2" } });
    expect(saveCodeReview).toBeEnabled();

    fireEvent.click(saveCodeReview);
    await waitFor(() => {
      expect(saveCodeReview).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(/Code review assignment settings saved/i);
    });

    // Notifications
    fireEvent.click(within(nav).getByRole("button", { name: "Notifications" }));
    const saveNotifications = screen.getByRole("button", {
      name: /Save notification settings/i,
    });
    expect(saveNotifications).toBeDisabled();

    fireEvent.click(screen.getByLabelText("Digest cadence"));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Daily summary" }));
    expect(saveNotifications).toBeEnabled();

    fireEvent.click(saveNotifications);
    await waitFor(() => {
      expect(saveNotifications).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(/Team notification settings saved/i);
    });
  });

  it("guards Delete team in Danger Zone behind team slug confirmation", async () => {
    const { client } = makeTeamSettingsClient();
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage
          org="acme"
          team="core-eng"
          initialSection="danger-zone"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const deleteBtn = screen.getByRole("button", { name: /^Delete team$/i });
    expect(deleteBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText(/Confirm team slug to delete/i), {
      target: { value: "wrong-slug" },
    });
    expect(deleteBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText(/Confirm team slug to delete/i), {
      target: { value: "core-eng" },
    });
    expect(deleteBtn).toBeEnabled();

    fireEvent.click(deleteBtn);
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/acme?tab=teams");
    });
  });

  it("uses full-width left-aligned layout and Stravin active nav highlight", async () => {
    const { client } = makeTeamSettingsClient();
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    const root = container.firstElementChild as HTMLElement;
    expect(root).toHaveClass("w-full");
    expect(root.className).not.toMatch(/mx-auto|max-w-/);
    expect(container.querySelector('[class*="grid-cols-[minmax(0,1fr)_"]')).toBeNull();

    const nav = screen.getByRole("navigation", { name: /Team settings navigation/i });
    const generalBtn = within(nav).getByRole("button", { name: "General" });
    expect(generalBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");

    const membersBtn = within(nav).getByRole("button", { name: "Members" });
    fireEvent.click(membersBtn);
    expect(membersBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");
    expect(generalBtn).not.toHaveClass("bg-accent-fg-subtle");
  });

  it("persists team description and settings via PATCH and hydrates them on reload", async () => {
    const { client } = makeTeamSettingsClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    const descInput = await screen.findByDisplayValue("Owns Stravin Core and storage.");
    fireEvent.change(descInput, { target: { value: "Persisted team charter" } });
    fireEvent.click(screen.getByRole("button", { name: /Save general settings/i }));

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(/Team general settings saved/i);
    });

    window.localStorage.clear();
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    expect(await screen.findByDisplayValue("Persisted team charter")).toBeInTheDocument();
  });

  it("never writes team settings or members to localStorage or sessionStorage", async () => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    const { client } = makeTeamSettingsClient();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByLabelText("Team name")).toHaveValue("Core Engineering");
    });

    fireEvent.click(screen.getByLabelText(/Secret/i));
    fireEvent.click(screen.getByRole("button", { name: /Save general settings/i }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(/Team general settings saved/i);
    });

    const nav = screen.getByRole("navigation", { name: /Team settings navigation/i });
    fireEvent.click(within(nav).getByRole("button", { name: "Code review" }));
    fireEvent.click(screen.getByLabelText(/Enable auto assignment/i));
    fireEvent.click(screen.getByRole("button", { name: /Save code review settings/i }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(/Code review assignment settings saved/i);
    });

    fireEvent.click(within(nav).getByRole("button", { name: "Notifications" }));
    fireEvent.click(screen.getByLabelText("Digest cadence"));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Daily summary" }));
    fireEvent.click(screen.getByRole("button", { name: /Save notification settings/i }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(/Team notification settings saved/i);
    });

    expect(window.localStorage.length).toBe(0);
    expect(window.sessionStorage.length).toBe(0);
  });

  it("constrains single-column team settings forms to max-w-xl (#409)", async () => {
    const { client } = makeTeamSettingsClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <TeamSettingsPage org="acme" team="core-eng" />
      </AuthProvider>,
    );

    const teamNameInput = await screen.findByLabelText("Team name");
    expect(teamNameInput.closest("form")).toHaveClass("max-w-xl");
  });
});
