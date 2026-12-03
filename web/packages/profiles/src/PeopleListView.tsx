import { useMemo, useState } from "react";
import {
  Avatar,
  Badge,
  Button,
  EmptyState,
  SelectMenu,
  useAuth,
  type OrgInvitation,
  type OrgMemberView,
  type OrgRole,
  type PermissionProvenanceEntry,
  type SelectMenuOption,
} from "@stravin/ui";
import { ORG_ROLES } from "./OrgLifecycleModals";
import { PermissionProvenanceBadge } from "./PermissionProvenanceBadge";
import { formatRoleLabel } from "./helpers";

export type PeopleSidebarFilter =
  | "all"
  | "members"
  | "pending"
  | "owners"
  | "admins"
  | "maintainers";

export type PeopleSortOrder = "status" | "name" | "role";

export type OrgPersonEntry =
  | { kind: "member"; member: OrgMemberView }
  | { kind: "invitation"; invitation: OrgInvitation };

interface SidebarFilterDef {
  id: PeopleSidebarFilter;
  label: string;
  heading: string;
  requiresInvitations?: boolean;
}

const SIDEBAR_FILTERS: readonly SidebarFilterDef[] = [
  { id: "all", label: "All", heading: "All people" },
  { id: "members", label: "Members", heading: "Active members" },
  {
    id: "pending",
    label: "Pending invitations",
    heading: "Pending invitations",
    requiresInvitations: true,
  },
  { id: "owners", label: "Owners", heading: "Owners" },
  { id: "admins", label: "Admins", heading: "Admins" },
  { id: "maintainers", label: "Maintainers", heading: "Maintainers" },
];

const PEOPLE_SORT_OPTIONS: readonly SelectMenuOption<PeopleSortOrder>[] = [
  { value: "status", label: "Status" },
  { value: "name", label: "Name" },
  { value: "role", label: "Role" },
];

const SOLE_OWNER_TOOLTIP =
  "Promote another member to Owner before demoting or leaving";

const MEMBER_ROLE_LABELS: Record<OrgRole, string> = {
  read: "Read",
  write: "Write",
  maintainer: "Maintainer",
  admin: "Admin",
  owner: "Owner",
};

const ROLE_FILTER_OPTIONS: readonly SelectMenuOption<string>[] = [
  { value: "", label: "All roles" },
  { value: "owner", label: "Owner" },
  { value: "admin", label: "Admin" },
  { value: "maintainer", label: "Maintainer" },
  { value: "write", label: "Write" },
  { value: "read", label: "Read" },
];

const ROLE_RANK: Record<string, number> = {
  owner: 0,
  admin: 1,
  maintainer: 2,
  write: 3,
  read: 4,
};

function normalizedEntryRole(entry: OrgPersonEntry): string {
  const raw = entry.kind === "member" ? entry.member.role : entry.invitation.role;
  return (raw ?? "read").trim().toLowerCase();
}

function entrySortName(entry: OrgPersonEntry): string {
  if (entry.kind === "member") {
    return (entry.member.display_name || entry.member.username).trim();
  }
  return entry.invitation.email.trim();
}

function matchesSidebarFilter(
  entry: OrgPersonEntry,
  filter: PeopleSidebarFilter,
): boolean {
  switch (filter) {
    case "all":
      return true;
    case "members":
      return entry.kind === "member";
    case "pending":
      return entry.kind === "invitation";
    case "owners":
      return normalizedEntryRole(entry) === "owner";
    case "admins":
      return normalizedEntryRole(entry) === "admin";
    case "maintainers":
      return normalizedEntryRole(entry) === "maintainer";
  }
}

export function sortPeopleEntries(
  entries: readonly OrgPersonEntry[],
  sortOrder: PeopleSortOrder,
): OrgPersonEntry[] {
  return [...entries].sort((a, b) => {
    const nameA = entrySortName(a);
    const nameB = entrySortName(b);
    const statusA = a.kind === "member" ? 0 : 1;
    const statusB = b.kind === "member" ? 0 : 1;

    if (sortOrder === "name") {
      const cmp = nameA.localeCompare(nameB, undefined, { sensitivity: "base" });
      if (cmp !== 0) return cmp;
      return statusA - statusB;
    }

    if (sortOrder === "role") {
      const rankA = ROLE_RANK[normalizedEntryRole(a)] ?? 99;
      const rankB = ROLE_RANK[normalizedEntryRole(b)] ?? 99;
      if (rankA !== rankB) return rankA - rankB;
      if (statusA !== statusB) return statusA - statusB;
      return nameA.localeCompare(nameB, undefined, { sensitivity: "base" });
    }

    // Default: "status" (active members first, then pending invitations, alphabetical within each)
    if (statusA !== statusB) return statusA - statusB;
    return nameA.localeCompare(nameB, undefined, { sensitivity: "base" });
  });
}

function PeopleFilterIcon({ filter }: { filter: PeopleSidebarFilter }) {
  const cls = "h-4 w-4 shrink-0";
  switch (filter) {
    case "all":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="6" cy="5.5" r="2.25" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M2 13C2.35 10.75 4 9.5 6 9.5C8 9.5 9.65 10.75 10 13"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
          <circle cx="11.25" cy="6.25" r="1.75" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M11 9.75C12.45 9.85 13.7 10.9 14 12.75"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "members":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="5.25" r="2.75" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M3 13.5C3.4 10.9 5.45 9.5 8 9.5C10.55 9.5 12.6 10.9 13 13.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "pending":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <rect
            x="2.25"
            y="3.5"
            width="11.5"
            height="9"
            rx="1.5"
            stroke="currentColor"
            strokeWidth="1.3"
          />
          <path
            d="M2.75 4.5L8 8.5L13.25 4.5"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "owners":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <path
            d="M8 2L13.25 4.25V7.75C13.25 10.85 10.95 13.1 8 14C5.05 13.1 2.75 10.85 2.75 7.75V4.25L8 2Z"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "admins":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <circle cx="8" cy="8" r="2.25" stroke="currentColor" strokeWidth="1.3" />
          <path
            d="M8 2V3.5M8 12.5V14M2 8H3.5M12.5 8H14M3.76 3.76L4.82 4.82M11.18 11.18L12.24 12.24M12.24 3.76L11.18 4.82M4.82 11.18L3.76 12.24"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "maintainers":
      return (
        <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className={cls}>
          <path
            d="M10.4 2.6A3.25 3.25 0 0 0 6.55 7.4L3 10.95A1.35 1.35 0 1 0 4.9 12.85L8.45 9.3A3.25 3.25 0 0 0 13.25 5.45L11.35 7.35L9.5 5.5L11.4 3.6Z"
            stroke="currentColor"
            strokeWidth="1.3"
            strokeLinejoin="round"
          />
        </svg>
      );
  }
}

export interface PeopleListViewProps {
  members: readonly OrgMemberView[];
  invitations?: readonly OrgInvitation[];
  provenanceByPrincipal?: Record<string, PermissionProvenanceEntry[]>;
  sectionLabel?: string;
  searchPlaceholder?: string;
  isPersonalOrg?: boolean;
  isOwner?: boolean;
  isAdmin?: boolean;
  ownerCount?: number;
  memberBusy?: string | null;
  inviteBusy?: string | null;
  errorMessage?: string | null;
  onSelectMember: (member: OrgMemberView) => void;
  onInviteMember?: () => void;
  onRoleChange?: (member: OrgMemberView, nextRole: OrgRole) => void | Promise<void>;
  onRemoveMember?: (member: OrgMemberView) => void | Promise<void>;
  onRevokeInvitation?: (inviteId: string) => void | Promise<void>;
}

export function PeopleListView({
  members,
  invitations = [],
  provenanceByPrincipal = {},
  sectionLabel = "Organization people",
  searchPlaceholder = "Find a member or invitation…",
  isPersonalOrg = false,
  isOwner = false,
  isAdmin = false,
  ownerCount = 0,
  memberBusy = null,
  inviteBusy = null,
  errorMessage = null,
  onSelectMember,
  onInviteMember,
  onRoleChange,
  onRemoveMember,
  onRevokeInvitation,
}: PeopleListViewProps) {
  const { session } = useAuth();
  const [sidebarFilter, setSidebarFilter] = useState<PeopleSidebarFilter>("all");
  const [query, setQuery] = useState("");
  const [roleFilter, setRoleFilter] = useState("");
  const [sortOrder, setSortOrder] = useState<PeopleSortOrder>("status");

  const showInvitations = isAdmin && !isPersonalOrg;
  const canInvite = isAdmin && !isPersonalOrg && Boolean(onInviteMember);

  const visibleInvitations = useMemo(() => {
    if (!showInvitations) return [] as OrgInvitation[];
    return invitations.filter(
      (inv) => (inv.status ?? "pending").trim().toLowerCase() === "pending",
    );
  }, [invitations, showInvitations]);

  const allEntries = useMemo<OrgPersonEntry[]>(() => {
    const memberEntries: OrgPersonEntry[] = members.map((member) => ({
      kind: "member",
      member,
    }));
    const inviteEntries: OrgPersonEntry[] = visibleInvitations.map((invitation) => ({
      kind: "invitation",
      invitation,
    }));
    return [...memberEntries, ...inviteEntries];
  }, [members, visibleInvitations]);

  const visibleSidebarFilters = useMemo(
    () => SIDEBAR_FILTERS.filter((item) => !item.requiresInvitations || showInvitations),
    [showInvitations],
  );

  const effectiveSidebarFilter: PeopleSidebarFilter =
    !showInvitations && sidebarFilter === "pending" ? "all" : sidebarFilter;

  const sidebarCounts = useMemo<Record<PeopleSidebarFilter, number>>(() => {
    const counts: Record<PeopleSidebarFilter, number> = {
      all: allEntries.length,
      members: 0,
      pending: 0,
      owners: 0,
      admins: 0,
      maintainers: 0,
    };
    for (const entry of allEntries) {
      if (matchesSidebarFilter(entry, "members")) counts.members++;
      if (matchesSidebarFilter(entry, "pending")) counts.pending++;
      if (matchesSidebarFilter(entry, "owners")) counts.owners++;
      if (matchesSidebarFilter(entry, "admins")) counts.admins++;
      if (matchesSidebarFilter(entry, "maintainers")) counts.maintainers++;
    }
    return counts;
  }, [allEntries]);

  const filteredEntries = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = allEntries.filter((entry) => {
      if (!matchesSidebarFilter(entry, effectiveSidebarFilter)) {
        return false;
      }
      if (roleFilter && normalizedEntryRole(entry) !== roleFilter) {
        return false;
      }
      if (q) {
        const role = normalizedEntryRole(entry);
        const hay =
          entry.kind === "member"
            ? `${entry.member.display_name} ${entry.member.username} ${role} ${formatRoleLabel(entry.member.role)} ${entry.member.visibility} member active`.toLowerCase()
            : `${entry.invitation.email} ${role} pending invitation`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
    return sortPeopleEntries(list, sortOrder);
  }, [allEntries, effectiveSidebarFilter, query, roleFilter, sortOrder]);

  const hasActiveFilters =
    effectiveSidebarFilter !== "all" ||
    query.trim() !== "" ||
    roleFilter !== "";

  const resetFilters = () => {
    setSidebarFilter("all");
    setQuery("");
    setRoleFilter("");
  };

  const activeFilterDef =
    visibleSidebarFilters.find((f) => f.id === effectiveSidebarFilter) ??
    visibleSidebarFilters[0]!;

  const totalCount = allEntries.length;
  const peopleCountLabel = hasActiveFilters
    ? `${filteredEntries.length} of ${totalCount} ${totalCount === 1 ? "person" : "people"}`
    : `${totalCount} ${totalCount === 1 ? "person" : "people"}`;

  return (
    <section
      aria-label={sectionLabel}
      className="grid w-full gap-6 lg:grid-cols-[210px_minmax(0,1fr)]"
    >
      <aside
        aria-label="People filters"
        data-testid="people-filter-sidebar"
        className="space-y-2"
      >
        <nav className="flex flex-wrap gap-1.5 lg:flex-col lg:gap-0.5">
          {visibleSidebarFilters.map((item) => {
            const active = effectiveSidebarFilter === item.id;
            return (
              <button
                key={item.id}
                type="button"
                aria-current={active ? "page" : undefined}
                onClick={() => setSidebarFilter(item.id)}
                className={`flex cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-1.5 text-left text-sm transition-colors lg:w-full ${
                  active
                    ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                    : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <PeopleFilterIcon filter={item.id} />
                  <span className="truncate">{item.label}</span>
                </span>
                <span className="shrink-0 font-mono text-xs text-text-muted">
                  {sidebarCounts[item.id]}
                </span>
              </button>
            );
          })}
        </nav>
      </aside>

      <div className="min-w-0 space-y-4">
        {errorMessage && (
          <div
            role="alert"
            className="rounded-md border border-danger-fg/40 bg-danger-subtle px-4 py-2.5 text-xs text-danger-fg"
          >
            {errorMessage}
          </div>
        )}

        <div
          data-testid="people-header-row"
          className="flex min-h-8 flex-wrap items-center justify-between gap-3"
        >
          <h2
            data-testid="people-section-heading"
            className="font-display text-lg font-semibold text-text-primary"
          >
            {activeFilterDef.heading}
          </h2>
          {canInvite && onInviteMember && (
            <Button size="sm" variant="primary" onClick={onInviteMember}>
              Invite member
            </Button>
          )}
        </div>

        <div data-testid="people-toolbar">
          <input
            type="search"
            aria-label="Find a member or invitation"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={searchPlaceholder}
            className="w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
          />
        </div>

        <div
          data-testid="people-list-card"
          className="rounded-lg border border-border-subtle bg-surface"
        >
          <div
            data-testid="people-list-header"
            className="flex flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5"
          >
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs font-semibold text-text-primary">
                {peopleCountLabel}
              </span>
              {hasActiveFilters && (
                <Button size="sm" variant="ghost" onClick={resetFilters}>
                  Clear filters
                </Button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <SelectMenu
                ariaLabel="Filter by role"
                prefix="Role"
                menuTitle="Select role"
                value={roleFilter}
                options={ROLE_FILTER_OPTIONS}
                onChange={setRoleFilter}
              />
              <SelectMenu
                ariaLabel="Sort people"
                prefix="Sort"
                menuTitle="Select order"
                align="right"
                value={sortOrder}
                options={PEOPLE_SORT_OPTIONS}
                onChange={setSortOrder}
              />
            </div>
          </div>

          {filteredEntries.length === 0 ? (
            <div className="p-6">
              <EmptyState
                title={
                  hasActiveFilters
                    ? "No matching people"
                    : "No visible members"
                }
                description={
                  hasActiveFilters
                    ? "Try adjusting or clearing your search and filter selections."
                    : "Public organization members and pending invitations will appear here."
                }
                action={
                  hasActiveFilters ? (
                    <Button size="sm" variant="ghost" onClick={resetFilters}>
                      Clear filters
                    </Button>
                  ) : canInvite && onInviteMember ? (
                    <Button size="sm" variant="primary" onClick={onInviteMember}>
                      Invite member
                    </Button>
                  ) : undefined
                }
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {filteredEntries.map((entry) => {
                if (entry.kind === "invitation") {
                  const inv = entry.invitation;
                  const revoking = inviteBusy === inv.id;
                  return (
                    <li
                      key={`inv:${inv.id}`}
                      data-testid={`person-invite-row-${inv.id}`}
                      data-person-status="pending"
                      className="flex flex-col justify-between gap-3 bg-surface-elevated/20 px-4 py-3 text-text-muted transition-colors hover:bg-surface-elevated/35 sm:flex-row sm:items-center"
                    >
                      <div className="flex min-w-0 flex-1 items-center gap-3 opacity-65">
                        <div className="shrink-0 grayscale">
                          <Avatar
                            kind="user"
                            seed={inv.email}
                            name={inv.email}
                            size="md"
                          />
                        </div>
                        <div className="min-w-0">
                          <div className="truncate font-mono text-sm font-medium text-text-muted">
                            {inv.email}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 text-xs text-text-muted/80">
                            <span>Pending invitation</span>
                            {inv.expires_at && (
                              <span>· Expires {inv.expires_at.slice(0, 10)}</span>
                            )}
                          </div>
                        </div>
                      </div>

                      <div className="flex shrink-0 flex-wrap items-center gap-2">
                        <Badge
                          variant="neutral"
                          data-testid={`person-invite-badge-${inv.id}`}
                          className="opacity-80"
                        >
                          Pending
                        </Badge>
                        <Badge variant="neutral" className="opacity-75">
                          {inv.role}
                        </Badge>
                        {onRevokeInvitation && (
                          <Button
                            size="sm"
                            variant="danger"
                            disabled={revoking}
                            onClick={() => void onRevokeInvitation(inv.id)}
                          >
                            {revoking ? "Revoking…" : "Revoke"}
                          </Button>
                        )}
                      </div>
                    </li>
                  );
                }

                const m = entry.member;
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
                const memberRoleOptions: SelectMenuOption<OrgRole>[] = (
                  isSoleOwner ? ORG_ROLES : roleOptions
                ).map((role) => ({
                  value: role,
                  label: MEMBER_ROLE_LABELS[role],
                }));
                const leaveLabel = isSelfMember ? "Leave organization" : "Remove";
                const soleOwnerTooltipId = `sole-owner-tooltip-${m.principal_id}`;

                return (
                  <li
                    key={`member:${m.principal_id}`}
                    data-testid={`person-member-row-${m.username}`}
                    data-person-status="active"
                    className="flex flex-col justify-between gap-3 px-4 py-3 transition-colors hover:bg-surface-elevated/40 sm:flex-row sm:items-center"
                  >
                    <button
                      type="button"
                      onClick={() => onSelectMember(m)}
                      className="flex min-w-0 cursor-pointer items-center gap-3 text-left"
                    >
                      <Avatar
                        kind="user"
                        src={m.avatar_url}
                        seed={m.username}
                        name={m.display_name || m.username}
                        size="md"
                      />
                      <div className="min-w-0">
                        <div className="truncate text-sm font-medium text-text-primary hover:text-link">
                          {m.display_name || m.username}
                        </div>
                        <div className="truncate font-mono text-xs text-text-muted">
                          @{m.username}
                        </div>
                      </div>
                    </button>

                    <div
                      data-testid={`person-member-actions-${m.username}`}
                      className="flex shrink-0 flex-wrap items-center gap-2"
                    >
                      {canManageMember && onRoleChange && onRemoveMember ? (
                        <>
                          <SelectMenu
                            ariaLabel={`Role for ${m.username}`}
                            menuTitle="Select role"
                            align="right"
                            value={
                              ORG_ROLES.includes(normalizedRole) ? normalizedRole : "read"
                            }
                            options={memberRoleOptions}
                            disabled={isSoleOwner || busy}
                            onChange={(nextRole) => void onRoleChange(m, nextRole)}
                            className="inline-flex items-center"
                          />
                          <span
                            data-testid={
                              isSoleOwner
                                ? `sole-owner-leave-tooltip-trigger-${m.username}`
                                : undefined
                            }
                            title={isSoleOwner ? SOLE_OWNER_TOOLTIP : undefined}
                            tabIndex={isSoleOwner ? 0 : undefined}
                            aria-describedby={isSoleOwner ? soleOwnerTooltipId : undefined}
                            className={`relative inline-flex h-8 items-center ${
                              isSoleOwner ? "group/leave cursor-not-allowed" : ""
                            }`.trim()}
                          >
                            <Button
                              size="sm"
                              variant="danger"
                              disabled={isSoleOwner || busy}
                              className={isSoleOwner ? "pointer-events-none" : ""}
                              onClick={() => void onRemoveMember(m)}
                            >
                              {leaveLabel}
                            </Button>
                            {isSoleOwner && (
                              <span
                                id={soleOwnerTooltipId}
                                role="tooltip"
                                className="pointer-events-none invisible absolute bottom-full right-0 z-30 mb-1.5 w-max max-w-xs rounded-md border border-border-subtle bg-surface-elevated px-2.5 py-1.5 text-[11px] font-medium text-text-primary opacity-0 shadow-lg transition-opacity group-hover/leave:visible group-hover/leave:opacity-100 group-focus-within/leave:visible group-focus-within/leave:opacity-100"
                              >
                                {SOLE_OWNER_TOOLTIP}
                              </span>
                            )}
                          </span>
                        </>
                      ) : (
                        <Badge variant="core">{formatRoleLabel(m.role)}</Badge>
                      )}
                      <Badge variant="neutral">{m.visibility}</Badge>
                      <PermissionProvenanceBadge
                        entries={provenanceByPrincipal[m.principal_id]}
                      />
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </div>
    </section>
  );
}
