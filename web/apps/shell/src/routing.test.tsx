import { describe, expect, it } from "vitest";
import {
  buildActionsPath,
  buildCodePath,
  buildPullsPath,
  buildTeamSettingsPath,
  getRouteDocumentTitle,
  parseRoute,
  resolveRefAndPath,
  shortenRefName,
} from "./router";

describe("Shell URL router", () => {
  it("routes / to home without any hardcoded org or repo fallback", () => {
    expect(parseRoute("/")).toEqual({ kind: "home" });
  });

  it("routes /u/:username to User Profile and supports ?tab=", () => {
    expect(parseRoute("/u/benwart")).toEqual({
      kind: "user",
      username: "benwart",
    });
    expect(parseRoute("/u/benwart?tab=repositories")).toEqual({
      kind: "user",
      username: "benwart",
      initialTab: "repositories",
    });
    expect(parseRoute("/u/benwart?tab=activity")).toEqual({
      kind: "user",
      username: "benwart",
      initialTab: "activity",
    });
    expect(parseRoute("/u/benwart?tab=unknown")).toEqual({
      kind: "user",
      username: "benwart",
    });
  });

  it("routes bare 1-segment paths to resolve (preserving ?tab=) and legacy /o/:org to Org Profile without colliding with reserved routes", () => {
    expect(parseRoute("/acme")).toEqual({
      kind: "resolve",
      path: "acme",
    });
    expect(parseRoute("/benwart?tab=repositories")).toEqual({
      kind: "resolve",
      path: "benwart",
      tab: "repositories",
    });
    expect(parseRoute("/benwart?tab=organizations")).toEqual({
      kind: "resolve",
      path: "benwart",
      tab: "organizations",
    });
    expect(parseRoute("/o/acme")).toEqual({
      kind: "org",
      org: "acme",
    });

    expect(parseRoute("/search")).toEqual({ kind: "search" });
    expect(parseRoute("/settings")).toEqual({ kind: "settings" });
    expect(parseRoute("/pulls")).toEqual({ kind: "home" });
    expect(parseRoute("/actions")).toEqual({ kind: "home" });
    expect(parseRoute("/queue")).toEqual({ kind: "home" });
  });

  it("routes bare multi-segment paths to resolve while keeping tree, blob, and repo-scoped tabs direct", () => {
    expect(parseRoute("/acme/widgets")).toEqual({
      kind: "resolve",
      path: "acme/widgets",
    });
    expect(parseRoute("/acme/widgets/tree/main/internal/pack")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      ref: "main",
      path: "internal/pack",
    });
    expect(parseRoute("/acme/widgets/blob/v1.12.1/cmd/main.go")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "blob",
      ref: "v1.12.1",
      path: "cmd/main.go",
    });
    expect(parseRoute("/acme/widgets/pulls")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
    });
    expect(parseRoute("/acme/widgets/commits")).toEqual({
      kind: "commits",
      org: "acme",
      repo: "widgets",
    });
    expect(parseRoute("/acme/widgets/commits/main")).toEqual({
      kind: "commits",
      org: "acme",
      repo: "widgets",
      ref: "main",
    });
    expect(parseRoute("/acme/widgets/commits/feat%2Flsm-pack?path=cmd/main.go")).toEqual({
      kind: "commits",
      org: "acme",
      repo: "widgets",
      ref: "feat/lsm-pack",
      path: "cmd/main.go",
    });
  });

  it("routes /new, /orgs/new, and /invitations/:token without colliding with org slugs", () => {
    expect(parseRoute("/new")).toEqual({
      kind: "new-repo",
    });
    expect(parseRoute("/new?owner=acme")).toEqual({
      kind: "new-repo",
      defaultOwner: "acme",
    });
    expect(parseRoute("/new?owner=acme&returnTo=%2Facme%3Ftab%3Drepositories")).toEqual({
      kind: "new-repo",
      defaultOwner: "acme",
      returnTo: "/acme?tab=repositories",
    });
    expect(parseRoute("/new?returnTo=%2Fbenwart%3Ftab%3Drepositories")).toEqual({
      kind: "new-repo",
      returnTo: "/benwart?tab=repositories",
    });
    expect(parseRoute("/orgs/new")).toEqual({
      kind: "new-org",
    });
    expect(parseRoute("/invitations/tok_abc123")).toEqual({
      kind: "accept-invitation",
      token: "tok_abc123",
    });
  });

  it("routes bounded nested org paths (depth 0..3) and /-/ resource sub-routes cleanly", () => {
    expect(parseRoute("/o/acme/eng")).toEqual({
      kind: "org",
      org: "acme/eng",
    });
    expect(parseRoute("/o/acme/eng/payments/core")).toEqual({
      kind: "org",
      org: "acme/eng/payments/core",
    });
    expect(parseRoute("/acme/eng/payments")).toEqual({
      kind: "resolve",
      path: "acme/eng/payments",
    });
    expect(parseRoute("/acme/eng/payments/core/app")).toEqual({
      kind: "resolve",
      path: "acme/eng/payments/core/app",
    });
    expect(parseRoute("/acme/-/settings")).toEqual({
      kind: "org",
      org: "acme",
      initialTab: "settings",
    });
    expect(parseRoute("/acme/eng/-/org/settings")).toEqual({
      kind: "org",
      org: "acme/eng",
      initialTab: "settings",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/pulls")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "pulls",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/actions")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "actions",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/queue")).toEqual({
      kind: "code",
      org: "acme/eng/payments",
      repo: "ledger",
      mode: "tree",
      path: "",
    });
    expect(parseRoute("/acme/core/queue")).toEqual({
      kind: "code",
      org: "acme",
      repo: "core",
      mode: "tree",
      path: "",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/settings")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "settings",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/commits/main?path=go.mod")).toEqual({
      kind: "commits",
      org: "acme/eng/payments",
      repo: "ledger",
      ref: "main",
      path: "go.mod",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/blob/main/cmd/main.go")).toEqual({
      kind: "code",
      org: "acme/eng/payments",
      repo: "ledger",
      mode: "blob",
      ref: "main",
      path: "cmd/main.go",
    });
    expect(parseRoute("/acme/widgets/-/pulls")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
    });
  });

  it("parses Pull Request detail deep links for top-level and nested orgs (#129)", () => {
    expect(parseRoute("/acme/widgets/pulls/pr-42")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "pr-42",
    });
    expect(parseRoute("/acme/widgets/pulls/1")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "1",
    });
    expect(parseRoute("/acme/widgets/-/pulls/pr-42")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "pr-42",
    });
    expect(parseRoute("/acme/eng/widgets/pulls/pr-42")).toEqual({
      kind: "repo-tab",
      org: "acme/eng",
      repo: "widgets",
      tab: "pulls",
      prId: "pr-42",
    });
    expect(parseRoute("/acme/eng/payments/ledger/pulls/7")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "pulls",
      prId: "7",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/pulls/7")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "pulls",
      prId: "7",
    });
    // Ensure code tree paths containing a "pulls" folder are not misparsed as PR detail routes.
    expect(parseRoute("/acme/widgets/tree/main/pulls/foo")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      ref: "main",
      path: "pulls/foo",
    });
  });

  it("routes top-level and nested org /{org}/{repo}/branches to BranchesPage (#145)", () => {
    expect(parseRoute("/acme/widgets/branches")).toEqual({
      kind: "branches",
      org: "acme",
      repo: "widgets",
    });
    expect(parseRoute("/acme/eng/widgets/branches")).toEqual({
      kind: "branches",
      org: "acme/eng",
      repo: "widgets",
    });
    expect(parseRoute("/acme/eng/payments/ledger/branches")).toEqual({
      kind: "branches",
      org: "acme/eng/payments",
      repo: "ledger",
    });
    expect(parseRoute("/acme/eng/widgets/-/branches")).toEqual({
      kind: "branches",
      org: "acme/eng",
      repo: "widgets",
    });
    expect(parseRoute("/acme/widgets/tree/main/branches")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      ref: "main",
      path: "branches",
    });
  });

  it("routes top-level and nested org /{org}/{repo}/tags to TagsPage (#147)", () => {
    expect(parseRoute("/acme/widgets/tags")).toEqual({
      kind: "tags",
      org: "acme",
      repo: "widgets",
    });
    expect(parseRoute("/acme/eng/widgets/tags")).toEqual({
      kind: "tags",
      org: "acme/eng",
      repo: "widgets",
    });
    expect(parseRoute("/acme/eng/payments/ledger/tags")).toEqual({
      kind: "tags",
      org: "acme/eng/payments",
      repo: "ledger",
    });
    expect(parseRoute("/acme/eng/widgets/-/tags")).toEqual({
      kind: "tags",
      org: "acme/eng",
      repo: "widgets",
    });
    expect(parseRoute("/acme/widgets/tree/main/tags")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      ref: "main",
      path: "tags",
    });
  });

  it("parses and builds Actions run detail deep links for top-level and nested orgs (#167)", () => {
    expect(parseRoute("/acme/widgets/actions/runs/run_123")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "actions",
      runId: "run_123",
    });
    expect(parseRoute("/acme/widgets/-/actions/runs/run_123")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "actions",
      runId: "run_123",
    });
    expect(parseRoute("/acme/eng/widgets/actions/runs/run_123")).toEqual({
      kind: "repo-tab",
      org: "acme/eng",
      repo: "widgets",
      tab: "actions",
      runId: "run_123",
    });
    expect(parseRoute("/acme/eng/payments/ledger/actions/runs/run_456")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "actions",
      runId: "run_456",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/actions/runs/run_456")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "actions",
      runId: "run_456",
    });
    // Code tree paths containing actions/runs must not be misparsed as Actions run detail routes.
    expect(parseRoute("/acme/widgets/tree/main/actions/runs/foo")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      ref: "main",
      path: "actions/runs/foo",
    });

    expect(buildActionsPath("acme", "widgets")).toBe("/acme/widgets/actions");
    expect(buildActionsPath("acme", "widgets", "run_123")).toBe(
      "/acme/widgets/actions/runs/run_123",
    );
    expect(buildActionsPath("acme/eng", "widgets")).toBe("/acme/eng/widgets/-/actions");
    expect(buildActionsPath("acme/eng", "widgets", "run_123")).toBe(
      "/acme/eng/widgets/-/actions/runs/run_123",
    );
    expect(buildActionsPath("acme", "widgets", "run/with space")).toBe(
      "/acme/widgets/actions/runs/run%2Fwith%20space",
    );
  });

  it("parses and validates ?pr=<number> return origin on Actions run detail routes (#194)", () => {
    expect(parseRoute("/acme/widgets/actions/runs/run_123?pr=42")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "actions",
      runId: "run_123",
      returnPrNumber: "42",
    });
    expect(parseRoute("/acme/eng/widgets/-/actions/runs/run_123?pr=7")).toEqual({
      kind: "repo-tab",
      org: "acme/eng",
      repo: "widgets",
      tab: "actions",
      runId: "run_123",
      returnPrNumber: "7",
    });
    expect(parseRoute("/acme/eng/widgets/actions/runs/run_123?pr=99")).toEqual({
      kind: "repo-tab",
      org: "acme/eng",
      repo: "widgets",
      tab: "actions",
      runId: "run_123",
      returnPrNumber: "99",
    });
    // Invalid or unsafe ?pr values are ignored
    for (const bad of ["0", "-1", "01", "abc", "../evil", "42/../../settings"]) {
      expect(
        parseRoute(`/acme/widgets/actions/runs/run_123?pr=${encodeURIComponent(bad)}`),
      ).toEqual({
        kind: "repo-tab",
        org: "acme",
        repo: "widgets",
        tab: "actions",
        runId: "run_123",
      });
    }
  });

  it("parses and builds Pull Request tab deep links for top-level, nested-org, and /-/ routes (#171)", () => {
    expect(parseRoute("/acme/widgets/pulls/42/overview")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
      prTab: "overview",
    });
    expect(parseRoute("/acme/widgets/pulls/42/commits")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
      prTab: "commits",
    });
    expect(parseRoute("/acme/widgets/pulls/42/checks")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
      prTab: "checks",
    });
    expect(parseRoute("/acme/widgets/pulls/42/files")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
      prTab: "files",
    });
    expect(parseRoute("/acme/widgets/-/pulls/42/files")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
      prTab: "files",
    });
    expect(parseRoute("/acme/eng/widgets/pulls/42/checks")).toEqual({
      kind: "repo-tab",
      org: "acme/eng",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
      prTab: "checks",
    });
    expect(parseRoute("/acme/eng/payments/ledger/pulls/7/commits")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "pulls",
      prId: "7",
      prTab: "commits",
    });
    expect(parseRoute("/acme/eng/payments/ledger/-/pulls/7/files")).toEqual({
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "pulls",
      prId: "7",
      prTab: "files",
    });
    // Unknown PR tab segment falls back to default (no prTab).
    expect(parseRoute("/acme/widgets/pulls/42/unknown")).toEqual({
      kind: "repo-tab",
      org: "acme",
      repo: "widgets",
      tab: "pulls",
      prId: "42",
    });
    // Code tree paths containing pulls/{id}/files must not be misparsed as PR routes.
    expect(parseRoute("/acme/widgets/tree/main/pulls/42/files")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      ref: "main",
      path: "pulls/42/files",
    });

    expect(buildPullsPath("acme", "widgets")).toBe("/acme/widgets/pulls");
    expect(buildPullsPath("acme", "widgets", "42")).toBe("/acme/widgets/pulls/42");
    expect(buildPullsPath("acme", "widgets", "42", "overview")).toBe("/acme/widgets/pulls/42");
    expect(buildPullsPath("acme", "widgets", "42", "commits")).toBe(
      "/acme/widgets/pulls/42/commits",
    );
    expect(buildPullsPath("acme", "widgets", "42", "checks")).toBe(
      "/acme/widgets/pulls/42/checks",
    );
    expect(buildPullsPath("acme", "widgets", "42", "files")).toBe(
      "/acme/widgets/pulls/42/files",
    );
    expect(buildPullsPath("acme/eng", "widgets", "42", "overview")).toBe(
      "/acme/eng/widgets/-/pulls/42",
    );
    expect(buildPullsPath("acme/eng", "widgets", "42", "files")).toBe(
      "/acme/eng/widgets/-/pulls/42/files",
    );
  });

  it("builds short-ref tree/blob URLs with unencoded slashes and nested-org /-/ rules", () => {
    expect(shortenRefName("refs/heads/main")).toBe("main");
    expect(shortenRefName("refs/heads/feat/login")).toBe("feat/login");
    expect(shortenRefName("refs/tags/v1.0.0")).toBe("v1.0.0");
    expect(shortenRefName("714c661")).toBe("714c661");

    expect(buildCodePath("hello", "bar", "blob", "refs/heads/main", "README.md")).toBe(
      "/hello/bar/blob/main/README.md",
    );
    expect(buildCodePath("hello", "bar", "tree", "refs/tags/v1.0.0", "docs")).toBe(
      "/hello/bar/tree/v1.0.0/docs",
    );
    expect(buildCodePath("hello", "bar", "blob", "714c661", "README.md")).toBe(
      "/hello/bar/blob/714c661/README.md",
    );
    expect(buildCodePath("hello", "bar", "blob", "refs/heads/feat/login", "README.md")).toBe(
      "/hello/bar/blob/feat/login/README.md",
    );
    expect(buildCodePath("hello/world", "bar", "blob", "feat/login", "README.md")).toBe(
      "/hello/world/bar/-/blob/feat/login/README.md",
    );
    expect(buildCodePath("hello", "bar", "tree", "feat/a b#1")).toBe(
      "/hello/bar/tree/feat/a%20b%231",
    );
    expect(buildCodePath("hello", "bar", "tree", "refs/heads/main", "", "main")).toBe(
      "/hello/bar",
    );
  });

  it("parses legacy refs%2Fheads%2F and refs%2Ftags%2F URLs and resolves unencoded slash refs", () => {
    expect(parseRoute("/hello/bar/blob/refs%2Fheads%2Fmain/README.md")).toEqual({
      kind: "code",
      org: "hello",
      repo: "bar",
      mode: "blob",
      ref: "refs/heads/main",
      path: "README.md",
    });
    expect(parseRoute("/hello/bar/tree/refs%2Ftags%2Fv1.0.0/docs")).toEqual({
      kind: "code",
      org: "hello",
      repo: "bar",
      mode: "tree",
      ref: "refs/tags/v1.0.0",
      path: "docs",
    });
    expect(parseRoute("/hello/world/bar/-/blob/feat/login/README.md")).toEqual({
      kind: "code",
      org: "hello/world",
      repo: "bar",
      mode: "blob",
      ref: "feat",
      path: "login/README.md",
    });

    const refs = [
      { name: "refs/heads/main", short_name: "main" },
      { name: "refs/heads/feat", short_name: "feat" },
      { name: "refs/heads/feat/login", short_name: "feat/login" },
      { name: "refs/tags/release/v2.0.0", short_name: "release/v2.0.0" },
    ];
    expect(resolveRefAndPath("feat/login/README.md", refs)).toEqual({
      ref: "feat/login",
      path: "README.md",
    });
    expect(resolveRefAndPath("feat/login", refs)).toEqual({
      ref: "feat/login",
      path: "",
    });
    expect(resolveRefAndPath("release/v2.0.0/docs/guide.md", refs)).toEqual({
      ref: "release/v2.0.0",
      path: "docs/guide.md",
    });
    expect(resolveRefAndPath("714c661/README.md", refs)).toEqual({
      ref: "714c661",
      path: "README.md",
    });
  });

  it("routes single-commit detail URLs for both top-level and nested orgs (#182)", () => {
    const sha = "e06924289ab34cd56ef7890123456789abcdef01";
    expect(parseRoute(`/acme/widgets/commit/${sha}`)).toEqual({
      kind: "commits",
      org: "acme",
      repo: "widgets",
      ref: sha,
    });
    expect(parseRoute(`/acme/eng/payments/ledger/-/commit/${sha}`)).toEqual({
      kind: "commits",
      org: "acme/eng/payments",
      repo: "ledger",
      ref: sha,
    });
  });

  it("falls back /{org_path}/-/teams/{team}/settings and /{org_path}/-/org/teams to org overview (#305)", () => {
    expect(parseRoute("/acme/-/teams/core-eng/settings")).toEqual({
      kind: "org",
      org: "acme",
    });
    expect(parseRoute("/acme/eng/payments/-/teams/security-audit/settings")).toEqual({
      kind: "org",
      org: "acme/eng/payments",
    });
    expect(parseRoute("/acme/-/org/teams")).toEqual({
      kind: "org",
      org: "acme",
    });
    expect(parseRoute("/o/acme?tab=teams")).toEqual({
      kind: "org",
      org: "acme",
    });
    expect(buildTeamSettingsPath("acme/eng", "core-eng")).toBe(
      "/acme/eng/-/teams/core-eng/settings",
    );
  });

  it("parses organizations tab on org routes and sets document title (#325)", () => {
    expect(parseRoute("/o/acme?tab=organizations")).toEqual({
      kind: "org",
      org: "acme",
      initialTab: "organizations",
    });
    expect(parseRoute("/o/acme/eng?tab=organizations")).toEqual({
      kind: "org",
      org: "acme/eng",
      initialTab: "organizations",
    });
    expect(parseRoute("/acme/eng/-/org/organizations")).toEqual({
      kind: "org",
      org: "acme/eng",
      initialTab: "organizations",
    });
    expect(parseRoute("/acme?tab=organizations")).toEqual({
      kind: "resolve",
      path: "acme",
      tab: "organizations",
    });
    expect(
      getRouteDocumentTitle({
        kind: "org",
        org: "acme/eng",
        initialTab: "organizations",
      }),
    ).toBe("acme/eng · Organizations · Organization · Stravin");
  });
});
