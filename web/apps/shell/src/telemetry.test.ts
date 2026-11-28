import { afterEach, describe, expect, it } from "vitest";
import {
  BROWSER_SERVICE_NAME,
  TELEMETRY_IGNORE_URL_PATTERN,
  TELEMETRY_TRACES_URL,
  initBrowserTelemetry,
  type BrowserTelemetryHandle,
} from "./telemetry";

describe("initBrowserTelemetry", () => {
  let handle: BrowserTelemetryHandle | null = null;

  afterEach(async () => {
    if (handle) {
      await handle.shutdown();
      handle = null;
    }
  });

  it("no-ops in Vitest environment by default", () => {
    expect(initBrowserTelemetry()).toBeNull();
  });

  it("initializes WebTracerProvider when forced and shuts down cleanly", async () => {
    handle = initBrowserTelemetry({ force: true });
    expect(handle).not.toBeNull();
    expect(handle?.provider).toBeDefined();
    expect(BROWSER_SERVICE_NAME).toBe("stravin-web-browser");
    expect(TELEMETRY_TRACES_URL).toBe("/api/v1/telemetry/traces");

    await expect(handle?.shutdown()).resolves.toBeUndefined();
    handle = null;
  });

  it("matches relative and absolute telemetry proxy URLs in ignore pattern", () => {
    expect(TELEMETRY_IGNORE_URL_PATTERN.test("/api/v1/telemetry/traces")).toBe(
      true,
    );
    expect(
      TELEMETRY_IGNORE_URL_PATTERN.test(
        "http://localhost:3000/api/v1/telemetry/traces?debug=1",
      ),
    ).toBe(true);
    expect(TELEMETRY_IGNORE_URL_PATTERN.test("/api/v1/review/repos")).toBe(
      false,
    );
  });

  it("never throws if exporter construction fails", () => {
    const result = initBrowserTelemetry({
      force: true,
      createExporter: () => {
        throw new Error("simulated exporter failure");
      },
    });
    expect(result).toBeNull();
  });
});
