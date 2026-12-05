import { useMemo, useState } from "react";
import {
  Badge,
  Button,
  EmptyState,
  ListCard,
  Panel,
  SearchFilterBar,
  SectionHeader,
  SelectMenu,
  type BadgeVariant,
} from "@stravin/ui";
import {
  ControlBar,
  ControlText,
  ControlToggle,
  PreviewStage,
} from "./controls";
import type { StoryDefinition } from "./types";

interface SampleRepo {
  id: string;
  name: string;
  product: BadgeVariant;
  description: string;
  stars: number;
  updatedOrder: number;
  nested?: boolean;
}

const SAMPLE_REPOS: readonly SampleRepo[] = [
  {
    id: "core",
    name: "stravin-dev/core",
    product: "core",
    description: "Distributed Git engine with multi-region replication and packfile streaming.",
    stars: 412,
    updatedOrder: 1,
  },
  {
    id: "platform",
    name: "stravin-dev/platform",
    product: "review",
    description: "Unified Stravin Review, Run, Index, Gate, and Web UI monorepo.",
    stars: 289,
    updatedOrder: 2,
  },
  {
    id: "architecture",
    name: "stravin-dev/architecture",
    product: "index",
    description: "Zensical documentation, ADRs, and product intersection contracts.",
    stars: 145,
    updatedOrder: 3,
    nested: true,
  },
  {
    id: "runner-images",
    name: "stravin-dev/infra/runner-images",
    product: "run",
    description: "Hermetic microVM images for Stravin Run workers.",
    stars: 96,
    updatedOrder: 4,
    nested: true,
  },
];

function ListPrimitivesStory() {
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<"updated" | "name" | "stars">("updated");
  const [includeNested, setIncludeNested] = useState(true);
  const [borderedHeader, setBorderedHeader] = useState(false);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    const rows = SAMPLE_REPOS.filter((repo) => {
      if (!includeNested && repo.nested) return false;
      if (!q) return true;
      return (
        repo.name.toLowerCase().includes(q) ||
        repo.description.toLowerCase().includes(q)
      );
    });
    return [...rows].sort((a, b) => {
      if (sort === "name") return a.name.localeCompare(b.name);
      if (sort === "stars") return b.stars - a.stars;
      return a.updatedOrder - b.updatedOrder;
    });
  }, [includeNested, query, sort]);

  return (
    <div className="space-y-4">
      <ControlBar label="ListPrimitives controls">
        <ControlToggle
          label="Include nested repos"
          checked={includeNested}
          onChange={setIncludeNested}
        />
        <ControlToggle
          label="Bordered section header"
          checked={borderedHeader}
          onChange={setBorderedHeader}
        />
      </ControlBar>

      <PreviewStage className="space-y-3">
        <SectionHeader
          title="Repositories"
          bordered={borderedHeader}
          badge={<Badge variant="neutral">{filtered.length}</Badge>}
          actions={
            <Button size="sm" variant="primary" onClick={() => setQuery("")}>
              New repository
            </Button>
          }
        />

        <SearchFilterBar
          value={query}
          onChange={setQuery}
          placeholder="Find a repository…"
          ariaLabel="Find a repository"
          rightSlot={
            <SelectMenu
              ariaLabel="Sort repositories"
              prefix="Sort"
              value={sort}
              onChange={(next) => setSort(next as "updated" | "name" | "stars")}
              options={[
                { value: "updated", label: "Recently updated" },
                { value: "name", label: "Name" },
                { value: "stars", label: "Most starred" },
              ]}
            />
          }
        />

        <ListCard
          ariaLabel="Repository list"
          headerLeft={
            <span className="text-xs font-medium text-text-muted">
              Showing {filtered.length} of {SAMPLE_REPOS.length} repositories
            </span>
          }
          headerRight={
            <Badge variant={includeNested ? "core" : "neutral"}>
              {includeNested ? "Nested: On" : "Nested: Off"}
            </Badge>
          }
        >
          {filtered.length === 0 ? (
            <div className="p-4">
              <EmptyState
                title="No matching repositories"
                description="Try clearing your search query or enabling nested sub-organization repositories."
                action={
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setQuery("");
                      setIncludeNested(true);
                    }}
                  >
                    Reset filters
                  </Button>
                }
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {filtered.map((repo) => (
                <li
                  key={repo.id}
                  className="flex flex-wrap items-center justify-between gap-2 px-4 py-3"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="min-w-0 break-words font-display text-sm font-semibold text-link">
                        {repo.name}
                      </span>
                      <Badge variant={repo.product}>{repo.product}</Badge>
                    </div>
                    <p className="mt-0.5 break-words text-xs text-text-muted">{repo.description}</p>
                  </div>
                  <span className="shrink-0 font-mono text-xs text-text-muted">★ {repo.stars}</span>
                </li>
              ))}
            </ul>
          )}
        </ListCard>
      </PreviewStage>
    </div>
  );
}

function PanelEmptyStateStory() {
  const [title, setTitle] = useState("Webhook Deliveries");
  const [showDescription, setShowDescription] = useState(true);
  const [showActions, setShowActions] = useState(true);
  const [showEmpty, setShowEmpty] = useState(true);

  return (
    <div className="space-y-4">
      <ControlBar label="Panel and EmptyState controls">
        <ControlText label="Title" value={title} onChange={setTitle} widthClass="w-36" />
        <ControlToggle
          label="Show description"
          checked={showDescription}
          onChange={setShowDescription}
        />
        <ControlToggle label="Show actions" checked={showActions} onChange={setShowActions} />
        <ControlToggle label="Empty state" checked={showEmpty} onChange={setShowEmpty} />
      </ControlBar>

      <PreviewStage>
        <Panel
          title={title || "Panel title"}
          description={
            showDescription
              ? "Recent outbound HMAC-signed webhook events for this repository."
              : undefined
          }
          actions={
            showActions ? (
              <Button size="sm" variant="primary" onClick={() => setShowEmpty((prev) => !prev)}>
                {showEmpty ? "Simulate delivery" : "Clear deliveries"}
              </Button>
            ) : undefined
          }
        >
          {showEmpty ? (
            <EmptyState
              title="No webhook deliveries yet"
              description="Push a commit or open a pull request to trigger your first delivery."
              action={
                <Button size="sm" variant="secondary" onClick={() => setShowEmpty(false)}>
                  Send test ping
                </Button>
              }
            />
          ) : (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border-subtle bg-canvas px-3 py-2 text-xs">
              <span className="min-w-0 break-words font-mono text-text-primary">ping · 200 OK · 42ms</span>
              <Badge variant="success">Delivered</Badge>
            </div>
          )}
        </Panel>
      </PreviewStage>
    </div>
  );
}

export const DATA_LIST_STORIES: readonly StoryDefinition[] = [
  {
    id: "list-primitives",
    title: "SectionHeader, SearchFilterBar & ListCard",
    category: "Data & Lists",
    description: "Canonical list-view composition with live search filtering, sort menu, and nested toggle.",
    supportsViewport: true,
    render: ListPrimitivesStory,
  },
  {
    id: "panel-empty-state",
    title: "Panel & EmptyState",
    category: "Data & Lists",
    description: "Standard bordered surface container paired with dashed zero-state placeholder.",
    render: PanelEmptyStateStory,
  },
];
