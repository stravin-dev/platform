import { applyThemeToDocument, type ResolvedTheme } from "@stravin/ui";

export type PlaygroundTheme = ResolvedTheme;

export interface PlaygroundQueryParams {
  storyId: string | null;
  embed: boolean;
  theme: PlaygroundTheme | null;
}

export interface ThemeSyncMessage {
  type: "stravin-story:theme";
  theme: PlaygroundTheme;
}

export interface ResizeSyncMessage {
  type: "stravin-story:resize";
  story: string;
  height: number;
}

export function isPlaygroundTheme(value: unknown): value is PlaygroundTheme {
  return value === "light" || value === "dark";
}

export function parsePlaygroundParams(search: string): PlaygroundQueryParams {
  const params = new URLSearchParams(search);
  const rawStory = params.get("story")?.trim() ?? "";
  const rawEmbed = params.get("embed")?.trim().toLowerCase() ?? "";
  const rawTheme = params.get("theme")?.trim().toLowerCase() ?? "";

  return {
    storyId: rawStory || null,
    embed: rawEmbed === "1" || rawEmbed === "true",
    theme: isPlaygroundTheme(rawTheme) ? rawTheme : null,
  };
}

export function applyPlaygroundTheme(theme: PlaygroundTheme): void {
  applyThemeToDocument(theme);
}

export function isValidThemeMessage(data: unknown): data is ThemeSyncMessage {
  if (typeof data !== "object" || data === null) {
    return false;
  }
  const candidate = data as Record<string, unknown>;
  return (
    candidate.type === "stravin-story:theme" &&
    typeof candidate.theme === "string" &&
    isPlaygroundTheme(candidate.theme)
  );
}

function isAllowedMessageOrigin(origin: string): boolean {
  if (typeof window === "undefined") {
    return false;
  }
  if (origin === window.location.origin) {
    return true;
  }
  try {
    const parsed = new URL(origin);
    return (
      (parsed.protocol === "http:" || parsed.protocol === "https:") &&
      (parsed.hostname === "localhost" || parsed.hostname === "127.0.0.1")
    );
  } catch {
    return false;
  }
}

export function subscribeParentTheme(
  onTheme: (theme: PlaygroundTheme) => void,
): () => void {
  if (typeof window === "undefined") {
    return () => {};
  }

  const handleMessage = (event: MessageEvent) => {
    if (!isAllowedMessageOrigin(event.origin)) {
      return;
    }
    if (!isValidThemeMessage(event.data)) {
      return;
    }
    onTheme(event.data.theme);
  };

  window.addEventListener("message", handleMessage);
  return () => {
    window.removeEventListener("message", handleMessage);
  };
}

export function postResizeMessage(story: string, height: number): void {
  if (typeof window === "undefined" || window.parent === window) {
    return;
  }
  const safeHeight = Math.max(0, Math.ceil(height));
  const payload: ResizeSyncMessage = {
    type: "stravin-story:resize",
    story,
    height: safeHeight,
  };
  window.parent.postMessage(payload, "*");
}

export function observeAutoHeight(
  element: HTMLElement | null,
  storyId: string,
): () => void {
  if (!element || typeof window === "undefined") {
    return () => {};
  }

  let lastHeight = -1;
  const emit = () => {
    const measured = Math.ceil(
      Math.max(element.scrollHeight, element.getBoundingClientRect().height),
    );
    if (measured > 0 && measured !== lastHeight) {
      lastHeight = measured;
      postResizeMessage(storyId, measured);
    }
  };

  emit();

  if (typeof ResizeObserver === "undefined") {
    return () => {};
  }

  const observer = new ResizeObserver(() => {
    emit();
  });
  observer.observe(element);
  return () => {
    observer.disconnect();
  };
}
