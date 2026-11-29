import { defaultAvatarUrl, isSafeAvatarSrc } from "@stravin/ui";

const SAFE_USERNAME_SLUG_RE = /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/;
const NOREPLY_EMAIL_SUFFIX = "@users.noreply.stravin.local";

/**
 * Resolves a commit author's avatar URL, preferring an explicit safe avatar URL,
 * then a valid username slug from author_name, then a Stravin noreply email
 * local-part. Returns undefined when no safe Stravin username can be derived
 * so <Avatar> falls back to crisp initials without issuing a broken image request.
 */
export function commitAuthorAvatarUrl(
  authorName?: string | null,
  authorEmail?: string | null,
  authorAvatarUrl?: string | null,
): string | undefined {
  const safeExplicit = isSafeAvatarSrc(authorAvatarUrl);
  if (safeExplicit) {
    return safeExplicit;
  }

  const trimmedName = (authorName ?? "").trim();
  if (SAFE_USERNAME_SLUG_RE.test(trimmedName)) {
    return defaultAvatarUrl("user", trimmedName);
  }

  const trimmedEmail = (authorEmail ?? "").trim();
  if (trimmedEmail.toLowerCase().endsWith(NOREPLY_EMAIL_SUFFIX)) {
    const localPart = trimmedEmail.slice(0, -NOREPLY_EMAIL_SUFFIX.length);
    if (SAFE_USERNAME_SLUG_RE.test(localPart)) {
      return defaultAvatarUrl("user", localPart);
    }
  }

  return undefined;
}
