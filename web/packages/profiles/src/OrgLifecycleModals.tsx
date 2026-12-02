import { useEffect, useId, useMemo, useRef, useState } from "react";
import {
  Badge,
  Button,
  EmptyState,
  StravinMark,
  apiClient,
  useAuth,
  type AcceptOrgInvitationResult,
  type OrgInvitation,
  type OrgMemberView,
  type OrgRole,
  type RepoVisibility,
  type StravinApiClient,
  type UserOrgSummary,
} from "@stravin/ui";

export const ORG_ROLES: readonly OrgRole[] = [
  "read",
  "write",
  "maintainer",
  "admin",
  "owner",
] as const;

export const LICENSE_OPTIONS = [
  { value: "", label: "None" },
  { value: "Apache-2.0", label: "Apache License 2.0 (Apache-2.0)" },
  { value: "MIT", label: "MIT License (MIT)" },
  { value: "BSD-3-Clause", label: "BSD 3-Clause (BSD-3-Clause)" },
  { value: "MPL-2.0", label: "Mozilla Public License 2.0 (MPL-2.0)" },
  { value: "GPL-3.0-only", label: "GNU GPLv3 (GPL-3.0-only)" },
] as const;

const REPO_NAME_RE = /^[a-z0-9][a-z0-9._-]{0,99}$/;
const ORG_SLUG_RE = /^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/;

export function validateRepoName(raw: string): string | null {
  const name = raw.trim().toLowerCase();
  if (!name) return "Repository name is required.";
  if (name.length > 100) return "Repository name must be at most 100 characters.";
  if (name.startsWith(".") || name.includes("..")) {
    return "Repository name cannot start with '.' or contain '..'.";
  }
  if (!REPO_NAME_RE.test(name)) {
    return "Use lowercase letters, numbers, '-', '_', or '.' (starting with a letter or number).";
  }
  return null;
}

export const ORG_SLASH_HINT =
  '"/" is reserved for nested organization paths and cannot be used here.';

export function stripOrgSlashes(raw: string): { value: string; stripped: boolean } {
  const value = raw.replace(/\//g, "");
  return { value, stripped: value !== raw };
}

export function blockSlashKeyDown(
  e: React.KeyboardEvent<HTMLInputElement>,
  onBlocked: () => void,
): void {
  if (e.key === "/") {
    e.preventDefault();
    onBlocked();
  }
}

export function validateOrgSlug(raw: string): string | null {
  const slug = raw.trim().toLowerCase();
  if (!slug) return "Organization slug is required.";
  if (slug.includes("/")) return ORG_SLASH_HINT;
  if (slug.length > 64) return "Organization slug must be at most 64 characters.";
  if (!ORG_SLUG_RE.test(slug)) {
    return "Use lowercase letters, numbers, and hyphens (cannot start or end with a hyphen).";
  }
  return null;
}

export function validateOrgDisplayName(raw: string, required = false): string | null {
  const name = raw.trim();
  if (required && !name) return "Display name is required.";
  if (name.includes("/")) return ORG_SLASH_HINT;
  if (name.length > 120) return "Display name must be at most 120 characters.";
  return null;
}

export function canCreateRepoWithRole(role?: string): boolean {
  const r = (role ?? "").trim().toLowerCase();
  return r === "owner" || r === "admin" || r === "maintainer";
}

export function countOrgOwners(members: readonly OrgMemberView[]): number {
  let count = 0;
  for (const m of members) {
    if ((m.role ?? "").trim().toLowerCase() === "owner") {
      count += 1;
    }
  }
  return count;
}

function useModalDialog(open: boolean) {
  const dialogRef = useRef<HTMLDialogElement>(null);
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
  return dialogRef;
}

function navigateTo(path: string, onNavigate?: (path: string) => void) {
  if (onNavigate) {
    onNavigate(path);
  } else if (typeof window !== "undefined") {
    window.history.pushState(null, "", path);
    window.dispatchEvent(new PopStateEvent("popstate"));
  }
}

// --- Invite Member Modal ---

export interface InviteMemberModalProps {
  open: boolean;
  orgSlug: string;
  canInviteOwner: boolean;
  client?: StravinApiClient;
  onClose: () => void;
  onInvited: (invitation: OrgInvitation) => void;
}

export function InviteMemberModal({
  open,
  orgSlug,
  canInviteOwner,
  client = apiClient,
  onClose,
  onInvited,
}: InviteMemberModalProps) {
  const dialogRef = useModalDialog(open);
  const titleId = useId();
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<OrgRole>("write");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setEmail("");
      setRole("write");
      setError(null);
    }
  }, [open]);

  if (!open) return null;

  const allowedRoles = canInviteOwner
    ? ORG_ROLES
    : ORG_ROLES.filter((r) => r !== "owner");

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmedEmail = email.trim().toLowerCase();
    if (!trimmedEmail || !trimmedEmail.includes("@")) {
      setError("Enter a valid email address.");
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const created = await client.createOrgInvitation(orgSlug, {
        email: trimmedEmail,
        role,
      });
      onInvited(created);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to send invitation");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={titleId}
      onClose={onClose}
      onClick={(event) => {
        if (event.target === dialogRef.current) onClose();
      }}
      className="m-auto w-[min(30rem,92vw)] rounded-xl border border-border-subtle bg-surface p-0 text-text-primary shadow-2xl"
    >
      <form onSubmit={(e) => void handleSubmit(e)} className="flex flex-col">
        <div className="flex items-center justify-between border-b border-border-subtle px-5 py-4">
          <h2 id={titleId} className="font-display text-base font-semibold text-text-primary">
            Invite member to @{orgSlug}
          </h2>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label="Close invite member">
            Close
          </Button>
        </div>

        <div className="space-y-4 px-5 py-4">
          <p className="rounded-md border border-strata-teal/35 bg-strata-teal/15 px-3 py-2 text-xs leading-relaxed text-text-primary">
            An invitation email will be sent to the recipient. They will only join{" "}
            <span className="font-mono text-link">@{orgSlug}</span> after accepting the
            emailed invitation link with a verified matching email address.
          </p>

          {error && (
            <div
              role="alert"
              className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3 py-2 text-xs text-danger-fg"
            >
              {error}
            </div>
          )}

          <label className="block">
            <span className="text-xs font-medium text-text-muted">Email address</span>
            <input
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="teammate@example.com"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            />
          </label>

          <label className="block">
            <span className="text-xs font-medium text-text-muted">Organization role</span>
            <select
              value={role}
              onChange={(e) => setRole(e.target.value as OrgRole)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            >
              {allowedRoles.map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
            </select>
          </label>
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-border-subtle px-5 py-3">
          <Button size="sm" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button size="sm" variant="secondary" type="submit" disabled={submitting}>
            {submitting ? "Sending…" : "Send invitation"}
          </Button>
        </div>
      </form>
    </dialog>
  );
}

// --- Double-Verified Delete Organization Modal ---

export interface DeleteOrgModalProps {
  open: boolean;
  orgSlug: string;
  orgDisplayName: string;
  repoCount: number;
  client?: StravinApiClient;
  onClose: () => void;
  onDeleted: () => void;
}

export function DeleteOrgModal({
  open,
  orgSlug,
  orgDisplayName,
  repoCount,
  client = apiClient,
  onClose,
  onDeleted,
}: DeleteOrgModalProps) {
  const dialogRef = useModalDialog(open);
  const titleId = useId();
  const [confirmSlug, setConfirmSlug] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setConfirmSlug("");
      setError(null);
    }
  }, [open]);

  if (!open) return null;

  const exactMatch = confirmSlug === orgSlug;
  const repoLabel = repoCount === 1 ? "1 repository" : `${repoCount} repositories`;

  const handleDelete = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!exactMatch) return;
    setSubmitting(true);
    setError(null);
    try {
      await client.deleteOrg(orgSlug, confirmSlug);
      onDeleted();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete organization");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={titleId}
      onClose={onClose}
      onClick={(event) => {
        if (event.target === dialogRef.current) onClose();
      }}
      className="m-auto w-[min(32rem,92vw)] rounded-xl border border-danger-fg/50 bg-surface p-0 text-text-primary shadow-2xl"
    >
      <form onSubmit={(e) => void handleDelete(e)} className="flex flex-col">
        <div className="flex items-center justify-between border-b border-border-subtle px-5 py-4">
          <h2 id={titleId} className="font-display text-base font-semibold text-danger-fg">
            Delete organization @{orgSlug}
          </h2>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label="Close delete organization">
            Close
          </Button>
        </div>

        <div className="space-y-4 px-5 py-4">
          <div className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3.5 py-3 text-xs leading-relaxed text-text-primary">
            <p className="font-semibold text-danger-fg">
              Permanent, irreversible deletion
            </p>
            <p className="mt-1">
              Deleting <strong>{orgDisplayName || orgSlug}</strong> will permanently delete{" "}
              <strong data-testid="delete-org-repo-count">{repoLabel}</strong> along with all
              Git storage, pull requests, teams, and pending invitations. This action cannot be
              undone.
            </p>
          </div>

          {error && (
            <div
              role="alert"
              className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3 py-2 text-xs text-danger-fg"
            >
              {error}
            </div>
          )}

          <label className="block">
            <span className="text-xs font-medium text-text-muted">
              Type <code className="font-mono text-text-primary">{orgSlug}</code> to confirm
            </span>
            <input
              type="text"
              autoComplete="off"
              value={confirmSlug}
              onChange={(e) => setConfirmSlug(e.target.value)}
              placeholder={orgSlug}
              aria-label="Confirm organization slug"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary outline-none focus:border-danger-fg"
            />
          </label>
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-border-subtle px-5 py-3">
          <Button size="sm" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            size="sm"
            variant="danger"
            type="submit"
            disabled={!exactMatch || submitting}
          >
            {submitting ? "Deleting…" : "Delete organization"}
          </Button>
        </div>
      </form>
    </dialog>
  );
}

// --- Create Repository Page (/new) ---

const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;

export function sanitizeReturnTo(value?: string): string | null {
  const trimmed = value?.trim();
  if (!trimmed) return null;
  if (!trimmed.startsWith("/") || trimmed.startsWith("//")) return null;
  if (trimmed.includes("\\") || CONTROL_CHAR_RE.test(trimmed)) return null;
  return trimmed;
}

export interface CreateRepoPageProps {
  defaultOwner?: string;
  returnTo?: string;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

export function CreateRepoPage({
  defaultOwner,
  returnTo,
  onNavigate,
  client = apiClient,
}: CreateRepoPageProps) {
  const { session, loading: authLoading, openAuthModal } = useAuth();
  const [userOrgs, setUserOrgs] = useState<UserOrgSummary[]>([]);
  const [owner, setOwner] = useState(defaultOwner ?? "");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [visibility, setVisibility] = useState<RepoVisibility>("public");
  const [defaultBranch, setDefaultBranch] = useState("main");
  const [initReadme, setInitReadme] = useState(false);
  const [licenseSpdx, setLicenseSpdx] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const username = session.username ?? "";

  useEffect(() => {
    if (!session.authenticated || !username) {
      setUserOrgs([]);
      return;
    }
    let active = true;
    void client
      .getUserOrgs(username)
      .then((orgs) => {
        if (active) setUserOrgs(orgs);
      })
      .catch(() => {
        if (active) setUserOrgs([]);
      });
    return () => {
      active = false;
    };
  }, [client, session.authenticated, username]);

  const ownerOptions = useMemo(() => {
    const opts: Array<{ slug: string; label: string; isPersonal: boolean }> = [];
    const seen = new Set<string>();
    if (username) {
      const lower = username.toLowerCase();
      seen.add(lower);
      opts.push({
        slug: lower,
        label: `@${lower} (Personal namespace)`,
        isPersonal: true,
      });
    }
    for (const org of userOrgs) {
      const lower = org.slug.toLowerCase();
      if (seen.has(lower)) continue;
      if (org.is_personal || canCreateRepoWithRole(org.role)) {
        seen.add(lower);
        opts.push({
          slug: org.slug,
          label: `@${org.slug} (${org.display_name || org.slug})`,
          isPersonal: Boolean(org.is_personal),
        });
      }
    }
    return opts;
  }, [userOrgs, username]);

  useEffect(() => {
    if (ownerOptions.length === 0) return;
    if (defaultOwner) {
      const matched = ownerOptions.find(
        (o) => o.slug.toLowerCase() === defaultOwner.toLowerCase(),
      );
      if (matched) {
        setOwner(matched.slug);
        return;
      }
    }
    setOwner((prev) => {
      if (prev && ownerOptions.some((o) => o.slug === prev)) return prev;
      return ownerOptions[0]?.slug ?? "";
    });
  }, [defaultOwner, ownerOptions]);

  const nameError = name.trim() ? validateRepoName(name) : null;

  if (authLoading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Checking session…
      </div>
    );
  }

  if (!session.authenticated) {
    const authReturnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : "/new";
    return (
      <div className="mx-auto max-w-xl py-8">
        <EmptyState
          title="Sign in to create a repository"
          description="You must be signed in to create repositories under your personal namespace or an organization."
          action={
            <Button variant="primary" size="sm" onClick={() => openAuthModal("signin", { returnTo: authReturnTo })}>
              Sign in
            </Button>
          }
        />
      </div>
    );
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const validationErr = validateRepoName(name);
    if (validationErr) {
      setError(validationErr);
      return;
    }
    if (!owner) {
      setError("Select an owner namespace.");
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const created = await client.createRepo(owner, {
        name: name.trim().toLowerCase(),
        description: description.trim() || undefined,
        visibility,
        default_branch: defaultBranch.trim() || "main",
        init_readme: initReadme,
        license_spdx: licenseSpdx || undefined,
      });
      const targetOwner = created.owner_slug || owner;
      const targetRepo = created.name || name.trim().toLowerCase();
      navigateTo(
        `/${encodeURIComponent(targetOwner)}/${encodeURIComponent(targetRepo)}`,
        onNavigate,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create repository");
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = () => {
    const safeReturnTo =
      sanitizeReturnTo(returnTo) ??
      (typeof window !== "undefined"
        ? sanitizeReturnTo(new URLSearchParams(window.location.search).get("returnTo") ?? undefined)
        : null);
    if (safeReturnTo) {
      navigateTo(safeReturnTo, onNavigate);
      return;
    }
    const trimmedOwner = defaultOwner?.trim();
    if (trimmedOwner) {
      const encodedOwner = trimmedOwner
        .split("/")
        .filter(Boolean)
        .map(encodeURIComponent)
        .join("/");
      if (encodedOwner) {
        navigateTo(`/${encodedOwner}?tab=repositories`, onNavigate);
        return;
      }
    }
    if (typeof window !== "undefined" && window.history.length > 1) {
      window.history.back();
      return;
    }
    navigateTo("/", onNavigate);
  };

  return (
    <div className="mx-auto w-full max-w-2xl space-y-6">
      <header className="space-y-1 border-b border-border-subtle pb-4">
        <div className="flex items-center gap-2.5">
          <StravinMark className="h-6 w-6 shrink-0" />
          <h1 className="font-display text-xl font-bold text-text-primary">
            Create a new repository
          </h1>
        </div>
        <p className="text-xs text-text-muted">
          Repositories live under your personal namespace or an organization where you hold
          maintainer, admin, or owner permission.
        </p>
      </header>

      <form
        onSubmit={(e) => void handleSubmit(e)}
        className="space-y-5 rounded-xl border border-border-subtle bg-surface p-5"
      >
        {error && (
          <div
            role="alert"
            className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3.5 py-2.5 text-xs text-danger-fg"
          >
            {error}
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] sm:items-end">
          <label className="block">
            <span className="text-xs font-medium text-text-muted">Owner</span>
            <select
              aria-label="Repository owner"
              value={owner}
              onChange={(e) => setOwner(e.target.value)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary outline-none focus:border-link"
            >
              {ownerOptions.map((opt) => (
                <option key={opt.slug} value={opt.slug}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>

          <span
            aria-hidden="true"
            className="hidden pb-2 font-mono text-base text-text-muted sm:inline"
          >
            /
          </span>

          <label className="block">
            <span className="text-xs font-medium text-text-muted">Repository name</span>
            <input
              type="text"
              required
              aria-label="Repository name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="my-service"
              maxLength={100}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary outline-none focus:border-link"
            />
          </label>
        </div>

        {nameError && (
          <p className="text-xs text-danger-fg" role="status">
            {nameError}
          </p>
        )}

        <label className="block">
          <span className="text-xs font-medium text-text-muted">Description (optional)</span>
          <textarea
            rows={2}
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            maxLength={500}
            placeholder="Short summary of what this repository builds."
            className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
          />
        </label>

        <fieldset className="space-y-2 border-t border-border-subtle pt-4">
          <legend className="text-xs font-medium text-text-muted">Visibility</legend>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-border-subtle bg-canvas p-3">
              <input
                type="radio"
                name="repo-visibility"
                value="public"
                checked={visibility === "public"}
                onChange={() => setVisibility("public")}
                className="mt-0.5 accent-strata-teal"
              />
              <div>
                <div className="text-xs font-semibold text-text-primary">Public</div>
                <div className="text-[11px] text-text-muted">
                  Anyone in the workspace can view and clone this repository.
                </div>
              </div>
            </label>

            <label className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-border-subtle bg-canvas p-3">
              <input
                type="radio"
                name="repo-visibility"
                value="private"
                checked={visibility === "private"}
                onChange={() => setVisibility("private")}
                className="mt-0.5 accent-strata-teal"
              />
              <div>
                <div className="text-xs font-semibold text-text-primary">Private</div>
                <div className="text-[11px] text-text-muted">
                  Restricted to authorized organization members and collaborators.
                </div>
              </div>
            </label>
          </div>
        </fieldset>

        <div className="grid grid-cols-1 gap-4 border-t border-border-subtle pt-4 sm:grid-cols-2">
          <label className="block">
            <span className="text-xs font-medium text-text-muted">Default branch</span>
            <input
              type="text"
              value={defaultBranch}
              onChange={(e) => setDefaultBranch(e.target.value)}
              placeholder="main"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary outline-none focus:border-link"
            />
          </label>

          <label className="block">
            <span className="text-xs font-medium text-text-muted">License</span>
            <select
              aria-label="License"
              value={licenseSpdx}
              onChange={(e) => setLicenseSpdx(e.target.value)}
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
            >
              {LICENSE_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>
        </div>

        <label className="flex cursor-pointer items-center gap-2.5 pt-1 text-xs text-text-primary">
          <input
            type="checkbox"
            checked={initReadme}
            onChange={(e) => setInitReadme(e.target.checked)}
            className="accent-strata-teal"
          />
          <span>Initialize with README.md</span>
        </label>

        <div className="flex items-center justify-end gap-2 border-t border-border-subtle pt-4">
          <Button
            variant="ghost"
            size="sm"
            onClick={handleCancel}
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant="secondary"
            size="sm"
            disabled={submitting || !name.trim() || Boolean(nameError)}
          >
            {submitting ? "Creating…" : "Create repository"}
          </Button>
        </div>
      </form>
    </div>
  );
}

// --- Create Organization Page (/orgs/new) ---

export interface CreateOrgPageProps {
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

export function CreateOrgPage({
  onNavigate,
  client = apiClient,
}: CreateOrgPageProps) {
  const { session, loading: authLoading, openAuthModal } = useAuth();
  const [slug, setSlug] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [description, setDescription] = useState("");
  const [slugSlashBlocked, setSlugSlashBlocked] = useState(false);
  const [displayNameSlashBlocked, setDisplayNameSlashBlocked] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const slugError = slug.trim() ? validateOrgSlug(slug) : null;
  const displayNameError = displayName.trim() ? validateOrgDisplayName(displayName) : null;

  if (authLoading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Checking session…
      </div>
    );
  }

  if (!session.authenticated) {
    const returnTo =
      typeof window !== "undefined"
        ? window.location.pathname + window.location.search
        : "/orgs/new";
    return (
      <div className="mx-auto max-w-xl py-8">
        <EmptyState
          title="Sign in to create an organization"
          description="You must be signed in to create a multi-member organization."
          action={
            <Button variant="primary" size="sm" onClick={() => openAuthModal("signin", { returnTo })}>
              Sign in
            </Button>
          }
        />
      </div>
    );
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const validationErr = validateOrgSlug(slug) ?? validateOrgDisplayName(displayName);
    if (validationErr) {
      setError(validationErr);
      return;
    }
    const cleanSlug = slug.trim().toLowerCase();
    const cleanDisplay = displayName.trim() || cleanSlug;
    setSubmitting(true);
    setError(null);
    try {
      const created = await client.createOrg({
        slug: cleanSlug,
        display_name: cleanDisplay,
        description: description.trim() || undefined,
      });
      navigateTo(`/${encodeURIComponent(created.slug)}`, onNavigate);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create organization");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="mx-auto w-full max-w-2xl space-y-6">
      <header className="space-y-1 border-b border-border-subtle pb-4">
        <div className="flex items-center gap-2.5">
          <StravinMark className="h-6 w-6 shrink-0" />
          <h1 className="font-display text-xl font-bold text-text-primary">
            Create an organization
          </h1>
        </div>
        <p className="text-xs text-text-muted">
          Collaborate across shared repositories, teams, and RBAC roles. You will automatically
          be assigned as the initial <code className="font-mono text-link">owner</code>{" "}
          of this organization.
        </p>
      </header>

      <form
        onSubmit={(e) => void handleSubmit(e)}
        className="space-y-4 rounded-xl border border-border-subtle bg-surface p-5"
      >
        {error && (
          <div
            role="alert"
            className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3.5 py-2.5 text-xs text-danger-fg"
          >
            {error}
          </div>
        )}

        <label className="block">
          <span className="text-xs font-medium text-text-muted">Organization slug</span>
          <input
            type="text"
            required
            aria-label="Organization slug"
            value={slug}
            onKeyDown={(e) => blockSlashKeyDown(e, () => setSlugSlashBlocked(true))}
            onChange={(e) => {
              const { value, stripped } = stripOrgSlashes(e.target.value);
              setSlug(value);
              setSlugSlashBlocked(stripped);
            }}
            placeholder="acme-engineering"
            maxLength={64}
            className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary outline-none focus:border-link"
          />
          <span className="mt-1 block text-[11px] text-text-muted">
            URL handle: <code className="font-mono">/{slug.trim().toLowerCase() || "your-org"}</code>
          </span>
        </label>

        {(slugSlashBlocked || slugError) && (
          <p className="text-xs text-danger-fg" role="status">
            {slugSlashBlocked ? ORG_SLASH_HINT : slugError}
          </p>
        )}

        <label className="block">
          <span className="text-xs font-medium text-text-muted">Display name</span>
          <input
            type="text"
            required
            aria-label="Display name"
            value={displayName}
            onKeyDown={(e) => blockSlashKeyDown(e, () => setDisplayNameSlashBlocked(true))}
            onChange={(e) => {
              const { value, stripped } = stripOrgSlashes(e.target.value);
              setDisplayName(value);
              setDisplayNameSlashBlocked(stripped);
            }}
            placeholder="Acme Engineering"
            maxLength={120}
            className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
          />
        </label>

        {(displayNameSlashBlocked || displayNameError) && (
          <p className="text-xs text-danger-fg" role="status">
            {displayNameSlashBlocked ? ORG_SLASH_HINT : displayNameError}
          </p>
        )}

        <label className="block">
          <span className="text-xs font-medium text-text-muted">Description (optional)</span>
          <textarea
            rows={3}
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            maxLength={500}
            placeholder="What your team builds in Stravin."
            className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-link"
          />
        </label>

        <div className="flex items-center justify-end gap-2 border-t border-border-subtle pt-4">
          <Button
            variant="ghost"
            size="sm"
            onClick={() =>
              navigateTo(
                session.username ? `/${encodeURIComponent(session.username)}` : "/",
                onNavigate,
              )
            }
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant="secondary"
            size="sm"
            disabled={submitting || !slug.trim() || Boolean(slugError)}
          >
            {submitting ? "Creating…" : "Create organization"}
          </Button>
        </div>
      </form>
    </div>
  );
}

// --- Accept Invitation Page (/invitations/:token) ---

export interface AcceptInvitationPageProps {
  token: string;
  onNavigate?: (path: string) => void;
  client?: StravinApiClient;
}

export function AcceptInvitationPage({
  token,
  onNavigate,
  client = apiClient,
}: AcceptInvitationPageProps) {
  const { session, loading: authLoading, openAuthModal } = useAuth();
  const [submitting, setSubmitting] = useState(false);
  const [result, setResult] = useState<AcceptOrgInvitationResult | null>(null);
  const [error, setError] = useState<string | null>(null);

  if (authLoading) {
    return (
      <div className="w-full py-12 text-center text-sm text-text-muted">
        Checking session…
      </div>
    );
  }

  const handleAccept = async () => {
    setSubmitting(true);
    setError(null);
    try {
      const res = await client.acceptOrgInvitation(token);
      setResult(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to accept invitation");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="mx-auto w-full max-w-xl py-6">
      <section className="space-y-4 rounded-xl border border-border-subtle bg-surface p-6">
        <div className="flex items-center gap-3">
          <StravinMark className="h-7 w-7 shrink-0" />
          <div>
            <h1 className="font-display text-lg font-bold text-text-primary">
              Organization invitation
            </h1>
            <p className="text-xs text-text-muted">
              Accept your email-verified invitation to join the organization.
            </p>
          </div>
        </div>

        {!session.authenticated ? (
          <div className="space-y-4 rounded-lg border border-border-subtle bg-canvas p-4">
            <p className="text-xs leading-relaxed text-text-primary">
              Sign in with the verified email address that received this invitation to join the
              organization.
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="primary"
                size="sm"
                onClick={() =>
                  openAuthModal("signin", {
                    returnTo:
                      typeof window !== "undefined"
                        ? window.location.pathname + window.location.search
                        : `/invitations/${encodeURIComponent(token)}`,
                  })
                }
              >
                Sign in
              </Button>
              <Button
                variant="ghost"
                size="sm"
                onClick={() =>
                  openAuthModal("signup", {
                    returnTo:
                      typeof window !== "undefined"
                        ? window.location.pathname + window.location.search
                        : `/invitations/${encodeURIComponent(token)}`,
                  })
                }
              >
                Create account
              </Button>
            </div>
          </div>
        ) : result ? (
          <div className="space-y-4 rounded-lg border border-strata-teal/40 bg-strata-teal/15 p-4">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="success">Invitation accepted</Badge>
              <Badge variant="core">Role: {result.membership.role}</Badge>
            </div>
            <p className="text-xs leading-relaxed text-text-primary">
              You have joined the organization as{" "}
              <code className="font-mono text-link">{result.membership.role}</code>.
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                onClick={() =>
                  navigateTo(
                    session.username ? `/${encodeURIComponent(session.username)}` : "/",
                    onNavigate,
                  )
                }
              >
                View your organizations
              </Button>
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            {error && (
              <div
                role="alert"
                className="rounded-md border border-danger-fg/40 bg-danger-subtle px-3.5 py-2.5 text-xs text-danger-fg"
              >
                {error}
              </div>
            )}

            <div className="rounded-lg border border-border-subtle bg-canvas p-4 text-xs text-text-muted">
              Signed in as{" "}
              <strong className="font-mono text-text-primary">@{session.username}</strong>
              {session.email ? ` (${session.email})` : ""}. Your verified email must match the
              invitation recipient.
            </div>

            <div className="flex items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                disabled={submitting}
                onClick={() => void handleAccept()}
              >
                {submitting ? "Accepting…" : "Accept invitation"}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => navigateTo("/", onNavigate)}
              >
                Decline
              </Button>
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
