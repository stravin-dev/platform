import { describe, expect, it } from "vitest";
import { parseRoute } from "./router";

describe("Shell URL router", () => {
  it("routes / to home without any hardcoded org or repo fallback", () => {
    expect(parseRoute("/")).toEqual({ kind: "home" });
  });

  it("routes /u/:username to User Profile", () => {
    expect(parseRoute("/u/benwart")).toEqual({
      kind: "user",
      username: "benwart",
    });
  });

  it("routes /:org and /o/:org to Org Profile without colliding with reserved routes", () => {
    expect(parseRoute("/acme")).toEqual({
      kind: "org",
      org: "acme",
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

  it("routes /:org/:repo, tree, blob, and repo-scoped tabs accurately", () => {
    expect(parseRoute("/acme/widgets")).toEqual({
      kind: "code",
      org: "acme",
      repo: "widgets",
      mode: "tree",
      path: "",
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
});
