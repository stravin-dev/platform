import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { initTheme } from "@stravin/ui";
import { App } from "./App";
import { initBrowserTelemetry } from "./telemetry";
import "./styles.css";

initTheme();
initBrowserTelemetry();

const rootEl = document.getElementById("root");
if (!rootEl) {
  throw new Error("Missing #root mount element");
}

createRoot(rootEl).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
