import { useEffect, useState } from "react";
import {
  AlertBanner,
  Badge,
  Button,
  ModalDialog,
  SelectMenu,
  type BypassActor,
  type BypassActorType,
  type BypassMode,
  type GateRulesetRule,
  type RulesetScopeType,
  type SelectMenuOption,
} from "@stravin/ui";
import {
  HIGH_RISK_RULE_TYPES,
  allowedBypassActorTypes,
  allowedBypassModesForActor,
  ruleLabel,
  validateBypassActorDraft,
} from "./rulesetHelpers";

const ACTOR_TYPE_LABELS: Record<BypassActorType, string> = {
  org_role: "Org role",
  repo_role: "Repo role",
  team: "Team",
  app: "App",
  user: "User",
};

const BYPASS_MODE_LABELS: Record<BypassMode, string> = {
  always: "Always",
  pull_request_only: "Pull request only",
  exempt: "Exempt (automation)",
};

const ROLE_REF_OPTIONS: readonly SelectMenuOption<string>[] = [
  { value: "owner", label: "owner" },
  { value: "admin", label: "admin" },
  { value: "maintainer", label: "maintainer" },
];

export interface RulesetBypassEditorProps {
  scopeType: RulesetScopeType;
  actors: BypassActor[];
  disabled?: boolean;
  onChange: (next: BypassActor[]) => void;
  testIdPrefix?: string;
}

export function RulesetBypassEditor({
  scopeType,
  actors,
  disabled = false,
  onChange,
  testIdPrefix = "bypass-editor",
}: RulesetBypassEditorProps) {
  const actorTypes = allowedBypassActorTypes(scopeType);
  const [actorType, setActorType] = useState<BypassActorType>(actorTypes[0] ?? "org_role");
  const [actorRef, setActorRef] = useState<string>("admin");
  const [bypassMode, setBypassMode] = useState<BypassMode>("pull_request_only");
  const [exemptReason, setExemptReason] = useState<string>("");
  const [error, setError] = useState<string | null>(null);

  const actorTypeOptions: SelectMenuOption<BypassActorType>[] = actorTypes.map((t) => ({
    value: t,
    label: ACTOR_TYPE_LABELS[t],
  }));

  const modeOptions: SelectMenuOption<BypassMode>[] = allowedBypassModesForActor(actorType).map(
    (m) => ({
      value: m,
      label: BYPASS_MODE_LABELS[m],
    }),
  );

  const handleActorTypeChange = (nextType: BypassActorType) => {
    setActorType(nextType);
    setError(null);
    if (nextType === "org_role" || nextType === "repo_role") {
      setActorRef("admin");
    } else {
      setActorRef("");
    }
    if (nextType !== "app" && bypassMode === "exempt") {
      setBypassMode("pull_request_only");
      setExemptReason("");
    }
  };

  const handleAdd = () => {
    const candidate: BypassActor = {
      actor_type: actorType,
      actor_ref: actorRef.trim(),
      bypass_mode: bypassMode,
      ...(bypassMode === "exempt" ? { exempt_reason: exemptReason.trim() } : {}),
    };
    const validationErr = validateBypassActorDraft(scopeType, candidate);
    if (validationErr) {
      setError(validationErr);
      return;
    }
    const exists = actors.some(
      (a) =>
        a.actor_type === candidate.actor_type &&
        a.actor_ref === candidate.actor_ref &&
        a.bypass_mode === candidate.bypass_mode,
    );
    if (exists) {
      setError("This bypass actor is already in the list.");
      return;
    }
    setError(null);
    onChange([...actors, candidate]);
    if (actorType !== "org_role" && actorType !== "repo_role") {
      setActorRef("");
    }
    setExemptReason("");
  };

  const handleRemove = (index: number) => {
    onChange(actors.filter((_, i) => i !== index));
  };

  return (
    <div className="space-y-3" data-testid={testIdPrefix}>
      {actors.length > 0 ? (
        <ul className="space-y-1.5" data-testid={`${testIdPrefix}-list`}>
          {actors.map((actor, idx) => (
            <li
              key={`${actor.actor_type}:${actor.actor_ref}:${actor.bypass_mode}:${idx}`}
              className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle bg-surface-elevated/40 px-2.5 py-1.5 text-xs"
            >
              <div className="flex flex-wrap items-center gap-1.5">
                <Badge variant="neutral">{ACTOR_TYPE_LABELS[actor.actor_type]}</Badge>
                <span className="font-mono text-text-primary">{actor.actor_ref}</span>
                <Badge variant={actor.bypass_mode === "exempt" ? "neutral" : "danger"}>
                  {BYPASS_MODE_LABELS[actor.bypass_mode]}
                </Badge>
                {actor.exempt_reason ? (
                  <span className="text-text-muted">({actor.exempt_reason})</span>
                ) : null}
              </div>
              {!disabled ? (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => handleRemove(idx)}
                  aria-label={`Remove bypass actor ${actor.actor_ref}`}
                >
                  Remove
                </Button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-text-muted">No bypass actors configured.</p>
      )}

      {!disabled ? (
        <div className="space-y-2 rounded-md border border-border-subtle bg-surface-primary/50 p-2.5">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-text-secondary">
                Actor type
              </label>
              <SelectMenu
                ariaLabel="Bypass actor type"
                value={actorType}
                options={actorTypeOptions}
                onChange={handleActorTypeChange}
              />
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-text-secondary">
                Actor reference
              </label>
              {actorType === "org_role" || actorType === "repo_role" ? (
                <SelectMenu
                  ariaLabel="Bypass role reference"
                  value={actorRef || "admin"}
                  options={ROLE_REF_OPTIONS}
                  onChange={setActorRef}
                />
              ) : (
                <input
                  type="text"
                  value={actorRef}
                  onChange={(e) => setActorRef(e.target.value)}
                  placeholder={
                    actorType === "team"
                      ? "team_release_eng"
                      : actorType === "app"
                        ? "app_release_bot"
                        : "usr_alice"
                  }
                  aria-label="Bypass actor reference"
                  className="w-full rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1.5 text-xs text-text-primary focus:border-accent-core focus:outline-none"
                />
              )}
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-text-secondary">
                Bypass mode
              </label>
              <SelectMenu
                ariaLabel="Bypass mode"
                value={bypassMode}
                options={modeOptions}
                onChange={(m) => {
                  setBypassMode(m);
                  if (m !== "exempt") setExemptReason("");
                }}
              />
            </div>
          </div>

          {actorType === "app" && bypassMode === "exempt" ? (
            <div>
              <label className="mb-1 block text-[11px] font-medium text-text-secondary">
                Exempt reason (required for app exemptions)
              </label>
              <input
                type="text"
                value={exemptReason}
                onChange={(e) => setExemptReason(e.target.value)}
                placeholder="Automated release tag signing pipeline"
                aria-label="Exempt reason"
                className="w-full rounded-md border border-border-subtle bg-surface-primary px-2.5 py-1.5 text-xs text-text-primary focus:border-accent-core focus:outline-none"
              />
            </div>
          ) : null}

          {error ? <p className="text-xs text-status-error">{error}</p> : null}

          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] text-text-muted">
              {scopeType === "org"
                ? "Repo roles are disabled on org rulesets. System merge principal is never listed."
                : "Teams must be owned at or above this scope. System merge principal is never listed."}
            </span>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={handleAdd}
              data-testid={`${testIdPrefix}-add-btn`}
            >
              Add actor
            </Button>
          </div>
        </div>
      ) : null}
    </div>
  );
}

export interface ApplyToAllRulesModalProps {
  open: boolean;
  onClose: () => void;
  rules: GateRulesetRule[];
  defaultBypassCount: number;
  onConfirm: (keepPinnedRuleTypes: Set<string>) => void;
}

export function ApplyToAllRulesModal({
  open,
  onClose,
  rules,
  defaultBypassCount,
  onConfirm,
}: ApplyToAllRulesModalProps) {
  const highRiskRules = rules.filter((r) => HIGH_RISK_RULE_TYPES.has(r.rule_type));
  const [keepPinned, setKeepPinned] = useState<Set<string>>(
    () => new Set(highRiskRules.map((r) => r.rule_type)),
  );

  useEffect(() => {
    if (open) {
      setKeepPinned(
        new Set(rules.filter((r) => HIGH_RISK_RULE_TYPES.has(r.rule_type)).map((r) => r.rule_type)),
      );
    }
  }, [open, rules]);

  const togglePin = (ruleType: string) => {
    setKeepPinned((prev) => {
      const next = new Set(prev);
      if (next.has(ruleType)) {
        next.delete(ruleType);
      } else {
        next.add(ruleType);
      }
      return next;
    });
  };

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Apply default bypass list to all rules?"
      titleVariant={highRiskRules.length > 0 ? "danger" : "default"}
      size="md"
      placement="center"
      footer={
        <div className="flex items-center justify-end gap-2">
          <Button type="button" variant="secondary" onClick={onClose}>
            Cancel
          </Button>
          <Button
            type="button"
            variant={highRiskRules.length > 0 ? "danger" : "primary"}
            onClick={() => {
              onConfirm(keepPinned);
              onClose();
            }}
            data-testid="confirm-apply-all-rules-btn"
          >
            Apply to rules
          </Button>
        </div>
      }
    >
      <div className="space-y-3 text-sm" data-testid="apply-all-rules-dialog">
        {highRiskRules.length > 0 ? (
          <AlertBanner variant="error">
            High-risk rules ({highRiskRules.map((r) => r.rule_type).join(", ")}) are enabled in
            this ruleset. Allowing bypasses on deletion, force pushes, or signature checks can
            expose protected history. Keep them pinned unless explicitly required.
          </AlertBanner>
        ) : null}

        <p className="text-xs text-text-secondary">
          This sets selected rules to <span className="font-mono">inherit</span> the ruleset
          default bypass list ({defaultBypassCount}{" "}
          {defaultBypassCount === 1 ? "actor" : "actors"}).
        </p>

        <ul className="space-y-1.5">
          {rules.map((rule) => {
            const isHighRisk = HIGH_RISK_RULE_TYPES.has(rule.rule_type);
            const isPinned = keepPinned.has(rule.rule_type);
            return (
              <li
                key={rule.id ?? rule.rule_type}
                className="flex items-center justify-between gap-2 rounded-md border border-border-subtle px-2.5 py-1.5 text-xs"
              >
                <div className="flex items-center gap-2">
                  <span className="font-medium text-text-primary">
                    {ruleLabel(rule.rule_type)}
                  </span>
                  <span className="font-mono text-[11px] text-text-muted">
                    ({rule.rule_type})
                  </span>
                  {isHighRisk ? <Badge variant="danger">High risk</Badge> : null}
                </div>
                {isHighRisk ? (
                  <label className="inline-flex items-center gap-1.5 text-[11px] text-text-secondary">
                    <input
                      type="checkbox"
                      checked={isPinned}
                      onChange={() => togglePin(rule.rule_type)}
                    />
                    Keep pinned ({rule.bypass_policy ?? "none"})
                  </label>
                ) : (
                  <Badge variant="neutral">Will inherit</Badge>
                )}
              </li>
            );
          })}
        </ul>
      </div>
    </ModalDialog>
  );
}
