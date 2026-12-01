import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CommitShaActions } from "./CommitShaActions";

const FULL_SHA = "e06924289ab34cd56ef7890123456789abcdef01";
const SHORT_SHA = FULL_SHA.slice(0, 7);

describe("CommitShaActions", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("renders all 3 controls (short SHA link, copy button, browse tree link) for standard and nested-org repos", () => {
    const { rerender } = render(
      <CommitShaActions repoId="acme/widgets" oid={FULL_SHA} showBrowse />,
    );

    const shaLink = screen.getByRole("link", { name: SHORT_SHA });
    expect(shaLink).toHaveAttribute("href", `/acme/widgets/commit/${FULL_SHA}`);
    expect(shaLink).toHaveAttribute("title", FULL_SHA);

    const copyBtn = screen.getByRole("button", { name: "Copy full commit SHA" });
    expect(copyBtn).toHaveAttribute("title", "Copy full commit SHA");

    const browseLink = screen.getByRole("link", {
      name: "Browse repository at this commit",
    });
    expect(browseLink).toHaveAttribute("href", `/acme/widgets/tree/${FULL_SHA}`);
    expect(browseLink).toHaveAttribute("title", "Browse repository at this commit");

    rerender(
      <CommitShaActions
        repoId="acme/eng/payments/ledger"
        oid={FULL_SHA}
        showBrowse
      />,
    );

    expect(screen.getByRole("link", { name: SHORT_SHA })).toHaveAttribute(
      "href",
      `/acme/eng/payments/ledger/-/commit/${FULL_SHA}`,
    );
    expect(
      screen.getByRole("link", { name: "Browse repository at this commit" }),
    ).toHaveAttribute("href", `/acme/eng/payments/ledger/-/tree/${FULL_SHA}`);
  });

  it("renders 2 controls without browse link when showBrowse is omitted and no browseHref is provided", () => {
    render(<CommitShaActions repoId="acme/widgets" oid={FULL_SHA} />);

    expect(screen.getByRole("link", { name: SHORT_SHA })).toHaveAttribute(
      "href",
      `/acme/widgets/commit/${FULL_SHA}`,
    );
    expect(
      screen.getByRole("button", { name: "Copy full commit SHA" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: "Browse repository at this commit" }),
    ).not.toBeInTheDocument();
  });

  it("renders non-interactive SHA span + copy button when neither commitHref nor onCommitClick is provided", () => {
    render(<CommitShaActions oid={FULL_SHA} />);

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    const shaSpan = screen.getByText(SHORT_SHA);
    expect(shaSpan.tagName).toBe("SPAN");
    expect(shaSpan).toHaveAttribute("title", FULL_SHA);
    expect(
      screen.getByRole("button", { name: "Copy full commit SHA" }),
    ).toBeInTheDocument();
  });

  it("renders a button for SHA when only onCommitClick is provided", () => {
    const onCommitClick = vi.fn();
    render(<CommitShaActions oid={FULL_SHA} onCommitClick={onCommitClick} />);

    const shaButton = screen.getByRole("button", { name: SHORT_SHA });
    fireEvent.click(shaButton);
    expect(onCommitClick).toHaveBeenCalledTimes(1);
  });

  it("intercepts normal clicks on commitHref when onCommitClick is provided, but allows modifier clicks", () => {
    const onCommitClick = vi.fn();
    render(
      <CommitShaActions
        repoId="acme/widgets"
        oid={FULL_SHA}
        commitHref={`/acme/widgets/pulls/42/commits/${FULL_SHA}`}
        onCommitClick={onCommitClick}
        showBrowse
      />,
    );

    const shaLink = screen.getByRole("link", { name: SHORT_SHA });
    expect(shaLink).toHaveAttribute(
      "href",
      `/acme/widgets/pulls/42/commits/${FULL_SHA}`,
    );

    fireEvent.click(shaLink, { metaKey: true });
    expect(onCommitClick).not.toHaveBeenCalled();

    fireEvent.click(shaLink);
    expect(onCommitClick).toHaveBeenCalledTimes(1);
  });

  it("copies full SHA to clipboard with temporary checkmark feedback", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    render(<CommitShaActions repoId="acme/widgets" oid={FULL_SHA} />);

    const copyBtn = screen.getByRole("button", { name: "Copy full commit SHA" });
    vi.useFakeTimers();

    await act(async () => {
      fireEvent.click(copyBtn);
      await Promise.resolve();
    });

    expect(writeText).toHaveBeenCalledTimes(1);
    expect(writeText).toHaveBeenCalledWith(FULL_SHA);
    expect(copyBtn).toHaveAttribute("data-copied", "true");
    expect(copyBtn).toHaveAttribute("title", "Copied");

    act(() => {
      vi.advanceTimersByTime(1600);
    });

    expect(copyBtn).not.toHaveAttribute("data-copied", "true");
    expect(copyBtn).toHaveAttribute("title", "Copy full commit SHA");
  });

  it("stops event propagation when clicking SHA, copy, or browse inside a clickable parent", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const parentClick = vi.fn();
    const onCommitClick = vi.fn();
    const onBrowseClick = vi.fn();

    render(
      <div onClick={parentClick}>
        <CommitShaActions
          repoId="acme/widgets"
          oid={FULL_SHA}
          showBrowse
          onCommitClick={onCommitClick}
          onBrowseClick={onBrowseClick}
        />
      </div>,
    );

    fireEvent.click(screen.getByRole("link", { name: SHORT_SHA }));
    expect(onCommitClick).toHaveBeenCalledTimes(1);
    expect(parentClick).not.toHaveBeenCalled();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Copy full commit SHA" }));
      await Promise.resolve();
    });
    expect(writeText).toHaveBeenCalledWith(FULL_SHA);
    expect(parentClick).not.toHaveBeenCalled();

    fireEvent.click(
      screen.getByRole("link", { name: "Browse repository at this commit" }),
    );
    expect(onBrowseClick).toHaveBeenCalledTimes(1);
    expect(parentClick).not.toHaveBeenCalled();
  });
});
