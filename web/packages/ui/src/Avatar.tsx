import { useEffect, useRef, useState, type ChangeEvent } from "react";
import { Button } from "./components";

export type AvatarKind = "user" | "org";
export type AvatarSize = "xs" | "sm" | "md" | "lg" | "xl" | "2xl";

export const MAX_AVATAR_BYTES = 1024 * 1024; // 1 MiB
export const ALLOWED_AVATAR_MIME_TYPES = new Set([
  "image/png",
  "image/jpeg",
  "image/webp",
]);
export const AVATAR_ACCEPT_ATTR = "image/png,image/jpeg,image/webp";

const ALLOWED_AVATAR_EXTENSIONS = /\.(png|jpe?g|webp)$/i;

const SIZE_CLASSES: Record<AvatarSize, string> = {
  xs: "h-5 w-5 text-[10px]",
  sm: "h-6 w-6 text-[10px]",
  md: "h-8 w-8 text-xs",
  lg: "h-9 w-9 text-xs",
  xl: "h-14 w-14 text-base",
  "2xl": "h-20 w-20 text-2xl sm:h-24 sm:w-24 sm:text-3xl lg:h-auto lg:w-full lg:aspect-square lg:text-6xl",
};

function shapeClass(kind: AvatarKind, size: AvatarSize): string {
  if (kind === "user") {
    return "rounded-full";
  }
  return size === "xl" || size === "2xl" ? "rounded-lg" : "rounded-md";
}

function avatarInitials(name: string): string {
  const cleaned = name.trim();
  if (!cleaned) return "ST";
  const parts = cleaned.split(/[\s/_-]+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0]?.[0] ?? ""}${parts[1]?.[0] ?? ""}`.toUpperCase();
  }
  return cleaned.slice(0, 2).toUpperCase();
}

export function isSafeAvatarSrc(raw?: string | null): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("/api/v1/avatars/") || trimmed.startsWith("blob:")) {
    return trimmed;
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === "https:") {
      return parsed.toString();
    }
  } catch {
    return null;
  }
  return null;
}

export function defaultAvatarUrl(kind: AvatarKind, seed: string): string {
  const clean = seed.trim();
  return kind === "user"
    ? `/api/v1/avatars/users/${encodeURIComponent(clean)}`
    : `/api/v1/avatars/orgs/${encodeURIComponent(clean)}`;
}

export function hasCustomAvatarVersion(avatarUrl?: string | null): boolean {
  if (!avatarUrl) return false;
  return avatarUrl.includes("?v=");
}

export function validateAvatarFile(file: File): string | null {
  if (!file) {
    return "Please choose an image file.";
  }
  const mime = (file.type || "").toLowerCase().trim();
  const validMime = mime ? ALLOWED_AVATAR_MIME_TYPES.has(mime) : false;
  const validExt = ALLOWED_AVATAR_EXTENSIONS.test(file.name);
  if (mime && !validMime) {
    return "Unsupported file type. Upload a PNG, JPEG, or WebP image.";
  }
  if (!mime && !validExt) {
    return "Unsupported file type. Upload a PNG, JPEG, or WebP image.";
  }
  if (file.size <= 0) {
    return "Avatar image file is empty.";
  }
  if (file.size > MAX_AVATAR_BYTES) {
    return "Avatar image must be 1 MB or smaller.";
  }
  return null;
}

export interface AvatarProps {
  kind: AvatarKind;
  src?: string | null;
  name: string;
  alt?: string;
  title?: string;
  seed?: string;
  size?: AvatarSize;
  className?: string;
}

export function Avatar({
  kind,
  src,
  name,
  alt,
  title,
  seed,
  size = "md",
  className = "",
}: AvatarProps) {
  const safeSrc =
    isSafeAvatarSrc(src) ?? (seed?.trim() ? defaultAvatarUrl(kind, seed) : null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setFailed(false);
  }, [safeSrc]);

  const shape = shapeClass(kind, size);
  const sizeCls = SIZE_CLASSES[size];
  const isDecorative = alt === "";
  const label = alt ?? `${name} avatar`;

  if (safeSrc && !failed) {
    return (
      <img
        src={safeSrc}
        alt={label}
        title={title}
        aria-hidden={isDecorative || undefined}
        data-avatar-kind={kind}
        onError={() => setFailed(true)}
        className={`inline-block shrink-0 border border-border-subtle bg-surface-elevated object-cover ${sizeCls} ${shape} ${className}`}
      />
    );
  }

  return (
    <span
      role={isDecorative ? undefined : "img"}
      aria-label={isDecorative ? undefined : label}
      title={title}
      aria-hidden={isDecorative || undefined}
      data-avatar-kind={kind}
      className={`inline-flex shrink-0 items-center justify-center border border-strata-teal/50 bg-strata-teal/20 font-mono font-semibold text-text-primary ${sizeCls} ${shape} ${className}`}
    >
      {avatarInitials(name)}
    </span>
  );
}

export interface AvatarUploaderProps {
  kind: AvatarKind;
  name: string;
  seed: string;
  avatarUrl?: string | null;
  onUpload: (file: File) => Promise<void>;
  onDelete: () => Promise<void>;
  disabled?: boolean;
}

export function AvatarUploader({
  kind,
  name,
  seed,
  avatarUrl,
  onUpload,
  onDelete,
  disabled = false,
}: AvatarUploaderProps) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [previewUrl, setPreviewUrl] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [status, setStatus] = useState<string | null>(null);

  useEffect(() => {
    return () => {
      if (previewUrl) {
        URL.revokeObjectURL(previewUrl);
      }
    };
  }, [previewUrl]);

  const isCustom = hasCustomAvatarVersion(avatarUrl);
  const entityLabel = kind === "user" ? "Profile avatar" : "Organization avatar";

  const handleFileChange = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;

    setError(null);
    setStatus(null);
    const validationErr = validateAvatarFile(file);
    if (validationErr) {
      setError(validationErr);
      return;
    }

    let objectUrl: string | null = null;
    if (typeof URL !== "undefined" && typeof URL.createObjectURL === "function") {
      objectUrl = URL.createObjectURL(file);
      setPreviewUrl(objectUrl);
    }

    setBusy(true);
    try {
      await onUpload(file);
      setStatus("Avatar updated.");
      setPreviewUrl(null);
      if (objectUrl && typeof URL.revokeObjectURL === "function") {
        URL.revokeObjectURL(objectUrl);
      }
    } catch (err) {
      setPreviewUrl(null);
      if (objectUrl && typeof URL.revokeObjectURL === "function") {
        URL.revokeObjectURL(objectUrl);
      }
      setError(err instanceof Error ? err.message : "Failed to upload avatar.");
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    setError(null);
    setStatus(null);
    setBusy(true);
    try {
      await onDelete();
      setStatus("Custom avatar removed. Reverted to deterministic gradient mesh.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove avatar.");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-4">
        <Avatar
          kind={kind}
          src={previewUrl ?? avatarUrl}
          name={name}
          seed={seed}
          size="xl"
          alt={`${name} avatar preview`}
        />
        <div className="min-w-0 flex-1 space-y-2">
          <div>
            <p className="text-xs font-semibold text-text-primary">{entityLabel}</p>
            <p className="text-xs text-text-muted">
              PNG, JPEG, or WebP up to 1 MB. EXIF metadata is stripped automatically; transparency is preserved.
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={inputRef}
              type="file"
              accept={AVATAR_ACCEPT_ATTR}
              aria-label={`Upload ${entityLabel.toLowerCase()}`}
              disabled={disabled || busy}
              onChange={(e) => void handleFileChange(e)}
              className="sr-only"
            />
            <Button
              type="button"
              size="sm"
              variant="secondary"
              disabled={disabled || busy}
              onClick={() => inputRef.current?.click()}
            >
              {busy ? "Uploading…" : isCustom ? "Replace avatar" : "Upload avatar"}
            </Button>
            {isCustom && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={disabled || busy}
                onClick={() => void handleDelete()}
              >
                Remove custom avatar
              </Button>
            )}
          </div>
        </div>
      </div>

      {error && (
        <p
          role="alert"
          className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg"
        >
          {error}
        </p>
      )}
      {status && (
        <p
          role="status"
          className="rounded-md border border-strata-teal/40 bg-strata-teal/15 px-3 py-2 text-xs text-link"
        >
          {status}
        </p>
      )}
    </div>
  );
}
