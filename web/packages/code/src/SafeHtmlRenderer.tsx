import { createElement, Fragment, useMemo, type ReactNode } from "react";

const ALLOWED_TAGS = new Set([
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "p",
  "br",
  "hr",
  "blockquote",
  "pre",
  "code",
  "ul",
  "ol",
  "li",
  "strong",
  "b",
  "em",
  "i",
  "del",
  "s",
  "a",
  "img",
  "table",
  "thead",
  "tbody",
  "tr",
  "th",
  "td",
  "dl",
  "dt",
  "dd",
  "details",
  "summary",
  "span",
  "div",
]);

const DROP_SUBTREE_TAGS = new Set([
  "script",
  "style",
  "iframe",
  "object",
  "embed",
  "applet",
  "svg",
  "math",
  "form",
  "input",
  "button",
  "textarea",
  "select",
  "meta",
  "link",
  "base",
  "noscript",
  "template",
  "frame",
  "frameset",
]);

const VOID_TAGS = new Set(["br", "hr", "img"]);

const TAG_CLASSES: Record<string, string> = {
  h1: "mb-3 mt-1 border-b border-border-subtle pb-2 font-display text-xl font-bold text-limestone-50",
  h2: "mb-2.5 mt-5 border-b border-border-subtle/70 pb-1.5 font-display text-lg font-semibold text-limestone-50",
  h3: "mb-2 mt-4 font-display text-base font-semibold text-limestone-50",
  h4: "mb-1.5 mt-3 font-display text-sm font-semibold text-limestone-50",
  p: "my-2.5 text-sm leading-relaxed text-text-primary/90",
  ul: "my-2.5 list-disc space-y-1 pl-5 text-sm text-text-primary/90",
  ol: "my-2.5 list-decimal space-y-1 pl-5 text-sm text-text-primary/90",
  li: "leading-relaxed",
  blockquote: "my-3 border-l-2 border-strata-teal/70 pl-3.5 text-sm italic text-text-muted",
  pre: "my-3 overflow-x-auto rounded-lg border border-border-subtle bg-basalt-950 p-3.5 font-mono text-xs leading-relaxed text-glacier-mint",
  code: "rounded bg-basalt-950/90 px-1.5 py-0.5 font-mono text-xs text-glacier-mint",
  a: "text-glacier-mint underline-offset-2 hover:underline",
  hr: "my-4 border-border-subtle",
  table: "my-3 w-full border-collapse text-left text-xs",
  th: "border border-border-subtle bg-basalt-950 px-3 py-2 font-semibold text-limestone-50",
  td: "border border-border-subtle px-3 py-2 text-text-primary/90",
  img: "my-2 max-w-full rounded-md border border-border-subtle",
};

export function isSafeHref(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  if (trimmed.startsWith("#") || trimmed.startsWith("/") || trimmed.startsWith("./") || trimmed.startsWith("../")) {
    return !trimmed.startsWith("//");
  }
  try {
    const parsed = new URL(trimmed);
    return (
      parsed.protocol === "https:" ||
      parsed.protocol === "http:" ||
      parsed.protocol === "mailto:"
    );
  } catch {
    return false;
  }
}

export function isSafeImgSrc(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  if (trimmed.startsWith("/") || trimmed.startsWith("./") || trimmed.startsWith("../")) {
    return !trimmed.startsWith("//");
  }
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === "https:" || parsed.protocol === "http:";
  } catch {
    return false;
  }
}

function convertDomNode(node: ChildNode, key: string): ReactNode {
  if (node.nodeType === 3) {
    return node.textContent ?? "";
  }
  if (node.nodeType !== 1) {
    return null;
  }

  const el = node as Element;
  const tag = el.tagName.toLowerCase();

  if (DROP_SUBTREE_TAGS.has(tag)) {
    return null;
  }

  const children: ReactNode[] = [];
  if (!VOID_TAGS.has(tag)) {
    el.childNodes.forEach((child, idx) => {
      const rendered = convertDomNode(child, `${key}-${idx}`);
      if (rendered !== null && rendered !== "") {
        children.push(rendered);
      }
    });
  }

  if (!ALLOWED_TAGS.has(tag)) {
    return createElement(Fragment, { key }, ...children);
  }

  const props: Record<string, unknown> = { key };
  const cls = TAG_CLASSES[tag];
  if (cls) {
    props.className = cls;
  }

  const title = el.getAttribute("title");
  if (title) {
    props.title = title;
  }

  if (tag === "a") {
    const href = el.getAttribute("href") ?? "";
    if (isSafeHref(href)) {
      props.href = href.trim();
      if (/^https?:\/\//i.test(href.trim())) {
        props.target = "_blank";
        props.rel = "noopener noreferrer";
      }
    } else {
      // Strip unsafe href (e.g. javascript:, data:, vbscript:) by rendering as plain text span.
      return createElement("span", { key }, ...children);
    }
  } else if (tag === "img") {
    const src = el.getAttribute("src") ?? "";
    if (!isSafeImgSrc(src)) {
      return null;
    }
    props.src = src.trim();
    props.alt = el.getAttribute("alt") ?? "";
    props.loading = "lazy";
  }

  if (VOID_TAGS.has(tag)) {
    return createElement(tag, props);
  }
  return createElement(tag, props, ...children);
}

export interface SafeHtmlRendererProps {
  html: string;
  fallbackText?: string;
}

/**
 * Renders BFF-sanitized README HTML into React elements with zero raw HTML injection sinks.
 * Uses DOMParser + a strict tag/attribute/URL allowlist for defense-in-depth XSS protection.
 */
export function SafeHtmlRenderer({ html, fallbackText }: SafeHtmlRendererProps) {
  const nodes = useMemo(() => {
    const source = html.trim();
    if (!source) return null;
    if (typeof DOMParser === "undefined") {
      return null;
    }
    const doc = new DOMParser().parseFromString(source, "text/html");
    const out: ReactNode[] = [];
    doc.body.childNodes.forEach((child, idx) => {
      const rendered = convertDomNode(child, `n-${idx}`);
      if (rendered !== null && rendered !== "") {
        out.push(rendered);
      }
    });
    return out;
  }, [html]);

  if (nodes && nodes.length > 0) {
    return <div className="min-w-0 break-words">{nodes}</div>;
  }

  if (fallbackText) {
    return (
      <pre className="overflow-x-auto whitespace-pre-wrap font-mono text-xs leading-relaxed text-text-primary/90">
        {fallbackText}
      </pre>
    );
  }

  return (
    <p className="text-xs text-text-muted">README content is empty.</p>
  );
}
