import { useState, type ReactNode } from "react";
import { AlertBanner } from "./AlertBanner";
import { Button, ResponsiveDrawer } from "./components";

export interface SettingsNavSection {
  id: string;
  label: string;
  description?: string;
  icon?: ReactNode;
  group?: string;
}

export interface SettingsShellLayoutProps {
  drawerTitle: string;
  navLabel?: string;
  sections: SettingsNavSection[];
  activeSection: string;
  onSelectSection: (id: string) => void;
  headerBadges?: ReactNode;
  mobileBadge?: ReactNode;
  error?: string | null;
  statusMessage?: string | null;
  children: ReactNode;
}

interface SectionGroup {
  key: string;
  label?: string;
  items: SettingsNavSection[];
}

function groupSections(sections: SettingsNavSection[]): SectionGroup[] {
  const groups: SectionGroup[] = [];
  for (const item of sections) {
    const label = item.group?.trim() || undefined;
    const key = label ?? "";
    const last = groups[groups.length - 1];
    if (last && last.key === key) {
      last.items.push(item);
    } else {
      groups.push({ key, label, items: [item] });
    }
  }
  return groups;
}

export function SettingsShellLayout({
  drawerTitle,
  navLabel,
  sections,
  activeSection,
  onSelectSection,
  headerBadges,
  mobileBadge,
  error,
  statusMessage,
  children,
}: SettingsShellLayoutProps) {
  const [drawerOpen, setDrawerOpen] = useState(false);

  const activeMeta =
    sections.find((item) => item.id === activeSection) ?? sections[0];
  const groups = groupSections(sections);
  const resolvedNavLabel = navLabel ?? `${drawerTitle} navigation`;

  const handleSelect = (id: string) => {
    onSelectSection(id);
    setDrawerOpen(false);
  };

  const sidebarNav = (
    <nav aria-label={resolvedNavLabel} className="space-y-1">
      {groups.map((group, groupIndex) => (
        <div
          key={group.label ?? `group-${groupIndex}`}
          className={
            groupIndex > 0 ? "mt-3 border-t border-border-subtle pt-3" : ""
          }
        >
          {group.label && (
            <p className="px-3 pb-1.5 text-xs font-semibold text-text-muted">
              {group.label}
            </p>
          )}
          <ul className="space-y-0.5">
            {group.items.map((item) => {
              const active = activeSection === item.id;
              return (
                <li key={item.id}>
                  <button
                    type="button"
                    onClick={() => handleSelect(item.id)}
                    aria-current={active ? "page" : undefined}
                    className={`flex w-full cursor-pointer items-center gap-2.5 rounded-md px-3 py-1.5 text-left text-sm transition-colors ${
                      active
                        ? "border border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                        : "border border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    {item.icon && (
                      <span
                        className={
                          active ? "text-text-primary" : "text-text-muted"
                        }
                      >
                        {item.icon}
                      </span>
                    )}
                    <span className="truncate">{item.label}</span>
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      ))}
    </nav>
  );

  return (
    <div className="w-full space-y-4">
      <div className="flex items-center justify-between lg:hidden">
        <Button size="sm" variant="ghost" onClick={() => setDrawerOpen(true)}>
          Section: {activeMeta?.label} ▾
        </Button>
        {mobileBadge}
      </div>

      <ResponsiveDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        title={drawerTitle}
      >
        {sidebarNav}
      </ResponsiveDrawer>

      <div className="grid w-full gap-6 lg:grid-cols-[220px_minmax(0,1fr)] 2xl:grid-cols-[240px_minmax(0,1fr)]">
        <aside className="hidden lg:block">
          <div className="sticky top-4">{sidebarNav}</div>
        </aside>

        <div className="min-w-0 space-y-6">
          <div className="border-b border-border-subtle pb-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h1 className="font-display text-xl font-semibold text-text-primary">
                {activeMeta?.label}
              </h1>
              {headerBadges && (
                <div className="flex items-center gap-2">{headerBadges}</div>
              )}
            </div>
            {activeMeta?.description && (
              <p className="mt-1 text-xs text-text-muted">
                {activeMeta.description}
              </p>
            )}
          </div>

          {error && <AlertBanner variant="error">{error}</AlertBanner>}
          {statusMessage && (
            <AlertBanner variant="success">{statusMessage}</AlertBanner>
          )}

          {children}
        </div>
      </div>
    </div>
  );
}
