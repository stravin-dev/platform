import {
  useEffect,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import {
  AlertBanner,
  ApiError,
  Avatar,
  AvatarUploader,
  Badge,
  Button,
  EmptyState,
  MarkdownEditor,
  Panel,
  SelectMenu,
  SettingsShellLayout,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type OrgInvitation,
  type OrgMemberView,
  type OrgRole,
  type OrganizationView,
  type SelectMenuOption,
  type SettingsNavSection,
  type StravinApiClient,
} from "@stravin/ui";
import { RuleInsightsPage, RulesetsManager } from "@stravin/gate";
import {
  EnterpriseSSOSettingsPanel,
  WebhooksSettingsPanel,
} from "./Wave4SettingsPanels";

export type OrgSettingsSection =
  | "general"
  | "policies"
  | "rulesets"
  | "rule-insights"
  | "org-roles"
  | "repo-roles"
  | "member-privileges"
  | "members"
  | "repository"
  | "actions"
  | "webhooks"
  | "packages"
  | "auth-security"
  | "secrets";

interface NavItem {
  id: OrgSettingsSection;
  label: string;
  icon: ReactNode;
}

interface NavGroup {
  label?: string;
  items: NavItem[];
}

function SvgIcon({ children }: { children: ReactNode }) {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className="h-4 w-4 shrink-0"
    >
      {children}
    </svg>
  );
}

const ICONS: Record<OrgSettingsSection, ReactNode> = {
  general: (
    <SvgIcon>
      <circle cx="8" cy="8" r="2.25" />
      <path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.58 3.58l1.06 1.06M11.36 11.36l1.06 1.06M12.42 3.58l-1.06 1.06M4.64 11.36l-1.06 1.06" />
    </SvgIcon>
  ),
  policies: (
    <SvgIcon>
      <path d="M8 2.25v11.5M4.5 13.75h7M3 5.25h10" />
      <path d="M3 5.25 1.75 8.5a1.75 1.75 0 0 0 2.5 0L3 5.25ZM13 5.25 11.75 8.5a1.75 1.75 0 0 0 2.5 0L13 5.25Z" />
    </SvgIcon>
  ),
  rulesets: (
    <SvgIcon>
      <rect x="2.5" y="2.5" width="11" height="11" rx="1.5" />
      <path d="M5.5 6h5M5.5 8.5h3.5M5.5 11h2" />
    </SvgIcon>
  ),
  "rule-insights": (
    <SvgIcon>
      <path d="M2.5 13.5h11" />
      <path d="M4.5 11V8M8 11V4.5M11.5 11V6.5" />
    </SvgIcon>
  ),
  "org-roles": (
    <SvgIcon>
      <rect x="2.5" y="2.5" width="11" height="11" rx="1.5" />
      <path d="M5.5 6h5M5.5 8.5h5M5.5 11h3" />
    </SvgIcon>
  ),
  "repo-roles": (
    <SvgIcon>
      <rect x="2" y="3.5" width="12" height="9.5" rx="1.5" />
      <path d="M5.5 3.5V2.25h5V3.5M5.5 8.25h5" />
    </SvgIcon>
  ),
  "member-privileges": (
    <SvgIcon>
      <circle cx="6" cy="5.5" r="2" />
      <path d="M2.25 13a3.75 3.75 0 0 1 7.5 0" />
      <circle cx="11.5" cy="6.25" r="1.5" />
      <path d="M10.75 12.75a2.75 2.75 0 0 1 3-2.5" />
    </SvgIcon>
  ),
  members: (
    <SvgIcon>
      <circle cx="6.25" cy="5.25" r="2.25" />
      <path d="M2 13.25a4.25 4.25 0 0 1 8.5 0M11.5 6.5h3M13 5v3" />
    </SvgIcon>
  ),
  repository: (
    <SvgIcon>
      <path d="M3.5 2.25h8.75a.75.75 0 0 1 .75.75v9.5a.75.75 0 0 1-.75.75H4.25A1.25 1.25 0 0 1 3 12V3.5a1.25 1.25 0 0 1 1.25-1.25Z" />
      <path d="M3 10.75h10M6 5.25h4" />
    </SvgIcon>
  ),
  actions: (
    <SvgIcon>
      <circle cx="8" cy="8" r="5.75" />
      <path d="M6.75 5.75 10.5 8l-3.75 2.25v-4.5Z" />
    </SvgIcon>
  ),
  webhooks: (
    <SvgIcon>
      <circle cx="8" cy="4" r="1.75" />
      <circle cx="4.25" cy="11.5" r="1.75" />
      <circle cx="11.75" cy="11.5" r="1.75" />
      <path d="M7.1 5.5 5.1 9.9M8.9 5.5l2 4.4M6 11.5h4" />
    </SvgIcon>
  ),
  packages: (
    <SvgIcon>
      <path d="M8 2 13.25 5v6L8 14 2.75 11V5L8 2Z" />
      <path d="M2.75 5 8 8l5.25-3M8 8v6" />
    </SvgIcon>
  ),
  "auth-security": (
    <SvgIcon>
      <path d="M8 2 13 4v4c0 3.25-2.1 5.3-5 6.25C5.1 13.3 3 11.25 3 8V4l5-2Z" />
      <path d="M6 8l1.4 1.4L10.25 6.5" />
    </SvgIcon>
  ),
  secrets: (
    <SvgIcon>
      <rect x="3" y="7" width="10" height="6.5" rx="1.5" />
      <path d="M5.25 7V5.25a2.75 2.75 0 0 1 5.5 0V7" />
    </SvgIcon>
  ),
};

const NAV_GROUPS: NavGroup[] = [
  {
    items: [
      { id: "general", label: "General", icon: ICONS.general },
      { id: "policies", label: "Policies", icon: ICONS.policies },
    ],
  },
  {
    label: "Access",
    items: [
      { id: "org-roles", label: "Organization roles", icon: ICONS["org-roles"] },
      { id: "repo-roles", label: "Repository roles", icon: ICONS["repo-roles"] },
      { id: "member-privileges", label: "Member privileges", icon: ICONS["member-privileges"] },
      { id: "members", label: "Members & invitations", icon: ICONS.members },
    ],
  },
  {
    label: "Rules",
    items: [
      { id: "rulesets", label: "Rulesets", icon: ICONS.rulesets },
      { id: "rule-insights", label: "Rule Insights", icon: ICONS["rule-insights"] },
    ],
  },
  {
    label: "Code, planning, and automation",
    items: [
      { id: "repository", label: "Repository", icon: ICONS.repository },
      { id: "actions", label: "Actions", icon: ICONS.actions },
      { id: "webhooks", label: "Webhooks", icon: ICONS.webhooks },
      { id: "packages", label: "Packages", icon: ICONS.packages },
    ],
  },
  {
    label: "Security and quality",
    items: [
      { id: "auth-security", label: "Authentication security", icon: ICONS["auth-security"] },
      { id: "secrets", label: "Secrets and variables", icon: ICONS.secrets },
    ],
  },
];

const SETTINGS_SECTIONS: SettingsNavSection[] = NAV_GROUPS.flatMap((g) =>
  g.items.map((item) => ({
    ...item,
    group: g.label,
  })),
);

const ORG_ROLES: { role: OrgRole; summary: string }[] = [
  { role: "owner", summary: "Full administrative access including billing, security, and org deletion." },
  { role: "admin", summary: "Manage organization settings, teams, members, and repositories." },
  { role: "maintainer", summary: "Manage repositories and branches without destructive admin actions." },
  { role: "write", summary: "Push code, open and merge pull requests across accessible repos." },
  { role: "read", summary: "Clone and pull repositories, view pull requests and runs." },
];

const ORG_ROLE_SELECT_OPTIONS: readonly SelectMenuOption<OrgRole>[] = ORG_ROLES.map((r) => ({
  value: r.role,
  label: r.role,
}));

const MEMBER_VISIBILITY_OPTIONS: readonly SelectMenuOption<"private" | "public">[] = [
  { value: "private", label: "Private" },
  { value: "public", label: "Public" },
];

const REPO_BASE_PERMISSION_OPTIONS: readonly SelectMenuOption<
  "none" | "read" | "triage" | "write" | "maintain"
>[] = [
  { value: "none", label: "No permission" },
  { value: "read", label: "Read" },
  { value: "triage", label: "Triage" },
  { value: "write", label: "Write" },
  { value: "maintain", label: "Maintain" },
];

const VISIBILITY_OPTIONS: readonly SelectMenuOption<"private" | "internal" | "public">[] = [
  { value: "private", label: "Private" },
  { value: "internal", label: "Internal" },
  { value: "public", label: "Public" },
];

const ACTIONS_POLICY_OPTIONS: readonly SelectMenuOption<"all" | "local_only" | "disabled">[] = [
  { value: "all", label: "Allow all actions and reusable workflows" },
  { value: "local_only", label: "Allow local organization actions only" },
  { value: "disabled", label: "Disable Actions across organization" },
];

const TOKEN_PERMISSION_OPTIONS: readonly SelectMenuOption<"read" | "write">[] = [
  { value: "read", label: "Read repository contents and packages" },
  { value: "write", label: "Read and write permissions" },
];

const SECRETS_ACCESS_POLICY_OPTIONS: readonly SelectMenuOption<"private" | "all" | "selected">[] = [
  { value: "private", label: "Private repositories only" },
  { value: "all", label: "All repositories" },
  { value: "selected", label: "Selected repositories" },
];

const INPUT_CLASS =
  "mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none transition-colors focus:border-link";

function buildOrgSettingsPath(orgPath: string): string {
  const encoded = encodePathSegments(orgPath);
  return orgPath.includes("/") ? `/${encoded}/-/org/settings` : `/${encoded}/-/settings`;
}

function isEqualJson<T>(a: T, b: T): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

interface GeneralFormState {
  display_name: string;
  public_email: string;
  description: string;
  website_url: string;
  social_1: string;
  social_2: string;
  social_3: string;
  social_4: string;
  location: string;
  billing_email: string;
  verified_domain: string;
}

function generalFromOrg(profile: OrganizationView | null, fallbackOrg: string): GeneralFormState {
  const s = (profile?.settings ?? {}) as Record<string, unknown>;
  const g = (s.general && typeof s.general === "object" ? s.general : {}) as Partial<GeneralFormState>;
  return {
    display_name: profile?.display_name ?? fallbackOrg,
    public_email: typeof g.public_email === "string" ? g.public_email : "",
    description: profile?.description ?? "",
    website_url: profile?.website_url ?? "",
    social_1: typeof g.social_1 === "string" ? g.social_1 : "",
    social_2: typeof g.social_2 === "string" ? g.social_2 : "",
    social_3: typeof g.social_3 === "string" ? g.social_3 : "",
    social_4: typeof g.social_4 === "string" ? g.social_4 : "",
    location: profile?.location ?? "",
    billing_email: typeof g.billing_email === "string" ? g.billing_email : "",
    verified_domain: profile?.verified_domain ?? "",
  };
}

interface PoliciesFormState {
  defaultMemberVisibility: "public" | "private";
  allowPublicRepos: boolean;
  requireCommitSigning: boolean;
}

interface OrgRolesFormState {
  defaultInviteRole: OrgRole;
  allowCustomOrgRoles: boolean;
}

interface RepoRolesFormState {
  basePermission: "none" | "read" | "triage" | "write" | "maintain";
  allowCustomRepoRoles: boolean;
}

interface MemberPrivilegesFormState {
  allowPublicRepoCreation: boolean;
  allowPrivateRepoCreation: boolean;
  allowPrivateForking: boolean;
  allowRepoDeletion: boolean;
}

interface RepoDefaultsFormState {
  defaultBranch: string;
  defaultVisibility: "private" | "internal" | "public";
  autoDeleteHeadBranches: boolean;
  requireLinearHistory: boolean;
}

interface ActionsPolicyFormState {
  actionsPolicy: "all" | "local_only" | "disabled";
  defaultTokenPermissions: "read" | "write";
  artifactRetentionDays: number;
}

interface PackagesPolicyFormState {
  defaultVisibility: "private" | "internal" | "public";
  inheritRepoAccess: boolean;
  allowPublicPublishing: boolean;
}

interface AuthSecurityFormState {
  requireTwoFactor: boolean;
  requirePasskeyOrSso: boolean;
  sessionTimeoutHours: number;
}

interface SecretsPolicyFormState {
  accessPolicy: "all" | "private" | "selected";
  newSecretName: string;
  newSecretValue: string;
}

const DEFAULT_POLICIES: PoliciesFormState = {
  defaultMemberVisibility: "private",
  allowPublicRepos: true,
  requireCommitSigning: false,
};

const DEFAULT_ORG_ROLES: OrgRolesFormState = {
  defaultInviteRole: "read",
  allowCustomOrgRoles: true,
};

const DEFAULT_REPO_ROLES: RepoRolesFormState = {
  basePermission: "read",
  allowCustomRepoRoles: true,
};

const DEFAULT_PRIVILEGES: MemberPrivilegesFormState = {
  allowPublicRepoCreation: false,
  allowPrivateRepoCreation: true,
  allowPrivateForking: true,
  allowRepoDeletion: false,
};

const DEFAULT_REPO_DEFAULTS: RepoDefaultsFormState = {
  defaultBranch: "main",
  defaultVisibility: "private",
  autoDeleteHeadBranches: true,
  requireLinearHistory: false,
};

const DEFAULT_ACTIONS: ActionsPolicyFormState = {
  actionsPolicy: "all",
  defaultTokenPermissions: "read",
  artifactRetentionDays: 30,
};

const DEFAULT_PACKAGES: PackagesPolicyFormState = {
  defaultVisibility: "private",
  inheritRepoAccess: true,
  allowPublicPublishing: false,
};

const DEFAULT_AUTH_SECURITY: AuthSecurityFormState = {
  requireTwoFactor: true,
  requirePasskeyOrSso: false,
  sessionTimeoutHours: 24,
};

const DEFAULT_SECRETS: SecretsPolicyFormState = {
  accessPolicy: "private",
  newSecretName: "",
  newSecretValue: "",
};

export interface OrgSettingsPageProps {
  org: string;
  initialSection?: OrgSettingsSection;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

export function OrgSettingsPage({
  org,
  initialSection = "general",
  onNavigate,
  client: clientProp,
}: OrgSettingsPageProps) {
  const { session, client: authClient, openAuthModal } = useAuth();
  const client = clientProp ?? authClient;

  const [section, setSection] = useState<OrgSettingsSection>(initialSection);

  // Organization & context data
  const [profile, setProfile] = useState<OrganizationView | null>(null);
  useDocumentTitle(
    formatDocumentTitle(profile?.display_name?.trim() || org, "Organization Settings"),
  );
  const [members, setMembers] = useState<OrgMemberView[]>([]);
  const [invitations, setInvitations] = useState<OrgInvitation[]>([]);
  const [membersError, setMembersError] = useState<string | null>(null);
  const [invitationsError, setInvitationsError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  // General form (dirty-tracked)
  const [generalSaved, setGeneralSaved] = useState<GeneralFormState>(() =>
    generalFromOrg(null, org),
  );
  const [generalDraft, setGeneralDraft] = useState<GeneralFormState>(() =>
    generalFromOrg(null, org),
  );
  const [savingGeneral, setSavingGeneral] = useState(false);

  // General: Danger Zone (delete organization)
  const [deleteConfirmText, setDeleteConfirmText] = useState("");
  const [deletingOrg, setDeletingOrg] = useState(false);

  // Policies form (dirty-tracked)
  const [policiesSaved, setPoliciesSaved] = useState<PoliciesFormState>(DEFAULT_POLICIES);
  const [policiesDraft, setPoliciesDraft] = useState<PoliciesFormState>(DEFAULT_POLICIES);

  // Org roles form (dirty-tracked)
  const [orgRolesSaved, setOrgRolesSaved] = useState<OrgRolesFormState>(DEFAULT_ORG_ROLES);
  const [orgRolesDraft, setOrgRolesDraft] = useState<OrgRolesFormState>(DEFAULT_ORG_ROLES);

  // Repo roles form (dirty-tracked)
  const [repoRolesSaved, setRepoRolesSaved] = useState<RepoRolesFormState>(DEFAULT_REPO_ROLES);
  const [repoRolesDraft, setRepoRolesDraft] = useState<RepoRolesFormState>(DEFAULT_REPO_ROLES);

  // Member privileges form (dirty-tracked)
  const [privilegesSaved, setPrivilegesSaved] = useState<MemberPrivilegesFormState>(DEFAULT_PRIVILEGES);
  const [privilegesDraft, setPrivilegesDraft] =
    useState<MemberPrivilegesFormState>(DEFAULT_PRIVILEGES);

  // Members & invitations actions
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<OrgRole>("read");
  const [memberBusyId, setMemberBusyId] = useState<string | null>(null);

  // Repository defaults form (dirty-tracked)
  const [repoDefaultsSaved, setRepoDefaultsSaved] =
    useState<RepoDefaultsFormState>(DEFAULT_REPO_DEFAULTS);
  const [repoDefaultsDraft, setRepoDefaultsDraft] =
    useState<RepoDefaultsFormState>(DEFAULT_REPO_DEFAULTS);

  // Actions policy form (dirty-tracked)
  const [actionsSaved, setActionsSaved] = useState<ActionsPolicyFormState>(DEFAULT_ACTIONS);
  const [actionsDraft, setActionsDraft] = useState<ActionsPolicyFormState>(DEFAULT_ACTIONS);

  // Packages policy form (dirty-tracked)
  const [packagesSaved, setPackagesSaved] = useState<PackagesPolicyFormState>(DEFAULT_PACKAGES);
  const [packagesDraft, setPackagesDraft] = useState<PackagesPolicyFormState>(DEFAULT_PACKAGES);

  // Auth security form (dirty-tracked)
  const [authSecuritySaved, setAuthSecuritySaved] =
    useState<AuthSecurityFormState>(DEFAULT_AUTH_SECURITY);
  const [authSecurityDraft, setAuthSecurityDraft] =
    useState<AuthSecurityFormState>(DEFAULT_AUTH_SECURITY);

  // Secrets & variables form (dirty-tracked)
  const [secretsSaved, setSecretsSaved] = useState<SecretsPolicyFormState>(DEFAULT_SECRETS);
  const [secretsDraft, setSecretsDraft] = useState<SecretsPolicyFormState>(DEFAULT_SECRETS);
  const [orgSecrets, setOrgSecrets] = useState<{ name: string; updatedAt: string }[]>([]);

  const orgFullPath = profile?.full_path || profile?.slug || org;
  const orgDisplayName = profile?.display_name || profile?.slug || org;

  // Load org profile, members, and invitations
  useEffect(() => {
    if (!session.authenticated) {
      setLoading(false);
      return;
    }
    let active = true;
    setLoading(true);
    setError(null);
    setStatusMsg(null);
    setProfile(null);
    setMembers([]);
    setInvitations([]);
    setMembersError(null);
    setInvitationsError(null);
    setDeleteConfirmText("");
    setInviteEmail("");
    setInviteRole("read");

    const emptyGeneral = generalFromOrg(null, org);
    setGeneralSaved(emptyGeneral);
    setGeneralDraft(emptyGeneral);
    setPoliciesSaved(DEFAULT_POLICIES);
    setPoliciesDraft(DEFAULT_POLICIES);
    setOrgRolesSaved(DEFAULT_ORG_ROLES);
    setOrgRolesDraft(DEFAULT_ORG_ROLES);
    setRepoRolesSaved(DEFAULT_REPO_ROLES);
    setRepoRolesDraft(DEFAULT_REPO_ROLES);
    setPrivilegesSaved(DEFAULT_PRIVILEGES);
    setPrivilegesDraft(DEFAULT_PRIVILEGES);
    setRepoDefaultsSaved(DEFAULT_REPO_DEFAULTS);
    setRepoDefaultsDraft(DEFAULT_REPO_DEFAULTS);
    setActionsSaved(DEFAULT_ACTIONS);
    setActionsDraft(DEFAULT_ACTIONS);
    setPackagesSaved(DEFAULT_PACKAGES);
    setPackagesDraft(DEFAULT_PACKAGES);
    setAuthSecuritySaved(DEFAULT_AUTH_SECURITY);
    setAuthSecurityDraft(DEFAULT_AUTH_SECURITY);
    setSecretsSaved(DEFAULT_SECRETS);
    setSecretsDraft(DEFAULT_SECRETS);
    setOrgSecrets([]);

    const loadAll = async () => {
      try {
        const orgData = await client.getOrgProfile(org);
        if (!active) return;
        setProfile(orgData);
        const initialGeneral = generalFromOrg(orgData, org);
        setGeneralSaved(initialGeneral);
        setGeneralDraft(initialGeneral);

        const s = (orgData.settings ?? {}) as Record<string, unknown>;
        const nextPolicies: PoliciesFormState =
          s.policies && typeof s.policies === "object"
            ? { ...DEFAULT_POLICIES, ...(s.policies as Partial<PoliciesFormState>) }
            : DEFAULT_POLICIES;
        setPoliciesSaved(nextPolicies);
        setPoliciesDraft(nextPolicies);

        const nextOrgRoles: OrgRolesFormState =
          s.org_roles && typeof s.org_roles === "object"
            ? { ...DEFAULT_ORG_ROLES, ...(s.org_roles as Partial<OrgRolesFormState>) }
            : DEFAULT_ORG_ROLES;
        setOrgRolesSaved(nextOrgRoles);
        setOrgRolesDraft(nextOrgRoles);

        const nextRepoRoles: RepoRolesFormState =
          s.repo_roles && typeof s.repo_roles === "object"
            ? { ...DEFAULT_REPO_ROLES, ...(s.repo_roles as Partial<RepoRolesFormState>) }
            : DEFAULT_REPO_ROLES;
        setRepoRolesSaved(nextRepoRoles);
        setRepoRolesDraft(nextRepoRoles);

        const nextPrivileges: MemberPrivilegesFormState =
          s.member_privileges && typeof s.member_privileges === "object"
            ? {
                ...DEFAULT_PRIVILEGES,
                ...(s.member_privileges as Partial<MemberPrivilegesFormState>),
              }
            : DEFAULT_PRIVILEGES;
        setPrivilegesSaved(nextPrivileges);
        setPrivilegesDraft(nextPrivileges);

        const nextRepoDefaults: RepoDefaultsFormState =
          s.repo_defaults && typeof s.repo_defaults === "object"
            ? {
                ...DEFAULT_REPO_DEFAULTS,
                ...(s.repo_defaults as Partial<RepoDefaultsFormState>),
              }
            : DEFAULT_REPO_DEFAULTS;
        setRepoDefaultsSaved(nextRepoDefaults);
        setRepoDefaultsDraft(nextRepoDefaults);

        const nextActions: ActionsPolicyFormState =
          s.actions && typeof s.actions === "object"
            ? { ...DEFAULT_ACTIONS, ...(s.actions as Partial<ActionsPolicyFormState>) }
            : DEFAULT_ACTIONS;
        setActionsSaved(nextActions);
        setActionsDraft(nextActions);

        const nextPackages: PackagesPolicyFormState =
          s.packages && typeof s.packages === "object"
            ? { ...DEFAULT_PACKAGES, ...(s.packages as Partial<PackagesPolicyFormState>) }
            : DEFAULT_PACKAGES;
        setPackagesSaved(nextPackages);
        setPackagesDraft(nextPackages);

        const nextAuthSecurity: AuthSecurityFormState =
          s.auth_security && typeof s.auth_security === "object"
            ? {
                ...DEFAULT_AUTH_SECURITY,
                ...(s.auth_security as Partial<AuthSecurityFormState>),
              }
            : DEFAULT_AUTH_SECURITY;
        setAuthSecuritySaved(nextAuthSecurity);
        setAuthSecurityDraft(nextAuthSecurity);

        const secObj =
          s.secrets && typeof s.secrets === "object"
            ? (s.secrets as {
                accessPolicy?: SecretsPolicyFormState["accessPolicy"];
              })
            : {};
        const nextSec: SecretsPolicyFormState = {
          ...DEFAULT_SECRETS,
          ...(secObj.accessPolicy ? { accessPolicy: secObj.accessPolicy } : {}),
        };
        setSecretsSaved(nextSec);
        setSecretsDraft(nextSec);

        const resolvedOrgPath = orgData.full_path || orgData.slug || org;
        const [membersResult, invitationsResult, secretsResult] = await Promise.allSettled([
          typeof client.listOrgMembers === "function"
            ? client.listOrgMembers(resolvedOrgPath)
            : Promise.resolve([]),
          typeof client.listOrgInvitations === "function"
            ? client.listOrgInvitations(resolvedOrgPath)
            : Promise.resolve([]),
          typeof client.listOrgSecrets === "function"
            ? client.listOrgSecrets(resolvedOrgPath)
            : Promise.resolve([]),
        ]);
        if (!active) return;

        if (membersResult.status === "fulfilled") {
          setMembers(membersResult.value);
          setMembersError(null);
        } else {
          setMembers([]);
          setMembersError(
            membersResult.reason instanceof Error && membersResult.reason.message
              ? membersResult.reason.message
              : "Failed to load organization members.",
          );
        }

        if (invitationsResult.status === "fulfilled") {
          setInvitations(invitationsResult.value);
          setInvitationsError(null);
        } else {
          setInvitations([]);
          setInvitationsError(
            invitationsResult.reason instanceof Error && invitationsResult.reason.message
              ? invitationsResult.reason.message
              : "Failed to load organization invitations.",
          );
        }

        if (secretsResult.status === "fulfilled") {
          setOrgSecrets(
            secretsResult.value.map((sec) => ({
              name: sec.name,
              updatedAt: sec.updated_at,
            })),
          );
        } else {
          setOrgSecrets([]);
        }
      } catch (err) {
        if (!active) return;
        setError(
          err instanceof ApiError ? err.message : "Failed to load organization settings",
        );
      } finally {
        if (active) setLoading(false);
      }
    };

    void loadAll();
    return () => {
      active = false;
    };
  }, [client, org, session.authenticated]);

  // Dirty flags for every editable section
  const isGeneralDirty = !isEqualJson(generalDraft, generalSaved);
  const isPoliciesDirty = !isEqualJson(policiesDraft, policiesSaved);
  const isOrgRolesDirty = !isEqualJson(orgRolesDraft, orgRolesSaved);
  const isRepoRolesDirty = !isEqualJson(repoRolesDraft, repoRolesSaved);
  const isPrivilegesDirty = !isEqualJson(privilegesDraft, privilegesSaved);
  const isRepoDefaultsDirty = !isEqualJson(repoDefaultsDraft, repoDefaultsSaved);
  const isActionsDirty = !isEqualJson(actionsDraft, actionsSaved);
  const isPackagesDirty = !isEqualJson(packagesDraft, packagesSaved);
  const isAuthSecurityDirty = !isEqualJson(authSecurityDraft, authSecuritySaved);
  const isSecretsDirty = !isEqualJson(secretsDraft, secretsSaved);

  const persistOrgSettingsSection = async (
    key: string,
    value: unknown,
    onSuccess: () => void,
    successMessage: string,
  ) => {
    setError(null);
    setStatusMsg(null);
    try {
      const updated = await client.updateOrgProfile(orgFullPath, {
        settings: { [key]: value },
      });
      setProfile(updated);
      onSuccess();
      setStatusMsg(successMessage);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Failed to save organization settings",
      );
    }
  };

  const handleSaveGeneral = async (event: FormEvent) => {
    event.preventDefault();
    if (!isGeneralDirty) return;
    setSavingGeneral(true);
    setError(null);
    setStatusMsg(null);
    try {
      const generalExtras = {
        public_email: generalDraft.public_email.trim(),
        social_1: generalDraft.social_1.trim(),
        social_2: generalDraft.social_2.trim(),
        social_3: generalDraft.social_3.trim(),
        social_4: generalDraft.social_4.trim(),
        billing_email: generalDraft.billing_email.trim(),
      };
      const updated = await client.updateOrgProfile(orgFullPath, {
        display_name: generalDraft.display_name.trim(),
        description: generalDraft.description.trim(),
        location: generalDraft.location.trim(),
        website_url: generalDraft.website_url.trim(),
        verified_domain: generalDraft.verified_domain.trim(),
        settings: { general: generalExtras },
      });
      setProfile(updated);
      const nextSaved: GeneralFormState = {
        ...generalExtras,
        display_name: updated.display_name ?? generalDraft.display_name.trim(),
        description: updated.description ?? generalDraft.description.trim(),
        location: updated.location ?? generalDraft.location.trim(),
        website_url: updated.website_url ?? generalDraft.website_url.trim(),
        verified_domain: updated.verified_domain ?? generalDraft.verified_domain.trim(),
      };
      setGeneralSaved(nextSaved);
      setGeneralDraft(nextSaved);
      setStatusMsg("Saved general organization settings.");
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Failed to save organization settings",
      );
    } finally {
      setSavingGeneral(false);
    }
  };

  const handleInviteMember = async (event: FormEvent) => {
    event.preventDefault();
    const email = inviteEmail.trim();
    if (!email) return;
    setError(null);
    setStatusMsg(null);
    setMemberBusyId("invite");
    try {
      const created = await client.createOrgInvitation(orgFullPath, {
        email,
        role: inviteRole,
      });
      setInvitations((prev) => [created, ...prev]);
      setInviteEmail("");
      setStatusMsg(`Sent invitation to ${created.email}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to send invitation");
    } finally {
      setMemberBusyId(null);
    }
  };

  const handleUpdateMemberRole = async (username: string, role: OrgRole) => {
    setError(null);
    setStatusMsg(null);
    setMemberBusyId(username);
    try {
      await client.updateOrgMemberRole(orgFullPath, username, role);
      setMembers((prev) =>
        prev.map((m) => (m.username === username ? { ...m, role } : m)),
      );
      setStatusMsg(`Updated @${username} role to ${role}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update member role");
    } finally {
      setMemberBusyId(null);
    }
  };

  const handleRemoveMember = async (username: string) => {
    setError(null);
    setStatusMsg(null);
    setMemberBusyId(username);
    try {
      await client.removeOrgMember(orgFullPath, username);
      setMembers((prev) => prev.filter((m) => m.username !== username));
      setStatusMsg(`Removed @${username} from ${orgFullPath}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove member");
    } finally {
      setMemberBusyId(null);
    }
  };

  const handleRevokeInvitation = async (inviteId: string) => {
    setError(null);
    setStatusMsg(null);
    setMemberBusyId(inviteId);
    try {
      await client.revokeOrgInvitation(orgFullPath, inviteId);
      setInvitations((prev) => prev.filter((inv) => inv.id !== inviteId));
      setStatusMsg("Revoked organization invitation.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to revoke invitation");
    } finally {
      setMemberBusyId(null);
    }
  };

  const handleDeleteOrg = async (event: FormEvent) => {
    event.preventDefault();
    if (deleteConfirmText.trim() !== orgFullPath || deletingOrg) return;
    setError(null);
    setStatusMsg(null);
    setDeletingOrg(true);
    try {
      await client.deleteOrg(orgFullPath, deleteConfirmText.trim());
      setStatusMsg(`Deleted organization "${orgFullPath}".`);
      onNavigate?.("/");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete organization");
    } finally {
      setDeletingOrg(false);
    }
  };

  if (!session.authenticated) {
    const returnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : buildOrgSettingsPath(org);
    return (
      <EmptyState
        title="Sign in to manage organization settings"
        description={`Sign in to manage settings, roles, and policies for ${org}.`}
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

  return (
    <SettingsShellLayout
      drawerTitle="Organization settings"
      navLabel="Organization settings navigation"
      sections={SETTINGS_SECTIONS}
      activeSection={section}
      onSelectSection={(id) => {
        setSection(id as OrgSettingsSection);
        setError(null);
        setStatusMsg(null);
      }}
      error={error}
      statusMessage={statusMsg}
    >

          {loading ? (
            <p className="text-sm text-text-muted">Loading organization settings…</p>
          ) : (
            <>
              {/* General */}
              {section === "general" && (
                <div className="space-y-6">
                  {/* Inline Profile picture */}
                  <div className="rounded-lg border border-border-subtle bg-surface p-4 space-y-3">
                    <h3 className="text-xs font-semibold text-text-primary">
                      Profile picture
                    </h3>
                    <AvatarUploader
                      kind={profile?.is_personal ? "user" : "org"}
                      name={orgDisplayName}
                      seed={orgFullPath}
                      avatarUrl={profile?.avatar_url}
                      onUpload={async (file) => {
                        const updated = await client.uploadOrgAvatar(orgFullPath, file);
                        setProfile(updated);
                        setStatusMsg("Updated organization profile picture.");
                      }}
                      onDelete={async () => {
                        const updated = await client.deleteOrgAvatar(orgFullPath);
                        setProfile(updated);
                        setStatusMsg("Removed custom organization profile picture.");
                      }}
                    />
                  </div>

                  <form
                    onSubmit={(e) => void handleSaveGeneral(e)}
                    className="max-w-xl space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="org-display-name"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Organization display name
                      </label>
                      <input
                        id="org-display-name"
                        type="text"
                        value={generalDraft.display_name}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            display_name: e.target.value,
                          }))
                        }
                        className={INPUT_CLASS}
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="org-public-email"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Email (will be public)
                      </label>
                      <input
                        id="org-public-email"
                        type="email"
                        value={generalDraft.public_email}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            public_email: e.target.value,
                          }))
                        }
                        placeholder="team@example.com"
                        className={INPUT_CLASS}
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="org-description"
                        className="mb-1 block text-xs font-semibold text-text-primary"
                      >
                        Description
                      </label>
                      <MarkdownEditor
                        id="org-description"
                        rows={4}
                        value={generalDraft.description}
                        disabled={savingGeneral}
                        onChange={(next) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            description: next,
                          }))
                        }
                        placeholder="Describe your organization (Markdown supported)"
                        ariaLabel="Description"
                        tabListAriaLabel="Description editor mode"
                        previewTestId="org-description-preview"
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="org-url"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        URL
                      </label>
                      <input
                        id="org-url"
                        type="url"
                        value={generalDraft.website_url}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            website_url: e.target.value,
                          }))
                        }
                        placeholder="https://example.com"
                        className={INPUT_CLASS}
                      />
                    </div>

                    <fieldset className="space-y-2">
                      <legend className="text-xs font-semibold text-text-primary">
                        Social accounts
                      </legend>
                      {(
                        [
                          ["social_1", "Link to social profile 1"],
                          ["social_2", "Link to social profile 2"],
                          ["social_3", "Link to social profile 3"],
                          ["social_4", "Link to social profile 4"],
                        ] as const
                      ).map(([field, placeholder]) => (
                        <div key={field} className="flex items-center gap-2">
                          <svg
                            width="14"
                            height="14"
                            viewBox="0 0 16 16"
                            fill="none"
                            stroke="currentColor"
                            strokeWidth="1.5"
                            strokeLinecap="round"
                            strokeLinejoin="round"
                            aria-hidden="true"
                            className="h-3.5 w-3.5 shrink-0 text-text-muted"
                          >
                            <path d="M6.5 9.5 9.5 6.5M5.25 7.25 3.75 8.75a2.12 2.12 0 1 0 3 3l1.5-1.5M10.75 8.75l1.5-1.5a2.12 2.12 0 1 0-3-3l-1.5 1.5" />
                          </svg>
                          <input
                            type="url"
                            aria-label={placeholder}
                            placeholder={placeholder}
                            value={generalDraft[field]}
                            onChange={(e) =>
                              setGeneralDraft((prev) => ({
                                ...prev,
                                [field]: e.target.value,
                              }))
                            }
                            className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none transition-colors focus:border-link"
                          />
                        </div>
                      ))}
                    </fieldset>

                    <div>
                      <label
                        htmlFor="org-location"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Location
                      </label>
                      <input
                        id="org-location"
                        type="text"
                        value={generalDraft.location}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            location: e.target.value,
                          }))
                        }
                        placeholder="Select or enter a location"
                        className={INPUT_CLASS}
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="org-billing-email"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Billing email (Private)
                      </label>
                      <input
                        id="org-billing-email"
                        type="email"
                        value={generalDraft.billing_email}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            billing_email: e.target.value,
                          }))
                        }
                        placeholder="billing@example.com"
                        className={INPUT_CLASS}
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="org-verified-domain"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Verified domain
                      </label>
                      <input
                        id="org-verified-domain"
                        type="text"
                        value={generalDraft.verified_domain}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            verified_domain: e.target.value,
                          }))
                        }
                        placeholder="stravin.dev"
                        className={INPUT_CLASS}
                      />
                    </div>

                    <div className="pt-2">
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isGeneralDirty || savingGeneral}
                      >
                        {savingGeneral ? "Saving…" : "Save"}
                      </Button>
                    </div>
                  </form>

                  {/* Danger Zone */}
                  {!profile?.is_personal && (
                    <section className="space-y-3 border-t border-border-subtle pt-6">
                      <h2 className="font-display text-lg font-medium text-danger-fg">
                        Danger Zone
                      </h2>
                      <div className="divide-y divide-border-subtle rounded-lg border border-danger-fg/40 bg-surface">
                        <form
                          onSubmit={(e) => void handleDeleteOrg(e)}
                          className="max-w-xl space-y-3 p-4"
                        >
                          <div>
                            <p className="text-sm font-medium text-text-primary">
                              Delete this organization
                            </p>
                            <p className="text-xs text-text-muted">
                              Once you delete an organization, there is no going back. All
                              repositories and sub-organizations under it will be permanently
                              removed. Type{" "}
                              <code className="font-mono text-text-primary">{orgFullPath}</code>{" "}
                              to confirm.
                            </p>
                          </div>
                          <div className="flex flex-wrap items-center gap-2">
                            <input
                              aria-label="Confirm organization deletion"
                              value={deleteConfirmText}
                              onChange={(e) => setDeleteConfirmText(e.target.value)}
                              placeholder={orgFullPath}
                              className="w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-danger-fg"
                            />
                            <Button
                              type="submit"
                              size="sm"
                              variant="danger"
                              disabled={
                                deletingOrg || deleteConfirmText.trim() !== orgFullPath
                              }
                            >
                              {deletingOrg ? "Deleting…" : "Delete this organization"}
                            </Button>
                          </div>
                        </form>
                      </div>
                    </section>
                  )}
                </div>
              )}

              {/* Rules -> Rulesets */}
              {section === "rulesets" && (
                <RulesetsManager
                  api={client}
                  scopeType="org"
                  scopeId={profile?.id || org}
                  scopePath={profile?.full_path || org}
                  ruleInsightsHref={
                    (profile?.full_path || org).includes("/")
                      ? `/${encodePathSegments(profile?.full_path || org)}/-/org/insights/rules`
                      : `/${encodePathSegments(profile?.full_path || org)}/-/insights/rules`
                  }
                  onNavigate={onNavigate}
                />
              )}

              {/* Rules -> Rule Insights */}
              {section === "rule-insights" && (
                <RuleInsightsPage
                  scopeType="org"
                  scopeId={profile?.id || org}
                  scopeLabel={profile?.full_path || org}
                  client={client}
                  onNavigate={onNavigate}
                />
              )}

              {/* Policies */}
              {section === "policies" && (
                <Panel title="Organization Policies">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      const next = { ...policiesDraft };
                      void persistOrgSettingsSection(
                        "policies",
                        next,
                        () => setPoliciesSaved(next),
                        "Saved organization policies.",
                      );
                    }}
                    className="max-w-xl space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="policy-member-visibility"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default membership visibility
                      </label>
                      <SelectMenu
                        id="policy-member-visibility"
                        value={policiesDraft.defaultMemberVisibility}
                        options={MEMBER_VISIBILITY_OPTIONS}
                        onChange={(nextValue) =>
                          setPoliciesDraft((prev) => ({
                            ...prev,
                            defaultMemberVisibility: nextValue,
                          }))
                        }
                        ariaLabel="Default membership visibility"
                        fullWidth
                        className="mt-1 max-w-xs"
                      />
                    </div>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={policiesDraft.allowPublicRepos}
                        onChange={(e) =>
                          setPoliciesDraft((prev) => ({
                            ...prev,
                            allowPublicRepos: e.target.checked,
                          }))
                        }
                      />
                      Allow public repositories inside this organization
                    </label>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={policiesDraft.requireCommitSigning}
                        onChange={(e) =>
                          setPoliciesDraft((prev) => ({
                            ...prev,
                            requireCommitSigning: e.target.checked,
                          }))
                        }
                      />
                      Require signed commits across organization repositories
                    </label>

                    <div>
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isPoliciesDirty}
                      >
                        Save
                      </Button>
                    </div>
                  </form>
                </Panel>
              )}

              {/* Organization roles */}
              {section === "org-roles" && (
                <div className="space-y-4">
                  <Panel title="Predefined Organization Roles">
                    <ul className="divide-y divide-border-subtle">
                      {ORG_ROLES.map((item) => (
                        <li
                          key={item.role}
                          className="flex flex-wrap items-center justify-between gap-2 py-2.5 first:pt-0 last:pb-0"
                        >
                          <div>
                            <div className="flex items-center gap-2">
                              <span className="text-sm font-medium capitalize text-text-primary">
                                {item.role}
                              </span>
                              <Badge variant="neutral">Built-in</Badge>
                            </div>
                            <p className="text-xs text-text-muted">{item.summary}</p>
                          </div>
                        </li>
                      ))}
                    </ul>
                  </Panel>

                  <Panel title="Role Assignment Defaults">
                    <form
                      onSubmit={(e) => {
                        e.preventDefault();
                        const next = { ...orgRolesDraft };
                        void persistOrgSettingsSection(
                          "org_roles",
                          next,
                          () => setOrgRolesSaved(next),
                          "Saved organization role settings.",
                        );
                      }}
                      className="max-w-xl space-y-4"
                    >
                      <div>
                        <label
                          htmlFor="org-default-invite-role"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Default role for new invitations
                        </label>
                        <SelectMenu
                          id="org-default-invite-role"
                          value={orgRolesDraft.defaultInviteRole}
                          options={ORG_ROLE_SELECT_OPTIONS}
                          onChange={(nextValue) =>
                            setOrgRolesDraft((prev) => ({
                              ...prev,
                              defaultInviteRole: nextValue,
                            }))
                          }
                          ariaLabel="Default role for new invitations"
                          fullWidth
                          className="mt-1 max-w-xs"
                        />
                      </div>

                      <label className="flex items-center gap-2 text-xs text-text-primary">
                        <input
                          type="checkbox"
                          checked={orgRolesDraft.allowCustomOrgRoles}
                          onChange={(e) =>
                            setOrgRolesDraft((prev) => ({
                              ...prev,
                              allowCustomOrgRoles: e.target.checked,
                            }))
                          }
                        />
                        Allow organization admins to create custom organization roles
                      </label>

                      <div>
                        <Button
                          type="submit"
                          variant="primary"
                          size="sm"
                          disabled={!isOrgRolesDirty}
                        >
                          Save
                        </Button>
                      </div>
                    </form>
                  </Panel>
                </div>
              )}

              {/* Repository roles */}
              {section === "repo-roles" && (
                <Panel title="Repository Roles & Base Permissions">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      const next = { ...repoRolesDraft };
                      void persistOrgSettingsSection(
                        "repo_roles",
                        next,
                        () => setRepoRolesSaved(next),
                        "Saved repository role settings.",
                      );
                    }}
                    className="max-w-xl space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="repo-base-permission"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Base permissions for organization members
                      </label>
                      <SelectMenu
                        id="repo-base-permission"
                        value={repoRolesDraft.basePermission}
                        options={REPO_BASE_PERMISSION_OPTIONS}
                        onChange={(nextValue) =>
                          setRepoRolesDraft((prev) => ({
                            ...prev,
                            basePermission: nextValue,
                          }))
                        }
                        ariaLabel="Base permissions for organization members"
                        fullWidth
                        className="mt-1 max-w-xs"
                      />
                    </div>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={repoRolesDraft.allowCustomRepoRoles}
                        onChange={(e) =>
                          setRepoRolesDraft((prev) => ({
                            ...prev,
                            allowCustomRepoRoles: e.target.checked,
                          }))
                        }
                      />
                      Allow custom repository roles to be assigned to teams
                    </label>

                    <div>
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isRepoRolesDirty}
                      >
                        Save
                      </Button>
                    </div>
                  </form>
                </Panel>
              )}

              {/* Member privileges */}
              {section === "member-privileges" && (
                <Panel title="Member Privileges">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      const next = { ...privilegesDraft };
                      void persistOrgSettingsSection(
                        "member_privileges",
                        next,
                        () => setPrivilegesSaved(next),
                        "Saved member privileges.",
                      );
                    }}
                    className="max-w-xl space-y-3"
                  >
                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={privilegesDraft.allowPublicRepoCreation}
                        onChange={(e) =>
                          setPrivilegesDraft((prev) => ({
                            ...prev,
                            allowPublicRepoCreation: e.target.checked,
                          }))
                        }
                      />
                      Members can create public repositories
                    </label>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={privilegesDraft.allowPrivateRepoCreation}
                        onChange={(e) =>
                          setPrivilegesDraft((prev) => ({
                            ...prev,
                            allowPrivateRepoCreation: e.target.checked,
                          }))
                        }
                      />
                      Members can create private repositories
                    </label>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={privilegesDraft.allowPrivateForking}
                        onChange={(e) =>
                          setPrivilegesDraft((prev) => ({
                            ...prev,
                            allowPrivateForking: e.target.checked,
                          }))
                        }
                      />
                      Allow forking of private repositories
                    </label>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={privilegesDraft.allowRepoDeletion}
                        onChange={(e) =>
                          setPrivilegesDraft((prev) => ({
                            ...prev,
                            allowRepoDeletion: e.target.checked,
                          }))
                        }
                      />
                      Allow members with admin access to delete or transfer repositories
                    </label>

                    <div className="pt-2">
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isPrivilegesDirty}
                      >
                        Save
                      </Button>
                    </div>
                  </form>
                </Panel>
              )}

              {/* Members & invitations */}
              {section === "members" && (
                <div className="space-y-4">
                  <Panel title="Invite Member">
                    <form
                      onSubmit={(e) => void handleInviteMember(e)}
                      className="flex max-w-xl flex-wrap items-end gap-3"
                    >
                      <div className="min-w-[220px] flex-1">
                        <label
                          htmlFor="invite-member-email"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Email address
                        </label>
                        <input
                          id="invite-member-email"
                          type="email"
                          required
                          value={inviteEmail}
                          onChange={(e) => setInviteEmail(e.target.value)}
                          placeholder="teammate@example.com"
                          className={INPUT_CLASS}
                        />
                      </div>
                      <div className="w-36">
                        <label
                          htmlFor="invite-member-role"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Role
                        </label>
                        <SelectMenu
                          id="invite-member-role"
                          value={inviteRole}
                          options={ORG_ROLE_SELECT_OPTIONS}
                          onChange={setInviteRole}
                          ariaLabel="Role"
                          fullWidth
                          className="mt-1"
                        />
                      </div>
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!inviteEmail.trim() || memberBusyId === "invite"}
                      >
                        Send invitation
                      </Button>
                    </form>
                  </Panel>

                  <Panel title={`Members (${members.length})`}>
                    {membersError ? (
                      <AlertBanner variant="error">{membersError}</AlertBanner>
                    ) : members.length === 0 ? (
                      <p className="text-xs text-text-muted">No organization members found.</p>
                    ) : (
                      <ul className="divide-y divide-border-subtle">
                        {members.map((member) => (
                          <li
                            key={member.principal_id}
                            className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0"
                          >
                            <div className="flex items-center gap-2.5">
                              <Avatar
                                kind="user"
                                name={member.display_name || member.username}
                                seed={member.username}
                                src={member.avatar_url}
                                size="sm"
                              />
                              <div>
                                <div className="text-sm font-medium text-text-primary">
                                  {member.display_name || member.username}
                                </div>
                                <div className="font-mono text-xs text-text-muted">
                                  @{member.username}
                                </div>
                              </div>
                            </div>
                            <div className="flex items-center gap-2">
                              <SelectMenu
                                ariaLabel={`Role for ${member.username}`}
                                value={(member.role ?? "read") as OrgRole}
                                options={ORG_ROLE_SELECT_OPTIONS}
                                disabled={memberBusyId === member.username}
                                onChange={(nextValue) =>
                                  void handleUpdateMemberRole(member.username, nextValue)
                                }
                                align="right"
                              />
                              <Button
                                size="sm"
                                variant="ghost"
                                disabled={memberBusyId === member.username}
                                onClick={() => void handleRemoveMember(member.username)}
                              >
                                Remove
                              </Button>
                            </div>
                          </li>
                        ))}
                      </ul>
                    )}
                  </Panel>

                  <Panel title={`Pending Invitations (${invitations.length})`}>
                    {invitationsError ? (
                      <AlertBanner variant="error">{invitationsError}</AlertBanner>
                    ) : invitations.length === 0 ? (
                      <p className="text-xs text-text-muted">No pending invitations.</p>
                    ) : (
                      <ul className="divide-y divide-border-subtle">
                        {invitations.map((inv) => (
                          <li
                            key={inv.id}
                            className="flex flex-wrap items-center justify-between gap-2 py-2.5 first:pt-0 last:pb-0"
                          >
                            <div>
                              <div className="text-sm font-medium text-text-primary">
                                {inv.email}
                              </div>
                              <div className="text-xs text-text-muted">
                                Role: {inv.role} · Status: {inv.status}
                              </div>
                            </div>
                            <Button
                              size="sm"
                              variant="ghost"
                              disabled={memberBusyId === inv.id}
                              onClick={() => void handleRevokeInvitation(inv.id)}
                            >
                              Revoke
                            </Button>
                          </li>
                        ))}
                      </ul>
                    )}
                  </Panel>
                </div>
              )}

              {/* Repository defaults */}
              {section === "repository" && (
                <Panel title="Repository Defaults">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      const next = { ...repoDefaultsDraft };
                      void persistOrgSettingsSection(
                        "repo_defaults",
                        next,
                        () => setRepoDefaultsSaved(next),
                        "Saved repository default settings.",
                      );
                    }}
                    className="max-w-xl space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="repo-default-branch"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default branch name
                      </label>
                      <input
                        id="repo-default-branch"
                        type="text"
                        value={repoDefaultsDraft.defaultBranch}
                        onChange={(e) =>
                          setRepoDefaultsDraft((prev) => ({
                            ...prev,
                            defaultBranch: e.target.value,
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="repo-default-visibility"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default repository visibility
                      </label>
                      <SelectMenu
                        id="repo-default-visibility"
                        value={repoDefaultsDraft.defaultVisibility}
                        options={VISIBILITY_OPTIONS}
                        onChange={(nextValue) =>
                          setRepoDefaultsDraft((prev) => ({
                            ...prev,
                            defaultVisibility: nextValue,
                          }))
                        }
                        ariaLabel="Default repository visibility"
                        fullWidth
                        className="mt-1 max-w-xs"
                      />
                    </div>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={repoDefaultsDraft.autoDeleteHeadBranches}
                        onChange={(e) =>
                          setRepoDefaultsDraft((prev) => ({
                            ...prev,
                            autoDeleteHeadBranches: e.target.checked,
                          }))
                        }
                      />
                      Automatically delete head branches after pull requests are merged
                    </label>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={repoDefaultsDraft.requireLinearHistory}
                        onChange={(e) =>
                          setRepoDefaultsDraft((prev) => ({
                            ...prev,
                            requireLinearHistory: e.target.checked,
                          }))
                        }
                      />
                      Require linear commit history by default on new repositories
                    </label>

                    <div>
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isRepoDefaultsDirty}
                      >
                        Save
                      </Button>
                    </div>
                  </form>
                </Panel>
              )}

              {/* Actions */}
              {section === "actions" && (
                <Panel title="Actions & Runner Policies">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      const next = { ...actionsDraft };
                      void persistOrgSettingsSection(
                        "actions",
                        next,
                        () => setActionsSaved(next),
                        "Saved organization Actions settings.",
                      );
                    }}
                    className="max-w-xl space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="actions-policy"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Workflow execution policy
                      </label>
                      <SelectMenu
                        id="actions-policy"
                        value={actionsDraft.actionsPolicy}
                        options={ACTIONS_POLICY_OPTIONS}
                        onChange={(nextValue) =>
                          setActionsDraft((prev) => ({
                            ...prev,
                            actionsPolicy: nextValue,
                          }))
                        }
                        ariaLabel="Workflow execution policy"
                        fullWidth
                        className="mt-1 max-w-xs"
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="actions-token-permissions"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default workflow token permissions
                      </label>
                      <SelectMenu
                        id="actions-token-permissions"
                        value={actionsDraft.defaultTokenPermissions}
                        options={TOKEN_PERMISSION_OPTIONS}
                        onChange={(nextValue) =>
                          setActionsDraft((prev) => ({
                            ...prev,
                            defaultTokenPermissions: nextValue,
                          }))
                        }
                        ariaLabel="Default workflow token permissions"
                        fullWidth
                        className="mt-1 max-w-xs"
                      />
                    </div>

                    <div>
                      <label
                        htmlFor="actions-artifact-retention"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Artifact and log retention (days)
                      </label>
                      <input
                        id="actions-artifact-retention"
                        type="number"
                        min={1}
                        max={400}
                        value={actionsDraft.artifactRetentionDays}
                        onChange={(e) =>
                          setActionsDraft((prev) => ({
                            ...prev,
                            artifactRetentionDays: Number(e.target.value) || 1,
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      />
                    </div>

                    <div>
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isActionsDirty}
                      >
                        Save
                      </Button>
                    </div>
                  </form>
                </Panel>
              )}

              {/* Webhooks */}
              {section === "webhooks" && (
                <WebhooksSettingsPanel
                  client={client}
                  repoId={orgFullPath}
                  onError={setError}
                  onStatus={setStatusMsg}
                />
              )}

              {/* Packages */}
              {section === "packages" && (
                <Panel title="Package Registry Policies">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      const next = { ...packagesDraft };
                      void persistOrgSettingsSection(
                        "packages",
                        next,
                        () => setPackagesSaved(next),
                        "Saved organization package policies.",
                      );
                    }}
                    className="max-w-xl space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="packages-default-visibility"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default package visibility
                      </label>
                      <SelectMenu
                        id="packages-default-visibility"
                        value={packagesDraft.defaultVisibility}
                        options={VISIBILITY_OPTIONS}
                        onChange={(nextValue) =>
                          setPackagesDraft((prev) => ({
                            ...prev,
                            defaultVisibility: nextValue,
                          }))
                        }
                        ariaLabel="Default package visibility"
                        fullWidth
                        className="mt-1 max-w-xs"
                      />
                    </div>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={packagesDraft.inheritRepoAccess}
                        onChange={(e) =>
                          setPackagesDraft((prev) => ({
                            ...prev,
                            inheritRepoAccess: e.target.checked,
                          }))
                        }
                      />
                      Inherit access permissions from source repository
                    </label>

                    <label className="flex items-center gap-2 text-xs text-text-primary">
                      <input
                        type="checkbox"
                        checked={packagesDraft.allowPublicPublishing}
                        onChange={(e) =>
                          setPackagesDraft((prev) => ({
                            ...prev,
                            allowPublicPublishing: e.target.checked,
                          }))
                        }
                      />
                      Allow publishing public container and package artifacts
                    </label>

                    <div>
                      <Button
                        type="submit"
                        variant="primary"
                        size="sm"
                        disabled={!isPackagesDirty}
                      >
                        Save
                      </Button>
                    </div>
                  </form>
                </Panel>
              )}

              {/* Authentication security */}
              {section === "auth-security" && (
                <div className="space-y-4">
                  <Panel title="Authentication Requirements">
                    <form
                      onSubmit={(e) => {
                        e.preventDefault();
                        const next = { ...authSecurityDraft };
                        void persistOrgSettingsSection(
                          "auth_security",
                          next,
                          () => setAuthSecuritySaved(next),
                          "Saved authentication security settings.",
                        );
                      }}
                      className="max-w-xl space-y-4"
                    >
                      <label className="flex items-center gap-2 text-xs text-text-primary">
                        <input
                          type="checkbox"
                          checked={authSecurityDraft.requireTwoFactor}
                          onChange={(e) =>
                            setAuthSecurityDraft((prev) => ({
                              ...prev,
                              requireTwoFactor: e.target.checked,
                            }))
                          }
                        />
                        Require two-factor authentication for all organization members
                      </label>

                      <label className="flex items-center gap-2 text-xs text-text-primary">
                        <input
                          type="checkbox"
                          checked={authSecurityDraft.requirePasskeyOrSso}
                          onChange={(e) =>
                            setAuthSecurityDraft((prev) => ({
                              ...prev,
                              requirePasskeyOrSso: e.target.checked,
                            }))
                          }
                        />
                        Enforce SSO or WebAuthn passkey authentication
                      </label>

                      <div>
                        <label
                          htmlFor="auth-session-timeout"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Session lifetime (hours)
                        </label>
                        <input
                          id="auth-session-timeout"
                          type="number"
                          min={1}
                          max={720}
                          value={authSecurityDraft.sessionTimeoutHours}
                          onChange={(e) =>
                            setAuthSecurityDraft((prev) => ({
                              ...prev,
                              sessionTimeoutHours: Number(e.target.value) || 1,
                            }))
                          }
                          className={`${INPUT_CLASS} max-w-xs`}
                        />
                      </div>

                      <div>
                        <Button
                          type="submit"
                          variant="primary"
                          size="sm"
                          disabled={!isAuthSecurityDirty}
                        >
                          Save
                        </Button>
                      </div>
                    </form>
                  </Panel>

                  <EnterpriseSSOSettingsPanel
                    client={client}
                    onError={setError}
                    onStatus={setStatusMsg}
                  />
                </div>
              )}

              {/* Secrets and variables */}
              {section === "secrets" && (
                <div className="space-y-4">
                  <Panel title="Organization Secrets & Variables">
                    <form
                      onSubmit={(e) => {
                        e.preventDefault();
                        const rawName = secretsDraft.newSecretName.trim();
                        const rawValue = secretsDraft.newSecretValue;
                        const hasName = rawName.length > 0;
                        const hasValue = rawValue.trim().length > 0;
                        if (hasName && !hasValue) {
                          setStatusMsg(null);
                          setError("Secret value is required when adding a secret.");
                          return;
                        }
                        if (!hasName && hasValue) {
                          setStatusMsg(null);
                          setError("Secret name is required when adding a secret.");
                          return;
                        }
                        const normalizedName = hasName
                          ? rawName.toUpperCase().replace(/[^A-Z0-9_]/g, "_")
                          : "";
                        if (hasName && !/^[A-Z_][A-Z0-9_]*$/.test(normalizedName)) {
                          setStatusMsg(null);
                          setError("Secret name must start with a letter or underscore and contain only letters, digits, and underscores.");
                          return;
                        }
                        const policyChanged =
                          secretsDraft.accessPolicy !== secretsSaved.accessPolicy;
                        if (!hasName && !policyChanged) {
                          return;
                        }

                        void (async () => {
                          setError(null);
                          setStatusMsg(null);
                          try {
                            let nextSecrets = orgSecrets;
                            if (hasName) {
                              if (typeof client.upsertOrgSecret !== "function") {
                                throw new Error("Organization secrets API is unavailable.");
                              }
                              const saved = await client.upsertOrgSecret(
                                orgFullPath,
                                normalizedName,
                                rawValue,
                              );
                              nextSecrets = [
                                { name: saved.name, updatedAt: saved.updated_at },
                                ...orgSecrets.filter((s) => s.name !== saved.name),
                              ];
                              setOrgSecrets(nextSecrets);
                            }
                            if (policyChanged) {
                              const updated = await client.updateOrgProfile(orgFullPath, {
                                settings: {
                                  secrets: { accessPolicy: secretsDraft.accessPolicy },
                                },
                              });
                              setProfile(updated);
                            }
                            const cleared: SecretsPolicyFormState = {
                              accessPolicy: secretsDraft.accessPolicy,
                              newSecretName: "",
                              newSecretValue: "",
                            };
                            setSecretsSaved(cleared);
                            setSecretsDraft(cleared);
                            setStatusMsg("Saved secrets and variables settings.");
                          } catch (err) {
                            setError(
                              err instanceof Error
                                ? err.message
                                : "Failed to save secrets and variables settings.",
                            );
                          }
                        })();
                      }}
                      className="max-w-xl space-y-4"
                    >
                      <div>
                        <label
                          htmlFor="secrets-access-policy"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Repository access policy
                        </label>
                        <SelectMenu
                          id="secrets-access-policy"
                          value={secretsDraft.accessPolicy}
                          options={SECRETS_ACCESS_POLICY_OPTIONS}
                          onChange={(nextValue) =>
                            setSecretsDraft((prev) => ({
                              ...prev,
                              accessPolicy: nextValue,
                            }))
                          }
                          ariaLabel="Repository access policy"
                          fullWidth
                          className="mt-1 max-w-xs"
                        />
                      </div>

                      <div className="grid gap-3 sm:grid-cols-2">
                        <div>
                          <label
                            htmlFor="org-secret-name"
                            className="block text-xs font-semibold text-text-primary"
                          >
                            Secret name
                          </label>
                          <input
                            id="org-secret-name"
                            type="text"
                            value={secretsDraft.newSecretName}
                            onChange={(e) =>
                              setSecretsDraft((prev) => ({
                                ...prev,
                                newSecretName: e.target.value,
                              }))
                            }
                            placeholder="DEPLOY_TOKEN"
                            className={INPUT_CLASS}
                          />
                        </div>
                        <div>
                          <label
                            htmlFor="org-secret-value"
                            className="block text-xs font-semibold text-text-primary"
                          >
                            Secret value
                          </label>
                          <input
                            id="org-secret-value"
                            type="password"
                            value={secretsDraft.newSecretValue}
                            onChange={(e) =>
                              setSecretsDraft((prev) => ({
                                ...prev,
                                newSecretValue: e.target.value,
                              }))
                            }
                            placeholder="••••••••"
                            className={INPUT_CLASS}
                          />
                        </div>
                      </div>

                      <div>
                        <Button
                          type="submit"
                          variant="primary"
                          size="sm"
                          disabled={!isSecretsDirty}
                        >
                          Save
                        </Button>
                      </div>
                    </form>
                  </Panel>

                  {orgSecrets.length > 0 && (
                    <Panel title={`Configured Secrets (${orgSecrets.length})`}>
                      <ul className="divide-y divide-border-subtle">
                        {orgSecrets.map((s) => (
                          <li
                            key={s.name}
                            className="flex items-center justify-between py-2 first:pt-0 last:pb-0"
                          >
                            <span className="font-mono text-xs font-semibold text-text-primary">
                              {s.name}
                            </span>
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => {
                                void (async () => {
                                  setError(null);
                                  setStatusMsg(null);
                                  try {
                                    if (typeof client.deleteOrgSecret !== "function") {
                                      throw new Error("Organization secrets API is unavailable.");
                                    }
                                    await client.deleteOrgSecret(orgFullPath, s.name);
                                    setOrgSecrets((prev) =>
                                      prev.filter((item) => item.name !== s.name),
                                    );
                                    setStatusMsg(`Deleted secret ${s.name}.`);
                                  } catch (err) {
                                    setError(
                                      err instanceof Error
                                        ? err.message
                                        : `Failed to delete secret ${s.name}.`,
                                    );
                                  }
                                })();
                              }}
                            >
                              Delete
                            </Button>
                          </li>
                        ))}
                      </ul>
                    </Panel>
                  )}
                </div>
              )}
            </>
          )}
    </SettingsShellLayout>
  );
}

export default OrgSettingsPage;
