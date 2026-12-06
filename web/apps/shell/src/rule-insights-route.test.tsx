import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { RuleInsightsResponse, StravinApiClient } from "@stravin/ui";
import { App } from "./App";
import {
  buildOrgRuleInsightsPath,
  buildRepoRuleInsightsPath,
  getRouteDocumentTitle,
  parseRoute,
} from "./router";

afterEach(cleanup);

function makeRuleInsightsResponse(
  scopeType: "org" | "repo",
  scopeId: string,
): RuleInsightsResponse {
  return {
    scope_type: scopeType,
    scope_id: scopeId,
    view: "evaluations",
    entries: [
      {
        id: "ev_shell_01",
        tenant_id: "acme",
        org_id: "acme",
        repo_id: "acme/widgets",
        target_category: "branch",
        target_ref: "refs/heads/main",
        event_kind: "pr_merge",
        decision_id: "dec_shell_01",
        source: "gate",
        pr_number: 7,
        actor_id: "usr_auditor",
        actor_kind: "human",
        enforced_result: "PASSED",
        shadow_result: "NONE",
        bypass_used: false,
        exempt_used: false,
        evaluated_policy_digest: "epd_aabbccddeeff0011",
        policy_digest_short: "epd_aabbccddeeff",
        rulesets: [],
        rule_outcomes: [],
        chain_partition: 2,
        chain_seq: 1,
        prev_event_hash: "gen_0",
        event_hash: "hash_1",
        occurred_at: "2026-12-06T12:00:00Z",
      },
    ],
    verification: {
      status: "verified",
      verified: true,
      last_verified_at: "2026-12-06T12:05:00Z",
      checkpoint_id: "ckpt_shell_01",
      chains_total: 16,
      chains_verified: 16,
    },
    generated_at: "2026-12-06T12:06:00Z",
  };
}

function makeShellClient(scopeType: "org" | "repo", scopeId: string): StravinApiClient {
  return {
    getMe: vi.fn().mockResolvedValue({
      authenticated: true,
      user_id: "usr_auditor",
      username: "auditor",
      tenant_id: "acme",
    }),
    getRuleInsights: vi.fn().mockResolvedValue(makeRuleInsightsResponse(scopeType, scopeId)),
    exportRuleInsights: vi.fn().mockResolvedValue({
      content: "[]",
      contentType: "application/json",
      filename: "rule-insights.json",
      verificationStatus: "verified",
      checkpointId: "ckpt_shell_01",
      verifiedAt: "2026-12-06T12:05:00Z",
    }),
    listNotifications: vi.fn().mockResolvedValue({ items: [], unread_count: 0 }),
    listOrgRepos: vi.fn().mockResolvedValue([]),
    listOwnerRepos: vi.fn().mockResolvedValue([]),
    getOrg: vi.fn().mockResolvedValue({
      slug: "acme",
      full_path: "acme",
      display_name: "Acme",
      is_personal: false,
    }),
    getOrgProfile: vi.fn().mockResolvedValue({
      slug: "acme",
      full_path: "acme",
      display_name: "Acme",
      is_personal: false,
    }),
  } as unknown as StravinApiClient;
}

describe("Rule Insights routing and shell E2E rendering", () => {
  it("parses org and repo Rule Insights routes outside Settings", () => {
    expect(parseRoute("/acme/-/insights/rules")).toEqual({
      kind: "org-rule-insights",
      org: "acme",
    });
    expect(parseRoute("/acme/eng/-/org/insights/rules")).toEqual({
      kind: "org-rule-insights",
      org: "acme/eng",
    });
    expect(parseRoute("/acme/widgets/-/insights/rules")).toEqual({
      kind: "repo-rule-insights",
      org: "acme",
      repo: "widgets",
    });
    expect(parseRoute("/acme/eng/widgets/-/insights/rules")).toEqual({
      kind: "repo-rule-insights",
      org: "acme/eng",
      repo: "widgets",
    });
    expect(buildOrgRuleInsightsPath("acme")).toBe("/acme/-/insights/rules");
    expect(buildOrgRuleInsightsPath("acme/eng")).toBe("/acme/eng/-/org/insights/rules");
    expect(buildRepoRuleInsightsPath("acme", "widgets")).toBe("/acme/widgets/-/insights/rules");
    expect(getRouteDocumentTitle({ kind: "org-rule-insights", org: "acme" })).toContain(
      "Rule Insights",
    );
    expect(
      getRouteDocumentTitle({ kind: "repo-rule-insights", org: "acme", repo: "widgets" }),
    ).toContain("Rule Insights");
  });

  it("renders Rule Insights page at /{org}/-/insights/rules with verified badge and export buttons", async () => {
    window.history.pushState(null, "", "/acme/-/insights/rules");
    const client = makeShellClient("org", "acme");

    render(
      <App
        client={client}
        initialSession={{ authenticated: true, user_id: "usr_auditor", username: "auditor" }}
      />,
    );

    expect(await screen.findByTestId("rule-insights-page")).toBeInTheDocument();
    expect(await screen.findByTestId("rule-insights-verification-badge")).toHaveTextContent(
      "ckpt_shell_01",
    );
    expect(screen.getByTestId("rule-insights-export-csv")).toBeInTheDocument();
    expect(screen.getByTestId("rule-insights-export-json")).toBeInTheDocument();
  });

  it("renders Rule Insights page at /{org}/{repo}/-/insights/rules with verified badge and export buttons", async () => {
    window.history.pushState(null, "", "/acme/widgets/-/insights/rules");
    const client = makeShellClient("repo", "acme/widgets");

    render(
      <App
        client={client}
        initialSession={{ authenticated: true, user_id: "usr_auditor", username: "auditor" }}
      />,
    );

    expect(await screen.findByTestId("rule-insights-page")).toBeInTheDocument();
    expect(await screen.findByTestId("rule-insights-verification-badge")).toHaveTextContent(
      "ckpt_shell_01",
    );
    expect(screen.getByText("epd_aabbccddeeff")).toBeInTheDocument();
  });
});
