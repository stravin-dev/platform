import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, waitFor } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type OrganizationView,
  type PullRequest,
  type SessionUser,
  type UserProfileView,
  type WorkflowRun,
} from "@stravin/ui";
import { OrgProfilePage, UserProfilePage } from "@stravin/profiles";
import { RepoOverviewPage } from "@stravin/code";
import { PRDetailView } from "@stravin/review";
import { RunDetailView } from "@stravin/run";
import SearchPage from "@stravin/index-client";
import {
  OrgSettingsPage,
  RepoSettingsPage,
  TeamSettingsPage,
  UserSettingsPage,
} from "@stravin/settings";
import { App } from "./App";
import { getRouteDocumentTitle, parseRoute } from "./router";

const AUTH_SESSION: SessionUser = {
  authenticated: true,
  user_id: "u-alice",
  username: "alice",
  email: "alice@example.com",
};

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("getRouteDocumentTitle", () => {
  it("formats titles for every parsed route kind", () => {
    expect(getRouteDocumentTitle(parseRoute("/"))).toBe("Dashboard · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/search?q=auth"))).toBe("auth · Search · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/search"))).toBe("Search · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/settings"), "alice")).toBe(
      "alice · User Settings · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/settings"))).toBe("User Settings · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/acme/-/teams/security/settings"))).toBe(
      "acme/security · Team Settings · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/new"))).toBe("New Repository · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/orgs/new"))).toBe("New Organization · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/invitations/tok-1"))).toBe(
      "Accept Invitation · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/u/octocat"))).toBe("octocat · Profile · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/o/acme"))).toBe("acme · Organization · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/acme/-/org/repositories"))).toBe(
      "acme · Repositories · Organization · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/-/org/pulls"))).toBe(
      "acme · Pull Requests · Organization · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/-/org/people"))).toBe(
      "acme · People · Organization · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/-/org/teams"))).toBe(
      "acme · Teams · Organization · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/-/settings"))).toBe(
      "acme · Organization Settings · Stravin",
    );
    expect(
      getRouteDocumentTitle({ kind: "code", org: "acme", repo: "core", mode: "tree", path: "" }),
    ).toBe("acme/core · Code · Stravin");
    expect(getRouteDocumentTitle(parseRoute("/acme/core/blob/main/src/main.go"))).toBe(
      "src/main.go · acme/core · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/tree/main/cmd/server"))).toBe(
      "cmd/server · acme/core · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/commits/main"))).toBe(
      "acme/core · Commits · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/branches"))).toBe(
      "acme/core · Branches · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/tags"))).toBe(
      "acme/core · Tags · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/pulls"))).toBe(
      "acme/core · Pull Requests · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/pulls/42"))).toBe(
      "PR #42 · acme/core · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/actions"))).toBe(
      "acme/core · Actions · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/actions/runs/run-9"))).toBe(
      "Run #run-9 · acme/core · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/queue"))).toBe(
      "acme/core · Merge Queue · Stravin",
    );
    expect(getRouteDocumentTitle(parseRoute("/acme/core/settings"))).toBe(
      "acme/core · Repository Settings · Stravin",
    );
  });
});

describe("dynamic document.title across routes and detail pages", () => {
  beforeEach(() => {
    document.title = "Stravin";
    window.history.replaceState(null, "", "/");
  });

  afterEach(() => {
    document.title = "Stravin";
    window.history.replaceState(null, "", "/");
  });

  it("sets Dashboard · Stravin on home route in App", async () => {
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async () => jsonResponse({})),
    });

    render(<App client={client} initialSession={AUTH_SESSION} />);
    await waitFor(() => {
      expect(document.title).toBe("Dashboard · Stravin");
    });
  });

  it("updates document.title for OrgProfilePage overview and tabs with async display name", async () => {
    const orgProfile: OrganizationView = {
      id: "org-1",
      tenant_id: "acme",
      slug: "acme",
      full_path: "acme",
      display_name: "Acme Corp",
      description: "Engineering org",
      avatar_url: "",
      website_url: "",
      location: "",
      verified_domain: "",
      domain_verified: false,
      pinned_repo_ids: [],
      depth: 0,
      member_count: 5,
      team_count: 1,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(orgProfile);
        return jsonResponse([]);
      }),
    });

    const { rerender } = render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <OrgProfilePage org="acme" client={client} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(document.title).toBe("Acme Corp · Organization · Stravin");
    });

    rerender(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <OrgProfilePage org="acme" initialTab="repositories" client={client} />
      </AuthProvider>,
    );
    await waitFor(() => {
      expect(document.title).toBe("Acme Corp · Repositories · Organization · Stravin");
    });

    rerender(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <OrgProfilePage org="acme" initialTab="teams" client={client} />
      </AuthProvider>,
    );
    await waitFor(() => {
      expect(document.title).toBe("Acme Corp · Teams · Organization · Stravin");
    });
  });

  it("updates document.title for UserProfilePage once display name loads", async () => {
    const userProfile: UserProfileView = {
      principal_id: "u-octocat",
      tenant_id: "default",
      username: "octocat",
      display_name: "Mona Octocat",
      bio: "",
      company: "",
      location: "",
      website_url: "",
      avatar_url: "",
      pinned_repo_ids: [],
      follower_count: 10,
      following_count: 3,
      is_following: false,
      ssh_signing_verified: false,
      gpg_signing_verified: false,
      commit_signing_verified: false,
      organizations: [],
      updated_at: "2026-01-01T00:00:00Z",
    };
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async (input) => {
        const url = String(input);
        if (url.includes("/api/v1/users/octocat/contributions")) {
          return jsonResponse({ total_contributions: 0, days: [] });
        }
        if (url.endsWith("/api/v1/users/octocat")) return jsonResponse(userProfile);
        return jsonResponse([]);
      }),
    });

    render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <UserProfilePage username="octocat" client={client} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(document.title).toBe("octocat (Mona Octocat) · Profile · Stravin");
    });
  });

  it("sets RepoOverviewPage document.title for root code view and file view", async () => {
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async () => jsonResponse({}, 404)),
    });

    const { unmount } = render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <RepoOverviewPage org="acme" repo="core" client={client} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(document.title).toBe("acme/core · Code · Stravin");
    });
    unmount();

    render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <RepoOverviewPage
          org="acme"
          repo="core"
          initialMode="blob"
          initialRef="main"
          initialPath="src/main.go"
          client={client}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(document.title).toBe("src/main.go · acme/core · Stravin");
    });
  });

  it("updates PRDetailView document.title from fallback to PR title once loaded", async () => {
    const pr: PullRequest = {
      id: "42",
      tenant_id: "acme",
      repo_id: "acme/core",
      number: 42,
      title: "Fix auth race condition",
      description: "Fixes token refresh race",
      author_id: "u-alice",
      author_username: "alice",
      source_branch: "fix/auth",
      target_branch: "main",
      head_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      base_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "UNVERIFIED",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-02T00:00:00Z",
    };

    let resolvePrDetail!: (value: Response) => void;
    const prDetailPromise = new Promise<Response>((resolve) => {
      resolvePrDetail = resolve;
    });

    const client = new StravinApiClient({
      fetchImpl: vi.fn(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/v1/review/repos/acme%2Fcore/pulls/42")) {
          return prDetailPromise;
        }
        if (url.includes("/api/v1/gate/")) {
          return jsonResponse({ error: "not found" }, 404);
        }
        return jsonResponse({ files: [], commits: [], reviews: [], comments: [] });
      }),
    });

    render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <PRDetailView repoId="acme/core" prId="42" onBack={() => {}} onSelectPr={() => {}} />
      </AuthProvider>,
    );

    expect(document.title).toBe("PR #42 · acme/core · Stravin");

    resolvePrDetail(jsonResponse({ pull_request: pr, stack_members: [] }));

    await waitFor(() => {
      expect(document.title).toBe("Fix auth race condition · #42 · acme/core · Stravin");
    });
  });

  it("updates RunDetailView document.title with workflow name", async () => {
    const run: WorkflowRun = {
      id: "run-9",
      tenant_id: "acme",
      repo_id: "acme/core",
      workflow_name: "CI Build",
      workflow_path: ".stravin/workflows/ci.yml",
      trigger_event: "push",
      ref_name: "refs/heads/main",
      commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      tree_oid: "cccccccccccccccccccccccccccccccccccccccc",
      temporal_workflow_id: "wf-9",
      temporal_run_id: "tr-9",
      actor_id: "u-alice",
      status: "COMPLETED",
      conclusion: "SUCCESS",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async () => jsonResponse({ run, jobs: [] })),
    });

    render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <RunDetailView runId="run-9" repoId="acme/core" initialRun={run} onBack={() => {}} />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(document.title).toBe("CI Build · Run #run-9 · acme/core · Stravin");
    });
  });

  it("updates SearchPage document.title for empty and non-empty queries", async () => {
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async () =>
        jsonResponse({
          query: "auth",
          type: "code",
          counts: {
            code: 0,
            pull_requests: 0,
            actions: 0,
            repositories: 0,
            commits: 0,
            organizations: 0,
            users: 0,
          },
          code: [],
          pull_requests: [],
          actions: [],
          repositories: [],
          commits: [],
          organizations: [],
          users: [],
        }),
      ),
    });

    const { rerender } = render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <SearchPage initialQuery="" />
      </AuthProvider>,
    );
    expect(document.title).toBe("Search · Stravin");

    rerender(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <SearchPage initialQuery="auth" />
      </AuthProvider>,
    );
    await waitFor(() => {
      expect(document.title).toBe("auth · Search · Stravin");
    });
  });

  it("sets document.title across Repo, Org, User, and Team Settings pages", async () => {
    const orgProfile: OrganizationView = {
      id: "org-1",
      tenant_id: "acme",
      slug: "acme",
      full_path: "acme",
      display_name: "Acme Corp",
      description: "",
      avatar_url: "",
      website_url: "",
      location: "",
      verified_domain: "",
      domain_verified: false,
      pinned_repo_ids: [],
      depth: 0,
      member_count: 1,
      team_count: 1,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    const client = new StravinApiClient({
      fetchImpl: vi.fn(async (input) => {
        const url = String(input);
        if (url.endsWith("/api/v1/orgs/acme")) return jsonResponse(orgProfile);
        return jsonResponse([]);
      }),
    });

    const repoView = render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <RepoSettingsPage org="acme" repo="core" />
      </AuthProvider>,
    );
    expect(document.title).toBe("acme/core · Repository Settings · Stravin");
    repoView.unmount();

    const orgView = render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <OrgSettingsPage org="acme" client={client} />
      </AuthProvider>,
    );
    await waitFor(() => {
      expect(document.title).toBe("Acme Corp · Organization Settings · Stravin");
    });
    orgView.unmount();

    const userView = render(
      <ThemeProvider>
        <AuthProvider client={client} initialSession={AUTH_SESSION}>
          <UserSettingsPage />
        </AuthProvider>
      </ThemeProvider>,
    );
    expect(document.title).toBe("alice · User Settings · Stravin");
    userView.unmount();

    const teamView = render(
      <AuthProvider client={client} initialSession={AUTH_SESSION}>
        <TeamSettingsPage org="acme" team="security" />
      </AuthProvider>,
    );
    expect(document.title).toBe("acme/security · Team Settings · Stravin");
    teamView.unmount();
  });
});
