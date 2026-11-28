import { describe, expect, it } from "vitest";
import { parseRoute } from "./router";

describe("Shell URL router", () => {
  it("routes /u/:username to User Profile", () => {
    expect(parseRoute("/u/benwart")).toEqual({
      kind: "user",
      username: "benwart",
    });
  });

  it("routes /:org and /o/:org to Org Profile without colliding with reserved tabs", () => {
    expect(parseRoute("/stravin-dev")).toEqual({
      kind: "org",
      org: "stravin-dev",
    });
    expect(parseRoute("/o/stravin-dev")).toEqual({
      kind: "org",
      org: "stravin-dev",
    });

    expect(parseRoute("/pulls")).toEqual({
      kind: "repo-tab",
      org: "stravin-dev",
      repo: "platform",
      tab: "pulls",
    });
    expect(parseRoute("/actions")).toEqual({
      kind: "repo-tab",
      org: "stravin-dev",
      repo: "platform",
      tab: "actions",
    });
    expect(parseRoute("/queue")).toEqual({
      kind: "repo-tab",
      org: "stravin-dev",
      repo: "platform",
      tab: "queue",
    });
    expect(parseRoute("/search")).toEqual({
      kind: "repo-tab",
      org: "stravin-dev",
      repo: "platform",
      tab: "search",
    });
    expect(parseRoute("/settings")).toEqual({
      kind: "repo-tab",
      org: "stravin-dev",
      repo: "platform",
      tab: "settings",
    });
  });

  it("routes /:org/:repo, tree, blob, and repo-scoped tabs accurately", () => {
    expect(parseRoute("/stravin-dev/core")).toEqual({
      kind: "code",
      org: "stravin-dev",
      repo: "core",
      mode: "tree",
      path: "",
    });
    expect(parseRoute("/stravin-dev/core/tree/main/internal/pack")).toEqual({
      kind: "code",
      org: "stravin-dev",
      repo: "core",
      mode: "tree",
      ref: "main",
      path: "internal/pack",
    });
    expect(parseRoute("/stravin-dev/core/blob/v1.12.1/cmd/main.go")).toEqual({
      kind: "code",
      org: "stravin-dev",
      repo: "core",
      mode: "blob",
      ref: "v1.12.1",
      path: "cmd/main.go",
    });
    expect(parseRoute("/stravin-dev/core/pulls")).toEqual({
      kind: "repo-tab",
      org: "stravin-dev",
      repo: "core",
      tab: "pulls",
    });
  });

  it("routes /new, /orgs/new, and /invitations/:token without colliding with org slugs", () => {
    expect(parseRoute("/new")).toEqual({
      kind: "new-repo",
    });
    expect(parseRoute("/new?owner=stravin-dev")).toEqual({
      kind: "new-repo",
      defaultOwner: "stravin-dev",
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
