import type { PermissionProvenanceEntry } from "@stravin/ui";

export type ProvenanceKind = "inherited" | "team" | "direct";

export interface PermissionProvenanceBadgeProps {
  entry?: PermissionProvenanceEntry;
  entries?: PermissionProvenanceEntry[];
  className?: string;
}

export function classifyProvenance(entry: PermissionProvenanceEntry): {
  kind: ProvenanceKind;
  text: string;
  title: string;
} {
  const src = (entry.source || "").toLowerCase();
  if (src === "inherited_org" || src === "inherited" || src.includes("inherit")) {
    const parent =
      entry.org_full_path ||
      entry.label.replace(/^inherited from\s+/i, "").trim() ||
      "parent org";
    return {
      kind: "inherited",
      text: `Inherited from ${parent}`,
      title: `Role "${entry.role}" inherited from ancestor organization ${parent}`,
    };
  }
  if (src === "team_binding" || src === "team" || src.includes("team")) {
    const team =
      entry.team_name ||
      entry.label.replace(/^via team\s+/i, "").trim() ||
      "team";
    return {
      kind: "team",
      text: `Via team ${team}`,
      title: `Role "${entry.role}" granted via cross-cutting team overlay ${team}`,
    };
  }
  return {
    kind: "direct",
    text: "Direct",
    title: `Role "${entry.role}" granted directly`,
  };
}

const BADGE_STYLE: Record<ProvenanceKind, string> = {
  inherited:
    "border-strata-teal/40 bg-strata-teal/15 text-strata-teal dark:border-glacier-mint/40 dark:bg-abyss-teal/40 dark:text-glacier-mint",
  team:
    "border-accent-review/40 bg-accent-review/15 text-accent-review dark:border-accent-review/40 dark:bg-accent-review/15 dark:text-accent-review",
  direct:
    "border-border-subtle bg-surface-elevated text-text-secondary dark:border-border-subtle dark:bg-surface-elevated dark:text-text-secondary",
};

const DOT_STYLE: Record<ProvenanceKind, string> = {
  inherited: "bg-strata-teal dark:bg-glacier-mint",
  team: "bg-accent-review",
  direct: "bg-text-muted",
};

export function PermissionProvenanceBadge({
  entry,
  entries,
  className = "",
}: PermissionProvenanceBadgeProps) {
  const list = entries && entries.length > 0 ? entries : entry ? [entry] : [];
  if (list.length === 0) {
    return (
      <span
        data-provenance-kind="direct"
        title="Direct membership"
        className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium ${BADGE_STYLE.direct} ${className}`.trim()}
      >
        <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${DOT_STYLE.direct}`} />
        Direct
      </span>
    );
  }

  return (
    <span className={`inline-flex flex-wrap items-center gap-1.5 ${className}`.trim()}>
      {list.map((item, idx) => {
        const { kind, text, title } = classifyProvenance(item);
        return (
          <span
            key={`${item.source}-${item.org_id || item.team_id || idx}`}
            data-provenance-kind={kind}
            title={title}
            className={`inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium ${BADGE_STYLE[kind]}`}
          >
            <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${DOT_STYLE[kind]}`} />
            {text}
          </span>
        );
      })}
    </span>
  );
}
