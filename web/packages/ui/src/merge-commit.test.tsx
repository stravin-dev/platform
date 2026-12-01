import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { MergeCommitIcon, isMergeCommit } from "./MergeCommitIcon";

describe("isMergeCommit", () => {
  it("returns false for null, undefined, empty, or single-parent commits", () => {
    expect(isMergeCommit(null)).toBe(false);
    expect(isMergeCommit(undefined)).toBe(false);
    expect(isMergeCommit({})).toBe(false);
    expect(isMergeCommit({ parent_oids: [] })).toBe(false);
    expect(isMergeCommit({ parent_oids: ["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"] })).toBe(
      false,
    );
  });

  it("returns true for commits with two or more parents", () => {
    expect(
      isMergeCommit({
        parent_oids: [
          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
          "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
        ],
      }),
    ).toBe(true);
    expect(
      isMergeCommit({
        parent_oids: [
          "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
          "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
          "cccccccccccccccccccccccccccccccccccccccc",
        ],
      }),
    ).toBe(true);
  });
});

describe("MergeCommitIcon", () => {
  it("renders accessible git-merge SVG with tooltip title", () => {
    render(<MergeCommitIcon />);
    const icon = screen.getByTestId("merge-commit-icon");
    expect(icon).toHaveAttribute("role", "img");
    expect(icon).toHaveAttribute("aria-label", "Merge commit");
    expect(icon.querySelector("title")?.textContent).toBe("Merge commit");
  });
});
