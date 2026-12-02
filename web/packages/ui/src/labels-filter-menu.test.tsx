import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  LabelsFilterMenu,
  collectUniqueLabels,
  matchesAnyLabel,
  toggleLabelSelection,
} from "./LabelsFilterMenu";
import type { RepoLabel } from "./api";

afterEach(() => {
  cleanup();
});

const SAMPLE_LABELS: RepoLabel[] = [
  { name: "bug", color: "#d73a4a", description: "Something isn't working" },
  { name: "documentation", color: "#0075ca", description: "Docs updates" },
  { name: "enhancement", color: "#a2eeef", description: "New feature" },
];

describe("LabelsFilterMenu helpers", () => {
  it("deduplicates labels case-insensitively and sorts alphabetically", () => {
    const result = collectUniqueLabels(
      [
        { labels: [{ name: "Enhancement", color: "#a2eeef" }] },
        { labels: [{ name: "bug", color: "#d73a4a" }] },
      ],
      [{ name: "enhancement", color: "#a2eeef", description: "New feature" }],
    );
    expect(result.map((l) => l.name)).toEqual(["bug", "Enhancement"]);
    expect(result[1]?.description).toBe("New feature");
  });

  it("matches labels using case-insensitive OR semantics", () => {
    const prLabels: RepoLabel[] = [{ name: "Bug", color: "#d73a4a" }];
    expect(matchesAnyLabel(prLabels, [])).toBe(true);
    expect(matchesAnyLabel(undefined, [])).toBe(true);
    expect(matchesAnyLabel(undefined, ["bug"])).toBe(false);
    expect(matchesAnyLabel(prLabels, ["bug"])).toBe(true);
    expect(matchesAnyLabel(prLabels, ["enhancement", "BUG"])).toBe(true);
    expect(matchesAnyLabel(prLabels, ["enhancement", "docs"])).toBe(false);
  });

  it("toggles labels case-insensitively", () => {
    expect(toggleLabelSelection([], "bug")).toEqual(["bug"]);
    expect(toggleLabelSelection(["bug"], "BUG")).toEqual([]);
    expect(toggleLabelSelection(["bug"], "enhancement")).toEqual(["bug", "enhancement"]);
  });
});

describe("LabelsFilterMenu", () => {
  it("renders trigger summary for 0, 1, and 2+ selected labels and supports search + clear + dismiss", () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <LabelsFilterMenu labels={SAMPLE_LABELS} selected={[]} onChange={onChange} />,
    );

    const trigger = screen.getByRole("button", { name: "Filter by labels" });
    expect(trigger).toHaveTextContent("Labels:All");

    // Open menu
    fireEvent.click(trigger);
    expect(screen.getByRole("menu", { name: "Filter by labels" })).toBeInTheDocument();

    // Filter labels via search input
    fireEvent.change(screen.getByRole("searchbox", { name: "Filter labels" }), {
      target: { value: "doc" },
    });
    expect(screen.getByRole("menuitemcheckbox", { name: "documentation" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitemcheckbox", { name: "bug" })).not.toBeInTheDocument();

    // Toggle documentation
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "documentation" }));
    expect(onChange).toHaveBeenLastCalledWith(["documentation"]);

    // Escape closes menu
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    // Rerender with 1 selected label
    rerender(
      <LabelsFilterMenu
        labels={SAMPLE_LABELS}
        selected={["documentation"]}
        onChange={onChange}
      />,
    );
    expect(trigger).toHaveTextContent("Labels:documentation");

    // Rerender with 2 selected labels and click Clear inside popover
    rerender(
      <LabelsFilterMenu
        labels={SAMPLE_LABELS}
        selected={["bug", "documentation"]}
        onChange={onChange}
      />,
    );
    expect(trigger).toHaveTextContent("Labels:2 selected");
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("button", { name: "Clear" }));
    expect(onChange).toHaveBeenLastCalledWith([]);

    // Outside click dismisses menu
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });
});
