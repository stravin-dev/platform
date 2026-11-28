export type RepoTabKind = "pulls" | "actions" | "queue" | "search" | "settings";

export type ParsedRoute =
  | { kind: "user"; username: string }
  | { kind: "org"; org: string }
  | {
      kind: "code";
      org: string;
      repo: string;
      mode: "tree" | "blob";
      ref?: string;
      path: string;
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

export function parseRoute(
  pathname: string,
  defaultOrg = "stravin-dev",
  defaultRepo = "platform",
): ParsedRoute {
  const cleaned = pathname.replace(/\/+$/, "") || "/";
  if (cleaned === "/") {
    return {
      kind: "code",
      org: defaultOrg,
      repo: defaultRepo,
      mode: "tree",
      path: "",
    };
  }

  const segments = cleaned
    .slice(1)
    .split("/")
    .filter(Boolean)
    .map(safeDecode);

  const first = segments[0] ?? "";

  if (first === "u" && segments[1]) {
    return { kind: "user", username: segments[1] };
  }

  if (first === "o" && segments[1]) {
    return { kind: "org", org: segments[1] };
  }

  if (isRepoTab(first)) {
    return {
      kind: "repo-tab",
      org: defaultOrg,
      repo: defaultRepo,
      tab: first,
    };
  }

  if (segments.length === 1) {
    if (!RESERVED_TOP_LEVEL.has(first.toLowerCase())) {
      return { kind: "org", org: first };
    }
    return {
      kind: "code",
      org: defaultOrg,
      repo: defaultRepo,
      mode: "tree",
      path: "",
    };
  }

  const org = first;
  const repo = segments[1] ?? defaultRepo;
  const third = segments[2];

  if (!third) {
    return { kind: "code", org, repo, mode: "tree", path: "" };
  }

  if (isRepoTab(third)) {
    return { kind: "repo-tab", org, repo, tab: third };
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
