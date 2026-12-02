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
  Badge,
  Button,
  EmptyState,
  Panel,
  ResponsiveDrawer,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type OrgMemberView,
  type OrgRole,
  type OrgTeamView,
  type RepositoryItem,
  type TeamRoleBinding,
} from "@stravin/ui";

export type TeamSettingsSection =
  | "general"
  | "members"
  | "repositories"
  | "code-review"
  | "notifications"
  | "danger-zone";

export interface TeamSettingsPageProps {
  org: string;
  team: string;
  initialSection?: TeamSettingsSection;
  onNavigate?: (path: string) => void;
}

interface SidebarItem {
  id: TeamSettingsSection;
  label: string;
  description: string;
}

interface SidebarGroup {
  id: string;
  label?: string;
  items: SidebarItem[];
}

const SIDEBAR_GROUPS: SidebarGroup[] = [
  {
    id: "top",
    items: [
      {
        id: "general",
        label: "General",
        description: "Team name, description, visibility, and parent team hierarchy.",
      },
    ],
  },
  {
    id: "access",
    label: "Access",
    items: [
      {
        id: "members",
        label: "Members",
        description: "Manage team members and maintainer roles.",
      },
      {
        id: "repositories",
        label: "Repositories",
        description: "Repositories accessible by this team and their permission levels.",
      },
    ],
  },
  {
    id: "review-notifications",
    label: "Code review & notifications",
    items: [
      {
        id: "code-review",
        label: "Code review",
        description: "Configure automatic pull request review assignment for this team.",
      },
      {
        id: "notifications",
        label: "Notifications",
        description: "Team mention, review request, and digest notification defaults.",
      },
    ],
  },
  {
    id: "danger",
    label: "Danger Zone",
    items: [
      {
        id: "danger-zone",
        label: "Danger Zone",
        description: "Leave this team or permanently delete it.",
      },
    ],
  },
];

const ALL_SECTIONS: SidebarItem[] = SIDEBAR_GROUPS.flatMap((g) => g.items);

type TeamVisibility = "visible" | "secret";
type TeamMemberRole = "member" | "maintainer";
type CodeReviewAlgorithm = "round_robin" | "load_balance";
type NotificationDigest = "immediate" | "daily" | "weekly" | "muted";

interface GeneralFormState {
  name: string;
  description: string;
  visibility: TeamVisibility;
  parentTeam: string;
}

interface TeamMemberEntry {
  username: string;
  displayName: string;
  role: TeamMemberRole;
}

interface CodeReviewPrefsState {
  enabled: boolean;
  algorithm: CodeReviewAlgorithm;
  teamMembersToAssign: number;
  notifyTeam: boolean;
  neverAssignCertainMembers: boolean;
}

interface TeamNotificationsState {
  teamMentions: boolean;
  reviewRequests: boolean;
  digest: NotificationDigest;
  customEmail: string;
}

const DEFAULT_CODE_REVIEW: CodeReviewPrefsState = {
  enabled: false,
  algorithm: "round_robin",
  teamMembersToAssign: 1,
  notifyTeam: true,
  neverAssignCertainMembers: false,
};

const DEFAULT_NOTIFICATIONS: TeamNotificationsState = {
  teamMentions: true,
  reviewRequests: true,
  digest: "immediate",
  customEmail: "",
};

const REPO_PERMISSION_OPTIONS: { value: OrgRole; label: string }[] = [
  { value: "read", label: "Read" },
  { value: "write", label: "Write" },
  { value: "admin", label: "Admin" },
];

function buildOrgUrl(org: string, tab?: string): string {
  const base = `/${encodePathSegments(org)}`;
  return tab ? `${base}?tab=${encodeURIComponent(tab)}` : base;
}

function buildOrgSettingsUrl(org: string): string {
  if (org.includes("/")) {
    return `/${encodePathSegments(org)}/-/org/settings`;
  }
  return `/${encodeURIComponent(org)}/-/settings`;
}

function buildTeamSettingsUrl(org: string, teamSlug: string): string {
  return `/${encodePathSegments(org)}/-/teams/${encodeURIComponent(teamSlug)}/settings`;
}

function readLocalJson<T>(key: string, fallback: T): T {
  if (typeof window === "undefined") return fallback;
  try {
    const raw = window.localStorage.getItem(key);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw);
    if (Array.isArray(fallback)) {
      return (Array.isArray(parsed) ? parsed : fallback) as T;
    }
    return { ...fallback, ...(parsed as Partial<T>) };
  } catch {
    return fallback;
  }
}

function writeLocalJson(key: string, value: unknown): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(key, JSON.stringify(value));
  } catch {
    // Ignore storage quota or private-mode restrictions.
  }
}

function SectionIcon({ id }: { id: TeamSettingsSection }) {
  const cls = "h-4 w-4 shrink-0";
  switch (id) {
    case "general":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="2.2" />
          <path d="M8 1.8v1.4M8 12.8v1.4M1.8 8h1.4M12.8 8h1.4M3.6 3.6l1 1M11.4 11.4l1 1M12.4 3.6l-1 1M4.6 11.4l-1 1" strokeLinecap="round" />
        </svg>
      );
    case "members":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="6" cy="5.5" r="2.2" />
          <path d="M2 13c0-2 1.8-3.3 4-3.3s4 1.3 4 3.3" strokeLinecap="round" />
          <circle cx="11.2" cy="6.2" r="1.7" />
          <path d="M11 9.8c1.6.2 3 1.2 3 2.9" strokeLinecap="round" />
        </svg>
      );
    case "repositories":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M3.25 2.5h9.5v11h-9.5a1 1 0 0 1-1-1v-9a1 1 0 0 1 1-1Z" strokeLinejoin="round" />
          <path d="M5.25 2.5v11M7.5 6h3.25M7.5 8.5h2.25" strokeLinecap="round" />
        </svg>
      );
    case "code-review":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="4.5" cy="3.75" r="1.5" />
          <circle cx="4.5" cy="12.25" r="1.5" />
          <circle cx="11.5" cy="12.25" r="1.5" />
          <path d="M4.5 5.25v5.5M11.5 10.75V6.5a2 2 0 0 0-2-2H8" strokeLinecap="round" strokeLinejoin="round" />
          <path d="m9.25 3.25-1.5 1.25 1.5 1.25" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "notifications":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M4.25 6.75a3.75 3.75 0 1 1 7.5 0c0 2.75 1 3.75 1.5 4.25H2.75c.5-.5 1.5-1.5 1.5-4.25Z" strokeLinejoin="round" />
          <path d="M6.5 13a1.5 1.5 0 0 0 3 0" strokeLinecap="round" />
        </svg>
      );
    case "danger-zone":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M8 2.25 14 13H2L8 2.25Z" strokeLinejoin="round" />
          <path d="M8 6.25v3.25" strokeLinecap="round" />
          <circle cx="8" cy="11.25" r="0.6" fill="currentColor" stroke="none" />
        </svg>
      );
  }
}

interface TeamContextSwitcherProps {
  org: string;
  currentTeam: string;
  teams: OrgTeamView[];
  username: string;
  onNavigate: (path: string) => void;
}

function TeamContextSwitcher({
  org,
  currentTeam,
  teams,
  username,
  onNavigate,
}: TeamContextSwitcherProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const containerRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) return;
    inputRef.current?.focus();
    const handlePointerDown = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  const normalizedQuery = query.trim().toLowerCase();

  const otherTeams = useMemo(
    () =>
      teams.filter((t) => {
        if (!normalizedQuery) return true;
        return (
          t.slug.toLowerCase().includes(normalizedQuery) ||
          t.name.toLowerCase().includes(normalizedQuery)
        );
      }),
    [normalizedQuery, teams],
  );

  const selectPath = (path: string) => {
    setOpen(false);
    setQuery("");
    onNavigate(path);
  };

  return (
    <div ref={containerRef} className="relative">
      <button
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
        className="inline-flex h-8 cursor-pointer items-center gap-2 rounded-md border border-border-subtle bg-surface px-3 text-xs font-medium text-text-primary transition-colors hover:border-accent-fg/60 hover:bg-surface-elevated focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link"
      >
        <svg
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          strokeWidth={1.5}
          aria-hidden="true"
          className="h-3.5 w-3.5 shrink-0 text-text-muted"
        >
          <path d="M2.5 5.25h10.5M10.5 2.75l2.5 2.5-2.5 2.5M13.5 10.75H3M5.5 8.25 3 10.75l2.5 2.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
        <span>Switch settings context</span>
        <span aria-hidden="true" className="text-[10px] text-text-muted">
          ▾
        </span>
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Select settings context"
          className="absolute right-0 z-40 mt-1.5 w-72 overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-xl"
        >
          <div className="flex items-center justify-between border-b border-border-subtle px-3 py-2.5">
            <span className="text-xs font-semibold text-text-primary">
              Select settings context
            </span>
            <button
              type="button"
              aria-label="Close context switcher"
              onClick={() => setOpen(false)}
              className="inline-flex h-5 w-5 cursor-pointer items-center justify-center rounded text-text-muted hover:bg-surface-elevated hover:text-text-primary"
            >
              ×
            </button>
          </div>

          <div className="border-b border-border-subtle p-2.5">
            <input
              ref={inputRef}
              type="search"
              aria-label="Search settings contexts"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Filter contexts…"
              className="w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-glacier-mint"
            />
          </div>

          <ul className="max-h-64 overflow-y-auto p-1.5" role="list">
            <li>
              <button
                type="button"
                onClick={() => selectPath("/settings")}
                className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span className="truncate font-medium">{username || "Personal account"}</span>
                <span className="text-[10px] text-text-muted">Personal</span>
              </button>
            </li>
            <li>
              <button
                type="button"
                onClick={() => selectPath(buildOrgSettingsUrl(org))}
                className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
              >
                <span className="truncate font-medium">{org}</span>
                <span className="text-[10px] text-text-muted">Organization</span>
              </button>
            </li>
            {otherTeams.map((t) => {
              const isCurrent = t.slug === currentTeam;
              return (
                <li key={t.id}>
                  <button
                    type="button"
                    onClick={() => selectPath(buildTeamSettingsUrl(org, t.slug))}
                    className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated ${
                      isCurrent ? "bg-surface-elevated/70 font-semibold" : ""
                    }`}
                  >
                    <span className="truncate">
                      {org} / {t.slug}
                    </span>
                    <span className="text-[10px] text-text-muted">Team</span>
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </div>
  );
}

export function TeamSettingsPage({
  org,
  team,
  initialSection = "general",
  onNavigate,
}: TeamSettingsPageProps) {
  const { session, client, openAuthModal } = useAuth();
  useDocumentTitle(formatDocumentTitle(`${org}/${team}`, "Team Settings"));
  const [section, setSection] = useState<TeamSettingsSection>(initialSection);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  const storagePrefix = `stravin:team-settings:${org}:${team}`;
  const generalStorageKey = `${storagePrefix}:general`;
  const membersStorageKey = `${storagePrefix}:members`;
  const codeReviewStorageKey = `${storagePrefix}:code-review`;
  const notificationsStorageKey = `${storagePrefix}:notifications`;

  const navigate = useCallback(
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

  // Loaded org context
  const [orgTeams, setOrgTeams] = useState<OrgTeamView[]>([]);
  const [orgMembers, setOrgMembers] = useState<OrgMemberView[]>([]);
  const [orgRepos, setOrgRepos] = useState<RepositoryItem[]>([]);
  const [matchedTeam, setMatchedTeam] = useState<OrgTeamView | null>(null);

  // General state (dirty-tracked)
  const defaultGeneral = useMemo<GeneralFormState>(
    () =>
      readLocalJson<GeneralFormState>(generalStorageKey, {
        name: team,
        description: "",
        visibility: "visible",
        parentTeam: "",
      }),
    [generalStorageKey, team],
  );
  const [generalForm, setGeneralForm] = useState<GeneralFormState>(defaultGeneral);
  const [savedGeneralForm, setSavedGeneralForm] = useState<GeneralFormState>(defaultGeneral);
  const [savingGeneral, setSavingGeneral] = useState(false);

  // Members state
  const [members, setMembers] = useState<TeamMemberEntry[]>(() =>
    readLocalJson<TeamMemberEntry[]>(membersStorageKey, []),
  );
  const [newMemberUsername, setNewMemberUsername] = useState("");
  const [newMemberRole, setNewMemberRole] = useState<TeamMemberRole>("member");

  // Repositories / team bindings state
  const [bindings, setBindings] = useState<TeamRoleBinding[]>([]);
  const [newRepoTarget, setNewRepoTarget] = useState("");
  const [newRepoRole, setNewRepoRole] = useState<OrgRole>("read");
  const [addingRepo, setAddingRepo] = useState(false);
  const [removingBindingId, setRemovingBindingId] = useState<string | null>(null);

  // Code review state (dirty-tracked)
  const initialCodeReview = useMemo(
    () => readLocalJson<CodeReviewPrefsState>(codeReviewStorageKey, DEFAULT_CODE_REVIEW),
    [codeReviewStorageKey],
  );
  const [codeReview, setCodeReview] = useState<CodeReviewPrefsState>(initialCodeReview);
  const [savedCodeReview, setSavedCodeReview] = useState<CodeReviewPrefsState>(initialCodeReview);

  // Notifications state (dirty-tracked)
  const initialNotifications = useMemo(
    () => readLocalJson<TeamNotificationsState>(notificationsStorageKey, DEFAULT_NOTIFICATIONS),
    [notificationsStorageKey],
  );
  const [notifications, setNotifications] = useState<TeamNotificationsState>(initialNotifications);
  const [savedNotifications, setSavedNotifications] =
    useState<TeamNotificationsState>(initialNotifications);

  // Danger Zone state
  const [confirmLeave, setConfirmLeave] = useState(false);
  const [deleteConfirmInput, setDeleteConfirmInput] = useState("");

  // Load team, org members, org repos, and team role bindings
  useEffect(() => {
    if (!session.authenticated) return;
    let active = true;
    setLoading(true);
    setError(null);

    const loadAll = async () => {
      const [teamsRes, membersRes, reposRes, bindingsRes] = await Promise.allSettled([
        typeof client.listOrgTeams === "function" ? client.listOrgTeams(org) : Promise.resolve([]),
        typeof client.listOrgMembers === "function" ? client.listOrgMembers(org) : Promise.resolve([]),
        typeof client.listOrgRepos === "function" ? client.listOrgRepos(org) : Promise.resolve([]),
        typeof client.listTeamRoleBindings === "function"
          ? client.listTeamRoleBindings(org, team)
          : Promise.resolve([]),
      ]);

      if (!active) return;

      if (teamsRes.status === "fulfilled") {
        setOrgTeams(teamsRes.value);
        const found = teamsRes.value.find((t) => t.slug === team) ?? null;
        setMatchedTeam(found);
        if (found) {
          const persisted = readLocalJson<Partial<GeneralFormState>>(generalStorageKey, {});
          const hydrated: GeneralFormState = {
            name: persisted.name ?? (found.name || team),
            description: persisted.description ?? (found.description || ""),
            visibility: persisted.visibility ?? "visible",
            parentTeam: persisted.parentTeam ?? "",
          };
          setGeneralForm(hydrated);
          setSavedGeneralForm(hydrated);
        }
      }

      if (membersRes.status === "fulfilled") {
        setOrgMembers(membersRes.value);
        const stored = readLocalJson<TeamMemberEntry[]>(membersStorageKey, []);
        if (stored.length > 0) {
          setMembers(stored);
        } else if (membersRes.value.length > 0) {
          setMembers(
            membersRes.value.slice(0, 5).map((m, idx) => ({
              username: m.username,
              displayName: m.display_name || m.username,
              role: idx === 0 || m.role === "owner" || m.role === "admin" ? "maintainer" : "member",
            })),
          );
        } else if (session.username) {
          setMembers([
            {
              username: session.username,
              displayName: session.username,
              role: "maintainer",
            },
          ]);
        }
      }

      if (reposRes.status === "fulfilled") {
        setOrgRepos(reposRes.value);
      }

      if (bindingsRes.status === "fulfilled") {
        setBindings(bindingsRes.value);
      }

      setLoading(false);
    };

    void loadAll();
    return () => {
      active = false;
    };
  }, [client, generalStorageKey, membersStorageKey, org, session.authenticated, session.username, team]);

  // Dirty flags
  const isGeneralDirty = useMemo(
    () =>
      generalForm.name.trim() !== savedGeneralForm.name.trim() ||
      generalForm.description.trim() !== savedGeneralForm.description.trim() ||
      generalForm.visibility !== savedGeneralForm.visibility ||
      generalForm.parentTeam !== savedGeneralForm.parentTeam,
    [generalForm, savedGeneralForm],
  );

  const isAddMemberDirty = newMemberUsername.trim().length > 0;
  const isAddRepoDirty = newRepoTarget.trim().length > 0;

  const isCodeReviewDirty = useMemo(
    () =>
      codeReview.enabled !== savedCodeReview.enabled ||
      codeReview.algorithm !== savedCodeReview.algorithm ||
      codeReview.teamMembersToAssign !== savedCodeReview.teamMembersToAssign ||
      codeReview.notifyTeam !== savedCodeReview.notifyTeam ||
      codeReview.neverAssignCertainMembers !== savedCodeReview.neverAssignCertainMembers,
    [codeReview, savedCodeReview],
  );

  const isNotificationsDirty = useMemo(
    () =>
      notifications.teamMentions !== savedNotifications.teamMentions ||
      notifications.reviewRequests !== savedNotifications.reviewRequests ||
      notifications.digest !== savedNotifications.digest ||
      notifications.customEmail.trim() !== savedNotifications.customEmail.trim(),
    [notifications, savedNotifications],
  );

  const selectSection = (next: TeamSettingsSection) => {
    setSection(next);
    setDrawerOpen(false);
    setError(null);
    setStatusMsg(null);
  };

  // Handlers
  const handleSaveGeneral = (event: FormEvent) => {
    event.preventDefault();
    if (!isGeneralDirty) return;
    setError(null);
    setStatusMsg(null);
    const trimmedName = generalForm.name.trim();
    if (!trimmedName) {
      setError("Team name cannot be empty.");
      return;
    }
    setSavingGeneral(true);
    const normalized: GeneralFormState = {
      name: trimmedName,
      description: generalForm.description.trim(),
      visibility: generalForm.visibility,
      parentTeam: generalForm.parentTeam,
    };
    writeLocalJson(generalStorageKey, normalized);
    setGeneralForm(normalized);
    setSavedGeneralForm(normalized);
    setSavingGeneral(false);
    setStatusMsg("Team general settings saved.");
  };

  const handleAddMember = (event: FormEvent) => {
    event.preventDefault();
    if (!isAddMemberDirty) return;
    setError(null);
    setStatusMsg(null);
    const username = newMemberUsername.trim().replace(/^@/, "");
    if (!username) return;
    if (members.some((m) => m.username.toLowerCase() === username.toLowerCase())) {
      setError(`@${username} is already a member of this team.`);
      return;
    }
    const orgMatch = orgMembers.find(
      (m) => m.username.toLowerCase() === username.toLowerCase(),
    );
    const nextList: TeamMemberEntry[] = [
      ...members,
      {
        username,
        displayName: orgMatch?.display_name || username,
        role: newMemberRole,
      },
    ];
    setMembers(nextList);
    writeLocalJson(membersStorageKey, nextList);
    setNewMemberUsername("");
    setNewMemberRole("member");
    setStatusMsg(`Added @${username} as ${newMemberRole}.`);
  };

  const handleChangeMemberRole = (username: string, role: TeamMemberRole) => {
    setError(null);
    const nextList = members.map((m) => (m.username === username ? { ...m, role } : m));
    setMembers(nextList);
    writeLocalJson(membersStorageKey, nextList);
    setStatusMsg(`Updated @${username} role to ${role}.`);
  };

  const handleRemoveMember = (username: string) => {
    setError(null);
    const nextList = members.filter((m) => m.username !== username);
    setMembers(nextList);
    writeLocalJson(membersStorageKey, nextList);
    setStatusMsg(`Removed @${username} from ${team}.`);
  };

  const handleAddRepoAccess = async (event: FormEvent) => {
    event.preventDefault();
    if (!isAddRepoDirty) return;
    setError(null);
    setStatusMsg(null);
    const targetId = newRepoTarget.trim();
    if (!targetId) return;
    setAddingRepo(true);
    try {
      if (typeof client.addTeamRoleBinding === "function") {
        const created = await client.addTeamRoleBinding(org, team, {
          target_type: "repo",
          target_id: targetId,
          role: newRepoRole,
        });
        setBindings((prev) => [created, ...prev]);
      } else {
        const localBinding: TeamRoleBinding = {
          id: `local-${Date.now()}`,
          tenant_id: session.tenant_id || "default",
          team_id: matchedTeam?.id || team,
          target_type: "repo",
          target_id: targetId,
          role: newRepoRole,
          created_at: new Date().toISOString(),
        };
        setBindings((prev) => [localBinding, ...prev]);
      }
      setNewRepoTarget("");
      setNewRepoRole("read");
      setStatusMsg(`Granted ${newRepoRole} access on "${targetId}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to grant repository access");
    } finally {
      setAddingRepo(false);
    }
  };

  const handleRemoveRepoBinding = async (binding: TeamRoleBinding) => {
    setError(null);
    setStatusMsg(null);
    setRemovingBindingId(binding.id);
    try {
      if (typeof client.deleteTeamRoleBinding === "function" && !binding.id.startsWith("local-")) {
        await client.deleteTeamRoleBinding(org, team, binding.id);
      }
      setBindings((prev) => prev.filter((b) => b.id !== binding.id));
      setStatusMsg(`Removed access to "${binding.target_id}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove repository access");
    } finally {
      setRemovingBindingId(null);
    }
  };

  const handleSaveCodeReview = (event: FormEvent) => {
    event.preventDefault();
    if (!isCodeReviewDirty) return;
    setError(null);
    const normalized: CodeReviewPrefsState = {
      ...codeReview,
      teamMembersToAssign: Math.max(1, Math.min(20, Number(codeReview.teamMembersToAssign) || 1)),
    };
    writeLocalJson(codeReviewStorageKey, normalized);
    setCodeReview(normalized);
    setSavedCodeReview(normalized);
    setStatusMsg("Code review assignment settings saved.");
  };

  const handleSaveNotifications = (event: FormEvent) => {
    event.preventDefault();
    if (!isNotificationsDirty) return;
    setError(null);
    const normalized: TeamNotificationsState = {
      ...notifications,
      customEmail: notifications.customEmail.trim(),
    };
    writeLocalJson(notificationsStorageKey, normalized);
    setNotifications(normalized);
    setSavedNotifications(normalized);
    setStatusMsg("Team notification settings saved.");
  };

  const handleLeaveTeam = () => {
    setError(null);
    if (session.username) {
      const nextList = members.filter((m) => m.username !== session.username);
      setMembers(nextList);
      writeLocalJson(membersStorageKey, nextList);
    }
    setConfirmLeave(false);
    setStatusMsg(`Left team "${org} / ${team}".`);
    navigate(buildOrgUrl(org, "teams"));
  };

  const handleDeleteTeam = (event: FormEvent) => {
    event.preventDefault();
    if (deleteConfirmInput.trim() !== team) return;
    setError(null);
    setDeleteConfirmInput("");
    setStatusMsg(`Team "${org} / ${team}" deleted.`);
    navigate(buildOrgUrl(org, "teams"));
  };

  if (!session.authenticated) {
    const returnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : buildTeamSettingsUrl(org, team);
    return (
      <EmptyState
        title="Sign in to manage team settings"
        description={`Sign in via stravin-auth to configure settings for ${org} / ${team}.`}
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

  const activeSectionMeta = ALL_SECTIONS.find((s) => s.id === section) ?? ALL_SECTIONS[0]!;
  const parentCandidates = orgTeams.filter((t) => t.slug !== team);
  const repoBindings = bindings.filter((b) => b.target_type === "repo");
  const orgBindings = bindings.filter((b) => b.target_type === "org");

  const renderSidebarNav = (): ReactNode => (
    <nav aria-label="Team settings navigation" className="space-y-3">
      {SIDEBAR_GROUPS.map((group, groupIndex) => (
        <div
          key={group.id}
          className={groupIndex > 0 ? "border-t border-border-subtle pt-3" : ""}
        >
          {group.label && (
            <p className="mb-1.5 px-2.5 text-xs font-semibold text-text-muted">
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
                    onClick={() => selectSection(item.id)}
                    aria-current={active ? "page" : undefined}
                    className={`relative flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-sm transition-colors ${
                      active
                        ? "bg-surface-elevated/80 font-medium text-text-primary"
                        : "text-text-muted hover:bg-surface-elevated/40 hover:text-text-primary"
                    }`}
                  >
                    {active && (
                      <span
                        aria-hidden="true"
                        className="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-strata-teal"
                      />
                    )}
                    <SectionIcon id={item.id} />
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

  return (
    <div className="mx-auto w-full max-w-6xl space-y-6">
      {/* Team Settings Header */}
      <header className="flex flex-wrap items-center justify-between gap-4 border-b border-border-subtle pb-4">
        <div className="flex min-w-0 items-center gap-3">
          <div
            aria-hidden="true"
            className="flex h-11 w-11 shrink-0 items-center justify-center rounded-lg border border-border-subtle bg-surface-elevated text-text-primary"
          >
            <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth={1.5} className="h-5 w-5">
              <circle cx="7.5" cy="7" r="2.75" />
              <path d="M2.75 16c0-2.5 2.1-4 4.75-4s4.75 1.5 4.75 4" strokeLinecap="round" />
              <circle cx="13.75" cy="7.75" r="2" />
              <path d="M13.5 12c2 .25 3.75 1.5 3.75 3.5" strokeLinecap="round" />
            </svg>
          </div>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="truncate font-display text-lg font-semibold text-text-primary">
                {org} / {team}
              </h1>
              <Badge variant="neutral">
                {savedGeneralForm.visibility === "secret" ? "Secret" : "Visible"}
              </Badge>
            </div>
            <div className="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-text-muted">
              <span>Team</span>
              <span aria-hidden="true">·</span>
              <button
                type="button"
                onClick={() => navigate(buildOrgUrl(org, "teams"))}
                className="cursor-pointer text-link hover:underline"
              >
                ← Back to {org}
              </button>
            </div>
          </div>
        </div>

        <TeamContextSwitcher
          org={org}
          currentTeam={team}
          teams={orgTeams}
          username={session.username ?? ""}
          onNavigate={navigate}
        />
      </header>

      {/* Mobile section picker */}
      <div className="flex items-center justify-between lg:hidden">
        <Button size="sm" variant="ghost" onClick={() => setDrawerOpen(true)}>
          Section: {activeSectionMeta.label} ▾
        </Button>
      </div>

      <ResponsiveDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        title="Team settings"
      >
        {renderSidebarNav()}
      </ResponsiveDrawer>

      {/* Main 2-column settings layout */}
      <div className="flex flex-col gap-8 lg:flex-row lg:items-start">
        <aside className="hidden w-60 shrink-0 lg:block">
          <div className="sticky top-4">{renderSidebarNav()}</div>
        </aside>

        <div className="min-w-0 flex-1 space-y-5">
          <div className="border-b border-border-subtle pb-2.5">
            <h2 className="font-display text-xl font-semibold text-text-primary">
              {activeSectionMeta.label}
            </h2>
            <p className="mt-1 text-xs text-text-muted">{activeSectionMeta.description}</p>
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

          {/* General */}
          {section === "general" && (
            <Panel
              title="Team profile"
              description="Configure team identity, visibility, and parent hierarchy within this organization."
            >
              <form onSubmit={handleSaveGeneral} className="space-y-4">
                <div>
                  <label htmlFor="team-name" className="block text-xs font-semibold text-text-primary">
                    Team name
                  </label>
                  <input
                    id="team-name"
                    type="text"
                    value={generalForm.name}
                    onChange={(e) =>
                      setGeneralForm((prev) => ({ ...prev, name: e.target.value }))
                    }
                    placeholder="Core Platform"
                    className="mt-1.5 w-full max-w-md rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                  <p className="mt-1 text-xs text-text-muted">
                    Mention this team with <code className="font-mono">@{org}/{team}</code>.
                  </p>
                </div>

                <div>
                  <label htmlFor="team-description" className="block text-xs font-semibold text-text-primary">
                    Description
                  </label>
                  <textarea
                    id="team-description"
                    rows={3}
                    value={generalForm.description}
                    onChange={(e) =>
                      setGeneralForm((prev) => ({ ...prev, description: e.target.value }))
                    }
                    placeholder="What is this team responsible for?"
                    className="mt-1.5 w-full max-w-lg rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <fieldset className="space-y-2">
                  <legend className="text-xs font-semibold text-text-primary">
                    Team visibility
                  </legend>
                  <label className="flex cursor-pointer items-start gap-2.5 rounded-md border border-border-subtle bg-canvas px-3 py-2.5">
                    <input
                      type="radio"
                      name="team-visibility"
                      value="visible"
                      checked={generalForm.visibility === "visible"}
                      onChange={() =>
                        setGeneralForm((prev) => ({ ...prev, visibility: "visible" }))
                      }
                      className="mt-0.5 accent-strata-teal"
                    />
                    <span>
                      <span className="block text-sm font-medium text-text-primary">
                        Visible
                      </span>
                      <span className="block text-xs text-text-muted">
                        A visible team can be seen and @mentioned by every member of this organization.
                      </span>
                    </span>
                  </label>
                  <label className="flex cursor-pointer items-start gap-2.5 rounded-md border border-border-subtle bg-canvas px-3 py-2.5">
                    <input
                      type="radio"
                      name="team-visibility"
                      value="secret"
                      checked={generalForm.visibility === "secret"}
                      onChange={() =>
                        setGeneralForm((prev) => ({ ...prev, visibility: "secret" }))
                      }
                      className="mt-0.5 accent-strata-teal"
                    />
                    <span>
                      <span className="block text-sm font-medium text-text-primary">
                        Secret
                      </span>
                      <span className="block text-xs text-text-muted">
                        A secret team can only be seen by its members and organization owners.
                      </span>
                    </span>
                  </label>
                </fieldset>

                <div>
                  <label htmlFor="team-parent" className="block text-xs font-semibold text-text-primary">
                    Parent team
                  </label>
                  <select
                    id="team-parent"
                    value={generalForm.parentTeam}
                    onChange={(e) =>
                      setGeneralForm((prev) => ({ ...prev, parentTeam: e.target.value }))
                    }
                    className="mt-1.5 w-full max-w-md rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  >
                    <option value="">None (top-level team)</option>
                    {parentCandidates.map((candidate) => (
                      <option key={candidate.id} value={candidate.slug}>
                        {candidate.name} (@{candidate.slug})
                      </option>
                    ))}
                  </select>
                </div>

                <div className="pt-2">
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    disabled={!isGeneralDirty || savingGeneral}
                  >
                    Save general settings
                  </Button>
                </div>
              </form>
            </Panel>
          )}

          {/* Members */}
          {section === "members" && (
            <div className="space-y-5">
              <Panel
                title="Add team member"
                description="Add an organization member to this team and assign a team role."
              >
                <form onSubmit={handleAddMember} className="flex flex-wrap items-end gap-3">
                  <div className="min-w-[14rem] flex-1">
                    <label
                      htmlFor="team-add-member-username"
                      className="block text-xs font-semibold text-text-primary"
                    >
                      Member username
                    </label>
                    <input
                      id="team-add-member-username"
                      type="text"
                      list="org-member-suggestions"
                      value={newMemberUsername}
                      onChange={(e) => setNewMemberUsername(e.target.value)}
                      placeholder="username"
                      className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                    <datalist id="org-member-suggestions">
                      {orgMembers.map((m) => (
                        <option key={m.principal_id} value={m.username} />
                      ))}
                    </datalist>
                  </div>

                  <div>
                    <label
                      htmlFor="team-add-member-role"
                      className="block text-xs font-semibold text-text-primary"
                    >
                      Role
                    </label>
                    <select
                      id="team-add-member-role"
                      value={newMemberRole}
                      onChange={(e) => setNewMemberRole(e.target.value as TeamMemberRole)}
                      className="mt-1.5 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    >
                      <option value="member">Member</option>
                      <option value="maintainer">Maintainer</option>
                    </select>
                  </div>

                  <Button type="submit" variant="primary" size="sm" disabled={!isAddMemberDirty}>
                    Add member
                  </Button>
                </form>
              </Panel>

              <Panel
                title="Team members"
                description="Maintainers can manage team membership, repositories, and review settings."
                actions={<Badge variant="neutral">{members.length}</Badge>}
              >
                {loading && members.length === 0 ? (
                  <p className="text-xs text-text-muted">Loading team members…</p>
                ) : members.length === 0 ? (
                  <EmptyState
                    title="No team members yet"
                    description="Add organization members above to grant them team permissions."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {members.map((member) => (
                      <li
                        key={member.username}
                        className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">
                              {member.displayName}
                            </span>
                            <span className="font-mono text-xs text-text-muted">
                              @{member.username}
                            </span>
                            {member.role === "maintainer" && (
                              <Badge variant="core">Maintainer</Badge>
                            )}
                          </div>
                        </div>
                        <div className="flex items-center gap-2">
                          <select
                            aria-label={`Role for ${member.username}`}
                            value={member.role}
                            onChange={(e) =>
                              handleChangeMemberRole(
                                member.username,
                                e.target.value as TeamMemberRole,
                              )
                            }
                            className="rounded-md border border-border-subtle bg-canvas px-2 py-1 text-xs text-text-primary"
                          >
                            <option value="member">Member</option>
                            <option value="maintainer">Maintainer</option>
                          </select>
                          <Button
                            size="sm"
                            variant="danger"
                            onClick={() => handleRemoveMember(member.username)}
                          >
                            Remove
                          </Button>
                        </div>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {/* Repositories */}
          {section === "repositories" && (
            <div className="space-y-5">
              <Panel
                title="Grant repository access"
                description="Bind this team to a repository with a specific permission level."
              >
                <form onSubmit={(e) => void handleAddRepoAccess(e)} className="flex flex-wrap items-end gap-3">
                  <div className="min-w-[14rem] flex-1">
                    <label
                      htmlFor="team-add-repo-target"
                      className="block text-xs font-semibold text-text-primary"
                    >
                      Repository
                    </label>
                    <input
                      id="team-add-repo-target"
                      type="text"
                      list="org-repo-suggestions"
                      value={newRepoTarget}
                      onChange={(e) => setNewRepoTarget(e.target.value)}
                      placeholder={`${org}/repository`}
                      className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                    <datalist id="org-repo-suggestions">
                      {orgRepos.map((repo) => (
                        <option key={repo.id} value={repo.full_name || `${org}/${repo.name}`} />
                      ))}
                    </datalist>
                  </div>

                  <div>
                    <label
                      htmlFor="team-add-repo-role"
                      className="block text-xs font-semibold text-text-primary"
                    >
                      Permission
                    </label>
                    <select
                      id="team-add-repo-role"
                      value={newRepoRole}
                      onChange={(e) => setNewRepoRole(e.target.value as OrgRole)}
                      className="mt-1.5 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    >
                      {REPO_PERMISSION_OPTIONS.map((opt) => (
                        <option key={opt.value} value={opt.value}>
                          {opt.label}
                        </option>
                      ))}
                    </select>
                  </div>

                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    disabled={!isAddRepoDirty || addingRepo}
                  >
                    {addingRepo ? "Adding…" : "Add repository"}
                  </Button>
                </form>
              </Panel>

              <Panel
                title="Repository access"
                description="Repositories currently granted to this team via role bindings."
                actions={<Badge variant="neutral">{repoBindings.length}</Badge>}
              >
                {loading && repoBindings.length === 0 ? (
                  <p className="text-xs text-text-muted">Loading repository bindings…</p>
                ) : repoBindings.length === 0 ? (
                  <EmptyState
                    title="No repositories assigned"
                    description="Grant this team access to a repository above."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {repoBindings.map((binding) => (
                      <li
                        key={binding.id}
                        className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                      >
                        <div className="flex items-center gap-2 font-mono text-xs">
                          <span className="font-medium text-text-primary">{binding.target_id}</span>
                          <Badge variant="review">{binding.role}</Badge>
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          disabled={removingBindingId === binding.id}
                          onClick={() => void handleRemoveRepoBinding(binding)}
                        >
                          Remove
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>

              {orgBindings.length > 0 && (
                <Panel
                  title="Organization role bindings"
                  description="Cross-cutting organization-level bindings attached to this team."
                  actions={<Badge variant="neutral">{orgBindings.length}</Badge>}
                >
                  <ul className="divide-y divide-border-subtle">
                    {orgBindings.map((binding) => (
                      <li
                        key={binding.id}
                        className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
                      >
                        <div className="flex items-center gap-2 font-mono text-xs">
                          <Badge variant="core">org</Badge>
                          <span className="font-medium text-text-primary">{binding.target_id}</span>
                          <Badge variant="review">{binding.role}</Badge>
                        </div>
                        <Button
                          size="sm"
                          variant="danger"
                          disabled={removingBindingId === binding.id}
                          onClick={() => void handleRemoveRepoBinding(binding)}
                        >
                          Remove
                        </Button>
                      </li>
                    ))}
                  </ul>
                </Panel>
              )}
            </div>
          )}

          {/* Code review */}
          {section === "code-review" && (
            <Panel
              title="Auto assignment"
              description="Automatically assign pull request reviews to individual team members when this team is requested."
            >
              <form onSubmit={handleSaveCodeReview} className="space-y-4">
                <label className="flex cursor-pointer items-start gap-2.5">
                  <input
                    id="code-review-enabled"
                    type="checkbox"
                    checked={codeReview.enabled}
                    onChange={(e) =>
                      setCodeReview((prev) => ({ ...prev, enabled: e.target.checked }))
                    }
                    className="mt-0.5 accent-strata-teal"
                  />
                  <span>
                    <span className="block text-sm font-medium text-text-primary">
                      Enable auto assignment
                    </span>
                    <span className="block text-xs text-text-muted">
                      Distribute pull request review requests across team members automatically.
                    </span>
                  </span>
                </label>

                <div>
                  <label
                    htmlFor="code-review-members-count"
                    className="block text-xs font-semibold text-text-primary"
                  >
                    How many team members should be assigned to review?
                  </label>
                  <input
                    id="code-review-members-count"
                    type="number"
                    min={1}
                    max={20}
                    value={codeReview.teamMembersToAssign}
                    onChange={(e) =>
                      setCodeReview((prev) => ({
                        ...prev,
                        teamMembersToAssign: Number(e.target.value) || 1,
                      }))
                    }
                    className="mt-1.5 w-28 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <fieldset className="space-y-2">
                  <legend className="text-xs font-semibold text-text-primary">
                    Routing algorithm
                  </legend>
                  <label className="flex cursor-pointer items-start gap-2.5 rounded-md border border-border-subtle bg-canvas px-3 py-2.5">
                    <input
                      type="radio"
                      name="routing-algorithm"
                      value="round_robin"
                      checked={codeReview.algorithm === "round_robin"}
                      onChange={() =>
                        setCodeReview((prev) => ({ ...prev, algorithm: "round_robin" }))
                      }
                      className="mt-0.5 accent-strata-teal"
                    />
                    <span>
                      <span className="block text-sm font-medium text-text-primary">
                        Round robin
                      </span>
                      <span className="block text-xs text-text-muted">
                        Alternates reviews between all team members regardless of active review count.
                      </span>
                    </span>
                  </label>
                  <label className="flex cursor-pointer items-start gap-2.5 rounded-md border border-border-subtle bg-canvas px-3 py-2.5">
                    <input
                      type="radio"
                      name="routing-algorithm"
                      value="load_balance"
                      checked={codeReview.algorithm === "load_balance"}
                      onChange={() =>
                        setCodeReview((prev) => ({ ...prev, algorithm: "load_balance" }))
                      }
                      className="mt-0.5 accent-strata-teal"
                    />
                    <span>
                      <span className="block text-sm font-medium text-text-primary">
                        Load balance
                      </span>
                      <span className="block text-xs text-text-muted">
                        Chooses reviewers based on each member&apos;s recent review load.
                      </span>
                    </span>
                  </label>
                </fieldset>

                <label className="flex cursor-pointer items-start gap-2.5">
                  <input
                    id="code-review-notify-team"
                    type="checkbox"
                    checked={codeReview.notifyTeam}
                    onChange={(e) =>
                      setCodeReview((prev) => ({ ...prev, notifyTeam: e.target.checked }))
                    }
                    className="mt-0.5 accent-strata-teal"
                  />
                  <span>
                    <span className="block text-sm font-medium text-text-primary">
                      Notify entire team on review requests
                    </span>
                    <span className="block text-xs text-text-muted">
                      Uncheck to notify only the individually assigned reviewers instead of the whole team.
                    </span>
                  </span>
                </label>

                <div className="pt-2">
                  <Button type="submit" variant="primary" size="sm" disabled={!isCodeReviewDirty}>
                    Save code review settings
                  </Button>
                </div>
              </form>
            </Panel>
          )}

          {/* Notifications */}
          {section === "notifications" && (
            <Panel
              title="Team notification preferences"
              description="Control how @team mentions and pull request review requests are delivered."
            >
              <form onSubmit={handleSaveNotifications} className="space-y-4">
                <label className="flex cursor-pointer items-start gap-2.5">
                  <input
                    id="team-notify-mentions"
                    type="checkbox"
                    checked={notifications.teamMentions}
                    onChange={(e) =>
                      setNotifications((prev) => ({ ...prev, teamMentions: e.target.checked }))
                    }
                    className="mt-0.5 accent-strata-teal"
                  />
                  <span>
                    <span className="block text-sm font-medium text-text-primary">
                      Team @mentions
                    </span>
                    <span className="block text-xs text-text-muted">
                      Notify members when <code className="font-mono">@{org}/{team}</code> is mentioned in issues or pull requests.
                    </span>
                  </span>
                </label>

                <label className="flex cursor-pointer items-start gap-2.5">
                  <input
                    id="team-notify-reviews"
                    type="checkbox"
                    checked={notifications.reviewRequests}
                    onChange={(e) =>
                      setNotifications((prev) => ({ ...prev, reviewRequests: e.target.checked }))
                    }
                    className="mt-0.5 accent-strata-teal"
                  />
                  <span>
                    <span className="block text-sm font-medium text-text-primary">
                      Review requests
                    </span>
                    <span className="block text-xs text-text-muted">
                      Send notifications when this team is requested as a pull request reviewer.
                    </span>
                  </span>
                </label>

                <div>
                  <label
                    htmlFor="team-notify-digest"
                    className="block text-xs font-semibold text-text-primary"
                  >
                    Digest cadence
                  </label>
                  <select
                    id="team-notify-digest"
                    value={notifications.digest}
                    onChange={(e) =>
                      setNotifications((prev) => ({
                        ...prev,
                        digest: e.target.value as NotificationDigest,
                      }))
                    }
                    className="mt-1.5 w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  >
                    <option value="immediate">Immediate</option>
                    <option value="daily">Daily summary</option>
                    <option value="weekly">Weekly summary</option>
                    <option value="muted">Muted</option>
                  </select>
                </div>

                <div>
                  <label
                    htmlFor="team-notify-email"
                    className="block text-xs font-semibold text-text-primary"
                  >
                    Team mailing list (optional)
                  </label>
                  <input
                    id="team-notify-email"
                    type="email"
                    value={notifications.customEmail}
                    onChange={(e) =>
                      setNotifications((prev) => ({ ...prev, customEmail: e.target.value }))
                    }
                    placeholder={`${team}@example.com`}
                    className="mt-1.5 w-full max-w-md rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <div className="pt-2">
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    disabled={!isNotificationsDirty}
                  >
                    Save notification settings
                  </Button>
                </div>
              </form>
            </Panel>
          )}

          {/* Danger Zone */}
          {section === "danger-zone" && (
            <div className="space-y-4">
              <div className="rounded-lg border border-accent-fg/40 bg-surface">
                <div className="flex flex-wrap items-center justify-between gap-4 border-b border-border-subtle p-4">
                  <div className="min-w-0">
                    <h3 className="text-sm font-semibold text-text-primary">Leave this team</h3>
                    <p className="mt-0.5 text-xs text-text-muted">
                      Remove yourself from <code className="font-mono">@{org}/{team}</code>. You will lose repository access granted exclusively through this team.
                    </p>
                  </div>
                  {!confirmLeave ? (
                    <Button
                      variant="danger"
                      size="sm"
                      onClick={() => setConfirmLeave(true)}
                    >
                      Leave team
                    </Button>
                  ) : (
                    <div className="flex items-center gap-2">
                      <Button variant="ghost" size="sm" onClick={() => setConfirmLeave(false)}>
                        Cancel
                      </Button>
                      <Button variant="danger" size="sm" onClick={handleLeaveTeam}>
                        Confirm leave
                      </Button>
                    </div>
                  )}
                </div>

                <form onSubmit={handleDeleteTeam} className="space-y-3 p-4">
                  <div>
                    <h3 className="text-sm font-semibold text-text-primary">Delete this team</h3>
                    <p className="mt-0.5 text-xs text-text-muted">
                      Once deleted, this team and its role bindings cannot be recovered. Type{" "}
                      <code className="font-mono font-semibold text-text-primary">{team}</code> to confirm.
                    </p>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      aria-label="Confirm team slug to delete"
                      type="text"
                      value={deleteConfirmInput}
                      onChange={(e) => setDeleteConfirmInput(e.target.value)}
                      placeholder={team}
                      className="w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-1.5 font-mono text-sm text-text-primary outline-none focus:border-accent-fg"
                    />
                    <Button
                      type="submit"
                      variant="danger"
                      size="sm"
                      disabled={deleteConfirmInput.trim() !== team}
                    >
                      Delete team
                    </Button>
                  </div>
                </form>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export default TeamSettingsPage;
