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

const unauthenticatedSession: SessionUser = {
  authenticated: false,
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function selectMenuOption(triggerLabel: string, optionLabel: string) {
  const trigger = screen.getByRole("button", { name: triggerLabel });
  fireEvent.click(trigger);
  const menu = screen.getByRole("menu");
  fireEvent.click(within(menu).getByRole("menuitemradio", { name: optionLabel }));
}

interface MockClientOptions {
  org?: string;
  id?: string;
  display_name?: string;
  description?: string;
  avatar_url?: string;
  is_personal?: boolean;
  settings?: Record<string, unknown>;
  members?: Array<{
    org_id: string;
    principal_id: string;
    username: string;
    display_name: string;
    role: string;
    visibility: string;
    created_at: string;
  }>;
  invitations?: Array<{
    id: string;
    tenant_id: string;
    org_id: string;
    email: string;
    role: string;
    invited_by: string;
    status: string;
    expires_at: string;
    created_at: string;
  }>;
  rulesets?: unknown[];
  inheritedRulesets?: unknown[];
  webhookEndpoints?: unknown[];
  webhookDLQ?: unknown[];
  ssoProviders?: unknown[];
  failGetOrg?: { status: number; error: string };
  failPatchOrg?: { status: number; error: string };
  failDeleteOrg?: { status: number; error: string };
  failMembers?: { status: number; error: string };
  failInvitations?: { status: number; error: string };
  failAvatarUpload?: { status: number; error: string };
  failMemberMutation?: { status: number; error: string };
  failWebhookDLQ?: { status: number; error: string };
  failRulesets?: { status: number; error: string };
  failSSO?: { status: number; error: string };
}

function makeClient(overrides: MockClientOptions = {}) {
  const orgSlug = overrides.org ?? "stravin-dev";
  const encodedOrg = encodeURIComponent(orgSlug);
  const orgId = overrides.id ?? "org-1";

  let orgState: Record<string, unknown> = {
    id: orgId,
    tenant_id: "default",
    slug: orgSlug.includes("/") ? orgSlug.split("/").pop() : orgSlug,
    full_path: orgSlug,
    display_name: overrides.display_name ?? "stravin.dev",
    description: overrides.description ?? "Git platform for teams",
    verified_domain: "stravin.dev",
    domain_verified: true,
    location: "Seattle, WA",
    website_url: "https://stravin.dev",
    avatar_url: overrides.avatar_url ?? "",
    is_personal: overrides.is_personal ?? false,
    pinned_repo_ids: [],
    member_count: 1,
    team_count: 1,
    settings: overrides.settings ?? {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-11-01T00:00:00Z",
  };

  let members = overrides.members ?? [
    {
      org_id: orgId,
      principal_id: "usr-1",
      username: "alice",
      display_name: "Alice Doe",
      role: "owner",
      visibility: "public",
      created_at: "2026-01-01T00:00:00Z",
    },
  ];

  let invitations = overrides.invitations ?? [];
  let webhookEndpoints = overrides.webhookEndpoints ?? [];
  const webhookDLQ = overrides.webhookDLQ ?? [];
  let ssoProviders = overrides.ssoProviders ?? [];
  let scimTokens: Array<{
    id: string;
    tenant_id: string;
    name: string;
    token_prefix: string;
    created_at: string;
    revoked_at?: string;
  }> = [];
  let orgSecrets: Array<{
    id: string;
    scope: "org";
    scope_id: string;
    name: string;
    created_at: string;
    updated_at: string;
  }> = [];
  const savedOrgSecretValues: Record<string, string> = {};

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = (init?.method ?? "GET").toUpperCase();

    if (url === `/api/v1/orgs/${encodedOrg}` && method === "GET") {
      if (overrides.failGetOrg) {
        return jsonResponse({ error: overrides.failGetOrg.error }, overrides.failGetOrg.status);
      }
      return jsonResponse(orgState);
    }

    if (url === `/api/v1/orgs/${encodedOrg}` && method === "PATCH") {
      if (overrides.failPatchOrg) {
        return jsonResponse({ error: overrides.failPatchOrg.error }, overrides.failPatchOrg.status);
      }
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const nextSettings =
        body.settings && typeof body.settings === "object"
          ? {
              ...(orgState.settings as Record<string, unknown> | undefined),
              ...body.settings,
            }
          : orgState.settings;
      orgState = { ...orgState, ...body, settings: nextSettings };
      return jsonResponse(orgState);
    }

    if (url === `/api/v1/orgs/${encodedOrg}` && method === "DELETE") {
      if (overrides.failDeleteOrg) {
        return jsonResponse(
          { error: overrides.failDeleteOrg.error },
          overrides.failDeleteOrg.status,
        );
      }
      return new Response(null, { status: 204 });
    }

    if (url === `/api/v1/orgs/${encodedOrg}/avatar` && method === "PUT") {
      if (overrides.failAvatarUpload) {
        return jsonResponse(
          { error: overrides.failAvatarUpload.error },
          overrides.failAvatarUpload.status,
        );
      }
      orgState = { ...orgState, avatar_url: `/api/v1/avatars/orgs/${encodedOrg}?v=2` };
      return jsonResponse(orgState);
    }

    if (url === `/api/v1/orgs/${encodedOrg}/avatar` && method === "DELETE") {
      orgState = { ...orgState, avatar_url: "" };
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
        ],
      });
    }

    if (url === `/api/v1/orgs/${encodedOrg}/members` && method === "GET") {
      if (overrides.failMembers) {
        return jsonResponse(
          { error: overrides.failMembers.error },
          overrides.failMembers.status,
        );
      }
      return jsonResponse({ members });
    }

    if (url.startsWith(`/api/v1/orgs/${encodedOrg}/members/`) && method === "PATCH") {
      if (overrides.failMemberMutation) {
        return jsonResponse(
          { error: overrides.failMemberMutation.error },
          overrides.failMemberMutation.status,
        );
      }
      const username = decodeURIComponent(url.split("/").pop() ?? "");
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      members = members.map((m) => (m.username === username ? { ...m, role: body.role } : m));
      return jsonResponse({ org_id: orgId, username, role: body.role });
    }

    if (url.startsWith(`/api/v1/orgs/${encodedOrg}/members/`) && method === "DELETE") {
      if (overrides.failMemberMutation) {
        return jsonResponse(
          { error: overrides.failMemberMutation.error },
          overrides.failMemberMutation.status,
        );
      }
      const username = decodeURIComponent(url.split("/").pop() ?? "");
      members = members.filter((m) => m.username !== username);
      return new Response(null, { status: 204 });
    }

    if (url === `/api/v1/orgs/${encodedOrg}/invitations` && method === "GET") {
      if (overrides.failInvitations) {
        return jsonResponse(
          { error: overrides.failInvitations.error },
          overrides.failInvitations.status,
        );
      }
      return jsonResponse({ invitations });
    }

    if (url === `/api/v1/orgs/${encodedOrg}/invitations` && method === "POST") {
      if (overrides.failMemberMutation) {
        return jsonResponse(
          { error: overrides.failMemberMutation.error },
          overrides.failMemberMutation.status,
        );
      }
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const created = {
        id: `inv-${invitations.length + 1}`,
        tenant_id: "default",
        org_id: orgId,
        email: body.email,
        role: body.role,
        invited_by: "usr-1",
        status: "pending",
        expires_at: "2026-12-15T00:00:00Z",
        created_at: "2026-12-01T00:00:00Z",
      };
      invitations = [created, ...invitations];
      return jsonResponse(created, 201);
    }

    if (url.startsWith(`/api/v1/orgs/${encodedOrg}/invitations/`) && method === "DELETE") {
      if (overrides.failMemberMutation) {
        return jsonResponse(
          { error: overrides.failMemberMutation.error },
          overrides.failMemberMutation.status,
        );
      }
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      invitations = invitations.filter((inv) => inv.id !== id);
      return new Response(null, { status: 204 });
    }

    if (url.startsWith(`/api/v1/gate/orgs/${encodeURIComponent(orgId)}/rulesets`) && method === "GET") {
      if (overrides.failRulesets) {
        return jsonResponse({ error: overrides.failRulesets.error }, overrides.failRulesets.status);
      }
      return jsonResponse({
        rulesets: overrides.rulesets ?? [],
        inherited_rulesets: overrides.inheritedRulesets ?? [],
      });
    }

    if (url.startsWith("/api/v1/webhooks/endpoints") && method === "GET") {
      return jsonResponse({ endpoints: webhookEndpoints });
    }

    if (url === "/api/v1/webhooks/endpoints" && method === "POST") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const created = {
        endpoint_id: `wh-${webhookEndpoints.length + 1}`,
        repo_id: body.repo_id,
        url: body.url,
        events: body.events,
        active: body.active ?? true,
        circuit_state: "closed",
        created_at: "2026-12-01T00:00:00Z",
      };
      webhookEndpoints = [created, ...webhookEndpoints];
      return jsonResponse(
        { endpoint: created, signing_secret_once: "whsec_live_test_secret_123" },
        201,
      );
    }

    if (url.startsWith("/api/v1/webhooks/endpoints/") && method === "DELETE") {
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      webhookEndpoints = webhookEndpoints.filter(
        (ep) => (ep as { endpoint_id: string }).endpoint_id !== id,
      );
      return jsonResponse({ deleted: true });
    }

    if (url.startsWith("/api/v1/webhooks/dlq") && method === "GET") {
      if (overrides.failWebhookDLQ) {
        return jsonResponse(
          { error: overrides.failWebhookDLQ.error },
          overrides.failWebhookDLQ.status,
        );
      }
      return jsonResponse({ entries: webhookDLQ });
    }

    if (url.startsWith("/api/v1/webhooks/dlq/") && url.endsWith("/replay") && method === "POST") {
      return jsonResponse({
        id: "del-1",
        status: "delivered",
        http_status_code: 200,
      });
    }

    if (url === "/api/v1/auth/sso/providers" && method === "GET") {
      return jsonResponse({ providers: ssoProviders });
    }

    if (url === "/api/v1/auth/sso/providers" && method === "PUT") {
      if (overrides.failSSO) {
        return jsonResponse({ error: overrides.failSSO.error }, overrides.failSSO.status);
      }
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const saved = {
        id: "idp-1",
        tenant_id: "default",
        protocol: body.protocol,
        display_name: body.display_name,
        issuer_url: body.issuer_url ?? "",
        client_id: body.client_id,
        hosted_domain: body.hosted_domain ?? "",
        workos_connection_id: body.workos_connection_id ?? "",
        auto_provision: body.auto_provision ?? true,
        enabled: true,
      };
      ssoProviders = [saved, ...ssoProviders.filter((p) => (p as { id: string }).id !== saved.id)];
      return jsonResponse(saved);
    }

    if (url.startsWith("/api/v1/auth/sso/providers/") && method === "DELETE") {
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      ssoProviders = ssoProviders.filter((p) => (p as { id: string }).id !== id);
      return new Response(null, { status: 204 });
    }

    if (url === "/api/v1/auth/scim/tokens" && method === "GET") {
      return jsonResponse({ tokens: scimTokens });
    }

    if (url === "/api/v1/auth/scim/tokens" && method === "POST") {
      if (overrides.failSSO) {
        return jsonResponse({ error: overrides.failSSO.error }, overrides.failSSO.status);
      }
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const token = {
        id: "scim-1",
        tenant_id: "default",
        name: body.name,
        token_prefix: "stravin_scim_abc",
        created_at: "2026-12-01T00:00:00Z",
      };
      scimTokens = [token, ...scimTokens.filter((t) => t.id !== token.id)];
      return jsonResponse(
        {
          token,
          plaintext_secret: "stravin_scim_abc_full_secret_token",
        },
        201,
      );
    }

    if (url.startsWith("/api/v1/auth/scim/tokens/") && method === "DELETE") {
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      scimTokens = scimTokens.map((t) =>
        t.id === id ? { ...t, revoked_at: "2026-12-01T01:00:00Z" } : t,
      );
      return jsonResponse({ revoked: true });
    }

    const orgSecretsMatch = url.match(/^\/api\/v1\/run\/orgs\/([^/]+)\/secrets(?:\/([^/]+))?$/);
    if (orgSecretsMatch) {
      const orgId = decodeURIComponent(orgSecretsMatch[1] ?? "");
      const secName = orgSecretsMatch[2] ? decodeURIComponent(orgSecretsMatch[2]) : undefined;
      if (method === "GET" && !secName) {
        return jsonResponse({ secrets: orgSecrets });
      }
      if (method === "PUT" && secName) {
        const body = init?.body ? (JSON.parse(String(init.body)) as { value?: string }) : {};
        if (!body.value || !body.value.trim()) {
          return jsonResponse({ code: "INVALID_ARGUMENT", message: "secret value is required" }, 400);
        }
        const normalized = secName.trim().toUpperCase();
        savedOrgSecretValues[normalized] = body.value;
        const now = "2026-12-08T00:00:00Z";
        const existing = orgSecrets.find((s) => s.name === normalized);
        const meta = {
          id: existing?.id ?? `sec-org-${orgSecrets.length + 1}`,
          scope: "org" as const,
          scope_id: orgId,
          name: normalized,
          created_at: existing?.created_at ?? now,
          updated_at: now,
        };
        orgSecrets = [meta, ...orgSecrets.filter((s) => s.name !== normalized)];
        return jsonResponse({ secret: meta });
      }
      if (method === "DELETE" && secName) {
        const normalized = secName.trim().toUpperCase();
        orgSecrets = orgSecrets.filter((s) => s.name !== normalized);
        delete savedOrgSecretValues[normalized];
        return new Response(null, { status: 204 });
      }
    }

    return jsonResponse({});
  });

  return {
    client: new StravinApiClient({ fetchImpl: fetchMock }),
    fetchMock,
    savedOrgSecretValues,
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
    expect(within(nav).getByText("Rules")).toBeInTheDocument();
    expect(within(nav).queryByText("Rules & Gate")).not.toBeInTheDocument();
    expect(within(nav).getByText("Code, planning, and automation")).toBeInTheDocument();
    expect(within(nav).getByText("Security and quality")).toBeInTheDocument();

    for (const label of [
      "General",
      "Policies",
      "Rulesets",
      "Rule Insights",
      "Organization roles",
      "Repository roles",
      "Member privileges",
      "Members & invitations",
      "Rulesets",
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

  it("prompts unauthenticated visitors to sign in without fetching org data", () => {
    const { client, fetchMock } = makeClient();
    render(
      <AuthProvider client={client} initialSession={unauthenticatedSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    expect(screen.getByText("Sign in to manage organization settings")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign up" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("displays API error banner when loading org profile fails and clears it when switching sections", async () => {
    const { client } = makeClient({
      failGetOrg: { status: 403, error: "organization access forbidden" },
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("organization access forbidden");

    const nav = screen.getByRole("navigation", { name: "Organization settings navigation" });
    fireEvent.click(within(nav).getByRole("button", { name: "Policies" }));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps Save buttons disabled until a field changes and re-disables them after saving or reverting", async () => {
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

    // Reverting to original value re-disables Save
    fireEvent.change(displayNameInput, { target: { value: "stravin.dev" } });
    expect(generalSaveBtn).toBeDisabled();

    // Mutate all general fields and save
    fireEvent.change(displayNameInput, { target: { value: "  Stravin Platform  " } });
    fireEvent.change(screen.getByLabelText("Email (will be public)"), {
      target: { value: "hello@stravin.dev" },
    });
    fireEvent.change(screen.getByLabelText("URL"), {
      target: { value: "https://platform.stravin.dev" },
    });
    fireEvent.change(screen.getByLabelText("Link to social profile 1"), {
      target: { value: "https://social.example/stravin" },
    });
    fireEvent.change(screen.getByLabelText("Location"), {
      target: { value: "Portland, OR" },
    });
    fireEvent.change(screen.getByLabelText("Billing email (Private)"), {
      target: { value: "billing@stravin.dev" },
    });
    fireEvent.change(screen.getByLabelText("Verified domain"), {
      target: { value: "platform.stravin.dev" },
    });

    fireEvent.click(generalSaveBtn);

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved general organization settings.",
      );
    });
    expect(generalSaveBtn).toBeDisabled();

    const patchCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/v1/orgs/stravin-dev" && init?.method === "PATCH",
    );
    expect(patchCall).toBeDefined();
    expect(JSON.parse(String(patchCall?.[1]?.body))).toEqual({
      display_name: "Stravin Platform",
      description: "Git platform for teams",
      location: "Portland, OR",
      website_url: "https://platform.stravin.dev",
      verified_domain: "platform.stravin.dev",
      settings: {
        general: {
          public_email: "hello@stravin.dev",
          social_1: "https://social.example/stravin",
          social_2: "",
          social_3: "",
          social_4: "",
          billing_email: "billing@stravin.dev",
        },
      },
    });
  });

  it("uploads and deletes organization profile picture and surfaces avatar upload errors", async () => {
    const { client, fetchMock } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const fileInput = (await screen.findByLabelText(
      "Upload organization avatar",
    )) as HTMLInputElement;
    const pngFile = new File(["fake-png"], "logo.png", { type: "image/png" });
    fireEvent.change(fileInput, { target: { files: [pngFile] } });

    await waitFor(() => {
      expect(
        screen.getByText("Updated organization profile picture."),
      ).toBeInTheDocument();
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/orgs/stravin-dev/avatar",
      expect.objectContaining({ method: "PUT" }),
    );

    // Delete custom avatar
    const removeBtn = await screen.findByRole("button", { name: "Remove custom avatar" });
    fireEvent.click(removeBtn);

    await waitFor(() => {
      expect(
        screen.getByText("Removed custom organization profile picture."),
      ).toBeInTheDocument();
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/orgs/stravin-dev/avatar",
      expect.objectContaining({ method: "DELETE" }),
    );
  });

  it("preserves dirty state and surfaces 403 error when non-owner attempts to save", async () => {
    const { client } = makeClient({
      failPatchOrg: { status: 403, error: "forbidden: requires org admin role" },
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );

    const displayNameInput = await screen.findByLabelText("Organization display name");
    fireEvent.change(displayNameInput, { target: { value: "Unauthorized Edit" } });
    const saveBtn = screen.getByRole("button", { name: "Save" });
    fireEvent.click(saveBtn);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "forbidden: requires org admin role",
    );
    expect(saveBtn).toBeEnabled();
    expect(displayNameInput).toHaveValue("Unauthorized Edit");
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

    fireEvent.click(previewTab);
    expect(previewTab).toHaveAttribute("aria-selected", "true");
    const preview = screen.getByTestId("org-description-preview");
    expect(within(preview).getByRole("heading", { name: "About Us" })).toBeInTheDocument();
    expect(within(preview).getByText("Stravin").tagName).toBe("STRONG");
    expect(within(preview).getByRole("link", { name: "stravin.dev" })).toHaveAttribute(
      "href",
      "https://stravin.dev",
    );

    fireEvent.click(writeTab);
    expect(screen.getByLabelText("Description")).toHaveValue(markdown);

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
    expect(JSON.parse(String(patchCall?.[1]?.body)).description).toBe(markdown);

    fireEvent.change(screen.getByLabelText("Description"), { target: { value: "   " } });
    fireEvent.click(previewTab);
    expect(
      within(screen.getByTestId("org-description-preview")).getByText("Nothing to preview"),
    ).toBeInTheDocument();
  });

  it("persists Policies section via PATCH and hydrates on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="policies" />
      </AuthProvider>,
    );

    await screen.findByText("Organization Policies");
    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeDisabled();

    selectMenuOption("Default membership visibility", "Public");
    fireEvent.click(screen.getByLabelText("Allow public repositories inside this organization"));
    fireEvent.click(
      screen.getByLabelText("Require signed commits across organization repositories"),
    );
    expect(saveBtn).toBeEnabled();

    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Saved organization policies.");
    });
    expect(saveBtn).toBeDisabled();

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="policies" />
      </AuthProvider>,
    );

    expect(
      await screen.findByRole("button", { name: "Default membership visibility" }),
    ).toHaveTextContent("Public");
    expect(
      screen.getByLabelText("Allow public repositories inside this organization"),
    ).not.toBeChecked();
    expect(
      screen.getByLabelText("Require signed commits across organization repositories"),
    ).toBeChecked();
  });

  it("renders built-in Organization roles and persists Role Assignment Defaults on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="org-roles" />
      </AuthProvider>,
    );

    const rolesHeading = await screen.findByText("Predefined Organization Roles");
    const rolesPanel = rolesHeading.closest("section") ?? rolesHeading.parentElement!.parentElement!;
    for (const role of ["owner", "admin", "maintainer", "write", "read"]) {
      expect(within(rolesPanel).getByText(role)).toBeInTheDocument();
    }

    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeDisabled();

    selectMenuOption("Default role for new invitations", "write");
    fireEvent.click(
      screen.getByLabelText("Allow organization admins to create custom organization roles"),
    );
    fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved organization role settings.",
      );
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="org-roles" />
      </AuthProvider>,
    );

    expect(
      await screen.findByRole("button", { name: "Default role for new invitations" }),
    ).toHaveTextContent("write");
    expect(
      screen.getByLabelText("Allow organization admins to create custom organization roles"),
    ).not.toBeChecked();
  });

  it("persists Repository roles section via PATCH and hydrates on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="repo-roles" />
      </AuthProvider>,
    );

    await screen.findByText("Repository Roles & Base Permissions");
    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeDisabled();

    selectMenuOption("Base permissions for organization members", "Maintain");
    fireEvent.click(
      screen.getByLabelText("Allow custom repository roles to be assigned to teams"),
    );
    fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Saved repository role settings.");
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="repo-roles" />
      </AuthProvider>,
    );

    expect(
      await screen.findByRole("button", { name: "Base permissions for organization members" }),
    ).toHaveTextContent("Maintain");
    expect(
      screen.getByLabelText("Allow custom repository roles to be assigned to teams"),
    ).not.toBeChecked();
  });

  it("persists Member privileges checkboxes via PATCH and hydrates on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="member-privileges" />
      </AuthProvider>,
    );

    await screen.findByText("Member Privileges");
    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeDisabled();

    fireEvent.click(screen.getByLabelText("Members can create public repositories"));
    fireEvent.click(
      screen.getByLabelText(
        "Allow members with admin access to delete or transfer repositories",
      ),
    );
    fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Saved member privileges.");
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="member-privileges" />
      </AuthProvider>,
    );

    expect(
      await screen.findByLabelText("Members can create public repositories"),
    ).toBeChecked();
    expect(
      screen.getByLabelText(
        "Allow members with admin access to delete or transfer repositories",
      ),
    ).toBeChecked();
  });

  it("manages Members & invitations full CRUD (invite, role change, remove, revoke) and errors", async () => {
    const { client, fetchMock } = makeClient({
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
        {
          org_id: "org-1",
          principal_id: "usr-2",
          username: "bob",
          display_name: "Bob Smith",
          role: "read",
          visibility: "public",
          created_at: "2026-01-02T00:00:00Z",
        },
      ],
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="members" />
      </AuthProvider>,
    );

    expect(await screen.findByText("@alice")).toBeInTheDocument();
    expect(screen.getByText("@bob")).toBeInTheDocument();

    // Send invitation button disabled when email is blank
    const inviteBtn = screen.getByRole("button", { name: "Send invitation" });
    expect(inviteBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Email address"), {
      target: { value: "carol@stravin.dev" },
    });
    selectMenuOption("Role", "admin");
    expect(inviteBtn).toBeEnabled();
    fireEvent.click(inviteBtn);

    expect(await screen.findByText("carol@stravin.dev")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(
      "Sent invitation to carol@stravin.dev.",
    );

    // Revoke invitation
    fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() => {
      expect(screen.queryByText("carol@stravin.dev")).toBeNull();
      expect(screen.getByRole("status")).toHaveTextContent("Revoked organization invitation.");
    });

    // Update member role
    selectMenuOption("Role for bob", "maintainer");
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Updated @bob role to maintainer.",
      );
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/orgs/stravin-dev/members/bob",
      expect.objectContaining({ method: "PATCH" }),
    );

    // Remove member
    const bobRow = screen.getByText("@bob").closest("li")!;
    fireEvent.click(within(bobRow).getByRole("button", { name: "Remove" }));
    await waitFor(() => {
      expect(screen.queryByText("@bob")).toBeNull();
      expect(screen.getByRole("status")).toHaveTextContent("Removed @bob from stravin-dev.");
    });
  });

  it("renders empty states and surfaces mutation errors in Members & invitations", async () => {
    const { client } = makeClient({
      members: [],
      invitations: [],
      failMemberMutation: { status: 403, error: "forbidden: requires org admin" },
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="members" />
      </AuthProvider>,
    );

    expect(await screen.findByText("No organization members found.")).toBeInTheDocument();
    expect(screen.getByText("No pending invitations.")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Email address"), {
      target: { value: "blocked@stravin.dev" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Send invitation" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "forbidden: requires org admin",
    );
  });

  it("loads org-scoped Rulesets section and handles nested org paths", async () => {
    const { client, fetchMock } = makeClient({
      org: "acme/eng",
      id: "org-eng",
      rulesets: [
        {
          id: "rs-1",
          name: "Protect Main",
          scope_type: "org",
          scope_id: "org-eng",
          scope_path: "acme/eng",
          target_category: "branch",
          enforcement: "active",
          policy_version: 2,
          ref_selector: { include: ["refs/heads/main"], exclude: [] },
          rules: [],
          bypass_actors: [],
        },
      ],
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="acme/eng" initialSection="rulesets" />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("rulesets-manager")).toBeInTheDocument();
    expect(await screen.findByText("Protect Main")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/orgs/acme%2Feng",
      expect.any(Object),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/gate/orgs/org-eng/rulesets?include_inherited=true",
      expect.any(Object),
    );
  });

  it("persists Repository defaults via PATCH and hydrates on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="repository" />
      </AuthProvider>,
    );

    const branchInput = await screen.findByLabelText("Default branch name");
    fireEvent.change(branchInput, { target: { value: "trunk" } });
    selectMenuOption("Default repository visibility", "Internal");
    fireEvent.click(
      screen.getByLabelText("Automatically delete head branches after pull requests are merged"),
    );
    fireEvent.click(
      screen.getByLabelText("Require linear commit history by default on new repositories"),
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved repository default settings.",
      );
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="repository" />
      </AuthProvider>,
    );

    expect(await screen.findByDisplayValue("trunk")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Default repository visibility" }),
    ).toHaveTextContent("Internal");
    expect(
      screen.getByLabelText("Automatically delete head branches after pull requests are merged"),
    ).not.toBeChecked();
    expect(
      screen.getByLabelText("Require linear commit history by default on new repositories"),
    ).toBeChecked();
  });

  it("persists Actions policies via PATCH and hydrates on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="actions" />
      </AuthProvider>,
    );

    await screen.findByText("Actions & Runner Policies");
    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeDisabled();

    selectMenuOption("Workflow execution policy", "Allow local organization actions only");
    selectMenuOption("Default workflow token permissions", "Read and write permissions");
    fireEvent.change(screen.getByLabelText("Artifact and log retention (days)"), {
      target: { value: "90" },
    });
    fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved organization Actions settings.",
      );
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="actions" />
      </AuthProvider>,
    );

    expect(
      await screen.findByRole("button", { name: "Workflow execution policy" }),
    ).toHaveTextContent("Allow local organization actions only");
    expect(screen.getByLabelText("Artifact and log retention (days)")).toHaveValue(90);
  });

  it("manages Webhooks CRUD and DLQ replay, and surfaces DLQ 403 errors", async () => {
    const { client, fetchMock } = makeClient({
      webhookDLQ: [
        {
          id: "dlq-1",
          endpoint_id: "wh-existing",
          event_type: "push",
          failure_reason: "connection timed out",
          attempt_count: 5,
        },
      ],
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="webhooks" />
      </AuthProvider>,
    );

    await screen.findByText("Add Outbound Webhook");
    const dlqCall = fetchMock.mock.calls.find(
      ([u, i]) => String(u).startsWith("/api/v1/webhooks/dlq") && (i?.method ?? "GET") === "GET",
    );
    expect(dlqCall?.[0]).toBe("/api/v1/webhooks/dlq?repo_id=stravin-dev");
    fireEvent.change(screen.getByLabelText("Payload HTTPS URL"), {
      target: { value: "https://hooks.example.com/org" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add Webhook Endpoint" }));

    expect(await screen.findByTestId("webhook-secret-banner")).toHaveTextContent(
      "whsec_live_test_secret_123",
    );
    expect(screen.getByText("https://hooks.example.com/org")).toBeInTheDocument();

    // Replay DLQ entry
    fireEvent.click(screen.getByRole("button", { name: "Replay" }));
    await waitFor(() => {
      expect(screen.getByText(/Replayed DLQ entry dlq-1/)).toBeInTheDocument();
    });

    // Delete webhook endpoint
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.queryByText("https://hooks.example.com/org")).toBeNull();
    });
  });

  it("surfaces error when Webhooks DLQ returns 403 (#473)", async () => {
    const { client } = makeClient({
      failWebhookDLQ: { status: 403, error: "forbidden" },
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="webhooks" />
      </AuthProvider>,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("forbidden");
  });

  it("persists Packages policies via PATCH and hydrates on reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="packages" />
      </AuthProvider>,
    );

    await screen.findByText("Package Registry Policies");
    selectMenuOption("Default package visibility", "Public");
    fireEvent.click(
      screen.getByLabelText("Inherit access permissions from source repository"),
    );
    fireEvent.click(
      screen.getByLabelText("Allow publishing public container and package artifacts"),
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved organization package policies.",
      );
    });

    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="packages" />
      </AuthProvider>,
    );

    expect(
      await screen.findByRole("button", { name: "Default package visibility" }),
    ).toHaveTextContent("Public");
    expect(
      screen.getByLabelText("Inherit access permissions from source repository"),
    ).not.toBeChecked();
    expect(
      screen.getByLabelText("Allow publishing public container and package artifacts"),
    ).toBeChecked();
  });

  it("persists Authentication security policies and manages SSO providers + SCIM tokens", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="auth-security" />
      </AuthProvider>,
    );

    await screen.findByText("Authentication Requirements");
    fireEvent.click(
      screen.getByLabelText("Require two-factor authentication for all organization members"),
    );
    fireEvent.click(screen.getByLabelText("Enforce SSO or WebAuthn passkey authentication"));
    fireEvent.change(screen.getByLabelText("Session lifetime (hours)"), {
      target: { value: "48" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved authentication security settings.",
      );
    });

    // Configure Enterprise SSO provider (Google OIDC)
    fireEvent.change(screen.getByLabelText("Client ID"), {
      target: { value: "12345.apps.googleusercontent.com" },
    });
    fireEvent.change(screen.getByLabelText(/Google Workspace Hosted Domain/i), {
      target: { value: "stravin.dev" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save SSO Provider" }));

    expect(await screen.findByText("hd: stravin.dev")).toBeInTheDocument();

    // Generate & revoke SCIM 2.0 token
    fireEvent.click(screen.getByRole("button", { name: "Generate SCIM Token" }));
    expect(await screen.findByTestId("scim-secret-banner")).toHaveTextContent(
      "stravin_scim_abc_full_secret_token",
    );
    fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
    expect(await screen.findByText("Revoked")).toBeInTheDocument();

    // Remove SSO provider
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => {
      expect(screen.queryByText("hd: stravin.dev")).toBeNull();
    });

    // Reload hydrates auth_security policy and persisted SCIM tokens (#475)
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="auth-security" />
      </AuthProvider>,
    );

    expect(await screen.findByText("stravin_scim_abc…")).toBeInTheDocument();
    expect(screen.getByText("Revoked")).toBeInTheDocument();

    expect(
      await screen.findByLabelText(
        "Require two-factor authentication for all organization members",
      ),
    ).not.toBeChecked();
    expect(
      screen.getByLabelText("Enforce SSO or WebAuthn passkey authentication"),
    ).toBeChecked();
    expect(screen.getByLabelText("Session lifetime (hours)")).toHaveValue(48);
  });

  it("persists Secrets and variables access policy, adds/deletes secrets via secrets API, and hydrates on reload", async () => {
    const { client, fetchMock, savedOrgSecretValues } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="secrets" />
      </AuthProvider>,
    );

    await screen.findByText("Organization Secrets & Variables");
    const saveBtn = screen.getByRole("button", { name: "Save" });
    expect(saveBtn).toBeDisabled();

    selectMenuOption("Repository access policy", "All repositories");
    fireEvent.change(screen.getByLabelText("Secret name"), {
      target: { value: "deploy_token" },
    });
    fireEvent.change(screen.getByLabelText("Secret value"), {
      target: { value: "s3cr3t-value" },
    });
    fireEvent.click(saveBtn);

    expect(await screen.findByText("DEPLOY_TOKEN")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(
      "Saved secrets and variables settings.",
    );
    expect(saveBtn).toBeDisabled();
    expect(screen.getByLabelText("Secret name")).toHaveValue("");
    expect(screen.getByLabelText("Secret value")).toHaveValue("");

    // Verify secret value was sent to the dedicated encrypted secrets API, never JSONB
    expect(savedOrgSecretValues["DEPLOY_TOKEN"]).toBe("s3cr3t-value");
    const patchCalls = fetchMock.mock.calls.filter(
      ([u, init]) => String(u).includes("/api/v1/orgs/stravin-dev") && init?.method === "PATCH",
    );
    expect(patchCalls.length).toBeGreaterThan(0);
    for (const [, init] of patchCalls) {
      const bodyStr = String(init?.body ?? "");
      expect(bodyStr).not.toContain("s3cr3t-value");
      expect(bodyStr).not.toContain("DEPLOY_TOKEN");
    }

    // Reload hydrates access policy and configured secrets
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="secrets" />
      </AuthProvider>,
    );

    expect(
      await screen.findByRole("button", { name: "Repository access policy" }),
    ).toHaveTextContent("All repositories");
    expect(screen.getByText("DEPLOY_TOKEN")).toBeInTheDocument();

    // Delete configured secret
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.queryByText("DEPLOY_TOKEN")).toBeNull();
      expect(screen.getByRole("status")).toHaveTextContent("Deleted secret DEPLOY_TOKEN.");
    });
    expect(savedOrgSecretValues["DEPLOY_TOKEN"]).toBeUndefined();
  });

  it("rejects partial secret input in OrgSettingsPage with validation error and keeps form dirty (#469)", async () => {
    const { client, fetchMock } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="secrets" />
      </AuthProvider>,
    );

    await screen.findByText("Organization Secrets & Variables");
    const saveBtn = screen.getByRole("button", { name: "Save" });

    // Name without value -> validation error, form stays dirty, no PUT/PATCH sent
    fireEvent.change(screen.getByLabelText("Secret name"), {
      target: { value: "ONLY_NAME" },
    });
    fireEvent.click(saveBtn);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Secret value is required when adding a secret.",
    );
    expect(screen.queryByRole("status")).toBeNull();
    expect(screen.getByLabelText("Secret name")).toHaveValue("ONLY_NAME");
    expect(saveBtn).toBeEnabled();

    // Value without name -> validation error, form stays dirty
    fireEvent.change(screen.getByLabelText("Secret name"), { target: { value: "" } });
    fireEvent.change(screen.getByLabelText("Secret value"), {
      target: { value: "orphan-secret" },
    });
    fireEvent.click(saveBtn);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Secret name is required when adding a secret.",
    );
    expect(screen.queryByRole("status")).toBeNull();
    expect(screen.getByLabelText("Secret value")).toHaveValue("orphan-secret");
    expect(saveBtn).toBeEnabled();

    const secretPutCalls = fetchMock.mock.calls.filter(
      ([u, init]) => String(u).includes("/api/v1/run/orgs/") && init?.method === "PUT",
    );
    expect(secretPutCalls).toHaveLength(0);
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

  it("supports Danger Zone delete organization confirmation, surfaces 403 error, and navigates on success (#470)", async () => {
    const { client: forbiddenClient } = makeClient({
      failDeleteOrg: { status: 403, error: "Forbidden: only organization owners can delete" },
    });
    const onNavigateFail = vi.fn();
    const { unmount } = render(
      <AuthProvider client={forbiddenClient} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" onNavigate={onNavigateFail} />
      </AuthProvider>,
    );

    const deleteBtn = await screen.findByRole("button", { name: "Delete this organization" });
    expect(deleteBtn).toBeDisabled();

    const confirmInput = screen.getByLabelText("Confirm organization deletion");
    fireEvent.change(confirmInput, { target: { value: "wrong-org" } });
    expect(deleteBtn).toBeDisabled();

    fireEvent.change(confirmInput, { target: { value: "stravin-dev" } });
    expect(deleteBtn).toBeEnabled();

    fireEvent.click(deleteBtn);
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent(
        "Forbidden: only organization owners can delete",
      );
    });
    expect(onNavigateFail).not.toHaveBeenCalled();

    unmount();

    // Personal org hides Danger Zone delete
    const { client: personalClient } = makeClient({ is_personal: true });
    const { unmount: unmountPersonal } = render(
      <AuthProvider client={personalClient} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" />
      </AuthProvider>,
    );
    await screen.findByLabelText("Organization display name");
    expect(screen.queryByRole("button", { name: "Delete this organization" })).toBeNull();
    unmountPersonal();

    // Success delete flow
    const { client, fetchMock } = makeClient();
    const onNavigate = vi.fn();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" onNavigate={onNavigate} />
      </AuthProvider>,
    );

    fireEvent.change(await screen.findByLabelText("Confirm organization deletion"), {
      target: { value: "stravin-dev" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Delete this organization" }));

    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/");
    });
    const deleteCall = fetchMock.mock.calls.find(
      ([url, init]) => String(url) === "/api/v1/orgs/stravin-dev" && init?.method === "DELETE",
    );
    expect(deleteCall).toBeDefined();
    expect(JSON.parse(String(deleteCall?.[1]?.body))).toEqual({
      confirm_org_slug: "stravin-dev",
    });
  });

  it("resets org-scoped settings and secrets on org switch and ignores stale async responses (#476)", async () => {
    const deferred: { resolveSlowOrgA: ((res: Response) => void) | null } = {
      resolveSlowOrgA: null,
    };
    let orgARequestCount = 0;

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();

      if (url === "/api/v1/orgs/org-a" && method === "GET") {
        orgARequestCount += 1;
        const payload = {
          id: "org-a-id",
          tenant_id: "default",
          slug: "org-a",
          full_path: "org-a",
          display_name: "Org Alpha",
          description: "Alpha description",
          verified_domain: "",
          domain_verified: false,
          location: "",
          website_url: "",
          avatar_url: "",
          pinned_repo_ids: [],
          member_count: 1,
          team_count: 0,
          settings: {
            policies: {
              defaultMemberVisibility: "public",
              allowPublicRepos: false,
              requireCommitSigning: true,
            },
            repo_defaults: {
              defaultBranch: "trunk",
              defaultVisibility: "internal",
              autoDeleteHeadBranches: false,
              requireLinearHistory: true,
            },
            secrets: {
              accessPolicy: "all",
              items: [{ name: "TOKEN_A", updatedAt: "2026-12-01T00:00:00Z" }],
            },
          },
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-11-01T00:00:00Z",
        };
        if (orgARequestCount === 2) {
          return new Promise<Response>((resolve) => {
            deferred.resolveSlowOrgA = resolve;
          });
        }
        return jsonResponse(payload);
      }

      if (url === "/api/v1/orgs/org-b" && method === "GET") {
        return jsonResponse({
          id: "org-b-id",
          tenant_id: "default",
          slug: "org-b",
          full_path: "org-b",
          display_name: "Org Beta",
          description: "",
          verified_domain: "",
          domain_verified: false,
          location: "",
          website_url: "",
          avatar_url: "",
          pinned_repo_ids: [],
          member_count: 0,
          team_count: 0,
          settings: {},
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-11-01T00:00:00Z",
        });
      }

      if (url.endsWith("/members")) return jsonResponse({ members: [] });
      if (url.endsWith("/invitations")) return jsonResponse({ invitations: [] });
      return jsonResponse({});
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl: fetchMock });
    const { rerender } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="org-a" initialSection="policies" />
      </AuthProvider>,
    );

    const allowPublicCheckbox = await screen.findByLabelText(
      "Allow public repositories inside this organization",
    );
    await waitFor(() => {
      expect(allowPublicCheckbox).not.toBeChecked();
    });

    // Switch to org-b whose settings is {}
    rerender(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="org-b" initialSection="policies" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByLabelText("Allow public repositories inside this organization"),
      ).toBeChecked();
    });
    expect(
      screen.getByLabelText("Require signed commits across organization repositories"),
    ).not.toBeChecked();

    // Check Secrets section has no leaked TOKEN_A
    const nav = screen.getByRole("navigation", { name: "Organization settings navigation" });
    fireEvent.click(within(nav).getByRole("button", { name: "Secrets and variables" }));
    expect(screen.queryByText("TOKEN_A")).toBeNull();
    expect(screen.queryByText(/Configured Secrets/)).toBeNull();
    expect(
      screen.getByRole("button", { name: "Repository access policy" }),
    ).toHaveTextContent("Private repositories only");

    // Race test: switch to org-a (slow, deferred), then immediately back to org-b (fast)
    rerender(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="org-a" initialSection="policies" />
      </AuthProvider>,
    );
    rerender(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="org-b" initialSection="policies" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.queryByText("Loading organization settings…")).toBeNull();
    });

    // Now resolve the stale org-a response; it must be ignored
    deferred.resolveSlowOrgA?.(
      jsonResponse({
        id: "org-a-id",
        tenant_id: "default",
        slug: "org-a",
        full_path: "org-a",
        display_name: "Org Alpha",
        settings: {
          secrets: {
            accessPolicy: "all",
            items: [{ name: "TOKEN_A", updatedAt: "2026-12-01T00:00:00Z" }],
          },
        },
      }),
    );

    await waitFor(() => {
      expect(screen.queryByText("TOKEN_A")).toBeNull();
    });
  });

  it("surfaces listOrgMembers and listOrgInvitations 403/500 errors via AlertBanner (#476)", async () => {
    const { client } = makeClient({
      failMembers: { status: 500, error: "Internal error loading members" },
      failInvitations: { status: 403, error: "Forbidden: admin role required for invitations" },
    });

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <OrgSettingsPage org="stravin-dev" initialSection="members" />
      </AuthProvider>,
    );

    await waitFor(() => {
      const alerts = screen.getAllByRole("alert");
      expect(alerts.some((a) => a.textContent?.includes("Internal error loading members"))).toBe(
        true,
      );
      expect(
        alerts.some((a) =>
          a.textContent?.includes("Forbidden: admin role required for invitations"),
        ),
      ).toBe(true);
    });
    expect(screen.queryByText("No organization members found.")).toBeNull();
    expect(screen.queryByText("No pending invitations.")).toBeNull();
  });
});
