import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type {
  RepoBlameResponse,
  RepoBlobResponse,
  RepoOverviewResponse,
  StravinApiClient,
} from "@stravin/ui";
import { RepoOverviewPage } from "./RepoOverviewPage";
import { computeBlameAgeBucket, formatBlameRelativeTime } from "./FileBlameViewer";
import { isMarkdownFile } from "./fileSymbols";

afterEach(() => {
  cleanup();
});

function createOverviewFixture(): RepoOverviewResponse {
  return {
    repository: {
      id: "repo_core",
      tenant_id: "stravin-dev",
      owner_type: "org",
      owner_slug: "stravin-dev",
      name: "core",
      full_name: "stravin-dev/core",
      description: "Core engine",
      topics: [],
      license_spdx: "Apache-2.0",
      homepage_url: "",
      visibility: "public",
      default_branch: "main",
      languages: { Go: 1200, Markdown: 400 },
      release_count: 0,
      star_count: 1,
      watch_count: 1,
      open_pr_count: 0,
      ci_status: "passing",
      updated_at: "2026-12-01T00:00:00Z",
      created_at: "2026-11-01T00:00:00Z",
    },
    ref: "main",
    default_branch: "main",
    head_oid: "3333333333333333333333333333333333333333",
    branch_count: 1,
    tag_count: 0,
    refs: [
      {
        name: "refs/heads/main",
        short_name: "main",
        target_oid: "3333333333333333333333333333333333333333",
        kind: "branch",
        is_default: true,
      },
    ],
    total_commits: 2,
    entries: [
      {
        name: "README.md",
        path: "README.md",
        mode: "100644",
        type: "blob",
        oid: "blob_readme",
        size_bytes: 120,
      },
      {
        name: "main.go",
        path: "main.go",
        mode: "100644",
        type: "blob",
        oid: "blob_main",
        size_bytes: 180,
      },
    ],
    languages: [{ name: "Go", bytes: 1200, percentage: 100 }],
    readme: { present: true, path: "README.md", oid: "blob_readme", size_bytes: 120 },
  };
}

const README_BLOB: RepoBlobResponse = {
  ref: "main",
  path: "README.md",
  name: "README.md",
  oid: "blob_readme",
  size_bytes: 120,
  is_binary: false,
  is_svg: false,
  truncated: false,
  content_type: "text/plain; charset=utf-8",
  content: "# Stravin Core\n\n> [!NOTE]\n> Fast distributed Git storage.\n",
};

const GO_BLOB: RepoBlobResponse = {
  ref: "main",
  path: "main.go",
  name: "main.go",
  oid: "blob_main",
  size_bytes: 180,
  is_binary: false,
  is_svg: false,
  truncated: false,
  content_type: "text/plain; charset=utf-8",
  content: "package main\n\n// init server\nfunc main() {\n\tprintln(\"ok\")\n}\n",
};

const SAMPLE_BLAME: RepoBlameResponse = {
  ref: "main",
  path: "main.go",
  line_count: 6,
  hunks: [
    {
      start_line: 1,
      end_line: 2,
      commit: {
        sha: "1111111111111111111111111111111111111111",
        short_sha: "1111111",
        subject: "chore: bootstrap repo",
        message: "chore: bootstrap repo",
        author_name: "carol",
        author_email: "carol@stravin.dev",
        committed_at: new Date(Date.now() - 60 * 24 * 3600 * 1000).toISOString(),
      },
    },
    {
      start_line: 3,
      end_line: 6,
      commit: {
        sha: "2222222222222222222222222222222222222222",
        short_sha: "2222222",
        subject: "feat: add server entrypoint",
        message: "feat: add server entrypoint\n\nStarts the HTTP listener cleanly.",
        author_name: "benwart",
        author_email: "ben@stravin.dev",
        author_username: "benwart",
        committed_at: new Date(Date.now() - 4 * 24 * 3600 * 1000).toISOString(),
        additions: 12,
        deletions: 3,
        pr: {
          number: 6,
          title: "Bootstrap HTTP server entrypoint",
          state: "MERGED",
        },
      },
    },
  ],
};

function createMockClient(overrides?: {
  blobs?: Record<string, RepoBlobResponse>;
  getFileBlame?: ReturnType<typeof vi.fn>;
}): StravinApiClient {
  const blobs: Record<string, RepoBlobResponse> = {
    "README.md": README_BLOB,
    "main.go": GO_BLOB,
    ...(overrides?.blobs ?? {}),
  };
  return {
    getRepoOverview: vi.fn().mockResolvedValue(createOverviewFixture()),
    listRepoRefs: vi.fn().mockResolvedValue({
      default_branch: "main",
      refs: createOverviewFixture().refs,
      branch_count: 1,
      tag_count: 0,
    }),
    getRepoTree: vi.fn().mockResolvedValue({
      ref: "main",
      path: "",
      entries: createOverviewFixture().entries,
    }),
    getRepoBlob: vi.fn().mockImplementation(async (_org, _repo, _ref, path: string) => {
      const found = blobs[path];
      if (!found) throw new Error(`blob not found: ${path}`);
      return found;
    }),
    getFileBlame: overrides?.getFileBlame ?? vi.fn().mockResolvedValue(SAMPLE_BLAME),
    getRepoRawBlobUrl: vi.fn().mockReturnValue("/api/v1/repos/stravin-dev/core/blob?raw=true"),
    getRepoDirectoryDownloadUrl: vi.fn().mockReturnValue("/api/v1/repos/stravin-dev/core/archive"),
    getRepoReadme: vi.fn().mockResolvedValue(null),
  } as unknown as StravinApiClient;
}

describe("Markdown Preview & Git Blame (#293)", () => {
  it("recognizes all required markdown extensions case-insensitively", () => {
    for (const f of ["README.md", "doc.markdown", "page.mdx", "notes.mdown", "GUIDE.MKD", "A.MDOWN"]) {
      expect(isMarkdownFile(f)).toBe(true);
    }
    for (const f of ["main.go", "app.ts", "Makefile", "README"]) {
      expect(isMarkdownFile(f)).toBe(false);
    }
  });

  it("computes age buckets and readable relative time", () => {
    const now = Date.parse("2026-12-01T12:00:00Z");
    const min = now - 60 * 24 * 3600 * 1000;
    const max = now - 4 * 24 * 3600 * 1000;
    expect(computeBlameAgeBucket(min, min, max)).toBe(0);
    expect(computeBlameAgeBucket(max, min, max)).toBe(9);
    expect(computeBlameAgeBucket(max, max, max)).toBe(9);
    expect(formatBlameRelativeTime(new Date(max).toISOString(), now)).toBe("4 days ago");
    expect(formatBlameRelativeTime(new Date(min).toISOString(), now)).toBe("2 months ago");
  });

  it("shows [Preview | Code | Blame] for markdown files and defaults to Preview rendered via MarkdownContent", async () => {
    const client = createMockClient();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="README.md"
        client={client}
      />,
    );

    const toggle = await screen.findByTestId("file-view-mode-toggle");
    const previewBtn = within(toggle).getByRole("button", { name: "Preview" });
    const codeBtn = within(toggle).getByRole("button", { name: "Code" });
    const blameBtn = within(toggle).getByRole("button", { name: "Blame" });

    expect(previewBtn).toHaveAttribute("aria-pressed", "true");
    expect(codeBtn).toHaveAttribute("aria-pressed", "false");
    expect(blameBtn).toHaveAttribute("aria-pressed", "false");

    const preview = screen.getByTestId("markdown-preview-viewer");
    expect(within(preview).getByText("Stravin Core")).toBeInTheDocument();
    expect(within(preview).getByText("Fast distributed Git storage.")).toBeInTheDocument();
    expect(screen.queryByTestId("code-blob-viewer")).not.toBeInTheDocument();

    // Switching to Code renders CodeBlobViewer
    fireEvent.click(codeBtn);
    expect(codeBtn).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("code-blob-viewer")).toBeInTheDocument();
    expect(screen.queryByTestId("markdown-preview-viewer")).not.toBeInTheDocument();
  });

  it("shows [Code | Blame] only (no Preview) for non-markdown files and defaults to Code", async () => {
    const client = createMockClient();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="main.go"
        client={client}
      />,
    );

    const toggle = await screen.findByTestId("file-view-mode-toggle");
    expect(within(toggle).queryByRole("button", { name: "Preview" })).not.toBeInTheDocument();
    expect(within(toggle).getByRole("button", { name: "Code" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(within(toggle).getByRole("button", { name: "Blame" })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    expect(screen.getByTestId("code-blob-viewer")).toBeInTheDocument();
  });

  it("renders Blame view with 10-step age legend, color bars, relative time, avatar, no prior-change icon, and hover popover with PR details", async () => {
    const getFileBlame = vi.fn().mockResolvedValue(SAMPLE_BLAME);
    const onNavigate = vi.fn();
    const client = createMockClient({ getFileBlame });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="main.go"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    const toggle = await screen.findByTestId("file-view-mode-toggle");
    fireEvent.click(within(toggle).getByRole("button", { name: "Blame" }));

    await waitFor(() => {
      expect(getFileBlame).toHaveBeenCalledWith("stravin-dev", "core", "main", "main.go");
    });

    const blameViewer = await screen.findByTestId("file-blame-viewer");

    // 10-step Older .. Newer legend
    const legend = within(blameViewer).getByTestId("blame-age-legend");
    expect(within(legend).getByText("Older")).toBeInTheDocument();
    expect(within(legend).getByText("Newer")).toBeInTheDocument();
    for (let i = 0; i < 10; i++) {
      expect(within(legend).getByTestId(`blame-legend-step-${i}`)).toBeInTheDocument();
    }

    // Contiguous blame hunks with age bars and no prior-change icon/button
    const hunks = within(blameViewer).getAllByTestId("blame-hunk");
    expect(hunks).toHaveLength(2);
    expect(hunks[0]).toHaveAttribute("data-age-bucket", "0");
    expect(hunks[1]).toHaveAttribute("data-age-bucket", "9");
    expect(within(hunks[0]!).getByTestId("blame-age-bar")).toBeInTheDocument();
    expect(within(hunks[1]!).getByTestId("blame-age-bar")).toBeInTheDocument();

    expect(within(hunks[0]!).getByText("2 months ago")).toBeInTheDocument();
    expect(within(hunks[1]!).getByText("4 days ago")).toBeInTheDocument();
    expect(within(hunks[0]!).queryByLabelText(/prior/i)).not.toBeInTheDocument();
    expect(within(hunks[1]!).queryByLabelText(/prior/i)).not.toBeInTheDocument();
    expect(within(hunks[1]!).getAllByRole("link")).toHaveLength(1);

    // Hovering second commit snippet opens popover with full message, diff stats, short SHA, PR link, author/time
    const commitLink = within(hunks[1]!).getByRole("link", {
      name: "feat: add server entrypoint",
    });
    fireEvent.mouseEnter(commitLink.parentElement!);

    const popover = await screen.findByTestId("blame-commit-popover");
    expect(within(popover).getByText("feat: add server entrypoint")).toBeInTheDocument();
    expect(within(popover).getByText("Starts the HTTP listener cleanly.")).toBeInTheDocument();
    expect(within(popover).getByText("+12")).toBeInTheDocument();
    expect(within(popover).getByText("-3")).toBeInTheDocument();
    expect(within(popover).getByText("2222222")).toBeInTheDocument();
    expect(within(popover).getByText("Bootstrap HTTP server entrypoint")).toBeInTheDocument();
    const prNumLink = within(popover).getByRole("link", { name: "#6" });
    expect(prNumLink).toHaveAttribute("href", "/stravin-dev/core/pulls/6");
    expect(within(popover).getByText(/committed 4 days ago/)).toBeInTheDocument();

    fireEvent.click(prNumLink);
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/pulls/6");
  });
});
