import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DropdownMenu, type DropdownMenuItem } from "./DropdownMenu";

afterEach(cleanup);

function makeItems(overrides?: Partial<Record<string, () => void>>): DropdownMenuItem[] {
  return [
    {
      id: "new-repo",
      label: "New repository",
      onSelect: overrides?.newRepo ?? vi.fn(),
    },
    {
      id: "disabled-item",
      label: "Disabled action",
      disabled: true,
      onSelect: overrides?.disabled ?? vi.fn(),
    },
    {
      id: "delete",
      label: "Delete item",
      danger: true,
      icon: <span data-testid="trash-icon">x</span>,
      onSelect: overrides?.delete ?? vi.fn(),
    },
  ];
}

describe("DropdownMenu", () => {
  it("toggles open on trigger click, sets ARIA attributes, and renders items", () => {
    const items = makeItems();
    render(
      <DropdownMenu
        trigger={<button type="button">Actions</button>}
        ariaLabel="Item actions"
        items={items}
      />,
    );

    const trigger = screen.getByRole("button", { name: "Actions" });
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(trigger);

    expect(trigger).toHaveAttribute("aria-expanded", "true");
    const menu = screen.getByRole("menu", { name: "Item actions" });
    expect(menu).toBeInTheDocument();

    const menuItems = screen.getAllByRole("menuitem");
    expect(menuItems).toHaveLength(3);
    expect(menuItems[1]).toBeDisabled();
    expect(screen.getByTestId("trash-icon")).toBeInTheDocument();
    expect(menuItems[2]?.className).toContain("text-danger-fg");

    fireEvent.click(trigger);
    expect(screen.queryByRole("menu")).toBeNull();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
  });

  it("calls onSelect and closes on enabled item click, ignores disabled items", () => {
    const onNewRepo = vi.fn();
    const onDisabled = vi.fn();
    render(
      <DropdownMenu
        trigger={<button type="button">Actions</button>}
        ariaLabel="Item actions"
        items={makeItems({ newRepo: onNewRepo, disabled: onDisabled })}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Actions" }));

    fireEvent.click(screen.getByRole("menuitem", { name: "Disabled action" }));
    expect(onDisabled).not.toHaveBeenCalled();
    expect(screen.getByRole("menu")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: "New repository" }));
    expect(onNewRepo).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("applies alignment and widthClass props", () => {
    render(
      <DropdownMenu
        trigger={<button type="button">Open</button>}
        ariaLabel="Aligned menu"
        align="right"
        widthClass="w-64"
        items={makeItems()}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    const menu = screen.getByRole("menu", { name: "Aligned menu" });
    expect(menu.className).toContain("right-0");
    expect(menu.className).toContain("w-64");
  });

  it("closes on outside mousedown and on Escape while restoring focus to trigger", () => {
    render(
      <div>
        <DropdownMenu
          trigger={<button type="button">Options</button>}
          ariaLabel="Options menu"
          items={makeItems()}
        />
        <button type="button">Outside</button>
      </div>,
    );

    const trigger = screen.getByRole("button", { name: "Options" });
    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();

    fireEvent.mouseDown(screen.getByRole("button", { name: "Outside" }));
    expect(screen.queryByRole("menu")).toBeNull();

    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it("supports ArrowDown, ArrowUp, Home, and End roving focus skipping disabled items", () => {
    render(
      <DropdownMenu
        trigger={<button type="button">Menu</button>}
        ariaLabel="Keyboard menu"
        items={makeItems()}
      />,
    );

    const trigger = screen.getByRole("button", { name: "Menu" });
    trigger.focus();

    // ArrowDown on closed trigger opens and focuses first enabled item
    fireEvent.keyDown(trigger, { key: "ArrowDown" });
    const menu = screen.getByRole("menu", { name: "Keyboard menu" });
    const first = screen.getByRole("menuitem", { name: "New repository" });
    const last = screen.getByRole("menuitem", { name: "Delete item" });
    expect(document.activeElement).toBe(first);

    // ArrowDown skips disabled middle item and moves to last
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(document.activeElement).toBe(last);

    // ArrowDown wraps back to first
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(document.activeElement).toBe(first);

    // ArrowUp wraps to last
    fireEvent.keyDown(menu, { key: "ArrowUp" });
    expect(document.activeElement).toBe(last);

    // Home focuses first, End focuses last
    fireEvent.keyDown(menu, { key: "Home" });
    expect(document.activeElement).toBe(first);
    fireEvent.keyDown(menu, { key: "End" });
    expect(document.activeElement).toBe(last);

    // Close and reopen via ArrowUp focuses last enabled item
    fireEvent.keyDown(document, { key: "Escape" });
    expect(document.activeElement).toBe(trigger);
    fireEvent.keyDown(trigger, { key: "ArrowUp" });
    expect(document.activeElement).toBe(
      screen.getByRole("menuitem", { name: "Delete item" }),
    );
  });

  it("supports custom children slot, dialog role, and controlled open state", () => {
    const onOpenChange = vi.fn();
    const { rerender } = render(
      <DropdownMenu
        open={false}
        onOpenChange={onOpenChange}
        role="dialog"
        ariaLabel="Custom popover"
        panelTestId="custom-popover"
        trigger={<button type="button">Configure</button>}
      >
        <input aria-label="Filter items" />
      </DropdownMenu>,
    );

    const trigger = screen.getByRole("button", { name: "Configure" });
    expect(trigger).toHaveAttribute("aria-haspopup", "dialog");
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(trigger);
    expect(onOpenChange).toHaveBeenCalledWith(true);

    rerender(
      <DropdownMenu
        open={true}
        onOpenChange={onOpenChange}
        role="dialog"
        ariaLabel="Custom popover"
        panelTestId="custom-popover"
        trigger={<button type="button">Configure</button>}
      >
        <input aria-label="Filter items" />
      </DropdownMenu>,
    );

    const dialog = screen.getByRole("dialog", { name: "Custom popover" });
    expect(dialog).toHaveAttribute("data-testid", "custom-popover");
    expect(screen.getByLabelText("Filter items")).toBeInTheDocument();

    fireEvent.keyDown(document, { key: "Escape" });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("closes when focus leaves the container", () => {
    render(
      <div>
        <DropdownMenu
          trigger={<button type="button">Focus menu</button>}
          ariaLabel="Focus menu"
          items={makeItems()}
        />
        <button type="button">Next control</button>
      </div>,
    );

    const trigger = screen.getByRole("button", { name: "Focus menu" });
    const outside = screen.getByRole("button", { name: "Next control" });

    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();

    fireEvent.blur(trigger, { relatedTarget: outside });
    expect(screen.queryByRole("menu")).toBeNull();
  });
});
