import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  AuthProvider,
  type OrgMemberView,
  type OrgTeamView,
  type OrganizationView,
  type PermissionProvenance,
  type SessionUser,
  type StravinApiClient,
  type TeamRoleBinding,
} from "@stravin/ui";
import { OrgProfilePage } from "./OrgProfilePage";
import { PermissionProvenanceBadge } from "./PermissionProvenanceBadge";

afterEach(() => {
  cleanup();
});

const ADMIN_SESSION: SessionUser = {
  authenticated: true,
  tenant_id: "default",
  user_id: "usr_alice",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

const NESTED_ORG: OrganizationView = {
  id: "org_payments",
  tenant_id: "default",
  parent_id: "org_eng",
  depth: 2,
  full_path: "acme/eng/payments",
  ancestor_ids: ["org_acme", "org_eng"],
  slug: "payments",
  display_name: "Payments Engineering",
  description: "Ledger and settlement services",
  verified_domain: "payments.acme.dev",
  domain_verified: true,
  location: "Seattle",
  website_url: "https://acme.dev",
  avatar_url: "",
  pinned_repo_ids: [],
  is_personal: false,
  member_count: 2,
  team_count: 1,
  created_at: "2026-11-01T00:00:00Z",
  updated_at: "2026-11-27T00:00:00Z",
};

const CHILD_ORG: OrganizationView = {
  ...NESTED_ORG,
  id: "org_clearing",
  parent_id: "org_payments",
  depth: 3,
  full_path: "acme/eng/payments/clearing",
  ancestor_ids: ["org_acme", "org_eng", "org_payments"],
  slug: "clearing",
  display_name: "Clearing Core",
  description: "Real-time clearing pipelines",
};

const MEMBERS: OrgMemberView[] = [
  {
    org_id: "org_payments",
    principal_id: "usr_alice",
    username: "alice",
    display_name: "Alice Owner",
    role: "owner",
    visibility: "public",
    created_at: "2026-11-01T00:00:00Z",
  },
  {
    org_id: "org_payments",
    principal_id: "usr_bob",
    username: "bob",
    display_name: "Bob Auditor",
    role: "read",
    visibility: "public",
    created_at: "2026-11-02T00:00:00Z",
  },
];

const TEAMS: OrgTeamView[] = [
  {
    id: "team_infosec",
    org_id: "org_payments",
    slug: "infosec",
    name: "InfoSec Auditors",
    description: "Cross-cutting read-only security overlay",
    member_count: 3,
    created_at: "2026-11-01T00:00:00Z",
  },
];

const BINDING_1: TeamRoleBinding = {
  id: "trb_1",
  tenant_id: "default",
  team_id: "team_infosec",
  target_type: "org",
  target_id: "org_clearing",
  role: "read",
  created_at: "2026-11-10T00:00:00Z",
};

function makeMockClient(overrides: Partial<StravinApiClient> = {}): StravinApiClient {
  return {
    getOrgProfile: vi.fn().mockResolvedValue(NESTED_ORG),
    listOrgRepos: vi.fn().mockResolvedValue([]),
    listOrgMembers: vi.fn().mockResolvedValue(MEMBERS),
    listOrgTeams: vi.fn().mockResolvedValue(TEAMS),
    listOrgInvitations: vi.fn().mockResolvedValue([]),
    listOrgChildren: vi.fn().mockResolvedValue([CHILD_ORG]),
    createOrg: vi.fn().mockResolvedValue({
      ...CHILD_ORG,
      id: "org_settlement",
      slug: "settlement",
      full_path: "acme/eng/payments/settlement",
      display_name: "Settlement",
    }),
    getPermissionProvenance: vi.fn().mockImplementation((principalId: string): Promise<PermissionProvenance> => {
      if (principalId === "usr_alice") {
        return Promise.resolve({
          principal_id: "usr_alice",
          target: "acme/eng/payments",
          effective_role: "owner",
          entries: [
            {
              source: "inherited_org",
              role: "owner",
              label: "Inherited from acme/eng",
              org_id: "org_eng",
              org_full_path: "acme/eng",
            },
          ],
        });
      }
      return Promise.resolve({
        principal_id: "usr_bob",
        target: "acme/eng/payments",
        effective_role: "read",
        entries: [
          {
            source: "team_binding",
            role: "read",
            label: "Via team infosec",
            team_id: "team_infosec",
            team_name: "infosec",
          },
        ],
      });
    }),
    listTeamRoleBindings: vi.fn().mockResolvedValue([BINDING_1]),
    addTeamRoleBinding: vi.fn().mockResolvedValue({
      id: "trb_2",
      tenant_id: "default",
      team_id: "team_infosec",
      target_type: "repo",
      target_id: "acme/eng/payments/ledger",
      role: "read",
      created_at: "2026-11-27T00:00:00Z",
    }),
    deleteTeamRoleBinding: vi.fn().mockResolvedValue(undefined),
    ...overrides,
  } as unknown as StravinApiClient;
}

describe("PermissionProvenanceBadge", () => {
  it("renders Inherited, Via team, and Direct provenance badges", () => {
    render(
      <div>
        <PermissionProvenanceBadge
          entry={{
            source: "inherited_org",
            role: "admin",
            label: "Inherited from acme/eng",
            org_full_path: "acme/eng",
          }}
        />
        <PermissionProvenanceBadge
          entry={{
            source: "team_binding",
            role: "read",
            label: "Via team infosec",
            team_name: "infosec",
          }}
        />
        <PermissionProvenanceBadge
          entry={{
            source: "direct_org",
            role: "write",
            label: "Direct",
          }}
        />
      </div>,
    );

    expect(screen.getByText("Inherited from acme/eng")).toBeTruthy();
    expect(screen.getByText("Via team infosec")).toBeTruthy();
    expect(screen.getByText("Direct")).toBeTruthy();
  });
});

describe("OrgProfilePage nested organizations, provenance & team overlays", () => {
  it("shows breadcrumb parent lineage, sub-organizations, and creates a new sub-org", async () => {
    const client = makeMockClient();
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client} initialSession={ADMIN_SESSION}>
        <OrgProfilePage org="acme/eng/payments" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Payments Engineering")).toBeTruthy();
    });

    // Breadcrumb lineage
    const nav = screen.getByRole("navigation", { name: "Organization hierarchy" });
    expect(nav.textContent).toContain("acme");
    expect(nav.textContent).toContain("eng");
    expect(nav.textContent).toContain("payments");
    fireEvent.click(screen.getByRole("button", { name: "eng" }));
    expect(onNavigate).toHaveBeenCalledWith("/acme/eng");

    // Existing child sub-organization displayed
    expect(screen.getByText("Clearing Core")).toBeTruthy();

    // Create a new sub-organization (depth 2 < 3)
    fireEvent.click(screen.getByRole("button", { name: "+ New Sub-Organization" }));
    fireEvent.change(screen.getByPlaceholderText("payments"), {
      target: { value: "settlement" },
    });
    fireEvent.change(screen.getByPlaceholderText("Payments Engineering"), {
      target: { value: "Settlement" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create sub-organization" }));

    await waitFor(() => {
      expect(client.createOrg).toHaveBeenCalledWith(
        expect.objectContaining({
          slug: "settlement",
          display_name: "Settlement",
          parent_id: "org_payments",
          parent_path: "acme/eng/payments",
        }),
      );
    });
    expect(screen.getByText("Settlement")).toBeTruthy();
  });

  it("hides + New Sub-Organization at max depth 3", async () => {
    const client = makeMockClient({
      getOrgProfile: vi.fn().mockResolvedValue(CHILD_ORG),
      listOrgChildren: vi.fn().mockResolvedValue([]),
    });

    render(
      <AuthProvider client={client} initialSession={ADMIN_SESSION}>
        <OrgProfilePage org="acme/eng/payments/clearing" client={client} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Clearing Core")).toBeTruthy();
    });
    expect(screen.queryByRole("button", { name: "+ New Sub-Organization" })).toBeNull();
  });

  it("displays PermissionProvenanceBadge on member rows and manages team role bindings", async () => {
    const client = makeMockClient();

    render(
      <AuthProvider client={client} initialSession={ADMIN_SESSION}>
        <OrgProfilePage org="acme/eng/payments" client={client} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText("Payments Engineering")).toBeTruthy();
    });

    // People tab: provenance badges
    fireEvent.click(screen.getByRole("button", { name: /People/i }));
    await waitFor(() => {
      expect(screen.getByText("Inherited from acme/eng")).toBeTruthy();
      expect(screen.getByText("Via team infosec")).toBeTruthy();
    });

    // Teams tab: cross-cutting team role bindings manager
    fireEvent.click(screen.getByRole("button", { name: /Teams/i }));
    await waitFor(() => {
      expect(screen.getByText("InfoSec Auditors")).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("button", { name: "Manage role bindings" }));
    await waitFor(() => {
      expect(screen.getByText("org_clearing")).toBeTruthy();
    });

    // Add a new binding
    fireEvent.change(screen.getByLabelText("Binding target ID"), {
      target: { value: "acme/eng/payments/ledger" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add binding" }));
    await waitFor(() => {
      expect(client.addTeamRoleBinding).toHaveBeenCalledWith("acme/eng/payments", "infosec", {
        target_type: "repo",
        target_id: "acme/eng/payments/ledger",
        role: "read",
      });
    });
    expect(screen.getByText("acme/eng/payments/ledger")).toBeTruthy();

    // Remove the first binding
    const removeButtons = screen.getAllByRole("button", { name: "Remove" });
    fireEvent.click(removeButtons[0]!);
    await waitFor(() => {
      expect(client.deleteTeamRoleBinding).toHaveBeenCalledWith(
        "acme/eng/payments",
        "infosec",
        "trb_1",
      );
    });
  });

  it("renders compact responsive sub-org tiles with ellipsis truncation and wrapping hover/focus tooltip", async () => {
    const longName = "Enterprise Global Real-Time Multi-Region Settlement Infrastructure";
    const longPath = "acme/eng/payments/enterprise-global-real-time-multi-region-settlement-infrastructure";
    const longChildOrg: OrganizationView = {
      ...CHILD_ORG,
      id: "org_long_settlement",
      slug: "enterprise-global-real-time-multi-region-settlement-infrastructure",
      full_path: longPath,
      display_name: longName,
    };

    const client = makeMockClient({
      listOrgChildren: vi.fn().mockResolvedValue([CHILD_ORG, longChildOrg]),
    });

    render(
      <AuthProvider client={client} initialSession={ADMIN_SESSION}>
        <OrgProfilePage org="acme/eng/payments" client={client} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByText(longName)).toBeTruthy();
    });

    // 1. Responsive multi-column grid classes on the sub-org tiles container
    const grid = screen.getByTestId("sub-orgs-grid");
    expect(grid.className).toContain("grid");
    expect(grid.className).toMatch(/grid-cols-\[repeat\(auto-fill,minmax\(/);

    // 2. Ellipsis truncation classes on tile name and @parent/child path
    const nameSpan = screen.getByText(longName);
    expect(nameSpan.className).toContain("truncate");
    const pathEl = screen.getByText(`@${longPath}`);
    expect(pathEl.className).toContain("truncate");
    expect(pathEl.className).toContain("min-w-0");

    // 3. Hover tooltip displays full org name & path with wrapping classes for narrow screens
    const longTileButton = nameSpan.closest("button");
    expect(longTileButton).toBeTruthy();
    expect(longTileButton?.getAttribute("title")).toBe(`${longName} (@${longPath})`);
    const longTileArticle = nameSpan.closest("article");
    expect(longTileArticle).toBeTruthy();

    expect(screen.queryByRole("tooltip")).toBeNull();
    fireEvent.mouseEnter(longTileArticle!);

    const hoverTooltip = screen.getByRole("tooltip");
    expect(hoverTooltip.textContent).toContain(longName);
    expect(hoverTooltip.textContent).toContain(`@${longPath}`);
    expect(hoverTooltip.className).toContain("whitespace-normal");
    expect(hoverTooltip.className).toContain("break-words");
    expect(hoverTooltip.className).toContain("max-w-[min(20rem,calc(100vw-2rem))]");
    expect(longTileButton?.getAttribute("aria-describedby")).toBe(hoverTooltip.id);

    fireEvent.mouseLeave(longTileArticle!);
    expect(screen.queryByRole("tooltip")).toBeNull();

    // 4. Focus tooltip also opens and closes cleanly on blur / Escape
    fireEvent.focus(longTileButton!);
    const focusTooltip = screen.getByRole("tooltip");
    expect(focusTooltip.textContent).toContain(longName);
    expect(longTileButton?.getAttribute("aria-describedby")).toBe(focusTooltip.id);

    fireEvent.keyDown(longTileArticle!, { key: "Escape" });
    expect(screen.queryByRole("tooltip")).toBeNull();
  });
});
