import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  isValidThemeMessage,
  observeAutoHeight,
  parsePlaygroundParams,
} from "./bridge";
import { PlaygroundApp } from "./PlaygroundApp";
import { STORIES, getStoryById } from "./stories/registry";

const EXPECTED_STORY_IDS = [
  "brand-colors",
  "typography-spacing",
  "stravin-mark",
  "button",
  "badge",
  "avatar",
  "alert-banner",
  "copy-button",
  "markdown-alert",
  "conventional-title",
  "select-menu",
  "underline-tabs",
  "dropdown-menu",
  "modal-dialog",
  "list-primitives",
  "panel-empty-state",
  "two-column-filter-layout",
  "settings-shell-layout",
] as const;

afterEach(() => {
  document.documentElement.removeAttribute("data-theme");
  vi.restoreAllMocks();
});

describe("@stravin/design-system registry", () => {
  it("registers all expected stories with unique IDs", () => {
    const ids = STORIES.map((s) => s.id);
    expect(new Set(ids).size).toBe(ids.length);
    for (const id of EXPECTED_STORY_IDS) {
      expect(getStoryById(id)).toBeDefined();
    }
  });

  it.each(STORIES.map((s) => [s.id, s] as const))(
    "renders story '%s' cleanly in both dark and light themes",
    (storyId) => {
      for (const theme of ["dark", "light"] as const) {
        const { unmount } = render(
          <PlaygroundApp initialSearch={`?story=${storyId}&embed=1&theme=${theme}`} />,
        );
        const root = screen.getByTestId("playground-embed-root");
        expect(root).toHaveAttribute("data-story-id", storyId);
        expect(root).toHaveAttribute("data-theme", theme);
        expect(document.documentElement.getAttribute("data-theme")).toBe(theme);
        expect(screen.queryByLabelText("Design system catalog")).not.toBeInTheDocument();
        unmount();
      }
    },
  );
});

describe("@stravin/design-system bridge and modes", () => {
  it("parses query parameters and rejects untrusted theme values", () => {
    expect(parsePlaygroundParams("?story=button&embed=1&theme=light")).toEqual({
      storyId: "button",
      embed: true,
      theme: "light",
    });
    expect(parsePlaygroundParams("?story=badge&theme=malicious")).toEqual({
      storyId: "badge",
      embed: false,
      theme: null,
    });
  });

  it("validates postMessage theme payloads strictly", () => {
    expect(isValidThemeMessage({ type: "stravin-story:theme", theme: "dark" })).toBe(true);
    expect(isValidThemeMessage({ type: "stravin-story:theme", theme: "light" })).toBe(true);
    expect(isValidThemeMessage({ type: "stravin-story:theme", theme: "sepia" })).toBe(false);
    expect(isValidThemeMessage({ type: "other", theme: "dark" })).toBe(false);
    expect(isValidThemeMessage(null)).toBe(false);
    expect(isValidThemeMessage("stravin-story:theme")).toBe(false);
  });

  it("syncs theme live when receiving a valid stravin-story:theme postMessage", () => {
    render(<PlaygroundApp initialSearch="?story=button&embed=1&theme=dark" />);
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");

    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: window.location.origin,
          data: { type: "stravin-story:theme", theme: "light" },
        }),
      );
    });
    expect(document.documentElement.getAttribute("data-theme")).toBe("light");

    // Untrusted origin is ignored.
    act(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: "https://evil.example",
          data: { type: "stravin-story:theme", theme: "dark" },
        }),
      );
    });
    expect(document.documentElement.getAttribute("data-theme")).toBe("light");
  });

  it("renders standalone catalog sidebar and switches stories & viewports", () => {
    render(<PlaygroundApp initialSearch="?story=button" />);
    expect(screen.getByTestId("playground-catalog-root")).toBeInTheDocument();
    expect(screen.getByLabelText("Design system catalog")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "SettingsShellLayout" }));
    expect(screen.getByTestId("playground-catalog-root")).toHaveAttribute(
      "data-story-id",
      "settings-shell-layout",
    );

    const mobileButton = screen.getByRole("button", { name: "Mobile 390px" });
    fireEvent.click(mobileButton);
    expect(screen.getByTestId("story-viewport-frame")).toHaveAttribute(
      "data-viewport",
      "mobile",
    );
  });

  it("emits stravin-story:resize messages when embedded inside a parent frame", () => {
    const postMessage = vi.fn();
    const originalParent = window.parent;
    Object.defineProperty(window, "parent", {
      configurable: true,
      value: { postMessage },
    });

    const el = document.createElement("div");
    Object.defineProperty(el, "scrollHeight", { configurable: true, value: 420 });
    const cleanup = observeAutoHeight(el, "button");

    expect(postMessage).toHaveBeenCalledWith(
      { type: "stravin-story:resize", story: "button", height: 420 },
      "*",
    );

    cleanup();
    Object.defineProperty(window, "parent", {
      configurable: true,
      value: originalParent,
    });
  });
});
