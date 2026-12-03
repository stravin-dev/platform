import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type OrgInvitation,
  type OrgMemberView,
  type OrganizationView,
  type RepositoryItem,
  type UserOrgSummary,
} from "@stravin/ui";
import {
  AcceptInvitationPage,
  CreateOrgPage,
  CreateRepoPage,
  OrgProfilePage,
  sanitizeReturnTo,
} from "./index";

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const MULTI_ORG: OrganizationView = {
  id: "org_acme",
  tenant_id: "stravin-dev",
  slug: "acme",
  display_name: "Acme Engineering",
  description: "Multi-member org for lifecycle tests.",
  verified_domain: "acme.dev",
  domain_verified: true,
  location: "Portland, OR",
  website_url: "https://acme.dev",
  avatar_url: "",
  pinned_repo_ids: [],
  is_personal: false,
  member_count: 2,
  team_count: 0,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-11-27T12:00:00Z",
};

const PERSONAL_ORG: OrganizationView = {
  ...MULTI_ORG,
  id: "org_benwart",
  slug: "benwart",
  display_name: "Ben Wart",
  is_personal: true,
  member_count: 1,
};

const ORG_REPOS: RepositoryItem[] = [
  {
    id: "r1",
    tenant_id: "stravin-dev",
    owner_type: "org",
    owner_slug: "acme",
    name: "engine",
    full_name: "acme/engine",
    description: "Engine repo",
    topics: [],
    license_spdx: "Apache-2.0",
    homepage_url: "",
    visibility: "public",
    default_branch: "main",
    languages: { Go: 12000 },
    release_count: 0,
    star_count: 0,
    watch_count: 0,
    open_pr_count: 0,
    ci_status: "none",
    updated_at: "2026-11-27T12:00:00Z",
    created_at: "2026-11-01T00:00:00Z",
  },
  {
    id: "r2",
    tenant_id: "stravin-dev",
    owner_type: "org",
    owner_slug: "acme",
    name: "cli",
    full_name: "acme/cli",
    description: "CLI repo",
    topics: [],
    license_spdx: "MIT",
    homepage_url: "",
    visibility: "private",
    default_branch: "main",
    languages: { Go: 8000 },
    release_count: 0,
    star_count: 0,
    watch_count: 0,
    open_pr_count: 0,
    ci_status: "none",
    updated_at: "2026-11-27T12:00:00Z",
    created_at: "2026-11-02T00:00:00Z",
  },
];

const USER_ORGS: UserOrgSummary[] = [
  {
    org_id: "org_acme",
    slug: "acme",
    display_name: "Acme Engineering",
    domain_verified: true,
    role: "owner",
    visibility: "public",
  },
  {
    org_id: "org_readonly",
    slug: "readonly-org",
    display_name: "Read Only Org",
    domain_verified: false,
    role: "read",
    visibility: "public",
  },
];

describe("CreateRepoPage", () => {
  it("defaults to personal org, filters permitted multi-member orgs, and redirects on 201", async () => {
    const calls: Array<{ url: string; method?: string; body?: string }> = [];
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      calls.push({ url, method: init?.method, body: init?.body ? String(init.body) : undefined });
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/users/benwart/orgs")) {
        return jsonResponse({ organizations: USER_ORGS });
      }
      if (url.endsWith("/api/v1/orgs/benwart/repos") && init?.method === "POST") {
        return jsonResponse({ ...ORG_REPOS[0], owner_slug: "benwart", name: "my-tool" }, 201);
      }
      if (url.endsWith("/api/v1/orgs/acme/repos") && init?.method === "POST") {
        return jsonResponse({ ...ORG_REPOS[0], owner_slug: "acme", name: "sdk" }, 201);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <CreateRepoPage client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const ownerSelect = (await screen.findByLabelText("Repository owner")) as HTMLSelectElement;
    await waitFor(() => {
      expect(ownerSelect.options.length).toBe(2);
    });
    expect(ownerSelect.value).toBe("benwart");
    expect(screen.getByText(/@benwart \(Personal namespace\)/i)).toBeInTheDocument();
    expect(screen.getByText(/@acme \(Acme Engineering\)/i)).toBeInTheDocument();
    expect(screen.queryByText(/readonly-org/i)).not.toBeInTheDocument();

    // Create in personal org
    fireEvent.change(screen.getByLabelText("Repository name"), { target: { value: "my-tool" } });
    fireEvent.click(screen.getByLabelText(/Initialize with README\.md/i));
    fireEvent.change(screen.getByLabelText("License"), { target: { value: "Apache-2.0" } });
    fireEvent.click(screen.getByRole("button", { name: "Create repository" }));

    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/benwart/my-tool");
    });

    const postPersonal = calls.find((c) => c.url.endsWith("/api/v1/orgs/benwart/repos") && c.method === "POST");
    expect(postPersonal?.body).toContain('"init_readme":true');
    expect(postPersonal?.body).toContain('"license_spdx":"Apache-2.0"');

    // Switch to multi-member org and create private repo
    fireEvent.change(ownerSelect, { target: { value: "acme" } });
    fireEvent.change(screen.getByLabelText("Repository name"), { target: { value: "sdk" } });
    fireEvent.click(screen.getByLabelText(/Private/i));
    fireEvent.click(screen.getByRole("button", { name: "Create repository" }));

    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/acme/sdk");
    });
  });

  it("navigates to safe returnTo on Cancel instead of user profile", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/users/benwart/orgs")) {
        return jsonResponse({ organizations: USER_ORGS });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <CreateRepoPage
          client={client}
          defaultOwner="acme"
          returnTo="/acme?tab=repositories"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const cancelBtn = await screen.findByRole("button", { name: "Cancel" });
    fireEvent.click(cancelBtn);

    expect(onNavigate).toHaveBeenCalledWith("/acme?tab=repositories");
    expect(onNavigate).not.toHaveBeenCalledWith("/benwart");
  });

  it("falls back to defaultOwner repositories tab on Cancel when returnTo is absent", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/users/benwart/orgs")) {
        return jsonResponse({ organizations: USER_ORGS });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();
    window.history.replaceState(null, "", "/new?owner=acme%2Feng");

    render(
      <AuthProvider client={client}>
        <CreateRepoPage client={client} defaultOwner="acme/eng" onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const cancelBtn = await screen.findByRole("button", { name: "Cancel" });
    fireEvent.click(cancelBtn);

    expect(onNavigate).toHaveBeenCalledWith("/acme/eng?tab=repositories");
  });

  it("rejects unsafe external returnTo values and never navigates to them", async () => {
    expect(sanitizeReturnTo("/acme?tab=repositories")).toBe("/acme?tab=repositories");
    expect(sanitizeReturnTo("https://evil.com")).toBeNull();
    expect(sanitizeReturnTo("//evil.com")).toBeNull();
    expect(sanitizeReturnTo("/\\evil.com")).toBeNull();
    expect(sanitizeReturnTo("/acme\nLocation: https://evil.com")).toBeNull();

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/users/benwart/orgs")) {
        return jsonResponse({ organizations: USER_ORGS });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();
    window.history.replaceState(null, "", "/new?returnTo=%2F%2Fevil.com");

    const { rerender } = render(
      <AuthProvider client={client}>
        <CreateRepoPage
          client={client}
          defaultOwner="acme"
          returnTo="https://evil.com"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const cancelBtn = await screen.findByRole("button", { name: "Cancel" });
    fireEvent.click(cancelBtn);
    expect(onNavigate).toHaveBeenCalledWith("/acme?tab=repositories");
    expect(onNavigate).not.toHaveBeenCalledWith("https://evil.com");
    expect(onNavigate).not.toHaveBeenCalledWith("//evil.com");

    onNavigate.mockClear();
    rerender(
      <AuthProvider client={client}>
        <CreateRepoPage
          client={client}
          defaultOwner="acme"
          returnTo="//evil.com"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onNavigate).toHaveBeenCalledWith("/acme?tab=repositories");
    expect(onNavigate).not.toHaveBeenCalledWith("//evil.com");
  });
});

describe("CreateOrgPage", () => {
  it("validates slug, creates organization, and redirects to /:org", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/orgs") && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as { slug: string; display_name: string };
        return jsonResponse({ ...MULTI_ORG, slug: body.slug, display_name: body.display_name }, 201);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <CreateOrgPage client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const slugInput = await screen.findByLabelText("Organization slug");
    fireEvent.change(slugInput, { target: { value: "-bad-slug-" } });
    expect(await screen.findByText(/cannot start or end with a hyphen/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create organization" })).toBeDisabled();

    fireEvent.change(slugInput, { target: { value: "nova-labs" } });
    fireEvent.change(screen.getByLabelText("Display name"), { target: { value: "Nova Labs" } });
    fireEvent.click(screen.getByRole("button", { name: "Create organization" }));

    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/nova-labs");
    });
  });
});

describe("OrgProfilePage Invitations, Role Guard, and Double-Verified Delete", () => {
  it("supports Invite Member modal, Pending Invitations table, and Revoke", async () => {
    const initialInvites: OrgInvitation[] = [
      {
        id: "inv_1",
        tenant_id: "stravin-dev",
        org_id: "org_acme",
        email: "existing@acme.dev",
        role: "maintainer",
        invited_by: "u_1",
        status: "pending",
        expires_at: "2026-12-04T00:00:00Z",
        created_at: "2026-11-27T00:00:00Z",
      },
    ];
    const members: OrgMemberView[] = [
      {
        org_id: "org_acme",
        principal_id: "u_1",
        username: "benwart",
        display_name: "Ben Wart",
        role: "owner",
        visibility: "public",
        created_at: "2026-01-01T00:00:00Z",
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(MULTI_ORG);
      if (url.includes("/api/v1/orgs/acme/repos")) return jsonResponse({ repositories: ORG_REPOS });
      if (url.endsWith("/api/v1/orgs/acme/members")) return jsonResponse({ members });
      if (url.endsWith("/api/v1/orgs/acme/teams")) return jsonResponse({ teams: [] });
      if (url.endsWith("/api/v1/orgs/acme/invitations") && (!init?.method || init.method === "GET")) {
        return jsonResponse({ invitations: initialInvites });
      }
      if (url.endsWith("/api/v1/orgs/acme/invitations") && init?.method === "POST") {
        const body = JSON.parse(String(init.body)) as { email: string; role: string };
        return jsonResponse(
          {
            id: "inv_2",
            tenant_id: "stravin-dev",
            org_id: "org_acme",
            email: body.email,
            role: body.role,
            invited_by: "u_1",
            status: "pending",
            expires_at: "2026-12-04T00:00:00Z",
            created_at: "2026-11-27T12:00:00Z",
          },
          201,
        );
      }
      if (url.endsWith("/api/v1/orgs/acme/invitations/inv_1") && init?.method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="people" client={client} />
      </AuthProvider>,
    );

    expect(await screen.findByText("existing@acme.dev")).toBeInTheDocument();

    // Open Invite member modal and send invitation
    const inviteButtons = screen.getAllByRole("button", { name: "Invite member" });
    fireEvent.click(inviteButtons[0]!);

    expect(
      await screen.findByText(/An invitation email will be sent/i),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Email address"), {
      target: { value: "newdev@acme.dev" },
    });
    fireEvent.change(screen.getByLabelText("Organization role"), {
      target: { value: "admin" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send invitation" }));

    expect(await screen.findByText("newdev@acme.dev")).toBeInTheDocument();

    // Revoke existing invitation
    const revokeBtns = screen.getAllByRole("button", { name: "Revoke" });
    fireEvent.click(revokeBtns[0]!);
    await waitFor(() => {
      expect(screen.queryByText("existing@acme.dev")).not.toBeInTheDocument();
    });
  });

  it("enforces inline Last-Owner Guard when sole owner and enables controls with >= 2 owners", async () => {
    const soleOwnerMembers: OrgMemberView[] = [
      {
        org_id: "org_acme",
        principal_id: "u_1",
        username: "benwart",
        display_name: "Ben Wart",
        role: "owner",
        visibility: "public",
        created_at: "2026-01-01T00:00:00Z",
      },
      {
        org_id: "org_acme",
        principal_id: "u_2",
        username: "elena",
        display_name: "Elena Lin",
        role: "write",
        visibility: "public",
        created_at: "2026-02-01T00:00:00Z",
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(MULTI_ORG);
      if (url.includes("/api/v1/orgs/acme/repos")) return jsonResponse({ repositories: ORG_REPOS });
      if (url.endsWith("/api/v1/orgs/acme/members")) return jsonResponse({ members: soleOwnerMembers });
      if (url.endsWith("/api/v1/orgs/acme/teams")) return jsonResponse({ teams: [] });
      if (url.endsWith("/api/v1/orgs/acme/invitations")) return jsonResponse({ invitations: [] });
      if (url.endsWith("/api/v1/orgs/acme/members/elena") && init?.method === "PATCH") {
        const body = JSON.parse(String(init.body)) as { role: string };
        return jsonResponse({
          id: "mem_2",
          tenant_id: "stravin-dev",
          org_id: "org_acme",
          principal_id: "u_2",
          role: body.role,
          visibility: "public",
          created_at: "2026-02-01T00:00:00Z",
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="people" client={client} />
      </AuthProvider>,
    );

    // Sole owner controls must be disabled with tooltip explanation on disabled Leave button
    const benRoleSelect = await screen.findByRole("button", { name: "Role for benwart" });
    const leaveBtn = screen.getByRole("button", { name: "Leave organization" });
    expect(benRoleSelect).toBeDisabled();
    expect(leaveBtn).toBeDisabled();
    const soleOwnerTooltip = screen.getByRole("tooltip");
    expect(soleOwnerTooltip).toHaveTextContent(
      /Promote another member to Owner before demoting or leaving/i,
    );

    // Promote elena to owner via SelectMenu -> now >= 2 owners, so benwart controls unlock
    const elenaRoleSelect = screen.getByRole("button", { name: "Role for elena" });
    fireEvent.click(elenaRoleSelect);
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Owner" }));

    await waitFor(() => {
      expect(benRoleSelect).not.toBeDisabled();
      expect(leaveBtn).not.toBeDisabled();
    });
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
  });

  it("requires exact org slug in Double-Verified Delete Org modal and hides Danger Zone on personal orgs", async () => {
    let deleteBody: string | undefined;
    const members: OrgMemberView[] = [
      {
        org_id: "org_acme",
        principal_id: "u_1",
        username: "benwart",
        display_name: "Ben Wart",
        role: "owner",
        visibility: "public",
        created_at: "2026-01-01T00:00:00Z",
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "member", csrf_token: "tok1" });
      }
      if (url.endsWith("/api/v1/orgs/acme") && init?.method === "DELETE") {
        deleteBody = init.body ? String(init.body) : undefined;
        return new Response(null, { status: 204 });
      }
      if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(MULTI_ORG);
      if (url.includes("/api/v1/orgs/acme/repos")) return jsonResponse({ repositories: ORG_REPOS });
      if (url.endsWith("/api/v1/orgs/acme/members")) return jsonResponse({ members });
      if (url.endsWith("/api/v1/orgs/acme/teams")) return jsonResponse({ teams: [] });
      if (url.endsWith("/api/v1/orgs/acme/invitations")) return jsonResponse({ invitations: [] });
      if (url.endsWith("/api/v1/orgs/benwart")) return jsonResponse(PERSONAL_ORG);
      if (url.endsWith("/api/v1/orgs/benwart/repos")) return jsonResponse({ repositories: [] });
      if (url.endsWith("/api/v1/orgs/benwart/members")) return jsonResponse({ members });
      if (url.endsWith("/api/v1/orgs/benwart/teams")) return jsonResponse({ teams: [] });
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    const { unmount } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="settings" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(await screen.findByText("Danger Zone")).toBeInTheDocument();
    const dangerZone = screen.getByLabelText("Danger Zone");
    expect(within(dangerZone).getByText(/2 repositories/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Delete this organization" }));

    expect(await screen.findByTestId("delete-org-repo-count")).toHaveTextContent("2 repositories");
    const submitBtn = screen.getByRole("button", { name: "Delete organization" });
    expect(submitBtn).toBeDisabled();

    const confirmInput = screen.getByLabelText("Confirm organization slug");
    fireEvent.change(confirmInput, { target: { value: "acm" } });
    expect(submitBtn).toBeDisabled();

    fireEvent.change(confirmInput, { target: { value: "acme" } });
    expect(submitBtn).not.toBeDisabled();

    fireEvent.click(submitBtn);
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/benwart");
    });
    expect(deleteBody).toBe('{"confirm_org_slug":"acme"}');

    unmount();

    // Personal org must NOT show Danger Zone
    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="benwart" initialTab="settings" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );
    expect(await screen.findByLabelText("Display name")).toBeInTheDocument();
    expect(screen.queryByText("Danger Zone")).not.toBeInTheDocument();
  });
});

describe("AcceptInvitationPage", () => {
  it("prompts sign-in when unauthenticated and accepts invitation when authenticated", async () => {
    const anonFetch = vi.fn<typeof fetch>(async () =>
      jsonResponse({ authenticated: false }),
    );
    const anonClient = new StravinApiClient({ fetchImpl: anonFetch });
    const { unmount } = render(
      <AuthProvider client={anonClient}>
        <AcceptInvitationPage token="tok_xyz" client={anonClient} />
      </AuthProvider>,
    );
    expect(await screen.findByText(/Sign in with the verified email/i)).toBeInTheDocument();
    unmount();

    const authFetch = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({
          authenticated: true,
          username: "elena",
          email: "elena@acme.dev",
          csrf_token: "tok1",
        });
      }
      if (url.endsWith("/api/v1/invitations/tok_xyz/accept") && init?.method === "POST") {
        return jsonResponse({
          invitation: {
            id: "inv_1",
            tenant_id: "stravin-dev",
            org_id: "org_acme",
            email: "elena@acme.dev",
            role: "maintainer",
            invited_by: "u_1",
            status: "accepted",
            expires_at: "2026-12-04T00:00:00Z",
            created_at: "2026-11-27T00:00:00Z",
          },
          membership: {
            id: "mem_2",
            tenant_id: "stravin-dev",
            org_id: "org_acme",
            principal_id: "u_2",
            role: "maintainer",
            visibility: "private",
            created_at: "2026-11-27T12:00:00Z",
          },
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const authClient = new StravinApiClient({ fetchImpl: authFetch });
    render(
      <AuthProvider client={authClient}>
        <AcceptInvitationPage token="tok_xyz" client={authClient} />
      </AuthProvider>,
    );

    const acceptBtn = await screen.findByRole("button", { name: "Accept invitation" });
    fireEvent.click(acceptBtn);

    expect(await screen.findByText("Invitation accepted")).toBeInTheDocument();
    expect(screen.getByText(/Role: maintainer/i)).toBeInTheDocument();
  });
});
