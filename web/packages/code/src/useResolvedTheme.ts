import { useEffect, useState } from "react";
import type { ResolvedTheme } from "@stravin/ui";

function readDocumentTheme(): ResolvedTheme {
  if (typeof document !== "undefined") {
    const attr = document.documentElement.getAttribute("data-theme");
    if (attr === "light" || attr === "dark") {
      return attr;
    }
  }
  if (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-color-scheme: light)").matches
  ) {
    return "light";
  }
  return "dark";
}

/**
 * Tracks Stravin's active light/dark theme from `document.documentElement[data-theme]`,
 * staying synced with ThemeProvider/ThemeToggle while remaining safe when mounted standalone.
 */
export function useResolvedTheme(): ResolvedTheme {
  const [resolvedTheme, setResolvedTheme] = useState<ResolvedTheme>(readDocumentTheme);

  useEffect(() => {
    if (typeof document === "undefined") return;
    setResolvedTheme(readDocumentTheme());
    const observer = new MutationObserver(() => {
      setResolvedTheme(readDocumentTheme());
    });
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"],
    });
    return () => observer.disconnect();
  }, []);

  return resolvedTheme;
}
