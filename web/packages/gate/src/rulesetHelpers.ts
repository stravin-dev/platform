import type {
  BypassActor,
  BypassActorType,
  BypassMode,
  CreateRulesetInput,
  GateRuleType,
  GateRuleset,
  GateRulesetRule,
  RulesetCategory,
  RulesetEnforcement,
  RulesetScopeType,
} from "@stravin/ui";

export const HIGH_RISK_RULE_TYPES: ReadonlySet<GateRuleType> = new Set<GateRuleType>([
  "deletion",
  "non_fast_forward",
  "required_signatures",
]);

export const PUSH_ENFORCED_RULE_TYPES: ReadonlySet<GateRuleType> = new Set<GateRuleType>([
  "creation",
  "update",
  "deletion",
  "non_fast_forward",
  "required_linear_history",
  "required_signatures",
  "required_signoff",
  "commit_message_pattern",
  "commit_author_email_pattern",
  "committer_email_pattern",
  "branch_name_pattern",
  "tag_name_pattern",
  "file_path_restriction",
  "max_file_path_length",
  "file_extension_restriction",
  "max_file_size",
]);

export interface RuleCatalogEntry {
  ruleType: GateRuleType;
  label: string;
  description: string;
  enforcedOnPush: boolean;
  highRisk: boolean;
  defaultParams: Record<string, unknown>;
}

export const BRANCH_RULE_CATALOG: readonly RuleCatalogEntry[] = [
  {
    ruleType: "deletion",
    label: "Block deletion",
    description: "Prevent matching branches from being deleted.",
    enforcedOnPush: true,
    highRisk: true,
    defaultParams: {},
  },
  {
    ruleType: "non_fast_forward",
    label: "Block force pushes",
    description: "Block history rewrites and force pushes on matching branches.",
    enforcedOnPush: true,
    highRisk: true,
    defaultParams: {},
  },
  {
    ruleType: "creation",
    label: "Restrict creations",
    description: "Restrict who can create branches matching target patterns.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: {},
  },
  {
    ruleType: "update",
    label: "Restrict updates",
    description: "Restrict direct pushes outside the Gate merge path.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { update_allows_fetch_and_merge: false },
  },
  {
    ruleType: "pull_request_approvals",
    label: "Pull request approvals",
    description: "Require eligible approvals before merging pull requests.",
    enforcedOnPush: false,
    highRisk: false,
    defaultParams: {
      min_approvals: 1,
      min_role: "write",
      eligible_principal_kinds: ["human"],
      dismiss_stale_reviews_on_push: true,
      require_last_push_approval: false,
      block_on_changes_requested: true,
    },
  },
  {
    ruleType: "code_owners_review",
    label: "Code owners review",
    description: "Require approval from matched target-branch CODEOWNERS groups.",
    enforcedOnPush: false,
    highRisk: false,
    defaultParams: {
      min_approvals_per_owner_group: 1,
      min_role: "write",
      eligible_principal_kinds: ["human"],
      protect_codeowners_file: true,
      fail_on_parse_error: true,
    },
  },
  {
    ruleType: "required_status_checks",
    label: "Required status checks",
    description: "Require trusted status checks (SUCCESS or allowed SKIPPED/NEUTRAL).",
    enforcedOnPush: false,
    highRisk: false,
    defaultParams: {
      require_branch_up_to_date: false,
      checks: [],
    },
  },
  {
    ruleType: "require_conversation_resolution",
    label: "Require conversation resolution",
    description: "Require all non-outdated review threads to be resolved before merge.",
    enforcedOnPush: false,
    highRisk: false,
    defaultParams: {},
  },
  {
    ruleType: "allowed_merge_methods",
    label: "Allowed merge methods",
    description: "Restrict pull request merge methods (intersected across layers).",
    enforcedOnPush: false,
    highRisk: false,
    defaultParams: { methods: ["squash", "rebase", "fast_forward"] },
  },
  {
    ruleType: "merge_queue",
    label: "Merge queue",
    description: "Require pull requests to land through the speculative merge queue.",
    enforcedOnPush: false,
    highRisk: false,
    defaultParams: {
      max_batch_size: 5,
      default_stack_merge_mode: "FULL_STACK_ATOMIC",
      allow_tree_oid_reuse: true,
      timeout_seconds: 1800,
    },
  },
  {
    ruleType: "required_linear_history",
    label: "Require linear history",
    description: "Disallow merge commits; require squash, rebase, or fast-forward.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: {},
  },
  {
    ruleType: "required_signatures",
    label: "Require signed commits",
    description: "Require verified GPG/SSH commit signatures.",
    enforcedOnPush: true,
    highRisk: true,
    defaultParams: {},
  },
  {
    ruleType: "required_signoff",
    label: "Require commit sign-off",
    description: "Require Signed-off-by DCO trailer on new commits.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: {},
  },
  {
    ruleType: "commit_message_pattern",
    label: "Commit message pattern",
    description: "Enforce commit message regex or substring rules.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { pattern: "", operator: "regex", negate: false },
  },
  {
    ruleType: "branch_name_pattern",
    label: "Branch name pattern",
    description: "Enforce branch naming conventions on creation.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { pattern: "", operator: "regex", negate: false },
  },
];

export const TAG_RULE_CATALOG: readonly RuleCatalogEntry[] = [
  {
    ruleType: "creation",
    label: "Restrict tag creation",
    description: "Restrict who can create matching tags.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: {},
  },
  {
    ruleType: "update",
    label: "Block tag updates",
    description: "Prevent moving an existing tag to a different commit.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: {},
  },
  {
    ruleType: "deletion",
    label: "Block tag deletion",
    description: "Prevent deletion of matching release tags.",
    enforcedOnPush: true,
    highRisk: true,
    defaultParams: {},
  },
  {
    ruleType: "non_fast_forward",
    label: "Block force pushes",
    description: "Prevent force-updating matching tags.",
    enforcedOnPush: true,
    highRisk: true,
    defaultParams: {},
  },
  {
    ruleType: "required_signatures",
    label: "Require signed tags",
    description: "Require verified GPG/SSH signatures on matching tags.",
    enforcedOnPush: true,
    highRisk: true,
    defaultParams: {},
  },
  {
    ruleType: "tag_name_pattern",
    label: "Tag name pattern",
    description: "Enforce tag naming conventions (e.g. SemVer ^v[0-9]+\\.[0-9]+\\.[0-9]+$).",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { pattern: "^v[0-9]+\\.[0-9]+\\.[0-9]+$", operator: "regex", negate: false },
  },
];

export const PUSH_RULE_CATALOG: readonly RuleCatalogEntry[] = [
  {
    ruleType: "file_path_restriction",
    label: "Restrict file paths",
    description: "Block adding or modifying restricted file paths (wildmatch).",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { patterns: [], exceptions: [] },
  },
  {
    ruleType: "max_file_path_length",
    label: "Max file path length",
    description: "Block file paths longer than the configured character limit.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { max_path_length: 256 },
  },
  {
    ruleType: "file_extension_restriction",
    label: "Restrict file extensions",
    description: "Block forbidden file extensions (e.g. .pem, .key, .exe).",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { extensions: [".pem", ".key"], exceptions: [] },
  },
  {
    ruleType: "max_file_size",
    label: "Max file size",
    description: "Block blobs exceeding the maximum size in bytes.",
    enforcedOnPush: true,
    highRisk: false,
    defaultParams: { max_file_size_bytes: 10485760 },
  },
];

export function catalogForCategory(category: RulesetCategory): readonly RuleCatalogEntry[] {
  switch (category) {
    case "tag":
      return TAG_RULE_CATALOG;
    case "push":
      return PUSH_RULE_CATALOG;
    default:
      return BRANCH_RULE_CATALOG;
  }
}

export function ruleLabel(ruleType: GateRuleType): string {
  for (const list of [BRANCH_RULE_CATALOG, TAG_RULE_CATALOG, PUSH_RULE_CATALOG]) {
    const found = list.find((item) => item.ruleType === ruleType);
    if (found) return found.label;
  }
  return ruleType.replace(/_/g, " ");
}

/**
 * Normalizes short-form UI ref patterns into canonical Git refs on save (ADR-0007 §1.4).
 * Special selectors (~DEFAULT_BRANCH, ~ALL) are preserved verbatim.
 */
export function normalizeRefPatternForSave(category: RulesetCategory, raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  if (trimmed === "~DEFAULT_BRANCH" || trimmed === "~ALL") {
    return trimmed;
  }
  if (trimmed.startsWith("refs/")) {
    return trimmed;
  }
  if (category === "tag") {
    return `refs/tags/${trimmed.replace(/^\/+/, "")}`;
  }
  return `refs/heads/${trimmed.replace(/^\/+/, "")}`;
}

/**
 * Displays canonical ref patterns in short form for the UI while preserving special selectors.
 */
export function formatRefPatternShort(category: RulesetCategory, raw: string): string {
  const trimmed = raw.trim();
  if (trimmed === "~DEFAULT_BRANCH" || trimmed === "~ALL") {
    return trimmed;
  }
  if (category === "tag") {
    return trimmed.replace(/^refs\/tags\//, "");
  }
  return trimmed.replace(/^refs\/heads\//, "");
}

export function formatScopeProvenance(
  scopeType: RulesetScopeType,
  scopeId: string,
  scopePath?: string,
  scopeDepth?: number,
): string {
  if (scopeType === "repo") {
    return "Repository";
  }
  const label = scopePath || scopeId;
  const segments = label.split("/").filter(Boolean);
  const isRoot = scopeDepth === 0 || (scopeDepth === undefined && segments.length <= 1);
  if (segments.length > 2) {
    const tail = segments.slice(-2).join("/");
    return `Inherited · Parent org (${tail} +${segments.length - 2} more)`;
  }
  return isRoot ? `Inherited · Root org (${label})` : `Inherited · Parent org (${label})`;
}

export function hasPushEnforcedRules(ruleset: GateRuleset): boolean {
  if (ruleset.target_category === "push" || ruleset.target_category === "tag") {
    return true;
  }
  return ruleset.rules.some((r) => PUSH_ENFORCED_RULE_TYPES.has(r.rule_type));
}

export function enforcementBadgeVariant(
  enforcement: RulesetEnforcement,
): "success" | "info" | "neutral" {
  if (enforcement === "active") return "success";
  if (enforcement === "evaluate") return "info";
  return "neutral";
}

export function enforcementLabel(enforcement: RulesetEnforcement): string {
  if (enforcement === "active") return "Active";
  if (enforcement === "evaluate") return "Evaluate";
  return "Disabled";
}

export function allowedBypassActorTypes(scopeType: RulesetScopeType): BypassActorType[] {
  if (scopeType === "org") {
    // ADR-0007 §3.1: repo_role is rejected on org rulesets (422 INVALID_ACTOR_SCOPE).
    return ["org_role", "team", "app", "user"];
  }
  return ["org_role", "repo_role", "team", "app", "user"];
}

export function allowedBypassModesForActor(actorType: BypassActorType): BypassMode[] {
  if (actorType === "app") {
    return ["always", "pull_request_only", "exempt"];
  }
  return ["always", "pull_request_only"];
}

export function validateBypassActorDraft(
  scopeType: RulesetScopeType,
  actor: BypassActor,
): string | null {
  if (scopeType === "org" && actor.actor_type === "repo_role") {
    return "Repo role actors are only allowed on repository rulesets.";
  }
  if (!actor.actor_ref.trim()) {
    return "Actor reference is required.";
  }
  if (actor.bypass_mode === "exempt") {
    if (actor.actor_type !== "app") {
      return "Exempt mode is only allowed for app actors.";
    }
    if (!actor.exempt_reason?.trim()) {
      return "Exempt reason is required for app exemptions.";
    }
  }
  return null;
}

export function summarizeRuleBypass(rule: GateRulesetRule): string {
  const policy = rule.bypass_policy ?? "inherit";
  if (policy === "none") return "No bypass";
  if (policy === "override") {
    const actors = rule.bypass_actors ?? [];
    const first = actors[0];
    if (!first) return "Custom: none";
    const modeLabel =
      first.bypass_mode === "pull_request_only"
        ? "PR only"
        : first.bypass_mode === "exempt"
          ? "Exempt"
          : "Always";
    const suffix = actors.length > 1 ? ` +${actors.length - 1}` : "";
    return `Custom: ${first.actor_ref} · ${modeLabel}${suffix}`;
  }
  return "Inherits default";
}

export interface RulesetPreset {
  id: "protect-default-branch" | "protect-release-tags" | "push-content-guardrails";
  label: string;
  description: string;
  category: RulesetCategory;
  draft: Partial<CreateRulesetInput>;
}

export const RULESET_PRESETS: readonly RulesetPreset[] = [
  {
    id: "protect-default-branch",
    label: "Protect default branch",
    description: "Block deletion & force pushes, require PR approvals, CODEOWNERS, and status checks.",
    category: "branch",
    draft: {
      name: "Protect default branch",
      target_category: "branch",
      enforcement: "active",
      ref_selector: { include: ["~DEFAULT_BRANCH"], exclude: [] },
      rules: [
        { rule_type: "deletion", params: {}, bypass_policy: "none", bypass_actors: [] },
        { rule_type: "non_fast_forward", params: {}, bypass_policy: "none", bypass_actors: [] },
        {
          rule_type: "pull_request_approvals",
          params: {
            min_approvals: 1,
            min_role: "write",
            eligible_principal_kinds: ["human"],
            dismiss_stale_reviews_on_push: true,
            require_last_push_approval: false,
            block_on_changes_requested: true,
          },
          bypass_policy: "inherit",
          bypass_actors: [],
        },
        {
          rule_type: "code_owners_review",
          params: {
            min_approvals_per_owner_group: 1,
            min_role: "write",
            eligible_principal_kinds: ["human"],
            protect_codeowners_file: true,
            fail_on_parse_error: true,
          },
          bypass_policy: "inherit",
          bypass_actors: [],
        },
        {
          rule_type: "required_status_checks",
          params: { require_branch_up_to_date: false, checks: [] },
          bypass_policy: "inherit",
          bypass_actors: [],
        },
      ],
    },
  },
  {
    id: "protect-release-tags",
    label: "Protect release tags (v*)",
    description: "Make v* release tags immutable against deletion, updates, and force pushes.",
    category: "tag",
    draft: {
      name: "Protect release tags",
      target_category: "tag",
      enforcement: "active",
      ref_selector: { include: ["v*"], exclude: [] },
      rules: [
        { rule_type: "deletion", params: {}, bypass_policy: "none", bypass_actors: [] },
        { rule_type: "non_fast_forward", params: {}, bypass_policy: "none", bypass_actors: [] },
        { rule_type: "update", params: {}, bypass_policy: "inherit", bypass_actors: [] },
      ],
    },
  },
  {
    id: "push-content-guardrails",
    label: "Push content guardrails",
    description: "Guard all refs against forbidden extensions and oversized blobs on push.",
    category: "push",
    draft: {
      name: "Push content guardrails",
      target_category: "push",
      enforcement: "active",
      rules: [
        {
          rule_type: "file_extension_restriction",
          params: { extensions: [".pem", ".key"], exceptions: [] },
          bypass_policy: "inherit",
          bypass_actors: [],
        },
        {
          rule_type: "max_file_size",
          params: { max_file_size_bytes: 10485760 },
          bypass_policy: "inherit",
          bypass_actors: [],
        },
      ],
    },
  },
];

function wildmatchToRegExp(pattern: string): RegExp {
  let out = "^";
  for (let i = 0; i < pattern.length; i += 1) {
    const ch = pattern[i]!;
    if (ch === "*") {
      if (pattern[i + 1] === "*") {
        out += ".*";
        i += 1;
      } else {
        out += "[^/]*";
      }
    } else if (ch === "?") {
      out += "[^/]";
    } else if (/[.+^${}()|[\]\\]/.test(ch)) {
      out += `\\${ch}`;
    } else {
      out += ch;
    }
  }
  out += "$";
  return new RegExp(out);
}

function refMatchesPattern(
  shortRef: string,
  pattern: string,
  defaultBranch: string,
  category: RulesetCategory,
): boolean {
  const shortPat = formatRefPatternShort(category, pattern);
  if (!shortPat) return false;
  if (shortPat === "~ALL") return true;
  if (shortPat === "~DEFAULT_BRANCH") {
    return category === "branch" && shortRef === formatRefPatternShort("branch", defaultBranch);
  }
  return wildmatchToRegExp(shortPat).test(shortRef);
}

/**
 * Computes which known refs match the include/exclude selector patterns for live UI preview.
 */
export function matchRefPatterns(
  knownRefs: readonly string[],
  includePatterns: readonly string[],
  excludePatterns: readonly string[],
  defaultBranch: string,
  category: RulesetCategory,
): string[] {
  if (category === "push" || includePatterns.length === 0) return [];
  const normalizedRefs = knownRefs
    .filter((ref) => {
      if (category === "tag") {
        return ref.startsWith("refs/tags/") || !ref.startsWith("refs/heads/");
      }
      return ref.startsWith("refs/heads/") || !ref.startsWith("refs/tags/");
    })
    .map((ref) => formatRefPatternShort(category, ref))
    .filter(Boolean);

  const uniqueRefs = Array.from(new Set(normalizedRefs));
  return uniqueRefs.filter((ref) => {
    const included = includePatterns.some((pat) =>
      refMatchesPattern(ref, pat, defaultBranch, category),
    );
    if (!included) return false;
    const excluded = excludePatterns.some((pat) =>
      refMatchesPattern(ref, pat, defaultBranch, category),
    );
    return !excluded;
  });
}
