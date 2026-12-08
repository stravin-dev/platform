import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type {
  EffectiveRulesResult,
  GateRuleset,
  ShadowImpactResult,
  StravinApiClient,
} from "@stravin/ui";
import { RulesetsManager } from "./RulesetsManager";
import { matchRefPatterns, normalizeRefPatternForSave } from "./rulesetHelpers";

function makeMockApi(overrides: Partial<StravinApiClient> = {}): StravinApiClient {
  return {
    listRulesets: vi.fn().mockResolvedValue({ rulesets: [], inherited_rulesets: [] }),
    createRuleset: vi.fn().mockResolvedValue({
      ruleset: {
        id: "rs_new",
        scope_type: "repo",
        scope_id: "acme/payments",
        name: "Release Policy",
        target_category: "branch",
        enforcement: "active",
        policy_version: 1,
        ref_selector: { include: ["refs/heads/release/*"] },
        rules: [],
      },
    }),
    updateRuleset: vi.fn().mockResolvedValue({
      ruleset: {
        id: "rs_eval",
        scope_type: "repo",
        scope_id: "acme/payments",
        name: "Shadow Policy",
        target_category: "branch",
        enforcement: "active",
        policy_version: 2,
        rules: [],
      },
    }),
    deleteRuleset: vi.fn().mockResolvedValue(undefined),
    getEffectiveRules: vi.fn().mockResolvedValue({
      repo_id: "acme/payments",
      target_ref: "refs/heads/main",
      ruleset_set_version: "rsv_1",
      matched_rulesets: [],
      approval_rules: [],
      code_owners_rules: [],
      required_status_checks: [],
      require_branch_up_to_date: { enabled: false },
      require_conversation_resolution: { enabled: false },
      allowed_merge_methods: ["squash"],
      creation_blocked: { enabled: false },
      update_blocked: { enabled: false },
      deletion_blocked: { enabled: false },
      non_fast_forward_blocked: { enabled: false },
      required_linear_history: { enabled: false },
      required_signatures: { enabled: false },
      required_signoff: { enabled: false },
      warnings: [],
    } satisfies EffectiveRulesResult),
    getRulesetShadowImpact: vi.fn().mockResolvedValue({
      ruleset_id: "rs_eval",
      ruleset_name: "Shadow Policy",
      scope_type: "repo",
      scope_id: "acme/payments",
      enforcement: "evaluate",
      window_size: 50,
      total_evaluated: 50,
      would_have_blocked: 7,
      blocked_decisions: [
        {
          evaluation_id: "ev_1",
          decision_id: "dec_1",
          repo_id: "acme/payments",
          target_ref: "refs/heads/main",
          event_kind: "pr_merge",
          pr_number: 42,
          failing_rule_types: ["pull_request_approvals"],
          occurred_at: "2026-12-06T12:00:00Z",
        },
      ],
    } satisfies ShadowImpactResult),
    ...overrides,
  } as unknown as StravinApiClient;
}

describe("RulesetsManager & Editors (P7.1)", () => {
  it("normalizes short-form branch and tag refs to canonical Git refs", () => {
    expect(normalizeRefPatternForSave("branch", "release/*")).toBe("refs/heads/release/*");
    expect(normalizeRefPatternForSave("branch", "~DEFAULT_BRANCH")).toBe("~DEFAULT_BRANCH");
    expect(normalizeRefPatternForSave("tag", "v*")).toBe("refs/tags/v*");
    expect(normalizeRefPatternForSave("tag", "~ALL")).toBe("~ALL");
  });

  it("renders inherited ancestor rulesets read-only and hides repo_role on org rulesets", async () => {
    const inherited: GateRuleset = {
      id: "rs_root_push",
      scope_type: "org",
      scope_id: "org_acme",
      scope_path: "acme",
      name: "Root Org Push Guard",
      target_category: "push",
      enforcement: "active",
      policy_version: 3,
      rules: [{ id: "rr_1", rule_type: "max_file_size", params: { max_file_size_bytes: 5000000 } }],
    };
    const api = makeMockApi({
      listRulesets: vi.fn().mockResolvedValue({
        rulesets: [],
        inherited_rulesets: [inherited],
      }),
    });

    render(
      <RulesetsManager
        api={api}
        scopeType="org"
        scopeId="org_eng"
        scopePath="acme/eng"
        ruleInsightsHref="/acme/eng/-/org/insights/rules"
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Root Org Push Guard")).toBeInTheDocument();
    });
    expect(screen.getByText("Read-only")).toBeInTheDocument();

    // Open inherited ruleset in read-only mode
    fireEvent.click(screen.getByText("Root Org Push Guard"));
    expect(screen.getByTestId("inherited-readonly-banner")).toHaveTextContent("Managed by acme admins");
    fireEvent.click(screen.getByText("Back to list"));

    // Create a new sub-org Branch ruleset and verify repo_role is not offered
    fireEvent.click(screen.getByTestId("new-ruleset-menu-btn"));
    fireEvent.click(screen.getByText("Branch ruleset"));
    expect(screen.getByTestId("default-bypass-editor")).toHaveTextContent(
      "Repo roles are disabled on org rulesets",
    );
  });

  it("shows Apply to All Rules warning dialog for high-risk rules and saves normalized refs", async () => {
    const createRuleset = vi.fn().mockResolvedValue({
      ruleset: {
        id: "rs_created",
        scope_type: "repo",
        scope_id: "acme/payments",
        name: "Release Branch Policy",
        target_category: "branch",
        enforcement: "active",
        policy_version: 1,
        ref_selector: { include: ["refs/heads/release/*"] },
        rules: [],
      },
    });
    const api = makeMockApi({ createRuleset });

    render(
      <RulesetsManager
        api={api}
        scopeType="repo"
        scopeId="acme/payments"
        defaultBranch="main"
        ruleInsightsHref="/acme/payments/-/insights/rules"
      />,
    );

    await waitFor(() => expect(api.listRulesets).toHaveBeenCalled());

    fireEvent.click(screen.getByTestId("new-ruleset-menu-btn"));
    fireEvent.click(screen.getByText("Branch ruleset"));

    fireEvent.change(screen.getByLabelText("Ruleset name"), {
      target: { value: "Release Branch Policy" },
    });

    // Add short-form ref pattern release/*
    fireEvent.change(screen.getByLabelText("Add include ref pattern"), {
      target: { value: "release/*" },
    });
    fireEvent.click(screen.getAllByText("Add")[0]!);

    // Enable high-risk rule (deletion) + pull_request_approvals
    fireEvent.click(screen.getByLabelText("Block deletion"));
    fireEvent.click(screen.getByLabelText("Pull request approvals"));

    // Open Apply to all rules confirmation dialog and verify high-risk warning
    fireEvent.click(screen.getByTestId("apply-to-all-rules-btn"));
    const dialog = screen.getByTestId("apply-all-rules-dialog");
    expect(dialog).toHaveTextContent("High-risk rules (deletion)");
    fireEvent.click(screen.getByTestId("confirm-apply-all-rules-btn"));

    // Save ruleset and assert refs/heads/release/* normalization
    fireEvent.click(screen.getByTestId("save-ruleset-btn"));
    await waitFor(() => expect(createRuleset).toHaveBeenCalledTimes(1));
    const callPayload = createRuleset.mock.calls[0]?.[2];
    expect(callPayload.ref_selector.include).toContain("refs/heads/release/*");
    const deletionRule = callPayload.rules.find(
      (r: { rule_type: string }) => r.rule_type === "deletion",
    );
    expect(deletionRule.bypass_policy).toBe("none");
  });

  it("shows Effective rules with MERGE_METHOD_CONFLICT and CODEOWNERS_GROUP_UNSATISFIABLE warnings", async () => {
    const api = makeMockApi({
      getEffectiveRules: vi.fn().mockResolvedValue({
        repo_id: "acme/payments",
        target_ref: "refs/heads/main",
        ruleset_set_version: "rsv_2",
        matched_rulesets: [
          {
            ruleset_id: "rs_root",
            name: "Root Baseline",
            scope_type: "org",
            scope_id: "org_acme",
            scope_path: "acme",
            scope_depth: 0,
            target_category: "branch",
            enforcement: "active",
            policy_version: 2,
          },
        ],
        approval_rules: [],
        code_owners_rules: [],
        required_status_checks: [],
        require_branch_up_to_date: { enabled: false },
        require_conversation_resolution: { enabled: false },
        allowed_merge_methods: [],
        merge_method_conflict: true,
        merge_method_conflict_code: "MERGE_METHOD_CONFLICT",
        creation_blocked: { enabled: false },
        update_blocked: { enabled: false },
        deletion_blocked: { enabled: true },
        non_fast_forward_blocked: { enabled: false },
        required_linear_history: { enabled: false },
        required_signatures: { enabled: false },
        required_signoff: { enabled: false },
        warnings: [
          {
            code: "MERGE_METHOD_CONFLICT",
            message: "No allowed merge methods remain after intersecting active rulesets.",
          },
          {
            code: "CODEOWNERS_GROUP_UNSATISFIABLE",
            message: "CODEOWNERS group has zero eligible approvers.",
            unsatisfiable_groups: ["@acme/empty-owners"],
          },
        ],
      } satisfies EffectiveRulesResult),
    });

    render(
      <RulesetsManager
        api={api}
        scopeType="repo"
        scopeId="acme/payments"
        defaultBranch="main"
      />,
    );

    await waitFor(() => expect(api.listRulesets).toHaveBeenCalled());
    fireEvent.click(screen.getByTestId("tab-effective-rules"));

    await waitFor(() => {
      expect(screen.getByTestId("warning-MERGE_METHOD_CONFLICT")).toBeInTheDocument();
      expect(screen.getByTestId("warning-CODEOWNERS_GROUP_UNSATISFIABLE")).toHaveTextContent(
        "@acme/empty-owners",
      );
    });
    expect(screen.getByText("Root Baseline")).toBeInTheDocument();
  });

  it("opens Evaluate impact preview modal before switching evaluate ruleset to active", async () => {
    const evalRuleset: GateRuleset = {
      id: "rs_eval",
      scope_type: "repo",
      scope_id: "acme/payments",
      name: "Shadow Policy",
      target_category: "branch",
      enforcement: "evaluate",
      policy_version: 4,
      ref_selector: { include: ["refs/heads/main"] },
      rules: [
        {
          id: "rr_1",
          rule_type: "pull_request_approvals",
          params: { min_approvals: 2, min_role: "maintainer" },
          bypass_policy: "inherit",
        },
      ],
    };
    const api = makeMockApi({
      listRulesets: vi.fn().mockResolvedValue({
        rulesets: [evalRuleset],
        inherited_rulesets: [],
      }),
    });

    render(
      <RulesetsManager
        api={api}
        scopeType="repo"
        scopeId="acme/payments"
        ruleInsightsHref="/acme/payments/-/insights/rules"
      />,
    );

    await waitFor(() => expect(screen.getByText("Shadow Policy")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Edit"));

    // Click Active on an Evaluate ruleset -> triggers shadow-impact preview modal
    fireEvent.click(screen.getByTestId("enforcement-btn-active"));

    await waitFor(() => {
      expect(api.getRulesetShadowImpact).toHaveBeenCalledWith("repo", "acme/payments", "rs_eval", 50);
      expect(screen.getByTestId("shadow-impact-preview-modal")).toHaveTextContent(
        "Would have blocked 7 of the last 50",
      );
    });

    fireEvent.click(screen.getByTestId("confirm-activate-ruleset-btn"));
    fireEvent.click(screen.getByTestId("save-ruleset-btn"));
    await waitFor(() => expect(api.updateRuleset).toHaveBeenCalledTimes(1));
  });

  it("filters own and inherited rulesets with the All | Branch | Tag | Push target filter bar", async () => {
    const branchRs: GateRuleset = {
      id: "rs_b",
      scope_type: "repo",
      scope_id: "acme/payments",
      name: "Main Branch Guard",
      target_category: "branch",
      enforcement: "active",
      policy_version: 1,
      ref_selector: { include: ["~DEFAULT_BRANCH"] },
      rules: [{ id: "r1", rule_type: "deletion", params: {} }],
    };
    const tagRs: GateRuleset = {
      id: "rs_t",
      scope_type: "repo",
      scope_id: "acme/payments",
      name: "Release Tag Lock",
      target_category: "tag",
      enforcement: "active",
      policy_version: 1,
      ref_selector: { include: ["refs/tags/v*"] },
      rules: [{ id: "r2", rule_type: "deletion", params: {} }],
    };
    const inheritedPush: GateRuleset = {
      id: "rs_p",
      scope_type: "org",
      scope_id: "org_acme",
      scope_path: "acme",
      name: "Org Push Guard",
      target_category: "push",
      enforcement: "active",
      policy_version: 2,
      rules: [{ id: "r3", rule_type: "max_file_size", params: { max_file_size_bytes: 1000 } }],
    };
    const api = makeMockApi({
      listRulesets: vi.fn().mockResolvedValue({
        rulesets: [branchRs, tagRs],
        inherited_rulesets: [inheritedPush],
      }),
    });

    render(
      <RulesetsManager
        api={api}
        scopeType="repo"
        scopeId="acme/payments"
        defaultBranch="main"
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Main Branch Guard")).toBeInTheDocument();
      expect(screen.getByText("Release Tag Lock")).toBeInTheDocument();
      expect(screen.getByText("Org Push Guard")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTestId("target-filter-tag"));
    expect(screen.queryByText("Main Branch Guard")).not.toBeInTheDocument();
    expect(screen.getByText("Release Tag Lock")).toBeInTheDocument();
    expect(screen.queryByText("Org Push Guard")).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("target-filter-push"));
    expect(screen.queryByText("Release Tag Lock")).not.toBeInTheDocument();
    expect(screen.getByText("Org Push Guard")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("target-filter-all"));
    expect(screen.getByText("Main Branch Guard")).toBeInTheDocument();
    expect(screen.getByText("Release Tag Lock")).toBeInTheDocument();
    expect(screen.getByText("Org Push Guard")).toBeInTheDocument();
  });

  it("pre-populates the 4-card editor from 1-click quick-start presets with live matched-ref preview", async () => {
    const createRuleset = vi.fn().mockResolvedValue({
      ruleset: {
        id: "rs_preset",
        scope_type: "repo",
        scope_id: "acme/payments",
        name: "Protect default branch",
        target_category: "branch",
        enforcement: "active",
        policy_version: 1,
        ref_selector: { include: ["~DEFAULT_BRANCH"] },
        rules: [],
      },
    });
    const api = makeMockApi({ createRuleset });

    render(
      <RulesetsManager
        api={api}
        scopeType="repo"
        scopeId="acme/payments"
        defaultBranch="main"
        knownRefs={["main", "develop", "release/1.0", "refs/tags/v1.0.0", "refs/tags/v2.0.0-rc1"]}
      />,
    );

    await waitFor(() => expect(api.listRulesets).toHaveBeenCalled());

    // 1. Protect default branch preset
    fireEvent.click(screen.getByTestId("preset-protect-default-branch"));
    expect(screen.getByTestId("ruleset-card-name-enforcement")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-card-bypass")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-card-targets")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-card-rules")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-category-badge")).toHaveTextContent("Branch");
    expect(screen.getByLabelText("Ruleset name")).toHaveValue("Protect default branch");
    expect(screen.getByTestId("include-ref-chips")).toHaveTextContent("~DEFAULT_BRANCH");
    expect(screen.getByTestId("matched-refs-preview")).toHaveTextContent("1 matched");
    expect(screen.getByTestId("matched-refs-preview")).toHaveTextContent("main");
    expect(screen.getByTestId("pr-review-nested-rules")).toBeInTheDocument();
    expect(screen.getByLabelText("Block deletion")).toBeChecked();
    expect(screen.getByLabelText("Block force pushes")).toBeChecked();
    expect(screen.getByLabelText("Pull request approvals")).toBeChecked();
    expect(screen.getByLabelText("Code owners review")).toBeChecked();
    expect(screen.getByLabelText("Required status checks")).toBeChecked();
    expect(screen.getByTestId("bypass-override-summary")).toHaveTextContent("3 inherit");
    expect(screen.getByTestId("bypass-override-summary")).toHaveTextContent("2 no bypass");

    // Save preset -> calls createRuleset (not updateRuleset)
    fireEvent.click(screen.getByTestId("save-ruleset-btn"));
    await waitFor(() => expect(createRuleset).toHaveBeenCalledTimes(1));

    // 2. Protect release tags (v*) preset
    fireEvent.click(screen.getByTestId("preset-protect-release-tags"));
    expect(screen.getByTestId("ruleset-category-badge")).toHaveTextContent("Tag");
    expect(screen.getByTestId("include-ref-chips")).toHaveTextContent("v*");
    expect(screen.getByTestId("matched-refs-preview")).toHaveTextContent("v1.0.0");
    expect(screen.getByLabelText("Block tag deletion")).toBeChecked();
    expect(screen.getByLabelText("Block force pushes")).toBeChecked();
    expect(screen.getByLabelText("Block tag updates")).toBeChecked();
    fireEvent.click(screen.getByText("Cancel"));

    // 3. Push content guardrails preset
    fireEvent.click(screen.getByTestId("preset-push-content-guardrails"));
    expect(screen.getByTestId("ruleset-category-badge")).toHaveTextContent("Push");
    expect(screen.getByLabelText("Restrict file extensions")).toBeChecked();
    expect(screen.getByLabelText("Max file size")).toBeChecked();
  });

  it("matches refs with wildmatch and exclude precedence", () => {
    expect(
      matchRefPatterns(
        ["main", "release/1.0", "release/2.0", "experimental/wip"],
        ["~DEFAULT_BRANCH", "release/*"],
        ["release/2.0"],
        "main",
        "branch",
      ),
    ).toEqual(["main", "release/1.0"]);

    expect(
      matchRefPatterns(
        ["refs/heads/main", "refs/tags/v1.0.0", "refs/tags/v1.0.0-rc1"],
        ["v*"],
        ["v*-rc*"],
        "main",
        "tag",
      ),
    ).toEqual(["v1.0.0"]);
  });

  it("renders legacy migration banner and calls migrateLegacyRulesets when clicked", async () => {
    const migrateLegacyRulesets = vi.fn().mockResolvedValue({
      repo_id: "acme/payments",
      created: 2,
      already_migrated: 0,
      cleared_policies: 2,
      cleared_tag_rules: 0,
      rulesets: [],
    });
    const onLegacyMigrated = vi.fn();
    const api = makeMockApi({ migrateLegacyRulesets });

    render(
      <RulesetsManager
        api={api}
        scopeType="repo"
        scopeId="acme/payments"
        hasLegacyRules
        onLegacyMigrated={onLegacyMigrated}
      />,
    );

    await waitFor(() => expect(screen.getByTestId("legacy-migration-banner")).toBeInTheDocument());
    fireEvent.click(screen.getByTestId("migrate-legacy-btn"));

    await waitFor(() => {
      expect(migrateLegacyRulesets).toHaveBeenCalledWith("acme/payments");
      expect(onLegacyMigrated).toHaveBeenCalledTimes(1);
      expect(screen.queryByTestId("legacy-migration-banner")).not.toBeInTheDocument();
      expect(screen.getByTestId("legacy-migration-success")).toHaveTextContent(
        "Migrated 2 legacy protection rules to Rulesets.",
      );
    });
  });
});
