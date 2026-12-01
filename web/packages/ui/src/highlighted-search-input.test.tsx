import "@testing-library/jest-dom/vitest";
import { createRef } from "react";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import {
  HighlightedSearchInput,
  HighlightedSearchQuery,
  SEARCH_QUALIFIER_KEYS,
  tokenizeSearchQuery,
} from "./HighlightedSearchInput";

describe("tokenizeSearchQuery", () => {
  it("recognizes all 8 known qualifiers case-insensitively and preserves exact raw text", () => {
    const query =
      "repo:stravin-dev/platform ORG:stravin-dev lang:go Path:internal/web branch:main state:open status:passed TYPE:prs";
    const tokens = tokenizeSearchQuery(query);

    expect(tokens.map((t) => t.raw).join("")).toBe(query);

    const qualifiers = tokens.filter((t) => t.kind === "qualifier");
    expect(qualifiers).toHaveLength(SEARCH_QUALIFIER_KEYS.length);
    expect(qualifiers.map((q) => q.key)).toEqual([
      "repo",
      "org",
      "lang",
      "path",
      "branch",
      "state",
      "status",
      "type",
    ]);
    expect(qualifiers[1]?.prefix).toBe("ORG:");
    expect(qualifiers[1]?.value).toBe("stravin-dev");
    expect(qualifiers[7]?.prefix).toBe("TYPE:");
    expect(qualifiers[7]?.value).toBe("prs");
  });

  it("handles quoted values, negated qualifiers, mixed free text, and unknown foo:bar", () => {
    const query = 'repo:acme/platform -lang:js path:"foo bar/baz.ts" foo:bar NewHandler';
    const tokens = tokenizeSearchQuery(query);

    expect(tokens.map((t) => t.raw).join("")).toBe(query);
    expect(tokens).toEqual([
      {
        kind: "qualifier",
        raw: "repo:acme/platform",
        prefix: "repo:",
        key: "repo",
        value: "acme/platform",
        negated: false,
      },
      { kind: "whitespace", raw: " " },
      {
        kind: "qualifier",
        raw: "-lang:js",
        prefix: "-lang:",
        key: "lang",
        value: "js",
        negated: true,
      },
      { kind: "whitespace", raw: " " },
      {
        kind: "qualifier",
        raw: 'path:"foo bar/baz.ts"',
        prefix: "path:",
        key: "path",
        value: '"foo bar/baz.ts"',
        negated: false,
      },
      { kind: "whitespace", raw: " " },
      { kind: "text", raw: "foo:bar" },
      { kind: "whitespace", raw: " " },
      { kind: "text", raw: "NewHandler" },
    ]);
  });

  it("handles empty, whitespace-only, incomplete qualifiers, and unclosed quotes", () => {
    expect(tokenizeSearchQuery("")).toEqual([]);
    expect(tokenizeSearchQuery("   \t ")).toEqual([
      { kind: "whitespace", raw: "   \t " },
    ]);

    const incomplete = 'repo:  path:"unclosed phrase';
    const tokens = tokenizeSearchQuery(incomplete);
    expect(tokens.map((t) => t.raw).join("")).toBe(incomplete);
    expect(tokens[0]).toMatchObject({
      kind: "qualifier",
      key: "repo",
      prefix: "repo:",
      value: "",
    });
    expect(tokens[2]).toMatchObject({
      kind: "qualifier",
      key: "path",
      prefix: "path:",
      value: '"unclosed phrase',
    });
  });
});

describe("HighlightedSearchQuery", () => {
  it("renders qualifier tokens distinctly from free-text tokens", () => {
    const { container } = render(
      <HighlightedSearchQuery query='repo:acme/platform -lang:ts path:"src/a b" foo:bar auth' />,
    );

    const qualifiers = container.querySelectorAll('[data-search-token="qualifier"]');
    expect(qualifiers).toHaveLength(3);
    expect(qualifiers[0]).toHaveAttribute("data-qualifier-key", "repo");
    expect(qualifiers[0]?.textContent).toBe("repo:acme/platform");
    expect(qualifiers[1]).toHaveAttribute("data-qualifier-key", "lang");
    expect(qualifiers[1]).toHaveAttribute("data-qualifier-negated", "true");
    expect(qualifiers[2]).toHaveAttribute("data-qualifier-key", "path");
    expect(qualifiers[2]?.textContent).toBe('path:"src/a b"');

    const texts = container.querySelectorAll('[data-search-token="text"]');
    expect(Array.from(texts).map((el) => el.textContent)).toEqual(["foo:bar", "auth"]);
  });
});

describe("HighlightedSearchInput", () => {
  it("layers a transparent native input over a synchronized aria-hidden mirror and forwards ref/events", () => {
    const inputRef = createRef<HTMLInputElement>();
    const onChange = vi.fn();
    const onKeyDown = vi.fn();

    render(
      <HighlightedSearchInput
        ref={inputRef}
        aria-label="Search Stravin"
        value="repo:acme/platform NewHandler"
        onChange={onChange}
        onKeyDown={onKeyDown}
        placeholder="Search…"
      />,
    );

    const input = screen.getByRole("textbox", { name: "Search Stravin" }) as HTMLInputElement;
    expect(inputRef.current).toBe(input);
    expect(input).toHaveValue("repo:acme/platform NewHandler");
    expect(input.className).toContain("text-transparent");
    expect(input.className).toContain("caret-text-primary");

    const mirror = screen.getByTestId("highlighted-search-mirror");
    expect(mirror).toHaveAttribute("aria-hidden", "true");
    expect(mirror.querySelector('[data-search-token="qualifier"][data-qualifier-key="repo"]')?.textContent).toBe(
      "repo:acme/platform",
    );
    expect(mirror.querySelector('[data-search-token="text"]')?.textContent).toBe("NewHandler");

    // Scroll synchronization
    input.scrollLeft = 42;
    fireEvent.scroll(input);
    expect(mirror.scrollLeft).toBe(42);

    // Event forwarding
    fireEvent.change(input, { target: { value: "lang:go auth" } });
    expect(onChange).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(input, { key: "Escape" });
    expect(onKeyDown).toHaveBeenCalledTimes(1);
  });
});
