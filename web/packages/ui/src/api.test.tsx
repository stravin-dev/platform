import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import {
  CSRF_COOKIE_NAME,
  CSRF_HEADER_NAME,
  StravinApiClient,
  VerifiedBadge,
  readCsrfCookie,
} from "./index";

describe("readCsrfCookie", () => {
  it("extracts stravin_csrf from a cookie string", () => {
    expect(readCsrfCookie(`foo=bar; ${CSRF_COOKIE_NAME}=tok_abc123; baz=qux`)).toBe(
      "tok_abc123",
    );
  });

  it("returns empty string when missing", () => {
    expect(readCsrfCookie("other=1")).toBe("");
  });
});

describe("StravinApiClient CSRF and credentials", () => {
  it("attaches credentials: include and X-CSRF-Token on mutating requests", async () => {
    document.cookie = `${CSRF_COOKIE_NAME}=csrf_live_999; path=/`;

    const fetchMock = vi.fn<typeof fetch>(async () =>
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    await client.request("/api/v1/review/repos/platform/pulls", {
      method: "POST",
      body: { title: "Test PR" },
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [, init] = fetchMock.mock.calls[0]!;
    expect(init?.credentials).toBe("include");
    expect((init?.headers as Record<string, string>)[CSRF_HEADER_NAME]).toBe(
      "csrf_live_999",
    );
  });

  it("does not attach X-CSRF-Token on GET requests", async () => {
    document.cookie = `${CSRF_COOKIE_NAME}=csrf_live_999; path=/`;

    const fetchMock = vi.fn<typeof fetch>(async () =>
      new Response(JSON.stringify({ pull_requests: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    await client.listPullRequests("platform", "OPEN");

    const [, init] = fetchMock.mock.calls[0]!;
    expect(init?.credentials).toBe("include");
    expect((init?.headers as Record<string, string>)[CSRF_HEADER_NAME]).toBeUndefined();
  });
});

describe("VerifiedBadge", () => {
  it("renders Verified status with key fingerprint and signer tooltip", () => {
    render(
      <VerifiedBadge
        status="VERIFIED"
        keyFingerprint="SHA256:abcdef1234567890"
        signerEmail="alice@stravin.dev"
      />,
    );

    const badge = screen.getByText("Verified").closest("[title]");
    expect(badge).toBeInTheDocument();
    expect(badge?.getAttribute("title")).toContain("SHA256:abcdef1234567890");
    expect(badge?.getAttribute("title")).toContain("alice@stravin.dev");
  });

  it("renders Invalid Sig for INVALID_SIGNATURE", () => {
    render(<VerifiedBadge status="INVALID_SIGNATURE" />);
    expect(screen.getByText("Invalid Sig")).toBeInTheDocument();
  });
});

describe("Wave 5 Profile, Org, and Repo Overview API client methods", () => {
  it("calls expected BFF paths for profiles, orgs, and repo code browser", async () => {
    const calls: Array<{ url: string; method: string }> = [];
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      calls.push({ url: String(input), method: init?.method ?? "GET" });
      return new Response(
        JSON.stringify({ repositories: [], members: [], teams: [], organizations: [] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    await client.getUserProfile("benwart");
    await client.updateUserProfile("benwart", { bio: "Hi" });
    await client.followUser("benwart");
    await client.unfollowUser("benwart");
    await client.getUserContributions("benwart");
    await client.listUserRepos("benwart", { q: "core", language: "Go" });
    await client.getOrgProfile("stravin-dev");
    await client.listOrgRepos("stravin-dev", { type: "public", sort: "stars" });
    await client.listOrgMembers("stravin-dev");
    await client.listOrgTeams("stravin-dev");
    await client.getRepoOverview("stravin-dev", "core", "main");
    await client.listRepoRefs("stravin-dev", "core");
    await client.getRepoTree("stravin-dev", "core", "main", "cmd");
    await client.getRepoBlob("stravin-dev", "core", "main", "README.md");
    await client.getRepoReadme("stravin-dev", "core", "main");

    expect(calls).toEqual([
      { url: "/api/v1/users/benwart", method: "GET" },
      { url: "/api/v1/users/benwart", method: "PATCH" },
      { url: "/api/v1/users/benwart/follow", method: "POST" },
      { url: "/api/v1/users/benwart/follow", method: "DELETE" },
      { url: "/api/v1/users/benwart/contributions", method: "GET" },
      { url: "/api/v1/users/benwart/repos?q=core&language=Go", method: "GET" },
      { url: "/api/v1/orgs/stravin-dev", method: "GET" },
      { url: "/api/v1/orgs/stravin-dev/repos?type=public&sort=stars", method: "GET" },
      { url: "/api/v1/orgs/stravin-dev/members", method: "GET" },
      { url: "/api/v1/orgs/stravin-dev/teams", method: "GET" },
      { url: "/api/v1/repos/stravin-dev/core/overview?ref=main", method: "GET" },
      { url: "/api/v1/repos/stravin-dev/core/refs", method: "GET" },
      { url: "/api/v1/repos/stravin-dev/core/tree?ref=main&path=cmd", method: "GET" },
      { url: "/api/v1/repos/stravin-dev/core/blob?ref=main&path=README.md", method: "GET" },
      { url: "/api/v1/repos/stravin-dev/core/readme?ref=main", method: "GET" },
    ]);
    expect(client.getRepoRawBlobUrl("stravin-dev", "core", "main", "icon.svg")).toBe(
      "/api/v1/repos/stravin-dev/core/blob?ref=main&path=icon.svg&raw=true",
    );
    expect(client.getRepoDirectoryDownloadUrl("stravin-dev", "core", "main", ".github/workflows")).toBe(
      "/api/v1/repos/stravin-dev/core/archive?ref=main&path=.github%2Fworkflows",
    );
  });

  it("evaluates PR policies on 200 and 422 and throws ApiError on 502", async () => {
    const requests: Array<{ url: string; method: string; body: unknown; headers: Record<string, string> }> = [];
    let nextStatus = 422;
    let nextBody: unknown = {
      evaluated_policy_digest: "epd_1234567890abcdef",
      base_oid: "aaa",
      head_oid: "bbb",
      mergeable: false,
      eligible: false,
      enforced_result: "FAILED",
      shadow_result: "EVALUATE_FAILED",
      failing_rule_ids: ["r1"],
      rulesets: [],
      requirements: [],
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      requests.push({
        url: String(input),
        method: init?.method ?? "GET",
        body: init?.body ? JSON.parse(String(init.body)) : undefined,
        headers: (init?.headers ?? {}) as Record<string, string>,
      });
      return new Response(JSON.stringify(nextBody), {
        status: nextStatus,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({
      baseUrl: "",
      fetchImpl: fetchMock as unknown as typeof fetch,
    });

    const blocked = await client.evaluatePRPolicies({
      repo_id: "acme/widgets",
      pr_id: "pr_1",
      target_ref: "refs/heads/main",
      base_oid: "aaa",
      head_oid: "bbb",
      review_state_rev: 3,
    });
    expect(blocked.mergeable).toBe(false);
    expect(blocked.evaluated_policy_digest).toBe("epd_1234567890abcdef");
    expect(requests[0]?.url).toBe("/api/v1/gate/policies/evaluate");
    expect(requests[0]?.body).toEqual({
      repo_id: "acme/widgets",
      pr_id: "pr_1",
      target_ref: "refs/heads/main",
      base_oid: "aaa",
      head_oid: "bbb",
      review_state_rev: 3,
    });

    nextStatus = 502;
    nextBody = { error: "web: upstream unavailable" };
    await expect(
      client.evaluatePRPolicies({
        repo_id: "acme/widgets",
        pr_id: "pr_1",
        target_ref: "refs/heads/main",
        base_oid: "aaa",
        head_oid: "bbb",
        review_state_rev: 3,
      }),
    ).rejects.toThrow("web: upstream unavailable");

    nextStatus = 200;
    nextBody = {
      decision_id: "dec_1",
      merged_commit_oid: "ccc",
      result_oid: "ccc",
      expected_base_oid: "aaa",
      evaluated_head_oid: "bbb",
      evaluated_policy_digest: "epd_1234567890abcdef",
      enforced_result: "PASSED",
      shadow_result: "NONE",
      bypassed_rule_ids: [],
    };
    const merged = await client.executeGateMerge(
      {
        repo_id: "acme/widgets",
        pr_id: "pr_1",
        target_ref: "refs/heads/main",
        head_oid: "bbb",
        merge_method: "squash",
        evaluated_policy_digest: "epd_1234567890abcdef",
      },
      { idempotencyKey: "merge-pr_1-bbb" },
    );
    expect(merged.decision_id).toBe("dec_1");
    expect(requests[2]?.url).toBe("/api/v1/gate/merges");
    expect(requests[2]?.headers["Idempotency-Key"]).toBe("merge-pr_1-bbb");
  });
});
