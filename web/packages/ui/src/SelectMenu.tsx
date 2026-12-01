import {
  useEffect,
  useRef,
  useState,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";

export interface SelectMenuOption<T extends string = string> {
  value: T;
  label: string;
}

export interface SelectMenuProps<T extends string = string> {
  value: T;
  options: readonly SelectMenuOption<T>[];
  onChange: (value: T) => void;
  ariaLabel: string;
  id?: string;
  menuTitle?: string;
  prefix?: string;
  placeholder?: string;
  disabled?: boolean;
  fullWidth?: boolean;
  align?: "left" | "right";
  className?: string;
}

export function SelectMenu<T extends string = string>({
  value,
  options,
  onChange,
  ariaLabel,
  id,
  menuTitle,
  prefix,
  placeholder,
  disabled = false,
  fullWidth = false,
  align = "left",
  className = "",
}: SelectMenuProps<T>) {
  const containerRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [highlightedIndex, setHighlightedIndex] = useState(0);

  const activeOption = options.find((opt) => opt.value === value);
  const displayLabel = activeOption?.label ?? (value || placeholder || "");

  useEffect(() => {
    if (disabled && open) {
      setOpen(false);
    }
  }, [disabled, open]);

  useEffect(() => {
    if (!open) return;

    const activeIdx = options.findIndex((opt) => opt.value === value);
    setHighlightedIndex(activeIdx >= 0 ? activeIdx : 0);
    menuRef.current?.focus();
    // Only reset highlight/focus when open state or value changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, value]);

  useEffect(() => {
    if (!open) return;

    const onPointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
        triggerRef.current?.focus();
      }
    };

    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  useEffect(() => {
    if (options.length > 0 && highlightedIndex >= options.length) {
      setHighlightedIndex(0);
    }
  }, [options.length, highlightedIndex]);

  const handleBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    const nextTarget = event.relatedTarget as Node | null;
    if (open && nextTarget && !event.currentTarget.contains(nextTarget)) {
      setOpen(false);
    }
  };

  const selectOption = (nextValue: T) => {
    setOpen(false);
    onChange(nextValue);
    triggerRef.current?.focus();
  };

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (disabled) return;
    if (!open) {
      if (
        event.key === "ArrowDown" ||
        event.key === "ArrowUp" ||
        event.key === "Enter" ||
        event.key === " "
      ) {
        event.preventDefault();
        setOpen(true);
      }
      return;
    }

    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      triggerRef.current?.focus();
      return;
    }

    if (options.length === 0) return;

    if (event.key === "ArrowDown") {
      event.preventDefault();
      setHighlightedIndex((prev) => (prev + 1) % options.length);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setHighlightedIndex((prev) => (prev - 1 + options.length) % options.length);
    } else if (event.key === "Enter" || event.key === " ") {
      const target = options[highlightedIndex];
      if (target) {
        event.preventDefault();
        selectOption(target.value);
      }
    }
  };

  return (
    <div
      ref={containerRef}
      className={`relative ${fullWidth ? "block w-full" : "inline-block"} ${className}`.trim()}
      onBlur={handleBlur}
      onKeyDown={handleKeyDown}
    >
      <button
        ref={triggerRef}
        id={id}
        type="button"
        disabled={disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={ariaLabel}
        onClick={() => {
          if (!disabled) setOpen((prev) => !prev);
        }}
        className={`box-border inline-flex cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-md border border-border-subtle bg-canvas px-2.5 py-0 text-xs text-text-primary transition-colors hover:border-link/60 hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-60 ${
          fullWidth ? "h-9 w-full justify-between" : "h-8"
        }`.trim()}
      >
        <span className="inline-flex min-w-0 items-center gap-1.5 truncate">
          {prefix && <span className="text-text-muted">{prefix}:</span>}
          <span className={`truncate ${!activeOption && !value ? "text-text-muted" : ""}`}>
            {displayLabel}
          </span>
        </span>
        <span aria-hidden="true" className="shrink-0 text-[10px] text-text-muted">
          ▾
        </span>
      </button>

      {open && (
        <div
          ref={menuRef}
          role="menu"
          tabIndex={-1}
          aria-label={menuTitle || ariaLabel}
          className={`absolute top-full z-40 mt-1.5 rounded-lg border border-border-subtle bg-surface p-2 shadow-2xl outline-none ${
            fullWidth ? "w-full min-w-[11rem]" : "min-w-[11rem]"
          } ${align === "right" ? "right-0" : "left-0"}`}
        >
          {menuTitle && (
            <div className="mb-1.5 px-1 text-[11px] font-semibold text-text-muted">
              {menuTitle}
            </div>
          )}

          <div className="max-h-64 overflow-y-auto space-y-0.5">
            {options.map((option, idx) => {
              const isActive = option.value === value;
              const isHighlighted = idx === highlightedIndex;
              return (
                <button
                  key={option.value}
                  type="button"
                  role="menuitemradio"
                  aria-checked={isActive}
                  onMouseEnter={() => setHighlightedIndex(idx)}
                  onClick={() => selectOption(option.value)}
                  className={`flex w-full cursor-pointer items-center gap-2 rounded-md border-l-2 px-2 py-1.5 text-left text-xs transition-colors hover:bg-surface-elevated ${
                    isHighlighted
                      ? "border-l-link bg-surface-elevated"
                      : "border-l-transparent"
                  } ${isActive ? "font-semibold text-link" : "text-text-primary"}`}
                >
                  <span
                    aria-hidden="true"
                    className="inline-flex h-4 w-4 shrink-0 items-center justify-center"
                  >
                    {isActive && (
                      <svg
                        viewBox="0 0 16 16"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={1.75}
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        data-icon="check"
                        className="h-3.5 w-3.5 text-link"
                      >
                        <path d="M3.25 8.5 6.5 11.75 12.75 4.5" />
                      </svg>
                    )}
                  </span>
                  <span className="min-w-0 flex-1 truncate">{option.label}</span>
                </button>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
