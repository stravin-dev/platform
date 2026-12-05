import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  MarkdownContent,
  isSafeMarkdownHref,
  parseMarkdownAlertType,
} from "./index";

describe("MarkdownContent & GitHub Alert admonitions", () => {
  it.each([
    ["NOTE", "note", "Note", "border-status-info", "text-status-info"],
    ["TIP", "tip", "Tip", "border-status-success", "text-status-success"],
    ["IMPORTANT", "important", "Important", "border-status-merged", "text-status-merged"],
    ["WARNING", "warning", "Warning", "border-status-warning", "text-status-warning"],
    ["CAUTION", "caution", "Caution", "border-status-danger", "text-status-danger"],
  ] as const)(
    "renders > [!%s] as a styled %s alert callout",
    (tag, expectedType, expectedTitle, borderClass, titleClass) => {
      const md = `> [!${tag}]\n> Useful message for ${expectedType}.`;
      const { container } = render(<MarkdownContent content={md} />);

      const alert = container.querySelector(`[data-markdown-alert="${expectedType}"]`);
      expect(alert).not.toBeNull();
      expect(alert).toHaveClass("border-l-[3px]", borderClass);
      expect(alert?.querySelector("svg")).not.toBeNull();
      expect(screen.getByText(expectedTitle)).toBeInTheDocument();
      expect(screen.getByText(expectedTitle).closest("p")).toHaveClass(titleClass);
      expect(screen.getByText(`Useful message for ${expectedType}.`)).toBeInTheDocument();
      expect(container.querySelector("blockquote")).toBeNull();
    },
  );

  it("matches alert markers case-insensitively per GFM spec", () => {
    expect(parseMarkdownAlertType("[!note]")).toBe("note");
    expect(parseMarkdownAlertType("[!TiP]")).toBe("tip");
    expect(parseMarkdownAlertType("[!UNKNOWN]")).toBeNull();

    const md = `> [!note]\n> Lowercase marker works.\n\n> [!cAuTiOn]\n> Mixed case marker works.`;
    const { container } = render(<MarkdownContent content={md} />);

    expect(container.querySelector('[data-markdown-alert="note"]')).not.toBeNull();
    expect(container.querySelector('[data-markdown-alert="caution"]')).not.toBeNull();
    expect(screen.getByText("Lowercase marker works.")).toBeInTheDocument();
    expect(screen.getByText("Mixed case marker works.")).toBeInTheDocument();
  });

  it("supports multi-line, multi-paragraph alert bodies and inline formatting", () => {
    const md = [
      "> [!IMPORTANT]",
      "> First line with **bold**, _italic_, and `inline_code`.",
      "> Continuation on next line.",
      ">",
      "> Second paragraph with [Stravin Docs](https://stravin.dev/docs).",
    ].join("\n");

    const { container } = render(<MarkdownContent content={md} />);

    const alert = container.querySelector('[data-markdown-alert="important"]');
    expect(alert).not.toBeNull();
    expect(alert?.querySelector("strong")).toHaveTextContent("bold");
    expect(alert?.querySelector("em")).toHaveTextContent("italic");
    expect(alert?.querySelector("code")).toHaveTextContent("inline_code");

    const link = screen.getByRole("link", { name: "Stravin Docs" });
    expect(link).toHaveAttribute("href", "https://stravin.dev/docs");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(link).toHaveAttribute("target", "_blank");

    const paragraphs = alert?.querySelectorAll(":scope > div > p");
    expect(paragraphs?.length).toBe(2);
  });

  it("leaves normal blockquotes and unknown [!FOOBAR] tags as standard blockquotes", () => {
    const md = [
      "> Regular quoted sentence.",
      "",
      "> [!FOOBAR]",
      "> Unknown tag stays a normal blockquote.",
    ].join("\n");

    const { container } = render(<MarkdownContent content={md} />);

    expect(container.querySelector("[data-markdown-alert]")).toBeNull();
    const quotes = container.querySelectorAll("blockquote");
    expect(quotes.length).toBe(2);
    expect(screen.getByText("Regular quoted sentence.")).toBeInTheDocument();
    expect(screen.getByText(/\[!FOOBAR\]/)).toBeInTheDocument();
  });

  it("renders headings, lists, and fenced code blocks cleanly", () => {
    const md = [
      "## Overview",
      "",
      "- First item",
      "- Second item",
      "",
      "```ts",
      "const x = 1;",
      "```",
    ].join("\n");

    const { container } = render(<MarkdownContent content={md} />);

    expect(container.querySelector("h2")).toHaveTextContent("Overview");
    expect(container.querySelectorAll("ul li")).toHaveLength(2);
    expect(container.querySelector("pre code")).toHaveTextContent("const x = 1;");
  });

  it("renders task list checkboxes, strikethrough, and underscore bold", () => {
    const md = [
      "- [ ] Pending task with ~~old~~ text",
      "- [x] Done task with __double bold__",
    ].join("\n");

    const { container } = render(<MarkdownContent content={md} />);

    const checkboxes = Array.from(
      container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'),
    );
    expect(checkboxes).toHaveLength(2);
    expect(checkboxes[0]?.checked).toBe(false);
    expect(checkboxes[0]?.disabled).toBe(true);
    expect(checkboxes[1]?.checked).toBe(true);
    expect(checkboxes[1]?.disabled).toBe(true);
    expect(container.querySelector("del")).toHaveTextContent("old");
    expect(container.querySelector("strong")).toHaveTextContent("double bold");
  });

  it("blocks XSS sinks including raw HTML, event handlers, and javascript:/data: links", () => {
    expect(isSafeMarkdownHref("https://stravin.dev")).toBe(true);
    expect(isSafeMarkdownHref("http://example.com/a")).toBe(true);
    expect(isSafeMarkdownHref("javascript:alert(1)")).toBe(false);
    expect(isSafeMarkdownHref("data:text/html,<script>alert(1)</script>")).toBe(false);
    expect(isSafeMarkdownHref("//evil.example/x")).toBe(false);

    const hostile = [
      "> [!WARNING]",
      "> <script>window.__xss = true;</script>",
      "> <img src=x onerror=alert(1)>",
      "> [bad js](javascript:alert(1)) and [bad data](data:text/html,boom)",
      "> [good link](https://stravin.dev)",
    ].join("\n");

    const { container } = render(<MarkdownContent content={hostile} />);

    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelectorAll("a")).toHaveLength(1);
    expect(screen.getByRole("link", { name: "good link" })).toHaveAttribute(
      "href",
      "https://stravin.dev",
    );
    expect(screen.getByText(/bad js/)).toBeInTheDocument();
  });
});
