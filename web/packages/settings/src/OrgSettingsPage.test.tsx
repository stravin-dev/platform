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
      const nextSettings =
        body.settings && typeof body.settings === "object"
          ? {
              ...((orgState as Record<string, unknown>).settings as Record<string, unknown> | undefined),
              ...body.settings,
            }
          : (orgState as Record<string, unknown>).settings;
      orgState = { ...orgState, ...body, settings: nextSettings };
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
  it("renders all org-specific sidebar groups without in-page header, duplicate org tabs, or Switch settings context (#287)", async () => {
    const { client } = makeClient();
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    expect(await screen.findByLabelText("Organization display name")).toBeInTheDocument();
    expect(container.querySelector("header")).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Organization sections" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Switch settings context/i })).toBeNull();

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
    await waitFor(() => {
      expect(repoSaveBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved repository default settings.",
      );
    });
  });

  it("persists org policy sections via PATCH and hydrates them on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="repository" />
      </AuthProvider>,
    );

    const branchInput = await screen.findByLabelText("Default branch name");
    fireEvent.change(branchInput, { target: { value: "trunk" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Saved repository default settings.");
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="repository" />
      </AuthProvider>,
    );

    expect(await screen.findByDisplayValue("trunk")).toBeInTheDocument();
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

  it("uses full-width left-aligned layout, inline profile picture, and Stravin active nav highlight", async () => {
    const { client } = makeClient();
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    expect(await screen.findByLabelText("Organization display name")).toBeInTheDocument();

    const root = container.firstElementChild as HTMLElement;
    expect(root).toHaveClass("w-full");
    expect(root.className).not.toMatch(/mx-auto|max-w-/);
    expect(container.querySelector('[class*="grid-cols-[minmax(0,1fr)_"]')).toBeNull();
    expect(screen.getByText("Profile picture")).toBeInTheDocument();

    const sidebar = screen.getByRole("navigation", { name: "Organization settings navigation" });
    const generalBtn = within(sidebar).getByRole("button", { name: "General" });
    expect(generalBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");
  });

  it("edits org description with Write/Preview Markdown tabs and persists via PATCH (#332)", async () => {
    const { client, fetchMock } = makeClient({
      description: "Initial **org** description",
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const descInput = await screen.findByLabelText("Description");
    expect(descInput).toHaveValue("Initial **org** description");

    const tablist = screen.getByRole("tablist", { name: "Description editor mode" });
    const writeTab = within(tablist).getByRole("tab", { name: "Write" });
    const previewTab = within(tablist).getByRole("tab", { name: "Preview" });
    expect(writeTab).toHaveAttribute("aria-selected", "true");
    expect(previewTab).toHaveAttribute("aria-selected", "false");

    const markdown = "## About Us\n\nWe build **Stravin** at [stravin.dev](https://stravin.dev).";
    fireEvent.change(descInput, { target: { value: markdown } });

    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeEnabled();

    // Switch to Preview tab and verify rendered Markdown
    fireEvent.click(previewTab);
    expect(previewTab).toHaveAttribute("aria-selected", "true");
    const preview = screen.getByTestId("org-description-preview");
    expect(within(preview).getByRole("heading", { name: "About Us" })).toBeInTheDocument();
    expect(within(preview).getByText("Stravin").tagName).toBe("STRONG");
    expect(within(preview).getByRole("link", { name: "stravin.dev" })).toHaveAttribute(
      "href",
      "https://stravin.dev",
    );

    // Switch back to Write tab and verify value is preserved
    fireEvent.click(writeTab);
    expect(screen.getByLabelText("Description")).toHaveValue(markdown);

    // Save and verify PATCH payload persists the Markdown description
    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved general organization settings.",
      );
    });
    expect(saveBtn).toBeDisabled();

    const patchCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/v1/orgs/stravin-dev" && init?.method === "PATCH",
    );
    expect(patchCall).toBeDefined();
    const sentBody = JSON.parse(String(patchCall?.[1]?.body));
    expect(sentBody.description).toBe(markdown);

    // Empty description preview shows fallback message
    fireEvent.change(screen.getByLabelText("Description"), { target: { value: "   " } });
    fireEvent.click(previewTab);
    expect(within(screen.getByTestId("org-description-preview")).getByText("Nothing to preview")).toBeInTheDocument();
  });

  it("constrains single-column org settings forms to max-w-xl while keeping member lists fluid (#409)", async () => {
    const { client } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const displayNameInput = await screen.findByLabelText("Organization display name");
    expect(displayNameInput.closest("form")).toHaveClass("max-w-xl");

    const nav = screen.getAllByRole("navigation", { name: "Organization settings navigation" })[0]!;
    fireEvent.click(within(nav).getByRole("button", { name: "Members & invitations" }));

    const inviteInput = await screen.findByLabelText("Email address");
    expect(inviteInput.closest("form")).toHaveClass("max-w-xl");
    expect(screen.getByText("@alice").closest(".max-w-xl")).toBeNull();
  });
});
