import {
  buildCodePath,
  buildCommitPath,
  buildCommitsPath,
  encodePathSegments,
  formatDocumentTitle,
  resolveRefAndPath,
  shortenRefName,
  type SearchCategory,
} from "@stravin/ui";

export {
  buildCodePath,
  buildCommitPath,
  buildCommitsPath,
  encodePathSegments,
  resolveRefAndPath,
  shortenRefName,
};

export type RepoTabKind = "pulls" | "actions" | "settings";
export type PRTabKind = "overview" | "commits" | "checks" | "files";
export type OrgTabKind =
  | "overview"
  | "organizations"
  | "repositories"
  | "pulls"
  | "people"
  | "settings";
export type UserTabKind = "overview" | "repositories" | "activity";

export const MAX_ORG_DEPTH = 3;
const MAX_ORG_SEGMENTS = MAX_ORG_DEPTH + 1; // depth 0..3 -> 1..4 segments

export type ParsedRoute =
  | { kind: "home" }
  | { kind: "sso-callback" }
  | { kind: "search"; query?: string; searchType?: SearchCategory }
  | { kind: "repo-search-redirect"; org: string; repo: string; query?: string }
  | { kind: "settings" }
  | { kind: "user"; username: string; initialTab?: UserTabKind }
  | { kind: "org"; org: string; initialTab?: OrgTabKind }
  | { kind: "org-rule-insights"; org: string }
  | { kind: "repo-rule-insights"; org: string; repo: string }
  | { kind: "resolve"; path: string; tab?: string }
  | { kind: "new-repo"; defaultOwner?: string; returnTo?: string }
  | { kind: "new-org"; parentPath?: string }
  | { kind: "accept-invitation"; token: string }
  | {
      kind: "code";
      org: string;
      repo: string;
      mode: "tree" | "blob";
      ref?: string;
      path: string;
    }
  | {
      kind: "commits";
      org: string;
      repo: string;
      ref?: string;
      path?: string;
    }
  | {
      kind: "branches";
      org: string;
      repo: string;
    }
  | {
      kind: "tags";
      org: string;
      repo: string;
    }
  | {
      kind: "repo-tab";
      org: string;
      repo: string;
      tab: RepoTabKind;
      prId?: string;
      prTab?: PRTabKind;
      prCommitSha?: string;
      runId?: string;
      returnPrNumber?: string;
      settingsSection?: string;
    };

const RESERVED_TOP_LEVEL = new Set<string>([
  "pulls",
  "actions",
  "queue",
  "search",
  "settings",
  "auth",
  "u",
  "o",
  "api",
  "new",
  "orgs",
  "invitations",
  "-",
]);

export function parseUserTab(raw: string | undefined): UserTabKind | undefined {
  if (raw === "overview" || raw === "repositories" || raw === "activity") {
    return raw;
  }
  return undefined;
}

export function parseOrgTab(raw: string | undefined): OrgTabKind | undefined {
  if (
    raw === "overview" ||
    raw === "organizations" ||
    raw === "repositories" ||
    raw === "pulls" ||
    raw === "people" ||
    raw === "settings"
  ) {
    return raw;
  }
  return undefined;
}

export function parsePRTab(raw: string | undefined): PRTabKind | undefined {
  if (raw === "overview" || raw === "commits" || raw === "checks" || raw === "files") {
    return raw;
  }
  return undefined;
}

export function parseSearchCategory(raw: string | undefined | null): SearchCategory | undefined {
  switch (raw?.trim().toLowerCase()) {
    case "code":
      return "code";
    case "prs":
    case "pr":
    case "pull_requests":
    case "pulls":
      return "prs";
    case "actions":
    case "runs":
    case "workflows":
      return "actions";
    case "repos":
    case "repo":
    case "repositories":
      return "repos";
    case "commits":
    case "commit":
      return "commits";
    case "orgs":
    case "org":
    case "organizations":
      return "orgs";
    case "users":
    case "user":
      return "users";
    default:
      return undefined;
  }
}

export function buildLegacyRepoSearchRedirect(
  org: string,
  repo: string,
  extraQuery?: string,
): string {
  const scope = `repo:${org}/${repo}`;
  const trimmed = extraQuery?.trim() ?? "";
  const combined = trimmed ? `${scope} ${trimmed}` : scope;
  const params = new URLSearchParams();
  params.set("q", combined);
  params.set("type", "code");
  return `/search?${params.toString()}`;
}

function isRepoTab(seg: string): seg is RepoTabKind {
  return seg === "pulls" || seg === "actions" || seg === "settings";
}

function safeDecode(seg: string): string {
  try {
    return decodeURIComponent(seg);
  } catch {
    return seg;
  }
}

export function buildPullsPath(
  org: string,
  repo: string,
  prId?: string,
  prTab?: PRTabKind,
  commitSha?: string,
): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const base = org.includes("/")
    ? `/${orgUrl}/${repoUrl}/-/pulls`
    : `/${orgUrl}/${repoUrl}/pulls`;
  if (!prId) return base;
  const prBase = `${base}/${encodeURIComponent(prId)}`;
  if (commitSha) {
    return `${prBase}/commits/${encodeURIComponent(commitSha)}`;
  }
  return prTab && prTab !== "overview" ? `${prBase}/${prTab}` : prBase;
}

const POSITIVE_PR_NUMBER_RE = /^[1-9]\d*$/;

export function parseReturnPrNumber(search: string): string | undefined {
  if (!search) return undefined;
  const raw = new URLSearchParams(search).get("pr")?.trim();
  if (!raw || !POSITIVE_PR_NUMBER_RE.test(raw)) {
    return undefined;
  }
  return raw;
}

export function buildActionsPath(org: string, repo: string, runId?: string): string {
  const orgUrl = encodePathSegments(org);
  const repoUrl = encodeURIComponent(repo);
  const base = org.includes("/")
    ? `/${orgUrl}/${repoUrl}/-/actions`
    : `/${orgUrl}/${repoUrl}/actions`;
  return runId ? `${base}/runs/${encodeURIComponent(runId)}` : base;
}

export function buildTeamSettingsPath(org: string, team: string): string {
  return `/${encodePathSegments(org)}/-/teams/${encodeURIComponent(team)}/settings`;
}

export function buildOrgRuleInsightsPath(org: string): string {
  const orgUrl = encodePathSegments(org);
  return org.includes("/")
    ? `/${orgUrl}/-/org/insights/rules`
    : `/${orgUrl}/-/insights/rules`;
}

export function buildRepoRuleInsightsPath(org: string, repo: string): string {
  return `/${encodePathSegments(org)}/${encodeURIComponent(repo)}/-/insights/rules`;
}

export function parseRoute(pathname: string, search = ""): ParsedRoute {
  const qIdx = pathname.indexOf("?");
  const rawPath = qIdx >= 0 ? pathname.slice(0, qIdx) : pathname;
  const rawSearch = qIdx >= 0 ? pathname.slice(qIdx) : search;
  const cleaned = rawPath.replace(/\/+$/, "") || "/";
  if (cleaned === "/") {
    return { kind: "home" };
  }

  const segments = cleaned
    .slice(1)
    .split("/")
    .filter(Boolean)
    .map(safeDecode);

  const first = segments[0] ?? "";

  if (first === "new" && segments.length === 1) {
    const params = new URLSearchParams(rawSearch);
    const owner = params.get("owner")?.trim() || undefined;
    const returnTo = params.get("returnTo")?.trim() || undefined;
    return {
      kind: "new-repo",
      ...(owner ? { defaultOwner: owner } : {}),
      ...(returnTo ? { returnTo } : {}),
    };
  }

  if (first === "orgs" && segments[1] === "new" && segments.length === 2) {
    const params = new URLSearchParams(rawSearch);
    const parentPath = params.get("parent")?.trim() || undefined;
    return parentPath ? { kind: "new-org", parentPath } : { kind: "new-org" };
  }

  if (first === "invitations" && segments[1]) {
    return { kind: "accept-invitation", token: segments[1] };
  }

  if (first === "u" && segments[1]) {
    const params = new URLSearchParams(rawSearch);
    const initialTab = parseUserTab(params.get("tab")?.trim());
    return initialTab
      ? { kind: "user", username: segments[1], initialTab }
      : { kind: "user", username: segments[1] };
  }

  if (first === "o" && segments.length >= 2) {
    const orgSegs = segments.slice(1, 1 + MAX_ORG_SEGMENTS);
    const params = new URLSearchParams(rawSearch);
    const initialTab = parseOrgTab(params.get("tab")?.trim());
    return initialTab
      ? { kind: "org", org: orgSegs.join("/"), initialTab }
      : { kind: "org", org: orgSegs.join("/") };
  }

  if (first === "search" && segments.length === 1) {
    const params = new URLSearchParams(rawSearch);
    const query = params.get("q")?.trim() || undefined;
    const searchType = parseSearchCategory(params.get("type"));
    return {
      kind: "search",
      ...(query ? { query } : {}),
      ...(searchType ? { searchType } : {}),
    };
  }

  if (first === "settings" && segments.length === 1) {
    return { kind: "settings" };
  }

  if (
    first === "auth" &&
    segments[1] === "sso" &&
    segments[2] === "callback" &&
    segments.length === 3
  ) {
    return { kind: "sso-callback" };
  }

  if (segments.length === 1) {
    if (!RESERVED_TOP_LEVEL.has(first.toLowerCase())) {
      const params = new URLSearchParams(rawSearch);
      const tab = params.get("tab")?.trim() || undefined;
      return tab
        ? { kind: "resolve", path: first, tab }
        : { kind: "resolve", path: first };
    }
    return { kind: "home" };
  }

  if (RESERVED_TOP_LEVEL.has(first.toLowerCase())) {
    return { kind: "home" };
  }

  // Disambiguated `/-/` resource separator routes (ADR-0006):
  // - /{org_path}/-/settings (1..4 org segments when targeting org settings)
  // - /{org_path}/-/org[/{tab}]
  // - /{org_path}/{repo}/-/pulls|actions|queue|search|settings
  // - /{org_path}/{repo}/-/commits[/{ref}]
  // - /{org_path}/{repo}/-/(tree|blob)/{ref}/{path...}
  const dashIdx = segments.indexOf("-");
  if (dashIdx > 0) {
    const prefix = segments.slice(0, dashIdx);
    const rest = segments.slice(dashIdx + 1);
    const action = rest[0] ?? "";

    // Explicit org sub-route: /{org_path}/-/org, /{org_path}/-/org/settings, /{org_path}/-/org/insights/rules
    if (action === "org" && prefix.length <= MAX_ORG_SEGMENTS) {
      if (rest[1] === "insights" && rest[2] === "rules") {
        return { kind: "org-rule-insights", org: prefix.join("/") };
      }
      const orgTab = parseOrgTab(rest[1]);
      if (orgTab) {
        return { kind: "org", org: prefix.join("/"), initialTab: orgTab };
      }
      return { kind: "org", org: prefix.join("/") };
    }

    // Single-segment org settings: /{org}/-/settings
    if (prefix.length === 1 && action === "settings") {
      return { kind: "org", org: prefix[0] ?? "", initialTab: "settings" };
    }

    // Single-segment org Rule Insights: /{org}/-/insights/rules (ADR-0007 / UI §4)
    if (prefix.length === 1 && action === "insights" && rest[1] === "rules") {
      return { kind: "org-rule-insights", org: prefix[0] ?? "" };
    }

    // Team settings sub-route: /{org_path (1..4)}/-/teams/{team}/settings
    // Teams UI is hidden for now (#305); gracefully fall back to org overview.
    if (
      action === "teams" &&
      prefix.length >= 1 &&
      prefix.length <= MAX_ORG_SEGMENTS &&
      rest[1] &&
      rest[2] === "settings" &&
      rest.length === 3
    ) {
      return {
        kind: "org",
        org: prefix.join("/"),
      };
    }

    // Repo resource sub-routes: /{org_path (1..4)}/{repo}/-/{action}
    if (prefix.length >= 2 && prefix.length <= MAX_ORG_SEGMENTS + 1) {
      const org = prefix.slice(0, -1).join("/");
      const repo = prefix[prefix.length - 1] ?? "";
      if (!action) {
        return { kind: "code", org, repo, mode: "tree", path: "" };
      }
      if (action === "search") {
        const params = new URLSearchParams(rawSearch);
        const query = params.get("q")?.trim() || undefined;
        return { kind: "repo-search-redirect", org, repo, ...(query ? { query } : {}) };
      }
      if (action === "insights" && rest[1] === "rules") {
        return { kind: "repo-rule-insights", org, repo };
      }
      if (isRepoTab(action)) {
        if (action === "pulls" && rest[1]) {
          if (rest[2] === "commits" && rest[3]) {
            return {
              kind: "repo-tab",
              org,
              repo,
              tab: "pulls",
              prId: rest[1],
              prTab: "files",
              prCommitSha: rest[3],
            };
          }
          const prTab = parsePRTab(rest[2]);
          return {
            kind: "repo-tab",
            org,
            repo,
            tab: "pulls",
            prId: rest[1],
            ...(prTab ? { prTab } : {}),
          };
        }
        if (action === "actions" && rest[1] === "runs" && rest[2]) {
          const returnPrNumber = parseReturnPrNumber(rawSearch);
          return {
            kind: "repo-tab",
            org,
            repo,
            tab: "actions",
            runId: rest[2],
            ...(returnPrNumber ? { returnPrNumber } : {}),
          };
        }
        if (action === "settings") {
          const rawSection =
            rest[1] ?? new URLSearchParams(rawSearch).get("section") ?? undefined;
          const normalizedSection = rawSection?.trim().toLowerCase();
          const settingsSection =
            normalizedSection === "branches" || normalizedSection === "tags"
              ? "rulesets"
              : normalizedSection || undefined;
          return {
            kind: "repo-tab",
            org,
            repo,
            tab: "settings",
            ...(settingsSection ? { settingsSection } : {}),
          };
        }
        return { kind: "repo-tab", org, repo, tab: action };
      }
      if (action === "branches") {
        return { kind: "branches", org, repo };
      }
      if (action === "tags") {
        return { kind: "tags", org, repo };
      }
      if (action === "commit" && rest[1]) {
        return { kind: "commits", org, repo, ref: rest[1] };
      }
      if (action === "commits") {
        const ref = rest.length >= 2 ? rest.slice(1).join("/") : undefined;
        const params = new URLSearchParams(rawSearch);
        const pathParam = params.get("path")?.trim() || undefined;
        return {
          kind: "commits",
          org,
          repo,
          ...(ref ? { ref } : {}),
          ...(pathParam ? { path: pathParam } : {}),
        };
      }
      if ((action === "tree" || action === "blob") && rest[1]) {
        return {
          kind: "code",
          org,
          repo,
          mode: action,
          ref: rest[1],
          path: rest.slice(2).join("/"),
        };
      }
      return { kind: "code", org, repo, mode: "tree", path: "" };
    }
    return { kind: "home" };
  }

  // Legacy 2-segment + repo sub-routes (100% backward compatible):
  const org = first;
  const repo = segments[1] ?? "";
  if (!repo) {
    return { kind: "org", org };
  }
  const third = segments[2];

  if (!third) {
    const params = new URLSearchParams(rawSearch);
    const tab = params.get("tab")?.trim() || undefined;
    return tab
      ? { kind: "resolve", path: segments.join("/"), tab }
      : { kind: "resolve", path: segments.join("/") };
  }

  if (third === "search") {
    const params = new URLSearchParams(rawSearch);
    const query = params.get("q")?.trim() || undefined;
    return { kind: "repo-search-redirect", org, repo, ...(query ? { query } : {}) };
  }

  if (third === "queue") {
    return { kind: "code", org, repo, mode: "tree", path: "" };
  }

  if (isRepoTab(third)) {
    if (third === "pulls" && segments[3]) {
      if (segments[4] === "commits" && segments[5]) {
        return {
          kind: "repo-tab",
          org,
          repo,
          tab: "pulls",
          prId: segments[3],
          prTab: "files",
          prCommitSha: segments[5],
        };
      }
      const prTab = parsePRTab(segments[4]);
      return {
        kind: "repo-tab",
        org,
        repo,
        tab: "pulls",
        prId: segments[3],
        ...(prTab ? { prTab } : {}),
      };
    }
    if (third === "actions" && segments[3] === "runs" && segments[4]) {
      const returnPrNumber = parseReturnPrNumber(rawSearch);
      return {
        kind: "repo-tab",
        org,
        repo,
        tab: "actions",
        runId: segments[4],
        ...(returnPrNumber ? { returnPrNumber } : {}),
      };
    }
    return { kind: "repo-tab", org, repo, tab: third };
  }

  if (third === "branches" && segments.length === 3) {
    return { kind: "branches", org, repo };
  }

  if (third === "tags" && segments.length === 3) {
    return { kind: "tags", org, repo };
  }

  if (third === "commit" && segments[3]) {
    return { kind: "commits", org, repo, ref: segments[3] };
  }

  if (third === "commits") {
    const ref = segments.length >= 4 ? segments.slice(3).join("/") : undefined;
    const params = new URLSearchParams(rawSearch);
    const pathParam = params.get("path")?.trim() || undefined;
    return {
      kind: "commits",
      org,
      repo,
      ...(ref ? { ref } : {}),
      ...(pathParam ? { path: pathParam } : {}),
    };
  }

  if ((third === "tree" || third === "blob") && segments[3]) {
    return {
      kind: "code",
      org,
      repo,
      mode: third,
      ref: segments[3],
      path: segments.slice(4).join("/"),
    };
  }

  // Nested org branches/tags routes without /-/:
  // /{org}/{suborg...}/{repo}/(branches|tags) (org depth 1..3 -> 4..6 total segments)
  if (
    segments.length >= 4 &&
    segments.length <= MAX_ORG_SEGMENTS + 2 &&
    (segments[segments.length - 1] === "branches" || segments[segments.length - 1] === "tags")
  ) {
    const prefix = segments.slice(0, -1);
    const kind = segments[segments.length - 1] === "tags" ? "tags" : "branches";
    return {
      kind,
      org: prefix.slice(0, -1).join("/"),
      repo: prefix[prefix.length - 1] ?? "",
    };
  }

  // Nested org PR detail deep-link without /-/:
  // /{org}/{suborg...}/{repo}/pulls/{prId} (org depth 1..3 -> 5..7 total segments)
  if (
    segments.length >= 5 &&
    segments.length <= MAX_ORG_SEGMENTS + 3 &&
    segments[segments.length - 2] === "pulls" &&
    segments[segments.length - 1]
  ) {
    const prefix = segments.slice(0, -2);
    return {
      kind: "repo-tab",
      org: prefix.slice(0, -1).join("/"),
      repo: prefix[prefix.length - 1] ?? "",
      tab: "pulls",
      prId: segments[segments.length - 1]!,
    };
  }

  // Nested org PR commit-scoped diff deep-link without /-/:
  // /{org}/{suborg...}/{repo}/pulls/{prId}/commits/{sha} (org depth 1..3 -> 7..9 total segments)
  if (
    segments.length >= 7 &&
    segments.length <= MAX_ORG_SEGMENTS + 5 &&
    segments[segments.length - 4] === "pulls" &&
    segments[segments.length - 3] &&
    segments[segments.length - 2] === "commits" &&
    segments[segments.length - 1]
  ) {
    const prefix = segments.slice(0, -4);
    return {
      kind: "repo-tab",
      org: prefix.slice(0, -1).join("/"),
      repo: prefix[prefix.length - 1] ?? "",
      tab: "pulls",
      prId: segments[segments.length - 3]!,
      prTab: "files",
      prCommitSha: segments[segments.length - 1]!,
    };
  }

  // Nested org PR tab deep-link without /-/:
  // /{org}/{suborg...}/{repo}/pulls/{prId}/{tab} (org depth 1..3 -> 6..8 total segments)
  if (
    segments.length >= 6 &&
    segments.length <= MAX_ORG_SEGMENTS + 4 &&
    segments[segments.length - 3] === "pulls" &&
    segments[segments.length - 2]
  ) {
    const prTab = parsePRTab(segments[segments.length - 1]);
    if (prTab) {
      const prefix = segments.slice(0, -3);
      return {
        kind: "repo-tab",
        org: prefix.slice(0, -1).join("/"),
        repo: prefix[prefix.length - 1] ?? "",
        tab: "pulls",
        prId: segments[segments.length - 2]!,
        prTab,
      };
    }
  }

  // Nested org Actions run detail deep-link without /-/:
  // /{org}/{suborg...}/{repo}/actions/runs/{runId} (org depth 1..3 -> 6..8 total segments)
  if (
    segments.length >= 6 &&
    segments.length <= MAX_ORG_SEGMENTS + 4 &&
    segments[segments.length - 3] === "actions" &&
    segments[segments.length - 2] === "runs" &&
    segments[segments.length - 1]
  ) {
    const prefix = segments.slice(0, -3);
    const returnPrNumber = parseReturnPrNumber(rawSearch);
    return {
      kind: "repo-tab",
      org: prefix.slice(0, -1).join("/"),
      repo: prefix[prefix.length - 1] ?? "",
      tab: "actions",
      runId: segments[segments.length - 1]!,
      ...(returnPrNumber ? { returnPrNumber } : {}),
    };
  }

  // Ambiguous bare multi-segment paths (2..5 segments without /-/):
  // resolved via BFF GET /api/v1/resolve?path=... into either org or repo.
  if (segments.length <= MAX_ORG_SEGMENTS + 1) {
    const params = new URLSearchParams(rawSearch);
    const tab = params.get("tab")?.trim() || undefined;
    return tab
      ? { kind: "resolve", path: segments.join("/"), tab }
      : { kind: "resolve", path: segments.join("/") };
  }

  return { kind: "code", org, repo, mode: "tree", path: "" };
}

const ORG_TAB_TITLE_LABELS: Record<Exclude<OrgTabKind, "overview" | "settings">, string> = {
  organizations: "Organizations",
  repositories: "Repositories",
  pulls: "Pull Requests",
  people: "People",
};

export function getRouteDocumentTitle(
  route: ParsedRoute,
  currentUsername?: string | null,
): string {
  switch (route.kind) {
    case "home":
      return formatDocumentTitle("Dashboard");
    case "sso-callback":
      return formatDocumentTitle("Signing in");
    case "search":
      return formatDocumentTitle(route.query, "Search");
    case "repo-search-redirect":
      return formatDocumentTitle(route.query, "Search");
    case "settings":
      return formatDocumentTitle(currentUsername, "User Settings");
    case "new-repo":
      return formatDocumentTitle("New Repository");
    case "new-org":
      return formatDocumentTitle("New Organization");
    case "accept-invitation":
      return formatDocumentTitle("Accept Invitation");
    case "user":
      return formatDocumentTitle(route.username, "Profile");
    case "org": {
      if (route.initialTab === "settings") {
        return formatDocumentTitle(route.org, "Organization Settings");
      }
      if (route.initialTab && route.initialTab !== "overview") {
        return formatDocumentTitle(
          route.org,
          ORG_TAB_TITLE_LABELS[route.initialTab],
          "Organization",
        );
      }
      return formatDocumentTitle(route.org, "Organization");
    }
    case "org-rule-insights":
      return formatDocumentTitle(route.org, "Rule Insights");
    case "repo-rule-insights":
      return formatDocumentTitle(`${route.org}/${route.repo}`, "Rule Insights");
    case "resolve":
      return formatDocumentTitle(route.path);
    case "code": {
      const slug = `${route.org}/${route.repo}`;
      return route.path
        ? formatDocumentTitle(route.path, slug)
        : formatDocumentTitle(slug, "Code");
    }
    case "commits":
      return formatDocumentTitle(`${route.org}/${route.repo}`, "Commits");
    case "branches":
      return formatDocumentTitle(`${route.org}/${route.repo}`, "Branches");
    case "tags":
      return formatDocumentTitle(`${route.org}/${route.repo}`, "Tags");
    case "repo-tab": {
      const slug = `${route.org}/${route.repo}`;
      switch (route.tab) {
        case "pulls":
          return route.prId
            ? formatDocumentTitle(`PR #${route.prId}`, slug)
            : formatDocumentTitle(slug, "Pull Requests");
        case "actions":
          return route.runId
            ? formatDocumentTitle(`Run #${route.runId}`, slug)
            : formatDocumentTitle(slug, "Actions");
        case "settings":
          return formatDocumentTitle(slug, "Repository Settings");
      }
    }
  }
}
