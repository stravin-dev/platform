import { useEffect, useState, type ReactNode } from "react";
import { AlertBanner } from "./AlertBanner";
import { Button } from "./components";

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

  useEffect(() => {
    if (!drawerOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setDrawerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [drawerOpen]);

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
    <div className="@container relative w-full min-w-0 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 @4xl:hidden">
        <button
          type="button"
          onClick={() => setDrawerOpen(true)}
          aria-expanded={drawerOpen}
          aria-haspopup="dialog"
          className="flex min-h-9 min-w-0 flex-1 cursor-pointer items-center justify-between gap-2 rounded-md border border-border-subtle bg-surface px-3 py-1.5 text-left text-sm font-medium text-text-primary transition-colors hover:bg-surface-elevated"
        >
          <span className="truncate">Section: {activeMeta?.label}</span>
          <span aria-hidden="true" className="shrink-0 text-xs text-text-muted">
            ▾
          </span>
        </button>
        {mobileBadge && <div className="shrink-0">{mobileBadge}</div>}
      </div>

      {drawerOpen && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={drawerTitle}
          className="fixed inset-0 z-50 flex flex-col bg-surface text-text-primary @4xl:hidden"
        >
          <div className="flex items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
            <Button size="sm" variant="ghost" onClick={() => setDrawerOpen(false)}>
              ← Back
            </Button>
            <span className="min-w-0 truncate font-display text-sm font-semibold text-text-primary">
              {drawerTitle}
            </span>
            <span className="w-14 shrink-0" aria-hidden="true" />
          </div>
          <div className="flex-1 overflow-y-auto p-4">{sidebarNav}</div>
        </div>
      )}

      <div className="grid w-full min-w-0 gap-6 @4xl:grid-cols-[220px_minmax(0,1fr)] @6xl:grid-cols-[240px_minmax(0,1fr)]">
        <aside className="hidden min-w-0 @4xl:block">
          <div className="sticky top-4">{sidebarNav}</div>
        </aside>

        <div className="min-w-0 space-y-6">
          <div className="border-b border-border-subtle pb-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h1 className="min-w-0 break-words font-display text-xl font-semibold text-text-primary">
                {activeMeta?.label}
              </h1>
              {headerBadges && (
                <div className="flex flex-wrap items-center gap-2">{headerBadges}</div>
              )}
            </div>
            {activeMeta?.description && (
              <p className="mt-1 break-words text-xs text-text-muted">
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
