import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  AlertBanner,
  Badge,
  Button,
  EmptyState,
  Panel,
  type EffectiveRulesResult,
  type RuleProvenance,
  type StravinApiClient,
} from "@stravin/ui";
import {
  enforcementBadgeVariant,
  enforcementLabel,
  formatScopeProvenance,
} from "./rulesetHelpers";

export interface EffectiveRulesPanelProps {
  api: StravinApiClient;
  repoId: string;
  defaultBranch?: string;
  knownRefs?: string[];
}

function ProvenanceBadges({ sources }: { sources?: RuleProvenance[] }) {
  if (!sources || sources.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1">
      {sources.map((src) => (
        <Badge
          key={`${src.ruleset_id}:${src.rule_id}`}
          variant="neutral"
          title={`Ruleset "${src.ruleset_name}" (${src.scope_type}:${src.scope_path || src.scope_id}) · policy_version ${src.policy_version}`}
        >
          {formatScopeProvenance(src.scope_type, src.scope_id, src.scope_path, src.scope_depth)} ·{" "}
          {src.ruleset_name}
        </Badge>
      ))}
    </div>
  );
}

export function EffectiveRulesPanel({
  api,
  repoId,
  defaultBranch = "main",
  knownRefs = [],
}: EffectiveRulesPanelProps) {
  const [refInput, setRefInput] = useState(defaultBranch);
  const [activeRef, setActiveRef] = useState(defaultBranch);
  const [result, setResult] = useState<EffectiveRulesResult | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const loadEffective = useCallback(
    async (targetRef: string) => {
      setLoading(true);
      setError(null);
      try {
        const res = await api.getEffectiveRules(repoId, targetRef);
        setResult(res);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to load effective rules.");
      } finally {
        setLoading(false);
      }
    },
    [api, repoId],
  );

  useEffect(() => {
    void loadEffective(activeRef);
  }, [activeRef, loadEffective]);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const trimmed = refInput.trim() || defaultBranch;
    setActiveRef(trimmed);
  };

  const warnings = result?.warnings ?? [];
  const hasMergeMethodConflictWarning = warnings.some((w) => w.code === "MERGE_METHOD_CONFLICT");

  return (
    <div className="space-y-4" data-testid="effective-rules-panel">
      <Panel
        title="Inspect effective rules"
        description="View the merged, non-weakening requirements across root-org, parent-org, and repository rulesets for any branch or tag."
      >
        <form onSubmit={handleSubmit} className="flex flex-wrap items-end gap-2">
          <div className="min-w-[220px] flex-1">
            <label
              htmlFor="effective-rules-ref-input"
              className="mb-1 block text-xs font-medium text-text-secondary"
            >
              Branch or tag ref
            </label>
            <input
              id="effective-rules-ref-input"
              type="text"
              value={refInput}
              onChange={(e) => setRefInput(e.target.value)}
              placeholder="main, release/2.4, refs/tags/v1.0.0"
              className="w-full rounded-md border border-border-subtle bg-surface-primary px-3 py-1.5 font-mono text-xs text-text-primary focus:border-accent-core focus:outline-none"
            />
          </div>
          <Button type="submit" size="sm" variant="primary" disabled={loading}>
            {loading ? "Loading…" : "Inspect ref"}
          </Button>
          {knownRefs.length > 0 ? (
            <div className="flex flex-wrap items-center gap-1">
              {knownRefs.slice(0, 5).map((r) => (
                <Button
                  key={r}
                  type="button"
                  size="sm"
                  variant={activeRef === r ? "secondary" : "ghost"}
                  onClick={() => {
                    setRefInput(r);
                    setActiveRef(r);
                  }}
                >
                  {r}
                </Button>
              ))}
            </div>
          ) : null}
        </form>
      </Panel>

      {error ? <AlertBanner variant="error">{error}</AlertBanner> : null}

      {result && result.merge_method_conflict && !hasMergeMethodConflictWarning ? (
        <AlertBanner variant="error" data-testid="warning-MERGE_METHOD_CONFLICT">
          <strong>MERGE_METHOD_CONFLICT:</strong> No allowed merge methods remain after
          intersecting active rulesets.
        </AlertBanner>
      ) : null}

      {warnings.map((w, idx) => {
        const isCritical =
          w.code === "MERGE_METHOD_CONFLICT" || w.code === "CODEOWNERS_GROUP_UNSATISFIABLE";
        return (
          <AlertBanner
            key={`${w.code}:${idx}`}
            variant={isCritical ? "error" : "warning"}
            data-testid={`warning-${w.code}`}
          >
            <div>
              <strong>{w.code}:</strong> {w.message}
              {w.unsatisfiable_groups && w.unsatisfiable_groups.length > 0 ? (
                <span className="ml-1 font-mono text-xs">
                  ({w.unsatisfiable_groups.join(", ")})
                </span>
              ) : null}
            </div>
          </AlertBanner>
        );
      })}

      {loading && !result ? (
        <Panel title="Effective policy">
          <p className="text-xs text-text-muted">Resolving layered rulesets…</p>
        </Panel>
      ) : result && result.matched_rulesets.length === 0 ? (
        <EmptyState
          title={`No active or evaluate rulesets match ${result.target_ref}`}
          description="Create a branch, tag, or push ruleset to govern this ref."
        />
      ) : result ? (
        <>
          <Panel
            title={`Matched rulesets for ${result.target_ref}`}
            actions={<Badge variant="neutral">{result.matched_rulesets.length}</Badge>}
          >
            <ul className="divide-y divide-border-subtle">
              {result.matched_rulesets.map((rs) => (
                <li
                  key={rs.ruleset_id}
                  className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold text-text-primary">{rs.name}</span>
                    <Badge variant="neutral">
                      {formatScopeProvenance(rs.scope_type, rs.scope_id, rs.scope_path, rs.scope_depth)}
                    </Badge>
                    <Badge variant={enforcementBadgeVariant(rs.enforcement)}>
                      {enforcementLabel(rs.enforcement)}
                    </Badge>
                    <Badge variant="neutral">{rs.target_category}</Badge>
                  </div>
                  <span className="font-mono text-[11px] text-text-muted">
                    policy_version {rs.policy_version}
                  </span>
                </li>
              ))}
            </ul>
          </Panel>

          <Panel title="Merged requirements">
            <div className="space-y-3 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle p-2.5">
                <div>
                  <div className="font-medium text-text-primary">Allowed merge methods</div>
                  <div className="mt-1 flex flex-wrap gap-1">
                    {result.allowed_merge_methods.length > 0 ? (
                      result.allowed_merge_methods.map((m) => (
                        <Badge key={m} variant="success">
                          {m}
                        </Badge>
                      ))
                    ) : (
                      <Badge variant="danger">None (MERGE_METHOD_CONFLICT)</Badge>
                    )}
                  </div>
                </div>
                <ProvenanceBadges sources={result.allowed_merge_methods_sources} />
              </div>

              {result.approval_rules.map((ar) => (
                <div
                  key={`${ar.provenance.ruleset_id}:${ar.provenance.rule_id}`}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle p-2.5"
                >
                  <div>
                    <div className="font-medium text-text-primary">
                      Pull request approvals: {ar.params.min_approvals} required (min role:{" "}
                      <span className="font-mono">{ar.params.min_role ?? "write"}</span>)
                    </div>
                    <div className="mt-1 text-text-muted">
                      {ar.params.dismiss_stale_reviews_on_push ? "Dismiss stale · " : ""}
                      {ar.params.require_last_push_approval ? "Require last-push approval · " : ""}
                      {ar.params.distinct_from_codeowners ? "Distinct from CODEOWNERS" : "Standard"}
                    </div>
                  </div>
                  <ProvenanceBadges sources={[ar.provenance]} />
                </div>
              ))}

              {result.code_owners_rules.map((cr) => (
                <div
                  key={`${cr.provenance.ruleset_id}:${cr.provenance.rule_id}`}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle p-2.5"
                >
                  <div>
                    <div className="font-medium text-text-primary">
                      CODEOWNERS review: {cr.params.min_approvals_per_owner_group ?? 1} per matched
                      group (min role:{" "}
                      <span className="font-mono">{cr.params.min_role ?? "write"}</span>)
                    </div>
                  </div>
                  <ProvenanceBadges sources={[cr.provenance]} />
                </div>
              ))}

              {result.required_status_checks.length > 0 ? (
                <div className="rounded-md border border-border-subtle p-2.5">
                  <div className="mb-1.5 font-medium text-text-primary">Required status checks</div>
                  <ul className="space-y-1.5">
                    {result.required_status_checks.map((chk) => (
                      <li
                        key={chk.check_name}
                        className="flex flex-wrap items-center justify-between gap-2"
                      >
                        <div className="flex items-center gap-1.5">
                          <span className="font-mono text-text-primary">{chk.check_name}</span>
                          <Badge variant={chk.allow_skipped ? "success" : "warning"}>
                            {chk.allow_skipped ? "Skipped OK" : "Must run"}
                          </Badge>
                        </div>
                        <ProvenanceBadges sources={chk.sources} />
                      </li>
                    ))}
                  </ul>
                </div>
              ) : null}

              {result.merge_queue ? (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle p-2.5">
                  <div>
                    <div className="font-medium text-text-primary">
                      Merge queue (singleton · batch size {result.merge_queue.params.max_batch_size ?? 5})
                    </div>
                  </div>
                  <ProvenanceBadges sources={[result.merge_queue.owner]} />
                </div>
              ) : null}

              {[
                { label: "Block deletion", rule: result.deletion_blocked, push: true },
                { label: "Block force pushes", rule: result.non_fast_forward_blocked, push: true },
                { label: "Restrict creations", rule: result.creation_blocked, push: true },
                { label: "Restrict updates", rule: result.update_blocked, push: true },
                { label: "Require linear history", rule: result.required_linear_history, push: true },
                { label: "Require signed commits/tags", rule: result.required_signatures, push: true },
                { label: "Require sign-off", rule: result.required_signoff, push: true },
                {
                  label: "Require conversation resolution",
                  rule: result.require_conversation_resolution,
                  push: false,
                },
                { label: "Require branch up to date", rule: result.require_branch_up_to_date, push: false },
              ]
                .filter((item) => item.rule?.enabled)
                .map((item) => (
                  <div
                    key={item.label}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle p-2.5"
                  >
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-text-primary">{item.label}</span>
                      {item.push ? <Badge variant="gate">Enforced on push</Badge> : null}
                    </div>
                    <ProvenanceBadges sources={item.rule.sources} />
                  </div>
                ))}

              {result.push_rules &&
              (result.push_rules.max_file_size_bytes ||
                result.push_rules.max_file_path_length ||
                (result.push_rules.restricted_file_paths?.length ?? 0) > 0 ||
                (result.push_rules.restricted_file_extensions?.length ?? 0) > 0) ? (
                <div className="rounded-md border border-border-subtle p-2.5">
                  <div className="mb-1.5 flex items-center gap-2 font-medium text-text-primary">
                    <span>Push content rules</span>
                    <Badge variant="gate">Enforced on push</Badge>
                  </div>
                  <div className="space-y-1 text-text-secondary">
                    {result.push_rules.max_file_size_bytes ? (
                      <div>Max file size: {result.push_rules.max_file_size_bytes} bytes</div>
                    ) : null}
                    {result.push_rules.max_file_path_length ? (
                      <div>Max file path length: {result.push_rules.max_file_path_length} chars</div>
                    ) : null}
                    {result.push_rules.restricted_file_paths &&
                    result.push_rules.restricted_file_paths.length > 0 ? (
                      <div>
                        Restricted paths:{" "}
                        <span className="font-mono">
                          {result.push_rules.restricted_file_paths.join(", ")}
                        </span>
                      </div>
                    ) : null}
                    {result.push_rules.restricted_file_extensions &&
                    result.push_rules.restricted_file_extensions.length > 0 ? (
                      <div>
                        Restricted extensions:{" "}
                        <span className="font-mono">
                          {result.push_rules.restricted_file_extensions.join(", ")}
                        </span>
                      </div>
                    ) : null}
                  </div>
                </div>
              ) : null}
            </div>
          </Panel>
        </>
      ) : null}
    </div>
  );
}
