import { useEffect, useRef, type FocusEvent as ReactFocusEvent } from "react";
import {
  Badge,
  useTheme,
  type SessionUser,
  type ThemePreference,
} from "@stravin/ui";

export interface UserAccountMenuProps {
  session: SessionUser;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onNavigate: (path: string) => void;
  onSignOut: () => void;
}

const THEME_OPTIONS: ReadonlyArray<{ value: ThemePreference; label: string }> = [
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
  { value: "system", label: "System" },
];

const MENU_ITEM_CLASS =
  "flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated";

function MenuIcon({ children }: { children: React.ReactNode }) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className="h-4 w-4 shrink-0 text-text-muted"
    >
      {children}
    </svg>
  );
}

export function UserAccountMenu({
  session,
  open,
  onOpenChange,
  onNavigate,
  onSignOut,
}: UserAccountMenuProps) {
  const { preference, setPreference } = useTheme();
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        onOpenChange(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        onOpenChange(false);
      }
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open, onOpenChange]);

  const handleBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    if (
      open &&
      !event.currentTarget.contains(event.relatedTarget as Node | null)
    ) {
      onOpenChange(false);
    }
  };

  const username = session.username ?? "";
  const initials = (username || "ST").slice(0, 2).toUpperCase();
  const profilePath = username ? `/u/${encodeURIComponent(username)}` : "/";
  const reposPath = username
    ? `/u/${encodeURIComponent(username)}?tab=repositories`
    : "/";
  const orgsPath = username
    ? `/u/${encodeURIComponent(username)}`
    : "/orgs/new";

  const selectRoute = (path: string) => {
    onOpenChange(false);
    onNavigate(path);
  };

  return (
    <div ref={containerRef} className="relative" onBlur={handleBlur}>
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label="Account menu"
        onClick={() => onOpenChange(!open)}
        className="inline-flex cursor-pointer items-center gap-2 rounded-md border border-transparent px-1.5 py-1 transition-colors hover:border-border-subtle hover:bg-surface-elevated"
      >
        <span
          aria-hidden="true"
          className="inline-flex h-7 w-7 items-center justify-center rounded-full border border-strata-teal/50 bg-strata-teal/20 font-mono text-[11px] font-semibold text-text-primary"
        >
          {initials}
        </span>
        <span className="hidden font-mono text-xs text-text-primary sm:inline">
          {username}
        </span>
        {session.role && (
          <span className="hidden sm:inline-flex">
            <Badge variant="gate">{session.role}</Badge>
          </span>
        )}
        <span aria-hidden="true" className="text-[10px] text-text-muted">
          ▾
        </span>
      </button>

      {open && (
        <div
          role="menu"
          aria-label="Account menu"
          className="absolute right-0 top-full z-40 mt-1.5 w-64 rounded-lg border border-border-subtle bg-surface p-2 shadow-2xl"
        >
          {/* Header block */}
          <div className="flex items-center gap-2.5 px-2 py-1.5">
            <span
              aria-hidden="true"
              className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full border border-strata-teal/50 bg-strata-teal/20 font-mono text-xs font-semibold text-text-primary"
            >
              {initials}
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <span className="truncate font-mono text-xs font-semibold text-text-primary">
                  {username}
                </span>
                {session.role && <Badge variant="gate">{session.role}</Badge>}
              </div>
              <p className="truncate text-[11px] text-text-muted">
                {session.email || "Signed in"}
              </p>
            </div>
          </div>

          <div role="separator" className="my-1.5 border-t border-border-subtle" />

          {/* Navigation items */}
          <div className="space-y-0.5">
            <button
              type="button"
              role="menuitem"
              onClick={() => selectRoute("/")}
              className={MENU_ITEM_CLASS}
            >
              <MenuIcon>
                <rect x="2" y="2" width="5" height="5" rx="1" />
                <rect x="9" y="2" width="5" height="5" rx="1" />
                <rect x="2" y="9" width="5" height="5" rx="1" />
                <rect x="9" y="9" width="5" height="5" rx="1" />
              </MenuIcon>
              <span>Dashboard</span>
            </button>

            <button
              type="button"
              role="menuitem"
              onClick={() => selectRoute(profilePath)}
              className={MENU_ITEM_CLASS}
            >
              <MenuIcon>
                <circle cx="8" cy="5.5" r="2.75" />
                <path d="M2.75 13.75a5.25 5.25 0 0 1 10.5 0" />
              </MenuIcon>
              <span>Profile</span>
            </button>

            <button
              type="button"
              role="menuitem"
              onClick={() => selectRoute(reposPath)}
              className={MENU_ITEM_CLASS}
            >
              <MenuIcon>
                <path d="M3 2.75A1.25 1.25 0 0 1 4.25 1.5h7.5A1.25 1.25 0 0 1 13 2.75v10.5a1.25 1.25 0 0 1-1.25 1.25h-7.5A1.25 1.25 0 0 1 3 13.25V2.75Z" />
                <path d="M5.5 5h5" />
                <path d="M5.5 8h5" />
                <path d="M5.5 11h3" />
              </MenuIcon>
              <span>Repositories</span>
            </button>

            <button
              type="button"
              role="menuitem"
              onClick={() => selectRoute(orgsPath)}
              className={MENU_ITEM_CLASS}
            >
              <MenuIcon>
                <path d="M2.5 13.5V4a1 1 0 0 1 1-1h5a1 1 0 0 1 1 1v9.5" />
                <path d="M9.5 6.5h3a1 1 0 0 1 1 1v6" />
                <path d="M1.5 13.5h13" />
                <path d="M5 6h1.5" />
                <path d="M5 9h1.5" />
              </MenuIcon>
              <span>Organizations</span>
            </button>

            <button
              type="button"
              role="menuitem"
              onClick={() => selectRoute("/search")}
              className={MENU_ITEM_CLASS}
            >
              <MenuIcon>
                <circle cx="7" cy="7" r="4.5" />
                <path d="m10.5 10.5 3 3" />
              </MenuIcon>
              <span>Code Search</span>
            </button>
          </div>

          <div role="separator" className="my-1.5 border-t border-border-subtle" />

          {/* Preferences */}
          <div className="space-y-0.5">
            <button
              type="button"
              role="menuitem"
              onClick={() => selectRoute("/settings")}
              className={MENU_ITEM_CLASS}
            >
              <MenuIcon>
                <circle cx="8" cy="8" r="2.25" />
                <path d="M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M12.4 3.6l-1.05 1.05M4.65 11.35 3.6 12.4" />
              </MenuIcon>
              <span>Settings</span>
            </button>

            <div className="px-2.5 py-1.5">
              <div className="mb-1.5 flex items-center gap-2.5 text-xs text-text-muted">
                <MenuIcon>
                  <circle cx="8" cy="8" r="3" />
                  <path d="M8 1.75v1.25M8 13v1.25M1.75 8H3M13 8h1.25M3.6 3.6l.9.9M11.5 11.5l.9.9M12.4 3.6l-.9.9M4.5 11.5l-.9.9" />
                </MenuIcon>
                <span>Appearance</span>
              </div>
              <div
                role="group"
                aria-label="Appearance"
                className="grid grid-cols-3 gap-1 rounded-md border border-border-subtle bg-canvas p-0.5"
              >
                {THEME_OPTIONS.map((option) => {
                  const active = preference === option.value;
                  return (
                    <button
                      key={option.value}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setPreference(option.value)}
                      className={`cursor-pointer rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                        active
                          ? "bg-surface-elevated text-link"
                          : "text-text-muted hover:text-text-primary"
                      }`}
                    >
                      {option.label}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>

          <div role="separator" className="my-1.5 border-t border-border-subtle" />

          {/* Sign out */}
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              onOpenChange(false);
              onSignOut();
            }}
            className="flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-xs text-text-primary transition-colors hover:bg-surface-elevated hover:text-accent-fg"
          >
            <MenuIcon>
              <path d="M6 2.5H3.75A1.25 1.25 0 0 0 2.5 3.75v8.5a1.25 1.25 0 0 0 1.25 1.25H6" />
              <path d="M10.5 11 13.5 8l-3-3" />
              <path d="M13.5 8H6" />
            </MenuIcon>
            <span>Sign out</span>
          </button>
        </div>
      )}
    </div>
  );
}
