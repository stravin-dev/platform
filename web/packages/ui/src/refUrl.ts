export function encodePathSegments(path: string): string {
  return path
    .split("/")
    .filter(Boolean)
    .map((seg) => encodeURIComponent(seg))
    .join("/");
}

/**
 * Strips leading "refs/heads/" or "refs/tags/" from a Git ref name.
 */
export function shortenRefName(ref: string): string {
  const trimmed = ref.trim();
  if (trimmed.startsWith("refs/heads/")) {
    return trimmed.slice("refs/heads/".length);
  }
  if (trimmed.startsWith("refs/tags/")) {
    return trimmed.slice("refs/tags/".length);
  }
  return trimmed;
}

/**
 * Builds a clean GitHub-style tree or blob URL using short ref names with
 * unencoded slashes, preserving nested-org "/-/" rules.
 */
export function buildCodePath(
  org: string,
  repo: string,
  mode: "tree" | "blob",
  ref?: string,
  path?: string,
  defaultBranch?: string,
): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const base = `/${orgUrl}/${repoUrl}`;
  const sep = org.includes("/") ? "/-/" : "/";
  const shortRef = shortenRefName(ref ?? "");
  const encodedRef = encodePathSegments(shortRef || "main");
  const encodedPath = path ? encodePathSegments(path) : "";

  if (mode === "blob" && encodedPath) {
    return `${base}${sep}blob/${encodedRef}/${encodedPath}`;
  }
  if (encodedPath) {
    return `${base}${sep}tree/${encodedRef}/${encodedPath}`;
  }
  const shortDefault = defaultBranch ? shortenRefName(defaultBranch) : "";
  if (shortRef && (!shortDefault || shortRef !== shortDefault)) {
    return `${base}${sep}tree/${encodedRef}`;
  }
  return base;
}

/**
 * Splits a repository slug ("org/repo" or nested "org/suborg/repo") into
 * its organization path and repository name. Returns null when fewer than
 * two non-empty segments are present.
 */
export function splitRepoSlug(repoId: string): { org: string; repo: string } | null {
  const segments = repoId.split("/").filter(Boolean);
  if (segments.length < 2) return null;
  return {
    org: segments.slice(0, -1).join("/"),
    repo: segments[segments.length - 1]!,
  };
}

/**
 * Builds a single-commit detail URL, preserving nested-org "/-/" rules.
 */
export function buildCommitPath(org: string, repo: string, oid: string): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const sep = org.includes("/") ? "/-/" : "/";
  return `/${orgUrl}/${repoUrl}${sep}commit/${encodeURIComponent(oid)}`;
}

/**
 * Builds a commit history URL for a repository ref, preserving nested-org "/-/" rules.
 */
export function buildCommitsPath(org: string, repo: string, ref?: string): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const sep = org.includes("/") ? "/-/" : "/";
  const shortRef = shortenRefName(ref ?? "");
  if (shortRef) {
    return `/${orgUrl}/${repoUrl}${sep}commits/${encodePathSegments(shortRef)}`;
  }
  return `/${orgUrl}/${repoUrl}${sep}commits`;
}

/**
 * Splits an unencoded "<ref>/<path...>" tail against known repository refs
 * using longest-prefix matching on "/" segment boundaries.
 */
export function resolveRefAndPath(
  tail: string,
  refs: ReadonlyArray<{ name?: string; short_name?: string }>,
): { ref: string; path: string } {
  const segments = tail.split("/").filter(Boolean);
  if (segments.length === 0) {
    return { ref: "", path: "" };
  }

  const known = new Set<string>();
  for (const entry of refs) {
    const full = entry.name?.trim();
    const short = entry.short_name?.trim() || (full ? shortenRefName(full) : "");
    if (full) known.add(full);
    if (short) known.add(short);
  }

  for (let i = segments.length; i >= 1; i--) {
    const candidate = segments.slice(0, i).join("/");
    if (known.has(candidate)) {
      return {
        ref: candidate,
        path: segments.slice(i).join("/"),
      };
    }
  }

  if (
    segments.length >= 3 &&
    segments[0] === "refs" &&
    (segments[1] === "heads" || segments[1] === "tags")
  ) {
    return {
      ref: segments.slice(0, 3).join("/"),
      path: segments.slice(3).join("/"),
    };
  }

  return {
    ref: segments[0] ?? "",
    path: segments.slice(1).join("/"),
  };
}
