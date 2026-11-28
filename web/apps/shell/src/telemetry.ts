import { OTLPTraceExporter } from "@opentelemetry/exporter-trace-otlp-http";
import { registerInstrumentations } from "@opentelemetry/instrumentation";
import { DocumentLoadInstrumentation } from "@opentelemetry/instrumentation-document-load";
import { FetchInstrumentation } from "@opentelemetry/instrumentation-fetch";
import { resourceFromAttributes } from "@opentelemetry/resources";
import {
  BatchSpanProcessor,
  WebTracerProvider,
} from "@opentelemetry/sdk-trace-web";
import { ATTR_SERVICE_NAME } from "@opentelemetry/semantic-conventions";

export const BROWSER_SERVICE_NAME = "stravin-web-browser";
export const TELEMETRY_TRACES_URL = "/api/v1/telemetry/traces";
export const TELEMETRY_IGNORE_URL_PATTERN =
  /\/api\/v1\/telemetry\/traces(?:\?|$)/;

export interface InitBrowserTelemetryOptions {
  /** Override environment guards (intended for unit tests). */
  force?: boolean;
  /** Override OTLP/HTTP trace ingest endpoint (defaults to /api/v1/telemetry/traces). */
  exporterUrl?: string;
  /** Override OTel service.name attribute (defaults to stravin-web-browser). */
  serviceName?: string;
  /** Optional custom span exporter factory (intended for unit tests). */
  createExporter?: (url: string) => OTLPTraceExporter;
}

export interface BrowserTelemetryHandle {
  provider: WebTracerProvider;
  shutdown: () => Promise<void>;
}

let activeHandle: BrowserTelemetryHandle | null = null;

function isTestOrSSREnvironment(): boolean {
  if (typeof window === "undefined" || typeof document === "undefined") {
    return true;
  }
  const metaEnv = (
    import.meta as unknown as { env?: Record<string, unknown> }
  ).env;
  if (metaEnv?.MODE === "test" || Boolean(metaEnv?.VITEST)) {
    return true;
  }
  const maybeProcess = (
    globalThis as unknown as { process?: { env?: Record<string, unknown> } }
  ).process;
  if (Boolean(maybeProcess?.env?.VITEST)) {
    return true;
  }
  return false;
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function buildSameOriginApiMatchers(): RegExp[] {
  const matchers: RegExp[] = [/^\/api\/v1\//];
  const origin = typeof window !== "undefined" ? window.location?.origin : "";
  if (origin && origin !== "null") {
    matchers.push(new RegExp(`^${escapeRegExp(origin)}/api/v1/`));
  }
  return matchers;
}

/**
 * Initializes OpenTelemetry Web SDK tracing for the Stravin SPA.
 * Propagates W3C traceparent headers on same-origin /api/v1/* requests and exports
 * spans via the BFF OTLP proxy (/api/v1/telemetry/traces).
 *
 * Safe no-op in SSR/Vitest environments; never throws into UI startup.
 */
export function initBrowserTelemetry(
  options: InitBrowserTelemetryOptions = {},
): BrowserTelemetryHandle | null {
  if (!options.force && isTestOrSSREnvironment()) {
    return null;
  }
  if (activeHandle && !options.force) {
    return activeHandle;
  }

  try {
    const exporterUrl = options.exporterUrl ?? TELEMETRY_TRACES_URL;
    const serviceName = options.serviceName ?? BROWSER_SERVICE_NAME;

    const exporter = options.createExporter
      ? options.createExporter(exporterUrl)
      : new OTLPTraceExporter({ url: exporterUrl });

    const provider = new WebTracerProvider({
      resource: resourceFromAttributes({
        [ATTR_SERVICE_NAME]: serviceName,
      }),
      spanProcessors: [new BatchSpanProcessor(exporter)],
    });

    provider.register();

    const unregister = registerInstrumentations({
      tracerProvider: provider,
      instrumentations: [
        new FetchInstrumentation({
          propagateTraceHeaderCorsUrls: buildSameOriginApiMatchers(),
          ignoreUrls: [TELEMETRY_IGNORE_URL_PATTERN],
        }),
        new DocumentLoadInstrumentation(),
      ],
    });

    const handle: BrowserTelemetryHandle = {
      provider,
      shutdown: async () => {
        try {
          unregister();
          await provider.shutdown();
        } finally {
          if (activeHandle === handle) {
            activeHandle = null;
          }
        }
      },
    };

    activeHandle = handle;
    return handle;
  } catch {
    return null;
  }
}
