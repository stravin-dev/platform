import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
} from "react";
import { Button, type ButtonSize, type ButtonVariant } from "./components";

export const DEFAULT_COPY_TIMEOUT_MS = 1500;

export interface UseCopyToClipboardResult {
  copied: boolean;
  copy: (text: string) => Promise<boolean>;
  reset: () => void;
}

export function useCopyToClipboard(
  timeoutMs = DEFAULT_COPY_TIMEOUT_MS,
): UseCopyToClipboardResult {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(true);

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearTimer();
    };
  }, [clearTimer]);

  const reset = useCallback(() => {
    clearTimer();
    if (mountedRef.current) {
      setCopied(false);
    }
  }, [clearTimer]);

  const copy = useCallback(
    async (text: string): Promise<boolean> => {
      if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) {
        clearTimer();
        if (mountedRef.current) {
          setCopied(false);
        }
        return false;
      }

      try {
        await navigator.clipboard.writeText(text);
        if (!mountedRef.current) {
          return true;
        }
        clearTimer();
        setCopied(true);
        if (timeoutMs > 0 && Number.isFinite(timeoutMs)) {
          timerRef.current = setTimeout(() => {
            timerRef.current = null;
            if (mountedRef.current) {
              setCopied(false);
            }
          }, timeoutMs);
        }
        return true;
      } catch {
        clearTimer();
        if (mountedRef.current) {
          setCopied(false);
        }
        return false;
      }
    },
    [clearTimer, timeoutMs],
  );

  return { copied, copy, reset };
}

export interface CopyButtonProps {
  value: string;
  label?: string;
  copiedLabel?: string;
  ariaLabel?: string;
  copiedAriaLabel?: string;
  size?: ButtonSize;
  variant?: ButtonVariant;
  iconOnly?: boolean;
  timeoutMs?: number;
  stopPropagation?: boolean;
  className?: string;
}

function CopyIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.25" />
      <path d="M10.5 5.5V4.25A1.25 1.25 0 0 0 9.25 3h-5A1.25 1.25 0 0 0 3 4.25v5A1.25 1.25 0 0 0 4.25 10.5H5.5" />
    </svg>
  );
}

function CheckIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
      className="text-strata-teal"
    >
      <path d="M3.5 8.5 6.5 11.5 12.5 4.5" />
    </svg>
  );
}

export function CopyButton({
  value,
  label = "Copy",
  copiedLabel = "Copied",
  ariaLabel,
  copiedAriaLabel,
  size = "sm",
  variant,
  iconOnly = false,
  timeoutMs,
  stopPropagation = false,
  className,
}: CopyButtonProps) {
  const { copied, copy } = useCopyToClipboard(timeoutMs);

  const handleClick = (e: ReactMouseEvent<HTMLButtonElement>) => {
    if (stopPropagation) {
      e.stopPropagation();
    }
    void copy(value);
  };

  if (iconOnly) {
    const resolvedAriaLabel =
      copied && copiedAriaLabel ? copiedAriaLabel : (ariaLabel ?? label);
    const resolvedTitle = copied ? copiedLabel : (ariaLabel ?? label);
    const iconContent = (
      <>
        {copied ? <CheckIcon /> : <CopyIcon />}
        <span aria-live="polite" className="sr-only">
          {copied ? copiedLabel : ""}
        </span>
      </>
    );

    if (variant) {
      return (
        <Button
          variant={variant}
          size={size}
          onClick={handleClick}
          aria-label={resolvedAriaLabel}
          title={resolvedTitle}
          data-copied={copied ? "true" : undefined}
          className={className}
        >
          {iconContent}
        </Button>
      );
    }

    return (
      <button
        type="button"
        onClick={handleClick}
        aria-label={resolvedAriaLabel}
        title={resolvedTitle}
        data-copied={copied ? "true" : undefined}
        className={
          className
            ? `inline-flex cursor-pointer items-center justify-center transition-colors ${className}`
            : "inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary"
        }
      >
        {iconContent}
      </button>
    );
  }

  const resolvedAriaLabel =
    copied && copiedAriaLabel ? copiedAriaLabel : ariaLabel;
  const resolvedTitle = ariaLabel ? (copied ? copiedLabel : ariaLabel) : undefined;

  return (
    <Button
      variant={variant ?? "ghost"}
      size={size}
      onClick={handleClick}
      aria-label={resolvedAriaLabel}
      title={resolvedTitle}
      data-copied={copied ? "true" : undefined}
      className={className}
    >
      <span aria-live="polite">{copied ? copiedLabel : label}</span>
    </Button>
  );
}
