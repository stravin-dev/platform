import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import { RepoSettingsPage } from "./RepoSettingsPage";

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

function makeClient() {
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
    settings: {},
    release_count: 0,
    star_count: 0,
    watch_count: 0,
    open_pr_count: 0,
    ci_status: "passing",
    updated_at: "2026-12-01T00:00:00Z",
    created_at: "2026-11-01T00:00:00Z",
  };

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";

    if (url.includes("/overview") && method === "GET") {
      return new Response(
        JSON.stringify({
          repository: repoState,
          ref: String(repoState.default_branch ?? "main"),
          default_branch: String(repoState.default_branch ?? "main"),
          branch_count: 2,
          tag_count: 1,
          refs: [
            { name: "refs/heads/main", oid: "abc123" },
            { name: "refs/heads/develop", oid: "def456" },
          ],
          total_commits: 10,
          entries: [],
          languages: [],
          readme: { present: false },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/orgs/") && url.includes("/repos/") && method === "PATCH") {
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
      return new Response(JSON.stringify(repoState), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.includes("/rulesets") && method === "GET") {
      return new Response(
        JSON.stringify({ rulesets: [], inherited_rulesets: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.includes("/rule-insights") && method === "GET") {
      return new Response(
        JSON.stringify({
          scope_type: "repo",
          scope_id: "acme/platform",
          evaluations: [],
          total_count: 0,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.endsWith("/policies") && method === "GET") {
      return new Response(
        JSON.stringify({ policies: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/webhooks/endpoints") && method === "GET") {
      return new Response(JSON.stringify({ endpoints: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/webhooks/dlq") && method === "GET") {
      return new Response(JSON.stringify({ entries: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url === "/api/v1/orgs/acme/repos/platform" && method === "PATCH") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return new Response(
        JSON.stringify({
          id: "repo-1",
          owner_slug: "acme",
          name: "platform",
          full_name: "acme/platform",
          description: body.description ?? "Stravin core platform",
          visibility: body.visibility ?? "private",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/orgs/acme/repos/platform" && method === "DELETE") {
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

describe("RepoSettingsPage", () => {
  it("renders repo-only grouped sidebar sections and excludes user/org-only panels", async () => {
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
    expect(within(nav).queryByText("Rules & Gate")).not.toBeInTheDocument();
    expect(within(nav).getByText("Code, planning, and automation")).toBeInTheDocument();
    expect(within(nav).getByText("Security and quality")).toBeInTheDocument();

    // Repo-specific nav items (legacy Branches & Tags retired into Rules -> Rulesets)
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
    expect(within(nav).queryByRole("button", { name: "Branches" })).not.toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "Tags" })).not.toBeInTheDocument();

    // Active General item
    expect(within(nav).getByRole("button", { name: "General" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // No user-only or org-only settings in sidebar
    for (const forbidden of [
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
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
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

    // Modifying repository name enables ONLY Rename
    const nameInput = screen.getByLabelText("Repository name");
    fireEvent.change(nameInput, { target: { value: "platform-v2" } });
    expect(renameBtn).toBeEnabled();
    expect(saveDetailsBtn).toBeDisabled();

    // Clicking Rename saves via PATCH and resets button to disabled
    fireEvent.click(renameBtn);
    await waitFor(() => {
      expect(renameBtn).toBeDisabled();
      expect(screen.getByRole("status")).toHaveTextContent('Repository renamed to "platform-v2".');
    });

    // Modifying description enables Save details and persists via PATCH /api/v1/orgs/{org}/repos/{repo}
    fireEvent.change(descField, { target: { value: "Updated platform description" } });
    expect(saveDetailsBtn).toBeEnabled();
    fireEvent.click(saveDetailsBtn);
    await waitFor(() => {
      expect(saveDetailsBtn).toBeDisabled();
    });
    const patchCall = fetchMock.mock.calls.find(
      ([u, init]) => String(u) === "/api/v1/orgs/acme/repos/platform-v2" && init?.method === "PATCH",
    );
    expect(patchCall).toBeDefined();
    expect(JSON.parse(String(patchCall?.[1]?.body))).toEqual({
      description: "Updated platform description",
      visibility: "private",
    });

    // Toggling release immutability enables Save release settings and resets after save
    const immutabilityCheckbox = screen.getByLabelText(/Enable release immutability/i);
    fireEvent.click(immutabilityCheckbox);
    expect(saveReleasesBtn).toBeEnabled();
    fireEvent.click(saveReleasesBtn);
    await waitFor(() => {
      expect(saveReleasesBtn).toBeDisabled();
    });

    // Toggling a feature enables Save features and resets after save
    const issuesCheckbox = screen.getByLabelText("Enable Issues");
    fireEvent.click(issuesCheckbox);
    expect(saveFeaturesBtn).toBeEnabled();
    fireEvent.click(saveFeaturesBtn);
    await waitFor(() => {
      expect(saveFeaturesBtn).toBeDisabled();
    });
  });

  it("persists repository description and settings via PATCH and hydrates them on reload", async () => {
    const { client, fetchMock } = makeClient();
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
    expect(
      fetchMock.mock.calls.some(
        ([u, init]) =>
          String(u) === "/api/v1/orgs/acme/repos/platform" && init?.method === "PATCH",
      ),
    ).toBe(true);

    // Simulate full page reload by unmounting and remounting with same stateful backend
    unmount();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage org="acme" repo="platform" repoId="acme/platform" />
      </AuthProvider>,
    );

    expect(await screen.findByDisplayValue("Persisted across reloads")).toBeInTheDocument();
  });

  it("redirects legacy branches and tags deep links to unified Rulesets and supports Rule Insights", async () => {
    const { client } = makeClient();
    const onNavigate = vi.fn();

    const { unmount } = render(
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

    expect(await screen.findByTestId("rulesets-manager")).toBeInTheDocument();
    expect(screen.getByTestId("target-filter-bar")).toBeInTheDocument();
    expect(screen.getByTestId("quick-start-presets")).toBeInTheDocument();
    expect(onNavigate).toHaveBeenCalledWith("/acme/platform/-/settings/rulesets");

    unmount();

    const onNavigateTags = vi.fn();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <RepoSettingsPage
          org="acme"
          repo="platform"
          repoId="acme/platform"
          initialSection="tags"
          onNavigate={onNavigateTags}
        />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("rulesets-manager")).toBeInTheDocument();
    expect(onNavigateTags).toHaveBeenCalledWith("/acme/platform/-/settings/rulesets");

    const nav = screen.getByRole("navigation", { name: "Repository settings navigation" });
    fireEvent.click(within(nav).getByRole("button", { name: "Rule Insights" }));
    expect(within(nav).getByRole("button", { name: "Rule Insights" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("reuses WebhooksSettingsPanel and supports Danger Zone delete confirmation", async () => {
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

    // Danger Zone delete button requires exact repo confirmation
    const renameBtn = screen.getByRole("button", { name: "Rename" });
    expect(renameBtn).toHaveClass("bg-btn-primary-bg", "text-btn-primary-fg");

    const archiveBtn = screen.getByRole("button", { name: "Archive repository" });
    expect(archiveBtn).toHaveClass("border-danger-fg/50", "bg-danger-subtle", "text-danger-fg");

    const deleteBtn = screen.getByRole("button", { name: "Delete this repository" });
    expect(deleteBtn).toHaveClass("border-danger-fg/50", "bg-danger-subtle", "text-danger-fg");
    expect(deleteBtn).toBeDisabled();

    const confirmInput = screen.getByLabelText("Confirm repository deletion");
    fireEvent.change(confirmInput, { target: { value: "acme/platform" } });
    expect(deleteBtn).toBeEnabled();

    fireEvent.click(deleteBtn);
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/");
    });
    expect(
      fetchMock.mock.calls.some(
        ([url, init]) =>
          String(url) === "/api/v1/orgs/acme/repos/platform" && init?.method === "DELETE",
      ),
    ).toBe(true);

    // Switch to Webhooks section and verify existing WebhooksSettingsPanel loads
    const nav = screen.getByRole("navigation", { name: "Repository settings navigation" });
    fireEvent.click(within(nav).getByRole("button", { name: "Webhooks" }));
    expect(await screen.findByText("Add Outbound Webhook")).toBeInTheDocument();
  });

  it("uses full-width left-aligned layout and Pull Requests/Actions active sidebar highlight", async () => {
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

  it("strips refs/heads/ and deduplicates default branch options using SelectMenu with zero native <select>", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.includes("/overview") && method === "GET") {
        return new Response(
          JSON.stringify({
            repository: {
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
              default_branch: "refs/heads/main",
              languages: {},
              release_count: 0,
              star_count: 0,
              watch_count: 0,
              open_pr_count: 0,
              ci_status: "passing",
              updated_at: "2026-12-01T00:00:00Z",
              created_at: "2026-11-01T00:00:00Z",
            },
            ref: "refs/heads/main",
            default_branch: "refs/heads/main",
            branch_count: 3,
            tag_count: 0,
            refs: [
              { name: "refs/heads/main", kind: "branch", oid: "abc123" },
              { name: "main", kind: "branch", oid: "abc123" },
              { name: "refs/heads/layer-1", kind: "branch", oid: "def456" },
              { name: "refs/heads/layer2", kind: "branch", oid: "ghi789" },
            ],
            total_commits: 10,
            entries: [],
            languages: [],
            readme: { present: false },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ baseUrl: "", fetchImpl: fetchMock });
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
});
