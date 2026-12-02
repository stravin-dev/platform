import { createElement, Fragment, useMemo, type ReactNode } from "react";
import {
  MarkdownAlert,
  matchMarkdownAlertMarker,
  type MarkdownAlertType,
} from "@stravin/ui";

const ALERT_CLASS_MAP: Record<string, MarkdownAlertType> = {
  "markdown-alert-note": "note",
  "markdown-alert-tip": "tip",
  "markdown-alert-important": "important",
  "markdown-alert-warning": "warning",
  "markdown-alert-caution": "caution",
};

function detectAlertClass(el: Element): MarkdownAlertType | null {
  const cls = el.getAttribute("class");
  if (!cls) return null;
  const tokens = cls.trim().split(/\s+/);
  if (!tokens.includes("markdown-alert")) return null;
  for (const token of tokens) {
    const mapped = ALERT_CLASS_MAP[token.toLowerCase()];
    if (mapped) return mapped;
  }
  return null;
}

function tryConvertBlockquoteAlert(el: Element, key: string): ReactNode | null {
  const childNodes = Array.from(el.childNodes);
  let firstElemIdx = -1;
  for (let i = 0; i < childNodes.length; i++) {
    const child = childNodes[i];
    if (child?.nodeType === 3 && (child.textContent ?? "").trim() === "") {
      continue;
    }
    if (child?.nodeType === 1) {
      firstElemIdx = i;
    }
    break;
  }
  if (firstElemIdx < 0) return null;

  const firstEl = childNodes[firstElemIdx] as Element;
  if (firstEl.tagName.toLowerCase() !== "p") return null;

  const firstPChildren = Array.from(firstEl.childNodes);
  let firstTextIdx = -1;
  for (let i = 0; i < firstPChildren.length; i++) {
    const node = firstPChildren[i];
    if (node?.nodeType === 3) {
      if ((node.textContent ?? "").trim() === "") continue;
      firstTextIdx = i;
    }
    break;
  }
  if (firstTextIdx < 0) return null;

  const firstTextNode = firstPChildren[firstTextIdx]!;
  const matched = matchMarkdownAlertMarker(firstTextNode.textContent ?? "");
  if (!matched) return null;

  const remainingFirstP: ReactNode[] = [];
  if (matched.remainder) {
    remainingFirstP.push(matched.remainder);
  }
  let skipLeadingBr = matched.remainder === "";
  for (let i = firstTextIdx + 1; i < firstPChildren.length; i++) {
    const child = firstPChildren[i]!;
    if (
      skipLeadingBr &&
      child.nodeType === 1 &&
      (child as Element).tagName.toLowerCase() === "br"
    ) {
      skipLeadingBr = false;
      continue;
    }
    if (skipLeadingBr && child.nodeType === 3 && (child.textContent ?? "").trim() === "") {
      continue;
    }
    skipLeadingBr = false;
    const rendered = convertDomNode(child, `${key}-p0-${i}`);
    if (rendered !== null && rendered !== "") {
      remainingFirstP.push(rendered);
    }
  }

  const alertBody: ReactNode[] = [];
  if (remainingFirstP.length > 0) {
    alertBody.push(
      createElement("p", { key: `${key}-p0`, className: TAG_CLASSES.p }, ...remainingFirstP),
    );
  }
  for (let i = firstElemIdx + 1; i < childNodes.length; i++) {
    const rendered = convertDomNode(childNodes[i]!, `${key}-b-${i}`);
    if (rendered !== null && rendered !== "") {
      alertBody.push(rendered);
    }
  }

  return createElement(MarkdownAlert, { key, type: matched.type }, ...alertBody);
}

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
  h1: "mb-3 mt-1 border-b border-border-subtle pb-2 font-display text-xl font-bold text-text-primary",
  h2: "mb-2.5 mt-5 border-b border-border-subtle/70 pb-1.5 font-display text-lg font-semibold text-text-primary",
  h3: "mb-2 mt-4 font-display text-base font-semibold text-text-primary",
  h4: "mb-1.5 mt-3 font-display text-sm font-semibold text-text-primary",
  p: "my-2.5 text-sm leading-relaxed text-text-primary/90",
  ul: "my-2.5 list-disc space-y-1 pl-5 text-sm text-text-primary/90",
  ol: "my-2.5 list-decimal space-y-1 pl-5 text-sm text-text-primary/90",
  li: "leading-relaxed",
  blockquote: "my-3 border-l-2 border-strata-teal/70 pl-3.5 text-sm italic text-text-muted",
  pre: "my-3 overflow-x-auto rounded-lg border border-border-subtle bg-canvas p-3.5 font-mono text-xs leading-relaxed text-link",
  code: "rounded bg-canvas/90 px-1.5 py-0.5 font-mono text-xs text-link",
  a: "text-link underline-offset-2 hover:underline",
  hr: "my-4 border-border-subtle",
  table: "my-3 w-full border-collapse text-left text-xs",
  th: "border border-border-subtle bg-canvas px-3 py-2 font-semibold text-text-primary",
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

  if (tag === "blockquote") {
    const alertNode = tryConvertBlockquoteAlert(el, key);
    if (alertNode !== null) {
      return alertNode;
    }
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

  if (tag === "div") {
    const alertType = detectAlertClass(el);
    if (alertType) {
      return createElement(MarkdownAlert, { key, type: alertType }, ...children);
    }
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
