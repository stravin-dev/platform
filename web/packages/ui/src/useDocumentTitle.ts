import { useEffect } from "react";

export const DOCUMENT_TITLE_SUFFIX = "Stravin";
export const DOCUMENT_TITLE_SEPARATOR = " · ";

export function formatDocumentTitle(
  ...parts: ReadonlyArray<string | null | undefined>
): string {
  const cleaned = parts
    .map((part) => (typeof part === "string" ? part.trim() : ""))
    .filter((part) => part.length > 0);

  if (cleaned.length === 0) {
    return DOCUMENT_TITLE_SUFFIX;
  }

  if (cleaned[cleaned.length - 1] === DOCUMENT_TITLE_SUFFIX) {
    return cleaned.join(DOCUMENT_TITLE_SEPARATOR);
  }

  return [...cleaned, DOCUMENT_TITLE_SUFFIX].join(DOCUMENT_TITLE_SEPARATOR);
}

export function useDocumentTitle(title: string | null | undefined): void {
  useEffect(() => {
    if (typeof document === "undefined") {
      return;
    }
    const trimmed = typeof title === "string" ? title.trim() : "";
    if (!trimmed) {
      return;
    }
    document.title = trimmed;
  }, [title]);
}
