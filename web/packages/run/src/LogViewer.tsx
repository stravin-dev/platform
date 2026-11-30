import { useEffect, useMemo, useState } from "react";
import { Badge, useAuth, type LogChunk, type WorkflowJob } from "@stravin/ui";
import { isExternalRunnerPool, parseAnsiSegments } from "./ansi";

export interface LogViewerProps {
  job: WorkflowJob;
  initialChunks?: LogChunk[];
}

export function LogViewer({ job, initialChunks }: LogViewerProps) {
  const { client } = useAuth();
  const [chunks, setChunks] = useState<LogChunk[]>(initialChunks ?? []);
  const [streamState, setStreamState] = useState<"connecting" | "live" | "eof" | "error">(
    initialChunks ? "eof" : "connecting",
  );
  const [search, setSearch] = useState("");
  const [collapsedSteps, setCollapsedSteps] = useState<Record<string, boolean>>({});

  const streamUrl = client.jobLogStreamUrl(job.id);

  useEffect(() => {
    if (initialChunks) {
      setChunks(initialChunks);
      setStreamState("eof");
      return;
    }

    setChunks([]);
    setCollapsedSteps({});
    setStreamState("connecting");

    if (typeof EventSource === "undefined") {
      setStreamState("eof");
      return;
    }

    const es = new EventSource(streamUrl, { withCredentials: true });

    const onOpen = () => setStreamState("live");
    const onLog = (evt: MessageEvent) => {
      try {
        const parsed = JSON.parse(String(evt.data)) as LogChunk;
        setStreamState("live");
        setChunks((prev) =>
          prev.some((c) => c.sequence === parsed.sequence) ? prev : [...prev, parsed],
        );
      } catch {
        // Ignore malformed frame.
      }
    };
    const onEof = () => {
      setStreamState("eof");
      es.close();
    };
    const onError = () => {
      setStreamState((prev) => (prev === "eof" ? "eof" : "error"));
    };

    es.addEventListener("open", onOpen);
    es.addEventListener("log", onLog as EventListener);
    es.addEventListener("eof", onEof);
    es.addEventListener("error", onError);

    return () => {
      es.close();
    };
  }, [initialChunks, job.id, streamUrl]);

  const steps = useMemo(() => {
    const query = search.trim().toLowerCase();
    const map = new Map<string, LogChunk[]>();
    for (const chunk of chunks) {
      const stepKey = chunk.step_id || "default";
      if (query && !chunk.data.toLowerCase().includes(query) && !stepKey.toLowerCase().includes(query)) {
        continue;
      }
      const list = map.get(stepKey) ?? [];
      list.push(chunk);
      map.set(stepKey, list);
    }
    return Array.from(map.entries());
  }, [chunks, search]);

  const external = isExternalRunnerPool(job.runner_pool);

  const toggleStep = (stepId: string) => {
    setCollapsedSteps((prev) => ({ ...prev, [stepId]: !prev[stepId] }));
  };

  return (
    <section
      aria-label="Step log viewer"
      className="overflow-hidden rounded-lg border border-border-subtle bg-surface"
    >
      <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-2.5">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-mono text-xs font-semibold text-text-primary">
            {job.name || job.job_key}
          </span>
          <Badge variant={external ? "review" : "core"}>
            {external ? `External OIDC · ${job.runner_pool}` : `Hosted · ${job.runner_pool || "hosted-default"}`}
          </Badge>
          {streamState === "live" && (
            <Badge variant="run">● Live</Badge>
          )}
          {streamState === "eof" && (
            <Badge variant="neutral">Stream complete</Badge>
          )}
          {streamState === "error" && (
            <Badge variant="warning">Disconnected</Badge>
          )}
        </div>

        <div className="flex items-center gap-2">
          <input
            type="search"
            aria-label="Search step logs"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search step logs…"
            className="rounded-md border border-border-subtle bg-canvas px-2.5 py-1 text-xs text-text-primary outline-none focus:border-link"
          />
          <a
            href={streamUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="rounded-md border border-border-subtle bg-canvas px-2.5 py-1 text-xs text-text-muted hover:text-text-primary"
          >
            Raw log
          </a>
        </div>
      </header>

      <div className="divide-y divide-border-subtle bg-canvas font-mono text-xs">
        {steps.length === 0 ? (
          <div className="px-4 py-6 text-text-muted">
            {search
              ? "No log lines match your filter."
              : streamState === "connecting"
                ? "Connecting to live log stream…"
                : "No log output recorded for this job."}
          </div>
        ) : (
          steps.map(([stepId, stepChunks], idx) => {
            const isLast = idx === steps.length - 1;
            const collapsed = collapsedSteps[stepId] ?? (!isLast && !search);
            return (
              <div key={stepId}>
                <button
                  type="button"
                  onClick={() => toggleStep(stepId)}
                  aria-expanded={!collapsed}
                  className="flex w-full cursor-pointer items-center justify-between gap-2 bg-surface/60 px-4 py-2 text-left text-xs hover:bg-surface"
                >
                  <span className="flex items-center gap-2 text-text-primary">
                    <span aria-hidden="true" className="text-text-muted">
                      {collapsed ? "▸" : "▾"}
                    </span>
                    <span>{stepId}</span>
                  </span>
                  <span className="text-[11px] text-text-muted">
                    {stepChunks.length} {stepChunks.length === 1 ? "line" : "lines"}
                  </span>
                </button>

                {!collapsed && (
                  <div className="space-y-0.5 overflow-x-auto px-4 py-2.5 leading-relaxed">
                    {stepChunks.map((chunk) => {
                      const segments = parseAnsiSegments(chunk.data);
                      const ts = chunk.timestamp
                        ? chunk.timestamp.slice(11, 23)
                        : "";
                      return (
                        <div key={`${stepId}-${chunk.sequence}`} className="flex gap-3 whitespace-pre">
                          {ts && (
                            <span className="select-none text-text-muted/60">
                              {ts}
                            </span>
                          )}
                          <span className="text-text-primary">
                            {segments.map((seg, segIdx) => (
                              <span key={segIdx} className={seg.className || undefined}>
                                {seg.text}
                              </span>
                            ))}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </section>
  );
}
