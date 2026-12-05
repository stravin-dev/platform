import { DATA_LIST_STORIES } from "./dataLists";
import { FOUNDATION_STORIES } from "./foundations";
import { LAYOUT_STORIES } from "./layouts";
import { NAVIGATION_STORIES } from "./navigation";
import { PRIMITIVE_STORIES } from "./primitives";
import { STORY_CATEGORIES, type StoryCategory, type StoryDefinition } from "./types";

export const STORIES: readonly StoryDefinition[] = [
  ...FOUNDATION_STORIES,
  ...PRIMITIVE_STORIES,
  ...NAVIGATION_STORIES,
  ...DATA_LIST_STORIES,
  ...LAYOUT_STORIES,
];

const STORY_MAP = new Map<string, StoryDefinition>(
  STORIES.map((story) => [story.id, story]),
);

export function getStoryById(id: string | null | undefined): StoryDefinition | undefined {
  if (!id) return undefined;
  return STORY_MAP.get(id);
}

export function getStoriesByCategory(): {
  category: StoryCategory;
  stories: StoryDefinition[];
}[] {
  return STORY_CATEGORIES.map((category) => ({
    category,
    stories: STORIES.filter((story) => story.category === category),
  })).filter((group) => group.stories.length > 0);
}
