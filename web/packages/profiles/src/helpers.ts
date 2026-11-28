import type { LanguageBreakdown, RepositoryItem } from "@stravin/ui";

const LANGUAGE_COLORS: Record<string, string> = {
  Go: "#2A9D8F",
  TypeScript: "#5B8DEF",
  JavaScript: "#D4A34B",
  Rust: "#E06D53",
  Python: "#64C5B9",
  Markdown: "#D4A34B",
  Shell: "#E06D53",
  "Shell & SVG": "#E06D53",
  SVG: "#E06D53",
  Makefile: "#E06D53",
  Dockerfile: "#5B8DEF",
  SQL: "#64C5B9",
  HTML: "#E06D53",
  CSS: "#5B8DEF",
  Other: "#7A8B99",
};

const AVATAR_PALETTE = [
  "#2A9D8F",
  "#5B8DEF",
  "#D4A34B",
  "#E06D53",
  "#64C5B9",
  "#7A8B99",
];

export function languageColor(name: string): string {
  return LANGUAGE_COLORS[name] ?? "#7A8B99";
}

export function avatarColor(seed: string): string {
  let hash = 0;
  for (let i = 0; i < seed.length; i += 1) {
    hash = (hash * 31 + seed.charCodeAt(i)) >>> 0;
  }
  return AVATAR_PALETTE[hash % AVATAR_PALETTE.length] ?? "#2A9D8F";
}

export function initialsFor(name: string, fallback = "ST"): string {
  const cleaned = name.trim();
  if (!cleaned) return fallback;
  const parts = cleaned.split(/[\s_-]+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0]?.[0] ?? ""}${parts[1]?.[0] ?? ""}`.toUpperCase();
  }
  return cleaned.slice(0, 2).toUpperCase();
}

export function primaryLanguageOf(repo: RepositoryItem): string {
  const entries = Object.entries(repo.languages ?? {}).filter(([, bytes]) => bytes > 0);
  if (entries.length === 0) return "";
  entries.sort((a, b) => (b[1] !== a[1] ? b[1] - a[1] : a[0].localeCompare(b[0])));
  return entries[0]?.[0] ?? "";
}

export function aggregateLanguages(repos: RepositoryItem[]): LanguageBreakdown[] {
  const totals = new Map<string, number>();
  let grandTotal = 0;
  for (const repo of repos) {
    for (const [lang, bytes] of Object.entries(repo.languages ?? {})) {
      if (bytes <= 0) continue;
      totals.set(lang, (totals.get(lang) ?? 0) + bytes);
      grandTotal += bytes;
    }
  }
  if (grandTotal === 0) return [];
  const items: LanguageBreakdown[] = [];
  for (const [name, bytes] of totals.entries()) {
    const percentage = Math.round((bytes * 1000) / grandTotal) / 10;
    items.push({ name, bytes, percentage });
  }
  items.sort((a, b) => (b.bytes !== a.bytes ? b.bytes - a.bytes : a.name.localeCompare(b.name)));
  return items;
}

export function formatRelativeTime(iso?: string): string {
  if (!iso) return "recently";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return "just now";
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d ago`;
  const diffMon = Math.floor(diffDay / 30);
  if (diffMon < 12) return `${diffMon}mo ago`;
  return `${Math.floor(diffMon / 12)}y ago`;
}

export function safeHttpsUrl(raw?: string): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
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

export function displayHost(raw: string): string {
  try {
    const parsed = new URL(raw);
    const path = parsed.pathname === "/" ? "" : parsed.pathname;
    return `${parsed.host}${path}`;
  } catch {
    return raw;
  }
}

export function formatRoleLabel(role?: string): string {
  if (!role) return "Member";
  const lower = role.toLowerCase();
  if (lower === "admin" || lower === "owner") return "Owner";
  if (lower === "maintain" || lower === "maintainer" || lower === "write") return "Maintainer";
  return "Member";
}
