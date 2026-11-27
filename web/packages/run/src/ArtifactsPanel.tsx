import { useEffect, useState } from "react";
import { Badge, Panel, useAuth, type RunArtifact } from "@stravin/ui";

export interface ArtifactsPanelProps {
  runId: string;
  initialArtifacts?: RunArtifact[];
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

export function ArtifactsPanel({ runId, initialArtifacts }: ArtifactsPanelProps) {
  const { client } = useAuth();
  const [artifacts, setArtifacts] = useState<RunArtifact[]>(initialArtifacts ?? []);
  const [loading, setLoading] = useState(!initialArtifacts);

  useEffect(() => {
    if (initialArtifacts) {
      setArtifacts(initialArtifacts);
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    client
      .listRunArtifacts(runId)
      .then((list) => {
        if (!cancelled) setArtifacts(list);
      })
      .catch(() => {
        if (!cancelled) setArtifacts([]);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [client, initialArtifacts, runId]);

  return (
    <Panel
      title="Artifacts"
      description="Content-addressed build archives verified with SHA-256 digests."
      actions={<Badge variant="neutral">{artifacts.length}</Badge>}
    >
      {loading ? (
        <p className="text-xs text-text-muted">Loading artifacts…</p>
      ) : artifacts.length === 0 ? (
        <p className="text-xs text-text-muted">No artifacts published for this run.</p>
      ) : (
        <ul className="divide-y divide-border-subtle text-xs">
          {artifacts.map((art) => (
            <li
              key={art.artifact_id}
              className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0"
            >
              <div className="min-w-0 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono font-semibold text-limestone-50">
                    {art.name}
                  </span>
                  <Badge variant="neutral">{art.archive_format || "tar.zst"}</Badge>
                  <span className="text-text-muted">
                    {formatBytes(art.total_bytes)} · {art.file_count} files
                  </span>
                </div>
                {art.archive_sha256 && (
                  <p className="truncate font-mono text-[11px] text-text-muted">
                    sha256:{art.archive_sha256}
                  </p>
                )}
              </div>
              <a
                href={client.artifactDownloadUrl(art.artifact_id)}
                target="_blank"
                rel="noopener noreferrer"
                className="rounded-md border border-strata-teal/40 bg-strata-teal/15 px-2.5 py-1 font-medium text-glacier-mint hover:bg-strata-teal/25"
              >
                Download
              </a>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  );
}
