import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
  type ReactNode,
} from "react";
import {
  AVATAR_ACCEPT_ATTR,
  ApiError,
  Avatar,
  Badge,
  Button,
  EmptyState,
  Panel,
  ResponsiveDrawer,
  encodePathSegments,
  formatDocumentTitle,
  hasCustomAvatarVersion,
  isWebAuthnSupported,
  runPasskeyRegistration,
  useAuth,
  useDocumentTitle,
  useTheme,
  validateAvatarFile,
  type GPGPublicKey,
  type OrgTeamView,
  type PersonalAccessToken,
  type RepositoryItem,
  type SSHPublicKey,
  type ThemePreference,
  type UserOrgSummary,
  type UserProfileView,
} from "@stravin/ui";
import { NotificationsSettingsPanel } from "./Wave4SettingsPanels";

export type UserSettingsSection =
  | "public-profile"
  | "account"
  | "appearance"
  | "accessibility"
  | "notifications"
  | "emails"
  | "password-auth"
  | "sessions"
  | "ssh-gpg"
  | "credentials"
  | "organizations"
  | "teams"
  | "repositories"
  | "saved-replies";

interface SidebarItem {
  id: UserSettingsSection;
  label: string;
}

interface SidebarGroup {
  label?: string;
  items: SidebarItem[];
}

const SIDEBAR_GROUPS: SidebarGroup[] = [
  {
    items: [
      { id: "public-profile", label: "Public profile" },
      { id: "account", label: "Account" },
      { id: "appearance", label: "Appearance" },
      { id: "accessibility", label: "Accessibility" },
      { id: "notifications", label: "Notifications" },
    ],
  },
  {
    label: "Access",
    items: [
      { id: "emails", label: "Emails" },
      { id: "password-auth", label: "Password and authentication" },
      { id: "sessions", label: "Sessions" },
      { id: "ssh-gpg", label: "SSH and GPG keys" },
      { id: "credentials", label: "Credentials" },
      { id: "organizations", label: "Organizations" },
      { id: "teams", label: "Teams" },
    ],
  },
  {
    label: "Code, planning, and automation",
    items: [
      { id: "repositories", label: "Repositories" },
      { id: "saved-replies", label: "Saved replies" },
    ],
  },
];

const ALL_SECTIONS: SidebarItem[] = SIDEBAR_GROUPS.flatMap((g) => g.items);

const PAT_SCOPES = [
  "git:read",
  "git:write",
  "git:bundle:read",
  "review:read",
  "review:write",
  "admin",
] as const;

const PRONOUN_OPTIONS = [
  "Don't specify",
  "they/them",
  "she/her",
  "he/him",
  "Custom",
] as const;

interface ProfileFormState {
  displayName: string;
  publicEmail: string;
  bio: string;
  pronouns: string;
  websiteUrl: string;
  socialAccounts: [string, string, string, string];
  company: string;
  location: string;
}

interface AccountPrefsState {
  defaultBranch: string;
}

interface AccessibilityPrefsState {
  reducedMotion: boolean;
  keyboardShortcuts: boolean;
  highContrastFocus: boolean;
  underlineLinks: boolean;
}

interface EmailPrefsState {
  keepEmailPrivate: boolean;
  blockCliEmailExpose: boolean;
}

interface SecurityPrefsState {
  requirePasskeyForSudo: boolean;
  loginAlerts: boolean;
}

interface SavedReplyItem {
  id: string;
  title: string;
  body: string;
}

interface TeamWithOrg extends OrgTeamView {
  orgPath: string;
}

function defaultProfileForm(profile?: UserProfileView | null): ProfileFormState {
  return {
    displayName: profile?.display_name ?? "",
    publicEmail: "",
    bio: profile?.bio ?? "",
    pronouns: "Don't specify",
    websiteUrl: profile?.website_url ?? "",
    socialAccounts: ["", "", "", ""],
    company: profile?.company ?? "",
    location: profile?.location ?? "",
  };
}

function buildOrgSettingsPath(org: UserOrgSummary): string {
  const path = (org.full_path || org.slug).trim();
  if (path.includes("/")) {
    return `/${encodePathSegments(path)}/-/org/settings`;
  }
  return `/${encodeURIComponent(path)}/-/settings`;
}

function readLocalJson<T>(key: string, fallback: T): T {
  if (typeof window === "undefined") return fallback;
  try {
    const raw = window.localStorage.getItem(key);
    if (!raw) return fallback;
    return { ...fallback, ...(JSON.parse(raw) as Partial<T>) };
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

function SectionIcon({ id }: { id: UserSettingsSection }) {
  const cls = "h-4 w-4 shrink-0";
  switch (id) {
    case "public-profile":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="8" cy="5.25" r="2.75" />
          <path d="M2.75 13.5c.85-2.3 2.75-3.5 5.25-3.5s4.4 1.2 5.25 3.5" strokeLinecap="round" />
        </svg>
      );
    case "account":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="2.25" />
          <path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M12.4 3.6l-1.05 1.05M4.65 11.35 3.6 12.4" strokeLinecap="round" />
        </svg>
      );
    case "appearance":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M11.75 2.25a1.5 1.5 0 0 1 2.12 2.12l-6.6 6.6-2.9.78.78-2.9 6.6-6.6Z" strokeLinejoin="round" />
          <path d="M2.5 13.75h11" strokeLinecap="round" />
        </svg>
      );
    case "accessibility":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="8" cy="3.25" r="1.25" />
          <path d="M3 6.25h10M8 6.25v3.5M8 9.75 5.75 14M8 9.75 10.25 14" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "notifications":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M4.25 6.75a3.75 3.75 0 1 1 7.5 0c0 2.75 1 3.75 1.5 4.25H2.75c.5-.5 1.5-1.5 1.5-4.25Z" strokeLinejoin="round" />
          <path d="M6.5 13a1.5 1.5 0 0 0 3 0" strokeLinecap="round" />
        </svg>
      );
    case "emails":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <rect x="2" y="3.25" width="12" height="9.5" rx="1.5" />
          <path d="m2.5 4.25 5.5 4.25 5.5-4.25" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "password-auth":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M8 1.75 13 3.75v4c0 3.1-2.1 5.4-5 6.5-2.9-1.1-5-3.4-5-6.5v-4l5-2Z" strokeLinejoin="round" />
          <path d="M6 8.25 7.4 9.65 10.25 6.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "sessions":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="1.5" />
          <path d="M5.2 5.2a4 4 0 0 0 0 5.6M10.8 5.2a4 4 0 0 1 0 5.6M3.1 3.1a7 7 0 0 0 0 9.8M12.9 3.1a7 7 0 0 1 0 9.8" strokeLinecap="round" />
        </svg>
      );
    case "ssh-gpg":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="5.5" cy="6.25" r="2.75" />
          <path d="M7.6 8.35 13.5 14.25M11 11.75l1.5-1.5M9.25 10l1.5-1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "credentials":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <rect x="2" y="3.5" width="12" height="9" rx="1.5" />
          <path d="M5 8h6M5 10.25h3.5" strokeLinecap="round" />
        </svg>
      );
    case "organizations":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <rect x="2.25" y="2.5" width="6.5" height="11" rx="1" />
          <path d="M8.75 6.5h4a1 1 0 0 1 1 1v6h-5M4.75 5.25h1.5M4.75 8h1.5M4.75 10.75h1.5M10.75 9.25h1" strokeLinecap="round" />
        </svg>
      );
    case "teams":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <circle cx="5.75" cy="5.5" r="2" />
          <circle cx="11" cy="6.25" r="1.5" />
          <path d="M2 13c.55-1.9 1.9-2.75 3.75-2.75S8.95 11.1 9.5 13M10 10.75c1.35.15 2.45.85 3 2.25" strokeLinecap="round" />
        </svg>
      );
    case "repositories":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M3.5 2.25h8.25a1 1 0 0 1 1 1v9.5a1 1 0 0 1-1 1H4.5a1.5 1.5 0 0 1 0-3h8.25M3.5 2.25a1 1 0 0 0-1 1v9a1.5 1.5 0 0 0 1.5 1.5" strokeLinejoin="round" />
        </svg>
      );
    case "saved-replies":
      return (
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5} aria-hidden="true" className={cls}>
          <path d="M6.5 4.25 2.75 8l3.75 3.75" strokeLinecap="round" strokeLinejoin="round" />
          <path d="M3 8h6.25a4 4 0 0 1 4 4v1" strokeLinecap="round" />
        </svg>
      );
  }
}

interface ContextSwitcherProps {
  username: string;
  displayName?: string;
  avatarUrl?: string;
  organizations: UserOrgSummary[];
  onNavigate: (path: string) => void;
}

function SettingsContextSwitcher({
  username,
  displayName,
  avatarUrl,
  organizations,
  onNavigate,
}: ContextSwitcherProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const containerRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) return;
    inputRef.current?.focus();
    const onPointerDown = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const normalizedQuery = query.trim().toLowerCase();

  const personalMatches =
    !normalizedQuery ||
    username.toLowerCase().includes(normalizedQuery) ||
    (displayName ?? "").toLowerCase().includes(normalizedQuery) ||
    "personal account".includes(normalizedQuery);

  const filteredOrgs = useMemo(() => {
    const seen = new Set<string>();
    const list: UserOrgSummary[] = [];
    for (const org of organizations) {
      if (org.is_personal) continue;
      const key = (org.full_path || org.slug).toLowerCase();
      if (!key || key === username.toLowerCase() || seen.has(key)) continue;
      seen.add(key);
      if (
        !normalizedQuery ||
        key.includes(normalizedQuery) ||
        org.slug.toLowerCase().includes(normalizedQuery) ||
        org.display_name.toLowerCase().includes(normalizedQuery)
      ) {
        list.push(org);
      }
    }
    return list;
  }, [normalizedQuery, organizations, username]);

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
            <div className="relative">
              <svg
                viewBox="0 0 16 16"
                fill="none"
                stroke="currentColor"
                strokeWidth={1.5}
                aria-hidden="true"
                className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-text-muted"
              >
                <circle cx="7" cy="7" r="4.5" />
                <path d="m10.5 10.5 3 3" strokeLinecap="round" />
              </svg>
              <input
                ref={inputRef}
                type="search"
                aria-label="Search settings contexts"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter contexts…"
                className="w-full rounded-md border border-border-subtle bg-canvas py-1.5 pl-8 pr-2.5 text-xs text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
          </div>

          <ul className="max-h-64 overflow-y-auto p-1.5" role="list">
            {personalMatches && (
              <li>
                <button
                  type="button"
                  onClick={() => selectPath("/settings")}
                  className="flex w-full cursor-pointer items-center gap-2.5 rounded-md bg-surface-elevated/70 px-2.5 py-2 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
                >
                  <Avatar
                    kind="user"
                    src={avatarUrl}
                    name={displayName || username}
                    seed={username}
                    size="xs"
                    alt=""
                  />
                  <span className="min-w-0 flex-1 truncate font-medium">{username}</span>
                  <span className="text-[10px] text-text-muted">Personal</span>
                </button>
              </li>
            )}

            {filteredOrgs.map((org) => {
              const label = org.full_path || org.slug;
              return (
                <li key={org.org_id || label}>
                  <button
                    type="button"
                    onClick={() => selectPath(buildOrgSettingsPath(org))}
                    className="flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated"
                  >
                    <Avatar
                      kind="org"
                      src={org.avatar_url}
                      name={org.display_name || org.slug}
                      seed={label}
                      size="xs"
                      alt=""
                    />
                    <span className="min-w-0 flex-1 truncate">{label}</span>
                  </button>
                </li>
              );
            })}

            {!personalMatches && filteredOrgs.length === 0 && (
              <li className="px-2.5 py-4 text-center text-xs text-text-muted">
                No matching contexts
              </li>
            )}
          </ul>
        </div>
      )}
    </div>
  );
}

export interface UserSettingsPageProps {
  onNavigate?: (path: string) => void;
  initialSection?: UserSettingsSection;
}

export function UserSettingsPage({
  onNavigate,
  initialSection = "public-profile",
}: UserSettingsPageProps) {
  const { session, client, refresh, openAuthModal, signOut } = useAuth();
  const { preference: currentTheme, setPreference: setThemePreference } = useTheme();
  useDocumentTitle(formatDocumentTitle(session.username, "User Settings"));

  const [section, setSection] = useState<UserSettingsSection>(initialSection);
  const [drawerOpen, setDrawerOpen] = useState(false);

  const [userProfile, setUserProfile] = useState<UserProfileView | null>(null);
  const [organizations, setOrganizations] = useState<UserOrgSummary[]>([]);
  const [teams, setTeams] = useState<TeamWithOrg[]>([]);
  const [repos, setRepos] = useState<RepositoryItem[]>([]);
  const [sshKeys, setSshKeys] = useState<SSHPublicKey[]>([]);
  const [gpgKeys, setGpgKeys] = useState<GPGPublicKey[]>([]);
  const [pats, setPats] = useState<PersonalAccessToken[]>([]);

  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  // Public profile state + dirty tracking
  const [profileForm, setProfileForm] = useState<ProfileFormState>(() => defaultProfileForm());
  const [savedProfileForm, setSavedProfileForm] = useState<ProfileFormState>(() =>
    defaultProfileForm(),
  );
  const [savingProfile, setSavingProfile] = useState(false);

  // Avatar edit menu state
  const avatarInputRef = useRef<HTMLInputElement>(null);
  const avatarMenuRef = useRef<HTMLDivElement>(null);
  const [avatarMenuOpen, setAvatarMenuOpen] = useState(false);
  const [avatarBusy, setAvatarBusy] = useState(false);

  // Account preferences + dirty tracking
  const accountStorageKey = `stravin-user-account:${session.username ?? "anon"}`;
  const [accountPrefs, setAccountPrefs] = useState<AccountPrefsState>(() =>
    readLocalJson(accountStorageKey, { defaultBranch: "main" }),
  );
  const [savedAccountPrefs, setSavedAccountPrefs] = useState<AccountPrefsState>(() =>
    readLocalJson(accountStorageKey, { defaultBranch: "main" }),
  );

  // Appearance + dirty tracking
  const [selectedTheme, setSelectedTheme] = useState<ThemePreference>(currentTheme);
  const [savedTheme, setSavedTheme] = useState<ThemePreference>(currentTheme);

  // Accessibility + dirty tracking
  const a11yStorageKey = `stravin-user-a11y:${session.username ?? "anon"}`;
  const defaultA11y: AccessibilityPrefsState = {
    reducedMotion: false,
    keyboardShortcuts: true,
    highContrastFocus: false,
    underlineLinks: false,
  };
  const [a11yPrefs, setA11yPrefs] = useState<AccessibilityPrefsState>(() =>
    readLocalJson(a11yStorageKey, defaultA11y),
  );
  const [savedA11yPrefs, setSavedA11yPrefs] = useState<AccessibilityPrefsState>(() =>
    readLocalJson(a11yStorageKey, defaultA11y),
  );

  // Emails + dirty tracking
  const emailStorageKey = `stravin-user-emails:${session.username ?? "anon"}`;
  const defaultEmailPrefs: EmailPrefsState = {
    keepEmailPrivate: true,
    blockCliEmailExpose: false,
  };
  const [emailPrefs, setEmailPrefs] = useState<EmailPrefsState>(() =>
    readLocalJson(emailStorageKey, defaultEmailPrefs),
  );
  const [savedEmailPrefs, setSavedEmailPrefs] = useState<EmailPrefsState>(() =>
    readLocalJson(emailStorageKey, defaultEmailPrefs),
  );

  // Password & authentication preferences + passkey state
  const securityStorageKey = `stravin-user-security:${session.username ?? "anon"}`;
  const defaultSecurityPrefs: SecurityPrefsState = {
    requirePasskeyForSudo: false,
    loginAlerts: true,
  };
  const [securityPrefs, setSecurityPrefs] = useState<SecurityPrefsState>(() =>
    readLocalJson(securityStorageKey, defaultSecurityPrefs),
  );
  const [savedSecurityPrefs, setSavedSecurityPrefs] = useState<SecurityPrefsState>(() =>
    readLocalJson(securityStorageKey, defaultSecurityPrefs),
  );
  const [passkeyName, setPasskeyName] = useState("");

  // SSH / GPG form state
  const [sshTitle, setSshTitle] = useState("");
  const [sshMaterial, setSshMaterial] = useState("");
  const [sshSigning, setSshSigning] = useState(true);
  const [gpgArmored, setGpgArmored] = useState("");

  // PAT form state
  const [patName, setPatName] = useState("");
  const [patScopes, setPatScopes] = useState<string[]>(["git:read", "review:read"]);
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  // Saved replies state
  const repliesStorageKey = `stravin-user-saved-replies:${session.username ?? "anon"}`;
  const [savedReplies, setSavedReplies] = useState<SavedReplyItem[]>(() => {
    if (typeof window === "undefined") return [];
    try {
      const raw = window.localStorage.getItem(repliesStorageKey);
      const parsed = raw ? (JSON.parse(raw) as SavedReplyItem[]) : [];
      return Array.isArray(parsed) ? parsed : [];
    } catch {
      return [];
    }
  });
  const [replyTitle, setReplyTitle] = useState("");
  const [replyBody, setReplyBody] = useState("");

  const principalId = session.user_id ?? "";
  const username = session.username ?? "";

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

  // Load profile + organizations on mount (needed for header + context switcher)
  useEffect(() => {
    if (!session.authenticated || !username) return;
    let active = true;
    const loadIdentity = async () => {
      try {
        const profile = await client.getUserProfile(username);
        if (!active) return;
        setUserProfile(profile);
        const nextForm = defaultProfileForm(profile);
        setProfileForm(nextForm);
        setSavedProfileForm(nextForm);
        if (profile.organizations?.length) {
          setOrganizations(profile.organizations);
        }
      } catch {
        // Ignore profile load errors; form remains editable.
      }
      try {
        const orgs = await client.getUserOrgs(username);
        if (active && orgs.length > 0) {
          setOrganizations(orgs);
        }
      } catch {
        // Fallback to organizations returned on profile.
      }
    };
    void loadIdentity();
    return () => {
      active = false;
    };
  }, [client, session.authenticated, username]);

  // Close avatar edit menu on outside click / Escape
  useEffect(() => {
    if (!avatarMenuOpen) return;
    const onPointerDown = (event: MouseEvent) => {
      if (avatarMenuRef.current && !avatarMenuRef.current.contains(event.target as Node)) {
        setAvatarMenuOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setAvatarMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [avatarMenuOpen]);

  // Load section-specific data
  const loadSectionData = useCallback(async () => {
    if (!session.authenticated || !principalId) return;
    setLoading(true);
    setError(null);
    try {
      if (section === "ssh-gpg") {
        const [sshList, gpgList] = await Promise.all([
          client.listSshKeys(principalId),
          client.listGpgKeys(principalId),
        ]);
        setSshKeys(sshList);
        setGpgKeys(gpgList);
      } else if (section === "credentials") {
        setPats(await client.listPats(principalId));
      } else if (section === "repositories" && username) {
        setRepos(await client.listUserRepos(username));
      } else if (section === "teams") {
        const nonPersonalOrgs = organizations.filter((o) => !o.is_personal);
        const results = await Promise.all(
          nonPersonalOrgs.map(async (org) => {
            const orgPath = org.full_path || org.slug;
            try {
              const list = await client.listOrgTeams(orgPath);
              return list.map((t) => ({ ...t, orgPath }));
            } catch {
              return [] as TeamWithOrg[];
            }
          }),
        );
        setTeams(results.flat());
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Failed to load settings data");
    } finally {
      setLoading(false);
    }
  }, [client, organizations, principalId, section, session.authenticated, username]);

  useEffect(() => {
    void loadSectionData();
  }, [loadSectionData]);

  // Dirty flags
  const isProfileDirty =
    JSON.stringify(profileForm) !== JSON.stringify(savedProfileForm);
  const isAccountDirty =
    JSON.stringify(accountPrefs) !== JSON.stringify(savedAccountPrefs);
  const isAppearanceDirty = selectedTheme !== savedTheme;
  const isA11yDirty = JSON.stringify(a11yPrefs) !== JSON.stringify(savedA11yPrefs);
  const isEmailDirty = JSON.stringify(emailPrefs) !== JSON.stringify(savedEmailPrefs);
  const isSecurityDirty =
    JSON.stringify(securityPrefs) !== JSON.stringify(savedSecurityPrefs);
  const isReplyDirty = replyTitle.trim().length > 0 && replyBody.trim().length > 0;

  // Handlers
  const handleSaveProfile = async (event: FormEvent) => {
    event.preventDefault();
    if (!username || !isProfileDirty) return;
    setError(null);
    setStatusMsg(null);
    setSavingProfile(true);
    try {
      const updated = await client.updateUserProfile(username, {
        display_name: profileForm.displayName.trim(),
        bio: profileForm.bio.trim(),
        company: profileForm.company.trim(),
        location: profileForm.location.trim(),
        website_url: profileForm.websiteUrl.trim(),
      });
      setUserProfile(updated);
      const nextSaved: ProfileFormState = {
        ...profileForm,
        displayName: updated.display_name ?? profileForm.displayName.trim(),
        bio: updated.bio ?? profileForm.bio.trim(),
        company: updated.company ?? profileForm.company.trim(),
        location: updated.location ?? profileForm.location.trim(),
        websiteUrl: updated.website_url ?? profileForm.websiteUrl.trim(),
      };
      setProfileForm(nextSaved);
      setSavedProfileForm(nextSaved);
      setStatusMsg("Public profile updated.");
      await refresh().catch(() => undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update profile");
    } finally {
      setSavingProfile(false);
    }
  };

  const handleAvatarFileChange = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    setAvatarMenuOpen(false);
    if (!file || !username) return;
    setError(null);
    setStatusMsg(null);
    const validationErr = validateAvatarFile(file);
    if (validationErr) {
      setError(validationErr);
      return;
    }
    setAvatarBusy(true);
    try {
      const updated = await client.uploadUserAvatar(username, file);
      setUserProfile(updated);
      setStatusMsg("Profile picture updated.");
      await refresh().catch(() => undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to upload profile picture");
    } finally {
      setAvatarBusy(false);
    }
  };

  const handleDeleteAvatar = async () => {
    setAvatarMenuOpen(false);
    if (!username) return;
    setError(null);
    setStatusMsg(null);
    setAvatarBusy(true);
    try {
      const updated = await client.deleteUserAvatar(username);
      setUserProfile(updated);
      setStatusMsg("Custom profile picture removed.");
      await refresh().catch(() => undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove profile picture");
    } finally {
      setAvatarBusy(false);
    }
  };

  const handleSaveAccountPrefs = (event: FormEvent) => {
    event.preventDefault();
    if (!isAccountDirty) return;
    const normalized = { defaultBranch: accountPrefs.defaultBranch.trim() || "main" };
    writeLocalJson(accountStorageKey, normalized);
    setAccountPrefs(normalized);
    setSavedAccountPrefs(normalized);
    setStatusMsg("Account preferences saved.");
  };

  const handleSaveAppearance = (event: FormEvent) => {
    event.preventDefault();
    if (!isAppearanceDirty) return;
    setThemePreference(selectedTheme);
    setSavedTheme(selectedTheme);
    setStatusMsg(`Appearance theme saved (${selectedTheme}).`);
  };

  const handleSaveA11y = (event: FormEvent) => {
    event.preventDefault();
    if (!isA11yDirty) return;
    writeLocalJson(a11yStorageKey, a11yPrefs);
    setSavedA11yPrefs(a11yPrefs);
    setStatusMsg("Accessibility preferences saved.");
  };

  const handleSaveEmails = (event: FormEvent) => {
    event.preventDefault();
    if (!isEmailDirty) return;
    writeLocalJson(emailStorageKey, emailPrefs);
    setSavedEmailPrefs(emailPrefs);
    setStatusMsg("Email preferences saved.");
  };

  const handleSaveSecurityPrefs = (event: FormEvent) => {
    event.preventDefault();
    if (!isSecurityDirty) return;
    writeLocalJson(securityStorageKey, securityPrefs);
    setSavedSecurityPrefs(securityPrefs);
    setStatusMsg("Authentication preferences saved.");
  };

  const handleRegisterPasskey = async () => {
    if (!principalId || !username) return;
    setError(null);
    setStatusMsg(null);
    try {
      const cred = await runPasskeyRegistration(client, {
        principalId,
        username,
        name: passkeyName,
      });
      setPasskeyName("");
      setStatusMsg(`Registered passkey "${cred.name}" (${cred.credential_id.slice(0, 12)}…).`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Passkey registration failed");
    }
  };

  const handleRevokeCurrentSession = async () => {
    setError(null);
    try {
      await signOut();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to revoke session");
    }
  };

  const handleAddSshKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!principalId) return;
    setError(null);
    setStatusMsg(null);
    try {
      const created = await client.registerSshKey({
        principal_id: principalId,
        title: sshTitle.trim(),
        public_key_material: sshMaterial.trim(),
        signing_enabled: sshSigning,
      });
      setSshKeys((prev) => [created, ...prev]);
      setSshTitle("");
      setSshMaterial("");
      setStatusMsg(`Registered SSH key "${created.title}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to register SSH key");
    }
  };

  const handleDeleteSshKey = async (id: string) => {
    setError(null);
    try {
      await client.deleteSshKey(id);
      setSshKeys((prev) => prev.filter((k) => k.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete SSH key");
    }
  };

  const handleAddGpgKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!principalId) return;
    setError(null);
    setStatusMsg(null);
    try {
      const created = await client.registerGpgKey({
        principal_id: principalId,
        armored_key: gpgArmored.trim(),
      });
      setGpgKeys((prev) => [created, ...prev]);
      setGpgArmored("");
      setStatusMsg(`Registered GPG key ${created.key_id}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to register GPG key");
    }
  };

  const handleDeleteGpgKey = async (id: string) => {
    setError(null);
    try {
      await client.deleteGpgKey(id);
      setGpgKeys((prev) => prev.filter((k) => k.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete GPG key");
    }
  };

  const togglePatScope = (scope: string) => {
    setPatScopes((prev) =>
      prev.includes(scope) ? prev.filter((s) => s !== scope) : [...prev, scope],
    );
  };

  const handleCreatePat = async (event: FormEvent) => {
    event.preventDefault();
    if (!principalId) return;
    setError(null);
    setStatusMsg(null);
    setCreatedSecret(null);
    setCopiedSecret(false);
    try {
      const res = await client.createPat({
        principal_id: principalId,
        name: patName.trim(),
        scopes: patScopes,
      });
      setPats((prev) => [res.token, ...prev]);
      setCreatedSecret(res.plaintext_secret);
      setPatName("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create PAT");
    }
  };

  const handleRevokePat = async (id: string) => {
    setError(null);
    try {
      await client.revokePat(id);
      setPats((prev) =>
        prev.map((p) =>
          p.id === id ? { ...p, revoked_at: new Date().toISOString() } : p,
        ),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to revoke PAT");
    }
  };

  const handleCopySecret = async () => {
    if (!createdSecret || !navigator.clipboard) return;
    await navigator.clipboard.writeText(createdSecret);
    setCopiedSecret(true);
  };

  const handleAddSavedReply = (event: FormEvent) => {
    event.preventDefault();
    if (!isReplyDirty) return;
    const nextItem: SavedReplyItem = {
      id: `reply-${Date.now()}`,
      title: replyTitle.trim(),
      body: replyBody.trim(),
    };
    const nextList = [nextItem, ...savedReplies];
    setSavedReplies(nextList);
    writeLocalJson(repliesStorageKey, nextList);
    setReplyTitle("");
    setReplyBody("");
    setStatusMsg(`Saved reply "${nextItem.title}" added.`);
  };

  const handleDeleteSavedReply = (id: string) => {
    const nextList = savedReplies.filter((r) => r.id !== id);
    setSavedReplies(nextList);
    writeLocalJson(repliesStorageKey, nextList);
  };

  if (!session.authenticated) {
    const returnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : "/settings";
    return (
      <EmptyState
        title="Sign in to manage account settings"
        description="Create an account or sign in via stravin-auth to manage your profile, SSH/GPG keys, Personal Access Tokens, and preferences."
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

  const displayName = userProfile?.display_name?.trim() || "";
  const avatarUrl = userProfile?.avatar_url ?? session.avatar_url;
  const isCustomAvatar = hasCustomAvatarVersion(avatarUrl);
  const activeSectionMeta = ALL_SECTIONS.find((s) => s.id === section) ?? ALL_SECTIONS[0]!;

  const selectSection = (next: UserSettingsSection) => {
    setSection(next);
    setDrawerOpen(false);
    setError(null);
    setStatusMsg(null);
  };

  const renderSidebarNav = (): ReactNode => (
    <nav aria-label="User settings navigation" className="space-y-1">
      {SIDEBAR_GROUPS.map((group, groupIndex) => (
        <div
          key={group.label ?? `group-${groupIndex}`}
          className={groupIndex > 0 ? "mt-3 border-t border-border-subtle pt-3" : ""}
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
                    onClick={() => selectSection(item.id)}
                    aria-current={active ? "page" : undefined}
                    className={`flex w-full cursor-pointer items-center gap-2.5 rounded-md px-3 py-1.5 text-left text-sm transition-colors ${
                      active
                        ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                        : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    <span className={active ? "text-text-primary" : "text-text-muted"}>
                      <SectionIcon id={item.id} />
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

  return (
    <div className="w-full space-y-4">
      {/* User Settings Header & Context Switcher */}
      <header className="flex flex-wrap items-center justify-between gap-4 border-b border-border-subtle pb-4">
        <div className="flex min-w-0 items-center gap-3">
          <Avatar
            kind="user"
            src={avatarUrl}
            name={displayName || username}
            seed={username}
            size="lg"
            className="h-11 w-11"
          />
          <div className="min-w-0">
            <h1 className="truncate font-display text-lg font-semibold text-text-primary">
              {displayName && displayName !== username ? (
                <>
                  {displayName}{" "}
                  <span className="font-normal text-text-muted">({username})</span>
                </>
              ) : (
                username
              )}
            </h1>
            <p className="text-xs text-text-muted">Your personal account</p>
          </div>
        </div>

        <SettingsContextSwitcher
          username={username}
          displayName={displayName}
          avatarUrl={avatarUrl}
          organizations={organizations}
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
        title="User settings"
      >
        {renderSidebarNav()}
      </ResponsiveDrawer>

      {/* Main 2-column settings layout */}
      <div className="flex flex-col gap-6 lg:flex-row lg:items-start">
        <aside className="hidden w-60 shrink-0 lg:block">
          <div className="sticky top-4">{renderSidebarNav()}</div>
        </aside>

        <div className="min-w-0 flex-1 space-y-6">
          <div className="border-b border-border-subtle pb-2.5">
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

          {/* Public profile */}
          {section === "public-profile" && (
            <div className="space-y-6">
              {/* Inline Profile picture section */}
              <div className="rounded-lg border border-border-subtle bg-surface p-4">
                <p className="mb-3 text-xs font-semibold text-text-primary">Profile picture</p>
                <div className="flex flex-wrap items-center gap-4">
                  <Avatar
                    kind="user"
                    src={avatarUrl}
                    name={displayName || username}
                    seed={username}
                    size="xl"
                    alt={`${displayName || username} profile picture`}
                    className="h-20 w-20 text-xl"
                  />
                  <div ref={avatarMenuRef} className="relative space-y-1.5">
                    <input
                      ref={avatarInputRef}
                      type="file"
                      accept={AVATAR_ACCEPT_ATTR}
                      aria-label="Upload profile picture"
                      disabled={avatarBusy}
                      onChange={(e) => void handleAvatarFileChange(e)}
                      className="sr-only"
                    />
                    <button
                      type="button"
                      disabled={avatarBusy}
                      aria-haspopup="menu"
                      aria-expanded={avatarMenuOpen}
                      onClick={() => setAvatarMenuOpen((prev) => !prev)}
                      className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <svg
                        viewBox="0 0 16 16"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={1.5}
                        aria-hidden="true"
                        className="h-3.5 w-3.5"
                      >
                        <path d="M11.5 2.5a1.4 1.4 0 0 1 2 2l-7.25 7.25-2.75.75.75-2.75L11.5 2.5Z" strokeLinejoin="round" />
                      </svg>
                      <span>{avatarBusy ? "Updating…" : "Edit"}</span>
                    </button>
                    <p className="text-xs text-text-muted">
                      Upload a custom profile picture or revert to your default avatar.
                    </p>

                    {avatarMenuOpen && (
                      <div
                        role="menu"
                        aria-label="Profile picture options"
                        className="absolute left-0 top-full z-30 mt-1.5 w-44 rounded-lg border border-border-subtle bg-surface py-1 shadow-xl"
                      >
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => avatarInputRef.current?.click()}
                          className="flex w-full cursor-pointer items-center px-3 py-1.5 text-left text-xs text-text-primary hover:bg-surface-elevated"
                        >
                          Upload a photo…
                        </button>
                        {isCustomAvatar && (
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => void handleDeleteAvatar()}
                            className="flex w-full cursor-pointer items-center px-3 py-1.5 text-left text-xs text-accent-fg hover:bg-surface-elevated"
                          >
                            Remove photo
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                </div>
              </div>

              <form onSubmit={handleSaveProfile} className="space-y-4">
                <div>
                  <label htmlFor="profile-name" className="block text-xs font-semibold text-text-primary">
                    Name
                  </label>
                  <input
                    id="profile-name"
                    value={profileForm.displayName}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, displayName: e.target.value }))
                    }
                    placeholder="Your display name"
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                  <p className="mt-1 text-xs text-text-muted">
                    Your name may appear around Stravin where you contribute or are mentioned.
                  </p>
                </div>

                <div>
                  <label htmlFor="profile-public-email" className="block text-xs font-semibold text-text-primary">
                    Public email
                  </label>
                  <select
                    id="profile-public-email"
                    value={profileForm.publicEmail}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, publicEmail: e.target.value }))
                    }
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  >
                    <option value="">Select a verified email to display</option>
                    {session.email && <option value={session.email}>{session.email}</option>}
                  </select>
                  <p className="mt-1 text-xs text-text-muted">
                    Manage email visibility in{" "}
                    <button
                      type="button"
                      onClick={() => selectSection("emails")}
                      className="cursor-pointer text-link underline-offset-2 hover:underline"
                    >
                      email settings
                    </button>
                    .
                  </p>
                </div>

                <div>
                  <label htmlFor="profile-bio" className="block text-xs font-semibold text-text-primary">
                    Bio
                  </label>
                  <textarea
                    id="profile-bio"
                    rows={3}
                    value={profileForm.bio}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, bio: e.target.value }))
                    }
                    placeholder="Tell us a little bit about yourself"
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <div>
                  <label htmlFor="profile-pronouns" className="block text-xs font-semibold text-text-primary">
                    Pronouns
                  </label>
                  <select
                    id="profile-pronouns"
                    value={profileForm.pronouns}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, pronouns: e.target.value }))
                    }
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  >
                    {PRONOUN_OPTIONS.map((opt) => (
                      <option key={opt} value={opt}>
                        {opt}
                      </option>
                    ))}
                  </select>
                </div>

                <div>
                  <label htmlFor="profile-url" className="block text-xs font-semibold text-text-primary">
                    URL
                  </label>
                  <input
                    id="profile-url"
                    type="url"
                    value={profileForm.websiteUrl}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, websiteUrl: e.target.value }))
                    }
                    placeholder="https://example.com"
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <fieldset className="space-y-2">
                  <legend className="text-xs font-semibold text-text-primary">
                    Social accounts
                  </legend>
                  {profileForm.socialAccounts.map((val, idx) => (
                    <div key={idx} className="flex items-center gap-2">
                      <svg
                        viewBox="0 0 16 16"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={1.5}
                        aria-hidden="true"
                        className="h-4 w-4 shrink-0 text-text-muted"
                      >
                        <path d="M6.5 9.5 9.5 6.5M5.25 11.75a2.5 2.5 0 0 1-3.54-3.54l2-2a2.5 2.5 0 0 1 3.54 0M10.75 4.25a2.5 2.5 0 0 1 3.54 3.54l-2 2a2.5 2.5 0 0 1-3.54 0" strokeLinecap="round" />
                      </svg>
                      <input
                        aria-label={`Social account ${idx + 1}`}
                        value={val}
                        onChange={(e) => {
                          const nextVal = e.target.value;
                          setProfileForm((prev) => {
                            const nextSocials: [string, string, string, string] = [
                              ...prev.socialAccounts,
                            ];
                            nextSocials[idx] = nextVal;
                            return { ...prev, socialAccounts: nextSocials };
                          });
                        }}
                        placeholder={`Link to social profile ${idx + 1}`}
                        className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-sm text-text-primary outline-none focus:border-glacier-mint"
                      />
                    </div>
                  ))}
                </fieldset>

                <div>
                  <label htmlFor="profile-company" className="block text-xs font-semibold text-text-primary">
                    Company
                  </label>
                  <input
                    id="profile-company"
                    value={profileForm.company}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, company: e.target.value }))
                    }
                    placeholder="Your company or organization"
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <div>
                  <label htmlFor="profile-location" className="block text-xs font-semibold text-text-primary">
                    Location
                  </label>
                  <input
                    id="profile-location"
                    value={profileForm.location}
                    onChange={(e) =>
                      setProfileForm((prev) => ({ ...prev, location: e.target.value }))
                    }
                    placeholder="City, Country"
                    className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                  />
                </div>

                <div className="pt-2">
                  <Button
                    type="submit"
                    variant="primary"
                    disabled={!isProfileDirty || savingProfile}
                  >
                    {savingProfile ? "Saving…" : "Update profile"}
                  </Button>
                </div>
              </form>
            </div>
          )}

          {/* Account */}
          {section === "account" && (
            <div className="space-y-4">
              <Panel
                title="Account identity"
                description="Core account identifiers managed by stravin-auth."
              >
                <dl className="grid gap-3 text-xs sm:grid-cols-2">
                  <div>
                    <dt className="text-text-muted">Username</dt>
                    <dd className="mt-0.5 font-mono font-medium text-text-primary">{username}</dd>
                  </div>
                  <div>
                    <dt className="text-text-muted">Principal ID</dt>
                    <dd className="mt-0.5 font-mono text-text-primary">{principalId || "—"}</dd>
                  </div>
                  <div>
                    <dt className="text-text-muted">Tenant</dt>
                    <dd className="mt-0.5 font-mono text-text-primary">
                      {session.tenant_id ?? "default"}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-text-muted">Role</dt>
                    <dd className="mt-0.5">
                      <Badge variant="gate">{session.role ?? "member"}</Badge>
                    </dd>
                  </div>
                </dl>
              </Panel>

              <Panel
                title="Repository defaults"
                description="Default settings applied when creating new personal repositories."
              >
                <form onSubmit={handleSaveAccountPrefs} className="space-y-3">
                  <div>
                    <label htmlFor="default-branch-name" className="block text-xs font-medium text-text-muted">
                      Default branch name
                    </label>
                    <input
                      id="default-branch-name"
                      value={accountPrefs.defaultBranch}
                      onChange={(e) =>
                        setAccountPrefs({ defaultBranch: e.target.value })
                      }
                      placeholder="main"
                      className="mt-1 w-full max-w-xs rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <Button type="submit" variant="primary" disabled={!isAccountDirty}>
                    Save
                  </Button>
                </form>
              </Panel>
            </div>
          )}

          {/* Appearance */}
          {section === "appearance" && (
            <Panel
              title="Theme preferences"
              description="Choose how Stravin looks to you. Select a single theme or sync with your operating system."
            >
              <form onSubmit={handleSaveAppearance} className="space-y-4">
                <div className="grid gap-3 sm:grid-cols-3" role="radiogroup" aria-label="Theme mode">
                  {(
                    [
                      { id: "system", label: "Sync with system", desc: "Follow OS light or dark mode automatically." },
                      { id: "light", label: "Light", desc: "High-contrast warm limestone light surface." },
                      { id: "dark", label: "Dark", desc: "Low-glare slate dark surface with teal accents." },
                    ] as const
                  ).map((option) => {
                    const checked = selectedTheme === option.id;
                    return (
                      <label
                        key={option.id}
                        className={`flex cursor-pointer flex-col gap-1.5 rounded-lg border p-3 transition-colors ${
                          checked
                            ? "border-strata-teal bg-strata-teal/10"
                            : "border-border-subtle bg-canvas hover:border-text-muted/50"
                        }`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-xs font-semibold text-text-primary">
                            {option.label}
                          </span>
                          <input
                            type="radio"
                            name="theme-preference"
                            value={option.id}
                            checked={checked}
                            onChange={() => setSelectedTheme(option.id)}
                            className="accent-strata-teal"
                          />
                        </div>
                        <p className="text-[11px] text-text-muted">{option.desc}</p>
                      </label>
                    );
                  })}
                </div>
                <Button type="submit" variant="primary" disabled={!isAppearanceDirty}>
                  Save appearance
                </Button>
              </form>
            </Panel>
          )}

          {/* Accessibility */}
          {section === "accessibility" && (
            <Panel
              title="Accessibility preferences"
              description="Customize motion, keyboard navigation, and focus contrast for your personal workspace."
            >
              <form onSubmit={handleSaveA11y} className="space-y-4 text-xs">
                <label className="flex cursor-pointer items-center justify-between gap-3">
                  <div>
                    <span className="font-medium text-text-primary">Reduce motion</span>
                    <p className="text-[11px] text-text-muted">
                      Minimize UI transitions and animated indicators across Stravin.
                    </p>
                  </div>
                  <input
                    type="checkbox"
                    aria-label="Reduce motion"
                    checked={a11yPrefs.reducedMotion}
                    onChange={(e) =>
                      setA11yPrefs((prev) => ({ ...prev, reducedMotion: e.target.checked }))
                    }
                    className="accent-strata-teal"
                  />
                </label>

                <label className="flex cursor-pointer items-center justify-between gap-3 border-t border-border-subtle pt-3">
                  <div>
                    <span className="font-medium text-text-primary">Keyboard shortcuts</span>
                    <p className="text-[11px] text-text-muted">
                      Enable single-key shortcuts such as pressing / to open global search.
                    </p>
                  </div>
                  <input
                    type="checkbox"
                    aria-label="Keyboard shortcuts"
                    checked={a11yPrefs.keyboardShortcuts}
                    onChange={(e) =>
                      setA11yPrefs((prev) => ({ ...prev, keyboardShortcuts: e.target.checked }))
                    }
                    className="accent-strata-teal"
                  />
                </label>

                <label className="flex cursor-pointer items-center justify-between gap-3 border-t border-border-subtle pt-3">
                  <div>
                    <span className="font-medium text-text-primary">High-contrast focus outlines</span>
                    <p className="text-[11px] text-text-muted">
                      Emphasize keyboard focus rings on interactive buttons and inputs.
                    </p>
                  </div>
                  <input
                    type="checkbox"
                    aria-label="High-contrast focus outlines"
                    checked={a11yPrefs.highContrastFocus}
                    onChange={(e) =>
                      setA11yPrefs((prev) => ({ ...prev, highContrastFocus: e.target.checked }))
                    }
                    className="accent-strata-teal"
                  />
                </label>

                <label className="flex cursor-pointer items-center justify-between gap-3 border-t border-border-subtle pt-3">
                  <div>
                    <span className="font-medium text-text-primary">Always underline links</span>
                    <p className="text-[11px] text-text-muted">
                      Underline inline links in pull requests, comments, and README views.
                    </p>
                  </div>
                  <input
                    type="checkbox"
                    aria-label="Always underline links"
                    checked={a11yPrefs.underlineLinks}
                    onChange={(e) =>
                      setA11yPrefs((prev) => ({ ...prev, underlineLinks: e.target.checked }))
                    }
                    className="accent-strata-teal"
                  />
                </label>

                <div className="pt-1">
                  <Button type="submit" variant="primary" disabled={!isA11yDirty}>
                    Save accessibility
                  </Button>
                </div>
              </form>
            </Panel>
          )}

          {/* Notifications */}
          {section === "notifications" && (
            <NotificationsSettingsPanel
              client={client}
              onError={setError}
              onStatus={setStatusMsg}
            />
          )}

          {/* Emails */}
          {section === "emails" && (
            <div className="space-y-4">
              <Panel
                title="Primary email"
                description="Used for account recovery, notifications, and commit attribution."
              >
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <span className="font-mono text-text-primary">
                    {session.email || "No email address on file"}
                  </span>
                  {session.email && <Badge variant="success">Primary</Badge>}
                </div>
              </Panel>

              <Panel
                title="Email privacy"
                description="Control how your email address is exposed in web and Git operations."
              >
                <form onSubmit={handleSaveEmails} className="space-y-3 text-xs">
                  <label className="flex cursor-pointer items-center justify-between gap-3">
                    <div>
                      <span className="font-medium text-text-primary">
                        Keep my email addresses private
                      </span>
                      <p className="text-[11px] text-text-muted">
                        Use a Stravin no-reply address for web-based Git operations.
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      aria-label="Keep my email addresses private"
                      checked={emailPrefs.keepEmailPrivate}
                      onChange={(e) =>
                        setEmailPrefs((prev) => ({
                          ...prev,
                          keepEmailPrivate: e.target.checked,
                        }))
                      }
                      className="accent-strata-teal"
                    />
                  </label>

                  <label className="flex cursor-pointer items-center justify-between gap-3 border-t border-border-subtle pt-3">
                    <div>
                      <span className="font-medium text-text-primary">
                        Block command line pushes that expose my email
                      </span>
                      <p className="text-[11px] text-text-muted">
                        Reject pushes containing commits authored with a private email address.
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      aria-label="Block command line pushes that expose my email"
                      checked={emailPrefs.blockCliEmailExpose}
                      onChange={(e) =>
                        setEmailPrefs((prev) => ({
                          ...prev,
                          blockCliEmailExpose: e.target.checked,
                        }))
                      }
                      className="accent-strata-teal"
                    />
                  </label>

                  <div className="pt-1">
                    <Button type="submit" variant="primary" disabled={!isEmailDirty}>
                      Save email settings
                    </Button>
                  </div>
                </form>
              </Panel>
            </div>
          )}

          {/* Password and authentication */}
          {section === "password-auth" && (
            <div className="space-y-4">
              <Panel
                title="Passkeys (WebAuthn)"
                description="Register hardware security keys or platform authenticators (Touch ID, YubiKey) for passwordless login."
              >
                <div className="flex flex-wrap items-end gap-3">
                  <div className="min-w-[14rem] flex-1">
                    <label htmlFor="user-passkey-name" className="block text-xs font-medium text-text-muted">
                      Passkey label
                    </label>
                    <input
                      id="user-passkey-name"
                      value={passkeyName}
                      onChange={(e) => setPasskeyName(e.target.value)}
                      placeholder="MacBook Touch ID"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <Button
                    variant="secondary"
                    disabled={!isWebAuthnSupported()}
                    onClick={handleRegisterPasskey}
                  >
                    Register Passkey
                  </Button>
                </div>
              </Panel>

              <Panel
                title="Authentication preferences"
                description="Configure elevated-action prompts and sign-in notifications."
              >
                <form onSubmit={handleSaveSecurityPrefs} className="space-y-3 text-xs">
                  <label className="flex cursor-pointer items-center justify-between gap-3">
                    <div>
                      <span className="font-medium text-text-primary">
                        Require passkey verification for sensitive actions
                      </span>
                      <p className="text-[11px] text-text-muted">
                        Prompt for a registered WebAuthn passkey before revoking tokens or keys.
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      aria-label="Require passkey verification for sensitive actions"
                      checked={securityPrefs.requirePasskeyForSudo}
                      onChange={(e) =>
                        setSecurityPrefs((prev) => ({
                          ...prev,
                          requirePasskeyForSudo: e.target.checked,
                        }))
                      }
                      className="accent-strata-teal"
                    />
                  </label>

                  <label className="flex cursor-pointer items-center justify-between gap-3 border-t border-border-subtle pt-3">
                    <div>
                      <span className="font-medium text-text-primary">
                        Alert on new device sign-in
                      </span>
                      <p className="text-[11px] text-text-muted">
                        Send a security notification when a new browser session is created.
                      </p>
                    </div>
                    <input
                      type="checkbox"
                      aria-label="Alert on new device sign-in"
                      checked={securityPrefs.loginAlerts}
                      onChange={(e) =>
                        setSecurityPrefs((prev) => ({
                          ...prev,
                          loginAlerts: e.target.checked,
                        }))
                      }
                      className="accent-strata-teal"
                    />
                  </label>

                  <div className="pt-1">
                    <Button type="submit" variant="primary" disabled={!isSecurityDirty}>
                      Save authentication settings
                    </Button>
                  </div>
                </form>
              </Panel>
            </div>
          )}

          {/* Sessions */}
          {section === "sessions" && (
            <Panel
              title="Active Browser Session"
              description="Sessions are stored in HttpOnly, SameSite=Lax cookies terminated by stravin-web and backed by stravin-auth."
            >
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="space-y-1 text-xs">
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-text-primary">{username}</span>
                    <Badge variant="success">Active</Badge>
                    {session.role && <Badge variant="gate">{session.role}</Badge>}
                  </div>
                  <p className="font-mono text-text-muted">
                    Session: {session.session_id ?? "current"} · Tenant: {session.tenant_id ?? "default"}
                  </p>
                  {session.expires_at && (
                    <p className="text-text-muted">
                      Expires: {new Date(session.expires_at).toLocaleString()}
                    </p>
                  )}
                </div>
                <Button size="sm" variant="danger" onClick={handleRevokeCurrentSession}>
                  Revoke Session &amp; Sign Out
                </Button>
              </div>
            </Panel>
          )}

          {/* SSH and GPG keys */}
          {section === "ssh-gpg" && (
            <div className="space-y-5">
              <Panel
                title="Add SSH Public Key"
                description="Paste an OpenSSH public key (Ed25519, ECDSA, or RSA) for Git transport and commit signing."
              >
                <form onSubmit={handleAddSshKey} className="space-y-3">
                  <div>
                    <label htmlFor="user-ssh-title" className="block text-xs font-medium text-text-muted">
                      Key title
                    </label>
                    <input
                      id="user-ssh-title"
                      required
                      value={sshTitle}
                      onChange={(e) => setSshTitle(e.target.value)}
                      placeholder="MacBook Pro Ed25519"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <div>
                    <label htmlFor="user-ssh-material" className="block text-xs font-medium text-text-muted">
                      OpenSSH public key
                    </label>
                    <textarea
                      id="user-ssh-material"
                      required
                      rows={3}
                      value={sshMaterial}
                      onChange={(e) => setSshMaterial(e.target.value)}
                      placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA..."
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <label className="flex items-center gap-2 text-xs text-text-muted">
                    <input
                      type="checkbox"
                      checked={sshSigning}
                      onChange={(e) => setSshSigning(e.target.checked)}
                      className="accent-strata-teal"
                    />
                    Enable for Git commit signature verification
                  </label>
                  <Button
                    type="submit"
                    variant="secondary"
                    disabled={!sshTitle.trim() || !sshMaterial.trim()}
                  >
                    Add SSH Key
                  </Button>
                </form>
              </Panel>

              <Panel title="Registered SSH Keys" actions={<Badge variant="neutral">{sshKeys.length}</Badge>}>
                {loading ? (
                  <p className="text-xs text-text-muted">Loading SSH keys…</p>
                ) : sshKeys.length === 0 ? (
                  <EmptyState
                    title="No SSH keys registered"
                    description="Add your OpenSSH public key above to authenticate Git pushes and sign commits."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {sshKeys.map((key) => (
                      <li key={key.id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{key.title}</span>
                            <Badge variant="core">{key.algorithm}</Badge>
                            {key.signing_enabled && <Badge variant="success">Signing</Badge>}
                          </div>
                          <p className="mt-1 truncate font-mono text-xs text-text-muted">
                            {key.fingerprint}
                          </p>
                        </div>
                        <Button size="sm" variant="danger" onClick={() => handleDeleteSshKey(key.id)}>
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>

              <Panel
                title="Add GPG Public Key"
                description="Paste an ASCII-armored OpenPGP public key block to verify signed commits."
              >
                <form onSubmit={handleAddGpgKey} className="space-y-3">
                  <div>
                    <label htmlFor="user-gpg-armored" className="block text-xs font-medium text-text-muted">
                      Armored OpenPGP public key
                    </label>
                    <textarea
                      id="user-gpg-armored"
                      required
                      rows={4}
                      value={gpgArmored}
                      onChange={(e) => setGpgArmored(e.target.value)}
                      placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <Button type="submit" variant="secondary" disabled={!gpgArmored.trim()}>
                    Add GPG Key
                  </Button>
                </form>
              </Panel>

              <Panel title="Registered GPG Keys" actions={<Badge variant="neutral">{gpgKeys.length}</Badge>}>
                {loading ? (
                  <p className="text-xs text-text-muted">Loading GPG keys…</p>
                ) : gpgKeys.length === 0 ? (
                  <EmptyState
                    title="No GPG keys registered"
                    description="Register your OpenPGP public key to enable Verified badges on GPG-signed commits."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {gpgKeys.map((key) => (
                      <li key={key.id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-mono text-sm font-semibold text-text-primary">
                              {key.key_id}
                            </span>
                            <Badge variant="core">{key.algorithm}</Badge>
                          </div>
                          <p className="truncate font-mono text-xs text-text-muted">
                            {key.fingerprint}
                          </p>
                          {key.emails.length > 0 && (
                            <p className="text-xs text-text-muted">UIDs: {key.emails.join(", ")}</p>
                          )}
                        </div>
                        <Button size="sm" variant="danger" onClick={() => handleDeleteGpgKey(key.id)}>
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {/* Credentials (PATs) */}
          {section === "credentials" && (
            <div className="space-y-4">
              <Panel
                title="Create Personal Access Token"
                description="Tokens are prefixed with strv_pat_ and displayed once upon creation."
              >
                <form onSubmit={handleCreatePat} className="space-y-3">
                  <div>
                    <label htmlFor="user-pat-name" className="block text-xs font-medium text-text-muted">
                      Token name
                    </label>
                    <input
                      id="user-pat-name"
                      required
                      value={patName}
                      onChange={(e) => setPatName(e.target.value)}
                      placeholder="ci-automation"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <fieldset>
                    <legend className="text-xs font-medium text-text-muted">Scopes</legend>
                    <div className="mt-1.5 flex flex-wrap gap-2">
                      {PAT_SCOPES.map((scope) => {
                        const checked = patScopes.includes(scope);
                        return (
                          <label
                            key={scope}
                            className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-xs ${
                              checked
                                ? "border-strata-teal bg-strata-teal/15 text-glacier-mint"
                                : "border-border-subtle bg-canvas text-text-muted"
                            }`}
                          >
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={() => togglePatScope(scope)}
                              className="accent-strata-teal"
                            />
                            {scope}
                          </label>
                        );
                      })}
                    </div>
                  </fieldset>
                  <Button
                    type="submit"
                    variant="primary"
                    disabled={!patName.trim() || patScopes.length === 0}
                  >
                    Generate PAT
                  </Button>
                </form>

                {createdSecret && (
                  <div
                    role="status"
                    data-testid="pat-secret-banner"
                    className="mt-4 rounded-lg border border-glacier-mint/50 bg-abyss-teal/25 p-3"
                  >
                    <p className="text-xs font-semibold text-link">
                      Copy your new Personal Access Token now — it will not be shown again.
                    </p>
                    <div className="mt-2 flex flex-wrap items-center gap-2">
                      <code className="flex-1 break-all rounded bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary">
                        {createdSecret}
                      </code>
                      <Button size="sm" variant="secondary" onClick={handleCopySecret}>
                        {copiedSecret ? "Copied" : "Copy"}
                      </Button>
                    </div>
                  </div>
                )}
              </Panel>

              <Panel title="Active Personal Access Tokens" actions={<Badge variant="neutral">{pats.length}</Badge>}>
                {loading ? (
                  <p className="text-xs text-text-muted">Loading tokens…</p>
                ) : pats.length === 0 ? (
                  <EmptyState
                    title="No Personal Access Tokens"
                    description="Create a scoped strv_pat_ token for CLI Git operations or API integrations."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {pats.map((tok) => (
                      <li key={tok.id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{tok.name}</span>
                            <code className="font-mono text-xs text-text-muted">{tok.token_prefix}…</code>
                            {tok.revoked_at && <Badge variant="danger">Revoked</Badge>}
                          </div>
                          <div className="flex flex-wrap gap-1">
                            {tok.scopes.map((s) => (
                              <Badge key={s} variant="gate">{s}</Badge>
                            ))}
                          </div>
                        </div>
                        {!tok.revoked_at && (
                          <Button size="sm" variant="danger" onClick={() => handleRevokePat(tok.id)}>
                            Revoke
                          </Button>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}

          {/* Organizations */}
          {section === "organizations" && (
            <Panel
              title="Organizations"
              description="Organizations your personal account belongs to."
              actions={
                <Button size="sm" variant="secondary" onClick={() => navigate("/orgs/new")}>
                  New organization
                </Button>
              }
            >
              {organizations.filter((o) => !o.is_personal).length === 0 ? (
                <EmptyState
                  title="No organizations yet"
                  description="Create an organization to collaborate with teams and manage shared repositories."
                />
              ) : (
                <ul className="divide-y divide-border-subtle">
                  {organizations
                    .filter((o) => !o.is_personal)
                    .map((org) => {
                      const path = org.full_path || org.slug;
                      return (
                        <li key={org.org_id || path} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                          <div className="flex min-w-0 items-center gap-3">
                            <Avatar
                              kind="org"
                              src={org.avatar_url}
                              name={org.display_name || org.slug}
                              seed={path}
                              size="md"
                            />
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="truncate text-sm font-medium text-text-primary">
                                  {org.display_name || org.slug}
                                </span>
                                <span className="font-mono text-xs text-text-muted">{path}</span>
                                {org.role && <Badge variant="neutral">{org.role}</Badge>}
                              </div>
                            </div>
                          </div>
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => navigate(buildOrgSettingsPath(org))}
                          >
                            Settings
                          </Button>
                        </li>
                      );
                    })}
                </ul>
              )}
            </Panel>
          )}

          {/* Teams */}
          {section === "teams" && (
            <Panel
              title="Teams"
              description="Teams across your organizations."
              actions={<Badge variant="neutral">{teams.length}</Badge>}
            >
              {loading ? (
                <p className="text-xs text-text-muted">Loading teams…</p>
              ) : teams.length === 0 ? (
                <EmptyState
                  title="No teams found"
                  description="You are not a member of any organization teams yet."
                />
              ) : (
                <ul className="divide-y divide-border-subtle">
                  {teams.map((team) => (
                    <li key={`${team.orgPath}:${team.id}`} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-medium text-text-primary">{team.name}</span>
                          <Badge variant="core">{team.orgPath}</Badge>
                        </div>
                        {team.description && (
                          <p className="mt-0.5 text-xs text-text-muted">{team.description}</p>
                        )}
                      </div>
                      <div className="flex items-center gap-2">
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            navigate(
                              `/${encodePathSegments(team.orgPath)}/-/teams/${encodeURIComponent(team.slug)}/settings`,
                            )
                          }
                        >
                          Settings
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => navigate(`/${encodePathSegments(team.orgPath)}?tab=teams`)}
                        >
                          View teams
                        </Button>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </Panel>
          )}

          {/* Repositories */}
          {section === "repositories" && (
            <Panel
              title="Personal repositories"
              description="Repositories owned by your personal account."
              actions={
                <Button size="sm" variant="secondary" onClick={() => navigate("/new")}>
                  New repository
                </Button>
              }
            >
              {loading ? (
                <p className="text-xs text-text-muted">Loading repositories…</p>
              ) : repos.length === 0 ? (
                <EmptyState
                  title="No personal repositories"
                  description="Create a new repository under your personal account to get started."
                />
              ) : (
                <ul className="divide-y divide-border-subtle">
                  {repos.map((repo) => {
                    const owner = repo.owner_slug || username;
                    const repoPath = `/${encodePathSegments(owner)}/${encodeURIComponent(repo.name)}`;
                    return (
                      <li key={repo.id || `${owner}/${repo.name}`} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <button
                              type="button"
                              onClick={() => navigate(repoPath)}
                              className="cursor-pointer font-mono text-sm font-medium text-link hover:underline"
                            >
                              {owner}/{repo.name}
                            </button>
                            {repo.visibility && <Badge variant="neutral">{repo.visibility}</Badge>}
                          </div>
                          {repo.description && (
                            <p className="mt-0.5 text-xs text-text-muted">{repo.description}</p>
                          )}
                        </div>
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => navigate(`${repoPath}/settings`)}
                        >
                          Settings
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </Panel>
          )}

          {/* Saved replies */}
          {section === "saved-replies" && (
            <div className="space-y-4">
              <Panel
                title="Add a saved reply"
                description="Reusable Markdown snippets for pull request reviews and issue comments."
              >
                <form onSubmit={handleAddSavedReply} className="space-y-3">
                  <div>
                    <label htmlFor="saved-reply-title" className="block text-xs font-medium text-text-muted">
                      Saved reply title
                    </label>
                    <input
                      id="saved-reply-title"
                      value={replyTitle}
                      onChange={(e) => setReplyTitle(e.target.value)}
                      placeholder="LGTM with nits"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <div>
                    <label htmlFor="saved-reply-body" className="block text-xs font-medium text-text-muted">
                      Reply body
                    </label>
                    <textarea
                      id="saved-reply-body"
                      rows={3}
                      value={replyBody}
                      onChange={(e) => setReplyBody(e.target.value)}
                      placeholder="Looks good overall — left a couple of minor suggestions."
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <Button type="submit" variant="primary" disabled={!isReplyDirty}>
                    Add saved reply
                  </Button>
                </form>
              </Panel>

              <Panel title="Saved replies" actions={<Badge variant="neutral">{savedReplies.length}</Badge>}>
                {savedReplies.length === 0 ? (
                  <EmptyState
                    title="No saved replies yet"
                    description="Create reusable replies above to speed up code reviews."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {savedReplies.map((reply) => (
                      <li key={reply.id} className="flex flex-wrap items-start justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0 space-y-1">
                          <p className="text-sm font-medium text-text-primary">{reply.title}</p>
                          <p className="whitespace-pre-wrap text-xs text-text-muted">{reply.body}</p>
                        </div>
                        <Button size="sm" variant="danger" onClick={() => handleDeleteSavedReply(reply.id)}>
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export default UserSettingsPage;
