import { useState } from "react";
import {
  Badge,
  Button,
  DropdownMenu,
  ModalDialog,
  UnderlineTabs,
  type DropdownMenuItem,
  type ModalDialogPlacement,
  type ModalDialogSize,
  type ModalDialogTitleVariant,
  type UnderlineTabItem,
} from "@stravin/ui";
import { ControlBar, ControlSelect, ControlToggle, PreviewStage } from "./controls";
import type { StoryDefinition } from "./types";

type RepoTabId = "code" | "pulls" | "actions" | "gate";

function TabIcon({ path }: { path: string }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      className="h-3.5 w-3.5 shrink-0"
    >
      <path d={path} />
    </svg>
  );
}

function UnderlineTabsStory() {
  const [activeId, setActiveId] = useState<RepoTabId>("pulls");
  const [variant, setVariant] = useState<"tablist" | "nav">("tablist");
  const [fullWidth, setFullWidth] = useState(false);
  const [showBadges, setShowBadges] = useState(true);
  const [accentClass, setAccentClass] = useState("border-strata-teal");

  const items: UnderlineTabItem<RepoTabId>[] = [
    {
      id: "code",
      accentClass: accentClass === "per-product" ? "border-strata-teal" : undefined,
      label: (
        <span className="inline-flex items-center gap-1.5">
          <TabIcon path="M5 4.5 2 8l3 3.5M11 4.5 14 8l-3 3.5" />
          <span>Code</span>
        </span>
      ),
    },
    {
      id: "pulls",
      accentClass: accentClass === "per-product" ? "border-accent-review" : undefined,
      label: (
        <span className="inline-flex items-center gap-1.5">
          <TabIcon path="M4 3v10M12 13V7a2 2 0 0 0-2-2H8" />
          <span>Pull Requests</span>
          {showBadges && <Badge variant="review">12</Badge>}
        </span>
      ),
    },
    {
      id: "actions",
      accentClass: accentClass === "per-product" ? "border-accent-run" : undefined,
      label: (
        <span className="inline-flex items-center gap-1.5">
          <TabIcon path="M5 3.5 13 8l-8 4.5v-9Z" />
          <span>Runs</span>
          {showBadges && <Badge variant="run">3</Badge>}
        </span>
      ),
    },
    {
      id: "gate",
      accentClass: accentClass === "per-product" ? "border-accent-gate" : undefined,
      label: (
        <span className="inline-flex items-center gap-1.5">
          <TabIcon path="M3 8h10M8 3v10" />
          <span>Merge Queue</span>
          {showBadges && <Badge variant="gate">2</Badge>}
        </span>
      ),
    },
  ];

  return (
    <div className="space-y-4">
      <ControlBar label="UnderlineTabs controls">
        <ControlSelect<"tablist" | "nav">
          label="Variant"
          value={variant}
          onChange={setVariant}
          options={[
            { value: "tablist", label: "tablist" },
            { value: "nav", label: "nav" },
          ]}
        />
        <ControlSelect
          label="Accent"
          value={accentClass}
          onChange={setAccentClass}
          options={[
            { value: "border-strata-teal", label: "Core (teal)" },
            { value: "border-accent-review", label: "Review (blue)" },
            { value: "border-accent-run", label: "Run (terracotta)" },
            { value: "per-product", label: "Per-product" },
          ]}
        />
        <ControlToggle label="Full width" checked={fullWidth} onChange={setFullWidth} />
        <ControlToggle label="Show badges" checked={showBadges} onChange={setShowBadges} />
      </ControlBar>

      <PreviewStage className="space-y-3">
        <UnderlineTabs
          ariaLabel="Repository sections"
          items={items}
          activeId={activeId}
          onSelect={(id) => setActiveId(id)}
          variant={variant}
          fullWidth={fullWidth}
          accentClass={accentClass === "per-product" ? "border-strata-teal" : accentClass}
        />
        <p className="font-mono text-xs text-text-muted">Active tab: {activeId}</p>
      </PreviewStage>
    </div>
  );
}

function DropdownMenuStory() {
  const [align, setAlign] = useState<"left" | "right">("left");
  const [includeDisabled, setIncludeDisabled] = useState(true);
  const [lastAction, setLastAction] = useState<string>("None yet");

  const items: DropdownMenuItem[] = [
    {
      id: "edit",
      label: "Edit branch rules",
      icon: <span aria-hidden="true">✎</span>,
      onSelect: () => setLastAction("Edit branch rules"),
    },
    {
      id: "copy-sha",
      label: "Copy commit SHA",
      icon: <span aria-hidden="true">⧉</span>,
      onSelect: () => setLastAction("Copy commit SHA"),
    },
    {
      id: "archive",
      label: "Archive repository",
      icon: <span aria-hidden="true">⌸</span>,
      disabled: includeDisabled,
      onSelect: () => setLastAction("Archive repository"),
    },
    {
      id: "delete",
      label: "Delete branch",
      icon: <span aria-hidden="true">✕</span>,
      danger: true,
      onSelect: () => setLastAction("Delete branch (danger)"),
    },
  ];

  return (
    <div className="space-y-4">
      <ControlBar label="DropdownMenu controls">
        <ControlSelect<"left" | "right">
          label="Align"
          value={align}
          onChange={setAlign}
          options={[
            { value: "left", label: "left" },
            { value: "right", label: "right" },
          ]}
        />
        <ControlToggle
          label="Disable archive item"
          checked={includeDisabled}
          onChange={setIncludeDisabled}
        />
      </ControlBar>

      <PreviewStage className="min-h-48 space-y-4">
        <div className={align === "right" ? "flex justify-end" : "flex justify-start"}>
          <DropdownMenu
            ariaLabel="Branch actions"
            align={align}
            widthClass="w-52"
            trigger={
              <Button size="sm" variant="ghost">
                Actions ▾
              </Button>
            }
            items={items}
          />
        </div>
        <div className="flex items-center gap-2 text-xs text-text-muted">
          <span>Last selected:</span>
          <Badge variant="neutral">{lastAction}</Badge>
        </div>
      </PreviewStage>
    </div>
  );
}

function ModalDialogStory() {
  const [open, setOpen] = useState(false);
  const [size, setSize] = useState<ModalDialogSize>("md");
  const [titleVariant, setTitleVariant] = useState<ModalDialogTitleVariant>("default");
  const [placement, setPlacement] = useState<ModalDialogPlacement>("center");
  const [showFooter, setShowFooter] = useState(true);
  const [lastResult, setLastResult] = useState("Closed");

  return (
    <div className="space-y-4">
      <ControlBar label="ModalDialog controls">
        <ControlSelect<ModalDialogSize>
          label="Size"
          value={size}
          onChange={setSize}
          options={[
            { value: "sm", label: "sm (28rem)" },
            { value: "md", label: "md (32rem)" },
            { value: "lg", label: "lg (48rem)" },
          ]}
        />
        <ControlSelect<ModalDialogTitleVariant>
          label="Title variant"
          value={titleVariant}
          onChange={setTitleVariant}
          options={[
            { value: "default", label: "default" },
            { value: "danger", label: "danger" },
          ]}
        />
        <ControlSelect<ModalDialogPlacement>
          label="Placement"
          value={placement}
          onChange={setPlacement}
          options={[
            { value: "center", label: "center" },
            { value: "top", label: "top" },
          ]}
        />
        <ControlToggle label="Show footer" checked={showFooter} onChange={setShowFooter} />
      </ControlBar>

      <PreviewStage className="flex flex-wrap items-center gap-3">
        <Button
          variant={titleVariant === "danger" ? "danger" : "primary"}
          size="md"
          onClick={() => setOpen(true)}
        >
          Open ModalDialog
        </Button>
        <Badge variant="neutral">{lastResult}</Badge>

        <ModalDialog
          open={open}
          onClose={() => {
            setOpen(false);
            setLastResult("Dismissed");
          }}
          title={titleVariant === "danger" ? "Delete protected branch" : "Configure merge queue"}
          titleVariant={titleVariant}
          size={size}
          placement={placement}
          footer={
            showFooter ? (
              <>
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    setOpen(false);
                    setLastResult("Cancelled");
                  }}
                >
                  Cancel
                </Button>
                <Button
                  size="sm"
                  variant={titleVariant === "danger" ? "danger" : "primary"}
                  onClick={() => {
                    setOpen(false);
                    setLastResult("Confirmed");
                  }}
                >
                  {titleVariant === "danger" ? "Delete branch" : "Save changes"}
                </Button>
              </>
            ) : undefined
          }
        >
          <p className="text-sm text-text-muted">
            Native top-layer <code className="font-mono text-xs text-text-primary">&lt;dialog&gt;</code>{" "}
            with Escape dismissal, backdrop light-dismiss, and scroll containment via{" "}
            <code className="font-mono text-xs text-text-primary">tokens.css</code>.
          </p>
        </ModalDialog>
      </PreviewStage>
    </div>
  );
}

export const NAVIGATION_STORIES: readonly StoryDefinition[] = [
  {
    id: "underline-tabs",
    title: "UnderlineTabs",
    category: "Navigation & Overlays",
    description: "Underline tab bar with icons, count badges, tablist/nav semantics, and product accents.",
    render: UnderlineTabsStory,
  },
  {
    id: "dropdown-menu",
    title: "DropdownMenu",
    category: "Navigation & Overlays",
    description: "Keyboard-navigable action menu with icons, disabled entries, and danger actions.",
    render: DropdownMenuStory,
  },
  {
    id: "modal-dialog",
    title: "ModalDialog",
    category: "Navigation & Overlays",
    description: "Top-layer native dialog with configurable sizes, placement, danger title, and footer actions.",
    render: ModalDialogStory,
  },
];
