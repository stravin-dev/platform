import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { ModalDialog } from "./ModalDialog";

describe("ModalDialog", () => {
  it("renders nothing when closed", () => {
    const { container } = render(
      <ModalDialog open={false} onClose={() => {}} title="Hidden modal">
        <p>Body</p>
      </ModalDialog>,
    );

    expect(container.querySelector("dialog")).not.toBeInTheDocument();
  });

  it("renders native dialog with canonical styling, header padding, and aria-labelledby", () => {
    const onClose = vi.fn();
    const { container } = render(
      <ModalDialog open={true} onClose={onClose} title="Edit profile">
        <p>Form fields</p>
      </ModalDialog>,
    );

    const dialog = container.querySelector("dialog");
    expect(dialog).toBeInTheDocument();
    expect(dialog).toHaveAttribute("open");
    expect(dialog).toHaveAttribute("closedby", "any");
    expect(dialog).toHaveClass(
      "m-auto",
      "rounded-xl",
      "border",
      "border-border-subtle",
      "bg-surface",
      "text-text-primary",
      "shadow-2xl",
    );

    const heading = screen.getByRole("heading", { name: "Edit profile" });
    expect(heading.tagName).toBe("H1");
    expect(dialog).toHaveAttribute("aria-labelledby", heading.id);
    expect(heading.closest("div.border-b")).toHaveClass("px-5", "py-4");

    const closeBtn = screen.getByRole("button", { name: "Close dialog" });
    fireEvent.click(closeBtn);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("calls showModal() and close() when supported by HTMLDialogElement", () => {
    const showModalSpy = vi.fn(function (this: HTMLDialogElement) {
      this.setAttribute("open", "");
    });
    const closeSpy = vi.fn(function (this: HTMLDialogElement) {
      this.removeAttribute("open");
    });

    const originalShowModal = HTMLDialogElement.prototype.showModal;
    const originalClose = HTMLDialogElement.prototype.close;
    HTMLDialogElement.prototype.showModal = showModalSpy;
    HTMLDialogElement.prototype.close = closeSpy;

    try {
      const { rerender } = render(
        <ModalDialog open={true} onClose={() => {}} title="Native lifecycle">
          <p>Content</p>
        </ModalDialog>,
      );

      expect(showModalSpy).toHaveBeenCalledTimes(1);

      rerender(
        <ModalDialog open={false} onClose={() => {}} title="Native lifecycle">
          <p>Content</p>
        </ModalDialog>,
      );

      expect(closeSpy).toHaveBeenCalledTimes(1);
    } finally {
      HTMLDialogElement.prototype.showModal = originalShowModal;
      HTMLDialogElement.prototype.close = originalClose;
    }
  });

  it("applies size tokens (sm, md, lg) and danger titleVariant", () => {
    const { container, rerender } = render(
      <ModalDialog open={true} onClose={() => {}} title="Small" size="sm">
        <p>Body</p>
      </ModalDialog>,
    );
    expect(container.querySelector("dialog")).toHaveClass("w-[min(28rem,92vw)]");

    rerender(
      <ModalDialog open={true} onClose={() => {}} title="Medium" size="md">
        <p>Body</p>
      </ModalDialog>,
    );
    expect(container.querySelector("dialog")).toHaveClass("w-[min(32rem,92vw)]");

    rerender(
      <ModalDialog
        open={true}
        onClose={() => {}}
        title="Delete org"
        titleVariant="danger"
        size="lg"
      >
        <p>Body</p>
      </ModalDialog>,
    );
    const dialog = container.querySelector("dialog");
    expect(dialog).toHaveClass("w-[min(48rem,92vw)]", "border-danger-fg/50");
    expect(screen.getByRole("heading", { name: "Delete org" })).toHaveClass("text-danger-fg");
  });

  it("renders footer when provided and supports titleless mode with ariaLabel", () => {
    const { container, rerender } = render(
      <ModalDialog
        open={true}
        onClose={() => {}}
        title="Invite member"
        footer={<button type="button">Send</button>}
      >
        <p>Invite body</p>
      </ModalDialog>,
    );

    expect(screen.getByRole("button", { name: "Send" })).toBeInTheDocument();

    rerender(
      <ModalDialog open={true} onClose={() => {}} ariaLabel="Global search" placement="top">
        <div>Search input</div>
      </ModalDialog>,
    );

    const dialog = container.querySelector("dialog");
    expect(dialog).toHaveAttribute("aria-label", "Global search");
    expect(dialog).not.toHaveAttribute("aria-labelledby");
    expect(dialog).toHaveClass("mx-auto", "mt-2.5", "mb-auto");
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
  });

  it("closes on backdrop click, native close event, and Escape fallback, but not inner clicks", () => {
    const onClose = vi.fn();
    const { container } = render(
      <ModalDialog open={true} onClose={onClose} title="Dismissible">
        <button type="button">Inside</button>
      </ModalDialog>,
    );

    const dialog = container.querySelector("dialog")!;

    fireEvent.click(screen.getByRole("button", { name: "Inside" }));
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.click(dialog);
    expect(onClose).toHaveBeenCalledTimes(1);

    fireEvent(dialog, new Event("close"));
    expect(onClose).toHaveBeenCalledTimes(2);

    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(3);
  });

  it("supports titleIcon beside heading and wraps content+footer in a form when onSubmit is provided", () => {
    const onSubmit = vi.fn((e: React.FormEvent) => e.preventDefault());
    render(
      <ModalDialog
        open={true}
        onClose={() => {}}
        title="Sign in"
        titleIcon={<span role="img" aria-label="Brand" />}
        onSubmit={onSubmit}
        footer={<button type="submit">Submit</button>}
      >
        <input aria-label="Name" />
      </ModalDialog>,
    );

    expect(screen.getByRole("heading", { name: "Sign in" })).toBeInTheDocument();
    const submitBtn = screen.getByRole("button", { name: "Submit" });
    expect(submitBtn.closest("form")).toBeInTheDocument();
    fireEvent.submit(submitBtn.closest("form")!);
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });
});
