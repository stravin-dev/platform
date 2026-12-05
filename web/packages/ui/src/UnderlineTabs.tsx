import type { MouseEvent as ReactMouseEvent, ReactNode } from "react";

export interface UnderlineTabItem<T extends string = string> {
  id: T;
  label: ReactNode;
  href?: string;
  accentClass?: string;
}

export interface UnderlineTabsProps<T extends string = string> {
  items: readonly UnderlineTabItem<T>[];
  activeId: T | null;
  onSelect: (id: T, event: ReactMouseEvent<HTMLElement>) => void;
  /** Default active border color class when an item does not set `accentClass`. */
  accentClass?: string;
  /** Render items as anchor links when `item.href` is present. */
  asLinks?: boolean;
  /** Render as a `<nav>` landmark (`aria-current="page"`) or `<div role="tablist">` (`role="tab"` + `aria-selected`). */
  variant?: "tablist" | "nav";
  /** Equal-width tabs filling the container (e.g., Branches / Tags). */
  fullWidth?: boolean;
  ariaLabel?: string;
  className?: string;
}

function isModifiedClick(event: ReactMouseEvent<HTMLAnchorElement>): boolean {
  return (
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey ||
    event.button !== 0
  );
}

/**
 * Shared underline tab bar used across shell navigation, pull request sections,
 * and repository ref switchers.
 */
export function UnderlineTabs<T extends string = string>({
  items,
  activeId,
  onSelect,
  accentClass = "border-strata-teal",
  asLinks = false,
  variant = "tablist",
  fullWidth = false,
  ariaLabel,
  className = "",
}: UnderlineTabsProps<T>) {
  const isNav = variant === "nav";
  const containerClass = isNav
    ? `flex w-full max-w-full min-w-0 items-center gap-1 overflow-x-auto ${className}`.trim()
    : fullWidth
      ? `flex max-w-full min-w-0 border-b border-border-subtle text-xs ${className}`.trim()
      : `flex max-w-full min-w-0 items-center gap-1 overflow-x-auto border-b border-border-subtle text-sm ${className}`.trim();

  const renderTab = (item: UnderlineTabItem<T>) => {
    const isActive = item.id === activeId;
    const activeBorder = item.accentClass ?? accentClass;
    const hoverText = isNav ? "hover:text-accent-fg" : "hover:text-text-primary";
    const sizeClass = fullWidth ? "flex-1 py-1.5" : "shrink-0 px-3 py-2";
    const tabClass = `${sizeClass} cursor-pointer border-b-2 text-xs font-medium transition-colors ${
      isActive
        ? `${activeBorder} text-text-primary`
        : `border-transparent text-text-muted ${hoverText}`
    }`;

    if (asLinks && item.href !== undefined) {
      return (
        <a
          key={item.id}
          href={item.href}
          role={isNav ? undefined : "tab"}
          aria-current={isNav && isActive ? "page" : undefined}
          aria-selected={isNav ? undefined : isActive}
          onClick={(event) => {
            if (isModifiedClick(event)) return;
            event.preventDefault();
            onSelect(item.id, event);
          }}
          className={tabClass}
        >
          {item.label}
        </a>
      );
    }

    return (
      <button
        key={item.id}
        type="button"
        role={isNav ? undefined : "tab"}
        aria-current={isNav && isActive ? "page" : undefined}
        aria-selected={isNav ? undefined : isActive}
        onClick={(event) => onSelect(item.id, event)}
        className={tabClass}
      >
        {item.label}
      </button>
    );
  };

  if (isNav) {
    return (
      <nav aria-label={ariaLabel} className={containerClass}>
        {items.map(renderTab)}
      </nav>
    );
  }

  return (
    <div role="tablist" aria-label={ariaLabel} className={containerClass}>
      {items.map(renderTab)}
    </div>
  );
}
