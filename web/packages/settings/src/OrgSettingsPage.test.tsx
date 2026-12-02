import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import { OrgSettingsPage } from "./OrgSettingsPage";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
  expires_at: "2026-12-31T00:00:00Z",
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function makeClient(overrides: Partial<{ description: string }> = {}) {
  let orgState = {
    id: "org-1",
    tenant_id: "default",
    slug: "stravin-dev",
    full_path: "stravin-dev",
    display_name: "stravin.dev",
    description: overrides.description ?? "Git platform for teams",
    verified_domain: "stravin.dev",
    domain_verified: true,
    location: "Seattle, WA",
    website_url: "https://stravin.dev",
    avatar_url: "",
    pinned_repo_ids: [],
    member_count: 1,
    team_count: 1,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-11-01T00:00:00Z",
  };

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";

    if (url === "/api/v1/orgs/stravin-dev" && method === "GET") {
      return jsonResponse(orgState);
    }

    if (url === "/api/v1/orgs/stravin-dev" && method === "PATCH") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      orgState = { ...orgState, ...body };
      return jsonResponse(orgState);
    }

    if (url === "/api/v1/users/alice/orgs" && method === "GET") {
      return jsonResponse({
        organizations: [
          {
            id: "org-1",
            slug: "stravin-dev",
            display_name: "stravin.dev",
            avatar_url: "",
            role: "owner",
          },
          {
            id: "org-2",
            slug: "acme",
            display_name: "Acme Corp",
            avatar_url: "",
            role: "admin",
          },
          {
            id: "org-3",
            slug: "acme/eng",
            display_name: "Acme Engineering",
            avatar_url: "",
            role: "admin",
          },
        ],
      });
    }

    if (url === "/api/v1/orgs/stravin-dev/members" && method === "GET") {
      return jsonResponse({
        members: [
          {
            org_id: "org-1",
            principal_id: "usr-1",
            username: "alice",
            display_name: "Alice Doe",
            role: "owner",
            visibility: "public",
            created_at: "2026-01-01T00:00:00Z",
          },
        ],
      });
    }

    if (url === "/api/v1/orgs/stravin-dev/invitations" && method === "GET") {
      return jsonResponse({ invitations: [] });
    }

    if (url === "/api/v1/orgs/stravin-dev/invitations" && method === "POST") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return jsonResponse(
        {
          id: "inv-1",
          tenant_id: "default",
          org_id: "org-1",
          email: body.email,
          role: body.role,
          invited_by: "usr-1",
          status: "pending",
          expires_at: "2026-12-15T00:00:00Z",
          created_at: "2026-12-01T00:00:00Z",
        },
        201,
      );
    }

    return jsonResponse({});
  });

  return {
    client: new StravinApiClient({ fetchImpl: fetchMock }),
    fetchMock,
  };
}

describe("OrgSettingsPage", () => {
  it("renders org header and all org-specific sidebar groups and sections", async () => {
    const { client } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const heading = await screen.findByRole("heading", { name: "stravin.dev" });
    const header = heading.closest("header");
    expect(header).not.toBeNull();
    expect(within(header!).getByText("Organization")).toBeInTheDocument();
    expect(within(header!).getByText("Git platform for teams")).toBeInTheDocument();
    expect(
      within(header!).getByRole("button", { name: /Switch settings context/i }),
    ).toBeInTheDocument();

    const nav = screen.getByRole("navigation", { name: "Organization settings navigation" });
    expect(within(nav).getByText("Access")).toBeInTheDocument();
    expect(within(nav).getByText("Code, planning, and automation")).toBeInTheDocument();
    expect(within(nav).getByText("Security and quality")).toBeInTheDocument();

    for (const label of [
      "General",
      "Policies",
      "Organization roles",
      "Repository roles",
      "Member privileges",
      "Members & invitations",
      "Repository",
      "Actions",
      "Webhooks",
      "Packages",
      "Authentication security",
      "Secrets and variables",
    ]) {
      expect(within(nav).getByRole("button", { name: label })).toBeInTheDocument();
    }
  });

  it("opens searchable Switch settings context popover and navigates between user and org settings", async () => {
    const { client } = makeClient();
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(await screen.findByRole("heading", { name: "stravin.dev" })).toBeInTheDocument();

    const trigger = screen.getByRole("button", { name: /Switch settings context/i });
    fireEvent.click(trigger);

    const dialog = screen.getByRole("dialog", { name: "Select settings context" });
    expect(within(dialog).getByText("alice")).toBeInTheDocument();
    expect(within(dialog).getByText("acme")).toBeInTheDocument();
    expect(within(dialog).getByText("stravin-dev")).toBeInTheDocument();

    // Filter to personal account and switch to /settings
    const searchInput = within(dialog).getByLabelText("Filter settings context");
    fireEvent.change(searchInput, { target: { value: "alice" } });
    expect(within(dialog).queryByText("acme")).not.toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("option", { name: /alice/i }));
    expect(onNavigate).toHaveBeenCalledWith("/settings");

    // Re-open and switch to another org
    fireEvent.click(trigger);
    const dialogAgain = screen.getByRole("dialog", { name: "Select settings context" });
    fireEvent.change(within(dialogAgain).getByLabelText("Filter settings context"), {
      target: { value: "acme/eng" },
    });
    fireEvent.click(within(dialogAgain).getByRole("option", { name: /acme\/eng/i }));
    expect(onNavigate).toHaveBeenCalledWith("/acme/eng/-/org/settings");
  });

  it("keeps Save buttons disabled until a field changes and re-disables them after saving", async () => {
    const { client, fetchMock } = makeClient();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const displayNameInput = await screen.findByLabelText("Organization display name");
    expect(displayNameInput).toHaveValue("stravin.dev");

    const generalSaveBtn = screen.getByRole("button", { name: "Save" });
    expect(generalSaveBtn).toBeDisabled();

    fireEvent.change(displayNameInput, { target: { value: "Stravin Platform" } });
    expect(generalSaveBtn).toBeEnabled();

    fireEvent.click(generalSaveBtn);

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved general organization settings.",
      );
    });
    expect(generalSaveBtn).toBeDisabled();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/orgs/stravin-dev",
      expect.objectContaining({ method: "PATCH" }),
    );

    // Check another section (Repository) has its own dirty-tracked Save button
    const nav = screen.getByRole("navigation", { name: "Organization settings navigation" });
    fireEvent.click(within(nav).getByRole("button", { name: "Repository" }));

    const branchInput = screen.getByLabelText("Default branch name");
    const repoSaveBtn = screen.getByRole("button", { name: "Save" });
    expect(repoSaveBtn).toBeDisabled();

    fireEvent.change(branchInput, { target: { value: "trunk" } });
    expect(repoSaveBtn).toBeEnabled();

    fireEvent.click(repoSaveBtn);
    expect(repoSaveBtn).toBeDisabled();
    expect(screen.getByRole("status")).toHaveTextContent(
      "Saved repository default settings.",
    );
  });

  it("loads members and sends invitations in Members & invitations section", async () => {
    const { client } = makeClient();

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="members" />
      </AuthProvider>,
    );

    expect(await screen.findByText("@alice")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Email address"), {
      target: { value: "bob@stravin.dev" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send invitation" }));

    expect(await screen.findByText("bob@stravin.dev")).toBeInTheDocument();
  });

  it("uses full-width left-aligned layout, org tabs, inline profile picture, and Stravin active nav highlight", async () => {
    const { client } = makeClient();
    const onNavigate = vi.fn();
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(await screen.findByLabelText("Organization display name")).toBeInTheDocument();

    const root = container.firstElementChild as HTMLElement;
    expect(root).toHaveClass("w-full");
    expect(root.className).not.toMatch(/mx-auto|max-w-/);
    expect(container.querySelector('[class*="grid-cols-[minmax(0,1fr)_"]')).toBeNull();
    expect(screen.getByText("Profile picture")).toBeInTheDocument();

    const orgTabsNav = screen.getByRole("navigation", { name: "Organization sections" });
    expect(within(orgTabsNav).getByRole("button", { name: "Settings" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    fireEvent.click(within(orgTabsNav).getByRole("button", { name: "Repositories" }));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev?tab=repositories");

    const sidebar = screen.getByRole("navigation", { name: "Organization settings navigation" });
    const generalBtn = within(sidebar).getByRole("button", { name: "General" });
    expect(generalBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");
  });

  it("omits description subtitle in header when org description is empty or whitespace (#285)", async () => {
    const { client } = makeClient({ description: "   " });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const heading = await screen.findByRole("heading", { name: "stravin.dev" });
    const header = heading.closest("header");
    expect(header).not.toBeNull();
    expect(within(header!).getByText("Organization")).toBeInTheDocument();
    expect(
      within(header!).getByRole("button", { name: /Switch settings context/i }),
    ).toBeInTheDocument();
    expect(header!.querySelectorAll("p")).toHaveLength(1);
  });
});
