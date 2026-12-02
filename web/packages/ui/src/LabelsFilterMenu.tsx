import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from "react";
import type { RepoLabel } from "./api";

const FALLBACK_LABEL_COLOR = "#6e7681";

export function isHexLabelColor(color: string): boolean {
  return /^#[0-9a-fA-F]{6}$/.test(color);
}

export function safeLabelColor(color: string): string {
  return isHexLabelColor(color) ? color : FALLBACK_LABEL_COLOR;
}

export function labelPillStyle(color: string): CSSProperties {
  const safe = safeLabelColor(color);
  return {
    backgroundColor: `${safe}22`,
    borderColor: `${safe}66`,
  };
}

/**
 * Collects unique labels from pull requests and optional repository labels,
 * deduplicated case-insensitively by name and sorted alphabetically.
 */
export function collectUniqueLabels(
  items: readonly { labels?: readonly RepoLabel[] }[],
  extraLabels: readonly RepoLabel[] = [],
): RepoLabel[] {
  const byKey = new Map<string, RepoLabel>();
  const add = (label: RepoLabel) => {
    const name = label.name.trim();
    if (!name) return;
    const key = name.toLowerCase();
    const existing = byKey.get(key);
    if (!existing) {
      byKey.set(key, {
        name,
        color: safeLabelColor(label.color),
        description: label.description,
      });
      return;
    }
    if (!isHexLabelColor(existing.color) && isHexLabelColor(label.color)) {
      existing.color = label.color;
    }
    if (!existing.description && label.description) {
      existing.description = label.description;
    }
  };

  for (const item of items) {
    for (const lbl of item.labels ?? []) {
      add(lbl);
    }
  }
  for (const lbl of extraLabels) {
    add(lbl);
  }

  return Array.from(byKey.values()).sort((a, b) =>
    a.name.localeCompare(b.name, undefined, { sensitivity: "base" }),
  );
}

/**
 * Returns true if selectedLabels is empty or if itemLabels contains at least one
 * label matching any selected label name (case-insensitive OR semantics).
 */
export function matchesAnyLabel(
  itemLabels: readonly RepoLabel[] | undefined,
  selectedLabels: readonly string[],
): boolean {
  if (selectedLabels.length === 0) return true;
  if (!itemLabels || itemLabels.length === 0) return false;
  const selectedSet = new Set(selectedLabels.map((name) => name.trim().toLowerCase()));
  return itemLabels.some((lbl) => selectedSet.has(lbl.name.trim().toLowerCase()));
}

/**
 * Toggles a label name in a selection list using case-insensitive matching.
 */
export function toggleLabelSelection(
  current: readonly string[],
  labelName: string,
): string[] {
  const target = labelName.trim();
  if (!target) return [...current];
  const targetKey = target.toLowerCase();
  const exists = current.some((name) => name.trim().toLowerCase() === targetKey);
  if (exists) {
    return current.filter((name) => name.trim().toLowerCase() !== targetKey);
  }
  return [...current, target];
}

export interface LabelPillProps {
  label: RepoLabel;
  selected?: boolean;
  onClick?: (event: ReactMouseEvent<HTMLButtonElement>) => void;
  size?: "sm" | "md";
}

export function LabelPill({
  label,
  selected = false,
  onClick,
  size = "sm",
}: LabelPillProps) {
  const dotColor = safeLabelColor(label.color);
  const style = labelPillStyle(label.color);
  const sizeClass =
    size === "sm"
      ? "gap-1 px-2 py-0.5 text-[11px]"
      : "gap-1.5 px-2.5 py-0.5 text-xs";
  const dotSizeClass = size === "sm" ? "h-1.5 w-1.5" : "h-2 w-2";

  const content = (
    <>
      <span
        aria-hidden="true"
        className={`shrink-0 rounded-full ${dotSizeClass}`}
        style={{ backgroundColor: dotColor }}
      />
      <span className="truncate">{label.name}</span>
    </>
  );

  if (onClick) {
    return (
      <button
        type="button"
        aria-pressed={selected}
        title={
          label.description ||
          (selected
            ? `Remove "${label.name}" label filter`
            : `Filter by label "${label.name}"`)
        }
        onClick={onClick}
        style={style}
        className={`inline-flex max-w-[12rem] cursor-pointer items-center rounded-full border font-medium text-text-primary transition-opacity hover:opacity-85 ${sizeClass} ${
          selected ? "ring-1 ring-link" : ""
        }`.trim()}
      >
        {content}
      </button>
    );
  }

  return (
    <span
      title={label.description || label.name}
      style={style}
      className={`inline-flex max-w-[12rem] items-center rounded-full border font-medium text-text-primary ${sizeClass}`.trim()}
    >
      {content}
    </span>
  );
}

export interface LabelsFilterMenuProps {
  labels: readonly RepoLabel[];
  selected: readonly string[];
  onChange: (nextSelected: string[]) => void;
  ariaLabel?: string;
  menuTitle?: string;
  prefix?: string;
  align?: "left" | "right";
  disabled?: boolean;
  className?: string;
}

export function LabelsFilterMenu({
  labels,
  selected,
  onChange,
  ariaLabel = "Filter by labels",
  menuTitle = "Filter by labels",
  prefix = "Labels",
  align = "left",
  disabled = false,
  className = "",
}: LabelsFilterMenuProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");

  const selectedSet = useMemo(
    () => new Set(selected.map((name) => name.trim().toLowerCase())),
    [selected],
  );

  const displayLabel =
    selected.length === 0
      ? "All"
      : selected.length === 1
        ? selected[0]
        : `${selected.length} selected`;

  const showSearch = labels.length > 1;

  const filteredLabels = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return labels;
    return labels.filter(
      (lbl) =>
        lbl.name.toLowerCase().includes(q) ||
        (lbl.description ?? "").toLowerCase().includes(q),
    );
  }, [labels, query]);

  useEffect(() => {
    if (disabled && open) {
      setOpen(false);
    }
  }, [disabled, open]);

  useEffect(() => {
    if (!open) {
      setQuery("");
      return;
    }
    if (showSearch) {
      searchRef.current?.focus();
    } else {
      menuRef.current?.focus();
    }
  }, [open, showSearch]);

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

  const handleBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    const nextTarget = event.relatedTarget as Node | null;
    if (open && nextTarget && !event.currentTarget.contains(nextTarget)) {
      setOpen(false);
    }
  };

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (disabled) return;
    if (open && event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      triggerRef.current?.focus();
    }
  };

  return (
    <div
      ref={containerRef}
      className={`relative inline-block ${className}`.trim()}
      onBlur={handleBlur}
      onKeyDown={handleKeyDown}
    >
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={ariaLabel}
        onClick={() => {
          if (!disabled) setOpen((prev) => !prev);
        }}
        className="box-border inline-flex h-8 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-md border border-border-subtle bg-canvas px-2.5 py-0 text-xs text-text-primary transition-colors hover:border-link/60 hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-60"
      >
        <span className="inline-flex min-w-0 items-center gap-1.5 truncate">
          {prefix && <span className="text-text-muted">{prefix}:</span>}
          <span className="max-w-[10rem] truncate">{displayLabel}</span>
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
          className={`absolute top-full z-40 mt-1.5 w-60 rounded-lg border border-border-subtle bg-surface p-2 shadow-2xl outline-none ${
            align === "right" ? "right-0" : "left-0"
          }`}
        >
          <div className="mb-1.5 flex items-center justify-between gap-2 px-1">
            <span className="text-[11px] font-semibold text-text-muted">
              {menuTitle}
            </span>
            {selected.length > 0 && (
              <button
                type="button"
                onClick={() => onChange([])}
                className="cursor-pointer text-[11px] font-medium text-link hover:underline"
              >
                Clear
              </button>
            )}
          </div>

          {showSearch && (
            <div className="mb-1.5">
              <input
                ref={searchRef}
                type="search"
                aria-label="Filter labels"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter labels…"
                className="w-full rounded-md border border-border-subtle bg-canvas px-2 py-1 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link"
              />
            </div>
          )}

          <div className="max-h-64 space-y-0.5 overflow-y-auto">
            {labels.length === 0 ? (
              <p className="px-2 py-2 text-center text-xs text-text-muted">
                No labels available
              </p>
            ) : filteredLabels.length === 0 ? (
              <p className="px-2 py-2 text-center text-xs text-text-muted">
                No matching labels
              </p>
            ) : (
              filteredLabels.map((lbl) => {
                const isSelected = selectedSet.has(lbl.name.trim().toLowerCase());
                return (
                  <button
                    key={lbl.name.toLowerCase()}
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={isSelected}
                    onClick={() => onChange(toggleLabelSelection(selected, lbl.name))}
                    className={`flex w-full cursor-pointer items-center gap-2 rounded-md border-l-2 px-2 py-1.5 text-left text-xs transition-colors hover:bg-surface-elevated ${
                      isSelected
                        ? "border-l-link bg-surface-elevated/60 font-semibold text-link"
                        : "border-l-transparent text-text-primary"
                    }`}
                  >
                    <span
                      aria-hidden="true"
                      className="inline-flex h-4 w-4 shrink-0 items-center justify-center"
                    >
                      {isSelected && (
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
                    <span
                      aria-hidden="true"
                      className="h-2.5 w-2.5 shrink-0 rounded-full"
                      style={{ backgroundColor: safeLabelColor(lbl.color) }}
                    />
                    <span className="min-w-0 flex-1 truncate">{lbl.name}</span>
                  </button>
                );
              })
            )}
          </div>
        </div>
      )}
    </div>
  );
}
