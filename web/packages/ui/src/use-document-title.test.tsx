import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import {
  DOCUMENT_TITLE_SEPARATOR,
  DOCUMENT_TITLE_SUFFIX,
  formatDocumentTitle,
  useDocumentTitle,
} from "./useDocumentTitle";

function TitleProbe({ title }: { title: string | null | undefined }) {
  useDocumentTitle(title);
  return null;
}

function ParentWithChild({
  parentTitle,
  childTitle,
}: {
  parentTitle: string | null | undefined;
  childTitle: string | null | undefined;
}) {
  useDocumentTitle(parentTitle);
  return <TitleProbe title={childTitle} />;
}

describe("formatDocumentTitle", () => {
  it("appends the Stravin suffix to a single segment", () => {
    expect(DOCUMENT_TITLE_SUFFIX).toBe("Stravin");
    expect(DOCUMENT_TITLE_SEPARATOR).toBe(" · ");
    expect(formatDocumentTitle("Dashboard")).toBe("Dashboard · Stravin");
  });

  it("joins multiple segments with middot separator", () => {
    expect(formatDocumentTitle("acme", "Organization")).toBe(
      "acme · Organization · Stravin",
    );
    expect(formatDocumentTitle("Fix auth", "#42", "acme/core")).toBe(
      "Fix auth · #42 · acme/core · Stravin",
    );
  });

  it("trims segments and skips null, undefined, and blank values", () => {
    expect(formatDocumentTitle(null, "  ", " acme/core ", undefined, "", "Code")).toBe(
      "acme/core · Code · Stravin",
    );
  });

  it("returns Stravin when no non-empty segments are provided", () => {
    expect(formatDocumentTitle()).toBe("Stravin");
    expect(formatDocumentTitle(null, undefined, "   ")).toBe("Stravin");
  });

  it("does not duplicate the Stravin suffix if already present as the last segment", () => {
    expect(formatDocumentTitle("Search", "Stravin")).toBe("Search · Stravin");
    expect(formatDocumentTitle("Stravin")).toBe("Stravin");
  });
});

describe("useDocumentTitle", () => {
  beforeEach(() => {
    document.title = "Stravin";
  });

  afterEach(() => {
    document.title = "Stravin";
  });

  it("sets document.title on mount and updates reactively", () => {
    const { rerender } = render(<TitleProbe title="Dashboard · Stravin" />);
    expect(document.title).toBe("Dashboard · Stravin");

    rerender(<TitleProbe title="acme/core · Code · Stravin" />);
    expect(document.title).toBe("acme/core · Code · Stravin");
  });

  it("ignores null, undefined, and empty titles", () => {
    document.title = "PR #42 · acme/core · Stravin";

    const { rerender } = render(<TitleProbe title={null} />);
    expect(document.title).toBe("PR #42 · acme/core · Stravin");

    rerender(<TitleProbe title={undefined} />);
    expect(document.title).toBe("PR #42 · acme/core · Stravin");

    rerender(<TitleProbe title="   " />);
    expect(document.title).toBe("PR #42 · acme/core · Stravin");
  });

  it("allows child detail pages to override a route-level fallback once async data loads", () => {
    const { rerender } = render(
      <ParentWithChild
        parentTitle="PR #42 · acme/core · Stravin"
        childTitle={null}
      />,
    );
    expect(document.title).toBe("PR #42 · acme/core · Stravin");

    rerender(
      <ParentWithChild
        parentTitle="PR #42 · acme/core · Stravin"
        childTitle="Add dark mode · #42 · acme/core · Stravin"
      />,
    );
    expect(document.title).toBe("Add dark mode · #42 · acme/core · Stravin");
  });
});
