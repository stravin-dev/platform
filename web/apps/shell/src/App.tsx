import {
  Fragment,
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from "react";
import {
  AuthProvider,
  Avatar,
  Badge,
  Button,
  HighlightedSearchQuery,
  NotificationBell,
  ResponsiveDrawer,
  StravinMark,
  ThemeProvider,
  ThemeToggle,
  buildCodePath,
  setPersistedRepoRef,
  useAuth,
  useDocumentTitle,
  usePersistedRepoRef,
  type RepoVisibility,
  type RepositoryItem,
  type SessionUser,
  type StravinApiClient,
} from "@stravin/ui";
import { DashboardPage } from "./DashboardPage";
import { GlobalSearchModal } from "./GlobalSearchModal";
import {
  RepoSwitcherMenu,
  RepoVisibilityIcon,
  buildRepoSwitcherEntries,
} from "./RepoSwitcherMenu";
import { UserAccountMenu } from "./UserAccountMenu";
import {
  buildActionsPath,
  buildLegacyRepoSearchRedirect,
  buildPullsPath,
  encodePathSegments,
  getRouteDocumentTitle,
  parseOrgTab,
  parseRoute,
  parseUserTab,
  type OrgTabKind,
  type ParsedRoute,
  type RepoTabKind,
  type UserTabKind,
} from "./router";

const RepoOverviewPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.RepoOverviewPage })),
);
const CommitLogPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.CommitLogPage })),
);
const BranchesPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.BranchesPage })),
);
const TagsPage = lazy(() =>
  import("@stravin/code").then((m) => ({ default: m.TagsPage })),
);
const UserProfilePage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.UserProfilePage })),
);
const OrgProfilePage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.OrgProfilePage })),
);
const CreateRepoPage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.CreateRepoPage })),
);
const CreateOrgPage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.CreateOrgPage })),
);
const AcceptInvitationPage = lazy(() =>
  import("@stravin/profiles").then((m) => ({ default: m.AcceptInvitationPage })),
);
const PullsPage = lazy(() => import("@stravin/review"));
const ActionsPage = lazy(() => import("@stravin/run"));
const SearchPage = lazy(() => import("@stravin/index-client"));
const RepoSettingsPage = lazy(() =>
  import("@stravin/settings").then((m) => ({ default: m.RepoSettingsPage })),
);
const UserSettingsPage = lazy(() =>
  import("@stravin/settings").then((m) => ({ default: m.UserSettingsPage })),
);
const OrgSettingsPage = lazy(() =>
  import("@stravin/settings").then((m) => ({ default: m.OrgSettingsPage })),
);

const OWNER_LINK_CLASS =
  "hidden cursor-pointer font-mono text-xs font-semibold text-text-primary transition-colors hover:text-accent-fg sm:inline";

const DRAWER_NAV_LINK_BASE =
  "box-border inline-flex h-9 cursor-pointer items-center justify-start gap-1.5 whitespace-nowrap rounded-md px-3.5 py-0 text-sm transition-colors";
const DRAWER_NAV_LINK_ACTIVE =
  "border border-transparent bg-strata-teal text-limestone-50 font-medium hover:bg-abyss-teal focus-visible:ring-2 focus-visible:ring-link";
const DRAWER_NAV_LINK_IDLE =
  "border border-border-subtle bg-surface text-text-primary hover:bg-surface-elevated focus-visible:ring-2 focus-visible:ring-link";

function drawerNavLinkClass(active: boolean): string {
  return `${DRAWER_NAV_LINK_BASE} ${active ? DRAWER_NAV_LINK_ACTIVE : DRAWER_NAV_LINK_IDLE}`;
}

function formatRepoVisibilityLabel(visibility: string | undefined): string | null {
  switch (visibility?.toLowerCase()) {
    case "public":
      return "Public";
    case "private":
      return "Private";
    case "internal":
      return "Internal";
    default:
      return null;
  }
}

function ShellLayout() {
  const { session, loading, client, signOut, openAuthModal } = useAuth();
  const [locationPath, setLocationPath] = useState<string>(
    () => window.location.pathname + window.location.search,
  );
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [repoMenuOpen, setRepoMenuOpen] = useState(false);
  const [createMenuOpen, setCreateMenuOpen] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [searchModalOpen, setSearchModalOpen] = useState(false);
  const [searchModalInitialQuery, setSearchModalInitialQuery] = useState<string | null>(null);
  const [ownerReposState, setOwnerReposState] = useState<{
    org: string;
    repos: RepositoryItem[];
  } | null>(null);
  const [fallbackRepoVisibility, setFallbackRepoVisibility] = useState<{
    key: string;
    visibility: RepoVisibility;
  } | null>(null);
  const [orgMetaCache, setOrgMetaCache] = useState<
    Record<string, { displayName: string; avatarUrl: string; isPersonal: boolean; depth?: number }>
  >({});
  const fetchedOrgsRef = useRef<Set<string>>(new Set());
  const [userMetaCache, setUserMetaCache] = useState<
    Record<string, { displayName: string; avatarUrl: string }>
  >({});
  const fetchedUsersRef = useRef<Set<string>>(new Set());
  const [resolvedBareRoute, setResolvedBareRoute] = useState<{
    path: string;
    tab?: string;
    authKey: boolean;
    route: ParsedRoute;
  } | null>(null);
  const createMenuRef = useRef<HTMLDivElement>(null);

  const parsed: ParsedRoute = useMemo(() => parseRoute(locationPath), [locationPath]);

  const effectiveRoute: ParsedRoute = useMemo(() => {
    if (parsed.kind !== "resolve") {
      return parsed;
    }
    if (
      !resolvedBareRoute ||
      resolvedBareRoute.path !== parsed.path ||
      resolvedBareRoute.authKey !== session.authenticated
    ) {
      return parsed;
    }
    if (resolvedBareRoute.route.kind === "org") {
      const orgTab = parseOrgTab(parsed.tab);
      return orgTab
        ? { kind: "org", org: resolvedBareRoute.route.org, initialTab: orgTab }
        : { kind: "org", org: resolvedBareRoute.route.org };
    }
    if (resolvedBareRoute.route.kind === "user") {
      const userTab = parseUserTab(parsed.tab);
      return userTab
        ? { kind: "user", username: resolvedBareRoute.route.username, initialTab: userTab }
        : { kind: "user", username: resolvedBareRoute.route.username };
    }
    return resolvedBareRoute.route;
  }, [parsed, resolvedBareRoute, session.authenticated]);

  const routeDocumentTitle = useMemo(
    () => getRouteDocumentTitle(effectiveRoute, session.username),
    [effectiveRoute, session.username],
  );
  useDocumentTitle(routeDocumentTitle);

  const isRepoSurface =
    effectiveRoute.kind === "code" ||
    effectiveRoute.kind === "commits" ||
    effectiveRoute.kind === "branches" ||
    effectiveRoute.kind === "tags" ||
    effectiveRoute.kind === "repo-tab";
  const isOrgSurface = effectiveRoute.kind === "org";
  const isUserSurface =
    effectiveRoute.kind === "user" || effectiveRoute.kind === "settings";
  const activeOrg =
    effectiveRoute.kind === "org" ||
    effectiveRoute.kind === "code" ||
    effectiveRoute.kind === "commits" ||
    effectiveRoute.kind === "branches" ||
    effectiveRoute.kind === "tags" ||
    effectiveRoute.kind === "repo-tab"
      ? effectiveRoute.org
      : null;
  const activeRepo = isRepoSurface ? effectiveRoute.repo : null;
  const activeUser =
    effectiveRoute.kind === "user"
      ? effectiveRoute.username
      : effectiveRoute.kind === "settings" && session.authenticated && session.username
        ? session.username
        : null;

  const activeRepoTab: "code" | RepoTabKind | null =
    effectiveRoute.kind === "code" ||
    effectiveRoute.kind === "commits" ||
    effectiveRoute.kind === "branches" ||
    effectiveRoute.kind === "tags"
      ? "code"
      : effectiveRoute.kind === "repo-tab"
        ? effectiveRoute.tab
        : null;

  const activeOrgTab: OrgTabKind | null =
    effectiveRoute.kind === "org"
      ? (effectiveRoute.initialTab ?? "overview")
      : null;

  const activeUserTab: UserTabKind | "settings" | null =
    effectiveRoute.kind === "user"
      ? (effectiveRoute.initialTab ?? "overview")
      : effectiveRoute.kind === "settings"
        ? "settings"
        : null;

  const showUserSettingsTab =
    effectiveRoute.kind === "settings" ||
    Boolean(
      activeUser &&
        session.authenticated &&
        session.username &&
        session.username.toLowerCase() === activeUser.toLowerCase(),
    );

  const ownerReposLoadedForActiveOrg = Boolean(activeOrg && ownerReposState?.org === activeOrg);
  const ownerRepos = useMemo(
    () => (ownerReposLoadedForActiveOrg ? ownerReposState?.repos ?? [] : []),
    [ownerReposLoadedForActiveOrg, ownerReposState],
  );

  useEffect(() => {
    if (!isRepoSurface || !activeOrg) {
      setOwnerReposState(null);
      return;
    }
    let active = true;
    client
      .listOrgRepos(activeOrg)
      .then((list) => {
        if (active) setOwnerReposState({ org: activeOrg, repos: list });
      })
      .catch(() =>
        client
          .listUserRepos(activeOrg)
          .then((list) => {
            if (active) setOwnerReposState({ org: activeOrg, repos: list });
          })
          .catch(() => {
            if (active) setOwnerReposState({ org: activeOrg, repos: [] });
          }),
      );
    return () => {
      active = false;
    };
  }, [activeOrg, client, isRepoSurface]);

  const activeRepoKey = isRepoSurface && activeOrg && activeRepo ? `${activeOrg}/${activeRepo}` : null;
  const matchedOwnerRepo = useMemo(
    () => (activeRepo ? ownerRepos.find((r) => r.name === activeRepo) : undefined),
    [activeRepo, ownerRepos],
  );

  useEffect(() => {
    if (
      !isRepoSurface ||
      !activeOrg ||
      !activeRepo ||
      !activeRepoKey ||
      !ownerReposLoadedForActiveOrg ||
      matchedOwnerRepo ||
      typeof client.getRepoOverview !== "function"
    ) {
      return;
    }
    let active = true;
    client
      .getRepoOverview(activeOrg, activeRepo)
      .then((overview) => {
        const visibility = overview?.repository?.visibility;
        if (active && visibility) {
          setFallbackRepoVisibility({ key: activeRepoKey, visibility });
        }
      })
      .catch(() => {
        // Ignore metadata fetch errors; badge stays hidden when visibility is unknown.
      });
    return () => {
      active = false;
    };
  }, [
    activeOrg,
    activeRepo,
    activeRepoKey,
    client,
    isRepoSurface,
    matchedOwnerRepo,
    ownerReposLoadedForActiveOrg,
  ]);

  const activeRepoVisibilityLabel = useMemo(() => {
    if (!isRepoSurface || !activeRepoKey) return null;
    const visibility =
      matchedOwnerRepo?.visibility ??
      (fallbackRepoVisibility?.key === activeRepoKey
        ? fallbackRepoVisibility.visibility
        : undefined);
    return formatRepoVisibilityLabel(visibility);
  }, [activeRepoKey, fallbackRepoVisibility, isRepoSurface, matchedOwnerRepo]);

  const orgLayerPaths = useMemo(() => {
    if (!activeOrg) return [];
    const parts = activeOrg.split("/").filter(Boolean);
    return parts.map((_, idx) => parts.slice(0, idx + 1).join("/"));
  }, [activeOrg]);

  useEffect(() => {
    if (orgLayerPaths.length === 0 || typeof client.getOrgProfile !== "function") {
      return;
    }
    let active = true;
    for (const segmentPath of orgLayerPaths) {
      if (fetchedOrgsRef.current.has(segmentPath)) {
        continue;
      }
      const segmentLabel = segmentPath.split("/").pop() || segmentPath;
      client
        .getOrgProfile(segmentPath)
        .then((org) => {
          if (!active || !org) return;
          const displayName = org.display_name?.trim() || segmentLabel;
          const avatarUrl = org.avatar_url || "";
          const isPersonal = Boolean(org.is_personal);
          const depth = typeof org.depth === "number" ? org.depth : undefined;
          fetchedOrgsRef.current.add(segmentPath);
          if (!isPersonal && displayName === segmentLabel && !avatarUrl && depth === undefined) {
            return;
          }
          setOrgMetaCache((prev) => ({
            ...prev,
            [segmentPath]: {
              displayName,
              avatarUrl,
              isPersonal,
              depth,
            },
          }));
        })
        .catch(() => {
          if (
            !active ||
            segmentPath !== activeOrg ||
            activeOrg.includes("/") ||
            typeof client.getUserProfile !== "function"
          ) {
            return;
          }
          client
            .getUserProfile(activeOrg)
            .then((user) => {
              if (!active || !user?.username) return;
              const displayName = user.display_name?.trim() || user.username;
              const avatarUrl = user.avatar_url || "";
              fetchedOrgsRef.current.add(activeOrg);
              setOrgMetaCache((prev) => ({
                ...prev,
                [activeOrg]: {
                  displayName,
                  avatarUrl,
                  isPersonal: true,
                },
              }));
            })
            .catch(() => {
              // Ignore metadata fetch errors; Avatar falls back to deterministic org avatar.
            });
        });
    }
    return () => {
      active = false;
    };
  }, [activeOrg, client, orgLayerPaths]);

  const isActiveOrgSessionUser = Boolean(
    activeOrg &&
      !activeOrg.includes("/") &&
      session.authenticated &&
      session.username &&
      session.username.toLowerCase() === activeOrg.toLowerCase(),
  );
  const activeOrgMeta = activeOrg ? orgMetaCache[activeOrg] : undefined;
  const isPersonalActiveOrg = Boolean(
    activeOrg &&
      !activeOrg.includes("/") &&
      (activeOrgMeta ? activeOrgMeta.isPersonal : isActiveOrgSessionUser),
  );
  const activeOrgSegmentCount = activeOrg ? activeOrg.split("/").filter(Boolean).length : 0;
  const activeOrgDepth =
    activeOrgMeta?.depth ?? Math.max(0, activeOrgSegmentCount - 1);
  const showOrganizationsTab = Boolean(
    activeOrg &&
      !isPersonalActiveOrg &&
      activeOrgSegmentCount > 0 &&
      activeOrgDepth < 3,
  );
  const orgNavTabs: Array<{ id: OrgTabKind; label: string; activeBorder: string }> = [
    { id: "overview", label: "Overview", activeBorder: "border-strata-teal" },
    ...(showOrganizationsTab
      ? [{ id: "organizations" as const, label: "Organizations", activeBorder: "border-strata-teal" }]
      : []),
    { id: "repositories", label: "Repositories", activeBorder: "border-strata-teal" },
    { id: "pulls", label: "Pull Requests", activeBorder: "border-accent-review" },
    { id: "people", label: "People", activeBorder: "border-strata-teal" },
    { id: "settings", label: "Settings", activeBorder: "border-strata-teal" },
  ];
  const userAvatarTarget = activeUser || (isPersonalActiveOrg ? activeOrg : null);

  useEffect(() => {
    if (!userAvatarTarget || typeof client.getUserProfile !== "function") {
      return;
    }
    if (fetchedUsersRef.current.has(userAvatarTarget)) {
      return;
    }
    let active = true;
    client
      .getUserProfile(userAvatarTarget)
      .then((user) => {
        if (!active || !user?.username) return;
        const displayName = user.display_name?.trim() || userAvatarTarget;
        const avatarUrl = user.avatar_url || "";
        fetchedUsersRef.current.add(userAvatarTarget);
        if (displayName === userAvatarTarget && !avatarUrl) {
          return;
        }
        setUserMetaCache((prev) => ({
          ...prev,
          [userAvatarTarget]: {
            displayName,
            avatarUrl,
          },
        }));
      })
      .catch(() => {
        // Ignore metadata fetch errors; Avatar falls back to deterministic user avatar.
      });
    return () => {
      active = false;
    };
  }, [userAvatarTarget, client]);

  const isAvatarUserSelf = Boolean(
    userAvatarTarget &&
      session.authenticated &&
      session.username &&
      session.username.toLowerCase() === userAvatarTarget.toLowerCase(),
  );
  const activeUserMeta = userAvatarTarget ? userMetaCache[userAvatarTarget] : undefined;
  const activeUserDisplayName =
    activeUserMeta?.displayName ||
    (isPersonalActiveOrg ? activeOrgMeta?.displayName : undefined) ||
    userAvatarTarget ||
    "";
  const syncedPersonalOrgAvatarUrl =
    isPersonalActiveOrg &&
    activeOrgMeta?.avatarUrl &&
    !activeOrgMeta.avatarUrl.startsWith("/api/v1/avatars/orgs/")
      ? activeOrgMeta.avatarUrl
      : undefined;
  const activeUserAvatarUrl =
    activeUserMeta?.avatarUrl ||
    (isAvatarUserSelf ? session.avatar_url : undefined) ||
    syncedPersonalOrgAvatarUrl ||
    undefined;

  useEffect(() => {
    const onPopState = () =>
      setLocationPath(window.location.pathname + window.location.search);
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  useEffect(() => {
    if (parsed.kind !== "repo-search-redirect") return;
    const target = buildLegacyRepoSearchRedirect(parsed.org, parsed.repo, parsed.query);
    if (window.location.pathname + window.location.search !== target) {
      window.history.replaceState(null, "", target);
    }
    setLocationPath(target);
  }, [parsed]);

  useEffect(() => {
    const onGlobalKeyDown = (event: KeyboardEvent) => {
      if (
        event.key !== "/" ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        event.defaultPrevented
      ) {
        return;
      }
      const target = event.target as HTMLElement | null;
      if (target) {
        const tag = target.tagName;
        if (
          tag === "INPUT" ||
          tag === "TEXTAREA" ||
          tag === "SELECT" ||
          target.isContentEditable ||
          target.getAttribute("contenteditable") === "true"
        ) {
          return;
        }
      }
      event.preventDefault();
      setRepoMenuOpen(false);
      setCreateMenuOpen(false);
      setUserMenuOpen(false);
      setSearchModalInitialQuery(null);
      setSearchModalOpen(true);
    };
    document.addEventListener("keydown", onGlobalKeyDown);
    return () => document.removeEventListener("keydown", onGlobalKeyDown);
  }, []);

  useEffect(() => {
    if (!createMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (
        createMenuRef.current &&
        !createMenuRef.current.contains(e.target as Node)
      ) {
        setCreateMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setCreateMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [createMenuOpen]);

  const navigate = useCallback((nextPath: string) => {
    setMobileMenuOpen(false);
    setRepoMenuOpen(false);
    setCreateMenuOpen(false);
    setUserMenuOpen(false);
    const current = window.location.pathname + window.location.search;
    if (nextPath !== current) {
      window.history.pushState(null, "", nextPath);
    }
    setLocationPath(nextPath);
  }, []);

  const handleLinkClick = useCallback(
    (e: ReactMouseEvent<HTMLAnchorElement>, path: string) => {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) {
        return;
      }
      e.preventDefault();
      navigate(path);
    },
    [navigate],
  );

  useEffect(() => {
    if (parsed.kind !== "resolve") {
      return;
    }
    const parts = parsed.path.split("/").filter(Boolean);
    const orgTab = parseOrgTab(parsed.tab);
    const userTab = parseUserTab(parsed.tab);
    const fallbackRoute: ParsedRoute =
      parts.length === 1
        ? orgTab
          ? { kind: "org", org: parts[0] ?? "", initialTab: orgTab }
          : { kind: "org", org: parts[0] ?? "" }
        : {
            kind: "code",
            org: parts.slice(0, -1).join("/"),
            repo: parts[parts.length - 1] ?? "",
            mode: "tree",
            path: "",
          };
    if (typeof client.resolvePath !== "function") {
      setResolvedBareRoute({
        path: parsed.path,
        tab: parsed.tab,
        authKey: session.authenticated,
        route: fallbackRoute,
      });
      return;
    }
    let active = true;
    client
      .resolvePath(parsed.path)
      .then((res) => {
        if (!active) return;
        if (res.kind === "user") {
          const canonicalUser = res.username || res.canonical_path || parsed.path;
          const userRoute: ParsedRoute = userTab
            ? { kind: "user", username: canonicalUser, initialTab: userTab }
            : { kind: "user", username: canonicalUser };
          setResolvedBareRoute({
            path: parsed.path,
            tab: parsed.tab,
            authKey: session.authenticated,
            route: userRoute,
          });
          return;
        }
        if (res.kind === "org") {
          const canonical = res.canonical_path || res.org;
          const orgRoute: ParsedRoute = orgTab
            ? { kind: "org", org: canonical, initialTab: orgTab }
            : { kind: "org", org: canonical };
          if (
            res.redirect &&
            canonical &&
            canonical.toLowerCase() !== parsed.path.toLowerCase()
          ) {
            const query = parsed.tab ? `?tab=${encodeURIComponent(parsed.tab)}` : "";
            const target = `/${encodePathSegments(canonical)}${query}`;
            window.history.replaceState(null, "", target);
            setResolvedBareRoute({
              path: canonical,
              tab: parsed.tab,
              authKey: session.authenticated,
              route: orgRoute,
            });
            setLocationPath(target);
            return;
          }
          setResolvedBareRoute({
            path: parsed.path,
            tab: parsed.tab,
            authKey: session.authenticated,
            route: orgRoute,
          });
          return;
        }
        if (res.kind === "repo" && res.org && res.repo) {
          setResolvedBareRoute({
            path: parsed.path,
            tab: parsed.tab,
            authKey: session.authenticated,
            route: {
              kind: "code",
              org: res.org,
              repo: res.repo,
              mode: "tree",
              path: "",
            },
          });
          return;
        }
        setResolvedBareRoute({
          path: parsed.path,
          tab: parsed.tab,
          authKey: session.authenticated,
          route: fallbackRoute,
        });
      })
      .catch(() => {
        if (!active) return;
        // Fall back to OrgProfilePage (1-segment) or RepoOverviewPage (multi-segment)
        // so private or unseeded repos still display the Sign-In prompt with returnTo preserved.
        setResolvedBareRoute({
          path: parsed.path,
          tab: parsed.tab,
          authKey: session.authenticated,
          route: fallbackRoute,
        });
      });
    return () => {
      active = false;
    };
  }, [client, parsed, session.authenticated]);

  useEffect(() => {
    if (parsed.kind !== "user") {
      return;
    }
    // Gracefully canonicalize legacy incoming /u/{username} URLs without a reload.
    if (locationPath.startsWith("/u/")) {
      const qIdx = locationPath.indexOf("?");
      const query = qIdx >= 0 ? locationPath.slice(qIdx) : "";
      const canonicalURL = `/${encodeURIComponent(parsed.username)}${query}`;
      if (window.location.pathname + window.location.search !== canonicalURL) {
        window.history.replaceState(null, "", canonicalURL);
      }
    }
  }, [locationPath, parsed]);

  useEffect(() => {
    if (parsed.kind !== "org") {
      return;
    }
    // Gracefully canonicalize legacy incoming /o/{org_path} URLs without a reload.
    if (locationPath.startsWith("/o/")) {
      const canonicalURL = `/${encodePathSegments(parsed.org)}`;
      if (window.location.pathname !== canonicalURL) {
        window.history.replaceState(null, "", canonicalURL);
      }
    }
    if (typeof client.resolveOrgPath !== "function") {
      return;
    }
    let active = true;
    client
      .resolveOrgPath(parsed.org)
      .then((res) => {
        if (!active || !res.redirect || !res.canonical_path) return;
        if (res.canonical_path.toLowerCase() === parsed.org.toLowerCase()) return;
        const encoded = encodePathSegments(res.canonical_path);
        const target =
          parsed.initialTab === "settings"
            ? res.canonical_path.includes("/")
              ? `/${encoded}/-/org/settings`
              : `/${encoded}/-/settings`
            : `/${encoded}`;
        window.history.replaceState(null, "", target);
        setLocationPath(target);
      })
      .catch(() => {
        // Ignore resolution errors; OrgProfilePage will display 404/error state.
      });
    return () => {
      active = false;
    };
  }, [client, locationPath, parsed]);

  const persistedRepoRef = usePersistedRepoRef(activeOrg, activeRepo);

  useEffect(() => {
    if (effectiveRoute.kind === "code" && effectiveRoute.ref && !effectiveRoute.path) {
      setPersistedRepoRef(
        effectiveRoute.org,
        effectiveRoute.repo,
        effectiveRoute.ref,
        matchedOwnerRepo?.default_branch,
      );
    } else if (effectiveRoute.kind === "commits" && effectiveRoute.ref) {
      const isSingleCommitUrl =
        locationPath.includes("/commit/") && !locationPath.includes("/commits/");
      if (!isSingleCommitUrl) {
        setPersistedRepoRef(
          effectiveRoute.org,
          effectiveRoute.repo,
          effectiveRoute.ref,
          matchedOwnerRepo?.default_branch,
        );
      }
    }
  }, [effectiveRoute, locationPath, matchedOwnerRepo?.default_branch]);

  const repoNavTabs: Array<{
    id: "code" | RepoTabKind;
    label: string;
    activeBorder: string;
  }> = [
    { id: "code", label: "Code", activeBorder: "border-strata-teal" },
    { id: "pulls", label: "Pull Requests", activeBorder: "border-accent-review" },
    { id: "actions", label: "Actions", activeBorder: "border-accent-run" },
    { id: "settings", label: "Settings", activeBorder: "border-strata-teal" },
  ];

  const userNavTabs: Array<{ id: UserTabKind | "settings"; label: string }> = [
    { id: "overview", label: "Overview" },
    { id: "repositories", label: "Repositories" },
    { id: "activity", label: "Activity" },
    ...(showUserSettingsTab ? [{ id: "settings" as const, label: "Settings" }] : []),
  ];

  const getRepoTabHref = (tab: "code" | RepoTabKind): string | null => {
    if (!activeOrg || !activeRepo) return null;
    const orgUrl = encodePathSegments(activeOrg);
    const repoUrl = encodeURIComponent(activeRepo);
    if (tab === "code") {
      return persistedRepoRef
        ? buildCodePath(
            activeOrg,
            activeRepo,
            "tree",
            persistedRepoRef,
            "",
            matchedOwnerRepo?.default_branch,
          )
        : `/${orgUrl}/${repoUrl}`;
    }
    return activeOrg.includes("/")
      ? `/${orgUrl}/${repoUrl}/-/${tab}`
      : `/${orgUrl}/${repoUrl}/${tab}`;
  };

  const getOrgTabHref = (tab: OrgTabKind): string | null => {
    if (!activeOrg) return null;
    const orgUrl = encodePathSegments(activeOrg);
    if (tab === "overview") {
      return `/${orgUrl}`;
    }
    if (tab === "settings") {
      return activeOrg.includes("/") ? `/${orgUrl}/-/org/settings` : `/${orgUrl}/-/settings`;
    }
    return `/${orgUrl}?tab=${tab}`;
  };

  const getUserTabHref = (tab: UserTabKind | "settings"): string | null => {
    if (tab === "settings") {
      return "/settings";
    }
    if (!activeUser) return null;
    const userUrl = encodeURIComponent(activeUser);
    return tab === "overview" ? `/${userUrl}` : `/${userUrl}?tab=${tab}`;
  };

  const getRepoHref = (nextRepo: string): string | null => {
    if (!activeOrg || !nextRepo) return null;
    return `/${encodePathSegments(activeOrg)}/${encodeURIComponent(nextRepo)}`;
  };

  const mobileRepoEntries = useMemo(() => {
    if (!isRepoSurface || !activeRepo) return [];
    return buildRepoSwitcherEntries(ownerRepos, activeRepo);
  }, [activeRepo, isRepoSurface, ownerRepos]);

  const ownerSegments: Array<{
    label: string;
    href: string;
    avatar: {
      kind: "user" | "org";
      name: string;
      seed: string;
      src?: string;
    };
  }> = activeUser
    ? [
        {
          label: activeUser,
          href: `/${encodeURIComponent(activeUser)}`,
          avatar: {
            kind: "user",
            name: activeUserDisplayName,
            seed: activeUser,
            src: activeUserAvatarUrl,
          },
        },
      ]
    : activeOrg
      ? isPersonalActiveOrg
        ? [
            {
              label: activeOrg,
              href: `/${encodePathSegments(activeOrg)}`,
              avatar: {
                kind: "user",
                name: activeUserDisplayName,
                seed: activeOrg,
                src: activeUserAvatarUrl,
              },
            },
          ]
        : activeOrg
            .split("/")
            .filter(Boolean)
            .map((part, idx, parts) => {
              const segmentPath = parts.slice(0, idx + 1).join("/");
              const meta = orgMetaCache[segmentPath];
              return {
                label: part,
                href: `/${encodePathSegments(segmentPath)}`,
                avatar: {
                  kind: "org" as const,
                  name: meta?.displayName || part,
                  seed: segmentPath,
                  src: meta?.avatarUrl || undefined,
                },
              };
            })
      : [];

  return (
    <div className="min-h-screen w-full bg-canvas text-text-primary">
      {/* 4-tier full-width responsive header: <768px (px-3), 768-1023px (md:px-4), 1024-1439px (lg:px-5), >=1440px (2xl:px-6) */}
      <header className="sticky top-0 z-30 w-full border-b border-border-subtle bg-surface/95 backdrop-blur">
        <div className="flex w-full items-center justify-between gap-3 px-3 py-2.5 md:px-4 lg:px-5 2xl:px-6">
          <div className="flex min-w-0 items-center gap-2.5">
            <button
              type="button"
              aria-label="Open navigation menu"
              onClick={() => setMobileMenuOpen(true)}
              className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border border-border-subtle text-text-muted hover:text-text-primary md:hidden"
            >
              ☰
            </button>

            <a
              href="/"
              onClick={(e) => handleLinkClick(e, "/")}
              aria-label="Stravin"
              className="flex cursor-pointer items-center gap-2 text-left"
            >
              <StravinMark className="h-6 w-6 shrink-0" />
              {ownerSegments.length === 0 && (
                <span className="font-display text-base font-semibold tracking-tight text-text-primary">
                  Stravin
                </span>
              )}
            </a>

            {ownerSegments.map((seg, idx) => (
              <Fragment key={seg.href}>
                {idx > 0 && (
                  <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
                    /
                  </span>
                )}
                <span className="hidden items-center gap-1.5 sm:inline-flex">
                  <Avatar
                    kind={seg.avatar.kind}
                    name={seg.avatar.name}
                    seed={seg.avatar.seed}
                    src={seg.avatar.src}
                    size="xs"
                  />
                  <a
                    href={seg.href}
                    onClick={(e) => handleLinkClick(e, seg.href)}
                    className={OWNER_LINK_CLASS}
                  >
                    {seg.label}
                  </a>
                </span>
              </Fragment>
            ))}

            {isRepoSurface && activeOrg && activeRepo && (
              <>
                <span aria-hidden="true" className="hidden text-text-muted/60 sm:inline">
                  /
                </span>

                <RepoSwitcherMenu
                  activeOrg={activeOrg}
                  activeRepo={activeRepo}
                  ownerRepos={ownerRepos}
                  open={repoMenuOpen}
                  onOpenChange={(nextOpen) => {
                    if (nextOpen) {
                      setCreateMenuOpen(false);
                      setUserMenuOpen(false);
                    }
                    setRepoMenuOpen(nextOpen);
                  }}
                  onNavigate={navigate}
                />

                {activeRepoVisibilityLabel && (
                  <span className="hidden shrink-0 sm:inline-flex">
                    <Badge variant="neutral" data-testid="header-repo-visibility">
                      {activeRepoVisibilityLabel}
                    </Badge>
                  </span>
                )}
              </>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              aria-label="Search Stravin (Press / to search)"
              onClick={() => {
                setRepoMenuOpen(false);
                setCreateMenuOpen(false);
                setUserMenuOpen(false);
                setSearchModalInitialQuery(null);
                setSearchModalOpen(true);
              }}
              className="inline-flex h-8 cursor-pointer items-center gap-2 rounded-md border border-border-subtle bg-canvas px-2.5 text-xs text-text-muted transition-colors hover:border-accent-fg/60 hover:text-text-primary sm:min-w-[13rem]"
            >
              <svg
                viewBox="0 0 16 16"
                fill="none"
                stroke="currentColor"
                strokeWidth={1.5}
                aria-hidden="true"
                className="h-3.5 w-3.5 shrink-0"
              >
                <circle cx="7" cy="7" r="4.5" />
                <path d="m10.5 10.5 3 3" strokeLinecap="round" />
              </svg>
              {effectiveRoute.kind === "search" && effectiveRoute.query?.trim() ? (
                <span
                  data-testid="header-search-query"
                  className="hidden max-w-[18rem] truncate font-mono text-xs sm:inline-block"
                >
                  <HighlightedSearchQuery query={effectiveRoute.query.trim()} />
                </span>
              ) : (
                <span className="hidden items-center gap-1 sm:inline-flex">
                  <span>Type</span>
                  <kbd className="rounded border border-border-subtle bg-surface px-1 py-0.5 font-mono text-[10px] leading-none text-text-primary">
                    /
                  </kbd>
                  <span>to search</span>
                </span>
              )}
            </button>
            <ThemeToggle />
            {loading ? (
              <span className="text-xs text-text-muted">Checking session…</span>
            ) : session.authenticated ? (
              <>
                <div ref={createMenuRef} className="relative">
                  <button
                    type="button"
                    aria-label="Create new"
                    aria-haspopup="menu"
                    aria-expanded={createMenuOpen}
                    onClick={() => {
                      setRepoMenuOpen(false);
                      setUserMenuOpen(false);
                      setCreateMenuOpen((prev) => !prev);
                    }}
                    className="inline-flex h-8 cursor-pointer items-center justify-center gap-1 rounded-md border border-border-subtle bg-canvas px-2 font-mono text-xs font-semibold text-text-primary transition-colors hover:border-accent-fg/60 hover:bg-surface-elevated"
                    title="Create new repository or organization"
                  >
                    <span aria-hidden="true">+</span>
                    <span aria-hidden="true" className="text-[10px] text-text-muted">
                      ▾
                    </span>
                  </button>
                  {createMenuOpen && (
                    <div
                      role="menu"
                      aria-label="Create new menu"
                      className="absolute right-0 z-40 mt-1.5 w-48 rounded-lg border border-border-subtle bg-surface py-1 shadow-xl"
                    >
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() =>
                          navigate(
                            effectiveRoute.kind === "new-repo"
                              ? "/new"
                              : `/new?returnTo=${encodeURIComponent(locationPath)}`,
                          )
                        }
                        className="flex w-full cursor-pointer items-center px-3 py-2 text-left text-xs text-text-primary hover:bg-surface-elevated"
                      >
                        New repository
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => navigate("/orgs/new")}
                        className="flex w-full cursor-pointer items-center px-3 py-2 text-left text-xs text-text-primary hover:bg-surface-elevated"
                      >
                        New organization
                      </button>
                    </div>
                  )}
                </div>
                <NotificationBell />
                <UserAccountMenu
                  session={session}
                  open={userMenuOpen}
                  onOpenChange={(nextOpen) => {
                    if (nextOpen) {
                      setRepoMenuOpen(false);
                      setCreateMenuOpen(false);
                    }
                    setUserMenuOpen(nextOpen);
                  }}
                  onNavigate={navigate}
                  onSignOut={() => void signOut()}
                />
              </>
            ) : (
              <>
                <Button size="sm" variant="ghost" onClick={() => openAuthModal("signin")}>
                  Sign in
                </Button>
                <Button size="sm" variant="primary" onClick={() => openAuthModal("signup")}>
                  Sign up
                </Button>
              </>
            )}
          </div>
        </div>

        {/* Repository tab bar with product-layer 2px underlines */}
        {isRepoSurface && activeOrg && activeRepo && (
          <nav
            aria-label="Primary"
            className="flex w-full items-center gap-1 overflow-x-auto border-t border-border-subtle/60 px-3 md:px-4 lg:px-5 2xl:px-6"
          >
            {repoNavTabs.map((item) => {
              const href = getRepoTabHref(item.id);
              if (!href) return null;
              return (
                <a
                  key={item.id}
                  href={href}
                  onClick={(e) => handleLinkClick(e, href)}
                  aria-current={activeRepoTab === item.id ? "page" : undefined}
                  className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                    activeRepoTab === item.id
                      ? `${item.activeBorder} text-text-primary`
                      : "border-transparent text-text-muted hover:text-accent-fg"
                  }`}
                >
                  {item.label}
                </a>
              );
            })}
          </nav>
        )}

        {/* Organization tab bar matching repository header nav */}
        {isOrgSurface && activeOrg && (
          <nav
            aria-label="Primary"
            className="flex w-full items-center gap-1 overflow-x-auto border-t border-border-subtle/60 px-3 md:px-4 lg:px-5 2xl:px-6"
          >
            {orgNavTabs.map((item) => {
              const href = getOrgTabHref(item.id);
              if (!href) return null;
              return (
                <a
                  key={item.id}
                  href={href}
                  onClick={(e) => handleLinkClick(e, href)}
                  aria-current={activeOrgTab === item.id ? "page" : undefined}
                  className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                    activeOrgTab === item.id
                      ? `${item.activeBorder} text-text-primary`
                      : "border-transparent text-text-muted hover:text-accent-fg"
                  }`}
                >
                  {item.label}
                </a>
              );
            })}
          </nav>
        )}

        {/* User / People tab bar matching repository header nav */}
        {isUserSurface && activeUser && (
          <nav
            aria-label="Primary"
            className="flex w-full items-center gap-1 overflow-x-auto border-t border-border-subtle/60 px-3 md:px-4 lg:px-5 2xl:px-6"
          >
            {userNavTabs.map((item) => {
              const href = getUserTabHref(item.id);
              if (!href) return null;
              return (
                <a
                  key={item.id}
                  href={href}
                  onClick={(e) => handleLinkClick(e, href)}
                  aria-current={activeUserTab === item.id ? "page" : undefined}
                  className={`shrink-0 cursor-pointer border-b-2 px-3 py-2 text-xs font-medium transition-colors ${
                    activeUserTab === item.id
                      ? "border-strata-teal text-text-primary"
                      : "border-transparent text-text-muted hover:text-accent-fg"
                  }`}
                >
                  {item.label}
                </a>
              );
            })}
          </nav>
        )}
      </header>

      <ResponsiveDrawer
        open={mobileMenuOpen}
        onClose={() => setMobileMenuOpen(false)}
        title="Stravin Navigation"
      >
        <div className="space-y-4">
          {isRepoSurface && activeOrg && activeRepo && (
            <>
              <div>
                <div className="mb-1.5 text-xs font-medium text-text-muted">
                  Repository
                </div>
                <div
                  role="group"
                  aria-label="Repository"
                  className="max-h-48 overflow-y-auto divide-y divide-border-subtle/60 rounded-md border border-border-subtle bg-canvas"
                >
                  {mobileRepoEntries.map((entry) => {
                    const isActive = entry.name === activeRepo;
                    const repoHref = getRepoHref(entry.name);
                    if (!repoHref) return null;
                    return (
                      <a
                        key={entry.name}
                        href={repoHref}
                        aria-current={isActive ? "page" : undefined}
                        onClick={(e) => handleLinkClick(e, repoHref)}
                        className={`flex w-full cursor-pointer items-center gap-2 px-2.5 py-2 text-left font-mono text-xs transition-colors hover:bg-surface-elevated ${
                          isActive
                            ? "bg-surface-elevated font-semibold text-link"
                            : "text-text-primary"
                        }`}
                      >
                        <RepoVisibilityIcon visibility={entry.visibility} />
                        <span className="min-w-0 flex-1 truncate">
                          {activeOrg}/{entry.name}
                        </span>
                      </a>
                    );
                  })}
                </div>
              </div>
              <div className="flex flex-col gap-1">
                {repoNavTabs.map((item) => {
                  const href = getRepoTabHref(item.id);
                  if (!href) return null;
                  const isActive = activeRepoTab === item.id;
                  return (
                    <a
                      key={item.id}
                      href={href}
                      onClick={(e) => handleLinkClick(e, href)}
                      aria-current={isActive ? "page" : undefined}
                      className={drawerNavLinkClass(isActive)}
                    >
                      {item.label}
                    </a>
                  );
                })}
              </div>
              <hr className="my-2 border-border-subtle" />
            </>
          )}

          {isOrgSurface && activeOrg && (
            <>
              <div>
                <div className="mb-1.5 text-xs font-medium text-text-muted">
                  Organization
                </div>
                <div className="flex flex-col gap-1">
                  {orgNavTabs.map((item) => {
                    const href = getOrgTabHref(item.id);
                    if (!href) return null;
                    const isActive = activeOrgTab === item.id;
                    return (
                      <a
                        key={item.id}
                        href={href}
                        onClick={(e) => handleLinkClick(e, href)}
                        aria-current={isActive ? "page" : undefined}
                        className={drawerNavLinkClass(isActive)}
                      >
                        {item.label}
                      </a>
                    );
                  })}
                </div>
              </div>
              <hr className="my-2 border-border-subtle" />
            </>
          )}

          {isUserSurface && activeUser && (
            <>
              <div>
                <div className="mb-1.5 text-xs font-medium text-text-muted">
                  Profile
                </div>
                <div className="flex flex-col gap-1">
                  {userNavTabs.map((item) => {
                    const href = getUserTabHref(item.id);
                    if (!href) return null;
                    const isActive = activeUserTab === item.id;
                    return (
                      <a
                        key={item.id}
                        href={href}
                        onClick={(e) => handleLinkClick(e, href)}
                        aria-current={isActive ? "page" : undefined}
                        className={drawerNavLinkClass(isActive)}
                      >
                        {item.label}
                      </a>
                    );
                  })}
                </div>
              </div>
              <hr className="my-2 border-border-subtle" />
            </>
          )}

          <div className="flex flex-col gap-1">
            {activeOrg && (() => {
              const orgHref = `/${encodePathSegments(activeOrg)}`;
              const isActive = effectiveRoute.kind === "org";
              return (
                <a
                  href={orgHref}
                  onClick={(e) => handleLinkClick(e, orgHref)}
                  aria-current={isActive ? "page" : undefined}
                  className={drawerNavLinkClass(isActive)}
                >
                  Org: {activeOrg}
                </a>
              );
            })()}
            <a
              href="/"
              onClick={(e) => handleLinkClick(e, "/")}
              aria-current={effectiveRoute.kind === "home" ? "page" : undefined}
              className={drawerNavLinkClass(effectiveRoute.kind === "home")}
            >
              Home
            </a>
            <a
              href="/search"
              onClick={(e) => handleLinkClick(e, "/search")}
              aria-current={effectiveRoute.kind === "search" ? "page" : undefined}
              className={drawerNavLinkClass(effectiveRoute.kind === "search")}
            >
              Search
            </a>
            <a
              href="/settings"
              onClick={(e) => handleLinkClick(e, "/settings")}
              aria-current={effectiveRoute.kind === "settings" ? "page" : undefined}
              className={drawerNavLinkClass(effectiveRoute.kind === "settings")}
            >
              Settings
            </a>
            {session.authenticated && session.username && (() => {
              const profileHref = `/${encodeURIComponent(session.username)}`;
              const newRepoHref =
                effectiveRoute.kind === "new-repo"
                  ? "/new"
                  : `/new?returnTo=${encodeURIComponent(locationPath)}`;
              return (
                <>
                  <a
                    href={profileHref}
                    onClick={(e) => handleLinkClick(e, profileHref)}
                    aria-current={effectiveRoute.kind === "user" ? "page" : undefined}
                    className={drawerNavLinkClass(effectiveRoute.kind === "user")}
                  >
                    Profile: {session.username}
                  </a>
                  <a
                    href={newRepoHref}
                    onClick={(e) => handleLinkClick(e, newRepoHref)}
                    aria-current={effectiveRoute.kind === "new-repo" ? "page" : undefined}
                    className={drawerNavLinkClass(effectiveRoute.kind === "new-repo")}
                  >
                    + New Repository
                  </a>
                  <a
                    href="/orgs/new"
                    onClick={(e) => handleLinkClick(e, "/orgs/new")}
                    aria-current={effectiveRoute.kind === "new-org" ? "page" : undefined}
                    className={drawerNavLinkClass(effectiveRoute.kind === "new-org")}
                  >
                    + New Organization
                  </a>
                </>
              );
            })()}
          </div>
        </div>
      </ResponsiveDrawer>

      <main className="w-full px-3 py-5 md:px-4 lg:px-5 2xl:px-6">
        <Suspense
          fallback={
            <div className="w-full text-sm text-text-muted">
              Loading module…
            </div>
          }
        >
          {effectiveRoute.kind === "resolve" ? (
            <div className="w-full text-sm text-text-muted">
              Resolving {effectiveRoute.path}…
            </div>
          ) : effectiveRoute.kind === "home" ? (
            <DashboardPage onNavigate={navigate} />
          ) : effectiveRoute.kind === "search" ? (
            <SearchPage
              initialQuery={effectiveRoute.query ?? ""}
              initialType={effectiveRoute.searchType ?? "code"}
              onNavigate={navigate}
            />
          ) : effectiveRoute.kind === "repo-search-redirect" ? (
            <div className="w-full text-sm text-text-muted">
              Redirecting to search…
            </div>
          ) : effectiveRoute.kind === "settings" ? (
            <UserSettingsPage onNavigate={navigate} />
          ) : effectiveRoute.kind === "new-repo" ? (
            <CreateRepoPage
              defaultOwner={effectiveRoute.defaultOwner}
              returnTo={effectiveRoute.returnTo}
              onNavigate={navigate}
            />
          ) : effectiveRoute.kind === "new-org" ? (
            <CreateOrgPage onNavigate={navigate} />
          ) : effectiveRoute.kind === "accept-invitation" ? (
            <AcceptInvitationPage token={effectiveRoute.token} onNavigate={navigate} />
          ) : effectiveRoute.kind === "user" ? (
            <UserProfilePage
              username={effectiveRoute.username}
              initialTab={effectiveRoute.initialTab}
              client={client}
              onNavigate={navigate}
            />
          ) : effectiveRoute.kind === "org" && effectiveRoute.initialTab === "settings" ? (
            <OrgSettingsPage
              org={effectiveRoute.org}
              onNavigate={navigate}
            />
          ) : effectiveRoute.kind === "org" ? (
            <OrgProfilePage
              org={effectiveRoute.org}
              initialTab={effectiveRoute.initialTab}
              client={client}
              onNavigate={navigate}
              onOpenSettings={() =>
                navigate(
                  effectiveRoute.org.includes("/")
                    ? `/${encodePathSegments(effectiveRoute.org)}/-/org/settings`
                    : `/${encodePathSegments(effectiveRoute.org)}/-/settings`,
                )
              }
            />
          ) : effectiveRoute.kind === "code" ? (
            <RepoOverviewPage
              org={effectiveRoute.org}
              repo={effectiveRoute.repo}
              initialRef={effectiveRoute.ref}
              initialMode={effectiveRoute.mode}
              initialPath={effectiveRoute.path}
              onNavigate={navigate}
              onSearchRepo={(query) => {
                setRepoMenuOpen(false);
                setCreateMenuOpen(false);
                setUserMenuOpen(false);
                setSearchModalInitialQuery(query);
                setSearchModalOpen(true);
              }}
            />
          ) : effectiveRoute.kind === "commits" ? (
            <CommitLogPage
              org={effectiveRoute.org}
              repo={effectiveRoute.repo}
              initialRef={effectiveRoute.ref}
              initialPath={effectiveRoute.path}
              onNavigate={navigate}
            />
          ) : effectiveRoute.kind === "branches" ? (
            <BranchesPage
              org={effectiveRoute.org}
              repo={effectiveRoute.repo}
              onNavigate={navigate}
            />
          ) : effectiveRoute.kind === "tags" ? (
            <TagsPage
              org={effectiveRoute.org}
              repo={effectiveRoute.repo}
              onNavigate={navigate}
            />
          ) : effectiveRoute.tab === "pulls" ? (
            <PullsPage
              repoId={`${effectiveRoute.org}/${effectiveRoute.repo}`}
              initialPrId={effectiveRoute.prId ?? null}
              activePrTab={effectiveRoute.prId ? (effectiveRoute.prTab ?? "overview") : undefined}
              activePrCommitSha={effectiveRoute.prCommitSha ?? null}
              onSelectPr={(prId) =>
                navigate(
                  buildPullsPath(effectiveRoute.org, effectiveRoute.repo, prId ?? undefined),
                )
              }
              onSelectPrTab={(tab) => {
                if (!effectiveRoute.prId) return;
                navigate(
                  buildPullsPath(effectiveRoute.org, effectiveRoute.repo, effectiveRoute.prId, tab),
                );
              }}
              buildPrTabUrl={(prId, tab) =>
                buildPullsPath(effectiveRoute.org, effectiveRoute.repo, prId, tab)
              }
              onSelectPrCommitSha={(sha) => {
                if (!effectiveRoute.prId) return;
                navigate(
                  sha
                    ? buildPullsPath(
                        effectiveRoute.org,
                        effectiveRoute.repo,
                        effectiveRoute.prId,
                        "files",
                        sha,
                      )
                    : buildPullsPath(
                        effectiveRoute.org,
                        effectiveRoute.repo,
                        effectiveRoute.prId,
                        "files",
                      ),
                );
              }}
              buildPrCommitUrl={(prId, sha) =>
                buildPullsPath(effectiveRoute.org, effectiveRoute.repo, prId, "files", sha)
              }
            />
          ) : effectiveRoute.tab === "actions" ? (
            <ActionsPage
              repoId={`${effectiveRoute.org}/${effectiveRoute.repo}`}
              selectedRunId={effectiveRoute.runId ?? null}
              onSelectRun={(runId) =>
                navigate(
                  buildActionsPath(effectiveRoute.org, effectiveRoute.repo, runId ?? undefined),
                )
              }
              buildRunUrl={(runId) =>
                buildActionsPath(effectiveRoute.org, effectiveRoute.repo, runId)
              }
              backLabel={
                effectiveRoute.returnPrNumber
                  ? `← Pull Request #${effectiveRoute.returnPrNumber}`
                  : undefined
              }
              emptyBackLabel={
                effectiveRoute.returnPrNumber
                  ? `← Back to Pull Request #${effectiveRoute.returnPrNumber}`
                  : undefined
              }
              onBackFromRun={
                effectiveRoute.returnPrNumber
                  ? () =>
                      navigate(
                        buildPullsPath(
                          effectiveRoute.org,
                          effectiveRoute.repo,
                          effectiveRoute.returnPrNumber,
                          "checks",
                        ),
                      )
                  : undefined
              }
            />
          ) : (
            <RepoSettingsPage
              org={effectiveRoute.org}
              repo={effectiveRoute.repo}
              repoId={`${effectiveRoute.org}/${effectiveRoute.repo}`}
              onNavigate={navigate}
            />
          )}
        </Suspense>
      </main>

      <GlobalSearchModal
        open={searchModalOpen}
        onClose={() => {
          setSearchModalOpen(false);
          setSearchModalInitialQuery(null);
        }}
        activeOrg={activeOrg}
        activeRepo={activeRepo}
        initialQuery={
          searchModalInitialQuery ??
          (effectiveRoute.kind === "search" ? (effectiveRoute.query ?? "") : "")
        }
        onSubmitSearch={(query, type) => {
          const params = new URLSearchParams();
          params.set("q", query);
          params.set("type", type ?? "code");
          navigate(`/search?${params.toString()}`);
        }}
      />
    </div>
  );
}

export interface AppProps {
  client?: StravinApiClient;
  initialSession?: SessionUser;
}

export function App({ client, initialSession }: AppProps = {}) {
  const handleAuthSuccess = useCallback((returnTo?: string) => {
    const target =
      returnTo && returnTo.startsWith("/") && !returnTo.startsWith("//")
        ? returnTo
        : "/";
    const current = window.location.pathname + window.location.search;
    if (target !== current) {
      window.history.pushState(null, "", target);
      window.dispatchEvent(new PopStateEvent("popstate"));
    }
  }, []);

  return (
    <ThemeProvider>
      <AuthProvider
        client={client}
        initialSession={initialSession}
        onAuthSuccess={handleAuthSuccess}
      >
        <ShellLayout />
      </AuthProvider>
    </ThemeProvider>
  );
}
