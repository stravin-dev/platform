import { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertBanner,
  ApiError,
  Avatar,
  Badge,
  Button,
  EmptyState,
  ModalDialog,
  OrgPathLabel,
  apiClient,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type RepositoryItem,
  type StravinApiClient,
  type UpdateUserProfileInput,
  type UserContributionsView,
  type UserProfileView,
} from "@stravin/ui";
import { ContributionHeatmap } from "./ContributionHeatmap";
import { RepositoriesListView } from "./RepositoriesListView";
import { UserActivityView } from "./UserActivityView";
import {
  aggregateLanguages,
  displayHost,
  formatRoleLabel,
  languageColor,
  primaryLanguageOf,
  safeHttpsUrl,
} from "./helpers";

export type UserTab = "overview" | "repositories" | "activity";

const MAX_PINNED_REPOS = 6;

function orgRoutePath(fullPath: string): string {
  const encoded = fullPath
    .split("/")
    .filter(Boolean)
    .map((seg) => encodeURIComponent(seg))
    .join("/");
  return `/${encoded}`;
}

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

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Edit profile"
      size="md"
      closeLabel="Close edit profile"
      bodyClassName="space-y-3.5 px-5 py-4"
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
      footer={
        <>
          <Button size="sm" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button size="sm" variant="secondary" type="submit" disabled={saving}>
            {saving ? "Saving…" : "Save profile"}
          </Button>
        </>
      }
    >
          {error && <AlertBanner variant="error">{error}</AlertBanner>}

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
    </ModalDialog>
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
  const [pinningRepoId, setPinningRepoId] = useState<string | null>(null);
  const [customizePinsOpen, setCustomizePinsOpen] = useState(false);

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

  const handleTogglePin = async (repo: RepositoryItem, nextPinned: boolean) => {
    if (!profile || pinningRepoId) return;
    const currentIds = profile.pinned_repo_ids ?? [];
    let nextPinnedIds: string[];
    if (nextPinned) {
      const alreadyPinned = currentIds.some(
        (id) => id === repo.id || id === repo.full_name || id === repo.name,
      );
      if (alreadyPinned || currentIds.length >= MAX_PINNED_REPOS) return;
      nextPinnedIds = [...currentIds, repo.id];
    } else {
      nextPinnedIds = currentIds.filter(
        (id) => id !== repo.id && id !== repo.full_name && id !== repo.name,
      );
    }

    const previousProfile = profile;
    setPinningRepoId(repo.id);
    setError(null);
    setProfile({ ...profile, pinned_repo_ids: nextPinnedIds });
    try {
      const updated = await client.updateUserProfile(profile.username, {
        pinned_repo_ids: nextPinnedIds,
      });
      setProfile(updated);
    } catch (err) {
      setProfile(previousProfile);
      setError(
        err instanceof Error ? err.message : "Failed to update pinned repositories",
      );
    } finally {
      setPinningRepoId(null);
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
      if (matched.length > 0) return matched.slice(0, MAX_PINNED_REPOS);
    }
    return repos.slice(0, MAX_PINNED_REPOS);
  }, [profile, repos]);

  const topLanguages = useMemo(() => aggregateLanguages(repos).slice(0, 5), [repos]);

  const totalStars = useMemo(
    () => repos.reduce((sum, repo) => sum + (repo.star_count ?? 0), 0),
    [repos],
  );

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

  const selectTab = (next: UserTab) => {
    setTab(next);
    if (onNavigate) {
      const base = `/${encodeURIComponent(profile.username)}`;
      onNavigate(next === "overview" ? base : `${base}?tab=${next}`);
    }
  };

  const pinnedIds = profile.pinned_repo_ids ?? [];
  const isRepoExplicitlyPinned = (repo: RepositoryItem) =>
    pinnedIds.some(
      (id) => id === repo.id || id === repo.full_name || id === repo.name,
    );

  return (
    <div className="w-full space-y-5">
      {error && <AlertBanner variant="error">{error}</AlertBanner>}

      {/* Compact Org-Aligned Top Identity Header (shared across all user tabs) */}
      <section
        aria-label="User profile header"
        data-testid="user-profile-header"
        className="rounded-lg border border-border-subtle bg-surface p-4"
      >
        <div className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex min-w-0 items-start gap-4">
            <Avatar
              kind="user"
              src={profile.avatar_url}
              seed={profile.username}
              name={displayName}
              alt={`${displayName} avatar`}
              size="xl"
              className="shrink-0 border-2 border-glacier-mint/60"
            />
            <div className="min-w-0 space-y-1.5">
              <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                <h1 className="truncate font-display text-xl font-bold text-text-primary">
                  {displayName}
                </h1>
                <p className="font-mono text-sm text-text-muted">@{profile.username}</p>
              </div>

              {profile.bio && (
                <p className="text-sm leading-relaxed text-text-primary/90">{profile.bio}</p>
              )}

              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-text-muted">
                {profile.company && (
                  <span className="truncate text-text-primary">{profile.company}</span>
                )}
                {profile.location && <span className="truncate">{profile.location}</span>}
                {safeWebsite && (
                  <a
                    href={safeWebsite}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="truncate text-glacier-mint hover:underline"
                  >
                    {displayHost(safeWebsite)}
                  </a>
                )}
                <span>
                  <strong className="font-semibold text-text-primary">
                    {profile.follower_count}
                  </strong>{" "}
                  followers
                </span>
                <span>
                  <strong className="font-semibold text-text-primary">
                    {profile.following_count}
                  </strong>{" "}
                  following
                </span>
                <span
                  className={
                    signingActive ? "font-medium text-glacier-mint" : "text-text-muted"
                  }
                >
                  {signingActive
                    ? "GPG & SSH Commit Signing"
                    : "No signing keys registered"}
                </span>
              </div>
            </div>
          </div>

          {/* Profile Actions */}
          <div className="flex shrink-0 flex-wrap items-center gap-2">
            {isSelf ? (
              <>
                <Button variant="ghost" size="sm" onClick={() => setEditOpen(true)}>
                  Edit profile
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() =>
                    go(
                      `/new?returnTo=${encodeURIComponent(
                        tab === "overview"
                          ? `/${encodeURIComponent(profile.username)}`
                          : `/${encodeURIComponent(profile.username)}?tab=${tab}`,
                      )}`,
                    )
                  }
                >
                  + New Repository
                </Button>
                <Button variant="ghost" size="sm" onClick={() => go("/settings")}>
                  Keys
                </Button>
              </>
            ) : (
              <Button
                variant={profile.is_following ? "ghost" : "secondary"}
                size="sm"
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
        </div>
      </section>

      {tab === "overview" && (
        <div
          data-testid="user-overview-grid"
          className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_250px] 2xl:grid-cols-[minmax(0,1fr)_300px]"
        >
          {/* Main Column */}
          <div className="min-w-0 space-y-5">
            {/* Pinned Repositories Strip */}
            <section aria-label="Pinned Repositories" className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <h2 className="font-display text-sm font-semibold text-text-primary">
                    Pinned Repositories
                  </h2>
                  <span className="text-xs text-text-muted">
                    {pinnedRepos.length} pinned
                  </span>
                </div>
                <div className="flex items-center gap-3">
                  {isSelf && repos.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setCustomizePinsOpen((prev) => !prev)}
                      className="cursor-pointer text-xs font-medium text-glacier-mint hover:underline"
                    >
                      {customizePinsOpen ? "Done customizing" : "Customize pins"}
                    </button>
                  )}
                  {repos.length > 0 && (
                    <button
                      type="button"
                      onClick={() => selectTab("repositories")}
                      className="cursor-pointer text-xs text-text-muted hover:text-glacier-mint"
                    >
                      View all ({repos.length})
                    </button>
                  )}
                </div>
              </div>

              {customizePinsOpen && isSelf && repos.length > 0 && (
                <div
                  data-testid="customize-pins-panel"
                  className="rounded-lg border border-border-subtle bg-surface p-3.5"
                >
                  <div className="mb-2.5 flex items-center justify-between gap-2 text-xs">
                    <span className="font-medium text-text-primary">
                      Select up to {MAX_PINNED_REPOS} repositories to pin
                    </span>
                    <span className="font-mono text-text-muted">
                      {pinnedIds.length} / {MAX_PINNED_REPOS} pinned
                    </span>
                  </div>
                  <ul className="divide-y divide-border-subtle">
                    {repos.map((repo) => {
                      const pinned = isRepoExplicitlyPinned(repo);
                      const busy = pinningRepoId === repo.id;
                      const limitReached = !pinned && pinnedIds.length >= MAX_PINNED_REPOS;
                      return (
                        <li
                          key={repo.id}
                          className="flex items-center justify-between gap-2 py-2 text-xs"
                        >
                          <span className="min-w-0 truncate font-mono text-text-primary">
                            {repo.full_name || `${repo.owner_slug}/${repo.name}`}
                          </span>
                          <Button
                            size="sm"
                            variant={pinned ? "secondary" : "ghost"}
                            disabled={busy || limitReached}
                            onClick={() => void handleTogglePin(repo, !pinned)}
                          >
                            {busy ? "Saving…" : pinned ? "Unpin" : "Pin"}
                          </Button>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              )}

              {pinnedRepos.length === 0 ? (
                <EmptyState
                  title="No pinned repositories yet"
                  description="Public repositories owned by this user will appear here once created."
                />
              ) : (
                <div
                  data-testid="pinned-repos-grid"
                  className="grid grid-cols-1 gap-3 sm:grid-cols-2 2xl:grid-cols-4"
                >
                  {pinnedRepos.map((repo) => {
                    const lang = primaryLanguageOf(repo);
                    const repoHref = `/${encodePathSegments(repo.owner_slug)}/${encodeURIComponent(repo.name)}`;
                    const repoLabel = repo.full_name || `${repo.owner_slug}/${repo.name}`;
                    return (
                      <a
                        key={repo.id}
                        href={repoHref}
                        aria-label={repoLabel}
                        onClick={(e) => {
                          if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
                            return;
                          }
                          e.preventDefault();
                          go(repoHref);
                        }}
                        className="group flex cursor-pointer flex-col justify-between rounded-lg border border-border-subtle bg-surface p-4 transition-colors hover:border-accent-fg/50 hover:bg-surface-elevated/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link"
                      >
                        <div>
                          <div className="flex items-start justify-between gap-2">
                            <span className="truncate text-left font-mono text-sm font-semibold text-glacier-mint group-hover:underline">
                              {repoLabel}
                            </span>
                            <Badge variant="neutral">
                              {repo.visibility === "private" ? "Private" : "Public"}
                            </Badge>
                          </div>
                          <p className="mt-2 line-clamp-2 text-xs leading-relaxed text-text-muted">
                            {repo.description?.trim() || "No description provided."}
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
                      </a>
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

            {/* Recent Contribution Activity Summary */}
            <section
              aria-label="Recent Contribution Activity"
              className="rounded-lg border border-border-subtle bg-surface p-4"
            >
              <div className="mb-3 flex items-center justify-between gap-2">
                <h2 className="font-display text-sm font-semibold text-text-primary">
                  Recent Contribution Activity
                </h2>
                <div className="flex items-center gap-3">
                  <span className="text-xs text-text-muted">
                    {contributions?.to ? contributions.to.slice(0, 7) : "Last 52 weeks"}
                  </span>
                  <button
                    type="button"
                    onClick={() => selectTab("activity")}
                    className="cursor-pointer text-xs text-glacier-mint hover:underline"
                  >
                    View full activity
                  </button>
                </div>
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
                      <Badge variant="core">{day.total_count} total</Badge>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>

          {/* Right Metadata Rail (matches OrgProfilePage) */}
          <aside
            aria-label="Profile sidebar"
            data-testid="user-overview-right-rail"
            className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:flex lg:flex-col"
          >
            {/* Organizations Card */}
            <section
              aria-label="Organizations"
              className="rounded-lg border border-border-subtle bg-surface p-4"
            >
              <div className="mb-3 flex items-center justify-between gap-2">
                <h2 className="font-display text-sm font-semibold text-text-primary">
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
                        className="flex w-full cursor-pointer items-start justify-between gap-2 rounded-lg border border-border-subtle bg-canvas px-3 py-2.5 text-left transition-colors hover:border-strata-teal/60"
                      >
                        <div className="flex min-w-0 flex-1 items-start gap-2.5">
                          <Avatar
                            kind={org.is_personal ? "user" : "org"}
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

            {/* Top Languages Card */}
            <section
              aria-label="Top Languages"
              className="rounded-lg border border-border-subtle bg-surface p-4"
            >
              <h2 className="mb-3 font-display text-sm font-semibold text-text-primary">
                Top Languages
              </h2>
              {topLanguages.length === 0 ? (
                <p className="text-xs text-text-muted">No language statistics yet.</p>
              ) : (
                <div className="space-y-3">
                  <div className="flex h-2 w-full overflow-hidden rounded-full bg-surface-elevated">
                    {topLanguages.map((lang) => (
                      <div
                        key={lang.name}
                        title={`${lang.name} ${lang.percentage.toFixed(1)}%`}
                        style={{
                          width: `${lang.percentage}%`,
                          backgroundColor: languageColor(lang.name),
                        }}
                      />
                    ))}
                  </div>
                  <ul className="space-y-1.5 text-xs">
                    {topLanguages.map((lang) => (
                      <li key={lang.name} className="flex items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-2 text-text-primary">
                          <span
                            aria-hidden="true"
                            className="h-2.5 w-2.5 rounded-full"
                            style={{ backgroundColor: languageColor(lang.name) }}
                          />
                          {lang.name}
                        </span>
                        <span className="font-mono text-text-muted">
                          {lang.percentage.toFixed(1)}%
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </section>

            {/* User Stats Card */}
            <section
              aria-label="User Stats"
              className="rounded-lg border border-border-subtle bg-surface p-4"
            >
              <h2 className="mb-3 font-display text-sm font-semibold text-text-primary">
                Stats
              </h2>
              <dl className="space-y-2 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-text-muted">Repositories</dt>
                  <dd className="font-mono font-semibold text-text-primary">
                    {repos.length}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-text-muted">Total stars</dt>
                  <dd className="font-mono font-semibold text-text-primary">
                    {totalStars}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-text-muted">Contributions (1y)</dt>
                  <dd className="font-mono font-semibold text-text-primary">
                    {contributions?.total_contributions ?? 0}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-text-muted">Followers</dt>
                  <dd className="font-mono font-semibold text-text-primary">
                    {profile.follower_count}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-text-muted">Following</dt>
                  <dd className="font-mono font-semibold text-text-primary">
                    {profile.following_count}
                  </dd>
                </div>
              </dl>
            </section>
          </aside>
        </div>
      )}

      {tab === "repositories" && (
        <RepositoriesListView
          repos={repos}
          sectionLabel="User repositories"
          searchPlaceholder={`Find a repository for @${profile.username}…`}
          emptyDescription="Create a repository to get started."
          canCreateRepo={isSelf}
          canAdmin={isSelf}
          showSidebar={true}
          showPinnedFilter={true}
          pinScopeLabel="profile overview"
          pinnedRepoIds={profile.pinned_repo_ids ?? []}
          canPinRepos={isSelf}
          pinningRepoId={pinningRepoId}
          maxPinnedRepos={MAX_PINNED_REPOS}
          onSelectRepo={(repo) =>
            go(`/${encodePathSegments(repo.owner_slug)}/${encodeURIComponent(repo.name)}`)
          }
          onCreateRepo={() =>
            go(
              `/new?returnTo=${encodeURIComponent(`/${encodeURIComponent(profile.username)}?tab=repositories`)}`,
            )
          }
          onTogglePin={handleTogglePin}
        />
      )}

      {tab === "activity" && (
        <UserActivityView
          username={profile.username}
          contributions={contributions}
          repos={repos}
          onSelectRepo={(repo) =>
            go(`/${encodePathSegments(repo.owner_slug)}/${encodeURIComponent(repo.name)}`)
          }
        />
      )}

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
