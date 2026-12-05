import type { ReactNode } from "react";

export interface FilterSidebarItem {
  id: string;
  label: string;
  icon?: ReactNode;
  count?: number;
}

export interface FilterSidebarGroup {
  label?: string;
  items: FilterSidebarItem[];
  emptyText?: string;
}

export interface FilterSidebarProps {
  ariaLabel: string;
  groups: FilterSidebarGroup[];
  activeId: string;
  onSelect: (id: string) => void;
  footer?: ReactNode;
  className?: string;
  "data-testid"?: string;
}

export interface TwoColumnFilterLayoutProps {
  sidebar: ReactNode;
  children: ReactNode;
  ariaLabel?: string;
  className?: string;
  "data-testid"?: string;
}

export function FilterSidebar({
  ariaLabel,
  groups,
  activeId,
  onSelect,
  footer,
  className = "",
  "data-testid": testId,
}: FilterSidebarProps) {
  const asideClass = `space-y-4${className ? ` ${className}` : ""}`;

  return (
    <aside aria-label={ariaLabel} data-testid={testId} className={asideClass}>
      {groups.map((group, index) => (
        <div key={group.label ?? index} className="space-y-1.5">
          {group.label && (
            <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
              {group.label}
            </p>
          )}
          {group.items.length === 0 && group.emptyText ? (
            <p className="px-3 text-xs text-text-muted">{group.emptyText}</p>
          ) : (
            <nav className="flex flex-wrap gap-1.5 lg:flex-col lg:gap-0.5">
              {group.items.map((item) => {
                const active = activeId === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    aria-current={active ? "page" : undefined}
                    onClick={() => onSelect(item.id)}
                    className={`flex cursor-pointer items-center justify-between gap-2 rounded-md border px-3 py-1.5 text-left text-sm transition-colors lg:w-full ${
                      active
                        ? "border-accent-fg/40 bg-accent-fg-subtle font-medium text-text-primary"
                        : "border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                    }`}
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      {item.icon}
                      <span className="truncate">{item.label}</span>
                    </span>
                    {item.count !== undefined && (
                      <span className="shrink-0 font-mono text-xs text-text-muted">
                        {item.count}
                      </span>
                    )}
                  </button>
                );
              })}
            </nav>
          )}
        </div>
      ))}
      {footer}
    </aside>
  );
}

export function TwoColumnFilterLayout({
  sidebar,
  children,
  ariaLabel,
  className = "",
  "data-testid": testId,
}: TwoColumnFilterLayoutProps) {
  const layoutClass = `grid w-full gap-6 lg:grid-cols-[220px_minmax(0,1fr)]${className ? ` ${className}` : ""}`;

  if (ariaLabel) {
    return (
      <section aria-label={ariaLabel} data-testid={testId} className={layoutClass}>
        {sidebar}
        {children}
      </section>
    );
  }

  return (
    <div data-testid={testId} className={layoutClass}>
      {sidebar}
      {children}
    </div>
  );
}
