import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { AlertBanner, type AlertBannerVariant } from "./index";

describe("AlertBanner", () => {
  const variantCases: Array<{
    variant: AlertBannerVariant;
    role: "alert" | "status";
    classes: string[];
  }> = [
    {
      variant: "error",
      role: "alert",
      classes: ["border-danger-fg/40", "bg-danger-subtle", "text-danger-fg"],
    },
    {
      variant: "warning",
      role: "alert",
      classes: ["border-accent-index/40", "bg-accent-index/10", "text-accent-index"],
    },
    {
      variant: "success",
      role: "status",
      classes: ["border-strata-teal/40", "bg-strata-teal/15", "text-link"],
    },
    {
      variant: "info",
      role: "status",
      classes: ["border-accent-review/40", "bg-accent-review/15", "text-accent-review"],
    },
  ];

  it.each(variantCases)(
    "renders $variant variant with role=$role and canonical classes",
    ({ variant, role, classes }) => {
      render(
        <AlertBanner variant={variant} data-testid={`banner-${variant}`}>
          {variant} message
        </AlertBanner>,
      );

      const banner = screen.getByRole(role);
      expect(banner).toHaveAttribute("data-testid", `banner-${variant}`);
      expect(banner).toHaveTextContent(`${variant} message`);
      expect(banner).toHaveClass("rounded-md", "border", "px-3", "py-2", "text-xs", ...classes);
      expect(screen.queryByRole("button", { name: "Dismiss" })).not.toBeInTheDocument();
    },
  );

  it("renders a dismiss button and invokes onDismiss when clicked", () => {
    const onDismiss = vi.fn();
    render(
      <AlertBanner variant="error" onDismiss={onDismiss}>
        Something went wrong
      </AlertBanner>,
    );

    const dismissBtn = screen.getByRole("button", { name: "Dismiss" });
    fireEvent.click(dismissBtn);
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it("merges custom className and supports rich children", () => {
    render(
      <AlertBanner variant="info" className="mt-4 leading-relaxed">
        <strong>Heads up:</strong> check details.
      </AlertBanner>,
    );

    const banner = screen.getByRole("status");
    expect(banner).toHaveClass("mt-4", "leading-relaxed");
    expect(banner).toHaveTextContent("Heads up: check details.");
  });
});
