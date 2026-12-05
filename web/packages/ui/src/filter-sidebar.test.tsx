import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { FilterSidebar, TwoColumnFilterLayout } from "./index";

describe("FilterSidebar", () => {
  it("renders items with icons, counts, active state, and calls onSelect", () => {
    const onSelect = vi.fn();
    render(
      <FilterSidebar
        ariaLabel="Repository filters"
        data-testid="repos-filter-sidebar"
        activeId="public"
        onSelect={onSelect}
        groups={[
          {
            items: [
              { id: "all", label: "All", icon: <svg data-testid="icon-all" />, count: 12 },
              { id: "public", label: "Public", icon: <svg data-testid="icon-public" />, count: 8 },
              { id: "archived", label: "Archived" },
            ],
          },
        ]}
      />,
    );

    const sidebar = screen.getByRole("complementary", { name: "Repository filters" });
    expect(sidebar).toHaveAttribute("data-testid", "repos-filter-sidebar");

    const allBtn = within(sidebar).getByRole("button", { name: /All\s*12/i });
    const publicBtn = within(sidebar).getByRole("button", { name: /Public\s*8/i });
    const archivedBtn = within(sidebar).getByRole("button", { name: "Archived" });

    expect(within(allBtn).getByTestId("icon-all")).toBeInTheDocument();
    expect(within(publicBtn).getByTestId("icon-public")).toBeInTheDocument();

    expect(publicBtn).toHaveAttribute("aria-current", "page");
    expect(publicBtn).toHaveClass(
      "rounded-md",
      "border",
      "px-3",
      "py-1.5",
      "text-sm",
      "border-accent-fg/40",
      "bg-accent-fg-subtle",
      "font-medium",
      "text-text-primary",
    );

    expect(allBtn).not.toHaveAttribute("aria-current");
    expect(allBtn).toHaveClass("border", "border-transparent", "text-text-muted");
    expect(archivedBtn).not.toHaveAttribute("aria-current");

    fireEvent.click(allBtn);
    expect(onSelect).toHaveBeenCalledWith("all");
  });

  it("renders multiple groups with headings, emptyText, and optional footer", () => {
    render(
      <FilterSidebar
        ariaLabel="Workflow navigation"
        activeId="ALL"
        onSelect={vi.fn()}
        groups={[
          { items: [{ id: "ALL", label: "All workflows", count: 0 }] },
          { label: "Workflows", items: [], emptyText: "No workflows yet" },
        ]}
        footer={<div data-testid="sidebar-footer">Facets</div>}
      />,
    );

    const sidebar = screen.getByRole("complementary", { name: "Workflow navigation" });
    expect(within(sidebar).getByText("Workflows")).toBeInTheDocument();
    expect(within(sidebar).getByText("No workflows yet")).toBeInTheDocument();
    expect(within(sidebar).getByTestId("sidebar-footer")).toHaveTextContent("Facets");
  });
});

describe("TwoColumnFilterLayout", () => {
  it("renders a container-query div and canonical responsive grid when ariaLabel is omitted", () => {
    render(
      <TwoColumnFilterLayout
        data-testid="two-col-div"
        className="mt-2"
        sidebar={<aside aria-label="Filters">Sidebar</aside>}
      >
        <div className="min-w-0">Main</div>
      </TwoColumnFilterLayout>,
    );

    const layout = screen.getByTestId("two-col-div");
    expect(layout.tagName).toBe("DIV");
    expect(layout).toHaveClass("@container", "relative", "w-full", "min-w-0", "mt-2");
    expect(layout.querySelector(".grid")).toHaveClass(
      "grid",
      "w-full",
      "min-w-0",
      "gap-6",
      "@4xl:grid-cols-[220px_minmax(0,1fr)]",
    );
    expect(within(layout).getByRole("complementary", { name: "Filters" })).toBeInTheDocument();
    expect(within(layout).getByText("Main")).toBeInTheDocument();
  });

  it("renders a named section region when ariaLabel is provided", () => {
    render(
      <TwoColumnFilterLayout
        ariaLabel="Organization repositories"
        sidebar={<aside aria-label="Repository filters">Sidebar</aside>}
      >
        <div>Repos</div>
      </TwoColumnFilterLayout>,
    );

    const region = screen.getByRole("region", { name: "Organization repositories" });
    expect(region.tagName).toBe("SECTION");
    expect(region).toHaveClass("@container", "relative", "w-full", "min-w-0");
    expect(region.querySelector(".grid")).toHaveClass(
      "grid",
      "w-full",
      "min-w-0",
      "gap-6",
      "@4xl:grid-cols-[220px_minmax(0,1fr)]",
    );
  });

  it("opens overlay from trigger, closes without selecting on Back/Escape, and auto-closes on selection", () => {
    const onSelect = vi.fn();
    render(
      <TwoColumnFilterLayout
        sidebarTitle="Filters"
        sidebar={
          <FilterSidebar
            ariaLabel="Notification filters"
            activeId="unread"
            onSelect={onSelect}
            groups={[
              {
                items: [
                  { id: "unread", label: "Unread", count: 6 },
                  { id: "mentions", label: "Mentions", count: 2 },
                ],
              },
            ]}
          />
        }
      >
        <div>Content</div>
      </TwoColumnFilterLayout>,
    );

    const trigger = screen.getByRole("button", { name: /Filters: Unread/i });
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();

    // Open overlay and close via Back without changing selection
    fireEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Filters" });
    expect(dialog).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: /Back/i }));
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(onSelect).not.toHaveBeenCalled();

    // Open overlay and close via Escape without changing selection
    fireEvent.click(trigger);
    expect(screen.getByRole("dialog", { name: "Filters" })).toBeInTheDocument();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
    expect(onSelect).not.toHaveBeenCalled();

    // Open overlay and select an option -> calls onSelect AND closes overlay
    fireEvent.click(trigger);
    const openDialog = screen.getByRole("dialog", { name: "Filters" });
    fireEvent.click(within(openDialog).getByRole("button", { name: /Mentions\s*2/i }));
    expect(onSelect).toHaveBeenCalledWith("mentions");
    expect(screen.queryByRole("dialog", { name: "Filters" })).not.toBeInTheDocument();
  });
});
