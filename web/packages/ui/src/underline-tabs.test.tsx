import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { UnderlineTabs } from "./index";

describe("UnderlineTabs (#396)", () => {
  it("renders button tabs in tablist mode with active accent border and selection callback", () => {
    const onSelect = vi.fn();
    render(
      <UnderlineTabs
        ariaLabel="Pull request sections"
        activeId="overview"
        accentClass="border-accent-review"
        onSelect={onSelect}
        items={[
          { id: "overview", label: "Overview" },
          { id: "files", label: "Files Changed (3)" },
        ]}
      />,
    );

    const tablist = screen.getByRole("tablist", { name: "Pull request sections" });
    expect(tablist).toBeInTheDocument();

    const overviewTab = screen.getByRole("tab", { name: "Overview" });
    const filesTab = screen.getByRole("tab", { name: "Files Changed (3)" });
    expect(overviewTab).toHaveAttribute("aria-selected", "true");
    expect(overviewTab).toHaveClass("border-accent-review", "text-text-primary");
    expect(filesTab).toHaveAttribute("aria-selected", "false");
    expect(filesTab).toHaveClass("border-transparent", "text-text-muted");

    fireEvent.click(filesTab);
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onSelect.mock.calls[0]?.[0]).toBe("files");
  });

  it("renders link tabs when asLinks is true and preserves modifier-key navigation", () => {
    const onSelect = vi.fn();
    render(
      <UnderlineTabs
        ariaLabel="PR tabs"
        activeId="commits"
        asLinks
        onSelect={onSelect}
        items={[
          { id: "overview", label: "Overview", href: "/org/repo/pulls/1" },
          { id: "commits", label: "Commits", href: "/org/repo/pulls/1/commits" },
        ]}
      />,
    );

    const overviewLink = screen.getByRole("tab", { name: "Overview" });
    expect(overviewLink.tagName).toBe("A");
    expect(overviewLink).toHaveAttribute("href", "/org/repo/pulls/1");

    // Modifier click lets browser open in new tab without triggering onSelect
    fireEvent.click(overviewLink, { ctrlKey: true });
    expect(onSelect).not.toHaveBeenCalled();

    // Plain click triggers onSelect
    fireEvent.click(overviewLink);
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onSelect.mock.calls[0]?.[0]).toBe("overview");
  });

  it("renders nav landmark mode with aria-current and per-item accentClass", () => {
    const onSelect = vi.fn();
    render(
      <UnderlineTabs
        variant="nav"
        ariaLabel="Primary"
        activeId="actions"
        asLinks
        onSelect={onSelect}
        items={[
          { id: "code", label: "Code", href: "/org/repo", accentClass: "border-strata-teal" },
          { id: "actions", label: "Actions", href: "/org/repo/actions", accentClass: "border-accent-run" },
        ]}
      />,
    );

    const nav = screen.getByRole("navigation", { name: "Primary" });
    expect(nav).toBeInTheDocument();

    const codeLink = screen.getByRole("link", { name: "Code" });
    const actionsLink = screen.getByRole("link", { name: "Actions" });
    expect(actionsLink).toHaveAttribute("aria-current", "page");
    expect(actionsLink).toHaveClass("border-accent-run", "text-text-primary");
    expect(codeLink).not.toHaveAttribute("aria-current");
    expect(codeLink).toHaveClass("border-transparent", "text-text-muted");
  });

  it("supports fullWidth equal-width tabs", () => {
    const onSelect = vi.fn();
    render(
      <UnderlineTabs
        ariaLabel="Ref type"
        activeId="branch"
        fullWidth
        onSelect={onSelect}
        items={[
          { id: "branch", label: "Branches (2)" },
          { id: "tag", label: "Tags (1)" },
        ]}
      />,
    );

    expect(screen.getByRole("tab", { name: "Branches (2)" })).toHaveClass("flex-1");
    expect(screen.getByRole("tab", { name: "Tags (1)" })).toHaveClass("flex-1");
  });
});
