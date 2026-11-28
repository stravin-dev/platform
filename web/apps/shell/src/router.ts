export type RepoTabKind = "pulls" | "actions" | "queue" | "search" | "settings";

export type ParsedRoute =
  | { kind: "home" }
  | { kind: "search" }
  | { kind: "settings" }
  | { kind: "user"; username: string }
  | { kind: "org"; org: string }
  | { kind: "new-repo"; defaultOwner?: string }
  | { kind: "new-org" }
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
      kind: "repo-tab";
      org: string;
      repo: string;
      tab: RepoTabKind;
    };

const RESERVED_TOP_LEVEL = new Set<string>([
  "pulls",
  "actions",
  "queue",
  "search",
  "settings",
  "u",
  "o",
  "api",
  "new",
  "orgs",
  "invitations",
]);

function isRepoTab(seg: string): seg is RepoTabKind {
  return (
    seg === "pulls" ||
    seg === "actions" ||
    seg === "queue" ||
    seg === "search" ||
    seg === "settings"
  );
}

function safeDecode(seg: string): string {
  try {
    return decodeURIComponent(seg);
  } catch {
    return seg;
  }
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
    return owner ? { kind: "new-repo", defaultOwner: owner } : { kind: "new-repo" };
  }

  if (first === "orgs" && segments[1] === "new" && segments.length === 2) {
    return { kind: "new-org" };
  }

  if (first === "invitations" && segments[1]) {
    return { kind: "accept-invitation", token: segments[1] };
  }

  if (first === "u" && segments[1]) {
    return { kind: "user", username: segments[1] };
  }

  if (first === "o" && segments[1]) {
    return { kind: "org", org: segments[1] };
  }

  if (first === "search" && segments.length === 1) {
    return { kind: "search" };
  }

  if (first === "settings" && segments.length === 1) {
    return { kind: "settings" };
  }

  if (segments.length === 1) {
    if (!RESERVED_TOP_LEVEL.has(first.toLowerCase())) {
      return { kind: "org", org: first };
    }
    return { kind: "home" };
  }

  if (RESERVED_TOP_LEVEL.has(first.toLowerCase())) {
    return { kind: "home" };
  }

  const org = first;
  const repo = segments[1] ?? "";
  if (!repo) {
    return { kind: "org", org };
  }
  const third = segments[2];

  if (!third) {
    return { kind: "code", org, repo, mode: "tree", path: "" };
  }

  if (isRepoTab(third)) {
    return { kind: "repo-tab", org, repo, tab: third };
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

  return { kind: "code", org, repo, mode: "tree", path: "" };
}
