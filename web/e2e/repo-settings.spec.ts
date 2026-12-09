import { expect, test, type Page } from "@playwright/test";

const ORG = "acme";
const REPO = "platform";
const REPO_ID = `${ORG}/${REPO}`;
const SETTINGS_URL = `/${ORG}/${REPO}/-/settings`;

interface MockRepoSettingsOptions {
  authenticated?: boolean;
  overviewStatus?: number;
  overviewError?: string;
  patchStatus?: number;
  patchError?: string;
  deleteRepoStatus?: number;
  deleteRepoError?: string;
}

async function mockRepoSettingsApi(page: Page, opts: MockRepoSettingsOptions = {}) {
  const authenticated = opts.authenticated ?? true;

  let repoState: Record<string, unknown> = {
    id: "repo-e2e-1",
    tenant_id: "acme",
    owner_type: "org",
    owner_slug: ORG,
    name: REPO,
    full_name: REPO_ID,
    description: "Stravin core platform",
    topics: [],
    license_spdx: "Apache-2.0",
    homepage_url: "",
    visibility: "private",
    default_branch: "main",
    languages: {},
    settings: {},
    release_count: 0,
    star_count: 0,
    watch_count: 0,
    open_pr_count: 0,
    ci_status: "passing",
    updated_at: "2026-12-06T10:00:00Z",
    created_at: "2026-11-01T00:00:00Z",
  };

  let webhookEndpoints: Array<Record<string, unknown>> = [];
  let deployKeysState: Array<Record<string, unknown>> = [];
  let collaboratorsState: Array<Record<string, unknown>> = [];
  let repoSecrets: Array<Record<string, unknown>> = [];
  const webhookDLQ = [
    {
      id: "dlq-e2e-1",
      tenant_id: "acme",
      endpoint_id: "wh-e2e-1",
      delivery_id: "del-e2e-1",
      event_id: "evt-e2e-1",
      event_type: "push",
      failure_reason: "502 Bad Gateway",
      attempt_count: 3,
      dead_lettered_at: "2026-12-06T09:00:00Z",
    },
  ];

  const deletedRepos: string[] = [];

  await page.route("**/api/v1/**", async (route) => {
    const req = route.request();
    const url = req.url();
    const method = req.method().toUpperCase();

    const json = (body: unknown, status = 200) =>
      route.fulfill({
        status,
        contentType: "application/json",
        body: JSON.stringify(body),
      });

    if (url.endsWith("/api/v1/me")) {
      if (!authenticated) {
        return json({ authenticated: false });
      }
      return json({
        authenticated: true,
        session_id: "sess-e2e-1",
        tenant_id: "acme",
        user_id: "usr-admin",
        username: "alice",
        email: "alice@acme.dev",
        role: "admin",
        csrf_token: "csrf-e2e-token",
      });
    }

    if (url.includes("/api/v1/resolve")) {
      return json({ kind: "repo", org: ORG, repo: String(repoState.name) });
    }

    if (url.includes("/overview") && method === "GET") {
      if (opts.overviewStatus && opts.overviewStatus >= 400) {
        return json(
          { error: opts.overviewError ?? "Forbidden" },
          opts.overviewStatus,
        );
      }
      return json({
        repository: repoState,
        ref: String(repoState.default_branch ?? "main"),
        default_branch: String(repoState.default_branch ?? "main"),
        branch_count: 2,
        tag_count: 1,
        refs: [
          { name: "refs/heads/main", kind: "branch", oid: "aaa111" },
          { name: "refs/heads/develop", kind: "branch", oid: "bbb222" },
        ],
        total_commits: 12,
        entries: [],
        languages: [],
        readme: { present: false },
      });
    }

    if (url.includes(`/api/v1/orgs/${ORG}/members`) && method === "GET") {
      return json({
        members: [{ user_id: "u-2", username: "bob", role: "member" }],
      });
    }

    if (url.includes(`/api/v1/orgs/${ORG}/teams`) && method === "GET") {
      return json({
        teams: [{ id: "t-1", slug: "platform-eng", name: "Platform Engineering" }],
      });
    }

    if (url.includes("/deploy-keys") && method === "GET") {
      return json({ deploy_keys: deployKeysState });
    }

    if (url.includes("/deploy-keys") && method === "POST") {
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const keyMaterial = String(body.public_key_material ?? "").trim();
      if (!keyMaterial.startsWith("ssh-ed25519 ") && !keyMaterial.startsWith("ssh-rsa ")) {
        return json({ error: "auth: invalid input: parse ssh public key" }, 400);
      }
      const created = {
        id: `dk-e2e-${deployKeysState.length + 1}`,
        tenant_id: "acme",
        repo_id: REPO_ID,
        title: String(body.title ?? ""),
        algorithm: keyMaterial.split(" ")[0],
        fingerprint: "SHA256:E2ERealComputedSHA256Fingerprint",
        public_key_material: keyMaterial,
        read_only: body.read_only !== false,
        created_at: "2026-12-06T10:00:00Z",
      };
      deployKeysState = [created, ...deployKeysState];
      return json(created, 201);
    }

    if (url.includes("/deploy-keys/") && method === "DELETE") {
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      deployKeysState = deployKeysState.filter((k) => k.id !== id);
      return route.fulfill({ status: 204, body: "" });
    }

    if (url.includes("/collaborators") && method === "GET") {
      return json({ collaborators: collaboratorsState });
    }

    if (url.includes("/collaborators") && method === "PUT") {
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const kind = String(body.kind ?? "user");
      const handle = String(body.handle ?? "").trim();
      const role = String(body.role ?? "read");
      const existingIdx = collaboratorsState.findIndex(
        (c) =>
          c.kind === kind &&
          String(kind === "team" ? c.team_slug : c.username).toLowerCase() === handle.toLowerCase(),
      );
      const existing = existingIdx >= 0 ? collaboratorsState[existingIdx] : undefined;
      const entry =
        kind === "team"
          ? {
              id: existing ? String(existing.id) : `trb-e2e-${collaboratorsState.length + 1}`,
              kind: "team",
              repo_id: REPO_ID,
              role,
              team_id: `tm-${handle}`,
              team_slug: handle,
              team_name: handle,
              created_at: "2026-12-06T10:00:00Z",
            }
          : {
              id: existing ? String(existing.id) : `rb-e2e-${collaboratorsState.length + 1}`,
              kind: "user",
              repo_id: REPO_ID,
              role,
              principal_id: `usr-${handle}`,
              username: handle,
              created_at: "2026-12-06T10:00:00Z",
            };
      if (existingIdx >= 0) {
        collaboratorsState = collaboratorsState.map((c, idx) => (idx === existingIdx ? entry : c));
      } else {
        collaboratorsState = [entry, ...collaboratorsState];
      }
      return json(entry, 200);
    }

    if (url.includes("/collaborators/") && method === "DELETE") {
      const parts = url.split("/");
      const handle = decodeURIComponent(parts.pop() ?? "").toLowerCase();
      const kind = decodeURIComponent(parts.pop() ?? "");
      collaboratorsState = collaboratorsState.filter(
        (c) =>
          !(
            c.kind === kind &&
            String(kind === "team" ? c.team_slug : c.username).toLowerCase() === handle
          ),
      );
      return route.fulfill({ status: 204, body: "" });
    }

    if (url.includes(`/api/v1/orgs/${ORG}/repos/`) && method === "PATCH") {
      if (opts.patchStatus && opts.patchStatus >= 400) {
        return json(
          { error: opts.patchError ?? "Forbidden: admin role required" },
          opts.patchStatus,
        );
      }
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const nextSettings =
        body.settings && typeof body.settings === "object"
          ? {
              ...((repoState.settings as Record<string, unknown>) ?? {}),
              ...(body.settings as Record<string, unknown>),
            }
          : repoState.settings;
      repoState = {
        ...repoState,
        ...body,
        settings: nextSettings,
      };
      if (typeof body.name === "string" && body.name.trim()) {
        repoState.full_name = `${ORG}/${body.name.trim()}`;
      }
      return json(repoState);
    }

    if (url.includes(`/api/v1/orgs/${ORG}/repos/`) && method === "DELETE") {
      if (opts.deleteRepoStatus && opts.deleteRepoStatus >= 400) {
        return json(
          { error: opts.deleteRepoError ?? "Forbidden: admin role required" },
          opts.deleteRepoStatus,
        );
      }
      deletedRepos.push(url);
      return route.fulfill({ status: 204, body: "" });
    }

    if (url.includes("/api/v1/gate/repos/") && url.includes("/rule-insights") && method === "GET") {
      return json({
        items: [],
        next_cursor: "",
        verification: { status: "verified", checked_events: 0 },
      });
    }

    if (url.includes("/api/v1/gate/repos/") && url.includes("/rulesets") && method === "GET") {
      return json({
        rulesets: [
          {
            id: "rs-e2e-1",
            tenant_id: "acme",
            scope_type: "repo",
            scope_id: REPO_ID,
            name: "Main Branch Guard",
            category: "branch",
            enforcement: "active",
            priority: 1,
            targets: { include: ["~DEFAULT_BRANCH"], exclude: [] },
            rules: [{ id: "r-1", type: "deletion", params: {} }],
            bypass_actors: [],
            policy_version: 1,
            created_at: "2026-12-01T00:00:00Z",
            updated_at: "2026-12-01T00:00:00Z",
          },
        ],
      });
    }

    if (url.includes("/api/v1/webhooks/endpoints") && method === "GET") {
      return json({ endpoints: webhookEndpoints });
    }

    if (url.endsWith("/api/v1/webhooks/endpoints") && method === "POST") {
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const created = {
        endpoint_id: `wh-e2e-${webhookEndpoints.length + 1}`,
        tenant_id: "acme",
        repo_id: String(body.repo_id ?? REPO_ID),
        url: String(body.url ?? ""),
        events: Array.isArray(body.events) ? body.events : [],
        active: true,
        max_deliveries_per_second: 10,
        circuit_state: "closed",
        consecutive_failures: 0,
        created_at: "2026-12-06T10:00:00Z",
        updated_at: "2026-12-06T10:00:00Z",
      };
      webhookEndpoints = [created, ...webhookEndpoints];
      return json(
        {
          endpoint: created,
          signing_secret_once: "whsec_e2e_signing_secret_xyz",
        },
        201,
      );
    }

    if (url.includes("/api/v1/webhooks/endpoints/") && method === "DELETE") {
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      webhookEndpoints = webhookEndpoints.filter((ep) => ep.endpoint_id !== id);
      return json({ deleted: true });
    }

    if (url.includes("/api/v1/webhooks/dlq") && method === "GET") {
      return json({ entries: webhookDLQ });
    }

    if (url.includes("/api/v1/webhooks/dlq/") && url.endsWith("/replay") && method === "POST") {
      return json({
        delivery_id: "del-replay-e2e",
        tenant_id: "acme",
        endpoint_id: "wh-e2e-1",
        event_id: "evt-e2e-1",
        event_type: "push",
        status: "delivered",
        attempt_count: 4,
        http_status_code: 200,
        latency_ms: 25,
        created_at: "2026-12-06T10:05:00Z",
      });
    }

    const repoSecretsMatch = url.match(/\/api\/v1\/run\/repos\/([^/?]+)\/secrets(?:\/([^/?]+))?$/);
    if (repoSecretsMatch) {
      const targetRepoId = decodeURIComponent(repoSecretsMatch[1] ?? "");
      const secName = repoSecretsMatch[2] ? decodeURIComponent(repoSecretsMatch[2]) : undefined;
      if (method === "GET" && !secName) {
        return json({ secrets: repoSecrets });
      }
      if (method === "PUT" && secName) {
        const normalized = secName.trim().toUpperCase();
        const saved = {
          id: `sec-repo-e2e-${repoSecrets.length + 1}`,
          scope: "repo",
          scope_id: targetRepoId,
          name: normalized,
          created_at: "2026-12-08T00:00:00Z",
          updated_at: "2026-12-08T00:00:00Z",
        };
        repoSecrets = [saved, ...repoSecrets.filter((s) => s.name !== normalized)];
        return json({ secret: saved });
      }
      if (method === "DELETE" && secName) {
        const normalized = secName.trim().toUpperCase();
        repoSecrets = repoSecrets.filter((s) => s.name !== normalized);
        return route.fulfill({ status: 204, body: "" });
      }
    }

    if (url.includes("/api/v1/notify/")) {
      return json({ notifications: [], unread_count: 0 });
    }

    if (url.includes("/api/v1/dashboard")) {
      return json({ repositories: [], pull_requests: [], recent_runs: [] });
    }

    return json({});
  });

  return { deletedRepos };
}

test.describe("Repository Settings E2E", () => {
  test("navigates across all unified repository settings sidebar sections and redirects legacy routes", async ({
    page,
  }) => {
    await mockRepoSettingsApi(page);
    await page.goto(SETTINGS_URL);

    const nav = page.getByRole("navigation", { name: "Repository settings navigation" });
    await expect(nav).toBeVisible();

    const sectionChecks: Array<{ label: string; expectedText: string }> = [
      { label: "General", expectedText: "Description and visibility" },
      { label: "Collaborators and teams", expectedText: "Add collaborator or team" },
      { label: "Rulesets", expectedText: "Main Branch Guard" },
      { label: "Rule Insights", expectedText: "Export CSV" },
      { label: "Actions", expectedText: "Actions permissions" },
      { label: "Webhooks", expectedText: "Add Outbound Webhook" },
      { label: "Environments", expectedText: "New deployment environment" },
      { label: "Deploy keys", expectedText: "Grant an SSH public key access to this repository only." },
      { label: "Secrets and variables", expectedText: "New repository secret" },
    ];

    for (const { label, expectedText } of sectionChecks) {
      const btn = nav.getByRole("button", { name: label });
      await btn.click();
      await expect(btn).toHaveAttribute("aria-current", "page");
      await expect(page.getByText(expectedText).first()).toBeVisible();
    }

    // Legacy /-/settings/branches and /-/settings/tags open unified Rulesets
    await page.goto(`/${ORG}/${REPO}/-/settings/branches`);
    await expect(
      page.getByRole("navigation", { name: "Repository settings navigation" }).getByRole("button", {
        name: "Rulesets",
      }),
    ).toHaveAttribute("aria-current", "page");
    await expect(page.getByText("Main Branch Guard")).toBeVisible();

    await page.goto(`/${ORG}/${REPO}/-/settings/tags`);
    await expect(
      page.getByRole("navigation", { name: "Repository settings navigation" }).getByRole("button", {
        name: "Rulesets",
      }),
    ).toHaveAttribute("aria-current", "page");
    await expect(page.getByText("Main Branch Guard")).toBeVisible();
  });

  test("persists General settings mutations across full page reload", async ({ page }) => {
    await mockRepoSettingsApi(page);
    await page.goto(SETTINGS_URL);

    // Wait for initial overview hydration
    await expect(page.getByLabel("Description")).toHaveValue("Stravin core platform");

    // Template repository
    await page.getByLabel(/Template repository/i).check();
    await page.getByRole("button", { name: "Save template setting" }).click();
    await expect(page.getByRole("status")).toContainText("Repository marked as a template repository.");

    // Default branch via SelectMenu
    await page.getByRole("button", { name: "Default branch", exact: true }).click();
    await page.getByRole("menuitemradio", { name: "develop" }).click();
    await page.getByRole("button", { name: "Save default branch" }).click();
    await expect(page.getByRole("status")).toContainText('Default branch updated to "develop".');

    // Description & visibility
    await page.getByLabel("Description").fill("E2E persisted description");
    await page.getByRole("button", { name: "Visibility" }).click();
    await page.getByRole("menuitemradio", { name: "Public" }).click();
    await page.getByRole("button", { name: "Save details" }).click();
    await expect(page.getByRole("status")).toContainText(
      "Saved repository description and public visibility.",
    );

    // Release immutability & Features
    await page.getByLabel(/Enable release immutability/i).check();
    await page.getByRole("button", { name: "Save release settings" }).click();
    await expect(page.getByRole("status")).toContainText("Release immutability enabled.");

    await page.getByLabel("Enable Issues").uncheck();
    await page.getByRole("button", { name: "Save features" }).click();
    await expect(page.getByRole("status")).toContainText("Saved repository feature settings.");

    // Archive repository
    await page.getByRole("button", { name: "Archive repository" }).click();
    await expect(page.getByRole("button", { name: "Unarchive repository" })).toBeVisible();

    // Reload and assert hydration
    await page.reload();
    await expect(page.getByLabel("Description")).toHaveValue("E2E persisted description");
    await expect(page.getByRole("button", { name: "Default branch", exact: true })).toContainText(
      "develop",
    );
    await expect(page.getByRole("button", { name: "Visibility" })).toContainText("Public");
    await expect(page.getByLabel(/Template repository/i)).toBeChecked();
    await expect(page.getByLabel(/Enable release immutability/i)).toBeChecked();
    await expect(page.getByLabel("Enable Issues")).not.toBeChecked();
    await expect(page.getByRole("button", { name: "Unarchive repository" })).toBeVisible();
  });

  test("handles Collaborators, Rulesets, Actions, Webhooks, Environments, Deploy keys, and Secrets CRUD", async ({
    page,
  }) => {
    await mockRepoSettingsApi(page);
    await page.goto(SETTINGS_URL);

    const nav = page.getByRole("navigation", { name: "Repository settings navigation" });

    // Collaborators & teams
    await nav.getByRole("button", { name: "Collaborators and teams" }).click();
    await expect(page.getByText("Platform Engineering")).toBeVisible();
    await page.getByLabel("Username or team slug").fill("carol");
    await page.getByRole("button", { name: "Add access" }).click();
    await expect(page.getByText("carol", { exact: true })).toBeVisible();

    // Rulesets
    await nav.getByRole("button", { name: "Rulesets" }).click();
    await expect(page.getByText("Main Branch Guard")).toBeVisible();

    // Actions
    await nav.getByRole("button", { name: "Actions" }).click();
    await page.getByLabel("Allow local actions only").check();
    await page.getByLabel("Artifact and log retention (days)").fill("30");
    await page.getByRole("button", { name: "Save Actions settings" }).click();
    await expect(page.getByRole("status")).toContainText(
      "Saved Actions permissions and retention settings.",
    );

    // Webhooks: create + secret banner + DLQ replay + delete
    await nav.getByRole("button", { name: "Webhooks" }).click();
    await page.getByLabel("Payload HTTPS URL").fill("https://hooks.example.com/e2e");
    await page.getByRole("button", { name: "Add Webhook Endpoint" }).click();
    await expect(page.getByTestId("webhook-secret-banner")).toContainText(
      "whsec_e2e_signing_secret_xyz",
    );
    await page.getByRole("button", { name: "Replay" }).click();
    await expect(page.getByRole("button", { name: "Replay again" })).toBeVisible();
    await page.getByRole("button", { name: "Delete" }).click();
    await expect(page.getByText("https://hooks.example.com/e2e", { exact: true })).toHaveCount(0);

    // Environments
    await nav.getByRole("button", { name: "Environments" }).click();
    await page.getByLabel("Environment name").fill("production");
    await page.getByLabel("Wait timer (minutes)").fill("10");
    await page.getByRole("button", { name: "Save environment" }).click();
    await expect(page.getByText("10m wait")).toBeVisible();

    // Deploy keys
    await nav.getByRole("button", { name: "Deploy keys" }).click();
    await page.getByLabel("Title").fill("CI Runner Key");
    await page.getByLabel("Key").fill("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIE2EKey");
    await page.getByRole("button", { name: "Add deploy key" }).click();
    await expect(page.getByText("CI Runner Key", { exact: true })).toBeVisible();

    // Secrets & variables
    await nav.getByRole("button", { name: "Secrets and variables" }).click();
    await page.getByLabel("Name").fill("deploy-token");
    await page.getByLabel("Secret").fill("super-secret");
    await page.getByRole("button", { name: "Save secret" }).click();
    await expect(page.getByText("DEPLOY_TOKEN", { exact: true })).toBeVisible();

    await page.getByRole("button", { name: "Variables (0)" }).click();
    await page.getByLabel("Name").fill("aws-region");
    await page.getByLabel("Value").fill("us-west-2");
    await page.getByRole("button", { name: "Save variable" }).click();
    await expect(page.getByText("AWS_REGION", { exact: true })).toBeVisible();

    // Reload and verify persisted items hydrate
    await page.reload();
    await nav.getByRole("button", { name: "Environments" }).click();
    await expect(page.getByText("production", { exact: true })).toBeVisible();
    await nav.getByRole("button", { name: "Deploy keys" }).click();
    await expect(page.getByText("CI Runner Key", { exact: true })).toBeVisible();
    await nav.getByRole("button", { name: "Secrets and variables" }).click();
    await expect(page.getByText("DEPLOY_TOKEN", { exact: true })).toBeVisible();
  });

  test("enforces Danger Zone delete confirmation and supports repository rename navigation", async ({
    page,
  }) => {
    const { deletedRepos } = await mockRepoSettingsApi(page);
    await page.goto(SETTINGS_URL);

    // Rename navigates to new URL
    const nameInput = page.getByLabel("Repository name");
    await nameInput.fill("platform-v2");
    await page.getByRole("button", { name: "Rename" }).click();
    await expect(page).toHaveURL(/\/acme\/platform-v2\/-\/settings$/);

    // Delete requires exact repo confirmation
    const deleteBtn = page.getByRole("button", { name: "Delete this repository" });
    await expect(deleteBtn).toBeDisabled();
    await page.getByLabel("Confirm repository deletion").fill("wrong/repo");
    await expect(deleteBtn).toBeDisabled();

    await page.getByLabel("Confirm repository deletion").fill("acme/platform-v2");
    await expect(deleteBtn).toBeEnabled();
    await deleteBtn.click();

    await expect(page).toHaveURL(/\/$/);
    expect(deletedRepos).toHaveLength(1);
  });

  test("shows sign-in gate when unauthenticated and surfaces 403 errors on mutations", async ({
    page,
  }) => {
    await mockRepoSettingsApi(page, { authenticated: false });
    await page.goto(SETTINGS_URL);

    await expect(page.getByText("Sign in to manage repository settings")).toBeVisible();
    await expect(page.getByRole("button", { name: "Sign in" }).first()).toBeVisible();

    // Switch to authenticated but 403-forbidden mutations
    await page.unrouteAll();
    await mockRepoSettingsApi(page, {
      authenticated: true,
      patchStatus: 403,
      patchError: "Forbidden: read-only collaborator",
      deleteRepoStatus: 403,
      deleteRepoError: "Forbidden: owner role required to delete",
    });
    await page.goto(SETTINGS_URL);

    await expect(page.getByLabel("Description")).toHaveValue("Stravin core platform");
    await page.getByLabel("Description").fill("Blocked update");
    await page.getByRole("button", { name: "Save details" }).click();
    await expect(page.getByRole("alert")).toContainText("Forbidden: read-only collaborator");

    await page.getByLabel("Confirm repository deletion").fill(REPO_ID);
    await page.getByRole("button", { name: "Delete this repository" }).click();
    await expect(page.getByRole("alert")).toContainText("Forbidden: owner role required to delete");
    await expect(page).toHaveURL(/\/acme\/platform\/-\/settings$/);
  });

  test("surfaces getRepoOverview 403 and 500 errors instead of rendering editable defaults (#472)", async ({
    page,
  }) => {
    await mockRepoSettingsApi(page, {
      overviewStatus: 403,
      overviewError: "Forbidden: repository admin access required",
    });
    await page.goto(SETTINGS_URL);

    await expect(page.getByRole("alert")).toContainText(
      "Forbidden: repository admin access required",
    );
    await expect(page.getByText("Access denied")).toBeVisible();
    await expect(page.getByLabel("Repository name")).toHaveCount(0);

    await page.unrouteAll();
    await mockRepoSettingsApi(page, {
      overviewStatus: 500,
      overviewError: "Internal server error loading overview",
    });
    await page.goto(SETTINGS_URL);

    await expect(page.getByRole("alert")).toContainText(
      "Internal server error loading overview",
    );
    await expect(page.getByText("Unable to load repository settings")).toBeVisible();
    await expect(page.getByRole("button", { name: "Retry" })).toBeVisible();
  });
});
