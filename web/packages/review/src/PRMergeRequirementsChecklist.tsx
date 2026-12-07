import { useMemo, useState } from "react";
import {
  AlertBanner,
  Badge,
  type BadgeVariant,
  type EvaluatedRuleResult,
  type EvaluatedRulesetResult,
  type GateRuleType,
  type RulesetEvaluationOutcome,
  type RuleUnmetRequirement,
  type WorkflowRun,
} from "@stravin/ui";

export type RequirementCategoryKey =
  | "approvals"
  | "codeowners"
  | "status_checks"
  | "conversations"
  | "merge_methods"
  | "push_rules";

export type ChecklistViewMode = "by_requirement" | "by_ruleset";

export interface PRMergeRequirementsChecklistProps {
  evaluation: RulesetEvaluationOutcome | null;
  gateUnavailable?: boolean;
  workflowRuns?: readonly WorkflowRun[];
}

interface RuleEntry {
  ruleset: EvaluatedRulesetResult;
  rule: EvaluatedRuleResult;
  category: RequirementCategoryKey;
  isPushTime: boolean;
}

interface CategoryGroup {
  key: RequirementCategoryKey;
  label: string;
  entries: RuleEntry[];
  activeFailed: boolean;
  hasActive: boolean;
  hasEvaluateOnly: boolean;
}

const CATEGORY_ORDER: readonly { key: RequirementCategoryKey; label: string }[] = [
  { key: "approvals", label: "Approvals" },
  { key: "codeowners", label: "CODEOWNERS" },
  { key: "status_checks", label: "Required status checks" },
  { key: "conversations", label: "Conversations" },
  { key: "merge_methods", label: "Merge methods" },
  { key: "push_rules", label: "Push & ref rules" },
];

const PUSH_TIME_RULE_TYPES = new Set<GateRuleType>([
  "deletion",
  "non_fast_forward",
]);

export function classifyRuleCategory(
  ruleType: GateRuleType,
  rulesetCategory: EvaluatedRulesetResult["category"],
): RequirementCategoryKey {
  if (rulesetCategory === "push") {
    return "push_rules";
  }
  switch (ruleType) {
    case "pull_request_approvals":
      return "approvals";
    case "code_owners_review":
      return "codeowners";
    case "required_status_checks":
      return "status_checks";
    case "require_conversation_resolution":
      return "conversations";
    case "allowed_merge_methods":
    case "required_linear_history":
    case "merge_queue":
      return "merge_methods";
    default:
      return "push_rules";
  }
}

export function isPushTimeRule(
  ruleType: GateRuleType,
  rulesetCategory: EvaluatedRulesetResult["category"],
): boolean {
  return rulesetCategory === "branch" && PUSH_TIME_RULE_TYPES.has(ruleType);
}

export function formatRuleTypeLabel(ruleType: GateRuleType): string {
  switch (ruleType) {
    case "creation":
      return "Restrict creation";
    case "update":
      return "Restrict updates";
    case "pull_request_approvals":
      return "Pull request approvals";
    case "code_owners_review":
      return "CODEOWNERS review";
    case "required_status_checks":
      return "Required status checks";
    case "require_conversation_resolution":
      return "Conversation resolution";
    case "allowed_merge_methods":
      return "Allowed merge methods";
    case "required_linear_history":
      return "Linear history";
    case "merge_queue":
      return "Merge queue";
    case "deletion":
      return "Block deletion";
    case "non_fast_forward":
      return "Block force pushes";
    case "required_signatures":
      return "Signed commits";
    case "required_signoff":
      return "Commit sign-off";
    case "commit_message_pattern":
      return "Commit message pattern";
    case "commit_author_email_pattern":
      return "Commit author email pattern";
    case "committer_email_pattern":
      return "Committer email pattern";
    case "branch_name_pattern":
      return "Branch name pattern";
    case "tag_name_pattern":
      return "Tag name pattern";
    case "file_path_restriction":
      return "Restricted file paths";
    case "max_file_path_length":
      return "Max file path length";
    case "file_extension_restriction":
      return "Restricted file extensions";
    case "max_file_size":
      return "Max file size";
    default:
      return ruleType.replace(/_/g, " ");
  }
}

export interface ScopeProvenanceDisplay {
  label: string;
  tooltip: string;
}

export function formatScopeProvenance(ruleset: EvaluatedRulesetResult): ScopeProvenanceDisplay {
  if (ruleset.scope_type === "repo") {
    const scopeName = ruleset.scope_path || ruleset.scope_id || "Repository";
    return {
      label: "Repo",
      tooltip: `Repository · ${scopeName} · ${ruleset.name}`,
    };
  }

  const rawPath = (ruleset.scope_path || ruleset.scope_id || "").trim();
  const segments = rawPath.split("/").filter(Boolean);
  if (segments.length <= 1) {
    const name = segments[0] || "org";
    return {
      label: `Org · ${name}`,
      tooltip: `Root org (${name}) · ${ruleset.name}`,
    };
  }
  if (segments.length === 2) {
    return {
      label: `Parent org · ${segments.join("/")}`,
      tooltip: `Parent org (${segments.join("/")}) · ${ruleset.name}`,
    };
  }
  const nearestTwo = segments.slice(-2).join("/");
  const extraCount = segments.length - 2;
  return {
    label: `Parent org · ${nearestTwo} +${extraCount} more`,
    tooltip: `Inherited org chain (${segments.join(" / ")}) · ${ruleset.name}`,
  };
}

function unmetBadgeForCode(code: string): { label: string; variant: BadgeVariant } | null {
  switch (code) {
    case "CHECK_SKIPPED_DISALLOWED":
      return { label: "SKIPPED", variant: "warning" };
    case "CHECK_NEUTRAL_DISALLOWED":
      return { label: "NEUTRAL", variant: "warning" };
    case "CHECK_UNTRUSTED":
      return { label: "Untrusted run", variant: "danger" };
    case "CHECK_PENDING":
      return { label: "Pending", variant: "warning" };
    case "CHECK_FAILED":
      return { label: "Failed", variant: "danger" };
    case "BRANCH_OUT_OF_DATE":
      return { label: "Branch behind", variant: "warning" };
    case "FILE_PATH_RESTRICTED":
      return { label: "Restricted path", variant: "danger" };
    case "MAX_FILE_PATH_LENGTH_EXCEEDED":
      return { label: "Path too long", variant: "danger" };
    case "FILE_EXTENSION_RESTRICTED":
      return { label: "Restricted extension", variant: "danger" };
    case "MAX_FILE_SIZE_EXCEEDED":
      return { label: "File too large", variant: "danger" };
    case "LINEAR_HISTORY_REQUIRED":
      return { label: "Merge commit", variant: "danger" };
    case "SIGNED_COMMITS_REQUIRED":
      return { label: "Unsigned commit", variant: "danger" };
    case "COMMIT_SIGNOFF_REQUIRED":
      return { label: "Missing sign-off", variant: "danger" };
    case "COMMIT_MESSAGE_PATTERN_VIOLATION":
      return { label: "Commit message", variant: "danger" };
    case "COMMIT_AUTHOR_EMAIL_PATTERN_VIOLATION":
      return { label: "Author email", variant: "danger" };
    case "COMMITTER_EMAIL_PATTERN_VIOLATION":
      return { label: "Committer email", variant: "danger" };
    case "CONTENT_EVALUATION_UNAVAILABLE":
      return { label: "Eval unavailable", variant: "danger" };
    default:
      return null;
  }
}

function statusCheckConclusionBadge(
  conclusion: string,
): { label: string; variant: BadgeVariant } | null {
  const upper = conclusion.toUpperCase();
  if (upper === "SKIPPED") {
    return { label: "SKIPPED", variant: "neutral" };
  }
  if (upper === "NEUTRAL") {
    return { label: "NEUTRAL", variant: "neutral" };
  }
  if (upper === "SUCCESS") {
    return { label: "Passed", variant: "success" };
  }
  if (upper === "FAILURE" || upper === "TIMED_OUT" || upper === "INFRA_ERROR") {
    return { label: "Failed", variant: "danger" };
  }
  return null;
}

function StatusDot({ passed, evaluate }: { passed: boolean; evaluate: boolean }) {
  if (evaluate) {
    return (
      <span
        aria-hidden="true"
        className="inline-block h-2.5 w-2.5 shrink-0 rounded-full bg-status-info"
      />
    );
  }
  if (passed) {
    return (
      <svg
        aria-hidden="true"
        viewBox="0 0 16 16"
        fill="none"
        className="h-4 w-4 shrink-0 text-status-success"
      >
        <path
          d="M3.5 8.5 6.5 11.5 12.5 4.5"
          stroke="currentColor"
          strokeWidth="1.8"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    );
  }
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      className="h-4 w-4 shrink-0 text-status-danger"
    >
      <path
        d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
      />
    </svg>
  );
}

function UnmetRequirementRow({ item }: { item: RuleUnmetRequirement }) {
  const badge = unmetBadgeForCode(item.code);
  return (
    <li className="flex flex-wrap items-center gap-1.5 text-[11px] text-text-muted">
      {badge && <Badge variant={badge.variant}>{badge.label}</Badge>}
      <span className="break-words">{item.detail}</span>
    </li>
  );
}

function RuleEntryRow({
  entry,
  showRulesetName,
}: {
  entry: RuleEntry;
  showRulesetName: boolean;
}) {
  const { ruleset, rule, isPushTime } = entry;
  const isEvaluate = ruleset.enforcement === "evaluate";
  const passed = rule.result === "PASS";
  const provenance = formatScopeProvenance(ruleset);

  return (
    <li
      data-testid={`merge-rule-${rule.rule_id}`}
      data-enforcement={ruleset.enforcement}
      data-result={rule.result}
      className="space-y-1.5 px-4 py-2.5 text-xs"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <StatusDot passed={passed} evaluate={isEvaluate} />
          <span className="font-medium text-text-primary">
            {formatRuleTypeLabel(rule.rule_type)}
          </span>
          {showRulesetName && (
            <span className="truncate text-[11px] text-text-muted">· {ruleset.name}</span>
          )}
          <Badge variant="neutral" title={provenance.tooltip}>
            {provenance.label}
          </Badge>
          {ruleset.category === "push" && (
            <Badge
              variant="neutral"
              data-testid={`push-ruleset-badge-${rule.rule_id}`}
              title="Push content ruleset evaluated on incoming objects"
            >
              Push ruleset
            </Badge>
          )}
          {isEvaluate && (
            <Badge
              variant="info"
              data-testid={`evaluate-badge-${rule.rule_id}`}
              title="Evaluate (shadow) ruleset — does not block merging"
            >
              Evaluate
            </Badge>
          )}
          {isPushTime && (
            <Badge
              variant="warning"
              data-testid={`not-enforced-push-${rule.rule_id}`}
              title="Push-time enforcement activates in Phase 4 cutover"
            >
              Not enforced on push yet
            </Badge>
          )}
        </div>

        <Badge variant={isEvaluate ? "info" : passed ? "success" : "danger"}>
          {isEvaluate ? (passed ? "Would pass" : "Would fail") : passed ? "Passed" : "Required"}
        </Badge>
      </div>

      {rule.approvers && rule.approvers.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pl-6 text-[11px] text-text-muted">
          <span>Approved by:</span>
          {rule.approvers.map((approver) => (
            <Badge key={`${approver.actor_id}:${approver.role_at_evaluation}`} variant="success">
              {approver.actor_id} ({approver.role_at_evaluation})
            </Badge>
          ))}
        </div>
      )}

      {rule.unmet_requirements && rule.unmet_requirements.length > 0 && (
        <ul className="space-y-1 pl-6">
          {rule.unmet_requirements.map((unmet, idx) => (
            <UnmetRequirementRow key={`${unmet.code}:${idx}`} item={unmet} />
          ))}
        </ul>
      )}

      {rule.ignored_approvals && rule.ignored_approvals.length > 0 && (
        <ul className="space-y-1 pl-6 text-[11px] text-text-muted">
          {rule.ignored_approvals.map((ignored, idx) => (
            <li key={`${ignored.actor_id}:${idx}`} className="flex flex-wrap items-center gap-1.5">
              <Badge variant="neutral">Doesn&apos;t count</Badge>
              <span>
                {ignored.actor_id}: {ignored.reason}
              </span>
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

export function PRMergeRequirementsChecklist({
  evaluation,
  gateUnavailable = false,
  workflowRuns = [],
}: PRMergeRequirementsChecklistProps) {
  const [viewMode, setViewMode] = useState<ChecklistViewMode>("by_requirement");

  const { groups, failingEvaluateRulesets, totalRules } = useMemo(() => {
    if (!evaluation) {
      return {
        groups: [] as CategoryGroup[],
        failingEvaluateRulesets: [] as EvaluatedRulesetResult[],
        totalRules: 0,
      };
    }

    const byCategory = new Map<RequirementCategoryKey, RuleEntry[]>();
    const failingShadow: EvaluatedRulesetResult[] = [];
    let count = 0;

    for (const rs of evaluation.rulesets ?? []) {
      if (rs.enforcement === "disabled") continue;
      let rsShadowFailed = false;
      for (const rule of rs.rules ?? []) {
        count++;
        const category = classifyRuleCategory(rule.rule_type, rs.category);
        const list = byCategory.get(category) ?? [];
        list.push({
          ruleset: rs,
          rule,
          category,
          isPushTime: isPushTimeRule(rule.rule_type, rs.category),
        });
        byCategory.set(category, list);
        if (rs.enforcement === "evaluate" && rule.result === "FAIL") {
          rsShadowFailed = true;
        }
      }
      if (rsShadowFailed) {
        failingShadow.push(rs);
      }
    }

    const builtGroups: CategoryGroup[] = [];
    for (const spec of CATEGORY_ORDER) {
      const entries = byCategory.get(spec.key);
      if (!entries || entries.length === 0) continue;
      const hasActive = entries.some((e) => e.ruleset.enforcement === "active");
      const activeFailed = entries.some(
        (e) => e.ruleset.enforcement === "active" && e.rule.result === "FAIL",
      );
      builtGroups.push({
        key: spec.key,
        label: spec.label,
        entries,
        activeFailed,
        hasActive,
        hasEvaluateOnly: !hasActive,
      });
    }

    return {
      groups: builtGroups,
      failingEvaluateRulesets: failingShadow,
      totalRules: count,
    };
  }, [evaluation]);

  const checkProvenanceRuns = useMemo(
    () =>
      workflowRuns.filter((run) => {
        const conclusion = (run.conclusion || "").toUpperCase();
        return (
          conclusion === "SKIPPED" ||
          conclusion === "NEUTRAL" ||
          Boolean(run.app_id) ||
          Boolean(run.workflow_path)
        );
      }),
    [workflowRuns],
  );

  if (gateUnavailable) {
    return (
      <div
        data-testid="merge-box-requirements"
        className="border-t border-border-subtle px-4 py-3"
      >
        <AlertBanner variant="warning" data-testid="merge-box-gate-unavailable">
          <p className="font-semibold">Merging is temporarily unavailable.</p>
          <p className="mt-0.5 opacity-90">
            Stravin Gate could not be reached. Browsing, reviews, and comments remain active.
          </p>
        </AlertBanner>
      </div>
    );
  }

  if (!evaluation || totalRules === 0) {
    return null;
  }

  const shortDigest = evaluation.evaluated_policy_digest
    ? evaluation.evaluated_policy_digest.slice(0, 16)
    : null;

  return (
    <div
      data-testid="merge-box-requirements"
      className="border-t border-border-subtle bg-canvas/20"
    >
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-2.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <h3 className="text-xs font-semibold text-text-primary">Merge requirements</h3>
          {shortDigest && (
            <span
              data-testid="evaluated-policy-digest"
              title={`Evaluated policy digest: ${evaluation.evaluated_policy_digest}`}
              className="font-mono text-[11px] text-text-muted"
            >
              {shortDigest}
            </span>
          )}
        </div>

        <div
          role="group"
          aria-label="Requirement checklist grouping"
          className="inline-flex rounded-md border border-border-subtle bg-surface p-0.5 text-[11px]"
        >
          <button
            type="button"
            aria-pressed={viewMode === "by_requirement"}
            onClick={() => setViewMode("by_requirement")}
            className={`cursor-pointer rounded px-2 py-0.5 font-medium transition-colors ${
              viewMode === "by_requirement"
                ? "bg-surface-elevated text-text-primary"
                : "text-text-muted hover:text-text-primary"
            }`}
          >
            By requirement
          </button>
          <button
            type="button"
            aria-pressed={viewMode === "by_ruleset"}
            onClick={() => setViewMode("by_ruleset")}
            className={`cursor-pointer rounded px-2 py-0.5 font-medium transition-colors ${
              viewMode === "by_ruleset"
                ? "bg-surface-elevated text-text-primary"
                : "text-text-muted hover:text-text-primary"
            }`}
          >
            By ruleset
          </button>
        </div>
      </div>

      {failingEvaluateRulesets.length > 0 && (
        <div className="space-y-2 border-b border-border-subtle px-4 py-2.5">
          {failingEvaluateRulesets.map((rs) => (
            <AlertBanner
              key={rs.ruleset_id}
              variant="info"
              data-testid={`evaluate-shadow-banner-${rs.ruleset_id}`}
            >
              Evaluate: this would fail under &lsquo;{rs.name}&rsquo; once it&apos;s active. It
              doesn&apos;t block this merge.
            </AlertBanner>
          ))}
        </div>
      )}

      {viewMode === "by_requirement" ? (
        <div className="divide-y divide-border-subtle">
          {groups.map((group) => (
            <div key={group.key} data-testid={`requirement-group-${group.key}`}>
              <div className="flex flex-wrap items-center justify-between gap-2 bg-surface/60 px-4 py-2">
                <span className="text-[11px] font-semibold uppercase tracking-wide text-text-muted">
                  {group.label}
                </span>
                <Badge
                  variant={
                    group.hasEvaluateOnly ? "info" : group.activeFailed ? "danger" : "success"
                  }
                >
                  {group.hasEvaluateOnly
                    ? "Evaluate"
                    : group.activeFailed
                      ? "Action required"
                      : "Met"}
                </Badge>
              </div>
              <ul className="divide-y divide-border-subtle/70">
                {group.entries.map((entry) => (
                  <RuleEntryRow
                    key={`${entry.ruleset.ruleset_id}:${entry.rule.rule_id}`}
                    entry={entry}
                    showRulesetName
                  />
                ))}
              </ul>
              {group.key === "status_checks" && checkProvenanceRuns.length > 0 && (
                <div
                  data-testid="status-checks-provenance"
                  className="border-t border-border-subtle/60 bg-canvas/30 px-4 py-2"
                >
                  <p className="mb-1 text-[11px] font-medium text-text-muted">
                    Latest commit check provenance
                  </p>
                  <ul className="space-y-1">
                    {checkProvenanceRuns.map((run) => {
                      const badge = statusCheckConclusionBadge(run.conclusion || run.status);
                      return (
                        <li
                          key={run.id}
                          className="flex flex-wrap items-center justify-between gap-2 text-[11px]"
                        >
                          <span className="flex min-w-0 flex-wrap items-center gap-1.5">
                            <span className="truncate font-medium text-text-primary">
                              {run.workflow_name || run.workflow_path}
                            </span>
                            {badge && <Badge variant={badge.variant}>{badge.label}</Badge>}
                          </span>
                          <span className="flex shrink-0 flex-wrap items-center gap-1.5 font-mono text-[10px] text-text-muted">
                            {run.app_id && <span>{run.app_id}</span>}
                            {run.workflow_path && <span>{run.workflow_path}</span>}
                          </span>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              )}
            </div>
          ))}
        </div>
      ) : (
        <div className="divide-y divide-border-subtle" data-testid="requirements-by-ruleset">
          {(evaluation.rulesets ?? [])
            .filter((rs) => rs.enforcement !== "disabled")
            .map((rs) => {
              const provenance = formatScopeProvenance(rs);
              return (
                <div key={rs.ruleset_id} data-testid={`ruleset-group-${rs.ruleset_id}`}>
                  <div className="flex flex-wrap items-center justify-between gap-2 bg-surface/60 px-4 py-2">
                    <div className="flex min-w-0 flex-wrap items-center gap-2">
                      <span className="text-xs font-semibold text-text-primary">{rs.name}</span>
                      <Badge variant="neutral" title={provenance.tooltip}>
                        {provenance.label}
                      </Badge>
                      {rs.category === "push" && (
                        <Badge
                          variant="neutral"
                          data-testid={`ruleset-category-badge-${rs.ruleset_id}`}
                          title="Push content ruleset"
                        >
                          Push
                        </Badge>
                      )}
                    </div>
                    <Badge variant={rs.enforcement === "evaluate" ? "info" : "success"}>
                      {rs.enforcement === "evaluate" ? "Evaluate" : "Active"}
                    </Badge>
                  </div>
                  <ul className="divide-y divide-border-subtle/70">
                    {(rs.rules ?? []).map((rule) => (
                      <RuleEntryRow
                        key={rule.rule_id}
                        entry={{
                          ruleset: rs,
                          rule,
                          category: classifyRuleCategory(rule.rule_type, rs.category),
                          isPushTime: isPushTimeRule(rule.rule_type, rs.category),
                        }}
                        showRulesetName={false}
                      />
                    ))}
                  </ul>
                </div>
              );
            })}
        </div>
      )}
    </div>
  );
}
