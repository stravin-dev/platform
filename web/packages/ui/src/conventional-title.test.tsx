import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  ConventionalTitle,
  parseConventionalCommitTitle,
  type ConventionalCommitType,
} from "./ConventionalTitle";

describe("parseConventionalCommitTitle", () => {
  it.each<[ConventionalCommitType, string]>([
    ["feat", "Feat"],
    ["fix", "Fix"],
    ["docs", "Docs"],
    ["style", "Style"],
    ["refactor", "Refactor"],
    ["perf", "Perf"],
    ["test", "Test"],
    ["build", "Build"],
    ["ci", "CI"],
    ["chore", "Chore"],
    ["revert", "Revert"],
  ])("parses type %s with label %s", (type, label) => {
    expect(parseConventionalCommitTitle(`${type}: short description`)).toEqual({
      type,
      label,
      scope: null,
      breaking: false,
      description: "short description",
    });
  });

  it("parses single and multi-segment scopes", () => {
    expect(
      parseConventionalCommitTitle(
        "fix(code,web): viewport-height scrollable and resizable file viewer tree",
      ),
    ).toEqual({
      type: "fix",
      label: "Fix",
      scope: "code,web",
      breaking: false,
      description: "viewport-height scrollable and resizable file viewer tree",
    });
  });

  it("parses breaking change indicator with and without scope", () => {
    expect(parseConventionalCommitTitle("feat!: drop v1 endpoints")).toEqual({
      type: "feat",
      label: "Feat",
      scope: null,
      breaking: true,
      description: "drop v1 endpoints",
    });

    expect(parseConventionalCommitTitle("refactor(api)!: rename auth header")).toEqual({
      type: "refactor",
      label: "Refactor",
      scope: "api",
      breaking: true,
      description: "rename auth header",
    });
  });

  it("handles case-insensitive types", () => {
    expect(parseConventionalCommitTitle("CI(github): update workflow matrix")).toEqual({
      type: "ci",
      label: "CI",
      scope: "github",
      breaking: false,
      description: "update workflow matrix",
    });

    expect(parseConventionalCommitTitle("FIX: handle nil pointer")).toEqual({
      type: "fix",
      label: "Fix",
      scope: null,
      breaking: false,
      description: "handle nil pointer",
    });
  });

  it("returns null for non-conventional titles", () => {
    expect(parseConventionalCommitTitle("Initial commit")).toBeNull();
    expect(parseConventionalCommitTitle("Merge pull request #42 from stravin/main")).toBeNull();
    expect(parseConventionalCommitTitle("wip: draft changes")).toBeNull();
    expect(parseConventionalCommitTitle("fix:no space after colon")).toBeNull();
    expect(parseConventionalCommitTitle("fix(): empty scope")).toBeNull();
    expect(parseConventionalCommitTitle("fix(   ): whitespace scope")).toBeNull();
    expect(parseConventionalCommitTitle("feat:   ")).toBeNull();
    expect(parseConventionalCommitTitle("feat: desc\nnext line")).toBeNull();
    expect(parseConventionalCommitTitle("")).toBeNull();
  });

  it("handles long adversarial whitespace inputs in linear time", () => {
    const start = performance.now();
    expect(parseConventionalCommitTitle(`ci: ${"  ".repeat(25_000)}\n`)).toBeNull();
    expect(parseConventionalCommitTitle(`ci: ${" ".repeat(25_000)}ok`)).toEqual({
      type: "ci",
      label: "CI",
      scope: null,
      breaking: false,
      description: "ok",
    });
    expect(performance.now() - start).toBeLessThan(200);
  });
});

describe("ConventionalTitle", () => {
  it("renders type pill, muted scope with colon, and description", () => {
    const raw =
      "fix(code,web): viewport-height scrollable and resizable file viewer tree";
    const { container } = render(<ConventionalTitle text={raw} />);

    const wrapper = container.querySelector('[data-conventional-type="fix"]');
    expect(wrapper).not.toBeNull();
    expect(wrapper).toHaveAttribute("title", raw);

    expect(screen.getByTestId("conventional-type-pill")).toHaveTextContent("Fix");
    expect(screen.getByTestId("conventional-scope")).toHaveTextContent("code,web:");
    expect(screen.getByTestId("conventional-description")).toHaveTextContent(
      "viewport-height scrollable and resizable file viewer tree",
    );
  });

  it("omits scope element when no scope is present", () => {
    render(<ConventionalTitle text="docs: update architecture overview" />);

    expect(screen.getByTestId("conventional-type-pill")).toHaveTextContent("Docs");
    expect(screen.queryByTestId("conventional-scope")).not.toBeInTheDocument();
    expect(screen.getByTestId("conventional-description")).toHaveTextContent(
      "update architecture overview",
    );
  });

  it("renders breaking indicator on type pill", () => {
    const { container } = render(
      <ConventionalTitle text="feat(auth)!: require passkey attestation" />,
    );

    const wrapper = container.querySelector('[data-conventional-type="feat"]');
    expect(wrapper).toHaveAttribute("data-breaking", "true");
    expect(screen.getByTestId("conventional-type-pill")).toHaveTextContent("Feat!");
    expect(screen.getByTestId("conventional-scope")).toHaveTextContent("auth:");
    expect(screen.getByTestId("conventional-description")).toHaveTextContent(
      "require passkey attestation",
    );
  });

  it("renders non-conventional titles verbatim without extra wrapper markup", () => {
    const { container } = render(
      <ConventionalTitle text="Update README with deployment steps" />,
    );

    expect(container.textContent).toBe("Update README with deployment steps");
    expect(container.querySelector("[data-conventional-type]")).toBeNull();
    expect(screen.queryByTestId("conventional-type-pill")).not.toBeInTheDocument();
  });
});
