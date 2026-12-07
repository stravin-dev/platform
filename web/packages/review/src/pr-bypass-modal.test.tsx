import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type PullRequest,
  type RulesetEvaluationOutcome,
} from "@stravin/ui";
import { PRStatusSummaryCard } from "./PRStatusSummaryCard";
import { PRDetailView } from "./PRDetailView";
import {
  MAX_BYPASS_REASON_CHARS,
  analyzeBypassEligibility,
  formatBypassConfirmPhrase,
  formatDisabledBypassExplanation,
} from "./PRBypassModal";

const HEAD_OID = "2222222222222222222222222222222222222222";
const BASE_OID = "1111111111111111111111111111111111111111";

const authedSession = {
  authenticated: true,
  user_id: "usr-admin",
  username: "org-admin",
  tenant_id: "acme",
};

const samplePr: PullRequest = {
  id: "pr-442",
  tenant_id: "acme",
  repo_id: "acme/payments",
  number: 442,
  title: "fix: emergency payment gateway timeout",
  description: "Hotfix for SEV-1 checkout outage.",
  author_id: "usr-author",
  author_username: "alice",
  review_state_rev: 3,
  source_branch: "fix/sev1-timeout",
  target_branch: "main",
  head_commit_oid: HEAD_OID,
  base_commit_oid: BASE_OID,
  object_format: "sha1",
  state: "OPEN",
  stack_merge_mode: "FULL_STACK_ATOMIC",
  needs_rebase: false,
  head_signature_status: "VERIFIED",
  created_at: "2026-12-06T08:00:00Z",
  updated_at: "2026-12-06T10:00:00Z",
};

const singleBypassableEval: RulesetEvaluationOutcome = {
  evaluated_policy_digest: "epd_c91f4e82a0b311112222333344445555",
  base_oid: BASE_OID,
  head_oid: HEAD_OID,
  mergeable: false,
  eligible: false,
  enforced_result: "FAILED",
  shadow_result: "NONE",
  failing_rule_ids: ["r-approvals"],
  requirements: [],
  rulesets: [
    {
      ruleset_id: "rs-main",
      name: "Main Branch Approvals & Checks",
      scope_type: "org",
      scope_id: "org-eng",
      scope_path: "acme/eng",
      category: "branch",
      enforcement: "active",
      policy_version: 14,
      rules: [
        {
          rule_id: "r-approvals",
          rule_type: "pull_request_approvals",
          result: "FAIL",
          unmet_requirements: [
            {
              code: "APPROVALS_SHORT",
              needed: 2,
              detail: "2 maintainer+ approvals required (got 0/2)",
            },
          ],
          viewer_can_bypass: true,
          viewer_bypass_authority: {
            actor_type: "team",
            actor_ref: "acme/release-eng",
            bypass_mode: "pull_request_only",
          },
        },
      ],
    },
  ],
};

const queueBypassEnqueueOnlyEval: RulesetEvaluationOutcome = {
  evaluated_policy_digest: "epd_aaaa1111222233334444555566667777",
  base_oid: BASE_OID,
  head_oid: HEAD_OID,
  mergeable: false,
  eligible: false,
  enforced_result: "FAILED",
  shadow_result: "NONE",
  failing_rule_ids: ["r-approvals", "r-queue"],
  requirements: [],
  rulesets: [
    {
      ruleset_id: "rs-main",
      name: "Org Queue Policy",
      scope_type: "org",
      scope_id: "org-acme",
      scope_path: "acme",
      category: "branch",
      enforcement: "active",
      policy_version: 9,
      rules: [
        {
          rule_id: "r-approvals",
          rule_type: "pull_request_approvals",
          result: "FAIL",
          viewer_can_bypass: true,
          viewer_bypass_authority: {
            actor_type: "org_role",
            actor_ref: "admin",
            bypass_mode: "pull_request_only",
          },
        },
        {
          rule_id: "r-queue",
          rule_type: "merge_queue",
          result: "FAIL",
          viewer_can_bypass: false,
          not_bypassable_reason: "RULE_NON_BYPASSABLE",
        },
      ],
    },
  ],
};

const queueBypassBothEval: RulesetEvaluationOutcome = {
  ...queueBypassEnqueueOnlyEval,
  evaluated_policy_digest: "epd_bbbb1111222233334444555566667777",
  rulesets: [
    {
      ...queueBypassEnqueueOnlyEval.rulesets[0]!,
      rules: [
        queueBypassEnqueueOnlyEval.rulesets[0]!.rules[0]!,
        {
          rule_id: "r-queue",
          rule_type: "merge_queue",
          result: "FAIL",
          viewer_can_bypass: true,
          viewer_bypass_authority: {
            actor_type: "org_role",
            actor_ref: "owner",
            bypass_mode: "always",
          },
        },
      ],
    },
  ],
};

const partiallyAuthorizedEval: RulesetEvaluationOutcome = {
  evaluated_policy_digest: "epd_cccc1111222233334444555566667777",
  base_oid: BASE_OID,
  head_oid: HEAD_OID,
  mergeable: false,
  eligible: false,
  enforced_result: "FAILED",
  shadow_result: "NONE",
  failing_rule_ids: ["r-approvals", "r-deletion"],
  requirements: [],
  rulesets: [
    {
      ruleset_id: "rs-root",
      name: "Root Baseline",
      scope_type: "org",
      scope_id: "org-acme",
      scope_path: "acme",
      category: "branch",
      enforcement: "active",
      policy_version: 3,
      rules: [
        {
          rule_id: "r-deletion",
          rule_type: "deletion",
          result: "FAIL",
          viewer_can_bypass: false,
          not_bypassable_reason: "RULE_NON_BYPASSABLE",
        },
      ],
    },
    {
      ruleset_id: "rs-repo",
      name: "Payments Main",
      scope_type: "repo",
      scope_id: "acme/payments",
      scope_path: "acme/payments",
      category: "branch",
      enforcement: "active",
      policy_version: 5,
      rules: [
        {
          rule_id: "r-approvals",
          rule_type: "pull_request_approvals",
          result: "FAIL",
          viewer_can_bypass: true,
          viewer_bypass_authority: {
            actor_type: "repo_role",
            actor_ref: "admin",
            bypass_mode: "pull_request_only",
          },
        },
      ],
    },
  ],
};

describe("PRBypassModal & Merge Box Break-Glass Bypass", () => {
  it("enforces mandatory justification (1..1000 chars) and exact type-to-confirm phrase", async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const onRefresh = vi.fn().mockResolvedValue(undefined);

    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={vi.fn()}
        policyEvaluation={singleBypassableEval}
        onBypassSubmit={onSubmit}
        onRefreshPolicyEvaluation={onRefresh}
      />,
    );

    // Separate danger Bypass CTA is enabled; authority copy appears in footer.
    const bypassBtn = screen.getByTestId("merge-box-bypass-button");
    expect(bypassBtn).toBeEnabled();
    expect(bypassBtn).toHaveTextContent("Bypass rules…");
    expect(screen.getByTestId("merge-box-bypass-footer")).toHaveTextContent(
      "Main Branch Approvals & Checks · Pull request approvals — via @acme/release-eng (PR only)",
    );

    // Open modal.
    fireEvent.click(bypassBtn);
    const modal = screen.getByTestId("bypass-modal-content");
    expect(modal).toBeInTheDocument();
    expect(screen.getByTestId("bypass-modal-warning-banner")).toHaveTextContent(
      "You're about to merge PR #442 without meeting 1 required rule. This is recorded and your org owners are alerted.",
    );
    expect(screen.getByTestId("bypass-modal-digest")).toHaveTextContent("epd_c91f4e82a0b3");
    expect(screen.getByTestId("bypass-modal-head-oid")).toHaveTextContent("2222222");

    // Itemized rule shows owning ruleset, scope badge, and matching authority copy.
    const ruleRow = screen.getByTestId("bypass-modal-rule-r-approvals");
    expect(ruleRow).toHaveTextContent("Pull request approvals");
    expect(ruleRow).toHaveTextContent("Main Branch Approvals & Checks");
    expect(ruleRow).toHaveTextContent("Parent org · acme/eng");
    expect(ruleRow).toHaveTextContent("via @acme/release-eng (PR only)");

    const confirmBtn = screen.getByTestId("bypass-confirm-merge-now");
    const reasonInput = screen.getByTestId("bypass-reason-input");
    const confirmInput = screen.getByTestId("bypass-confirm-input");

    // Disabled initially.
    expect(confirmBtn).toBeDisabled();

    // Typing phrase alone without reason keeps confirm disabled.
    fireEvent.change(confirmInput, { target: { value: "bypass 1 rule" } });
    expect(confirmBtn).toBeDisabled();

    // Over-1000-char justification shows error and keeps confirm disabled.
    fireEvent.change(reasonInput, { target: { value: "x".repeat(MAX_BYPASS_REASON_CHARS + 1) } });
    expect(screen.getByTestId("bypass-reason-counter")).toHaveTextContent("1001 / 1,000");
    expect(confirmBtn).toBeDisabled();

    // Valid justification + wrong phrase keeps confirm disabled.
    fireEvent.change(reasonInput, { target: { value: "SEV-1 checkout outage hotfix" } });
    fireEvent.change(confirmInput, { target: { value: "bypass 2 rules" } });
    expect(confirmBtn).toBeDisabled();

    // Exact phrase enables confirm and submits expected payload.
    fireEvent.change(confirmInput, { target: { value: "bypass 1 rule" } });
    expect(confirmBtn).toBeEnabled();
    fireEvent.click(confirmBtn);

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledWith({
        action: "merge_now",
        bypassRuleIds: ["r-approvals"],
        acknowledgedRuleIds: ["r-approvals"],
        bypassReason: "SEV-1 checkout outage hotfix",
        evaluatedPolicyDigest: singleBypassableEval.evaluated_policy_digest,
      });
    });
  });

  it("displays explicit disabled-bypass explanation naming blocking rule when viewer_can_bypass is false", () => {
    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={vi.fn()}
        policyEvaluation={partiallyAuthorizedEval}
        onBypassSubmit={vi.fn()}
        onRefreshPolicyEvaluation={vi.fn()}
      />,
    );

    const bypassBtn = screen.getByTestId("merge-box-bypass-button");
    expect(bypassBtn).toBeDisabled();

    const reasonEl = screen.getByTestId("merge-box-bypass-disabled-reason");
    expect(reasonEl).toHaveTextContent(
      "Not bypassable: Org · acme · Root Baseline · Block deletion (non-bypassable rule). Contact acme admins.",
    );

    // Verify helper covers out-of-scope and author-blocked explanations.
    const authorBlocked = formatDisabledBypassExplanation({
      ruleset: partiallyAuthorizedEval.rulesets[1]!,
      rule: {
        rule_id: "r-author",
        rule_type: "pull_request_approvals",
        result: "FAIL",
        viewer_can_bypass: false,
        not_bypassable_reason: "BYPASS_DISALLOWED_FOR_AUTHOR",
      },
    });
    expect(authorBlocked).toContain("PR author, initiator, or last pusher cannot bypass");

    const outOfScope = formatDisabledBypassExplanation({
      ruleset: partiallyAuthorizedEval.rulesets[0]!,
      rule: {
        rule_id: "r-scope",
        rule_type: "pull_request_approvals",
        result: "FAIL",
        viewer_can_bypass: false,
        not_bypassable_reason: "ACTOR_NOT_AUTHORIZED",
      },
    });
    expect(outOfScope).toContain("outside your bypass scope");
  });

  it("presents Bypass & Enqueue only when merge_queue is active and viewer cannot bypass merge_queue", async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);

    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={vi.fn()}
        policyEvaluation={queueBypassEnqueueOnlyEval}
        onBypassSubmit={onSubmit}
        onRefreshPolicyEvaluation={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("merge-box-bypass-button"));

    expect(screen.getByTestId("bypass-confirm-enqueue")).toHaveTextContent(
      "Bypass and add to queue",
    );
    expect(screen.queryByTestId("bypass-confirm-merge-now")).not.toBeInTheDocument();
    expect(screen.getByTestId("bypass-queue-enforced-note")).toHaveTextContent(
      "Merge queue remains enforced",
    );
    expect(screen.getByTestId("bypass-confirm-phrase")).toHaveTextContent("bypass 1 rule");

    fireEvent.change(screen.getByTestId("bypass-reason-input"), {
      target: { value: "Urgent security patch — run queue CI" },
    });
    fireEvent.change(screen.getByTestId("bypass-confirm-input"), {
      target: { value: "bypass 1 rule" },
    });
    fireEvent.click(screen.getByTestId("bypass-confirm-enqueue"));

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledWith({
        action: "enqueue",
        bypassRuleIds: ["r-approvals"],
        acknowledgedRuleIds: ["r-approvals"],
        bypassReason: "Urgent security patch — run queue CI",
        evaluatedPolicyDigest: queueBypassEnqueueOnlyEval.evaluated_policy_digest,
      });
    });
  });

  it("presents both Bypass & Enqueue and Bypass Queue & Merge Now when viewer can also bypass merge_queue", async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);

    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={vi.fn()}
        policyEvaluation={queueBypassBothEval}
        onBypassSubmit={onSubmit}
        onRefreshPolicyEvaluation={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByTestId("merge-box-bypass-button"));

    expect(screen.getByTestId("bypass-confirm-enqueue")).toHaveTextContent(
      "Bypass and add to queue",
    );
    expect(screen.getByTestId("bypass-confirm-merge-now")).toHaveTextContent(
      "Bypass queue and merge now",
    );
    expect(screen.getByTestId("bypass-confirm-phrase")).toHaveTextContent("bypass 2 rules");

    fireEvent.change(screen.getByTestId("bypass-reason-input"), {
      target: { value: "SEV-0 production rollback" },
    });
    fireEvent.change(screen.getByTestId("bypass-confirm-input"), {
      target: { value: "bypass 2 rules" },
    });
    fireEvent.click(screen.getByTestId("bypass-confirm-merge-now"));

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledWith({
        action: "merge_now",
        bypassRuleIds: ["r-approvals", "r-queue"],
        acknowledgedRuleIds: ["r-approvals", "r-queue"],
        bypassReason: "SEV-0 production rollback",
        evaluatedPolicyDigest: queueBypassBothEval.evaluated_policy_digest,
      });
    });
  });

  it("handles 409 POLICY_DIGEST_STALE by refreshing checklist, resetting confirmation, and allowing retry", async () => {
    const freshEval: RulesetEvaluationOutcome = {
      ...singleBypassableEval,
      evaluated_policy_digest: "epd_ffff9999888877776666555544443333",
      failing_rule_ids: ["r-approvals", "r-checks"],
      rulesets: [
        {
          ...singleBypassableEval.rulesets[0]!,
          rules: [
            singleBypassableEval.rulesets[0]!.rules[0]!,
            {
              rule_id: "r-checks",
              rule_type: "required_status_checks",
              result: "FAIL",
              viewer_can_bypass: true,
              viewer_bypass_authority: {
                actor_type: "team",
                actor_ref: "acme/release-eng",
                bypass_mode: "pull_request_only",
              },
            },
          ],
        },
      ],
    };

    const jsonResp = (data: unknown, status = 200) =>
      new Response(JSON.stringify(data), {
        status,
        headers: { "Content-Type": "application/json" },
      });

    let evalCount = 0;
    const mergePayloads: Array<Record<string, unknown>> = [];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.includes("/api/v1/gate/policies/evaluate") && method === "POST") {
        evalCount++;
        return jsonResp(evalCount === 1 ? singleBypassableEval : freshEval, 422);
      }
      if (url.includes("/api/v1/gate/merges") && method === "POST") {
        const parsed = init?.body ? (JSON.parse(String(init.body)) as Record<string, unknown>) : {};
        mergePayloads.push(parsed);
        if (mergePayloads.length === 1) {
          return jsonResp(
            {
              code: "POLICY_DIGEST_STALE",
              error: "submitted evaluated_policy_digest is stale",
              evaluated_policy_digest: freshEval.evaluated_policy_digest,
            },
            409,
          );
        }
        return jsonResp({
          decision_id: "dec_bypass_1",
          merged_commit_oid: "9999999999999999999999999999999999999999",
          result_oid: "9999999999999999999999999999999999999999",
          expected_base_oid: BASE_OID,
          evaluated_head_oid: HEAD_OID,
          evaluated_policy_digest: freshEval.evaluated_policy_digest,
          enforced_result: "BYPASSED",
          shadow_result: "NONE",
          bypassed_rule_ids: ["r-approvals", "r-checks"],
        });
      }
      if (url.includes("/commits") && !url.includes("/signature")) {
        return jsonResp({ ref: samplePr.source_branch, total_commits: 0, commits: [], has_more: false });
      }
      if (url.includes("/diff")) {
        return jsonResp({ base_oid: BASE_OID, head_oid: HEAD_OID, files: [] });
      }
      if (url.includes("/reviews")) {
        return jsonResp({ reviews: [] });
      }
      if (url.includes("/comments")) {
        return jsonResp({ comments: [] });
      }
      if (url.includes("/signature")) {
        return jsonResp({ status: "VERIFIED" });
      }
      if (url.includes("/runs")) {
        return jsonResp({ runs: [] });
      }
      if (url.includes(`/pulls/${samplePr.id}`)) {
        return jsonResp({ pull_request: samplePr, stack_members: [samplePr] });
      }
      return jsonResp({ error: `unexpected ${url}` }, 404);
    });

    const client = new StravinApiClient({
      baseUrl: "",
      fetchImpl: fetchImpl as unknown as typeof fetch,
    });

    render(
      <AuthProvider initialSession={authedSession} client={client}>
        <PRDetailView
          repoId="acme/payments"
          prId={samplePr.id}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const bypassBtn = await screen.findByTestId("merge-box-bypass-button");
    fireEvent.click(bypassBtn);

    const reasonInput = screen.getByTestId("bypass-reason-input");
    const confirmInput = screen.getByTestId("bypass-confirm-input");
    fireEvent.change(reasonInput, { target: { value: "SEV-1 outage hotfix" } });
    fireEvent.change(confirmInput, { target: { value: "bypass 1 rule" } });

    fireEvent.click(screen.getByTestId("bypass-confirm-merge-now"));

    // 409 triggers re-evaluation, displays stale notice, updates digest & phrase, and clears confirm input.
    await waitFor(() => {
      expect(evalCount).toBe(2);
      expect(screen.getByTestId("bypass-stale-policy-banner")).toHaveTextContent(
        "Requirements changed. Review the updated list and re-confirm before bypassing.",
      );
    });
    expect(screen.getByTestId("bypass-modal-digest")).toHaveTextContent("epd_ffff99998888");
    expect(screen.getByTestId("bypass-confirm-phrase")).toHaveTextContent("bypass 2 rules");
    expect((screen.getByTestId("bypass-confirm-input") as HTMLInputElement).value).toBe("");
    expect(screen.getByTestId("bypass-confirm-merge-now")).toBeDisabled();

    // Re-confirm with updated phrase against fresh digest.
    fireEvent.change(screen.getByTestId("bypass-confirm-input"), {
      target: { value: "bypass 2 rules" },
    });
    fireEvent.click(screen.getByTestId("bypass-confirm-merge-now"));

    await waitFor(() => {
      expect(mergePayloads).toHaveLength(2);
    });
    const secondCallInput = mergePayloads[1]!;
    expect(secondCallInput.evaluated_policy_digest).toBe(freshEval.evaluated_policy_digest);
    expect(secondCallInput.bypass_rule_ids).toEqual(["r-approvals", "r-checks"]);
    expect(secondCallInput.acknowledged_rule_ids).toEqual(["r-approvals", "r-checks"]);
    expect(secondCallInput.bypass_reason).toBe("SEV-1 outage hotfix");
  });

  it("formats singular and plural confirmation phrases and hides bypass when disabled", () => {
    expect(formatBypassConfirmPhrase(1)).toBe("bypass 1 rule");
    expect(formatBypassConfirmPhrase(3)).toBe("bypass 3 rules");

    const disabledSummary = analyzeBypassEligibility({
      ...singleBypassableEval,
      rulesets: [
        {
          ...singleBypassableEval.rulesets[0]!,
          rules: [
            {
              rule_id: "r-approvals",
              rule_type: "pull_request_approvals",
              result: "FAIL",
              viewer_can_bypass: false,
              not_bypassable_reason: "BYPASS_NOT_ENABLED",
            },
          ],
        },
      ],
    });
    expect(disabledSummary.bypassFeatureVisible).toBe(false);
    expect(disabledSummary.canOpenBypassModal).toBe(false);
  });
});
