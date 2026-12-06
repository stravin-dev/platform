import { useState } from "react";
import {
  Badge,
  Button,
  FilterSidebar,
  Panel,
  SelectMenu,
  SettingsShellLayout,
  TwoColumnFilterLayout,
  type FilterSidebarGroup,
  type SettingsNavSection,
} from "@stravin/ui";
import { ControlBar, ControlToggle, PreviewStage } from "./controls";
import type { StoryDefinition } from "./types";

const FILTER_GROUPS: FilterSidebarGroup[] = [
  {
    label: "Inbox",
    items: [
      { id: "unread", label: "Unread", count: 6 },
      { id: "mentions", label: "Mentions", count: 2 },
      { id: "review-requested", label: "Review requested", count: 4 },
    ],
  },
  {
    label: "Products",
    items: [
      { id: "review", label: "Stravin Review", count: 9 },
      { id: "run", label: "Stravin Run", count: 3 },
      { id: "gate", label: "Stravin Gate", count: 1 },
    ],
  },
];

const FILTER_DESCRIPTIONS: Record<string, { title: string; items: string[] }> = {
  unread: {
    title: "Unread notifications",
    items: [
      "PR #404 merged: extract shared ListPrimitives into @stravin/ui",
      "Run #1829 passed on stravin-dev/platform (main)",
      "Mentioned by @alice in stravin-dev/core#98",
    ],
  },
  mentions: {
    title: "Direct mentions",
    items: [
      "@alice asked for feedback on packfile streaming benchmarks",
      "@bob tagged you in Design Guide Wave 3A",
    ],
  },
  "review-requested": {
    title: "Reviews requested from you",
    items: [
      "feat(gate): speculative batch rebase cancellation (#409)",
      "fix(index): incremental symbol hover cache invalidation (#411)",
    ],
  },
  review: {
    title: "Stravin Review activity",
    items: ["PR #404 approved by 2 reviewers", "PR #401 merged into main"],
  },
  run: {
    title: "Stravin Run pipelines",
    items: ["Web Typecheck & Build · 1m 14s · green", "Go Test, Lint & Build · 2m 08s · green"],
  },
  gate: {
    title: "Stravin Gate merge queue",
    items: ["Batch #48 queued with 2 PRs — speculative CI green"],
  },
};

function TwoColumnFilterLayoutStory() {
  const [activeId, setActiveId] = useState("unread");
  const [showFooter, setShowFooter] = useState(true);

  const current = FILTER_DESCRIPTIONS[activeId] ?? FILTER_DESCRIPTIONS.unread!;

  return (
    <div className="space-y-4">
      <ControlBar label="TwoColumnFilterLayout controls">
        <ControlToggle label="Show sidebar footer" checked={showFooter} onChange={setShowFooter} />
      </ControlBar>

      <PreviewStage>
        <TwoColumnFilterLayout
          ariaLabel="Notifications layout"
          sidebar={
            <FilterSidebar
              ariaLabel="Notification filters"
              groups={FILTER_GROUPS}
              activeId={activeId}
              onSelect={setActiveId}
              footer={
                showFooter ? (
                  <div className="border-t border-border-subtle pt-3">
                    <Button
                      size="sm"
                      variant="ghost"
                      className="w-full"
                      onClick={() => setActiveId("unread")}
                    >
                      Reset to Unread
                    </Button>
                  </div>
                ) : undefined
              }
            />
          }
        >
          <Panel
            title={current.title}
            actions={<Badge variant="core">{current.items.length} items</Badge>}
          >
            <ul className="space-y-2 text-xs text-text-primary">
              {current.items.map((item) => (
                <li
                  key={item}
                  className="break-words rounded-md border border-border-subtle bg-canvas px-3 py-2"
                >
                  {item}
                </li>
              ))}
            </ul>
          </Panel>
        </TwoColumnFilterLayout>
      </PreviewStage>
    </div>
  );
}

const SETTINGS_SECTIONS: SettingsNavSection[] = [
  {
    id: "general",
    group: "Repository",
    label: "General",
    description: "Repository name, visibility, and default branch settings.",
  },
  {
    id: "branches",
    group: "Repository",
    label: "Branch Protection",
    description: "Required reviews, signed commits, and Stravin Gate merge queue rules.",
  },
  {
    id: "webhooks",
    group: "Integrations",
    label: "Webhooks",
    description: "Manage outbound HTTP event endpoints and delivery retries.",
  },
  {
    id: "keys",
    group: "Security",
    label: "Deploy Keys",
    description: "Read-only or write-enabled SSH keys scoped to this repository.",
  },
];

function SettingsShellLayoutStory() {
  const [activeSection, setActiveSection] = useState("general");
  const [showStatus, setShowStatus] = useState(false);
  const [showError, setShowError] = useState(false);
  const [repoName, setRepoName] = useState("platform");
  const [visibility, setVisibility] = useState("public");

  return (
    <div className="space-y-4">
      <ControlBar label="SettingsShellLayout controls">
        <ControlToggle label="Show success banner" checked={showStatus} onChange={setShowStatus} />
        <ControlToggle label="Show error banner" checked={showError} onChange={setShowError} />
      </ControlBar>

      <PreviewStage>
        <SettingsShellLayout
          drawerTitle="Repository Settings"
          sections={SETTINGS_SECTIONS}
          activeSection={activeSection}
          onSelectSection={setActiveSection}
          headerBadges={<Badge variant="core">stravin-dev/platform</Badge>}
          mobileBadge={<Badge variant="neutral">Admin</Badge>}
          statusMessage={showStatus ? "Settings saved and propagated to all regions." : null}
          error={showError ? "Could not update branch policy: merge queue requires at least 1 check." : null}
        >
          <Panel
            title={`Active section: ${activeSection}`}
            description="Single-column settings forms cap at max-w-xl (576px) inside the fluid pane; wide tables and lists stay fluid. Switch to Mobile (390px) or Tablet (768px) to test the collapsible section overlay."
          >
            <form
              onSubmit={(e) => {
                e.preventDefault();
                setShowError(false);
                setShowStatus(true);
              }}
              className="max-w-xl space-y-4"
            >
              <div>
                <label
                  htmlFor="story-settings-repo-name"
                  className="block text-xs font-semibold text-text-primary"
                >
                  Repository name
                </label>
                <input
                  id="story-settings-repo-name"
                  type="text"
                  value={repoName}
                  onChange={(e) => setRepoName(e.target.value)}
                  className="mt-1.5 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                />
              </div>
              <div>
                <label
                  htmlFor="story-settings-visibility"
                  className="block text-xs font-semibold text-text-primary"
                >
                  Visibility
                </label>
                <SelectMenu
                  id="story-settings-visibility"
                  value={visibility}
                  options={[
                    { value: "public", label: "Public — visible to everyone" },
                    { value: "private", label: "Private — authorized members only" },
                  ]}
                  onChange={setVisibility}
                  ariaLabel="Visibility"
                  fullWidth
                  className="mt-1.5"
                />
              </div>
              <Button type="submit" size="sm" variant="primary">
                Save changes
              </Button>
            </form>
          </Panel>
        </SettingsShellLayout>
      </PreviewStage>
    </div>
  );
}

export const LAYOUT_STORIES: readonly StoryDefinition[] = [
  {
    id: "two-column-filter-layout",
    title: "TwoColumnFilterLayout & FilterSidebar",
    category: "Layouts",
    description: "220px filter rail paired with fluid main content pane; collapses to a full overlay below 896px.",
    supportsViewport: true,
    render: TwoColumnFilterLayoutStory,
  },
  {
    id: "settings-shell-layout",
    title: "SettingsShellLayout",
    category: "Layouts",
    description: "Grouped sidebar navigation, collapsible section overlay below 896px, header badges, alert banners, and max-w-xl single-column settings forms.",
    supportsViewport: true,
    render: SettingsShellLayoutStory,
  },
];
