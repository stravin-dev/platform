import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

vi.mock("@pierre/diffs/react", () => ({
  Virtualizer: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="pierre-virtualizer">{children}</div>
  ),
  PatchDiff: ({
    patch,
    options,
  }: {
    patch: string;
    options?: {
      diffStyle?: string;
      themeType?: string;
      theme?: string | { dark?: string; light?: string };
      disableFileHeader?: boolean;
    };
  }) => (
    <div
      data-testid="pierre-patch-diff"
      data-diff-style={options?.diffStyle ?? ""}
      data-theme-type={options?.themeType ?? ""}
      data-theme-dark={
        typeof options?.theme === "object" ? (options.theme?.dark ?? "") : (options?.theme ?? "")
      }
      data-theme-light={
        typeof options?.theme === "object" ? (options.theme?.light ?? "") : (options?.theme ?? "")
      }
    >
      <pre>{patch}</pre>
    </div>
  ),
}));

import { ThemeProvider, useTheme } from "@stravin/ui";
import { CodeDiffRenderer } from "./CodeDiffRenderer";
import { ImageDiffRenderer } from "./ImageDiffRenderer";
import type { DiffFileDescriptor } from "./registry";

const SAMPLE_CODE_FILE: DiffFileDescriptor = {
  path: "web/packages/review/src/diff/CodeDiffRenderer.tsx",
  changeKind: "modify",
  mimeType: "text/plain",
  extension: "tsx",
  isBinary: false,
  oldSizeBytes: 120,
  newSizeBytes: 140,
  additions: 1,
  deletions: 1,
  hunks: [
    {
      oldStart: 1,
      oldLines: 2,
      newStart: 1,
      newLines: 2,
      header: "@@ -1,2 +1,2 @@",
      lines: [" const a = 1;", "-const b = 'dark';", "+const b = resolvedTheme;"],
    },
  ],
};

function ThemeSwitchHarness() {
  const { setPreference } = useTheme();
  return (
    <>
      <button type="button" onClick={() => setPreference("light")}>
        Switch to light
      </button>
      <button type="button" onClick={() => setPreference("dark")}>
        Switch to dark
      </button>
      <CodeDiffRenderer
        file={SAMPLE_CODE_FILE}
        viewMode="split"
        blobUrl={(oid) => `/blobs/${oid}`}
        onComment={vi.fn()}
      />
    </>
  );
}

describe("CodeDiffRenderer theme synchronization (#135)", () => {
  it("passes themeType='light' and matching light/dark theme config in light mode", () => {
    render(
      <ThemeProvider defaultPreference="light">
        <CodeDiffRenderer
          file={SAMPLE_CODE_FILE}
          viewMode="split"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const container = screen.getByTestId("code-diff-renderer");
    const patchDiff = screen.getByTestId("pierre-patch-diff");

    expect(container).toHaveAttribute("data-theme", "light");
    expect(container.style.colorScheme).toBe("light");
    expect(patchDiff).toHaveAttribute("data-theme-type", "light");
    expect(patchDiff).toHaveAttribute("data-theme-light", "pierre-light");
    expect(patchDiff).toHaveAttribute("data-theme-dark", "pierre-dark");
  });

  it("passes themeType='dark' and matching light/dark theme config in dark mode", () => {
    render(
      <ThemeProvider defaultPreference="dark">
        <CodeDiffRenderer
          file={SAMPLE_CODE_FILE}
          viewMode="unified"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={vi.fn()}
        />
      </ThemeProvider>,
    );

    const container = screen.getByTestId("code-diff-renderer");
    const patchDiff = screen.getByTestId("pierre-patch-diff");

    expect(container).toHaveAttribute("data-theme", "dark");
    expect(container.style.colorScheme).toBe("dark");
    expect(patchDiff).toHaveAttribute("data-theme-type", "dark");
    expect(patchDiff).toHaveAttribute("data-diff-style", "unified");
    expect(patchDiff).toHaveAttribute("data-theme-light", "pierre-light");
    expect(patchDiff).toHaveAttribute("data-theme-dark", "pierre-dark");
  });

  it("updates PatchDiff themeType live when ThemeProvider switches between dark and light", () => {
    render(
      <ThemeProvider defaultPreference="dark">
        <ThemeSwitchHarness />
      </ThemeProvider>,
    );

    expect(screen.getByTestId("pierre-patch-diff")).toHaveAttribute("data-theme-type", "dark");

    fireEvent.click(screen.getByRole("button", { name: "Switch to light" }));
    expect(screen.getByTestId("pierre-patch-diff")).toHaveAttribute("data-theme-type", "light");
    expect(screen.getByTestId("code-diff-renderer")).toHaveAttribute("data-theme", "light");

    fireEvent.click(screen.getByRole("button", { name: "Switch to dark" }));
    expect(screen.getByTestId("pierre-patch-diff")).toHaveAttribute("data-theme-type", "dark");
    expect(screen.getByTestId("code-diff-renderer")).toHaveAttribute("data-theme", "dark");
  });
});

describe("ImageDiffRenderer semantic theme tokens (#135)", () => {
  it("uses semantic accent-fg and link tokens instead of dark-only accent classes", () => {
    const imageFile: DiffFileDescriptor = {
      path: "assets/logo.png",
      changeKind: "modify",
      mimeType: "image/png",
      extension: "png",
      isBinary: true,
      oldBlobOid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      newBlobOid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      oldSizeBytes: 1024,
      newSizeBytes: 2048,
      hunks: [],
    };

    render(
      <ImageDiffRenderer
        file={imageFile}
        viewMode="2-up"
        blobUrl={(oid) => `/blobs/${oid}`}
        onComment={vi.fn()}
      />,
    );

    const beforeLabel = screen.getByText("Before");
    const afterLabel = screen.getByText("After");

    expect(beforeLabel).toHaveClass("text-accent-fg");
    expect(beforeLabel).not.toHaveClass("text-rivet-terracotta");
    expect(afterLabel).toHaveClass("text-link");
    expect(afterLabel).not.toHaveClass("text-glacier-mint");
  });
});
