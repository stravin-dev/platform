export const CSRF_COOKIE_NAME = "stravin_csrf";
export const CSRF_HEADER_NAME = "X-CSRF-Token";

const MUTATING_METHODS = new Set(["POST", "PUT", "PATCH", "DELETE"]);

export interface ApiErrorBody {
  code?: string;
  error?: string;
  evaluated_policy_digest?: string;
  blocking_rule_ids?: string[];
  unmet_requirements?: UnmetRequirement[];
  [key: string]: unknown;
}

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly body?: ApiErrorBody;

  constructor(status: number, message: string, code?: string, body?: ApiErrorBody) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.body = body;
  }
}

export interface SessionUser {
  authenticated: boolean;
  session_id?: string;
  tenant_id?: string;
  user_id?: string;
  username?: string;
  email?: string;
  avatar_url?: string;
  role?: string;
  expires_at?: string;
  csrf_token?: string;
}

export interface Principal {
  id: string;
  tenant_id: string;
  username: string;
  email: string;
  email_verified: boolean;
  active: boolean;
  rev_epoch: number;
  created_at: string;
  updated_at: string;
}

export interface SessionInfo {
  id: string;
  tenant_id: string;
  principal_id: string;
  expires_at: string;
  revoked_at?: string;
  created_at: string;
}

export interface LoginResponse {
  principal: Principal;
  session: SessionInfo;
  csrf_token?: string;
}

export interface PasskeyBeginResponse {
  challenge: string;
  rp_id: string;
  rp_origin: string;
  expires_at: string;
  allow_credential_ids?: string[];
}

export interface PasskeyCredential {
  id: string;
  tenant_id: string;
  principal_id: string;
  credential_id: string;
  sign_count: number;
  name: string;
  created_at: string;
}

export interface SSHPublicKey {
  id: string;
  tenant_id: string;
  principal_id: string;
  title: string;
  algorithm: string;
  fingerprint: string;
  public_key_material: string;
  signing_enabled: boolean;
  created_at: string;
}

export interface GPGPublicKey {
  id: string;
  tenant_id: string;
  principal_id: string;
  key_id: string;
  fingerprint: string;
  algorithm: string;
  emails: string[];
  armored_key: string;
  created_at: string;
}

export interface PersonalAccessToken {
  id: string;
  tenant_id: string;
  principal_id: string;
  name: string;
  token_prefix: string;
  scopes: string[];
  expires_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface CreatePATResponse {
  token: PersonalAccessToken;
  plaintext_secret: string;
}

export type PRState = "OPEN" | "DRAFT" | "MERGED" | "CLOSED";
export type StackMergeMode = "FULL_STACK_ATOMIC" | "BOTTOM_UP_CASCADE";
export type ReviewDecision = "APPROVED" | "CHANGES_REQUESTED" | "COMMENTED";
export type SignatureStatus =
  | "VERIFIED"
  | "UNVERIFIED"
  | "INVALID_SIGNATURE"
  | "UNKNOWN_KEY"
  | "KEY_EXPIRED"
  | "EMAIL_MISMATCH";

export type PRReviewerKind = "user" | "team";

export interface PRReviewer {
  kind: PRReviewerKind;
  id: string;
  slug: string;
  display_name?: string;
  avatar_url?: string;
}

export interface PRAssignee {
  id: string;
  username: string;
  display_name?: string;
  avatar_url?: string;
}

export interface RepoLabel {
  name: string;
  color: string;
  description?: string;
}

export interface AssignableUser {
  id: string;
  username: string;
  display_name?: string;
  avatar_url?: string;
  role: string;
}

export interface AssignableTeam {
  id: string;
  org_id: string;
  org_full_path?: string;
  slug: string;
  name: string;
  description?: string;
  role: string;
}

export interface RepoAssignableResponse {
  users: AssignableUser[];
  teams: AssignableTeam[];
}

export interface RepoLabelsResponse {
  labels: RepoLabel[];
}

export interface PullRequest {
  id: string;
  tenant_id: string;
  repo_id: string;
  number: number;
  title: string;
  description: string;
  author_id: string;
  author_username?: string;
  review_state_rev?: number;
  source_branch: string;
  target_branch: string;
  head_commit_oid: string;
  base_commit_oid: string;
  object_format: string;
  state: PRState;
  stack_id?: string;
  parent_pull_request_id?: string;
  stack_position?: number;
  stack_merge_mode: StackMergeMode;
  needs_rebase: boolean;
  head_signature_status: SignatureStatus;
  reviewers?: PRReviewer[];
  assignees?: PRAssignee[];
  labels?: RepoLabel[];
  comment_count?: number;
  created_at: string;
  updated_at: string;
}

export interface PullRequestDetailResponse {
  pull_request: PullRequest;
  stack_members: PullRequest[];
}

export interface RecentPullRequest extends PullRequest {
  repo_full_name: string;
  owner_slug: string;
  repo_name: string;
}

export interface PublicOrganizationSummary {
  id: string;
  slug: string;
  full_path: string;
  display_name: string;
  description: string;
  avatar_url?: string;
}

export interface PublicUserSummary {
  username: string;
  display_name: string;
  bio: string;
  avatar_url?: string;
}

export interface DashboardResponse {
  authenticated: boolean;
  repositories: RepositoryItem[];
  pull_requests: RecentPullRequest[];
  organizations: UserOrgSummary[];
  public_repositories?: RepositoryItem[];
  public_organizations: PublicOrganizationSummary[];
  public_users: PublicUserSummary[];
}

export type SearchCategory =
  | "code"
  | "prs"
  | "actions"
  | "repos"
  | "commits"
  | "orgs"
  | "users";

export interface ParsedSearchQualifiers {
  text: string;
  repo?: string;
  org?: string;
  lang?: string;
  path?: string;
  branch?: string;
  state?: string;
  status?: string;
  type?: string;
}

export interface UnifiedSearchCounts {
  code: number;
  pull_requests: number;
  actions: number;
  repositories: number;
  commits: number;
  organizations: number;
  users: number;
}

export interface SearchCommit {
  repo_full_name: string;
  owner_slug: string;
  repo_name: string;
  oid: string;
  short_oid: string;
  subject: string;
  author_name: string;
  author_email?: string;
  author_time: string;
}

export interface SearchOrganization {
  id: string;
  slug: string;
  full_path: string;
  display_name: string;
  description: string;
  avatar_url?: string;
}

export interface UnifiedSearchResponse {
  query: string;
  parsed: ParsedSearchQualifiers;
  took_ms: number;
  counts: UnifiedSearchCounts;
  code: CodeSearchHit[];
  pull_requests: RecentPullRequest[];
  actions: WorkflowRun[];
  repositories: RepositoryItem[];
  commits: SearchCommit[];
  organizations: SearchOrganization[];
  users: PublicUserSummary[];
}

export interface ReviewItem {
  id: string;
  tenant_id: string;
  pull_request_id: string;
  reviewer_id: string;
  reviewer_username?: string;
  decision: ReviewDecision;
  summary: string;
  created_at: string;
}

export interface InlineComment {
  id: string;
  tenant_id: string;
  pull_request_id: string;
  thread_id: string;
  author_id: string;
  author_username?: string;
  file_path: string;
  line_number: number;
  commit_oid: string;
  body: string;
  hidden_reason?: string;
  resolved: boolean;
  resolved_by?: string;
  resolved_by_username?: string;
  resolved_at?: string;
  outdated: boolean;
  created_at: string;
  updated_at?: string;
}

export interface ThreadResolutionResponse {
  thread_id?: string;
  resolved: boolean;
  updated?: number;
  resolved_by?: string;
  resolved_by_username?: string;
  resolved_at?: string;
}

export interface CommitSignature {
  id: string;
  tenant_id: string;
  repo_id: string;
  commit_oid: string;
  status: SignatureStatus;
  signer_principal_id?: string;
  key_fingerprint?: string;
  verified_at: string;
}

export interface BackendDiffLine {
  kind: string;
  content: string;
  old_line?: number;
  new_line?: number;
}

export interface BackendDiffHunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  header: string;
  lines: BackendDiffLine[];
}

export interface BackendDiffFile {
  path: string;
  old_path?: string;
  change_kind: string;
  mime_type: string;
  is_binary: boolean;
  old_blob_oid?: string;
  new_blob_oid?: string;
  old_size_bytes: number;
  new_size_bytes: number;
  additions: number;
  deletions: number;
  hunks: BackendDiffHunk[];
  unified_patch?: string;
  patch_truncated?: boolean;
}

export interface PullRequestDiffOptions {
  commit?: string;
  baseOid?: string;
  headOid?: string;
}

export interface BackendDiffResponse {
  base_oid: string;
  head_oid: string;
  merge_base_oid?: string;
  files: BackendDiffFile[];
  next_page_token?: string;
}

export interface MergePRResult {
  merged_prs: PullRequest[];
  retargeted_prs?: PullRequest[];
  merge_mode: StackMergeMode;
}

// --- Run (Actions & Workflows) Types ---

export type RunStatus = "QUEUED" | "IN_PROGRESS" | "COMPLETED" | "CANCELLED";
export type JobStatus = "QUEUED" | "LEASED" | "IN_PROGRESS" | "COMPLETED" | "CANCELLED";
export type RunConclusion =
  | ""
  | "SUCCESS"
  | "FAILURE"
  | "CANCELLED"
  | "TIMED_OUT"
  | "SKIPPED"
  | "NEUTRAL"
  | "INFRA_ERROR"
  | "EXTERNAL_INFRA_ERROR";

export interface WorkflowRun {
  id: string;
  tenant_id: string;
  repo_id: string;
  workflow_path: string;
  workflow_name: string;
  trigger_event: string;
  ref_name: string;
  base_ref_name?: string;
  default_ref_name?: string;
  commit_oid: string;
  tree_oid: string;
  app_id?: string;
  policy_version?: string;
  status: RunStatus;
  conclusion: RunConclusion;
  temporal_workflow_id: string;
  temporal_run_id: string;
  actor_id: string;
  run_number?: number;
  commit_title?: string;
  actor_name?: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  updated_at: string;
}

export interface WorkflowJob {
  id: string;
  tenant_id: string;
  run_id: string;
  repo_id: string;
  job_key: string;
  name: string;
  runner_pool: string;
  region?: string;
  labels?: string[];
  needs?: string[];
  matrix?: Record<string, string>;
  status: JobStatus;
  conclusion: RunConclusion;
  attempt: number;
  outputs?: Record<string, string>;
  reused_from_tree_oid?: boolean;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  updated_at: string;
}

export interface LogChunk {
  sequence: number;
  step_id: string;
  data: string;
  timestamp: string;
}

export interface SecretMetadata {
  id: string;
  tenant_id?: string;
  scope: "org" | "repo";
  scope_id: string;
  name: string;
  created_at: string;
  updated_at: string;
}

export interface RunArtifact {
  artifact_id: string;
  tenant_id: string;
  repo_id: string;
  run_id: string;
  job_id: string;
  name: string;
  archive_format: string;
  status: string;
  archive_sha256: string;
  total_bytes: number;
  file_count: number;
  expires_at: string;
  created_at: string;
}

// --- Gate (Merge Queue & Branch Protection) Types ---

export type QueuePriority = "low" | "normal" | "high" | "emergency";
export type QueueEntryState = "QUEUED" | "TESTING" | "MERGED" | "EVICTED";
export type BatchState = "BUILDING" | "PASSED" | "FAILED" | "CANCELLED";

export interface RequiredCheck {
  check_name: string;
  app_id: string;
}

export interface BranchPolicy {
  id?: string;
  tenant_id?: string;
  repo_id: string;
  branch_pattern: string;
  policy_version?: string;
  require_signed_commits: boolean;
  require_linear_history: boolean;
  required_approvals: number;
  required_checks: RequiredCheck[];
  allowed_app_ids?: string[];
  allow_tree_oid_reuse: boolean;
  merge_queue_enabled: boolean;
  default_stack_merge_mode: StackMergeMode;
  max_batch_size: number;
  timeout_seconds?: number;
  max_infra_retries?: number;
  created_at?: string;
  updated_at?: string;
}

export interface MergeQueueEntry {
  id: string;
  tenant_id: string;
  repo_id: string;
  target_branch: string;
  pull_request_id: string;
  stack_id?: string;
  stack_merge_mode: StackMergeMode;
  head_commit_oid: string;
  tree_oid?: string;
  speculative_batch_id?: string;
  policy_version: string;
  priority: QueuePriority;
  position: number;
  state: QueueEntryState;
  infra_retry_count: number;
  eviction_reason?: string;
  enqueued_by: string;
  enqueued_at: string;
  updated_at: string;
}

export interface SpeculativeBatch {
  id: string;
  tenant_id: string;
  repo_id: string;
  target_branch: string;
  policy_version: string;
  base_commit_oid: string;
  speculative_ref: string;
  speculative_commit_oid: string;
  speculative_tree_oid: string;
  batch_run_id?: string;
  state: BatchState;
  temporal_workflow_id?: string;
  queue_entry_ids?: string[];
  reused_checks?: string[];
  scheduled_checks?: string[];
  created_at: string;
  updated_at: string;
}

export interface QueueStatus {
  repo_id: string;
  target_branch: string;
  paused: boolean;
  pause_reason?: string;
  entries: MergeQueueEntry[];
  active_batches: SpeculativeBatch[];
}

export interface UnmetRequirement {
  code: string;
  message: string;
  check_name?: string;
  app_id?: string;
}

export interface PolicyEvaluationResult {
  eligible: boolean;
  policy_version: string;
  unmet_requirements?: UnmetRequirement[];
}

export type RulesetScopeType = "org" | "repo";
export type RulesetCategory = "branch" | "tag" | "push";
export type RulesetEnforcement = "active" | "evaluate" | "disabled";
export type RuleResult = "PASS" | "FAIL" | "BYPASSED" | "EXEMPT";
export type EnforcedResult = "PASSED" | "FAILED" | "BYPASSED" | "EXEMPT";
export type ShadowResult = "NONE" | "EVALUATE_PASSED" | "EVALUATE_FAILED";

export type GateRuleType =
  | "creation"
  | "update"
  | "pull_request_approvals"
  | "code_owners_review"
  | "required_status_checks"
  | "require_conversation_resolution"
  | "allowed_merge_methods"
  | "merge_queue"
  | "deletion"
  | "non_fast_forward"
  | "required_linear_history"
  | "required_signatures"
  | "required_signoff"
  | "commit_message_pattern"
  | "commit_author_email_pattern"
  | "committer_email_pattern"
  | "branch_name_pattern"
  | "tag_name_pattern"
  | "file_path_restriction"
  | "max_file_path_length"
  | "file_extension_restriction"
  | "max_file_size"
  | "required_deployments"
  | "code_scanning"
  | (string & {});

export interface RuleUnmetRequirement {
  code: string;
  needed?: number;
  detail: string;
}

export interface IgnoredApproval {
  actor_id: string;
  reason: string;
}

export interface QualifyingApprover {
  actor_id: string;
  actor_kind: string;
  role_at_evaluation: string;
}

export interface ViewerBypassAuthority {
  actor_type: string;
  actor_ref: string;
  bypass_mode: string;
}

export interface EvaluatedRuleResult {
  rule_id: string;
  rule_type: GateRuleType;
  result: RuleResult;
  approvers?: QualifyingApprover[];
  unmet_requirements?: RuleUnmetRequirement[];
  ignored_approvals?: IgnoredApproval[];
  viewer_can_bypass: boolean;
  viewer_bypass_authority?: ViewerBypassAuthority;
  not_bypassable_reason?: string | null;
}

export interface EvaluatedRulesetResult {
  ruleset_id: string;
  name: string;
  scope_type: RulesetScopeType;
  scope_id: string;
  scope_path?: string;
  category: RulesetCategory;
  enforcement: RulesetEnforcement;
  policy_version: number;
  rules: EvaluatedRuleResult[];
}

export interface CollapsedRequirement {
  requirement: string;
  result: RuleResult;
  sources: string[];
}

export interface RulesetEvaluationOutcome {
  evaluated_policy_digest: string;
  base_oid: string;
  head_oid: string;
  mergeable: boolean;
  eligible: boolean;
  enforced_result: EnforcedResult;
  shadow_result: ShadowResult;
  failing_rule_ids?: string[];
  rulesets: EvaluatedRulesetResult[];
  requirements: CollapsedRequirement[];
  unmet_requirements?: UnmetRequirement[];
}

export interface EvaluatePRPoliciesInput {
  repo_id: string;
  pr_id: string;
  target_ref: string;
  base_oid: string;
  head_oid: string;
  review_state_rev: number;
  merge_method?: string;
  is_queue_land?: boolean;
}

export type BypassPolicy = "inherit" | "override" | "none";
export type BypassActorType = "org_role" | "repo_role" | "team" | "user" | "app";
export type BypassMode = "always" | "pull_request_only" | "exempt";

export interface BypassActor {
  actor_type: BypassActorType;
  actor_ref: string;
  bypass_mode: BypassMode;
  exempt_reason?: string;
}

export interface PropertyFilter {
  name: string;
  values: string[];
  negate?: boolean;
}

export interface RepoSelector {
  match_all?: boolean;
  repo_ids?: string[];
  excluded_repo_ids?: string[];
  include_paths?: string[];
  exclude_paths?: string[];
  properties?: PropertyFilter[];
}

export interface RefSelector {
  include: string[];
  exclude?: string[];
}

export interface GateRulesetRule {
  id?: string;
  rule_type: GateRuleType;
  params: Record<string, unknown>;
  bypass_policy?: BypassPolicy;
  bypass_actors?: BypassActor[];
  bypass_disallowed_for_author?: boolean;
}

export interface GateRuleset {
  id: string;
  tenant_id?: string;
  scope_type: RulesetScopeType;
  scope_id: string;
  scope_path?: string;
  name: string;
  target_category: RulesetCategory;
  enforcement: RulesetEnforcement;
  policy_version: number;
  repo_selector?: RepoSelector;
  ref_selector?: RefSelector;
  default_bypass_actors?: BypassActor[];
  require_bypass_reason?: boolean;
  rules: GateRulesetRule[];
  created_by?: string;
  updated_by?: string;
  created_at?: string;
  updated_at?: string;
}

export interface RulesetWarning {
  code: string;
  message: string;
  affected_ruleset_ids?: string[];
  affected_repo_ids?: string[];
  conflicting_check_names?: string[];
  unsatisfiable_groups?: string[];
}

export interface ListRulesetsResponse {
  rulesets: GateRuleset[];
  inherited_rulesets?: GateRuleset[];
}

export interface LegacyTagRuleInput {
  id?: string;
  pattern: string;
  disallow_deletion?: boolean;
  disallow_force_update?: boolean;
}

export interface MigrateLegacyRulesetsInput {
  tag_rules?: LegacyTagRuleInput[];
}

export interface MigrateLegacyRulesetsResult {
  repo_id: string;
  created: number;
  already_migrated: number;
  cleared_policies: number;
  cleared_tag_rules: number;
  rulesets: GateRuleset[];
}

export interface CreateRulesetInput {
  name: string;
  target_category: RulesetCategory;
  enforcement: RulesetEnforcement;
  scope_path?: string;
  repo_selector?: RepoSelector;
  ref_selector?: RefSelector;
  default_bypass_actors?: BypassActor[];
  require_bypass_reason?: boolean;
  rules: GateRulesetRule[];
}

export interface UpdateRulesetInput {
  name?: string;
  enforcement?: RulesetEnforcement;
  scope_path?: string;
  repo_selector?: RepoSelector;
  ref_selector?: RefSelector;
  default_bypass_actors?: BypassActor[];
  require_bypass_reason?: boolean;
  rules?: GateRulesetRule[];
}

export interface RulesetMutationResult {
  ruleset: GateRuleset;
  bundle_sha256?: string;
  warnings?: RulesetWarning[];
}

export interface RuleProvenance {
  ruleset_id: string;
  ruleset_name: string;
  scope_type: RulesetScopeType;
  scope_id: string;
  scope_path?: string;
  scope_depth: number;
  enforcement: RulesetEnforcement;
  policy_version: number;
  rule_id: string;
  rule_type: GateRuleType;
}

export interface EffectiveRulesetSummary {
  ruleset_id: string;
  name: string;
  scope_type: RulesetScopeType;
  scope_id: string;
  scope_path?: string;
  scope_depth: number;
  target_category: RulesetCategory;
  enforcement: RulesetEnforcement;
  policy_version: number;
}

export interface EffectiveBooleanRule {
  enabled: boolean;
  sources?: RuleProvenance[];
}

export interface EffectiveApprovalRule {
  provenance: RuleProvenance;
  params: {
    min_approvals: number;
    min_role?: string;
    allowed_team_ids?: string[];
    eligible_principal_kinds?: string[];
    dismiss_stale_reviews_on_push?: boolean;
    preserve_approvals_on_identical_tree?: boolean;
    require_last_push_approval?: boolean;
    exclude_commit_authors?: boolean;
    block_on_changes_requested?: boolean;
    distinct_from_codeowners?: boolean;
  };
}

export interface EffectiveCodeOwnersRule {
  provenance: RuleProvenance;
  params: {
    min_approvals_per_owner_group?: number;
    min_role?: string;
    eligible_principal_kinds?: string[];
    require_owner_for_all_paths?: boolean;
    protect_codeowners_file?: boolean;
    fail_on_parse_error?: boolean;
  };
}

export interface EffectiveStatusCheck {
  check_name: string;
  allow_skipped: boolean;
  allow_neutral: boolean;
  bindings: Array<{
    check_name: string;
    app_id?: string;
    workflow_path?: string;
    workflow_source?: string;
    runner_pool_class?: string;
    allow_skipped?: boolean;
    allow_neutral?: boolean;
  }>;
  sources: RuleProvenance[];
}

export interface EffectiveMergeQueue {
  owner: RuleProvenance;
  params: {
    max_batch_size?: number;
    default_stack_merge_mode?: StackMergeMode;
    allow_tree_oid_reuse?: boolean;
    timeout_seconds?: number;
    max_infra_retries?: number;
  };
}

export interface EffectiveMetadataPatternRule {
  provenance: RuleProvenance;
  params: {
    pattern: string;
    operator?: string;
    negate?: boolean;
  };
}

export interface EffectivePushRules {
  max_file_size_bytes?: number;
  max_file_size_sources?: RuleProvenance[];
  max_file_path_length?: number;
  max_file_path_length_sources?: RuleProvenance[];
  restricted_file_paths?: string[];
  file_path_rules?: Array<{ provenance: RuleProvenance; params: { patterns: string[]; exceptions?: string[] } }>;
  restricted_file_extensions?: string[];
  file_extension_rules?: Array<{ provenance: RuleProvenance; params: { extensions: string[]; exceptions?: string[] } }>;
}

export interface EffectiveRulesResult {
  repo_id: string;
  target_ref: string;
  ruleset_set_version: string;
  matched_rulesets: EffectiveRulesetSummary[];
  approval_rules: EffectiveApprovalRule[];
  code_owners_rules: EffectiveCodeOwnersRule[];
  required_status_checks: EffectiveStatusCheck[];
  require_branch_up_to_date: EffectiveBooleanRule;
  require_conversation_resolution: EffectiveBooleanRule;
  allowed_merge_methods: string[];
  allowed_merge_methods_sources?: RuleProvenance[];
  merge_method_conflict?: boolean;
  merge_method_conflict_code?: string;
  merge_queue?: EffectiveMergeQueue;
  creation_blocked: EffectiveBooleanRule;
  update_blocked: EffectiveBooleanRule;
  deletion_blocked: EffectiveBooleanRule;
  non_fast_forward_blocked: EffectiveBooleanRule;
  required_linear_history: EffectiveBooleanRule;
  required_signatures: EffectiveBooleanRule;
  required_signoff: EffectiveBooleanRule;
  metadata_patterns?: EffectiveMetadataPatternRule[];
  push_rules?: EffectivePushRules;
  warnings?: RulesetWarning[];
}

export interface ShadowImpactDecision {
  evaluation_id: string;
  decision_id: string;
  repo_id: string;
  target_ref: string;
  event_kind: AuditEventKind;
  pull_request_id?: string;
  pr_number?: number;
  head_commit_oid?: string;
  actor_id?: string;
  failing_rule_types?: string[];
  occurred_at: string;
}

export interface ShadowImpactResult {
  ruleset_id: string;
  ruleset_name: string;
  scope_type: RulesetScopeType;
  scope_id: string;
  enforcement: RulesetEnforcement;
  window_size: number;
  total_evaluated: number;
  would_have_blocked: number;
  blocked_decisions: ShadowImpactDecision[];
}

export interface ExecuteGateMergeInput {
  repo_id: string;
  pr_id: string;
  target_ref: string;
  head_oid: string;
  merge_method?: string;
  commit_message?: string;
  idempotency_key?: string;
  evaluated_policy_digest?: string;
  bypass_rule_ids?: string[];
  bypass_all_failing?: boolean;
  acknowledged_rule_ids?: string[];
  bypass_reason?: string;
}

export interface EnqueuePRInput {
  repo_id: string;
  target_branch: string;
  target_ref?: string;
  pull_request_id: string;
  head_commit_oid: string;
  tree_oid?: string;
  stack_id?: string;
  stack_merge_mode?: StackMergeMode;
  priority?: QueuePriority;
  enqueued_by?: string;
  bypass_rule_ids?: string[];
  bypass_all_failing?: boolean;
  acknowledged_rule_ids?: string[];
  bypass_reason?: string;
  evaluated_policy_digest?: string;
}

export interface GateMergeResult {
  decision_id: string;
  merged_commit_oid: string;
  result_oid: string;
  expected_base_oid: string;
  evaluated_head_oid: string;
  evaluated_policy_digest: string;
  enforced_result: EnforcedResult;
  shadow_result: ShadowResult;
  bypassed_rule_ids: string[];
  reused_speculative?: boolean;
}

// --- Rule Insights Compliance Audit Types (ADR-0007 §4, UI §4) ---

export type AuditEventKind =
  | "pr_merge"
  | "queue_land"
  | "direct_push"
  | "tag_push"
  | "ref_delete"
  | "web_commit"
  | "push_rejected";

export type AuditActorKind = "human" | "agent" | "app" | "service";

export type AuditEnforcedResult = "PASSED" | "FAILED" | "BYPASSED" | "EXEMPT" | "DEFERRED";

export interface EnrichedAuditRulesetRef {
  ruleset_id: string;
  policy_version: number;
  enforcement: RulesetEnforcement;
  name?: string;
  scope_type?: RulesetScopeType;
  scope_id?: string;
  snapshot?: Record<string, unknown>;
}

export interface AuditApprover {
  actor_id: string;
  actor_kind: AuditActorKind;
  role_at_evaluation: string;
}

export interface AuditCheckOutcome {
  check_name: string;
  app_id?: string;
  conclusion: string;
  workflow_path?: string;
  workflow_source?: string;
  runner_pool_class?: string;
}

export interface AuditRuleOutcome {
  rule_id: string;
  ruleset_id?: string;
  rule_type?: string;
  result: string;
  approvers?: AuditApprover[];
  checks?: AuditCheckOutcome[];
  unmet_requirements?: string[];
  bypass_actor_id?: string;
  bypass_actor_type?: string;
  bypass_mode?: string;
  bypass_reason?: string;
}

export interface RuleInsightEntry {
  id: string;
  tenant_id: string;
  org_id: string;
  repo_id: string;
  target_category: RulesetCategory;
  target_ref: string;
  event_kind: AuditEventKind;
  decision_id: string;
  source: "gate" | "core";
  pull_request_id?: string;
  pr_number?: number;
  base_commit_oid?: string;
  head_commit_oid?: string;
  merged_commit_oid?: string;
  actor_id: string;
  actor_kind: AuditActorKind;
  pr_author_id?: string;
  pr_initiator_id?: string;
  last_pusher_id?: string;
  enforced_result: AuditEnforcedResult;
  shadow_result: ShadowResult;
  bypass_used: boolean;
  exempt_used: boolean;
  evaluated_policy_digest?: string;
  policy_digest_short?: string;
  rulesets: EnrichedAuditRulesetRef[];
  rule_outcomes: AuditRuleOutcome[];
  bundle_sha256?: string[];
  deferred_rule_ids?: string[];
  coalesced_count?: number;
  codeowners_file_changed?: boolean;
  chain_partition: number;
  chain_seq: number;
  prev_event_hash: string;
  event_hash: string;
  trace_id?: string;
  occurred_at: string;
}

export interface RulesetAuditLogEntry {
  tenant_id: string;
  id: string;
  action: string;
  actor_id: string;
  actor_kind: AuditActorKind;
  scope_type: RulesetScopeType;
  scope_id: string;
  ruleset_id: string;
  before_json?: Record<string, unknown>;
  after_json?: Record<string, unknown>;
  policy_version: number;
  bundle_sha256?: string;
  chain_seq: number;
  prev_event_hash: string;
  event_hash: string;
  trace_id?: string;
  occurred_at: string;
}

export interface ChainVerificationStatus {
  status: "verified" | "failed" | "unverified";
  verified: boolean;
  last_verified_at?: string;
  checkpoint_id?: string;
  merkle_root?: string;
  chains_total: number;
  chains_verified: number;
  failure_reason?: string;
}

export interface RuleInsightsResponse {
  scope_type: RulesetScopeType;
  scope_id: string;
  view: "evaluations" | "config_changes";
  entries: RuleInsightEntry[];
  config_changes?: RulesetAuditLogEntry[];
  next_cursor?: string;
  verification: ChainVerificationStatus;
  generated_at: string;
}

export interface RuleInsightsFilter {
  view?: "evaluations" | "config_changes";
  category?: RulesetCategory | "";
  ref?: string;
  event_kind?: AuditEventKind | "";
  enforced_result?: AuditEnforcedResult | "";
  shadow_result?: ShadowResult | "";
  ruleset_id?: string;
  bypass_used?: boolean;
  exempt_used?: boolean;
  actor?: string;
  actor_kind?: AuditActorKind | "";
  q?: string;
  since?: string;
  until?: string;
  cursor?: string;
  limit?: number;
}

export type RuleInsightsExportFormat = "csv" | "json";

export interface RuleInsightsExportResult {
  content: string;
  contentType: string;
  filename: string;
  verificationStatus: string;
  checkpointId: string;
  verifiedAt: string;
}

// --- Webhooks & DLQ Types ---

export interface WebhookEndpoint {
  endpoint_id: string;
  tenant_id: string;
  repo_id: string;
  url: string;
  events: string[];
  ref_globs?: string[];
  active: boolean;
  max_deliveries_per_second: number;
  circuit_state: string;
  consecutive_failures: number;
  created_at: string;
  updated_at: string;
}

export interface CreateWebhookEndpointResult {
  endpoint: WebhookEndpoint;
  signing_secret_once: string;
}

export interface WebhookDelivery {
  delivery_id: string;
  tenant_id: string;
  endpoint_id: string;
  event_id: string;
  event_type: string;
  status: string;
  attempt_count: number;
  http_status_code: number;
  latency_ms: number;
  error_class?: string;
  error_message?: string;
  created_at: string;
  completed_at?: string;
}

export interface WebhookDLQEntry {
  id: string;
  tenant_id: string;
  endpoint_id: string;
  delivery_id: string;
  event_id: string;
  event_type: string;
  failure_reason: string;
  attempt_count: number;
  dead_lettered_at: string;
  replayed_at?: string;
}

// --- Notify (Inbox, Toasts & Preferences) Types ---

export type NotificationChannelKind =
  | "in_app"
  | "email"
  | "web_push"
  | "slack"
  | "teams"
  | "discord";

export type NotificationLevel = "watch" | "participating" | "mention" | "mute";
export type DigestCadence = "instant" | "hourly" | "daily";
export type InboxItemState = "unread" | "read" | "archived";

export interface QuietHours {
  enabled: boolean;
  start_local: string;
  end_local: string;
  timezone: string;
  allow_security_alerts: boolean;
}

export interface NotificationPreferences {
  id?: string;
  tenant_id?: string;
  principal_id?: string;
  repo_id?: string;
  default_level: NotificationLevel;
  quiet_hours: QuietHours;
  digest_cadence: DigestCadence;
  channels: Partial<Record<NotificationChannelKind, boolean>>;
  created_at?: string;
  updated_at?: string;
}

export interface NotificationInboxItem {
  notification_id: string;
  tenant_id: string;
  principal_id: string;
  repo_id?: string;
  event_id: string;
  thread_key: string;
  trigger_type: string;
  title: string;
  body_snippet?: string;
  deep_link_url?: string;
  state: InboxItemState;
  created_at: string;
  read_at?: string;
  archived_at?: string;
}

export interface NotificationInboxResponse {
  items: NotificationInboxItem[];
  unread_count: number;
}

// --- Index (Code Search & Symbol Hover) Types ---

export type IndexFreshness = "UNSPECIFIED" | "EXACT" | "STALE_FALLBACK" | "UNINDEXED";

export interface SearchMatchLine {
  line_number: number;
  line_text: string;
  snippet: string;
  match_start_col: number;
  match_end_col: number;
}

export interface CodeSearchHit {
  repo_id: string;
  ref_name: string;
  commit_oid: string;
  path: string;
  language: string;
  score: number;
  lines: SearchMatchLine[];
}

export interface CodeSearchResponse {
  hits: CodeSearchHit[];
  total_match_count: number;
}

export interface SymbolHoverResponse {
  freshness: IndexFreshness;
  indexed_commit_oid?: string;
  symbol_name?: string;
  kind?: string;
  signature?: string;
  documentation_markdown?: string;
  path?: string;
  line?: number;
  col?: number;
}

export interface SymbolLocation {
  repo_id: string;
  commit_oid: string;
  path: string;
  start_line: number;
  start_col: number;
  end_line: number;
  end_col: number;
  preview_line: string;
  signature?: string;
}

export interface SymbolDefinitionResponse {
  freshness: IndexFreshness;
  indexed_commit_oid?: string;
  locations: SymbolLocation[];
}

// --- Enterprise SSO & SCIM 2.0 Types ---

export interface SSOProvider {
  id: string;
  tenant_id?: string;
  protocol: "oidc" | "workos";
  display_name: string;
  issuer_url?: string;
  client_id: string;
  redirect_uri?: string;
  scopes?: string[];
  hosted_domain?: string;
  workos_connection_id?: string;
  workos_organization_id?: string;
  auto_provision: boolean;
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface UpsertSSOProviderInput {
  id?: string;
  protocol: "oidc" | "workos";
  preset?: "google" | "";
  display_name: string;
  issuer_url?: string;
  client_id: string;
  client_secret?: string;
  redirect_uri?: string;
  scopes?: string[];
  hosted_domain?: string;
  workos_connection_id?: string;
  workos_organization_id?: string;
  auto_provision?: boolean;
  enabled?: boolean;
}

export interface BeginSSOLoginResponse {
  authorization_url: string;
  state: string;
  provider_id?: string;
}

export interface SCIMTokenInfo {
  id: string;
  tenant_id: string;
  idp_id?: string;
  name: string;
  token_prefix: string;
  created_at: string;
  revoked_at?: string;
}

export interface CreateSCIMTokenResponse {
  token: SCIMTokenInfo;
  plaintext_secret: string;
}

// --- User Profile, Organization Profile & Repository Overview Types (Wave 5) ---

export type MembershipVisibility = "public" | "private";
export type OrgRole = "read" | "write" | "maintainer" | "admin" | "owner";

export interface UserOrgSummary {
  org_id: string;
  slug: string;
  full_path?: string;
  display_name: string;
  avatar_url?: string;
  verified_domain?: string;
  domain_verified: boolean;
  is_personal?: boolean;
  role?: string;
  visibility: MembershipVisibility;
}

export interface UserProfileView {
  principal_id: string;
  tenant_id: string;
  username: string;
  display_name: string;
  bio: string;
  company: string;
  location: string;
  website_url: string;
  avatar_url: string;
  pinned_repo_ids: string[];
  settings?: Record<string, unknown>;
  follower_count: number;
  following_count: number;
  is_following: boolean;
  ssh_signing_verified: boolean;
  gpg_signing_verified: boolean;
  commit_signing_verified: boolean;
  organizations: UserOrgSummary[];
  updated_at: string;
}

export interface UpdateUserProfileInput {
  display_name?: string;
  bio?: string;
  company?: string;
  location?: string;
  website_url?: string;
  avatar_url?: string;
  pinned_repo_ids?: string[];
  settings?: Record<string, unknown>;
}

export interface FollowResult {
  following: boolean;
  follower_count: number;
}

export interface ContributionDayView {
  day: string;
  commit_count: number;
  pr_count: number;
  review_count: number;
  merge_count: number;
  total_count: number;
}

export interface UserContributionsView {
  username: string;
  from: string;
  to: string;
  total_contributions: number;
  days: ContributionDayView[];
}

export interface OrganizationView {
  id: string;
  tenant_id: string;
  parent_id?: string;
  depth?: number;
  full_path?: string;
  ancestor_ids?: string[];
  slug: string;
  display_name: string;
  description: string;
  verified_domain: string;
  domain_verified: boolean;
  location: string;
  website_url: string;
  avatar_url: string;
  pinned_repo_ids: string[];
  settings?: Record<string, unknown>;
  is_personal?: boolean;
  viewer_role?: string;
  member_count: number;
  team_count: number;
  repo_count?: number;
  last_commit_at?: string;
  created_at: string;
  updated_at: string;
}

export interface CreateOrganizationInput {
  slug: string;
  parent_id?: string;
  parent_path?: string;
  display_name: string;
  description?: string;
  verified_domain?: string;
  location?: string;
  website_url?: string;
}

export interface MoveOrganizationInput {
  parent_id?: string;
  parent_path?: string;
  slug?: string;
}

export interface OrgResolveResult {
  organization: OrganizationView;
  redirect: boolean;
  canonical_path: string;
  requested_path: string;
}

export type ResolvePathResult =
  | {
      kind: "user";
      username: string;
      canonical_path?: string;
    }
  | {
      kind: "org";
      org: string;
      redirect?: boolean;
      canonical_path?: string;
    }
  | {
      kind: "repo";
      org: string;
      repo: string;
    };

export type TeamTargetType = "repo" | "org";

export interface TeamRoleBinding {
  id: string;
  tenant_id: string;
  team_id: string;
  target_type: TeamTargetType;
  target_id: string;
  role: OrgRole | string;
  created_at: string;
}

export interface CreateTeamRoleBindingInput {
  target_type: TeamTargetType;
  target_id: string;
  role: OrgRole;
}

export interface DeployKey {
  id: string;
  tenant_id?: string;
  repo_id: string;
  title: string;
  algorithm: string;
  fingerprint: string;
  public_key_material?: string;
  read_only: boolean;
  created_by?: string;
  created_at: string;
}

export interface CreateDeployKeyInput {
  title: string;
  public_key_material: string;
  read_only?: boolean;
}

export type RepoCollaboratorRole = "read" | "write" | "maintainer" | "admin";

export interface RepoCollaborator {
  id: string;
  kind: "user" | "team";
  repo_id: string;
  role: RepoCollaboratorRole;
  principal_id?: string;
  username?: string;
  display_name?: string;
  team_id?: string;
  team_slug?: string;
  team_name?: string;
  org_id?: string;
  created_at?: string;
}

export interface UpsertRepoCollaboratorInput {
  kind: "user" | "team";
  handle: string;
  role: RepoCollaboratorRole;
}

export interface CreateOrgTeamInput {
  slug: string;
  name: string;
  description?: string;
}

export interface UpdateOrgTeamInput {
  name?: string;
  description?: string;
  settings?: Record<string, unknown>;
}

export interface OrgTeamMemberView {
  team_id: string;
  principal_id: string;
  username: string;
  display_name: string;
  avatar_url?: string;
  role: "member" | "maintainer" | string;
  created_at: string;
}

export interface PermissionProvenanceEntry {
  source: string;
  role: OrgRole | string;
  label: string;
  org_id?: string;
  org_full_path?: string;
  team_id?: string;
  team_name?: string;
}

export interface PermissionProvenance {
  principal_id: string;
  target: string;
  effective_role: OrgRole | string;
  entries: PermissionProvenanceEntry[];
}

export interface OrgMembership {
  id: string;
  tenant_id: string;
  org_id: string;
  principal_id: string;
  role: OrgRole | string;
  visibility: MembershipVisibility;
  created_at: string;
}

export type OrgInvitationStatus = "pending" | "accepted" | "revoked" | "expired";

export interface OrgInvitation {
  id: string;
  tenant_id: string;
  org_id: string;
  email: string;
  role: OrgRole | string;
  invited_by: string;
  status: OrgInvitationStatus;
  expires_at: string;
  created_at: string;
  accepted_at?: string;
}

export interface CreateOrgInvitationInput {
  email: string;
  role: OrgRole;
}

export interface AcceptOrgInvitationResult {
  invitation: OrgInvitation;
  membership: OrgMembership;
}

export interface CreateRepositoryInput {
  name: string;
  description?: string;
  visibility?: RepoVisibility;
  default_branch?: string;
  license_spdx?: string;
  init_readme?: boolean;
}

export interface CloneURLs {
  https: string;
  ssh: string;
}

export interface CreateRepositoryResponse extends RepositoryItem {
  clone_urls?: CloneURLs;
}

export interface UpdateRepositoryInput {
  name?: string;
  description?: string;
  visibility?: RepoVisibility;
  default_branch?: string;
  homepage_url?: string;
  topics?: string[];
  settings?: Record<string, unknown>;
}

export interface UpdateOrganizationInput {
  display_name?: string;
  description?: string;
  verified_domain?: string;
  domain_verified?: boolean;
  location?: string;
  website_url?: string;
  avatar_url?: string;
  pinned_repo_ids?: string[];
  settings?: Record<string, unknown>;
}

export interface OrgMemberView {
  org_id: string;
  principal_id: string;
  username: string;
  display_name: string;
  avatar_url?: string;
  role?: string;
  visibility: MembershipVisibility;
  created_at: string;
}

export interface OrgTeamView {
  id: string;
  org_id: string;
  slug: string;
  name: string;
  description: string;
  settings?: Record<string, unknown>;
  member_count: number;
  created_at: string;
}

export type RepoVisibility = "public" | "private" | "internal";
export type RepoOwnerType = "user" | "org";
export type RepoCIStatus = "passing" | "running" | "failing" | "none";

export interface RepositoryItem {
  id: string;
  tenant_id: string;
  owner_type: RepoOwnerType;
  owner_slug: string;
  name: string;
  full_name: string;
  description: string;
  topics: string[];
  license_spdx: string;
  homepage_url: string;
  visibility: RepoVisibility;
  default_branch: string;
  languages: Record<string, number>;
  settings?: Record<string, unknown>;
  latest_release_tag?: string;
  latest_release_published_at?: string;
  release_count: number;
  star_count: number;
  watch_count: number;
  open_pr_count: number;
  ci_status: RepoCIStatus;
  updated_at: string;
  created_at: string;
  is_fork?: boolean;
  archived?: boolean;
  is_template?: boolean;
  role?: string;
  permission?: string;
  permissions?: {
    admin?: boolean;
    push?: boolean;
    pull?: boolean;
  };
  contributed_by_me?: boolean;
  contributors?: string[];
}

export interface LanguageBreakdown {
  name: string;
  bytes: number;
  percentage: number;
}

export interface ListReposOptions {
  q?: string;
  type?: "" | "public" | "private";
  language?: string;
  sort?: "updated" | "name" | "stars";
  limit?: number;
  offset?: number;
  recursive?: boolean;
}

export interface RefEntry {
  name: string;
  short_name: string;
  target_oid: string;
  kind: "branch" | "tag" | "other" | string;
  is_default?: boolean;
}

export interface ListRefsResponse {
  default_branch: string;
  head_oid?: string;
  refs: RefEntry[];
  branch_count: number;
  tag_count: number;
  next_cursor?: string;
}

export interface ResolvedRefPath {
  ref: string;
  path: string;
  full_ref?: string;
  kind?: string;
}

export interface CommitSummary {
  oid: string;
  short_oid: string;
  subject: string;
  author_name: string;
  author_email?: string;
  author_avatar_url?: string;
  author_time: string;
}

export interface VerifiedCommit {
  oid: string;
  short_oid: string;
  tree_oid: string;
  parent_oids: string[];
  author_name: string;
  author_email: string;
  author_avatar_url?: string;
  author_time: string;
  committer_name: string;
  committer_email: string;
  committer_time: string;
  subject: string;
  body?: string;
  verified: boolean;
  verification_status: SignatureStatus;
  verification_reason: string;
  signer_principal_id?: string;
  key_fingerprint?: string;
  key_type?: string;
}

export interface TreeEntryWithCommit {
  name: string;
  path: string;
  mode: string;
  type: "tree" | "blob" | string;
  oid: string;
  size_bytes: number;
  last_commit?: CommitSummary;
}

export interface ReadmeHint {
  present: boolean;
  path?: string;
  oid?: string;
  size_bytes?: number;
}

export interface RepoOverviewResponse {
  repository: RepositoryItem;
  ref: string;
  default_branch: string;
  head_oid?: string;
  branch_count: number;
  tag_count: number;
  refs: RefEntry[];
  total_commits: number;
  latest_commit?: VerifiedCommit;
  entries: TreeEntryWithCommit[];
  languages: LanguageBreakdown[];
  readme: ReadmeHint;
}

export interface RepoTreeResponse {
  ref: string;
  path: string;
  tree_oid?: string;
  latest_commit?: VerifiedCommit;
  entries: TreeEntryWithCommit[];
}

export interface RepoBlobResponse {
  ref: string;
  path: string;
  name: string;
  oid: string;
  size_bytes: number;
  is_binary: boolean;
  is_svg: boolean;
  truncated: boolean;
  content_type: string;
  content?: string;
}

export interface BlamePullRequest {
  number: number;
  title: string;
  state: PRState;
}

export interface BlameCommit {
  sha: string;
  short_sha: string;
  subject: string;
  message: string;
  author_name: string;
  author_email: string;
  author_username?: string;
  author_avatar_url?: string;
  committed_at: string;
  additions?: number;
  deletions?: number;
  pr?: BlamePullRequest;
}

export interface BlameHunk {
  start_line: number;
  end_line: number;
  commit: BlameCommit;
}

export interface RepoBlameResponse {
  ref: string;
  path: string;
  is_binary?: boolean;
  line_count: number;
  hunks: BlameHunk[];
}

export interface RepoReadmeResponse {
  ref: string;
  path: string;
  oid: string;
  size_bytes: number;
  raw_markdown: string;
  sanitized_html: string;
}

export interface RepoCommitsResponse {
  ref: string;
  path?: string;
  total_commits: number;
  commits: VerifiedCommit[];
  has_more: boolean;
}

export interface GetRepoCommitsOptions {
  ref?: string;
  path?: string;
  limit?: number;
}

/**
 * Reads the non-HttpOnly double-submit CSRF cookie set by stravin-web.
 */
export function readCsrfCookie(cookieSource?: string): string {
  const raw =
    cookieSource !== undefined
      ? cookieSource
      : typeof document !== "undefined"
        ? document.cookie
        : "";
  if (!raw) return "";
  for (const part of raw.split(";")) {
    const trimmed = part.trim();
    if (!trimmed) continue;
    const eq = trimmed.indexOf("=");
    if (eq < 0) continue;
    const name = trimmed.slice(0, eq).trim();
    if (name === CSRF_COOKIE_NAME) {
      return decodeURIComponent(trimmed.slice(eq + 1).trim());
    }
  }
  return "";
}

export interface RequestOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

function trimTrailingSlashes(value: string): string {
  let end = value.length;
  while (end > 0 && value.charCodeAt(end - 1) === 47) end -= 1;
  return value.slice(0, end);
}

export class StravinApiClient {
  private readonly baseUrl: string;
  private readonly fetchImpl: typeof fetch;
  private cachedCsrfToken = "";

  constructor(options?: { baseUrl?: string; fetchImpl?: typeof fetch }) {
    this.baseUrl = trimTrailingSlashes(options?.baseUrl ?? "");
    this.fetchImpl = options?.fetchImpl ?? ((input, init) => globalThis.fetch(input, init));
  }

  setFallbackCsrfToken(token: string): void {
    if (token) this.cachedCsrfToken = token;
  }

  async request<T>(path: string, options: RequestOptions = {}): Promise<T> {
    const method = options.method ?? "GET";
    const headers: Record<string, string> = {
      Accept: "application/json",
      ...options.headers,
    };

    if (options.body !== undefined) {
      headers["Content-Type"] = "application/json";
    }

    if (MUTATING_METHODS.has(method)) {
      const csrf = readCsrfCookie() || this.cachedCsrfToken;
      if (csrf) {
        headers[CSRF_HEADER_NAME] = csrf;
      }
    }

    const res = await this.fetchImpl(`${this.baseUrl}${path}`, {
      method,
      credentials: "include",
      headers,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
      signal: options.signal,
    });

    if (res.status === 204) {
      return undefined as T;
    }

    const contentType = res.headers.get("content-type") ?? "";
    const isJson = contentType.includes("application/json");
    const payload = isJson ? await res.json().catch(() => null) : await res.text().catch(() => "");

    if (!res.ok) {
      const body =
        payload && typeof payload === "object" ? (payload as ApiErrorBody) : undefined;
      const errCode = body && typeof body.code === "string" ? body.code : undefined;
      const errMsg =
        body && typeof body.error === "string"
          ? body.error
          : typeof payload === "string" && payload.trim()
            ? payload.trim()
            : `Request failed with status ${res.status}`;
      throw new ApiError(res.status, errMsg, errCode, body);
    }

    if (payload && typeof payload === "object" && "csrf_token" in payload && typeof payload.csrf_token === "string") {
      this.cachedCsrfToken = payload.csrf_token;
    }

    return payload as T;
  }

  // --- Session & Auth ---

  async getMe(signal?: AbortSignal): Promise<SessionUser> {
    const res = await this.fetchImpl(`${this.baseUrl}/api/v1/me`, {
      method: "GET",
      credentials: "include",
      headers: { Accept: "application/json" },
      signal,
    });
    const data = (await res.json().catch(() => ({ authenticated: false }))) as SessionUser;
    if (data.csrf_token) {
      this.cachedCsrfToken = data.csrf_token;
    }
    return data;
  }

  loginWithPassword(input: { username: string; password: string }): Promise<LoginResponse> {
    return this.request<LoginResponse>("/api/v1/auth/login/password", {
      method: "POST",
      body: input,
    });
  }

  createPrincipal(input: {
    username: string;
    email: string;
    password: string;
  }): Promise<Principal> {
    return this.request<Principal>("/api/v1/auth/principals", {
      method: "POST",
      body: { ...input, email_verified: true },
    });
  }

  logout(): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>("/api/v1/auth/logout", {
      method: "POST",
      body: {},
    });
  }

  revokeSession(input?: { session_id?: string }): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>("/api/v1/auth/sessions/revoke", {
      method: "POST",
      body: input ?? {},
    });
  }

  beginPasskeyLogin(username?: string): Promise<PasskeyBeginResponse> {
    return this.request<PasskeyBeginResponse>("/api/v1/auth/passkeys/login/begin", {
      method: "POST",
      body: { username: username ?? "" },
    });
  }

  finishPasskeyLogin(payload: {
    challenge: string;
    credential_id: string;
    client_data_json: string;
    authenticator_data: string;
    signature: string;
  }): Promise<LoginResponse> {
    return this.request<LoginResponse>("/api/v1/auth/passkeys/login/finish", {
      method: "POST",
      body: payload,
    });
  }

  beginPasskeyRegistration(principalId: string): Promise<PasskeyBeginResponse> {
    return this.request<PasskeyBeginResponse>("/api/v1/auth/passkeys/register/begin", {
      method: "POST",
      body: { principal_id: principalId },
    });
  }

  finishPasskeyRegistration(payload: {
    challenge: string;
    client_data_json: string;
    attestation_object: string;
    name?: string;
  }): Promise<PasskeyCredential> {
    return this.request<PasskeyCredential>("/api/v1/auth/passkeys/register/finish", {
      method: "POST",
      body: payload,
    });
  }

  // --- Settings: SSH Keys, GPG Keys, PATs ---

  async listSshKeys(principalId: string): Promise<SSHPublicKey[]> {
    const q = encodeURIComponent(principalId);
    const res = await this.request<{ keys: SSHPublicKey[] | null }>(
      `/api/v1/auth/ssh-keys?principal_id=${q}`,
    );
    return res.keys ?? [];
  }

  registerSshKey(input: {
    principal_id: string;
    title: string;
    public_key_material: string;
    signing_enabled: boolean;
  }): Promise<SSHPublicKey> {
    return this.request<SSHPublicKey>("/api/v1/auth/ssh-keys", {
      method: "POST",
      body: input,
    });
  }

  deleteSshKey(id: string): Promise<void> {
    return this.request<void>(`/api/v1/auth/ssh-keys/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  async listGpgKeys(principalId: string): Promise<GPGPublicKey[]> {
    const q = encodeURIComponent(principalId);
    const res = await this.request<{ keys: GPGPublicKey[] | null }>(
      `/api/v1/auth/gpg-keys?principal_id=${q}`,
    );
    return res.keys ?? [];
  }

  registerGpgKey(input: {
    principal_id: string;
    armored_key: string;
  }): Promise<GPGPublicKey> {
    return this.request<GPGPublicKey>("/api/v1/auth/gpg-keys", {
      method: "POST",
      body: input,
    });
  }

  deleteGpgKey(id: string): Promise<void> {
    return this.request<void>(`/api/v1/auth/gpg-keys/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  async listPats(principalId: string): Promise<PersonalAccessToken[]> {
    const q = encodeURIComponent(principalId);
    const res = await this.request<{ tokens: PersonalAccessToken[] | null }>(
      `/api/v1/auth/pats?principal_id=${q}`,
    );
    return res.tokens ?? [];
  }

  createPat(input: {
    principal_id: string;
    name: string;
    scopes: string[];
    expires_at?: string;
  }): Promise<CreatePATResponse> {
    return this.request<CreatePATResponse>("/api/v1/auth/pats", {
      method: "POST",
      body: input,
    });
  }

  revokePat(id: string): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>(`/api/v1/auth/pats/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  // --- Review: Pull Requests, Stack, Diffs, Comments, Reviews, Signatures ---

  async listPullRequests(repoId: string, state?: string): Promise<PullRequest[]> {
    const query = state && state !== "ALL" ? `?state=${encodeURIComponent(state)}` : "";
    const res = await this.request<{ pull_requests: PullRequest[] | null }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls${query}`,
    );
    return res.pull_requests ?? [];
  }

  getPullRequest(repoId: string, prId: string): Promise<PullRequestDetailResponse> {
    return this.request<PullRequestDetailResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}`,
    );
  }

  openPullRequest(
    repoId: string,
    input: {
      title: string;
      description: string;
      author_id: string;
      source_branch: string;
      target_branch: string;
      head_commit_oid?: string;
      base_commit_oid?: string;
      draft?: boolean;
      stack_merge_mode?: StackMergeMode;
    },
  ): Promise<PullRequest> {
    return this.request<PullRequest>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls`,
      { method: "POST", body: input },
    );
  }

  updatePullRequest(
    repoId: string,
    prId: string,
    input: {
      title?: string;
      description?: string;
      draft?: boolean;
      target_branch?: string;
      stack_merge_mode?: StackMergeMode;
      reviewers?: PRReviewer[];
      assignees?: PRAssignee[];
      labels?: RepoLabel[];
      actor_id?: string;
    },
  ): Promise<PullRequest> {
    return this.request<PullRequest>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}`,
      { method: "PATCH", body: input },
    );
  }

  listRepoAssignable(repoId: string): Promise<RepoAssignableResponse> {
    return this.request<RepoAssignableResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/assignable`,
    );
  }

  listRepoLabels(repoId: string): Promise<RepoLabelsResponse> {
    return this.request<RepoLabelsResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/labels`,
    );
  }

  getPullRequestDiff(
    repoId: string,
    prId: string,
    options?: PullRequestDiffOptions,
  ): Promise<BackendDiffResponse> {
    const params = new URLSearchParams();
    if (options?.commit) {
      params.set("commit", options.commit);
    } else if (options?.baseOid && options?.headOid) {
      params.set("base_oid", options.baseOid);
      params.set("head_oid", options.headOid);
    }
    const query = params.toString();
    const suffix = query ? `?${query}` : "";
    return this.request<BackendDiffResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/diff${suffix}`,
    );
  }

  listPullRequestCommits(repoId: string, prId: string): Promise<RepoCommitsResponse> {
    return this.request<RepoCommitsResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/commits`,
    );
  }

  async listReviews(repoId: string, prId: string): Promise<ReviewItem[]> {
    const res = await this.request<{ reviews: ReviewItem[] | null }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/reviews`,
    );
    return res.reviews ?? [];
  }

  submitReview(
    repoId: string,
    prId: string,
    input: { reviewer_id: string; decision: ReviewDecision; summary: string },
  ): Promise<ReviewItem> {
    return this.request<ReviewItem>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/reviews`,
      { method: "POST", body: input },
    );
  }

  async listComments(repoId: string, prId: string): Promise<InlineComment[]> {
    const res = await this.request<{ comments: InlineComment[] | null }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/comments`,
    );
    return res.comments ?? [];
  }

  createComment(
    repoId: string,
    prId: string,
    input: {
      thread_id?: string;
      author_id: string;
      file_path?: string;
      line_number?: number;
      commit_oid?: string;
      body: string;
    },
  ): Promise<InlineComment> {
    return this.request<InlineComment>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/comments`,
      { method: "POST", body: input },
    );
  }

  updatePRComment(
    repoId: string,
    prId: string,
    commentId: string,
    input: {
      body?: string;
      hidden_reason?: string;
    },
  ): Promise<InlineComment> {
    return this.request<InlineComment>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/comments/${encodeURIComponent(commentId)}`,
      { method: "PATCH", body: input },
    );
  }

  deletePRComment(repoId: string, prId: string, commentId: string): Promise<void> {
    return this.request<void>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/comments/${encodeURIComponent(commentId)}`,
      { method: "DELETE" },
    );
  }

  resolveThread(repoId: string, prId: string, threadId: string): Promise<ThreadResolutionResponse> {
    return this.request<ThreadResolutionResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/threads/${encodeURIComponent(threadId)}/resolve`,
      { method: "POST", body: {} },
    );
  }

  unresolveThread(repoId: string, prId: string, threadId: string): Promise<ThreadResolutionResponse> {
    return this.request<ThreadResolutionResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/threads/${encodeURIComponent(threadId)}/unresolve`,
      { method: "POST", body: {} },
    );
  }

  resolvePRThread(repoId: string, prId: string, threadId: string): Promise<ThreadResolutionResponse> {
    return this.resolveThread(repoId, prId, threadId);
  }

  unresolvePRThread(repoId: string, prId: string, threadId: string): Promise<ThreadResolutionResponse> {
    return this.unresolveThread(repoId, prId, threadId);
  }

  mergePullRequest(
    repoId: string,
    prId: string,
    input: {
      merge_mode: StackMergeMode;
      actor_id: string;
      delete_source_branch?: boolean;
    },
  ): Promise<MergePRResult> {
    return this.request<MergePRResult>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/merge`,
      { method: "POST", body: input },
    );
  }

  closePullRequest(
    repoId: string,
    prId: string,
    input?: { actor_id?: string },
  ): Promise<PullRequest> {
    return this.request<PullRequest>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/close`,
      { method: "POST", body: input ?? {} },
    );
  }

  reopenPullRequest(
    repoId: string,
    prId: string,
    input?: { actor_id?: string },
  ): Promise<PullRequest> {
    return this.request<PullRequest>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/reopen`,
      { method: "POST", body: input ?? {} },
    );
  }

  deleteRepoBranch(
    repoId: string,
    branch: string,
  ): Promise<{ deleted: boolean; ref_name: string; previous_oid?: string }> {
    const encodedBranch = branch
      .split("/")
      .filter(Boolean)
      .map((seg) => encodeURIComponent(seg))
      .join("/");
    return this.request<{ deleted: boolean; ref_name: string; previous_oid?: string }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/branches/${encodedBranch}`,
      { method: "DELETE" },
    );
  }

  deleteRepoTag(
    repoId: string,
    tag: string,
  ): Promise<{ deleted: boolean; ref_name: string; previous_oid?: string }> {
    const encodedTag = tag
      .split("/")
      .filter(Boolean)
      .map((seg) => encodeURIComponent(seg))
      .join("/");
    return this.request<{ deleted: boolean; ref_name: string; previous_oid?: string }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/tags/${encodedTag}`,
      { method: "DELETE" },
    );
  }

  getCommitSignature(repoId: string, commitOid: string): Promise<CommitSignature> {
    return this.request<CommitSignature>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/commits/${encodeURIComponent(commitOid)}/signature`,
    );
  }

  blobUrl(tenantId: string, repoId: string, blobOid: string): string {
    return `${this.baseUrl}/api/v1/repos/${encodeURIComponent(tenantId)}/${encodeURIComponent(repoId)}/blobs/${encodeURIComponent(blobOid)}`;
  }

  // --- Run: Workflows, DAG Jobs, SSE Logs, Artifacts ---

  async listWorkflowRuns(
    repoId: string,
    opts?: { status?: string; limit?: number },
  ): Promise<WorkflowRun[]> {
    const params = new URLSearchParams();
    if (repoId) params.set("repo_id", repoId);
    if (opts?.status && opts.status !== "ALL") params.set("status", opts.status);
    if (opts?.limit) params.set("limit", String(opts.limit));
    const q = params.toString();
    const res = await this.request<{ runs: WorkflowRun[] | null }>(
      `/api/v1/run/runs${q ? `?${q}` : ""}`,
    );
    return res.runs ?? [];
  }

  getWorkflowRun(runId: string): Promise<{ run: WorkflowRun; jobs: WorkflowJob[] }> {
    return this.request<{ run: WorkflowRun; jobs: WorkflowJob[] }>(
      `/api/v1/run/runs/${encodeURIComponent(runId)}`,
    );
  }

  createWorkflowRun(input: {
    repo_id: string;
    workflow_path: string;
    workflow_name?: string;
    trigger_event?: string;
    ref_name: string;
    commit_oid: string;
    tree_oid: string;
    actor_id?: string;
    commit_title?: string;
    actor_name?: string;
  }): Promise<{ run: WorkflowRun; jobs: WorkflowJob[] }> {
    return this.request<{ run: WorkflowRun; jobs: WorkflowJob[] }>("/api/v1/run/runs", {
      method: "POST",
      body: input,
    });
  }

  cancelWorkflowRun(runId: string, reason?: string): Promise<{ run: WorkflowRun }> {
    return this.request<{ run: WorkflowRun }>(
      `/api/v1/run/runs/${encodeURIComponent(runId)}/cancel`,
      { method: "POST", body: { reason: reason ?? "cancelled via web UI" } },
    );
  }

  async rerunWorkflowRun(
    runId: string,
    opts?: { failedOnly?: boolean },
  ): Promise<WorkflowRun> {
    const res = await this.request<{ run: WorkflowRun; jobs?: WorkflowJob[] }>(
      `/api/v1/run/runs/${encodeURIComponent(runId)}/rerun`,
      {
        method: "POST",
        body: { failed_only: Boolean(opts?.failedOnly) },
      },
    );
    return res.run;
  }

  async listRunArtifacts(runId: string): Promise<RunArtifact[]> {
    const res = await this.request<{ artifacts: RunArtifact[] | null }>(
      `/api/v1/run/runs/${encodeURIComponent(runId)}/artifacts`,
    );
    return res.artifacts ?? [];
  }

  artifactDownloadUrl(artifactId: string): string {
    return `${this.baseUrl}/api/v1/run/artifacts/${encodeURIComponent(artifactId)}/download`;
  }

  jobLogStreamUrl(jobId: string): string {
    return `${this.baseUrl}/api/v1/run/jobs/${encodeURIComponent(jobId)}/logs/stream`;
  }

  // --- Run: Encrypted Org & Repo Secrets (write-only values, metadata-only reads) ---

  async listOrgSecrets(orgId: string): Promise<SecretMetadata[]> {
    const res = await this.request<{ secrets: SecretMetadata[] | null }>(
      `/api/v1/run/orgs/${encodeURIComponent(orgId)}/secrets`,
    );
    return res.secrets ?? [];
  }

  async upsertOrgSecret(orgId: string, name: string, value: string): Promise<SecretMetadata> {
    const res = await this.request<{ secret: SecretMetadata }>(
      `/api/v1/run/orgs/${encodeURIComponent(orgId)}/secrets/${encodeURIComponent(name)}`,
      { method: "PUT", body: { value } },
    );
    return res.secret;
  }

  deleteOrgSecret(orgId: string, name: string): Promise<void> {
    return this.request<void>(
      `/api/v1/run/orgs/${encodeURIComponent(orgId)}/secrets/${encodeURIComponent(name)}`,
      { method: "DELETE" },
    );
  }

  async listRepoSecrets(repoId: string): Promise<SecretMetadata[]> {
    const res = await this.request<{ secrets: SecretMetadata[] | null }>(
      `/api/v1/run/repos/${encodeURIComponent(repoId)}/secrets`,
    );
    return res.secrets ?? [];
  }

  async upsertRepoSecret(repoId: string, name: string, value: string): Promise<SecretMetadata> {
    const res = await this.request<{ secret: SecretMetadata }>(
      `/api/v1/run/repos/${encodeURIComponent(repoId)}/secrets/${encodeURIComponent(name)}`,
      { method: "PUT", body: { value } },
    );
    return res.secret;
  }

  deleteRepoSecret(repoId: string, name: string): Promise<void> {
    return this.request<void>(
      `/api/v1/run/repos/${encodeURIComponent(repoId)}/secrets/${encodeURIComponent(name)}`,
      { method: "DELETE" },
    );
  }

  // --- Gate: Merge Queue, Speculative Batches, Branch Protection ---

  async getQueue(repoId: string, targetBranch: string): Promise<QueueStatus> {
    const res = await this.request<QueueStatus>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/queues/${encodeURIComponent(targetBranch)}`,
    );
    return {
      ...res,
      entries: res.entries ?? [],
      active_batches: res.active_batches ?? [],
    };
  }

  enqueuePR(input: EnqueuePRInput): Promise<MergeQueueEntry> {
    return this.request<MergeQueueEntry>("/api/v1/gate/queues/entries", {
      method: "POST",
      body: input,
    });
  }

  evictQueueEntry(entryId: string, reason?: string): Promise<MergeQueueEntry> {
    return this.request<MergeQueueEntry>(
      `/api/v1/gate/queues/entries/${encodeURIComponent(entryId)}`,
      { method: "DELETE", body: { reason: reason ?? "USER_DEQUEUED" } },
    );
  }

  resumeQueue(repoId: string, targetBranch: string): Promise<{ status: string }> {
    return this.request<{ status: string }>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/queues/${encodeURIComponent(targetBranch)}/resume`,
      { method: "POST", body: {} },
    );
  }

  async listBranchPolicies(repoId: string): Promise<BranchPolicy[]> {
    const res = await this.request<{ policies: BranchPolicy[] | null }>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/policies`,
    );
    return res.policies ?? [];
  }

  getBranchPolicy(repoId: string, branchPattern: string): Promise<BranchPolicy> {
    return this.request<BranchPolicy>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/policies/${encodeURIComponent(branchPattern)}`,
    );
  }

  setBranchPolicy(
    repoId: string,
    policy: BranchPolicy,
  ): Promise<BranchPolicy> {
    return this.request<BranchPolicy>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/policies`,
      { method: "PUT", body: policy },
    );
  }

  async evaluatePRPolicies(
    input: EvaluatePRPoliciesInput,
    signal?: AbortSignal,
  ): Promise<RulesetEvaluationOutcome> {
    const headers: Record<string, string> = {
      Accept: "application/json",
      "Content-Type": "application/json",
    };
    const csrf = readCsrfCookie() || this.cachedCsrfToken;
    if (csrf) {
      headers[CSRF_HEADER_NAME] = csrf;
    }
    const res = await this.fetchImpl(`${this.baseUrl}/api/v1/gate/policies/evaluate`, {
      method: "POST",
      credentials: "include",
      headers,
      body: JSON.stringify(input),
      signal,
    });
    const contentType = res.headers.get("content-type") ?? "";
    const isJson = contentType.includes("application/json");
    const payload = isJson ? await res.json().catch(() => null) : await res.text().catch(() => "");

    // Gate returns 422 with a full RulesetEvaluationOutcome when active rules fail.
    if (
      (res.ok || res.status === 422) &&
      payload &&
      typeof payload === "object" &&
      ("rulesets" in payload || "evaluated_policy_digest" in payload)
    ) {
      const outcome = payload as RulesetEvaluationOutcome;
      return {
        ...outcome,
        rulesets: outcome.rulesets ?? [],
        requirements: outcome.requirements ?? [],
        failing_rule_ids: outcome.failing_rule_ids ?? [],
        unmet_requirements: outcome.unmet_requirements ?? [],
      };
    }

    const errMsg =
      payload && typeof payload === "object" && "error" in payload && typeof payload.error === "string"
        ? payload.error
        : typeof payload === "string" && payload.trim()
          ? payload.trim()
          : `Request failed with status ${res.status}`;
    throw new ApiError(res.status, errMsg);
  }

  executeGateMerge(
    input: ExecuteGateMergeInput,
    options?: { idempotencyKey?: string; signal?: AbortSignal },
  ): Promise<GateMergeResult> {
    const headers: Record<string, string> = {};
    if (options?.idempotencyKey) {
      headers["Idempotency-Key"] = options.idempotencyKey;
    }
    return this.request<GateMergeResult>("/api/v1/gate/merges", {
      method: "POST",
      body: input,
      headers: Object.keys(headers).length > 0 ? headers : undefined,
      signal: options?.signal,
    });
  }

  private buildRuleInsightsQuery(filter?: RuleInsightsFilter): string {
    if (!filter) return "";
    const params = new URLSearchParams();
    if (filter.view) params.set("view", filter.view);
    if (filter.category) params.set("category", filter.category);
    if (filter.ref) params.set("ref", filter.ref);
    if (filter.event_kind) params.set("event_kind", filter.event_kind);
    if (filter.enforced_result) params.set("enforced_result", filter.enforced_result);
    if (filter.shadow_result) params.set("shadow_result", filter.shadow_result);
    if (filter.ruleset_id) params.set("ruleset_id", filter.ruleset_id);
    if (filter.bypass_used !== undefined) params.set("bypass_used", String(filter.bypass_used));
    if (filter.exempt_used !== undefined) params.set("exempt_used", String(filter.exempt_used));
    if (filter.actor) params.set("actor", filter.actor);
    if (filter.actor_kind) params.set("actor_kind", filter.actor_kind);
    if (filter.q) params.set("q", filter.q);
    if (filter.since) params.set("since", filter.since);
    if (filter.until) params.set("until", filter.until);
    if (filter.cursor) params.set("cursor", filter.cursor);
    if (filter.limit !== undefined) params.set("limit", String(filter.limit));
    const qs = params.toString();
    return qs ? `?${qs}` : "";
  }

  getRuleInsights(
    scopeType: RulesetScopeType,
    scopeId: string,
    filter?: RuleInsightsFilter,
    signal?: AbortSignal,
  ): Promise<RuleInsightsResponse> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    const qs = this.buildRuleInsightsQuery(filter);
    return this.request<RuleInsightsResponse>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rule-insights${qs}`,
      { signal },
    );
  }

  listRulesets(
    scopeType: RulesetScopeType,
    scopeId: string,
    opts?: { includeInherited?: boolean },
    signal?: AbortSignal,
  ): Promise<ListRulesetsResponse> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    const qs = opts?.includeInherited ? "?include_inherited=true" : "";
    return this.request<ListRulesetsResponse>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rulesets${qs}`,
      { signal },
    );
  }

  getRuleset(
    scopeType: RulesetScopeType,
    scopeId: string,
    rulesetId: string,
    signal?: AbortSignal,
  ): Promise<GateRuleset> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    return this.request<GateRuleset>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rulesets/${encodeURIComponent(rulesetId)}`,
      { signal },
    );
  }

  createRuleset(
    scopeType: RulesetScopeType,
    scopeId: string,
    input: CreateRulesetInput,
  ): Promise<RulesetMutationResult> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    return this.request<RulesetMutationResult>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rulesets`,
      {
        method: "POST",
        body: input,
      },
    );
  }

  updateRuleset(
    scopeType: RulesetScopeType,
    scopeId: string,
    rulesetId: string,
    policyVersion: number,
    input: UpdateRulesetInput,
  ): Promise<RulesetMutationResult> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    return this.request<RulesetMutationResult>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rulesets/${encodeURIComponent(rulesetId)}`,
      {
        method: "PATCH",
        headers: { "If-Match": `"${policyVersion}"` },
        body: input,
      },
    );
  }

  deleteRuleset(
    scopeType: RulesetScopeType,
    scopeId: string,
    rulesetId: string,
    policyVersion: number,
  ): Promise<void> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    return this.request<void>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rulesets/${encodeURIComponent(rulesetId)}`,
      {
        method: "DELETE",
        headers: { "If-Match": `"${policyVersion}"` },
      },
    );
  }

  getEffectiveRules(
    repoId: string,
    ref?: string,
    signal?: AbortSignal,
  ): Promise<EffectiveRulesResult> {
    const qs = ref && ref.trim() ? `?ref=${encodeURIComponent(ref.trim())}` : "";
    return this.request<EffectiveRulesResult>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/rulesets/effective${qs}`,
      { signal },
    );
  }

  migrateLegacyRulesets(
    repoId: string,
    input?: MigrateLegacyRulesetsInput,
  ): Promise<MigrateLegacyRulesetsResult> {
    return this.request<MigrateLegacyRulesetsResult>(
      `/api/v1/gate/repos/${encodeURIComponent(repoId)}/rulesets/migrate-legacy`,
      {
        method: "POST",
        body: input ?? {},
      },
    );
  }

  getRulesetShadowImpact(
    scopeType: RulesetScopeType,
    scopeId: string,
    rulesetId: string,
    last = 50,
    signal?: AbortSignal,
  ): Promise<ShadowImpactResult> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    return this.request<ShadowImpactResult>(
      `/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rulesets/${encodeURIComponent(rulesetId)}/shadow-impact?last=${encodeURIComponent(String(last))}`,
      { signal },
    );
  }

  async exportRuleInsights(
    scopeType: RulesetScopeType,
    scopeId: string,
    format: RuleInsightsExportFormat,
    filter?: RuleInsightsFilter,
    signal?: AbortSignal,
  ): Promise<RuleInsightsExportResult> {
    const segment = scopeType === "org" ? "orgs" : "repos";
    const params = new URLSearchParams(this.buildRuleInsightsQuery(filter).replace(/^\?/, ""));
    params.set("format", format);
    const url = `${this.baseUrl}/api/v1/gate/${segment}/${encodeURIComponent(scopeId)}/rule-insights/export?${params.toString()}`;
    const res = await this.fetchImpl(url, {
      method: "GET",
      credentials: "include",
      headers: { Accept: format === "csv" ? "text/csv" : "application/json" },
      signal,
    });
    const content = await res.text();
    if (!res.ok) {
      let errMsg = `Export failed with status ${res.status}`;
      try {
        const parsed = JSON.parse(content) as { error?: string };
        if (parsed.error) errMsg = parsed.error;
      } catch {
        if (content.trim()) errMsg = content.trim();
      }
      throw new ApiError(res.status, errMsg);
    }
    const safeScope = scopeId.replace(/[^a-zA-Z0-9._-]/g, "_");
    return {
      content,
      contentType: res.headers.get("content-type") ?? (format === "csv" ? "text/csv" : "application/json"),
      filename: `rule-insights-${safeScope}.${format}`,
      verificationStatus: res.headers.get("x-stravin-audit-verification-status") ?? "",
      checkpointId: res.headers.get("x-stravin-audit-checkpoint-id") ?? "",
      verifiedAt: res.headers.get("x-stravin-audit-verified-at") ?? "",
    };
  }

  // --- Webhooks & DLQ ---

  async listWebhookEndpoints(repoId?: string): Promise<WebhookEndpoint[]> {
    const query = repoId ? `?repo_id=${encodeURIComponent(repoId)}` : "";
    const res = await this.request<{ endpoints: WebhookEndpoint[] | null }>(
      `/api/v1/webhooks/endpoints${query}`,
    );
    return res.endpoints ?? [];
  }

  createWebhookEndpoint(input: {
    repo_id: string;
    url: string;
    events: string[];
    active?: boolean;
  }): Promise<CreateWebhookEndpointResult> {
    return this.request<CreateWebhookEndpointResult>("/api/v1/webhooks/endpoints", {
      method: "POST",
      body: input,
    });
  }

  deleteWebhookEndpoint(id: string): Promise<{ deleted: boolean }> {
    return this.request<{ deleted: boolean }>(
      `/api/v1/webhooks/endpoints/${encodeURIComponent(id)}`,
      { method: "DELETE" },
    );
  }

  async listWebhookDLQ(
    filter?: string | { repoId?: string; endpointId?: string },
  ): Promise<WebhookDLQEntry[]> {
    const params = new URLSearchParams();
    if (typeof filter === "string") {
      if (filter) params.set("endpoint_id", filter);
    } else if (filter) {
      if (filter.repoId) params.set("repo_id", filter.repoId);
      if (filter.endpointId) params.set("endpoint_id", filter.endpointId);
    }
    const qs = params.toString();
    const res = await this.request<{ entries: WebhookDLQEntry[] | null }>(
      `/api/v1/webhooks/dlq${qs ? `?${qs}` : ""}`,
    );
    return res.entries ?? [];
  }

  replayWebhookDLQ(id: string): Promise<WebhookDelivery> {
    return this.request<WebhookDelivery>(
      `/api/v1/webhooks/dlq/${encodeURIComponent(id)}/replay`,
      { method: "POST", body: {} },
    );
  }

  // --- Notifications ---

  getNotificationPreferences(repoId?: string): Promise<NotificationPreferences> {
    const query = repoId ? `?repo_id=${encodeURIComponent(repoId)}` : "";
    return this.request<NotificationPreferences>(`/api/v1/notify/preferences${query}`);
  }

  updateNotificationPreferences(
    prefs: NotificationPreferences,
  ): Promise<NotificationPreferences> {
    return this.request<NotificationPreferences>("/api/v1/notify/preferences", {
      method: "PUT",
      body: prefs,
    });
  }

  async listNotificationInbox(opts?: {
    state?: InboxItemState;
    limit?: number;
  }): Promise<NotificationInboxResponse> {
    const params = new URLSearchParams();
    if (opts?.state) params.set("state", opts.state);
    if (opts?.limit) params.set("limit", String(opts.limit));
    const q = params.toString();
    const res = await this.request<{
      items: NotificationInboxItem[] | null;
      unread_count: number;
    }>(`/api/v1/notify/inbox${q ? `?${q}` : ""}`);
    return { items: res.items ?? [], unread_count: res.unread_count ?? 0 };
  }

  markNotificationRead(id: string): Promise<NotificationInboxItem> {
    return this.request<NotificationInboxItem>(
      `/api/v1/notify/inbox/${encodeURIComponent(id)}/read`,
      { method: "POST", body: {} },
    );
  }

  markAllNotificationsRead(): Promise<{ updated_count: number }> {
    return this.request<{ updated_count: number }>("/api/v1/notify/inbox/mark-all-read", {
      method: "POST",
      body: {},
    });
  }

  archiveNotification(id: string): Promise<NotificationInboxItem> {
    return this.request<NotificationInboxItem>(
      `/api/v1/notify/inbox/${encodeURIComponent(id)}/archive`,
      { method: "POST", body: {} },
    );
  }

  notifyStreamUrl(): string {
    return `${this.baseUrl}/api/v1/notify/stream`;
  }

  // --- Index: Code Search, Symbol Hover & Definition ---

  async searchCode(params: {
    q: string;
    repo_id?: string;
    ref?: string;
    path_glob?: string;
    language?: string;
    case_sensitive?: boolean;
    regex?: boolean;
    limit?: number;
  }): Promise<CodeSearchResponse> {
    const qs = new URLSearchParams();
    qs.set("q", params.q);
    if (params.repo_id) qs.set("repo_id", params.repo_id);
    if (params.ref) qs.set("ref", params.ref);
    if (params.path_glob) qs.set("path_glob", params.path_glob);
    if (params.language) qs.set("language", params.language);
    if (params.case_sensitive) qs.set("case_sensitive", "true");
    if (params.regex) qs.set("regex", "true");
    if (params.limit) qs.set("limit", String(params.limit));
    const res = await this.request<{
      hits: CodeSearchHit[] | null;
      total_match_count: number;
    }>(`/api/v1/index/search?${qs.toString()}`);
    return { hits: res.hits ?? [], total_match_count: res.total_match_count ?? 0 };
  }

  getSymbolHover(params: {
    repo_id: string;
    path?: string;
    line?: number;
    col?: number;
    symbol?: string;
    commit_oid?: string;
    fallback_commit_oid?: string;
    ref?: string;
  }): Promise<SymbolHoverResponse> {
    const qs = new URLSearchParams();
    qs.set("repo_id", params.repo_id);
    if (params.path) qs.set("path", params.path);
    if (params.line !== undefined) qs.set("line", String(params.line));
    if (params.col !== undefined) qs.set("col", String(params.col));
    if (params.symbol) qs.set("symbol", params.symbol);
    if (params.commit_oid) qs.set("commit_oid", params.commit_oid);
    if (params.fallback_commit_oid) qs.set("fallback_commit_oid", params.fallback_commit_oid);
    if (params.ref) qs.set("ref", params.ref);
    return this.request<SymbolHoverResponse>(`/api/v1/index/hover?${qs.toString()}`);
  }

  async getSymbolDefinition(params: {
    repo_id: string;
    path?: string;
    line?: number;
    col?: number;
    symbol?: string;
    commit_oid?: string;
    fallback_commit_oid?: string;
    ref?: string;
  }): Promise<SymbolDefinitionResponse> {
    const qs = new URLSearchParams();
    qs.set("repo_id", params.repo_id);
    if (params.path) qs.set("path", params.path);
    if (params.line !== undefined) qs.set("line", String(params.line));
    if (params.col !== undefined) qs.set("col", String(params.col));
    if (params.symbol) qs.set("symbol", params.symbol);
    if (params.commit_oid) qs.set("commit_oid", params.commit_oid);
    if (params.fallback_commit_oid) qs.set("fallback_commit_oid", params.fallback_commit_oid);
    if (params.ref) qs.set("ref", params.ref);
    const res = await this.request<{
      freshness: IndexFreshness;
      indexed_commit_oid?: string;
      locations: SymbolLocation[] | null;
    }>(`/api/v1/index/definition?${qs.toString()}`);
    return {
      freshness: res.freshness,
      indexed_commit_oid: res.indexed_commit_oid,
      locations: res.locations ?? [],
    };
  }

  // --- Enterprise SSO & SCIM 2.0 ---

  async listSSOProviders(): Promise<SSOProvider[]> {
    const res = await this.request<{ providers: SSOProvider[] | null }>(
      "/api/v1/auth/sso/providers",
    );
    return res.providers ?? [];
  }

  upsertSSOProvider(input: UpsertSSOProviderInput): Promise<SSOProvider> {
    return this.request<SSOProvider>("/api/v1/auth/sso/providers", {
      method: "PUT",
      body: input,
    });
  }

  deleteSSOProvider(providerId: string): Promise<void> {
    return this.request<void>(
      `/api/v1/auth/sso/providers/${encodeURIComponent(providerId)}`,
      { method: "DELETE" },
    );
  }

  beginSSOLogin(
    providerId: string,
    redirectUri?: string,
  ): Promise<BeginSSOLoginResponse> {
    return this.request<BeginSSOLoginResponse>(
      `/api/v1/auth/sso/${encodeURIComponent(providerId)}/begin`,
      {
        method: "POST",
        body: redirectUri ? { redirect_uri: redirectUri } : {},
      },
    );
  }

  async listSCIMTokens(): Promise<SCIMTokenInfo[]> {
    const res = await this.request<{ tokens: SCIMTokenInfo[] | null }>(
      "/api/v1/auth/scim/tokens",
    );
    return res.tokens ?? [];
  }

  createSCIMToken(input: {
    idp_id?: string;
    name: string;
  }): Promise<CreateSCIMTokenResponse> {
    return this.request<CreateSCIMTokenResponse>("/api/v1/auth/scim/tokens", {
      method: "POST",
      body: input,
    });
  }

  revokeSCIMToken(id: string): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>(
      `/api/v1/auth/scim/tokens/${encodeURIComponent(id)}`,
      { method: "DELETE" },
    );
  }

  // --- User Profiles ---

  getUserProfile(username: string): Promise<UserProfileView> {
    return this.request<UserProfileView>(
      `/api/v1/users/${encodeURIComponent(username)}`,
    );
  }

  updateUserProfile(
    username: string,
    input: UpdateUserProfileInput,
  ): Promise<UserProfileView> {
    return this.request<UserProfileView>(
      `/api/v1/users/${encodeURIComponent(username)}`,
      {
        method: "PATCH",
        body: input,
      },
    );
  }

  private async uploadAvatarFile<T>(path: string, file: File): Promise<T> {
    const form = new FormData();
    form.append("file", file);
    const headers: Record<string, string> = {
      Accept: "application/json",
    };
    const csrf = readCsrfCookie() || this.cachedCsrfToken;
    if (csrf) {
      headers[CSRF_HEADER_NAME] = csrf;
    }
    const res = await this.fetchImpl(`${this.baseUrl}${path}`, {
      method: "PUT",
      credentials: "include",
      headers,
      body: form,
    });
    const contentType = res.headers.get("content-type") ?? "";
    const isJson = contentType.includes("application/json");
    const payload = isJson ? await res.json().catch(() => null) : await res.text().catch(() => "");
    if (!res.ok) {
      const body =
        payload && typeof payload === "object" ? (payload as ApiErrorBody) : undefined;
      const errCode = body && typeof body.code === "string" ? body.code : undefined;
      const errMsg =
        body && typeof body.error === "string"
          ? body.error
          : typeof payload === "string" && payload.trim()
            ? payload.trim()
            : `Request failed with status ${res.status}`;
      throw new ApiError(res.status, errMsg, errCode, body);
    }
    return payload as T;
  }

  uploadUserAvatar(username: string, file: File): Promise<UserProfileView> {
    return this.uploadAvatarFile<UserProfileView>(
      `/api/v1/users/${encodeURIComponent(username)}/avatar`,
      file,
    );
  }

  deleteUserAvatar(username: string): Promise<UserProfileView> {
    return this.request<UserProfileView>(
      `/api/v1/users/${encodeURIComponent(username)}/avatar`,
      { method: "DELETE" },
    );
  }

  uploadOrgAvatar(orgPath: string, file: File): Promise<OrganizationView> {
    return this.uploadAvatarFile<OrganizationView>(
      `/api/v1/orgs/${encodeURIComponent(orgPath)}/avatar`,
      file,
    );
  }

  deleteOrgAvatar(orgPath: string): Promise<OrganizationView> {
    return this.request<OrganizationView>(
      `/api/v1/orgs/${encodeURIComponent(orgPath)}/avatar`,
      { method: "DELETE" },
    );
  }

  async getUserOrgs(username: string): Promise<UserOrgSummary[]> {
    const res = await this.request<{ organizations: UserOrgSummary[] | null }>(
      `/api/v1/users/${encodeURIComponent(username)}/orgs`,
    );
    return res.organizations ?? [];
  }

  followUser(username: string): Promise<FollowResult> {
    return this.request<FollowResult>(
      `/api/v1/users/${encodeURIComponent(username)}/follow`,
      { method: "POST", body: {} },
    );
  }

  unfollowUser(username: string): Promise<FollowResult> {
    return this.request<FollowResult>(
      `/api/v1/users/${encodeURIComponent(username)}/follow`,
      { method: "DELETE" },
    );
  }

  getUserContributions(username: string): Promise<UserContributionsView> {
    return this.request<UserContributionsView>(
      `/api/v1/users/${encodeURIComponent(username)}/contributions`,
    );
  }

  async listUserRepos(
    username: string,
    opts?: ListReposOptions,
  ): Promise<RepositoryItem[]> {
    const params = buildRepoListParams(opts);
    const qs = params.toString();
    const res = await this.request<{ repositories: RepositoryItem[] | null }>(
      `/api/v1/users/${encodeURIComponent(username)}/repos${qs ? `?${qs}` : ""}`,
    );
    return res.repositories ?? [];
  }

  // --- Organization Profiles & Lifecycle ---

  createOrg(payload: CreateOrganizationInput): Promise<OrganizationView> {
    return this.request<OrganizationView>("/api/v1/orgs", {
      method: "POST",
      body: payload,
    });
  }

  getOrgProfile(org: string): Promise<OrganizationView> {
    return this.request<OrganizationView>(
      `/api/v1/orgs/${encodeURIComponent(org)}`,
    );
  }

  updateOrgProfile(
    org: string,
    input: UpdateOrganizationInput,
  ): Promise<OrganizationView> {
    return this.request<OrganizationView>(
      `/api/v1/orgs/${encodeURIComponent(org)}`,
      {
        method: "PATCH",
        body: input,
      },
    );
  }

  deleteOrg(org: string, confirmOrgSlug: string): Promise<void> {
    return this.request<void>(`/api/v1/orgs/${encodeURIComponent(org)}`, {
      method: "DELETE",
      body: { confirm_org_slug: confirmOrgSlug },
    });
  }

  async listOrgRepos(
    org: string,
    opts?: ListReposOptions,
  ): Promise<RepositoryItem[]> {
    const params = buildRepoListParams(opts);
    const qs = params.toString();
    const res = await this.request<{ repositories: RepositoryItem[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/repos${qs ? `?${qs}` : ""}`,
    );
    return res.repositories ?? [];
  }

  async listOrgPullRequests(org: string): Promise<RecentPullRequest[]> {
    const res = await this.request<{ pull_requests: RecentPullRequest[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/pulls`,
    );
    return res.pull_requests ?? [];
  }

  createRepo(
    org: string,
    payload: CreateRepositoryInput,
  ): Promise<CreateRepositoryResponse> {
    return this.request<CreateRepositoryResponse>(
      `/api/v1/orgs/${encodeURIComponent(org)}/repos`,
      {
        method: "POST",
        body: payload,
      },
    );
  }

  updateRepo(
    org: string,
    repo: string,
    payload: UpdateRepositoryInput,
  ): Promise<RepositoryItem> {
    return this.request<RepositoryItem>(
      `/api/v1/orgs/${encodeURIComponent(org)}/repos/${encodeURIComponent(repo)}`,
      {
        method: "PATCH",
        body: payload,
      },
    );
  }

  deleteRepo(org: string, repo: string): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/repos/${encodeURIComponent(repo)}`,
      {
        method: "DELETE",
      },
    );
  }

  async listOrgMembers(org: string): Promise<OrgMemberView[]> {
    const res = await this.request<{ members: OrgMemberView[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/members`,
    );
    return res.members ?? [];
  }

  updateOrgMemberRole(
    org: string,
    username: string,
    role: OrgRole,
    visibility?: MembershipVisibility,
  ): Promise<OrgMembership> {
    return this.request<OrgMembership>(
      `/api/v1/orgs/${encodeURIComponent(org)}/members/${encodeURIComponent(username)}`,
      {
        method: "PATCH",
        body: visibility ? { role, visibility } : { role },
      },
    );
  }

  removeOrgMember(org: string, username: string): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/members/${encodeURIComponent(username)}`,
      {
        method: "DELETE",
      },
    );
  }

  async listOrgInvitations(org: string): Promise<OrgInvitation[]> {
    const res = await this.request<{ invitations: OrgInvitation[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/invitations`,
    );
    return res.invitations ?? [];
  }

  createOrgInvitation(
    org: string,
    payload: CreateOrgInvitationInput,
  ): Promise<OrgInvitation> {
    return this.request<OrgInvitation>(
      `/api/v1/orgs/${encodeURIComponent(org)}/invitations`,
      {
        method: "POST",
        body: payload,
      },
    );
  }

  revokeOrgInvitation(org: string, inviteId: string): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/invitations/${encodeURIComponent(inviteId)}`,
      {
        method: "DELETE",
      },
    );
  }

  acceptOrgInvitation(token: string): Promise<AcceptOrgInvitationResult> {
    return this.request<AcceptOrgInvitationResult>(
      `/api/v1/invitations/${encodeURIComponent(token)}/accept`,
      {
        method: "POST",
        body: {},
      },
    );
  }

  async listOrgTeams(org: string): Promise<OrgTeamView[]> {
    const res = await this.request<{ teams: OrgTeamView[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams`,
    );
    return res.teams ?? [];
  }

  createOrgTeam(
    org: string,
    payload: CreateOrgTeamInput,
  ): Promise<OrgTeamView> {
    return this.request<OrgTeamView>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams`,
      {
        method: "POST",
        body: payload,
      },
    );
  }

  updateOrgTeam(
    org: string,
    team: string,
    payload: UpdateOrgTeamInput,
  ): Promise<OrgTeamView> {
    return this.request<OrgTeamView>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}`,
      {
        method: "PATCH",
        body: payload,
      },
    );
  }

  deleteOrgTeam(org: string, team: string): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}`,
      {
        method: "DELETE",
      },
    );
  }

  async listOrgTeamMembers(
    org: string,
    team: string,
  ): Promise<OrgTeamMemberView[]> {
    const res = await this.request<{ members: OrgTeamMemberView[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}/members`,
    );
    return res.members ?? [];
  }

  addOrgTeamMember(
    org: string,
    team: string,
    username: string,
    role?: "member" | "maintainer",
  ): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}/members/${encodeURIComponent(username)}`,
      {
        method: "PUT",
        body: role ? { role } : {},
      },
    );
  }

  removeOrgTeamMember(
    org: string,
    team: string,
    username: string,
  ): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}/members/${encodeURIComponent(username)}`,
      {
        method: "DELETE",
      },
    );
  }

  async listOrgChildren(
    org: string,
    options?: { recursive?: boolean },
  ): Promise<OrganizationView[]> {
    const qs = options?.recursive ? "?recursive=true" : "";
    const res = await this.request<{ organizations: OrganizationView[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/children${qs}`,
    );
    return res.organizations ?? [];
  }

  moveOrg(
    org: string,
    payload: MoveOrganizationInput,
  ): Promise<OrganizationView> {
    return this.request<OrganizationView>(
      `/api/v1/orgs/${encodeURIComponent(org)}/move`,
      {
        method: "PATCH",
        body: payload,
      },
    );
  }

  resolveOrgPath(path: string): Promise<OrgResolveResult> {
    const qs = new URLSearchParams({ path });
    return this.request<OrgResolveResult>(
      `/api/v1/orgs/resolve?${qs.toString()}`,
    );
  }

  resolvePath(path: string): Promise<ResolvePathResult> {
    const qs = new URLSearchParams({ path });
    return this.request<ResolvePathResult>(
      `/api/v1/resolve?${qs.toString()}`,
    );
  }

  async listTeamRoleBindings(
    org: string,
    team: string,
  ): Promise<TeamRoleBinding[]> {
    const res = await this.request<{ bindings: TeamRoleBinding[] | null }>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}/bindings`,
    );
    return res.bindings ?? [];
  }

  addTeamRoleBinding(
    org: string,
    team: string,
    payload: CreateTeamRoleBindingInput,
  ): Promise<TeamRoleBinding> {
    return this.request<TeamRoleBinding>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}/bindings`,
      {
        method: "POST",
        body: payload,
      },
    );
  }

  deleteTeamRoleBinding(
    org: string,
    team: string,
    bindingId: string,
  ): Promise<void> {
    return this.request<void>(
      `/api/v1/orgs/${encodeURIComponent(org)}/teams/${encodeURIComponent(team)}/bindings/${encodeURIComponent(bindingId)}`,
      { method: "DELETE" },
    );
  }

  async listRepoDeployKeys(repoId: string): Promise<DeployKey[]> {
    const res = await this.request<{ deploy_keys: DeployKey[] | null }>(
      `/api/v1/repos/${encodeURIComponent(repoId)}/deploy-keys`,
    );
    return res.deploy_keys ?? [];
  }

  createRepoDeployKey(
    repoId: string,
    payload: CreateDeployKeyInput,
  ): Promise<DeployKey> {
    return this.request<DeployKey>(
      `/api/v1/repos/${encodeURIComponent(repoId)}/deploy-keys`,
      {
        method: "POST",
        body: payload,
      },
    );
  }

  deleteRepoDeployKey(repoId: string, keyId: string): Promise<void> {
    return this.request<void>(
      `/api/v1/repos/${encodeURIComponent(repoId)}/deploy-keys/${encodeURIComponent(keyId)}`,
      { method: "DELETE" },
    );
  }

  async listRepoCollaborators(repoId: string): Promise<RepoCollaborator[]> {
    const res = await this.request<{ collaborators: RepoCollaborator[] | null }>(
      `/api/v1/repos/${encodeURIComponent(repoId)}/collaborators`,
    );
    return res.collaborators ?? [];
  }

  upsertRepoCollaborator(
    repoId: string,
    payload: UpsertRepoCollaboratorInput,
  ): Promise<RepoCollaborator> {
    return this.request<RepoCollaborator>(
      `/api/v1/repos/${encodeURIComponent(repoId)}/collaborators`,
      {
        method: "PUT",
        body: payload,
      },
    );
  }

  deleteRepoCollaborator(
    repoId: string,
    kind: "user" | "team",
    handle: string,
  ): Promise<void> {
    return this.request<void>(
      `/api/v1/repos/${encodeURIComponent(repoId)}/collaborators/${encodeURIComponent(kind)}/${encodeURIComponent(handle)}`,
      { method: "DELETE" },
    );
  }

  getPermissionProvenance(
    principalId: string,
    target: string,
  ): Promise<PermissionProvenance> {
    const qs = new URLSearchParams({
      principal_id: principalId,
      target,
    });
    return this.request<PermissionProvenance>(
      `/api/v1/rbac/provenance?${qs.toString()}`,
    );
  }

  // --- Repository Overview & GitData Code Browser ---

  getRepoOverview(
    org: string,
    repo: string,
    ref?: string,
  ): Promise<RepoOverviewResponse> {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    const qs = params.toString();
    return this.request<RepoOverviewResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/overview${qs ? `?${qs}` : ""}`,
    );
  }

  listRepoRefs(
    org: string,
    repo: string,
    prefix?: string,
  ): Promise<ListRefsResponse> {
    const params = new URLSearchParams();
    if (prefix) params.set("prefix", prefix);
    const qs = params.toString();
    return this.request<ListRefsResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/refs${qs ? `?${qs}` : ""}`,
    );
  }

  resolveRepoRefPath(
    org: string,
    repo: string,
    refPath: string,
  ): Promise<ResolvedRefPath> {
    const params = new URLSearchParams({ path: refPath });
    return this.request<ResolvedRefPath>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/resolve-ref?${params.toString()}`,
    );
  }

  getRepoTree(
    org: string,
    repo: string,
    ref?: string,
    path?: string,
  ): Promise<RepoTreeResponse> {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    if (path) params.set("path", path);
    const qs = params.toString();
    return this.request<RepoTreeResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/tree${qs ? `?${qs}` : ""}`,
    );
  }

  getRepoBlob(
    org: string,
    repo: string,
    ref: string | undefined,
    path: string,
  ): Promise<RepoBlobResponse> {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    params.set("path", path);
    return this.request<RepoBlobResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/blob?${params.toString()}`,
    );
  }

  getFileBlame(
    org: string,
    repo: string,
    ref: string | undefined,
    path: string,
  ): Promise<RepoBlameResponse> {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    params.set("path", path);
    return this.request<RepoBlameResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/blame?${params.toString()}`,
    );
  }

  getRepoRawBlobUrl(
    org: string,
    repo: string,
    ref: string | undefined,
    path: string,
  ): string {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    params.set("path", path);
    params.set("raw", "true");
    return `${this.baseUrl}/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/blob?${params.toString()}`;
  }

  getRepoDirectoryDownloadUrl(
    org: string,
    repo: string,
    ref: string | undefined,
    path: string,
  ): string {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    if (path) params.set("path", path);
    const qs = params.toString();
    return `${this.baseUrl}/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/archive${qs ? `?${qs}` : ""}`;
  }

  getRepoReadme(
    org: string,
    repo: string,
    ref?: string,
  ): Promise<RepoReadmeResponse> {
    const params = new URLSearchParams();
    if (ref) params.set("ref", ref);
    const qs = params.toString();
    return this.request<RepoReadmeResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/readme${qs ? `?${qs}` : ""}`,
    );
  }

  getRepoCommits(
    org: string,
    repo: string,
    opts?: GetRepoCommitsOptions,
  ): Promise<RepoCommitsResponse> {
    const params = new URLSearchParams();
    if (opts?.ref) params.set("ref", opts.ref);
    if (opts?.path) params.set("path", opts.path);
    if (opts?.limit !== undefined && opts.limit > 0) {
      params.set("limit", String(opts.limit));
    }
    const qs = params.toString();
    return this.request<RepoCommitsResponse>(
      `/api/v1/repos/${encodeURIComponent(org)}/${encodeURIComponent(repo)}/commits${qs ? `?${qs}` : ""}`,
    );
  }

  getDashboard(): Promise<DashboardResponse> {
    return this.request<DashboardResponse>("/api/v1/dashboard");
  }

  async unifiedSearch(q: string, type?: string): Promise<UnifiedSearchResponse> {
    const params = new URLSearchParams();
    params.set("q", q);
    if (type) params.set("type", type);
    const res = await this.request<UnifiedSearchResponse>(
      `/api/v1/search?${params.toString()}`,
    );
    return {
      query: res.query ?? q,
      parsed: res.parsed ?? { text: "" },
      took_ms: res.took_ms ?? 0,
      counts: res.counts ?? {
        code: 0,
        pull_requests: 0,
        actions: 0,
        repositories: 0,
        commits: 0,
        organizations: 0,
        users: 0,
      },
      code: res.code ?? [],
      pull_requests: res.pull_requests ?? [],
      actions: res.actions ?? [],
      repositories: res.repositories ?? [],
      commits: res.commits ?? [],
      organizations: res.organizations ?? [],
      users: res.users ?? [],
    };
  }
}

function buildRepoListParams(opts?: ListReposOptions): URLSearchParams {
  const params = new URLSearchParams();
  if (!opts) return params;
  if (opts.q) params.set("q", opts.q);
  if (opts.type) params.set("type", opts.type);
  if (opts.language) params.set("language", opts.language);
  if (opts.sort) params.set("sort", opts.sort);
  if (opts.limit !== undefined) params.set("limit", String(opts.limit));
  if (opts.offset !== undefined) params.set("offset", String(opts.offset));
  if (opts.recursive) params.set("recursive", "true");
  return params;
}

export const apiClient = new StravinApiClient();
