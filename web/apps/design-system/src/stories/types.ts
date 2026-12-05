import type { ComponentType } from "react";

export type StoryCategory =
  | "Foundations"
  | "Primitives"
  | "Navigation & Overlays"
  | "Data & Lists"
  | "Layouts";

export const STORY_CATEGORIES: readonly StoryCategory[] = [
  "Foundations",
  "Primitives",
  "Navigation & Overlays",
  "Data & Lists",
  "Layouts",
] as const;

export interface StoryRenderProps {
  embed: boolean;
}

export interface StoryDefinition {
  id: string;
  title: string;
  category: StoryCategory;
  description: string;
  supportsViewport?: boolean;
  render: ComponentType<StoryRenderProps>;
}
