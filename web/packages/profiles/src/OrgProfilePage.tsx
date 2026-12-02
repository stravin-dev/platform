import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ApiError,
  Avatar,
  AvatarUploader,
  Badge,
  Button,
  EmptyState,
  SelectMenu,
  apiClient,
  encodePathSegments,
  formatDocumentTitle,
  useAuth,
  useDocumentTitle,
  type OrgInvitation,
  type OrgMemberView,
  type OrgRole,
  type OrgTeamView,
  type OrganizationView,
  type PermissionProvenanceEntry,
  type RecentPullRequest,
  type RepositoryItem,
  type SelectMenuOption,
  type StravinApiClient,
  type TeamRoleBinding,
  type TeamTargetType,
} from "@stravin/ui";
import {
  DeleteOrgModal,
  InviteMemberModal,
  ORG_ROLES,
  ORG_SLASH_HINT,
  blockSlashKeyDown,
  canCreateRepoWithRole,
  countOrgOwners,
  stripOrgSlashes,
  validateOrgDisplayName,
  validateOrgSlug,
} from "./OrgLifecycleModals";
import { OrgPullsTab } from "./OrgPullsTab";
import { PermissionProvenanceBadge } from "./PermissionProvenanceBadge";
import {
  aggregateLanguages,
  displayHost,
  formatRelativeTime,
  formatRoleLabel,
  languageColor,
  primaryLanguageOf,
  safeHttpsUrl,
} from "./helpers";

export interface OrgProfilePageProps {
  org: string;
  initialTab?: OrgTab;
  onNavigate?: (path: string) => void;
  onOpenSettings?: () => void;
  client?: StravinApiClient;
}

type OrgTab = "overview" | "repositories" | "pulls" | "people" | "teams" | "settings";

const ORG_TAB_TITLE_LABELS: Record<Exclude<OrgTab, "overview">, string> = {
  repositories: "Repositories",
  pulls: "Pull Requests",
  people: "People",
  teams: "Teams",
  settings: "Settings",
};

const MAX_SUBORG_DEPTH = 3;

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

export function OrgProfilePage({
  org,
  initialTab = "overview",
  onNavigate,
  onOpenSettings,
  client = apiClient,
}: OrgProfilePageProps) {
  const { session } = useAuth();
  const [tab, setTab] = useState<OrgTab>(initialTab);
  const [profile, setProfile] = useState<OrganizationView | null>(null);
  const orgTitleName = profile?.display_name?.trim() || org;
  useDocumentTitle(
    tab === "overview"
      ? formatDocumentTitle(orgTitleName, "Organization")
      : formatDocumentTitle(orgTitleName, ORG_TAB_TITLE_LABELS[tab], "Organization"),
  );
  const [repos, setRepos] = useState<RepositoryItem[]>([]);
  const [orgPulls, setOrgPulls] = useState<RecentPullRequest[]>([]);
  const [members, setMembers] = useState<OrgMemberView[]>([]);
  const [teams, setTeams] = useState<OrgTeamView[]>([]);
  const [childOrgs, setChildOrgs] = useState<OrganizationView[]>([]);
  const [invitations, setInvitations] = useState<OrgInvitation[]>([]);
  const [teamsRestricted, setTeamsRestricted] = useState(false);
  const [provenanceByPrincipal, setProvenanceByPrincipal] = useState<
    Record<string, PermissionProvenanceEntry[]>
  >({});

  // Sub-organization creation state
  const [subOrgFormOpen, setSubOrgFormOpen] = useState(false);
  const [subOrgSlug, setSubOrgSlug] = useState("");
  const [subOrgName, setSubOrgName] = useState("");
  const [subOrgDesc, setSubOrgDesc] = useState("");
  const [subOrgSlugSlashBlocked, setSubOrgSlugSlashBlocked] = useState(false);
  const [subOrgNameSlashBlocked, setSubOrgNameSlashBlocked] = useState(false);
  const [subOrgBusy, setSubOrgBusy] = useState(false);
  const [subOrgError, setSubOrgError] = useState<string | null>(null);
  const [activeSubOrgTooltipId, setActiveSubOrgTooltipId] = useState<string | null>(null);

  // Team overlay role bindings state
  const [expandedTeam, setExpandedTeam] = useState<string | null>(null);
  const [teamBindings, setTeamBindings] = useState<Record<string, TeamRoleBinding[]>>({});
  const [bindingTargetType, setBindingTargetType] = useState<TeamTargetType>("repo");
  const [bindingTargetId, setBindingTargetId] = useState("");
  const [bindingRole, setBindingRole] = useState<OrgRole>("read");
  const [bindingBusy, setBindingBusy] = useState(false);
  const [bindingError, setBindingError] = useState<string | null>(null);

  const [inviteModalOpen, setInviteModalOpen] = useState(false);
  const [deleteModalOpen, setDeleteModalOpen] = useState(false);
  const [memberBusy, setMemberBusy] = useState<string | null>(null);
  const [memberError, setMemberError] = useState<string | null>(null);
  const [inviteBusy, setInviteBusy] = useState<string | null>(null);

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
  const [editNameSlashBlocked, setEditNameSlashBlocked] = useState(false);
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

      const [reposRes, pullsRes, membersRes, teamsRes, invitesRes, childrenRes] = await Promise.allSettled([
        client.listOrgRepos(org),
        typeof client.listOrgPullRequests === "function"
          ? client.listOrgPullRequests(org)
          : Promise.resolve([] as RecentPullRequest[]),
        client.listOrgMembers(org),
        client.listOrgTeams(org),
        orgProfile.is_personal ? Promise.resolve([] as OrgInvitation[]) : client.listOrgInvitations(org),
        typeof client.listOrgChildren === "function"
          ? client.listOrgChildren(org)
          : Promise.resolve([] as OrganizationView[]),
      ]);

      setRepos(reposRes.status === "fulfilled" ? reposRes.value : []);
      setOrgPulls(pullsRes.status === "fulfilled" ? pullsRes.value : []);
      const loadedMembers = membersRes.status === "fulfilled" ? membersRes.value : [];
      setMembers(loadedMembers);
      setInvitations(invitesRes.status === "fulfilled" ? invitesRes.value : []);
      setChildOrgs(childrenRes.status === "fulfilled" ? childrenRes.value : []);

      // Best-effort provenance fetch for each member so badges show Inherited / Via team / Direct.
      if (
        loadedMembers.length > 0 &&
        typeof client.getPermissionProvenance === "function"
      ) {
        const targetOrgPath = orgProfile.full_path || orgProfile.slug;
        const provResults = await Promise.allSettled(
          loadedMembers.map((m) =>
            client.getPermissionProvenance(m.principal_id, targetOrgPath),
          ),
        );
        const nextProv: Record<string, PermissionProvenanceEntry[]> = {};
        loadedMembers.forEach((m, i) => {
          const r = provResults[i];
          if (r && r.status === "fulfilled" && r.value.entries.length > 0) {
            nextProv[m.principal_id] = r.value.entries;
          }
        });
        setProvenanceByPrincipal(nextProv);
      } else {
        setProvenanceByPrincipal({});
      }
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
    setTab(initialTab);
  }, [initialTab, org]);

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
    const nameErr = validateOrgDisplayName(editName, true);
    if (nameErr) {
      setError(nameErr);
      return;
    }
    setSavingSettings(true);
    setSettingsMsg(null);
    setError(null);
    const orgPath = profile.full_path || profile.slug;
    setEditNameSlashBlocked(false);
    try {
      const updated = await client.updateOrgProfile(orgPath, {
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
          <Button variant="secondary" size="sm" onClick={() => go("/")}>
            Return home
          </Button>
        }
      />
    );
  }

  const safeWebsite = safeHttpsUrl(profile.website_url);
  const callerMember = session.authenticated
    ? members.find(
        (m) => m.username.toLowerCase() === session.username?.toLowerCase(),
      )
    : undefined;
  const callerRole = (callerMember?.role ?? "").toLowerCase();
  const isOwner =
    session.authenticated && callerRole === "owner";
  const isAdmin =
    session.authenticated &&
    (session.role?.toLowerCase() === "admin" ||
      callerRole === "owner" ||
      callerRole === "admin");
  const canCreateRepo =
    session.authenticated &&
    (isAdmin || canCreateRepoWithRole(callerMember?.role));
  const isPersonalOrg = Boolean(profile.is_personal);
  const ownerCount = countOrgOwners(members);

  const orgFullPath = profile.full_path || profile.slug;
  const orgPathSegments = orgFullPath.split("/").filter(Boolean);
  const orgDepth = profile.depth ?? Math.max(0, orgPathSegments.length - 1);
  const canCreateSubOrg = isAdmin && !isPersonalOrg && orgDepth < MAX_SUBORG_DEPTH;

  const handleCreateSubOrg = async (e: React.FormEvent) => {
    e.preventDefault();
    const validationErr = validateOrgSlug(subOrgSlug) ?? validateOrgDisplayName(subOrgName);
    if (validationErr) {
      setSubOrgError(validationErr);
      return;
    }
    const cleanSlug = subOrgSlug.trim().toLowerCase();
    const cleanName = subOrgName.trim() || cleanSlug;
    setSubOrgBusy(true);
    setSubOrgError(null);
    try {
      const created = await client.createOrg({
        slug: cleanSlug,
        display_name: cleanName,
        description: subOrgDesc.trim() || undefined,
        parent_id: profile.id,
        parent_path: orgFullPath,
      });
      setChildOrgs((prev) => [...prev, created]);
      setSubOrgSlug("");
      setSubOrgName("");
      setSubOrgDesc("");
      setSubOrgSlugSlashBlocked(false);
      setSubOrgNameSlashBlocked(false);
      setSubOrgFormOpen(false);
    } catch (err) {
      setSubOrgError(
        err instanceof Error ? err.message : "Failed to create sub-organization",
      );
    } finally {
      setSubOrgBusy(false);
    }
  };

  const handleToggleTeamBindings = async (teamSlug: string) => {
    if (expandedTeam === teamSlug) {
      setExpandedTeam(null);
      return;
    }
    setExpandedTeam(teamSlug);
    setBindingError(null);
    if (typeof client.listTeamRoleBindings !== "function") return;
    try {
      const bindings = await client.listTeamRoleBindings(orgFullPath, teamSlug);
      setTeamBindings((prev) => ({ ...prev, [teamSlug]: bindings }));
    } catch (err) {
      setBindingError(
        err instanceof Error ? err.message : "Failed to load team role bindings",
      );
    }
  };

  const handleAddTeamBinding = async (e: React.FormEvent, teamSlug: string) => {
    e.preventDefault();
    const targetId = bindingTargetId.trim();
    if (!targetId) {
      setBindingError("Target ID (repository or organization) is required.");
      return;
    }
    setBindingBusy(true);
    setBindingError(null);
    try {
      const created = await client.addTeamRoleBinding(orgFullPath, teamSlug, {
        target_type: bindingTargetType,
        target_id: targetId,
        role: bindingRole,
      });
      setTeamBindings((prev) => ({
        ...prev,
        [teamSlug]: [...(prev[teamSlug] ?? []), created],
      }));
      setBindingTargetId("");
    } catch (err) {
      setBindingError(
        err instanceof Error ? err.message : "Failed to add team role binding",
      );
    } finally {
      setBindingBusy(false);
    }
  };

  const handleDeleteTeamBinding = async (teamSlug: string, bindingId: string) => {
    setBindingBusy(true);
    setBindingError(null);
    try {
      await client.deleteTeamRoleBinding(orgFullPath, teamSlug, bindingId);
      setTeamBindings((prev) => ({
        ...prev,
        [teamSlug]: (prev[teamSlug] ?? []).filter((b) => b.id !== bindingId),
      }));
    } catch (err) {
      setBindingError(
        err instanceof Error ? err.message : "Failed to remove team role binding",
      );
    } finally {
      setBindingBusy(false);
    }
  };

  const handleRoleChange = async (member: OrgMemberView, nextRole: OrgRole) => {
    setMemberBusy(member.username);
    setMemberError(null);
    try {
      const updated = await client.updateOrgMemberRole(
        orgFullPath,
        member.username,
        nextRole,
      );
      setMembers((prev) =>
        prev.map((m) =>
          m.username === member.username ? { ...m, role: updated.role } : m,
        ),
      );
    } catch (err) {
      setMemberError(
        err instanceof Error ? err.message : "Failed to update member role",
      );
    } finally {
      setMemberBusy(null);
    }
  };

  const handleRemoveMember = async (member: OrgMemberView) => {
    setMemberBusy(member.username);
    setMemberError(null);
    try {
      await client.removeOrgMember(orgFullPath, member.username);
      setMembers((prev) => prev.filter((m) => m.username !== member.username));
    } catch (err) {
      setMemberError(
        err instanceof Error ? err.message : "Failed to remove organization member",
      );
    } finally {
      setMemberBusy(null);
    }
  };

  const handleRevokeInvitation = async (inviteId: string) => {
    setInviteBusy(inviteId);
    setMemberError(null);
    try {
      await client.revokeOrgInvitation(orgFullPath, inviteId);
      setInvitations((prev) => prev.filter((inv) => inv.id !== inviteId));
    } catch (err) {
      setMemberError(
        err instanceof Error ? err.message : "Failed to revoke invitation",
      );
    } finally {
      setInviteBusy(null);
    }
  };

  const renderRepoList = () => (
    <section aria-label="Organization repositories" className="rounded-lg border border-border-subtle bg-surface">
      <div className="flex flex-wrap items-center gap-2 border-b border-border-subtle p-3">
        <input
          type="search"
          aria-label="Find a repository"
          value={repoQuery}
          onChange={(e) => setRepoQuery(e.target.value)}
          placeholder={`Find a repository in ${profile.slug}…`}
          className="min-w-[12rem] flex-1 rounded-md border border-border-subtle bg-canvas px-3 py-1.5 text-xs text-text-primary outline-none focus:border-link"
        />
        <SelectMenu
          ariaLabel="Filter by type"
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
                      onClick={() => go(`/${repo.owner_slug || orgFullPath}/${repo.name}`)}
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
          <Avatar
            kind="org"
            src={profile.avatar_url}
            seed={orgFullPath}
            name={profile.display_name || profile.slug}
            alt={`${profile.display_name || profile.slug} avatar`}
            size="xl"
          />

          <div className="min-w-0 space-y-1">
            {orgPathSegments.length > 1 && (
              <nav
                aria-label="Organization hierarchy"
                className="flex flex-wrap items-center gap-1 font-mono text-xs text-text-muted"
              >
                {orgPathSegments.map((seg, idx) => {
                  const ancestorPath = orgPathSegments.slice(0, idx + 1).join("/");
                  const isCurrent = idx === orgPathSegments.length - 1;
                  return (
                    <span key={ancestorPath} className="inline-flex items-center gap-1">
                      {idx > 0 && <span aria-hidden="true">/</span>}
                      {isCurrent ? (
                        <span className="font-semibold text-text-primary">{seg}</span>
                      ) : (
                        <button
                          type="button"
                          onClick={() => go(`/${ancestorPath}`)}
                          className="cursor-pointer text-glacier-mint hover:underline"
                        >
                          {seg}
                        </button>
                      )}
                    </span>
                  );
                })}
              </nav>
            )}
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="font-display text-xl font-bold text-text-primary">
                {profile.display_name || profile.slug}
              </h1>
              <span className="font-mono text-sm text-text-muted">@{orgFullPath}</span>
              {orgDepth > 0 && <Badge variant="core">Depth {orgDepth}</Badge>}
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

        {(canCreateRepo || isAdmin) && (
          <div className="flex shrink-0 flex-wrap items-center gap-2">
            {canCreateRepo && (
              <Button
                size="sm"
                variant="secondary"
                onClick={() => go(`/new?owner=${encodeURIComponent(orgFullPath)}`)}
              >
                + New Repository
              </Button>
            )}
            {isAdmin && !isPersonalOrg && (
              <Button size="sm" variant="ghost" onClick={() => setInviteModalOpen(true)}>
                Invite member
              </Button>
            )}
            {isAdmin && (
              <Button
                size="sm"
                variant="ghost"
                onClick={() => (onOpenSettings ? onOpenSettings() : setTab("settings"))}
              >
                Org settings
              </Button>
            )}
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
            {
              id: "pulls",
              label: "Pull Requests",
              count: orgPulls.filter((pr) => pr.state === "OPEN" || pr.state === "DRAFT").length,
            },
            { id: "people", label: "People", count: profile.member_count || members.length },
            { id: "teams", label: "Teams", count: profile.team_count || teams.length },
            ...(isAdmin ? [{ id: "settings" as const, label: "Settings" }] : []),
          ] as Array<{ id: OrgTab; label: string; count?: number }>
        ).map((item) => (
          <button
            key={item.id}
            type="button"
            onClick={() => {
              if (item.id === "settings" && onOpenSettings) {
                onOpenSettings();
              } else {
                setTab(item.id);
              }
            }}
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

      {tab === "overview" && (
        <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_250px] 2xl:grid-cols-[minmax(0,1fr)_300px]">
          {/* Left Main Column */}
          <div className="min-w-0 space-y-5">
            {/* Sub-Organizations (Nested Org Hierarchy) */}
            {!isPersonalOrg && (childOrgs.length > 0 || canCreateSubOrg) && (
              <section
                aria-label="Sub-organizations"
                className="rounded-lg border border-border-subtle bg-surface p-4"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h2 className="font-display text-sm font-semibold text-text-primary">
                      Sub-Organizations ({childOrgs.length})
                    </h2>
                    <p className="text-xs text-text-muted">
                      Nested organizations structure repository hierarchy and inherited administration (max depth {MAX_SUBORG_DEPTH}).
                    </p>
                  </div>
                  {canCreateSubOrg && (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        setSubOrgError(null);
                        setSubOrgFormOpen((prev) => !prev);
                      }}
                    >
                      + New Sub-Organization
                    </Button>
                  )}
                </div>

                {subOrgFormOpen && canCreateSubOrg && (
                  <form
                    onSubmit={(e) => void handleCreateSubOrg(e)}
                    className="mt-3 space-y-2.5 rounded-md border border-border-subtle bg-canvas p-3"
                  >
                    {subOrgError && (
                      <div
                        role="alert"
                        className="rounded border border-accent-fg/40 bg-accent-fg-subtle px-3 py-1.5 text-xs text-accent-fg"
                      >
                        {subOrgError}
                      </div>
                    )}
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      <label className="block">
                        <span className="text-xs font-medium text-text-muted">
                          Sub-org slug ({orgFullPath}/...)
                        </span>
                        <input
                          type="text"
                          required
                          value={subOrgSlug}
                          onKeyDown={(e) =>
                            blockSlashKeyDown(e, () => setSubOrgSlugSlashBlocked(true))
                          }
                          onChange={(e) => {
                            const { value, stripped } = stripOrgSlashes(e.target.value);
                            setSubOrgSlug(value);
                            setSubOrgSlugSlashBlocked(stripped);
                          }}
                          placeholder="payments"
                          className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-link"
                        />
                        {subOrgSlugSlashBlocked && (
                          <span className="mt-1 block text-xs text-accent-fg" role="status">
                            {ORG_SLASH_HINT}
                          </span>
                        )}
                      </label>
                      <label className="block">
                        <span className="text-xs font-medium text-text-muted">Display name</span>
                        <input
                          type="text"
                          value={subOrgName}
                          onKeyDown={(e) =>
                            blockSlashKeyDown(e, () => setSubOrgNameSlashBlocked(true))
                          }
                          onChange={(e) => {
                            const { value, stripped } = stripOrgSlashes(e.target.value);
                            setSubOrgName(value);
                            setSubOrgNameSlashBlocked(stripped);
                          }}
                          placeholder="Payments Engineering"
                          className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-link"
                        />
                        {subOrgNameSlashBlocked && (
                          <span className="mt-1 block text-xs text-accent-fg" role="status">
                            {ORG_SLASH_HINT}
                          </span>
                        )}
                      </label>
                    </div>
                    <label className="block">
                      <span className="text-xs font-medium text-text-muted">Description</span>
                      <input
                        type="text"
                        value={subOrgDesc}
                        onChange={(e) => setSubOrgDesc(e.target.value)}
                        placeholder="Optional sub-organization description"
                        className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-link"
                      />
                    </label>
                    <div className="flex items-center gap-2">
                      <Button type="submit" size="sm" variant="primary" disabled={subOrgBusy}>
                        {subOrgBusy ? "Creating…" : "Create sub-organization"}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => setSubOrgFormOpen(false)}
                      >
                        Cancel
                      </Button>
                    </div>
                  </form>
                )}

                {childOrgs.length > 0 && (
                  <div
                    data-testid="sub-orgs-grid"
                    className="mt-3 grid grid-cols-[repeat(auto-fill,minmax(min(100%,210px),260px))] gap-3"
                  >
                    {childOrgs.map((child) => {
                      const childName = child.display_name || child.slug;
                      const childPath = child.full_path || `${orgFullPath}/${child.slug}`;
                      const tooltipId = `sub-org-tooltip-${child.id}`;
                      const isTooltipOpen = activeSubOrgTooltipId === child.id;
                      return (
                        <article
                          key={child.id}
                          onMouseEnter={() => setActiveSubOrgTooltipId(child.id)}
                          onMouseLeave={() =>
                            setActiveSubOrgTooltipId((prev) => (prev === child.id ? null : prev))
                          }
                          onFocus={() => setActiveSubOrgTooltipId(child.id)}
                          onBlur={(e) => {
                            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                              setActiveSubOrgTooltipId((prev) =>
                                prev === child.id ? null : prev,
                              );
                            }
                          }}
                          onKeyDown={(e) => {
                            if (e.key === "Escape") {
                              setActiveSubOrgTooltipId((prev) =>
                                prev === child.id ? null : prev,
                              );
                            }
                          }}
                          className="relative flex min-w-0 flex-col justify-between rounded-md border border-border-subtle bg-canvas p-3 transition-colors hover:border-strata-teal/60"
                        >
                          <div className="flex min-w-0 items-center justify-between gap-2">
                            <button
                              type="button"
                              onClick={() => go(`/${childPath}`)}
                              aria-describedby={isTooltipOpen ? tooltipId : undefined}
                              title={`${childName} (@${childPath})`}
                              className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-sm text-left font-mono text-xs font-semibold text-glacier-mint hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-link"
                            >
                              <Avatar
                                kind="org"
                                src={child.avatar_url}
                                seed={childPath}
                                name={childName}
                                size="xs"
                              />
                              <span className="min-w-0 truncate">{childName}</span>
                            </button>
                            <Badge variant="neutral" className="shrink-0 whitespace-nowrap">
                              Depth {child.depth ?? orgDepth + 1}
                            </Badge>
                          </div>
                          <div className="mt-1 min-w-0 truncate font-mono text-[11px] text-text-muted">
                            @{childPath}
                          </div>
                          {child.description && (
                            <p className="mt-1.5 line-clamp-2 text-xs text-text-muted">
                              {child.description}
                            </p>
                          )}
                          {isTooltipOpen && (
                            <div
                              id={tooltipId}
                              role="tooltip"
                              className="pointer-events-none absolute bottom-full left-0 z-20 mb-1.5 w-max max-w-[min(20rem,calc(100vw-2rem))] whitespace-normal break-words rounded-md border border-border-subtle bg-surface-elevated px-2.5 py-1.5 text-xs text-text-primary shadow-md"
                            >
                              <div className="font-mono font-semibold text-text-primary">
                                {childName}
                              </div>
                              <div className="font-mono text-[11px] text-text-muted">
                                @{childPath}
                              </div>
                            </div>
                          )}
                        </article>
                      );
                    })}
                  </div>
                )}
              </section>
            )}

            {/* Pinned Repositories Strip */}
            <section aria-label="Pinned Repositories" className="space-y-3">
              <div className="flex items-center justify-between">
                <h2 className="font-display text-sm font-semibold text-text-primary">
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
                              onClick={() => go(`/${repo.owner_slug || orgFullPath}/${repo.name}`)}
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
                <h2 className="font-display text-sm font-semibold text-text-primary">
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
                        onClick={() => go(`/${encodeURIComponent(m.username)}`)}
                        className="cursor-pointer rounded-full transition-transform hover:scale-105"
                      >
                        <Avatar
                          kind="user"
                          src={m.avatar_url}
                          seed={m.username}
                          name={m.display_name || m.username}
                          size="md"
                        />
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

            {/* Verified Domain & Auth Card */}
            <section className="rounded-lg border border-border-subtle bg-surface p-4 md:col-span-2 lg:col-span-1">
              <h2 className="mb-2.5 font-display text-sm font-semibold text-text-primary">
                Verified Domain &amp; Auth
              </h2>
              <div className="flex items-center justify-between gap-2">
                <span className="truncate font-mono text-xs text-text-primary">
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

      {tab === "pulls" && (
        <OrgPullsTab
          org={org}
          pulls={orgPulls}
          loading={loading}
          client={client}
          onNavigate={go}
        />
      )}

      {tab === "people" && (
        <div className="space-y-5">
          {memberError && (
            <div
              role="alert"
              className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-4 py-2.5 text-xs text-accent-fg"
            >
              {memberError}
            </div>
          )}

          <section className="rounded-lg border border-border-subtle bg-surface">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
              <h2 className="font-display text-sm font-semibold text-text-primary">
                Organization Members ({members.length})
              </h2>
              {isAdmin && !isPersonalOrg && (
                <Button size="sm" variant="secondary" onClick={() => setInviteModalOpen(true)}>
                  Invite member
                </Button>
              )}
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
                {members.map((m) => {
                  const normalizedRole = (m.role ?? "read").toLowerCase() as OrgRole;
                  const isSelfMember =
                    session.authenticated &&
                    m.username.toLowerCase() === session.username?.toLowerCase();
                  const isSoleOwner = normalizedRole === "owner" && ownerCount <= 1;
                  const canManageMember =
                    !isPersonalOrg &&
                    (isOwner ||
                      (isAdmin && normalizedRole !== "owner") ||
                      isSelfMember);
                  const busy = memberBusy === m.username;
                  const roleOptions = isOwner
                    ? ORG_ROLES
                    : ORG_ROLES.filter((r) => r !== "owner");

                  return (
                    <li
                      key={m.principal_id}
                      className="flex flex-col justify-between gap-3 px-4 py-3 sm:flex-row sm:items-center"
                    >
                      <button
                        type="button"
                        onClick={() => go(`/${encodeURIComponent(m.username)}`)}
                        className="flex cursor-pointer items-center gap-3 text-left"
                      >
                        <Avatar
                          kind="user"
                          src={m.avatar_url}
                          seed={m.username}
                          name={m.display_name || m.username}
                          size="lg"
                        />
                        <div>
                          <div className="text-sm font-medium text-text-primary hover:text-link">
                            {m.display_name || m.username}
                          </div>
                          <div className="font-mono text-xs text-text-muted">@{m.username}</div>
                        </div>
                      </button>

                      <div className="flex flex-col items-start gap-1.5 sm:items-end">
                        <div className="flex flex-wrap items-center gap-2">
                          {canManageMember ? (
                            <>
                              <select
                                aria-label={`Role for ${m.username}`}
                                value={ORG_ROLES.includes(normalizedRole) ? normalizedRole : "read"}
                                disabled={isSoleOwner || busy}
                                title={
                                  isSoleOwner
                                    ? "Promote another member to Owner before demoting or leaving"
                                    : undefined
                                }
                                onChange={(e) =>
                                  void handleRoleChange(m, e.target.value as OrgRole)
                                }
                                className="rounded-md border border-border-subtle bg-canvas px-2 py-1 font-mono text-xs text-text-primary outline-none focus:border-link disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                {(isSoleOwner ? ORG_ROLES : roleOptions).map((r) => (
                                  <option key={r} value={r}>
                                    {r}
                                  </option>
                                ))}
                              </select>
                              <Button
                                size="sm"
                                variant="danger"
                                disabled={isSoleOwner || busy}
                                title={
                                  isSoleOwner
                                    ? "Promote another member to Owner before demoting or leaving"
                                    : undefined
                                }
                                onClick={() => void handleRemoveMember(m)}
                              >
                                {isSelfMember ? "Leave organization" : "Remove"}
                              </Button>
                            </>
                          ) : (
                            <Badge variant="core">{formatRoleLabel(m.role)}</Badge>
                          )}
                          <Badge variant="neutral">{m.visibility}</Badge>
                          <PermissionProvenanceBadge
                            entries={provenanceByPrincipal[m.principal_id]}
                          />
                        </div>
                        {canManageMember && isSoleOwner && (
                          <p className="text-[11px] text-accent-index">
                            Promote another member to Owner before demoting or leaving
                          </p>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </section>

          {isAdmin && !isPersonalOrg && (
            <section className="rounded-lg border border-border-subtle bg-surface">
              <div className="border-b border-border-subtle px-4 py-3">
                <h2 className="font-display text-sm font-semibold text-text-primary">
                  Pending Invitations ({invitations.length})
                </h2>
              </div>
              {invitations.length === 0 ? (
                <div className="p-6">
                  <EmptyState
                    title="No pending invitations"
                    description="Invite teammates by email. They will appear here until they accept or you revoke the invite."
                  />
                </div>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full text-left text-xs">
                    <thead className="border-b border-border-subtle text-[11px] uppercase tracking-wider text-text-muted">
                      <tr>
                        <th className="px-4 py-2.5 font-medium">Email</th>
                        <th className="px-4 py-2.5 font-medium">Role</th>
                        <th className="px-4 py-2.5 font-medium">Expires</th>
                        <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-border-subtle">
                      {invitations.map((inv) => (
                        <tr key={inv.id}>
                          <td className="px-4 py-3 font-mono text-text-primary">{inv.email}</td>
                          <td className="px-4 py-3">
                            <Badge variant="core">{inv.role}</Badge>
                          </td>
                          <td className="px-4 py-3 text-text-muted">
                            {inv.expires_at ? inv.expires_at.slice(0, 10) : "—"}
                          </td>
                          <td className="px-4 py-3 text-right">
                            <Button
                              size="sm"
                              variant="danger"
                              disabled={inviteBusy === inv.id}
                              onClick={() => void handleRevokeInvitation(inv.id)}
                            >
                              {inviteBusy === inv.id ? "Revoking…" : "Revoke"}
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          )}
        </div>
      )}

      {tab === "teams" && (
        <section className="rounded-lg border border-border-subtle bg-surface">
          <div className="border-b border-border-subtle px-4 py-3">
            <h2 className="font-display text-sm font-semibold text-text-primary">
              Teams ({teams.length})
            </h2>
            <p className="mt-0.5 text-xs text-text-muted">
              Cross-cutting people overlays that grant targeted roles on repositories or sub-organizations across org boundaries.
            </p>
          </div>
          {bindingError && (
            <div
              role="alert"
              className="mx-4 mt-3 rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
            >
              {bindingError}
            </div>
          )}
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
                description="Teams provide cross-cutting role overlays (such as security auditors or release engineers) across repositories and sub-organizations."
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {teams.map((team) => {
                const isExpanded = expandedTeam === team.slug;
                const bindings = teamBindings[team.slug] ?? [];
                return (
                  <li key={team.id} className="px-4 py-3.5">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <div>
                        <div className="font-display text-sm font-semibold text-text-primary">
                          {team.name}
                        </div>
                        <div className="font-mono text-xs text-text-muted">@{team.slug}</div>
                        {team.description && (
                          <p className="mt-1 text-xs text-text-muted">{team.description}</p>
                        )}
                      </div>
                      <div className="flex items-center gap-2">
                        <Badge variant="neutral">
                          {team.member_count} member{team.member_count === 1 ? "" : "s"}
                        </Badge>
                        {onNavigate && !isPersonalOrg && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() =>
                              onNavigate(
                                `/${encodePathSegments(org)}/-/teams/${encodeURIComponent(team.slug)}/settings`,
                              )
                            }
                          >
                            Settings
                          </Button>
                        )}
                        {isAdmin && !isPersonalOrg && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => void handleToggleTeamBindings(team.slug)}
                          >
                            {isExpanded ? "Hide role bindings" : "Manage role bindings"}
                          </Button>
                        )}
                      </div>
                    </div>

                    {isExpanded && (
                      <div className="mt-3 space-y-3 rounded-md border border-border-subtle bg-canvas p-3">
                        <div className="text-xs font-semibold text-text-primary">
                          Team Role Bindings ({bindings.length})
                        </div>
                        {bindings.length === 0 ? (
                          <p className="text-xs text-text-muted">
                            No cross-cutting role bindings configured for this team yet.
                          </p>
                        ) : (
                          <ul className="divide-y divide-border-subtle">
                            {bindings.map((b) => (
                              <li
                                key={b.id}
                                className="flex flex-wrap items-center justify-between gap-2 py-2 first:pt-0 last:pb-0 text-xs"
                              >
                                <div className="flex items-center gap-2 font-mono">
                                  <Badge variant="core">{b.target_type}</Badge>
                                  <span className="text-text-primary">{b.target_id}</span>
                                  <Badge variant="review">{b.role}</Badge>
                                </div>
                                <Button
                                  size="sm"
                                  variant="danger"
                                  disabled={bindingBusy}
                                  onClick={() => void handleDeleteTeamBinding(team.slug, b.id)}
                                >
                                  Remove
                                </Button>
                              </li>
                            ))}
                          </ul>
                        )}

                        <form
                          onSubmit={(e) => void handleAddTeamBinding(e, team.slug)}
                          className="flex flex-wrap items-end gap-2 border-t border-border-subtle pt-3"
                        >
                          <label className="block">
                            <span className="text-[11px] text-text-muted">Target type</span>
                            <select
                              aria-label="Binding target type"
                              value={bindingTargetType}
                              onChange={(e) =>
                                setBindingTargetType(e.target.value as TeamTargetType)
                              }
                              className="mt-1 block rounded-md border border-border-subtle bg-canvas px-2 py-1 font-mono text-xs text-text-primary"
                            >
                              <option value="repo">repo</option>
                              <option value="org">org</option>
                            </select>
                          </label>
                          <label className="min-w-[12rem] flex-1">
                            <span className="text-[11px] text-text-muted">Target ID / path</span>
                            <input
                              type="text"
                              aria-label="Binding target ID"
                              value={bindingTargetId}
                              onChange={(e) => setBindingTargetId(e.target.value)}
                              placeholder="org_payments or acme/eng/api"
                              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1 font-mono text-xs text-text-primary outline-none focus:border-link"
                            />
                          </label>
                          <label className="block">
                            <span className="text-[11px] text-text-muted">Role</span>
                            <select
                              aria-label="Binding role"
                              value={bindingRole}
                              onChange={(e) => setBindingRole(e.target.value as OrgRole)}
                              className="mt-1 block rounded-md border border-border-subtle bg-canvas px-2 py-1 font-mono text-xs text-text-primary"
                            >
                              {ORG_ROLES.map((r) => (
                                <option key={r} value={r}>
                                  {r}
                                </option>
                              ))}
                            </select>
                          </label>
                          <Button type="submit" size="sm" variant="secondary" disabled={bindingBusy}>
                            Add binding
                          </Button>
                        </form>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      )}

      {tab === "settings" && (
        <div className="space-y-5">
          {isAdmin && (
            <section className="rounded-lg border border-border-subtle bg-surface p-5">
              <h2 className="mb-3 font-display text-sm font-semibold text-text-primary">
                Organization Avatar
              </h2>
              <AvatarUploader
                kind="org"
                name={profile.display_name || profile.slug}
                seed={orgFullPath}
                avatarUrl={profile.avatar_url}
                onUpload={async (file) => {
                  const updated = await client.uploadOrgAvatar(orgFullPath, file);
                  setProfile(updated);
                }}
                onDelete={async () => {
                  const updated = await client.deleteOrgAvatar(orgFullPath);
                  setProfile(updated);
                }}
              />
            </section>
          )}

          <section className="rounded-lg border border-border-subtle bg-surface p-5">
            <h2 className="font-display text-sm font-semibold text-text-primary">
              Organization Settings
            </h2>
            <p className="mt-1 text-xs text-text-muted">
              Update public organization metadata and verified domain details.
            </p>

            {settingsMsg && (
              <div className="mt-3 rounded-md border border-strata-teal/40 bg-strata-teal/15 px-3 py-2 text-xs text-link">
                {settingsMsg}
              </div>
            )}

            <form onSubmit={(e) => void handleSaveOrgSettings(e)} className="mt-4 max-w-xl space-y-3.5">
              <label className="block">
                <span className="text-xs font-medium text-text-muted">Display name</span>
                <input
                  type="text"
                  value={editName}
                  onKeyDown={(e) => blockSlashKeyDown(e, () => setEditNameSlashBlocked(true))}
                  onChange={(e) => {
                    const { value, stripped } = stripOrgSlashes(e.target.value);
                    setEditName(value);
                    setEditNameSlashBlocked(stripped);
                  }}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
                />
                {editNameSlashBlocked && (
                  <span className="mt-1 block text-xs text-accent-fg" role="status">
                    {ORG_SLASH_HINT}
                  </span>
                )}
              </label>
              <label className="block">
                <span className="text-xs font-medium text-text-muted">Description</span>
                <textarea
                  rows={3}
                  value={editDesc}
                  onChange={(e) => setEditDesc(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
                />
              </label>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="block">
                  <span className="text-xs font-medium text-text-muted">Location</span>
                  <input
                    type="text"
                    value={editLocation}
                    onChange={(e) => setEditLocation(e.target.value)}
                    className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
                  />
                </label>
                <label className="block">
                  <span className="text-xs font-medium text-text-muted">Verified domain</span>
                  <input
                    type="text"
                    value={editDomain}
                    onChange={(e) => setEditDomain(e.target.value)}
                    placeholder="stravin.dev"
                    className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
                  />
                </label>
              </div>
              <label className="block">
                <span className="text-xs font-medium text-text-muted">Website (https://)</span>
                <input
                  type="url"
                  value={editWebsite}
                  onChange={(e) => setEditWebsite(e.target.value)}
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
                />
              </label>
              <div className="pt-1">
                <Button type="submit" variant="secondary" size="sm" disabled={savingSettings}>
                  {savingSettings ? "Saving…" : "Save changes"}
                </Button>
              </div>
            </form>
          </section>

          {isOwner && !isPersonalOrg && (
            <section
              aria-label="Danger Zone"
              className="rounded-lg border border-accent-fg/50 bg-surface p-5"
            >
              <h2 className="font-display text-sm font-semibold text-accent-fg">
                Danger Zone
              </h2>
              <div className="mt-3 flex flex-col justify-between gap-3 sm:flex-row sm:items-center">
                <div className="space-y-1">
                  <p className="text-xs font-semibold text-text-primary">
                    Delete this organization
                  </p>
                  <p className="text-xs text-text-muted">
                    Permanently deletes{" "}
                    <strong className="text-text-primary">@{orgFullPath}</strong> and all{" "}
                    <strong className="text-text-primary">
                      {repos.length} repositor{repos.length === 1 ? "y" : "ies"}
                    </strong>{" "}
                    inside it. This action cannot be undone.
                  </p>
                </div>
                <Button
                  size="sm"
                  variant="danger"
                  onClick={() => setDeleteModalOpen(true)}
                >
                  Delete this organization
                </Button>
              </div>
            </section>
          )}
        </div>
      )}

      <InviteMemberModal
        open={inviteModalOpen}
        orgSlug={orgFullPath}
        canInviteOwner={isOwner}
        client={client}
        onClose={() => setInviteModalOpen(false)}
        onInvited={(created) => {
          setInvitations((prev) => [...prev, created]);
          setTab("people");
        }}
      />

      <DeleteOrgModal
        open={deleteModalOpen}
        orgSlug={orgFullPath}
        orgDisplayName={profile.display_name || profile.slug}
        repoCount={repos.length}
        client={client}
        onClose={() => setDeleteModalOpen(false)}
        onDeleted={() => {
          setDeleteModalOpen(false);
          go(session.username ? `/${encodeURIComponent(session.username)}` : "/");
        }}
      />
    </div>
  );
}
