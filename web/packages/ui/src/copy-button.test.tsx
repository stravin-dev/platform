import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  CopyButton,
  DEFAULT_COPY_TIMEOUT_MS,
  useCopyToClipboard,
} from "./CopyButton";

function mockClipboard(writeText = vi.fn().mockResolvedValue(undefined)) {
  Object.defineProperty(navigator, "clipboard", {
    value: { writeText },
    configurable: true,
  });
  return writeText;
}

describe("useCopyToClipboard", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("writes text to clipboard, toggles copied to true, and resets after default timeout", async () => {
    const writeText = mockClipboard();
    vi.useFakeTimers();

    const { result } = renderHook(() => useCopyToClipboard());
    expect(result.current.copied).toBe(false);

    let ok = false;
    await act(async () => {
      ok = await result.current.copy("hello world");
    });

    expect(ok).toBe(true);
    expect(writeText).toHaveBeenCalledWith("hello world");
    expect(result.current.copied).toBe(true);

    act(() => {
      vi.advanceTimersByTime(DEFAULT_COPY_TIMEOUT_MS - 1);
    });
    expect(result.current.copied).toBe(true);

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(result.current.copied).toBe(false);
  });

  it("resets timer on repeated copies and cleans up on unmount", async () => {
    mockClipboard();
    vi.useFakeTimers();
    const clearTimeoutSpy = vi.spyOn(globalThis, "clearTimeout");

    const { result, unmount } = renderHook(() => useCopyToClipboard(1000));

    await act(async () => {
      await result.current.copy("first");
    });
    act(() => {
      vi.advanceTimersByTime(700);
    });
    await act(async () => {
      await result.current.copy("second");
    });
    act(() => {
      vi.advanceTimersByTime(700);
    });
    expect(result.current.copied).toBe(true);

    unmount();
    expect(clearTimeoutSpy).toHaveBeenCalled();

    // Advancing timers after unmount must not throw
    act(() => {
      vi.advanceTimersByTime(1000);
    });
  });

  it("returns false and leaves copied false when clipboard is unavailable or rejects", async () => {
    Object.defineProperty(navigator, "clipboard", {
      value: undefined,
      configurable: true,
    });

    const { result } = renderHook(() => useCopyToClipboard());
    let ok = true;
    await act(async () => {
      ok = await result.current.copy("no clipboard");
    });
    expect(ok).toBe(false);
    expect(result.current.copied).toBe(false);

    mockClipboard(vi.fn().mockRejectedValue(new Error("denied")));
    await act(async () => {
      ok = await result.current.copy("rejected");
    });
    expect(ok).toBe(false);
    expect(result.current.copied).toBe(false);
  });

  it("supports manual reset before timeout expires", async () => {
    mockClipboard();
    vi.useFakeTimers();

    const { result } = renderHook(() => useCopyToClipboard(2000));
    await act(async () => {
      await result.current.copy("secret");
    });
    expect(result.current.copied).toBe(true);

    act(() => {
      result.current.reset();
    });
    expect(result.current.copied).toBe(false);
  });
});

describe("CopyButton", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("renders text button with default Copy/Copied labels and aria-live feedback", async () => {
    const writeText = mockClipboard();
    vi.useFakeTimers();

    render(<CopyButton value="https://stravin.dev/acme/core.git" />);

    const btn = screen.getByRole("button", { name: "Copy" });
    expect(btn).not.toHaveAttribute("data-copied");
    expect(btn.querySelector("[aria-live='polite']")).toHaveTextContent("Copy");

    await act(async () => {
      fireEvent.click(btn);
      await Promise.resolve();
    });

    expect(writeText).toHaveBeenCalledWith("https://stravin.dev/acme/core.git");
    expect(btn).toHaveAttribute("data-copied", "true");
    expect(btn).toHaveTextContent("Copied");

    act(() => {
      vi.advanceTimersByTime(DEFAULT_COPY_TIMEOUT_MS);
    });
    expect(btn).not.toHaveAttribute("data-copied");
    expect(btn).toHaveTextContent("Copy");
  });

  it("renders iconOnly button with ariaLabel, copiedAriaLabel, title, and sr-only status", async () => {
    const writeText = mockClipboard();
    vi.useFakeTimers();

    render(
      <CopyButton
        value="cmd/main.go"
        iconOnly
        ariaLabel="Copy path"
        copiedAriaLabel="Copied path"
      />,
    );

    const btn = screen.getByRole("button", { name: "Copy path" });
    expect(btn).toHaveAttribute("title", "Copy path");
    expect(btn).not.toHaveAttribute("data-copied");

    const status = btn.querySelector("[aria-live='polite']");
    expect(status).toBeInTheDocument();
    expect(status).toHaveTextContent("");

    await act(async () => {
      fireEvent.click(btn);
      await Promise.resolve();
    });

    expect(writeText).toHaveBeenCalledWith("cmd/main.go");
    expect(btn).toHaveAttribute("data-copied", "true");
    expect(btn).toHaveAttribute("title", "Copied");
    expect(btn).toHaveAttribute("aria-label", "Copied path");
    expect(status).toHaveTextContent("Copied");

    act(() => {
      vi.advanceTimersByTime(DEFAULT_COPY_TIMEOUT_MS);
    });
    expect(btn).not.toHaveAttribute("data-copied");
    expect(btn).toHaveAttribute("title", "Copy path");
    expect(btn).toHaveAttribute("aria-label", "Copy path");
    expect(status).toHaveTextContent("");
  });

  it("stops event propagation when stopPropagation is true", async () => {
    mockClipboard();
    const parentClick = vi.fn();

    render(
      <div onClick={parentClick}>
        <CopyButton value="abc123" iconOnly ariaLabel="Copy SHA" stopPropagation />
      </div>,
    );

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Copy SHA" }));
      await Promise.resolve();
    });

    expect(parentClick).not.toHaveBeenCalled();
  });

  it("renders styled Button when variant is specified in iconOnly mode", () => {
    render(
      <CopyButton
        value="tok_123"
        iconOnly
        variant="secondary"
        size="md"
        ariaLabel="Copy token"
      />,
    );

    const btn = screen.getByRole("button", { name: "Copy token" });
    expect(btn.className).toContain("bg-strata-teal");
    expect(btn.className).toContain("h-9");
  });
});
