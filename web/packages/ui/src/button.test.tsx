import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { Button, type ButtonVariant } from "./components";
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
