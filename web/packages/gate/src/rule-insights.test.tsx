import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  AuthProvider,
  type RuleInsightsResponse,
  type StravinApiClient,
} from "@stravin/ui";
import { RuleInsightsPage } from "./RuleInsightsPage";

afterEach(cleanup);

function makeSampleResponse(overrides?: Partial<RuleInsightsResponse>): RuleInsightsResponse {
  return {
    scope_type: "repo",
    scope_id: "acme/widgets",
    view: "evaluations",
    entries: [
      {
        id: "ev_01",
        tenant_id: "acme",
        org_id: "org_acme",
        repo_id: "acme/widgets",
        target_category: "branch",
        target_ref: "refs/heads/main",
        event_kind: "pr_merge",
        decision_id: "dec_01JE88",
        source: "gate",
        pr_number: 42,
        base_commit_oid: "1111111111111111",
        head_commit_oid: "2222222222222222",
        merged_commit_oid: "3333333333333333",
        actor_id: "usr_releng",
        actor_kind: "human",
        pr_author_id: "usr_dev",
        enforced_result: "BYPASSED",
        shadow_result: "EVALUATE_FAILED",
        bypass_used: true,
        exempt_used: false,
        evaluated_policy_digest: "epd_c91f4e82a0b399887766",
        policy_digest_short: "epd_c91f4e82a0b3",
        rulesets: [
          {
            ruleset_id: "rs_main",
            policy_version: 4,
            enforcement: "active",
            name: "Main Branch Protection",
            scope_type: "org",
            scope_id: "org_acme",
          },
        ],
        rule_outcomes: [
          {
            rule_id: "rule_approvals",
            ruleset_id: "rs_main",
            rule_type: "pull_request_approvals",
            result: "BYPASSED",
            bypass_actor_id: "usr_releng",
            bypass_mode: "pull_request_only",
            bypass_reason: "Sev-1 incident INC-4411 hotfix",
            approvers: [
              {
                actor_id: "usr_alice",
                actor_kind: "human",
                role_at_evaluation: "maintainer",
              },
            ],
          },
        ],
        chain_partition: 7,
        chain_seq: 19,
        prev_event_hash: "prevhash_aaaa",
        event_hash: "eventhash_bbbb",
        trace_id: "4bf92f3577b34da6a3ce929d0e0e4736",
        occurred_at: "2026-12-06T12:05:00Z",
      },
    ],
    verification: {
      status: "verified",
      verified: true,
      last_verified_at: "2026-12-06T12:06:00Z",
      checkpoint_id: "ckpt_01JE99AA",
      chains_total: 16,
      chains_verified: 16,
    },
    generated_at: "2026-12-06T12:07:00Z",
    ...overrides,
  };
}

function makeMockClient(
  getRuleInsights = vi.fn().mockResolvedValue(makeSampleResponse()),
  exportRuleInsights = vi.fn().mockResolvedValue({
    content: "occurred_at,id\n2026-12-06T12:05:00Z,ev_01\n",
    contentType: "text/csv; charset=utf-8",
    filename: "rule-insights-acme_widgets.csv",
    verificationStatus: "verified",
    checkpointId: "ckpt_01JE99AA",
    verifiedAt: "2026-12-06T12:06:00Z",
  }),
): StravinApiClient {
  return {
    getRuleInsights,
    exportRuleInsights,
  } as unknown as StravinApiClient;
}

describe("RuleInsightsPage", () => {
  it("renders verified badge, epd_ digest, expandable evidence drawer, and CSV/JSON exports", async () => {
    const getRuleInsights = vi.fn().mockResolvedValue(makeSampleResponse());
    const exportRuleInsights = vi.fn().mockResolvedValue({
      content: "occurred_at,id\n2026-12-06T12:05:00Z,ev_01\n",
      contentType: "text/csv; charset=utf-8",
      filename: "rule-insights-acme_widgets.csv",
      verificationStatus: "verified",
      checkpointId: "ckpt_01JE99AA",
      verifiedAt: "2026-12-06T12:06:00Z",
    });
    const client = makeMockClient(getRuleInsights, exportRuleInsights);

    render(
      <AuthProvider
        client={client}
        initialSession={{ authenticated: true, user_id: "usr_auditor", username: "auditor" }}
      >
        <RuleInsightsPage scopeType="repo" scopeId="acme/widgets" client={client} />
      </AuthProvider>,
    );

    const badge = await screen.findByTestId("rule-insights-verification-badge");
    expect(badge.textContent).toContain("Chain verified");
    expect(badge.textContent).toContain("ckpt_01JE99AA");
    expect(screen.getByText("epd_c91f4e82a0b3")).toBeInTheDocument();

    // Expand evidence drawer
    const rowTrigger = screen.getByRole("button", { name: /pr_merge/i });
    fireEvent.click(rowTrigger);

    const detail = await screen.findByTestId("rule-insight-detail-ev_01");
    expect(detail.textContent).toContain("Main Branch Protection");
    expect(detail.textContent).toContain("Sev-1 incident INC-4411 hotfix");
    expect(detail.textContent).toContain("dec_01JE88");
    expect(detail.textContent).toContain("partition 7:seq 19");
    expect(detail.textContent).toContain("eventhash_bbbb");
    expect(detail.textContent).toContain("4bf92f3577b34da6a3ce929d0e0e4736");

    // Export CSV & JSON
    fireEvent.click(screen.getByTestId("rule-insights-export-csv"));
    await waitFor(() => {
      expect(exportRuleInsights).toHaveBeenCalledWith(
        "repo",
        "acme/widgets",
        "csv",
        expect.objectContaining({ view: "evaluations" }),
      );
    });
    expect(await screen.findByTestId("rule-insights-export-notice")).toHaveTextContent(
      "rule-insights-acme_widgets.csv",
    );

    fireEvent.click(screen.getByTestId("rule-insights-export-json"));
    await waitFor(() => {
      expect(exportRuleInsights).toHaveBeenCalledWith(
        "repo",
        "acme/widgets",
        "json",
        expect.objectContaining({ view: "evaluations" }),
      );
    });
  });

  it("applies saved views (Bypasses, Config changes) and displays verification failures", async () => {
    const getRuleInsights = vi
      .fn()
      .mockResolvedValueOnce(
        makeSampleResponse({
          scope_type: "org",
          scope_id: "acme",
          verification: {
            status: "failed",
            verified: false,
            chains_total: 16,
            chains_verified: 15,
            failure_reason: "hash mismatch at seq 42",
          },
        }),
      )
      .mockResolvedValueOnce(makeSampleResponse({ scope_type: "org", scope_id: "acme" }))
      .mockResolvedValueOnce({
        scope_type: "org",
        scope_id: "acme",
        view: "config_changes",
        entries: [],
        config_changes: [
          {
            tenant_id: "acme",
            id: "cfg_01",
            action: "ENFORCEMENT_CHANGE",
            actor_id: "usr_admin",
            actor_kind: "human",
            scope_type: "org",
            scope_id: "acme",
            ruleset_id: "rs_main",
            policy_version: 5,
            chain_seq: 3,
            prev_event_hash: "prev_1",
            event_hash: "hash_cfg_1234567890",
            occurred_at: "2026-12-06T12:00:00Z",
          },
        ],
        verification: {
          status: "verified",
          verified: true,
          checkpoint_id: "ckpt_01",
          chains_total: 1,
          chains_verified: 1,
        },
        generated_at: "2026-12-06T12:07:00Z",
      });

    const client = makeMockClient(getRuleInsights);

    render(
      <AuthProvider
        client={client}
        initialSession={{ authenticated: true, user_id: "usr_auditor", username: "auditor" }}
      >
        <RuleInsightsPage scopeType="org" scopeId="acme" client={client} />
      </AuthProvider>,
    );

    expect(await screen.findByTestId("rule-insights-verification-error")).toHaveTextContent(
      "hash mismatch at seq 42",
    );

    // Switch to Bypasses saved view
    fireEvent.click(screen.getByRole("button", { name: "Bypasses" }));
    await waitFor(() => {
      expect(getRuleInsights).toHaveBeenCalledWith(
        "org",
        "acme",
        expect.objectContaining({ bypass_used: true }),
      );
    });

    // Switch to Config changes view
    fireEvent.click(screen.getByRole("button", { name: "Config changes" }));
    expect(await screen.findByText("ENFORCEMENT_CHANGE")).toBeInTheDocument();
  });

  it("renders audit:view access denied banner on 403", async () => {
    const getRuleInsights = vi.fn().mockRejectedValue(new ApiError(403, "forbidden"));
    const client = makeMockClient(getRuleInsights);

    render(
      <AuthProvider
        client={client}
        initialSession={{ authenticated: true, user_id: "usr_member", username: "member" }}
      >
        <RuleInsightsPage scopeType="repo" scopeId="acme/widgets" client={client} />
      </AuthProvider>,
    );

    const errBanner = await screen.findByTestId("rule-insights-error");
    expect(errBanner.textContent).toContain("audit:view");
    expect(screen.getByTestId("rule-insights-export-csv")).toBeDisabled();
  });
});
