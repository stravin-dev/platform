import { useState } from "react";
import { Badge, Button, StravinMark, stravinPalette } from "@stravin/ui";
import { ControlBar, ControlSelect, ControlToggle, PreviewStage } from "./controls";
import type { StoryDefinition } from "./types";

type ColorGroup = "all" | "semantic" | "products" | "status" | "palette";

interface TokenSwatch {
  name: string;
  token: string;
  swatchClass: string;
  detail: string;
}

const SEMANTIC_SWATCHES: readonly TokenSwatch[] = [
  { name: "Canvas", token: "--color-canvas", swatchClass: "bg-canvas", detail: "Page background" },
  { name: "Surface", token: "--color-surface", swatchClass: "bg-surface", detail: "Cards & panels" },
  { name: "Surface Elevated", token: "--color-surface-elevated", swatchClass: "bg-surface-elevated", detail: "Hover & nested chrome" },
  { name: "Border Subtle", token: "--color-border-subtle", swatchClass: "bg-border-subtle", detail: "Hairline dividers" },
  { name: "Text Primary", token: "--color-text-primary", swatchClass: "bg-text-primary", detail: "Headings & body" },
  { name: "Text Muted", token: "--color-text-muted", swatchClass: "bg-text-muted", detail: "Secondary metadata" },
  { name: "Link / Accent FG", token: "--color-link", swatchClass: "bg-link", detail: "Interactive links" },
  { name: "Primary Button", token: "--color-btn-primary-bg", swatchClass: "bg-btn-primary-bg", detail: "Primary CTA fill" },
  { name: "Danger FG", token: "--color-danger-fg", swatchClass: "bg-danger-fg", detail: "Destructive actions" },
];

const PRODUCT_SWATCHES: readonly TokenSwatch[] = [
  { name: "Core", token: "--color-accent-core", swatchClass: "bg-accent-core", detail: stravinPalette.strataTeal },
  { name: "Review", token: "--color-accent-review", swatchClass: "bg-accent-review", detail: stravinPalette.blueprintBlue },
  { name: "Run", token: "--color-accent-run", swatchClass: "bg-accent-run", detail: stravinPalette.rivetTerracotta },
  { name: "Index", token: "--color-accent-index", swatchClass: "bg-accent-index", detail: stravinPalette.ochreAmber },
  { name: "Gate", token: "--color-accent-gate", swatchClass: "bg-accent-gate", detail: stravinPalette.forgedSteel },
];

const STATUS_SWATCHES: readonly TokenSwatch[] = [
  { name: "Success", token: "--color-status-success", swatchClass: "bg-status-success", detail: "Checks passed / open" },
  { name: "Warning", token: "--color-status-warning", swatchClass: "bg-status-warning", detail: "Attention required" },
  { name: "Danger", token: "--color-status-danger", swatchClass: "bg-status-danger", detail: "Failure / blocked" },
  { name: "Info", token: "--color-status-info", swatchClass: "bg-status-info", detail: "Informational notice" },
  { name: "Merged", token: "--color-status-merged", swatchClass: "bg-status-merged", detail: "Merged pull request" },
];

const PALETTE_SWATCHES: readonly TokenSwatch[] = [
  { name: "Basalt 950", token: "--color-basalt-950", swatchClass: "bg-basalt-950", detail: stravinPalette.basalt950 },
  { name: "Slate 900", token: "--color-slate-900", swatchClass: "bg-slate-900", detail: stravinPalette.slate900 },
  { name: "Slate 800", token: "--color-slate-800", swatchClass: "bg-slate-800", detail: stravinPalette.slate800 },
  { name: "Limestone 50", token: "--color-limestone-50", swatchClass: "bg-limestone-50", detail: stravinPalette.limestone50 },
  { name: "Limestone 100", token: "--color-limestone-100", swatchClass: "bg-limestone-100", detail: stravinPalette.limestone100 },
  { name: "Glacier Mint", token: "--color-glacier-mint", swatchClass: "bg-glacier-mint", detail: stravinPalette.glacierMint },
  { name: "Strata Teal", token: "--color-strata-teal", swatchClass: "bg-strata-teal", detail: stravinPalette.strataTeal },
  { name: "Abyss Teal", token: "--color-abyss-teal", swatchClass: "bg-abyss-teal", detail: stravinPalette.abyssTeal },
  { name: "Rivet Terracotta", token: "--color-rivet-terracotta", swatchClass: "bg-rivet-terracotta", detail: stravinPalette.rivetTerracotta },
];

function SwatchGrid({ title, swatches }: { title: string; swatches: readonly TokenSwatch[] }) {
  return (
    <div className="space-y-2">
      <h3 className="font-display text-xs font-semibold uppercase tracking-wider text-text-muted">
        {title}
      </h3>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
        {swatches.map((swatch) => (
          <div
            key={swatch.token}
            className="flex items-center gap-3 rounded-md border border-border-subtle bg-surface p-2.5"
          >
            <div
              aria-hidden="true"
              className={`h-9 w-9 shrink-0 rounded-md border border-border-subtle ${swatch.swatchClass}`}
            />
            <div className="min-w-0">
              <p className="truncate text-xs font-semibold text-text-primary">{swatch.name}</p>
              <p className="truncate font-mono text-[11px] text-text-muted">{swatch.token}</p>
              <p className="truncate text-[11px] text-text-muted">{swatch.detail}</p>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

function BrandColorsStory() {
  const [group, setGroup] = useState<ColorGroup>("all");

  return (
    <div className="space-y-4">
      <ControlBar label="Color token filter">
        <ControlSelect<ColorGroup>
          label="Group"
          value={group}
          onChange={setGroup}
          options={[
            { value: "all", label: "All tokens" },
            { value: "semantic", label: "Semantic theme" },
            { value: "products", label: "Product accents" },
            { value: "status", label: "Semantic status" },
            { value: "palette", label: "Brand palette" },
          ]}
        />
      </ControlBar>

      <PreviewStage className="space-y-5">
        {(group === "all" || group === "semantic") && (
          <SwatchGrid title="Semantic Theme Tokens (live light/dark)" swatches={SEMANTIC_SWATCHES} />
        )}
        {(group === "all" || group === "products") && (
          <SwatchGrid title="Product Accents (Core · Review · Run · Index · Gate)" swatches={PRODUCT_SWATCHES} />
        )}
        {(group === "all" || group === "status") && (
          <SwatchGrid title="Semantic Status Tokens" swatches={STATUS_SWATCHES} />
        )}
        {(group === "all" || group === "palette") && (
          <SwatchGrid title="Core Mineral Palette" swatches={PALETTE_SWATCHES} />
        )}
      </PreviewStage>
    </div>
  );
}

function TypographySpacingStory() {
  const [showGuides, setShowGuides] = useState(true);

  return (
    <div className="space-y-4">
      <ControlBar label="Typography and spacing controls">
        <ControlToggle label="Show spacing guides" checked={showGuides} onChange={setShowGuides} />
      </ControlBar>

      <PreviewStage className="space-y-6">
        <div className="space-y-2.5">
          <h3 className="font-display text-xs font-semibold uppercase tracking-wider text-text-muted">
            Heading & Body Scale
          </h3>
          <div className="space-y-2 rounded-lg border border-border-subtle bg-surface p-4">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <h1 className="font-display text-xl font-semibold text-text-primary">
                H1 Page Title (font-display text-xl)
              </h1>
              <span className="font-mono text-[11px] text-text-muted">20px / 600</span>
            </div>
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <h2 className="font-display text-lg font-semibold text-text-primary">
                H2 Section Header (font-display text-lg)
              </h2>
              <span className="font-mono text-[11px] text-text-muted">18px / 600</span>
            </div>
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <h3 className="font-display text-sm font-semibold text-text-primary">
                H3 Panel Heading (font-display text-sm)
              </h3>
              <span className="font-mono text-[11px] text-text-muted">14px / 600</span>
            </div>
            <p className="text-sm text-text-primary">
              Body copy uses Inter (`text-sm text-text-primary`) for comfortable scanning across diffs, PR threads, and settings.
            </p>
            <p className="font-mono text-xs text-text-muted">
              Mono metadata: commit 04782b1 · 12 files changed · JetBrains Mono
            </p>
          </div>
        </div>

        <div className="space-y-2.5">
          <h3 className="font-display text-xs font-semibold uppercase tracking-wider text-text-muted">
            Control Row Heights (h-8 compact vs h-9 standard)
          </h3>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2 rounded-lg border border-border-subtle bg-surface p-3.5">
              <div className="flex items-center justify-between">
                <span className="text-xs font-semibold text-text-primary">Compact Toolbar (h-8 / 32px)</span>
                <Badge variant="core">h-8</Badge>
              </div>
              <div className="flex items-center gap-2">
                <input
                  type="text"
                  readOnly
                  value="Filter repositories…"
                  aria-label="Compact input sample"
                  className="box-border h-8 min-w-0 flex-1 rounded-md border border-border-subtle bg-canvas px-2.5 text-xs text-text-primary"
                />
                <Button size="sm" variant="primary">
                  New
                </Button>
              </div>
            </div>

            <div className="space-y-2 rounded-lg border border-border-subtle bg-surface p-3.5">
              <div className="flex items-center justify-between">
                <span className="text-xs font-semibold text-text-primary">Form Row (h-9 / 36px)</span>
                <Badge variant="review">h-9</Badge>
              </div>
              <div className="flex items-center gap-2">
                <input
                  type="text"
                  readOnly
                  value="stravin-dev/platform"
                  aria-label="Standard input sample"
                  className="box-border h-9 min-w-0 flex-1 rounded-md border border-border-subtle bg-canvas px-3 text-sm text-text-primary"
                />
                <Button size="md" variant="primary">
                  Save
                </Button>
              </div>
            </div>
          </div>
        </div>

        <div className="space-y-2.5">
          <h3 className="font-display text-xs font-semibold uppercase tracking-wider text-text-muted">
            Card Padding & Border Radius
          </h3>
          <div className="grid grid-cols-2 gap-3 @2xl:grid-cols-4">
            {[
              { label: "Controls", token: "rounded-md (6px)", cls: "rounded-md p-3" },
              { label: "Panels / Cards", token: "rounded-lg (8px)", cls: "rounded-lg p-4" },
              { label: "Dialogs", token: "rounded-xl (12px)", cls: "rounded-xl p-4" },
              { label: "Badges / Pills", token: "rounded-full", cls: "rounded-full px-4 py-2" },
            ].map((item) => (
              <div
                key={item.label}
                className={`flex flex-col items-center justify-center border border-border-subtle bg-surface text-center ${item.cls} ${
                  showGuides ? "ring-1 ring-inset ring-strata-teal/35" : ""
                }`}
              >
                <p className="text-xs font-semibold text-text-primary">{item.label}</p>
                <p className="mt-0.5 font-mono text-[11px] text-text-muted">{item.token}</p>
              </div>
            ))}
          </div>
        </div>
      </PreviewStage>
    </div>
  );
}

type MarkSize = "16" | "24" | "32" | "48" | "64";

const MARK_SIZE_CLASS: Record<MarkSize, string> = {
  "16": "h-4 w-4",
  "24": "h-6 w-6",
  "32": "h-8 w-8",
  "48": "h-12 w-12",
  "64": "h-16 w-16",
};

function StravinMarkStory() {
  const [size, setSize] = useState<MarkSize>("48");
  const [showWordmark, setShowWordmark] = useState(true);

  return (
    <div className="space-y-4">
      <ControlBar label="StravinMark controls">
        <ControlSelect<MarkSize>
          label="Size"
          value={size}
          onChange={setSize}
          options={[
            { value: "16", label: "16px (h-4)" },
            { value: "24", label: "24px (h-6)" },
            { value: "32", label: "32px (h-8)" },
            { value: "48", label: "48px (h-12)" },
            { value: "64", label: "64px (h-16)" },
          ]}
        />
        <ControlToggle label="Show wordmark" checked={showWordmark} onChange={setShowWordmark} />
      </ControlBar>

      <PreviewStage className="space-y-4">
        <div className="flex flex-wrap items-center justify-center gap-6 py-4">
          <div className="inline-flex items-center gap-3">
            <StravinMark className={MARK_SIZE_CLASS[size]} />
            {showWordmark && (
              <span className="font-display text-xl font-semibold tracking-tight text-text-primary">
                Stravin
              </span>
            )}
          </div>
        </div>

        <div className="grid gap-3 sm:grid-cols-2">
          <div
            className="flex items-center justify-between rounded-lg border px-4 py-3"
            style={{
              backgroundColor: stravinPalette.basalt950,
              borderColor: stravinPalette.slate800,
              color: stravinPalette.limestone50,
            }}
          >
            <div className="flex items-center gap-2.5">
              <StravinMark className="h-7 w-7" />
              <span className="font-display text-sm font-semibold">Dark Canvas (#0E1116)</span>
            </div>
            <span className="font-mono text-[11px]" style={{ color: stravinPalette.slate400 }}>
              WCAG AA
            </span>
          </div>

          <div
            className="flex items-center justify-between rounded-lg border px-4 py-3"
            style={{
              backgroundColor: stravinPalette.limestone50,
              borderColor: stravinPalette.limestone200,
              color: stravinPalette.ink900,
            }}
          >
            <div className="flex items-center gap-2.5">
              <StravinMark className="h-7 w-7" />
              <span className="font-display text-sm font-semibold">Light Canvas (#F7F6F2)</span>
            </div>
            <span className="font-mono text-[11px]" style={{ color: stravinPalette.ink500 }}>
              WCAG AA
            </span>
          </div>
        </div>
      </PreviewStage>
    </div>
  );
}

export const FOUNDATION_STORIES: readonly StoryDefinition[] = [
  {
    id: "brand-colors",
    title: "Brand Colors & Semantic Tokens",
    category: "Foundations",
    description: "Live dark/light semantic tokens, product accents (Core, Review, Run, Index, Gate), and mineral palette swatches.",
    render: BrandColorsStory,
  },
  {
    id: "typography-spacing",
    title: "Typography & Spacing",
    category: "Foundations",
    description: "Display/body/mono heading scale, h-8 vs h-9 control row heights, and card padding/radius scale.",
    render: TypographySpacingStory,
  },
  {
    id: "stravin-mark",
    title: "StravinMark",
    category: "Foundations",
    description: "Isometric mineral-teal brand mark across sizes and dark/light surfaces.",
    render: StravinMarkStory,
  },
];
