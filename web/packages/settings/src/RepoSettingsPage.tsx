import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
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
  SelectMenu,
  SettingsShellLayout,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type DeployKey,
  type OrgMemberView,
  type OrgTeamView,
  type RepoCollaborator,
  type RepoCollaboratorRole,
  type RepoVisibility,
  type SelectMenuOption,
  type SettingsNavSection,
  type UpdateRepositoryInput,
} from "@stravin/ui";
import { RuleInsightsPage, RulesetsManager } from "@stravin/gate";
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

const COLLAB_ROLE_OPTIONS: readonly SelectMenuOption<RepoCollaboratorRole>[] = [
  { value: "read", label: "Read" },
  { value: "write", label: "Write" },
  { value: "maintainer", label: "Maintainer" },
  { value: "admin", label: "Admin" },
];

function collaboratorHandle(entry: RepoCollaborator): string {
  if (entry.kind === "team") {
    return entry.team_slug || entry.team_id || entry.id;
  }
  return entry.username || entry.principal_id || entry.id;
}

function collaboratorLabel(entry: RepoCollaborator): string {
  if (entry.kind === "team") {
    return entry.team_name || entry.team_slug || entry.team_id || entry.id;
  }
  return entry.username || entry.principal_id || entry.id;
}

const WORKFLOW_PERMISSION_OPTIONS: readonly SelectMenuOption<"read-only" | "read-write">[] = [
  { value: "read-only", label: "Read repository contents permission" },
  { value: "read-write", label: "Read and write permissions" },
];

export type RepoSettingsSection =
  | "general"
  | "collaborators"
  | "rulesets"
  | "rule-insights"
  | "actions"
  | "webhooks"
  | "environments"
  | "deploy-keys"
  | "secrets";

const VALID_REPO_SETTINGS_SECTIONS: ReadonlySet<string> = new Set<RepoSettingsSection>([
  "general",
  "collaborators",
  "rulesets",
  "rule-insights",
  "actions",
  "webhooks",
  "environments",
  "deploy-keys",
  "secrets",
]);

export function resolveRepoSettingsSection(
  rawSection?: string | null,
  pathname?: string,
  search?: string,
): { section: RepoSettingsSection; redirectedFrom?: "branches" | "tags" } {
  let candidate = rawSection?.trim().toLowerCase() ?? "";
  if (!candidate && search) {
    const params = new URLSearchParams(search);
    candidate = params.get("section")?.trim().toLowerCase() ?? "";
  }
  if (!candidate && pathname) {
    const match = pathname.match(/\/settings\/([^/?#]+)\/?$/i);
    if (match?.[1]) {
      candidate = decodeURIComponent(match[1]).trim().toLowerCase();
    }
  }
  if (candidate === "branches" || candidate === "tags") {
    return { section: "rulesets", redirectedFrom: candidate };
  }
  if (VALID_REPO_SETTINGS_SECTIONS.has(candidate)) {
    return { section: candidate as RepoSettingsSection };
  }
  return { section: "general" };
}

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

function IconInsights() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" aria-hidden="true">
      <path d="M2.5 13.5h11" strokeLinecap="round" />
      <path d="M4.5 11V8M8 11V4.5M11.5 11V6.5" strokeLinecap="round" />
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
    id: "rules",
    label: "Rules",
    items: [
      {
        id: "rulesets",
        label: "Rulesets",
        description: "Unified Branch, Tag, and Push rulesets with org inheritance, presets, and Effective rules.",
        icon: <IconRuleset />,
      },
      {
        id: "rule-insights",
        label: "Rule Insights",
        description: "Audit trail, shadow evaluate logs, and bypass history.",
        icon: <IconInsights />,
      },
    ],
  },
  {
    id: "automation",
    label: "Code, planning, and automation",
    items: [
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

const SETTINGS_SECTIONS: SettingsNavSection[] = NAV_GROUPS.flatMap((g) =>
  g.items.map((item) => ({
    ...item,
    group: g.label,
  })),
);

interface RepoFeaturesState {
  issues: boolean;
  pullRequests: boolean;
  actions: boolean;
  mergeQueue: boolean;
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

export interface RepoSettingsPageProps {
  org?: string;
  repo?: string;
  repoId?: string;
  initialSection?: RepoSettingsSection | "branches" | "tags" | string;
  onNavigate?: (path: string) => void;
}

export function RepoSettingsPage({
  org: orgProp,
  repo: repoProp,
  repoId: repoIdProp,
  initialSection,
  onNavigate,
}: RepoSettingsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  const { org, repo, repoId } = useMemo(
    () => parseRepoCoordinates(orgProp, repoProp, repoIdProp),
    [orgProp, repoProp, repoIdProp],
  );
  useDocumentTitle(formatDocumentTitle(`${org}/${repo}`, "Repository Settings"));

  const initialResolution = useMemo(() => {
    const locPath = typeof window !== "undefined" ? window.location.pathname : "";
    const locSearch = typeof window !== "undefined" ? window.location.search : "";
    return resolveRepoSettingsSection(initialSection, locPath, locSearch);
  }, [initialSection]);

  const [section, setSection] = useState<RepoSettingsSection>(initialResolution.section);
  const [error, setError] = useState<string | null>(null);
  const [overviewError, setOverviewError] = useState<{
    status?: number;
    message: string;
  } | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);
  const overviewRequestIdRef = useRef(0);

  useEffect(() => {
    setSection(initialResolution.section);
  }, [initialResolution.section]);

  // Gracefully normalize legacy /settings/branches and /settings/tags URLs to rulesets
  useEffect(() => {
    if (!initialResolution.redirectedFrom || !org || !repo) return;
    const targetPath = `/${encodePathSegments(org)}/${encodeURIComponent(repo)}/-/settings/rulesets`;
    if (onNavigate) {
      onNavigate(targetPath);
    } else if (typeof window !== "undefined" && typeof window.history?.replaceState === "function") {
      window.history.replaceState(null, "", targetPath);
    }
  }, [initialResolution.redirectedFrom, onNavigate, org, repo]);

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
  const [collaborators, setCollaborators] = useState<RepoCollaborator[]>([]);
  const [newCollabHandle, setNewCollabHandle] = useState("");
  const [newCollabKind, setNewCollabKind] = useState<"user" | "team">("user");
  const [newCollabRole, setNewCollabRole] = useState<RepoCollaboratorRole>("write");

  // Known tags and legacy tag rules flag for RulesetsManager
  const [availableTags, setAvailableTags] = useState<string[]>([]);
  const [hasLegacyTagRules, setHasLegacyTagRules] = useState(false);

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
  const [deployKeys, setDeployKeys] = useState<DeployKey[]>([]);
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
    const requestId = ++overviewRequestIdRef.current;
    setOverviewError(null);
    setError(null);
    try {
      if (typeof client.getRepoOverview === "function") {
        const overview = await client.getRepoOverview(org, repo);
        if (overviewRequestIdRef.current !== requestId) return;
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
          const tags = (overview.refs ?? [])
            .filter((ref) => ref.kind === "tag" || ref.name.startsWith("refs/tags/"))
            .map((ref) => ref.name.replace(/^refs\/tags\//, "").trim())
            .filter((name) => name.length > 0);
          setAvailableTags(Array.from(new Set(tags)));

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
          if (Array.isArray(s.tag_rules)) {
            setHasLegacyTagRules(s.tag_rules.length > 0);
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
          if (Array.isArray(s.variables)) {
            setVariables(s.variables as RepoVariableEntry[]);
          }
        }
      }
      if (repoId && typeof client.listRepoSecrets === "function") {
        const repoSecrets = await client.listRepoSecrets(repoId).catch(() => []);
        if (overviewRequestIdRef.current !== requestId) return;
        setSecrets(
          repoSecrets.map((sec) => ({
            id: sec.id,
            name: sec.name,
            updatedAt: sec.updated_at,
          })),
        );
      }
    } catch (err) {
      if (overviewRequestIdRef.current !== requestId) return;
      const status = err instanceof ApiError ? err.status : undefined;
      const message =
        err instanceof Error && err.message
          ? err.message
          : "Failed to load repository settings.";
      setOverviewError({ status, message });
      setError(message);
    }
  }, [client, org, repo, repoId, session.authenticated]);

  useEffect(() => {
    void loadRepoMetadata();
  }, [loadRepoMetadata]);

  // Load section-specific backend data
  const loadSectionData = useCallback(async () => {
    if (!session.authenticated) return;
    if (section === "collaborators") {
      if (repoId && typeof client.listRepoCollaborators === "function") {
        try {
          const bindings = await client.listRepoCollaborators(repoId);
          setCollaborators(bindings);
        } catch (err) {
          setError(err instanceof Error ? err.message : "Failed to load repository collaborators");
        }
      }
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
    } else if (section === "deploy-keys") {
      if (!repoId || typeof client.listRepoDeployKeys !== "function") return;
      try {
        const keys = await client.listRepoDeployKeys(repoId);
        setDeployKeys(keys);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to load deploy keys");
      }
    }
  }, [client, org, repoId, section, session.authenticated]);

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
  const isActionsDirty =
    actionsConfig.policy !== savedActionsConfig.policy ||
    actionsConfig.workflowPermissions !== savedActionsConfig.workflowPermissions ||
    actionsConfig.retentionDays !== savedActionsConfig.retentionDays;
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
    if (!handle || !repoId) return;
    setError(null);
    setStatusMsg(null);
    try {
      const saved = await client.upsertRepoCollaborator(repoId, {
        kind: newCollabKind,
        handle,
        role: newCollabRole,
      });
      const savedHandle = collaboratorHandle(saved).toLowerCase();
      const existed = collaborators.some(
        (item) =>
          item.id === saved.id ||
          (item.kind === saved.kind && collaboratorHandle(item).toLowerCase() === savedHandle),
      );
      setCollaborators((prev) => {
        const idx = prev.findIndex(
          (item) =>
            item.id === saved.id ||
            (item.kind === saved.kind && collaboratorHandle(item).toLowerCase() === savedHandle),
        );
        if (idx >= 0) {
          const next = [...prev];
          next[idx] = saved;
          return next;
        }
        return [saved, ...prev];
      });
      setNewCollabHandle("");
      setStatusMsg(
        existed
          ? `Updated ${newCollabKind} "${handle}" to ${newCollabRole} access.`
          : `Added ${newCollabKind} "${handle}" with ${newCollabRole} access.`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save collaborator access");
    }
  };

  const handleUpdateCollaboratorRole = async (
    entry: RepoCollaborator,
    nextRole: RepoCollaboratorRole,
  ) => {
    if (!repoId || entry.role === nextRole) return;
    const handle = collaboratorHandle(entry);
    setError(null);
    setStatusMsg(null);
    try {
      const updated = await client.upsertRepoCollaborator(repoId, {
        kind: entry.kind,
        handle,
        role: nextRole,
      });
      setCollaborators((prev) =>
        prev.map((item) =>
          item.id === entry.id ||
          (item.kind === entry.kind &&
            collaboratorHandle(item).toLowerCase() === handle.toLowerCase())
            ? updated
            : item,
        ),
      );
      setStatusMsg(`Updated ${entry.kind} "${handle}" to ${nextRole} access.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update collaborator role");
    }
  };

  const handleRemoveCollaborator = async (entry: RepoCollaborator) => {
    if (!repoId) return;
    const handle = collaboratorHandle(entry);
    setError(null);
    setStatusMsg(null);
    try {
      await client.deleteRepoCollaborator(repoId, entry.kind, handle);
      setCollaborators((prev) =>
        prev.filter(
          (c) =>
            c.id !== entry.id &&
            !(
              c.kind === entry.kind &&
              collaboratorHandle(c).toLowerCase() === handle.toLowerCase()
            ),
        ),
      );
      setStatusMsg("Removed collaborator access.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove collaborator");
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
    if (!isDeployKeyDirty || !repoId) return;
    setError(null);
    setStatusMsg(null);
    try {
      const created = await client.createRepoDeployKey(repoId, {
        title: deployKeyTitle.trim(),
        public_key_material: deployKeyMaterial.trim(),
        read_only: !deployKeyWrite,
      });
      setDeployKeys((prev) => [created, ...prev]);
      setDeployKeyTitle("");
      setDeployKeyMaterial("");
      setDeployKeyWrite(false);
      setStatusMsg(`Added deploy key "${created.title}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to add deploy key");
    }
  };

  const handleDeleteDeployKey = async (id: string) => {
    if (!repoId) return;
    setError(null);
    setStatusMsg(null);
    try {
      await client.deleteRepoDeployKey(repoId, id);
      setDeployKeys((prev) => prev.filter((item) => item.id !== id));
      setStatusMsg("Deleted deploy key.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete deploy key");
    }
  };

  const handleSaveSecret = async (event: FormEvent) => {
    event.preventDefault();
    const rawName = secretName.trim();
    const hasName = rawName.length > 0;
    const hasValue = secretValue.trim().length > 0;
    if (!hasName || !hasValue) {
      setStatusMsg(null);
      setError("Both secret name and secret value are required.");
      return;
    }
    setError(null);
    setStatusMsg(null);
    const normalized = rawName.toUpperCase().replace(/[^A-Z0-9_]/g, "_");
    if (!/^[A-Z_][A-Z0-9_]*$/.test(normalized)) {
      setError(
        "Secret name must start with a letter or underscore and contain only letters, digits, and underscores.",
      );
      return;
    }
    try {
      if (!repoId || typeof client.upsertRepoSecret !== "function") {
        throw new Error("Repository secrets API is unavailable.");
      }
      const saved = await client.upsertRepoSecret(repoId, normalized, secretValue);
      const nextEntry: RepoSecretEntry = {
        id: saved.id,
        name: saved.name,
        updatedAt: saved.updated_at,
      };
      setSecrets((prev) => [nextEntry, ...prev.filter((s) => s.name !== saved.name)]);
      setSecretName("");
      setSecretValue("");
      setStatusMsg(`Saved repository secret "${saved.name}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save repository secret");
    }
  };

  const handleDeleteSecret = async (name: string) => {
    setError(null);
    setStatusMsg(null);
    try {
      if (!repoId || typeof client.deleteRepoSecret !== "function") {
        throw new Error("Repository secrets API is unavailable.");
      }
      await client.deleteRepoSecret(repoId, name);
      setSecrets((prev) => prev.filter((item) => item.name !== name));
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

  const deleteTarget = repoId || savedRepoName;

  return (
    <SettingsShellLayout
      drawerTitle="Repository Settings"
      navLabel="Repository settings navigation"
      sections={SETTINGS_SECTIONS}
      activeSection={section}
      onSelectSection={(id) => {
        setSection(id as RepoSettingsSection);
        if (!overviewError) {
          setError(null);
        }
        setStatusMsg(null);
      }}
      mobileBadge={repoId ? <Badge variant="neutral">{repoId}</Badge> : undefined}
      headerBadges={
        <>
          {archived && <Badge variant="warning">Archived</Badge>}
          <Badge variant="neutral">{savedVisibility}</Badge>
        </>
      }
      error={error}
      statusMessage={statusMsg}
    >

          {overviewError ? (
            <EmptyState
              title={
                overviewError.status === 403
                  ? "Access denied"
                  : overviewError.status === 404
                    ? "Repository not found"
                    : "Unable to load repository settings"
              }
              description={overviewError.message}
              action={
                overviewError.status !== 403 && overviewError.status !== 404 ? (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => void loadRepoMetadata()}
                  >
                    Retry
                  </Button>
                ) : undefined
              }
            />
          ) : (
          <>
          {section === "general" && (
            <div className="space-y-8">
              {/* Repository Name & Template */}
              <section className="space-y-4 border-b border-border-subtle pb-6">
                <form onSubmit={handleRenameRepo} className="max-w-xl space-y-2">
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

                <form onSubmit={handleSaveTemplate} className="max-w-xl space-y-2 pt-2">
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
                <form onSubmit={handleSaveDefaultBranch} className="flex max-w-xl flex-wrap items-center gap-2">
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
                  className="max-w-xl space-y-3"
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
                <form onSubmit={handleSaveReleases} className="max-w-xl space-y-3">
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
                <form onSubmit={handleSaveFeatures} className="max-w-xl space-y-3">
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
                    className="max-w-xl space-y-3 p-4"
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
                <form onSubmit={handleAddCollaborator} className="flex max-w-xl flex-wrap items-end gap-3">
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
                    {collaborators.map((entry) => {
                      const handle = collaboratorHandle(entry);
                      return (
                        <li key={entry.id} className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">
                              {collaboratorLabel(entry)}
                            </span>
                            <Badge variant="neutral">{entry.kind}</Badge>
                            <Badge variant="core">{entry.role}</Badge>
                          </div>
                          <div className="flex items-center gap-2">
                            <SelectMenu
                              id={`collab-role-${entry.id}`}
                              value={entry.role}
                              options={COLLAB_ROLE_OPTIONS}
                              onChange={(nextRole) => void handleUpdateCollaboratorRole(entry, nextRole)}
                              ariaLabel={`Role for ${handle}`}
                            />
                            <Button
                              size="sm"
                              variant="danger"
                              onClick={() => void handleRemoveCollaborator(entry)}
                            >
                              Remove
                            </Button>
                          </div>
                        </li>
                      );
                    })}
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
            <RulesetsManager
              api={client}
              scopeType="repo"
              scopeId={repoId}
              defaultBranch={savedDefaultBranch || "main"}
              knownRefs={[
                ...availableBranches,
                ...availableTags.map((t) => `refs/tags/${t}`),
              ]}
              hasLegacyRules={hasLegacyTagRules ? true : undefined}
              onLegacyMigrated={() => setHasLegacyTagRules(false)}
              ruleInsightsHref={`/${encodePathSegments(org)}/${encodeURIComponent(repo)}/-/insights/rules`}
              onNavigate={onNavigate}
            />
          )}

          {section === "rule-insights" && (
            <RuleInsightsPage
              scopeType="repo"
              scopeId={repoId}
              scopeLabel={repoId}
              client={client}
              onNavigate={onNavigate}
            />
          )}

          {section === "actions" && (
            <form onSubmit={handleSaveActions} className="space-y-4">
              <Panel
                title="Actions permissions"
                description="Control which Stravin Run workflows and actions may execute in this repository."
              >
                <div className="max-w-xl space-y-3 text-xs">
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
                <form onSubmit={handleAddDeployKey} className="max-w-xl space-y-3">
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
                            {dk.algorithm && <Badge variant="neutral">{dk.algorithm}</Badge>}
                            <Badge variant={dk.read_only ? "neutral" : "warning"}>
                              {dk.read_only ? "Read-only" : "Read/Write"}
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
                    <form onSubmit={handleSaveSecret} className="max-w-xl space-y-3">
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
                              onClick={() => void handleDeleteSecret(sec.name)}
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
                    <form onSubmit={handleSaveVariable} className="max-w-xl space-y-3">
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
          </>
          )}
    </SettingsShellLayout>
  );
}

export default RepoSettingsPage;
