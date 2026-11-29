import { useMemo } from "react";
import { getFiletypeFromFileName, type SupportedLanguages } from "@pierre/diffs";
import { File } from "@pierre/diffs/react";
import { Badge, type RepoBlobResponse, type ResolvedTheme } from "@stravin/ui";

const WELL_KNOWN_FILENAMES: Record<string, SupportedLanguages> = {
  makefile: "makefile",
  gnumakefile: "makefile",
  bsdmakefile: "makefile",
  dockerfile: "dockerfile",
  containerfile: "dockerfile",
  jenkinsfile: "groovy",
  vagrantfile: "ruby",
  gemfile: "ruby",
  rakefile: "ruby",
  podfile: "ruby",
  fastfile: "ruby",
  "go.mod": "go",
  "go.sum": "go",
  "go.work": "go",
  "cargo.toml": "toml",
  "cargo.lock": "toml",
  "pyproject.toml": "toml",
  "zensical.toml": "toml",
  "cmakelists.txt": "cmake",
  ".gitignore": "ini",
  ".gitattributes": "ini",
  ".gitmodules": "ini",
  ".dockerignore": "ini",
  ".npmignore": "ini",
  ".editorconfig": "ini",
  ".env": "dotenv",
  ".bashrc": "bash",
  ".bash_profile": "bash",
  ".zshrc": "zsh",
  ".zprofile": "zsh",
  ".profile": "shellscript",
  procfile: "yaml",
};

/**
 * Resolves a Shiki / @pierre/diffs language identifier from well-known filenames,
 * filename prefixes (e.g. Dockerfile.prod, .env.local), or file extensions.
 */
export function detectCodeLanguage(filePath: string): SupportedLanguages {
  const baseName = filePath.split(/[/\\]/).pop() ?? filePath;
  const lower = baseName.toLowerCase();

  const exact = WELL_KNOWN_FILENAMES[lower];
  if (exact) return exact;

  if (lower.startsWith("dockerfile.") || lower.startsWith("containerfile.")) {
    return "dockerfile";
  }
  if (lower.startsWith("makefile.") || lower.startsWith("gnumakefile.")) {
    return "makefile";
  }
  if (lower.startsWith(".env.")) {
    return "dotenv";
  }

  return getFiletypeFromFileName(filePath);
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

export interface CodeBlobViewerProps {
  blob: RepoBlobResponse;
  rawUrl: string;
  resolvedTheme: ResolvedTheme;
}

export function CodeBlobViewer({
  blob,
  rawUrl,
  resolvedTheme,
}: CodeBlobViewerProps) {
  const lang = useMemo(() => detectCodeLanguage(blob.path), [blob.path]);

  const fileContents = useMemo(
    () => ({
      name: blob.path,
      contents: blob.content ?? "",
      lang,
      cacheKey: `${blob.oid}:${blob.path}`,
    }),
    [blob.content, blob.oid, blob.path, lang],
  );

  const fileOptions = useMemo(
    () => ({
      themeType: resolvedTheme,
      disableFileHeader: true,
      overflow: "scroll" as const,
    }),
    [resolvedTheme],
  );

  if (blob.is_binary || blob.is_svg) {
    return (
      <div
        data-testid="binary-metadata-renderer"
        className="flex flex-col items-center justify-center gap-3 px-6 py-10 text-center"
      >
        <Badge variant="neutral">
          {blob.is_svg ? "SVG (Sandboxed Download Only)" : "Binary File"}
        </Badge>
        <p className="text-xs text-text-muted">
          {blob.is_svg
            ? "Inline SVG rendering is disabled for security. Download the raw file to inspect it locally."
            : `Binary file (${blob.content_type || "application/octet-stream"}, ${formatBytes(blob.size_bytes)}) cannot be previewed inline.`}
        </p>
        <a
          href={rawUrl}
          download={blob.name}
          rel="noopener noreferrer"
          className="inline-flex items-center rounded-md bg-strata-teal px-3 py-1.5 text-xs font-medium text-limestone-50 hover:bg-abyss-teal"
        >
          Download raw file
        </a>
      </div>
    );
  }

  return (
    <div
      data-testid="code-blob-viewer"
      data-language={lang}
      data-theme={resolvedTheme}
      style={{ colorScheme: resolvedTheme }}
      className="overflow-x-auto bg-canvas"
    >
      <File
        file={fileContents}
        disableWorkerPool
        options={fileOptions}
      />
    </div>
  );
}
