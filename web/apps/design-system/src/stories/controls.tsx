import type { ReactNode } from "react";

export function PreviewStage({
  children,
  className = "",
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={`@container relative min-w-0 overflow-x-hidden rounded-lg border border-border-subtle bg-canvas p-3 @md:p-5 ${className}`.trim()}
    >
      {children}
    </div>
  );
}

export function ControlBar({
  children,
  label = "Controls",
}: {
  children: ReactNode;
  label?: string;
}) {
  return (
    <div
      role="region"
      aria-label={label}
      className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-border-subtle bg-surface px-3 py-2 text-xs"
    >
      {children}
    </div>
  );
}

export function ControlSelect<T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: readonly { value: T; label: string }[];
  onChange: (value: T) => void;
}) {
  return (
    <label className="inline-flex max-w-full min-w-0 items-center gap-1.5 text-text-muted">
      <span className="shrink-0 font-medium">{label}</span>
      <select
        aria-label={label}
        value={value}
        onChange={(event) => onChange(event.target.value as T)}
        className="h-7 min-w-0 max-w-full rounded-md border border-border-subtle bg-canvas px-2 text-xs text-text-primary outline-none focus:border-link"
      >
        {options.map((opt) => (
          <option key={opt.value} value={opt.value}>
            {opt.label}
          </option>
        ))}
      </select>
    </label>
  );
}

export function ControlToggle({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="inline-flex cursor-pointer items-center gap-1.5 text-text-primary select-none">
      <input
        type="checkbox"
        checked={checked}
        onChange={(event) => onChange(event.target.checked)}
        className="h-3.5 w-3.5 cursor-pointer rounded border-border-subtle accent-strata-teal"
      />
      <span>{label}</span>
    </label>
  );
}

export function ControlText({
  label,
  value,
  onChange,
  placeholder,
  widthClass = "w-44",
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  widthClass?: string;
}) {
  return (
    <label className="inline-flex max-w-full min-w-0 items-center gap-1.5 text-text-muted">
      <span className="shrink-0 font-medium">{label}</span>
      <input
        type="text"
        aria-label={label}
        value={value}
        placeholder={placeholder}
        onChange={(event) => onChange(event.target.value)}
        className={`h-7 min-w-0 max-w-full ${widthClass} rounded-md border border-border-subtle bg-canvas px-2 text-xs text-text-primary placeholder:text-text-muted outline-none focus:border-link`}
      />
    </label>
  );
}
