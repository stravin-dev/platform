import {
  cloneElement,
  isValidElement,
  useCallback,
  useEffect,
  useRef,
  useState,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactElement,
  type ReactNode,
} from "react";

export interface DropdownMenuItem {
  id: string;
  label: ReactNode;
  icon?: ReactNode;
  danger?: boolean;
  disabled?: boolean;
  onSelect: () => void;
}

export interface DropdownMenuProps {
  trigger: ReactNode;
  ariaLabel: string;
  align?: "left" | "right";
  widthClass?: string;
  items?: DropdownMenuItem[];
  children?: ReactNode;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  role?: "menu" | "dialog";
  className?: string;
  panelClassName?: string;
  panelTestId?: string;
  onPanelKeyDown?: (event: ReactKeyboardEvent<HTMLDivElement>) => void;
}

interface TriggerElementProps {
  onClick?: (event: ReactMouseEvent<HTMLElement>) => void;
  onKeyDown?: (event: ReactKeyboardEvent<HTMLElement>) => void;
  disabled?: boolean;
  "aria-haspopup"?: string;
  "aria-expanded"?: boolean;
}

const MENU_ITEM_SELECTOR = [
  'button[role="menuitem"]:not(:disabled)',
  'a[role="menuitem"]',
  '[role="menuitemcheckbox"]:not(:disabled)',
  '[role="menuitemradio"]:not(:disabled)',
].join(", ");

function getEnabledMenuItems(panel: HTMLElement | null): HTMLElement[] {
  if (!panel) return [];
  return Array.from(panel.querySelectorAll<HTMLElement>(MENU_ITEM_SELECTOR));
}

function isTextInputElement(element: Element | null): boolean {
  if (!element) return false;
  const tag = element.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

export function DropdownMenu({
  trigger,
  ariaLabel,
  align = "left",
  widthClass = "w-48",
  items,
  children,
  open: controlledOpen,
  onOpenChange,
  role = "menu",
  className = "",
  panelClassName,
  panelTestId,
  onPanelKeyDown,
}: DropdownMenuProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const pendingFocusRef = useRef<"first" | "last" | null>(null);
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);

  const isControlled = controlledOpen !== undefined;
  const isOpen = isControlled ? controlledOpen : uncontrolledOpen;

  const setOpen = useCallback(
    (nextOpen: boolean) => {
      if (!isControlled) {
        setUncontrolledOpen(nextOpen);
      }
      onOpenChange?.(nextOpen);
    },
    [isControlled, onOpenChange],
  );

  const restoreTriggerFocus = useCallback(() => {
    const container = containerRef.current;
    if (!container) return;
    const candidates = container.querySelectorAll<HTMLElement>(
      'button, a[href], [tabindex]:not([tabindex="-1"])',
    );
    for (const candidate of candidates) {
      if (!panelRef.current?.contains(candidate)) {
        candidate.focus();
        return;
      }
    }
  }, []);

  useEffect(() => {
    if (!isOpen) return;
    const pending = pendingFocusRef.current;
    if (!pending) return;
    pendingFocusRef.current = null;

    const enabled = getEnabledMenuItems(panelRef.current);
    if (enabled.length === 0) return;
    const target = pending === "last" ? enabled[enabled.length - 1] : enabled[0];
    target?.focus();
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen) return;

    const handlePointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpen(false);
      }
    };

    const handleFocusIn = (event: FocusEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpen(false);
      }
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setOpen(false);
        restoreTriggerFocus();
      }
    };

    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("focusin", handleFocusIn);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("focusin", handleFocusIn);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [isOpen, setOpen, restoreTriggerFocus]);

  const handleContainerBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    const nextTarget = event.relatedTarget as Node | null;
    if (isOpen && nextTarget && !event.currentTarget.contains(nextTarget)) {
      setOpen(false);
    }
  };

  const handlePanelKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    onPanelKeyDown?.(event);
    if (event.defaultPrevented) return;
    if (role !== "menu" || isTextInputElement(document.activeElement)) return;

    const enabled = getEnabledMenuItems(panelRef.current);
    if (enabled.length === 0) return;

    const currentIndex = enabled.indexOf(document.activeElement as HTMLElement);

    if (event.key === "ArrowDown") {
      event.preventDefault();
      const nextIndex = currentIndex < 0 ? 0 : (currentIndex + 1) % enabled.length;
      enabled[nextIndex]?.focus();
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      const prevIndex =
        currentIndex < 0
          ? enabled.length - 1
          : (currentIndex - 1 + enabled.length) % enabled.length;
      enabled[prevIndex]?.focus();
    } else if (event.key === "Home") {
      event.preventDefault();
      enabled[0]?.focus();
    } else if (event.key === "End") {
      event.preventDefault();
      enabled[enabled.length - 1]?.focus();
    }
  };

  const handleTriggerKeyDown = (
    event: ReactKeyboardEvent<HTMLElement>,
    disabled?: boolean,
  ) => {
    if (disabled || isOpen || role !== "menu") return;
    if (event.key === "ArrowDown") {
      event.preventDefault();
      pendingFocusRef.current = "first";
      setOpen(true);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      pendingFocusRef.current = "last";
      setOpen(true);
    }
  };

  const renderTrigger = () => {
    if (isValidElement<TriggerElementProps>(trigger)) {
      const existing = trigger.props;
      return cloneElement(trigger as ReactElement<TriggerElementProps>, {
        "aria-haspopup": existing["aria-haspopup"] ?? role,
        "aria-expanded": isOpen,
        onClick: (event: ReactMouseEvent<HTMLElement>) => {
          existing.onClick?.(event);
          if (!event.defaultPrevented && !existing.disabled) {
            setOpen(!isOpen);
          }
        },
        onKeyDown: (event: ReactKeyboardEvent<HTMLElement>) => {
          existing.onKeyDown?.(event);
          if (!event.defaultPrevented) {
            handleTriggerKeyDown(event, existing.disabled);
          }
        },
      });
    }

    return (
      <button
        type="button"
        aria-haspopup={role}
        aria-expanded={isOpen}
        onClick={() => setOpen(!isOpen)}
        onKeyDown={(event) => handleTriggerKeyDown(event)}
        className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border-subtle bg-surface px-2.5 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated"
      >
        {trigger}
      </button>
    );
  };

  const alignClass = align === "right" ? "right-0" : "left-0";
  const resolvedPanelPadding = panelClassName ?? (items ? "py-1" : "py-1.5");

  return (
    <div
      ref={containerRef}
      onBlur={handleContainerBlur}
      className={`relative ${className}`.trim()}
    >
      {renderTrigger()}

      {isOpen && (
        <div
          ref={panelRef}
          role={role}
          aria-label={ariaLabel}
          data-testid={panelTestId}
          onKeyDown={handlePanelKeyDown}
          className={`absolute top-full z-40 mt-1.5 rounded-lg border border-border-subtle bg-surface shadow-xl outline-none ${alignClass} ${widthClass} ${resolvedPanelPadding}`.trim()}
        >
          {items?.map((item) => (
            <button
              key={item.id}
              type="button"
              role="menuitem"
              disabled={item.disabled}
              onClick={() => {
                if (item.disabled) return;
                setOpen(false);
                item.onSelect();
              }}
              className={`flex w-full cursor-pointer items-center gap-2 px-3 py-1.5 text-left text-xs transition-colors focus-visible:bg-surface-elevated focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50 ${
                item.danger
                  ? "text-danger-fg hover:bg-danger-subtle"
                  : "text-text-primary hover:bg-surface-elevated"
              }`}
            >
              {item.icon && (
                <span aria-hidden="true" className="inline-flex shrink-0 items-center">
                  {item.icon}
                </span>
              )}
              <span className="min-w-0 flex-1">{item.label}</span>
            </button>
          ))}
          {children}
        </div>
      )}
    </div>
  );
}
