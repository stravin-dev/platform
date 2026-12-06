// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import {
  AuthProvider,
  StravinApiClient,
  type OrgInvitation,
  type OrgMemberView,
  type OrganizationView,
  type SessionUser,
} from "@stravin/ui";
import { OrgProfilePage } from "./OrgProfilePage";
import { PeopleListView } from "./PeopleListView";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const OWNER_SESSION: SessionUser = {
  authenticated: true,
  username: "alice",
  role: "member",
  csrf_token: "csrf-1",
};

const SAMPLE_MEMBERS: OrgMemberView[] = [
  {
    org_id: "org_acme",
    principal_id: "u_1",
    username: "alice",
    display_name: "Alice Chen",
    role: "owner",
    visibility: "public",
    created_at: "2026-01-01T09:15Z",
  },
  {
    org_id: "org_acme",
    principal_id: "u_2",
    username: "bob",
    display_name: "Bob Singh",
    role: "admin",
    visibility: "public",
    created_at: "2026-02-01T09:15Z",
  },
  {
    org_id: "org_acme",
    principal_id: "u_3",
    username: "carol",
    display_name: "Carol Diaz",
    role: "maintainer",
    visibility: "private",
    created_at: "2026-03-01T09:15Z",
  },
];

const SAMPLE_INVITATIONS: OrgInvitation[] = [
  {
    id: "inv_1",
    tenant_id: "stravin-dev",
    org_id: "org_acme",
    email: "dave@acme.dev",
    role: "maintainer",
    invited_by: "u_1",
    status: "pending",
    expires_at: "2026-12-20T09:15Z",
    created_at: "2026-12-01T09:15Z",
  },
  {
    id: "inv_2",
    tenant_id: "stravin-dev",
    org_id: "org_acme",
    email: "erin@acme.dev",
    role: "admin",
    invited_by: "u_1",
    status: "pending",
    expires_at: "2026-12-22T09:15Z",
    created_at: "2026-12-01T14:30Z",
  },
  {
    id: "inv_accepted",
    tenant_id: "stravin-dev",
    org_id: "org_acme",
    email: "accepted@acme.dev",
    role: "read",
    invited_by: "u_1",
    status: "accepted",
    expires_at: "2026-12-25T09:15Z",
    created_at: "2026-11-20T09:15Z",
  },
];

const ACME_ORG: OrganizationView = {
  id: "org_acme",
  tenant_id: "stravin-dev",
  slug: "acme",
  full_path: "acme",
  display_name: "Acme Engineering",
  description: "Platform org",
  verified_domain: "acme.dev",
  domain_verified: true,
  location: "Seattle, WA",
  website_url: "https://acme.dev",
  avatar_url: "",
  pinned_repo_ids: [],
  is_personal: false,
  repo_count: 1,
  member_count: 3,
  team_count: 2,
  created_at: "2026-01-01T09:15Z",
  updated_at: "2026-12-01T09:15Z",
};

function makeClient() {
  return new StravinApiClient({
    fetchImpl: vi.fn<typeof fetch>(async () => jsonResponse({})),
  });
}

describe("PeopleListView (#333)", () => {
  it("renders merged active members and greyed-out pending invitations in Repositories/Organizations list layout", () => {
    const client = makeClient();
    const onSelectMember = vi.fn();
    const onInviteMember = vi.fn();
    const onRevokeInvitation = vi.fn();

    render(
      <AuthProvider client={client} initialSession={OWNER_SESSION}>
        <PeopleListView
          members={SAMPLE_MEMBERS}
          invitations={SAMPLE_INVITATIONS}
          isOwner
          isAdmin
          ownerCount={1}
          onSelectMember={onSelectMember}
          onInviteMember={onInviteMember}
          onRoleChange={vi.fn()}
          onRemoveMember={vi.fn()}
          onRevokeInvitation={onRevokeInvitation}
        />
      </AuthProvider>,
    );

    // 2-column layout grammar: sidebar, top header row, search bar, bordered card + header + single divide-y list
    expect(screen.getByTestId("people-filter-sidebar")).toBeInTheDocument();
    expect(screen.getByTestId("people-header-row")).toBeInTheDocument();
    expect(screen.getByTestId("people-section-heading")).toHaveTextContent("All people");
    expect(screen.getByTestId("people-toolbar")).toBeInTheDocument();
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("5 people");

    const listCard = screen.getByTestId("people-list-card");
    const listEl = listCard.querySelector("ul");
    expect(listEl).not.toBeNull();
    expect(listEl?.className).toContain("divide-y");

    // 3 active members + 2 pending invitations in one merged list (accepted invite excluded)
    const rows = within(listEl!).getAllByRole("listitem");
    expect(rows).toHaveLength(5);
    expect(screen.queryByText("accepted@acme.dev")).not.toBeInTheDocument();

    // Active members appear before pending invitations by default (status sort)
    expect(rows[0]).toHaveAttribute("data-testid", "person-member-row-alice");
    expect(rows[0]).toHaveAttribute("data-person-status", "active");
    expect(rows[3]).toHaveAttribute("data-testid", "person-invite-row-inv_1");
    expect(rows[3]).toHaveAttribute("data-person-status", "pending");

    // Pending invitation row has greyed-out / muted styling and Pending badge
    const inviteRow = screen.getByTestId("person-invite-row-inv_1");
    expect(inviteRow.className).toContain("text-text-muted");
    expect(inviteRow.className).toContain("bg-surface-elevated/20");
    expect(inviteRow.querySelector(".opacity-65")).not.toBeNull();
    expect(inviteRow.querySelector(".grayscale")).not.toBeNull();
    expect(screen.getByTestId("person-invite-badge-inv_1")).toHaveTextContent("Pending");
    expect(within(inviteRow).getByText("dave@acme.dev")).toBeInTheDocument();
    expect(within(inviteRow).getByText(/Expires 2026-12-20/)).toBeInTheDocument();

    // Actions wire through
    fireEvent.click(screen.getByRole("button", { name: "Invite member" }));
    expect(onInviteMember).toHaveBeenCalledTimes(1);

    fireEvent.click(within(inviteRow).getByRole("button", { name: "Revoke" }));
    expect(onRevokeInvitation).toHaveBeenCalledWith("inv_1");

    fireEvent.click(within(screen.getByTestId("person-member-row-bob")).getByText("Bob Singh"));
    expect(onSelectMember).toHaveBeenCalledWith(SAMPLE_MEMBERS[1]);
  });

  it("updates sidebar filter counts, active heading, search results, role filter, and sort order", () => {
    const client = makeClient();

    render(
      <AuthProvider client={client} initialSession={OWNER_SESSION}>
        <PeopleListView
          members={SAMPLE_MEMBERS}
          invitations={SAMPLE_INVITATIONS}
          isOwner
          isAdmin
          ownerCount={1}
          onSelectMember={vi.fn()}
          onInviteMember={vi.fn()}
          onRoleChange={vi.fn()}
          onRemoveMember={vi.fn()}
          onRevokeInvitation={vi.fn()}
        />
      </AuthProvider>,
    );

    const sidebar = screen.getByTestId("people-filter-sidebar");
    expect(within(sidebar).getByRole("button", { name: /All\s*5/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Members\s*3/i })).toBeInTheDocument();
    expect(
      within(sidebar).getByRole("button", { name: /Pending invitations\s*2/i }),
    ).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Owners\s*1/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Admins\s*2/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Maintainers\s*2/i })).toBeInTheDocument();

    // Filter to Pending invitations
    fireEvent.click(within(sidebar).getByRole("button", { name: /Pending invitations/i }));
    expect(screen.getByTestId("people-section-heading")).toHaveTextContent("Pending invitations");
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("2 of 5 people");
    expect(screen.queryByTestId("person-member-row-alice")).not.toBeInTheDocument();
    expect(screen.getByTestId("person-invite-row-inv_1")).toBeInTheDocument();
    expect(screen.getByTestId("person-invite-row-inv_2")).toBeInTheDocument();

    // Clear filters brings back all 5
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(screen.getByTestId("people-section-heading")).toHaveTextContent("All people");
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("5 people");

    // Search filters across both active members and pending invitations
    const searchInput = screen.getByRole("searchbox", { name: "Find a member or invitation" });
    fireEvent.change(searchInput, { target: { value: "erin@acme.dev" } });
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("1 of 5 people");
    expect(screen.getByTestId("person-invite-row-inv_2")).toBeInTheDocument();
    expect(screen.queryByTestId("person-member-row-alice")).not.toBeInTheDocument();

    // Unmatched search shows EmptyState with Clear filters
    fireEvent.change(searchInput, { target: { value: "nobody-matches" } });
    expect(screen.getByText("No matching people")).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("5 people");

    // Sort by Role puts Owner first, then Admins (active before pending), then Maintainers
    fireEvent.click(screen.getByRole("button", { name: "Sort people" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Role" }));
    const listEl = screen.getByTestId("people-list-card").querySelector("ul")!;
    const sortedRows = within(listEl).getAllByRole("listitem");
    expect(sortedRows.map((el) => el.getAttribute("data-testid"))).toEqual([
      "person-member-row-alice", // owner
      "person-member-row-bob", // admin (active)
      "person-invite-row-inv_2", // admin (pending)
      "person-member-row-carol", // maintainer (active)
      "person-invite-row-inv_1", // maintainer (pending)
    ]);

    // Role SelectMenu filters to Admin (both active Bob and pending Erin)
    fireEvent.click(screen.getByRole("button", { name: "Filter by role" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Admin" }));
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("2 of 5 people");
    expect(screen.getByTestId("person-member-row-bob")).toBeInTheDocument();
    expect(screen.getByTestId("person-invite-row-inv_2")).toBeInTheDocument();
  });

  it("hides pending invitations and Invite member CTA for non-admin viewers", () => {
    const client = makeClient();

    render(
      <AuthProvider client={client} initialSession={{ authenticated: false }}>
        <PeopleListView
          members={SAMPLE_MEMBERS}
          invitations={SAMPLE_INVITATIONS}
          isOwner={false}
          isAdmin={false}
          onSelectMember={vi.fn()}
          onInviteMember={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(screen.queryByRole("button", { name: /Pending invitations/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Invite member" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("person-invite-row-inv_1")).not.toBeInTheDocument();
    expect(screen.getByTestId("people-list-header")).toHaveTextContent("3 people");
  });

  it("renders Overview People card without View all link while rendering PeopleListView on People tab", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) return jsonResponse(OWNER_SESSION);
      if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(ACME_ORG);
      if (url.includes("/api/v1/orgs/acme/repos")) return jsonResponse({ repositories: [] });
      if (url.endsWith("/api/v1/orgs/acme/members")) return jsonResponse({ members: SAMPLE_MEMBERS });
      if (url.endsWith("/api/v1/orgs/acme/teams")) return jsonResponse({ teams: [] });
      if (url.endsWith("/api/v1/orgs/acme/invitations")) {
        return jsonResponse({ invitations: SAMPLE_INVITATIONS });
      }
      if (url.endsWith("/api/v1/orgs/acme/children")) return jsonResponse({ organizations: [] });
      if (url.includes("/api/v1/orgs/acme/pulls")) return jsonResponse({ pull_requests: [] });
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    const { rerender } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="overview" client={client} />
      </AuthProvider>,
    );

    // Overview People card shows heading "People", count "3", member avatar buttons, role summary, and no "View all" link
    const peopleCard = await screen.findByRole("region", { name: "People" });
    expect(within(peopleCard).getByRole("heading", { name: "People" })).toBeInTheDocument();
    expect(within(peopleCard).getByText("3")).toBeInTheDocument();
    expect(within(peopleCard).queryByText(/View all/i)).not.toBeInTheDocument();
    expect(within(peopleCard).queryByRole("button", { name: /View all/i })).not.toBeInTheDocument();
    expect(within(peopleCard).getByTitle("Alice Chen (@alice)")).toBeInTheDocument();
    expect(
      within(peopleCard).getByText("2 Owners · 1 Maintainer · 0 Members · 2 Teams"),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Verified Domain/i)).not.toBeInTheDocument();
    expect(screen.queryByTestId("people-filter-sidebar")).not.toBeInTheDocument();
    expect(screen.queryByText("dave@acme.dev")).not.toBeInTheDocument();

    // Switching to People tab renders redesigned PeopleListView
    rerender(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="people" client={client} />
      </AuthProvider>,
    );
    await waitFor(() => {
      expect(screen.getByTestId("people-filter-sidebar")).toBeInTheDocument();
    });
    expect(screen.getByTestId("person-member-row-alice")).toBeInTheDocument();
    expect(screen.getByTestId("person-invite-row-inv_1")).toBeInTheDocument();
  });

  it("reconciles People card role breakdown with header total for standard-member-only orgs (#412)", async () => {
    const soloMemberOrg: OrganizationView = {
      ...ACME_ORG,
      member_count: 1,
      team_count: 0,
    };
    const soloMembers: OrgMemberView[] = [
      {
        org_id: "org_acme",
        principal_id: "u_solo",
        username: "sam",
        display_name: "Sam Patel",
        role: "member",
        visibility: "public",
        created_at: "2026-04-01T09:15Z",
      },
    ];
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) return jsonResponse(OWNER_SESSION);
      if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(soloMemberOrg);
      if (url.includes("/api/v1/orgs/acme/repos")) return jsonResponse({ repositories: [] });
      if (url.endsWith("/api/v1/orgs/acme/members")) return jsonResponse({ members: soloMembers });
      if (url.endsWith("/api/v1/orgs/acme/teams")) return jsonResponse({ teams: [] });
      if (url.endsWith("/api/v1/orgs/acme/invitations")) return jsonResponse({ invitations: [] });
      if (url.endsWith("/api/v1/orgs/acme/children")) return jsonResponse({ organizations: [] });
      if (url.includes("/api/v1/orgs/acme/pulls")) return jsonResponse({ pull_requests: [] });
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="overview" client={client} />
      </AuthProvider>,
    );

    const peopleCard = await screen.findByRole("region", { name: "People" });
    expect(within(peopleCard).getByText("1")).toBeInTheDocument();
    expect(
      within(peopleCard).getByText("0 Owners · 0 Maintainers · 1 Member · 0 Teams"),
    ).toBeInTheDocument();
  });

  it("reconciles People card role breakdown with header total for mixed roles (#412)", async () => {
    const mixedOrg: OrganizationView = {
      ...ACME_ORG,
      member_count: 4,
      team_count: 1,
    };
    const mixedMembers: OrgMemberView[] = [
      {
        org_id: "org_acme",
        principal_id: "u_1",
        username: "alice",
        display_name: "Alice Chen",
        role: "owner",
        visibility: "public",
        created_at: "2026-01-01T09:15Z",
      },
      {
        org_id: "org_acme",
        principal_id: "u_2",
        username: "carol",
        display_name: "Carol Diaz",
        role: "maintainer",
        visibility: "public",
        created_at: "2026-02-01T09:15Z",
      },
      {
        org_id: "org_acme",
        principal_id: "u_3",
        username: "sam",
        display_name: "Sam Patel",
        role: "member",
        visibility: "public",
        created_at: "2026-03-01T09:15Z",
      },
      {
        org_id: "org_acme",
        principal_id: "u_4",
        username: "zoe",
        display_name: "Zoe Lin",
        role: "read",
        visibility: "public",
        created_at: "2026-04-01T09:15Z",
      },
    ];
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) return jsonResponse(OWNER_SESSION);
      if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(mixedOrg);
      if (url.includes("/api/v1/orgs/acme/repos")) return jsonResponse({ repositories: [] });
      if (url.endsWith("/api/v1/orgs/acme/members")) return jsonResponse({ members: mixedMembers });
      if (url.endsWith("/api/v1/orgs/acme/teams")) return jsonResponse({ teams: [] });
      if (url.endsWith("/api/v1/orgs/acme/invitations")) return jsonResponse({ invitations: [] });
      if (url.endsWith("/api/v1/orgs/acme/children")) return jsonResponse({ organizations: [] });
      if (url.includes("/api/v1/orgs/acme/pulls")) return jsonResponse({ pull_requests: [] });
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="acme" initialTab="overview" client={client} />
      </AuthProvider>,
    );

    const peopleCard = await screen.findByRole("region", { name: "People" });
    expect(within(peopleCard).getByText("4")).toBeInTheDocument();
    expect(
      within(peopleCard).getByText("1 Owner · 1 Maintainer · 2 Members · 1 Team"),
    ).toBeInTheDocument();
  });
});

describe("PeopleListView member row controls (#337)", () => {
  const SOLE_OWNER_MSG = "Promote another member to Owner before demoting or leaving";

  it("renders zero native <select> elements and changes member role via SelectMenu", () => {
    const client = makeClient();
    const onRoleChange = vi.fn();

    const { container } = render(
      <AuthProvider client={client} initialSession={OWNER_SESSION}>
        <PeopleListView
          members={SAMPLE_MEMBERS}
          invitations={SAMPLE_INVITATIONS}
          isOwner
          isAdmin
          ownerCount={1}
          onSelectMember={vi.fn()}
          onRoleChange={onRoleChange}
          onRemoveMember={vi.fn()}
        />
      </AuthProvider>,
    );

    expect(container.querySelectorAll("select")).toHaveLength(0);

    const bobRow = screen.getByTestId("person-member-row-bob");
    const roleTrigger = within(bobRow).getByRole("button", { name: "Role for bob" });
    expect(roleTrigger).toHaveAttribute("aria-haspopup", "menu");
    expect(roleTrigger).not.toBeDisabled();

    fireEvent.click(roleTrigger);
    fireEvent.click(within(bobRow).getByRole("menuitemradio", { name: "Owner" }));

    expect(onRoleChange).toHaveBeenCalledTimes(1);
    expect(onRoleChange).toHaveBeenCalledWith(SAMPLE_MEMBERS[1], "owner");
  });

  it("shows sole-owner message only as a tooltip on disabled Leave button, never as inline helper text", () => {
    const client = makeClient();

    render(
      <AuthProvider client={client} initialSession={OWNER_SESSION}>
        <PeopleListView
          members={SAMPLE_MEMBERS}
          isOwner
          isAdmin
          ownerCount={1}
          onSelectMember={vi.fn()}
          onRoleChange={vi.fn()}
          onRemoveMember={vi.fn()}
        />
      </AuthProvider>,
    );

    const aliceRow = screen.getByTestId("person-member-row-alice");

    // No inline <p> helper text rendered in the row
    expect(aliceRow.querySelector("p")).toBeNull();

    // Sole-owner role SelectMenu and Leave button are both disabled
    const roleTrigger = within(aliceRow).getByRole("button", { name: "Role for alice" });
    const leaveBtn = within(aliceRow).getByRole("button", { name: "Leave organization" });
    expect(roleTrigger).toBeDisabled();
    expect(leaveBtn).toBeDisabled();

    // Tooltip wrapper carries native title and hidden-until-hover role="tooltip"
    const tooltipWrapper = within(aliceRow).getByTestId("sole-owner-leave-tooltip-trigger-alice");
    expect(tooltipWrapper).toHaveAttribute("title", SOLE_OWNER_MSG);
    expect(tooltipWrapper).toContainElement(leaveBtn);

    const tooltip = within(tooltipWrapper).getByRole("tooltip");
    expect(tooltip).toHaveTextContent(SOLE_OWNER_MSG);
    expect(tooltip.className).toContain("invisible");
    expect(tooltip.className).toContain("group-hover/leave:visible");
  });

  it("matches h-8 height and items-center vertical alignment between SelectMenu trigger and Leave/Remove buttons", () => {
    const client = makeClient();

    render(
      <AuthProvider client={client} initialSession={OWNER_SESSION}>
        <PeopleListView
          members={SAMPLE_MEMBERS}
          isOwner
          isAdmin
          ownerCount={1}
          onSelectMember={vi.fn()}
          onRoleChange={vi.fn()}
          onRemoveMember={vi.fn()}
        />
      </AuthProvider>,
    );

    const aliceActions = screen.getByTestId("person-member-actions-alice");
    expect(aliceActions.className).toContain("items-center");
    const aliceRoleTrigger = within(aliceActions).getByRole("button", { name: "Role for alice" });
    const aliceLeaveBtn = within(aliceActions).getByRole("button", { name: "Leave organization" });
    expect(aliceRoleTrigger.className).toContain("h-8");
    expect(aliceLeaveBtn.className).toContain("h-8");

    const bobActions = screen.getByTestId("person-member-actions-bob");
    expect(bobActions.className).toContain("items-center");
    const bobRoleTrigger = within(bobActions).getByRole("button", { name: "Role for bob" });
    const bobRemoveBtn = within(bobActions).getByRole("button", { name: "Remove" });
    expect(bobRoleTrigger.className).toContain("h-8");
    expect(bobRemoveBtn.className).toContain("h-8");
  });
});
