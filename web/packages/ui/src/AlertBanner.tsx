import type { ReactNode } from "react";

export type AlertBannerVariant = "error" | "success" | "info" | "warning";

export interface AlertBannerProps {
  variant: AlertBannerVariant;
  children: ReactNode;
  onDismiss?: () => void;
  className?: string;
  "data-testid"?: string;
}

const VARIANT_CONFIG: Record<
  AlertBannerVariant,
  { role: "alert" | "status"; classes: string }
> = {
  error: {
    role: "alert",
    classes: "border-danger-fg/40 bg-danger-subtle text-danger-fg",
  },
  warning: {
    role: "alert",
    classes: "border-accent-index/40 bg-accent-index/10 text-accent-index",
  },
  success: {
    role: "status",
    classes: "border-strata-teal/40 bg-strata-teal/15 text-link",
  },
  info: {
    role: "status",
    classes: "border-accent-review/40 bg-accent-review/15 text-accent-review",
  },
};

export function AlertBanner({
  variant,
  children,
  onDismiss,
  className = "",
  "data-testid": testId,
}: AlertBannerProps) {
  const { role, classes } = VARIANT_CONFIG[variant];
  const layoutClass = onDismiss ? "flex items-start justify-between gap-2 " : "";
  const extraClass = className ? ` ${className}` : "";

  return (
    <div
      role={role}
      data-testid={testId}
      className={`${layoutClass}rounded-md border px-3 py-2 text-xs ${classes}${extraClass}`}
    >
      {onDismiss ? (
        <>
          <div className="min-w-0 flex-1">{children}</div>
          <button
            type="button"
            onClick={onDismiss}
            aria-label="Dismiss"
            className="shrink-0 rounded px-1 text-current opacity-75 transition-opacity hover:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-current"
          >
            ×
          </button>
        </>
      ) : (
        children
      )}
    </div>
  );
}
