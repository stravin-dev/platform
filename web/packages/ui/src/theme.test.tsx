import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import {
  THEME_STORAGE_KEY,
  ThemeProvider,
  ThemeToggle,
  initTheme,
  useTheme,
} from "./theme";

function createMatchMediaMock(initialDark: boolean) {
  let matches = initialDark;
  const listeners = new Set<(event: MediaQueryListEvent) => void>();

  const mql = {
    get matches() {
      return matches;
    },
    media: "(prefers-color-scheme: dark)",
    onchange: null,
    addEventListener: vi.fn((_type: string, cb: (e: MediaQueryListEvent) => void) => {
      listeners.add(cb);
    }),
    removeEventListener: vi.fn((_type: string, cb: (e: MediaQueryListEvent) => void) => {
      listeners.delete(cb);
    }),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  };

  return {
    mql,
    setDark(nextDark: boolean) {
      matches = nextDark;
      const event = { matches: nextDark, media: mql.media } as MediaQueryListEvent;
      for (const cb of listeners) {
        cb(event);
      }
    },
  };
}

function ThemeStatusProbe() {
  const { preference, resolvedTheme } = useTheme();
  return (
    <output data-testid="theme-probe">
      {preference}:{resolvedTheme}
    </output>
  );
}

describe("ThemeProvider and ThemeToggle (#57)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    document.documentElement.removeAttribute("data-theme");
    document.documentElement.style.colorScheme = "";
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("cycles system -> light -> dark -> system with Zensical labels, icons, persistence, and data-theme", () => {
    const media = createMatchMediaMock(true);
    vi.stubGlobal(
      "matchMedia",
      vi.fn(() => media.mql),
    );

    render(
      <ThemeProvider>
        <ThemeToggle />
        <ThemeStatusProbe />
      </ThemeProvider>,
    );

    // Default: system (prefers dark -> resolved dark)
    expect(screen.getByTestId("theme-probe")).toHaveTextContent("system:dark");
    expect(document.documentElement).toHaveAttribute("data-theme", "dark");
    const systemBtn = screen.getByRole("button", { name: "Switch to light mode" });
    expect(systemBtn).toHaveAttribute("title", "Switch to light mode");
    expect(systemBtn.querySelector('[data-theme-icon="sun-moon"]')).toBeInTheDocument();

    // Click 1: system -> light
    fireEvent.click(systemBtn);
    expect(screen.getByTestId("theme-probe")).toHaveTextContent("light:light");
    expect(document.documentElement).toHaveAttribute("data-theme", "light");
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe("light");
    const lightBtn = screen.getByRole("button", { name: "Switch to dark mode" });
    expect(lightBtn).toHaveAttribute("title", "Switch to dark mode");
    expect(lightBtn.querySelector('[data-theme-icon="sun"]')).toBeInTheDocument();

    // Click 2: light -> dark
    fireEvent.click(lightBtn);
    expect(screen.getByTestId("theme-probe")).toHaveTextContent("dark:dark");
    expect(document.documentElement).toHaveAttribute("data-theme", "dark");
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe("dark");
    const darkBtn = screen.getByRole("button", {
      name: "Switch to system preference",
    });
    expect(darkBtn).toHaveAttribute("title", "Switch to system preference");
    expect(darkBtn.querySelector('[data-theme-icon="moon"]')).toBeInTheDocument();

    // Click 3: dark -> system
    fireEvent.click(darkBtn);
    expect(screen.getByTestId("theme-probe")).toHaveTextContent("system:dark");
    expect(window.localStorage.getItem(THEME_STORAGE_KEY)).toBe("system");
  });

  it("responds to prefers-color-scheme changes live when in system mode", () => {
    const media = createMatchMediaMock(false);
    vi.stubGlobal(
      "matchMedia",
      vi.fn(() => media.mql),
    );

    render(
      <ThemeProvider>
        <ThemeStatusProbe />
      </ThemeProvider>,
    );

    expect(screen.getByTestId("theme-probe")).toHaveTextContent("system:light");
    expect(document.documentElement).toHaveAttribute("data-theme", "light");

    act(() => {
      media.setDark(true);
    });

    expect(screen.getByTestId("theme-probe")).toHaveTextContent("system:dark");
    expect(document.documentElement).toHaveAttribute("data-theme", "dark");
  });

  it("restores persisted theme preference via initTheme and ThemeProvider", () => {
    const media = createMatchMediaMock(true);
    vi.stubGlobal(
      "matchMedia",
      vi.fn(() => media.mql),
    );
    window.localStorage.setItem(THEME_STORAGE_KEY, "light");

    const init = initTheme();
    expect(init).toEqual({ preference: "light", resolvedTheme: "light" });
    expect(document.documentElement).toHaveAttribute("data-theme", "light");

    render(
      <ThemeProvider>
        <ThemeToggle />
        <ThemeStatusProbe />
      </ThemeProvider>,
    );

    expect(screen.getByTestId("theme-probe")).toHaveTextContent("light:light");
    expect(
      screen.getByRole("button", { name: "Switch to dark mode" }),
    ).toBeInTheDocument();
  });
});
