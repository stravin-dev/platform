import {
  useEffect,
  useId,
  useRef,
  type ButtonHTMLAttributes,
  type ReactNode,
} from "react";
import type { SignatureStatus } from "./api";

export function StravinMark({ className = "h-6 w-6" }: { className?: string }) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 100 100"
      role="img"
      aria-label="Stravin"
      className={className}
    >
      <path
        d="M 67 6 H 32 L 8 24 V 45 L 40 69 H 60 L 65 65.25 L 24 34.5 L 38 24 H 67 Z"
        fill="var(--color-mark-top, #64C5B9)"
      />
      <path
        d="M 40 31 H 60 L 92 55 V 76 L 68 94 H 8 V 76 H 62 L 76 65.5 L 35 34.75 Z"
        fill="var(--color-mark-bottom, #2A9D8F)"
      />
      <rect x="74" y="6" width="18" height="18" fill="#E06D53" />
    </svg>
  );
}

export type BadgeVariant =
  | "neutral"
  | "core"
  | "review"
  | "run"
  | "index"
  | "gate"
  | "info"
  | "success"
  | "warning"
  | "danger";

const BADGE_CLASSES: Record<BadgeVariant, string> = {
  neutral: "border-border-subtle bg-surface-elevated/70 text-text-muted",
  core: "border-strata-teal/40 bg-strata-teal/15 text-link",
  review: "border-accent-review/40 bg-accent-review/15 text-accent-review",
  run: "border-accent-run/40 bg-accent-run/15 text-accent-run",
  index: "border-accent-index/40 bg-accent-index/15 text-accent-index",
  gate: "border-accent-gate/40 bg-accent-gate/15 text-accent-gate",
  info: "border-status-info/40 bg-status-info/15 text-status-info",
  success: "border-strata-teal/40 bg-strata-teal/15 text-link",
  warning: "border-accent-index/50 bg-accent-index/15 text-accent-index",
  danger: "border-danger-fg/50 bg-danger-subtle text-danger-fg",
};

export interface BadgeProps {
  children: ReactNode;
  variant?: BadgeVariant;
  className?: string;
  title?: string;
  "data-testid"?: string;
}

export function Badge({
  children,
  variant = "neutral",
  className = "",
  title,
  "data-testid": testId,
}: BadgeProps) {
  return (
    <span
      title={title}
      data-testid={testId}
      className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium leading-tight ${BADGE_CLASSES[variant]} ${className}`}
    >
      {children}
    </span>
  );
}

export interface VerifiedBadgeProps {
  status: SignatureStatus;
  keyFingerprint?: string;
  signerEmail?: string;
  compact?: boolean;
}

const SIGNATURE_META: Record<
  SignatureStatus,
  { label: string; variant: BadgeVariant; detail: string }
> = {
  VERIFIED: {
    label: "Verified",
    variant: "success",
    detail: "Cryptographic GPG/SSH commit signature verified against stravin-auth keys.",
  },
  UNVERIFIED: {
    label: "Unverified",
    variant: "neutral",
    detail: "Commit is not cryptographically signed.",
  },
  INVALID_SIGNATURE: {
    label: "Invalid Sig",
    variant: "danger",
    detail: "Cryptographic signature verification failed.",
  },
  UNKNOWN_KEY: {
    label: "Unknown Key",
    variant: "warning",
    detail: "Signed with a key not registered in stravin-auth.",
  },
  KEY_EXPIRED: {
    label: "Key Expired",
    variant: "warning",
    detail: "Signing key has expired.",
  },
  EMAIL_MISMATCH: {
    label: "Email Mismatch",
    variant: "warning",
    detail: "Committer email does not match the registered signing key.",
  },
};

export function VerifiedBadge({
  status,
  keyFingerprint,
  signerEmail,
  compact = false,
}: VerifiedBadgeProps) {
  const meta = SIGNATURE_META[status] ?? SIGNATURE_META.UNVERIFIED;
  const tooltipParts = [meta.detail];
  if (keyFingerprint) tooltipParts.push(`Key: ${keyFingerprint}`);
  if (signerEmail) tooltipParts.push(`Signer: ${signerEmail}`);

  return (
    <Badge
      variant={meta.variant}
      title={tooltipParts.join(" · ")}
      className="select-none"
    >
      <span aria-hidden="true">
        {status === "VERIFIED" ? "✓" : status === "UNVERIFIED" ? "○" : "!"}
      </span>
      <span>{meta.label}</span>
      {!compact && keyFingerprint && (
        <span className="hidden opacity-75 sm:inline">
          ({keyFingerprint.slice(0, 12)})
        </span>
      )}
    </Badge>
  );
}

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
export type ButtonSize = "sm" | "md";

const BUTTON_VARIANTS: Record<ButtonVariant, string> = {
  primary:
    "border border-transparent bg-btn-primary-bg text-btn-primary-fg font-semibold hover:bg-btn-primary-hover-bg hover:text-btn-primary-hover-fg focus-visible:ring-2 focus-visible:ring-link",
  secondary:
    "border border-transparent bg-strata-teal text-limestone-50 font-medium hover:bg-abyss-teal focus-visible:ring-2 focus-visible:ring-link",
  ghost:
    "border border-border-subtle bg-surface text-text-primary hover:bg-surface-elevated focus-visible:ring-2 focus-visible:ring-link",
  danger:
    "border border-danger-fg/50 bg-danger-subtle text-danger-fg hover:bg-danger-fg/25 focus-visible:ring-2 focus-visible:ring-danger-fg",
};

const BUTTON_SIZES: Record<ButtonSize, string> = {
  sm: "h-8 px-2.5 py-0 text-xs",
  md: "h-9 px-3.5 py-0 text-sm",
};

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
}

export function Button({
  variant = "ghost",
  size = "md",
  className = "",
  type = "button",
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      className={`box-border inline-flex cursor-pointer items-center justify-center gap-1.5 whitespace-nowrap rounded-md transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${BUTTON_VARIANTS[variant]} ${BUTTON_SIZES[size]} ${className}`}
      {...rest}
    />
  );
}

export interface PanelProps {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}

export function Panel({
  title,
  description,
  actions,
  children,
  className = "",
}: PanelProps) {
  return (
    <section
      className={`min-w-0 rounded-lg border border-border-subtle bg-surface ${className}`}
    >
      {(title || actions) && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
          <div className="min-w-0 flex-1">
            {title && (
              <h2 className="break-words font-display text-sm font-semibold text-text-primary">
                {title}
              </h2>
            )}
            {description && (
              <p className="mt-0.5 break-words text-xs text-text-muted">{description}</p>
            )}
          </div>
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
      )}
      <div className="min-w-0 p-4">{children}</div>
    </section>
  );
}

export interface EmptyStateProps {
  title: string;
  description: string;
  action?: ReactNode;
}

export function EmptyState({ title, description, action }: EmptyStateProps) {
  return (
    <div className="flex flex-col items-center justify-center rounded-lg border border-dashed border-border-subtle bg-surface/60 px-6 py-10 text-center">
      <p className="font-display text-sm font-semibold text-text-primary">{title}</p>
      <p className="mt-1 max-w-md text-xs text-text-muted">{description}</p>
      {action && <div className="mt-4">{action}</div>}
    </div>
  );
}

export interface ResponsiveDrawerProps {
  open: boolean;
  onClose: () => void;
  title: string;
  side?: "left" | "right";
  children: ReactNode;
}

/**
 * Top-layer native <dialog> drawer opened via showModal() so Escape, inert page,
 * and focus return are handled natively by the browser.
 */
export function ResponsiveDrawer({
  open,
  onClose,
  title,
  side = "left",
  children,
}: ResponsiveDrawerProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) {
      if (typeof dialog.showModal === "function") {
        dialog.showModal();
      } else {
        dialog.setAttribute("open", "");
      }
    } else if (!open && dialog.open) {
      if (typeof dialog.close === "function") {
        dialog.close();
      } else {
        dialog.removeAttribute("open");
      }
    }
  }, [open]);

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={titleId}
      onClose={onClose}
      onClick={(event) => {
        if (event.target === dialogRef.current) {
          onClose();
        }
      }}
      className={`fixed inset-0 m-0 h-full max-h-none w-full max-w-none bg-transparent p-0 text-text-primary ${
        open ? "flex" : "hidden"
      } ${side === "right" ? "justify-end" : "justify-start"}`}
    >
      <div className="flex h-full w-[min(20rem,85vw)] flex-col border-border-subtle bg-surface shadow-2xl border-r">
        <div className="flex items-center justify-between border-b border-border-subtle px-4 py-3">
          <h1 id={titleId} className="font-display text-sm font-semibold text-text-primary">
            {title}
          </h1>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label={`Close ${title}`}>
            Close
          </Button>
        </div>
        <div className="flex-1 overflow-y-auto p-4">{children}</div>
      </div>
    </dialog>
  );
}
