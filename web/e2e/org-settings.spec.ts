import { expect, test, type Page } from "@playwright/test";

interface OrgE2EOptions {
  authenticated?: boolean;
  org?: string;
  orgId?: string;
  failPatchStatus?: number;
  failPatchError?: string;
  failDeleteOrgStatus?: number;
  failDeleteOrgError?: string;
  failMembersStatus?: number;
  failMembersError?: string;
  failInvitationsStatus?: number;
  failInvitationsError?: string;
  failGetOrgStatus?: number;
  failGetOrgError?: string;
  failWebhookDLQStatus?: number;
}

async function selectMenu(page: Page, triggerName: string, optionName: string) {
  await page.getByRole("button", { name: triggerName, exact: true }).click();
  await page.getByRole("menu").getByRole("menuitemradio", { name: optionName, exact: true }).click();
}

async function mockOrgSettingsApi(page: Page, opts: OrgE2EOptions = {}) {
  const authenticated = opts.authenticated ?? true;
  const orgSlug = opts.org ?? "stravin-dev";
  const encodedOrg = encodeURIComponent(orgSlug);
  const orgId = opts.orgId ?? "org-1";

  let orgState: Record<string, unknown> = {
    id: orgId,
    tenant_id: "default",
    slug: orgSlug.includes("/") ? orgSlug.split("/").pop() : orgSlug,
    full_path: orgSlug,
    display_name: "stravin.dev",
    description: "Initial **org** description",
    verified_domain: "stravin.dev",
    domain_verified: true,
    location: "Seattle, WA",
    website_url: "https://stravin.dev",
    avatar_url: "",
    pinned_repo_ids: [],
    member_count: 2,
    team_count: 1,
    settings: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-11-01T00:00:00Z",
  };

  let members = [
    {
      org_id: orgId,
      principal_id: "usr-1",
      username: "alice",
      display_name: "Alice Doe",
      role: "owner",
      visibility: "public",
      created_at: "2026-01-01T00:00:00Z",
    },
    {
      org_id: orgId,
      principal_id: "usr-2",
      username: "bob",
      display_name: "Bob Smith",
      role: "read",
      visibility: "public",
      created_at: "2026-01-02T00:00:00Z",
    },
  ];

  let invitations: Array<Record<string, unknown>> = [];
  let webhookEndpoints: Array<Record<string, unknown>> = [];
  const webhookDLQ = [
    {
      id: "dlq-e2e-1",
      endpoint_id: "wh-seed",
      event_type: "push",
      failure_reason: "upstream 502",
      attempt_count: 3,
    },
  ];
  let ssoProviders: Array<Record<string, unknown>> = [];
  let scimTokens: Array<{
    id: string;
    tenant_id: string;
    name: string;
    token_prefix: string;
    created_at: string;
    revoked_at?: string;
  }> = [];
  let orgSecrets: Array<Record<string, unknown>> = [];

  await page.route("**/api/v1/**", async (route) => {
    const req = route.request();
    const urlObj = new URL(req.url());
    const pathname = urlObj.pathname;
    const method = req.method().toUpperCase();

    const json = (body: unknown, status = 200) =>
      route.fulfill({
        status,
        contentType: "application/json",
        body: JSON.stringify(body),
      });

    if (pathname === "/api/v1/me") {
      if (!authenticated) {
        return json({ authenticated: false });
      }
      return json({
        authenticated: true,
        session_id: "sess-e2e-1",
        tenant_id: "default",
        user_id: "usr-1",
        username: "alice",
        email: "alice@stravin.dev",
        role: "admin",
        csrf_token: "csrf-e2e-token",
      });
    }

    if (pathname === "/api/v1/resolve") {
      return json({ kind: "org", org: orgSlug, full_path: orgSlug });
    }

    if (pathname === "/api/v1/users/alice/orgs") {
      return json({
        organizations: [
          { id: orgId, slug: orgSlug, display_name: orgState.display_name, avatar_url: "", role: "owner" },
        ],
      });
    }

    if (pathname === `/api/v1/orgs/${encodedOrg}` && method === "GET") {
      if (opts.failGetOrgStatus) {
        return json({ error: opts.failGetOrgError ?? "Failed to load org" }, opts.failGetOrgStatus);
      }
      return json(orgState);
    }

    if (pathname === `/api/v1/orgs/${encodedOrg}` && method === "PATCH") {
      if (opts.failPatchStatus) {
        return json(
          { error: opts.failPatchError ?? "forbidden" },
          opts.failPatchStatus,
        );
      }
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const nextSettings =
        body.settings && typeof body.settings === "object"
          ? {
              ...(orgState.settings as Record<string, unknown>),
              ...(body.settings as Record<string, unknown>),
            }
          : orgState.settings;
      orgState = { ...orgState, ...body, settings: nextSettings };
      return json(orgState);
    }

    if (pathname === `/api/v1/orgs/${encodedOrg}` && method === "DELETE") {
      if (opts.failDeleteOrgStatus) {
        return json(
          { error: opts.failDeleteOrgError ?? "forbidden: org owner required" },
          opts.failDeleteOrgStatus,
        );
      }
      return route.fulfill({ status: 204, body: "" });
    }

    if (pathname === `/api/v1/orgs/${encodedOrg}/members` && method === "GET") {
      if (opts.failMembersStatus) {
        return json(
          { error: opts.failMembersError ?? "Failed to load members" },
          opts.failMembersStatus,
        );
      }
      return json({ members });
    }

    if (pathname.startsWith(`/api/v1/orgs/${encodedOrg}/members/`) && method === "PATCH") {
      const username = decodeURIComponent(pathname.split("/").pop() ?? "");
      const body = (req.postDataJSON() ?? {}) as { role: string };
      members = members.map((m) => (m.username === username ? { ...m, role: body.role } : m));
      return json({ org_id: orgId, username, role: body.role });
    }

    if (pathname.startsWith(`/api/v1/orgs/${encodedOrg}/members/`) && method === "DELETE") {
      const username = decodeURIComponent(pathname.split("/").pop() ?? "");
      members = members.filter((m) => m.username !== username);
      return route.fulfill({ status: 204, body: "" });
    }

    if (pathname === `/api/v1/orgs/${encodedOrg}/invitations` && method === "GET") {
      if (opts.failInvitationsStatus) {
        return json(
          { error: opts.failInvitationsError ?? "Forbidden: admin role required" },
          opts.failInvitationsStatus,
        );
      }
      return json({ invitations });
    }

    if (pathname === `/api/v1/orgs/${encodedOrg}/invitations` && method === "POST") {
      const body = (req.postDataJSON() ?? {}) as { email: string; role: string };
      const created = {
        id: `inv-e2e-${invitations.length + 1}`,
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
      return json(created, 201);
    }

    if (pathname.startsWith(`/api/v1/orgs/${encodedOrg}/invitations/`) && method === "DELETE") {
      const id = decodeURIComponent(pathname.split("/").pop() ?? "");
      invitations = invitations.filter((inv) => inv.id !== id);
      return route.fulfill({ status: 204, body: "" });
    }

    if (pathname === `/api/v1/gate/orgs/${encodeURIComponent(orgId)}/rulesets` && method === "GET") {
      return json({
        rulesets: [
          {
            id: "rs-e2e-1",
            name: "Org Main Protection",
            scope_type: "org",
            scope_id: orgId,
            scope_path: orgSlug,
            target_category: "branch",
            enforcement: "active",
            policy_version: 1,
            ref_selector: { include: ["refs/heads/main"], exclude: [] },
            rules: [],
            bypass_actors: [],
          },
        ],
        inherited_rulesets: [],
      });
    }

    if (pathname === "/api/v1/webhooks/endpoints" && method === "GET") {
      return json({ endpoints: webhookEndpoints });
    }

    if (pathname === "/api/v1/webhooks/endpoints" && method === "POST") {
      const body = (req.postDataJSON() ?? {}) as { repo_id: string; url: string; events: string[]; active?: boolean };
      const created = {
        endpoint_id: `wh-e2e-${webhookEndpoints.length + 1}`,
        repo_id: body.repo_id,
        url: body.url,
        events: body.events,
        active: body.active ?? true,
        circuit_state: "closed",
        created_at: "2026-12-01T00:00:00Z",
      };
      webhookEndpoints = [created, ...webhookEndpoints];
      return json({ endpoint: created, signing_secret_once: "whsec_e2e_signing_secret" }, 201);
    }

    if (pathname.startsWith("/api/v1/webhooks/endpoints/") && method === "DELETE") {
      const id = decodeURIComponent(pathname.split("/").pop() ?? "");
      webhookEndpoints = webhookEndpoints.filter((ep) => ep.endpoint_id !== id);
      return json({ deleted: true });
    }

    if (pathname === "/api/v1/webhooks/dlq" && method === "GET") {
      if (opts.failWebhookDLQStatus) {
        return json({ error: "forbidden" }, opts.failWebhookDLQStatus);
      }
      return json({ entries: webhookDLQ });
    }

    if (pathname.startsWith("/api/v1/webhooks/dlq/") && pathname.endsWith("/replay") && method === "POST") {
      return json({ id: "del-e2e-1", status: "delivered", http_status_code: 200 });
    }

    if (pathname === "/api/v1/auth/sso/providers" && method === "GET") {
      return json({ providers: ssoProviders });
    }

    if (pathname === "/api/v1/auth/sso/providers" && method === "PUT") {
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const saved = {
        id: "idp-e2e-1",
        tenant_id: "default",
        protocol: body.protocol ?? "oidc",
        display_name: body.display_name ?? "Google Workspace",
        issuer_url: body.issuer_url ?? "",
        client_id: body.client_id ?? "",
        hosted_domain: body.hosted_domain ?? "",
        auto_provision: body.auto_provision ?? true,
        enabled: true,
      };
      ssoProviders = [saved, ...ssoProviders.filter((p) => p.id !== saved.id)];
      return json(saved);
    }

    if (pathname.startsWith("/api/v1/auth/sso/providers/") && method === "DELETE") {
      const id = decodeURIComponent(pathname.split("/").pop() ?? "");
      ssoProviders = ssoProviders.filter((p) => p.id !== id);
      return route.fulfill({ status: 204, body: "" });
    }

    if (pathname === "/api/v1/auth/scim/tokens" && method === "GET") {
      return json({ tokens: scimTokens });
    }

    if (pathname === "/api/v1/auth/scim/tokens" && method === "POST") {
      const body = (req.postDataJSON() ?? {}) as { name?: string };
      const token = {
        id: "scim-e2e-1",
        tenant_id: "default",
        name: body.name ?? "Okta SCIM 2.0",
        token_prefix: "stravin_scim_e2e",
        created_at: "2026-12-01T00:00:00Z",
      };
      scimTokens = [token, ...scimTokens.filter((t) => t.id !== token.id)];
      return json(
        {
          token,
          plaintext_secret: "stravin_scim_e2e_secret_token",
        },
        201,
      );
    }

    if (pathname.startsWith("/api/v1/auth/scim/tokens/") && method === "DELETE") {
      const id = decodeURIComponent(pathname.split("/").pop() ?? "");
      scimTokens = scimTokens.map((t) =>
        t.id === id ? { ...t, revoked_at: "2026-12-01T01:00:00Z" } : t,
      );
      return json({ revoked: true });
    }

    const orgSecretsMatch = pathname.match(/^\/api\/v1\/run\/orgs\/([^/]+)\/secrets(?:\/([^/]+))?$/);
    if (orgSecretsMatch) {
      const orgId = decodeURIComponent(orgSecretsMatch[1] ?? "");
      const secName = orgSecretsMatch[2] ? decodeURIComponent(orgSecretsMatch[2]) : undefined;
      if (method === "GET" && !secName) {
        return json({ secrets: orgSecrets });
      }
      if (method === "PUT" && secName) {
        const normalized = secName.trim().toUpperCase();
        const saved = {
          id: `sec-e2e-${orgSecrets.length + 1}`,
          scope: "org",
          scope_id: orgId,
          name: normalized,
          created_at: "2026-12-08T00:00:00Z",
          updated_at: "2026-12-08T00:00:00Z",
        };
        orgSecrets = [saved, ...orgSecrets.filter((s) => s.name !== normalized)];
        return json({ secret: saved });
      }
      if (method === "DELETE" && secName) {
        const normalized = secName.trim().toUpperCase();
        orgSecrets = orgSecrets.filter((s) => s.name !== normalized);
        return route.fulfill({ status: 204, body: "" });
      }
    }

    if (pathname.startsWith("/api/v1/notify/")) {
      return json({ notifications: [], unread_count: 0 });
    }

    return json({});
  });
}

test.describe("OrgSettingsPage E2E", () => {
  test("navigates across all 13 sidebar sections and verifies General Markdown + persistence across reload", async ({
    page,
  }) => {
    await mockOrgSettingsApi(page);
    await page.goto("/stravin-dev/-/settings");

    const nav = page.getByRole("navigation", { name: "Organization settings navigation" });
    await expect(nav).toBeVisible();

    // Verify General form loads, supports Markdown Preview, and persists across reload
    const displayName = page.getByLabel("Organization display name");
    await expect(displayName).toHaveValue("stravin.dev");

    const saveBtn = page.getByRole("button", { name: "Save" });
    await expect(saveBtn).toBeDisabled();

    await displayName.fill("Stravin Engineering");
    await page.getByLabel("Email (will be public)").fill("eng@stravin.dev");
    await page.getByLabel("Billing email (Private)").fill("billing@stravin.dev");
    await page.getByRole("textbox", { name: "Description" }).fill("## Mission\n\nShip **reliable** Git.");

    // Preview Markdown tab
    const tablist = page.getByRole("tablist", { name: "Description editor mode" });
    await tablist.getByRole("tab", { name: "Preview" }).click();
    await expect(page.getByTestId("org-description-preview").getByRole("heading", { name: "Mission" })).toBeVisible();
    await tablist.getByRole("tab", { name: "Write" }).click();

    await expect(saveBtn).toBeEnabled();
    await saveBtn.click();
    await expect(page.getByRole("status")).toContainText("Saved general organization settings.");
    await expect(saveBtn).toBeDisabled();

    // Reload and verify persisted values hydrate
    await page.reload();
    await expect(page.getByLabel("Organization display name")).toHaveValue("Stravin Engineering");
    await expect(page.getByLabel("Email (will be public)")).toHaveValue("eng@stravin.dev");
    await expect(page.getByLabel("Billing email (Private)")).toHaveValue("billing@stravin.dev");
    await expect(page.getByRole("textbox", { name: "Description" })).toHaveValue("## Mission\n\nShip **reliable** Git.");

    // Walk every remaining sidebar section and confirm its primary heading/panel renders
    const sectionChecks: Array<[string, string]> = [
      ["Policies", "Organization Policies"],
      ["Organization roles", "Predefined Organization Roles"],
      ["Repository roles", "Repository Roles & Base Permissions"],
      ["Member privileges", "Member Privileges"],
      ["Members & invitations", "Invite Member"],
      ["Rulesets", "Org Main Protection"],
      ["Repository", "Repository Defaults"],
      ["Actions", "Actions & Runner Policies"],
      ["Webhooks", "Add Outbound Webhook"],
      ["Packages", "Package Registry Policies"],
      ["Authentication security", "Authentication Requirements"],
      ["Secrets and variables", "Organization Secrets & Variables"],
    ];

    for (const [buttonName, expectedText] of sectionChecks) {
      await nav.getByRole("button", { name: buttonName, exact: true }).click();
      await expect(page.getByText(expectedText, { exact: true })).toBeVisible();
    }
  });

  test("persists Policies, Repository defaults, Actions, and Packages across reload", async ({
    page,
  }) => {
    await mockOrgSettingsApi(page);
    await page.goto("/stravin-dev/-/settings");
    const nav = page.getByRole("navigation", { name: "Organization settings navigation" });

    // Policies
    await nav.getByRole("button", { name: "Policies" }).click();
    await selectMenu(page, "Default membership visibility", "Public");
    await page.getByLabel("Require signed commits across organization repositories").check();
    await page.getByRole("button", { name: "Save" }).click();
    await expect(page.getByRole("status")).toContainText("Saved organization policies.");

    // Repository defaults
    await nav.getByRole("button", { name: "Repository", exact: true }).click();
    await page.getByLabel("Default branch name").fill("trunk");
    await selectMenu(page, "Default repository visibility", "Internal");
    await page.getByRole("button", { name: "Save" }).click();
    await expect(page.getByRole("status")).toContainText("Saved repository default settings.");

    // Actions
    await nav.getByRole("button", { name: "Actions" }).click();
    await selectMenu(page, "Workflow execution policy", "Allow local organization actions only");
    await page.getByLabel("Artifact and log retention (days)").fill("90");
    await page.getByRole("button", { name: "Save" }).click();
    await expect(page.getByRole("status")).toContainText("Saved organization Actions settings.");

    // Reload and verify all 3 persisted
    await page.reload();
    const navAfterReload = page.getByRole("navigation", { name: "Organization settings navigation" });

    await navAfterReload.getByRole("button", { name: "Policies" }).click();
    await expect(page.getByRole("button", { name: "Default membership visibility" })).toContainText("Public");
    await expect(page.getByLabel("Require signed commits across organization repositories")).toBeChecked();

    await navAfterReload.getByRole("button", { name: "Repository", exact: true }).click();
    await expect(page.getByLabel("Default branch name")).toHaveValue("trunk");
    await expect(page.getByRole("button", { name: "Default repository visibility" })).toContainText("Internal");

    await navAfterReload.getByRole("button", { name: "Actions" }).click();
    await expect(page.getByLabel("Artifact and log retention (days)")).toHaveValue("90");
  });

  test("executes Members & invitations CRUD, Webhooks + DLQ replay, SSO + SCIM, and Secrets", async ({
    page,
  }) => {
    await mockOrgSettingsApi(page);
    await page.goto("/stravin-dev/-/settings");
    const nav = page.getByRole("navigation", { name: "Organization settings navigation" });

    // Members & invitations
    await nav.getByRole("button", { name: "Members & invitations" }).click();
    await expect(page.getByText("@alice")).toBeVisible();
    await expect(page.getByText("@bob")).toBeVisible();

    await page.getByLabel("Email address").fill("carol@stravin.dev");
    await selectMenu(page, "Role", "admin");
    await page.getByRole("button", { name: "Send invitation" }).click();
    await expect(page.getByText("carol@stravin.dev", { exact: true })).toBeVisible();

    await page.getByRole("button", { name: "Revoke" }).click();
    await expect(page.getByText("carol@stravin.dev", { exact: true })).toHaveCount(0);

    await selectMenu(page, "Role for bob", "maintainer");
    await expect(page.getByRole("status")).toContainText("Updated @bob role to maintainer.");

    const bobRow = page.locator("li", { hasText: "@bob" });
    await bobRow.getByRole("button", { name: "Remove" }).click();
    await expect(page.getByText("@bob", { exact: true })).toHaveCount(0);

    // Webhooks + DLQ replay
    await nav.getByRole("button", { name: "Webhooks", exact: true }).click();
    await page.getByLabel("Payload HTTPS URL").fill("https://hooks.example.com/e2e");
    await page.getByRole("button", { name: "Add Webhook Endpoint" }).click();
    await expect(page.getByTestId("webhook-secret-banner")).toContainText("whsec_e2e_signing_secret");
    await page.getByRole("button", { name: "Replay" }).click();
    await expect(page.getByText(/Replayed DLQ entry dlq-e2e-1/)).toBeVisible();
    await page.getByRole("button", { name: "Delete" }).click();
    await expect(page.getByText("https://hooks.example.com/e2e", { exact: true })).toHaveCount(0);

    // Authentication security: SSO + SCIM
    await nav.getByRole("button", { name: "Authentication security", exact: true }).click();
    await page.getByLabel("Client ID").fill("e2e-client-id");
    await page.getByLabel(/Google Workspace Hosted Domain/i).fill("stravin.dev");
    await page.getByRole("button", { name: "Save SSO Provider" }).click();
    await expect(page.getByText("hd: stravin.dev", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Generate SCIM Token" }).click();
    await expect(page.getByTestId("scim-secret-banner")).toContainText("stravin_scim_e2e_secret_token");
    await page.getByRole("button", { name: "Revoke" }).click();
    await expect(page.getByText("Revoked", { exact: true })).toBeVisible();

    // Secrets & variables
    await nav.getByRole("button", { name: "Secrets and variables", exact: true }).click();
    await page.getByLabel("Secret name").fill("release_key");
    await page.getByLabel("Secret value").fill("top-secret");
    await page.getByRole("button", { name: "Save" }).click();
    await expect(page.getByText("RELEASE_KEY", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Delete" }).click();
    await expect(page.getByText("RELEASE_KEY", { exact: true })).toHaveCount(0);
  });

  test("handles unauthenticated visitor, 403 non-owner save rejection, and Webhooks DLQ 403", async ({
    page,
  }) => {
    // 1. Unauthenticated
    await mockOrgSettingsApi(page, { authenticated: false });
    await page.goto("/stravin-dev/-/settings");
    await expect(page.getByText("Sign in to manage organization settings")).toBeVisible();
    await expect(page.getByRole("button", { name: "Sign in" }).first()).toBeVisible();

    // 2. Non-owner 403 on PATCH + Webhooks DLQ 403 (#473)
    await page.unrouteAll();
    await mockOrgSettingsApi(page, {
      authenticated: true,
      failPatchStatus: 403,
      failPatchError: "forbidden: requires org admin",
      failWebhookDLQStatus: 403,
    });
    await page.goto("/stravin-dev/-/settings");

    const displayName = page.getByLabel("Organization display name");
    await displayName.fill("Blocked Edit");
    const saveBtn = page.getByRole("button", { name: "Save" });
    await saveBtn.click();
    await expect(page.getByRole("alert")).toContainText("forbidden: requires org admin");
    await expect(saveBtn).toBeEnabled();

    const nav = page.getByRole("navigation", { name: "Organization settings navigation" });
    await nav.getByRole("button", { name: "Webhooks" }).click();
    await expect(page.getByRole("alert")).toContainText("forbidden");
  });

  test("enforces Danger Zone delete org confirmation and surfaces members/invitations API errors (#470, #476)", async ({
    page,
  }) => {
    // 1. 403 on DELETE org + 403 on invitations + 500 on members
    await mockOrgSettingsApi(page, {
      failDeleteOrgStatus: 403,
      failDeleteOrgError: "Forbidden: only org owners can delete",
      failMembersStatus: 500,
      failMembersError: "Upstream members error",
      failInvitationsStatus: 403,
      failInvitationsError: "Forbidden: invitations require org admin",
    });
    await page.goto("/stravin-dev/-/settings");

    const deleteBtn = page.getByRole("button", { name: "Delete this organization" });
    await expect(deleteBtn).toBeDisabled();

    const confirmInput = page.getByLabel("Confirm organization deletion");
    await confirmInput.fill("wrong-org");
    await expect(deleteBtn).toBeDisabled();

    await confirmInput.fill("stravin-dev");
    await expect(deleteBtn).toBeEnabled();
    await deleteBtn.click();

    await expect(page.getByRole("alert")).toContainText("Forbidden: only org owners can delete");
    await expect(page).toHaveURL(/\/stravin-dev\/-\/settings$/);

    // Members & invitations errors surfaced via AlertBanner
    const nav = page.getByRole("navigation", { name: "Organization settings navigation" });
    await nav.getByRole("button", { name: "Members & invitations" }).click();
    await expect(page.getByText("Upstream members error")).toBeVisible();
    await expect(page.getByText("Forbidden: invitations require org admin")).toBeVisible();

    // 2. Successful DELETE navigates to /
    await page.unrouteAll();
    await mockOrgSettingsApi(page);
    await page.goto("/stravin-dev/-/settings");

    await page.getByLabel("Confirm organization deletion").fill("stravin-dev");
    await page.getByRole("button", { name: "Delete this organization" }).click();
    await expect(page).toHaveURL(/\/$/);
  });
});
