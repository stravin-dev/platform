import { useState } from "react";
import {
  AlertBanner,
  Avatar,
  Badge,
  Button,
  ConventionalTitle,
  CopyButton,
  MARKDOWN_ALERT_TYPES,
  MarkdownAlert,
  SelectMenu,
  VerifiedBadge,
  type AlertBannerVariant,
  type AvatarKind,
  type AvatarSize,
  type BadgeVariant,
  type ButtonSize,
  type ButtonVariant,
  type MarkdownAlertType,
  type SignatureStatus,
} from "@stravin/ui";
import {
  ControlBar,
  ControlSelect,
  ControlText,
  ControlToggle,
  PreviewStage,
} from "./controls";
import type { StoryDefinition } from "./types";

function ButtonStory() {
  const [variant, setVariant] = useState<ButtonVariant>("primary");
  const [size, setSize] = useState<ButtonSize>("md");
  const [disabled, setDisabled] = useState(false);
  const [loading, setLoading] = useState(false);
  const [label, setLabel] = useState("Merge pull request");
  const [clicks, setClicks] = useState(0);

  return (
    <div className="space-y-4">
      <ControlBar label="Button controls">
        <ControlSelect<ButtonVariant>
          label="Variant"
          value={variant}
          onChange={setVariant}
          options={[
            { value: "primary", label: "primary" },
            { value: "secondary", label: "secondary" },
            { value: "ghost", label: "ghost" },
            { value: "danger", label: "danger" },
          ]}
        />
        <ControlSelect<ButtonSize>
          label="Size"
          value={size}
          onChange={setSize}
          options={[
            { value: "sm", label: "sm (h-8)" },
            { value: "md", label: "md (h-9)" },
          ]}
        />
        <ControlToggle label="Disabled" checked={disabled} onChange={setDisabled} />
        <ControlToggle label="Loading" checked={loading} onChange={setLoading} />
        <ControlText label="Label" value={label} onChange={setLabel} widthClass="w-36" />
      </ControlBar>

      <PreviewStage className="space-y-5">
        <div className="flex flex-wrap items-center gap-3">
          <Button
            variant={variant}
            size={size}
            disabled={disabled || loading}
            aria-busy={loading || undefined}
            onClick={() => setClicks((c) => c + 1)}
          >
            {loading ? "Working…" : label || "Action"}
          </Button>
          <span className="font-mono text-xs text-text-muted">Clicks: {clicks}</span>
        </div>

        <div className="border-t border-border-subtle pt-4">
          <p className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
            All Variants
          </p>
          <div className="flex flex-wrap items-center gap-2">
            {(["primary", "secondary", "ghost", "danger"] as const).map((v) => (
              <Button key={v} variant={v} size={size}>
                {v}
              </Button>
            ))}
          </div>
        </div>
      </PreviewStage>
    </div>
  );
}

const ALL_BADGE_VARIANTS: readonly BadgeVariant[] = [
  "neutral",
  "core",
  "review",
  "run",
  "index",
  "gate",
  "success",
  "warning",
  "danger",
];

function BadgeStory() {
  const [variant, setVariant] = useState<BadgeVariant>("core");
  const [text, setText] = useState("Core v1.0");
  const [sigStatus, setSigStatus] = useState<SignatureStatus>("VERIFIED");
  const [compact, setCompact] = useState(false);

  return (
    <div className="space-y-4">
      <ControlBar label="Badge controls">
        <ControlSelect<BadgeVariant>
          label="Variant"
          value={variant}
          onChange={setVariant}
          options={ALL_BADGE_VARIANTS.map((v) => ({ value: v, label: v }))}
        />
        <ControlText label="Text" value={text} onChange={setText} widthClass="w-32" />
        <ControlSelect<SignatureStatus>
          label="Signature"
          value={sigStatus}
          onChange={setSigStatus}
          options={[
            { value: "VERIFIED", label: "VERIFIED" },
            { value: "UNVERIFIED", label: "UNVERIFIED" },
            { value: "INVALID_SIGNATURE", label: "INVALID_SIGNATURE" },
            { value: "UNKNOWN_KEY", label: "UNKNOWN_KEY" },
            { value: "KEY_EXPIRED", label: "KEY_EXPIRED" },
            { value: "EMAIL_MISMATCH", label: "EMAIL_MISMATCH" },
          ]}
        />
        <ControlToggle label="Compact sig" checked={compact} onChange={setCompact} />
      </ControlBar>

      <PreviewStage className="space-y-5">
        <div className="flex flex-wrap items-center gap-3">
          <Badge variant={variant}>{text || "Badge"}</Badge>
          <VerifiedBadge
            status={sigStatus}
            keyFingerprint="SHA256:9f82a7c4b1e0"
            signerEmail="dev@stravin.dev"
            compact={compact}
          />
        </div>

        <div className="border-t border-border-subtle pt-4">
          <p className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
            Product & Status Variants
          </p>
          <div className="flex flex-wrap items-center gap-2">
            {ALL_BADGE_VARIANTS.map((v) => (
              <Badge key={v} variant={v}>
                {v}
              </Badge>
            ))}
          </div>
        </div>
      </PreviewStage>
    </div>
  );
}

const AVATAR_SIZES: readonly AvatarSize[] = ["xs", "sm", "md", "lg", "xl"];

const MESH_PALETTES = [
  ["#2A9D8F", "#5B8DEF", "#64C5B9"],
  ["#E06D53", "#D4A34B", "#2A9D8F"],
  ["#5B8DEF", "#A78BFA", "#64C5B9"],
  ["#1C6E66", "#7A8B99", "#D4A34B"],
] as const;

function deterministicMeshIndex(name: string): number {
  let hash = 0;
  for (let i = 0; i < name.length; i += 1) {
    hash = (hash * 31 + name.charCodeAt(i)) >>> 0;
  }
  return hash % MESH_PALETTES.length;
}

function AvatarStory() {
  const [kind, setKind] = useState<AvatarKind>("user");
  const [size, setSize] = useState<AvatarSize>("lg");
  const [name, setName] = useState("Ada Lovelace");

  const palette = MESH_PALETTES[deterministicMeshIndex(name || "Stravin")] ?? MESH_PALETTES[0];

  return (
    <div className="space-y-4">
      <ControlBar label="Avatar controls">
        <ControlSelect<AvatarKind>
          label="Kind"
          value={kind}
          onChange={setKind}
          options={[
            { value: "user", label: "user (circle)" },
            { value: "org", label: "org (rounded square)" },
          ]}
        />
        <ControlSelect<AvatarSize>
          label="Size"
          value={size}
          onChange={setSize}
          options={AVATAR_SIZES.map((s) => ({ value: s, label: s }))}
        />
        <ControlText label="Name" value={name} onChange={setName} widthClass="w-36" />
      </ControlBar>

      <PreviewStage className="space-y-5">
        <div className="flex flex-wrap items-center gap-4">
          <Avatar kind={kind} name={name || "Stravin"} size={size} />
          <div
            aria-label="Deterministic gradient mesh preview"
            className={`inline-flex h-12 w-12 items-center justify-center border border-border-subtle font-mono text-xs font-semibold text-limestone-50 ${
              kind === "user" ? "rounded-full" : "rounded-lg"
            }`}
            style={{
              background: `radial-gradient(circle at 25% 25%, ${palette[0]}, transparent 65%), radial-gradient(circle at 80% 75%, ${palette[1]}, ${palette[2]})`,
            }}
          >
            {(name || "ST").slice(0, 2).toUpperCase()}
          </div>
          <div className="text-xs text-text-muted">
            <p className="font-medium text-text-primary">{name || "Stravin"}</p>
            <p>Initials fallback + deterministic gradient-mesh seed</p>
          </div>
        </div>

        <div className="border-t border-border-subtle pt-4">
          <p className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
            Size Scale
          </p>
          <div className="flex flex-wrap items-end gap-3">
            {AVATAR_SIZES.map((s) => (
              <div key={s} className="flex flex-col items-center gap-1">
                <Avatar kind={kind} name={name || "Stravin"} size={s} />
                <span className="font-mono text-[10px] text-text-muted">{s}</span>
              </div>
            ))}
          </div>
        </div>
      </PreviewStage>
    </div>
  );
}

function AlertBannerStory() {
  const [variant, setVariant] = useState<AlertBannerVariant>("info");
  const [dismissible, setDismissible] = useState(true);
  const [dismissed, setDismissed] = useState(false);
  const [message, setMessage] = useState(
    "Branch protection requires 1 approving review and green CI checks before merging.",
  );

  return (
    <div className="space-y-4">
      <ControlBar label="AlertBanner controls">
        <ControlSelect<AlertBannerVariant>
          label="Variant"
          value={variant}
          onChange={(next) => {
            setVariant(next);
            setDismissed(false);
          }}
          options={[
            { value: "info", label: "info" },
            { value: "success", label: "success" },
            { value: "warning", label: "warning" },
            { value: "error", label: "error" },
          ]}
        />
        <ControlToggle
          label="Dismissible"
          checked={dismissible}
          onChange={(next) => {
            setDismissible(next);
            setDismissed(false);
          }}
        />
        <ControlText label="Message" value={message} onChange={setMessage} widthClass="w-56" />
      </ControlBar>

      <PreviewStage className="space-y-3">
        {dismissed ? (
          <div className="flex items-center justify-between rounded-md border border-dashed border-border-subtle px-3 py-2 text-xs text-text-muted">
            <span>Banner dismissed.</span>
            <Button size="sm" variant="ghost" onClick={() => setDismissed(false)}>
              Reset banner
            </Button>
          </div>
        ) : (
          <AlertBanner
            variant={variant}
            onDismiss={dismissible ? () => setDismissed(true) : undefined}
          >
            {message || "Alert message"}
          </AlertBanner>
        )}
      </PreviewStage>
    </div>
  );
}

function CopyButtonStory() {
  const [iconOnly, setIconOnly] = useState(false);
  const [variant, setVariant] = useState<ButtonVariant>("ghost");
  const [size, setSize] = useState<ButtonSize>("sm");
  const [value, setValue] = useState("git clone https://stravin.dev/stravin-dev/platform.git");
  const [label, setLabel] = useState("Copy URL");

  return (
    <div className="space-y-4">
      <ControlBar label="CopyButton controls">
        <ControlToggle label="Icon only" checked={iconOnly} onChange={setIconOnly} />
        <ControlSelect<ButtonVariant>
          label="Variant"
          value={variant}
          onChange={setVariant}
          options={[
            { value: "ghost", label: "ghost" },
            { value: "primary", label: "primary" },
            { value: "secondary", label: "secondary" },
          ]}
        />
        <ControlSelect<ButtonSize>
          label="Size"
          value={size}
          onChange={setSize}
          options={[
            { value: "sm", label: "sm" },
            { value: "md", label: "md" },
          ]}
        />
        <ControlText label="Label" value={label} onChange={setLabel} widthClass="w-28" />
        <ControlText label="Value" value={value} onChange={setValue} widthClass="w-52" />
      </ControlBar>

      <PreviewStage>
        <div className="flex flex-wrap items-center gap-2 rounded-md border border-border-subtle bg-surface px-3 py-2">
          <code className="min-w-0 flex-1 truncate font-mono text-xs text-text-primary">
            {value}
          </code>
          <CopyButton
            value={value}
            label={label || "Copy"}
            iconOnly={iconOnly}
            variant={variant}
            size={size}
          />
        </div>
      </PreviewStage>
    </div>
  );
}

function MarkdownAlertStory() {
  const [type, setType] = useState<MarkdownAlertType>("note");
  const [showAll, setShowAll] = useState(false);
  const [body, setBody] = useState(
    "Pure React callouts with colored left accent bars and zero raw HTML sinks.",
  );

  return (
    <div className="space-y-4">
      <ControlBar label="MarkdownAlert controls">
        <ControlSelect<MarkdownAlertType>
          label="Type"
          value={type}
          onChange={setType}
          options={MARKDOWN_ALERT_TYPES.map((t) => ({ value: t, label: t.toUpperCase() }))}
        />
        <ControlToggle label="Show all 5" checked={showAll} onChange={setShowAll} />
        <ControlText label="Body" value={body} onChange={setBody} widthClass="w-56" />
      </ControlBar>

      <PreviewStage>
        {showAll ? (
          <div className="space-y-2">
            {MARKDOWN_ALERT_TYPES.map((alertType) => (
              <MarkdownAlert key={alertType} type={alertType}>
                <p>{body}</p>
              </MarkdownAlert>
            ))}
          </div>
        ) : (
          <MarkdownAlert type={type}>
            <p>{body}</p>
          </MarkdownAlert>
        )}
      </PreviewStage>
    </div>
  );
}

const CONVENTIONAL_PRESETS = [
  "feat(ui): add interactive design system playground",
  "fix(auth)!: rotate session cookies on privilege elevation",
  "docs(api): document webhook delivery retry headers",
  "perf(core): pool git packfile decompression buffers",
  "Plain non-conventional commit title fallback",
] as const;

function ConventionalTitleStory() {
  const [text, setText] = useState<string>(CONVENTIONAL_PRESETS[0]);

  return (
    <div className="space-y-4">
      <ControlBar label="ConventionalTitle controls">
        <ControlText
          label="Commit / PR Title"
          value={text}
          onChange={setText}
          widthClass="w-72"
          placeholder="feat(scope): description"
        />
      </ControlBar>

      <PreviewStage className="space-y-4">
        <div className="rounded-md border border-border-subtle bg-surface px-4 py-3 text-sm font-medium text-text-primary">
          <ConventionalTitle text={text} />
        </div>

        <div className="flex flex-wrap gap-1.5">
          {CONVENTIONAL_PRESETS.map((preset) => (
            <Button
              key={preset}
              size="sm"
              variant={text === preset ? "secondary" : "ghost"}
              onClick={() => setText(preset)}
            >
              {preset.split(":")[0]}
            </Button>
          ))}
        </div>
      </PreviewStage>
    </div>
  );
}

const SORT_OPTIONS = [
  { value: "updated", label: "Recently updated" },
  { value: "created", label: "Newest" },
  { value: "comments", label: "Most commented" },
  { value: "name", label: "Name (A-Z)" },
] as const;

function SelectMenuStory() {
  const [value, setValue] = useState<string>("updated");
  const [prefix, setPrefix] = useState("Sort");
  const [fullWidth, setFullWidth] = useState(false);
  const [disabled, setDisabled] = useState(false);
  const [align, setAlign] = useState<"left" | "right">("left");

  return (
    <div className="space-y-4">
      <ControlBar label="SelectMenu controls">
        <ControlText label="Prefix" value={prefix} onChange={setPrefix} widthClass="w-24" />
        <ControlSelect<"left" | "right">
          label="Align"
          value={align}
          onChange={setAlign}
          options={[
            { value: "left", label: "left" },
            { value: "right", label: "right" },
          ]}
        />
        <ControlToggle label="Full width" checked={fullWidth} onChange={setFullWidth} />
        <ControlToggle label="Disabled" checked={disabled} onChange={setDisabled} />
      </ControlBar>

      <PreviewStage className="min-h-44 space-y-3">
        <div className={align === "right" && !fullWidth ? "flex justify-end" : ""}>
          <SelectMenu
            ariaLabel="Sort pull requests"
            menuTitle="Sort order"
            prefix={prefix || undefined}
            value={value}
            options={SORT_OPTIONS}
            onChange={setValue}
            fullWidth={fullWidth}
            disabled={disabled}
            align={align}
          />
        </div>
        <p className="font-mono text-xs text-text-muted">Selected value: {value}</p>
      </PreviewStage>
    </div>
  );
}

export const PRIMITIVE_STORIES: readonly StoryDefinition[] = [
  {
    id: "button",
    title: "Button",
    category: "Primitives",
    description: "Primary, secondary, ghost, and danger actions in compact (h-8) and standard (h-9) heights.",
    render: ButtonStory,
  },
  {
    id: "badge",
    title: "Badge & VerifiedBadge",
    category: "Primitives",
    description: "Pill badges for product layers (Core, Review, Run, Index, Gate), status states, and commit signatures.",
    render: BadgeStory,
  },
  {
    id: "avatar",
    title: "Avatar",
    category: "Primitives",
    description: "User (circle) and organization (rounded square) avatars with deterministic gradient-mesh and initials fallback.",
    render: AvatarStory,
  },
  {
    id: "alert-banner",
    title: "AlertBanner",
    category: "Primitives",
    description: "Accessible inline status and alert banners with optional dismiss button.",
    render: AlertBannerStory,
  },
  {
    id: "copy-button",
    title: "CopyButton",
    category: "Primitives",
    description: "Clipboard button with automatic Copied confirmation state in label or icon-only mode.",
    render: CopyButtonStory,
  },
  {
    id: "markdown-alert",
    title: "MarkdownAlert",
    category: "Primitives",
    description: "GitHub-style NOTE, TIP, IMPORTANT, WARNING, and CAUTION callouts.",
    render: MarkdownAlertStory,
  },
  {
    id: "conventional-title",
    title: "ConventionalTitle",
    category: "Primitives",
    description: "Parses Conventional Commit 1.0.0 prefixes into color-coded pills, muted scope, and description.",
    render: ConventionalTitleStory,
  },
  {
    id: "select-menu",
    title: "SelectMenu",
    category: "Primitives",
    description: "Keyboard-accessible single-select dropdown menu with radio checkmarks and optional prefix.",
    render: SelectMenuStory,
  },
];
