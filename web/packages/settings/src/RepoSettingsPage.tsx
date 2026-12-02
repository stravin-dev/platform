import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import {
  ApiError,
  Badge,
  Button,
  EmptyState,
  Panel,
  ResponsiveDrawer,
  SelectMenu,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type BranchPolicy,
  type OrgMemberView,
  type OrgTeamView,
  type RepoVisibility,
  type RequiredCheck,
  type SelectMenuOption,
  type StackMergeMode,
  type UpdateRepositoryInput,
} from "@stravin/ui";
import { WebhooksSettingsPanel } from "./Wave4SettingsPanels";

export function normalizeBranchName(name: string): string {
  return name.trim().replace(/^refs\/heads\//, "").trim();
}

const REPO_VISIBILITY_OPTIONS: readonly SelectMenuOption<RepoVisibility>[] = [
  { value: "public", label: "Public" },
  { value: "private", label: "Private" },
  { value: "internal", label: "Internal" },
];

const COLLAB_KIND_OPTIONS: readonly SelectMenuOption<"user" | "team">[] = [
  { value: "user", label: "User" },
  { value: "team", label: "Team" },
];

const COLLAB_ROLE_OPTIONS: readonly SelectMenuOption<
  "read" | "triage" | "write" | "maintain" | "admin"
>[] = [
  { value: "read", label: "Read" },
  { value: "triage", label: "Triage" },
  { value: "write", label: "Write" },
  { value: "maintain", label: "Maintain" },
  { value: "admin", label: "Admin" },
];

const RULESET_ENFORCEMENT_OPTIONS: readonly SelectMenuOption<
  "active" | "evaluate" | "disabled"
>[] = [
  { value: "active", label: "Active" },
  { value: "evaluate", label: "Evaluate" },
  { value: "disabled", label: "Disabled" },
];

const STACK_MERGE_MODE_OPTIONS: readonly SelectMenuOption<StackMergeMode>[] = [
  { value: "FULL_STACK_ATOMIC", label: "FULL_STACK_ATOMIC" },
  { value: "BOTTOM_UP_CASCADE", label: "BOTTOM_UP_CASCADE" },
];

const WORKFLOW_PERMISSION_OPTIONS: readonly SelectMenuOption<"read-only" | "read-write">[] = [
  { value: "read-only", label: "Read repository contents permission" },
  { value: "read-write", label: "Read and write permissions" },
];

export type RepoSettingsSection =
  | "general"
  | "collaborators"
  | "rulesets"
  | "branches"
  | "tags"
  | "actions"
  | "webhooks"
  | "environments"
  | "deploy-keys"
  | "secrets";

interface NavItem {
  id: RepoSettingsSection;
  label: string;
  description: string;
  icon: ReactNode;
}

interface NavGroup {
  id: string;
  label?: string;
  items: NavItem[];
}

function IconGear() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <circle cx="8" cy="8" r="2.2" />
      <path d="M8 1.8v1.4M8 12.8v1.4M1.8 8h1.4M12.8 8h1.4M3.6 3.6l1 1M11.4 11.4l1 1M12.4 3.6l-1 1M4.6 11.4l-1 1" strokeLinecap="round" />
    </svg>
  );
}

function IconUsers() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <circle cx="6" cy="5.5" r="2.2" />
      <path d="M2 13c0-2 1.8-3.3 4-3.3s4 1.3 4 3.3" strokeLinecap="round" />
      <circle cx="11.2" cy="6.2" r="1.7" />
      <path d="M11 9.8c1.6.2 3 1.2 3 2.9" strokeLinecap="round" />
    </svg>
  );
}

function IconRuleset() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <path d="M3 3h10v10H3z" rx="1.5" />
      <path d="M5.5 6h5M5.5 8.5h3.5M5.5 11h2" strokeLinecap="round" />
    </svg>
  );
}

function IconBranch() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <circle cx="4.5" cy="3.5" r="1.5" />
      <circle cx="4.5" cy="12.5" r="1.5" />
      <circle cx="11.5" cy="5.5" r="1.5" />
      <path d="M4.5 5v6M11.5 7c0 2.5-2.5 3-7 3" strokeLinecap="round" />
    </svg>
  );
}

function IconTag() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <path d="M2.5 8.2V3.5a1 1 0 0 1 1-1h4.7l5.3 5.3a1 1 0 0 1 0 1.4l-4.3 4.3a1 1 0 0 1-1.4 0L2.5 8.2Z" />
      <circle cx="5.5" cy="5.5" r="0.9" fill="currentColor" stroke="none" />
    </svg>
  );
}

function IconActions() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <circle cx="8" cy="8" r="6" />
      <path d="M6.7 5.5 10.7 8l-4 2.5V5.5Z" fill="currentColor" stroke="none" />
    </svg>
  );
}

function IconWebhook() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <circle cx="8" cy="4" r="1.7" />
      <circle cx="4" cy="11.5" r="1.7" />
      <circle cx="12" cy="11.5" r="1.7" />
      <path d="M7.1 5.5 4.8 9.9M8.9 5.5l2.3 4.4M5.7 11.5h4.6" strokeLinecap="round" />
    </svg>
  );
}

function IconEnvironments() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <rect x="2.5" y="2.5" width="11" height="4.5" rx="1" />
      <rect x="2.5" y="9" width="11" height="4.5" rx="1" />
      <circle cx="5" cy="4.75" r="0.6" fill="currentColor" stroke="none" />
      <circle cx="5" cy="11.25" r="0.6" fill="currentColor" stroke="none" />
    </svg>
  );
}

function IconKey() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <circle cx="5.5" cy="6.5" r="3" />
      <path d="M7.8 8.8 13.5 14M11 11.5l1.8-1.8M12.2 12.7l1.3-1.3" strokeLinecap="round" />
    </svg>
  );
}

function IconSecrets() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <rect x="2.5" y="2.5" width="11" height="11" rx="2" />
      <path d="M8 5v6M5.4 6.5l5.2 3M10.6 6.5l-5.2 3" strokeLinecap="round" />
    </svg>
  );
}

const NAV_GROUPS: NavGroup[] = [
  {
    id: "top",
    items: [
      {
        id: "general",
        label: "General",
        description: "Repository identity, default branch, visibility, features, and danger zone.",
        icon: <IconGear />,
      },
    ],
  },
  {
    id: "access",
    label: "Access",
    items: [
      {
        id: "collaborators",
        label: "Collaborators and teams",
        description: "Manage people and teams with direct access to this repository.",
        icon: <IconUsers />,
      },
    ],
  },
  {
    id: "automation",
    label: "Code, planning, and automation",
    items: [
      {
        id: "rulesets",
        label: "Rulesets",
        description: "Reusable ref targeting rules for branches and tags.",
        icon: <IconRuleset />,
      },
      {
        id: "branches",
        label: "Branches",
        description: "Branch protection rules, required checks, and Stravin Gate Merge Queue.",
        icon: <IconBranch />,
      },
      {
        id: "tags",
        label: "Tags",
        description: "Repository tags and tag protection rules.",
        icon: <IconTag />,
      },
      {
        id: "actions",
        label: "Actions",
        description: "Workflow execution permissions, token scope, and retention.",
        icon: <IconActions />,
      },
      {
        id: "webhooks",
        label: "Webhooks",
        description: "HMAC-SHA256 outbound endpoints and dead-letter queue replay.",
        icon: <IconWebhook />,
      },
      {
        id: "environments",
        label: "Environments",
        description: "Deployment targets, wait timers, and reviewer gates.",
        icon: <IconEnvironments />,
      },
    ],
  },
  {
    id: "security",
    label: "Security and quality",
    items: [
      {
        id: "deploy-keys",
        label: "Deploy keys",
        description: "Repository-scoped SSH keys for read-only or write CI/CD access.",
        icon: <IconKey />,
      },
      {
        id: "secrets",
        label: "Secrets and variables",
        description: "Encrypted repository secrets and plain-text workflow variables.",
        icon: <IconSecrets />,
      },
    ],
  },
];

const ALL_NAV_ITEMS: NavItem[] = NAV_GROUPS.flatMap((g) => g.items);

interface RepoFeaturesState {
  issues: boolean;
  pullRequests: boolean;
  actions: boolean;
  mergeQueue: boolean;
}

interface BranchPolicyDraft {
  branchPattern: string;
  requiredApprovals: number;
  requireSignedCommits: boolean;
  requireLinearHistory: boolean;
  mergeQueueEnabled: boolean;
  allowTreeOidReuse: boolean;
  maxBatchSize: number;
  stackMergeMode: StackMergeMode;
  requiredChecks: RequiredCheck[];
}

interface CollaboratorEntry {
  id: string;
  handle: string;
  kind: "user" | "team";
  role: "read" | "triage" | "write" | "maintain" | "admin";
}

interface RulesetEntry {
  id: string;
  name: string;
  enforcement: "active" | "evaluate" | "disabled";
  targetPattern: string;
  blockForcePush: boolean;
  requirePullRequest: boolean;
}

interface TagRuleEntry {
  id: string;
  pattern: string;
  disallowDeletion: boolean;
}

interface ActionsConfigState {
  policy: "all" | "local_only" | "disabled";
  workflowPermissions: "read-write" | "read-only";
  retentionDays: number;
}

interface EnvironmentEntry {
  id: string;
  name: string;
  waitTimerMinutes: number;
  requiredReviewers: string;
}

interface DeployKeyEntry {
  id: string;
  title: string;
  fingerprint: string;
  readOnly: boolean;
}

interface RepoSecretEntry {
  id: string;
  name: string;
  updatedAt: string;
}

interface RepoVariableEntry {
  id: string;
  name: string;
  value: string;
  updatedAt: string;
}

const DEFAULT_BRANCH_POLICY: BranchPolicyDraft = {
  branchPattern: "main",
  requiredApprovals: 1,
  requireSignedCommits: false,
  requireLinearHistory: true,
  mergeQueueEnabled: true,
  allowTreeOidReuse: true,
  maxBatchSize: 4,
  stackMergeMode: "FULL_STACK_ATOMIC",
  requiredChecks: [{ app_id: "stravin-run", check_name: "ci-test" }],
};

function parseRepoCoordinates(
  orgProp?: string,
  repoProp?: string,
  repoIdProp?: string,
): { org: string; repo: string; repoId: string } {
  if (orgProp && repoProp) {
    return {
      org: orgProp,
      repo: repoProp,
      repoId: repoIdProp || `${orgProp}/${repoProp}`,
    };
  }
  if (repoIdProp) {
    const idx = repoIdProp.lastIndexOf("/");
    if (idx > 0 && idx < repoIdProp.length - 1) {
      return {
        org: repoIdProp.slice(0, idx),
        repo: repoIdProp.slice(idx + 1),
        repoId: repoIdProp,
      };
    }
    return { org: "", repo: repoIdProp, repoId: repoIdProp };
  }
  return { org: orgProp ?? "", repo: repoProp ?? "", repoId: "" };
}

function branchPoliciesEqual(a: BranchPolicyDraft, b: BranchPolicyDraft): boolean {
  if (
    a.branchPattern !== b.branchPattern ||
    a.requiredApprovals !== b.requiredApprovals ||
    a.requireSignedCommits !== b.requireSignedCommits ||
    a.requireLinearHistory !== b.requireLinearHistory ||
    a.mergeQueueEnabled !== b.mergeQueueEnabled ||
    a.allowTreeOidReuse !== b.allowTreeOidReuse ||
    a.maxBatchSize !== b.maxBatchSize ||
    a.stackMergeMode !== b.stackMergeMode ||
    a.requiredChecks.length !== b.requiredChecks.length
  ) {
    return false;
  }
  return a.requiredChecks.every(
    (chk, i) =>
      chk.app_id === b.requiredChecks[i]?.app_id &&
      chk.check_name === b.requiredChecks[i]?.check_name,
  );
}

export interface RepoSettingsPageProps {
  org?: string;
  repo?: string;
  repoId?: string;
  onNavigate?: (path: string) => void;
}

export function RepoSettingsPage({
  org: orgProp,
  repo: repoProp,
  repoId: repoIdProp,
  onNavigate,
}: RepoSettingsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const { org, repo, repoId } = useMemo(
    () => parseRepoCoordinates(orgProp, repoProp, repoIdProp),
    [orgProp, repoProp, repoIdProp],
  );
  useDocumentTitle(formatDocumentTitle(`${org}/${repo}`, "Repository Settings"));

  const [section, setSection] = useState<RepoSettingsSection>("general");
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  // General: Repository name
  const [savedRepoName, setSavedRepoName] = useState(repo);
  const [repoName, setRepoName] = useState(repo);

  // General: Template repository
  const [savedIsTemplate, setSavedIsTemplate] = useState(false);
  const [isTemplate, setIsTemplate] = useState(false);

  // General: Default branch
  const [availableBranches, setAvailableBranches] = useState<string[]>(["main"]);
  const [savedDefaultBranch, setSavedDefaultBranch] = useState("main");
  const [defaultBranch, setDefaultBranch] = useState("main");

  // General: Description & visibility
  const [savedDescription, setSavedDescription] = useState("");
  const [description, setDescription] = useState("");
  const [savingDetails, setSavingDetails] = useState(false);
  const [savedVisibility, setSavedVisibility] = useState<RepoVisibility>("private");
  const [visibility, setVisibility] = useState<RepoVisibility>("private");

  // General: Releases
  const [savedReleaseImmutability, setSavedReleaseImmutability] = useState(false);
  const [releaseImmutability, setReleaseImmutability] = useState(false);

  // General: Features
  const [savedFeatures, setSavedFeatures] = useState<RepoFeaturesState>({
    issues: true,
    pullRequests: true,
    actions: true,
    mergeQueue: true,
  });
  const [features, setFeatures] = useState<RepoFeaturesState>({
    issues: true,
    pullRequests: true,
    actions: true,
    mergeQueue: true,
  });

  // General: Danger Zone
  const [archived, setArchived] = useState(false);
  const [deleteConfirmText, setDeleteConfirmText] = useState("");
  const [deletingRepo, setDeletingRepo] = useState(false);

  // Access: Collaborators & teams
  const [orgMembers, setOrgMembers] = useState<OrgMemberView[]>([]);
  const [orgTeams, setOrgTeams] = useState<OrgTeamView[]>([]);
  const [collaborators, setCollaborators] = useState<CollaboratorEntry[]>([]);
  const [newCollabHandle, setNewCollabHandle] = useState("");
  const [newCollabKind, setNewCollabKind] = useState<"user" | "team">("user");
  const [newCollabRole, setNewCollabRole] = useState<CollaboratorEntry["role"]>("write");

  // Rulesets
  const [rulesets, setRulesets] = useState<RulesetEntry[]>([]);
  const [rulesetName, setRulesetName] = useState("");
  const [rulesetEnforcement, setRulesetEnforcement] = useState<RulesetEntry["enforcement"]>("active");
  const [rulesetPattern, setRulesetPattern] = useState("refs/heads/main");
  const [rulesetBlockForcePush, setRulesetBlockForcePush] = useState(true);
  const [rulesetRequirePR, setRulesetRequirePR] = useState(true);

  // Branches (Branch protection & Stravin Gate)
  const [savedBranchPolicy, setSavedBranchPolicy] = useState<BranchPolicyDraft>(DEFAULT_BRANCH_POLICY);
  const [branchPolicy, setBranchPolicy] = useState<BranchPolicyDraft>(DEFAULT_BRANCH_POLICY);
  const [newCheckAppId, setNewCheckAppId] = useState("stravin-run");
  const [newCheckName, setNewCheckName] = useState("");
  const [savingBranchPolicy, setSavingBranchPolicy] = useState(false);

  // Tags
  const [repoTags, setRepoTags] = useState<string[]>([]);
  const [tagRules, setTagRules] = useState<TagRuleEntry[]>([]);
  const [newTagPattern, setNewTagPattern] = useState("");
  const [newTagDisallowDelete, setNewTagDisallowDelete] = useState(true);

  // Actions
  const [savedActionsConfig, setSavedActionsConfig] = useState<ActionsConfigState>({
    policy: "all",
    workflowPermissions: "read-only",
    retentionDays: 90,
  });
  const [actionsConfig, setActionsConfig] = useState<ActionsConfigState>({
    policy: "all",
    workflowPermissions: "read-only",
    retentionDays: 90,
  });

  // Environments
  const [environments, setEnvironments] = useState<EnvironmentEntry[]>([]);
  const [newEnvName, setNewEnvName] = useState("");
  const [newEnvWaitMinutes, setNewEnvWaitMinutes] = useState(0);
  const [newEnvReviewers, setNewEnvReviewers] = useState("");

  // Deploy keys
  const [deployKeys, setDeployKeys] = useState<DeployKeyEntry[]>([]);
  const [deployKeyTitle, setDeployKeyTitle] = useState("");
  const [deployKeyMaterial, setDeployKeyMaterial] = useState("");
  const [deployKeyWrite, setDeployKeyWrite] = useState(false);

  // Secrets & variables
  const [secretsTab, setSecretsTab] = useState<"secrets" | "variables">("secrets");
  const [secrets, setSecrets] = useState<RepoSecretEntry[]>([]);
  const [secretName, setSecretName] = useState("");
  const [secretValue, setSecretValue] = useState("");
  const [variables, setVariables] = useState<RepoVariableEntry[]>([]);
  const [varName, setVarName] = useState("");
  const [varValue, setVarValue] = useState("");

  // Reset repo name if props change
  useEffect(() => {
    setSavedRepoName(repo);
    setRepoName(repo);
    setDeleteConfirmText("");
  }, [repo, org]);

  // Load repository metadata (overview + refs)
  const loadRepoMetadata = useCallback(async () => {
    if (!session.authenticated || !org || !repo) return;
    try {
      if (typeof client.getRepoOverview === "function") {
        const overview = await client.getRepoOverview(org, repo);
        if (overview?.repository) {
          const r = overview.repository;
          setSavedRepoName(r.name || repo);
          setRepoName(r.name || repo);
          setSavedDescription(r.description ?? "");
          setDescription(r.description ?? "");
          setSavedVisibility(r.visibility ?? "private");
          setVisibility(r.visibility ?? "private");
          const defBranch =
            normalizeBranchName(r.default_branch || overview.default_branch || "") || "main";
          setSavedDefaultBranch(defBranch);
          setDefaultBranch(defBranch);
          const branches = (overview.refs ?? [])
            .filter((ref) => ref.kind === "branch" || ref.name.startsWith("refs/heads/"))
            .map((ref) => normalizeBranchName(ref.name))
            .filter((name) => name.length > 0);
          const orderedBranches =
            branches.length > 0
              ? branches.includes(defBranch)
                ? branches
                : [defBranch, ...branches]
              : [defBranch];
          setAvailableBranches(Array.from(new Set(orderedBranches)));

          const s = (r.settings ?? {}) as Record<string, unknown>;
          if (typeof s.is_template === "boolean") {
            setSavedIsTemplate(s.is_template);
            setIsTemplate(s.is_template);
          }
          if (typeof s.release_immutability === "boolean") {
            setSavedReleaseImmutability(s.release_immutability);
            setReleaseImmutability(s.release_immutability);
          }
          if (typeof s.archived === "boolean") {
            setArchived(s.archived);
          }
          if (s.features && typeof s.features === "object") {
            const f = s.features as Partial<RepoFeaturesState>;
            const nextFeatures: RepoFeaturesState = {
              issues: f.issues ?? true,
              pullRequests: f.pullRequests ?? true,
              actions: f.actions ?? true,
              mergeQueue: f.mergeQueue ?? true,
            };
            setSavedFeatures(nextFeatures);
            setFeatures(nextFeatures);
          }
          if (Array.isArray(s.collaborators)) {
            setCollaborators(s.collaborators as CollaboratorEntry[]);
          }
          if (Array.isArray(s.rulesets)) {
            setRulesets(s.rulesets as RulesetEntry[]);
          }
          if (Array.isArray(s.tag_rules)) {
            setTagRules(s.tag_rules as TagRuleEntry[]);
          }
          if (s.actions && typeof s.actions === "object") {
            const a = s.actions as Partial<ActionsConfigState>;
            const nextActions: ActionsConfigState = {
              policy: a.policy ?? "all",
              workflowPermissions: a.workflowPermissions ?? "read-only",
              retentionDays: typeof a.retentionDays === "number" ? a.retentionDays : 90,
            };
            setSavedActionsConfig(nextActions);
            setActionsConfig(nextActions);
          }
          if (Array.isArray(s.environments)) {
            setEnvironments(s.environments as EnvironmentEntry[]);
          }
          if (Array.isArray(s.deploy_keys)) {
            setDeployKeys(s.deploy_keys as DeployKeyEntry[]);
          }
          if (Array.isArray(s.secrets)) {
            setSecrets(s.secrets as RepoSecretEntry[]);
          }
          if (Array.isArray(s.variables)) {
            setVariables(s.variables as RepoVariableEntry[]);
          }
        }
      }
    } catch {
      // Keep defaults when overview endpoint is unavailable or repo is empty.
    }
  }, [client, org, repo, session.authenticated]);

  useEffect(() => {
    void loadRepoMetadata();
  }, [loadRepoMetadata]);

  // Load section-specific backend data
  const loadSectionData = useCallback(async () => {
    if (!session.authenticated) return;
    if (section === "branches" || section === "rulesets") {
      if (!repoId || typeof client.listBranchPolicies !== "function") return;
      try {
        const policies = await client.listBranchPolicies(repoId);
        const current = policies.find((p) => p.branch_pattern === "main") ?? policies[0];
        if (current) {
          const next: BranchPolicyDraft = {
            branchPattern: current.branch_pattern,
            requiredApprovals: current.required_approvals,
            requireSignedCommits: current.require_signed_commits,
            requireLinearHistory: current.require_linear_history,
            mergeQueueEnabled: current.merge_queue_enabled,
            allowTreeOidReuse: current.allow_tree_oid_reuse,
            maxBatchSize: current.max_batch_size || 4,
            stackMergeMode: current.default_stack_merge_mode || "FULL_STACK_ATOMIC",
            requiredChecks: current.required_checks ?? [],
          };
          setSavedBranchPolicy(next);
          setBranchPolicy(next);
        }
      } catch (err) {
        setError(err instanceof ApiError ? err.message : "Failed to load branch protection policies");
      }
    } else if (section === "collaborators") {
      if (!org) return;
      try {
        const [members, teams] = await Promise.all([
          typeof client.listOrgMembers === "function"
            ? client.listOrgMembers(org).catch(() => [])
            : Promise.resolve([]),
          typeof client.listOrgTeams === "function"
            ? client.listOrgTeams(org).catch(() => [])
            : Promise.resolve([]),
        ]);
        setOrgMembers(members);
        setOrgTeams(teams);
      } catch {
        // User-owned repositories may not have org endpoints.
      }
    } else if (section === "tags") {
      if (!org || !repo || typeof client.listRepoRefs !== "function") return;
      try {
        const res = await client.listRepoRefs(org, repo, "refs/tags/");
        setRepoTags(
          (res?.refs ?? []).map((r) => r.name.replace(/^refs\/tags\//, "")),
        );
      } catch {
        setRepoTags([]);
      }
    }
  }, [client, org, repo, repoId, section, session.authenticated]);

  useEffect(() => {
    void loadSectionData();
  }, [loadSectionData]);

  // Dirty-state computations per section
  const isRenameDirty =
    repoName.trim().length > 0 && repoName.trim() !== savedRepoName;
  const isTemplateDirty = isTemplate !== savedIsTemplate;
  const normalizedDefaultBranch = normalizeBranchName(defaultBranch);
  const isDefaultBranchDirty =
    normalizedDefaultBranch.length > 0 && normalizedDefaultBranch !== savedDefaultBranch;
  const isDetailsDirty =
    description !== savedDescription || visibility !== savedVisibility;
  const isReleaseDirty = releaseImmutability !== savedReleaseImmutability;
  const isFeaturesDirty =
    features.issues !== savedFeatures.issues ||
    features.pullRequests !== savedFeatures.pullRequests ||
    features.actions !== savedFeatures.actions ||
    features.mergeQueue !== savedFeatures.mergeQueue;
  const isBranchPolicyDirty = !branchPoliciesEqual(branchPolicy, savedBranchPolicy);
  const isActionsDirty =
    actionsConfig.policy !== savedActionsConfig.policy ||
    actionsConfig.workflowPermissions !== savedActionsConfig.workflowPermissions ||
    actionsConfig.retentionDays !== savedActionsConfig.retentionDays;
  const isRulesetDirty =
    rulesetName.trim().length > 0 && rulesetPattern.trim().length > 0;
  const isTagRuleDirty = newTagPattern.trim().length > 0;
  const isEnvDirty = newEnvName.trim().length > 0;
  const isDeployKeyDirty =
    deployKeyTitle.trim().length > 0 && deployKeyMaterial.trim().length > 0;
  const isSecretDirty =
    secretName.trim().length > 0 && secretValue.trim().length > 0;
  const isVarDirty =
    varName.trim().length > 0 && varValue.trim().length > 0;

  // Persist repository updates via PATCH /api/v1/orgs/{org}/repos/{repo}
  const persistRepoPatch = useCallback(
    async (patch: UpdateRepositoryInput) => {
      if (!org || !(savedRepoName || repo)) {
        throw new Error("Repository coordinates are missing.");
      }
      if (typeof client.updateRepo !== "function") {
        throw new Error("Repository update API is unavailable.");
      }
      return client.updateRepo(org, savedRepoName || repo, patch);
    },
    [client, org, repo, savedRepoName],
  );

  // Handlers
  const handleRenameRepo = async (event: FormEvent) => {
    event.preventDefault();
    if (!isRenameDirty) return;
    const nextName = repoName.trim();
    setError(null);
    setStatusMsg(null);
    try {
      const updated = await persistRepoPatch({ name: nextName });
      const resolvedName = updated?.name || nextName;
      setSavedRepoName(resolvedName);
      setRepoName(resolvedName);
      setStatusMsg(`Repository renamed to "${resolvedName}".`);
      if (org && resolvedName !== repo) {
        onNavigate?.(`/${encodePathSegments(org)}/${encodeURIComponent(resolvedName)}/-/settings`);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to rename repository");
    }
  };

  const handleSaveTemplate = async (event: FormEvent) => {
    event.preventDefault();
    if (!isTemplateDirty) return;
    setError(null);
    setStatusMsg(null);
    try {
      await persistRepoPatch({ settings: { is_template: isTemplate } });
      setSavedIsTemplate(isTemplate);
      setStatusMsg(
        isTemplate
          ? "Repository marked as a template repository."
          : "Template repository setting disabled.",
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save template setting");
    }
  };

  const handleSaveDefaultBranch = async (event: FormEvent) => {
    event.preventDefault();
    if (!isDefaultBranchDirty) return;
    const nextBranch = normalizeBranchName(defaultBranch);
    if (!nextBranch) return;
    setError(null);
    setStatusMsg(null);
    try {
      const updated = await persistRepoPatch({ default_branch: nextBranch });
      const resolvedBranch = normalizeBranchName(updated?.default_branch || nextBranch) || nextBranch;
      setSavedDefaultBranch(resolvedBranch);
      setDefaultBranch(resolvedBranch);
      setAvailableBranches((prev) => {
        const normalized = prev.map(normalizeBranchName).filter((b) => b.length > 0);
        return Array.from(
          new Set(normalized.includes(resolvedBranch) ? normalized : [resolvedBranch, ...normalized]),
        );
      });
      setStatusMsg(`Default branch updated to "${resolvedBranch}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save default branch");
    }
  };

  const handleSaveDetails = async (event: FormEvent) => {
    event.preventDefault();
    if (!isDetailsDirty || savingDetails) return;
    setError(null);
    setStatusMsg(null);
    setSavingDetails(true);
    try {
      const updated = await persistRepoPatch({
        description: description.trim(),
        visibility,
      });
      const resolvedDesc = updated?.description ?? description.trim();
      const resolvedVis = updated?.visibility ?? visibility;
      setSavedDescription(resolvedDesc);
      setDescription(resolvedDesc);
      setSavedVisibility(resolvedVis);
      setVisibility(resolvedVis);
      setStatusMsg(`Saved repository description and ${resolvedVis} visibility.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save repository details");
    } finally {
      setSavingDetails(false);
    }
  };

  const handleSaveReleases = async (event: FormEvent) => {
    event.preventDefault();
    if (!isReleaseDirty) return;
    setError(null);
    setStatusMsg(null);
    try {
      await persistRepoPatch({ settings: { release_immutability: releaseImmutability } });
      setSavedReleaseImmutability(releaseImmutability);
      setStatusMsg(
        releaseImmutability
          ? "Release immutability enabled."
          : "Release immutability disabled.",
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save release settings");
    }
  };

  const handleSaveFeatures = async (event: FormEvent) => {
    event.preventDefault();
    if (!isFeaturesDirty) return;
    setError(null);
    setStatusMsg(null);
    try {
      const nextFeatures = { ...features };
      await persistRepoPatch({ settings: { features: nextFeatures } });
      setSavedFeatures(nextFeatures);
      setStatusMsg("Saved repository feature settings.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save feature settings");
    }
  };

  const handleToggleArchive = async () => {
    setError(null);
    setStatusMsg(null);
    const next = !archived;
    try {
      await persistRepoPatch({ settings: { archived: next } });
      setArchived(next);
      setStatusMsg(
        next
          ? `Archived ${repoId || savedRepoName}. Repository is now read-only.`
          : `Unarchived ${repoId || savedRepoName}.`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update archive state");
    }
  };

  const handleDeleteRepo = async (event: FormEvent) => {
    event.preventDefault();
    const expectedConfirm = repoId || savedRepoName;
    if (deleteConfirmText.trim() !== expectedConfirm) return;
    setError(null);
    setStatusMsg(null);
    setDeletingRepo(true);
    try {
      if (org && (savedRepoName || repo) && typeof client.deleteRepo === "function") {
        await client.deleteRepo(org, savedRepoName || repo);
      }
      setStatusMsg(`Deleted repository "${expectedConfirm}".`);
      onNavigate?.("/");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete repository");
    } finally {
      setDeletingRepo(false);
    }
  };

  const handleAddCollaborator = async (event: FormEvent) => {
    event.preventDefault();
    const handle = newCollabHandle.trim();
    if (!handle) return;
    setError(null);
    setStatusMsg(null);
    const nextList: CollaboratorEntry[] = [
      {
        id: `${newCollabKind}-${handle}-${Date.now()}`,
        handle,
        kind: newCollabKind,
        role: newCollabRole,
      },
      ...collaborators,
    ];
    try {
      await persistRepoPatch({ settings: { collaborators: nextList } });
      setCollaborators(nextList);
      setNewCollabHandle("");
      setStatusMsg(`Added ${newCollabKind} "${handle}" with ${newCollabRole} access.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to add collaborator");
    }
  };

  const handleRemoveCollaborator = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = collaborators.filter((c) => c.id !== id);
    try {
      await persistRepoPatch({ settings: { collaborators: nextList } });
      setCollaborators(nextList);
      setStatusMsg("Removed collaborator access.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove collaborator");
    }
  };

  const handleSaveRuleset = async (event: FormEvent) => {
    event.preventDefault();
    if (!isRulesetDirty) return;
    setError(null);
    setStatusMsg(null);
    const created: RulesetEntry = {
      id: `rs-${Date.now()}`,
      name: rulesetName.trim(),
      enforcement: rulesetEnforcement,
      targetPattern: rulesetPattern.trim(),
      blockForcePush: rulesetBlockForcePush,
      requirePullRequest: rulesetRequirePR,
    };
    const nextList = [created, ...rulesets];
    try {
      await persistRepoPatch({ settings: { rulesets: nextList } });
      setRulesets(nextList);
      setRulesetName("");
      setStatusMsg(`Saved ruleset "${created.name}" (${created.enforcement}).`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save ruleset");
    }
  };

  const handleDeleteRuleset = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = rulesets.filter((r) => r.id !== id);
    try {
      await persistRepoPatch({ settings: { rulesets: nextList } });
      setRulesets(nextList);
      setStatusMsg("Deleted ruleset.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete ruleset");
    }
  };

  const handleAddRequiredCheck = () => {
    const appId = newCheckAppId.trim();
    const checkName = newCheckName.trim();
    if (!appId || !checkName) return;
    if (
      branchPolicy.requiredChecks.some(
        (c) => c.app_id === appId && c.check_name === checkName,
      )
    ) {
      return;
    }
    setBranchPolicy((prev) => ({
      ...prev,
      requiredChecks: [...prev.requiredChecks, { app_id: appId, check_name: checkName }],
    }));
    setNewCheckName("");
  };

  const handleRemoveRequiredCheck = (appId: string, checkName: string) => {
    setBranchPolicy((prev) => ({
      ...prev,
      requiredChecks: prev.requiredChecks.filter(
        (c) => !(c.app_id === appId && c.check_name === checkName),
      ),
    }));
  };

  const handleSaveBranchPolicy = async (event: FormEvent) => {
    event.preventDefault();
    if (!repoId || !isBranchPolicyDirty) return;
    setError(null);
    setStatusMsg(null);
    setSavingBranchPolicy(true);
    try {
      const payload: BranchPolicy = {
        repo_id: repoId,
        branch_pattern: branchPolicy.branchPattern.trim() || "main",
        required_approvals: branchPolicy.requiredApprovals,
        require_signed_commits: branchPolicy.requireSignedCommits,
        require_linear_history: branchPolicy.requireLinearHistory,
        required_checks: branchPolicy.requiredChecks,
        allow_tree_oid_reuse: branchPolicy.allowTreeOidReuse,
        merge_queue_enabled: branchPolicy.mergeQueueEnabled,
        default_stack_merge_mode: branchPolicy.stackMergeMode,
        max_batch_size: branchPolicy.maxBatchSize,
      };
      const saved = await client.setBranchPolicy(repoId, payload);
      const nextSaved: BranchPolicyDraft = {
        branchPattern: saved.branch_pattern,
        requiredApprovals: saved.required_approvals,
        requireSignedCommits: saved.require_signed_commits,
        requireLinearHistory: saved.require_linear_history,
        mergeQueueEnabled: saved.merge_queue_enabled,
        allowTreeOidReuse: saved.allow_tree_oid_reuse,
        maxBatchSize: saved.max_batch_size || 4,
        stackMergeMode: saved.default_stack_merge_mode || "FULL_STACK_ATOMIC",
        requiredChecks: saved.required_checks ?? [],
      };
      setSavedBranchPolicy(nextSaved);
      setBranchPolicy(nextSaved);
      setStatusMsg(`Saved branch protection policy for "${saved.branch_pattern}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save branch protection policy");
    } finally {
      setSavingBranchPolicy(false);
    }
  };

  const handleDeleteTag = async (tagName: string) => {
    if (!repoId) return;
    setError(null);
    try {
      if (typeof client.deleteRepoTag === "function") {
        await client.deleteRepoTag(repoId, tagName);
      }
      setRepoTags((prev) => prev.filter((t) => t !== tagName));
      setStatusMsg(`Deleted tag "${tagName}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete tag");
    }
  };

  const handleSaveTagRule = async (event: FormEvent) => {
    event.preventDefault();
    if (!isTagRuleDirty) return;
    setError(null);
    setStatusMsg(null);
    const created: TagRuleEntry = {
      id: `tag-rule-${Date.now()}`,
      pattern: newTagPattern.trim(),
      disallowDeletion: newTagDisallowDelete,
    };
    const nextList = [created, ...tagRules];
    try {
      await persistRepoPatch({ settings: { tag_rules: nextList } });
      setTagRules(nextList);
      setNewTagPattern("");
      setStatusMsg(`Saved tag protection rule for "${created.pattern}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save tag protection rule");
    }
  };

  const handleDeleteTagRule = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = tagRules.filter((r) => r.id !== id);
    try {
      await persistRepoPatch({ settings: { tag_rules: nextList } });
      setTagRules(nextList);
      setStatusMsg("Deleted tag protection rule.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete tag protection rule");
    }
  };

  const handleSaveActions = async (event: FormEvent) => {
    event.preventDefault();
    if (!isActionsDirty) return;
    setError(null);
    setStatusMsg(null);
    const nextActions = { ...actionsConfig };
    try {
      await persistRepoPatch({ settings: { actions: nextActions } });
      setSavedActionsConfig(nextActions);
      setStatusMsg("Saved Actions permissions and retention settings.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save Actions settings");
    }
  };

  const handleSaveEnvironment = async (event: FormEvent) => {
    event.preventDefault();
    if (!isEnvDirty) return;
    setError(null);
    setStatusMsg(null);
    const created: EnvironmentEntry = {
      id: `env-${Date.now()}`,
      name: newEnvName.trim(),
      waitTimerMinutes: newEnvWaitMinutes,
      requiredReviewers: newEnvReviewers.trim(),
    };
    const nextList = [created, ...environments];
    try {
      await persistRepoPatch({ settings: { environments: nextList } });
      setEnvironments(nextList);
      setNewEnvName("");
      setNewEnvWaitMinutes(0);
      setNewEnvReviewers("");
      setStatusMsg(`Created deployment environment "${created.name}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save environment");
    }
  };

  const handleDeleteEnvironment = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = environments.filter((item) => item.id !== id);
    try {
      await persistRepoPatch({ settings: { environments: nextList } });
      setEnvironments(nextList);
      setStatusMsg("Deleted deployment environment.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete environment");
    }
  };

  const handleAddDeployKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!isDeployKeyDirty) return;
    setError(null);
    setStatusMsg(null);
    const trimmedKey = deployKeyMaterial.trim();
    const preview = trimmedKey.slice(0, 24);
    const created: DeployKeyEntry = {
      id: `dk-${Date.now()}`,
      title: deployKeyTitle.trim(),
      fingerprint: `SHA256:${preview}…`,
      readOnly: !deployKeyWrite,
    };
    const nextList = [created, ...deployKeys];
    try {
      await persistRepoPatch({ settings: { deploy_keys: nextList } });
      setDeployKeys(nextList);
      setDeployKeyTitle("");
      setDeployKeyMaterial("");
      setDeployKeyWrite(false);
      setStatusMsg(`Added deploy key "${created.title}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to add deploy key");
    }
  };

  const handleDeleteDeployKey = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = deployKeys.filter((item) => item.id !== id);
    try {
      await persistRepoPatch({ settings: { deploy_keys: nextList } });
      setDeployKeys(nextList);
      setStatusMsg("Deleted deploy key.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete deploy key");
    }
  };

  const handleSaveSecret = async (event: FormEvent) => {
    event.preventDefault();
    if (!isSecretDirty) return;
    setError(null);
    setStatusMsg(null);
    const normalized = secretName.trim().toUpperCase().replace(/[^A-Z0-9_]/g, "_");
    const nextList: RepoSecretEntry[] = [
      { id: `sec-${Date.now()}`, name: normalized, updatedAt: new Date().toISOString() },
      ...secrets.filter((s) => s.name !== normalized),
    ];
    try {
      await persistRepoPatch({ settings: { secrets: nextList } });
      setSecrets(nextList);
      setSecretName("");
      setSecretValue("");
      setStatusMsg(`Saved repository secret "${normalized}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save repository secret");
    }
  };

  const handleDeleteSecret = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = secrets.filter((item) => item.id !== id);
    try {
      await persistRepoPatch({ settings: { secrets: nextList } });
      setSecrets(nextList);
      setStatusMsg("Deleted repository secret.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete repository secret");
    }
  };

  const handleSaveVariable = async (event: FormEvent) => {
    event.preventDefault();
    if (!isVarDirty) return;
    setError(null);
    setStatusMsg(null);
    const normalized = varName.trim().toUpperCase().replace(/[^A-Z0-9_]/g, "_");
    const nextList: RepoVariableEntry[] = [
      {
        id: `var-${Date.now()}`,
        name: normalized,
        value: varValue.trim(),
        updatedAt: new Date().toISOString(),
      },
      ...variables.filter((v) => v.name !== normalized),
    ];
    try {
      await persistRepoPatch({ settings: { variables: nextList } });
      setVariables(nextList);
      setVarName("");
      setVarValue("");
      setStatusMsg(`Saved repository variable "${normalized}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save repository variable");
    }
  };

  const handleDeleteVariable = async (id: string) => {
    setError(null);
    setStatusMsg(null);
    const nextList = variables.filter((item) => item.id !== id);
    try {
      await persistRepoPatch({ settings: { variables: nextList } });
      setVariables(nextList);
      setStatusMsg("Deleted repository variable.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete repository variable");
    }
  };

  if (!session.authenticated) {
    const returnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : `/${repoId || "settings"}`;
    return (
      <EmptyState
        title="Sign in to manage repository settings"
        description="Sign in via stravin-auth to configure repository settings, branch protection, webhooks, deploy keys, and secrets."
        action={
          <div className="flex flex-wrap items-center justify-center gap-2">
            <Button variant="primary" onClick={() => openAuthModal("signup", { returnTo })}>
              Sign up
            </Button>
            <Button variant="ghost" onClick={() => openAuthModal("signin", { returnTo })}>
              Sign in
            </Button>
          </div>
        }
      />
    );
  }

  const activeNavMeta =
    ALL_NAV_ITEMS.find((item) => item.id === section) ?? ALL_NAV_ITEMS[0];

  const sidebarNav = (
    <nav aria-label="Repository settings navigation" className="space-y-1">
      {NAV_GROUPS.map((group, groupIndex) => (
        <div
          key={group.id}
          className={groupIndex > 0 ? "border-t border-border-subtle pt-3 mt-3" : ""}
        >
          {group.label && (
            <p className="px-3 pb-1.5 text-xs font-semibold text-text-muted">
              {group.label}
            </p>
          )}
          <ul className="space-y-0.5">
            {group.items.map((item) => {
              const active = section === item.id;
              return (
                <li key={item.id}>
                  <button
                    type="button"
                    onClick={() => {
                      setSection(item.id);
                      setDrawerOpen(false);
                      setError(null);
                      setStatusMsg(null);
                    }}
                    aria-current={active ? "page" : undefined}
                    className={`flex w-full cursor-pointer items-center gap-2.5 rounded-md px-3 py-1.5 text-left text-sm transition-colors ${
                      active
                        ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                        : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    <span className={active ? "text-text-primary" : "text-text-muted"}>
                      {item.icon}
                    </span>
                    <span className="truncate">{item.label}</span>
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      ))}
    </nav>
  );

  const deleteTarget = repoId || savedRepoName;

  return (
    <div className="w-full space-y-4">
      <div className="flex items-center justify-between lg:hidden">
        <Button size="sm" variant="ghost" onClick={() => setDrawerOpen(true)}>
          Section: {activeNavMeta?.label} ▾
        </Button>
        {repoId && <Badge variant="neutral">{repoId}</Badge>}
      </div>

      <ResponsiveDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        title="Repository Settings"
      >
        {sidebarNav}
      </ResponsiveDrawer>

      <div className="flex flex-col gap-6 lg:flex-row lg:items-start">
        <aside className="hidden w-60 shrink-0 lg:block">
          <div className="sticky top-4">{sidebarNav}</div>
        </aside>

        <div className="min-w-0 flex-1 space-y-6">
          <header className="border-b border-border-subtle pb-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h1 className="font-display text-xl font-semibold text-text-primary">
                {activeNavMeta?.label}
              </h1>
              <div className="flex items-center gap-2">
                {archived && <Badge variant="warning">Archived</Badge>}
                <Badge variant="neutral">{savedVisibility}</Badge>
              </div>
            </div>
            <p className="mt-1 text-xs text-text-muted">{activeNavMeta?.description}</p>
          </header>

          {error && (
            <p
              role="alert"
              className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3 py-2 text-xs text-danger-fg"
            >
              {error}
            </p>
          )}
          {statusMsg && (
            <p
              role="status"
              className="rounded-md border border-strata-teal/40 bg-strata-teal/15 px-3 py-2 text-xs text-link"
            >
              {statusMsg}
            </p>
          )}

          {section === "general" && (
            <div className="space-y-8">
              {/* Repository Name & Template */}
              <section className="space-y-4 border-b border-border-subtle pb-6">
                <form onSubmit={handleRenameRepo} className="space-y-2">
                  <label
                    htmlFor="repo-name-input"
                    className="block text-sm font-medium text-text-primary"
                  >
                    Repository name
                  </label>
                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      id="repo-name-input"
                      value={repoName}
                      onChange={(e) => setRepoName(e.target.value)}
                      className="w-full max-w-sm rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                    <Button
                      type="submit"
                      size="sm"
                      variant="primary"
                      disabled={!isRenameDirty}
                    >
                      Rename
                    </Button>
                  </div>
                </form>

                <form onSubmit={handleSaveTemplate} className="space-y-2 pt-2">
                  <label className="flex cursor-pointer items-start gap-2.5">
                    <input
                      id="repo-template-checkbox"
                      type="checkbox"
                      checked={isTemplate}
                      onChange={(e) => setIsTemplate(e.target.checked)}
                      className="mt-0.5 accent-strata-teal"
                    />
                    <div>
                      <span className="text-sm font-medium text-text-primary">
                        Template repository
                      </span>
                      <p className="text-xs text-text-muted">
                        Template repositories let users generate new repositories with the same directory structure and files.
                      </p>
                    </div>
                  </label>
                  <div>
                    <Button
                      type="submit"
                      size="sm"
                      variant="primary"
                      disabled={!isTemplateDirty}
                    >
                      Save template setting
                    </Button>
                  </div>
                </form>
              </section>

              {/* Default Branch */}
              <section className="space-y-3 border-b border-border-subtle pb-6">
                <div>
                  <h2 className="font-display text-lg font-medium text-text-primary">
                    Default branch
                  </h2>
                  <p className="mt-1 text-xs text-text-muted">
                    The default branch is considered the base branch in your repository, against which all pull requests and code commits are automatically made, unless you specify a different branch.
                  </p>
                </div>
                <form onSubmit={handleSaveDefaultBranch} className="flex flex-wrap items-center gap-2">
                  <label htmlFor="repo-default-branch" className="sr-only">
                    Default branch
                  </label>
                  {availableBranches.length > 1 ? (
                    <SelectMenu
                      id="repo-default-branch"
                      value={defaultBranch}
                      options={availableBranches.map((branch) => ({
                        value: branch,
                        label: branch,
                      }))}
                      onChange={setDefaultBranch}
                      ariaLabel="Default branch"
                      fullWidth
                      className="max-w-xs font-mono"
                    />
                  ) : (
                    <input
                      id="repo-default-branch"
                      value={defaultBranch}
                      onChange={(e) => setDefaultBranch(e.target.value)}
                      className="w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  )}
                  <Button
                    type="submit"
                    size="sm"
                    variant="primary"
                    disabled={!isDefaultBranchDirty}
                  >
                    Save default branch
                  </Button>
                </form>
              </section>

              {/* Description & Visibility */}
              <section className="space-y-3 border-b border-border-subtle pb-6">
                <div>
                  <h2 className="font-display text-lg font-medium text-text-primary">
                    Description and visibility
                  </h2>
                  <p className="mt-1 text-xs text-text-muted">
                    Update repository summary metadata and control who can view this repository.
                  </p>
                </div>
                <form
                  onSubmit={(e) => {
                    void handleSaveDetails(e);
                  }}
                  className="space-y-3"
                >
                  <div>
                    <label
                      htmlFor="repo-description"
                      className="block text-xs font-medium text-text-muted"
                    >
                      Description
                    </label>
                    <textarea
                      id="repo-description"
                      rows={2}
                      value={description}
                      onChange={(e) => setDescription(e.target.value)}
                      placeholder="Short description of this repository"
                      className="mt-1 w-full max-w-xl rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <div>
                    <label
                      htmlFor="repo-visibility"
                      className="block text-xs font-medium text-text-muted"
                    >
                      Visibility
                    </label>
                    <SelectMenu
                      id="repo-visibility"
                      value={visibility}
                      options={REPO_VISIBILITY_OPTIONS}
                      onChange={setVisibility}
                      ariaLabel="Visibility"
                      fullWidth
                      className="mt-1 max-w-xs"
                    />
                  </div>
                  <div>
                    <Button
                      type="submit"
                      size="sm"
                      variant="primary"
                      disabled={!isDetailsDirty || savingDetails}
                    >
                      {savingDetails ? "Saving…" : "Save details"}
                    </Button>
                  </div>
                </form>
              </section>

              {/* Releases */}
              <section className="space-y-3 border-b border-border-subtle pb-6">
                <h2 className="font-display text-lg font-medium text-text-primary">
                  Releases
                </h2>
                <form onSubmit={handleSaveReleases} className="space-y-3">
                  <label className="flex cursor-pointer items-start gap-2.5">
                    <input
                      id="repo-release-immutability"
                      type="checkbox"
                      checked={releaseImmutability}
                      onChange={(e) => setReleaseImmutability(e.target.checked)}
                      className="mt-0.5 accent-strata-teal"
                    />
                    <div>
                      <span className="text-sm font-medium text-text-primary">
                        Enable release immutability
                      </span>
                      <p className="text-xs text-text-muted">
                        Disallow assets and tags from being modified once a release is published.
                      </p>
                    </div>
                  </label>
                  <div>
                    <Button
                      type="submit"
                      size="sm"
                      variant="primary"
                      disabled={!isReleaseDirty}
                    >
                      Save release settings
                    </Button>
                  </div>
                </form>
              </section>

              {/* Features */}
              <section className="space-y-3 border-b border-border-subtle pb-6">
                <h2 className="font-display text-lg font-medium text-text-primary">
                  Features
                </h2>
                <form onSubmit={handleSaveFeatures} className="space-y-3">
                  <div className="divide-y divide-border-subtle rounded-lg border border-border-subtle bg-surface">
                    <label className="flex cursor-pointer items-start gap-3 p-3.5">
                      <input
                        type="checkbox"
                        aria-label="Enable Issues"
                        checked={features.issues}
                        onChange={(e) =>
                          setFeatures((prev) => ({ ...prev, issues: e.target.checked }))
                        }
                        className="mt-0.5 accent-strata-teal"
                      />
                      <div>
                        <span className="text-sm font-medium text-text-primary">Issues</span>
                        <p className="text-xs text-text-muted">
                          Integrate lightweight task tracking with issue labels and milestones.
                        </p>
                      </div>
                    </label>
                    <label className="flex cursor-pointer items-start gap-3 p-3.5">
                      <input
                        type="checkbox"
                        aria-label="Enable Pull Requests"
                        checked={features.pullRequests}
                        onChange={(e) =>
                          setFeatures((prev) => ({
                            ...prev,
                            pullRequests: e.target.checked,
                          }))
                        }
                        className="mt-0.5 accent-strata-teal"
                      />
                      <div>
                        <span className="text-sm font-medium text-text-primary">
                          Pull Requests
                        </span>
                        <p className="text-xs text-text-muted">
                          Code review, stacked diffs, and inline review threads in Stravin Review.
                        </p>
                      </div>
                    </label>
                    <label className="flex cursor-pointer items-start gap-3 p-3.5">
                      <input
                        type="checkbox"
                        aria-label="Enable Actions"
                        checked={features.actions}
                        onChange={(e) =>
                          setFeatures((prev) => ({ ...prev, actions: e.target.checked }))
                        }
                        className="mt-0.5 accent-strata-teal"
                      />
                      <div>
                        <span className="text-sm font-medium text-text-primary">Actions</span>
                        <p className="text-xs text-text-muted">
                          Run CI/CD workflows and publish artifacts with Stravin Run.
                        </p>
                      </div>
                    </label>
                    <label className="flex cursor-pointer items-start gap-3 p-3.5">
                      <input
                        type="checkbox"
                        aria-label="Enable Merge Queue feature"
                        checked={features.mergeQueue}
                        onChange={(e) =>
                          setFeatures((prev) => ({
                            ...prev,
                            mergeQueue: e.target.checked,
                          }))
                        }
                        className="mt-0.5 accent-strata-teal"
                      />
                      <div>
                        <span className="text-sm font-medium text-text-primary">
                          Merge Queue
                        </span>
                        <p className="text-xs text-text-muted">
                          Speculative batch landing and atomic stack merges via Stravin Gate.
                        </p>
                      </div>
                    </label>
                  </div>
                  <div>
                    <Button
                      type="submit"
                      size="sm"
                      variant="primary"
                      disabled={!isFeaturesDirty}
                    >
                      Save features
                    </Button>
                  </div>
                </form>
              </section>

              {/* Danger Zone */}
              <section className="space-y-3">
                <h2 className="font-display text-lg font-medium text-danger-fg">
                  Danger Zone
                </h2>
                <div className="divide-y divide-border-subtle rounded-lg border border-danger-fg/40 bg-surface">
                  <div className="flex flex-wrap items-center justify-between gap-3 p-4">
                    <div>
                      <p className="text-sm font-medium text-text-primary">
                        {archived ? "Unarchive this repository" : "Archive this repository"}
                      </p>
                      <p className="text-xs text-text-muted">
                        Mark this repository as archived and read-only.
                      </p>
                    </div>
                    <Button size="sm" variant="danger" onClick={handleToggleArchive}>
                      {archived ? "Unarchive repository" : "Archive repository"}
                    </Button>
                  </div>

                  <form
                    onSubmit={handleDeleteRepo}
                    className="space-y-3 p-4"
                  >
                    <div>
                      <p className="text-sm font-medium text-text-primary">
                        Delete this repository
                      </p>
                      <p className="text-xs text-text-muted">
                        Once you delete a repository, there is no going back. Type{" "}
                        <code className="font-mono text-text-primary">{deleteTarget}</code>{" "}
                        to confirm.
                      </p>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        aria-label="Confirm repository deletion"
                        value={deleteConfirmText}
                        onChange={(e) => setDeleteConfirmText(e.target.value)}
                        placeholder={deleteTarget}
                        className="w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-danger-fg"
                      />
                      <Button
                        type="submit"
                        size="sm"
                        variant="danger"
                        disabled={
                          deletingRepo || deleteConfirmText.trim() !== deleteTarget
                        }
                      >
                        {deletingRepo ? "Deleting…" : "Delete this repository"}
                      </Button>
                    </div>
                  </form>
                </div>
              </section>
            </div>
          )}

          {section === "collaborators" && (
            <div className="space-y-4">
              <Panel
                title="Add collaborator or team"
                description="Grant direct repository permissions to a user or organization team."
              >
                <form onSubmit={handleAddCollaborator} className="flex flex-wrap items-end gap-3">
                  <div>
                    <label htmlFor="collab-kind" className="block text-xs font-medium text-text-muted">
                      Type
                    </label>
                    <SelectMenu
                      id="collab-kind"
                      value={newCollabKind}
                      options={COLLAB_KIND_OPTIONS}
                      onChange={setNewCollabKind}
                      ariaLabel="Type"
                      className="mt-1"
                    />
                  </div>
                  <div className="min-w-[12rem] flex-1">
                    <label htmlFor="collab-handle" className="block text-xs font-medium text-text-muted">
                      Username or team slug
                    </label>
                    <input
                      id="collab-handle"
                      value={newCollabHandle}
                      onChange={(e) => setNewCollabHandle(e.target.value)}
                      placeholder={newCollabKind === "team" ? "platform-eng" : "octocat"}
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <div>
                    <label htmlFor="collab-role" className="block text-xs font-medium text-text-muted">
                      Role
                    </label>
                    <SelectMenu
                      id="collab-role"
                      value={newCollabRole}
                      options={COLLAB_ROLE_OPTIONS}
                      onChange={setNewCollabRole}
                      ariaLabel="Role"
                      className="mt-1"
                    />
                  </div>
                  <Button
                    type="submit"
                    size="sm"
                    variant="primary"
                    disabled={newCollabHandle.trim().length === 0}
                  >
                    Add access
                  </Button>
                </form>
              </Panel>

              <Panel
                title="Direct access"
                actions={<Badge variant="neutral">{collaborators.length + orgMembers.length + orgTeams.length}</Badge>}
              >
                {collaborators.length === 0 && orgMembers.length === 0 && orgTeams.length === 0 ? (
                  <EmptyState
                    title="No collaborators added"
                    description="Add individual collaborators or teams above to grant repository access."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {collaborators.map((entry) => (
                      <li key={entry.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div className="flex items-center gap-2">
                          <span className="text-sm font-medium text-text-primary">{entry.handle}</span>
                          <Badge variant="neutral">{entry.kind}</Badge>
                          <Badge variant="core">{entry.role}</Badge>
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => void handleRemoveCollaborator(entry.id)}
                        >
                          Remove
                        </Button>
                      </li>
                    ))}
                    {orgTeams.map((team) => (
                      <li key={`team-${team.slug}`} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div className="flex items-center gap-2">
                          <span className="text-sm font-medium text-text-primary">{team.name}</span>
                          <Badge variant="neutral">team</Badge>
                        </div>
                        <Badge variant="gate">org team</Badge>
                      </li>
                    ))}
                    {orgMembers.map((member) => (
                      <li key={`member-${member.username}`} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div className="flex items-center gap-2">
                          <span className="text-sm font-medium text-text-primary">{member.username}</span>
                          <Badge variant="neutral">{member.role}</Badge>
                        </div>
                        <Badge variant="core">org member</Badge>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {section === "rulesets" && (
            <div className="space-y-4">
              <Panel
                title="Create repository ruleset"
                description="Target branches or tags with reusable enforcement policies."
              >
                <form onSubmit={handleSaveRuleset} className="space-y-3 text-xs">
                  <div className="grid gap-3 sm:grid-cols-3">
                    <div>
                      <label htmlFor="ruleset-name" className="block font-medium text-text-muted">
                        Ruleset name
                      </label>
                      <input
                        id="ruleset-name"
                        value={rulesetName}
                        onChange={(e) => setRulesetName(e.target.value)}
                        placeholder="Protect release branches"
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                      />
                    </div>
                    <div>
                      <label htmlFor="ruleset-pattern" className="block font-medium text-text-muted">
                        Target ref pattern
                      </label>
                      <input
                        id="ruleset-pattern"
                        value={rulesetPattern}
                        onChange={(e) => setRulesetPattern(e.target.value)}
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                      />
                    </div>
                    <div>
                      <label htmlFor="ruleset-enforcement" className="block font-medium text-text-muted">
                        Enforcement status
                      </label>
                      <SelectMenu
                        id="ruleset-enforcement"
                        value={rulesetEnforcement}
                        options={RULESET_ENFORCEMENT_OPTIONS}
                        onChange={setRulesetEnforcement}
                        ariaLabel="Enforcement status"
                        fullWidth
                        className="mt-1"
                      />
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-4 pt-1">
                    <label className="flex cursor-pointer items-center gap-2 text-text-primary">
                      <input
                        type="checkbox"
                        checked={rulesetBlockForcePush}
                        onChange={(e) => setRulesetBlockForcePush(e.target.checked)}
                        className="accent-strata-teal"
                      />
                      Block force pushes
                    </label>
                    <label className="flex cursor-pointer items-center gap-2 text-text-primary">
                      <input
                        type="checkbox"
                        checked={rulesetRequirePR}
                        onChange={(e) => setRulesetRequirePR(e.target.checked)}
                        className="accent-strata-teal"
                      />
                      Require a pull request before merging
                    </label>
                  </div>
                  <Button type="submit" size="sm" variant="primary" disabled={!isRulesetDirty}>
                    Save ruleset
                  </Button>
                </form>
              </Panel>

              <Panel title="Configured rulesets" actions={<Badge variant="neutral">{rulesets.length}</Badge>}>
                {rulesets.length === 0 ? (
                  <EmptyState
                    title="No custom rulesets yet"
                    description="Create a ruleset above or configure branch protection rules under Branches."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {rulesets.map((rs) => (
                      <li key={rs.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div>
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{rs.name}</span>
                            <Badge variant={rs.enforcement === "active" ? "success" : "neutral"}>
                              {rs.enforcement}
                            </Badge>
                          </div>
                          <p className="font-mono text-xs text-text-muted">{rs.targetPattern}</p>
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => void handleDeleteRuleset(rs.id)}
                        >
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {section === "branches" && (
            <form onSubmit={handleSaveBranchPolicy} className="space-y-4">
              <Panel
                title={`Branch Protection Rule · ${branchPolicy.branchPattern}`}
                description="Protected refs are enforced synchronously at Stravin Core via Tier 1 wazero pre-receive hooks."
                actions={<Badge variant="success">Active · Tier 1 Wasm Hook</Badge>}
              >
                <div className="space-y-4 text-xs">
                  <div className="grid gap-3 sm:grid-cols-2">
                    <div>
                      <label htmlFor="branch-pattern" className="block font-medium text-text-muted">
                        Branch pattern
                      </label>
                      <input
                        id="branch-pattern"
                        required
                        value={branchPolicy.branchPattern}
                        onChange={(e) =>
                          setBranchPolicy((prev) => ({ ...prev, branchPattern: e.target.value }))
                        }
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-glacier-mint outline-none focus:border-glacier-mint"
                      />
                    </div>
                    <div>
                      <label htmlFor="required-approvals" className="block font-medium text-text-muted">
                        Minimum approvals
                      </label>
                      <input
                        id="required-approvals"
                        type="number"
                        min={0}
                        max={20}
                        value={branchPolicy.requiredApprovals}
                        onChange={(e) =>
                          setBranchPolicy((prev) => ({
                            ...prev,
                            requiredApprovals: Number(e.target.value) || 0,
                          }))
                        }
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                      />
                    </div>
                  </div>

                  <div className="space-y-2 border-t border-border-subtle pt-3">
                    <label className="flex cursor-pointer items-center justify-between gap-3">
                      <div>
                        <span className="font-medium text-text-primary">Require signed commits</span>
                        <p className="text-[11px] text-text-muted">
                          Require verified GPG or SSH signatures registered in stravin-auth.
                        </p>
                      </div>
                      <input
                        type="checkbox"
                        aria-label="Require signed commits"
                        checked={branchPolicy.requireSignedCommits}
                        onChange={(e) =>
                          setBranchPolicy((prev) => ({
                            ...prev,
                            requireSignedCommits: e.target.checked,
                          }))
                        }
                        className="accent-strata-teal"
                      />
                    </label>

                    <label className="flex cursor-pointer items-center justify-between gap-3">
                      <div>
                        <span className="font-medium text-text-primary">Require linear history</span>
                        <p className="text-[11px] text-text-muted">
                          Block merge commits and enforce fast-forward or squash landings.
                        </p>
                      </div>
                      <input
                        type="checkbox"
                        aria-label="Require linear history"
                        checked={branchPolicy.requireLinearHistory}
                        onChange={(e) =>
                          setBranchPolicy((prev) => ({
                            ...prev,
                            requireLinearHistory: e.target.checked,
                          }))
                        }
                        className="accent-strata-teal"
                      />
                    </label>
                  </div>

                  <div className="space-y-2 border-t border-border-subtle pt-3">
                    <p className="font-medium text-text-primary">
                      Required status checks (app_id-bound)
                    </p>
                    <div className="flex flex-wrap gap-1.5">
                      {branchPolicy.requiredChecks.map((chk) => (
                        <span
                          key={`${chk.app_id}:${chk.check_name}`}
                          className="inline-flex items-center gap-1.5 rounded-full border border-border-subtle bg-canvas px-2.5 py-1 font-mono text-[11px] text-text-primary"
                        >
                          <span>{chk.check_name}</span>
                          <span className="text-text-muted">({chk.app_id})</span>
                          <button
                            type="button"
                            aria-label={`Remove ${chk.check_name}`}
                            onClick={() => handleRemoveRequiredCheck(chk.app_id, chk.check_name)}
                            className="cursor-pointer text-text-muted hover:text-accent-fg"
                          >
                            ×
                          </button>
                        </span>
                      ))}
                    </div>
                    <div className="flex flex-wrap items-end gap-2">
                      <div>
                        <label htmlFor="check-app-id" className="block text-[11px] text-text-muted">
                          App ID
                        </label>
                        <input
                          id="check-app-id"
                          value={newCheckAppId}
                          onChange={(e) => setNewCheckAppId(e.target.value)}
                          placeholder="stravin-run"
                          className="mt-1 w-36 rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
                        />
                      </div>
                      <div className="min-w-[10rem] flex-1">
                        <label htmlFor="check-name" className="block text-[11px] text-text-muted">
                          Check name
                        </label>
                        <input
                          id="check-name"
                          value={newCheckName}
                          onChange={(e) => setNewCheckName(e.target.value)}
                          placeholder="integration-floci"
                          className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
                        />
                      </div>
                      <Button size="sm" variant="ghost" onClick={handleAddRequiredCheck}>
                        + Add check
                      </Button>
                    </div>
                  </div>
                </div>
              </Panel>

              <Panel
                title="Stravin Gate — Merge Queue"
                description="Serialize merges with speculative batch validation and tree_oid verdict reuse."
                actions={<Badge variant="gate">Temporal Serialized Queue</Badge>}
              >
                <div className="space-y-3 text-xs">
                  <label className="flex cursor-pointer items-center justify-between gap-3">
                    <div>
                      <span className="font-medium text-text-primary">Enable Merge Queue</span>
                      <p className="text-[11px] text-text-muted">
                        Test queued PRs together on refs/stravin/gate/* and merge passing prefixes atomically.
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      aria-label="Enable Merge Queue"
                      checked={branchPolicy.mergeQueueEnabled}
                      onChange={(e) =>
                        setBranchPolicy((prev) => ({
                          ...prev,
                          mergeQueueEnabled: e.target.checked,
                        }))
                      }
                      className="accent-strata-teal"
                    />
                  </label>

                  <label className="flex cursor-pointer items-center justify-between gap-3">
                    <div>
                      <span className="font-medium text-text-primary">Reuse passing tree_oid verdicts</span>
                      <p className="text-[11px] text-text-muted">
                        Skip redundant CI jobs when the speculative merge tree matches a verified verdict.
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      aria-label="Reuse passing tree_oid verdicts"
                      checked={branchPolicy.allowTreeOidReuse}
                      onChange={(e) =>
                        setBranchPolicy((prev) => ({
                          ...prev,
                          allowTreeOidReuse: e.target.checked,
                        }))
                      }
                      className="accent-strata-teal"
                    />
                  </label>

                  <div className="grid gap-3 pt-1 sm:grid-cols-2">
                    <div>
                      <label htmlFor="max-batch-size" className="block font-medium text-text-muted">
                        Max batch size
                      </label>
                      <input
                        id="max-batch-size"
                        type="number"
                        min={1}
                        max={20}
                        value={branchPolicy.maxBatchSize}
                        onChange={(e) =>
                          setBranchPolicy((prev) => ({
                            ...prev,
                            maxBatchSize: Number(e.target.value) || 1,
                          }))
                        }
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary"
                      />
                    </div>
                    <div>
                      <label htmlFor="default-stack-mode" className="block font-medium text-text-muted">
                        Default stack merge mode
                      </label>
                      <SelectMenu
                        id="default-stack-mode"
                        value={branchPolicy.stackMergeMode}
                        options={STACK_MERGE_MODE_OPTIONS}
                        onChange={(nextValue) =>
                          setBranchPolicy((prev) => ({
                            ...prev,
                            stackMergeMode: nextValue,
                          }))
                        }
                        ariaLabel="Default stack merge mode"
                        fullWidth
                        className="mt-1 font-mono"
                      />
                    </div>
                  </div>
                </div>
              </Panel>

              <div className="flex justify-end">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={!isBranchPolicyDirty || savingBranchPolicy}
                >
                  {savingBranchPolicy ? "Saving…" : "Save branch protection"}
                </Button>
              </div>
            </form>
          )}

          {section === "tags" && (
            <div className="space-y-4">
              <Panel
                title="Add tag protection rule"
                description="Prevent non-maintainers from creating, updating, or deleting matching tags."
              >
                <form onSubmit={handleSaveTagRule} className="space-y-3">
                  <div>
                    <label htmlFor="tag-pattern" className="block text-xs font-medium text-text-muted">
                      Tag name pattern
                    </label>
                    <input
                      id="tag-pattern"
                      value={newTagPattern}
                      onChange={(e) => setNewTagPattern(e.target.value)}
                      placeholder="v*"
                      className="mt-1 w-full max-w-sm rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <label className="flex cursor-pointer items-center gap-2 text-xs text-text-primary">
                    <input
                      type="checkbox"
                      checked={newTagDisallowDelete}
                      onChange={(e) => setNewTagDisallowDelete(e.target.checked)}
                      className="accent-strata-teal"
                    />
                    Disallow tag deletion and force-updates
                  </label>
                  <Button type="submit" size="sm" variant="primary" disabled={!isTagRuleDirty}>
                    Save tag rule
                  </Button>
                </form>
              </Panel>

              {tagRules.length > 0 && (
                <Panel title="Tag protection rules" actions={<Badge variant="neutral">{tagRules.length}</Badge>}>
                  <ul className="divide-y divide-border-subtle">
                    {tagRules.map((rule) => (
                      <li key={rule.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div className="flex items-center gap-2">
                          <code className="font-mono text-xs text-text-primary">{rule.pattern}</code>
                          {rule.disallowDeletion && <Badge variant="success">Protected</Badge>}
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => void handleDeleteTagRule(rule.id)}
                        >
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                </Panel>
              )}

              <Panel title="Repository tags" actions={<Badge variant="neutral">{repoTags.length}</Badge>}>
                {repoTags.length === 0 ? (
                  <EmptyState
                    title="No tags found"
                    description="Push a Git tag to this repository to manage it here."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {repoTags.map((tag) => (
                      <li key={tag} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <code className="font-mono text-xs text-text-primary">{tag}</code>
                        <Button size="sm" variant="danger" onClick={() => handleDeleteTag(tag)}>
                          Delete tag
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {section === "actions" && (
            <form onSubmit={handleSaveActions} className="space-y-4">
              <Panel
                title="Actions permissions"
                description="Control which Stravin Run workflows and actions may execute in this repository."
              >
                <div className="space-y-3 text-xs">
                  <fieldset className="space-y-2">
                    <legend className="font-medium text-text-primary">Execution policy</legend>
                    {(
                      [
                        { id: "all", label: "Allow all actions and reusable workflows" },
                        { id: "local_only", label: "Allow local actions only" },
                        { id: "disabled", label: "Disable Actions" },
                      ] as const
                    ).map((opt) => (
                      <label key={opt.id} className="flex cursor-pointer items-center gap-2 text-text-primary">
                        <input
                          type="radio"
                          name="actions-policy"
                          value={opt.id}
                          checked={actionsConfig.policy === opt.id}
                          onChange={() =>
                            setActionsConfig((prev) => ({ ...prev, policy: opt.id }))
                          }
                          className="accent-strata-teal"
                        />
                        {opt.label}
                      </label>
                    ))}
                  </fieldset>

                  <div className="grid gap-3 border-t border-border-subtle pt-3 sm:grid-cols-2">
                    <div>
                      <label htmlFor="workflow-permissions" className="block font-medium text-text-muted">
                        Default STRAVIN_TOKEN permissions
                      </label>
                      <SelectMenu
                        id="workflow-permissions"
                        value={actionsConfig.workflowPermissions}
                        options={WORKFLOW_PERMISSION_OPTIONS}
                        onChange={(nextValue) =>
                          setActionsConfig((prev) => ({
                            ...prev,
                            workflowPermissions: nextValue,
                          }))
                        }
                        ariaLabel="Default STRAVIN_TOKEN permissions"
                        fullWidth
                        className="mt-1"
                      />
                    </div>
                    <div>
                      <label htmlFor="artifact-retention" className="block font-medium text-text-muted">
                        Artifact and log retention (days)
                      </label>
                      <input
                        id="artifact-retention"
                        type="number"
                        min={1}
                        max={400}
                        value={actionsConfig.retentionDays}
                        onChange={(e) =>
                          setActionsConfig((prev) => ({
                            ...prev,
                            retentionDays: Number(e.target.value) || 1,
                          }))
                        }
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary"
                      />
                    </div>
                  </div>
                </div>
              </Panel>
              <div className="flex justify-end">
                <Button type="submit" size="sm" variant="primary" disabled={!isActionsDirty}>
                  Save Actions settings
                </Button>
              </div>
            </form>
          )}

          {section === "webhooks" && (
            <WebhooksSettingsPanel
              client={client}
              repoId={repoId}
              onError={setError}
              onStatus={setStatusMsg}
            />
          )}

          {section === "environments" && (
            <div className="space-y-4">
              <Panel
                title="New deployment environment"
                description="Define deployment protection rules, wait timers, and required reviewers."
              >
                <form onSubmit={handleSaveEnvironment} className="space-y-3 text-xs">
                  <div className="grid gap-3 sm:grid-cols-3">
                    <div>
                      <label htmlFor="env-name" className="block font-medium text-text-muted">
                        Environment name
                      </label>
                      <input
                        id="env-name"
                        value={newEnvName}
                        onChange={(e) => setNewEnvName(e.target.value)}
                        placeholder="production"
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                      />
                    </div>
                    <div>
                      <label htmlFor="env-wait" className="block font-medium text-text-muted">
                        Wait timer (minutes)
                      </label>
                      <input
                        id="env-wait"
                        type="number"
                        min={0}
                        max={43200}
                        value={newEnvWaitMinutes}
                        onChange={(e) => setNewEnvWaitMinutes(Number(e.target.value) || 0)}
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary"
                      />
                    </div>
                    <div>
                      <label htmlFor="env-reviewers" className="block font-medium text-text-muted">
                        Required reviewers
                      </label>
                      <input
                        id="env-reviewers"
                        value={newEnvReviewers}
                        onChange={(e) => setNewEnvReviewers(e.target.value)}
                        placeholder="alice, platform-eng"
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-xs text-text-primary"
                      />
                    </div>
                  </div>
                  <Button type="submit" size="sm" variant="primary" disabled={!isEnvDirty}>
                    Save environment
                  </Button>
                </form>
              </Panel>

              <Panel title="Environments" actions={<Badge variant="neutral">{environments.length}</Badge>}>
                {environments.length === 0 ? (
                  <EmptyState
                    title="No deployment environments"
                    description="Create an environment such as staging or production to guard workflow deployments."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {environments.map((env) => (
                      <li key={env.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div>
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{env.name}</span>
                            {env.waitTimerMinutes > 0 && (
                              <Badge variant="neutral">{env.waitTimerMinutes}m wait</Badge>
                            )}
                          </div>
                          {env.requiredReviewers && (
                            <p className="text-xs text-text-muted">
                              Reviewers: {env.requiredReviewers}
                            </p>
                          )}
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => void handleDeleteEnvironment(env.id)}
                        >
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {section === "deploy-keys" && (
            <div className="space-y-4">
              <Panel
                title="Add deploy key"
                description="Grant an SSH public key access to this repository only."
              >
                <form onSubmit={handleAddDeployKey} className="space-y-3">
                  <div>
                    <label htmlFor="deploy-key-title" className="block text-xs font-medium text-text-muted">
                      Title
                    </label>
                    <input
                      id="deploy-key-title"
                      value={deployKeyTitle}
                      onChange={(e) => setDeployKeyTitle(e.target.value)}
                      placeholder="Production Deploy Runner"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <div>
                    <label htmlFor="deploy-key-material" className="block text-xs font-medium text-text-muted">
                      Key
                    </label>
                    <textarea
                      id="deploy-key-material"
                      rows={3}
                      value={deployKeyMaterial}
                      onChange={(e) => setDeployKeyMaterial(e.target.value)}
                      placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA..."
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <label className="flex cursor-pointer items-center gap-2 text-xs text-text-primary">
                    <input
                      type="checkbox"
                      checked={deployKeyWrite}
                      onChange={(e) => setDeployKeyWrite(e.target.checked)}
                      className="accent-strata-teal"
                    />
                    Allow write access
                  </label>
                  <Button type="submit" size="sm" variant="primary" disabled={!isDeployKeyDirty}>
                    Add deploy key
                  </Button>
                </form>
              </Panel>

              <Panel title="Deploy keys" actions={<Badge variant="neutral">{deployKeys.length}</Badge>}>
                {deployKeys.length === 0 ? (
                  <EmptyState
                    title="No deploy keys"
                    description="There are no deploy keys for this repository."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {deployKeys.map((dk) => (
                      <li key={dk.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{dk.title}</span>
                            <Badge variant={dk.readOnly ? "neutral" : "warning"}>
                              {dk.readOnly ? "Read-only" : "Read/Write"}
                            </Badge>
                          </div>
                          <p className="truncate font-mono text-xs text-text-muted">
                            {dk.fingerprint}
                          </p>
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          onClick={() => void handleDeleteDeployKey(dk.id)}
                        >
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {section === "secrets" && (
            <div className="space-y-4">
              <div className="flex items-center gap-2 border-b border-border-subtle pb-2">
                <Button
                  size="sm"
                  variant={secretsTab === "secrets" ? "secondary" : "ghost"}
                  onClick={() => setSecretsTab("secrets")}
                >
                  Secrets ({secrets.length})
                </Button>
                <Button
                  size="sm"
                  variant={secretsTab === "variables" ? "secondary" : "ghost"}
                  onClick={() => setSecretsTab("variables")}
                >
                  Variables ({variables.length})
                </Button>
              </div>

              {secretsTab === "secrets" ? (
                <>
                  <Panel
                    title="New repository secret"
                    description="Secrets are encrypted at rest and masked in workflow logs."
                  >
                    <form onSubmit={handleSaveSecret} className="space-y-3">
                      <div>
                        <label htmlFor="secret-name" className="block text-xs font-medium text-text-muted">
                          Name
                        </label>
                        <input
                          id="secret-name"
                          value={secretName}
                          onChange={(e) => setSecretName(e.target.value)}
                          placeholder="DEPLOY_API_TOKEN"
                          className="mt-1 w-full max-w-sm rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                        />
                      </div>
                      <div>
                        <label htmlFor="secret-value" className="block text-xs font-medium text-text-muted">
                          Secret
                        </label>
                        <textarea
                          id="secret-value"
                          rows={2}
                          value={secretValue}
                          onChange={(e) => setSecretValue(e.target.value)}
                          placeholder="Paste secret value"
                          className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                        />
                      </div>
                      <Button type="submit" size="sm" variant="primary" disabled={!isSecretDirty}>
                        Save secret
                      </Button>
                    </form>
                  </Panel>

                  <Panel title="Repository secrets" actions={<Badge variant="neutral">{secrets.length}</Badge>}>
                    {secrets.length === 0 ? (
                      <EmptyState
                        title="No repository secrets"
                        description="Add encrypted secrets for Stravin Run workflows in this repository."
                      />
                    ) : (
                      <ul className="divide-y divide-border-subtle">
                        {secrets.map((sec) => (
                          <li key={sec.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                            <code className="font-mono text-xs font-medium text-text-primary">
                              {sec.name}
                            </code>
                            <Button
                              size="sm"
                              variant="danger"
                              onClick={() => void handleDeleteSecret(sec.id)}
                            >
                              Delete
                            </Button>
                          </li>
                        ))}
                      </ul>
                    )}
                  </Panel>
                </>
              ) : (
                <>
                  <Panel
                    title="New repository variable"
                    description="Plain-text configuration values exposed to workflows in this repository."
                  >
                    <form onSubmit={handleSaveVariable} className="space-y-3">
                      <div>
                        <label htmlFor="var-name" className="block text-xs font-medium text-text-muted">
                          Name
                        </label>
                        <input
                          id="var-name"
                          value={varName}
                          onChange={(e) => setVarName(e.target.value)}
                          placeholder="AWS_REGION"
                          className="mt-1 w-full max-w-sm rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                        />
                      </div>
                      <div>
                        <label htmlFor="var-value" className="block text-xs font-medium text-text-muted">
                          Value
                        </label>
                        <input
                          id="var-value"
                          value={varValue}
                          onChange={(e) => setVarValue(e.target.value)}
                          placeholder="us-west-2"
                          className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                        />
                      </div>
                      <Button type="submit" size="sm" variant="primary" disabled={!isVarDirty}>
                        Save variable
                      </Button>
                    </form>
                  </Panel>

                  <Panel title="Repository variables" actions={<Badge variant="neutral">{variables.length}</Badge>}>
                    {variables.length === 0 ? (
                      <EmptyState
                        title="No repository variables"
                        description="Add plain-text configuration variables for workflows in this repository."
                      />
                    ) : (
                      <ul className="divide-y divide-border-subtle">
                        {variables.map((v) => (
                          <li key={v.id} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                            <div className="min-w-0">
                              <code className="font-mono text-xs font-medium text-text-primary">
                                {v.name}
                              </code>
                              <p className="truncate font-mono text-xs text-text-muted">{v.value}</p>
                            </div>
                            <Button
                              size="sm"
                              variant="danger"
                              onClick={() => void handleDeleteVariable(v.id)}
                            >
                              Delete
                            </Button>
                          </li>
                        ))}
                      </ul>
                    )}
                  </Panel>
                </>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export default RepoSettingsPage;
