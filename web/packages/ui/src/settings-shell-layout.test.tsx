import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import {
  Badge,
  SettingsShellLayout,
  type SettingsNavSection,
} from "./index";

const SECTIONS: SettingsNavSection[] = [
  {
    id: "general",
    label: "General",
    description: "Basic settings and defaults.",
    icon: <span data-testid="icon-general">G</span>,
  },
  {
    id: "members",
    label: "Members",
    description: "Manage access and roles.",
    group: "Access",
    icon: <span data-testid="icon-members">M</span>,
  },
  {
    id: "webhooks",
    label: "Webhooks",
    group: "Integrations",
  },
];

describe("SettingsShellLayout", () => {
  it("renders canonical heading hierarchy, grouped sidebar nav, and section content", () => {
    const onSelectSection = vi.fn();
    render(
      <SettingsShellLayout
        drawerTitle="Repository Settings"
        navLabel="Repository settings navigation"
        sections={SECTIONS}
        activeSection="general"
        onSelectSection={onSelectSection}
        headerBadges={<Badge variant="neutral">public</Badge>}
      >
        <div>General panel content</div>
      </SettingsShellLayout>,
    );

    const heading = screen.getByRole("heading", { level: 1, name: "General" });
    expect(heading).toHaveClass("font-display", "text-xl", "font-semibold");
    expect(heading.parentElement?.parentElement).toHaveClass(
      "border-b",
      "border-border-subtle",
      "pb-3",
    );
    expect(screen.getByText("Basic settings and defaults.")).toBeInTheDocument();
    expect(screen.getByText("public")).toBeInTheDocument();
    expect(screen.getByText("General panel content")).toBeInTheDocument();

    const nav = screen.getByRole("navigation", {
      name: "Repository settings navigation",
    });
    expect(within(nav).getByText("Access")).toBeInTheDocument();
    expect(within(nav).getByText("Integrations")).toBeInTheDocument();
    expect(
      within(nav).getByRole("button", { name: /General/ }),
    ).toHaveAttribute("aria-current", "page");
    expect(
      within(nav).getByRole("button", { name: /Members/ }),
    ).not.toHaveAttribute("aria-current");
  });

  it("invokes onSelectSection when a sidebar item is clicked", () => {
    const onSelectSection = vi.fn();
    render(
      <SettingsShellLayout
        drawerTitle="Organization settings"
        sections={SECTIONS}
        activeSection="general"
        onSelectSection={onSelectSection}
      >
        <div>Body</div>
      </SettingsShellLayout>,
    );

    const nav = screen.getByRole("navigation", {
      name: "Organization settings navigation",
    });
    fireEvent.click(within(nav).getByRole("button", { name: /Members/ }));
    expect(onSelectSection).toHaveBeenCalledWith("members");
  });

  it("opens overlay from trigger, closes without selecting on Back/Escape, and closes on selection", () => {
    const onSelectSection = vi.fn();
    render(
      <SettingsShellLayout
        drawerTitle="Team settings"
        navLabel="Team settings navigation"
        sections={SECTIONS}
        activeSection="general"
        onSelectSection={onSelectSection}
        mobileBadge={<Badge variant="core">stravin-auth</Badge>}
      >
        <div>Body</div>
      </SettingsShellLayout>,
    );

    expect(screen.getByText("stravin-auth")).toBeInTheDocument();
    expect(screen.queryByRole("dialog", { name: "Team settings" })).not.toBeInTheDocument();

    const trigger = screen.getByRole("button", { name: /Section: General/ });

    // Open overlay and close via Back without changing section
    fireEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Team settings" });
    expect(dialog).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: /Back/i }));
    expect(screen.queryByRole("dialog", { name: "Team settings" })).not.toBeInTheDocument();
    expect(onSelectSection).not.toHaveBeenCalled();

    // Open overlay and close via Escape without changing section
    fireEvent.click(trigger);
    expect(screen.getByRole("dialog", { name: "Team settings" })).toBeInTheDocument();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Team settings" })).not.toBeInTheDocument();
    expect(onSelectSection).not.toHaveBeenCalled();

    // Open overlay and select a section -> invokes callback and closes overlay
    fireEvent.click(trigger);
    const openDialog = screen.getByRole("dialog", { name: "Team settings" });
    const drawerNav = within(openDialog).getByRole("navigation", {
      name: "Team settings navigation",
    });
    fireEvent.click(within(drawerNav).getByRole("button", { name: /Webhooks/ }));
    expect(onSelectSection).toHaveBeenCalledWith("webhooks");
    expect(screen.queryByRole("dialog", { name: "Team settings" })).not.toBeInTheDocument();
  });

  it("renders error and statusMessage via AlertBanner", () => {
    render(
      <SettingsShellLayout
        drawerTitle="User settings"
        sections={SECTIONS}
        activeSection="webhooks"
        onSelectSection={vi.fn()}
        error="Failed to save"
        statusMessage="Saved changes"
      >
        <div>Body</div>
      </SettingsShellLayout>,
    );

    expect(screen.getByRole("alert")).toHaveTextContent("Failed to save");
    expect(screen.getByRole("status")).toHaveTextContent("Saved changes");
    expect(
      screen.getByRole("heading", { level: 1, name: "Webhooks" }),
    ).toBeInTheDocument();
  });
});
