import { describe, expect, it } from "vitest";
import { buildActionsPath, buildPullsPath, parseRoute } from "./router";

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
      kind: "repo-tab",
      org: "acme/eng/payments",
      repo: "ledger",
      tab: "queue",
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
});
