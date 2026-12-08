import { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertBanner,
  ApiError,
  Badge,
  Button,
  EmptyState,
  Panel,
  type CreateRulesetInput,
  type GateRuleset,
  type RulesetCategory,
  type RulesetScopeType,
  type RulesetWarning,
  type StravinApiClient,
} from "@stravin/ui";
import { EffectiveRulesPanel } from "./EffectiveRulesPanel";
import { RulesetEditor } from "./RulesetEditor";
import {
  RULESET_PRESETS,
  enforcementBadgeVariant,
  enforcementLabel,
  formatRefPatternShort,
  formatScopeProvenance,
  hasPushEnforcedRules,
  type RulesetPreset,
} from "./rulesetHelpers";

export type RulesetTargetFilter = "all" | RulesetCategory;

const TARGET_FILTER_OPTIONS: readonly { value: RulesetTargetFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "branch", label: "Branch" },
  { value: "tag", label: "Tag" },
  { value: "push", label: "Push" },
];

export interface RulesetsManagerProps {
  api: StravinApiClient;
  scopeType: RulesetScopeType;
  scopeId: string;
  scopePath?: string;
  defaultBranch?: string;
  knownRefs?: string[];
  hasLegacyRules?: boolean;
  onLegacyMigrated?: () => void;
  ruleInsightsHref?: string;
  onNavigate?: (path: string) => void;
}

function summarizeTargets(rs: GateRuleset): string {
  if (rs.target_category === "push") {
    return "All refs (push content)";
  }
  const inc = (rs.ref_selector?.include ?? []).map((p) =>
    formatRefPatternShort(rs.target_category, p),
  );
  if (inc.length === 0) return "No targets";
  return inc.join(", ");
}

export function RulesetsManager({
  api,
  scopeType,
  scopeId,
  scopePath,
  defaultBranch = "main",
  knownRefs = [],
  hasLegacyRules,
  onLegacyMigrated,
  ruleInsightsHref,
  onNavigate,
}: RulesetsManagerProps) {
  const [activeTab, setActiveTab] = useState<"rulesets" | "effective">("rulesets");
  const [targetFilter, setTargetFilter] = useState<RulesetTargetFilter>("all");
  const [ownRulesets, setOwnRulesets] = useState<GateRuleset[]>([]);
  const [inheritedRulesets, setInheritedRulesets] = useState<GateRuleset[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saveWarnings, setSaveWarnings] = useState<RulesetWarning[]>([]);
  const [createMenuOpen, setCreateMenuOpen] = useState(false);

  // Legacy branch/tag protection migration state
  const [detectedLegacyPolicies, setDetectedLegacyPolicies] = useState(false);
  const [legacyDismissed, setLegacyDismissed] = useState(false);
  const [migratingLegacy, setMigratingLegacy] = useState(false);
  const [migrationMessage, setMigrationMessage] = useState<string | null>(null);

  const [editorState, setEditorState] = useState<{
    mode: "create" | "edit" | "readonly";
    category: RulesetCategory;
    ruleset?: GateRuleset;
    draft?: Partial<CreateRulesetInput>;
  } | null>(null);

  const loadRulesets = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await api.listRulesets(scopeType, scopeId, { includeInherited: true });
      setOwnRulesets(res.rulesets ?? []);
      setInheritedRulesets(res.inherited_rulesets ?? []);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load rulesets.");
    } finally {
      setLoading(false);
    }
  }, [api, scopeType, scopeId]);

  useEffect(() => {
    void loadRulesets();
  }, [loadRulesets]);

  useEffect(() => {
    if (scopeType !== "repo" || hasLegacyRules !== undefined) return;
    if (typeof api.listBranchPolicies !== "function") return;
    let active = true;
    void api
      .listBranchPolicies(scopeId)
      .then((policies) => {
        if (active && Array.isArray(policies) && policies.length > 0) {
          setDetectedLegacyPolicies(true);
        }
      })
      .catch(() => {
        // Legacy policy endpoint unavailable or empty; stay silent.
      });
    return () => {
      active = false;
    };
  }, [api, hasLegacyRules, scopeId, scopeType]);

  const showLegacyBanner =
    scopeType === "repo" && !legacyDismissed && Boolean(hasLegacyRules || detectedLegacyPolicies);

  const filteredOwnRulesets = useMemo(
    () =>
      targetFilter === "all"
        ? ownRulesets
        : ownRulesets.filter((rs) => rs.target_category === targetFilter),
    [ownRulesets, targetFilter],
  );

  const filteredInheritedRulesets = useMemo(
    () =>
      targetFilter === "all"
        ? inheritedRulesets
        : inheritedRulesets.filter((rs) => rs.target_category === targetFilter),
    [inheritedRulesets, targetFilter],
  );

  const startCreate = (category: RulesetCategory, draft?: Partial<CreateRulesetInput>) => {
    setCreateMenuOpen(false);
    setSaveWarnings([]);
    setEditorState({ mode: "create", category, draft });
  };

  const startPreset = (preset: RulesetPreset) => {
    startCreate(preset.category, preset.draft);
  };

  const handleMigrateLegacy = async () => {
    if (typeof api.migrateLegacyRulesets !== "function") {
      setLegacyDismissed(true);
      return;
    }
    setMigratingLegacy(true);
    setError(null);
    setMigrationMessage(null);
    try {
      const result = await api.migrateLegacyRulesets(scopeId);
      setLegacyDismissed(true);
      setDetectedLegacyPolicies(false);
      if (result && typeof result.created === "number") {
        if (result.created > 0) {
          setMigrationMessage(
            `Migrated ${result.created} legacy protection ${result.created === 1 ? "rule" : "rules"} to Rulesets.`,
          );
        } else if (result.already_migrated > 0) {
          setMigrationMessage(
            `Legacy protection rules were already migrated (${result.already_migrated} ${result.already_migrated === 1 ? "ruleset" : "rulesets"}).`,
          );
        } else {
          setMigrationMessage("Migrated legacy protection rules to Rulesets.");
        }
      } else {
        setMigrationMessage("Migrated legacy protection rules to Rulesets.");
      }
      onLegacyMigrated?.();
      await loadRulesets();
    } catch (err) {
      if (err instanceof ApiError && (err.status === 404 || err.status === 405 || err.status === 501)) {
        // Endpoint not yet deployed on this server; gracefully hide banner.
        setLegacyDismissed(true);
      } else {
        setError(err instanceof Error ? err.message : "Failed to migrate legacy rules.");
      }
    } finally {
      setMigratingLegacy(false);
    }
  };

  if (editorState) {
    return (
      <RulesetEditor
        api={api}
        scopeType={scopeType}
        scopeId={scopeId}
        scopePath={scopePath}
        category={editorState.category}
        initialRuleset={editorState.ruleset}
        initialDraft={editorState.draft}
        defaultBranch={defaultBranch}
        knownRefs={knownRefs}
        readOnly={editorState.mode === "readonly"}
        ruleInsightsHref={ruleInsightsHref}
        onSaved={(_saved, warnings) => {
          setSaveWarnings(warnings ?? []);
          setEditorState(null);
          void loadRulesets();
        }}
        onDeleted={() => {
          setEditorState(null);
          void loadRulesets();
        }}
        onCancel={() => setEditorState(null)}
      />
    );
  }

  return (
    <div className="space-y-4" data-testid="rulesets-manager">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h2 className="text-lg font-semibold text-text-primary">Rulesets</h2>
          <p className="text-xs text-text-muted">
            Unified Branch, Tag, and Push protection rules. Inherited organization rulesets are
            read-only at child scopes.
          </p>
        </div>

        <div className="relative flex items-center gap-2">
          <Button
            type="button"
            variant="primary"
            size="sm"
            onClick={() => setCreateMenuOpen((o) => !o)}
            data-testid="new-ruleset-menu-btn"
          >
            + New ruleset
          </Button>
          {createMenuOpen ? (
            <div
              className="absolute right-0 top-full z-20 mt-1.5 w-64 rounded-lg border border-border-subtle bg-surface-elevated p-1.5 shadow-lg"
              role="menu"
              data-testid="new-ruleset-menu"
            >
              <button
                type="button"
                role="menuitem"
                onClick={() => startCreate("branch")}
                className="w-full rounded-md px-2.5 py-2 text-left hover:bg-surface-primary"
              >
                <div className="text-xs font-semibold text-text-primary">Branch ruleset</div>
                <div className="text-[11px] text-text-muted">
                  Approvals, CODEOWNERS, checks, merge queue, and ref lifecycle.
                </div>
              </button>
              <button
                type="button"
                role="menuitem"
                onClick={() => startCreate("tag")}
                className="w-full rounded-md px-2.5 py-2 text-left hover:bg-surface-primary"
              >
                <div className="text-xs font-semibold text-text-primary">Tag ruleset</div>
                <div className="text-[11px] text-text-muted">
                  Release tag immutability, signatures, and naming patterns.
                </div>
              </button>
              <button
                type="button"
                role="menuitem"
                onClick={() => startCreate("push")}
                className="w-full rounded-md px-2.5 py-2 text-left hover:bg-surface-primary"
              >
                <div className="text-xs font-semibold text-text-primary">Push ruleset</div>
                <div className="text-[11px] text-text-muted">
                  File path, extension, path length, and blob size guards on all refs.
                </div>
              </button>
            </div>
          ) : null}
        </div>
      </div>

      {scopeType === "repo" ? (
        <div
          className="flex items-center gap-4 border-b border-border-subtle"
          role="tablist"
          aria-label="Rulesets views"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "rulesets"}
            onClick={() => setActiveTab("rulesets")}
            data-testid="tab-rulesets"
            className={`border-b-2 pb-2 text-xs font-medium transition-colors ${
              activeTab === "rulesets"
                ? "border-accent-core text-text-primary"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Rulesets
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "effective"}
            onClick={() => setActiveTab("effective")}
            data-testid="tab-effective-rules"
            className={`border-b-2 pb-2 text-xs font-medium transition-colors ${
              activeTab === "effective"
                ? "border-accent-core text-text-primary"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Effective rules
          </button>
        </div>
      ) : null}

      {showLegacyBanner ? (
        <div
          role="status"
          data-testid="legacy-migration-banner"
          className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-status-info/40 bg-status-info/10 px-3.5 py-2.5 text-xs text-text-primary"
        >
          <span>
            Legacy branch or tag protection rules were detected for this repository. Convert them
            into unified Rulesets without losing enforcement.
          </span>
          <Button
            type="button"
            size="sm"
            variant="secondary"
            disabled={migratingLegacy}
            onClick={() => void handleMigrateLegacy()}
            data-testid="migrate-legacy-btn"
          >
            {migratingLegacy ? "Migrating…" : "Migrate to Rulesets"}
          </Button>
        </div>
      ) : null}

      {migrationMessage ? (
        <AlertBanner variant="info" data-testid="legacy-migration-success">
          {migrationMessage}
        </AlertBanner>
      ) : null}

      {saveWarnings.map((w, idx) => (
        <AlertBanner key={`${w.code}:${idx}`} variant="warning">
          <strong>{w.code}:</strong> {w.message}
        </AlertBanner>
      ))}

      {error ? <AlertBanner variant="error">{error}</AlertBanner> : null}

      {activeTab === "effective" && scopeType === "repo" ? (
        <EffectiveRulesPanel
          api={api}
          repoId={scopeId}
          defaultBranch={defaultBranch}
          knownRefs={knownRefs}
        />
      ) : (
        <div className="space-y-4">
          {/* Quick-start presets */}
          <div
            className="rounded-lg border border-border-subtle bg-surface p-3"
            data-testid="quick-start-presets"
          >
            <div className="mb-2 text-xs font-semibold text-text-primary">Quick-start presets</div>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              {RULESET_PRESETS.map((preset) => (
                <button
                  key={preset.id}
                  type="button"
                  onClick={() => startPreset(preset)}
                  data-testid={`preset-${preset.id}`}
                  className="flex flex-col items-start gap-1 rounded-md border border-border-subtle bg-surface-primary px-3 py-2 text-left transition-colors hover:border-accent-core/60 hover:bg-surface-elevated"
                >
                  <div className="flex w-full items-center justify-between gap-2">
                    <span className="text-xs font-semibold text-text-primary">{preset.label}</span>
                    <Badge variant="neutral">{preset.category}</Badge>
                  </div>
                  <span className="text-[11px] text-text-muted">{preset.description}</span>
                </button>
              ))}
            </div>
          </div>

          {/* Target category filter bar */}
          <div
            className="flex flex-wrap items-center gap-1.5"
            role="group"
            aria-label="Filter rulesets by target category"
            data-testid="target-filter-bar"
          >
            {TARGET_FILTER_OPTIONS.map((opt) => {
              const active = targetFilter === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setTargetFilter(opt.value)}
                  data-testid={`target-filter-${opt.value}`}
                  className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                    active
                      ? "border-accent-fg/40 bg-accent-fg-subtle text-text-primary"
                      : "border-border-subtle bg-surface-primary text-text-muted hover:text-text-primary"
                  }`}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>

          <Panel
            title={scopeType === "org" ? "Organization rulesets" : "Repository rulesets"}
            actions={<Badge variant="neutral">{filteredOwnRulesets.length}</Badge>}
          >
            {loading ? (
              <p className="text-xs text-text-muted">Loading rulesets…</p>
            ) : filteredOwnRulesets.length === 0 ? (
              <EmptyState
                title={
                  ownRulesets.length === 0
                    ? "No rulesets configured at this scope"
                    : `No ${targetFilter} rulesets at this scope`
                }
                description={
                  ownRulesets.length === 0
                    ? "Pick a quick-start preset above or use + New ruleset to create a Branch, Tag, or Push ruleset."
                    : "Switch the target filter to All or create a new ruleset for this category."
                }
              />
            ) : (
              <ul className="divide-y divide-border-subtle" data-testid="own-rulesets-list">
                {filteredOwnRulesets.map((rs) => (
                  <li
                    key={rs.id}
                    className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
                  >
                    <div className="space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() =>
                            setEditorState({
                              mode: "edit",
                              category: rs.target_category,
                              ruleset: rs,
                            })
                          }
                          className="font-semibold text-text-primary hover:text-link hover:underline"
                        >
                          {rs.name}
                        </button>
                        <Badge variant={enforcementBadgeVariant(rs.enforcement)}>
                          {enforcementLabel(rs.enforcement)}
                        </Badge>
                        <Badge variant="neutral">{rs.target_category}</Badge>
                        {hasPushEnforcedRules(rs) ? (
                          <Badge variant="gate">Enforced on push</Badge>
                        ) : null}
                        <span className="font-mono text-[11px] text-text-muted">
                          v{rs.policy_version}
                        </span>
                      </div>
                      <div className="text-text-muted">
                        Targets: <span className="font-mono">{summarizeTargets(rs)}</span> ·{" "}
                        {rs.rules.length} {rs.rules.length === 1 ? "rule" : "rules"}
                      </div>
                    </div>
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      onClick={() =>
                        setEditorState({
                          mode: "edit",
                          category: rs.target_category,
                          ruleset: rs,
                        })
                      }
                    >
                      Edit
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </Panel>

          {filteredInheritedRulesets.length > 0 ? (
            <Panel
              title="Inherited organization rulesets"
              actions={<Badge variant="neutral">{filteredInheritedRulesets.length}</Badge>}
            >
              <ul className="divide-y divide-border-subtle" data-testid="inherited-rulesets-list">
                {filteredInheritedRulesets.map((rs) => (
                  <li
                    key={rs.id}
                    className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
                  >
                    <div className="space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() =>
                            setEditorState({
                              mode: "readonly",
                              category: rs.target_category,
                              ruleset: rs,
                            })
                          }
                          className="font-semibold text-text-primary hover:text-link hover:underline"
                        >
                          {rs.name}
                        </button>
                        <Badge variant="neutral">
                          {formatScopeProvenance(rs.scope_type, rs.scope_id, rs.scope_path)}
                        </Badge>
                        <Badge variant="neutral">Read-only</Badge>
                        <Badge variant={enforcementBadgeVariant(rs.enforcement)}>
                          {enforcementLabel(rs.enforcement)}
                        </Badge>
                        <Badge variant="neutral">{rs.target_category}</Badge>
                        {hasPushEnforcedRules(rs) ? (
                          <Badge variant="gate">Enforced on push</Badge>
                        ) : null}
                      </div>
                      <div className="text-text-muted">
                        Targets: <span className="font-mono">{summarizeTargets(rs)}</span> ·{" "}
                        {rs.rules.length} {rs.rules.length === 1 ? "rule" : "rules"}
                      </div>
                    </div>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        setEditorState({
                          mode: "readonly",
                          category: rs.target_category,
                          ruleset: rs,
                        })
                      }
                    >
                      View
                    </Button>
                  </li>
                ))}
              </ul>
            </Panel>
          ) : null}

          {ruleInsightsHref ? (
            <div className="flex justify-end">
              <a
                href={ruleInsightsHref}
                onClick={(e) => {
                  if (onNavigate) {
                    e.preventDefault();
                    onNavigate(ruleInsightsHref);
                  }
                }}
                className="text-xs font-medium text-link hover:underline"
                data-testid="view-rule-insights-link"
              >
                View Rule Insights →
              </a>
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
}
