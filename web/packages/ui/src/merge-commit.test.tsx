import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  MergeCommitIcon,
  isMergeCommit,
  resolveCommitDisplayMessage,
} from "./MergeCommitIcon";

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

describe("resolveCommitDisplayMessage", () => {
  const mergeParents = [
    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  ];
  const singleParent = ["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"];

  it("promotes first non-empty body line for PR merge commits and keeps boilerplate subject in body", () => {
    expect(
      resolveCommitDisplayMessage({
        parent_oids: mergeParents,
        subject: "Merge pull request #2 from feat/works",
        body: "feat: a pr that actually works",
      }),
    ).toEqual({
      title: "feat: a pr that actually works",
      body: "Merge pull request #2 from feat/works",
    });
  });

  it("preserves remaining body paragraphs after promoted first line for multi-line PR merge body", () => {
    expect(
      resolveCommitDisplayMessage({
        parent_oids: mergeParents,
        subject: "Merge pull request #42 from stravin-dev/feat/checks",
        body: "\n  feat(review,run): upgrade PR Checks tab  \n\nAdds Actions-style list.\nIncludes commit selector.\n",
      }),
    ).toEqual({
      title: "feat(review,run): upgrade PR Checks tab",
      body: "Merge pull request #42 from stravin-dev/feat/checks\n\nAdds Actions-style list.\nIncludes commit selector.",
    });
  });

  it("promotes body title for branch and remote-tracking branch merge commits", () => {
    expect(
      resolveCommitDisplayMessage({
        parent_oids: mergeParents,
        subject: "Merge branch 'main' into feat/search",
        body: "chore(search): sync with main",
      }),
    ).toEqual({
      title: "chore(search): sync with main",
      body: "Merge branch 'main' into feat/search",
    });

    expect(
      resolveCommitDisplayMessage({
        parent_oids: mergeParents,
        subject: "Merge remote-tracking branch 'origin/main'",
        body: "fix(code): resolve merge conflict",
      }),
    ).toEqual({
      title: "fix(code): resolve merge conflict",
      body: "Merge remote-tracking branch 'origin/main'",
    });
  });

  it("keeps subject as-is for merge commits without body or with custom non-boilerplate subject", () => {
    expect(
      resolveCommitDisplayMessage({
        parent_oids: mergeParents,
        subject: "Merge pull request #7 from feat/empty",
        body: "   \n  ",
      }),
    ).toEqual({
      title: "Merge pull request #7 from feat/empty",
      body: "",
    });

    expect(
      resolveCommitDisplayMessage({
        parent_oids: mergeParents,
        subject: "feat(review): custom merge title",
        body: "Detailed merge notes",
      }),
    ).toEqual({
      title: "feat(review): custom merge title",
      body: "Detailed merge notes",
    });
  });

  it("keeps subject and body unchanged for normal single-parent commits", () => {
    expect(
      resolveCommitDisplayMessage({
        parent_oids: singleParent,
        subject: "Merge pull request #99 from feat/docs",
        body: "feat: should not promote on single-parent commit",
      }),
    ).toEqual({
      title: "Merge pull request #99 from feat/docs",
      body: "feat: should not promote on single-parent commit",
    });
  });
});
