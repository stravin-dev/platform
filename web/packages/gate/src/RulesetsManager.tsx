import { useCallback, useEffect, useState } from "react";
import {
  AlertBanner,
  Badge,
  Button,
  EmptyState,
  Panel,
  type GateRuleset,
  type RulesetCategory,
  type RulesetScopeType,
  type RulesetWarning,
  type StravinApiClient,
} from "@stravin/ui";
import { EffectiveRulesPanel } from "./EffectiveRulesPanel";
import { RulesetEditor } from "./RulesetEditor";
import {
  enforcementBadgeVariant,
  enforcementLabel,
  formatRefPatternShort,
  formatScopeProvenance,
  hasPushEnforcedRules,
} from "./rulesetHelpers";

export interface RulesetsManagerProps {
  api: StravinApiClient;
  scopeType: RulesetScopeType;
  scopeId: string;
  scopePath?: string;
  defaultBranch?: string;
  knownRefs?: string[];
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
  ruleInsightsHref,
  onNavigate,
}: RulesetsManagerProps) {
  const [activeTab, setActiveTab] = useState<"rulesets" | "effective">("rulesets");
  const [ownRulesets, setOwnRulesets] = useState<GateRuleset[]>([]);
  const [inheritedRulesets, setInheritedRulesets] = useState<GateRuleset[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saveWarnings, setSaveWarnings] = useState<RulesetWarning[]>([]);
  const [createMenuOpen, setCreateMenuOpen] = useState(false);

  const [editorState, setEditorState] = useState<{
    mode: "create" | "edit" | "readonly";
    category: RulesetCategory;
    ruleset?: GateRuleset;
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

  const startCreate = (category: RulesetCategory) => {
    setCreateMenuOpen(false);
    setSaveWarnings([]);
    setEditorState({ mode: "create", category });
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
            Inherited rulesets come from parent organizations and can&apos;t be changed here.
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
          {inheritedRulesets.length > 0 ? (
            <Panel
              title="Inherited rulesets"
              actions={<Badge variant="neutral">{inheritedRulesets.length}</Badge>}
            >
              <ul className="divide-y divide-border-subtle" data-testid="inherited-rulesets-list">
                {inheritedRulesets.map((rs) => (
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

          <Panel
            title={scopeType === "org" ? "Organization rulesets" : "Repository rulesets"}
            actions={<Badge variant="neutral">{ownRulesets.length}</Badge>}
          >
            {loading ? (
              <p className="text-xs text-text-muted">Loading rulesets…</p>
            ) : ownRulesets.length === 0 ? (
              <EmptyState
                title="No rulesets configured at this scope"
                description="Use + New ruleset to create a Branch, Tag, or Push ruleset."
              />
            ) : (
              <ul className="divide-y divide-border-subtle" data-testid="own-rulesets-list">
                {ownRulesets.map((rs) => (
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
