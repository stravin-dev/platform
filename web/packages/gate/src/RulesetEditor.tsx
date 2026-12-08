import { useMemo, useState, type FormEvent } from "react";
import {
  AlertBanner,
  ApiError,
  Badge,
  Button,
  ModalDialog,
  Panel,
  SelectMenu,
  type BypassActor,
  type BypassPolicy,
  type CreateRulesetInput,
  type GateRuleType,
  type GateRuleset,
  type GateRulesetRule,
  type RepoSelector,
  type RulesetCategory,
  type RulesetEnforcement,
  type RulesetScopeType,
  type RulesetWarning,
  type SelectMenuOption,
  type ShadowImpactResult,
  type StravinApiClient,
} from "@stravin/ui";
import { ApplyToAllRulesModal, RulesetBypassEditor } from "./RulesetBypassEditor";
import {
  catalogForCategory,
  formatRefPatternShort,
  matchRefPatterns,
  normalizeRefPatternForSave,
  summarizeRuleBypass,
  type RuleCatalogEntry,
} from "./rulesetHelpers";

const BYPASS_POLICY_OPTIONS: readonly SelectMenuOption<BypassPolicy>[] = [
  { value: "inherit", label: "Inherits default" },
  { value: "override", label: "Custom override" },
  { value: "none", label: "No bypass" },
];

const MIN_ROLE_OPTIONS: readonly SelectMenuOption<string>[] = [
  { value: "write", label: "Write+" },
  { value: "maintainer", label: "Maintainer+" },
  { value: "admin", label: "Admin+" },
  { value: "owner", label: "Owner" },
];

const MERGE_METHODS = ["merge", "squash", "rebase", "fast_forward"] as const;

const REF_LIFECYCLE_TYPES: readonly GateRuleType[] = [
  "deletion",
  "non_fast_forward",
  "creation",
  "update",
];

const PR_SUB_RULE_TYPES: readonly GateRuleType[] = [
  "code_owners_review",
  "require_conversation_resolution",
  "allowed_merge_methods",
  "merge_queue",
];

const STATUS_HISTORY_TYPES: readonly GateRuleType[] = [
  "required_status_checks",
  "required_linear_history",
  "required_signatures",
  "required_signoff",
];

const NAMING_PUSH_TYPES: readonly GateRuleType[] = [
  "commit_message_pattern",
  "branch_name_pattern",
  "tag_name_pattern",
  "file_path_restriction",
  "max_file_path_length",
  "file_extension_restriction",
  "max_file_size",
];

const CATEGORY_LABELS: Record<RulesetCategory, string> = {
  branch: "Branch",
  tag: "Tag",
  push: "Push",
};

export interface RulesetEditorProps {
  api: StravinApiClient;
  scopeType: RulesetScopeType;
  scopeId: string;
  scopePath?: string;
  initialRuleset?: GateRuleset | null;
  initialDraft?: Partial<CreateRulesetInput> | null;
  category: RulesetCategory;
  defaultBranch?: string;
  knownRefs?: string[];
  readOnly?: boolean;
  ruleInsightsHref?: string;
  onSaved: (ruleset: GateRuleset, warnings?: RulesetWarning[]) => void;
  onDeleted?: (rulesetId: string) => void;
  onCancel: () => void;
}

function splitLinesOrCommas(raw: string): string[] {
  return raw
    .split(/[,\n]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

interface RuleRowProps {
  entry: RuleCatalogEntry;
  activeRule?: GateRulesetRule;
  readOnly: boolean;
  scopeType: RulesetScopeType;
  onToggle: (entry: RuleCatalogEntry) => void;
  onUpdateRule: (ruleType: GateRuleType, patch: Partial<GateRulesetRule>) => void;
  onUpdateParams: (ruleType: GateRuleType, patch: Record<string, unknown>) => void;
}

function RuleParamsEditor({
  entry,
  activeRule,
  readOnly,
  onUpdateParams,
}: Pick<RuleRowProps, "entry" | "activeRule" | "readOnly" | "onUpdateParams">) {
  if (!activeRule) return null;

  if (entry.ruleType === "pull_request_approvals") {
    return (
      <div className="grid grid-cols-1 gap-2 rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs sm:grid-cols-3">
        <div>
          <label htmlFor="pr-min-approvals" className="mb-1 block text-text-secondary">
            Required approvals
          </label>
          <input
            id="pr-min-approvals"
            type="number"
            min={0}
            max={20}
            disabled={readOnly}
            value={Number(activeRule.params.min_approvals ?? 1)}
            onChange={(e) =>
              onUpdateParams(entry.ruleType, {
                min_approvals: Math.max(0, Number(e.target.value) || 0),
              })
            }
            className="w-full rounded border border-border-subtle bg-surface-primary px-2 py-1"
          />
        </div>
        <div>
          <label className="mb-1 block text-text-secondary">Min role</label>
          <SelectMenu
            ariaLabel="Minimum approver role"
            value={String(activeRule.params.min_role ?? "write")}
            options={MIN_ROLE_OPTIONS}
            onChange={(v) => onUpdateParams(entry.ruleType, { min_role: v })}
          />
        </div>
        <div className="flex flex-col justify-center gap-1.5">
          <label className="inline-flex items-center gap-1.5">
            <input
              type="checkbox"
              disabled={readOnly}
              checked={Boolean(activeRule.params.dismiss_stale_reviews_on_push)}
              onChange={(e) =>
                onUpdateParams(entry.ruleType, {
                  dismiss_stale_reviews_on_push: e.target.checked,
                })
              }
            />
            Dismiss stale reviews on push
          </label>
          <label className="inline-flex items-center gap-1.5">
            <input
              type="checkbox"
              disabled={readOnly}
              checked={Boolean(activeRule.params.require_last_push_approval)}
              onChange={(e) =>
                onUpdateParams(entry.ruleType, {
                  require_last_push_approval: e.target.checked,
                })
              }
            />
            Require last-push approval
          </label>
          <label className="inline-flex items-center gap-1.5">
            <input
              type="checkbox"
              disabled={readOnly}
              checked={Boolean(activeRule.params.distinct_from_codeowners)}
              onChange={(e) =>
                onUpdateParams(entry.ruleType, {
                  distinct_from_codeowners: e.target.checked,
                })
              }
            />
            Distinct from CODEOWNERS
          </label>
        </div>
      </div>
    );
  }

  if (entry.ruleType === "code_owners_review") {
    return (
      <div className="grid grid-cols-1 gap-2 rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs sm:grid-cols-2">
        <div>
          <label className="mb-1 block text-text-secondary">Min approvals per owner group</label>
          <input
            type="number"
            min={1}
            max={10}
            disabled={readOnly}
            value={Number(activeRule.params.min_approvals_per_owner_group ?? 1)}
            onChange={(e) =>
              onUpdateParams(entry.ruleType, {
                min_approvals_per_owner_group: Math.max(1, Number(e.target.value) || 1),
              })
            }
            className="w-full rounded border border-border-subtle bg-surface-primary px-2 py-1"
          />
        </div>
        <div>
          <label className="mb-1 block text-text-secondary">Min role</label>
          <SelectMenu
            ariaLabel="Minimum CODEOWNERS role"
            value={String(activeRule.params.min_role ?? "write")}
            options={MIN_ROLE_OPTIONS}
            onChange={(v) => onUpdateParams(entry.ruleType, { min_role: v })}
          />
        </div>
      </div>
    );
  }

  if (entry.ruleType === "allowed_merge_methods") {
    const current = Array.isArray(activeRule.params.methods)
      ? (activeRule.params.methods as string[])
      : [];
    return (
      <div className="flex flex-wrap gap-3 rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        {MERGE_METHODS.map((method) => {
          const checked = current.includes(method);
          return (
            <label key={method} className="inline-flex items-center gap-1.5">
              <input
                type="checkbox"
                disabled={readOnly}
                checked={checked}
                onChange={(e) => {
                  const next = e.target.checked
                    ? [...current, method]
                    : current.filter((m) => m !== method);
                  onUpdateParams(entry.ruleType, { methods: next });
                }}
              />
              <span className="font-mono">{method}</span>
            </label>
          );
        })}
      </div>
    );
  }

  if (entry.ruleType === "required_status_checks") {
    return (
      <div className="space-y-2 rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        <label className="inline-flex items-center gap-1.5">
          <input
            type="checkbox"
            disabled={readOnly}
            checked={Boolean(activeRule.params.require_branch_up_to_date)}
            onChange={(e) =>
              onUpdateParams(entry.ruleType, {
                require_branch_up_to_date: e.target.checked,
              })
            }
          />
          Require branch to be up to date before merging
        </label>
        <div>
          <label className="mb-1 block text-text-secondary">
            Required check names (comma-separated)
          </label>
          <input
            type="text"
            disabled={readOnly}
            value={
              Array.isArray(activeRule.params.checks)
                ? (activeRule.params.checks as Array<{ check_name: string }>)
                    .map((c) => c.check_name)
                    .join(", ")
                : ""
            }
            onChange={(e) => {
              const checks = splitLinesOrCommas(e.target.value).map((checkName) => ({
                check_name: checkName,
                allow_skipped: true,
                allow_neutral: true,
              }));
              onUpdateParams(entry.ruleType, { checks });
            }}
            placeholder="ci/build, security-scan"
            className="w-full rounded border border-border-subtle bg-surface-primary px-2 py-1 font-mono"
          />
        </div>
      </div>
    );
  }

  if (
    entry.ruleType === "commit_message_pattern" ||
    entry.ruleType === "branch_name_pattern" ||
    entry.ruleType === "tag_name_pattern"
  ) {
    return (
      <div className="rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        <label className="mb-1 block text-text-secondary">Regex pattern</label>
        <input
          type="text"
          disabled={readOnly}
          value={String(activeRule.params.pattern ?? "")}
          onChange={(e) => onUpdateParams(entry.ruleType, { pattern: e.target.value })}
          placeholder="^v[0-9]+\\.[0-9]+\\.[0-9]+$"
          className="w-full rounded border border-border-subtle bg-surface-primary px-2 py-1 font-mono"
        />
      </div>
    );
  }

  if (entry.ruleType === "file_path_restriction") {
    return (
      <div className="rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        <label className="mb-1 block text-text-secondary">
          Restricted path patterns (comma-separated)
        </label>
        <input
          type="text"
          disabled={readOnly}
          value={
            Array.isArray(activeRule.params.patterns)
              ? (activeRule.params.patterns as string[]).join(", ")
              : ""
          }
          onChange={(e) =>
            onUpdateParams(entry.ruleType, { patterns: splitLinesOrCommas(e.target.value) })
          }
          placeholder="secrets/**, .env*"
          className="w-full rounded border border-border-subtle bg-surface-primary px-2 py-1 font-mono"
        />
      </div>
    );
  }

  if (entry.ruleType === "file_extension_restriction") {
    return (
      <div className="rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        <label className="mb-1 block text-text-secondary">
          Restricted extensions (comma-separated)
        </label>
        <input
          type="text"
          disabled={readOnly}
          value={
            Array.isArray(activeRule.params.extensions)
              ? (activeRule.params.extensions as string[]).join(", ")
              : ""
          }
          onChange={(e) =>
            onUpdateParams(entry.ruleType, { extensions: splitLinesOrCommas(e.target.value) })
          }
          placeholder=".pem, .key, .exe"
          className="w-full rounded border border-border-subtle bg-surface-primary px-2 py-1 font-mono"
        />
      </div>
    );
  }

  if (entry.ruleType === "max_file_path_length") {
    return (
      <div className="rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        <label className="mb-1 block text-text-secondary">Maximum path length (chars)</label>
        <input
          type="number"
          min={1}
          disabled={readOnly}
          value={Number(activeRule.params.max_path_length ?? 256)}
          onChange={(e) =>
            onUpdateParams(entry.ruleType, {
              max_path_length: Math.max(1, Number(e.target.value) || 256),
            })
          }
          className="w-40 rounded border border-border-subtle bg-surface-primary px-2 py-1"
        />
      </div>
    );
  }

  if (entry.ruleType === "max_file_size") {
    return (
      <div className="rounded-md border border-border-subtle bg-surface-elevated/30 p-3 text-xs">
        <label className="mb-1 block text-text-secondary">Maximum file size (bytes)</label>
        <input
          type="number"
          min={1}
          disabled={readOnly}
          value={Number(activeRule.params.max_file_size_bytes ?? 10485760)}
          onChange={(e) =>
            onUpdateParams(entry.ruleType, {
              max_file_size_bytes: Math.max(1, Number(e.target.value) || 10485760),
            })
          }
          className="w-48 rounded border border-border-subtle bg-surface-primary px-2 py-1"
        />
      </div>
    );
  }

  return null;
}

function RuleRow({
  entry,
  activeRule,
  readOnly,
  scopeType,
  onToggle,
  onUpdateRule,
  onUpdateParams,
}: RuleRowProps) {
  const enabled = Boolean(activeRule);
  return (
    <div
      className="space-y-2.5 py-2.5 first:pt-0 last:pb-0"
      data-testid={`rule-row-${entry.ruleType}`}
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <label className="flex items-start gap-2.5 text-sm">
          <input
            type="checkbox"
            checked={enabled}
            disabled={readOnly}
            onChange={() => onToggle(entry)}
            className="mt-1"
            aria-label={entry.label}
          />
          <div>
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-text-primary">{entry.label}</span>
              {entry.enforcedOnPush ? (
                <Badge
                  variant="gate"
                  title="Stravin Core checks this rule on every push, merge, and web edit."
                >
                  Enforced on push
                </Badge>
              ) : null}
              {entry.highRisk ? <Badge variant="danger">High risk</Badge> : null}
            </div>
            <p className="text-xs text-text-muted">{entry.description}</p>
          </div>
        </label>

        {enabled && activeRule ? (
          <div className="flex items-center gap-2">
            <Badge variant="neutral">{summarizeRuleBypass(activeRule)}</Badge>
            {!readOnly ? (
              <div className="w-40">
                <SelectMenu
                  ariaLabel={`Bypass policy for ${entry.label}`}
                  value={activeRule.bypass_policy ?? "inherit"}
                  options={BYPASS_POLICY_OPTIONS}
                  onChange={(bp) =>
                    onUpdateRule(entry.ruleType, {
                      bypass_policy: bp,
                      bypass_actors: bp === "override" ? (activeRule.bypass_actors ?? []) : [],
                    })
                  }
                />
              </div>
            ) : null}
          </div>
        ) : null}
      </div>

      {enabled && activeRule ? (
        <div className="ml-6 space-y-2.5">
          <RuleParamsEditor
            entry={entry}
            activeRule={activeRule}
            readOnly={readOnly}
            onUpdateParams={onUpdateParams}
          />

          {activeRule.bypass_policy === "override" ? (
            <div className="rounded-md border border-border-subtle bg-surface-primary/60 p-3">
              <div className="mb-2 text-xs font-medium text-text-secondary">
                Custom bypass actors for {entry.label} (replaces ruleset default)
              </div>
              <RulesetBypassEditor
                scopeType={scopeType}
                actors={activeRule.bypass_actors ?? []}
                disabled={readOnly}
                onChange={(actors) => onUpdateRule(entry.ruleType, { bypass_actors: actors })}
                testIdPrefix={`rule-bypass-${entry.ruleType}`}
              />
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

export function RulesetEditor({
  api,
  scopeType,
  scopeId,
  scopePath,
  initialRuleset,
  initialDraft,
  category,
  defaultBranch = "main",
  knownRefs = [],
  readOnly = false,
  ruleInsightsHref,
  onSaved,
  onDeleted,
  onCancel,
}: RulesetEditorProps) {
  const isEditing = Boolean(initialRuleset);
  const seed = initialRuleset ?? initialDraft;
  const catalog = catalogForCategory(category);

  const [name, setName] = useState(seed?.name ?? "");
  const [enforcement, setEnforcement] = useState<RulesetEnforcement>(
    seed?.enforcement ?? "active",
  );
  const [includeRefs, setIncludeRefs] = useState<string[]>(() => {
    if (category === "push") return [];
    const existing = seed?.ref_selector?.include ?? [];
    if (existing.length > 0) {
      return existing.map((p) => formatRefPatternShort(category, p));
    }
    return category === "tag" ? ["v*"] : ["~DEFAULT_BRANCH"];
  });
  const [excludeRefs, setExcludeRefs] = useState<string[]>(() =>
    (seed?.ref_selector?.exclude ?? []).map((p) => formatRefPatternShort(category, p)),
  );
  const [newIncludeRef, setNewIncludeRef] = useState("");
  const [newExcludeRef, setNewExcludeRef] = useState("");

  // Org repository targeting
  const [repoMatchAll, setRepoMatchAll] = useState<boolean>(
    seed?.repo_selector?.match_all ?? true,
  );
  const [repoIncludePaths, setRepoIncludePaths] = useState<string>(
    (seed?.repo_selector?.include_paths ?? []).join(", "),
  );
  const [repoExcludePaths, setRepoExcludePaths] = useState<string>(
    (seed?.repo_selector?.exclude_paths ?? []).join(", "),
  );
  const [repoExplicitIds, setRepoExplicitIds] = useState<string>(
    (seed?.repo_selector?.repo_ids ?? []).join(", "),
  );
  const [repoPropertiesRaw, setRepoPropertiesRaw] = useState<string>(() =>
    (seed?.repo_selector?.properties ?? [])
      .map((p) => `${p.name}=${p.values.join("|")}`)
      .join(", "),
  );

  // Bypass list & per-rule state
  const [defaultBypassActors, setDefaultBypassActors] = useState<BypassActor[]>(
    seed?.default_bypass_actors ?? [],
  );
  const [requireBypassReason, setRequireBypassReason] = useState<boolean>(
    seed?.require_bypass_reason ?? true,
  );
  const [rulesByType, setRulesByType] = useState<Record<string, GateRulesetRule>>(() => {
    const map: Record<string, GateRulesetRule> = {};
    for (const r of seed?.rules ?? []) {
      map[r.rule_type] = {
        ...r,
        bypass_policy: r.bypass_policy ?? "inherit",
        bypass_actors: r.bypass_actors ?? [],
      };
    }
    return map;
  });

  const [applyAllOpen, setApplyAllOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [conflict412, setConflict412] = useState(false);

  // Evaluate -> Active shadow impact preview modal
  const [impactModalOpen, setImpactModalOpen] = useState(false);
  const [impactLoading, setImpactLoading] = useState(false);
  const [impactResult, setImpactResult] = useState<ShadowImpactResult | null>(null);
  const [impactError, setImpactError] = useState<string | null>(null);

  const enabledRules = catalog
    .map((c) => rulesByType[c.ruleType])
    .filter((r): r is GateRulesetRule => Boolean(r));

  const matchedKnownRefs = useMemo(
    () => matchRefPatterns(knownRefs, includeRefs, excludeRefs, defaultBranch, category),
    [knownRefs, includeRefs, excludeRefs, defaultBranch, category],
  );

  const bypassOverrideSummary = useMemo(() => {
    let inheritCount = 0;
    let overrideCount = 0;
    let noneCount = 0;
    for (const rule of enabledRules) {
      const policy = rule.bypass_policy ?? "inherit";
      if (policy === "override") overrideCount += 1;
      else if (policy === "none") noneCount += 1;
      else inheritCount += 1;
    }
    return { inheritCount, overrideCount, noneCount };
  }, [enabledRules]);

  const refLifecycleEntries = catalog.filter((c) => REF_LIFECYCLE_TYPES.includes(c.ruleType));
  const prMasterEntry = catalog.find((c) => c.ruleType === "pull_request_approvals");
  const prSubEntries = catalog.filter((c) => PR_SUB_RULE_TYPES.includes(c.ruleType));
  const statusHistoryEntries = catalog.filter((c) => STATUS_HISTORY_TYPES.includes(c.ruleType));
  const namingPushEntries = catalog.filter((c) => NAMING_PUSH_TYPES.includes(c.ruleType));

  const prSectionExpanded =
    Boolean(rulesByType.pull_request_approvals) ||
    prSubEntries.some((entry) => Boolean(rulesByType[entry.ruleType]));
  const hasEnabledNamingPushRules = namingPushEntries.some((entry) =>
    Boolean(rulesByType[entry.ruleType]),
  );

  const toggleRule = (entry: RuleCatalogEntry) => {
    if (readOnly) return;
    setRulesByType((prev) => {
      const next = { ...prev };
      if (next[entry.ruleType]) {
        delete next[entry.ruleType];
      } else {
        next[entry.ruleType] = {
          rule_type: entry.ruleType,
          params: { ...entry.defaultParams },
          bypass_policy: entry.highRisk ? "none" : "inherit",
          bypass_actors: [],
        };
      }
      return next;
    });
  };

  const updateRule = (ruleType: GateRuleType, patch: Partial<GateRulesetRule>) => {
    if (readOnly) return;
    setRulesByType((prev) => {
      const current = prev[ruleType];
      if (!current) return prev;
      return {
        ...prev,
        [ruleType]: { ...current, ...patch },
      };
    });
  };

  const updateRuleParams = (ruleType: GateRuleType, patch: Record<string, unknown>) => {
    if (readOnly) return;
    setRulesByType((prev) => {
      const current = prev[ruleType];
      if (!current) return prev;
      return {
        ...prev,
        [ruleType]: {
          ...current,
          params: { ...current.params, ...patch },
        },
      };
    });
  };

  const handleApplyToAllRules = (keepPinnedRuleTypes: Set<string>) => {
    setRulesByType((prev) => {
      const next: Record<string, GateRulesetRule> = {};
      for (const [k, r] of Object.entries(prev)) {
        if (keepPinnedRuleTypes.has(r.rule_type)) {
          next[k] = r;
        } else {
          next[k] = { ...r, bypass_policy: "inherit" };
        }
      }
      return next;
    });
  };

  const handleEnforcementSelect = async (nextEnforcement: RulesetEnforcement) => {
    if (readOnly) return;
    if (
      initialRuleset &&
      initialRuleset.enforcement === "evaluate" &&
      nextEnforcement === "active"
    ) {
      setImpactModalOpen(true);
      setImpactLoading(true);
      setImpactError(null);
      try {
        const res = await api.getRulesetShadowImpact(scopeType, scopeId, initialRuleset.id, 50);
        setImpactResult(res);
      } catch (err) {
        setImpactError(
          err instanceof Error ? err.message : "Failed to load evaluate impact preview.",
        );
      } finally {
        setImpactLoading(false);
      }
      return;
    }
    setEnforcement(nextEnforcement);
  };

  const buildRepoSelector = (): RepoSelector | undefined => {
    if (scopeType !== "org") return undefined;
    if (repoMatchAll) {
      return {
        match_all: true,
        exclude_paths: splitLinesOrCommas(repoExcludePaths),
      };
    }
    const properties = splitLinesOrCommas(repoPropertiesRaw)
      .map((item) => {
        const [k, v] = item.split("=");
        if (!k?.trim() || !v?.trim()) return null;
        return {
          name: k.trim(),
          values: v
            .split("|")
            .map((x) => x.trim())
            .filter(Boolean),
        };
      })
      .filter((p): p is { name: string; values: string[] } => Boolean(p));

    return {
      match_all: false,
      repo_ids: splitLinesOrCommas(repoExplicitIds),
      include_paths: splitLinesOrCommas(repoIncludePaths),
      exclude_paths: splitLinesOrCommas(repoExcludePaths),
      properties,
    };
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (readOnly) return;
    setError(null);
    setConflict412(false);

    if (!name.trim()) {
      setError("Ruleset name is required.");
      return;
    }
    if (enabledRules.length === 0) {
      setError("Enable at least one rule before saving.");
      return;
    }

    const normalizedInclude =
      category === "push"
        ? []
        : includeRefs
            .map((p) => normalizeRefPatternForSave(category, p))
            .filter(Boolean);
    const normalizedExclude =
      category === "push"
        ? []
        : excludeRefs
            .map((p) => normalizeRefPatternForSave(category, p))
            .filter(Boolean);

    if (category !== "push" && normalizedInclude.length === 0) {
      setError("Add at least one target ref pattern.");
      return;
    }

    setSaving(true);
    try {
      const payload: CreateRulesetInput = {
        name: name.trim(),
        target_category: category,
        enforcement,
        scope_path: scopePath,
        repo_selector: buildRepoSelector(),
        ref_selector:
          category === "push"
            ? undefined
            : { include: normalizedInclude, exclude: normalizedExclude },
        default_bypass_actors: defaultBypassActors,
        require_bypass_reason: requireBypassReason,
        rules: enabledRules,
      };
      const res = initialRuleset
        ? await api.updateRuleset(
            scopeType,
            scopeId,
            initialRuleset.id,
            initialRuleset.policy_version,
            payload,
          )
        : await api.createRuleset(scopeType, scopeId, payload);
      onSaved(res.ruleset, res.warnings);
    } catch (err) {
      if (err instanceof ApiError && err.status === 412) {
        setConflict412(true);
      } else {
        setError(err instanceof Error ? err.message : "Failed to save ruleset.");
      }
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (readOnly || !initialRuleset || !onDeleted) return;
    setDeleting(true);
    setError(null);
    try {
      await api.deleteRuleset(scopeType, scopeId, initialRuleset.id, initialRuleset.policy_version);
      onDeleted(initialRuleset.id);
    } catch (err) {
      if (err instanceof ApiError && err.status === 412) {
        setConflict412(true);
      } else {
        setError(err instanceof Error ? err.message : "Failed to delete ruleset.");
      }
    } finally {
      setDeleting(false);
    }
  };

  const addRefChip = (target: "include" | "exclude") => {
    const raw = (target === "include" ? newIncludeRef : newExcludeRef).trim();
    if (!raw) return;
    const shortVal = formatRefPatternShort(category, raw);
    if (target === "include") {
      if (!includeRefs.includes(shortVal)) setIncludeRefs([...includeRefs, shortVal]);
      setNewIncludeRef("");
    } else {
      if (!excludeRefs.includes(shortVal)) setExcludeRefs([...excludeRefs, shortVal]);
      setNewExcludeRef("");
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-4" data-testid="ruleset-editor">
      {readOnly ? (
        <AlertBanner variant="info" data-testid="inherited-readonly-banner">
          Managed by <strong>{initialRuleset?.scope_path || initialRuleset?.scope_id}</strong>{" "}
          admins. Inherited rulesets cannot be weakened or edited from this scope.
        </AlertBanner>
      ) : null}

      {conflict412 ? (
        <AlertBanner variant="warning" data-testid="ruleset-412-banner">
          Someone else changed this ruleset. Review their changes and save again.
        </AlertBanner>
      ) : null}

      {error ? <AlertBanner variant="error">{error}</AlertBanner> : null}

      {/* Card 1: Name & Enforcement */}
      <div data-testid="ruleset-card-name-enforcement">
        <Panel
          title={isEditing ? `Edit ${category} ruleset` : `New ${category} ruleset`}
          description="Every ruleset change is recorded in the immutable configuration audit log."
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="neutral" data-testid="ruleset-category-badge">
                {CATEGORY_LABELS[category]}
              </Badge>
              {initialRuleset ? (
                <Badge variant="neutral">policy_version {initialRuleset.policy_version}</Badge>
              ) : null}
              <Button type="button" size="sm" variant="ghost" onClick={onCancel}>
                Back to list
              </Button>
            </div>
          }
        >
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div>
              <label
                htmlFor="ruleset-name-input"
                className="mb-1 block text-xs font-medium text-text-secondary"
              >
                Ruleset name
              </label>
              <input
                id="ruleset-name-input"
                type="text"
                value={name}
                disabled={readOnly}
                onChange={(e) => setName(e.target.value)}
                placeholder={
                  category === "push"
                    ? "Org Push Content Guard"
                    : category === "tag"
                      ? "Release Tag Protection"
                      : "Main Branch Protection"
                }
                className="w-full rounded-md border border-border-subtle bg-surface-primary px-3 py-1.5 text-sm text-text-primary focus:border-accent-core focus:outline-none disabled:opacity-60"
              />
            </div>

            <div>
              <span className="mb-1 block text-xs font-medium text-text-secondary">
                Enforcement status
              </span>
              <div
                className="inline-flex rounded-md border border-border-subtle bg-surface-primary p-0.5"
                role="group"
                aria-label="Enforcement status"
              >
                {(["active", "evaluate", "disabled"] as const).map((mode) => (
                  <button
                    key={mode}
                    type="button"
                    disabled={readOnly}
                    onClick={() => void handleEnforcementSelect(mode)}
                    data-testid={`enforcement-btn-${mode}`}
                    className={`rounded px-3 py-1 text-xs font-medium capitalize transition-colors ${
                      enforcement === mode
                        ? mode === "active"
                          ? "bg-status-success/20 text-status-success"
                          : mode === "evaluate"
                            ? "bg-status-info/20 text-status-info"
                            : "bg-surface-elevated text-text-primary"
                        : "text-text-muted hover:text-text-primary"
                    }`}
                  >
                    {mode}
                  </button>
                ))}
              </div>
            </div>
          </div>
        </Panel>
      </div>

      {/* Card 2: Bypass List */}
      <div data-testid="ruleset-card-bypass">
        <Panel
          title="Bypass list"
          description="Actors allowed to bypass rules configured to inherit default (Always or Pull request only). Individual rules can override or disallow bypasses."
          actions={
            !readOnly ? (
              <Button
                type="button"
                size="sm"
                variant="secondary"
                disabled={enabledRules.length === 0}
                onClick={() => setApplyAllOpen(true)}
                data-testid="apply-to-all-rules-btn"
              >
                Apply to all rules…
              </Button>
            ) : null
          }
        >
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
              <label className="inline-flex items-center gap-2 text-text-secondary">
                <input
                  type="checkbox"
                  checked={requireBypassReason}
                  disabled={readOnly}
                  onChange={(e) => setRequireBypassReason(e.target.checked)}
                />
                Require written bypass justification (recorded in Rule Insights)
              </label>
              <div
                className="flex flex-wrap items-center gap-1.5 text-[11px] text-text-muted"
                data-testid="bypass-override-summary"
              >
                <span>Per-rule bypasses:</span>
                <Badge variant="neutral">{bypassOverrideSummary.inheritCount} inherit</Badge>
                <Badge variant="neutral">{bypassOverrideSummary.overrideCount} override</Badge>
                <Badge variant="neutral">{bypassOverrideSummary.noneCount} no bypass</Badge>
              </div>
            </div>

            <RulesetBypassEditor
              scopeType={scopeType}
              actors={defaultBypassActors}
              disabled={readOnly}
              onChange={setDefaultBypassActors}
              testIdPrefix="default-bypass-editor"
            />
          </div>
        </Panel>
      </div>

      {/* Org scope: Target Repositories */}
      {scopeType === "org" ? (
        <div data-testid="ruleset-card-target-repos">
          <Panel
            title="Target repositories"
            description="Select which repositories in this organization (and descendant sub-orgs) this ruleset governs."
          >
            <div className="space-y-3 text-xs">
              <label className="inline-flex items-center gap-2 font-medium text-text-primary">
                <input
                  type="checkbox"
                  checked={repoMatchAll}
                  disabled={readOnly}
                  onChange={(e) => setRepoMatchAll(e.target.checked)}
                />
                Target all repositories (~ALL)
              </label>

              {!repoMatchAll ? (
                <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                  <div>
                    <label className="mb-1 block text-text-secondary">
                      Include repo path globs (relative to org)
                    </label>
                    <input
                      type="text"
                      value={repoIncludePaths}
                      disabled={readOnly}
                      onChange={(e) => setRepoIncludePaths(e.target.value)}
                      placeholder="eng/payments, platform/*"
                      className="w-full rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1.5 font-mono text-xs text-text-primary"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-text-secondary">
                      Explicit repository IDs
                    </label>
                    <input
                      type="text"
                      value={repoExplicitIds}
                      disabled={readOnly}
                      onChange={(e) => setRepoExplicitIds(e.target.value)}
                      placeholder="acme/payments, acme/ledger"
                      className="w-full rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1.5 font-mono text-xs text-text-primary"
                    />
                  </div>
                  <div className="md:col-span-2">
                    <label className="mb-1 block text-text-secondary">
                      Governed custom properties (key=val1|val2)
                    </label>
                    <input
                      type="text"
                      value={repoPropertiesRaw}
                      disabled={readOnly}
                      onChange={(e) => setRepoPropertiesRaw(e.target.value)}
                      placeholder="tier=production, compliance=soc2|hipaa"
                      className="w-full rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1.5 font-mono text-xs text-text-primary"
                    />
                  </div>
                </div>
              ) : null}

              <div>
                <label className="mb-1 block text-text-secondary">Exclude repo path globs</label>
                <input
                  type="text"
                  value={repoExcludePaths}
                  disabled={readOnly}
                  onChange={(e) => setRepoExcludePaths(e.target.value)}
                  placeholder="sandbox/*"
                  className="w-full rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1.5 font-mono text-xs text-text-primary"
                />
              </div>
            </div>
          </Panel>
        </div>
      ) : null}

      {/* Card 3: Target Branches / Tags */}
      <div data-testid="ruleset-card-targets">
        {category !== "push" ? (
          <Panel
            title={category === "tag" ? "Target tags" : "Target branches"}
            description="`*` matches within one folder; `**` matches across folders. Short forms normalize to full refs on save."
            actions={<Badge variant="neutral">wildmatch</Badge>}
          >
            <div className="space-y-4 text-xs">
              <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                <div className="space-y-2">
                  <div className="font-medium text-text-secondary">Include patterns</div>
                  <div className="flex flex-wrap gap-1.5" data-testid="include-ref-chips">
                    {includeRefs.map((pat) => (
                      <span
                        key={pat}
                        className="inline-flex items-center gap-1 rounded-full border border-border-subtle bg-surface-elevated px-2.5 py-0.5 font-mono"
                      >
                        {pat}
                        {!readOnly ? (
                          <button
                            type="button"
                            onClick={() => setIncludeRefs(includeRefs.filter((x) => x !== pat))}
                            aria-label={`Remove include pattern ${pat}`}
                            className="text-text-muted hover:text-text-primary"
                          >
                            ×
                          </button>
                        ) : null}
                      </span>
                    ))}
                  </div>
                  {!readOnly ? (
                    <div className="flex gap-2">
                      <input
                        type="text"
                        value={newIncludeRef}
                        onChange={(e) => setNewIncludeRef(e.target.value)}
                        placeholder={
                          category === "tag" ? "v*, release/*" : "release/*, ~DEFAULT_BRANCH"
                        }
                        aria-label="Add include ref pattern"
                        className="flex-1 rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1 font-mono text-xs text-text-primary"
                      />
                      <Button
                        type="button"
                        size="sm"
                        variant="secondary"
                        onClick={() => addRefChip("include")}
                      >
                        Add
                      </Button>
                    </div>
                  ) : null}
                </div>

                <div className="space-y-2">
                  <div className="font-medium text-text-secondary">Exclude patterns</div>
                  <div className="flex flex-wrap gap-1.5">
                    {excludeRefs.map((pat) => (
                      <span
                        key={pat}
                        className="inline-flex items-center gap-1 rounded-full border border-border-subtle bg-surface-elevated px-2.5 py-0.5 font-mono"
                      >
                        {pat}
                        {!readOnly ? (
                          <button
                            type="button"
                            onClick={() => setExcludeRefs(excludeRefs.filter((x) => x !== pat))}
                            aria-label={`Remove exclude pattern ${pat}`}
                            className="text-text-muted hover:text-text-primary"
                          >
                            ×
                          </button>
                        ) : null}
                      </span>
                    ))}
                  </div>
                  {!readOnly ? (
                    <div className="flex gap-2">
                      <input
                        type="text"
                        value={newExcludeRef}
                        onChange={(e) => setNewExcludeRef(e.target.value)}
                        placeholder={category === "tag" ? "v*-rc*" : "experimental/*"}
                        aria-label="Add exclude ref pattern"
                        className="flex-1 rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1 font-mono text-xs text-text-primary"
                      />
                      <Button
                        type="button"
                        size="sm"
                        variant="secondary"
                        onClick={() => addRefChip("exclude")}
                      >
                        Add
                      </Button>
                    </div>
                  ) : null}
                </div>
              </div>

              {knownRefs.length > 0 ? (
                <div
                  className="rounded-md border border-border-subtle bg-surface-elevated/30 p-3"
                  data-testid="matched-refs-preview"
                >
                  <div className="mb-1.5 flex items-center justify-between gap-2">
                    <span className="font-medium text-text-secondary">
                      Live matched {category === "tag" ? "tags" : "branches"} preview
                    </span>
                    <Badge variant="neutral">
                      {matchedKnownRefs.length} matched
                    </Badge>
                  </div>
                  {matchedKnownRefs.length > 0 ? (
                    <div className="flex flex-wrap gap-1.5">
                      {matchedKnownRefs.slice(0, 12).map((refName) => (
                        <span
                          key={refName}
                          className="rounded border border-border-subtle bg-surface-primary px-2 py-0.5 font-mono text-[11px] text-text-primary"
                        >
                          {refName}
                        </span>
                      ))}
                      {matchedKnownRefs.length > 12 ? (
                        <span className="text-[11px] text-text-muted">
                          +{matchedKnownRefs.length - 12} more
                        </span>
                      ) : null}
                    </div>
                  ) : (
                    <p className="text-[11px] text-text-muted">
                      No known {category === "tag" ? "tags" : "branches"} match the current
                      include/exclude patterns.
                    </p>
                  )}
                </div>
              ) : null}
            </div>
          </Panel>
        ) : (
          <Panel
            title="Target refs"
            description="Push rulesets inspect every new object entering targeted repositories."
            actions={<Badge variant="neutral">All refs</Badge>}
          >
            <AlertBanner variant="info">
              Push rulesets apply to <strong>all refs</strong> of targeted repositories and inspect
              every new object entering the repository.
            </AlertBanner>
          </Panel>
        )}
      </div>

      {/* Card 4: Grouped Rules */}
      <div data-testid="ruleset-card-rules">
        <Panel
          title="Rules"
          description="Enable rules by category. Each rule has its own bypass policy (inherit, override, or none)."
          actions={<Badge variant="neutral">{enabledRules.length} enabled</Badge>}
        >
          <div className="space-y-5">
            {refLifecycleEntries.length > 0 ? (
              <section className="space-y-2" data-testid="rule-group-ref-lifecycle">
                <h3 className="text-xs font-semibold uppercase tracking-wide text-text-muted">
                  Ref Lifecycle
                </h3>
                <div className="divide-y divide-border-subtle rounded-md border border-border-subtle px-3.5 py-2">
                  {refLifecycleEntries.map((entry) => (
                    <RuleRow
                      key={entry.ruleType}
                      entry={entry}
                      activeRule={rulesByType[entry.ruleType]}
                      readOnly={readOnly}
                      scopeType={scopeType}
                      onToggle={toggleRule}
                      onUpdateRule={updateRule}
                      onUpdateParams={updateRuleParams}
                    />
                  ))}
                </div>
              </section>
            ) : null}

            {prMasterEntry ? (
              <section className="space-y-2" data-testid="rule-group-pr-review">
                <h3 className="text-xs font-semibold uppercase tracking-wide text-text-muted">
                  Pull Request &amp; Review
                </h3>
                <div className="rounded-md border border-border-subtle px-3.5 py-2.5">
                  <RuleRow
                    entry={prMasterEntry}
                    activeRule={rulesByType[prMasterEntry.ruleType]}
                    readOnly={readOnly}
                    scopeType={scopeType}
                    onToggle={toggleRule}
                    onUpdateRule={updateRule}
                    onUpdateParams={updateRuleParams}
                  />
                  {prSectionExpanded ? (
                    <div
                      className="mt-3 ml-6 divide-y divide-border-subtle border-l-2 border-border-subtle pl-4"
                      data-testid="pr-review-nested-rules"
                    >
                      {prSubEntries.map((entry) => (
                        <RuleRow
                          key={entry.ruleType}
                          entry={entry}
                          activeRule={rulesByType[entry.ruleType]}
                          readOnly={readOnly}
                          scopeType={scopeType}
                          onToggle={toggleRule}
                          onUpdateRule={updateRule}
                          onUpdateParams={updateRuleParams}
                        />
                      ))}
                    </div>
                  ) : null}
                </div>
              </section>
            ) : null}

            {statusHistoryEntries.length > 0 ? (
              <section className="space-y-2" data-testid="rule-group-status-history">
                <h3 className="text-xs font-semibold uppercase tracking-wide text-text-muted">
                  Status Checks &amp; History
                </h3>
                <div className="divide-y divide-border-subtle rounded-md border border-border-subtle px-3.5 py-2">
                  {statusHistoryEntries.map((entry) => (
                    <RuleRow
                      key={entry.ruleType}
                      entry={entry}
                      activeRule={rulesByType[entry.ruleType]}
                      readOnly={readOnly}
                      scopeType={scopeType}
                      onToggle={toggleRule}
                      onUpdateRule={updateRule}
                      onUpdateParams={updateRuleParams}
                    />
                  ))}
                </div>
              </section>
            ) : null}

            {namingPushEntries.length > 0 ? (
              category === "push" ? (
                <section className="space-y-2" data-testid="rule-group-naming-push">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-text-muted">
                    Push Content Guardrails
                  </h3>
                  <div className="divide-y divide-border-subtle rounded-md border border-border-subtle px-3.5 py-2">
                    {namingPushEntries.map((entry) => (
                      <RuleRow
                        key={entry.ruleType}
                        entry={entry}
                        activeRule={rulesByType[entry.ruleType]}
                        readOnly={readOnly}
                        scopeType={scopeType}
                        onToggle={toggleRule}
                        onUpdateRule={updateRule}
                        onUpdateParams={updateRuleParams}
                      />
                    ))}
                  </div>
                </section>
              ) : (
                <details
                  className="rounded-md border border-border-subtle"
                  open={hasEnabledNamingPushRules}
                  data-testid="rule-group-naming-push"
                >
                  <summary className="cursor-pointer select-none px-3.5 py-2.5 text-xs font-semibold uppercase tracking-wide text-text-muted hover:text-text-primary">
                    Naming &amp; Metadata Patterns
                  </summary>
                  <div className="divide-y divide-border-subtle border-t border-border-subtle px-3.5 py-2">
                    {namingPushEntries.map((entry) => (
                      <RuleRow
                        key={entry.ruleType}
                        entry={entry}
                        activeRule={rulesByType[entry.ruleType]}
                        readOnly={readOnly}
                        scopeType={scopeType}
                        onToggle={toggleRule}
                        onUpdateRule={updateRule}
                        onUpdateParams={updateRuleParams}
                      />
                    ))}
                  </div>
                </details>
              )
            ) : null}
          </div>
        </Panel>
      </div>

      {!readOnly ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            {isEditing && onDeleted ? (
              <Button
                type="button"
                variant="danger"
                size="sm"
                disabled={deleting}
                onClick={() => void handleDelete()}
                data-testid="delete-ruleset-btn"
              >
                {deleting ? "Deleting…" : "Delete ruleset"}
              </Button>
            ) : null}
          </div>
          <div className="flex items-center gap-2">
            <Button type="button" variant="secondary" onClick={onCancel}>
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              disabled={saving}
              data-testid="save-ruleset-btn"
            >
              {saving ? "Saving…" : "Save ruleset"}
            </Button>
          </div>
        </div>
      ) : null}

      <ApplyToAllRulesModal
        open={applyAllOpen}
        onClose={() => setApplyAllOpen(false)}
        rules={enabledRules}
        defaultBypassCount={defaultBypassActors.length}
        onConfirm={handleApplyToAllRules}
      />

      <ModalDialog
        open={impactModalOpen}
        onClose={() => setImpactModalOpen(false)}
        title="Switch ruleset from Evaluate to Active?"
        size="md"
        placement="center"
        footer={
          <div className="flex items-center justify-end gap-2">
            <Button type="button" variant="secondary" onClick={() => setImpactModalOpen(false)}>
              Keep Evaluate
            </Button>
            <Button
              type="button"
              variant="primary"
              onClick={() => {
                setEnforcement("active");
                setImpactModalOpen(false);
              }}
              data-testid="confirm-activate-ruleset-btn"
            >
              Switch to Active
            </Button>
          </div>
        }
      >
        <div className="space-y-3 text-sm" data-testid="shadow-impact-preview-modal">
          {impactLoading ? (
            <p className="text-xs text-text-muted">Evaluating impact against recent decisions…</p>
          ) : impactError ? (
            <AlertBanner variant="warning">{impactError}</AlertBanner>
          ) : impactResult ? (
            <>
              <AlertBanner variant={impactResult.would_have_blocked > 0 ? "warning" : "info"}>
                Would have blocked{" "}
                <strong>
                  {impactResult.would_have_blocked} of the last {impactResult.total_evaluated}
                </strong>{" "}
                merges/decisions (window: last {impactResult.window_size}).
              </AlertBanner>
              {impactResult.blocked_decisions.length > 0 ? (
                <ul className="max-h-56 space-y-1.5 overflow-y-auto text-xs">
                  {impactResult.blocked_decisions.map((d) => (
                    <li
                      key={d.evaluation_id}
                      className="flex items-center justify-between gap-2 rounded border border-border-subtle px-2.5 py-1.5"
                    >
                      <div>
                        <span className="font-mono text-text-primary">
                          {d.pr_number ? `PR #${d.pr_number}` : d.decision_id}
                        </span>{" "}
                        <span className="text-text-muted">({d.target_ref})</span>
                        {d.failing_rule_types && d.failing_rule_types.length > 0 ? (
                          <div className="text-[11px] text-status-error">
                            Failing: {d.failing_rule_types.join(", ")}
                          </div>
                        ) : null}
                      </div>
                      {ruleInsightsHref ? (
                        <a
                          href={`${ruleInsightsHref}?ruleset_id=${encodeURIComponent(impactResult.ruleset_id)}`}
                          className="text-link hover:underline"
                        >
                          Inspect →
                        </a>
                      ) : null}
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-xs text-text-muted">
                  No recent decisions in this window would have been blocked.
                </p>
              )}
            </>
          ) : null}
        </div>
      </ModalDialog>
    </form>
  );
}
