import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { SelectMenu, type SelectMenuOption } from "./SelectMenu";

const SORT_OPTIONS: readonly SelectMenuOption<"updated" | "name" | "stars">[] = [
  { value: "updated", label: "Updated" },
  { value: "name", label: "Name" },
  { value: "stars", label: "Stars" },
];

describe("SelectMenu", () => {
  it("opens and closes on trigger click, renders active checkmark, and omits search input and divide-y", () => {
    const onChange = vi.fn();
    render(
      <SelectMenu
        value="updated"
        options={SORT_OPTIONS}
        onChange={onChange}
        ariaLabel="Sort repositories"
        menuTitle="Select order"
        prefix="Sort"
      />,
    );

    const trigger = screen.getByRole("button", { name: "Sort repositories" });
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveTextContent("Sort:");
    expect(trigger).toHaveTextContent("Updated");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");

    const menu = screen.getByRole("menu", { name: "Select order" });
    expect(within(menu).getByText("Select order")).toBeInTheDocument();

    // No search box and no divide-y separator class
    expect(menu.querySelector("input")).toBeNull();
    expect(menu.querySelector(".divide-y")).toBeNull();

    const items = within(menu).getAllByRole("menuitemradio");
    expect(items).toHaveLength(3);
    expect(items[0]).toHaveAttribute("aria-checked", "true");
    expect(items[0]?.querySelector('[data-icon="check"]')).not.toBeNull();
    expect(items[1]).toHaveAttribute("aria-checked", "false");
    expect(items[1]?.querySelector('[data-icon="check"]')).toBeNull();

    // Clicking trigger again closes the menu
    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("calls onChange and closes when selecting an option", () => {
    const onChange = vi.fn();
    render(
      <SelectMenu
        value="updated"
        options={SORT_OPTIONS}
        onChange={onChange}
        ariaLabel="Sort repositories"
        prefix="Sort"
      />,
    );

    const trigger = screen.getByRole("button", { name: "Sort repositories" });
    fireEvent.click(trigger);

    const menu = screen.getByRole("menu", { name: "Sort repositories" });
    fireEvent.click(within(menu).getByRole("menuitemradio", { name: "Stars" }));

    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange).toHaveBeenCalledWith("stars");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("supports keyboard navigation with ArrowDown, ArrowUp, Enter, Space, and Escape", () => {
    const onChange = vi.fn();
    render(
      <SelectMenu
        value="updated"
        options={SORT_OPTIONS}
        onChange={onChange}
        ariaLabel="Sort repositories"
      />,
    );

    const trigger = screen.getByRole("button", { name: "Sort repositories" });

    // Open with ArrowDown
    fireEvent.keyDown(trigger, { key: "ArrowDown" });
    const menu = screen.getByRole("menu");
    const items = within(menu).getAllByRole("menuitemradio");
    expect(items[0]).toHaveClass("border-l-link");

    // ArrowDown moves to "Name"
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(items[1]).toHaveClass("border-l-link");

    // ArrowUp moves back to "Updated", another ArrowUp wraps to "Stars"
    fireEvent.keyDown(menu, { key: "ArrowUp" });
    expect(items[0]).toHaveClass("border-l-link");
    fireEvent.keyDown(menu, { key: "ArrowUp" });
    expect(items[2]).toHaveClass("border-l-link");

    // Enter selects highlighted item ("Stars") and closes
    fireEvent.keyDown(menu, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("stars");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    // Open with Space, navigate down once to "Name", select with Space
    fireEvent.keyDown(trigger, { key: " " });
    const menu2 = screen.getByRole("menu");
    fireEvent.keyDown(menu2, { key: "ArrowDown" });
    fireEvent.keyDown(menu2, { key: " " });
    expect(onChange).toHaveBeenCalledWith("name");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    // Open and dismiss with Escape without calling onChange again
    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("dismisses on outside mousedown and focus leaving container", () => {
    const onChange = vi.fn();
    render(
      <div>
        <SelectMenu
          value="updated"
          options={SORT_OPTIONS}
          onChange={onChange}
          ariaLabel="Sort repositories"
          align="right"
        />
        <button type="button">Outside button</button>
      </div>,
    );

    const trigger = screen.getByRole("button", { name: "Sort repositories" });
    const outside = screen.getByRole("button", { name: "Outside button" });

    // Dismiss on outside mousedown
    fireEvent.click(trigger);
    const menu = screen.getByRole("menu");
    expect(menu).toHaveClass("right-0");
    fireEvent.mouseDown(outside);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    // Dismiss on blur to outside element
    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();
    fireEvent.blur(trigger, { relatedTarget: outside });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });
});
