import { expect, test, type Page } from "@playwright/test";

const BASE_OID = "1111111111111111111111111111111111111111";
const HEAD_OID = "2222222222222222222222222222222222222222";
const REPO_ID = "acme/payments";
const PR_ID = "pr-442";

const samplePr = {
  id: PR_ID,
  tenant_id: "acme",
  repo_id: REPO_ID,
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

interface MockOptions {
  evaluateHandler: (callIndex: number) => { status: number; body: Record<string, unknown> };
  mergeHandler?: (
    body: Record<string, unknown>,
    callIndex: number,
  ) => { status: number; body: Record<string, unknown> };
  enqueueHandler?: (
    body: Record<string, unknown>,
    callIndex: number,
  ) => { status: number; body: Record<string, unknown> };
}

async function mockPRDetailApi(page: Page, opts: MockOptions) {
  let evalCall = 0;
  let mergeCall = 0;
  let enqueueCall = 0;

  await page.route("**/api/v1/**", async (route) => {
    const req = route.request();
    const url = req.url();
    const method = req.method().toUpperCase();

    const json = (body: unknown, status = 200) =>
      route.fulfill({
        status,
        contentType: "application/json",
        body: JSON.stringify(body),
      });

    if (url.endsWith("/api/v1/me")) {
      return json({
        authenticated: true,
        session_id: "sess-1",
        tenant_id: "acme",
        user_id: "usr-admin",
        username: "org-admin",
        email: "admin@acme.dev",
        role: "admin",
        csrf_token: "csrf-e2e-token",
      });
    }
    if (url.includes("/api/v1/gate/policies/evaluate") && method === "POST") {
      evalCall++;
      const res = opts.evaluateHandler(evalCall);
      return json(res.body, res.status);
    }
    if (url.includes("/api/v1/gate/merges") && method === "POST") {
      mergeCall++;
      const payload = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const res = opts.mergeHandler
        ? opts.mergeHandler(payload, mergeCall)
        : {
            status: 200,
            body: {
              decision_id: "dec_e2e_1",
              merged_commit_oid: "9999999999999999999999999999999999999999",
              result_oid: "9999999999999999999999999999999999999999",
              expected_base_oid: BASE_OID,
              evaluated_head_oid: HEAD_OID,
              evaluated_policy_digest: payload.evaluated_policy_digest ?? "epd_1",
              enforced_result: "BYPASSED",
              shadow_result: "NONE",
              bypassed_rule_ids: payload.bypass_rule_ids ?? [],
            },
          };
      return json(res.body, res.status);
    }
    if (url.includes("/api/v1/gate/queues/entries") && method === "POST") {
      enqueueCall++;
      const payload = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const res = opts.enqueueHandler
        ? opts.enqueueHandler(payload, enqueueCall)
        : {
            status: 201,
            body: {
              id: "qe_e2e_1",
              tenant_id: "acme",
              repo_id: REPO_ID,
              target_branch: "main",
              pull_request_id: PR_ID,
              head_commit_oid: HEAD_OID,
              state: "QUEUED",
              position: 1,
              enqueued_by: "usr-admin",
            },
          };
      return json(res.body, res.status);
    }
    if (url.includes("/api/v1/review/repos/") && url.includes(`/pulls/${PR_ID}`)) {
      if (url.includes("/diff")) {
        return json({ base_oid: BASE_OID, head_oid: HEAD_OID, files: [] });
      }
      if (url.includes("/reviews")) {
        return json({ reviews: [] });
      }
      if (url.includes("/comments")) {
        return json({ comments: [] });
      }
      if (url.includes("/commits") && !url.includes("/signature")) {
        return json({ ref: samplePr.source_branch, total_commits: 0, commits: [], has_more: false });
      }
      if (url.includes("/signature")) {
        return json({ status: "VERIFIED" });
      }
      return json({ pull_request: samplePr, stack_members: [samplePr] });
    }
    if (url.includes("/api/v1/run/")) {
      return json({ runs: [] });
    }
    if (url.includes("/api/v1/notify/")) {
      return json({ notifications: [], unread_count: 0 });
    }
    if (url.includes("/api/v1/auth/")) {
      return json({ orgs: [], members: [], teams: [] });
    }
    if (url.includes("/api/v1/review/repos/")) {
      return json({
        repository: {
          id: REPO_ID,
          tenant_id: "acme",
          org_id: "acme",
          name: "payments",
          full_path: REPO_ID,
          default_branch: "main",
        },
        users: [],
        teams: [],
        labels: [],
      });
    }
    return json({});
  });
}

test.describe("Break-Glass Bypass Modal E2E", () => {
  test("enforces type-to-confirm bypass N rule(s) gating and mandatory justification", async ({
    page,
  }) => {
    const submittedMerges: Array<Record<string, unknown>> = [];

    await mockPRDetailApi(page, {
      evaluateHandler: () => ({
        status: 422,
        body: {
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
              name: "Main Branch Approvals",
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
        },
      }),
      mergeHandler: (body) => {
        submittedMerges.push(body);
        return {
          status: 200,
          body: {
            decision_id: "dec_e2e_bypass",
            merged_commit_oid: "9999999999999999999999999999999999999999",
            result_oid: "9999999999999999999999999999999999999999",
            expected_base_oid: BASE_OID,
            evaluated_head_oid: HEAD_OID,
            evaluated_policy_digest: "epd_c91f4e82a0b311112222333344445555",
            enforced_result: "BYPASSED",
            shadow_result: "NONE",
            bypassed_rule_ids: ["r-approvals"],
          },
        };
      },
    });

    await page.goto(`/${REPO_ID}/pulls/${PR_ID}`);
    const bypassButton = page.getByTestId("merge-box-bypass-button");
    await expect(bypassButton).toBeEnabled();
    await bypassButton.click();

    await expect(page.getByTestId("bypass-modal-content")).toBeVisible();
    await expect(page.getByTestId("bypass-modal-rule-r-approvals")).toContainText(
      "Main Branch Approvals",
    );
    await expect(page.getByTestId("bypass-confirm-phrase")).toHaveText("bypass 1 rule");

    const confirmBtn = page.getByTestId("bypass-confirm-merge-now");
    await expect(confirmBtn).toBeDisabled();

    // Phrase without reason stays disabled.
    await page.getByTestId("bypass-confirm-input").fill("bypass 1 rule");
    await expect(confirmBtn).toBeDisabled();

    // Fill justification -> enabled -> submit.
    await page.getByTestId("bypass-reason-input").fill("SEV-1 checkout hotfix approved by VP");
    await expect(confirmBtn).toBeEnabled();
    await confirmBtn.click();

    await expect(page.getByTestId("bypass-modal-content")).toBeHidden();
    expect(submittedMerges).toHaveLength(1);
    expect(submittedMerges[0]).toMatchObject({
      bypass_rule_ids: ["r-approvals"],
      acknowledged_rule_ids: ["r-approvals"],
      bypass_reason: "SEV-1 checkout hotfix approved by VP",
      evaluated_policy_digest: "epd_c91f4e82a0b311112222333344445555",
    });
  });

  test("displays disabled-bypass explanation naming the blocking rule when viewer_can_bypass is false", async ({
    page,
  }) => {
    await mockPRDetailApi(page, {
      evaluateHandler: () => ({
        status: 422,
        body: {
          evaluated_policy_digest: "epd_cccc1111222233334444555566667777",
          base_oid: BASE_OID,
          head_oid: HEAD_OID,
          mergeable: false,
          eligible: false,
          enforced_result: "FAILED",
          shadow_result: "NONE",
          failing_rule_ids: ["r-deletion"],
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
          ],
        },
      }),
    });

    await page.goto(`/${REPO_ID}/pulls/${PR_ID}`);
    await expect(page.getByTestId("merge-box-bypass-button")).toBeDisabled();
    await expect(page.getByTestId("merge-box-bypass-disabled-reason")).toContainText(
      "Not bypassable: Org · acme · Root Baseline · Block deletion (non-bypassable rule). Contact acme admins.",
    );
  });

  test("handles 409 POLICY_DIGEST_STALE by refreshing checklist and resetting confirmation", async ({
    page,
  }) => {
    const staleEval = {
      evaluated_policy_digest: "epd_11111111111111111111111111111111",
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
          name: "Main Branch Approvals",
          scope_type: "repo",
          scope_id: REPO_ID,
          scope_path: REPO_ID,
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

    const freshEval = {
      ...staleEval,
      evaluated_policy_digest: "epd_22222222222222222222222222222222",
      failing_rule_ids: ["r-approvals", "r-checks"],
      rulesets: [
        {
          ...staleEval.rulesets[0]!,
          rules: [
            staleEval.rulesets[0]!.rules[0]!,
            {
              rule_id: "r-checks",
              rule_type: "required_status_checks",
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

    const mergePayloads: Array<Record<string, unknown>> = [];

    await mockPRDetailApi(page, {
      evaluateHandler: () => ({
        status: 422,
        body: mergePayloads.length === 0 ? staleEval : freshEval,
      }),
      mergeHandler: (body, callIndex) => {
        mergePayloads.push(body);
        if (callIndex === 1) {
          return {
            status: 409,
            body: {
              code: "POLICY_DIGEST_STALE",
              error: "submitted evaluated_policy_digest is stale",
              evaluated_policy_digest: freshEval.evaluated_policy_digest,
            },
          };
        }
        return {
          status: 200,
          body: {
            decision_id: "dec_e2e_fresh",
            merged_commit_oid: "9999999999999999999999999999999999999999",
            result_oid: "9999999999999999999999999999999999999999",
            expected_base_oid: BASE_OID,
            evaluated_head_oid: HEAD_OID,
            evaluated_policy_digest: freshEval.evaluated_policy_digest,
            enforced_result: "BYPASSED",
            shadow_result: "NONE",
            bypassed_rule_ids: ["r-approvals", "r-checks"],
          },
        };
      },
    });

    await page.goto(`/${REPO_ID}/pulls/${PR_ID}`);
    await page.getByTestId("merge-box-bypass-button").click();

    await page.getByTestId("bypass-reason-input").fill("SEV-1 hotfix");
    await page.getByTestId("bypass-confirm-input").fill("bypass 1 rule");
    await page.getByTestId("bypass-confirm-merge-now").click();

    await expect(page.getByTestId("bypass-stale-policy-banner")).toContainText(
      "Requirements changed. Review the updated list",
    );
    await expect(page.getByTestId("bypass-modal-digest")).toHaveText("epd_222222222222");
    await expect(page.getByTestId("bypass-confirm-phrase")).toHaveText("bypass 2 rules");
    await expect(page.getByTestId("bypass-confirm-input")).toHaveValue("");
    await expect(page.getByTestId("bypass-confirm-merge-now")).toBeDisabled();

    await page.getByTestId("bypass-confirm-input").fill("bypass 2 rules");
    await page.getByTestId("bypass-confirm-merge-now").click();

    await expect(page.getByTestId("bypass-modal-content")).toBeHidden();
    expect(mergePayloads).toHaveLength(2);
    expect(mergePayloads[1]).toMatchObject({
      evaluated_policy_digest: freshEval.evaluated_policy_digest,
      bypass_rule_ids: ["r-approvals", "r-checks"],
    });
  });

  test("distinguishes Bypass & Enqueue from Bypass Queue & Merge Now", async ({ page }) => {
    const enqueuePayloads: Array<Record<string, unknown>> = [];
    const mergePayloads: Array<Record<string, unknown>> = [];

    // Part A: viewer can bypass approvals but NOT merge_queue -> only Bypass & Enqueue shown.
    await mockPRDetailApi(page, {
      evaluateHandler: () => ({
        status: 422,
        body: {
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
              ruleset_id: "rs-q",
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
        },
      }),
      enqueueHandler: (body) => {
        enqueuePayloads.push(body);
        return {
          status: 201,
          body: {
            id: "qe_e2e_bypass",
            tenant_id: "acme",
            repo_id: REPO_ID,
            target_branch: "main",
            pull_request_id: PR_ID,
            head_commit_oid: HEAD_OID,
            state: "QUEUED",
            position: 1,
            enqueued_by: "usr-admin",
          },
        };
      },
    });

    await page.goto(`/${REPO_ID}/pulls/${PR_ID}`);
    await page.getByTestId("merge-box-bypass-button").click();

    await expect(page.getByTestId("bypass-confirm-enqueue")).toBeVisible();
    await expect(page.getByTestId("bypass-confirm-merge-now")).toHaveCount(0);

    await page.getByTestId("bypass-reason-input").fill("Urgent patch via merge queue");
    await page.getByTestId("bypass-confirm-input").fill("bypass 1 rule");
    await page.getByTestId("bypass-confirm-enqueue").click();

    await expect(page.getByTestId("bypass-modal-content")).toBeHidden();
    expect(enqueuePayloads).toHaveLength(1);
    expect(enqueuePayloads[0]).toMatchObject({
      bypass_rule_ids: ["r-approvals"],
      acknowledged_rule_ids: ["r-approvals"],
      bypass_reason: "Urgent patch via merge queue",
      evaluated_policy_digest: "epd_aaaa1111222233334444555566667777",
    });

    // Part B: viewer can ALSO bypass merge_queue -> both buttons shown, Merge Now works.
    await page.unrouteAll();
    await mockPRDetailApi(page, {
      evaluateHandler: () => ({
        status: 422,
        body: {
          evaluated_policy_digest: "epd_bbbb1111222233334444555566667777",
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
              ruleset_id: "rs-q",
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
        },
      }),
      mergeHandler: (body) => {
        mergePayloads.push(body);
        return {
          status: 200,
          body: {
            decision_id: "dec_e2e_merge_now",
            merged_commit_oid: "9999999999999999999999999999999999999999",
            result_oid: "9999999999999999999999999999999999999999",
            expected_base_oid: BASE_OID,
            evaluated_head_oid: HEAD_OID,
            evaluated_policy_digest: "epd_bbbb1111222233334444555566667777",
            enforced_result: "BYPASSED",
            shadow_result: "NONE",
            bypassed_rule_ids: ["r-approvals", "r-queue"],
          },
        };
      },
    });

    await page.goto(`/${REPO_ID}/pulls/${PR_ID}`);
    await page.getByTestId("merge-box-bypass-button").click();

    await expect(page.getByTestId("bypass-confirm-enqueue")).toBeVisible();
    await expect(page.getByTestId("bypass-confirm-merge-now")).toBeVisible();

    await page.getByTestId("bypass-reason-input").fill("SEV-0 rollback");
    await page.getByTestId("bypass-confirm-input").fill("bypass 2 rules");
    await page.getByTestId("bypass-confirm-merge-now").click();

    await expect(page.getByTestId("bypass-modal-content")).toBeHidden();
    expect(mergePayloads).toHaveLength(1);
    expect(mergePayloads[0]).toMatchObject({
      bypass_rule_ids: ["r-approvals", "r-queue"],
      acknowledged_rule_ids: ["r-approvals", "r-queue"],
      bypass_reason: "SEV-0 rollback",
      evaluated_policy_digest: "epd_bbbb1111222233334444555566667777",
    });
  });
});
