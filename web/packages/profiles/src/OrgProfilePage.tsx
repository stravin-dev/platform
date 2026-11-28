import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError,
  Badge,
  Button,
  EmptyState,
  StravinMark,
  apiClient,
  useAuth,
  type OrgMemberView,
  type OrgTeamView,
  type OrganizationView,
  type RepositoryItem,
  type StravinApiClient,
} from "@stravin/ui";
import {
  aggregateLanguages,
  avatarColor,
  displayHost,
  formatRelativeTime,
  formatRoleLabel,
  initialsFor,
  languageColor,
  primaryLanguageOf,
  safeHttpsUrl,
} from "./helpers";

export interface OrgProfilePageProps {
  org: string;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

type OrgTab = "overview" | "repositories" | "people" | "teams" | "settings";

export function OrgProfilePage({
  org,
  onNavigate,
  client = apiClient,
}: OrgProfilePageProps) {
  const { session } = useAuth();
  const [tab, setTab] = useState<OrgTab>("overview");
  const [profile, setProfile] = useState<OrganizationView | null>(null);
  const [repos, setRepos] = useState<RepositoryItem[]>([]);
  const [members, setMembers] = useState<OrgMemberView[]>([]);
  const [teams, setTeams] = useState<OrgTeamView[]>([]);
  const [teamsRestricted, setTeamsRestricted] = useState(false);

  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Filter controls
  const [repoQuery, setRepoQuery] = useState("");
  const [repoType, setRepoType] = useState<"" | "public" | "private">("");
  const [repoLang, setRepoLang] = useState("");
  const [repoSort, setRepoSort] = useState<"updated" | "name" | "stars">("updated");

  // Settings form state
  const [editName, setEditName] = useState("");
  const [editDesc, setEditDesc] = useState("");
  const [editLocation, setEditLocation] = useState("");
  const [editDomain, setEditDomain] = useState("");
  const [editWebsite, setEditWebsite] = useState("");
  const [savingSettings, setSavingSettings] = useState(false);
  const [settingsMsg, setSettingsMsg] = useState<string | null>(null);

  const loadData = useCallback(async () => {
    setLoading(true);
    setError(null);
    setNotFound(false);
    setTeamsRestricted(false);

    try {
      const orgProfile = await client.getOrgProfile(org);
      setProfile(orgProfile);
      setEditName(orgProfile.display_name);
      setEditDesc(orgProfile.description);
      setEditLocation(orgProfile.location);
      setEditDomain(orgProfile.verified_domain);
      setEditWebsite(orgProfile.website_url);

      const [reposRes, membersRes, teamsRes] = await Promise.allSettled([
        client.listOrgRepos(org),
        client.listOrgMembers(org),
        client.listOrgTeams(org),
      ]);

      setRepos(reposRes.status === "fulfilled" ? reposRes.value : []);
      setMembers(membersRes.status === "fulfilled" ? membersRes.value : []);
      if (teamsRes.status === "fulfilled") {
        setTeams(teamsRes.value);
      } else {
        setTeams([]);
        if (
          teamsRes.reason instanceof ApiError &&
          (teamsRes.reason.status === 401 || teamsRes.reason.status === 403)
        ) {
          setTeamsRestricted(true);
        }
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        setNotFound(true);
        setProfile(null);
      } else {
        setError(err instanceof Error ? err.message : "Failed to load organization profile");
      }
    } finally {
      setLoading(false);
    }
  }, [client, org]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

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

  const topLanguages = useMemo(() => aggregateLanguages(repos).slice(0, 5), [repos]);

  const roleSummary = useMemo(() => {
    let owners = 0;
    let maintainers = 0;
    for (const m of members) {
      const role = formatRoleLabel(m.role);
      if (role === "Owner") owners += 1;
      else if (role === "Maintainer") maintainers += 1;
    }
    return { owners, maintainers };
  }, [members]);

  const go = (path: string) => {
    if (onNavigate) {
      onNavigate(path);
    } else if (typeof window !== "undefined") {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new PopStateEvent("popstate"));
    }
  };

  const handleSaveOrgSettings = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!profile) return;
    setSavingSettings(true);
    setSettingsMsg(null);
    setError(null);
    try {
      const updated = await client.updateOrgProfile(profile.slug, {
        display_name: editName,
        description: editDesc,
        location: editLocation,
        verified_domain: editDomain,
        website_url: editWebsite,
      });
      setProfile(updated);
      setSettingsMsg("Organization profile updated.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update organization settings");
    } finally {
      setSavingSettings(false);
    }
  };

  if (loading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Loading organization @{org}…
      </div>
    );
  }

  if (notFound || !profile) {
    return (
      <EmptyState
        title={`Organization @${org} not found`}
        description="This organization does not exist yet or has no public profile seeded in stravin-auth."
        action={
          <Button variant="secondary" size="sm" onClick={() => go("/stravin-dev/platform")}>
            Return to repository
          </Button>
        }
      />
    );
  }

  const safeWebsite = safeHttpsUrl(profile.website_url);
  const safeAvatar = safeHttpsUrl(profile.avatar_url);
  const isAdmin =
    session.authenticated &&
    (session.role?.toLowerCase() === "admin" ||
      members.some(
        (m) =>
          m.username.toLowerCase() === session.username?.toLowerCase() &&
          formatRoleLabel(m.role) === "Owner",
      ));

  const renderRepoList = () => (
    <section aria-label="Organization repositories" className="rounded-lg border border-border-subtle bg-surface">
      <div className="flex flex-wrap items-center gap-2 border-b border-border-subtle p-3">
        <input
          type="search"
          aria-label="Find a repository"
          value={repoQuery}
          onChange={(e) => setRepoQuery(e.target.value)}
          placeholder={`Find a repository in ${profile.slug}…`}
          className="min-w-[12rem] flex-1 rounded-md border border-border-subtle bg-basalt-950 px-3 py-1.5 text-xs text-limestone-50 outline-none focus:border-glacier-mint"
        />
        <select
          aria-label="Filter by type"
          value={repoType}
          onChange={(e) => setRepoType(e.target.value as "" | "public" | "private")}
          className="rounded-md border border-border-subtle bg-basalt-950 px-2.5 py-1.5 text-xs text-limestone-50 outline-none focus:border-glacier-mint"
        >
          <option value="">Type: All</option>
          <option value="public">Public</option>
          <option value="private">Private</option>
        </select>
        <select
          aria-label="Filter by language"
          value={repoLang}
          onChange={(e) => setRepoLang(e.target.value)}
          className="rounded-md border border-border-subtle bg-basalt-950 px-2.5 py-1.5 text-xs text-limestone-50 outline-none focus:border-glacier-mint"
        >
          <option value="">Language: All</option>
          {availableLanguages.map((lang) => (
            <option key={lang} value={lang}>
              {lang}
            </option>
          ))}
        </select>
        <select
          aria-label="Sort repositories"
          value={repoSort}
          onChange={(e) => setRepoSort(e.target.value as "updated" | "name" | "stars")}
          className="rounded-md border border-border-subtle bg-basalt-950 px-2.5 py-1.5 text-xs text-limestone-50 outline-none focus:border-glacier-mint"
        >
          <option value="updated">Sort: Updated</option>
          <option value="name">Sort: Name</option>
          <option value="stars">Sort: Stars</option>
        </select>
      </div>

      {filteredRepos.length === 0 ? (
        <div className="p-6">
          <EmptyState
            title="No repositories found"
            description="No visible repositories match the current filters."
          />
        </div>
      ) : (
        <div className="divide-y divide-border-subtle">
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
                      onClick={() => go(`/${repo.owner_slug || profile.slug}/${repo.name}`)}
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
  );

  return (
    <div className="w-full space-y-5">
      {/* Organization Header Band */}
      <header className="flex flex-col justify-between gap-4 rounded-xl border border-border-subtle bg-surface p-5 md:flex-row md:items-center">
        <div className="flex min-w-0 items-start gap-4">
          <div className="flex h-14 w-14 shrink-0 items-center justify-center rounded-xl border border-border-subtle bg-basalt-950 p-2.5">
            {safeAvatar ? (
              <img
                src={safeAvatar}
                alt={`${profile.display_name} logo`}
                className="h-full w-full rounded object-cover"
              />
            ) : (
              <StravinMark className="h-9 w-9" />
            )}
          </div>

          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="font-display text-xl font-bold text-limestone-50">
                {profile.display_name || profile.slug}
              </h1>
              <span className="font-mono text-sm text-text-muted">@{profile.slug}</span>
              {profile.domain_verified && <Badge variant="success">Verified</Badge>}
            </div>

            {profile.description && (
              <p className="text-sm text-text-muted">{profile.description}</p>
            )}

            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 pt-1 text-xs text-text-muted">
              {profile.verified_domain && (
                <span className="font-medium text-glacier-mint">
                  {profile.verified_domain}
                </span>
              )}
              {safeWebsite && !profile.verified_domain && (
                <a
                  href={safeWebsite}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-glacier-mint hover:underline"
                >
                  {displayHost(safeWebsite)}
                </a>
              )}
              {profile.location && <span>{profile.location}</span>}
              <span>
                {repos.length} repositor{repos.length === 1 ? "y" : "ies"}
              </span>
              <span>
                {profile.member_count || members.length} member
                {(profile.member_count || members.length) === 1 ? "" : "s"}
              </span>
            </div>
          </div>
        </div>

        {isAdmin && (
          <div className="flex shrink-0 items-center gap-2">
            <Button size="sm" variant="ghost" onClick={() => setTab("people")}>
              Invite member
            </Button>
            <Button size="sm" variant="secondary" onClick={() => setTab("settings")}>
              Org settings
            </Button>
          </div>
        )}
      </header>

      {/* Organization Tab Bar */}
      <nav
        aria-label="Organization sections"
        className="flex items-center gap-1 overflow-x-auto border-b border-border-subtle"
      >
        {(
          [
            { id: "overview", label: "Overview" },
            { id: "repositories", label: "Repositories", count: repos.length },
            { id: "people", label: "People", count: profile.member_count || members.length },
            { id: "teams", label: "Teams", count: profile.team_count || teams.length },
            ...(isAdmin ? [{ id: "settings" as const, label: "Settings" }] : []),
          ] as Array<{ id: OrgTab; label: string; count?: number }>
        ).map((item) => (
          <button
            key={item.id}
            type="button"
            onClick={() => setTab(item.id)}
            aria-current={tab === item.id ? "page" : undefined}
            className={`inline-flex shrink-0 cursor-pointer items-center gap-2 border-b-2 px-3 py-2.5 text-xs font-medium transition-colors ${
              tab === item.id
                ? "border-strata-teal text-limestone-50"
                : "border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            <span>{item.label}</span>
            {item.count !== undefined && (
              <span className="rounded-full bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-text-muted">
                {item.count}
              </span>
            )}
          </button>
        ))}
      </nav>

      {error && (
        <div
          role="alert"
          className="rounded-md border border-rivet-terracotta/50 bg-rivet-terracotta/15 px-4 py-2.5 text-xs text-rivet-terracotta"
        >
          {error}
        </div>
      )}

      {tab === "overview" && (
        <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_250px] 2xl:grid-cols-[minmax(0,1fr)_300px]">
          {/* Left Main Column */}
          <div className="min-w-0 space-y-5">
            {/* Pinned Repositories Strip */}
            <section aria-label="Pinned Repositories" className="space-y-3">
              <div className="flex items-center justify-between">
                <h2 className="font-display text-sm font-semibold text-limestone-50">
                  Pinned Repositories
                </h2>
                <span className="text-xs text-text-muted">{pinnedRepos.length} pinned</span>
              </div>

              {pinnedRepos.length === 0 ? (
                <EmptyState
                  title="No pinned repositories yet"
                  description="Organization repositories will appear here once created."
                />
              ) : (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 2xl:grid-cols-4">
                  {pinnedRepos.map((repo) => {
                    const lang = primaryLanguageOf(repo);
                    return (
                      <article
                        key={repo.id}
                        className="flex flex-col justify-between rounded-lg border border-border-subtle bg-surface p-3.5 transition-colors hover:border-strata-teal/60"
                      >
                        <div>
                          <div className="flex items-center justify-between gap-2">
                            <button
                              type="button"
                              onClick={() => go(`/${repo.owner_slug || profile.slug}/${repo.name}`)}
                              className="cursor-pointer truncate font-mono text-sm font-semibold text-glacier-mint hover:underline"
                            >
                              {repo.name}
                            </button>
                            {repo.latest_release_tag ? (
                              <Badge variant="core">{repo.latest_release_tag}</Badge>
                            ) : repo.open_pr_count > 0 ? (
                              <Badge variant="review">{repo.open_pr_count} PRs</Badge>
                            ) : null}
                          </div>
                          <p className="mt-2 line-clamp-2 text-xs text-text-muted">
                            {repo.description || "No description provided."}
                          </p>
                        </div>

                        <div className="mt-3 flex items-center gap-3 text-[11px] text-text-muted">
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
                        </div>
                      </article>
                    );
                  })}
                </div>
              )}
            </section>

            {renderRepoList()}
          </div>

          {/* Right Metadata Rail */}
          <aside className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:flex lg:flex-col">
            {/* People Card */}
            <section className="rounded-lg border border-border-subtle bg-surface p-4">
              <div className="mb-3 flex items-center justify-between">
                <h2 className="font-display text-sm font-semibold text-limestone-50">
                  People
                </h2>
                <button
                  type="button"
                  onClick={() => setTab("people")}
                  className="cursor-pointer text-xs text-glacier-mint hover:underline"
                >
                  View all {profile.member_count || members.length}
                </button>
              </div>

              {members.length === 0 ? (
                <p className="text-xs text-text-muted">No public members listed.</p>
              ) : (
                <>
                  <div className="flex flex-wrap items-center gap-2">
                    {members.slice(0, 6).map((m) => (
                      <button
                        key={m.principal_id}
                        type="button"
                        title={`${m.display_name || m.username} (@${m.username})`}
                        onClick={() => go(`/u/${m.username}`)}
                        className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-full font-mono text-[11px] font-semibold text-basalt-950 transition-transform hover:scale-105"
                        style={{ backgroundColor: avatarColor(m.username) }}
                      >
                        {initialsFor(m.display_name || m.username)}
                      </button>
                    ))}
                  </div>
                  <p className="mt-3 text-xs text-text-muted">
                    {roleSummary.owners} Owners · {roleSummary.maintainers} Maintainers ·{" "}
                    {profile.team_count || teams.length} Teams
                  </p>
                </>
              )}
            </section>

            {/* Top Languages Card */}
            <section className="rounded-lg border border-border-subtle bg-surface p-4">
              <h2 className="mb-3 font-display text-sm font-semibold text-limestone-50">
                Top Languages
              </h2>
              {topLanguages.length === 0 ? (
                <p className="text-xs text-text-muted">No language statistics yet.</p>
              ) : (
                <div className="space-y-3">
                  <div className="flex h-2 w-full overflow-hidden rounded-full bg-slate-800">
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

            {/* Verified Domain & Auth Card */}
            <section className="rounded-lg border border-border-subtle bg-surface p-4 md:col-span-2 lg:col-span-1">
              <h2 className="mb-2.5 font-display text-sm font-semibold text-limestone-50">
                Verified Domain &amp; Auth
              </h2>
              <div className="flex items-center justify-between gap-2">
                <span className="truncate font-mono text-xs text-limestone-50">
                  {profile.verified_domain || "No domain configured"}
                </span>
                {profile.domain_verified ? (
                  <Badge variant="success">DNS Verified</Badge>
                ) : (
                  <Badge variant="neutral">Unverified</Badge>
                )}
              </div>
              <p className="mt-2.5 text-xs leading-relaxed text-text-muted">
                Standalone <code className="font-mono text-text-primary">stravin-auth</code>{" "}
                active with GPG/SSH commit verification and optional OIDC/SCIM add-on.
              </p>
            </section>
          </aside>
        </div>
      )}

      {tab === "repositories" && renderRepoList()}

      {tab === "people" && (
        <section className="rounded-lg border border-border-subtle bg-surface">
          <div className="border-b border-border-subtle px-4 py-3">
            <h2 className="font-display text-sm font-semibold text-limestone-50">
              Organization Members ({members.length})
            </h2>
          </div>
          {members.length === 0 ? (
            <div className="p-6">
              <EmptyState
                title="No visible members"
                description="Public organization members will appear here."
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {members.map((m) => (
                <li
                  key={m.principal_id}
                  className="flex items-center justify-between gap-3 px-4 py-3"
                >
                  <button
                    type="button"
                    onClick={() => go(`/u/${m.username}`)}
                    className="flex cursor-pointer items-center gap-3 text-left"
                  >
                    <span
                      aria-hidden="true"
                      className="flex h-9 w-9 items-center justify-center rounded-full font-mono text-xs font-semibold text-basalt-950"
                      style={{ backgroundColor: avatarColor(m.username) }}
                    >
                      {initialsFor(m.display_name || m.username)}
                    </span>
                    <div>
                      <div className="text-sm font-medium text-limestone-50 hover:text-glacier-mint">
                        {m.display_name || m.username}
                      </div>
                      <div className="font-mono text-xs text-text-muted">@{m.username}</div>
                    </div>
                  </button>
                  <div className="flex items-center gap-2">
                    <Badge variant="core">{formatRoleLabel(m.role)}</Badge>
                    <Badge variant="neutral">{m.visibility}</Badge>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}

      {tab === "teams" && (
        <section className="rounded-lg border border-border-subtle bg-surface">
          <div className="border-b border-border-subtle px-4 py-3">
            <h2 className="font-display text-sm font-semibold text-limestone-50">
              Teams ({teams.length})
            </h2>
          </div>
          {teamsRestricted ? (
            <div className="p-6">
              <EmptyState
                title="Organization membership required"
                description="Sign in as a member of this organization to view teams and team memberships."
              />
            </div>
          ) : teams.length === 0 ? (
            <div className="p-6">
              <EmptyState
                title="No teams created yet"
                description="Organization teams organize review assignments and repository permissions."
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {teams.map((team) => (
                <li
                  key={team.id}
                  className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5"
                >
                  <div>
                    <div className="font-display text-sm font-semibold text-limestone-50">
                      {team.name}
                    </div>
                    <div className="font-mono text-xs text-text-muted">@{team.slug}</div>
                    {team.description && (
                      <p className="mt-1 text-xs text-text-muted">{team.description}</p>
                    )}
                  </div>
                  <Badge variant="neutral">
                    {team.member_count} member{team.member_count === 1 ? "" : "s"}
                  </Badge>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}

      {tab === "settings" && (
        <section className="rounded-lg border border-border-subtle bg-surface p-5">
          <h2 className="font-display text-sm font-semibold text-limestone-50">
            Organization Settings
          </h2>
          <p className="mt-1 text-xs text-text-muted">
            Update public organization metadata and verified domain details.
          </p>

          {settingsMsg && (
            <div className="mt-3 rounded-md border border-glacier-mint/40 bg-abyss-teal/30 px-3 py-2 text-xs text-glacier-mint">
              {settingsMsg}
            </div>
          )}

          <form onSubmit={(e) => void handleSaveOrgSettings(e)} className="mt-4 max-w-xl space-y-3.5">
            <label className="block">
              <span className="text-xs font-medium text-text-muted">Display name</span>
              <input
                type="text"
                value={editName}
                onChange={(e) => setEditName(e.target.value)}
                className="mt-1 w-full rounded-md border border-border-subtle bg-basalt-950 px-3 py-2 text-sm text-limestone-50 outline-none focus:border-glacier-mint"
              />
            </label>
            <label className="block">
              <span className="text-xs font-medium text-text-muted">Description</span>
              <textarea
                rows={3}
                value={editDesc}
                onChange={(e) => setEditDesc(e.target.value)}
                className="mt-1 w-full rounded-md border border-border-subtle bg-basalt-950 px-3 py-2 text-sm text-limestone-50 outline-none focus:border-glacier-mint"
              />
            </label>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label className="block">
                <span className="text-xs font-medium text-text-muted">Location</span>
                <input
                  type="text"
                  value={editLocation}
                  onChange={(e) => setEditLocation(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-basalt-950 px-3 py-2 text-sm text-limestone-50 outline-none focus:border-glacier-mint"
                />
              </label>
              <label className="block">
                <span className="text-xs font-medium text-text-muted">Verified domain</span>
                <input
                  type="text"
                  value={editDomain}
                  onChange={(e) => setEditDomain(e.target.value)}
                  placeholder="stravin.dev"
                  className="mt-1 w-full rounded-md border border-border-subtle bg-basalt-950 px-3 py-2 text-sm text-limestone-50 outline-none focus:border-glacier-mint"
                />
              </label>
            </div>
            <label className="block">
              <span className="text-xs font-medium text-text-muted">Website (https://)</span>
              <input
                type="url"
                value={editWebsite}
                onChange={(e) => setEditWebsite(e.target.value)}
                className="mt-1 w-full rounded-md border border-border-subtle bg-basalt-950 px-3 py-2 text-sm text-limestone-50 outline-none focus:border-glacier-mint"
              />
            </label>
            <div className="pt-1">
              <Button type="submit" variant="secondary" size="sm" disabled={savingSettings}>
                {savingSettings ? "Saving…" : "Save changes"}
              </Button>
            </div>
          </form>
        </section>
      )}
    </div>
  );
}
