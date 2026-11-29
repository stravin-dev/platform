import "@testing-library/jest-dom/vitest";
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { OrgPathLabel } from "./OrgPathLabel";

afterEach(() => {
  cleanup();
});

describe("OrgPathLabel", () => {
  it("renders a root org as a single span without muted parents or wbr elements", () => {
    const { container } = render(<OrgPathLabel path="hello" />);

    const wrapper = container.firstElementChild as HTMLElement;
    expect(wrapper.tagName).toBe("SPAN");
    expect(wrapper).toHaveAttribute("title", "hello");
    expect(wrapper).toHaveClass("break-words");
    expect(wrapper).toHaveTextContent("hello");
    expect(wrapper.querySelectorAll("wbr")).toHaveLength(0);
    expect(wrapper.querySelectorAll("span")).toHaveLength(0);
  });

  it("renders a 2-level sub-org with muted parent prefix, wbr after slash, and bold leaf", () => {
    const { container } = render(<OrgPathLabel path="hello/world" />);

    const wrapper = container.firstElementChild as HTMLElement;
    expect(wrapper).toHaveAttribute("title", "hello/world");
    expect(wrapper).toHaveClass("break-words");
    expect(wrapper).toHaveTextContent("hello/world");

    const spans = wrapper.querySelectorAll("span");
    expect(spans).toHaveLength(2);
    expect(spans[0]).toHaveTextContent("hello/");
    expect(spans[0]).toHaveClass("font-normal", "text-text-muted");
    expect(spans[1]).toHaveTextContent("world");
    expect(spans[1]).toHaveClass("font-semibold");

    const wbrs = wrapper.querySelectorAll("wbr");
    expect(wbrs).toHaveLength(1);
    expect(spans[0]?.nextElementSibling?.tagName).toBe("WBR");
  });

  it("renders a 4-level sub-org with muted prefixes and wbr after each slash", () => {
    const fullPath = "acme-corp/engineering/platform/payments";
    const { container } = render(
      <OrgPathLabel path={fullPath} className="custom-class" />,
    );

    const wrapper = container.firstElementChild as HTMLElement;
    expect(wrapper).toHaveAttribute("title", fullPath);
    expect(wrapper).toHaveClass("break-words", "custom-class");
    expect(wrapper).toHaveTextContent(fullPath);

    const spans = wrapper.querySelectorAll("span");
    expect(spans).toHaveLength(4);
    expect(spans[0]).toHaveTextContent("acme-corp/");
    expect(spans[1]).toHaveTextContent("engineering/");
    expect(spans[2]).toHaveTextContent("platform/");
    for (let i = 0; i < 3; i += 1) {
      expect(spans[i]).toHaveClass("font-normal", "text-text-muted");
      expect(spans[i]?.nextElementSibling?.tagName).toBe("WBR");
    }

    expect(spans[3]).toHaveTextContent("payments");
    expect(spans[3]).toHaveClass("font-semibold");
    expect(wrapper.querySelectorAll("wbr")).toHaveLength(3);
  });
});
