import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { AuthModal, StravinMark } from "@stravin/ui";
import indexHtml from "../index.html?raw";
import faviconSvg from "../public/favicon.svg?raw";

const UPPER_BAR_PATH =
  "M 67 6 H 32 L 8 24 V 45 L 40 69 H 60 L 65 65.25 L 24 34.5 L 38 24 H 67 Z";
const LOWER_BAR_PATH =
  "M 40 31 H 60 L 92 55 V 76 L 68 94 H 8 V 76 H 62 L 76 65.5 L 35 34.75 Z";

describe("Branding assets and modal alignment", () => {

  it("links the canonical SVG favicon in index.html and ships public/favicon.svg", () => {
    expect(indexHtml).toContain(
      '<link rel="icon" type="image/svg+xml" href="/favicon.svg" />',
    );
    expect(faviconSvg).toContain(UPPER_BAR_PATH);
    expect(faviconSvg).toContain(LOWER_BAR_PATH);
    expect(faviconSvg).toContain('fill="#E06D53"');
  });

  it("defines calming teal/blue highlights, Clone-matching primary button, and distinct danger tokens (#289)", async () => {
    const fsModule = "node:fs";
    const pathModule = "node:path";
    const { readFileSync } = (await import(/* @vite-ignore */ fsModule)) as {
      readFileSync: (path: string, encoding: string) => string;
    };
    const { resolve } = (await import(/* @vite-ignore */ pathModule)) as {
      resolve: (...segments: string[]) => string;
    };
    const tokensCss = readFileSync(
      resolve("packages/ui/src/tokens.css"),
      "utf8",
    );

    expect(tokensCss).toContain("--color-accent-run: #E06D53;");
    expect(tokensCss).toContain("--color-accent-fg: #64C5B9;");
    expect(tokensCss).toContain("--color-accent-fg-subtle: rgba(42, 157, 143, 0.18);");
    expect(tokensCss).toContain("--color-accent-fg: #1C6E66;");
    expect(tokensCss).toContain("--color-accent-fg-subtle: rgba(28, 110, 102, 0.12);");

    // Light-mode semantic surface/border/text tokens aligned with BRANDING.md / colors.md (#396)
    expect(tokensCss).toContain("--color-surface: #EAE7DF;");
    expect(tokensCss).toContain("--color-border-subtle: #D5D0C5;");
    expect(tokensCss).toContain("--color-text-primary: #14181F;");

    // StravinMark light/dark WCAG AA fill swap tokens (#396)
    expect(tokensCss).toContain("--color-mark-top: #64C5B9;");
    expect(tokensCss).toContain("--color-mark-bottom: #2A9D8F;");
    expect(tokensCss).toContain("--color-mark-top: #2A9D8F;");
    expect(tokensCss).toContain("--color-mark-bottom: #1C6E66;");

    // Semantic status tokens (#396)
    expect(tokensCss).toContain("--color-status-success:");
    expect(tokensCss).toContain("--color-status-warning:");
    expect(tokensCss).toContain("--color-status-danger:");
    expect(tokensCss).toContain("--color-status-info:");
    expect(tokensCss).toContain("--color-status-merged:");

    expect(tokensCss).toContain("--color-danger-fg: #E06D53;");
    expect(tokensCss).toContain("--color-danger-subtle: rgba(224, 109, 83, 0.22);");
    expect(tokensCss).toContain("--color-danger-fg: #B0422A;");
    expect(tokensCss).toContain("--color-danger-subtle: rgba(176, 66, 42, 0.14);");

    expect(tokensCss).toContain("--color-btn-primary-bg: #2A9D8F;");
    expect(tokensCss).toContain("--color-btn-primary-fg: #F7F6F2;");
    expect(tokensCss).toContain("--color-btn-primary-hover-bg: #1C6E66;");
    expect(tokensCss).toContain("--color-btn-primary-hover-fg: #F7F6F2;");
    expect(tokensCss).not.toContain("--color-btn-primary-bg: #E06D53;");
    expect(tokensCss).not.toContain("--color-btn-primary-bg: #B0422A;");
  });

  it("renders the canonical interlocking S geometry in StravinMark", () => {
    const { container } = render(<StravinMark className="h-8 w-8" />);
    const svg = container.querySelector("svg");
    expect(svg).toHaveAttribute("viewBox", "0 0 100 100");
    const paths = Array.from(container.querySelectorAll("path"));
    expect(paths).toHaveLength(2);
    expect(paths[0]).toHaveAttribute("d", UPPER_BAR_PATH);
    expect(paths[0]).toHaveAttribute("fill", "var(--color-mark-top, #64C5B9)");
    expect(paths[1]).toHaveAttribute("d", LOWER_BAR_PATH);
    expect(paths[1]).toHaveAttribute("fill", "var(--color-mark-bottom, #2A9D8F)");
    const rect = container.querySelector("rect");
    expect(rect).toHaveAttribute("x", "74");
    expect(rect).toHaveAttribute("y", "6");
    expect(rect).toHaveAttribute("width", "18");
    expect(rect).toHaveAttribute("height", "18");
    expect(rect).toHaveAttribute("fill", "#E06D53");
  });

  it("centers AuthModal with semantic surface tokens and switches Sign In / Sign Up modes", () => {
    const onModeChange = vi.fn();
    const { container } = render(
      <AuthModal
        open={true}
        mode="signin"
        onModeChange={onModeChange}
        onClose={() => {}}
        onAuthenticated={() => {}}
      />,
    );

    const dialog = container.querySelector("dialog");
    expect(dialog).toHaveClass("m-auto", "bg-surface", "border-border-subtle", "text-text-primary");
    expect(dialog).not.toHaveClass("bg-slate-900", "border-slate-800");

    fireEvent.click(screen.getByRole("button", { name: "Sign Up" }));
    expect(onModeChange).toHaveBeenCalledWith("signup");
  });
});
