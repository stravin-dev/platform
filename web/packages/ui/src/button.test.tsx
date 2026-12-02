import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { Badge, Button, type ButtonVariant } from "./components";
import { SelectMenu } from "./SelectMenu";

describe("Button and SelectMenu toolbar heights (#219)", () => {
  it("applies consistent h-8 (sm) and h-9 (md) height classes across all variants", () => {
    const variants: ButtonVariant[] = ["primary", "secondary", "ghost", "danger"];

    render(
      <div>
        {variants.map((variant) => (
          <div key={variant}>
            <Button size="sm" variant={variant}>
              {variant}-sm
            </Button>
            <Button size="md" variant={variant}>
              {variant}-md
            </Button>
          </div>
        ))}
      </div>,
    );

    for (const variant of variants) {
      const smBtn = screen.getByRole("button", { name: `${variant}-sm` });
      expect(smBtn).toHaveClass(
        "h-8",
        "py-0",
        "box-border",
        "inline-flex",
        "items-center",
        "justify-center",
        "whitespace-nowrap",
        "border",
      );

      const mdBtn = screen.getByRole("button", { name: `${variant}-md` });
      expect(mdBtn).toHaveClass(
        "h-9",
        "py-0",
        "box-border",
        "inline-flex",
        "items-center",
        "justify-center",
        "whitespace-nowrap",
        "border",
      );
    }
  });

  it("renders SelectMenu trigger with h-8 by default and h-9 when fullWidth", () => {
    const options = [{ value: "main", label: "main" }] as const;
    render(
      <div>
        <SelectMenu
          value="main"
          options={options}
          onChange={vi.fn()}
          ariaLabel="Compact select"
        />
        <SelectMenu
          value="main"
          options={options}
          onChange={vi.fn()}
          ariaLabel="Full width select"
          fullWidth
        />
      </div>,
    );

    const compactTrigger = screen.getByRole("button", { name: "Compact select" });
    expect(compactTrigger).toHaveClass("h-8", "py-0", "box-border", "whitespace-nowrap");

    const fullTrigger = screen.getByRole("button", { name: "Full width select" });
    expect(fullTrigger).toHaveClass("h-9", "py-0", "box-border", "whitespace-nowrap");
  });
});

describe("Calm teal/blue highlights and distinct danger tokens (#289)", () => {
  it("renders distinct primary vs danger button and run vs danger badge classes", () => {
    render(
      <div>
        <Button variant="primary">Primary Action</Button>
        <Button variant="danger">Danger Action</Button>
        <Badge variant="run">Run Badge</Badge>
        <Badge variant="danger">Danger Badge</Badge>
      </div>,
    );

    const primaryBtn = screen.getByRole("button", { name: "Primary Action" });
    expect(primaryBtn).toHaveClass("bg-btn-primary-bg", "text-btn-primary-fg");
    expect(primaryBtn).not.toHaveClass("text-danger-fg");

    const dangerBtn = screen.getByRole("button", { name: "Danger Action" });
    expect(dangerBtn).toHaveClass("border-danger-fg/50", "bg-danger-subtle", "text-danger-fg");
    expect(dangerBtn).not.toHaveClass("bg-btn-primary-bg", "text-accent-fg");

    const runBadge = screen.getByText("Run Badge");
    expect(runBadge).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle", "text-accent-fg");
    expect(runBadge).not.toHaveClass("text-danger-fg");

    const dangerBadge = screen.getByText("Danger Badge");
    expect(dangerBadge).toHaveClass("border-danger-fg/50", "bg-danger-subtle", "text-danger-fg");
    expect(dangerBadge).not.toHaveClass("text-accent-fg");
  });
});
