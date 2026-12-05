import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { applyPlaygroundTheme, parsePlaygroundParams } from "./bridge";
import { PlaygroundApp } from "./PlaygroundApp";
import "./styles.css";

const initial = parsePlaygroundParams(window.location.search);
applyPlaygroundTheme(initial.theme ?? "dark");

const rootEl = document.getElementById("root");
if (!rootEl) {
  throw new Error("Missing #root mount element");
}

createRoot(rootEl).render(
  <StrictMode>
    <PlaygroundApp />
  </StrictMode>,
);
