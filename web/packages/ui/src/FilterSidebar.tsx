import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { Button } from "./components";

interface FilterOverlayContextValue {
  closeOverlay?: () => void;
  reportActiveLabel?: (label: string | undefined) => void;
}

const FilterOverlayContext = createContext<FilterOverlayContextValue | null>(null);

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
  /** Label shown on the compact mobile/tablet trigger button (defaults to "Filters" or active filter label). */
  triggerLabel?: string;
  /** Title shown in the mobile/tablet overlay header (defaults to "Filters"). */
  sidebarTitle?: string;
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
  const overlayCtx = useContext(FilterOverlayContext);
  const asideClass = `min-w-0 space-y-4${className ? ` ${className}` : ""}`;

  const activeItemLabel = useMemo(() => {
    for (const group of groups) {
      const found = group.items.find((item) => item.id === activeId);
      if (found) return found.label;
    }
    return undefined;
  }, [groups, activeId]);

  useEffect(() => {
    overlayCtx?.reportActiveLabel?.(activeItemLabel);
  }, [overlayCtx, activeItemLabel]);

  const handleSelect = (id: string) => {
    onSelect(id);
    overlayCtx?.closeOverlay?.();
  };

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
            <nav className="flex flex-col gap-0.5">
              {group.items.map((item) => {
                const active = activeId === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    aria-current={active ? "page" : undefined}
                    onClick={() => handleSelect(item.id)}
                    className={`flex w-full cursor-pointer items-center justify-between gap-2 rounded-md border px-3 py-1.5 text-left text-sm transition-colors ${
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
  triggerLabel,
  sidebarTitle = "Filters",
  className = "",
  "data-testid": testId,
}: TwoColumnFilterLayoutProps) {
  const [overlayOpen, setOverlayOpen] = useState(false);
  const [activeLabel, setActiveLabel] = useState<string | undefined>(undefined);

  useEffect(() => {
    if (!overlayOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setOverlayOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [overlayOpen]);

  const desktopCtx = useMemo<FilterOverlayContextValue>(
    () => ({ reportActiveLabel: setActiveLabel }),
    [],
  );

  const overlayCtx = useMemo<FilterOverlayContextValue>(
    () => ({
      closeOverlay: () => setOverlayOpen(false),
      reportActiveLabel: setActiveLabel,
    }),
    [],
  );

  const resolvedTriggerText =
    triggerLabel ?? (activeLabel ? `${sidebarTitle}: ${activeLabel}` : sidebarTitle);

  const rootClass = `@container relative w-full min-w-0${className ? ` ${className}` : ""}`;

  const content = (
    <>
      <div className="mb-4 @4xl:hidden">
        <button
          type="button"
          onClick={() => setOverlayOpen(true)}
          aria-expanded={overlayOpen}
          aria-haspopup="dialog"
          className="flex min-h-9 w-full cursor-pointer items-center justify-between gap-2 rounded-md border border-border-subtle bg-surface px-3 py-1.5 text-left text-sm font-medium text-text-primary transition-colors hover:bg-surface-elevated"
        >
          <span className="flex min-w-0 items-center gap-2">
            <svg
              aria-hidden="true"
              viewBox="0 0 16 16"
              fill="currentColor"
              className="h-3.5 w-3.5 shrink-0 text-text-muted"
            >
              <path d="M.75 3h14.5a.75.75 0 0 1 0 1.5H.75a.75.75 0 0 1 0-1.5ZM3 7.75A.75.75 0 0 1 3.75 7h8.5a.75.75 0 0 1 0 1.5h-8.5A.75.75 0 0 1 3 7.75Zm3 4a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 0 1.5h-2.5a.75.75 0 0 1-.75-.75Z" />
            </svg>
            <span className="truncate">{resolvedTriggerText}</span>
          </span>
          <span aria-hidden="true" className="shrink-0 text-xs text-text-muted">
            ▾
          </span>
        </button>
      </div>

      {overlayOpen && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={sidebarTitle}
          className="fixed inset-0 z-50 flex flex-col bg-surface text-text-primary @4xl:hidden"
        >
          <div className="flex items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
            <Button size="sm" variant="ghost" onClick={() => setOverlayOpen(false)}>
              ← Back
            </Button>
            <span className="min-w-0 truncate font-display text-sm font-semibold text-text-primary">
              {sidebarTitle}
            </span>
            <span className="w-14 shrink-0" aria-hidden="true" />
          </div>
          <div className="flex-1 overflow-y-auto p-4">
            <FilterOverlayContext.Provider value={overlayCtx}>
              {sidebar}
            </FilterOverlayContext.Provider>
          </div>
        </div>
      )}

      <div className="grid w-full min-w-0 gap-6 @4xl:grid-cols-[220px_minmax(0,1fr)]">
        <div className="hidden min-w-0 @4xl:block">
          <FilterOverlayContext.Provider value={desktopCtx}>
            {sidebar}
          </FilterOverlayContext.Provider>
        </div>
        <div className="min-w-0">{children}</div>
      </div>
    </>
  );

  if (ariaLabel) {
    return (
      <section aria-label={ariaLabel} data-testid={testId} className={rootClass}>
        {content}
      </section>
    );
  }

  return (
    <div data-testid={testId} className={rootClass}>
      {content}
    </div>
  );
}
