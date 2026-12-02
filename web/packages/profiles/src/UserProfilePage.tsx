import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import {
  ApiError,
  Avatar,
  Badge,
  Button,
  EmptyState,
  OrgPathLabel,
  SelectMenu,
  apiClient,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type RepositoryItem,
  type SelectMenuOption,
  type StravinApiClient,
  type UpdateUserProfileInput,
  type UserContributionsView,
  type UserProfileView,
} from "@stravin/ui";
import { ContributionHeatmap } from "./ContributionHeatmap";
import {
  displayHost,
  formatRelativeTime,
  formatRoleLabel,
  languageColor,
  primaryLanguageOf,
  safeHttpsUrl,
} from "./helpers";

export type UserTab = "overview" | "repositories" | "activity";

function orgRoutePath(fullPath: string): string {
  const encoded = fullPath
    .split("/")
    .filter(Boolean)
    .map((seg) => encodeURIComponent(seg))
    .join("/");
  return `/${encoded}`;
}

const REPO_TYPE_OPTIONS: readonly SelectMenuOption<"" | "public" | "private">[] = [
  { value: "", label: "All" },
  { value: "public", label: "Public" },
  { value: "private", label: "Private" },
];

const REPO_SORT_OPTIONS: readonly SelectMenuOption<"updated" | "name" | "stars">[] = [
  { value: "updated", label: "Updated" },
  { value: "name", label: "Name" },
  { value: "stars", label: "Stars" },
];

export interface UserProfilePageProps {
  username: string;
  initialTab?: UserTab;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

interface EditProfileModalProps {
  open: boolean;
  profile: UserProfileView;
  saving: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (input: UpdateUserProfileInput) => Promise<void>;
}

function EditProfileModal({
  open,
  profile,
  saving,
  error,
  onClose,
  onSave,
}: EditProfileModalProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const [displayName, setDisplayName] = useState(profile.display_name);
  const [bio, setBio] = useState(profile.bio);
  const [company, setCompany] = useState(profile.company);
  const [location, setLocation] = useState(profile.location);
  const [websiteUrl, setWebsiteUrl] = useState(profile.website_url);

  useEffect(() => {
    setDisplayName(profile.display_name);
    setBio(profile.bio);
    setCompany(profile.company);
    setLocation(profile.location);
    setWebsiteUrl(profile.website_url);
  }, [profile, open]);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) {
      if (typeof dialog.showModal === "function") {
        dialog.showModal();
      } else {
        dialog.setAttribute("open", "");
      }
    } else if (!open && dialog.open) {
      if (typeof dialog.close === "function") {
        dialog.close();
      } else {
        dialog.removeAttribute("open");
      }
    }
  }, [open]);

  if (!open) return null;

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={titleId}
      onClose={onClose}
      onClick={(event) => {
        if (event.target === dialogRef.current) onClose();
      }}
      className="m-auto w-[min(32rem,92vw)] rounded-xl border border-border-subtle bg-surface p-0 text-text-primary shadow-2xl"
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void onSave({
            display_name: displayName,
            bio,
            company,
            location,
            website_url: websiteUrl,
          });
        }}
        className="flex flex-col"
      >
        <div className="flex items-center justify-between border-b border-border-subtle px-5 py-4">
          <h2 id={titleId} className="font-display text-base font-semibold text-text-primary">
            Edit profile
          </h2>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label="Close edit profile">
            Close
          </Button>
        </div>

        <div className="space-y-3.5 px-5 py-4">
          {error && (
            <div
              role="alert"
              className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
            >
              {error}
            </div>
          )}

          <label className="block">
            <span className="text-xs font-medium text-text-muted">Display name</span>
            <input
              type="text"
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              maxLength={120}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            />
          </label>

          <label className="block">
            <span className="text-xs font-medium text-text-muted">Bio</span>
            <textarea
              rows={3}
              value={bio}
              onChange={(e) => setBio(e.target.value)}
              maxLength={500}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            />
          </label>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="block">
              <span className="text-xs font-medium text-text-muted">Company</span>
              <input
                type="text"
                value={company}
                onChange={(e) => setCompany(e.target.value)}
                maxLength={120}
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
              />
            </label>

            <label className="block">
              <span className="text-xs font-medium text-text-muted">Location</span>
              <input
                type="text"
                value={location}
                onChange={(e) => setLocation(e.target.value)}
                maxLength={120}
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
              />
            </label>
          </div>

          <label className="block">
            <span className="text-xs font-medium text-text-muted">Website (https://)</span>
            <input
              type="url"
              value={websiteUrl}
              onChange={(e) => setWebsiteUrl(e.target.value)}
              placeholder="https://stravin.dev"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            />
          </label>
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-border-subtle px-5 py-3">
          <Button size="sm" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button size="sm" variant="secondary" type="submit" disabled={saving}>
            {saving ? "Saving…" : "Save profile"}
          </Button>
        </div>
      </form>
    </dialog>
  );
}

export function UserProfilePage({
  username,
  initialTab,
  onNavigate,
  client = apiClient,
}: UserProfilePageProps) {
  const { session, openAuthModal } = useAuth();
  const [tab, setTab] = useState<UserTab>(initialTab ?? "overview");

  useEffect(() => {
    setTab(initialTab ?? "overview");
  }, [initialTab, username]);
  const [profile, setProfile] = useState<UserProfileView | null>(null);
  const profileDisplayName = profile?.display_name?.trim();
  const userTitleLabel =
    profileDisplayName && profileDisplayName !== username
      ? `${username} (${profileDisplayName})`
      : username;
  useDocumentTitle(formatDocumentTitle(userTitleLabel, "Profile"));
  const [repos, setRepos] = useState<RepositoryItem[]>([]);
  const [contributions, setContributions] = useState<UserContributionsView | null>(null);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [editOpen, setEditOpen] = useState(false);
  const [savingProfile, setSavingProfile] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);
  const [followBusy, setFollowBusy] = useState(false);

  // Repositories tab filter state
  const [repoQuery, setRepoQuery] = useState("");
  const [repoType, setRepoType] = useState<"" | "public" | "private">("");
  const [repoLang, setRepoLang] = useState("");
  const [repoSort, setRepoSort] = useState<"updated" | "name" | "stars">("updated");

  const isSelf =
    session.authenticated &&
    session.username?.toLowerCase() === username.toLowerCase();

  const loadData = useCallback(async () => {
    setLoading(true);
    setError(null);
    setNotFound(false);

    try {
      const userProfile = await client.getUserProfile(username);
      setProfile(userProfile);

      const [repoResult, contribResult] = await Promise.allSettled([
        client.listUserRepos(username),
        client.getUserContributions(username),
      ]);

      if (repoResult.status === "fulfilled") {
        setRepos(repoResult.value);
      } else {
        setRepos([]);
      }
      if (contribResult.status === "fulfilled") {
        setContributions(contribResult.value);
      } else {
        setContributions(null);
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        setNotFound(true);
        setProfile(null);
      } else {
        setError(err instanceof Error ? err.message : "Failed to load user profile");
      }
    } finally {
      setLoading(false);
    }
  }, [client, username]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const handleToggleFollow = async () => {
    if (!profile) return;
    if (!session.authenticated) {
      openAuthModal("signin");
      return;
    }
    setFollowBusy(true);
    try {
      const res = profile.is_following
        ? await client.unfollowUser(profile.username)
        : await client.followUser(profile.username);
      setProfile((prev) =>
        prev
          ? {
              ...prev,
              is_following: res.following,
              follower_count: res.follower_count,
            }
          : prev,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update follow state");
    } finally {
      setFollowBusy(false);
    }
  };

  const handleSaveProfile = async (input: UpdateUserProfileInput) => {
    if (!profile) return;
    setSavingProfile(true);
    setEditError(null);
    try {
      const updated = await client.updateUserProfile(profile.username, input);
      setProfile(updated);
      setEditOpen(false);
    } catch (err) {
      setEditError(err instanceof Error ? err.message : "Failed to save profile");
    } finally {
      setSavingProfile(false);
    }
  };

  const pinnedRepos = useMemo(() => {
    if (!profile) return [];
    const pinIds = profile.pinned_repo_ids ?? [];
    if (pinIds.length > 0) {
      const byKey = new Map<string, RepositoryItem>();
      for (const r of repos) {
        byKey.set(r.id, r);
        byKey.set(r.full_name, r);
        byKey.set(r.name, r);
      }
      const matched = pinIds
        .map((id) => byKey.get(id))
        .filter((r): r is RepositoryItem => Boolean(r));
      if (matched.length > 0) return matched.slice(0, 4);
    }
    return repos.slice(0, 4);
  }, [profile, repos]);

  const availableLanguages = useMemo(() => {
    const set = new Set<string>();
    for (const r of repos) {
      const lang = primaryLanguageOf(r);
      if (lang) set.add(lang);
    }
    return Array.from(set).sort();
  }, [repos]);

  const filteredRepos = useMemo(() => {
    const q = repoQuery.trim().toLowerCase();
    const list = repos.filter((r) => {
      if (repoType && r.visibility !== repoType) return false;
      if (repoLang && primaryLanguageOf(r).toLowerCase() !== repoLang.toLowerCase()) {
        return false;
      }
      if (q) {
        const hay = `${r.name} ${r.full_name} ${r.description}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });

    return [...list].sort((a, b) => {
      if (repoSort === "name") return a.name.localeCompare(b.name);
      if (repoSort === "stars") return b.star_count - a.star_count;
      return Date.parse(b.updated_at) - Date.parse(a.updated_at);
    });
  }, [repos, repoQuery, repoType, repoLang, repoSort]);

  const activityEntries = useMemo(() => {
    const activeDays = (contributions?.days ?? [])
      .filter((d) => d.total_count > 0)
      .sort((a, b) => b.day.localeCompare(a.day))
      .slice(0, 12);
    return activeDays;
  }, [contributions]);

  const go = (path: string) => {
    if (onNavigate) {
      onNavigate(path);
    } else if (typeof window !== "undefined") {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new PopStateEvent("popstate"));
    }
  };

  if (loading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Loading profile for @{username}…
      </div>
    );
  }

  if (notFound || !profile) {
    return (
      <EmptyState
        title={`User @${username} not found`}
        description="This profile does not exist yet or has no public data seeded in stravin-auth."
        action={
          <Button variant="secondary" size="sm" onClick={() => go("/")}>
            Return home
          </Button>
        }
      />
    );
  }

  const safeWebsite = safeHttpsUrl(profile.website_url);
  const displayName = profile.display_name || profile.username;
  const signingActive =
    profile.commit_signing_verified ||
    profile.gpg_signing_verified ||
    profile.ssh_signing_verified;

  return (
    <div className="w-full space-y-5">
      {/* Context Tab Bar */}
      <nav
        aria-label="User profile sections"
        className="flex items-center gap-1 overflow-x-auto border-b border-border-subtle"
      >
        {(
          [
            { id: "overview", label: "Overview" },
            { id: "repositories", label: "Repositories", count: repos.length },
            { id: "activity", label: "Activity" },
          ] as Array<{ id: UserTab; label: string; count?: number }>
        ).map((item) => (
          <button
            key={item.id}
            type="button"
            onClick={() => setTab(item.id)}
            aria-current={tab === item.id ? "page" : undefined}
            className={`inline-flex shrink-0 cursor-pointer items-center gap-2 border-b-2 px-3 py-2.5 text-xs font-medium transition-colors ${
              tab === item.id
                ? "border-strata-teal text-text-primary"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            <span>{item.label}</span>
            {item.count !== undefined && (
              <span className="rounded-full bg-surface-elevated px-1.5 py-0.5 font-mono text-[10px] text-text-muted">
                {item.count}
              </span>
            )}
          </button>
        ))}
      </nav>

      {error && (
        <div
          role="alert"
          className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-4 py-2.5 text-xs text-accent-fg"
        >
          {error}
        </div>
      )}

      {/* 4-tier responsive layout: 280px left rail (>=1440px), 250px (1024-1439px), stacked (<1024px) */}
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-[250px_minmax(0,1fr)] 2xl:grid-cols-[280px_minmax(0,1fr)]">
        {/* Left Profile Rail */}
        <aside className="space-y-5">
          <div className="flex items-center gap-4 lg:flex-col lg:items-stretch lg:gap-4">
            <Avatar
              kind="user"
              src={profile.avatar_url}
              seed={profile.username}
              name={displayName}
              alt={`${displayName} avatar`}
              size="2xl"
              className="border-2 border-glacier-mint/60"
            />

            <div className="min-w-0">
              <h1 className="truncate font-display text-xl font-bold text-text-primary">
                {displayName}
              </h1>
              <p className="font-mono text-sm text-text-muted">@{profile.username}</p>
            </div>
          </div>

          {profile.bio && (
            <p className="text-sm leading-relaxed text-text-primary/90">{profile.bio}</p>
          )}

          {/* Profile Actions */}
          <div className="flex items-center gap-2">
            {isSelf ? (
              <>
                <Button
                  variant="ghost"
                  size="sm"
                  className="flex-1"
                  onClick={() => setEditOpen(true)}
                >
                  Edit profile
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => go("/settings")}
                >
                  Keys
                </Button>
              </>
            ) : (
              <Button
                variant={profile.is_following ? "ghost" : "secondary"}
                size="sm"
                className="w-full"
                disabled={followBusy}
                onClick={() => void handleToggleFollow()}
              >
                {followBusy
                  ? "Updating…"
                  : profile.is_following
                    ? "Following"
                    : "Follow"}
              </Button>
            )}
          </div>

          {/* Follower / Following counts */}
          <div className="flex items-center gap-2 text-xs text-text-muted">
            <span>
              <strong className="font-semibold text-text-primary">
                {profile.follower_count}
              </strong>{" "}
              followers
            </span>
            <span aria-hidden="true">·</span>
            <span>
              <strong className="font-semibold text-text-primary">
                {profile.following_count}
              </strong>{" "}
              following
            </span>
          </div>

          {/* Metadata list */}
          <dl className="space-y-2 border-t border-border-subtle pt-4 text-xs text-text-muted">
            {profile.company && (
              <div className="flex items-center gap-2">
                <dt className="sr-only">Company</dt>
                <dd className="truncate text-text-primary">{profile.company}</dd>
              </div>
            )}
            {profile.location && (
              <div className="flex items-center gap-2">
                <dt className="sr-only">Location</dt>
                <dd className="truncate">{profile.location}</dd>
              </div>
            )}
            {safeWebsite && (
              <div className="flex items-center gap-2">
                <dt className="sr-only">Website</dt>
                <dd className="truncate">
                  <a
                    href={safeWebsite}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-glacier-mint hover:underline"
                  >
                    {displayHost(safeWebsite)}
                  </a>
                </dd>
              </div>
            )}
            <div className="flex items-center gap-2">
              <dt className="sr-only">Commit Signing</dt>
              <dd
                className={
                  signingActive
                    ? "font-medium text-glacier-mint"
                    : "text-text-muted"
                }
              >
                {signingActive
                  ? "GPG & SSH Commit Signing"
                  : "No signing keys registered"}
              </dd>
            </div>
          </dl>

          {/* Organizations Card */}
          <section className="border-t border-border-subtle pt-4">
            <div className="mb-2.5 flex items-center justify-between gap-2">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-text-muted">
                Organizations
              </h2>
              {isSelf && (
                <button
                  type="button"
                  onClick={() => go("/orgs/new")}
                  className="cursor-pointer text-[11px] font-medium text-glacier-mint hover:underline"
                >
                  + New Organization
                </button>
              )}
            </div>
            {(profile.organizations ?? []).length === 0 ? (
              <p className="text-xs text-text-muted">No public organization memberships.</p>
            ) : (
              <div className="space-y-2">
                {profile.organizations.map((org) => {
                  const fullPath = org.full_path || org.slug;
                  return (
                    <button
                      key={org.org_id}
                      type="button"
                      onClick={() => go(orgRoutePath(fullPath))}
                      className="flex w-full cursor-pointer items-start justify-between gap-2 rounded-lg border border-border-subtle bg-surface px-3 py-2.5 text-left transition-colors hover:border-strata-teal/60"
                    >
                      <div className="flex min-w-0 flex-1 items-start gap-2.5">
                        <Avatar
                          kind="org"
                          src={org.avatar_url}
                          seed={fullPath}
                          name={org.display_name || fullPath}
                          size="xs"
                          className="mt-0.5"
                        />
                        <div className="min-w-0 flex-1">
                          <div className="font-mono text-xs font-semibold text-text-primary">
                            <OrgPathLabel path={fullPath} />
                          </div>
                          {org.display_name && (
                            <div className="truncate text-[11px] text-text-muted">
                              {org.display_name}
                            </div>
                          )}
                        </div>
                      </div>
                      <Badge variant="core" className="shrink-0 self-start">
                        {formatRoleLabel(org.role)}
                      </Badge>
                    </button>
                  );
                })}
              </div>
            )}
          </section>
        </aside>

        {/* Main Content Column */}
        <div className="min-w-0 space-y-5">
          {tab === "overview" && (
            <>
              {/* Pinned Repositories 2x2 Grid */}
              <section aria-label="Pinned Repositories" className="space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <h2 className="font-display text-sm font-semibold text-text-primary">
                    Pinned Repositories
                  </h2>
                  <div className="flex items-center gap-3">
                    {isSelf && (
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => go("/new")}
                      >
                        + New Repository
                      </Button>
                    )}
                    {repos.length > 0 && (
                      <button
                        type="button"
                        onClick={() => setTab("repositories")}
                        className="cursor-pointer text-xs text-text-muted hover:text-glacier-mint"
                      >
                        View all ({repos.length})
                      </button>
                    )}
                  </div>
                </div>

                {pinnedRepos.length === 0 ? (
                  <EmptyState
                    title="No pinned repositories yet"
                    description="Public repositories owned by this user will appear here once created."
                  />
                ) : (
                  <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                    {pinnedRepos.map((repo) => {
                      const lang = primaryLanguageOf(repo);
                      return (
                        <article
                          key={repo.id}
                          className="flex flex-col justify-between rounded-lg border border-border-subtle bg-surface p-4 transition-colors hover:border-strata-teal/60"
                        >
                          <div>
                            <div className="flex items-start justify-between gap-2">
                              <button
                                type="button"
                                onClick={() => go(`/${repo.owner_slug}/${repo.name}`)}
                                className="cursor-pointer truncate text-left font-mono text-sm font-semibold text-glacier-mint hover:underline"
                              >
                                {repo.full_name || `${repo.owner_slug}/${repo.name}`}
                              </button>
                              <Badge variant="neutral">
                                {repo.visibility === "private" ? "Private" : "Public"}
                              </Badge>
                            </div>
                            <p className="mt-2 line-clamp-2 text-xs leading-relaxed text-text-muted">
                              {repo.description || "No description provided."}
                            </p>
                          </div>

                          <div className="mt-4 flex flex-wrap items-center justify-between gap-2 text-[11px] text-text-muted">
                            <div className="flex flex-wrap items-center gap-3">
                              {lang && (
                                <span className="inline-flex items-center gap-1.5">
                                  <span
                                    aria-hidden="true"
                                    className="h-2.5 w-2.5 rounded-full"
                                    style={{ backgroundColor: languageColor(lang) }}
                                  />
                                  <span>{lang}</span>
                                </span>
                              )}
                              {repo.license_spdx && <span>{repo.license_spdx}</span>}
                              <span className="font-mono">
                                {repo.latest_release_tag || repo.default_branch || "main"}
                              </span>
                            </div>

                            <div className="flex items-center gap-1.5">
                              {repo.open_pr_count > 0 && (
                                <Badge variant="review">
                                  {repo.open_pr_count} PR{repo.open_pr_count === 1 ? "" : "s"}
                                </Badge>
                              )}
                              {repo.ci_status === "passing" && (
                                <Badge variant="success">Passing</Badge>
                              )}
                              {repo.ci_status === "running" && (
                                <Badge variant="run">Running</Badge>
                              )}
                              {repo.ci_status === "failing" && (
                                <Badge variant="danger">Failing</Badge>
                              )}
                            </div>
                          </div>
                        </article>
                      );
                    })}
                  </div>
                )}
              </section>

              {/* 52-Week Contribution Heatmap */}
              <ContributionHeatmap
                totalContributions={contributions?.total_contributions ?? 0}
                days={contributions?.days ?? []}
                from={contributions?.from}
                to={contributions?.to}
              />

              {/* Recent Contribution Activity Timeline */}
              <section
                aria-label="Recent Contribution Activity"
                className="rounded-lg border border-border-subtle bg-surface p-4"
              >
                <div className="mb-3 flex items-center justify-between">
                  <h2 className="font-display text-sm font-semibold text-text-primary">
                    Recent Contribution Activity
                  </h2>
                  <span className="text-xs text-text-muted">
                    {contributions?.to ? contributions.to.slice(0, 7) : "Last 52 weeks"}
                  </span>
                </div>

                {activityEntries.length === 0 ? (
                  <p className="py-4 text-center text-xs text-text-muted">
                    No public contribution activity recorded yet.
                  </p>
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {activityEntries.slice(0, 6).map((day) => (
                      <li
                        key={day.day}
                        className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
                      >
                        <div className="flex min-w-0 flex-wrap items-center gap-2 text-text-primary">
                          <span className="font-mono text-glacier-mint">{day.day}</span>
                          <span>
                            {day.commit_count > 0 && `${day.commit_count} commit${day.commit_count === 1 ? "" : "s"}`}
                            {day.pr_count > 0 && `${day.commit_count > 0 ? " · " : ""}${day.pr_count} PR${day.pr_count === 1 ? "" : "s"}`}
                            {day.review_count > 0 && `${day.commit_count + day.pr_count > 0 ? " · " : ""}${day.review_count} review${day.review_count === 1 ? "" : "s"}`}
                            {day.merge_count > 0 && `${day.commit_count + day.pr_count + day.review_count > 0 ? " · " : ""}${day.merge_count} Gate merge${day.merge_count === 1 ? "" : "s"}`}
                          </span>
                        </div>
                        <Badge variant="core">
                          {day.total_count} total
                        </Badge>
                      </li>
                    ))}
                  </ul>
                )}
              </section>
            </>
          )}

          {tab === "repositories" && (
            <section className="space-y-4">
              <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border-subtle bg-surface p-3">
                <input
                  type="search"
                  aria-label="Find a repository"
                  value={repoQuery}
                  onChange={(e) => setRepoQuery(e.target.value)}
                  placeholder={`Find a repository for @${profile.username}…`}
                  className="min-w-[12rem] flex-1 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-xs text-text-primary outline-none focus:border-link"
                />
                <SelectMenu
                  ariaLabel="Filter by visibility"
                  prefix="Type"
                  menuTitle="Select type"
                  value={repoType}
                  options={REPO_TYPE_OPTIONS}
                  onChange={setRepoType}
                />
                <SelectMenu
                  ariaLabel="Filter by language"
                  prefix="Language"
                  menuTitle="Select language"
                  value={repoLang}
                  options={[
                    { value: "", label: "All" },
                    ...availableLanguages.map((lang) => ({ value: lang, label: lang })),
                  ]}
                  onChange={setRepoLang}
                />
                <SelectMenu
                  ariaLabel="Sort repositories"
                  prefix="Sort"
                  menuTitle="Select order"
                  align="right"
                  value={repoSort}
                  options={REPO_SORT_OPTIONS}
                  onChange={setRepoSort}
                />
                {isSelf && (
                  <Button size="sm" variant="secondary" onClick={() => go("/new")}>
                    + New Repository
                  </Button>
                )}
              </div>

              {filteredRepos.length === 0 ? (
                <EmptyState
                  title="No matching repositories"
                  description="Try clearing your search filter or creating a repository."
                />
              ) : (
                <div className="divide-y divide-border-subtle rounded-lg border border-border-subtle bg-surface">
                  {filteredRepos.map((repo) => {
                    const lang = primaryLanguageOf(repo);
                    return (
                      <article
                        key={repo.id}
                        className="flex flex-col justify-between gap-3 p-4 sm:flex-row sm:items-center"
                      >
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <button
                              type="button"
                              onClick={() => go(`/${repo.owner_slug}/${repo.name}`)}
                              className="cursor-pointer font-mono text-sm font-semibold text-glacier-mint hover:underline"
                            >
                              {repo.name}
                            </button>
                            <Badge variant="neutral">
                              {repo.visibility === "private" ? "Private" : "Public"}
                            </Badge>
                          </div>
                          {repo.description && (
                            <p className="mt-1 text-xs text-text-muted">{repo.description}</p>
                          )}
                          <div className="mt-2 flex flex-wrap items-center gap-3 text-[11px] text-text-muted">
                            {lang && (
                              <span className="inline-flex items-center gap-1.5">
                                <span
                                  aria-hidden="true"
                                  className="h-2.5 w-2.5 rounded-full"
                                  style={{ backgroundColor: languageColor(lang) }}
                                />
                                {lang}
                              </span>
                            )}
                            {repo.license_spdx && <span>{repo.license_spdx}</span>}
                            <span>Updated {formatRelativeTime(repo.updated_at)}</span>
                          </div>
                        </div>

                        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                          <Badge variant="review">
                            {repo.open_pr_count} PR{repo.open_pr_count === 1 ? "" : "s"}
                          </Badge>
                          {repo.ci_status === "passing" && (
                            <Badge variant="success">Run: Passing</Badge>
                          )}
                          {repo.ci_status === "running" && (
                            <Badge variant="run">Run: Active</Badge>
                          )}
                          {repo.ci_status === "failing" && (
                            <Badge variant="danger">Run: Failing</Badge>
                          )}
                        </div>
                      </article>
                    );
                  })}
                </div>
              )}
            </section>
          )}

          {tab === "activity" && (
            <div className="space-y-4">
              <ContributionHeatmap
                totalContributions={contributions?.total_contributions ?? 0}
                days={contributions?.days ?? []}
                from={contributions?.from}
                to={contributions?.to}
              />
              <section className="rounded-lg border border-border-subtle bg-surface p-4">
                <h2 className="mb-3 font-display text-sm font-semibold text-text-primary">
                  Contribution Timeline
                </h2>
                {activityEntries.length === 0 ? (
                  <EmptyState
                    title="No recent activity"
                    description="Commits, pull requests, reviews, and Gate merges will appear here."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {activityEntries.map((day) => (
                      <li
                        key={day.day}
                        className="flex flex-wrap items-center justify-between gap-2 py-3 text-xs"
                      >
                        <div className="space-y-0.5">
                          <div className="font-mono font-semibold text-text-primary">
                            {day.day}
                          </div>
                          <div className="text-text-muted">
                            {day.commit_count} commits · {day.pr_count} PRs · {day.review_count} reviews · {day.merge_count} merges
                          </div>
                        </div>
                        <Badge variant="core">{day.total_count} contributions</Badge>
                      </li>
                    ))}
                  </ul>
                )}
              </section>
            </div>
          )}
        </div>
      </div>

      <EditProfileModal
        open={editOpen}
        profile={profile}
        saving={savingProfile}
        error={editError}
        onClose={() => setEditOpen(false)}
        onSave={handleSaveProfile}
      />
    </div>
  );
}
