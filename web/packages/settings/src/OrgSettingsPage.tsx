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
  Avatar,
  AvatarUploader,
  Badge,
  Button,
  EmptyState,
  Panel,
  ResponsiveDrawer,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type OrgInvitation,
  type OrgMemberView,
  type OrgRole,
  type OrganizationView,
  type StravinApiClient,
  type UserOrgSummary,
} from "@stravin/ui";
import {
  EnterpriseSSOSettingsPanel,
  WebhooksSettingsPanel,
} from "./Wave4SettingsPanels";

export type OrgSettingsSection =
  | "general"
  | "policies"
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

const ALL_SECTIONS: NavItem[] = NAV_GROUPS.flatMap((g) => g.items);

const ORG_ROLES: { role: OrgRole; summary: string }[] = [
  { role: "owner", summary: "Full administrative access including billing, security, and org deletion." },
  { role: "admin", summary: "Manage organization settings, teams, members, and repositories." },
  { role: "maintainer", summary: "Manage repositories and branches without destructive admin actions." },
  { role: "write", summary: "Push code, open and merge pull requests across accessible repos." },
  { role: "read", summary: "Clone and pull repositories, view pull requests and runs." },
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
  return {
    display_name: profile?.display_name ?? fallbackOrg,
    public_email: "",
    description: profile?.description ?? "",
    website_url: profile?.website_url ?? "",
    social_1: "",
    social_2: "",
    social_3: "",
    social_4: "",
    location: profile?.location ?? "",
    billing_email: "",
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
  const [drawerOpen, setDrawerOpen] = useState(false);

  // Organization & context data
  const [profile, setProfile] = useState<OrganizationView | null>(null);
  useDocumentTitle(
    formatDocumentTitle(profile?.display_name?.trim() || org, "Organization Settings"),
  );
  const [userOrgs, setUserOrgs] = useState<UserOrgSummary[]>([]);
  const [members, setMembers] = useState<OrgMemberView[]>([]);
  const [invitations, setInvitations] = useState<OrgInvitation[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  // Context switcher popover state
  const [contextMenuOpen, setContextMenuOpen] = useState(false);
  const [contextFilter, setContextFilter] = useState("");
  const contextMenuRef = useRef<HTMLDivElement>(null);
  const contextSearchRef = useRef<HTMLInputElement>(null);

  // General form (dirty-tracked)
  const [generalSaved, setGeneralSaved] = useState<GeneralFormState>(() =>
    generalFromOrg(null, org),
  );
  const [generalDraft, setGeneralDraft] = useState<GeneralFormState>(() =>
    generalFromOrg(null, org),
  );
  const [savingGeneral, setSavingGeneral] = useState(false);

  // Policies form (dirty-tracked)
  const [policiesSaved, setPoliciesSaved] = useState<PoliciesFormState>({
    defaultMemberVisibility: "private",
    allowPublicRepos: true,
    requireCommitSigning: false,
  });
  const [policiesDraft, setPoliciesDraft] = useState<PoliciesFormState>(policiesSaved);

  // Org roles form (dirty-tracked)
  const [orgRolesSaved, setOrgRolesSaved] = useState<OrgRolesFormState>({
    defaultInviteRole: "read",
    allowCustomOrgRoles: true,
  });
  const [orgRolesDraft, setOrgRolesDraft] = useState<OrgRolesFormState>(orgRolesSaved);

  // Repo roles form (dirty-tracked)
  const [repoRolesSaved, setRepoRolesSaved] = useState<RepoRolesFormState>({
    basePermission: "read",
    allowCustomRepoRoles: true,
  });
  const [repoRolesDraft, setRepoRolesDraft] = useState<RepoRolesFormState>(repoRolesSaved);

  // Member privileges form (dirty-tracked)
  const [privilegesSaved, setPrivilegesSaved] = useState<MemberPrivilegesFormState>({
    allowPublicRepoCreation: false,
    allowPrivateRepoCreation: true,
    allowPrivateForking: true,
    allowRepoDeletion: false,
  });
  const [privilegesDraft, setPrivilegesDraft] =
    useState<MemberPrivilegesFormState>(privilegesSaved);

  // Members & invitations actions
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<OrgRole>("read");
  const [memberBusyId, setMemberBusyId] = useState<string | null>(null);

  // Repository defaults form (dirty-tracked)
  const [repoDefaultsSaved, setRepoDefaultsSaved] = useState<RepoDefaultsFormState>({
    defaultBranch: "main",
    defaultVisibility: "private",
    autoDeleteHeadBranches: true,
    requireLinearHistory: false,
  });
  const [repoDefaultsDraft, setRepoDefaultsDraft] =
    useState<RepoDefaultsFormState>(repoDefaultsSaved);

  // Actions policy form (dirty-tracked)
  const [actionsSaved, setActionsSaved] = useState<ActionsPolicyFormState>({
    actionsPolicy: "all",
    defaultTokenPermissions: "read",
    artifactRetentionDays: 30,
  });
  const [actionsDraft, setActionsDraft] = useState<ActionsPolicyFormState>(actionsSaved);

  // Packages policy form (dirty-tracked)
  const [packagesSaved, setPackagesSaved] = useState<PackagesPolicyFormState>({
    defaultVisibility: "private",
    inheritRepoAccess: true,
    allowPublicPublishing: false,
  });
  const [packagesDraft, setPackagesDraft] = useState<PackagesPolicyFormState>(packagesSaved);

  // Auth security form (dirty-tracked)
  const [authSecuritySaved, setAuthSecuritySaved] = useState<AuthSecurityFormState>({
    requireTwoFactor: true,
    requirePasskeyOrSso: false,
    sessionTimeoutHours: 24,
  });
  const [authSecurityDraft, setAuthSecurityDraft] =
    useState<AuthSecurityFormState>(authSecuritySaved);

  // Secrets & variables form (dirty-tracked)
  const [secretsSaved, setSecretsSaved] = useState<SecretsPolicyFormState>({
    accessPolicy: "private",
    newSecretName: "",
    newSecretValue: "",
  });
  const [secretsDraft, setSecretsDraft] = useState<SecretsPolicyFormState>(secretsSaved);
  const [orgSecrets, setOrgSecrets] = useState<{ name: string; updatedAt: string }[]>([]);

  const orgFullPath = profile?.full_path || profile?.slug || org;
  const orgDisplayName = profile?.display_name || profile?.slug || org;
  const orgDescription = profile?.description?.trim();

  const navigateTo = useCallback(
    (path: string) => {
      if (onNavigate) {
        onNavigate(path);
        return;
      }
      if (typeof window !== "undefined") {
        window.history.pushState(null, "", path);
        window.dispatchEvent(new PopStateEvent("popstate"));
      }
    },
    [onNavigate],
  );

  // Load org profile, user's organizations (for context switcher), members, and invitations
  useEffect(() => {
    if (!session.authenticated) {
      setLoading(false);
      return;
    }
    let active = true;
    setLoading(true);
    setError(null);

    const loadAll = async () => {
      try {
        const [orgData, orgsList] = await Promise.all([
          client.getOrgProfile(org),
          session.username && typeof client.getUserOrgs === "function"
            ? client.getUserOrgs(session.username).catch(() => [])
            : Promise.resolve([]),
        ]);
        if (!active) return;
        setProfile(orgData);
        setUserOrgs(orgsList);
        const initialGeneral = generalFromOrg(orgData, org);
        setGeneralSaved(initialGeneral);
        setGeneralDraft(initialGeneral);

        const [memberList, invitationList] = await Promise.all([
          typeof client.listOrgMembers === "function"
            ? client.listOrgMembers(orgData.full_path || orgData.slug || org).catch(() => [])
            : Promise.resolve([]),
          typeof client.listOrgInvitations === "function"
            ? client.listOrgInvitations(orgData.full_path || orgData.slug || org).catch(() => [])
            : Promise.resolve([]),
        ]);
        if (!active) return;
        setMembers(memberList);
        setInvitations(invitationList);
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
  }, [client, org, session.authenticated, session.username]);

  // Close context switcher on outside click or Escape
  useEffect(() => {
    if (!contextMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        contextMenuRef.current &&
        !contextMenuRef.current.contains(e.target as Node)
      ) {
        setContextMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setContextMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [contextMenuOpen]);

  useEffect(() => {
    if (contextMenuOpen) {
      contextSearchRef.current?.focus();
    } else {
      setContextFilter("");
    }
  }, [contextMenuOpen]);

  // Build searchable context list: personal account + organizations
  const contextEntries = useMemo(() => {
    const entries: {
      id: string;
      kind: "user" | "org";
      label: string;
      sublabel?: string;
      avatarUrl?: string;
      seed: string;
      path: string;
      active: boolean;
    }[] = [];

    if (session.username) {
      entries.push({
        id: `user:${session.username}`,
        kind: "user",
        label: session.username,
        sublabel: "Personal account",
        avatarUrl: session.avatar_url,
        seed: session.username,
        path: "/settings",
        active: false,
      });
    }

    const seenOrgs = new Set<string>();
    for (const item of userOrgs) {
      const slugKey = item.slug.toLowerCase();
      if (seenOrgs.has(slugKey)) continue;
      seenOrgs.add(slugKey);
      entries.push({
        id: `org:${item.slug}`,
        kind: "org",
        label: item.slug,
        sublabel: item.display_name !== item.slug ? item.display_name : undefined,
        avatarUrl: item.avatar_url,
        seed: item.slug,
        path: buildOrgSettingsPath(item.slug),
        active: item.slug.toLowerCase() === orgFullPath.toLowerCase(),
      });
    }

    if (!seenOrgs.has(orgFullPath.toLowerCase())) {
      entries.push({
        id: `org:${orgFullPath}`,
        kind: "org",
        label: orgFullPath,
        sublabel: orgDisplayName !== orgFullPath ? orgDisplayName : undefined,
        avatarUrl: profile?.avatar_url,
        seed: orgFullPath,
        path: buildOrgSettingsPath(orgFullPath),
        active: true,
      });
    }

    const q = contextFilter.trim().toLowerCase();
    if (!q) return entries;
    return entries.filter(
      (entry) =>
        entry.label.toLowerCase().includes(q) ||
        (entry.sublabel?.toLowerCase().includes(q) ?? false),
    );
  }, [
    contextFilter,
    orgDisplayName,
    orgFullPath,
    profile?.avatar_url,
    session.avatar_url,
    session.username,
    userOrgs,
  ]);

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

  const handleSaveGeneral = async (event: FormEvent) => {
    event.preventDefault();
    if (!isGeneralDirty) return;
    setSavingGeneral(true);
    setError(null);
    setStatusMsg(null);
    try {
      const updated = await client.updateOrgProfile(orgFullPath, {
        display_name: generalDraft.display_name.trim(),
        description: generalDraft.description.trim(),
        location: generalDraft.location.trim(),
        website_url: generalDraft.website_url.trim(),
        verified_domain: generalDraft.verified_domain.trim(),
      });
      setProfile(updated);
      const nextSaved: GeneralFormState = {
        ...generalDraft,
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

  const activeSectionMeta =
    ALL_SECTIONS.find((item) => item.id === section) ?? ALL_SECTIONS[0]!;

  const sidebarNav = (
    <nav aria-label="Organization settings navigation" className="space-y-1">
      {NAV_GROUPS.map((group, idx) => (
        <div
          key={group.label ?? `group-${idx}`}
          className={idx > 0 ? "mt-3 border-t border-border-subtle pt-3" : ""}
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

  const orgBasePath = `/${encodePathSegments(orgFullPath)}`;
  const orgTabs = [
    { id: "overview", label: "Overview", path: orgBasePath },
    { id: "repositories", label: "Repositories", path: `${orgBasePath}?tab=repositories` },
    { id: "pulls", label: "Pull Requests", path: `${orgBasePath}?tab=pulls` },
    { id: "people", label: "People", path: `${orgBasePath}?tab=people` },
    { id: "teams", label: "Teams", path: `${orgBasePath}?tab=teams` },
    { id: "settings", label: "Settings", path: buildOrgSettingsPath(orgFullPath) },
  ] as const;

  return (
    <div className="w-full space-y-4">
      {/* Organization Settings Header + Context Switcher */}
      <header className="space-y-2 pb-1">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex min-w-0 items-center gap-3">
            <Avatar
              kind="org"
              name={orgDisplayName}
              seed={orgFullPath}
              src={profile?.avatar_url}
              alt={`${orgDisplayName} avatar`}
              size="md"
            />
            <div className="min-w-0">
              <h1 className="truncate font-display text-lg font-semibold leading-tight text-text-primary">
                {orgDisplayName}
              </h1>
              <p className="text-xs text-text-muted">Organization</p>
            </div>
          </div>

          <div className="relative" ref={contextMenuRef}>
          <button
            type="button"
            aria-haspopup="dialog"
            aria-expanded={contextMenuOpen}
            onClick={() => setContextMenuOpen((prev) => !prev)}
            className="inline-flex cursor-pointer items-center gap-2 rounded-md border border-border-subtle bg-surface px-3 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated"
          >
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
              className="h-3.5 w-3.5 text-text-muted"
            >
              <path d="M2.5 5.5h11M10.5 2.75 13.5 5.5l-3 2.75M13.5 10.5h-11M5.5 7.75 2.5 10.5l3 2.75" />
            </svg>
            <span>Switch settings context</span>
            <svg
              width="12"
              height="12"
              viewBox="0 0 16 16"
              fill="currentColor"
              aria-hidden="true"
              className="h-3 w-3 text-text-muted"
            >
              <path d="M4.5 6.5 8 10l3.5-3.5H4.5Z" />
            </svg>
          </button>

          {contextMenuOpen && (
            <div
              role="dialog"
              aria-label="Select settings context"
              className="absolute right-0 z-30 mt-2 w-72 overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-xl"
            >
              <div className="flex items-center justify-between border-b border-border-subtle px-3 py-2.5">
                <span className="text-xs font-semibold text-text-primary">
                  Select settings context
                </span>
                <button
                  type="button"
                  aria-label="Close settings context menu"
                  onClick={() => setContextMenuOpen(false)}
                  className="cursor-pointer rounded p-0.5 text-text-muted hover:bg-surface-elevated hover:text-text-primary"
                >
                  <svg
                    width="14"
                    height="14"
                    viewBox="0 0 16 16"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinecap="round"
                    aria-hidden="true"
                  >
                    <path d="M4 4l8 8M12 4l-8 8" />
                  </svg>
                </button>
              </div>

              <div className="border-b border-border-subtle p-2.5">
                <div className="relative flex items-center">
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
                    className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-text-muted"
                  >
                    <circle cx="7" cy="7" r="4.5" />
                    <path d="m10.5 10.5 3 3" />
                  </svg>
                  <input
                    ref={contextSearchRef}
                    type="search"
                    value={contextFilter}
                    onChange={(e) => setContextFilter(e.target.value)}
                    placeholder="Filter settings context"
                    aria-label="Filter settings context"
                    className="w-full rounded-md border border-border-subtle bg-canvas py-1.5 pl-8 pr-2.5 text-xs text-text-primary outline-none focus:border-link"
                  />
                </div>
              </div>

              <ul
                role="listbox"
                aria-label="Settings contexts"
                className="max-h-64 overflow-y-auto p-1.5"
              >
                {contextEntries.length === 0 ? (
                  <li className="px-2.5 py-3 text-center text-xs text-text-muted">
                    No matching contexts
                  </li>
                ) : (
                  contextEntries.map((entry) => (
                    <li key={entry.id}>
                      <button
                        type="button"
                        role="option"
                        aria-selected={entry.active}
                        onClick={() => {
                          setContextMenuOpen(false);
                          navigateTo(entry.path);
                        }}
                        className={`flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-xs transition-colors ${
                          entry.active
                            ? "bg-surface-elevated font-semibold text-text-primary"
                            : "text-text-primary hover:bg-surface-elevated/70"
                        }`}
                      >
                        <Avatar
                          kind={entry.kind}
                          name={entry.label}
                          seed={entry.seed}
                          src={entry.avatarUrl}
                          size="xs"
                        />
                        <span className="min-w-0 flex-1 truncate">
                          <span className="block truncate">{entry.label}</span>
                          {entry.sublabel && (
                            <span className="block truncate text-[11px] font-normal text-text-muted">
                              {entry.sublabel}
                            </span>
                          )}
                        </span>
                      </button>
                    </li>
                  ))
                )}
              </ul>
            </div>
          )}
          </div>
        </div>
        {orgDescription && (
          <p className="text-sm text-text-secondary">{orgDescription}</p>
        )}
      </header>

      {/* Organization Tab Bar */}
      <nav
        aria-label="Organization sections"
        className="flex items-center gap-1 overflow-x-auto border-b border-border-subtle"
      >
        {orgTabs.map((item) => {
          const active = item.id === "settings";
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => {
                if (!active) navigateTo(item.path);
              }}
              aria-current={active ? "page" : undefined}
              className={`inline-flex shrink-0 cursor-pointer items-center gap-2 border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                active
                  ? "border-strata-teal text-text-primary"
                  : "border-transparent text-text-muted hover:text-text-primary"
              }`}
            >
              {item.label}
            </button>
          );
        })}
      </nav>

      {/* Mobile section picker */}
      <div className="flex items-center justify-between lg:hidden">
        <Button size="sm" variant="ghost" onClick={() => setDrawerOpen(true)}>
          Section: {activeSectionMeta.label} ▾
        </Button>
      </div>

      <ResponsiveDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        title="Organization settings"
      >
        {sidebarNav}
      </ResponsiveDrawer>

      {/* Main 2-column layout: w-60 sidebar + full-width left-aligned content */}
      <div className="flex flex-col gap-6 lg:flex-row lg:items-start">
        <aside className="hidden w-60 shrink-0 lg:block">
          <div className="sticky top-4">{sidebarNav}</div>
        </aside>

        <div className="min-w-0 flex-1 space-y-6">
          <div className="border-b border-border-subtle pb-3">
            <h2 className="font-display text-xl font-semibold text-text-primary">
              {activeSectionMeta.label}
            </h2>
          </div>

          {error && (
            <p
              role="alert"
              className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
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
                      kind="org"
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
                    className="space-y-4"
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
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Description
                      </label>
                      <textarea
                        id="org-description"
                        rows={2}
                        value={generalDraft.description}
                        onChange={(e) =>
                          setGeneralDraft((prev) => ({
                            ...prev,
                            description: e.target.value,
                          }))
                        }
                        className={INPUT_CLASS}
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
                </div>
              )}

              {/* Policies */}
              {section === "policies" && (
                <Panel title="Organization Policies">
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      setPoliciesSaved(policiesDraft);
                      setStatusMsg("Saved organization policies.");
                    }}
                    className="space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="policy-member-visibility"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default membership visibility
                      </label>
                      <select
                        id="policy-member-visibility"
                        value={policiesDraft.defaultMemberVisibility}
                        onChange={(e) =>
                          setPoliciesDraft((prev) => ({
                            ...prev,
                            defaultMemberVisibility: e.target.value as "public" | "private",
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      >
                        <option value="private">Private</option>
                        <option value="public">Public</option>
                      </select>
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
                        setOrgRolesSaved(orgRolesDraft);
                        setStatusMsg("Saved organization role settings.");
                      }}
                      className="space-y-4"
                    >
                      <div>
                        <label
                          htmlFor="org-default-invite-role"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Default role for new invitations
                        </label>
                        <select
                          id="org-default-invite-role"
                          value={orgRolesDraft.defaultInviteRole}
                          onChange={(e) =>
                            setOrgRolesDraft((prev) => ({
                              ...prev,
                              defaultInviteRole: e.target.value as OrgRole,
                            }))
                          }
                          className={`${INPUT_CLASS} max-w-xs`}
                        >
                          {ORG_ROLES.map((r) => (
                            <option key={r.role} value={r.role}>
                              {r.role}
                            </option>
                          ))}
                        </select>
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
                      setRepoRolesSaved(repoRolesDraft);
                      setStatusMsg("Saved repository role settings.");
                    }}
                    className="space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="repo-base-permission"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Base permissions for organization members
                      </label>
                      <select
                        id="repo-base-permission"
                        value={repoRolesDraft.basePermission}
                        onChange={(e) =>
                          setRepoRolesDraft((prev) => ({
                            ...prev,
                            basePermission: e.target.value as RepoRolesFormState["basePermission"],
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      >
                        <option value="none">No permission</option>
                        <option value="read">Read</option>
                        <option value="triage">Triage</option>
                        <option value="write">Write</option>
                        <option value="maintain">Maintain</option>
                      </select>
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
                      setPrivilegesSaved(privilegesDraft);
                      setStatusMsg("Saved member privileges.");
                    }}
                    className="space-y-3"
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
                      className="flex flex-wrap items-end gap-3"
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
                        <select
                          id="invite-member-role"
                          value={inviteRole}
                          onChange={(e) => setInviteRole(e.target.value as OrgRole)}
                          className={INPUT_CLASS}
                        >
                          {ORG_ROLES.map((r) => (
                            <option key={r.role} value={r.role}>
                              {r.role}
                            </option>
                          ))}
                        </select>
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
                    {members.length === 0 ? (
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
                              <select
                                aria-label={`Role for ${member.username}`}
                                value={member.role ?? "read"}
                                disabled={memberBusyId === member.username}
                                onChange={(e) =>
                                  void handleUpdateMemberRole(
                                    member.username,
                                    e.target.value as OrgRole,
                                  )
                                }
                                className="rounded-md border border-border-subtle bg-canvas px-2 py-1 text-xs text-text-primary"
                              >
                                {ORG_ROLES.map((r) => (
                                  <option key={r.role} value={r.role}>
                                    {r.role}
                                  </option>
                                ))}
                              </select>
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
                    {invitations.length === 0 ? (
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
                      setRepoDefaultsSaved(repoDefaultsDraft);
                      setStatusMsg("Saved repository default settings.");
                    }}
                    className="space-y-4"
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
                      <select
                        id="repo-default-visibility"
                        value={repoDefaultsDraft.defaultVisibility}
                        onChange={(e) =>
                          setRepoDefaultsDraft((prev) => ({
                            ...prev,
                            defaultVisibility: e.target
                              .value as RepoDefaultsFormState["defaultVisibility"],
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      >
                        <option value="private">Private</option>
                        <option value="internal">Internal</option>
                        <option value="public">Public</option>
                      </select>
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
                      setActionsSaved(actionsDraft);
                      setStatusMsg("Saved organization Actions settings.");
                    }}
                    className="space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="actions-policy"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Workflow execution policy
                      </label>
                      <select
                        id="actions-policy"
                        value={actionsDraft.actionsPolicy}
                        onChange={(e) =>
                          setActionsDraft((prev) => ({
                            ...prev,
                            actionsPolicy: e.target
                              .value as ActionsPolicyFormState["actionsPolicy"],
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      >
                        <option value="all">Allow all actions and reusable workflows</option>
                        <option value="local_only">Allow local organization actions only</option>
                        <option value="disabled">Disable Actions across organization</option>
                      </select>
                    </div>

                    <div>
                      <label
                        htmlFor="actions-token-permissions"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default workflow token permissions
                      </label>
                      <select
                        id="actions-token-permissions"
                        value={actionsDraft.defaultTokenPermissions}
                        onChange={(e) =>
                          setActionsDraft((prev) => ({
                            ...prev,
                            defaultTokenPermissions: e.target.value as "read" | "write",
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      >
                        <option value="read">Read repository contents and packages</option>
                        <option value="write">Read and write permissions</option>
                      </select>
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
                      setPackagesSaved(packagesDraft);
                      setStatusMsg("Saved organization package policies.");
                    }}
                    className="space-y-4"
                  >
                    <div>
                      <label
                        htmlFor="packages-default-visibility"
                        className="block text-xs font-semibold text-text-primary"
                      >
                        Default package visibility
                      </label>
                      <select
                        id="packages-default-visibility"
                        value={packagesDraft.defaultVisibility}
                        onChange={(e) =>
                          setPackagesDraft((prev) => ({
                            ...prev,
                            defaultVisibility: e.target
                              .value as PackagesPolicyFormState["defaultVisibility"],
                          }))
                        }
                        className={`${INPUT_CLASS} max-w-xs`}
                      >
                        <option value="private">Private</option>
                        <option value="internal">Internal</option>
                        <option value="public">Public</option>
                      </select>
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
                        setAuthSecuritySaved(authSecurityDraft);
                        setStatusMsg("Saved authentication security settings.");
                      }}
                      className="space-y-4"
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
                        const name = secretsDraft.newSecretName.trim().toUpperCase();
                        if (name && secretsDraft.newSecretValue.trim()) {
                          setOrgSecrets((prev) => [
                            { name, updatedAt: new Date().toISOString() },
                            ...prev.filter((s) => s.name !== name),
                          ]);
                        }
                        const cleared: SecretsPolicyFormState = {
                          accessPolicy: secretsDraft.accessPolicy,
                          newSecretName: "",
                          newSecretValue: "",
                        };
                        setSecretsSaved(cleared);
                        setSecretsDraft(cleared);
                        setStatusMsg("Saved secrets and variables settings.");
                      }}
                      className="space-y-4"
                    >
                      <div>
                        <label
                          htmlFor="secrets-access-policy"
                          className="block text-xs font-semibold text-text-primary"
                        >
                          Repository access policy
                        </label>
                        <select
                          id="secrets-access-policy"
                          value={secretsDraft.accessPolicy}
                          onChange={(e) =>
                            setSecretsDraft((prev) => ({
                              ...prev,
                              accessPolicy: e.target
                                .value as SecretsPolicyFormState["accessPolicy"],
                            }))
                          }
                          className={`${INPUT_CLASS} max-w-xs`}
                        >
                          <option value="private">Private repositories only</option>
                          <option value="all">All repositories</option>
                          <option value="selected">Selected repositories</option>
                        </select>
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
                              onClick={() =>
                                setOrgSecrets((prev) =>
                                  prev.filter((item) => item.name !== s.name),
                                )
                              }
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
        </div>
      </div>
    </div>
  );
}

export default OrgSettingsPage;
