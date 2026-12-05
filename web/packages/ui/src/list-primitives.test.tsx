import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { ListCard, SearchFilterBar, SectionHeader } from "./ListPrimitives";

describe("SectionHeader", () => {
  it("renders h2 by default with canonical typography and min-h-8 row", () => {
    render(
      <SectionHeader
        title="All pull requests"
        testId="sec-header"
        headingTestId="sec-heading"
        actions={<button type="button">New PR</button>}
      />,
    );

    const header = screen.getByTestId("sec-header");
    expect(header.tagName).toBe("DIV");
    expect(header).toHaveClass(
      "flex",
      "min-h-8",
      "flex-wrap",
      "items-center",
      "justify-between",
      "gap-3",
    );

    const heading = screen.getByTestId("sec-heading");
    expect(heading.tagName).toBe("H2");
    expect(heading).toHaveTextContent("All pull requests");
    expect(heading).toHaveClass(
      "font-display",
      "text-lg",
      "font-semibold",
      "text-text-primary",
    );

    const actionBtn = screen.getByRole("button", { name: "New PR" });
    expect(header.lastElementChild).toBe(actionBtn);
  });

  it("supports h1, leading, badge, and bordered header styling", () => {
    render(
      <SectionHeader
        title="Branches"
        as="h1"
        bordered
        testId="branches-header"
        leading={<button type="button">Back</button>}
        badge={<span>12</span>}
      />,
    );

    const header = screen.getByTestId("branches-header");
    expect(header).toHaveClass("border-b", "border-border-subtle", "pb-3");

    const heading = screen.getByRole("heading", { level: 1, name: "Branches" });
    expect(heading).toHaveClass("font-display", "text-lg", "font-semibold");
    expect(screen.getByRole("button", { name: "Back" })).toBeInTheDocument();
    expect(screen.getByText("12")).toBeInTheDocument();
  });
});

describe("SearchFilterBar", () => {
  it("renders a full-width h-8 search input and forwards changes", () => {
    const onChange = vi.fn();
    render(
      <SearchFilterBar
        value="fix"
        onChange={onChange}
        placeholder="Search pull requests…"
        ariaLabel="Search pull requests"
        testId="search-bar"
      />,
    );

    const container = screen.getByTestId("search-bar");
    expect(container).toBeInTheDocument();

    const input = screen.getByRole("searchbox", { name: "Search pull requests" });
    expect(input).toHaveValue("fix");
    expect(input).toHaveAttribute("placeholder", "Search pull requests…");
    expect(input).toHaveClass("box-border", "h-8", "w-full", "rounded-md", "text-xs");

    fireEvent.change(input, { target: { value: "feat" } });
    expect(onChange).toHaveBeenCalledWith("feat");
  });

  it("renders rightSlot alongside a flex-1 search input when provided", () => {
    render(
      <SearchFilterBar
        value=""
        onChange={() => {}}
        placeholder="Search…"
        ariaLabel="Search items"
        testId="search-with-slot"
        rightSlot={<button type="button">Clear</button>}
      />,
    );

    const container = screen.getByTestId("search-with-slot");
    expect(container).toHaveClass("flex", "flex-wrap", "items-center", "gap-2");

    const input = screen.getByRole("searchbox", { name: "Search items" });
    expect(input).toHaveClass("flex-1", "h-8", "box-border");
    expect(screen.getByRole("button", { name: "Clear" })).toBeInTheDocument();
  });
});

describe("ListCard", () => {
  it("renders canonical bordered section and tinted rounded-t-lg header bar", () => {
    render(
      <ListCard
        ariaLabel="Repositories list"
        testId="list-card"
        headerTestId="list-header"
        headerLeft={<span>4 repositories</span>}
        headerRight={<button type="button">Sort</button>}
      >
        <ul>
          <li>core</li>
        </ul>
      </ListCard>,
    );

    const section = screen.getByRole("region", { name: "Repositories list" });
    expect(section).toBe(screen.getByTestId("list-card"));
    expect(section).toHaveClass("rounded-lg", "border", "border-border-subtle", "bg-surface");

    const header = screen.getByTestId("list-header");
    expect(header).toHaveClass(
      "rounded-t-lg",
      "border-b",
      "border-border-subtle",
      "bg-surface-elevated/40",
      "px-4",
      "py-2.5",
    );
    expect(header).toHaveTextContent("4 repositories");
    expect(screen.getByRole("button", { name: "Sort" })).toBeInTheDocument();
    expect(screen.getByText("core")).toBeInTheDocument();
  });

  it("omits the header bar when neither headerLeft nor headerRight is provided", () => {
    render(
      <ListCard ariaLabel="Repository branches" testId="branches-card" headerTestId="branches-header">
        <ul>
          <li>main</li>
        </ul>
      </ListCard>,
    );

    expect(screen.getByTestId("branches-card")).toBeInTheDocument();
    expect(screen.queryByTestId("branches-header")).not.toBeInTheDocument();
    expect(screen.getByText("main")).toBeInTheDocument();
  });
});
