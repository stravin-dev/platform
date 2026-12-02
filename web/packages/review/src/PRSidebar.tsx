import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  Avatar,
  Badge,
  type AssignableTeam,
  type AssignableUser,
  type PRAssignee,
  type PRReviewer,
  type PullRequest,
  type RepoLabel,
  type ReviewItem,
  type SessionUser,
  type StravinApiClient,
} from "@stravin/ui";
import { userAvatarUrl } from "./prTimeline";

const MAX_ASSIGNEES = 10;

type PopoverKind = "reviewers" | "assignees" | "labels" | null;

const FALLBACK_LABELS: RepoLabel[] = [
  { name: "accessibility", color: "#ec4899", description: "Barrier affecting people with disabilities" },
  { name: "bug", color: "#d73a4a", description: "Something isn't working" },
  { name: "dependencies", color: "#6e7681", description: "Pull requests that update a dependency file" },
  { name: "documentation", color: "#0075ca", description: "Improvements or additions to documentation" },
  { name: "duplicate", color: "#cfd3d7", description: "This issue or pull request already exists" },
  { name: "enhancement", color: "#a2eeef", description: "New feature or request" },
];

export interface PRSidebarProps {
  client: StravinApiClient;
  repoId: string;
  pr: PullRequest;
  session: SessionUser;
  reviews?: ReviewItem[];
  onPullRequestUpdated: (updated: PullRequest) => void;
}

function GearIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      className="h-3.5 w-3.5"
    >
      <path
        strokeLinecap="round"
        strokeLinejoin="round"
        d="M6.65 1.8h2.7l.4 1.65a4.6 4.6 0 0 1 1.15.66l1.6-.5 1.35 2.34-1.2 1.15c.05.3.08.6.08.9s-.03.6-.08.9l1.2 1.15-1.35 2.34-1.6-.5a4.6 4.6 0 0 1-1.15.66l-.4 1.65h-2.7l-.4-1.65a4.6 4.6 0 0 1-1.15-.66l-1.6.5-1.35-2.34 1.2-1.15a5 5 0 0 1 0-1.8L2.15 5.95 3.5 3.61l1.6.5c.35-.27.74-.5 1.15-.66l.4-1.65Z"
      />
      <circle cx="8" cy="8" r="2.1" />
    </svg>
  );
}

function TeamIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      className="h-3.5 w-3.5 shrink-0 text-text-muted"
    >
      <circle cx="5.5" cy="5.5" r="2.2" />
      <circle cx="11" cy="6" r="1.8" />
      <path strokeLinecap="round" d="M1.8 13c.4-2.1 1.9-3.2 3.7-3.2s3.3 1.1 3.7 3.2" />
      <path strokeLinecap="round" d="M9.6 12.8c.3-1.5 1.2-2.3 2.4-2.3 1.1 0 1.9.7 2.2 2.3" />
    </svg>
  );
}

function SearchIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      className="h-3.5 w-3.5 shrink-0 text-text-muted"
    >
      <circle cx="7" cy="7" r="4.5" />
      <path strokeLinecap="round" d="m10.5 10.5 3 3" />
    </svg>
  );
}

function isHexColor(color: string): boolean {
  return /^#[0-9a-fA-F]{6}$/.test(color);
}

function labelPillStyle(color: string): React.CSSProperties {
  const safe = isHexColor(color) ? color : "#6e7681";
  return {
    backgroundColor: `${safe}22`,
    borderColor: `${safe}66`,
  };
}

function teamDisplaySlug(team: AssignableTeam): string {
  return team.org_full_path ? `${team.org_full_path}/${team.slug}` : team.slug;
}

export function PRSidebar({
  client,
  repoId,
  pr,
  session,
  reviews = [],
  onPullRequestUpdated,
}: PRSidebarProps) {
  const [openPopover, setOpenPopover] = useState<PopoverKind>(null);
  const [assignableUsers, setAssignableUsers] = useState<AssignableUser[]>([]);
  const [assignableTeams, setAssignableTeams] = useState<AssignableTeam[]>([]);
  const [availableLabels, setAvailableLabels] = useState<RepoLabel[]>(FALLBACK_LABELS);
  const [loadingOptions, setLoadingOptions] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [reviewerQuery, setReviewerQuery] = useState("");
  const [assigneeQuery, setAssigneeQuery] = useState("");
  const [labelQuery, setLabelQuery] = useState("");

  const containerRef = useRef<HTMLDivElement | null>(null);

  const reviewers = useMemo(() => pr.reviewers ?? [], [pr.reviewers]);
  const assignees = useMemo(() => pr.assignees ?? [], [pr.assignees]);
  const labels = useMemo(() => pr.labels ?? [], [pr.labels]);
  const isMerged = pr.state === "MERGED";

  useEffect(() => {
    let active = true;
    setLoadingOptions(true);

    const assignablePromise =
      typeof client.listRepoAssignable === "function"
        ? client.listRepoAssignable(repoId).catch(() => ({ users: [], teams: [] }))
        : Promise.resolve({ users: [], teams: [] });

    const labelsPromise =
      typeof client.listRepoLabels === "function"
        ? client.listRepoLabels(repoId).catch(() => ({ labels: FALLBACK_LABELS }))
        : Promise.resolve({ labels: FALLBACK_LABELS });

    Promise.all([assignablePromise, labelsPromise])
      .then(([assignableRes, labelsRes]) => {
        if (!active) return;
        setAssignableUsers(assignableRes.users ?? []);
        setAssignableTeams(assignableRes.teams ?? []);
        setAvailableLabels(
          labelsRes.labels && labelsRes.labels.length > 0 ? labelsRes.labels : FALLBACK_LABELS,
        );
      })
      .finally(() => {
        if (active) setLoadingOptions(false);
      });

    return () => {
      active = false;
    };
  }, [client, repoId]);

  useEffect(() => {
    if (!openPopover) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setOpenPopover(null);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpenPopover(null);
      }
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [openPopover]);

  const currentUserAssignable = useMemo(() => {
    const uid = session.user_id?.trim();
    const uname = session.username?.trim().toLowerCase();
    return assignableUsers.find(
      (u) => (uid && u.id === uid) || (uname && u.username.toLowerCase() === uname),
    );
  }, [assignableUsers, session.user_id, session.username]);

  const latestReviewByUser = useMemo(() => {
    const map = new Map<string, ReviewItem>();
    for (const rev of reviews) {
      if (rev.reviewer_id) map.set(rev.reviewer_id, rev);
      if (rev.reviewer_username) map.set(rev.reviewer_username.toLowerCase(), rev);
    }
    return map;
  }, [reviews]);

  const persistPatch = async (patch: {
    reviewers?: PRReviewer[];
    assignees?: PRAssignee[];
    labels?: RepoLabel[];
  }) => {
    if (isMerged || saving) return;
    setSaving(true);
    setError(null);
    try {
      const updated = await client.updatePullRequest(repoId, pr.id, {
        ...patch,
        actor_id: session.user_id,
      });
      onPullRequestUpdated(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to update pull request.");
    } finally {
      setSaving(false);
    }
  };

  const isUserReviewerSelected = (user: AssignableUser) =>
    reviewers.some(
      (r) =>
        r.kind === "user" &&
        (r.id === user.id || r.slug.toLowerCase() === user.username.toLowerCase()),
    );

  const isTeamReviewerSelected = (team: AssignableTeam) => {
    const fullSlug = teamDisplaySlug(team).toLowerCase();
    return reviewers.some(
      (r) =>
        r.kind === "team" &&
        (r.id === team.id ||
          r.slug.toLowerCase() === fullSlug ||
          r.slug.toLowerCase() === team.slug.toLowerCase()),
    );
  };

  const toggleUserReviewer = (user: AssignableUser) => {
    const selected = isUserReviewerSelected(user);
    const next = selected
      ? reviewers.filter(
          (r) =>
            !(
              r.kind === "user" &&
              (r.id === user.id || r.slug.toLowerCase() === user.username.toLowerCase())
            ),
        )
      : [
          ...reviewers,
          {
            kind: "user" as const,
            id: user.id,
            slug: user.username,
            display_name: user.display_name,
            avatar_url: user.avatar_url || userAvatarUrl(user.username),
          },
        ];
    void persistPatch({ reviewers: next });
  };

  const toggleTeamReviewer = (team: AssignableTeam) => {
    const fullSlug = teamDisplaySlug(team);
    const selected = isTeamReviewerSelected(team);
    const next = selected
      ? reviewers.filter(
          (r) =>
            !(
              r.kind === "team" &&
              (r.id === team.id ||
                r.slug.toLowerCase() === fullSlug.toLowerCase() ||
                r.slug.toLowerCase() === team.slug.toLowerCase())
            ),
        )
      : [
          ...reviewers,
          {
            kind: "team" as const,
            id: team.id,
            slug: fullSlug,
            display_name: team.name,
          },
        ];
    void persistPatch({ reviewers: next });
  };

  const isAssigneeSelected = (user: AssignableUser) =>
    assignees.some(
      (a) => a.id === user.id || a.username.toLowerCase() === user.username.toLowerCase(),
    );

  const toggleAssignee = (user: AssignableUser) => {
    const selected = isAssigneeSelected(user);
    if (!selected && assignees.length >= MAX_ASSIGNEES) {
      return;
    }
    const next = selected
      ? assignees.filter(
          (a) => !(a.id === user.id || a.username.toLowerCase() === user.username.toLowerCase()),
        )
      : [
          ...assignees,
          {
            id: user.id,
            username: user.username,
            display_name: user.display_name,
            avatar_url: user.avatar_url || userAvatarUrl(user.username),
          },
        ];
    void persistPatch({ assignees: next });
  };

  const handleAssignYourself = () => {
    if (!currentUserAssignable || isMerged) return;
    toggleAssignee(currentUserAssignable);
  };

  const isLabelSelected = (label: RepoLabel) =>
    labels.some((l) => l.name.toLowerCase() === label.name.toLowerCase());

  const toggleLabel = (label: RepoLabel) => {
    const selected = isLabelSelected(label);
    const next = selected
      ? labels.filter((l) => l.name.toLowerCase() !== label.name.toLowerCase())
      : [...labels, label];
    void persistPatch({ labels: next });
  };

  const filteredReviewerUsers = useMemo(() => {
    const q = reviewerQuery.trim().toLowerCase();
    if (!q) return assignableUsers;
    return assignableUsers.filter(
      (u) =>
        u.username.toLowerCase().includes(q) ||
        (u.display_name ?? "").toLowerCase().includes(q),
    );
  }, [assignableUsers, reviewerQuery]);

  const filteredReviewerTeams = useMemo(() => {
    const q = reviewerQuery.trim().toLowerCase();
    if (!q) return assignableTeams;
    return assignableTeams.filter(
      (t) =>
        t.slug.toLowerCase().includes(q) ||
        t.name.toLowerCase().includes(q) ||
        teamDisplaySlug(t).toLowerCase().includes(q),
    );
  }, [assignableTeams, reviewerQuery]);

  const filteredAssignees = useMemo(() => {
    const q = assigneeQuery.trim().toLowerCase();
    if (!q) return assignableUsers;
    return assignableUsers.filter(
      (u) =>
        u.username.toLowerCase().includes(q) ||
        (u.display_name ?? "").toLowerCase().includes(q),
    );
  }, [assignableUsers, assigneeQuery]);

  const allLabels = useMemo(() => {
    const map = new Map<string, RepoLabel>();
    for (const lbl of availableLabels) {
      map.set(lbl.name.toLowerCase(), lbl);
    }
    for (const lbl of labels) {
      if (!map.has(lbl.name.toLowerCase())) {
        map.set(lbl.name.toLowerCase(), lbl);
      }
    }
    return Array.from(map.values()).sort((a, b) => a.name.localeCompare(b.name));
  }, [availableLabels, labels]);

  const filteredSelectedLabels = useMemo(() => {
    const q = labelQuery.trim().toLowerCase();
    return allLabels.filter(
      (lbl) =>
        isLabelSelected(lbl) &&
        (!q ||
          lbl.name.toLowerCase().includes(q) ||
          (lbl.description ?? "").toLowerCase().includes(q)),
    );
  }, [allLabels, labels, labelQuery]);

  const filteredSuggestedLabels = useMemo(() => {
    const q = labelQuery.trim().toLowerCase();
    return allLabels.filter(
      (lbl) =>
        !isLabelSelected(lbl) &&
        (!q ||
          lbl.name.toLowerCase().includes(q) ||
          (lbl.description ?? "").toLowerCase().includes(q)),
    );
  }, [allLabels, labels, labelQuery]);

  const togglePopover = (kind: PopoverKind) => {
    setError(null);
    setOpenPopover((prev) => (prev === kind ? null : kind));
  };

  return (
    <div ref={containerRef} className="space-y-4 text-xs" data-testid="pr-sidebar">
      {error && (
        <div
          role="alert"
          className="rounded-lg border border-rivet-terracotta/50 bg-rivet-terracotta/10 px-3 py-2 text-xs text-rivet-terracotta"
        >
          {error}
        </div>
      )}

      {/* Reviewers Card */}
      <section
        className="relative rounded-lg border border-border-subtle bg-surface p-4"
        data-testid="pr-sidebar-reviewers"
      >
        <div className="mb-2 flex items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-text-primary">Reviewers</h3>
          <button
            type="button"
            aria-label="Configure reviewers"
            aria-expanded={openPopover === "reviewers"}
            disabled={isMerged}
            onClick={() => {
              setReviewerQuery("");
              togglePopover("reviewers");
            }}
            className="rounded p-1 text-text-muted transition hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40"
          >
            <GearIcon />
          </button>
        </div>

        {reviewers.length === 0 ? (
          <p className="text-text-muted">No reviewers</p>
        ) : (
          <ul className="space-y-2">
            {reviewers.map((rev) => {
              const submitted =
                rev.kind === "user"
                  ? latestReviewByUser.get(rev.id) ??
                    latestReviewByUser.get(rev.slug.toLowerCase())
                  : undefined;
              return (
                <li
                  key={`${rev.kind}:${rev.id || rev.slug}`}
                  className="flex items-center justify-between gap-2"
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    {rev.kind === "team" ? (
                      <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full border border-border-subtle bg-surface-elevated">
                        <TeamIcon />
                      </span>
                    ) : (
                      <Avatar
                        kind="user"
                        src={rev.avatar_url || userAvatarUrl(rev.slug)}
                        name={rev.display_name || rev.slug}
                        size="xs"
                      />
                    )}
                    <span className="truncate font-medium text-text-primary">{rev.slug}</span>
                  </span>
                  {submitted && (
                    <Badge
                      variant={
                        submitted.decision === "APPROVED"
                          ? "success"
                          : submitted.decision === "CHANGES_REQUESTED"
                            ? "danger"
                            : "neutral"
                      }
                    >
                      {submitted.decision}
                    </Badge>
                  )}
                </li>
              );
            })}
          </ul>
        )}

        {openPopover === "reviewers" && (
          <div
            role="dialog"
            aria-label="Request reviewers"
            data-testid="reviewers-popover"
            className="absolute right-0 top-11 z-30 w-72 overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-lg"
          >
            <div className="border-b border-border-subtle px-3 py-2">
              <p className="text-xs font-semibold text-text-primary">Request reviewers</p>
              <div className="mt-2 flex items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-2 py-1 focus-within:border-strata-teal">
                <SearchIcon />
                <input
                  type="text"
                  autoFocus
                  value={reviewerQuery}
                  onChange={(e) => setReviewerQuery(e.target.value)}
                  placeholder="Type or choose a user or team"
                  aria-label="Type or choose a user or team"
                  className="w-full bg-transparent text-xs text-text-primary placeholder:text-text-muted focus:outline-none"
                />
              </div>
            </div>

            <div className="max-h-64 overflow-y-auto p-1">
              {loadingOptions ? (
                <p className="px-2 py-3 text-center text-xs text-text-muted">Loading…</p>
              ) : filteredReviewerUsers.length === 0 && filteredReviewerTeams.length === 0 ? (
                <p className="px-2 py-3 text-center text-xs text-text-muted">
                  No eligible users or teams found
                </p>
              ) : (
                <>
                  {filteredReviewerUsers.map((user) => {
                    const checked = isUserReviewerSelected(user);
                    return (
                      <button
                        key={`user:${user.id}`}
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={checked}
                        disabled={saving}
                        onClick={() => toggleUserReviewer(user)}
                        className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left transition hover:bg-surface-elevated disabled:opacity-60"
                      >
                        <input
                          type="checkbox"
                          readOnly
                          tabIndex={-1}
                          checked={checked}
                          className="pointer-events-none h-3.5 w-3.5 rounded border-border-subtle accent-strata-teal"
                        />
                        <Avatar
                          kind="user"
                          src={user.avatar_url || userAvatarUrl(user.username)}
                          name={user.display_name || user.username}
                          size="xs"
                        />
                        <span className="min-w-0 flex-1 truncate">
                          <span className="font-semibold text-text-primary">{user.username}</span>
                          {user.display_name && (
                            <span className="ml-1.5 text-text-muted">{user.display_name}</span>
                          )}
                        </span>
                      </button>
                    );
                  })}

                  {filteredReviewerTeams.map((team) => {
                    const checked = isTeamReviewerSelected(team);
                    const fullSlug = teamDisplaySlug(team);
                    return (
                      <button
                        key={`team:${team.id}`}
                        type="button"
                        role="menuitemcheckbox"
                        aria-checked={checked}
                        disabled={saving}
                        onClick={() => toggleTeamReviewer(team)}
                        className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left transition hover:bg-surface-elevated disabled:opacity-60"
                      >
                        <input
                          type="checkbox"
                          readOnly
                          tabIndex={-1}
                          checked={checked}
                          className="pointer-events-none h-3.5 w-3.5 rounded border-border-subtle accent-strata-teal"
                        />
                        <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full border border-border-subtle bg-surface-elevated">
                          <TeamIcon />
                        </span>
                        <span className="min-w-0 flex-1 truncate">
                          <span className="font-semibold text-text-primary">{fullSlug}</span>
                          {team.name && (
                            <span className="ml-1.5 text-text-muted">{team.name}</span>
                          )}
                        </span>
                      </button>
                    );
                  })}
                </>
              )}
            </div>
          </div>
        )}
      </section>

      {/* Assignees Card */}
      <section
        className="relative rounded-lg border border-border-subtle bg-surface p-4"
        data-testid="pr-sidebar-assignees"
      >
        <div className="mb-2 flex items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-text-primary">Assignees</h3>
          <button
            type="button"
            aria-label="Configure assignees"
            aria-expanded={openPopover === "assignees"}
            disabled={isMerged}
            onClick={() => {
              setAssigneeQuery("");
              togglePopover("assignees");
            }}
            className="rounded p-1 text-text-muted transition hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40"
          >
            <GearIcon />
          </button>
        </div>

        {assignees.length === 0 ? (
          <p className="text-text-muted">
            {currentUserAssignable && !isMerged ? (
              <>
                No one—
                <button
                  type="button"
                  disabled={saving}
                  onClick={handleAssignYourself}
                  className="underline decoration-border-subtle underline-offset-2 transition hover:text-text-primary disabled:opacity-50"
                >
                  assign yourself
                </button>
              </>
            ) : (
              "No one"
            )}
          </p>
        ) : (
          <ul className="space-y-2">
            {assignees.map((asg) => (
              <li key={asg.id || asg.username} className="flex items-center gap-1.5">
                <Avatar
                  kind="user"
                  src={asg.avatar_url || userAvatarUrl(asg.username)}
                  name={asg.display_name || asg.username}
                  size="xs"
                />
                <span className="truncate font-medium text-text-primary">{asg.username}</span>
              </li>
            ))}
          </ul>
        )}

        {openPopover === "assignees" && (
          <div
            role="dialog"
            aria-label="Assign up to 10 people to this pull request"
            data-testid="assignees-popover"
            className="absolute right-0 top-11 z-30 w-72 overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-lg"
          >
            <div className="border-b border-border-subtle px-3 py-2">
              <p className="text-xs font-semibold text-text-primary">
                Assign up to 10 people to this pull request
              </p>
              <div className="mt-2 flex items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-2 py-1 focus-within:border-strata-teal">
                <SearchIcon />
                <input
                  type="text"
                  autoFocus
                  value={assigneeQuery}
                  onChange={(e) => setAssigneeQuery(e.target.value)}
                  placeholder="Filter assignees"
                  aria-label="Filter assignees"
                  className="w-full bg-transparent text-xs text-text-primary placeholder:text-text-muted focus:outline-none"
                />
              </div>
            </div>

            <div className="max-h-64 overflow-y-auto p-1">
              {loadingOptions ? (
                <p className="px-2 py-3 text-center text-xs text-text-muted">Loading…</p>
              ) : filteredAssignees.length === 0 ? (
                <p className="px-2 py-3 text-center text-xs text-text-muted">
                  No eligible assignees found
                </p>
              ) : (
                filteredAssignees.map((user) => {
                  const checked = isAssigneeSelected(user);
                  const atLimit = !checked && assignees.length >= MAX_ASSIGNEES;
                  return (
                    <button
                      key={user.id}
                      type="button"
                      role="menuitemcheckbox"
                      aria-checked={checked}
                      disabled={saving || atLimit}
                      onClick={() => toggleAssignee(user)}
                      className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left transition hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <input
                        type="checkbox"
                        readOnly
                        tabIndex={-1}
                        checked={checked}
                        className="pointer-events-none h-3.5 w-3.5 rounded border-border-subtle accent-strata-teal"
                      />
                      <Avatar
                        kind="user"
                        src={user.avatar_url || userAvatarUrl(user.username)}
                        name={user.display_name || user.username}
                        size="xs"
                      />
                      <span className="min-w-0 flex-1 truncate">
                        <span className="font-semibold text-text-primary">{user.username}</span>
                        {user.display_name && (
                          <span className="ml-1.5 text-text-muted">{user.display_name}</span>
                        )}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </div>
        )}
      </section>

      {/* Labels Card */}
      <section
        className="relative rounded-lg border border-border-subtle bg-surface p-4"
        data-testid="pr-sidebar-labels"
      >
        <div className="mb-2 flex items-center justify-between gap-2">
          <h3 className="text-xs font-semibold text-text-primary">Labels</h3>
          <button
            type="button"
            aria-label="Configure labels"
            aria-expanded={openPopover === "labels"}
            disabled={isMerged}
            onClick={() => {
              setLabelQuery("");
              togglePopover("labels");
            }}
            className="rounded p-1 text-text-muted transition hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40"
          >
            <GearIcon />
          </button>
        </div>

        {labels.length === 0 ? (
          <p className="text-text-muted">None yet</p>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {labels.map((lbl) => (
              <span
                key={lbl.name}
                style={labelPillStyle(lbl.color)}
                className="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium text-text-primary"
              >
                <span
                  aria-hidden="true"
                  className="h-2 w-2 rounded-full"
                  style={{ backgroundColor: isHexColor(lbl.color) ? lbl.color : "#6e7681" }}
                />
                {lbl.name}
              </span>
            ))}
          </div>
        )}

        {openPopover === "labels" && (
          <div
            role="dialog"
            aria-label="Apply labels to this pull request"
            data-testid="labels-popover"
            className="absolute right-0 top-11 z-30 w-72 overflow-hidden rounded-lg border border-border-subtle bg-surface shadow-lg"
          >
            <div className="border-b border-border-subtle px-3 py-2">
              <p className="text-xs font-semibold text-text-primary">
                Apply labels to this pull request
              </p>
              <div className="mt-2 flex items-center gap-1.5 rounded-md border border-border-subtle bg-canvas px-2 py-1 focus-within:border-strata-teal">
                <SearchIcon />
                <input
                  type="text"
                  autoFocus
                  value={labelQuery}
                  onChange={(e) => setLabelQuery(e.target.value)}
                  placeholder="Filter labels"
                  aria-label="Filter labels"
                  className="w-full bg-transparent text-xs text-text-primary placeholder:text-text-muted focus:outline-none"
                />
              </div>
            </div>

            <div className="max-h-72 overflow-y-auto">
              {filteredSelectedLabels.length === 0 && filteredSuggestedLabels.length === 0 ? (
                <p className="px-3 py-3 text-center text-xs text-text-muted">No matching labels</p>
              ) : (
                <>
                  {filteredSelectedLabels.length > 0 && (
                    <div className="border-b border-border-subtle">
                      <p className="bg-surface-elevated/50 px-3 py-1.5 text-[11px] font-semibold text-text-muted">
                        Selected labels
                      </p>
                      <div className="p-1">
                        {filteredSelectedLabels.map((lbl) => (
                          <button
                            key={lbl.name}
                            type="button"
                            role="menuitemcheckbox"
                            aria-checked={true}
                            disabled={saving}
                            onClick={() => toggleLabel(lbl)}
                            className="flex w-full items-start gap-2 rounded px-2 py-1.5 text-left transition hover:bg-surface-elevated disabled:opacity-60"
                          >
                            <input
                              type="checkbox"
                              readOnly
                              tabIndex={-1}
                              checked={true}
                              className="pointer-events-none mt-0.5 h-3.5 w-3.5 rounded border-border-subtle accent-strata-teal"
                            />
                            <span
                              aria-hidden="true"
                              className="mt-1 h-2.5 w-2.5 shrink-0 rounded-full"
                              style={{
                                backgroundColor: isHexColor(lbl.color) ? lbl.color : "#6e7681",
                              }}
                            />
                            <span className="min-w-0 flex-1">
                              <span className="block font-semibold text-text-primary">
                                {lbl.name}
                              </span>
                              {lbl.description && (
                                <span className="block text-[11px] text-text-muted">
                                  {lbl.description}
                                </span>
                              )}
                            </span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {filteredSuggestedLabels.length > 0 && (
                    <div>
                      <p className="bg-surface-elevated/50 px-3 py-1.5 text-[11px] font-semibold text-text-muted">
                        Suggestions
                      </p>
                      <div className="p-1">
                        {filteredSuggestedLabels.map((lbl) => (
                          <button
                            key={lbl.name}
                            type="button"
                            role="menuitemcheckbox"
                            aria-checked={false}
                            disabled={saving}
                            onClick={() => toggleLabel(lbl)}
                            className="flex w-full items-start gap-2 rounded px-2 py-1.5 text-left transition hover:bg-surface-elevated disabled:opacity-60"
                          >
                            <input
                              type="checkbox"
                              readOnly
                              tabIndex={-1}
                              checked={false}
                              className="pointer-events-none mt-0.5 h-3.5 w-3.5 rounded border-border-subtle accent-strata-teal"
                            />
                            <span
                              aria-hidden="true"
                              className="mt-1 h-2.5 w-2.5 shrink-0 rounded-full"
                              style={{
                                backgroundColor: isHexColor(lbl.color) ? lbl.color : "#6e7681",
                              }}
                            />
                            <span className="min-w-0 flex-1">
                              <span className="block font-semibold text-text-primary">
                                {lbl.name}
                              </span>
                              {lbl.description && (
                                <span className="block text-[11px] text-text-muted">
                                  {lbl.description}
                                </span>
                              )}
                            </span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              )}
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
