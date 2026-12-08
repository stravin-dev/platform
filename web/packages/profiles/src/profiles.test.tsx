import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type OrgMemberView,
  type OrgTeamView,
  type OrganizationView,
  type RepositoryItem,
  type UserContributionsView,
  type UserProfileView,
} from "@stravin/ui";
import {
  ContributionHeatmap,
  CreateOrgPage,
  OrgProfilePage,
  SubOrgListRow,
  UserProfilePage,
  intensityLevel,
} from "./index";
import { RepositoriesListView } from "./RepositoriesListView";

const SAMPLE_REPOS: RepositoryItem[] = [
  {
    id: "repo-core",
    tenant_id: "stravin-dev",
    owner_type: "org",
    owner_slug: "stravin-dev",
    name: "core",
    full_name: "stravin-dev/core",
    description: "High-throughput multi-region Git storage engine.",
    topics: ["git-engine", "go"],
    license_spdx: "Apache-2.0",
    homepage_url: "https://stravin.dev/docs/core",
    visibility: "public",
    default_branch: "main",
    languages: { Go: 88400, Shell: 6800 },
    latest_release_tag: "v1.12.1",
    release_count: 18,
    star_count: 120,
    watch_count: 14,
    open_pr_count: 14,
    ci_status: "passing",
    updated_at: "2026-11-27T12:00:00Z",
    created_at: "2026-01-01T00:00:00Z",
  },
  {
    id: "repo-platform",
    tenant_id: "stravin-dev",
    owner_type: "org",
    owner_slug: "stravin-dev",
    name: "platform",
    full_name: "stravin-dev/platform",
    description: "Stravin Web SPA, Go BFF, Review, Gate, and Auth.",
    topics: ["typescript", "go"],
    license_spdx: "Apache-2.0",
    homepage_url: "",
    visibility: "public",
    default_branch: "main",
    languages: { TypeScript: 45000, Go: 30000 },
    release_count: 4,
    star_count: 85,
    watch_count: 10,
    open_pr_count: 6,
    ci_status: "running",
    updated_at: "2026-11-26T12:00:00Z",
    created_at: "2026-02-01T00:00:00Z",
  },
];

const SAMPLE_USER: UserProfileView = {
  principal_id: "u_1",
  tenant_id: "stravin-dev",
  username: "benwart",
  display_name: "Ben Wart",
  bio: "Building Stravin — high-throughput multi-region Git storage.",
  company: "Stravin (@stravin-dev)",
  location: "Portland, Oregon",
  website_url: "https://stravin.dev",
  avatar_url: "",
  pinned_repo_ids: ["repo-core", "repo-platform"],
  follower_count: 142,
  following_count: 38,
  is_following: false,
  ssh_signing_verified: true,
  gpg_signing_verified: true,
  commit_signing_verified: true,
  organizations: [
    {
      org_id: "org_1",
      slug: "stravin-dev",
      display_name: "Stravin",
      domain_verified: true,
      role: "admin",
      visibility: "public",
    },
  ],
  updated_at: "2026-11-27T12:00:00Z",
};

const SAMPLE_CONTRIBS: UserContributionsView = {
  username: "benwart",
  from: "2025-11-28",
  to: "2026-11-27",
  total_contributions: 1428,
  days: [
    {
      day: "2026-11-26",
      commit_count: 8,
      pr_count: 2,
      review_count: 1,
      merge_count: 1,
      total_count: 12,
    },
    {
      day: "2026-11-25",
      commit_count: 3,
      pr_count: 0,
      review_count: 1,
      merge_count: 0,
      total_count: 4,
    },
  ],
};

const SAMPLE_ORG: OrganizationView = {
  id: "org_1",
  tenant_id: "stravin-dev",
  slug: "stravin-dev",
  display_name: "Stravin",
  description: "High-throughput, multi-region Git hosting and developer platform.",
  verified_domain: "stravin.dev",
  domain_verified: true,
  location: "Portland, Oregon",
  website_url: "https://stravin.dev",
  avatar_url: "",
  pinned_repo_ids: ["repo-core", "repo-platform"],
  member_count: 6,
  team_count: 3,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-11-27T12:00:00Z",
};

const SAMPLE_MEMBERS: OrgMemberView[] = [
  {
    org_id: "org_1",
    principal_id: "u_1",
    username: "benwart",
    display_name: "Ben Wart",
    role: "admin",
    visibility: "public",
    created_at: "2026-01-01T00:00:00Z",
  },
  {
    org_id: "org_1",
    principal_id: "u_2",
    username: "elena",
    display_name: "Elena Lin",
    role: "write",
    visibility: "public",
    created_at: "2026-02-01T00:00:00Z",
  },
];

const SAMPLE_TEAMS: OrgTeamView[] = [
  {
    id: "team_1",
    org_id: "org_1",
    slug: "core-engine",
    name: "Core Engine",
    description: "Storage and packfile maintainers.",
    member_count: 4,
    created_at: "2026-01-15T00:00:00Z",
  },
];

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("ContributionHeatmap", () => {
  it("maps contribution counts to the 5-step Strata Teal / Glacier Mint ramp", () => {
    expect(intensityLevel(0)).toBe(0);
    expect(intensityLevel(1)).toBe(1);
    expect(intensityLevel(4)).toBe(2);
    expect(intensityLevel(7)).toBe(3);
    expect(intensityLevel(12)).toBe(4);
  });

  it("renders a 52-week (364-cell) grid with total contribution count", () => {
    const { container } = render(
      <ContributionHeatmap
        totalContributions={1428}
        days={SAMPLE_CONTRIBS.days}
        to="2026-11-27"
      />,
    );

    expect(screen.getByText(/1,428 contributions in the last year/i)).toBeInTheDocument();
    const cells = container.querySelectorAll('[role="gridcell"]');
    expect(cells).toHaveLength(364);

    const activeCell = container.querySelector('[data-date="2026-11-26"]');
    expect(activeCell).toHaveAttribute("data-level", "4");
    expect((activeCell as HTMLElement).style.backgroundColor).toBe("var(--color-heatmap-4)");

    const emptyCell = container.querySelector('[data-date="2026-11-27"]');
    expect(emptyCell).toHaveAttribute("data-level", "0");
    expect((emptyCell as HTMLElement).style.backgroundColor).toBe("var(--color-heatmap-0)");

    for (let i = 0; i < 5; i += 1) {
      const swatch = container.querySelector(`[data-heatmap-legend="${i}"]`);
      expect(swatch).not.toBeNull();
      expect((swatch as HTMLElement).style.backgroundColor).toBe(`var(--color-heatmap-${i})`);
    }
  });
});

describe("UserProfilePage", () => {
  it("renders left profile rail, pinned repos, heatmap, and follow toggle for other users", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "alice", role: "read" });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(SAMPLE_USER);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      if (url.endsWith("/api/v1/users/benwart/follow") && init?.method === "POST") {
        return jsonResponse({ following: true, follower_count: 143 });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(await screen.findByText("Ben Wart")).toBeInTheDocument();
    expect(screen.getByText("@benwart")).toBeInTheDocument();
    expect(screen.queryByText(/Pronouns/i)).not.toBeInTheDocument();
    expect(screen.getByText("GPG & SSH Commit Signing")).toBeInTheDocument();
    expect(screen.getByText("stravin-dev/core")).toBeInTheDocument();
    expect(screen.getByText(/1,428 contributions in the last year/i)).toBeInTheDocument();

    // Follow button toggles state and increments follower count
    const followBtn = screen.getByRole("button", { name: "Follow" });
    fireEvent.click(followBtn);
    expect(await screen.findByRole("button", { name: "Following" })).toBeInTheDocument();
    expect(within(screen.getByTestId("user-profile-header")).getByText("143")).toBeInTheDocument();

    // No duplicate in-page user tab bar (tabs live in shell header)
    expect(screen.queryByRole("navigation", { name: "User profile sections" })).toBeNull();

    // Switching to Repositories tab via "View all" allows filtering and sorting via custom SelectMenu
    fireEvent.click(screen.getByRole("button", { name: /View all \(2\)/i }));
    expect(onNavigate).toHaveBeenCalledWith("/benwart?tab=repositories");
    const searchInput = screen.getByLabelText("Find a repository");
    fireEvent.change(searchInput, { target: { value: "core" } });
    expect(screen.getByText("core")).toBeInTheDocument();
    expect(screen.queryByText("platform")).not.toBeInTheDocument();

    fireEvent.change(searchInput, { target: { value: "" } });
    const langTrigger = screen.getByRole("button", { name: "Filter by language" });
    fireEvent.click(langTrigger);
    fireEvent.click(
      within(screen.getByRole("menu", { name: "Select language" })).getByRole(
        "menuitemradio",
        { name: "TypeScript" },
      ),
    );
    expect(screen.getByText("platform")).toBeInTheDocument();
    expect(screen.queryByText("core")).not.toBeInTheDocument();

    const sortTrigger = screen.getByRole("button", { name: "Sort repositories" });
    fireEvent.click(sortTrigger);
    fireEvent.click(
      within(screen.getByRole("menu", { name: "Select order" })).getByRole(
        "menuitemradio",
        { name: "Stars" },
      ),
    );
    expect(sortTrigger).toHaveTextContent("Stars");
  });

  it("opens Edit profile modal for self and saves PATCH updates", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/users/benwart") && init?.method === "PATCH") {
        const body = JSON.parse(String(init.body)) as { bio?: string };
        return jsonResponse({ ...SAMPLE_USER, bio: body.bio ?? SAMPLE_USER.bio });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(SAMPLE_USER);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} />
      </AuthProvider>,
    );

    const editBtn = await screen.findByRole("button", { name: "Edit profile" });
    fireEvent.click(editBtn);

    const bioInput = await screen.findByLabelText("Bio");
    expect(screen.queryByLabelText(/Pronouns/i)).not.toBeInTheDocument();
    fireEvent.change(bioInput, { target: { value: "Updated principal bio" } });
    fireEvent.click(screen.getByRole("button", { name: "Save profile" }));

    await waitFor(() => {
      expect(screen.getByText("Updated principal bio")).toBeInTheDocument();
    });
  });

  it("renders nested organization full_path with OrgPathLabel and navigates to /o/ path", async () => {
    const userWithNestedOrg: UserProfileView = {
      ...SAMPLE_USER,
      organizations: [
        ...SAMPLE_USER.organizations,
        {
          org_id: "org_2",
          slug: "world",
          full_path: "hello/world",
          display_name: "World Sub-org",
          domain_verified: false,
          role: "owner",
          visibility: "public",
        },
      ],
    };

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(userWithNestedOrg);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: [] });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const nestedOrgButton = (await screen.findByTitle("hello/world")).closest("button");
    expect(nestedOrgButton).not.toBeNull();
    expect(nestedOrgButton?.querySelector("span.font-normal.text-text-muted")).toHaveTextContent(
      "hello/",
    );
    expect(nestedOrgButton?.querySelector("wbr")).not.toBeNull();
    expect(nestedOrgButton?.querySelector("span.font-semibold")).toHaveTextContent("world");

    fireEvent.click(nestedOrgButton!);
    expect(onNavigate).toHaveBeenCalledWith("/hello/world");
  });

  it("renders graceful empty state when user is not seeded (404)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <UserProfilePage username="ghost" client={client} />
      </AuthProvider>,
    );

    expect(await screen.findByText("User @ghost not found")).toBeInTheDocument();
  });

  it("renders compact 56px circular avatar in the top identity header with initials fallback (#485)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse({ ...SAMPLE_USER, avatar_url: "" });
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: [] });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} />
      </AuthProvider>,
    );

    const header = await screen.findByTestId("user-profile-header");
    const avatarImg = within(header).getByRole("img", { name: "Ben Wart avatar" });
    expect(avatarImg).toHaveAttribute("src", "/api/v1/avatars/users/benwart");
    expect(avatarImg).toHaveClass(
      "h-14",
      "w-14",
      "shrink-0",
      "rounded-full",
      "object-cover",
    );

    // Image load error falls back to initials with matching compact 56px sizing
    fireEvent.error(avatarImg);
    const fallback = within(header).getByRole("img", { name: "Ben Wart avatar" });
    expect(fallback.tagName).toBe("SPAN");
    expect(fallback).toHaveTextContent("BW");
    expect(fallback).toHaveClass(
      "h-14",
      "w-14",
      "shrink-0",
      "rounded-full",
      "text-base",
    );
  });

  it("renders custom uploaded image avatar in the compact top header without distortion (#485)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse({
          ...SAMPLE_USER,
          avatar_url: "https://avatars.stravin.dev/benwart.png",
        });
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: [] });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} />
      </AuthProvider>,
    );

    const header = await screen.findByTestId("user-profile-header");
    const avatarImg = within(header).getByRole("img", { name: "Ben Wart avatar" });
    expect(avatarImg).toHaveAttribute("src", "https://avatars.stravin.dev/benwart.png");
    expect(avatarImg).toHaveClass(
      "h-14",
      "w-14",
      "shrink-0",
      "rounded-full",
      "object-cover",
    );
  });
});

describe("OrgProfilePage", () => {
  it("renders pinned repos, filterable repo list, and right rail without in-page org header or duplicate tab bar", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    const { container } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    expect(await screen.findByText("Top Languages")).toBeInTheDocument();
    expect(container.querySelector("header")).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Organization sections" })).toBeNull();
    expect(screen.getByText("Run: Passing")).toBeInTheDocument();

    // Right column: Verified Domain & Auth box is removed; People box keeps heading, count, and avatars without "View all"
    expect(screen.queryByText(/Verified Domain/i)).not.toBeInTheDocument();
    expect(screen.queryByText("DNS Verified")).not.toBeInTheDocument();
    expect(screen.queryByText("Unverified")).not.toBeInTheDocument();
    const peopleCard = screen.getByRole("region", { name: "People" });
    expect(within(peopleCard).getByRole("heading", { name: "People" })).toBeInTheDocument();
    expect(within(peopleCard).getByText("6")).toBeInTheDocument();
    expect(within(peopleCard).getByTitle("Ben Wart (@benwart)")).toBeInTheDocument();
    expect(within(peopleCard).getByTitle("Elena Lin (@elena)")).toBeInTheDocument();
    expect(within(peopleCard).queryByText(/View all/i)).not.toBeInTheDocument();
    expect(within(peopleCard).queryByRole("button", { name: /View all/i })).not.toBeInTheDocument();

    // Filter repos by language using custom SelectMenu
    const langTrigger = screen.getByRole("button", { name: "Filter by language" });
    fireEvent.click(langTrigger);
    fireEvent.click(
      within(screen.getByRole("menu", { name: "Select language" })).getByRole(
        "menuitemradio",
        { name: "TypeScript" },
      ),
    );
    expect(screen.getByText("Run: Active")).toBeInTheDocument();
    expect(screen.queryByText("Run: Passing")).not.toBeInTheDocument();
  });

  it("falls back to Overview when an unsupported initialTab is provided (#305)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <OrgProfilePage
          org="stravin-dev"
          initialTab={"teams" as never}
          client={client}
        />
      </AuthProvider>,
    );

    expect(await screen.findByText("Pinned Repositories")).toBeInTheDocument();
    expect(screen.queryByText("Core Engine")).not.toBeInTheDocument();
  });

  it("uses full_path when deleting a nested sub-org", async () => {
    const nestedOrg: OrganizationView = {
      ...SAMPLE_ORG,
      id: "org_sub_1",
      slug: "world",
      full_path: "hello/world",
      display_name: "World Sub-Org",
      depth: 1,
    };
    const ownerMembers: OrgMemberView[] = [
      {
        ...SAMPLE_MEMBERS[0]!,
        org_id: "org_sub_1",
        role: "owner",
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "owner" });
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld") && init?.method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld")) {
        return jsonResponse(nestedOrg);
      }
      if (url.includes("/api/v1/orgs/hello%2Fworld/repos")) {
        return jsonResponse({ repositories: [] });
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld/members")) {
        return jsonResponse({ members: ownerMembers });
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld/teams")) {
        return jsonResponse({ teams: [] });
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.endsWith("/api/v1/orgs/hello%2Fworld/children")) {
        return jsonResponse({ children: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const deleteOrgSpy = vi.spyOn(client, "deleteOrg");
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <OrgProfilePage
          org="hello/world"
          initialTab="settings"
          client={client}
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const dangerZone = await screen.findByRole("region", { name: "Danger Zone" });
    expect(dangerZone).toHaveTextContent("@hello/world");

    fireEvent.click(
      within(dangerZone).getByRole("button", { name: "Delete this organization" }),
    );

    const confirmInput = screen.getByLabelText("Confirm organization slug");
    fireEvent.change(confirmInput, { target: { value: "hello/world" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete organization" }));

    await waitFor(() => {
      expect(deleteOrgSpy).toHaveBeenCalledWith("hello/world", "hello/world");
    });
  });

  it("blocks and strips '/' in sub-organization and settings display name inputs", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const { rerender } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="organizations" client={client} />
      </AuthProvider>,
    );

    // Open sub-org creation form on Organizations tab
    const newSubOrgButtons = await screen.findAllByRole("button", { name: "New sub-organization" });
    fireEvent.click(newSubOrgButtons[0]!);
    const subSlugInput = screen.getByPlaceholderText("payments") as HTMLInputElement;
    const subNameInput = screen.getByPlaceholderText("Payments Engineering") as HTMLInputElement;

    expect(fireEvent.keyDown(subSlugInput, { key: "/" })).toBe(false);

    fireEvent.change(subSlugInput, { target: { value: "pay/ments" } });
    expect(subSlugInput.value).toBe("payments");
    expect(
      screen.getByText('"/" is reserved for nested organization paths and cannot be used here.'),
    ).toBeInTheDocument();

    fireEvent.change(subNameInput, { target: { value: "Pay / Ments" } });
    expect(subNameInput.value).toBe("Pay  Ments");

    // Switch to Settings tab via initialTab prop and test Display name input
    rerender(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="settings" client={client} />
      </AuthProvider>,
    );
    const editNameInput = (await screen.findByLabelText("Display name")) as HTMLInputElement;
    expect(fireEvent.keyDown(editNameInput, { key: "/" })).toBe(false);

    fireEvent.change(editNameInput, { target: { value: "Stravin / Core" } });
    expect(editNameInput.value).toBe("Stravin  Core");
    expect(
      screen.getByText('"/" is reserved for nested organization paths and cannot be used here.'),
    ).toBeInTheDocument();
  });
});

describe("CreateOrgPage slash blocking", () => {
  it("blocks '/' keydown, strips pasted '/' in slug and display name, and shows hint", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <CreateOrgPage client={client} />
      </AuthProvider>,
    );

    const slugInput = (await screen.findByLabelText("Organization slug")) as HTMLInputElement;
    const displayNameInput = screen.getByLabelText("Display name") as HTMLInputElement;

    expect(fireEvent.keyDown(slugInput, { key: "/" })).toBe(false);

    fireEvent.change(slugInput, { target: { value: "acme/payments" } });
    expect(slugInput.value).toBe("acmepayments");

    expect(fireEvent.keyDown(displayNameInput, { key: "/" })).toBe(false);

    fireEvent.change(displayNameInput, { target: { value: "Acme / Payments" } });
    expect(displayNameInput.value).toBe("Acme  Payments");

    const hints = screen.getAllByText(
      '"/" is reserved for nested organization paths and cannot be used here.',
    );
    expect(hints.length).toBeGreaterThanOrEqual(2);
  });

  it("navigates to bare /{username} (not /u/{username}) when clicking an org member (#94)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const memberAvatarBtn = await screen.findByTitle("Ben Wart (@benwart)");
    fireEvent.click(memberAvatarBtn);
    expect(onNavigate).toHaveBeenCalledWith("/benwart");
  });

  it("omits in-page org header, duplicate tab bar, and Switch settings context across org tabs (#287)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      if (url.includes("/pulls")) {
        return jsonResponse({ pull_requests: [] });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    const { container, rerender } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const repoSection = await screen.findByRole("region", { name: "Organization repositories" });
    expect(container.querySelector("header")).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Organization sections" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Switch settings context/i })).toBeNull();

    // New repository primary CTA lives cleanly inside the Repositories toolbar
    const newRepoBtn = within(repoSection).getByRole("button", { name: "New repository" });
    fireEvent.click(newRepoBtn);
    expect(onNavigate).toHaveBeenCalledWith("/new?owner=stravin-dev&returnTo=%2Fstravin-dev");

    // Switching across tabs via initialTab never renders an in-page org header, duplicate tab bar, or context switcher
    for (const nextTab of ["repositories", "pulls", "people"] as const) {
      rerender(
        <AuthProvider client={client}>
          <OrgProfilePage
            org="stravin-dev"
            initialTab={nextTab}
            client={client}
            onNavigate={onNavigate}
          />
        </AuthProvider>,
      );
      expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
      expect(screen.queryByRole("navigation", { name: "Organization sections" })).toBeNull();
      expect(screen.queryByRole("button", { name: /Switch settings context/i })).toBeNull();
    }

    // Invite member remains cleanly accessible inside the People tab
    rerender(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="people" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );
    expect(screen.getByRole("button", { name: "Invite member" })).toBeInTheDocument();
  });

  it("renders unified RepositoriesListView with 9 left-sidebar filters on OrgProfilePage Repositories tab (#300)", async () => {
    const richRepos: RepositoryItem[] = [
      {
        ...SAMPLE_REPOS[0]!,
        contributed_by_me: true,
        permissions: { admin: true },
      },
      {
        ...SAMPLE_REPOS[1]!,
        contributed_by_me: false,
        permissions: { admin: false },
        is_template: true,
      },
      {
        id: "repo-fork",
        tenant_id: "stravin-dev",
        owner_type: "org",
        owner_slug: "stravin-dev",
        name: "forked-lib",
        full_name: "stravin-dev/forked-lib",
        description: "Forked upstream dependency.",
        topics: ["rust"],
        license_spdx: "MIT",
        homepage_url: "",
        visibility: "private",
        default_branch: "main",
        languages: { Rust: 25000 },
        release_count: 0,
        star_count: 250,
        watch_count: 3,
        open_pr_count: 1,
        ci_status: "failing",
        updated_at: "2026-11-28T12:00:00Z",
        created_at: "2026-03-01T00:00:00Z",
        is_fork: true,
        contributors: ["elena"],
        permissions: { admin: true },
      },
      {
        id: "repo-archived",
        tenant_id: "stravin-dev",
        owner_type: "org",
        owner_slug: "stravin-dev",
        name: "legacy-cli",
        full_name: "stravin-dev/legacy-cli",
        description: "Archived CLI tool.",
        topics: ["go"],
        license_spdx: "Apache-2.0",
        homepage_url: "",
        visibility: "public",
        default_branch: "main",
        languages: { Go: 9000 },
        release_count: 2,
        star_count: 5,
        watch_count: 1,
        open_pr_count: 0,
        ci_status: "passing",
        updated_at: "2026-11-20T12:00:00Z",
        created_at: "2025-06-01T00:00:00Z",
        archived: true,
        contributors: ["benwart"],
        permissions: { admin: false },
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: richRepos });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <OrgProfilePage
          org="stravin-dev"
          initialTab="repositories"
          client={client}
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const repoSection = await screen.findByRole("region", { name: "Organization repositories" });
    expect(repoSection.querySelectorAll("select")).toHaveLength(0);
    expect(repoSection).toHaveClass("@container", "relative", "w-full", "min-w-0");
    expect(repoSection.querySelector(".grid")).toHaveClass(
      "grid",
      "w-full",
      "min-w-0",
      "gap-6",
      "@4xl:grid-cols-[220px_minmax(0,1fr)]",
    );

    // All 9 left-column sidebar filters render in exact order with counts and PR-page styling
    const sidebar = within(repoSection).getByTestId("repos-filter-sidebar");
    const expectedSidebarItems: Array<{ label: string; count: string }> = [
      { label: "All", count: "4" },
      { label: "Contributed by me", count: "2" },
      { label: "Admin access", count: "2" },
      { label: "Public", count: "3" },
      { label: "Private", count: "1" },
      { label: "Sources", count: "3" },
      { label: "Forks", count: "1" },
      { label: "Archived", count: "1" },
      { label: "Templates", count: "1" },
    ];
    const sidebarButtons = within(sidebar).getAllByRole("button");
    expect(sidebarButtons).toHaveLength(9);
    expectedSidebarItems.forEach(({ label, count }, idx) => {
      expect(sidebarButtons[idx]).toHaveTextContent(label);
      expect(sidebarButtons[idx]).toHaveTextContent(count);
    });
    expect(sidebarButtons[0]).toHaveAttribute("aria-current", "page");
    expect(sidebarButtons[0]).toHaveClass(
      "border",
      "border-accent-fg/40",
      "bg-accent-fg-subtle",
      "font-medium",
      "text-text-primary",
    );
    expect(sidebarButtons[0]?.querySelector(".w-0\\.5")).toBeNull();
    expect(sidebarButtons[1]).toHaveClass(
      "border",
      "border-transparent",
      "text-text-muted",
      "hover:bg-surface-elevated/50",
      "hover:text-text-primary",
    );

    // Top heading row: dynamic heading on the left + right-aligned New repository button above search bar
    const headerRow = within(repoSection).getByTestId("repos-header-row");
    expect(headerRow).toHaveClass(
      "flex",
      "min-h-8",
      "flex-wrap",
      "items-center",
      "justify-between",
      "gap-3",
    );
    const heading = within(headerRow).getByRole("heading", { level: 2, name: "All repositories" });
    expect(heading).toBeInTheDocument();
    const newRepoBtn = within(headerRow).getByRole("button", { name: "New repository" });
    expect(headerRow.lastElementChild).toBe(newRepoBtn);
    fireEvent.click(newRepoBtn);
    expect(onNavigate).toHaveBeenCalledWith(
      "/new?owner=stravin-dev&returnTo=%2Fstravin-dev%3Ftab%3Drepositories",
    );

    // Search bar row sits below heading row and above list container, with no dropdowns or CTA
    const toolbar = within(repoSection).getByTestId("repos-toolbar");
    expect(within(toolbar).getByLabelText("Find a repository")).toBeInTheDocument();
    expect(within(toolbar).queryByRole("button", { name: "Filter by language" })).toBeNull();
    expect(within(toolbar).queryByRole("button", { name: "Sort repositories" })).toBeNull();
    expect(within(toolbar).queryByRole("button", { name: "New repository" })).toBeNull();

    // Bordered list container with Language & Sort SelectMenu dropdowns inside the header bar
    const listCard = within(repoSection).getByTestId("repos-list-card");
    expect(listCard).toHaveClass("rounded-lg", "border", "border-border-subtle", "bg-surface");
    expect(
      headerRow.compareDocumentPosition(toolbar) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      toolbar.compareDocumentPosition(listCard) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    const listHeader = within(listCard).getByTestId("repos-list-header");
    expect(within(listHeader).getByText("4 repositories")).toBeInTheDocument();
    const langTrigger = within(listHeader).getByRole("button", { name: "Filter by language" });
    expect(langTrigger).toHaveTextContent("All languages");
    const sortTrigger = within(listHeader).getByRole("button", { name: "Sort repositories" });
    expect(sortTrigger).toHaveTextContent("Last updated");

    const getRowNames = () =>
      Array.from(listCard.querySelectorAll("ul > li")).map((li) =>
        li.getAttribute("data-testid")?.replace("repo-row-", ""),
      );

    // Default sort: Last updated (forked-lib -> core -> platform -> legacy-cli)
    expect(getRowNames()).toEqual(["forked-lib", "core", "platform", "legacy-cli"]);

    // Click each sidebar filter and verify results + dynamic heading + active pill styling
    const privateBtn = within(sidebar).getByRole("button", { name: /Private/i });
    fireEvent.click(privateBtn);
    expect(heading).toHaveTextContent("Private repositories");
    expect(privateBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");
    expect(sidebarButtons[0]).toHaveClass("border-transparent", "text-text-muted");
    expect(getRowNames()).toEqual(["forked-lib"]);
    expect(within(listHeader).getByText("1 of 4 repositories")).toBeInTheDocument();

    fireEvent.click(within(sidebar).getByRole("button", { name: /Public/i }));
    expect(heading).toHaveTextContent("Public repositories");
    expect(getRowNames()).toEqual(["core", "platform", "legacy-cli"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Forks/i }));
    expect(heading).toHaveTextContent("Forks");
    expect(getRowNames()).toEqual(["forked-lib"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Sources/i }));
    expect(heading).toHaveTextContent("Sources");
    expect(getRowNames()).toEqual(["core", "platform", "legacy-cli"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Archived/i }));
    expect(heading).toHaveTextContent("Archived repositories");
    expect(getRowNames()).toEqual(["legacy-cli"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Templates/i }));
    expect(heading).toHaveTextContent("Templates");
    expect(getRowNames()).toEqual(["platform"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Admin access/i }));
    expect(heading).toHaveTextContent("Admin access");
    expect(getRowNames()).toEqual(["forked-lib", "core"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Contributed by me/i }));
    expect(heading).toHaveTextContent("Contributed by me");
    expect(getRowNames()).toEqual(["core", "legacy-cli"]);

    // Clear filters restores all 4 repositories and resets heading to "All repositories"
    fireEvent.click(within(listHeader).getByRole("button", { name: "Clear filters" }));
    expect(heading).toHaveTextContent("All repositories");
    expect(getRowNames()).toHaveLength(4);
    expect(within(listHeader).getByText("4 repositories")).toBeInTheDocument();

    // Sort by Stars and Name from list header dropdown
    fireEvent.click(sortTrigger);
    fireEvent.click(
      within(screen.getByRole("menu", { name: "Select order" })).getByRole("menuitemradio", {
        name: "Stars",
      }),
    );
    expect(getRowNames()).toEqual(["forked-lib", "core", "platform", "legacy-cli"]);

    fireEvent.click(sortTrigger);
    fireEvent.click(
      within(screen.getByRole("menu", { name: "Select order" })).getByRole("menuitemradio", {
        name: "Name",
      }),
    );
    expect(getRowNames()).toEqual(["core", "forked-lib", "legacy-cli", "platform"]);

    // Language filter in list header + empty search state
    fireEvent.click(langTrigger);
    fireEvent.click(
      within(screen.getByRole("menu", { name: "Select language" })).getByRole("menuitemradio", {
        name: "TypeScript",
      }),
    );
    expect(getRowNames()).toEqual(["platform"]);

    fireEvent.change(within(toolbar).getByLabelText("Find a repository"), {
      target: { value: "nonexistent-repo" },
    });
    expect(within(listCard).getByText("No matching repositories")).toBeInTheDocument();
  });

  it("renders unified RepositoriesListView with 9 left-sidebar filters on UserProfilePage Repositories tab (#300)", async () => {
    const userRepos: RepositoryItem[] = [
      {
        ...SAMPLE_REPOS[0]!,
        owner_type: "user",
        owner_slug: "benwart",
        full_name: "benwart/core",
      },
      {
        ...SAMPLE_REPOS[1]!,
        owner_type: "user",
        owner_slug: "benwart",
        full_name: "benwart/platform",
        visibility: "private",
        is_fork: true,
        archived: true,
      },
      {
        id: "repo-starter",
        tenant_id: "stravin-dev",
        owner_type: "user",
        owner_slug: "benwart",
        name: "starter-template",
        full_name: "benwart/starter-template",
        description: "Template repo for new services.",
        topics: ["template"],
        license_spdx: "MIT",
        homepage_url: "",
        visibility: "public",
        default_branch: "main",
        languages: { Go: 10000 },
        release_count: 1,
        star_count: 30,
        watch_count: 4,
        open_pr_count: 0,
        ci_status: "passing",
        updated_at: "2026-11-28T00:00:00Z",
        created_at: "2026-05-01T00:00:00Z",
        is_template: true,
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(SAMPLE_USER);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: userRepos });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <UserProfilePage
          username="benwart"
          initialTab="repositories"
          client={client}
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const repoSection = await screen.findByRole("region", { name: "User repositories" });
    expect(repoSection.querySelectorAll("select")).toHaveLength(0);

    // All 10 sidebar filters render (including Pinned only)
    const sidebar = within(repoSection).getByTestId("repos-filter-sidebar");
    const sidebarButtons = within(sidebar).getAllByRole("button");
    expect(sidebarButtons).toHaveLength(10);
    expect(within(sidebar).getByRole("button", { name: /Pinned only/i })).toBeInTheDocument();

    // Top heading row has dynamic heading + New repository button for self above search bar
    const headerRow = within(repoSection).getByTestId("repos-header-row");
    const heading = within(headerRow).getByRole("heading", { level: 2, name: "All repositories" });
    expect(heading).toBeInTheDocument();
    const newRepoBtn = within(headerRow).getByRole("button", { name: "New repository" });
    expect(headerRow.lastElementChild).toBe(newRepoBtn);
    fireEvent.click(newRepoBtn);
    expect(onNavigate).toHaveBeenCalledWith("/new?returnTo=%2Fbenwart%3Ftab%3Drepositories");

    const listCard = within(repoSection).getByTestId("repos-list-card");
    expect(listCard).toHaveClass("rounded-lg", "border", "border-border-subtle", "bg-surface");

    const getRowNames = () =>
      Array.from(listCard.querySelectorAll("ul > li")).map((li) =>
        li.getAttribute("data-testid")?.replace("repo-row-", ""),
      );

    expect(getRowNames()).toEqual(["starter-template", "core", "platform"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Private/i }));
    expect(heading).toHaveTextContent("Private repositories");
    expect(getRowNames()).toEqual(["platform"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Templates/i }));
    expect(heading).toHaveTextContent("Templates");
    expect(getRowNames()).toEqual(["starter-template"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Archived/i }));
    expect(heading).toHaveTextContent("Archived repositories");
    expect(getRowNames()).toEqual(["platform"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Forks/i }));
    expect(heading).toHaveTextContent("Forks");
    expect(getRowNames()).toEqual(["platform"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Sources/i }));
    expect(heading).toHaveTextContent("Sources");
    expect(getRowNames()).toEqual(["starter-template", "core"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Contributed by me/i }));
    expect(heading).toHaveTextContent("Contributed by me");
    expect(getRowNames()).toEqual(["starter-template", "core", "platform"]);

    fireEvent.click(within(sidebar).getByRole("button", { name: /Admin access/i }));
    expect(heading).toHaveTextContent("Admin access");
    expect(getRowNames()).toEqual(["starter-template", "core", "platform"]);
  });

  it("lets org admins pin and unpin repos via right-most icon button and updates Org Overview pinned list (#318)", async () => {
    const extraRepo: RepositoryItem = {
      ...SAMPLE_REPOS[1]!,
      id: "repo-docs",
      name: "docs",
      full_name: "stravin-dev/docs",
      description: "Platform documentation.",
    };
    const orgRepos: RepositoryItem[] = [SAMPLE_REPOS[0]!, SAMPLE_REPOS[1]!, extraRepo];
    let currentPinned = ["repo-core"];
    const patchBodies: Array<{ pinned_repo_ids?: string[] }> = [];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev") && method === "PATCH") {
        const body = JSON.parse(String(init?.body ?? "{}")) as { pinned_repo_ids?: string[] };
        patchBodies.push(body);
        currentPinned = body.pinned_repo_ids ?? [];
        return jsonResponse({ ...SAMPLE_ORG, pinned_repo_ids: currentPinned });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, pinned_repo_ids: currentPinned });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: orgRepos });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <OrgProfilePage
          org="stravin-dev"
          initialTab="overview"
          client={client}
          onNavigate={onNavigate}
        />
      </AuthProvider>,
    );

    const repoSection = await screen.findByRole("region", { name: "Organization repositories" });
    const pinnedSection = screen.getByRole("region", { name: "Pinned Repositories" });
    expect(within(pinnedSection).getByText("1 pinned")).toBeInTheDocument();
    expect(within(pinnedSection).getByRole("link", { name: "core" })).toBeInTheDocument();
    expect(within(pinnedSection).queryByRole("link", { name: "docs" })).toBeNull();

    // Pinned repo has filled pin icon on the far right; unpinned repos have outline pin icon
    const coreRow = within(repoSection).getByTestId("repo-row-core");
    const corePinBtn = within(coreRow).getByRole("button", { name: "Unpin core" });
    expect(corePinBtn).toHaveAttribute("aria-pressed", "true");
    expect(within(corePinBtn).getByTestId("pin-icon-filled")).toBeInTheDocument();
    expect(coreRow.lastElementChild?.lastElementChild).toBe(corePinBtn);

    const docsRow = within(repoSection).getByTestId("repo-row-docs");
    const docsPinBtn = within(docsRow).getByRole("button", { name: "Pin docs" });
    expect(docsPinBtn).toHaveAttribute("aria-pressed", "false");
    expect(within(docsPinBtn).getByTestId("pin-icon-outline")).toBeInTheDocument();
    expect(docsRow.lastElementChild?.lastElementChild).toBe(docsPinBtn);

    // Pin docs -> calls PATCH updateOrgProfile, does not navigate, updates icon & Overview pinned list
    fireEvent.click(docsPinBtn);
    await waitFor(() => {
      expect(patchBodies).toEqual([{ pinned_repo_ids: ["repo-core", "repo-docs"] }]);
    });
    expect(onNavigate).not.toHaveBeenCalled();
    expect(within(docsRow).getByRole("button", { name: "Unpin docs" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(within(pinnedSection).getByText("2 pinned")).toBeInTheDocument();
    expect(within(pinnedSection).getByRole("link", { name: "docs" })).toBeInTheDocument();

    // Unpin core -> calls PATCH updateOrgProfile and removes core from Overview pinned list
    fireEvent.click(within(coreRow).getByRole("button", { name: "Unpin core" }));
    await waitFor(() => {
      expect(patchBodies).toEqual([
        { pinned_repo_ids: ["repo-core", "repo-docs"] },
        { pinned_repo_ids: ["repo-docs"] },
      ]);
    });
    expect(within(coreRow).getByRole("button", { name: "Pin core" })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    expect(within(pinnedSection).getByText("1 pinned")).toBeInTheDocument();
    expect(within(pinnedSection).queryByRole("link", { name: "core" })).toBeNull();
  });

  it("hides pin controls from non-admin viewers and caps pinned repositories at 4 (#318)", async () => {
    const fiveRepos: RepositoryItem[] = [1, 2, 3, 4, 5].map((n) => ({
      ...SAMPLE_REPOS[0]!,
      id: `repo-${n}`,
      name: `repo-${n}`,
      full_name: `stravin-dev/repo-${n}`,
    }));

    // 1. Non-admin viewer (write role) sees no pin buttons
    const viewerFetch = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "elena", role: "member" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, pinned_repo_ids: ["repo-1"] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: fiveRepos });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const viewerClient = new StravinApiClient({ fetchImpl: viewerFetch });
    const { unmount } = render(
      <AuthProvider client={viewerClient}>
        <OrgProfilePage org="stravin-dev" initialTab="repositories" client={viewerClient} />
      </AuthProvider>,
    );

    const viewerSection = await screen.findByRole("region", { name: "Organization repositories" });
    expect(within(viewerSection).queryByTestId("repo-pin-toggle-repo-1")).toBeNull();
    expect(within(viewerSection).queryByRole("button", { name: /Pin|Unpin/ })).toBeNull();
    unmount();

    // 2. Org admin with 4 pinned repos has 5th unpinned repo disabled with cap tooltip
    const adminFetch = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev") && method === "PATCH") {
        return jsonResponse({ error: "server failure" }, 500);
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({
          ...SAMPLE_ORG,
          pinned_repo_ids: ["repo-1", "repo-2", "repo-3", "repo-4"],
        });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: fiveRepos });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const adminClient = new StravinApiClient({ fetchImpl: adminFetch });
    render(
      <AuthProvider client={adminClient}>
        <OrgProfilePage org="stravin-dev" initialTab="repositories" client={adminClient} />
      </AuthProvider>,
    );

    const adminSection = await screen.findByRole("region", { name: "Organization repositories" });
    const fifthPinBtn = within(adminSection).getByRole("button", { name: "Pin repo-5" });
    expect(fifthPinBtn).toBeDisabled();
    expect(fifthPinBtn).toHaveAttribute("title", "Up to 4 repositories can be pinned");

    // Clicking an already pinned repo when PATCH fails reverts optimistic state and shows alert
    const firstPinBtn = within(adminSection).getByRole("button", { name: "Unpin repo-1" });
    expect(firstPinBtn).toBeEnabled();
    fireEvent.click(firstPinBtn);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(within(adminSection).getByRole("button", { name: "Unpin repo-1" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("renders trimmed repository description below title/visibility row and omits empty or whitespace descriptions (#316)", () => {
    const baseRepo = SAMPLE_REPOS[0]!;
    const repos: RepositoryItem[] = [
      {
        ...baseRepo,
        id: "repo-with-desc",
        name: "with-desc",
        full_name: "stravin-dev/with-desc",
        description: "  Distributed Git engine with packfile caching.  ",
      },
      {
        ...baseRepo,
        id: "repo-empty-desc",
        name: "empty-desc",
        full_name: "stravin-dev/empty-desc",
        description: "",
      },
      {
        ...baseRepo,
        id: "repo-ws-desc",
        name: "ws-desc",
        full_name: "stravin-dev/ws-desc",
        description: "   \t\n  ",
      },
    ];

    const client = new StravinApiClient({
      fetchImpl: vi.fn(async () => jsonResponse({ authenticated: false })),
    });
    render(
      <AuthProvider client={client} initialSession={{ authenticated: false }}>
        <RepositoriesListView
          repos={repos}
          sectionLabel="Organization repositories"
          emptyDescription="No repositories."
          onSelectRepo={vi.fn()}
        />
      </AuthProvider>,
    );

    const withDescRow = screen.getByTestId("repo-row-with-desc");
    const descEl = within(withDescRow).getByText("Distributed Git engine with packfile caching.");
    expect(descEl.tagName).toBe("P");
    expect(descEl).toHaveTextContent("Distributed Git engine with packfile caching.");

    // Description appears directly below the title/visibility row and above the metadata row
    const contentColumn = descEl.parentElement!;
    expect(contentColumn.children).toHaveLength(3);
    expect(contentColumn.children[1]).toBe(descEl);

    // Empty and whitespace-only descriptions render no <p> element
    expect(screen.getByTestId("repo-row-empty-desc").querySelector("p")).toBeNull();
    expect(screen.getByTestId("repo-row-ws-desc").querySelector("p")).toBeNull();
  });

  it("renders Overview repo-style sub-org list with child-of-child toggle and hides empty section on Overview (#325, #370)", async () => {
    const directChild: OrganizationView = {
      ...SAMPLE_ORG,
      id: "org-eng",
      parent_id: SAMPLE_ORG.id,
      depth: 1,
      full_path: "stravin-dev/eng",
      slug: "eng",
      display_name: "Engineering",
      description: "Core engineering org",
      repo_count: 2,
      last_commit_at: "2026-12-01T10:00:00Z",
      viewer_role: "admin",
    };
    const nestedChild: OrganizationView = {
      ...SAMPLE_ORG,
      id: "org-payments",
      parent_id: "org-eng",
      depth: 2,
      full_path: "stravin-dev/eng/payments",
      slug: "payments",
      display_name: "Payments",
      description: "Billing and ledger",
      repo_count: 1,
      last_commit_at: "2026-12-02T10:00:00Z",
      viewer_role: "read",
    };

    const makeClient = (children: OrganizationView[]) =>
      new StravinApiClient({
        fetchImpl: vi.fn<typeof fetch>(async (input) => {
          const url = String(input);
          if (url.endsWith("/api/v1/me")) {
            return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
          }
          if (url.endsWith("/api/v1/orgs/stravin-dev")) {
            return jsonResponse({ ...SAMPLE_ORG, depth: 0, full_path: "stravin-dev" });
          }
          if (url.includes("/api/v1/orgs/stravin-dev/children")) {
            return jsonResponse({ organizations: children });
          }
          if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
            return jsonResponse({ repositories: SAMPLE_REPOS });
          }
          if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
            return jsonResponse({ members: SAMPLE_MEMBERS });
          }
          if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
            return jsonResponse({ teams: SAMPLE_TEAMS });
          }
          if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
            return jsonResponse({ invitations: [] });
          }
          return jsonResponse({ error: "not found" }, 404);
        }),
      });

    // 1. With direct + nested sub-orgs
    const clientWithChildren = makeClient([directChild, nestedChild]);
    const { unmount } = render(
      <AuthProvider client={clientWithChildren}>
        <OrgProfilePage org="stravin-dev" client={clientWithChildren} />
      </AuthProvider>,
    );

    const overviewList = await screen.findByTestId("overview-sub-orgs-list");
    expect(within(overviewList).getByTestId("sub-org-row-eng")).toBeInTheDocument();
    expect(within(overviewList).getByTestId("sub-org-row-payments")).toBeInTheDocument();
    expect(within(overviewList).getByTestId("sub-org-path-payments")).toHaveTextContent(
      "eng/payments",
    );

    // Unchecking "Show nested" hides nested descendant
    const toggle = within(overviewList).getByLabelText("Show nested");
    expect(toggle).toBeChecked();
    fireEvent.click(toggle);
    expect(within(overviewList).getByTestId("sub-org-row-eng")).toBeInTheDocument();
    expect(within(overviewList).queryByTestId("sub-org-row-payments")).toBeNull();
    unmount();

    // 2. Empty sub-orgs hides Sub-organizations section on Overview while keeping Organizations tab intact
    const clientEmpty = makeClient([]);
    const { rerender } = render(
      <AuthProvider client={clientEmpty}>
        <OrgProfilePage org="stravin-dev" client={clientEmpty} />
      </AuthProvider>,
    );
    await screen.findByRole("region", { name: "Organization repositories" });
    expect(screen.queryByTestId("overview-sub-orgs-list")).toBeNull();
    expect(screen.queryByRole("region", { name: "Sub-organizations" })).toBeNull();

    rerender(
      <AuthProvider client={clientEmpty}>
        <OrgProfilePage org="stravin-dev" initialTab="organizations" client={clientEmpty} />
      </AuthProvider>,
    );
    const orgsTabList = await screen.findByTestId("sub-orgs-list-card");
    expect(within(orgsTabList).getByText("No sub-organizations yet")).toBeInTheDocument();
  });

  it("renders Organizations tab with sidebar filters, search, child-of-child toggle, and Name / Most recent commits sorting (#325)", async () => {
    const subOrgs: OrganizationView[] = [
      {
        ...SAMPLE_ORG,
        id: "org-zeta",
        parent_id: SAMPLE_ORG.id,
        depth: 1,
        full_path: "stravin-dev/zeta",
        slug: "zeta",
        display_name: "Zeta Platform",
        description: "Core services",
        repo_count: 3,
        last_commit_at: "2026-12-02T11:00:00Z",
        updated_at: "2026-11-01T00:00:00Z",
        viewer_role: "admin",
      },
      {
        ...SAMPLE_ORG,
        id: "org-alpha",
        parent_id: SAMPLE_ORG.id,
        depth: 1,
        full_path: "stravin-dev/alpha",
        slug: "alpha",
        display_name: "Alpha Ops",
        description: "",
        repo_count: 0,
        updated_at: "2026-11-15T00:00:00Z",
        viewer_role: "read",
      },
      {
        ...SAMPLE_ORG,
        id: "org-payments",
        parent_id: "org-zeta",
        depth: 2,
        full_path: "stravin-dev/zeta/payments",
        slug: "payments",
        display_name: "Beta Payments",
        description: "Billing pipelines",
        repo_count: 1,
        last_commit_at: "2026-12-01T10:00:00Z",
        updated_at: "2026-11-20T00:00:00Z",
        viewer_role: "owner",
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, depth: 0, full_path: "stravin-dev" });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: subOrgs });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="organizations" client={client} />
      </AuthProvider>,
    );

    const sidebar = await screen.findByTestId("sub-orgs-filter-sidebar");
    expect(within(sidebar).getByRole("button", { name: /All\s*3/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Direct children\s*2/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Nested sub-orgs\s*1/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Admin access\s*2/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /With repositories\s*2/i })).toBeInTheDocument();

    // Primary New sub-organization button present in header row
    const headerRow = screen.getByTestId("sub-orgs-header-row");
    expect(within(headerRow).getByRole("button", { name: "New sub-organization" })).toBeInTheDocument();

    // Default sort: Most recent commits -> Zeta (Dec 2) -> Beta Payments (Dec 1) -> Alpha Ops (Nov 15 fallback)
    const getRowOrder = () =>
      Array.from(
        screen.getByTestId("sub-orgs-list-card").querySelectorAll("li[data-testid^='sub-org-row-']"),
      ).map((el) => el.getAttribute("data-testid"));

    expect(getRowOrder()).toEqual([
      "sub-org-row-zeta",
      "sub-org-row-payments",
      "sub-org-row-alpha",
    ]);

    // Switch sort to Name -> Alpha Ops -> Beta Payments -> Zeta Platform
    fireEvent.click(screen.getByRole("button", { name: "Sort organizations" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Name" }));
    expect(getRowOrder()).toEqual([
      "sub-org-row-alpha",
      "sub-org-row-payments",
      "sub-org-row-zeta",
    ]);

    // Toggle off Show nested -> hides Beta Payments
    fireEvent.click(screen.getByLabelText("Show nested"));
    expect(getRowOrder()).toEqual(["sub-org-row-alpha", "sub-org-row-zeta"]);

    // Click Nested sub-orgs in sidebar -> re-enables nested & shows only Beta Payments
    fireEvent.click(within(sidebar).getByRole("button", { name: /Nested sub-orgs/i }));
    expect(screen.getByTestId("sub-orgs-section-heading")).toHaveTextContent(
      "Nested sub-organizations",
    );
    expect(getRowOrder()).toEqual(["sub-org-row-payments"]);

    // Search filters results
    fireEvent.click(within(sidebar).getByRole("button", { name: /All\s*3/i }));
    fireEvent.change(screen.getByLabelText("Find an organization"), {
      target: { value: "billing" },
    });
    expect(getRowOrder()).toEqual(["sub-org-row-payments"]);
  });

  it("toggles sub-org repositories, updates sidebar counts, navigates to full sub-org repo path, and omits Overview View all sub-orgs link (#327)", async () => {
    const directRepo: RepositoryItem = {
      ...SAMPLE_REPOS[0]!,
      id: "repo-direct",
      owner_slug: "stravin-dev",
      name: "core",
      full_name: "stravin-dev/core",
      visibility: "public",
      languages: { Go: 1200 },
    };
    const childRepo: RepositoryItem = {
      ...SAMPLE_REPOS[0]!,
      id: "repo-eng-gateway",
      owner_slug: "stravin-dev/eng",
      name: "gateway",
      full_name: "stravin-dev/eng/gateway",
      description: "Engineering API gateway",
      visibility: "public",
      languages: { Go: 800 },
    };
    const grandChildRepo: RepositoryItem = {
      ...SAMPLE_REPOS[0]!,
      id: "repo-payments-ledger",
      owner_slug: "stravin-dev/eng/payments",
      name: "ledger",
      full_name: "stravin-dev/eng/payments/ledger",
      description: "Payments ledger service",
      visibility: "private",
      languages: { Rust: 2400 },
    };

    const requestedUrls: string[] = [];
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      requestedUrls.push(url);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({
          ...SAMPLE_ORG,
          depth: 0,
          full_path: "stravin-dev",
          pinned_repo_ids: ["repo-direct", "repo-payments-ledger"],
        });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({
          organizations: [
            {
              ...SAMPLE_ORG,
              id: "org-eng",
              parent_id: SAMPLE_ORG.id,
              depth: 1,
              full_path: "stravin-dev/eng",
              slug: "eng",
              display_name: "Engineering",
            },
          ],
        });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({
          repositories: url.includes("recursive=true")
            ? [directRepo, childRepo, grandChildRepo]
            : [directRepo],
        });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const onNavigate = vi.fn();
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    // 1. Overview tab: no "View all" / "Show all sub-organizations" link next to New sub-organization
    const { unmount } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="overview" onNavigate={onNavigate} client={client} />
      </AuthProvider>,
    );

    const subOrgsSection = await screen.findByRole("region", { name: "Sub-organizations" });
    expect(
      within(subOrgsSection).getAllByRole("button", { name: "New sub-organization" }).length,
    ).toBeGreaterThanOrEqual(1);
    expect(within(subOrgsSection).getByLabelText("Show nested")).toBeInTheDocument();
    expect(within(screen.getByTestId("repos-list-header")).getByLabelText("Show nested")).toBeInTheDocument();
    expect(
      within(subOrgsSection).queryByRole("button", { name: /view all|show all sub-organizations/i }),
    ).toBeNull();
    expect(
      within(subOrgsSection).queryByRole("link", { name: /view all|show all sub-organizations/i }),
    ).toBeNull();

    // Pinned Repositories strip only includes direct repos, not sub-org repos
    const pinnedSection = screen.getByRole("region", { name: "Pinned Repositories" });
    expect(within(pinnedSection).getByRole("link", { name: "core" })).toBeInTheDocument();
    expect(within(pinnedSection).queryByRole("link", { name: "ledger" })).toBeNull();
    unmount();

    // 2. Repositories tab: toggle shows/hides descendant repos, updates counts, navigates to full path
    render(
      <AuthProvider client={client}>
        <OrgProfilePage
          org="stravin-dev"
          initialTab="repositories"
          onNavigate={onNavigate}
          client={client}
        />
      </AuthProvider>,
    );

    const sidebar = await screen.findByTestId("repos-filter-sidebar");
    expect(requestedUrls.some((u) => u.includes("/api/v1/orgs/stravin-dev/repos?recursive=true"))).toBe(true);

    const toggle = screen.getByLabelText("Show nested");
    expect(toggle).toBeChecked();
    expect(within(sidebar).getByRole("button", { name: /All\s*3/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Private\s*1/i })).toBeInTheDocument();

    expect(screen.getByTestId("repo-row-core")).toBeInTheDocument();
    expect(screen.getByTestId("repo-row-gateway")).toBeInTheDocument();
    expect(screen.getByTestId("repo-row-ledger")).toBeInTheDocument();
    expect(screen.getByTestId("repo-suborg-path-gateway")).toHaveTextContent("eng");
    expect(screen.getByTestId("repo-suborg-path-ledger")).toHaveTextContent("eng/payments");

    // Pin button only appears for direct repos, not sub-org repos
    expect(screen.getByTestId("repo-pin-toggle-core")).toBeInTheDocument();
    expect(screen.queryByTestId("repo-pin-toggle-gateway")).toBeNull();
    expect(screen.queryByTestId("repo-pin-toggle-ledger")).toBeNull();

    // Clicking a sub-org repo navigates to its full sub-org path
    fireEvent.click(within(screen.getByTestId("repo-row-ledger")).getByRole("button", { name: "ledger" }));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/eng/payments/ledger");

    // Toggling off hides sub-org repos and updates sidebar counts
    fireEvent.click(toggle);
    expect(toggle).not.toBeChecked();
    expect(within(sidebar).getByRole("button", { name: /All\s*1/i })).toBeInTheDocument();
    expect(within(sidebar).getByRole("button", { name: /Private\s*0/i })).toBeInTheDocument();
    expect(screen.getByTestId("repo-row-core")).toBeInTheDocument();
    expect(screen.queryByTestId("repo-row-gateway")).toBeNull();
    expect(screen.queryByTestId("repo-row-ledger")).toBeNull();

    // Toggling back on restores sub-org repos
    fireEvent.click(toggle);
    expect(toggle).toBeChecked();
    expect(within(sidebar).getByRole("button", { name: /All\s*3/i })).toBeInTheDocument();
    expect(screen.getByTestId("repo-row-ledger")).toBeInTheDocument();
  });

  it("makes the entire pinned repository card clickable on OrgProfilePage Overview without nested buttons (#329)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse(SAMPLE_ORG);
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const pinnedSection = await screen.findByRole("region", { name: "Pinned Repositories" });
    const coreCard = within(pinnedSection).getByRole("link", { name: "core" });
    expect(coreCard).toHaveAttribute("href", "/stravin-dev/core");
    expect(coreCard.querySelector("button")).toBeNull();

    // Clicking the description inside the card navigates to the repo
    fireEvent.click(within(coreCard).getByText("High-throughput multi-region Git storage engine."));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");

    // Clicking the footer metadata inside the card navigates to the repo
    onNavigate.mockClear();
    fireEvent.click(within(coreCard).getByText("Apache-2.0"));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");

    // Clicking the outer card box itself navigates to the repo
    onNavigate.mockClear();
    fireEvent.click(coreCard);
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");

    // Modifier-click (Cmd/Ctrl) does not hijack native browser open-in-new-tab
    onNavigate.mockClear();
    fireEvent.click(coreCard, { metaKey: true });
    fireEvent.click(coreCard, { ctrlKey: true });
    expect(onNavigate).not.toHaveBeenCalled();
  });

  it("makes the entire pinned repository card clickable on UserProfilePage Overview without nested buttons (#329)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(SAMPLE_USER);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    const pinnedSection = await screen.findByRole("region", { name: "Pinned Repositories" });
    const coreCard = within(pinnedSection).getByRole("link", { name: "stravin-dev/core" });
    expect(coreCard).toHaveAttribute("href", "/stravin-dev/core");
    expect(coreCard.querySelector("button")).toBeNull();

    fireEvent.click(within(coreCard).getByText("High-throughput multi-region Git storage engine."));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");

    onNavigate.mockClear();
    fireEvent.click(coreCard, { metaKey: true });
    expect(onNavigate).not.toHaveBeenCalled();
  });

  it("renders matching header, search bar, and list header bar for Sub-organizations on Overview (#330)", async () => {
    const subOrgs: OrganizationView[] = [
      {
        ...SAMPLE_ORG,
        id: "org-zeta",
        parent_id: SAMPLE_ORG.id,
        depth: 1,
        full_path: "stravin-dev/zeta",
        slug: "zeta",
        display_name: "Zeta Platform",
        description: "Core services",
        repo_count: 3,
        last_commit_at: "2026-12-02T11:00:00Z",
        updated_at: "2026-11-01T00:00:00Z",
        viewer_role: "admin",
      },
      {
        ...SAMPLE_ORG,
        id: "org-alpha",
        parent_id: SAMPLE_ORG.id,
        depth: 1,
        full_path: "stravin-dev/alpha",
        slug: "alpha",
        display_name: "Alpha Ops",
        description: "Operations and SRE",
        repo_count: 0,
        updated_at: "2026-11-15T00:00:00Z",
        viewer_role: "read",
      },
      {
        ...SAMPLE_ORG,
        id: "org-payments",
        parent_id: "org-zeta",
        depth: 2,
        full_path: "stravin-dev/zeta/payments",
        slug: "payments",
        display_name: "Beta Payments",
        description: "Billing pipelines",
        repo_count: 1,
        last_commit_at: "2026-12-01T10:00:00Z",
        updated_at: "2026-11-20T00:00:00Z",
        viewer_role: "owner",
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, depth: 0, full_path: "stravin-dev" });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: subOrgs });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="overview" client={client} />
      </AuthProvider>,
    );

    const subOrgsSection = await screen.findByRole("region", { name: "Sub-organizations" });

    // Overview mode hides the 210px left sidebar
    expect(within(subOrgsSection).queryByTestId("sub-orgs-filter-sidebar")).toBeNull();

    // Matching top heading row (Sub-organizations + New sub-organization button)
    const headerRow = within(subOrgsSection).getByTestId("sub-orgs-header-row");
    expect(within(headerRow).getByTestId("sub-orgs-section-heading")).toHaveTextContent(
      "Sub-organizations",
    );
    expect(
      within(headerRow).getByRole("button", { name: "New sub-organization" }),
    ).toBeInTheDocument();

    // Full-width search bar above bordered list card
    const searchInput = within(subOrgsSection).getByLabelText("Find an organization");
    expect(searchInput).toHaveAttribute("placeholder", "Find an organization in stravin-dev…");

    // Bordered list header bar with count, nested toggle, and Sort SelectMenu
    const listHeader = within(subOrgsSection).getByTestId("sub-orgs-list-header");
    expect(within(listHeader).getByText("3 organizations")).toBeInTheDocument();
    const toggle = within(listHeader).getByLabelText("Show nested");
    expect(toggle).toBeChecked();

    const getRowOrder = () =>
      Array.from(
        within(subOrgsSection)
          .getByTestId("overview-sub-orgs-list")
          .querySelectorAll("li[data-testid^='sub-org-row-']"),
      ).map((el) => el.getAttribute("data-testid"));

    // Default sort: Most recent commits
    expect(getRowOrder()).toEqual([
      "sub-org-row-zeta",
      "sub-org-row-payments",
      "sub-org-row-alpha",
    ]);

    // Switch sort to Name
    fireEvent.click(within(listHeader).getByRole("button", { name: "Sort organizations" }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Name" }));
    expect(getRowOrder()).toEqual([
      "sub-org-row-alpha",
      "sub-org-row-payments",
      "sub-org-row-zeta",
    ]);

    // Search filters by description and updates count + Clear filters
    fireEvent.change(searchInput, { target: { value: "billing" } });
    expect(within(listHeader).getByText("1 of 3 organizations")).toBeInTheDocument();
    expect(getRowOrder()).toEqual(["sub-org-row-payments"]);

    // Non-matching search shows empty state with Clear filters
    fireEvent.change(searchInput, { target: { value: "nonexistent-org" } });
    expect(within(subOrgsSection).getByText("No matching organizations")).toBeInTheDocument();
    fireEvent.click(within(listHeader).getByRole("button", { name: "Clear filters" }));
    expect(getRowOrder()).toEqual([
      "sub-org-row-alpha",
      "sub-org-row-payments",
      "sub-org-row-zeta",
    ]);

    // Unchecking Show nested hides nested descendant
    fireEvent.click(toggle);
    expect(getRowOrder()).toEqual(["sub-org-row-alpha", "sub-org-row-zeta"]);
  });

  it("renders org description as safe Markdown under a Description header above Sub-organizations (#332)", async () => {
    const markdownDesc = [
      "### Welcome to Stravin",
      "",
      "Building **fast** Git infrastructure with [docs](https://stravin.dev/docs) and [bad](javascript:alert(1)).",
      "",
      "- Multi-region storage",
      "- Code review",
    ].join("\n");

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, description: markdownDesc });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({
          organizations: [
            {
              ...SAMPLE_ORG,
              id: "org-eng",
              parent_id: SAMPLE_ORG.id,
              depth: 1,
              full_path: "stravin-dev/eng",
              slug: "eng",
              display_name: "Engineering",
            },
          ],
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" client={client} />
      </AuthProvider>,
    );

    const descSection = await screen.findByRole("region", { name: "Description" });
    const subOrgsSection = screen.getByRole("region", { name: "Sub-organizations" });

    // Description section and header appear above Sub-organizations section and header
    expect(
      descSection.compareDocumentPosition(subOrgsSection) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    const descHeading = within(descSection).getByRole("heading", { level: 2, name: "Description" });
    const subOrgsHeading = within(subOrgsSection).getByRole("heading", {
      level: 2,
      name: "Sub-organizations",
    });
    expect(
      descHeading.compareDocumentPosition(subOrgsHeading) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // Markdown elements rendered safely
    expect(within(descSection).getByRole("heading", { name: "Welcome to Stravin" })).toBeInTheDocument();
    expect(within(descSection).getByText("fast").tagName).toBe("STRONG");
    const docsLink = within(descSection).getByRole("link", { name: "docs" });
    expect(docsLink).toHaveAttribute("href", "https://stravin.dev/docs");
    expect(within(descSection).queryByRole("link", { name: "bad" })).toBeNull();
    expect(within(descSection).getByText("Multi-region storage")).toBeInTheDocument();
    expect(within(descSection).getByText("Code review")).toBeInTheDocument();
  });

  it.each(["", "   \n\t  "])(
    "omits the Description section on Org Overview when description is empty or whitespace (%j) (#332)",
    async (emptyDesc) => {
      const fetchMock = vi.fn<typeof fetch>(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/v1/me")) {
          return jsonResponse({ authenticated: false });
        }
        if (url.endsWith("/api/v1/orgs/stravin-dev")) {
          return jsonResponse({ ...SAMPLE_ORG, description: emptyDesc });
        }
        if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
          return jsonResponse({ repositories: SAMPLE_REPOS });
        }
        if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
          return jsonResponse({ members: SAMPLE_MEMBERS });
        }
        if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
          return jsonResponse({ teams: SAMPLE_TEAMS });
        }
        if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
          return jsonResponse({ invitations: [] });
        }
        if (url.includes("/api/v1/orgs/stravin-dev/children")) {
          return jsonResponse({ organizations: [] });
        }
        return jsonResponse({ error: "not found" }, 404);
      });

      const client = new StravinApiClient({ fetchImpl: fetchMock });

      render(
        <AuthProvider client={client}>
          <OrgProfilePage org="stravin-dev" client={client} />
        </AuthProvider>,
      );

      await screen.findByRole("region", { name: "Organization repositories" });
      expect(screen.queryByRole("region", { name: "Description" })).toBeNull();
      expect(screen.queryByTestId("org-description-markdown")).toBeNull();
    },
  );

  it("unifies all left-column section headings on Org Overview to the larger heading size (#339)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, description: "Unified org description." });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({
          organizations: [
            {
              ...SAMPLE_ORG,
              id: "org-eng",
              parent_id: SAMPLE_ORG.id,
              depth: 1,
              full_path: "stravin-dev/eng",
              slug: "eng",
              display_name: "Engineering",
            },
          ],
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" client={client} />
      </AuthProvider>,
    );

    const descSection = await screen.findByRole("region", { name: "Description" });
    const subOrgsSection = screen.getByRole("region", { name: "Sub-organizations" });
    const pinnedSection = screen.getByRole("region", { name: "Pinned Repositories" });
    const reposSection = screen.getByRole("region", { name: "Organization repositories" });

    const headings = [
      within(descSection).getByRole("heading", { level: 2, name: "Description" }),
      within(subOrgsSection).getByRole("heading", { level: 2, name: "Sub-organizations" }),
      within(pinnedSection).getByRole("heading", { level: 2, name: "Pinned Repositories" }),
      within(reposSection).getByRole("heading", { level: 2, name: "All repositories" }),
    ];

    const expectedClasses = ["font-display", "text-lg", "font-semibold", "text-text-primary"];
    for (const heading of headings) {
      for (const cls of expectedClasses) {
        expect(heading).toHaveClass(cls);
      }
      expect(heading).not.toHaveClass("text-sm");
    }

    const firstClassName = headings[0]!.className;
    for (const heading of headings.slice(1)) {
      expect(heading.className).toBe(firstClassName);
    }
  });

  it("hides Pinned Repositories and Sub-organizations on Org Overview when empty while keeping Organizations tab intact (#370)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, pinned_repo_ids: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const { rerender } = render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="overview" client={client} />
      </AuthProvider>,
    );

    await screen.findByRole("region", { name: "Organization repositories" });
    expect(screen.queryByRole("region", { name: "Pinned Repositories" })).toBeNull();
    expect(screen.queryByText("No pinned repositories yet")).toBeNull();
    expect(screen.queryByRole("region", { name: "Sub-organizations" })).toBeNull();
    expect(screen.queryByTestId("overview-sub-orgs-list")).toBeNull();

    // Organizations tab remains intact so admins can still create the first sub-organization
    rerender(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="organizations" client={client} />
      </AuthProvider>,
    );
    const subOrgsSection = await screen.findByRole("region", { name: "Sub-organizations" });
    expect(within(subOrgsSection).getByText("No sub-organizations yet")).toBeInTheDocument();
    const newSubOrgButtons = within(subOrgsSection).getAllByRole("button", {
      name: "New sub-organization",
    });
    expect(newSubOrgButtons.length).toBeGreaterThanOrEqual(1);
    fireEvent.click(newSubOrgButtons[0]!);
    expect(screen.getByPlaceholderText("payments")).toBeInTheDocument();
  });

  it("renders Pinned Repositories and Sub-organizations on Org Overview when populated and hides Pinned Repositories when last repo is unpinned (#370)", async () => {
    let currentPinned = ["repo-core"];
    const childOrg: OrganizationView = {
      ...SAMPLE_ORG,
      id: "org-eng",
      parent_id: SAMPLE_ORG.id,
      depth: 1,
      full_path: "stravin-dev/eng",
      slug: "eng",
      display_name: "Engineering",
      description: "Core engineering org",
    };

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev") && method === "PATCH") {
        const body = JSON.parse(String(init?.body ?? "{}")) as { pinned_repo_ids?: string[] };
        currentPinned = body.pinned_repo_ids ?? [];
        return jsonResponse({ ...SAMPLE_ORG, pinned_repo_ids: currentPinned });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev")) {
        return jsonResponse({ ...SAMPLE_ORG, pinned_repo_ids: currentPinned });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/members")) {
        return jsonResponse({ members: SAMPLE_MEMBERS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/teams")) {
        return jsonResponse({ teams: SAMPLE_TEAMS });
      }
      if (url.endsWith("/api/v1/orgs/stravin-dev/invitations")) {
        return jsonResponse({ invitations: [] });
      }
      if (url.includes("/api/v1/orgs/stravin-dev/children")) {
        return jsonResponse({ organizations: [childOrg] });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client}>
        <OrgProfilePage org="stravin-dev" initialTab="overview" client={client} />
      </AuthProvider>,
    );

    const pinnedSection = await screen.findByRole("region", { name: "Pinned Repositories" });
    expect(within(pinnedSection).getByText("1 pinned")).toBeInTheDocument();
    expect(within(pinnedSection).getByRole("link", { name: "core" })).toBeInTheDocument();

    const subOrgsSection = screen.getByRole("region", { name: "Sub-organizations" });
    expect(within(subOrgsSection).getByTestId("sub-org-row-eng")).toBeInTheDocument();

    // Unpinning the last pinned repository hides the Pinned Repositories section
    const repoSection = screen.getByRole("region", { name: "Organization repositories" });
    fireEvent.click(within(repoSection).getByRole("button", { name: "Unpin core" }));
    await waitFor(() => {
      expect(screen.queryByRole("region", { name: "Pinned Repositories" })).toBeNull();
    });
  });

  it("renders Depth N once per sub-org row in the badge and keeps Nested for nested rows (#411)", () => {
    const directChild: OrganizationView = {
      ...SAMPLE_ORG,
      id: "org-eng",
      parent_id: SAMPLE_ORG.id,
      depth: 1,
      full_path: "stravin-dev/eng",
      slug: "eng",
      display_name: "Engineering",
      description: "Core engineering org",
      repo_count: 2,
      last_commit_at: "2026-12-01T10:00:00Z",
    };
    const nestedChild: OrganizationView = {
      ...SAMPLE_ORG,
      id: "org-payments",
      parent_id: "org-eng",
      depth: 2,
      full_path: "stravin-dev/eng/payments",
      slug: "payments",
      display_name: "Payments",
      description: "Billing and ledger",
      repo_count: 1,
      last_commit_at: "2026-12-02T10:00:00Z",
    };

    render(
      <ul>
        <SubOrgListRow
          org={directChild}
          parentFullPath="stravin-dev"
          parentDepth={0}
          onSelectOrg={vi.fn()}
        />
        <SubOrgListRow
          org={nestedChild}
          parentFullPath="stravin-dev"
          parentDepth={0}
          onSelectOrg={vi.fn()}
        />
      </ul>,
    );

    const directRow = screen.getByTestId("sub-org-row-eng");
    expect(within(directRow).getAllByText(/Depth 1/)).toHaveLength(1);
    expect(within(directRow).getByText("Depth 1")).toBeInTheDocument();
    expect(within(directRow).queryByText(/Nested/)).toBeNull();

    const nestedRow = screen.getByTestId("sub-org-row-payments");
    expect(within(nestedRow).getAllByText(/Depth 2/)).toHaveLength(1);
    expect(within(nestedRow).getByText("Depth 2")).toBeInTheDocument();
    expect(within(nestedRow).getByText("Nested")).toBeInTheDocument();
    expect(within(nestedRow).queryByText(/Nested · Depth/)).toBeNull();
  });
});

describe("UserProfilePage Org Alignment (#482, #485, #486)", () => {
  it("renders compact top header, Org-aligned Overview right rail, and direct pinned repos management (#485)", async () => {
    let currentUser: UserProfileView = {
      ...SAMPLE_USER,
      pinned_repo_ids: ["repo-core"],
    };
    const patchPayloads: Array<{ pinned_repo_ids?: string[] }> = [];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/users/benwart") && init?.method === "PATCH") {
        const body = JSON.parse(String(init.body)) as { pinned_repo_ids?: string[] };
        patchPayloads.push(body);
        currentUser = {
          ...currentUser,
          pinned_repo_ids: body.pinned_repo_ids ?? currentUser.pinned_repo_ids,
        };
        return jsonResponse(currentUser);
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(currentUser);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" client={client} onNavigate={onNavigate} />
      </AuthProvider>,
    );

    // Compact top header with identity metadata and self actions
    const header = await screen.findByTestId("user-profile-header");
    expect(within(header).getByRole("heading", { level: 1, name: "Ben Wart" })).toBeInTheDocument();
    expect(within(header).getByText("@benwart")).toBeInTheDocument();
    expect(within(header).getByText("Portland, Oregon")).toBeInTheDocument();
    expect(within(header).getByRole("link", { name: "stravin.dev" })).toHaveAttribute(
      "href",
      "https://stravin.dev/",
    );
    expect(within(header).getByRole("button", { name: "Edit profile" })).toBeInTheDocument();
    expect(within(header).getByRole("button", { name: "+ New Repository" })).toBeInTheDocument();

    // Overview grid matches OrgProfilePage 2-column layout
    const overviewGrid = screen.getByTestId("user-overview-grid");
    expect(overviewGrid).toHaveClass(
      "grid",
      "grid-cols-1",
      "gap-6",
      "lg:grid-cols-[minmax(0,1fr)_250px]",
      "2xl:grid-cols-[minmax(0,1fr)_300px]",
    );

    // Pinned Repositories strip uses responsive 1/2/4-col grid
    const pinnedGrid = screen.getByTestId("pinned-repos-grid");
    expect(pinnedGrid).toHaveClass(
      "grid",
      "grid-cols-1",
      "gap-3",
      "sm:grid-cols-2",
      "2xl:grid-cols-4",
    );
    expect(within(pinnedGrid).getByRole("link", { name: "stravin-dev/core" })).toBeInTheDocument();
    expect(within(pinnedGrid).queryByRole("link", { name: "stravin-dev/platform" })).toBeNull();

    // Customize pins panel directly pins a second repository via PATCH
    fireEvent.click(screen.getByRole("button", { name: "Customize pins" }));
    const panel = screen.getByTestId("customize-pins-panel");
    const platformRow = within(panel).getByText("stravin-dev/platform").closest("li")!;
    fireEvent.click(within(platformRow).getByRole("button", { name: "Pin" }));

    await waitFor(() => {
      expect(patchPayloads).toEqual([{ pinned_repo_ids: ["repo-core", "repo-platform"] }]);
    });
    expect(
      within(screen.getByTestId("pinned-repos-grid")).getByRole("link", {
        name: "stravin-dev/platform",
      }),
    ).toBeInTheDocument();

    // Right rail renders Organizations, Top Languages, and User Stats cards
    const rightRail = screen.getByTestId("user-overview-right-rail");
    expect(within(rightRail).getByRole("region", { name: "Organizations" })).toBeInTheDocument();
    const langsCard = within(rightRail).getByRole("region", { name: "Top Languages" });
    expect(within(langsCard).getByText("Go")).toBeInTheDocument();
    expect(within(langsCard).getByText("TypeScript")).toBeInTheDocument();
    const statsCard = within(rightRail).getByRole("region", { name: "User Stats" });
    expect(within(statsCard).getByText("Repositories")).toBeInTheDocument();
    expect(within(statsCard).getByText("Total stars")).toBeInTheDocument();
    expect(within(statsCard).getByText("205")).toBeInTheDocument();
    expect(within(statsCard).getByText("1428")).toBeInTheDocument();
  });

  it("supports Pinned only filter and inline Pin/Unpin controls (max 6) on Repositories tab (#486)", async () => {
    const sevenRepos: RepositoryItem[] = Array.from({ length: 7 }, (_, idx) => ({
      ...SAMPLE_REPOS[0]!,
      id: `repo-${idx + 1}`,
      owner_type: "user",
      owner_slug: "benwart",
      name: `service-${idx + 1}`,
      full_name: `benwart/service-${idx + 1}`,
      visibility: idx % 2 === 0 ? "public" : "private",
    }));

    let currentUser: UserProfileView = {
      ...SAMPLE_USER,
      pinned_repo_ids: ["repo-1", "repo-2", "repo-3", "repo-4", "repo-5"],
    };
    const patchPayloads: Array<{ pinned_repo_ids?: string[] }> = [];

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: true, username: "benwart", role: "admin" });
      }
      if (url.endsWith("/api/v1/users/benwart") && init?.method === "PATCH") {
        const body = JSON.parse(String(init.body)) as { pinned_repo_ids?: string[] };
        patchPayloads.push(body);
        currentUser = {
          ...currentUser,
          pinned_repo_ids: body.pinned_repo_ids ?? currentUser.pinned_repo_ids,
        };
        return jsonResponse(currentUser);
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(currentUser);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: sevenRepos });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(SAMPLE_CONTRIBS);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" initialTab="repositories" client={client} />
      </AuthProvider>,
    );

    // Compact header still renders, no Overview right rail
    expect(await screen.findByTestId("user-profile-header")).toBeInTheDocument();
    expect(screen.queryByTestId("user-overview-right-rail")).toBeNull();

    // Pin 6th repo via inline Pin toggle; 7th becomes disabled at max 6
    const pinBtn6 = screen.getByTestId("repo-pin-toggle-service-6");
    expect(pinBtn6).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(pinBtn6);

    await waitFor(() => {
      expect(patchPayloads).toEqual([
        { pinned_repo_ids: ["repo-1", "repo-2", "repo-3", "repo-4", "repo-5", "repo-6"] },
      ]);
    });
    expect(screen.getByTestId("repo-pin-toggle-service-6")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("repo-pin-toggle-service-7")).toBeDisabled();

    // Filter sidebar "Pinned only" shows only the 6 pinned repositories
    const sidebar = screen.getByTestId("repos-filter-sidebar");
    fireEvent.click(within(sidebar).getByRole("button", { name: /Pinned only/i }));
    expect(screen.getByTestId("repo-row-service-6")).toBeInTheDocument();
    expect(screen.queryByTestId("repo-row-service-7")).toBeNull();

    // Unpin service-6 removes it from pinned list
    fireEvent.click(screen.getByTestId("repo-pin-toggle-service-6"));
    await waitFor(() => {
      expect(patchPayloads).toHaveLength(2);
      expect(patchPayloads[1]).toEqual({
        pinned_repo_ids: ["repo-1", "repo-2", "repo-3", "repo-4", "repo-5"],
      });
    });
    expect(screen.queryByTestId("repo-row-service-6")).toBeNull();
  });

  it("renders Activity tab with 2-column event type and time range filter rail (#486)", async () => {
    const activityContribs: UserContributionsView = {
      username: "benwart",
      from: "2025-11-28",
      to: "2026-11-27",
      total_contributions: 25,
      days: [
        {
          day: "2026-11-26",
          commit_count: 5,
          pr_count: 0,
          review_count: 0,
          merge_count: 0,
          total_count: 5,
        },
        {
          day: "2026-11-10",
          commit_count: 0,
          pr_count: 2,
          review_count: 0,
          merge_count: 1,
          total_count: 3,
        },
        {
          day: "2026-09-15",
          commit_count: 0,
          pr_count: 0,
          review_count: 4,
          merge_count: 0,
          total_count: 4,
        },
      ],
    };

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/v1/me")) {
        return jsonResponse({ authenticated: false });
      }
      if (url.endsWith("/api/v1/users/benwart")) {
        return jsonResponse(SAMPLE_USER);
      }
      if (url.endsWith("/api/v1/users/benwart/repos")) {
        return jsonResponse({ repositories: SAMPLE_REPOS });
      }
      if (url.endsWith("/api/v1/users/benwart/contributions")) {
        return jsonResponse(activityContribs);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider client={client}>
        <UserProfilePage username="benwart" initialTab="activity" client={client} />
      </AuthProvider>,
    );

    const activitySection = await screen.findByRole("region", { name: "User activity" });
    expect(activitySection).toHaveClass("@container", "relative", "w-full", "min-w-0");
    expect(screen.queryByTestId("user-overview-right-rail")).toBeNull();

    // All 3 active days render initially
    expect(screen.getByTestId("activity-day-2026-11-26")).toBeInTheDocument();
    expect(screen.getByTestId("activity-day-2026-11-10")).toBeInTheDocument();
    expect(screen.getByTestId("activity-day-2026-09-15")).toBeInTheDocument();

    // Event type filter rail has All, Commits, Pull Requests, Reviews, Issues
    const sidebar = within(activitySection).getByTestId("activity-filter-sidebar");
    fireEvent.click(within(sidebar).getByRole("button", { name: /Pull Requests/i }));
    expect(screen.getByTestId("activity-day-2026-11-10")).toBeInTheDocument();
    expect(screen.queryByTestId("activity-day-2026-11-26")).toBeNull();
    expect(screen.queryByTestId("activity-day-2026-09-15")).toBeNull();

    // Switch back to All and filter by 7d time range
    fireEvent.click(within(sidebar).getByRole("button", { name: /^All\s*\d+$/i }));
    const rangeGroup = within(sidebar).getByTestId("activity-time-range");
    fireEvent.click(within(rangeGroup).getByRole("button", { name: "7d" }));
    expect(screen.getByTestId("activity-day-2026-11-26")).toBeInTheDocument();
    expect(screen.queryByTestId("activity-day-2026-11-10")).toBeNull();
    expect(screen.queryByTestId("activity-day-2026-09-15")).toBeNull();

    // Issues filter shows empty state with Clear filters action
    fireEvent.click(within(sidebar).getByRole("button", { name: /Issues/i }));
    expect(screen.getByText("No matching activity")).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    expect(screen.getByTestId("activity-day-2026-09-15")).toBeInTheDocument();
  });
});
