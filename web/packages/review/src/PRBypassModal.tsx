import { useEffect, useState } from "react";
import {
  AlertBanner,
  ApiError,
  Badge,
  Button,
  ModalDialog,
  ResponsiveDrawer,
  type EvaluatedRuleResult,
  type EvaluatedRulesetResult,
  type RulesetEvaluationOutcome,
  type ViewerBypassAuthority,
} from "@stravin/ui";
import { formatRuleTypeLabel, formatScopeProvenance } from "./PRMergeRequirementsChecklist";

export const MAX_BYPASS_REASON_CHARS = 1000;

export type BypassActionKind = "merge_now" | "enqueue";

export interface FailingActiveRule {
  ruleset: EvaluatedRulesetResult;
  rule: EvaluatedRuleResult;
}

export interface BypassEligibilitySummary {
  failingRules: FailingActiveRule[];
  nonQueueFailingRules: FailingActiveRule[];
  failingMergeQueueRule: FailingActiveRule | null;
  hasActiveMergeQueue: boolean;
  bypassFeatureVisible: boolean;
  canBypassDirectMerge: boolean;
  canBypassAndEnqueue: boolean;
  canBypassQueueAndMergeNow: boolean;
  canOpenBypassModal: boolean;
  blockingRules: FailingActiveRule[];
  modalRules: FailingActiveRule[];
  confirmPhrase: string;
}

export interface BypassSubmitPayload {
  action: BypassActionKind;
  bypassRuleIds: string[];
  acknowledgedRuleIds: string[];
  bypassReason: string;
  evaluatedPolicyDigest: string;
}

export interface PRBypassModalProps {
  open: boolean;
  onClose: () => void;
  evaluation: RulesetEvaluationOutcome;
  headCommitOid: string;
  prNumber: number;
  onSubmit: (payload: BypassSubmitPayload) => Promise<void>;
  onRefreshEvaluation: () => Promise<void>;
}

export function formatBypassConfirmPhrase(ruleCount: number): string {
  return ruleCount === 1 ? "bypass 1 rule" : `bypass ${ruleCount} rules`;
}

export function formatBypassAuthority(authority?: ViewerBypassAuthority | null): string | null {
  if (!authority) return null;
  const modeLabel =
    authority.bypass_mode === "pull_request_only"
      ? "PR only"
      : authority.bypass_mode === "exempt"
        ? "Exempt"
        : "Always";

  let actorLabel: string;
  switch (authority.actor_type) {
    case "org_role":
      actorLabel = `org ${authority.actor_ref}`;
      break;
    case "repo_role":
      actorLabel = `repo ${authority.actor_ref}`;
      break;
    case "team":
      actorLabel = authority.actor_ref.startsWith("@")
        ? authority.actor_ref
        : `@${authority.actor_ref}`;
      break;
    case "user":
      actorLabel = `user ${authority.actor_ref}`;
      break;
    case "app":
      actorLabel = `app ${authority.actor_ref}`;
      break;
    default:
      actorLabel = authority.actor_ref;
      break;
  }
  return `via ${actorLabel} (${modeLabel})`;
}

export function formatRuleAuthorityCopy(entry: FailingActiveRule): string {
  const ruleLabel = formatRuleTypeLabel(entry.rule.rule_type);
  const authority = formatBypassAuthority(entry.rule.viewer_bypass_authority);
  if (authority) {
    return `${entry.ruleset.name} · ${ruleLabel} — ${authority}`;
  }
  return `${entry.ruleset.name} · ${ruleLabel}`;
}

export function formatDisabledBypassExplanation(entry: FailingActiveRule): string {
  const scope = formatScopeProvenance(entry.ruleset);
  const ruleLabel = formatRuleTypeLabel(entry.rule.rule_type);
  const contactScope = entry.ruleset.scope_path || entry.ruleset.scope_id || "organization";
  const reason = entry.rule.not_bypassable_reason;

  if (reason === "BYPASS_DISALLOWED_FOR_AUTHOR") {
    return `Not bypassable: ${scope.label} · ${entry.ruleset.name} · ${ruleLabel} (PR author, initiator, or last pusher cannot bypass).`;
  }
  if (reason === "RULE_NON_BYPASSABLE") {
    return `Not bypassable: ${scope.label} · ${entry.ruleset.name} · ${ruleLabel} (non-bypassable rule). Contact ${contactScope} admins.`;
  }
  if (reason === "ACTOR_NOT_AUTHORIZED") {
    return `Not bypassable: ${scope.label} · ${entry.ruleset.name} · ${ruleLabel} (outside your bypass scope). Contact ${contactScope} admins.`;
  }
  return `Not bypassable: ${scope.label} · ${entry.ruleset.name} · ${ruleLabel}. Contact ${contactScope} admins.`;
}

export function analyzeBypassEligibility(
  evaluation: RulesetEvaluationOutcome | null | undefined,
): BypassEligibilitySummary {
  const empty: BypassEligibilitySummary = {
    failingRules: [],
    nonQueueFailingRules: [],
    failingMergeQueueRule: null,
    hasActiveMergeQueue: false,
    bypassFeatureVisible: false,
    canBypassDirectMerge: false,
    canBypassAndEnqueue: false,
    canBypassQueueAndMergeNow: false,
    canOpenBypassModal: false,
    blockingRules: [],
    modalRules: [],
    confirmPhrase: formatBypassConfirmPhrase(0),
  };
  if (!evaluation) return empty;

  const failingRules: FailingActiveRule[] = [];
  let hasActiveMergeQueue = false;
  let failingMergeQueueRule: FailingActiveRule | null = null;

  for (const rs of evaluation.rulesets ?? []) {
    if (rs.enforcement !== "active") continue;
    for (const rule of rs.rules ?? []) {
      if (rule.rule_type === "merge_queue") {
        hasActiveMergeQueue = true;
      }
      if (rule.result === "FAIL") {
        const entry: FailingActiveRule = { ruleset: rs, rule };
        failingRules.push(entry);
        if (rule.rule_type === "merge_queue") {
          failingMergeQueueRule = entry;
        }
      }
    }
  }

  if (failingRules.length === 0) {
    return { ...empty, hasActiveMergeQueue };
  }

  const bypassFeatureVisible = failingRules.some(
    ({ rule }) =>
      rule.viewer_can_bypass ||
      (Boolean(rule.not_bypassable_reason) && rule.not_bypassable_reason !== "BYPASS_NOT_ENABLED"),
  );

  const nonQueueFailingRules = failingRules.filter((e) => e.rule.rule_type !== "merge_queue");
  const allNonQueueBypassable = nonQueueFailingRules.every((e) => e.rule.viewer_can_bypass);

  const canBypassDirectMerge = !hasActiveMergeQueue && failingRules.every((e) => e.rule.viewer_can_bypass);
  const canBypassAndEnqueue =
    hasActiveMergeQueue && nonQueueFailingRules.length > 0 && allNonQueueBypassable;
  const canBypassQueueAndMergeNow =
    hasActiveMergeQueue &&
    Boolean(failingMergeQueueRule?.rule.viewer_can_bypass) &&
    allNonQueueBypassable;

  const canOpenBypassModal = canBypassDirectMerge || canBypassAndEnqueue || canBypassQueueAndMergeNow;

  let blockingRules: FailingActiveRule[] = [];
  if (!canOpenBypassModal) {
    if (hasActiveMergeQueue && nonQueueFailingRules.length > 0) {
      blockingRules = nonQueueFailingRules.filter((e) => !e.rule.viewer_can_bypass);
    } else {
      blockingRules = failingRules.filter((e) => !e.rule.viewer_can_bypass);
    }
  }

  let modalRules: FailingActiveRule[] = failingRules;
  if (hasActiveMergeQueue && canBypassAndEnqueue && !canBypassQueueAndMergeNow) {
    modalRules = nonQueueFailingRules;
  }

  return {
    failingRules,
    nonQueueFailingRules,
    failingMergeQueueRule,
    hasActiveMergeQueue,
    bypassFeatureVisible,
    canBypassDirectMerge,
    canBypassAndEnqueue,
    canBypassQueueAndMergeNow,
    canOpenBypassModal,
    blockingRules,
    modalRules,
    confirmPhrase: formatBypassConfirmPhrase(modalRules.length),
  };
}

function useIsMobileViewport(): boolean {
  const [isMobile, setIsMobile] = useState(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return false;
    }
    return window.matchMedia("(max-width: 767px)").matches;
  });

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return;
    }
    const mq = window.matchMedia("(max-width: 767px)");
    const onChange = (event: MediaQueryListEvent) => setIsMobile(event.matches);
    setIsMobile(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  return isMobile;
}

function isPolicyDigestStaleError(err: unknown): boolean {
  if (err instanceof ApiError) {
    return err.status === 409 && (err.code === "POLICY_DIGEST_STALE" || !err.code);
  }
  return false;
}

export function PRBypassModal({
  open,
  onClose,
  evaluation,
  headCommitOid,
  prNumber,
  onSubmit,
  onRefreshEvaluation,
}: PRBypassModalProps) {
  const isMobile = useIsMobileViewport();
  const [reason, setReason] = useState("");
  const [confirmText, setConfirmText] = useState("");
  const [submittingAction, setSubmittingAction] = useState<BypassActionKind | null>(null);
  const [staleNotice, setStaleNotice] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  const summary = analyzeBypassEligibility(evaluation);
  const digest = evaluation.evaluated_policy_digest;
  const shortDigest = digest ? digest.slice(0, 16) : "";
  const shortHead = headCommitOid ? headCommitOid.slice(0, 7) : "";

  // Reset confirmation whenever the modal opens/closes or the evaluated policy digest changes.
  useEffect(() => {
    if (!open) {
      setReason("");
      setConfirmText("");
      setStaleNotice(false);
      setSubmitError(null);
      setSubmittingAction(null);
    }
  }, [open]);

  useEffect(() => {
    setConfirmText("");
  }, [digest]);

  const trimmedReason = reason.trim();
  const reasonTooLong = reason.length > MAX_BYPASS_REASON_CHARS;
  const reasonValid = trimmedReason.length > 0 && !reasonTooLong;
  const confirmValid = confirmText.trim() === summary.confirmPhrase;
  const canConfirm =
    summary.canOpenBypassModal &&
    summary.modalRules.length > 0 &&
    reasonValid &&
    confirmValid &&
    submittingAction === null;

  const executeBypass = async (action: BypassActionKind) => {
    if (!canConfirm) return;
    setSubmittingAction(action);
    setSubmitError(null);
    setStaleNotice(false);

    const targetRules =
      action === "enqueue" ? summary.nonQueueFailingRules : summary.failingRules;
    const ruleIds = targetRules.map((e) => e.rule.rule_id);

    try {
      await onSubmit({
        action,
        bypassRuleIds: ruleIds,
        acknowledgedRuleIds: ruleIds,
        bypassReason: trimmedReason,
        evaluatedPolicyDigest: digest,
      });
      onClose();
    } catch (err) {
      if (isPolicyDigestStaleError(err)) {
        setConfirmText("");
        setStaleNotice(true);
        try {
          await onRefreshEvaluation();
        } catch {
          // Keep stale notice visible even if background refresh fails.
        }
      } else {
        setSubmitError(err instanceof Error ? err.message : "Failed to execute rule bypass");
      }
    } finally {
      setSubmittingAction(null);
    }
  };

  const ruleCount = summary.modalRules.length;
  const actionVerb =
    summary.hasActiveMergeQueue && !summary.canBypassQueueAndMergeNow ? "enqueue" : "merge";

  const body = (
    <div className="space-y-4 text-xs" data-testid="bypass-modal-content">
      <AlertBanner variant="error" data-testid="bypass-modal-warning-banner">
        You&apos;re about to {actionVerb} PR #{prNumber} without meeting {ruleCount} required{" "}
        {ruleCount === 1 ? "rule" : "rules"}. This is recorded and your org owners are alerted.
      </AlertBanner>

      {staleNotice && (
        <AlertBanner variant="warning" data-testid="bypass-stale-policy-banner">
          Requirements changed. Review the updated list and re-confirm before bypassing.
        </AlertBanner>
      )}

      {submitError && (
        <AlertBanner variant="error" data-testid="bypass-submit-error">
          {submitError}
        </AlertBanner>
      )}

      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-text-primary">
            Failing rules to bypass ({ruleCount})
          </h3>
          <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-text-muted">
            {shortDigest && (
              <span
                data-testid="bypass-modal-digest"
                title={`Evaluated policy digest: ${digest}`}
              >
                {shortDigest}
              </span>
            )}
            {shortHead && (
              <span data-testid="bypass-modal-head-oid" title={`Head commit: ${headCommitOid}`}>
                @ {shortHead}
              </span>
            )}
          </div>
        </div>

        <ul
          data-testid="bypass-modal-rules-list"
          className="divide-y divide-border-subtle rounded-lg border border-danger-fg/35 bg-danger-subtle/20"
        >
          {summary.modalRules.map((entry) => {
            const scope = formatScopeProvenance(entry.ruleset);
            const authority = formatBypassAuthority(entry.rule.viewer_bypass_authority);
            return (
              <li
                key={`${entry.ruleset.ruleset_id}:${entry.rule.rule_id}`}
                data-testid={`bypass-modal-rule-${entry.rule.rule_id}`}
                className="space-y-1 px-3 py-2.5"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                    <span className="font-semibold text-text-primary">
                      {formatRuleTypeLabel(entry.rule.rule_type)}
                    </span>
                    <span className="text-text-muted">· {entry.ruleset.name}</span>
                    <Badge variant="neutral" title={scope.tooltip}>
                      {scope.label}
                    </Badge>
                  </div>
                  <Badge variant="danger">Bypass</Badge>
                </div>
                {authority && (
                  <p className="text-[11px] text-text-muted">
                    {formatRuleAuthorityCopy(entry)}
                  </p>
                )}
              </li>
            );
          })}
        </ul>

        {summary.hasActiveMergeQueue && !summary.canBypassQueueAndMergeNow && (
          <p
            data-testid="bypass-queue-enforced-note"
            className="text-[11px] text-text-muted"
          >
            Merge queue remains enforced — speculative CI will run before landing.
          </p>
        )}
      </div>

      <div className="space-y-1.5">
        <div className="flex items-center justify-between gap-2">
          <label htmlFor="bypass-reason-textarea" className="font-semibold text-text-primary">
            Bypass reason <span className="text-danger-fg">*</span>
          </label>
          <span
            data-testid="bypass-reason-counter"
            className={`font-mono text-[11px] ${
              reasonTooLong ? "font-semibold text-danger-fg" : "text-text-muted"
            }`}
          >
            {reason.length} / {MAX_BYPASS_REASON_CHARS.toLocaleString()}
          </span>
        </div>
        <textarea
          id="bypass-reason-textarea"
          data-testid="bypass-reason-input"
          rows={3}
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          disabled={submittingAction !== null}
          placeholder="Explain why these required rules must be bypassed (recorded verbatim in Rule Insights)…"
          aria-invalid={reasonTooLong}
          className={`w-full rounded-md border bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted focus:outline-none focus:ring-2 ${
            reasonTooLong
              ? "border-danger-fg focus:ring-danger-fg/40"
              : "border-border-subtle focus:border-danger-fg/60 focus:ring-danger-fg/30"
          }`}
        />
        {reasonTooLong && (
          <p role="alert" className="text-[11px] text-danger-fg">
            Bypass reason must be {MAX_BYPASS_REASON_CHARS} characters or fewer.
          </p>
        )}
      </div>

      <div className="space-y-1.5">
        <label htmlFor="bypass-confirm-input" className="block font-semibold text-text-primary">
          Type{" "}
          <code
            data-testid="bypass-confirm-phrase"
            className="rounded border border-danger-fg/40 bg-danger-subtle px-1.5 py-0.5 font-mono text-[11px] text-danger-fg"
          >
            {summary.confirmPhrase}
          </code>{" "}
          to confirm
        </label>
        <input
          id="bypass-confirm-input"
          data-testid="bypass-confirm-input"
          type="text"
          value={confirmText}
          onChange={(e) => setConfirmText(e.target.value)}
          disabled={submittingAction !== null}
          placeholder={summary.confirmPhrase}
          autoComplete="off"
          spellCheck={false}
          className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary placeholder:text-text-muted focus:border-danger-fg/60 focus:outline-none focus:ring-2 focus:ring-danger-fg/30"
        />
      </div>
    </div>
  );

  const footer = (
    <div className="flex flex-wrap items-center justify-end gap-2">
      <Button
        size="sm"
        variant="secondary"
        disabled={submittingAction !== null}
        onClick={onClose}
      >
        Cancel
      </Button>
      {summary.hasActiveMergeQueue ? (
        <>
          {summary.canBypassAndEnqueue && (
            <Button
              size="sm"
              variant="danger"
              data-testid="bypass-confirm-enqueue"
              disabled={!canConfirm}
              onClick={() => void executeBypass("enqueue")}
            >
              {submittingAction === "enqueue"
                ? "Enqueuing…"
                : "Bypass and add to queue"}
            </Button>
          )}
          {summary.canBypassQueueAndMergeNow && (
            <Button
              size="sm"
              variant="danger"
              data-testid="bypass-confirm-merge-now"
              disabled={!canConfirm}
              onClick={() => void executeBypass("merge_now")}
            >
              {submittingAction === "merge_now"
                ? "Merging…"
                : "Bypass queue and merge now"}
            </Button>
          )}
        </>
      ) : (
        <Button
          size="sm"
          variant="danger"
          data-testid="bypass-confirm-merge-now"
          disabled={!canConfirm}
          onClick={() => void executeBypass("merge_now")}
        >
          {submittingAction === "merge_now" ? "Merging…" : "Bypass and merge now"}
        </Button>
      )}
    </div>
  );

  if (isMobile) {
    return (
      <ResponsiveDrawer open={open} onClose={onClose} title="Break-glass rule bypass">
        <div className="space-y-4">
          {body}
          <div className="border-t border-border-subtle pt-3">{footer}</div>
        </div>
      </ResponsiveDrawer>
    );
  }

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Break-glass rule bypass"
      titleVariant="danger"
      size="md"
      placement="center"
      footer={footer}
    >
      {body}
    </ModalDialog>
  );
}
