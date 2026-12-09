import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import {
  RepoSettingsPage,
  normalizeBranchName,
  resolveRepoSettingsSection,
} from "./RepoSettingsPage";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-repo-1",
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

interface MockBackendOptions {
  initialSettings?: Record<string, unknown>;
  refs?: Array<{ name: string; kind?: string; oid: string }>;
  orgMembers?: Array<{
    user_id: string;
    username: string;
    display_name?: string;
    role: string;
    visibility?: string;
  }>;
  orgTeams?: Array<{
    id: string;
    slug: string;
    name: string;
    description?: string;
    privacy?: string;
    member_count?: number;
  }>;
  rulesets?: Array<Record<string, unknown>>;
  ruleInsights?: Array<Record<string, unknown>>;
  webhookEndpoints?: Array<Record<string, unknown>>;
  webhookDLQ?: Array<Record<string, unknown>>;
  deployKeys?: Array<Record<string, unknown>>;
  collaborators?: Array<Record<string, unknown>>;
  overviewStatus?: number;
  overviewError?: string;
  patchStatus?: number;
  patchError?: string;
  deleteRepoStatus?: number;
  deleteRepoError?: string;
  webhooksStatus?: number;
  deployKeysStatus?: number;
  deployKeysError?: string;
  collaboratorsStatus?: number;
  collaboratorsError?: string;
}

function makeClient(opts: MockBackendOptions = {}) {
  let repoState: Record<string, unknown> = {
    id: "repo-1",
    tenant_id: "default",
    owner_type: "org",
    owner_slug: "acme",
    name: "platform",
    full_name: "acme/platform",
    description: "Stravin core platform",
    topics: [],
    license_spdx: "Apache-2.0",
    homepage_url: "",
    visibility: "private",
    default_branch: "main",
    languages: {},
    settings: opts.initialSettings ? { ...opts.initialSettings } : {},
    release_count: 0,
    star_count: 0,
    watch_count: 0,
    open_pr_count: 0,
    ci_status: "passing",
    updated_at: "2026-12-01T00:00:00Z",
    created_at: "2026-11-01T00:00:00Z",
  };

  let webhookEndpoints: Array<Record<string, unknown>> = opts.webhookEndpoints
    ? [...opts.webhookEndpoints]
    : [];
  let repoSecrets: Array<{
    id: string;
    scope: "repo";
    scope_id: string;
    name: string;
    created_at: string;
    updated_at: string;
  }> = [];
  const savedRepoSecretValues: Record<string, string> = {};
  const webhookDLQ: Array<Record<string, unknown>> = opts.webhookDLQ
    ? [...opts.webhookDLQ]
    : [];
  let deployKeysState: Array<Record<string, unknown>> = opts.deployKeys
    ? [...opts.deployKeys]
    : [];
  let collaboratorsState: Array<Record<string, unknown>> = opts.collaborators
    ? [...opts.collaborators]
    : [];

  const jsonResp = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), {
      status,
      headers: { "Content-Type": "application/json" },
    });

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = (init?.method ?? "GET").toUpperCase();

    if (url.includes("/overview") && method === "GET") {
      if (opts.overviewStatus && opts.overviewStatus >= 400) {
        return jsonResp(
          { error: opts.overviewError ?? "Forbidden" },
          opts.overviewStatus,
        );
      }
      return jsonResp({
        repository: repoState,
        ref: String(repoState.default_branch ?? "main"),
        default_branch: String(repoState.default_branch ?? "main"),
        branch_count: (opts.refs ?? []).length || 2,
        tag_count: 1,
        refs: opts.refs ?? [
          { name: "refs/heads/main", kind: "branch", oid: "abc123" },
          { name: "refs/heads/develop", kind: "branch", oid: "def456" },
        ],
        total_commits: 10,
        entries: [],
        languages: [],
        readme: { present: false },
      });
    }

    if (url.startsWith("/api/v1/orgs/") && url.endsWith("/members") && method === "GET") {
      return jsonResp({ members: opts.orgMembers ?? [] });
    }

    if (url.startsWith("/api/v1/orgs/") && url.endsWith("/teams") && method === "GET") {
      return jsonResp({ teams: opts.orgTeams ?? [] });
    }

    if (url.includes("/deploy-keys") && method === "GET") {
      if (opts.deployKeysStatus && opts.deployKeysStatus >= 400) {
        return jsonResp(
          { error: opts.deployKeysError ?? "Forbidden: repo admin required" },
          opts.deployKeysStatus,
        );
      }
      return jsonResp({ deploy_keys: deployKeysState });
    }

    if (url.includes("/deploy-keys") && method === "POST") {
      if (opts.deployKeysStatus && opts.deployKeysStatus >= 400) {
        return jsonResp(
          { error: opts.deployKeysError ?? "Forbidden: repo admin required" },
          opts.deployKeysStatus,
        );
      }
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
      const keyMaterial = String(body.public_key_material ?? "").trim();
      if (!keyMaterial.startsWith("ssh-ed25519 ") && !keyMaterial.startsWith("ssh-rsa ")) {
        return jsonResp({ error: "auth: invalid input: parse ssh public key: ssh: no key found" }, 400);
      }
      const created = {
        id: `dk_${deployKeysState.length + 1}`,
        tenant_id: "default",
        repo_id: "acme/platform",
        title: String(body.title ?? ""),
        algorithm: keyMaterial.split(" ")[0],
        fingerprint: "SHA256:RealComputedDigestBase64Example1234567890",
        public_key_material: keyMaterial,
        read_only: body.read_only !== false,
        created_at: "2026-12-01T00:00:00Z",
      };
      deployKeysState = [created, ...deployKeysState];
      return jsonResp(created, 201);
    }

    if (url.includes("/deploy-keys/") && method === "DELETE") {
      if (opts.deployKeysStatus && opts.deployKeysStatus >= 400) {
        return jsonResp(
          { error: opts.deployKeysError ?? "Forbidden: repo admin required" },
          opts.deployKeysStatus,
        );
      }
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      deployKeysState = deployKeysState.filter((k) => k.id !== id);
      return new Response(null, { status: 204 });
    }

    if (url.includes("/collaborators") && method === "GET") {
      if (opts.collaboratorsStatus && opts.collaboratorsStatus >= 400) {
        return jsonResp(
          { error: opts.collaboratorsError ?? "Forbidden: repo admin required" },
          opts.collaboratorsStatus,
        );
      }
      return jsonResp({ collaborators: collaboratorsState });
    }

    if (url.includes("/collaborators") && method === "PUT") {
      if (opts.collaboratorsStatus && opts.collaboratorsStatus >= 400) {
        return jsonResp(
          { error: opts.collaboratorsError ?? "Forbidden: repo admin required" },
          opts.collaboratorsStatus,
        );
      }
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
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
              id: existing ? String(existing.id) : `trb_${collaboratorsState.length + 1}`,
              kind: "team",
              repo_id: "acme/platform",
              role,
              team_id: `tm_${handle}`,
              team_slug: handle,
              team_name: handle,
              created_at: "2026-12-01T00:00:00Z",
            }
          : {
              id: existing ? String(existing.id) : `rb_${collaboratorsState.length + 1}`,
              kind: "user",
              repo_id: "acme/platform",
              role,
              principal_id: `usr_${handle}`,
              username: handle,
              created_at: "2026-12-01T00:00:00Z",
            };
      if (existingIdx >= 0) {
        collaboratorsState = collaboratorsState.map((c, idx) => (idx === existingIdx ? entry : c));
      } else {
        collaboratorsState = [entry, ...collaboratorsState];
      }
      return jsonResp(entry, 200);
    }

    if (url.includes("/collaborators/") && method === "DELETE") {
      if (opts.collaboratorsStatus && opts.collaboratorsStatus >= 400) {
        return jsonResp(
          { error: opts.collaboratorsError ?? "Forbidden: repo admin required" },
          opts.collaboratorsStatus,
        );
      }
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
      return new Response(null, { status: 204 });
    }

    if (url.startsWith("/api/v1/orgs/") && url.includes("/repos/") && method === "PATCH") {
      if (opts.patchStatus && opts.patchStatus >= 400) {
        return jsonResp(
          { error: opts.patchError ?? "Forbidden: admin role required" },
          opts.patchStatus,
        );
      }
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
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
        repoState.full_name = `${String(repoState.owner_slug)}/${body.name.trim()}`;
      }
      return jsonResp(repoState);
    }

    if (url.startsWith("/api/v1/orgs/") && url.includes("/repos/") && method === "DELETE") {
      if (opts.deleteRepoStatus && opts.deleteRepoStatus >= 400) {
        return jsonResp(
          { error: opts.deleteRepoError ?? "Forbidden: only org owners can delete" },
          opts.deleteRepoStatus,
        );
      }
      return new Response(null, { status: 204 });
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.includes("/rule-insights") && method === "GET") {
      return jsonResp({
        items: opts.ruleInsights ?? [],
        next_cursor: "",
        verification: { status: "verified", checked_events: 0 },
      });
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.includes("/rulesets") && method === "GET") {
      return jsonResp({ rulesets: opts.rulesets ?? [] });
    }

    if (url.startsWith("/api/v1/webhooks/endpoints") && method === "GET") {
      if (opts.webhooksStatus && opts.webhooksStatus >= 400) {
        return jsonResp({ error: "Webhook admin permission required" }, opts.webhooksStatus);
      }
      return jsonResp({ endpoints: webhookEndpoints });
    }

    if (url === "/api/v1/webhooks/endpoints" && method === "POST") {
      const body = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
      const created = {
        endpoint_id: `wh-${webhookEndpoints.length + 1}`,
        tenant_id: "default",
        repo_id: String(body.repo_id ?? "acme/platform"),
        url: String(body.url ?? ""),
        events: Array.isArray(body.events) ? body.events : [],
        active: true,
        max_deliveries_per_second: 10,
        circuit_state: "closed",
        consecutive_failures: 0,
        created_at: "2026-12-01T00:00:00Z",
        updated_at: "2026-12-01T00:00:00Z",
      };
      webhookEndpoints = [created, ...webhookEndpoints];
      return jsonResp(
        {
          endpoint: created,
          signing_secret_once: "whsec_live_test_secret_123",
        },
        201,
      );
    }

    if (url.startsWith("/api/v1/webhooks/endpoints/") && method === "DELETE") {
      const id = decodeURIComponent(url.split("/").pop() ?? "");
      webhookEndpoints = webhookEndpoints.filter((ep) => ep.endpoint_id !== id);
      return jsonResp({ deleted: true });
    }

    if (url.startsWith("/api/v1/webhooks/dlq") && method === "GET") {
      if (opts.webhooksStatus && opts.webhooksStatus >= 400) {
        return jsonResp({ error: "DLQ admin permission required" }, opts.webhooksStatus);
      }
      return jsonResp({ entries: webhookDLQ });
    }

    if (url.startsWith("/api/v1/webhooks/dlq/") && url.endsWith("/replay") && method === "POST") {
      return jsonResp({
        delivery_id: "del-replay-1",
        tenant_id: "default",
        endpoint_id: "wh-1",
        event_id: "evt-1",
        event_type: "push",
        status: "delivered",
        attempt_count: 4,
        http_status_code: 202,
        latency_ms: 42,
        created_at: "2026-12-01T00:00:00Z",
      });
    }

    const repoSecretsMatch = url.match(/^\/api\/v1\/run\/repos\/([^/]+)\/secrets(?:\/([^/]+))?$/);
    if (repoSecretsMatch) {
      const targetRepoId = decodeURIComponent(repoSecretsMatch[1] ?? "");
      const secName = repoSecretsMatch[2] ? decodeURIComponent(repoSecretsMatch[2]) : undefined;
      if (method === "GET" && !secName) {
        return jsonResp({ secrets: repoSecrets });
      }
      if (method === "PUT" && secName) {
        const body = init?.body ? (JSON.parse(String(init.body)) as { value?: string }) : {};
        if (!body.value || !body.value.trim()) {
          return jsonResp({ code: "INVALID_ARGUMENT", message: "secret value is required" }, 400);
        }
        const normalized = secName.trim().toUpperCase();
        savedRepoSecretValues[normalized] = body.value;
        const now = "2026-12-08T00:00:00Z";
        const existing = repoSecrets.find((s) => s.name === normalized);
        const meta = {
          id: existing?.id ?? `sec-repo-${repoSecrets.length + 1}`,
          scope: "repo" as const,
          scope_id: targetRepoId,
          name: normalized,
          created_at: existing?.created_at ?? now,
          updated_at: now,
        };
        repoSecrets = [meta, ...repoSecrets.filter((s) => s.name !== normalized)];
        return jsonResp({ secret: meta });
      }
      if (method === "DELETE" && secName) {
        const normalized = secName.trim().toUpperCase();
        repoSecrets = repoSecrets.filter((s) => s.name !== normalized);
        delete savedRepoSecretValues[normalized];
        return new Response(null, { status: 204 });
      }
    }

    return jsonResp({});
  });

  return {
    client: new StravinApiClient({ baseUrl: "", fetchImpl: fetchMock }),
    fetchMock,
    savedRepoSecretValues,
  };
}

function selectSidebarSection(name: string) {
  const nav = screen.getByRole("navigation", { name: "Repository settings navigation" });
  fireEvent.click(within(nav).getByRole("button", { name }));
}

describe("normalizeBranchName", () => {
  it("strips refs/heads/ prefix and trims whitespace", () => {
    expect(normalizeBranchName("  refs/heads/main  ")).toBe("main");
    expect(normalizeBranchName("refs/heads/feat/login")).toBe("feat/login");
    expect(normalizeBranchName("develop")).toBe("develop");
    expect(normalizeBranchName("   ")).toBe("");
  });
});

describe("resolveRepoSettingsSection", () => {
  it("resolves valid sections and redirects legacy branches/tags to rulesets", () => {
    expect(resolveRepoSettingsSection("branches")).toEqual({
      section: "rulesets",
      redirectedFrom: "branches",
    });
    expect(resolveRepoSettingsSection("tags")).toEqual({
      section: "rulesets",
      redirectedFrom: "tags",
    });
    expect(resolveRepoSettingsSection(undefined, "/acme/platform/-/settings/branches")).toEqual({
      section: "rulesets",
      redirectedFrom: "branches",
    });
    expect(resolveRepoSettingsSection(undefined, undefined, "?section=rule-insights")).toEqual({
      section: "rule-insights",
    });
    expect(resolveRepoSettingsSection("unknown-section")).toEqual({ section: "general" });
  });
});

describe("RepoSettingsPage", () => {
  it("renders unauthenticated empty state with Sign up and Sign in actions", () => {
    const { client, fetchMock } = makeClient();
    render(
      <AuthProvider client={client} initialSession={unauthenticatedSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    expect(screen.getByText("Sign in to manage repository settings")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign up" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(
      screen.queryByRole("navigation", { name: "Repository settings navigation" }),
    ).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("renders repo-only grouped sidebar sections with unified Rules and excludes legacy/user/org panels", async () => {
    const { client } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    const nav = screen.getByRole("navigation", { name: "Repository settings navigation" });

    // Group labels
    expect(within(nav).getByText("Access")).toBeInTheDocument();
    expect(within(nav).getByText("Rules")).toBeInTheDocument();
    expect(within(nav).getByText("Code, planning, and automation")).toBeInTheDocument();
    expect(within(nav).getByText("Security and quality")).toBeInTheDocument();

    // Repo-specific nav items
    for (const label of [
      "General",
      "Collaborators and teams",
      "Rulesets",
      "Rule Insights",
      "Actions",
      "Webhooks",
      "Environments",
      "Deploy keys",
      "Secrets and variables",
    ]) {
      expect(within(nav).getByRole("button", { name: label })).toBeInTheDocument();
    }

    // Active General item
    expect(within(nav).getByRole("button", { name: "General" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // No legacy Branches/Tags items or user-only/org-only settings in sidebar
    for (const forbidden of [
      "Branches",
      "Tags",
      "Profile & Avatar",
      "SSH Keys",
      "GPG Keys",
      "Personal Access Tokens",
      "Notifications",
      "Enterprise SSO & SCIM",
      "Auth & Security",
    ]) {
      expect(within(nav).queryByText(forbidden)).not.toBeInTheDocument();
    }
  });

  it("keeps Rename and section Save buttons disabled until modified and resets after saving", async () => {
    const { client, fetchMock } = makeClient();
    const onNavigate = vi.fn();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage
          org="acme"
          repo="platform"
          repoId="acme/platform"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    // Wait for overview metadata load
    const descField = await screen.findByDisplayValue("Stravin core platform");
    expect(descField).toBeInTheDocument();

    const renameBtn = screen.getByRole("button", { name: "Rename" });
    const saveTemplateBtn = screen.getByRole("button", { name: "Save template setting" });
    const saveDefaultBranchBtn = screen.getByRole("button", { name: "Save default branch" });
    const saveDetailsBtn = screen.getByRole("button", { name: "Save details" });
    const saveReleasesBtn = screen.getByRole("button", { name: "Save release settings" });
    const saveFeaturesBtn = screen.getByRole("button", { name: "Save features" });

    // All section save buttons start disabled
    expect(renameBtn).toBeDisabled();
    expect(saveTemplateBtn).toBeDisabled();
    expect(saveDefaultBranchBtn).toBeDisabled();
    expect(saveDetailsBtn).toBeDisabled();
    expect(saveReleasesBtn).toBeDisabled();
    expect(saveFeaturesBtn).toBeDisabled();

    // Whitespace-only repository name keeps Rename disabled
    const nameInput = screen.getByLabelText("Repository name");
    fireEvent.change(nameInput, { target: { value: "   " } });
    expect(renameBtn).toBeDisabled();

    // Modifying repository name enables ONLY Rename
    fireEvent.change(nameInput, { target: { value: "platform-v2" } });
    expect(renameBtn).toBeEnabled();
    expect(saveDetailsBtn).toBeDisabled();

    // Clicking Rename saves via PATCH, calls onNavigate, and resets button to disabled
    fireEvent.click(renameBtn);
    await waitFor(() => {
      expect(renameBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent('Repository renamed to "platform-v2".');
    });
    expect(onNavigate).toHaveBeenCalledWith("/acme/platform-v2/-/settings");

    // Toggling template checkbox enables Save template setting and persists
    const templateCheckbox = screen.getByLabelText(/Template repository/i);
    fireEvent.click(templateCheckbox);
    expect(saveTemplateBtn).toBeEnabled();
    fireEvent.click(saveTemplateBtn);
    await waitFor(() => {
      expect(saveTemplateBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(
        "Repository marked as a template repository.",
      );
    });

    // Modifying description & visibility enables Save details and persists via PATCH
    fireEvent.change(descField, { target: { value: "Updated platform description" } });
    fireEvent.click(screen.getByRole("button", { name: "Visibility" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Public" }));
    expect(saveDetailsBtn).toBeEnabled();
    fireEvent.click(saveDetailsBtn);
    await waitFor(() => {
      expect(saveDetailsBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved repository description and public visibility.",
      );
    });
    const patchCall = fetchMock.mock.calls.find(
      ([u, init]) =>
        String(u) === "/api/v1/orgs/acme/repos/platform-v2" &&
        init?.method === "PATCH" &&
        String(init?.body).includes("Updated platform description"),
    );
    expect(patchCall).toBeDefined();
    expect(JSON.parse(String(patchCall?.[1]?.body))).toEqual({
      description: "Updated platform description",
      visibility: "public",
    });

    // Toggling release immutability enables Save release settings and resets after save
    const immutabilityCheckbox = screen.getByLabelText(/Enable release immutability/i);
    fireEvent.click(immutabilityCheckbox);
    expect(saveReleasesBtn).toBeEnabled();
    fireEvent.click(saveReleasesBtn);
    await waitFor(() => {
      expect(saveReleasesBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent("Release immutability enabled.");
    });

    // Toggling features enables Save features and resets after save
    fireEvent.click(screen.getByLabelText("Enable Issues"));
    fireEvent.click(screen.getByLabelText("Enable Pull Requests"));
    fireEvent.click(screen.getByLabelText("Enable Actions"));
    fireEvent.click(screen.getByLabelText("Enable Merge Queue feature"));
    expect(saveFeaturesBtn).toBeEnabled();
    fireEvent.click(saveFeaturesBtn);
    await waitFor(() => {
      expect(saveFeaturesBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent("Saved repository feature settings.");
    });
  });

  it("persists repository description, template, release, features, and archive settings across reload", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    const descField = await screen.findByDisplayValue("Stravin core platform");
    fireEvent.change(descField, { target: { value: "Persisted across reloads" } });
    fireEvent.click(screen.getByRole("button", { name: "Save details" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved repository description and private visibility.",
      );
    });

    fireEvent.click(screen.getByLabelText(/Template repository/i));
    fireEvent.click(screen.getByRole("button", { name: "Save template setting" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Save template setting" })).toBeDisabled();
    });

    fireEvent.click(screen.getByLabelText(/Enable release immutability/i));
    fireEvent.click(screen.getByRole("button", { name: "Save release settings" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Save release settings" })).toBeDisabled();
    });

    fireEvent.click(screen.getByLabelText("Enable Issues"));
    fireEvent.click(screen.getByRole("button", { name: "Save features" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Save features" })).toBeDisabled();
    });

    // Archive repository
    fireEvent.click(screen.getByRole("button", { name: "Archive repository" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Unarchive repository" })).toBeInTheDocument();
      expect(screen.getByText("Archived")).toBeInTheDocument();
    });

    // Simulate full page reload by unmounting and remounting with same stateful backend
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    expect(await screen.findByDisplayValue("Persisted across reloads")).toBeInTheDocument();
    expect(screen.getByLabelText(/Template repository/i)).toBeChecked();
    expect(screen.getByLabelText(/Enable release immutability/i)).toBeChecked();
    expect(screen.getByLabelText("Enable Issues")).not.toBeChecked();
    expect(screen.getByRole("button", { name: "Unarchive repository" })).toBeInTheDocument();

    // Unarchive repository
    fireEvent.click(screen.getByRole("button", { name: "Unarchive repository" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Archive repository" })).toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("Unarchived acme/platform.");
    });
  });

  it("supports text input fallback for default branch when repo has only one branch", async () => {
    const { client } = makeClient({
      refs: [{ name: "refs/heads/main", kind: "branch", oid: "abc123" }],
    });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    const branchInput = (await screen.findByLabelText("Default branch")) as HTMLInputElement;
    expect(branchInput.tagName).toBe("INPUT");
    expect(branchInput.value).toBe("main");

    const saveBtn = screen.getByRole("button", { name: "Save default branch" });
    expect(saveBtn).toBeDisabled();

    fireEvent.change(branchInput, { target: { value: "refs/heads/trunk" } });
    expect(saveBtn).toBeEnabled();

    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(saveBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent('Default branch updated to "trunk".');
    });
  });

  it("strips refs/heads/ and deduplicates default branch options using SelectMenu with zero native <select>", async () => {
    const { client } = makeClient({
      refs: [
        { name: "refs/heads/main", kind: "branch", oid: "abc123" },
        { name: "main", kind: "branch", oid: "abc123" },
        { name: "refs/heads/layer-1", kind: "branch", oid: "def456" },
        { name: "refs/heads/layer2", kind: "branch", oid: "ghi789" },
      ],
    });

    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    const branchTrigger = await waitFor(() => {
      const btn = screen.getByRole("button", { name: "Default branch" });
      expect(btn).toHaveTextContent("main");
      return btn;
    });

    expect(branchTrigger).not.toHaveTextContent("refs/heads/");
    expect(container.querySelectorAll("select")).toHaveLength(0);

    fireEvent.click(branchTrigger);
    const items = screen.getAllByRole("menuitemradio");
    expect(items.map((el) => el.textContent?.trim())).toEqual([
      "main",
      "layer-1",
      "layer2",
    ]);

    fireEvent.click(screen.getByRole("menuitemradio", { name: "layer-1" }));
    const saveDefaultBranchBtn = screen.getByRole("button", { name: "Save default branch" });
    expect(saveDefaultBranchBtn).toBeEnabled();

    fireEvent.click(saveDefaultBranchBtn);
    await waitFor(() => {
      expect(saveDefaultBranchBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(
        'Default branch updated to "layer-1".',
      );
    });
  });

  it("manages Collaborators and teams via stravin-auth RBAC: add, deduplicate, edit role, remove, and hydrate", async () => {
    const { client, fetchMock } = makeClient({
      orgMembers: [{ user_id: "u-2", username: "bob", role: "member" }],
      orgTeams: [{ id: "t-1", slug: "platform-eng", name: "Platform Engineering" }],
    });
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Collaborators and teams");

    // Org members and teams loaded
    expect(await screen.findByText("bob")).toBeInTheDocument();
    expect(screen.getByText("Platform Engineering")).toBeInTheDocument();
    expect(screen.getByText("org member")).toBeInTheDocument();
    expect(screen.getByText("org team")).toBeInTheDocument();

    const addBtn = screen.getByRole("button", { name: "Add access" });
    expect(addBtn).toBeDisabled();

    // Switch type to Team and role to Admin
    fireEvent.click(screen.getByRole("button", { name: "Type" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Team" }));
    fireEvent.click(screen.getByRole("button", { name: "Role" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Admin" }));

    const handleInput = screen.getByLabelText("Username or team slug");
    fireEvent.change(handleInput, { target: { value: "release-eng" } });
    expect(addBtn).toBeEnabled();

    fireEvent.click(addBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Added team "release-eng" with admin access.',
      );
    });
    expect(screen.getByText("release-eng")).toBeInTheDocument();
    expect(handleInput).toHaveValue("");

    // Re-adding same team with different role deduplicates instead of creating duplicate entries
    fireEvent.click(screen.getByRole("button", { name: "Role" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Maintainer" }));
    fireEvent.change(handleInput, { target: { value: "release-eng" } });
    fireEvent.click(addBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Updated team "release-eng" to maintainer access.',
      );
    });
    expect(screen.getAllByText("release-eng")).toHaveLength(1);

    // Inline role edit via row SelectMenu
    fireEvent.click(screen.getByRole("button", { name: "Role for release-eng" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Write" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Updated team "release-eng" to write access.',
      );
    });

    // Must never write inert settings JSONB via PATCH /api/v1/orgs/.../repos/...
    expect(
      fetchMock.mock.calls.some(
        ([u, init]) =>
          String(u).includes("/api/v1/orgs/acme/repos/") &&
          (init?.method ?? "GET").toUpperCase() === "PATCH",
      ),
    ).toBe(false);

    // Reload hydration via GET /api/v1/repos/acme%2Fplatform/collaborators
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );
    selectSidebarSection("Collaborators and teams");
    expect(await screen.findByText("release-eng")).toBeInTheDocument();

    // Remove collaborator via DELETE
    fireEvent.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Removed collaborator access.");
    });
    expect(screen.queryByText("release-eng")).not.toBeInTheDocument();
  });

  it("surfaces 403 error when loading or mutating collaborators without repo admin access", async () => {
    const { client } = makeClient({
      collaboratorsStatus: 403,
      collaboratorsError: "Forbidden: repo admin required",
    });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Collaborators and teams");
    expect(await screen.findByRole("alert")).toHaveTextContent("Forbidden: repo admin required");
  });

  it("renders Collaborators empty state when no collaborators, org members, or teams exist", async () => {
    const { client } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Collaborators and teams");
    expect(await screen.findByText("No collaborators added")).toBeInTheDocument();
  });

  it("renders Rulesets and Rule Insights sections and redirects legacy branches/tags initialSection", async () => {
    const { client, fetchMock } = makeClient({
      rulesets: [
        {
          id: "rs-1",
          tenant_id: "default",
          scope_type: "repo",
          scope_id: "acme/platform",
          name: "Protect Main",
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
    const onNavigate = vi.fn();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage
          org="acme"
          repo="platform"
          repoId="acme/platform"
          initialSection="branches"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/acme/platform/-/settings/rulesets");
    });
    expect(await screen.findByText("Protect Main")).toBeInTheDocument();

    selectSidebarSection("Rule Insights");
    await waitFor(() => {
      expect(
        fetchMock.mock.calls.some(([u]) =>
          String(u).includes("/api/v1/gate/repos/acme%2Fplatform/rule-insights"),
        ),
      ).toBe(true);
    });
  });

  it("manages Actions section: execution policy, token permissions, retention, and reload hydration", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Actions");
    const saveBtn = screen.getByRole("button", { name: "Save Actions settings" });
    expect(saveBtn).toBeDisabled();

    fireEvent.click(screen.getByLabelText("Allow local actions only"));
    fireEvent.click(screen.getByRole("button", { name: "Default STRAVIN_TOKEN permissions" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Read and write permissions" }));
    fireEvent.change(screen.getByLabelText("Artifact and log retention (days)"), {
      target: { value: "30" },
    });
    expect(saveBtn).toBeEnabled();

    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(saveBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent(
        "Saved Actions permissions and retention settings.",
      );
    });

    // Reload hydration
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );
    selectSidebarSection("Actions");
    await waitFor(() => {
      expect(screen.getByLabelText("Allow local actions only")).toBeChecked();
    });
    expect(screen.getByLabelText("Artifact and log retention (days)")).toHaveValue(30);
    expect(
      screen.getByRole("button", { name: "Default STRAVIN_TOKEN permissions" }),
    ).toHaveTextContent("Read and write permissions");
  });

  it("manages Webhooks section: create endpoint with one-time secret, delete endpoint, and replay DLQ", async () => {
    const { client, fetchMock } = makeClient({
      webhookDLQ: [
        {
          id: "dlq-1",
          tenant_id: "default",
          endpoint_id: "wh-1",
          delivery_id: "del-1",
          event_id: "evt-1",
          event_type: "push",
          failure_reason: "502 Bad Gateway",
          attempt_count: 3,
          dead_lettered_at: "2026-12-01T00:00:00Z",
        },
      ],
    });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Webhooks");
    expect(await screen.findByText("Add Outbound Webhook")).toBeInTheDocument();
    expect(await screen.findByText("502 Bad Gateway")).toBeInTheDocument();

    const dlqCall = fetchMock.mock.calls.find(
      ([u, i]) => String(u).startsWith("/api/v1/webhooks/dlq") && (i?.method ?? "GET") === "GET",
    );
    expect(dlqCall?.[0]).toBe("/api/v1/webhooks/dlq?repo_id=acme%2Fplatform");

    // Create webhook endpoint
    fireEvent.change(screen.getByLabelText("Payload HTTPS URL"), {
      target: { value: "https://hooks.example.com/stravin" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add Webhook Endpoint" }));

    expect(await screen.findByTestId("webhook-secret-banner")).toHaveTextContent(
      "whsec_live_test_secret_123",
    );
    expect(screen.getByText("https://hooks.example.com/stravin")).toBeInTheDocument();

    // Replay DLQ entry
    fireEvent.click(screen.getByRole("button", { name: "Replay" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Replay again" })).toBeInTheDocument();
    });

    // Delete endpoint
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.queryByText("https://hooks.example.com/stravin")).not.toBeInTheDocument();
    });
  });

  it("manages Environments section: create, hydrate on reload, and delete", async () => {
    const { client } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Environments");
    expect(screen.getByText("No deployment environments")).toBeInTheDocument();

    const saveBtn = screen.getByRole("button", { name: "Save environment" });
    expect(saveBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Environment name"), {
      target: { value: "production" },
    });
    fireEvent.change(screen.getByLabelText("Wait timer (minutes)"), { target: { value: "15" } });
    fireEvent.change(screen.getByLabelText("Required reviewers"), {
      target: { value: "alice, platform-eng" },
    });
    expect(saveBtn).toBeEnabled();

    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Created deployment environment "production".',
      );
    });
    expect(screen.getByText("production")).toBeInTheDocument();
    expect(screen.getByText("15m wait")).toBeInTheDocument();
    expect(screen.getByText("Reviewers: alice, platform-eng")).toBeInTheDocument();

    // Reload hydration
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );
    selectSidebarSection("Environments");
    expect(await screen.findByText("production")).toBeInTheDocument();

    // Delete environment
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Deleted deployment environment.");
    });
    expect(screen.getByText("No deployment environments")).toBeInTheDocument();
  });

  it("manages Deploy keys via stravin-auth: rejects invalid keys, displays real SHA-256 fingerprint, hydrates, and deletes", async () => {
    const { client, fetchMock } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Deploy keys");
    expect(await screen.findByText("No deploy keys")).toBeInTheDocument();

    const addBtn = screen.getByRole("button", { name: "Add deploy key" });
    expect(addBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Title"), {
      target: { value: "Production Deploy Runner" },
    });
    expect(addBtn).toBeDisabled();

    // Invalid key material is rejected by backend and never added with a fake fingerprint
    fireEvent.change(screen.getByLabelText("Key"), {
      target: { value: "not-a-key" },
    });
    expect(addBtn).toBeEnabled();
    fireEvent.click(addBtn);
    expect(await screen.findByRole("alert")).toHaveTextContent("parse ssh public key");
    expect(screen.queryByText("SHA256:not-a-key…")).not.toBeInTheDocument();

    // Valid OpenSSH key succeeds and displays server-computed SHA-256 fingerprint
    fireEvent.change(screen.getByLabelText("Key"), {
      target: { value: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey" },
    });
    fireEvent.click(screen.getByLabelText("Allow write access"));
    fireEvent.click(addBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Added deploy key "Production Deploy Runner".',
      );
    });
    expect(screen.getByText("Production Deploy Runner")).toBeInTheDocument();
    expect(screen.getByText("Read/Write")).toBeInTheDocument();
    expect(screen.getByText("SHA256:RealComputedDigestBase64Example1234567890")).toBeInTheDocument();

    // Must never write settings.deploy_keys JSONB via PATCH
    expect(
      fetchMock.mock.calls.some(
        ([u, init]) =>
          String(u).includes("/api/v1/orgs/acme/repos/") &&
          (init?.method ?? "GET").toUpperCase() === "PATCH",
      ),
    ).toBe(false);

    // Reload hydration via GET /api/v1/repos/acme%2Fplatform/deploy-keys
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );
    selectSidebarSection("Deploy keys");
    expect(await screen.findByText("Production Deploy Runner")).toBeInTheDocument();

    // Delete deploy key
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Deleted deploy key.");
    });
    expect(screen.getByText("No deploy keys")).toBeInTheDocument();
  });

  it("surfaces 403 error when loading deploy keys without repo admin access", async () => {
    const { client } = makeClient({
      deployKeysStatus: 403,
      deployKeysError: "Forbidden: repo admin required",
    });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Deploy keys");
    expect(await screen.findByRole("alert")).toHaveTextContent("Forbidden: repo admin required");
  });

  it("manages Secrets and variables tabs: normalizes names, persists secret values to secrets API, hydrates, and deletes", async () => {
    const { client, fetchMock, savedRepoSecretValues } = makeClient();
    const { unmount } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Secrets and variables");
    expect(screen.getByText("No repository secrets")).toBeInTheDocument();

    const saveSecretBtn = screen.getByRole("button", { name: "Save secret" });
    expect(saveSecretBtn).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "deploy-api.token" } });
    expect(saveSecretBtn).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Secret"), { target: { value: "s3cr3t-value" } });
    expect(saveSecretBtn).toBeEnabled();

    fireEvent.click(saveSecretBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Saved repository secret "DEPLOY_API_TOKEN".',
      );
    });
    expect(screen.getByText("DEPLOY_API_TOKEN")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Secrets (1)" })).toBeInTheDocument();
    expect(screen.getByLabelText("Name")).toHaveValue("");
    expect(screen.getByLabelText("Secret")).toHaveValue("");

    // Verify secret value went to dedicated secrets API, never repo settings JSONB (#474)
    expect(savedRepoSecretValues["DEPLOY_API_TOKEN"]).toBe("s3cr3t-value");
    const repoPatchSecretCalls = fetchMock.mock.calls.filter(
      ([u, init]) =>
        String(u).includes("/api/v1/orgs/acme/repos/platform") &&
        init?.method === "PATCH" &&
        String(init?.body ?? "").includes('"secrets"'),
    );
    expect(repoPatchSecretCalls).toHaveLength(0);

    // Switch to Variables tab
    fireEvent.click(screen.getByRole("button", { name: "Variables (0)" }));
    expect(screen.getByText("No repository variables")).toBeInTheDocument();

    const saveVarBtn = screen.getByRole("button", { name: "Save variable" });
    expect(saveVarBtn).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "aws-region" } });
    fireEvent.change(screen.getByLabelText("Value"), { target: { value: "us-west-2" } });
    expect(saveVarBtn).toBeEnabled();

    fireEvent.click(saveVarBtn);
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(
        'Saved repository variable "AWS_REGION".',
      );
    });
    expect(screen.getByText("AWS_REGION")).toBeInTheDocument();
    expect(screen.getByText("us-west-2")).toBeInTheDocument();

    // Reload hydration
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );
    selectSidebarSection("Secrets and variables");
    expect(await screen.findByText("DEPLOY_API_TOKEN")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Deleted repository secret.");
    });
    expect(savedRepoSecretValues["DEPLOY_API_TOKEN"]).toBeUndefined();

    fireEvent.click(screen.getByRole("button", { name: "Variables (1)" }));
    expect(screen.getByText("AWS_REGION")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Deleted repository variable.");
    });
  });

  it("shows validation error on partial secret submit and preserves inputs on API failure (#474)", async () => {
    const { client } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    selectSidebarSection("Secrets and variables");
    const nameInput = screen.getByLabelText("Name");
    fireEvent.change(nameInput, { target: { value: "ONLY_NAME" } });
    fireEvent.submit(nameInput.closest("form")!);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Both secret name and secret value are required.",
    );
    expect(nameInput).toHaveValue("ONLY_NAME");
  });

  it("supports Danger Zone delete confirmation and handles 403/API errors without navigating", async () => {
    const { client: forbiddenClient } = makeClient({
      deleteRepoStatus: 403,
      deleteRepoError: "Forbidden: admin role required to delete",
    });
    const onNavigateFail = vi.fn();
    const { unmount } = render(
      <AuthProvider client={forbiddenClient} initialSession={signedInSession}>
        <RepoSettingsPage
          org="acme"
          repo="platform"
          repoId="acme/platform"
          onNavigate={onNavigateFail}
        />
      </AuthProvider>,
    );

    const deleteBtn = screen.getByRole("button", { name: "Delete this repository" });
    expect(deleteBtn).toHaveClass("border-danger-fg/50", "bg-danger-subtle", "text-danger-fg");
    expect(deleteBtn).toBeDisabled();

    const confirmInput = screen.getByLabelText("Confirm repository deletion");
    fireEvent.change(confirmInput, { target: { value: "wrong/repo" } });
    expect(deleteBtn).toBeDisabled();

    fireEvent.change(confirmInput, { target: { value: "acme/platform" } });
    expect(deleteBtn).toBeEnabled();

    fireEvent.click(deleteBtn);
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent(
        "Forbidden: admin role required to delete",
      );
    });
    expect(onNavigateFail).not.toHaveBeenCalled();

    unmount();

    // Success delete flow
    const { client, fetchMock } = makeClient();
    const onNavigate = vi.fn();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage
          org="acme"
          repo="platform"
          repoId="acme/platform"
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    expect(screen.getByRole("button", { name: "Rename" })).toHaveClass(
      "bg-btn-primary-bg",
      "text-btn-primary-fg",
    );
    expect(screen.getByRole("button", { name: "Archive repository" })).toHaveClass(
      "border-danger-fg/50",
      "bg-danger-subtle",
      "text-danger-fg",
    );

    fireEvent.change(screen.getByLabelText("Confirm repository deletion"), {
      target: { value: "acme/platform" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Delete this repository" }));
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/");
    });
    expect(
      fetchMock.mock.calls.some(
        ([url, init]) =>
          String(url) === "/api/v1/orgs/acme/repos/platform" && init?.method === "DELETE",
      ),
    ).toBe(true);
  });

  it("surfaces 403/500 errors on PATCH and webhooks, and clears banners on section switch", async () => {
    const { client } = makeClient({
      patchStatus: 403,
      patchError: "Forbidden: read-only collaborator",
      webhooksStatus: 403,
    });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    // 403 on General PATCH keeps Save button enabled and displays alert
    const descField = await screen.findByDisplayValue("Stravin core platform");
    fireEvent.change(descField, { target: { value: "Unauthorized edit" } });
    fireEvent.click(screen.getByRole("button", { name: "Save details" }));
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("Forbidden: read-only collaborator");
    });
    expect(screen.getByRole("button", { name: "Save details" })).toBeEnabled();

    // Webhooks 403
    selectSidebarSection("Webhooks");
    await waitFor(() => {
      expect(screen.getByRole("alert")).toBeInTheDocument();
    });

    // Switching back to General clears alert
    selectSidebarSection("General");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("uses full-width left-aligned layout and active sidebar highlight", async () => {
    const { client } = makeClient();
    const { container } = render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    const root = container.firstElementChild as HTMLElement;
    expect(root).toHaveClass("w-full");
    expect(root.className).not.toMatch(/mx-auto|max-w-/);
    expect(container.querySelector('[class*="grid-cols-[minmax(0,1fr)_"]')).toBeNull();

    const nav = screen.getByRole("navigation", { name: "Repository settings navigation" });
    const generalBtn = within(nav).getByRole("button", { name: "General" });
    expect(generalBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");

    const rulesetsBtn = within(nav).getByRole("button", { name: "Rulesets" });
    expect(rulesetsBtn).not.toHaveClass("bg-accent-fg-subtle");
    fireEvent.click(rulesetsBtn);
    expect(rulesetsBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");
    expect(generalBtn).not.toHaveClass("bg-accent-fg-subtle");
  });

  it("constrains single-column repo settings forms to max-w-xl (#409)", async () => {
    const { client } = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    const repoNameInput = await screen.findByLabelText("Repository name");
    expect(repoNameInput.closest("form")).toHaveClass("max-w-xl");
    expect(screen.getByLabelText("Description").closest("form")).toHaveClass("max-w-xl");
  });

  it("surfaces getRepoOverview 403/404/500 errors instead of silently rendering defaults (#472)", async () => {
    // 1. 403 Forbidden
    const { client: forbiddenClient } = makeClient({
      overviewStatus: 403,
      overviewError: "Forbidden: repository admin access required",
    });
    const { unmount: unmount403 } = render(
      <AuthProvider client={forbiddenClient} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent(
        "Forbidden: repository admin access required",
      );
    });
    expect(screen.getByText("Access denied")).toBeInTheDocument();
    expect(screen.queryByLabelText("Repository name")).toBeNull();
    unmount403();

    // 2. 404 Not Found
    const { client: notFoundClient } = makeClient({
      overviewStatus: 404,
      overviewError: "Repository not found",
    });
    const { unmount: unmount404 } = render(
      <AuthProvider client={notFoundClient} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="missing" repoId="acme/missing" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("Repository not found");
    });
    expect(screen.queryByLabelText("Repository name")).toBeNull();
    unmount404();

    // 3. 500 Internal Server Error with Retry recovery
    let attempts = 0;
    const retryFetch = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/overview")) {
        attempts += 1;
        if (attempts === 1) {
          return new Response(JSON.stringify({ error: "Upstream storage unavailable" }), {
            status: 500,
            headers: { "Content-Type": "application/json" },
          });
        }
        return new Response(
          JSON.stringify({
            repository: {
              id: "repo-1",
              name: "platform",
              description: "Recovered description",
              visibility: "public",
              default_branch: "main",
              settings: {},
            },
            default_branch: "main",
            refs: [{ name: "refs/heads/main", kind: "branch", oid: "abc" }],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    const retryClient = new StravinApiClient({ baseUrl: "", fetchImpl: retryFetch });
    render(
      <AuthProvider client={retryClient} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("Upstream storage unavailable");
    });
    expect(screen.getByText("Unable to load repository settings")).toBeInTheDocument();
    expect(screen.queryByLabelText("Repository name")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByDisplayValue("Recovered description")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
