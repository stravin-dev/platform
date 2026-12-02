import {
  MarkdownContent,
  isSafeMarkdownHref,
  type MarkdownContentProps,
} from "@stravin/ui";

export type SafeMarkdownProps = MarkdownContentProps;

export const isSafeMarkdownUrl = isSafeMarkdownHref;

/**
 * Compatibility wrapper around `@stravin/ui`'s `MarkdownContent`.
 * Pure-React Markdown renderer with zero dangerouslySetInnerHTML sinks.
 */
export function SafeMarkdown(props: SafeMarkdownProps) {
  return <MarkdownContent {...props} />;
}
