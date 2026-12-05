import type { ReactNode } from "react";

export interface SectionHeaderProps {
  title: ReactNode;
  as?: "h1" | "h2";
  /** Optional leading element rendered before the heading (e.g. a back button). */
  leading?: ReactNode;
  /** Optional trailing element rendered beside the heading (e.g. a count badge). */
  badge?: ReactNode;
  /** Right-aligned action controls (e.g. CTA buttons, Clear filters, or inline search). */
  actions?: ReactNode;
  /** Adds a bottom border and pb-3 spacing for standalone subpage headers. */
  bordered?: boolean;
  className?: string;
  headingClassName?: string;
  testId?: string;
  headingTestId?: string;
}

/**
 * Canonical section heading + action row used above list views.
 * Enforces min-h-8 so toggling conditional actions does not cause vertical jump,
 * and canonical display typography (font-display text-lg font-semibold).
 */
export function SectionHeader({
  title,
  as = "h2",
  leading,
  badge,
  actions,
  bordered = false,
  className,
  headingClassName,
  testId,
  headingTestId,
}: SectionHeaderProps) {
  const HeadingTag = as;
  const heading = (
    <HeadingTag
      data-testid={headingTestId}
      className={[
        "font-display text-lg font-semibold text-text-primary",
        headingClassName,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      {title}
    </HeadingTag>
  );

  return (
    <div
      data-testid={testId}
      className={[
        "flex min-h-8 min-w-0 flex-wrap items-center justify-between gap-3 break-words",
        bordered ? "border-b border-border-subtle pb-3" : "",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      {leading != null || badge != null ? (
        <div className="flex min-w-0 flex-wrap items-center gap-2.5">
          {leading}
          {heading}
          {badge}
        </div>
      ) : (
        heading
      )}
      {actions}
    </div>
  );
}

export interface SearchFilterBarProps {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
  ariaLabel: string;
  rightSlot?: ReactNode;
  className?: string;
  inputClassName?: string;
  testId?: string;
}

/**
 * Canonical h-8 search input row for list views, with an optional right slot
 * for adjacent filter or action controls.
 */
export function SearchFilterBar({
  value,
  onChange,
  placeholder,
  ariaLabel,
  rightSlot,
  className,
  inputClassName,
  testId,
}: SearchFilterBarProps) {
  const input = (
    <input
      type="search"
      aria-label={ariaLabel}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      placeholder={placeholder}
      className={[
        "box-border h-8 rounded-md border border-border-subtle bg-canvas px-3 py-0 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link",
        rightSlot != null ? "min-w-[12rem] max-w-full flex-1" : "w-full min-w-0",
        inputClassName,
      ]
        .filter(Boolean)
        .join(" ")}
    />
  );

  return (
    <div
      data-testid={testId}
      className={
        rightSlot != null
          ? ["flex min-w-0 flex-wrap items-center gap-2", className].filter(Boolean).join(" ")
          : ["min-w-0", className].filter(Boolean).join(" ")
      }
    >
      {input}
      {rightSlot}
    </div>
  );
}

export interface ListCardProps {
  ariaLabel: string;
  /** Left side of the tinted card header (e.g. segmented state tabs or item count). */
  headerLeft?: ReactNode;
  /** Right side of the tinted card header (e.g. SelectMenu filters and sort controls). */
  headerRight?: ReactNode;
  children: ReactNode;
  className?: string;
  headerClassName?: string;
  testId?: string;
  headerTestId?: string;
}

/**
 * Canonical bordered list container with an optional tinted rounded-t-lg header
 * bar for state tabs, counts, filters, and sort controls.
 */
export function ListCard({
  ariaLabel,
  headerLeft,
  headerRight,
  children,
  className,
  headerClassName,
  testId,
  headerTestId,
}: ListCardProps) {
  const hasHeader = headerLeft != null || headerRight != null;

  return (
    <section
      aria-label={ariaLabel}
      data-testid={testId}
      className={[
        "min-w-0 rounded-lg border border-border-subtle bg-surface",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      {hasHeader && (
        <div
          data-testid={headerTestId}
          className={[
            "flex min-h-8 min-w-0 flex-wrap items-center justify-between gap-2 rounded-t-lg border-b border-border-subtle bg-surface-elevated/40 px-4 py-2.5",
            headerClassName,
          ]
            .filter(Boolean)
            .join(" ")}
        >
          {headerLeft != null && (
            <div className="flex min-w-0 flex-wrap items-center gap-2">{headerLeft}</div>
          )}
          {headerRight != null && (
            <div className="flex min-w-0 flex-wrap items-center gap-2">{headerRight}</div>
          )}
        </div>
      )}
      {children}
    </section>
  );
}
