import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  type InlineComment,
  type PullRequest,
  type RulesetEvaluationOutcome,
  type WorkflowRun,
} from "@stravin/ui";
import { PRDetailView } from "./PRDetailView";
import { PRStatusSummaryCard } from "./PRStatusSummaryCard";
import { formatScopeProvenance } from "./PRMergeRequirementsChecklist";

const HEAD_OID = "2222222222222222222222222222222222222222";
const BASE_OID = "1111111111111111111111111111111111111111";

const authedSession = {
  authenticated: true,
  user_id: "usr-maint",
  username: "maintainer",
  tenant_id: "acme",
};

const samplePr: PullRequest = {
  id: "pr-436",
  tenant_id: "acme",
  repo_id: "acme/payments",
  number: 436,
  title: "feat: wire gate merge requirements checklist",
  description: "Full ruleset checklist with provenance and shadow mode.",
  author_id: "usr-author",
  author_username: "alice",
  review_state_rev: 7,
  source_branch: "feat/rulesets-checklist",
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

const sampleRuns: WorkflowRun[] = [
  {
    id: "run-skipped",
    tenant_id: "acme",
    repo_id: "acme/payments",
    workflow_path: ".stravin/workflows/docs.cue",
    workflow_name: "Docs Lint",
    trigger_event: "pull_request",
    ref_name: "refs/heads/feat/rulesets-checklist",
    commit_oid: HEAD_OID,
    tree_oid: "3333333333333333333333333333333333333333",
    app_id: "stravin-run",
    status: "COMPLETED",
    conclusion: "SKIPPED",
    temporal_workflow_id: "wf-1",
    temporal_run_id: "tr-1",
    actor_id: "usr-author",
    created_at: "2026-12-06T09:00:00Z",
    updated_at: "2026-12-06T09:01:00Z",
  },
  {
    id: "run-neutral",
    tenant_id: "acme",
    repo_id: "acme/payments",
    workflow_path: ".stravin/workflows/coverage.cue",
    workflow_name: "Coverage Diff",
    trigger_event: "pull_request",
    ref_name: "refs/heads/feat/rulesets-checklist",
    commit_oid: HEAD_OID,
    tree_oid: "3333333333333333333333333333333333333333",
    app_id: "stravin-run",
    status: "COMPLETED",
    conclusion: "NEUTRAL",
    temporal_workflow_id: "wf-2",
    temporal_run_id: "tr-2",
    actor_id: "usr-author",
    created_at: "2026-12-06T09:02:00Z",
    updated_at: "2026-12-06T09:03:00Z",
  },
];

const richBlockingEvaluation: RulesetEvaluationOutcome = {
  evaluated_policy_digest: "epd_c91f4e82a0b399998888777766665555",
  base_oid: BASE_OID,
  head_oid: HEAD_OID,
  mergeable: false,
  eligible: false,
  enforced_result: "FAILED",
  shadow_result: "EVALUATE_FAILED",
  failing_rule_ids: ["r-approvals", "r-checks", "r-conv"],
  requirements: [],
  rulesets: [
    {
      ruleset_id: "rs-parent-org",
      name: "Org Baseline",
      scope_type: "org",
      scope_id: "org-eng",
      scope_path: "acme/eng",
      category: "branch",
      enforcement: "active",
      policy_version: 12,
      rules: [
        {
          rule_id: "r-approvals",
          rule_type: "pull_request_approvals",
          result: "FAIL",
          approvers: [
            {
              actor_id: "usr-bob",
              actor_kind: "human",
              role_at_evaluation: "maintainer",
            },
          ],
          unmet_requirements: [
            {
              code: "APPROVALS_SHORT",
              needed: 1,
              detail: "1 more maintainer+ approval(s) required (got 1/2)",
            },
          ],
          ignored_approvals: [
            {
              actor_id: "bot-ci",
              reason: "actor_kind agent not eligible",
            },
          ],
          viewer_can_bypass: false,
          not_bypassable_reason: "BYPASS_NOT_ENABLED",
        },
        {
          rule_id: "r-non-ff",
          rule_type: "non_fast_forward",
          result: "PASS",
          viewer_can_bypass: false,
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
          rule_id: "r-codeowners",
          rule_type: "code_owners_review",
          result: "PASS",
          approvers: [
            {
              actor_id: "usr-carol",
              actor_kind: "human",
              role_at_evaluation: "write",
            },
          ],
          viewer_can_bypass: false,
        },
        {
          rule_id: "r-checks",
          rule_type: "required_status_checks",
          result: "FAIL",
          unmet_requirements: [
            {
              code: "CHECK_SKIPPED_DISALLOWED",
              detail: 'required check "ci/unit" finished SKIPPED (allow_skipped=false)',
            },
            {
              code: "CHECK_NEUTRAL_DISALLOWED",
              detail: 'required check "ci/security" finished NEUTRAL (allow_neutral=false)',
            },
            {
              code: "CHECK_UNTRUSTED",
              detail: 'required check "ci/e2e" only has untrusted or mismatched provenance runs',
            },
          ],
          viewer_can_bypass: false,
        },
        {
          rule_id: "r-conv",
          rule_type: "require_conversation_resolution",
          result: "FAIL",
          unmet_requirements: [
            {
              code: "UNRESOLVED_CONVERSATIONS",
              detail: "2 unresolved review conversation(s) remain",
            },
          ],
          viewer_can_bypass: false,
        },
        {
          rule_id: "r-methods",
          rule_type: "allowed_merge_methods",
          result: "PASS",
          viewer_can_bypass: false,
        },
      ],
    },
    {
      ruleset_id: "rs-shadow",
      name: "Release Policy",
      scope_type: "org",
      scope_id: "org-root",
      scope_path: "acme",
      category: "branch",
      enforcement: "evaluate",
      policy_version: 3,
      rules: [
        {
          rule_id: "r-shadow-approvals",
          rule_type: "pull_request_approvals",
          result: "FAIL",
          unmet_requirements: [
            {
              code: "APPROVALS_SHORT",
              needed: 1,
              detail: "1 more admin+ approval(s) required (got 0/1)",
            },
          ],
          viewer_can_bypass: false,
        },
      ],
    },
  ],
};

describe("PRMergeRequirementsChecklist & PRStatusSummaryCard Gate integration", () => {
  it("renders grouped requirement categories, provenance badges, SKIPPED/NEUTRAL badges, push badge, and By ruleset toggle", () => {
    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={sampleRuns}
        comments={[]}
        onMerge={vi.fn()}
        policyEvaluation={richBlockingEvaluation}
      />,
    );

    // Banner and merge CTA blocked because active rules fail.
    expect(screen.getByText("Requirements not met")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Merge pull request" })).toBeDisabled();

    // Grouped requirement sections exist in canonical order.
    expect(screen.getByTestId("requirement-group-approvals")).toBeInTheDocument();
    expect(screen.getByTestId("requirement-group-codeowners")).toBeInTheDocument();
    expect(screen.getByTestId("requirement-group-status_checks")).toBeInTheDocument();
    expect(screen.getByTestId("requirement-group-conversations")).toBeInTheDocument();
    expect(screen.getByTestId("requirement-group-merge_methods")).toBeInTheDocument();
    expect(screen.getByTestId("requirement-group-push_rules")).toBeInTheDocument();

    // Provenance badges (Repo / Org / Parent org).
    expect(screen.getAllByText("Parent org · acme/eng").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Repo").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Org · acme").length).toBeGreaterThan(0);

    // Approvals detail + ignored approval.
    expect(screen.getByText(/usr-bob \(maintainer\)/)).toBeInTheDocument();
    expect(screen.getByText("Doesn't count")).toBeInTheDocument();
    expect(screen.getByText(/bot-ci: actor_kind agent not eligible/)).toBeInTheDocument();

    // Status checks SKIPPED / NEUTRAL / Untrusted run badges + provenance.
    const checksGroup = screen.getByTestId("requirement-group-status_checks");
    expect(within(checksGroup).getAllByText("SKIPPED").length).toBeGreaterThan(0);
    expect(within(checksGroup).getAllByText("NEUTRAL").length).toBeGreaterThan(0);
    expect(within(checksGroup).getByText("Untrusted run")).toBeInTheDocument();
    expect(within(checksGroup).getByTestId("status-checks-provenance")).toBeInTheDocument();
    expect(within(checksGroup).getAllByText("stravin-run").length).toBeGreaterThan(0);

    // Push-time rule shows rollout badge until Phase 4 cutover.
    expect(screen.getByTestId("not-enforced-push-r-non-ff")).toHaveTextContent(
      "Not enforced on push yet",
    );

    // Evaluate (shadow) banner uses info styling.
    const shadowBanner = screen.getByTestId("evaluate-shadow-banner-rs-shadow");
    expect(shadowBanner).toHaveTextContent(
      "Evaluate: this would fail under ‘Release Policy’ once it's active. It doesn't block this merge.",
    );
    expect(screen.getByTestId("evaluate-badge-r-shadow-approvals")).toHaveTextContent("Evaluate");

    // Toggle to By ruleset view.
    fireEvent.click(screen.getByRole("button", { name: "By ruleset" }));
    expect(screen.getByTestId("requirements-by-ruleset")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-group-rs-parent-org")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-group-rs-repo")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-group-rs-shadow")).toBeInTheDocument();
  });

  it("allows merging when all active rules pass even if an Evaluate (shadow) ruleset fails", () => {
    const shadowOnlyFailure: RulesetEvaluationOutcome = {
      evaluated_policy_digest: "epd_aaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      base_oid: BASE_OID,
      head_oid: HEAD_OID,
      mergeable: true,
      eligible: true,
      enforced_result: "PASSED",
      shadow_result: "EVALUATE_FAILED",
      failing_rule_ids: [],
      requirements: [],
      rulesets: [
        {
          ruleset_id: "rs-active",
          name: "Main Active",
          scope_type: "repo",
          scope_id: "acme/payments",
          category: "branch",
          enforcement: "active",
          policy_version: 2,
          rules: [
            {
              rule_id: "r-ok",
              rule_type: "pull_request_approvals",
              result: "PASS",
              viewer_can_bypass: false,
            },
          ],
        },
        {
          ruleset_id: "rs-shadow",
          name: "Future Policy",
          scope_type: "org",
          scope_id: "acme",
          scope_path: "acme",
          category: "branch",
          enforcement: "evaluate",
          policy_version: 1,
          rules: [
            {
              rule_id: "r-shadow-fail",
              rule_type: "code_owners_review",
              result: "FAIL",
              unmet_requirements: [
                { code: "CODEOWNERS_SHORT", detail: "1 CODEOWNERS approval needed" },
              ],
              viewer_can_bypass: false,
            },
          ],
        },
      ],
    };

    const onMerge = vi.fn();
    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={onMerge}
        policyEvaluation={shadowOnlyFailure}
      />,
    );

    expect(screen.getByText("Ready to merge")).toBeInTheDocument();
    expect(screen.getByTestId("evaluate-shadow-banner-rs-shadow")).toBeInTheDocument();
    const mergeBtn = screen.getByRole("button", { name: "Merge pull request" });
    expect(mergeBtn).toBeEnabled();
    fireEvent.click(mergeBtn);
    expect(onMerge).toHaveBeenCalledTimes(1);
  });

  it("formats long org provenance chains with nearest two scopes + +N more tooltip", () => {
    const display = formatScopeProvenance({
      ruleset_id: "rs-deep",
      name: "Deep Policy",
      scope_type: "org",
      scope_id: "org-payments",
      scope_path: "acme/eng/core/payments",
      category: "branch",
      enforcement: "active",
      policy_version: 1,
      rules: [],
    });
    expect(display.label).toBe("Parent org · core/payments +2 more");
    expect(display.tooltip).toContain("acme / eng / core / payments");
  });

  it("displays matched Push rulesets and A4 metadata/signature failures alongside Branch rulesets in Merge Box", () => {
    const pushAndA4Eval: RulesetEvaluationOutcome = {
      evaluated_policy_digest: "epd_1234567890abcdef1234567890abcdef",
      base_oid: BASE_OID,
      head_oid: HEAD_OID,
      mergeable: false,
      eligible: false,
      enforced_result: "FAILED",
      shadow_result: "NONE",
      failing_rule_ids: ["r-push-path", "r-push-size", "r-a4-signoff", "r-a4-msg"],
      requirements: [],
      rulesets: [
        {
          ruleset_id: "rs-org-push",
          name: "Acme Org Push Guard",
          scope_type: "org",
          scope_id: "org-acme",
          scope_path: "acme",
          category: "push",
          enforcement: "active",
          policy_version: 2,
          rules: [
            {
              rule_id: "r-push-path",
              rule_type: "file_path_restriction",
              result: "FAIL",
              unmet_requirements: [
                {
                  code: "FILE_PATH_RESTRICTED",
                  detail: 'file path "secrets/prod.pem" is restricted by push ruleset',
                },
              ],
              viewer_can_bypass: false,
            },
            {
              rule_id: "r-push-size",
              rule_type: "max_file_size",
              result: "FAIL",
              unmet_requirements: [
                {
                  code: "MAX_FILE_SIZE_EXCEEDED",
                  detail: 'file "assets/huge.bin" size 20971520 bytes exceeds limit of 5242880 bytes',
                },
              ],
              viewer_can_bypass: false,
            },
          ],
        },
        {
          ruleset_id: "rs-branch-a4",
          name: "Main Integrity",
          scope_type: "repo",
          scope_id: "acme/payments",
          scope_path: "acme/payments",
          category: "branch",
          enforcement: "active",
          policy_version: 4,
          rules: [
            {
              rule_id: "r-a4-signoff",
              rule_type: "required_signoff",
              result: "FAIL",
              unmet_requirements: [
                {
                  code: "COMMIT_SIGNOFF_REQUIRED",
                  detail: "commit abc123 is missing a Signed-off-by: trailer",
                },
              ],
              viewer_can_bypass: false,
            },
            {
              rule_id: "r-a4-msg",
              rule_type: "commit_message_pattern",
              result: "FAIL",
              unmet_requirements: [
                {
                  code: "COMMIT_MESSAGE_PATTERN_VIOLATION",
                  detail: 'commit abc123 message violates pattern "^(feat|fix): "',
                },
              ],
              viewer_can_bypass: false,
            },
          ],
        },
      ],
    };

    render(
      <PRStatusSummaryCard
        repoId="acme/payments"
        pr={samplePr}
        workflowRuns={[]}
        comments={[]}
        onMerge={vi.fn()}
        policyEvaluation={pushAndA4Eval}
      />,
    );

    expect(screen.getByText("Requirements not met")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Merge pull request" })).toBeDisabled();

    // Push ruleset and A4 rules render with clear labels, badges, and failure details.
    const pushGroup = screen.getByTestId("requirement-group-push_rules");
    expect(within(pushGroup).getByText("Restricted file paths")).toBeInTheDocument();
    expect(within(pushGroup).getByText("Max file size")).toBeInTheDocument();
    expect(within(pushGroup).getByText("Commit sign-off")).toBeInTheDocument();
    expect(within(pushGroup).getByText("Commit message pattern")).toBeInTheDocument();
    expect(within(pushGroup).getByText("Restricted path")).toBeInTheDocument();
    expect(within(pushGroup).getByText("File too large")).toBeInTheDocument();
    expect(within(pushGroup).getByText("Missing sign-off")).toBeInTheDocument();
    expect(within(pushGroup).getByText("Commit message")).toBeInTheDocument();
    expect(within(pushGroup).getByTestId("push-ruleset-badge-r-push-path")).toHaveTextContent(
      "Push ruleset",
    );
    expect(screen.queryByTestId("not-enforced-push-r-push-path")).not.toBeInTheDocument();

    // Toggle to By ruleset view and confirm matched Push ruleset renders alongside Branch ruleset.
    fireEvent.click(screen.getByRole("button", { name: "By ruleset" }));
    expect(screen.getByTestId("ruleset-group-rs-org-push")).toBeInTheDocument();
    expect(screen.getByTestId("ruleset-category-badge-rs-org-push")).toHaveTextContent("Push");
    expect(screen.getByTestId("ruleset-group-rs-branch-a4")).toBeInTheDocument();
  });

  it("wires PRDetailView to POST /v1/policies/evaluate and POST /v1/merges, and fails closed when Gate is unreachable", async () => {
    const evaluatePayloads: unknown[] = [];
    const gateMergeCalls: Array<{ body: unknown; headers: Record<string, string> }> = [];
    let gateDown = true;

    const sampleComment: InlineComment = {
      id: "c-1",
      tenant_id: "acme",
      thread_id: "t-1",
      pull_request_id: samplePr.id,
      author_id: "usr-bob",
      author_username: "bob",
      file_path: "",
      line_number: 0,
      commit_oid: HEAD_OID,
      body: "Browsing and comments stay available during Gate outage.",
      resolved: false,
      outdated: false,
      created_at: "2026-12-06T09:10:00Z",
    };

    const passingOutcome: RulesetEvaluationOutcome = {
      evaluated_policy_digest: "epd_1234567890abcdef",
      base_oid: BASE_OID,
      head_oid: HEAD_OID,
      mergeable: true,
      eligible: true,
      enforced_result: "PASSED",
      shadow_result: "NONE",
      failing_rule_ids: [],
      requirements: [],
      rulesets: [
        {
          ruleset_id: "rs-main",
          name: "Main Branch",
          scope_type: "repo",
          scope_id: "acme/payments",
          category: "branch",
          enforcement: "active",
          policy_version: 4,
          rules: [
            {
              rule_id: "r-1",
              rule_type: "pull_request_approvals",
              result: "PASS",
              viewer_can_bypass: false,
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

    const fetchImpl = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.includes("/api/v1/gate/policies/evaluate") && method === "POST") {
        evaluatePayloads.push(init?.body ? JSON.parse(String(init.body)) : null);
        if (gateDown) {
          return jsonResp({ error: "web: upstream unavailable" }, 502);
        }
        return jsonResp(passingOutcome, 200);
      }
      if (url.includes("/api/v1/gate/merges") && method === "POST") {
        gateMergeCalls.push({
          body: init?.body ? JSON.parse(String(init.body)) : null,
          headers: (init?.headers ?? {}) as Record<string, string>,
        });
        return jsonResp({
          decision_id: "dec_436",
          merged_commit_oid: "9999999999999999999999999999999999999999",
          result_oid: "9999999999999999999999999999999999999999",
          expected_base_oid: BASE_OID,
          evaluated_head_oid: HEAD_OID,
          evaluated_policy_digest: "epd_1234567890abcdef",
          enforced_result: "PASSED",
          shadow_result: "NONE",
          bypassed_rule_ids: [],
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
        return jsonResp({ comments: [sampleComment] });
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

    // 1. Gate unreachable -> fail-closed banner + Merge disabled, comments still visible.
    const { unmount } = render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/payments"
          prId={samplePr.id}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("merge-box-gate-unavailable")).toBeInTheDocument();
    });
    expect(screen.getByTestId("merge-box-gate-unavailable")).toHaveTextContent(
      "Merging is temporarily unavailable.",
    );
    expect(screen.getByRole("button", { name: "Merge pull request" })).toBeDisabled();
    // Browsing and comments remain active.
    expect(
      screen.getByText("Browsing and comments stay available during Gate outage."),
    ).toBeInTheDocument();
    expect(evaluatePayloads[0]).toEqual({
      repo_id: "acme/payments",
      pr_id: samplePr.id,
      target_ref: "refs/heads/main",
      base_oid: BASE_OID,
      head_oid: HEAD_OID,
      review_state_rev: 7,
    });

    unmount();

    // 2. Gate reachable & passing -> clicking Merge calls POST /api/v1/gate/merges.
    gateDown = false;
    render(
      <AuthProvider client={client} initialSession={authedSession}>
        <PRDetailView
          repoId="acme/payments"
          prId={samplePr.id}
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("requirement-group-approvals")).toBeInTheDocument();
    });

    const mergeButton = screen.getByRole("button", { name: "Merge pull request" });
    expect(mergeButton).toBeEnabled();
    fireEvent.click(mergeButton);

    await waitFor(() => {
      expect(gateMergeCalls).toHaveLength(1);
    });
    expect(gateMergeCalls[0]?.body).toMatchObject({
      repo_id: "acme/payments",
      pr_id: samplePr.id,
      target_ref: "refs/heads/main",
      head_oid: HEAD_OID,
      evaluated_policy_digest: "epd_1234567890abcdef",
    });
    expect(gateMergeCalls[0]?.headers["Idempotency-Key"]).toBeTruthy();
  });
});
