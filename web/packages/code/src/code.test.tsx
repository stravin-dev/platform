import "@testing-library/jest-dom/vitest";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

vi.mock("@pierre/diffs/react", () => ({
  File: ({
    file,
    selectedLines,
    options,
  }: {
    file: { name: string; contents: string; lang?: string };
    selectedLines?: { start: number; end: number } | null;
    options?: {
      themeType?: string;
      disableFileHeader?: boolean;
      overflow?: string;
    };
  }) => {
    const lines = file.contents.split("\n");
    return (
      <div
        data-testid="pierre-diffs-file"
        data-file-name={file.name}
        data-lang={file.lang ?? ""}
        data-theme-type={options?.themeType ?? ""}
        data-overflow={options?.overflow ?? ""}
        data-selected-line={selectedLines?.start ?? ""}
      >
        <pre>
          {lines.map((lineText, idx) => (
            <div key={idx + 1} data-line={idx + 1}>
              {lineText}
            </div>
          ))}
        </pre>
      </div>
    );
  },
}));

import {
  StravinApiClient,
  clearPersistedRepoRefs,
  getPersistedRepoRef,
  setPersistedRepoRef,
  type RepoBlobResponse,
  type RepoCommitsResponse,
  type RepoOverviewResponse,
  type RepoReadmeResponse,
  type RepoTreeResponse,
  type TreeEntryWithCommit,
} from "@stravin/ui";
import {
  BranchesPage,
  CODE_VIEW_OPTIONS_STORAGE_KEY,
  CodeBlobViewer,
  CommitLogPage,
  FileTreePanel,
  RepoOverviewPage,
  SafeHtmlRenderer,
  TagsPage,
  commitAuthorAvatarUrl,
  computeFoldableRanges,
  detectCodeLanguage,
  extractCodeSymbols,
  extractIdentifierAtOffset,
  extractMarkdownHeadings,
  findSymbolReferences,
  getBlobPanelMode,
  isMarkdownFile,
  sortTreeEntries,
  trimReferenceSnippet,
} from "./index";
import {
  FILE_TREE_BOTTOM_MARGIN,
  FILE_TREE_STICKY_TOP,
  MIN_FILE_TREE_HEIGHT,
  MIN_FILE_TREE_WIDTH,
  clearFileTreeSessionCache,
  computeFileTreeHeight,
} from "./FileTreePanel";

beforeEach(() => {
  clearFileTreeSessionCache();
  window.localStorage.removeItem(CODE_VIEW_OPTIONS_STORAGE_KEY);
  clearPersistedRepoRefs();
});

const SAMPLE_OVERVIEW: RepoOverviewResponse = {
  repository: {
    id: "repo-core",
    tenant_id: "stravin-dev",
    owner_type: "org",
    owner_slug: "stravin-dev",
    name: "core",
    full_name: "stravin-dev/core",
    description: "High-throughput multi-region Git storage engine.",
    topics: ["git-engine", "go", "s3"],
    license_spdx: "Apache-2.0",
    homepage_url: "https://stravin.dev/docs/core",
    visibility: "public",
    default_branch: "main",
    languages: { Go: 88400, Shell: 6800, Makefile: 3100 },
    latest_release_tag: "v1.12.1",
    latest_release_published_at: "2026-11-25T10:00:00Z",
    release_count: 18,
    star_count: 120,
    watch_count: 15,
    open_pr_count: 14,
    ci_status: "passing",
    updated_at: "2026-11-27T12:00:00Z",
    created_at: "2026-01-01T00:00:00Z",
  },
  ref: "main",
  default_branch: "main",
  head_oid: "a8f31c9000000000000000000000000000000000",
  branch_count: 12,
  tag_count: 18,
  refs: [
    {
      name: "refs/heads/main",
      short_name: "main",
      target_oid: "a8f31c9000000000000000000000000000000000",
      kind: "branch",
      is_default: true,
    },
    {
      name: "refs/heads/feat/lsm-pack",
      short_name: "feat/lsm-pack",
      target_oid: "b9e42d1000000000000000000000000000000000",
      kind: "branch",
    },
    {
      name: "refs/tags/v1.12.1",
      short_name: "v1.12.1",
      target_oid: "a8f31c9000000000000000000000000000000000",
      kind: "tag",
    },
  ],
  total_commits: 412,
  latest_commit: {
    oid: "a8f31c9000000000000000000000000000000000",
    short_oid: "a8f31c9",
    tree_oid: "t_root",
    parent_oids: [],
    author_name: "benwart",
    author_email: "ben@stravin.dev",
    author_time: "2026-11-27T10:00:00Z",
    committer_name: "benwart",
    committer_email: "ben@stravin.dev",
    committer_time: "2026-11-27T10:00:00Z",
    subject: "feat(pack): stream tiered LSM compaction indices via S3 Range GET (#418)",
    verified: true,
    verification_status: "VERIFIED",
    verification_reason: "valid_gpg_signature",
    key_fingerprint: "SHA256:abcdef123456",
  },
  entries: [
    {
      name: "README.md",
      path: "README.md",
      mode: "100644",
      type: "blob",
      oid: "b_readme",
      size_bytes: 120,
      last_commit: {
        oid: "c1",
        short_oid: "c100000",
        subject: "docs: document 5-daemon topology",
        author_name: "benwart",
        author_time: "2026-11-26T10:00:00Z",
      },
    },
    {
      name: "cmd",
      path: "cmd",
      mode: "040000",
      type: "tree",
      oid: "t_cmd",
      size_bytes: 0,
      last_commit: {
        oid: "c2",
        short_oid: "c200000",
        subject: "feat(node): expose read-only TreeDiff gRPC stream",
        author_name: "elena",
        author_time: "2026-11-27T08:00:00Z",
      },
    },
    {
      name: "icon.svg",
      path: "icon.svg",
      mode: "100644",
      type: "blob",
      oid: "b_svg",
      size_bytes: 64,
    },
  ],
  languages: [
    { name: "Go", bytes: 88400, percentage: 88.4 },
    { name: "Shell", bytes: 6800, percentage: 6.8 },
    { name: "Makefile", bytes: 3100, percentage: 3.1 },
  ],
  readme: {
    present: true,
    path: "README.md",
    oid: "b_readme",
    size_bytes: 120,
  },
};

const SAMPLE_SUBTREE: RepoTreeResponse = {
  ref: "main",
  path: "cmd",
  entries: [
    {
      name: "main.go",
      path: "cmd/main.go",
      mode: "100644",
      type: "blob",
      oid: "b_main",
      size_bytes: 42,
      last_commit: {
        oid: "c2",
        short_oid: "c200000",
        subject: "feat(node): expose read-only TreeDiff gRPC stream",
        author_name: "elena",
        author_time: "2026-11-27T08:00:00Z",
      },
    },
  ],
};

const SAMPLE_TEXT_BLOB: RepoBlobResponse = {
  ref: "main",
  path: "cmd/main.go",
  name: "main.go",
  oid: "b_main",
  size_bytes: 42,
  is_binary: false,
  is_svg: false,
  truncated: false,
  content_type: "text/plain; charset=utf-8",
  content: "package main\n\nfunc main() {}",
};

const SAMPLE_SVG_BLOB: RepoBlobResponse = {
  ref: "main",
  path: "icon.svg",
  name: "icon.svg",
  oid: "b_svg",
  size_bytes: 64,
  is_binary: false,
  is_svg: true,
  truncated: false,
  content_type: "image/svg+xml",
};

const SAMPLE_README: RepoReadmeResponse = {
  ref: "main",
  path: "README.md",
  oid: "b_readme",
  size_bytes: 120,
  raw_markdown: "# Stravin Core\n\nFast Git engine.",
  sanitized_html:
    '<h1>Stravin Core</h1><p>Fast Git engine. <a href="https://stravin.dev">Docs</a></p>',
};

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("SafeHtmlRenderer (zero XSS sinks)", () => {
  it("strips dangerous tags, event handlers, and javascript: URIs via React element allowlist", () => {
    const hostileHtml = [
      '<h1>Title</h1>',
      '<script>window.__xss = true;</script>',
      '<iframe src="https://evil.example"></iframe>',
      '<svg onload="alert(1)"><circle r="10" /></svg>',
      '<p onclick="alert(2)">Safe paragraph</p>',
      '<a href="javascript:alert(3)">Bad link</a>',
      '<a href="https://stravin.dev/docs">Good link</a>',
      '<img src="data:text/html,<script>alert(4)</script>" alt="bad" />',
    ].join("");

    const { container } = render(<SafeHtmlRenderer html={hostileHtml} />);

    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("iframe")).toBeNull();
    expect(container.querySelector("svg")).toBeNull();
    expect(container.querySelector("img")).toBeNull();

    expect(screen.getByText("Title")).toBeInTheDocument();
    const para = screen.getByText("Safe paragraph");
    expect(para.getAttribute("onclick")).toBeNull();

    // javascript: link is downgraded to plain span with no href
    const badLink = screen.getByText("Bad link");
    expect(badLink.tagName.toLowerCase()).toBe("span");
    expect(badLink.getAttribute("href")).toBeNull();

    // https: link is preserved with safe target/rel
    const goodLink = screen.getByRole("link", { name: "Good link" });
    expect(goodLink).toHaveAttribute("href", "https://stravin.dev/docs");
    expect(goodLink).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("renders GitHub alert divs and [!TYPE] blockquotes as MarkdownAlert callouts with zero XSS sinks", () => {
    const alertHtml = [
      '<div class="markdown-alert markdown-alert-note"><p>Note from BFF.</p></div>',
      '<div class="markdown-alert markdown-alert-tip"><p>Tip from BFF.</p></div>',
      '<div class="markdown-alert markdown-alert-important"><p>Important from BFF.</p></div>',
      '<div class="markdown-alert markdown-alert-warning"><p>Warning from BFF.</p></div>',
      '<div class="markdown-alert markdown-alert-caution"><p>Caution from BFF.</p><script>alert(1)</script></div>',
      '<blockquote><p>[!note]<br />Blockquote fallback note with <a href="javascript:alert(2)">bad link</a>.</p><p>Second paragraph.</p></blockquote>',
      '<blockquote><p>[!UNKNOWN]<br />Unknown stays blockquote.</p></blockquote>',
      '<blockquote><p>Regular quote.</p></blockquote>',
    ].join("");

    const { container } = render(<SafeHtmlRenderer html={alertHtml} />);

    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelectorAll('[data-markdown-alert="note"]')).toHaveLength(2);
    expect(container.querySelector('[data-markdown-alert="tip"]')).not.toBeNull();
    expect(container.querySelector('[data-markdown-alert="important"]')).not.toBeNull();
    expect(container.querySelector('[data-markdown-alert="warning"]')).not.toBeNull();
    expect(container.querySelector('[data-markdown-alert="caution"]')).not.toBeNull();

    expect(screen.getByText("Note from BFF.")).toBeInTheDocument();
    expect(screen.getByText("Tip from BFF.")).toBeInTheDocument();
    expect(screen.getByText("Important from BFF.")).toBeInTheDocument();
    expect(screen.getByText("Warning from BFF.")).toBeInTheDocument();
    expect(screen.getByText("Caution from BFF.")).toBeInTheDocument();
    expect(screen.getByText("Second paragraph.")).toBeInTheDocument();

    // javascript: link inside blockquote alert is still downgraded to plain span
    const badLink = screen.getByText("bad link");
    expect(badLink.tagName.toLowerCase()).toBe("span");
    expect(badLink.getAttribute("href")).toBeNull();

    // Normal blockquote and [!UNKNOWN] remain standard blockquotes
    expect(container.querySelectorAll("blockquote")).toHaveLength(2);
    expect(screen.getByText("Regular quote.")).toBeInTheDocument();
  });
});

describe("sortTreeEntries", () => {
  it("sorts directories before files alphabetically", () => {
    const sorted = sortTreeEntries(SAMPLE_OVERVIEW.entries);
    expect(sorted.map((e) => e.name)).toEqual(["cmd", "icon.svg", "README.md"]);
  });
});

describe("RepoOverviewPage", () => {
  function createMockClient() {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname === "/api/v1/repos/stravin-dev/core/overview") {
        const ref = url.searchParams.get("ref") || "main";
        return jsonResponse({ ...SAMPLE_OVERVIEW, ref });
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/readme") {
        return jsonResponse(SAMPLE_README);
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/tree") {
        const path = url.searchParams.get("path") || "";
        if (path === "cmd") return jsonResponse(SAMPLE_SUBTREE);
        if (path === ".github/workflows") {
          return jsonResponse({
            ref: "main",
            path: ".github/workflows",
            entries: [],
          });
        }
        return jsonResponse({
          ref: "main",
          path: "",
          entries: SAMPLE_OVERVIEW.entries,
        });
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/blob") {
        const path = url.searchParams.get("path") || "";
        if (path === "cmd/main.go") return jsonResponse(SAMPLE_TEXT_BLOB);
        if (path === "icon.svg") return jsonResponse(SAMPLE_SVG_BLOB);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    return {
      fetchMock,
      client: new StravinApiClient({ fetchImpl: fetchMock }),
    };
  }

  it("renders file tree, latest verified commit, README, About sidebar, and drills into tree + blob", async () => {
    const { client } = createMockClient();
    const onNavigate = vi.fn();

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} onNavigate={onNavigate} />);

    // Latest commit bar & Verified badge
    expect(await screen.findByText(/stream tiered LSM compaction indices/i)).toBeInTheDocument();
    expect(screen.getByText("Verified")).toBeInTheDocument();
    expect(screen.getByText("a8f31c9")).toBeInTheDocument();
    expect(screen.getByText("412 commits")).toBeInTheDocument();

    // About sidebar (Releases section #369 and Security policy line #372 are not rendered)
    const aboutHeading = screen.getByRole("heading", { name: "About" });
    expect(aboutHeading).toBeInTheDocument();
    const aboutSection = aboutHeading.closest("section");
    expect(aboutSection).not.toBeNull();
    expect(
      within(aboutSection!).getByText("High-throughput multi-region Git storage engine."),
    ).toBeInTheDocument();
    expect(within(aboutSection!).getByText("git-engine")).toBeInTheDocument();
    expect(within(aboutSection!).getByText("Apache-2.0 license")).toBeInTheDocument();
    expect(within(aboutSection!).queryByText(/security policy/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Releases" })).not.toBeInTheDocument();
    expect(screen.queryByText("v1.12.1")).not.toBeInTheDocument();
    expect(screen.queryByText("Latest")).not.toBeInTheDocument();
    expect(screen.getByText("88.4%")).toBeInTheDocument();

    // README card
    expect(await screen.findByText("Stravin Core")).toBeInTheDocument();
    const readmeSection = screen.getByLabelText("README preview");
    expect(within(readmeSection).getByText("README.md")).toBeInTheDocument();
    expect(within(readmeSection).queryByText("Sanitized Markdown")).not.toBeInTheDocument();

    // Drill into directory `cmd` -> opens split file view with expanded folder & empty state (#231)
    fireEvent.click(screen.getByRole("button", { name: "cmd" }));
    const treePanel = await screen.findByTestId("file-tree-panel");
    expect(screen.getByTestId("file-viewer-empty-state")).toBeInTheDocument();
    expect(
      screen.getByText(/Select a file from the tree to view its contents/i),
    ).toBeInTheDocument();

    const treeHost = treePanel.querySelector("file-tree-container");
    expect(treeHost).not.toBeNull();
    const mainGoItem = await waitFor(() => {
      const item = treeHost?.shadowRoot?.querySelector(
        '[data-item-path="cmd/main.go"]',
      ) as HTMLElement | null;
      expect(item).not.toBeNull();
      return item!;
    });

    // Open text blob `cmd/main.go` from the expanded FileTreePanel
    fireEvent.click(mainGoItem);
    expect(await screen.findByText(/package main/)).toBeInTheDocument();
    expect(screen.getByTestId("pierre-diffs-file")).toHaveAttribute("data-lang", "go");
    expect(screen.getByTestId("file-tree-panel")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Raw" })).toHaveAttribute(
      "href",
      expect.stringContaining("raw=true"),
    );

    // Open SVG blob directly from the persistent FileTreePanel (sandboxed fallback, never inline SVG)
    const svgItem = await waitFor(() => {
      const item = treeHost?.shadowRoot?.querySelector(
        '[data-item-path="icon.svg"]',
      ) as HTMLElement | null;
      expect(item).not.toBeNull();
      return item!;
    });
    fireEvent.click(svgItem);
    expect(await screen.findByText(/SVG \(Sandboxed Download Only\)/i)).toBeInTheDocument();
    expect(screen.getByTestId("binary-metadata-renderer")).toBeInTheDocument();
  });

  it("opens split file view with expanded folder, empty state, and hidden right rail on folder click, then returns to root via breadcrumb (#231)", async () => {
    const { client, fetchMock } = createMockClient();
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage org="stravin-dev" repo="core" client={client} onNavigate={onNavigate} />,
    );

    // Root overview renders table, README, and right-side About rail
    expect(await screen.findByLabelText("Repository file tree")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "About" })).toBeInTheDocument();
    expect(screen.queryByTestId("file-tree-panel")).not.toBeInTheDocument();

    // Click folder `cmd` in root code view
    fireEvent.click(screen.getByRole("button", { name: "cmd" }));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/tree/main/cmd");

    // Split file view renders FileTreePanel, resize handle, and empty-state viewer card
    const panel = await screen.findByTestId("file-tree-panel");
    expect(screen.getByRole("separator", { name: "Resize file tree" })).toBeInTheDocument();
    const emptyState = screen.getByTestId("file-viewer-empty-state");
    expect(emptyState).toBeInTheDocument();
    expect(
      within(emptyState).getByText("Select a file from the tree to view its contents."),
    ).toBeInTheDocument();
    expect(within(emptyState).getByTestId("mobile-file-tree-toggle")).toBeInTheDocument();

    // Right-side repo metadata rail and root table are hidden
    expect(screen.queryByRole("heading", { name: "About" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Repository file tree")).not.toBeInTheDocument();

    // `cmd` is expanded and lazy-loaded in FileTreePanel (not added as a fake file node)
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/stravin-dev/core/tree?ref=main&path=cmd"),
        expect.anything(),
      );
    });
    const treeHost = panel.querySelector("file-tree-container");
    expect(treeHost).not.toBeNull();
    const mainGoItem = await waitFor(() => {
      const cmdDir = treeHost?.shadowRoot?.querySelector(
        '[data-item-path="cmd/"]',
      ) as HTMLElement | null;
      expect(cmdDir).not.toBeNull();
      expect(treeHost?.shadowRoot?.querySelector('[data-item-path="cmd"]')).toBeNull();
      const fileItem = treeHost?.shadowRoot?.querySelector(
        '[data-item-path="cmd/main.go"]',
      ) as HTMLElement | null;
      expect(fileItem).not.toBeNull();
      return fileItem!;
    });

    // Clicking a file in the expanded folder loads and displays it
    fireEvent.click(mainGoItem);
    expect(await screen.findByText(/package main/)).toBeInTheDocument();
    expect(screen.queryByTestId("file-viewer-empty-state")).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "About" })).not.toBeInTheDocument();

    // Clicking intermediate directory breadcrumb navigates back to that folder in split view,
    // and repo name is shown as the root breadcrumb button (#375)
    const pathNav = screen.getByRole("navigation", { name: "Repository path breadcrumb" });
    expect(within(pathNav).getByRole("button", { name: "core" })).toBeInTheDocument();
    fireEvent.click(within(pathNav).getByRole("button", { name: "cmd" }));
    expect(await screen.findByTestId("file-viewer-empty-state")).toBeInTheDocument();
  });

  it("expands and lazy-loads nested subdirectory URL directly in split file view with mobile drawer support (#231)", async () => {
    const nestedOverview: RepoOverviewResponse = {
      ...SAMPLE_OVERVIEW,
      entries: [
        {
          name: "pkg",
          path: "pkg",
          mode: "040000",
          type: "tree",
          oid: "t_pkg",
          size_bytes: 0,
        },
        ...SAMPLE_OVERVIEW.entries,
      ],
    };
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname === "/api/v1/repos/stravin-dev/core/overview") {
        return jsonResponse(nestedOverview);
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/tree") {
        const path = url.searchParams.get("path") || "";
        if (path === "pkg") {
          return jsonResponse({
            ref: "main",
            path: "pkg",
            entries: [
              {
                name: "api",
                path: "pkg/api",
                mode: "040000",
                type: "tree",
                oid: "t_api",
                size_bytes: 0,
              },
              {
                name: "doc.go",
                path: "pkg/doc.go",
                mode: "100644",
                type: "blob",
                oid: "b_pkg_doc",
                size_bytes: 16,
              },
            ],
          });
        }
        if (path === "pkg/api") {
          return jsonResponse({
            ref: "main",
            path: "pkg/api",
            entries: [
              {
                name: "server.go",
                path: "pkg/api/server.go",
                mode: "100644",
                type: "blob",
                oid: "b_server",
                size_bytes: 32,
              },
            ],
          });
        }
        return jsonResponse({ ref: "main", path: "", entries: nestedOverview.entries });
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/blob") {
        return jsonResponse({
          ...SAMPLE_TEXT_BLOB,
          path: "pkg/api/server.go",
          name: "server.go",
          content: "package api\n\nfunc Serve() {}",
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="tree"
        initialPath="pkg/api"
        client={client}
      />,
    );

    const panel = await screen.findByTestId("file-tree-panel");
    expect(screen.getByTestId("file-viewer-empty-state")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "About" })).not.toBeInTheDocument();

    // Both parent `pkg` and target `pkg/api` are lazy-loaded and expanded without fake file items
    const treeHost = panel.querySelector("file-tree-container");
    expect(treeHost).not.toBeNull();
    await waitFor(() => {
      expect(treeHost?.shadowRoot?.querySelector('[data-item-path="pkg/"]')).not.toBeNull();
      expect(treeHost?.shadowRoot?.querySelector('[data-item-path="pkg/api/"]')).not.toBeNull();
      expect(treeHost?.shadowRoot?.querySelector('[data-item-path="pkg/api"]')).toBeNull();
      expect(
        treeHost?.shadowRoot?.querySelector('[data-item-path="pkg/api/server.go"]'),
      ).not.toBeNull();
    });

    // Mobile drawer toggle works in folder-only split view
    const toggleBtn = screen.getByTestId("mobile-file-tree-toggle");
    fireEvent.click(toggleBtn);
    expect(screen.getByRole("dialog", { name: "Repository files" })).toBeInTheDocument();
  });

  it("navigates to commit log page from latest-commit bar (#53)", async () => {
    const { client } = createMockClient();
    const onNavigate = vi.fn();

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} onNavigate={onNavigate} />);

    const commitsBtn = await screen.findByRole("button", { name: "412 commits" });
    fireEvent.click(commitsBtn);
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/commits/main");
  });

  it("keeps persistent file tree sidebar always open (non-collapsible) on blob view (#54, #365)", async () => {
    const { client, fetchMock } = createMockClient();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    const panel = await screen.findByTestId("file-tree-panel");
    expect(panel).toHaveAttribute("data-collapsed", "false");

    // Ancestor directory `cmd` is lazy-fetched via getRepoTree
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/stravin-dev/core/tree?ref=main&path=cmd"),
        expect.anything(),
      );
    });

    // No collapse/expand toggle on repo file viewer (#365)
    expect(screen.queryByLabelText("Collapse file tree")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Expand file tree")).not.toBeInTheDocument();
  });

  it("supports sticky viewport-height scrollable sidebar, horizontal resize with clamping, and narrow-screen drawer (#178)", async () => {
    window.localStorage.removeItem("stravin.fileTreeWidth");
    const { client, fetchMock } = createMockClient();

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    // 1. Desktop sticky viewport-height scrollable sidebar + flex-1 file view
    const panel = await screen.findByTestId("file-tree-panel");
    expect(panel.className).toContain("hidden");
    expect(panel.className).toContain("lg:sticky");
    expect(panel.className).toContain("lg:top-16");
    expect(panel.className).toContain("lg:flex");
    expect(panel.className).not.toContain("lg:h-[calc(100vh-5rem)]");
    expect(panel.style.width).toBe("260px");
    expect(panel.style.height).toMatch(/^\d+px$/);

    const scrollContainer = screen.getByTestId("file-tree-scroll");
    expect(scrollContainer.className).toContain("overflow-y-auto");
    expect(scrollContainer.className).toContain("min-h-0");
    expect(scrollContainer.className).toContain("flex-1");

    const fileViewer = screen.getByLabelText("File viewer for cmd/main.go");
    expect(fileViewer.className).toContain("min-w-0");
    expect(fileViewer.className).toContain("flex-1");

    // 2. Horizontal resize via pointer drag with min/max clamping + localStorage persistence
    const separator = screen.getByRole("separator", { name: "Resize file tree" });
    expect(separator).toHaveAttribute("aria-orientation", "vertical");
    expect(separator).toHaveAttribute("aria-valuemin", "180");
    expect(separator).toHaveAttribute("aria-valuemax", "520");
    expect(separator).toHaveAttribute("aria-valuenow", "260");
    expect(separator).toHaveAttribute("tabindex", "0");

    fireEvent.pointerDown(separator, { clientX: 260 });
    fireEvent.pointerMove(window, { clientX: 340 });
    expect(panel.style.width).toBe("340px");
    expect(separator).toHaveAttribute("aria-valuenow", "340");
    expect(fileViewer.className).toContain("flex-1");

    // Clamp at max (520px)
    fireEvent.pointerMove(window, { clientX: 900 });
    expect(panel.style.width).toBe("520px");
    expect(separator).toHaveAttribute("aria-valuenow", "520");

    // Clamp at min (180px)
    fireEvent.pointerMove(window, { clientX: 10 });
    expect(panel.style.width).toBe("180px");
    expect(separator).toHaveAttribute("aria-valuenow", "180");

    // End drag at 310px and verify persistence
    fireEvent.pointerMove(window, { clientX: 310 });
    fireEvent.pointerUp(window);
    expect(panel.style.width).toBe("310px");
    expect(window.localStorage.getItem("stravin.fileTreeWidth")).toBe("310");

    // 3. Keyboard resize: ArrowRight / ArrowLeft / End / Home
    fireEvent.keyDown(separator, { key: "ArrowRight" });
    expect(panel.style.width).toBe("326px");
    expect(separator).toHaveAttribute("aria-valuenow", "326");

    fireEvent.keyDown(separator, { key: "ArrowLeft" });
    expect(panel.style.width).toBe("310px");
    expect(separator).toHaveAttribute("aria-valuenow", "310");

    fireEvent.keyDown(separator, { key: "End" });
    expect(panel.style.width).toBe("520px");
    expect(separator).toHaveAttribute("aria-valuenow", "520");

    fireEvent.keyDown(separator, { key: "Home" });
    expect(panel.style.width).toBe("180px");
    expect(separator).toHaveAttribute("aria-valuenow", "180");
    expect(window.localStorage.getItem("stravin.fileTreeWidth")).toBe("180");

    // Sidebar stays always open (non-collapsible) and keeps separator visible (#365)
    expect(screen.queryByLabelText("Collapse file tree")).not.toBeInTheDocument();
    expect(screen.getByRole("separator", { name: "Resize file tree" })).toBeInTheDocument();

    // 4. Narrow-screen file tree toggle & drawer overlay
    const toggleBtn = screen.getByTestId("mobile-file-tree-toggle");
    expect(toggleBtn).toHaveAttribute("aria-expanded", "false");
    expect(toggleBtn).toHaveAttribute("aria-controls", "mobile-file-tree-drawer");
    expect(screen.queryByRole("dialog", { name: "Repository files" })).not.toBeInTheDocument();

    // Open drawer and close via Escape
    fireEvent.click(toggleBtn);
    expect(toggleBtn).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("dialog", { name: "Repository files" })).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Repository files" })).not.toBeInTheDocument();
    expect(toggleBtn).toHaveAttribute("aria-expanded", "false");

    // Open drawer and close via close button
    fireEvent.click(toggleBtn);
    expect(screen.getByRole("dialog", { name: "Repository files" })).toBeInTheDocument();
    fireEvent.click(screen.getByLabelText("Close file tree"));
    expect(screen.queryByRole("dialog", { name: "Repository files" })).not.toBeInTheDocument();

    // Open drawer and close via backdrop click
    fireEvent.click(toggleBtn);
    fireEvent.click(screen.getByTestId("mobile-file-tree-backdrop"));
    expect(screen.queryByRole("dialog", { name: "Repository files" })).not.toBeInTheDocument();

    // Open drawer and select a file inside the drawer tree (navigates and closes drawer)
    fireEvent.click(toggleBtn);
    const drawer = screen.getByRole("dialog", { name: "Repository files" });
    const treeHost = drawer.querySelector("file-tree-container");
    expect(treeHost).not.toBeNull();
    const iconItem = await waitFor(() => {
      const btn = treeHost?.shadowRoot?.querySelector(
        '[data-item-path="icon.svg"]',
      ) as HTMLElement | null;
      expect(btn).not.toBeNull();
      return btn!;
    });
    fireEvent.click(iconItem);

    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Repository files" })).not.toBeInTheDocument();
    });
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/stravin-dev/core/blob?ref=main&path=icon.svg"),
        expect.anything(),
      );
    });
    window.localStorage.removeItem("stravin.fileTreeWidth");
  });

  it("restores and clamps persisted file tree width from localStorage (#178)", async () => {
    window.localStorage.setItem("stravin.fileTreeWidth", "999");
    const { client } = createMockClient();

    const { unmount } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    const panel = await screen.findByTestId("file-tree-panel");
    expect(panel.style.width).toBe("520px");
    expect(screen.getByRole("separator", { name: "Resize file tree" })).toHaveAttribute(
      "aria-valuenow",
      "520",
    );
    unmount();

    window.localStorage.setItem("stravin.fileTreeWidth", "360");
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    const restoredPanel = await screen.findByTestId("file-tree-panel");
    expect(restoredPanel.style.width).toBe("360px");
    window.localStorage.removeItem("stravin.fileTreeWidth");
  });

  it("dismisses branch/tag and Clone popovers on outside click, focus-out, and Escape (#58)", async () => {
    const { client } = createMockClient();

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} />);
    expect(await screen.findByText("a8f31c9")).toBeInTheDocument();

    const refTrigger = screen.getByLabelText(/Switch branch or tag/i);
    const cloneTrigger = screen.getByRole("button", { name: /Clone/i });
    const goToFileBtn = screen.getByRole("button", { name: /Go to file/i });

    // 1. Branch/tag switcher closes on outside click
    fireEvent.click(refTrigger);
    expect(screen.getByRole("menu", { name: "Branches and tags" })).toBeInTheDocument();
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole("menu", { name: "Branches and tags" })).not.toBeInTheDocument();

    // 2. Branch/tag switcher closes on Escape
    fireEvent.click(refTrigger);
    expect(screen.getByRole("menu", { name: "Branches and tags" })).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("menu", { name: "Branches and tags" })).not.toBeInTheDocument();

    // 3. Branch/tag switcher closes on focus moving outside
    fireEvent.click(refTrigger);
    const refSearchInput = screen.getByLabelText("Filter branches or tags");
    fireEvent.blur(refSearchInput, { relatedTarget: goToFileBtn });
    expect(screen.queryByRole("menu", { name: "Branches and tags" })).not.toBeInTheDocument();

    // 4. Clone popover closes on outside click, Escape, and focus-out
    fireEvent.click(cloneTrigger);
    expect(screen.getByRole("dialog", { name: "Clone repository" })).toBeInTheDocument();
    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole("dialog", { name: "Clone repository" })).not.toBeInTheDocument();

    fireEvent.click(cloneTrigger);
    expect(screen.getByRole("dialog", { name: "Clone repository" })).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Clone repository" })).not.toBeInTheDocument();

    fireEvent.click(cloneTrigger);
    const cloneInput = screen.getByLabelText("Clone URL");
    fireEvent.blur(cloneInput, { relatedTarget: goToFileBtn });
    expect(screen.queryByRole("dialog", { name: "Clone repository" })).not.toBeInTheDocument();
  });

  it("supports branch/tag switcher, Go to file filter, and Clone HTTPS/SSH popover", async () => {
    const { client } = createMockClient();
    const onNavigate = vi.fn();

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} onNavigate={onNavigate} />);

    expect(await screen.findByText("a8f31c9")).toBeInTheDocument();

    // Switch branch via ref switcher
    fireEvent.click(screen.getByLabelText(/Switch branch or tag/i));
    fireEvent.click(screen.getByRole("menuitem", { name: /feat\/lsm-pack/i }));
    await waitFor(() => {
      expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/tree/feat/lsm-pack");
    });

    // Open Clone popover and switch HTTPS -> SSH
    fireEvent.click(screen.getByRole("button", { name: /Clone/i }));
    const cloneInput = screen.getByLabelText("Clone URL") as HTMLInputElement;
    expect(cloneInput.value).toContain("/stravin-dev/core.git");
    fireEvent.click(screen.getByRole("button", { name: "SSH" }));
    expect(cloneInput.value).toContain(":stravin-dev/core.git");

    // Go to file filter
    fireEvent.click(screen.getByRole("button", { name: /Go to file/i }));
    const filterInput = screen.getByLabelText("Filter files in current directory");
    fireEvent.change(filterInput, { target: { value: "README" } });
    const treeSection = screen.getByLabelText("Repository file tree");
    expect(within(treeSection).getByRole("button", { name: "README.md" })).toBeInTheDocument();
    expect(within(treeSection).queryByRole("button", { name: "cmd" })).not.toBeInTheDocument();
  });

  it("renders circular user avatar on the latest-commit bar and falls back to initials for non-slug authors (#92)", async () => {
    const { client } = createMockClient();
    const { unmount } = render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} />);

    const treeSection = await screen.findByLabelText("Repository file tree");
    const avatarImg = within(treeSection).getByRole("img", { name: "benwart avatar" });
    expect(avatarImg.tagName.toLowerCase()).toBe("img");
    expect(avatarImg).toHaveAttribute("src", "/api/v1/avatars/users/benwart");
    expect(avatarImg).toHaveAttribute("data-avatar-kind", "user");
    expect(avatarImg.className).toContain("rounded-full");
    unmount();

    // Non-slug author name with external email falls back to initials without a broken <img>
    const nonSlugOverview: RepoOverviewResponse = {
      ...SAMPLE_OVERVIEW,
      latest_commit: {
        ...SAMPLE_OVERVIEW.latest_commit!,
        author_name: "Jane Doe",
        author_email: "jane@example.com",
      },
    };
    const fallbackFetch = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname === "/api/v1/repos/stravin-dev/core/overview") {
        return jsonResponse(nonSlugOverview);
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/readme") {
        return jsonResponse(SAMPLE_README);
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const fallbackClient = new StravinApiClient({ fetchImpl: fallbackFetch });
    render(<RepoOverviewPage org="stravin-dev" repo="core" client={fallbackClient} />);

    const fallbackTreeSection = await screen.findByLabelText("Repository file tree");
    const fallbackAvatar = within(fallbackTreeSection).getByRole("img", { name: "Jane Doe avatar" });
    expect(fallbackAvatar.tagName.toLowerCase()).toBe("span");
    expect(fallbackAvatar).toHaveTextContent("JD");
    expect(fallbackAvatar).toHaveAttribute("data-avatar-kind", "user");
    expect(fallbackAvatar.className).toContain("rounded-full");
  });

  it("renders user Avatars in Contributors card with commitAuthorAvatarUrl, deduplication, and 6-item cap (#108)", async () => {
    const contributorsOverview: RepoOverviewResponse = {
      ...SAMPLE_OVERVIEW,
      latest_commit: {
        ...SAMPLE_OVERVIEW.latest_commit!,
        author_name: "benwart",
        author_email: "ben@stravin.dev",
        author_avatar_url: "/api/v1/avatars/users/benwart?v=custom1",
      },
      entries: [
        {
          name: "README.md",
          path: "README.md",
          mode: "100644",
          type: "blob",
          oid: "b1",
          size_bytes: 10,
          last_commit: {
            oid: "c1",
            short_oid: "c100000",
            subject: "dup by name without email",
            author_name: "benwart",
            author_time: "2026-11-26T10:00:00Z",
          },
        },
        {
          name: "a.go",
          path: "a.go",
          mode: "100644",
          type: "blob",
          oid: "b2",
          size_bytes: 10,
          last_commit: {
            oid: "c2",
            short_oid: "c200000",
            subject: "dup by case-insensitive email",
            author_name: "Ben Wart",
            author_email: "BEN@STRAVIN.DEV",
            author_time: "2026-11-26T09:00:00Z",
          },
        },
        {
          name: "b.go",
          path: "b.go",
          mode: "100644",
          type: "blob",
          oid: "b3",
          size_bytes: 10,
          last_commit: {
            oid: "c3",
            short_oid: "c300000",
            subject: "slug author",
            author_name: "elena",
            author_email: "elena@stravin.dev",
            author_time: "2026-11-26T08:00:00Z",
          },
        },
        {
          name: "c.go",
          path: "c.go",
          mode: "100644",
          type: "blob",
          oid: "b4",
          size_bytes: 10,
          last_commit: {
            oid: "c4",
            short_oid: "c400000",
            subject: "noreply author",
            author_name: "Sam Rivera",
            author_email: "sam_r@users.noreply.stravin.local",
            author_time: "2026-11-26T07:00:00Z",
          },
        },
        {
          name: "d.go",
          path: "d.go",
          mode: "100644",
          type: "blob",
          oid: "b5",
          size_bytes: 10,
          last_commit: {
            oid: "c5",
            short_oid: "c500000",
            subject: "external initials fallback",
            author_name: "Jane Doe",
            author_email: "jane@example.com",
            author_time: "2026-11-26T06:00:00Z",
          },
        },
        {
          name: "e.go",
          path: "e.go",
          mode: "100644",
          type: "blob",
          oid: "b6",
          size_bytes: 10,
          last_commit: {
            oid: "c6",
            short_oid: "c600000",
            subject: "fifth contributor",
            author_name: "mira",
            author_time: "2026-11-26T05:00:00Z",
          },
        },
        {
          name: "f.go",
          path: "f.go",
          mode: "100644",
          type: "blob",
          oid: "b7",
          size_bytes: 10,
          last_commit: {
            oid: "c7",
            short_oid: "c700000",
            subject: "sixth contributor",
            author_name: "noah",
            author_time: "2026-11-26T04:00:00Z",
          },
        },
        {
          name: "g.go",
          path: "g.go",
          mode: "100644",
          type: "blob",
          oid: "b8",
          size_bytes: 10,
          last_commit: {
            oid: "c8",
            short_oid: "c800000",
            subject: "seventh contributor should be capped",
            author_name: "olivia",
            author_time: "2026-11-26T03:00:00Z",
          },
        },
      ],
    };

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname === "/api/v1/repos/stravin-dev/core/overview") {
        return jsonResponse(contributorsOverview);
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/readme") {
        return jsonResponse(SAMPLE_README);
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} />);

    const heading = await screen.findByRole("heading", { name: "Contributors" });
    const card = heading.closest("section")!;

    // Count badge reflects deduplicated & capped list (6)
    expect(within(card).getByText("6")).toBeInTheDocument();

    const avatars = within(card).getAllByRole("img");
    expect(avatars).toHaveLength(6);

    const benAvatar = within(card).getByRole("img", { name: "benwart avatar" });
    expect(benAvatar.tagName.toLowerCase()).toBe("img");
    expect(benAvatar).toHaveAttribute("src", "/api/v1/avatars/users/benwart?v=custom1");
    expect(benAvatar).toHaveAttribute("title", "benwart");
    expect(benAvatar).toHaveAttribute("data-avatar-kind", "user");
    expect(benAvatar.className).toContain("h-8");
    expect(benAvatar.className).toContain("w-8");
    expect(benAvatar.className).toContain("rounded-full");

    const elenaAvatar = within(card).getByRole("img", { name: "elena avatar" });
    expect(elenaAvatar.tagName.toLowerCase()).toBe("img");
    expect(elenaAvatar).toHaveAttribute("src", "/api/v1/avatars/users/elena");
    expect(elenaAvatar).toHaveAttribute("title", "elena");

    const samAvatar = within(card).getByRole("img", { name: "Sam Rivera avatar" });
    expect(samAvatar.tagName.toLowerCase()).toBe("img");
    expect(samAvatar).toHaveAttribute("src", "/api/v1/avatars/users/sam_r");
    expect(samAvatar).toHaveAttribute("title", "Sam Rivera");

    const janeAvatar = within(card).getByRole("img", { name: "Jane Doe avatar" });
    expect(janeAvatar.tagName.toLowerCase()).toBe("span");
    expect(janeAvatar).toHaveTextContent("JD");
    expect(janeAvatar).toHaveAttribute("title", "Jane Doe");
    expect(janeAvatar.className).toContain("rounded-full");

    expect(within(card).queryByRole("img", { name: "olivia avatar" })).not.toBeInTheDocument();
  });

  it("renders folder and folded-corner document SVG icons with no bullet markers (#214)", async () => {
    const { client } = createMockClient();

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} />);

    const treeSection = await screen.findByLabelText("Repository file tree");

    // Folder row (`cmd`) renders folder SVG icon and no bullet/triangle marker
    const cmdBtn = within(treeSection).getByRole("button", { name: "cmd" });
    const cmdRow = cmdBtn.parentElement!;
    const folderIcon = within(cmdRow).getByTestId("repo-entry-icon-folder");
    expect(folderIcon.tagName.toLowerCase()).toBe("svg");
    expect(folderIcon).toHaveAttribute("aria-hidden", "true");
    expect(folderIcon).toHaveAttribute("width", "16");
    expect(folderIcon).toHaveAttribute("height", "16");
    expect(folderIcon.getAttribute("class")).toContain("shrink-0");
    expect(within(cmdRow).queryByTestId("repo-entry-icon-file")).not.toBeInTheDocument();
    expect(cmdRow.textContent).not.toMatch(/[•◦▸]/);

    // File rows (`README.md`, `icon.svg`) render folded-corner document SVG icon and no bullet marker
    for (const fileName of ["README.md", "icon.svg"]) {
      const fileBtn = within(treeSection).getByRole("button", { name: fileName });
      const fileRow = fileBtn.parentElement!;
      const fileIcon = within(fileRow).getByTestId("repo-entry-icon-file");
      expect(fileIcon.tagName.toLowerCase()).toBe("svg");
      expect(fileIcon).toHaveAttribute("aria-hidden", "true");
      expect(fileIcon).toHaveAttribute("width", "16");
      expect(fileIcon).toHaveAttribute("height", "16");
      expect(fileIcon.getAttribute("class")).toContain("shrink-0");
      expect(within(fileRow).queryByTestId("repo-entry-icon-folder")).not.toBeInTheDocument();
      expect(fileRow.textContent).not.toMatch(/[•◦▸]/);
    }

    // Clicking folder `cmd` opens the split file view (FileTreePanel + empty state) with no bullet markers
    fireEvent.click(cmdBtn);
    expect(await screen.findByTestId("file-tree-panel")).toBeInTheDocument();
    const emptyState = screen.getByTestId("file-viewer-empty-state");
    expect(emptyState.textContent).not.toMatch(/[•◦▸]/);
  });

  it("renders unified h-8 [ Raw | Copy | Download ] pill group and removes Back to tree (#224)", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const { client } = createMockClient();
    const { unmount } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    const actions = await screen.findByTestId("file-blob-actions");
    expect(actions.className).toContain("inline-flex");
    expect(actions.className).toContain("h-8");
    expect(actions.className).toContain("items-stretch");
    expect(actions.className).toContain("divide-x");
    expect(actions.className).toContain("overflow-hidden");
    expect(actions.className).toContain("rounded-md");
    expect(actions.className).toContain("border");

    // Sibling header toggle button matches h-8 height
    expect(screen.getByTestId("mobile-file-tree-toggle").className).toContain("h-8");

    // Segment 1: Raw opens in a new tab without download attribute
    const rawLink = within(actions).getByRole("link", { name: "Raw" });
    expect(rawLink).toHaveAttribute(
      "href",
      "/api/v1/repos/stravin-dev/core/blob?ref=main&path=cmd%2Fmain.go&raw=true",
    );
    expect(rawLink).toHaveAttribute("target", "_blank");
    expect(rawLink).toHaveAttribute("rel", "noopener noreferrer");
    expect(rawLink).not.toHaveAttribute("download");
    expect(rawLink.className).toContain("h-full");

    // Segment 2: Copy copies raw file contents and shows copied feedback
    const copyBtn = within(actions).getByRole("button", { name: "Copy raw file contents" });
    expect(copyBtn.className).toContain("h-full");
    expect(copyBtn).not.toHaveAttribute("data-copied");
    fireEvent.click(copyBtn);
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(SAMPLE_TEXT_BLOB.content);
      expect(copyBtn).toHaveAttribute("data-copied", "true");
      expect(copyBtn).toHaveAttribute("title", "Copied");
    });

    // Segment 3: Download links to raw URL with exact file basename
    const downloadLink = within(actions).getByRole("link", { name: "Download file" });
    expect(downloadLink).toHaveAttribute(
      "href",
      "/api/v1/repos/stravin-dev/core/blob?ref=main&path=cmd%2Fmain.go&raw=true",
    );
    expect(downloadLink).toHaveAttribute("download", "main.go");
    expect(downloadLink.className).toContain("h-full");

    // Back to tree button is removed
    expect(screen.queryByRole("button", { name: "Back to tree" })).not.toBeInTheDocument();
    unmount();

    // Binary/SVG blob omits Copy segment while keeping Raw and Download
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="icon.svg"
        client={client}
      />,
    );

    const svgActions = await screen.findByTestId("file-blob-actions");
    expect(within(svgActions).getByRole("link", { name: "Raw" })).toHaveAttribute("target", "_blank");
    expect(
      within(svgActions).queryByRole("button", { name: "Copy raw file contents" }),
    ).not.toBeInTheDocument();
    const svgDownload = within(svgActions).getByRole("link", { name: "Download file" });
    expect(svgDownload).toHaveAttribute("download", "icon.svg");
    expect(screen.queryByRole("button", { name: "Back to tree" })).not.toBeInTheDocument();
  });

  it("renders breadcrumb copy-path button for files and folders, omits at root, and resets on path change (#234)", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const { client } = createMockClient();

    // 1. Repo root: breadcrumb and copy-path button do not render
    const { unmount: unmountRoot } = render(
      <RepoOverviewPage org="stravin-dev" repo="core" client={client} />,
    );
    await screen.findByText(/stream tiered LSM compaction indices/i);
    expect(screen.queryByRole("navigation", { name: "Repository path breadcrumb" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Copy path" })).not.toBeInTheDocument();
    unmountRoot();

    // 2. File (blob) view: copies exact repo-relative path without repo name, shows feedback, and resets on path change
    const { unmount: unmountBlob } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    const blobBreadcrumb = await screen.findByRole("navigation", {
      name: "Repository path breadcrumb",
    });
    const blobCopyBtn = within(blobBreadcrumb).getByRole("button", { name: "Copy path" });
    expect(blobCopyBtn).toHaveAttribute("title", "Copy path");
    expect(blobCopyBtn).not.toHaveAttribute("data-copied");

    fireEvent.click(blobCopyBtn);
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith("cmd/main.go");
      expect(blobCopyBtn).toHaveAttribute("data-copied", "true");
      expect(blobCopyBtn).toHaveAttribute("title", "Copied");
      expect(blobCopyBtn).toHaveAttribute("aria-label", "Copied path");
    });

    // Navigating via breadcrumb to parent folder resets copied feedback
    fireEvent.click(within(blobBreadcrumb).getByRole("button", { name: "cmd" }));
    await waitFor(() => {
      const resetBtn = within(
        screen.getByRole("navigation", { name: "Repository path breadcrumb" }),
      ).getByRole("button", { name: "Copy path" });
      expect(resetBtn).not.toHaveAttribute("data-copied");
      expect(resetBtn).toHaveAttribute("title", "Copy path");
    });
    unmountBlob();

    // 3. Folder (tree) view: copies nested folder path without repo name or leading/trailing slashes
    writeText.mockClear();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="tree"
        initialPath=".github/workflows"
        client={client}
      />,
    );

    const treeBreadcrumb = await screen.findByRole("navigation", {
      name: "Repository path breadcrumb",
    });
    const treeCopyBtn = within(treeBreadcrumb).getByRole("button", { name: "Copy path" });
    expect(treeCopyBtn).toHaveAttribute("title", "Copy path");
    expect(treeCopyBtn).not.toHaveAttribute("data-copied");

    fireEvent.click(treeCopyBtn);
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(".github/workflows");
      expect(treeCopyBtn).toHaveAttribute("data-copied", "true");
      expect(treeCopyBtn).toHaveAttribute("title", "Copied");
      expect(treeCopyBtn).toHaveAttribute("aria-label", "Copied path");
    });
  });
});

describe("CodeBlobViewer & language detection (#55)", () => {
  it("detects languages from file extensions and well-known filenames", () => {
    expect(detectCodeLanguage("cmd/main.go")).toBe("go");
    expect(detectCodeLanguage("web/src/App.tsx")).toBe("tsx");
    expect(detectCodeLanguage("Makefile")).toBe("makefile");
    expect(detectCodeLanguage("deploy/Dockerfile")).toBe("dockerfile");
    expect(detectCodeLanguage("Dockerfile.prod")).toBe("dockerfile");
    expect(detectCodeLanguage("go.mod")).toBe("go");
    expect(detectCodeLanguage("Cargo.toml")).toBe("toml");
    expect(detectCodeLanguage("Jenkinsfile")).toBe("groovy");
    expect(detectCodeLanguage(".gitignore")).toBe("ini");
    expect(detectCodeLanguage(".env.local")).toBe("dotenv");
  });

  it("passes detected language and light/dark theme to @pierre/diffs File", () => {
    const { rerender } = render(
      <CodeBlobViewer
        blob={SAMPLE_TEXT_BLOB}
        rawUrl="/api/v1/repos/stravin-dev/core/blob?path=cmd/main.go&raw=true"
        resolvedTheme="light"
      />,
    );

    const fileEl = screen.getByTestId("pierre-diffs-file");
    expect(fileEl).toHaveAttribute("data-lang", "go");
    expect(fileEl).toHaveAttribute("data-theme-type", "light");
    expect(fileEl).toHaveTextContent("package main");
    expect(screen.getByTestId("code-blob-viewer").style.colorScheme).toBe("light");

    rerender(
      <CodeBlobViewer
        blob={SAMPLE_TEXT_BLOB}
        rawUrl="/api/v1/repos/stravin-dev/core/blob?path=cmd/main.go&raw=true"
        resolvedTheme="dark"
      />,
    );
    expect(screen.getByTestId("pierre-diffs-file")).toHaveAttribute("data-theme-type", "dark");
    expect(screen.getByTestId("code-blob-viewer").style.colorScheme).toBe("dark");
  });
});

describe("FileTreePanel theme colors", () => {
  it("applies resolvedTheme colorScheme and matching selected/tree backgrounds without search overrides", () => {
    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({ ref: "main", path: "", entries: SAMPLE_OVERVIEW.entries }),
    );
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    const { rerender } = render(
      <FileTreePanel
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="light"
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    const panel = screen.getByTestId("file-tree-panel");
    const treeHost = panel.querySelector("file-tree-container") as HTMLElement | null;
    expect(treeHost).not.toBeNull();
    expect(treeHost!.style.colorScheme).toBe("light");
    expect(treeHost!.style.getPropertyValue("--trees-search-bg-override")).toBe("");
    expect(treeHost!.style.getPropertyValue("--trees-input-bg-override")).toBe("");
    expect(treeHost!.style.getPropertyValue("--trees-search-fg-override")).toBe("");
    expect(treeHost!.style.getPropertyValue("--trees-bg-override")).toBe(
      "var(--color-surface)",
    );
    expect(treeHost!.style.getPropertyValue("--trees-selected-bg-override")).toBe(
      treeHost!.style.getPropertyValue("--trees-bg-override"),
    );

    rerender(
      <FileTreePanel
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="dark"
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    expect(treeHost!.style.colorScheme).toBe("dark");
    expect(treeHost!.style.getPropertyValue("--trees-selected-bg-override")).toBe(
      "var(--color-surface)",
    );
  });

  it("shrinks cleanly at MIN_FILE_TREE_WIDTH without rendering a file tree search box (#213, #359)", () => {
    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({ ref: "main", path: "", entries: SAMPLE_OVERVIEW.entries }),
    );
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <FileTreePanel
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="dark"
        width={MIN_FILE_TREE_WIDTH}
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    const panel = screen.getByTestId("file-tree-panel");
    expect(panel.style.width).toBe(`${MIN_FILE_TREE_WIDTH}px`);

    const scrollContainer = screen.getByTestId("file-tree-scroll");
    expect(scrollContainer.className).toContain("min-w-0");
    expect(scrollContainer.className).toContain("overflow-x-hidden");

    const treeHost = panel.querySelector("file-tree-container") as HTMLElement | null;
    expect(treeHost).not.toBeNull();
    expect(treeHost!.style.minWidth).toBe("0px");
    expect(treeHost!.style.getPropertyValue("--trees-padding-inline-override")).toBe("8px");

    const shadowRoot = treeHost!.shadowRoot;
    expect(shadowRoot).not.toBeNull();

    const unsafeStyle = shadowRoot!.querySelector("style[data-file-tree-unsafe-css]");
    expect(unsafeStyle).not.toBeNull();
    const cssText = unsafeStyle!.textContent ?? "";
    expect(cssText).toContain("min-width: 0;");
    expect(cssText).toContain("max-width: 100%;");
    expect(cssText).toContain("box-sizing: border-box;");
    expect(cssText).not.toContain("[data-file-tree-search-container]");
    expect(cssText).not.toContain("[data-file-tree-search-input]");

    expect(shadowRoot!.querySelector("[data-file-tree-search-container]")).toBeNull();
    expect(shadowRoot!.querySelector("[data-file-tree-search-input]")).toBeNull();
  });
});

describe("FileTreePanel dynamic height (#226)", () => {
  it("computes height from top offset and bottom margin, clamping sticky top and min-height floor", () => {
    expect(FILE_TREE_STICKY_TOP).toBe(64);
    expect(FILE_TREE_BOTTOM_MARGIN).toBe(20);
    expect(MIN_FILE_TREE_HEIGHT).toBe(200);

    // Unscrolled below header/tabs/toolbar/breadcrumbs: 900 - 240 - 20 = 640
    expect(computeFileTreeHeight(240, 900)).toBe(640);

    // Partially scrolled: 900 - 120 - 20 = 760
    expect(computeFileTreeHeight(120, 900)).toBe(760);

    // Sticky at top-16 (64px) or above: clamped to 900 - 64 - 20 = 816
    expect(computeFileTreeHeight(64, 900)).toBe(816);
    expect(computeFileTreeHeight(20, 900)).toBe(816);
    expect(computeFileTreeHeight(-40, 900)).toBe(816);

    // Very short viewport enforces MIN_FILE_TREE_HEIGHT floor
    expect(computeFileTreeHeight(240, 350)).toBe(MIN_FILE_TREE_HEIGHT);
    expect(computeFileTreeHeight(240, 0)).toBe(MIN_FILE_TREE_HEIGHT);
    expect(computeFileTreeHeight(240, Number.NaN)).toBe(MIN_FILE_TREE_HEIGHT);
  });

  it("updates panel height on scroll and window resize, clamping sticky state and min-height floor", async () => {
    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({ ref: "main", path: "", entries: SAMPLE_OVERVIEW.entries }),
    );
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    const originalInnerHeight = window.innerHeight;
    let currentTop = 240;
    const rectSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(
        () =>
          ({
            top: currentTop,
            bottom: currentTop + 400,
            left: 0,
            right: 260,
            width: 260,
            height: 400,
            x: 0,
            y: currentTop,
            toJSON: () => ({}),
          }) as DOMRect,
      );

    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      writable: true,
      value: 900,
    });

    try {
      render(
        <FileTreePanel
          org="stravin-dev"
          repo="core"
          activeRef="main"
          currentPath="README.md"
          rootEntries={SAMPLE_OVERVIEW.entries}
          resolvedTheme="dark"
          onSelectFile={vi.fn()}
          client={client}
        />,
      );

      const panel = screen.getByTestId("file-tree-panel");
      // Initial unscrolled offset: 900 - 240 - 20 = 640px
      expect(panel.style.height).toBe("640px");

      // Scroll down partially: top moves to 120 -> 900 - 120 - 20 = 760px
      currentTop = 120;
      fireEvent(window, new Event("scroll"));
      await waitFor(() => {
        expect(panel.style.height).toBe("760px");
      });

      // Scroll into sticky position (top <= 64): clamped to 900 - 64 - 20 = 816px
      currentTop = 40;
      fireEvent(window, new Event("scroll"));
      await waitFor(() => {
        expect(panel.style.height).toBe("816px");
      });

      // Shrink viewport to very short height: clamped to MIN_FILE_TREE_HEIGHT (200px)
      currentTop = 240;
      Object.defineProperty(window, "innerHeight", {
        configurable: true,
        writable: true,
        value: 350,
      });
      fireEvent(window, new Event("resize"));
      await waitFor(() => {
        expect(panel.style.height).toBe(`${MIN_FILE_TREE_HEIGHT}px`);
      });
    } finally {
      rectSpy.mockRestore();
      Object.defineProperty(window, "innerHeight", {
        configurable: true,
        writable: true,
        value: originalInnerHeight,
      });
    }
  });

  it("keeps the RepoOverviewPage resize separator height aligned with FileTreePanel on mount and scroll", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname === "/api/v1/repos/stravin-dev/core/overview") {
        return jsonResponse({ ...SAMPLE_OVERVIEW, ref: "main" });
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/tree") {
        return jsonResponse(
          url.searchParams.get("path") === "cmd"
            ? SAMPLE_SUBTREE
            : { ref: "main", path: "", entries: SAMPLE_OVERVIEW.entries },
        );
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/blob") {
        return jsonResponse(SAMPLE_TEXT_BLOB);
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const originalInnerHeight = window.innerHeight;
    let currentTop = 220;
    const rectSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(
        () =>
          ({
            top: currentTop,
            bottom: currentTop + 400,
            left: 0,
            right: 260,
            width: 260,
            height: 400,
            x: 0,
            y: currentTop,
            toJSON: () => ({}),
          }) as DOMRect,
      );

    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      writable: true,
      value: 900,
    });

    try {
      render(
        <RepoOverviewPage
          org="stravin-dev"
          repo="core"
          initialRef="main"
          initialMode="blob"
          initialPath="cmd/main.go"
          client={client}
        />,
      );

      const panel = await screen.findByTestId("file-tree-panel");
      const separator = screen.getByRole("separator", { name: "Resize file tree" });

      // Initial unscrolled: 900 - 220 - 20 = 660px on both panel and separator
      expect(panel.style.height).toBe("660px");
      expect(separator.style.height).toBe("660px");
      expect(separator.className).not.toContain("lg:h-[calc(100vh-5rem)]");

      // Scroll to sticky top: 900 - 64 - 20 = 816px on both
      currentTop = 64;
      fireEvent(window, new Event("scroll"));
      await waitFor(() => {
        expect(panel.style.height).toBe("816px");
        expect(separator.style.height).toBe("816px");
      });
    } finally {
      rectSpy.mockRestore();
      Object.defineProperty(window, "innerHeight", {
        configurable: true,
        writable: true,
        value: originalInnerHeight,
      });
    }
  });

  it("leaves mobile drawer variant unchanged without sidebar inline height", () => {
    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({ ref: "main", path: "", entries: SAMPLE_OVERVIEW.entries }),
    );
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <FileTreePanel
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="dark"
        variant="drawer"
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    const drawerPanel = screen.getByTestId("mobile-file-tree-panel");
    expect(drawerPanel.style.height).toBe("");
    expect(drawerPanel.className).toContain("h-full");
  });
});

describe("FileTreePanel state preservation across navigation (#230)", () => {
  const MULTI_DIR_ROOT_ENTRIES = [
    {
      name: "cmd",
      path: "cmd",
      mode: "040000",
      type: "tree" as const,
      oid: "t_cmd",
      size_bytes: 0,
    },
    {
      name: "docs",
      path: "docs",
      mode: "040000",
      type: "tree" as const,
      oid: "t_docs",
      size_bytes: 0,
    },
    {
      name: "pkg",
      path: "pkg",
      mode: "040000",
      type: "tree" as const,
      oid: "t_pkg",
      size_bytes: 0,
    },
    {
      name: "README.md",
      path: "README.md",
      mode: "100644",
      type: "blob" as const,
      oid: "b_readme",
      size_bytes: 120,
    },
  ];

  function createMultiDirClient() {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname.endsWith("/tree")) {
        const ref = url.searchParams.get("ref") || "main";
        const path = url.searchParams.get("path") || "";
        if (path === "cmd") {
          return jsonResponse({
            ref,
            path: "cmd",
            entries: [
              {
                name: "main.go",
                path: "cmd/main.go",
                mode: "100644",
                type: "blob",
                oid: "b_cmd_main",
                size_bytes: 42,
              },
            ],
          });
        }
        if (path === "pkg") {
          return jsonResponse({
            ref,
            path: "pkg",
            entries: [
              {
                name: "util.go",
                path: "pkg/util.go",
                mode: "100644",
                type: "blob",
                oid: "b_pkg_util",
                size_bytes: 64,
              },
            ],
          });
        }
        if (path === "docs") {
          return jsonResponse({
            ref,
            path: "docs",
            entries: [
              {
                name: "guide.md",
                path: "docs/guide.md",
                mode: "100644",
                type: "blob",
                oid: "b_docs_guide",
                size_bytes: 80,
              },
            ],
          });
        }
        return jsonResponse({ ref, path: "", entries: MULTI_DIR_ROOT_ENTRIES });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    return {
      fetchMock,
      client: new StravinApiClient({ fetchImpl: fetchMock }),
    };
  }

  function getShadowRoot(panelTestId = "file-tree-panel"): ShadowRoot {
    const panel = screen.getByTestId(panelTestId);
    const host = panel.querySelector("file-tree-container") as HTMLElement | null;
    expect(host).not.toBeNull();
    expect(host!.shadowRoot).not.toBeNull();
    return host!.shadowRoot!;
  }

  function getVisibleItemPaths(panelTestId = "file-tree-panel"): string[] {
    const shadow = getShadowRoot(panelTestId);
    return Array.from(shadow.querySelectorAll("[data-item-path]"))
      .map((el) => el.getAttribute("data-item-path"))
      .filter((p): p is string => Boolean(p));
  }

  function clickTreeItem(path: string, panelTestId = "file-tree-panel") {
    const shadow = getShadowRoot(panelTestId);
    const el =
      shadow.querySelector(`[data-item-path="${path}"]`) ??
      shadow.querySelector(`[data-item-path="${path}/"]`);
    expect(el).not.toBeNull();
    fireEvent.click(el!);
  }

  it("preserves expanded and collapsed folders and loaded children across rerender and full remount for same org/repo@ref", async () => {
    const { client, fetchMock } = createMultiDirClient();
    const onSelectFile = vi.fn();

    const { rerender, unmount } = render(
      <FileTreePanel
        org="stravin-dev"
        repo="tree-persist"
        activeRef="main"
        currentPath="cmd/main.go"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    // Initial mount: cmd auto-expands and loads cmd/main.go; pkg and docs start collapsed
    await waitFor(() => {
      expect(getVisibleItemPaths()).toContain("cmd/main.go");
    });
    expect(getVisibleItemPaths()).not.toContain("pkg/util.go");
    expect(getVisibleItemPaths()).not.toContain("docs/guide.md");

    // Expand pkg -> loads pkg/util.go
    clickTreeItem("pkg");
    await waitFor(() => {
      expect(getVisibleItemPaths()).toContain("pkg/util.go");
    });

    // Collapse cmd -> hides cmd/main.go while pkg/util.go stays visible
    clickTreeItem("cmd");
    await waitFor(() => {
      expect(getVisibleItemPaths()).not.toContain("cmd/main.go");
    });
    expect(getVisibleItemPaths()).toContain("pkg/util.go");

    // 1. Prop-change navigation (rerender) to README.md preserves pkg expanded & cmd collapsed
    rerender(
      <FileTreePanel
        org="stravin-dev"
        repo="tree-persist"
        activeRef="main"
        currentPath="README.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    await waitFor(() => {
      expect(getVisibleItemPaths()).toContain("pkg/util.go");
      expect(getVisibleItemPaths()).not.toContain("cmd/main.go");
      expect(getVisibleItemPaths()).not.toContain("docs/guide.md");
    });

    const pkgFetchesBeforeRemount = fetchMock.mock.calls.filter(([input]) =>
      String(input).includes("path=pkg"),
    ).length;
    expect(pkgFetchesBeforeRemount).toBe(1);

    // 2. Full unmount + remount navigating to docs/guide.md:
    //    - docs auto-expands (ancestor of currentPath)
    //    - pkg stays expanded with pkg/util.go already populated (no re-fetch)
    //    - cmd stays collapsed
    unmount();

    const remounted = render(
      <FileTreePanel
        org="stravin-dev"
        repo="tree-persist"
        activeRef="main"
        currentPath="docs/guide.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    await waitFor(() => {
      const visible = getVisibleItemPaths();
      expect(visible).toContain("docs/guide.md");
      expect(visible).toContain("pkg/util.go");
      expect(visible).not.toContain("cmd/main.go");
    });

    const pkgFetchesAfterRemount = fetchMock.mock.calls.filter(([input]) =>
      String(input).includes("path=pkg"),
    ).length;
    expect(pkgFetchesAfterRemount).toBe(1);

    // 3. Mobile drawer shares the same org/repo@ref expanded/collapsed state
    remounted.unmount();
    render(
      <FileTreePanel
        variant="drawer"
        org="stravin-dev"
        repo="tree-persist"
        activeRef="main"
        currentPath="docs/guide.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    await waitFor(() => {
      const visible = getVisibleItemPaths("mobile-file-tree-panel");
      expect(visible).toContain("docs/guide.md");
      expect(visible).toContain("pkg/util.go");
      expect(visible).not.toContain("cmd/main.go");
    });
  });

  it("resets folder state cleanly when switching activeRef or repo", async () => {
    const { client } = createMultiDirClient();
    const onSelectFile = vi.fn();

    const { rerender } = render(
      <FileTreePanel
        org="stravin-dev"
        repo="tree-switch-a"
        activeRef="main"
        currentPath="README.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    clickTreeItem("pkg");
    await waitFor(() => {
      expect(getVisibleItemPaths()).toContain("pkg/util.go");
    });

    // Switch ref -> fresh state for new ref (pkg is NOT leaked as expanded)
    rerender(
      <FileTreePanel
        org="stravin-dev"
        repo="tree-switch-a"
        activeRef="feat/lsm-pack"
        currentPath="README.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    await waitFor(() => {
      expect(getVisibleItemPaths()).not.toContain("pkg/util.go");
    });

    // Switch repo -> fresh state for new repo (pkg is NOT leaked from tree-switch-a@main)
    rerender(
      <FileTreePanel
        org="stravin-dev"
        repo="tree-switch-b"
        activeRef="main"
        currentPath="README.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    await waitFor(() => {
      expect(getVisibleItemPaths()).not.toContain("pkg/util.go");
    });

    // Switch org -> fresh state for new org (pkg is NOT leaked from stravin-dev/tree-switch-a@main)
    rerender(
      <FileTreePanel
        org="other-org"
        repo="tree-switch-a"
        activeRef="main"
        currentPath="README.md"
        rootEntries={MULTI_DIR_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    await waitFor(() => {
      expect(getVisibleItemPaths()).not.toContain("pkg/util.go");
    });
  });

  it("preserves FileTreePanel folder state across RepoOverviewPage route-driven blob navigation", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname.endsWith("/overview")) {
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          ref: "main",
          entries: MULTI_DIR_ROOT_ENTRIES,
        });
      }
      if (url.pathname.endsWith("/tree")) {
        const path = url.searchParams.get("path") || "";
        if (path === "cmd") {
          return jsonResponse({
            ref: "main",
            path: "cmd",
            entries: [
              {
                name: "main.go",
                path: "cmd/main.go",
                mode: "100644",
                type: "blob",
                oid: "b_cmd_main",
                size_bytes: 42,
              },
            ],
          });
        }
        if (path === "pkg") {
          return jsonResponse({
            ref: "main",
            path: "pkg",
            entries: [
              {
                name: "util.go",
                path: "pkg/util.go",
                mode: "100644",
                type: "blob",
                oid: "b_pkg_util",
                size_bytes: 64,
              },
            ],
          });
        }
        return jsonResponse({ ref: "main", path: "", entries: MULTI_DIR_ROOT_ENTRIES });
      }
      if (url.pathname.endsWith("/blob")) {
        const path = url.searchParams.get("path") || "";
        return jsonResponse({
          ...SAMPLE_TEXT_BLOB,
          path,
          name: path.split("/").pop() || path,
          content: `// file: ${path}\n`,
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    const { rerender } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    await screen.findByTestId("file-tree-panel");
    await waitFor(() => {
      expect(getVisibleItemPaths()).toContain("cmd/main.go");
    });

    // Expand pkg and collapse cmd
    clickTreeItem("pkg");
    await waitFor(() => {
      expect(getVisibleItemPaths()).toContain("pkg/util.go");
    });
    clickTreeItem("cmd");
    await waitFor(() => {
      expect(getVisibleItemPaths()).not.toContain("cmd/main.go");
    });

    // Simulate shell router updating initialPath on navigation (triggers loadOverview -> loading -> remount)
    rerender(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="README.md"
        client={client}
      />,
    );

    await screen.findByLabelText("File viewer for README.md");
    await waitFor(() => {
      const visible = getVisibleItemPaths();
      expect(visible).toContain("pkg/util.go");
      expect(visible).not.toContain("cmd/main.go");
    });
  });
});

describe("CommitLogPage (#53)", () => {
  const SAMPLE_COMMITS: RepoCommitsResponse = {
    ref: "main",
    total_commits: 42,
    has_more: true,
    commits: [
      {
        oid: "a8f31c9000000000000000000000000000000000",
        short_oid: "a8f31c9",
        tree_oid: "t1",
        parent_oids: ["b9e42d1000000000000000000000000000000000"],
        author_name: "benwart",
        author_email: "ben@stravin.dev",
        author_time: "2026-11-27T10:00:00Z",
        committer_name: "benwart",
        committer_email: "ben@stravin.dev",
        committer_time: "2026-11-27T10:00:00Z",
        subject: "feat(pack): stream tiered LSM compaction indices",
        body: "Adds range-GET index streaming for packfiles.",
        verified: true,
        verification_status: "VERIFIED",
        verification_reason: "valid",
        key_fingerprint: "SHA256:abcdef123456",
      },
      {
        oid: "b9e42d1000000000000000000000000000000000",
        short_oid: "b9e42d1",
        tree_oid: "t0",
        parent_oids: [],
        author_name: "elena",
        author_email: "elena@stravin.dev",
        author_time: "2026-11-26T08:00:00Z",
        committer_name: "elena",
        committer_email: "elena@stravin.dev",
        committer_time: "2026-11-26T08:00:00Z",
        subject: "chore: bootstrap repository",
        verified: false,
        verification_status: "UNVERIFIED",
        verification_reason: "unsigned",
      },
    ],
  };

  it("renders commits, Verified badge, body toggle, path filter, pagination, and navigation", async () => {
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse(SAMPLE_COMMITS));
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <CommitLogPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        client={client}
        onNavigate={onNavigate}
      />,
    );

    expect(
      await screen.findByText("stream tiered LSM compaction indices"),
    ).toBeInTheDocument();
    expect(screen.getByText("pack:")).toBeInTheDocument();
    expect(screen.getByText("Verified")).toBeInTheDocument();
    expect(screen.getByText("a8f31c9")).toBeInTheDocument();
    expect(screen.getByText("42 commits")).toBeInTheDocument();

    // Expand commit body
    fireEvent.click(screen.getByLabelText("Toggle commit message body for a8f31c9"));
    expect(screen.getByText("Adds range-GET index streaming for packfiles.")).toBeInTheDocument();

    // Commit SHA link, copy button, and browse-tree link
    const shaLink = screen.getByRole("link", { name: "a8f31c9" });
    expect(shaLink).toHaveAttribute(
      "href",
      "/stravin-dev/core/commit/a8f31c9000000000000000000000000000000000",
    );
    fireEvent.click(shaLink);
    expect(onNavigate).toHaveBeenCalledWith(
      "/stravin-dev/core/commit/a8f31c9000000000000000000000000000000000",
    );

    expect(screen.getAllByRole("button", { name: "Copy full commit SHA" }).length).toBeGreaterThan(0);

    // Navigate to tree at commit OID
    const browseLinks = screen.getAllByRole("link", {
      name: "Browse repository at this commit",
    });
    expect(browseLinks[0]).toHaveAttribute(
      "href",
      "/stravin-dev/core/tree/a8f31c9000000000000000000000000000000000",
    );
    fireEvent.click(browseLinks[0]!);
    expect(onNavigate).toHaveBeenCalledWith(
      "/stravin-dev/core/tree/a8f31c9000000000000000000000000000000000",
    );

    // Filter by path
    fireEvent.change(screen.getByLabelText("Filter commits by path"), {
      target: { value: "cmd/main.go" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("path=cmd%2Fmain.go"),
        expect.anything(),
      );
    });

    // Load more pagination
    fireEvent.click(screen.getByRole("button", { name: "Load more commits" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("limit=60"),
        expect.anything(),
      );
    });
  });

  it("renders circular user avatars on each commit row with noreply and initials fallbacks (#92)", async () => {
    const commitsWithFallbacks: RepoCommitsResponse = {
      ...SAMPLE_COMMITS,
      commits: [
        ...SAMPLE_COMMITS.commits,
        {
          oid: "c0e53f2000000000000000000000000000000000",
          short_oid: "c0e53f2",
          tree_oid: "t2",
          parent_oids: [],
          author_name: "Jane Doe",
          author_email: "jane@example.com",
          author_time: "2026-11-25T08:00:00Z",
          committer_name: "Jane Doe",
          committer_email: "jane@example.com",
          committer_time: "2026-11-25T08:00:00Z",
          subject: "docs: add contributor notes",
          verified: false,
          verification_status: "UNVERIFIED",
          verification_reason: "unsigned",
        },
        {
          oid: "d1f64a3000000000000000000000000000000000",
          short_oid: "d1f64a3",
          tree_oid: "t3",
          parent_oids: [],
          author_name: "Sam Rivera",
          author_email: "sam_r@users.noreply.stravin.local",
          author_time: "2026-11-24T08:00:00Z",
          committer_name: "Sam Rivera",
          committer_email: "sam_r@users.noreply.stravin.local",
          committer_time: "2026-11-24T08:00:00Z",
          subject: "fix: noreply author email",
          verified: false,
          verification_status: "UNVERIFIED",
          verification_reason: "unsigned",
        },
      ],
    };
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse(commitsWithFallbacks));
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<CommitLogPage org="stravin-dev" repo="core" initialRef="main" client={client} />);

    const benAvatar = await screen.findByRole("img", { name: "benwart avatar" });
    expect(benAvatar.tagName.toLowerCase()).toBe("img");
    expect(benAvatar).toHaveAttribute("src", "/api/v1/avatars/users/benwart");
    expect(benAvatar).toHaveAttribute("data-avatar-kind", "user");
    expect(benAvatar.className).toContain("rounded-full");

    const elenaAvatar = screen.getByRole("img", { name: "elena avatar" });
    expect(elenaAvatar.tagName.toLowerCase()).toBe("img");
    expect(elenaAvatar).toHaveAttribute("src", "/api/v1/avatars/users/elena");

    const janeAvatar = screen.getByRole("img", { name: "Jane Doe avatar" });
    expect(janeAvatar.tagName.toLowerCase()).toBe("span");
    expect(janeAvatar).toHaveTextContent("JD");
    expect(janeAvatar.className).toContain("rounded-full");

    const samAvatar = screen.getByRole("img", { name: "Sam Rivera avatar" });
    expect(samAvatar.tagName.toLowerCase()).toBe("img");
    expect(samAvatar).toHaveAttribute("src", "/api/v1/avatars/users/sam_r");
  });

  it("renders conventional commit subjects with type pill and scope and keeps non-conventional subjects verbatim (#188)", async () => {
    const commitsPayload = {
      ref: "refs/heads/main",
      path: "",
      total_commits: 2,
      has_more: false,
      commits: [
        {
          oid: "1111111000000000000000000000000000000000",
          short_oid: "1111111",
          tree_oid: "t1",
          parent_oids: [],
          author_name: "benwart",
          author_email: "benwart@stravin.dev",
          author_time: "2026-11-30T08:00:00Z",
          committer_name: "benwart",
          committer_email: "benwart@stravin.dev",
          committer_time: "2026-11-30T08:00:00Z",
          subject: "fix(code,web): viewport-height scrollable and resizable file viewer tree",
          verified: true,
          verification_status: "VERIFIED" as const,
          verification_reason: "valid",
        },
        {
          oid: "2222222000000000000000000000000000000000",
          short_oid: "2222222",
          tree_oid: "t2",
          parent_oids: [],
          author_name: "benwart",
          author_email: "benwart@stravin.dev",
          author_time: "2026-11-29T08:00:00Z",
          committer_name: "benwart",
          committer_email: "benwart@stravin.dev",
          committer_time: "2026-11-29T08:00:00Z",
          subject: "Initial commit",
          verified: false,
          verification_status: "UNVERIFIED" as const,
          verification_reason: "unsigned",
        },
      ],
    };
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse(commitsPayload));
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<CommitLogPage org="stravin-dev" repo="platform" initialRef="main" client={client} />);

    expect(await screen.findByTestId("conventional-type-pill")).toHaveTextContent("Fix");
    expect(screen.getByTestId("conventional-scope")).toHaveTextContent("code,web:");
    expect(screen.getByTestId("conventional-description")).toHaveTextContent(
      "viewport-height scrollable and resizable file viewer tree",
    );
    expect(screen.getByText("Initial commit")).toBeInTheDocument();
    expect(screen.getAllByTestId("conventional-type-pill")).toHaveLength(1);
  });

  it("styles merge commits with dimmed row and inline merge icon while keeping normal commits crisp (#193)", async () => {
    const mergePayload: RepoCommitsResponse = {
      ref: "main",
      total_commits: 2,
      has_more: false,
      commits: [
        {
          oid: "1111111111111111111111111111111111111111",
          short_oid: "1111111",
          tree_oid: "t1",
          parent_oids: [
            "2222222222222222222222222222222222222222",
            "3333333333333333333333333333333333333333",
          ],
          author_name: "benwart",
          author_email: "benwart@stravin.dev",
          author_time: "2026-11-30T10:00:00Z",
          committer_name: "benwart",
          committer_email: "benwart@stravin.dev",
          committer_time: "2026-11-30T10:00:00Z",
          subject: "feat(review,run): upgrade PR Checks tab (#191) (#192)",
          verified: true,
          verification_status: "VERIFIED",
          verification_reason: "valid",
        },
        {
          oid: "2222222222222222222222222222222222222222",
          short_oid: "2222222",
          tree_oid: "t2",
          parent_oids: ["0000000000000000000000000000000000000000"],
          author_name: "benwart",
          author_email: "benwart@stravin.dev",
          author_time: "2026-11-30T09:55:00Z",
          committer_name: "benwart",
          committer_email: "benwart@stravin.dev",
          committer_time: "2026-11-30T09:55:00Z",
          subject: "feat(review,run): upgrade PR Checks tab (#191)",
          verified: true,
          verification_status: "VERIFIED",
          verification_reason: "valid",
        },
      ],
    };
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse(mergePayload));
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<CommitLogPage org="stravin-dev" repo="platform" initialRef="main" client={client} />);

    const mergeDesc = await screen.findByText("upgrade PR Checks tab (#191) (#192)");
    const mergeRow = mergeDesc.closest("li");
    expect(mergeRow).not.toBeNull();
    expect(mergeRow).toHaveAttribute("data-merge-commit", "true");
    expect(mergeRow?.className).toContain("opacity-65");
    expect(mergeRow?.querySelector('[data-testid="merge-commit-icon"]')).not.toBeNull();
    expect(mergeRow?.textContent).toContain("1111111");
    expect(
      mergeRow?.querySelector('a[aria-label="Browse repository at this commit"]'),
    ).not.toBeNull();
    expect(
      mergeRow?.querySelector('button[aria-label="Copy full commit SHA"]'),
    ).not.toBeNull();

    const normalDesc = screen.getByText("upgrade PR Checks tab (#191)");
    const normalRow = normalDesc.closest("li");
    expect(normalRow).not.toBeNull();
    expect(normalRow).not.toHaveAttribute("data-merge-commit");
    expect(normalRow?.className).not.toContain("opacity-65");
    expect(normalRow?.querySelector('[data-testid="merge-commit-icon"]')).toBeNull();
    expect(screen.getAllByTestId("merge-commit-icon")).toHaveLength(1);
  });

  it("promotes boilerplate merge commit body title directly with ConventionalTitle styling and keeps merge subject under expand toggle (#205)", async () => {
    const mergePayload: RepoCommitsResponse = {
      ref: "main",
      total_commits: 1,
      has_more: false,
      commits: [
        {
          oid: "4444444444444444444444444444444444444444",
          short_oid: "4444444",
          tree_oid: "t4",
          parent_oids: [
            "5555555555555555555555555555555555555555",
            "6666666666666666666666666666666666666666",
          ],
          author_name: "benwart",
          author_email: "benwart@stravin.dev",
          author_time: "2026-11-30T10:05:00Z",
          committer_name: "benwart",
          committer_email: "benwart@stravin.dev",
          committer_time: "2026-11-30T10:05:00Z",
          subject: "Merge pull request #2 from feat/foo",
          body: "feat(code): add widget",
          verified: true,
          verification_status: "VERIFIED",
          verification_reason: "valid",
        },
      ],
    };
    const fetchMock = vi.fn<typeof fetch>(async () => jsonResponse(mergePayload));
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<CommitLogPage org="stravin-dev" repo="platform" initialRef="main" client={client} />);

    const desc = await screen.findByText("add widget");
    const mergeRow = desc.closest("li");
    expect(mergeRow).not.toBeNull();
    expect(mergeRow).toHaveAttribute("data-merge-commit", "true");
    expect(mergeRow?.className).toContain("opacity-65");
    expect(mergeRow?.querySelector('[data-testid="merge-commit-icon"]')).not.toBeNull();
    expect(mergeRow?.querySelector('[data-testid="conventional-type-pill"]')?.textContent).toBe(
      "Feat",
    );
    expect(mergeRow?.querySelector('[data-testid="conventional-scope"]')?.textContent).toBe(
      "code:",
    );
    expect(screen.queryByText("Merge pull request #2 from feat/foo")).toBeNull();

    const toggle = screen.getByRole("button", {
      name: /Toggle commit message body for 4444444/i,
    });
    fireEvent.click(toggle);
    expect(screen.getByText("Merge pull request #2 from feat/foo")).toBeInTheDocument();
  });
});

describe("commitAuthorAvatarUrl (#92)", () => {
  it("resolves explicit avatar URL, safe username slug, noreply email, and undefined fallback", () => {
    expect(
      commitAuthorAvatarUrl("Jane Doe", "jane@example.com", "/api/v1/avatars/users/jane?v=abc"),
    ).toBe("/api/v1/avatars/users/jane?v=abc");
    expect(commitAuthorAvatarUrl("benwart", "ben@stravin.dev")).toBe(
      "/api/v1/avatars/users/benwart",
    );
    expect(commitAuthorAvatarUrl("elena.dev_1-2", "elena@example.com")).toBe(
      "/api/v1/avatars/users/elena.dev_1-2",
    );
    expect(commitAuthorAvatarUrl("Jane Doe", "jane.doe@users.noreply.stravin.local")).toBe(
      "/api/v1/avatars/users/jane.doe",
    );
    expect(commitAuthorAvatarUrl("Jane Doe", "jane@example.com")).toBeUndefined();
    expect(commitAuthorAvatarUrl("   ", "")).toBeUndefined();
    expect(commitAuthorAvatarUrl("Jane Doe", "bad space@users.noreply.stravin.local")).toBeUndefined();
    expect(commitAuthorAvatarUrl("benwart", "ben@stravin.dev", "javascript:alert(1)")).toBe(
      "/api/v1/avatars/users/benwart",
    );
  });
});

describe("Branches navigation and BranchesPage (#145)", () => {
  it("clicking either the branch count number or the word 'branches' on RepoOverviewPage navigates to /{org}/{repo}/branches", async () => {
    const client = new StravinApiClient({ baseUrl: "" });
    vi.spyOn(client, "getRepoOverview").mockResolvedValue(SAMPLE_OVERVIEW);
    vi.spyOn(client, "getRepoReadme").mockResolvedValue({
      ref: "main",
      path: "README.md",
      oid: "b_readme",
      size_bytes: 12,
      raw_markdown: "Hello",
      sanitized_html: "<p>Hello</p>",
    });
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="acme/sub"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    const branchesBtn = await screen.findByRole("button", { name: /12 branches/i });
    const countStrong = within(branchesBtn).getByText("12");
    fireEvent.click(countStrong);
    fireEvent.click(branchesBtn);

    expect(onNavigate).toHaveBeenCalledTimes(2);
    expect(onNavigate).toHaveBeenNthCalledWith(1, "/acme/sub/core/branches");
    expect(onNavigate).toHaveBeenNthCalledWith(2, "/acme/sub/core/branches");
  });

  it("lists branches, disables delete on default branch, and deletes non-default branch on confirmation", async () => {
    const client = new StravinApiClient({ baseUrl: "" });
    vi.spyOn(client, "listRepoRefs").mockResolvedValue({
      default_branch: "main",
      head_oid: "a8f31c9000000000000000000000000000000000",
      branch_count: 2,
      tag_count: 1,
      refs: SAMPLE_OVERVIEW.refs,
    });
    const deleteSpy = vi
      .spyOn(client, "deleteRepoBranch")
      .mockResolvedValue({ deleted: true, ref_name: "refs/heads/feat/lsm-pack" });
    const onNavigate = vi.fn();

    render(
      <BranchesPage
        org="stravin-dev"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    expect(await screen.findByRole("button", { name: "main" })).toBeInTheDocument();
    expect(screen.getByText("default")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete branch main" })).toBeDisabled();

    const deleteFeatBtn = screen.getByRole("button", { name: "Delete branch feat/lsm-pack" });
    expect(deleteFeatBtn).toBeEnabled();
    fireEvent.click(deleteFeatBtn);

    const confirmBtn = screen.getByRole("button", { name: "Confirm delete" });
    fireEvent.click(confirmBtn);

    await waitFor(() => {
      expect(deleteSpy).toHaveBeenCalledWith("stravin-dev/core", "feat/lsm-pack");
      expect(screen.queryByRole("button", { name: "feat/lsm-pack" })).not.toBeInTheDocument();
    });
    expect(screen.getByRole("status")).toHaveTextContent("Deleted branch feat/lsm-pack.");
  });
});

describe("Tags navigation and TagsPage (#147)", () => {
  it("clicking either the tag count number or the word 'tags' on RepoOverviewPage navigates to /{org}/{repo}/tags", async () => {
    const client = new StravinApiClient({ baseUrl: "" });
    vi.spyOn(client, "getRepoOverview").mockResolvedValue(SAMPLE_OVERVIEW);
    vi.spyOn(client, "getRepoReadme").mockResolvedValue({
      ref: "main",
      path: "README.md",
      oid: "b_readme",
      size_bytes: 12,
      raw_markdown: "Hello",
      sanitized_html: "<p>Hello</p>",
    });
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="acme/sub"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    const tagsBtn = await screen.findByRole("button", { name: /18 tags/i });
    const countStrong = within(tagsBtn).getByText("18");
    fireEvent.click(countStrong);
    fireEvent.click(tagsBtn);

    expect(onNavigate).toHaveBeenCalledTimes(2);
    expect(onNavigate).toHaveBeenNthCalledWith(1, "/acme/sub/core/tags");
    expect(onNavigate).toHaveBeenNthCalledWith(2, "/acme/sub/core/tags");
  });

  it("lists tags, navigates to browse code at tag, and deletes a tag on inline confirmation", async () => {
    const client = new StravinApiClient({ baseUrl: "" });
    vi.spyOn(client, "listRepoRefs").mockResolvedValue({
      default_branch: "main",
      head_oid: SAMPLE_OVERVIEW.head_oid,
      branch_count: 2,
      tag_count: 2,
      refs: [
        ...SAMPLE_OVERVIEW.refs,
        {
          name: "refs/tags/release/v2.0.0",
          short_name: "release/v2.0.0",
          target_oid: SAMPLE_OVERVIEW.refs[1]!.target_oid,
          kind: "tag",
        },
      ],
    });
    const deleteSpy = vi
      .spyOn(client, "deleteRepoTag")
      .mockResolvedValue({ deleted: true, ref_name: "refs/tags/release/v2.0.0" });
    const onNavigate = vi.fn();

    render(
      <TagsPage
        org="stravin-dev"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    const tagLink = await screen.findByRole("button", { name: "v1.12.1" });
    expect(screen.getByText("a8f31c9")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "main" })).not.toBeInTheDocument();

    fireEvent.click(tagLink);
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/tree/v1.12.1");

    const deleteTagBtn = screen.getByRole("button", { name: "Delete tag release/v2.0.0" });
    expect(deleteTagBtn).toBeEnabled();
    fireEvent.click(deleteTagBtn);

    const confirmBtn = screen.getByRole("button", { name: "Confirm delete" });
    fireEvent.click(confirmBtn);

    await waitFor(() => {
      expect(deleteSpy).toHaveBeenCalledWith("stravin-dev/core", "release/v2.0.0");
      expect(screen.queryByRole("button", { name: "release/v2.0.0" })).not.toBeInTheDocument();
    });
    expect(screen.getByRole("status")).toHaveTextContent("Deleted tag release/v2.0.0.");
  });

  it("resolves direct slash-branch blob URLs via resolveRepoRefPath and keeps legacy refs/heads compatibility", async () => {
    const client = new StravinApiClient({ baseUrl: "" });
    const resolveSpy = vi
      .spyOn(client, "resolveRepoRefPath")
      .mockResolvedValue({
        ref: "feat/lsm-pack",
        path: "README.md",
        full_ref: "refs/heads/feat/lsm-pack",
        kind: "branch",
      });
    const overviewSpy = vi
      .spyOn(client, "getRepoOverview")
      .mockResolvedValue({
        ...SAMPLE_OVERVIEW,
        ref: "feat/lsm-pack",
      });
    const blobSpy = vi
      .spyOn(client, "getRepoBlob")
      .mockResolvedValue({
        ref: "feat/lsm-pack",
        path: "README.md",
        name: "README.md",
        oid: "b_readme",
        size_bytes: 18,
        is_binary: false,
        is_svg: false,
        truncated: false,
        content_type: "text/plain",
        content: "# Slash branch ok\n",
      });

    const { unmount } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="feat"
        initialMode="blob"
        initialPath="lsm-pack/README.md"
        client={client}
      />,
    );

    await waitFor(() => {
      expect(resolveSpy).toHaveBeenCalledWith("stravin-dev", "core", "feat/lsm-pack/README.md");
      expect(overviewSpy).toHaveBeenCalledWith("stravin-dev", "core", "feat/lsm-pack");
      expect(blobSpy).toHaveBeenCalledWith("stravin-dev", "core", "feat/lsm-pack", "README.md");
    });
    expect(await screen.findByText(/Slash branch ok/)).toBeInTheDocument();
    unmount();

    // Legacy refs/heads/main URL displays short ref name and emits clean short URLs
    const onNavigate = vi.fn();
    overviewSpy.mockResolvedValue({
      ...SAMPLE_OVERVIEW,
      ref: "refs/heads/main",
    });
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="refs/heads/main"
        initialMode="tree"
        initialPath=""
        onNavigate={onNavigate}
        client={client}
      />,
    );
    const branchBtn = await screen.findByLabelText(/Switch branch or tag/i);
    expect(branchBtn).toHaveTextContent("main");
  });
});

describe("Unified CommitShaActions across @stravin/code views (#202)", () => {
  it("renders commit link + copy (no browse) in RepoOverviewPage latest commit bar, and full 3-control pill in BranchesPage and TagsPage", async () => {
    const onNavigate = vi.fn();
    const overviewFetch = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/overview")) return jsonResponse(SAMPLE_OVERVIEW);
      if (url.includes("/tree")) {
        return jsonResponse({
          ref: "main",
          path: "",
          entries: [],
          latest_commit: SAMPLE_OVERVIEW.latest_commit,
        });
      }
      if (url.includes("/readme")) return jsonResponse({ error: "not found" }, 404);
      if (url.includes("/refs")) {
        return jsonResponse({
          refs: [
            {
              name: "refs/heads/main",
              short_name: "main",
              kind: "branch",
              target_oid: "a8f31c9000000000000000000000000000000000",
              is_default: true,
            },
            {
              name: "refs/tags/v1.0.0",
              short_name: "v1.0.0",
              kind: "tag",
              target_oid: "b9e42d0000000000000000000000000000000000",
            },
          ],
        });
      }
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl: overviewFetch });

    // 1. RepoOverviewPage latest commit bar: commit link + copy, NO browse link
    const { unmount } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );
    const overviewShaLink = await screen.findByRole("link", { name: "a8f31c9" });
    expect(overviewShaLink).toHaveAttribute(
      "href",
      "/stravin-dev/core/commit/a8f31c9000000000000000000000000000000000",
    );
    expect(screen.getByRole("button", { name: "Copy full commit SHA" })).toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: "Browse repository at this commit" }),
    ).not.toBeInTheDocument();
    unmount();

    // 2. BranchesPage: commit link + copy + browse link
    const { unmount: unmountBranches } = render(
      <BranchesPage
        org="stravin-dev"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );
    const branchShaLink = await screen.findByRole("link", { name: "a8f31c9" });
    expect(branchShaLink).toHaveAttribute(
      "href",
      "/stravin-dev/core/commit/a8f31c9000000000000000000000000000000000",
    );
    expect(screen.getByRole("button", { name: "Copy full commit SHA" })).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Browse repository at this commit" }),
    ).toHaveAttribute(
      "href",
      "/stravin-dev/core/tree/a8f31c9000000000000000000000000000000000",
    );
    unmountBranches();

    // 3. TagsPage: commit link + copy + browse link
    render(
      <TagsPage
        org="stravin-dev"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );
    const tagShaLink = await screen.findByRole("link", { name: "b9e42d0" });
    expect(tagShaLink).toHaveAttribute(
      "href",
      "/stravin-dev/core/commit/b9e42d0000000000000000000000000000000000",
    );
    expect(screen.getByRole("button", { name: "Copy full commit SHA" })).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Browse repository at this commit" }),
    ).toHaveAttribute(
      "href",
      "/stravin-dev/core/tree/b9e42d0000000000000000000000000000000000",
    );
  });

  it("unifies top-toolbar control heights to h-8 across Code, Branches, Tags, and Commits pages (#219)", async () => {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/overview")) {
        return jsonResponse(SAMPLE_OVERVIEW);
      }
      if (url.includes("/readme")) {
        return jsonResponse({ error: "not found" }, 404);
      }
      if (url.includes("/refs")) {
        return jsonResponse({
          default_branch: "main",
          refs: SAMPLE_OVERVIEW.refs,
        });
      }
      if (url.includes("/commits")) {
        return jsonResponse({
          ref: "main",
          commits: [SAMPLE_OVERVIEW.latest_commit!],
          total_commits: 1,
          has_more: false,
        } satisfies RepoCommitsResponse);
      }
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl });

    // 1. RepoOverviewPage: branch switcher, Go to file (+ compact <kbd>), Clone
    const { unmount } = render(
      <RepoOverviewPage org="stravin-dev" repo="core" client={client} />,
    );
    const refSwitcher = await screen.findByRole("button", {
      name: /Switch branch or tag/i,
    });
    const goToFileBtn = screen.getByRole("button", { name: /Go to file/i });
    const cloneBtn = screen.getByRole("button", { name: /Clone/i });
    expect(refSwitcher).toHaveClass("h-8", "box-border", "inline-flex", "items-center");
    expect(goToFileBtn).toHaveClass("h-8", "box-border", "inline-flex", "items-center");
    expect(cloneBtn).toHaveClass("h-8", "box-border", "inline-flex", "items-center", "border");
    const kbd = goToFileBtn.querySelector("kbd");
    expect(kbd).not.toBeNull();
    expect(kbd).toHaveClass("h-4", "leading-none");
    unmount();

    // 2. BranchesPage: back button + filter input
    const { unmount: unmountBranches } = render(
      <BranchesPage org="stravin-dev" repo="core" client={client} />,
    );
    expect(await screen.findByRole("textbox", { name: "Filter branches" }).catch(() =>
      screen.getByRole("searchbox", { name: "Filter branches" }),
    )).toHaveClass("h-8", "box-border");
    expect(screen.getByRole("button", { name: /stravin-dev\/core/i })).toHaveClass(
      "h-8",
      "box-border",
    );
    unmountBranches();

    // 3. TagsPage: back button + filter input
    const { unmount: unmountTags } = render(
      <TagsPage org="stravin-dev" repo="core" client={client} />,
    );
    expect(await screen.findByRole("searchbox", { name: "Filter tags" })).toHaveClass(
      "h-8",
      "box-border",
    );
    expect(screen.getByRole("button", { name: /stravin-dev\/core/i })).toHaveClass(
      "h-8",
      "box-border",
    );
    unmountTags();

    // 4. CommitLogPage: back button + path filter input + Filter button
    render(<CommitLogPage org="stravin-dev" repo="core" client={client} />);
    expect(await screen.findByRole("searchbox", { name: "Filter commits by path" })).toHaveClass(
      "h-8",
      "box-border",
    );
    expect(screen.getByRole("button", { name: /Code/i })).toHaveClass("h-8", "box-border");
    expect(screen.getByRole("button", { name: "Filter" })).toHaveClass("h-8", "box-border");
  });
});

const BASE_TEST_BLOB: RepoBlobResponse = {
  ref: "main",
  path: "cmd/main.go",
  name: "main.go",
  oid: "b10b000000000000000000000000000000000001",
  size_bytes: 128,
  content_type: "text/plain; charset=utf-8",
  is_binary: false,
  is_svg: false,
  truncated: false,
  content: "package main\nfunc main() {}\n",
};

describe("fileSymbols helpers (#229)", () => {
  it("detects Markdown extensions and blob panel modes", () => {
    expect(isMarkdownFile("README.md")).toBe(true);
    expect(isMarkdownFile("docs/guide.MDX")).toBe(true);
    expect(isMarkdownFile("CHANGELOG.markdown")).toBe(true);
    expect(isMarkdownFile("notes.mkd")).toBe(true);
    expect(isMarkdownFile("notes.mkdn")).toBe(true);
    expect(isMarkdownFile("src/main.py")).toBe(false);
    expect(isMarkdownFile("Makefile")).toBe(false);

    expect(
      getBlobPanelMode({
        ...BASE_TEST_BLOB,
        path: "README.md",
        name: "README.md",
      }),
    ).toBe("outline");
    expect(getBlobPanelMode(BASE_TEST_BLOB)).toBe("symbols");
    expect(getBlobPanelMode({ ...BASE_TEST_BLOB, is_binary: true })).toBeNull();
    expect(getBlobPanelMode({ ...BASE_TEST_BLOB, is_svg: true })).toBeNull();
  });

  it("extracts Markdown headings while ignoring fenced code blocks", () => {
    const md = [
      "# agy-acp",
      "",
      "Intro paragraph.",
      "",
      "## Architecture Highlights",
      "```bash",
      "# not a heading inside backticks",
      "## still not a heading",
      "```",
      "~~~python",
      "# also ignored in tilde fence",
      "~~~",
      "### Tooling (`asdf` + **uv**)",
      "## [CLI Structure](https://example.com)",
    ].join("\n");

    expect(extractMarkdownHeadings(md)).toEqual([
      { text: "agy-acp", level: 1, line: 1 },
      { text: "Architecture Highlights", level: 2, line: 5 },
      { text: "Tooling (asdf + uv)", level: 3, line: 13 },
      { text: "CLI Structure", level: 2, line: 14 },
    ]);

    const start = performance.now();
    const adversarial = [
      `# ${" ".repeat(50_000)}Trimmed ###   `,
      `## ${"![\\".repeat(20_000)}`,
      `### ${"![](".repeat(20_000)}`,
      "## ![logo](https://example.com/a.png) C#",
    ].join("\n");
    const headings = extractMarkdownHeadings(adversarial);
    expect(headings).toHaveLength(4);
    expect(headings[0]?.text).toBe("Trimmed");
    expect(headings[3]?.text).toBe("logo C#");
    expect(performance.now() - start).toBeLessThan(300);
  });

  it("extracts code symbols across Python, TypeScript, and Go", () => {
    const py = [
      "# comment def ignored():",
      "MAX_RETRIES = 3",
      "class Client:",
      "    def connect(self):",
      "        pass",
      "async def run_cli(args):",
      "    return 0",
    ].join("\n");
    expect(extractCodeSymbols(py, "src/cli.py")).toEqual([
      { name: "MAX_RETRIES", kind: "const", line: 2 },
      { name: "Client", kind: "class", line: 3 },
      { name: "connect", kind: "method", line: 4 },
      { name: "run_cli", kind: "function", line: 6 },
    ]);

    const ts = [
      "export interface Config { port: number; }",
      "export type Mode = 'fast' | 'safe';",
      "export function startServer(cfg: Config) {",
      "  if (cfg.port) return;",
      "}",
    ].join("\n");
    expect(extractCodeSymbols(ts, "src/server.ts")).toEqual([
      { name: "Config", kind: "interface", line: 1 },
      { name: "Mode", kind: "type", line: 2 },
      { name: "startServer", kind: "function", line: 3 },
    ]);

    const go = [
      "package main",
      "type Engine struct{}",
      "func (e *Engine) Start() error { return nil }",
      "func main() {}",
    ].join("\n");
    expect(extractCodeSymbols(go, "cmd/main.go")).toEqual([
      { name: "Engine", kind: "struct", line: 2 },
      { name: "Start", kind: "method", line: 3 },
      { name: "main", kind: "function", line: 4 },
    ]);
  });

  it("finds whole-word symbol references and trims snippets safely", () => {
    const src = [
      '"""Module execution entrypoint for python -m agy_acp."""',
      "other_agy_acp = 1",
      "from agy_acp.cli import main",
    ].join("\n");

    const refs = findSymbolReferences(src, "agy_acp");
    expect(refs).toHaveLength(2);
    expect(refs[0]).toMatchObject({ line: 1, matchStart: 45, matchEnd: 52 });
    expect(refs[1]).toMatchObject({ line: 3, matchStart: 5, matchEnd: 12 });

    expect(extractIdentifierAtOffset("from agy_acp.cli import main", 7)).toBe("agy_acp");
    expect(extractIdentifierAtOffset("12345", 2)).toBeNull();

    const snippet = trimReferenceSnippet("    from agy_acp.cli import main", 9, 16);
    expect(snippet).toEqual({ before: "from ", match: "agy_acp", after: ".cli import main" });
  });
});

describe("File viewer Outline/Symbols panel & blob rail removal (#229)", () => {
  function makeMockClient(blobsByPath: Record<string, RepoBlobResponse>) {
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/overview")) return jsonResponse(SAMPLE_OVERVIEW);
      if (url.includes("/readme")) return jsonResponse(SAMPLE_README);
      if (url.includes("/blob")) {
        const parsed = new URL(url, "http://localhost");
        const path = parsed.searchParams.get("path") ?? "";
        const matched = blobsByPath[path] ?? Object.values(blobsByPath)[0];
        return jsonResponse(matched);
      }
      if (url.includes("/tree")) {
        return jsonResponse({
          ref: "main",
          path: "",
          entries: SAMPLE_OVERVIEW.entries,
        } satisfies RepoTreeResponse);
      }
      return jsonResponse({});
    });
    return new StravinApiClient({ fetchImpl });
  }

  it("hides About/Contributors/Languages rail on blob view while keeping it on tree view", async () => {
    const pyBlob: RepoBlobResponse = {
      ...BASE_TEST_BLOB,
      path: "src/__main__.py",
      name: "__main__.py",
      content: '"""Entrypoint for agy_acp."""\nfrom agy_acp.cli import main\n',
    };
    const client = makeMockClient({ "src/__main__.py": pyBlob });

    // Tree view keeps right rail (without Releases #369)
    const { unmount } = render(
      <RepoOverviewPage org="stravin-dev" repo="core" initialMode="tree" client={client} />,
    );
    expect(await screen.findByRole("heading", { name: "About" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Releases" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Contributors" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Languages" })).toBeInTheDocument();
    expect(screen.getByTestId("repo-overview-layout").className).toContain(
      "lg:grid-cols-[minmax(0,1fr)_260px]",
    );
    unmount();

    // Blob view removes right rail and spans full width
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="src/__main__.py"
        client={client}
      />,
    );
    await screen.findByTestId("code-blob-viewer");
    expect(screen.queryByRole("heading", { name: "About" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Releases" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Contributors" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Languages" })).not.toBeInTheDocument();
    expect(screen.getByTestId("repo-overview-layout").className).not.toContain("260px");
  });

  it("renders Languages card as a single-column justify-between list without truncation (#410)", async () => {
    const markdownOverview = {
      ...SAMPLE_OVERVIEW,
      languages: [
        { name: "Markdown", bytes: 12000, percentage: 100.0 },
        { name: "TypeScript", bytes: 0, percentage: 0.0 },
      ],
    };
    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/overview")) return jsonResponse(markdownOverview);
      if (url.includes("/readme")) return jsonResponse(SAMPLE_README);
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl });

    render(
      <RepoOverviewPage org="stravin-dev" repo="core" initialMode="tree" client={client} />,
    );

    const heading = await screen.findByRole("heading", { name: "Languages" });
    const card = heading.closest("section");
    expect(card).not.toBeNull();

    const list = within(card!).getByRole("list");
    expect(list.className).toContain("space-y-1.5");
    expect(list.className).not.toContain("grid-cols-2");

    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]!.className).toContain("justify-between");
    expect(within(items[0]!).getByText("Markdown")).toBeInTheDocument();
    expect(within(items[0]!).getByText("100.0%")).toBeInTheDocument();
    expect(items[0]!.querySelector(".truncate")).toBeNull();
  });

  it("renders Outline toggle and indented Outline panel for Markdown files and navigates on heading click", async () => {
    const mdBlob: RepoBlobResponse = {
      ...BASE_TEST_BLOB,
      path: "README.md",
      name: "README.md",
      content: [
        "# agy-acp",
        "## Architecture Highlights",
        "```sh",
        "# ignored comment heading",
        "```",
        "### CLI Structure",
      ].join("\n"),
    };
    const client = makeMockClient({ "README.md": mdBlob });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="README.md"
        client={client}
      />,
    );

    const toggle = await screen.findByRole("button", { name: "Toggle outline" });
    expect(toggle).toHaveClass("h-8", "w-8");
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByRole("button", { name: "Toggle symbols" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("file-outline-panel")).not.toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "true");

    const panel = screen.getByTestId("file-outline-panel");
    expect(within(panel).getByRole("heading", { name: "Outline" })).toBeInTheDocument();
    const h1Btn = within(panel).getByRole("button", { name: "agy-acp" });
    const h2Btn = within(panel).getByRole("button", { name: "Architecture Highlights" });
    const h3Btn = within(panel).getByRole("button", { name: "CLI Structure" });
    expect(h1Btn).toHaveAttribute("data-heading-depth", "0");
    expect(h2Btn).toHaveAttribute("data-heading-depth", "1");
    expect(h3Btn).toHaveAttribute("data-heading-depth", "2");
    expect(within(panel).queryByText("ignored comment heading")).not.toBeInTheDocument();

    fireEvent.click(h3Btn);
    expect(screen.getByTestId("code-blob-viewer")).toHaveAttribute("data-active-line", "6");

    fireEvent.click(within(panel).getByRole("button", { name: "Close outline" }));
    expect(screen.queryByTestId("file-outline-panel")).not.toBeInTheDocument();
    expect(toggle).toHaveAttribute("aria-pressed", "false");
  });

  it("omits Outline/Symbols toggle for binary and SVG files", async () => {
    const svgBlob: RepoBlobResponse = {
      ...BASE_TEST_BLOB,
      path: "assets/logo.svg",
      name: "logo.svg",
      is_svg: true,
      content: undefined,
    };
    const client = makeMockClient({ "assets/logo.svg": svgBlob });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="assets/logo.svg"
        client={client}
      />,
    );

    await screen.findByTestId("binary-metadata-renderer");
    expect(screen.queryByRole("button", { name: "Toggle outline" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Toggle symbols" })).not.toBeInTheDocument();
  });

  it("supports Symbols toggle, Symbol Detail view, interactive symbol click highlighting all instances, and persistent highlights after closing panel", async () => {
    const pyBlob: RepoBlobResponse = {
      ...BASE_TEST_BLOB,
      path: "src/__main__.py",
      name: "__main__.py",
      content: [
        '"""Module execution entrypoint for python -m agy_acp."""',
        "",
        "import sys",
        "",
        "from agy_acp.cli import main",
        "",
        "def bootstrap():",
        "    return main(sys.argv[1:])",
      ].join("\n"),
    };
    const onNavigate = vi.fn();
    const client = makeMockClient({ "src/__main__.py": pyBlob });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="src/__main__.py"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    const toggle = await screen.findByRole("button", { name: "Toggle symbols" });
    expect(toggle).toHaveClass("h-8", "w-8");
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByTestId("file-symbols-panel")).not.toBeInTheDocument();

    // 1. Clicking an identifier in the code viewer highlights ALL occurrences and auto-opens Symbols panel in detail view
    const viewer = screen.getByTestId("code-blob-viewer");
    const line5 = viewer.querySelector('[data-line="5"]') as HTMLElement;
    expect(line5).not.toBeNull();
    const docWithCaret = document as Document & {
      caretRangeFromPoint?: (x: number, y: number) => Range | null;
    };
    const originalCaretRange = docWithCaret.caretRangeFromPoint;
    try {
      docWithCaret.caretRangeFromPoint = () =>
        ({
          startContainer: line5.firstChild as Node,
          startOffset: (line5.textContent ?? "").indexOf("agy_acp") + 2,
        }) as Range;
      fireEvent.click(line5);

      const panel = screen.getByTestId("file-symbols-panel");
      expect(panel).toHaveAttribute("data-symbols-view", "detail");
      expect(toggle).toHaveAttribute("aria-pressed", "true");
      expect(within(panel).getByTestId("selected-symbol-name")).toHaveTextContent("agy_acp");
      expect(within(panel).getByText("2 References")).toBeInTheDocument();
      expect(within(panel).getByText("Search")).toBeInTheDocument();

      // Verify ALL whole-word occurrences are highlighted with <mark> in the file viewer
      const highlightedMarks = viewer.querySelectorAll("mark[data-stravin-symbol-match]");
      expect(highlightedMarks).toHaveLength(2);
      expect(highlightedMarks[0]).toHaveTextContent("agy_acp");
      expect(highlightedMarks[1]).toHaveTextContent("agy_acp");

      // Prev/Next reference navigation updates active line
      expect(viewer).toHaveAttribute("data-active-line", "5");
      fireEvent.click(within(panel).getByRole("button", { name: "Previous reference" }));
      expect(viewer).toHaveAttribute("data-active-line", "1");
      fireEvent.click(within(panel).getByRole("button", { name: "Next reference" }));
      expect(viewer).toHaveAttribute("data-active-line", "5");

      // Collapsible "In this file" section
      const inFileBtn = within(panel).getByRole("button", { name: "In this file" });
      expect(inFileBtn).toHaveAttribute("aria-expanded", "true");
      fireEvent.click(inFileBtn);
      expect(inFileBtn).toHaveAttribute("aria-expanded", "false");
      fireEvent.click(inFileBtn);
      expect(inFileBtn).toHaveAttribute("aria-expanded", "true");

      // Search for this symbol link
      const searchLink = within(panel).getByRole("link", { name: "Search for this symbol" });
      expect(searchLink).toHaveAttribute(
        "href",
        "/search?q=agy_acp%20repo%3Astravin-dev%2Fcore",
      );
      fireEvent.click(searchLink);
      expect(onNavigate).toHaveBeenCalledWith("/search?q=agy_acp%20repo%3Astravin-dev%2Fcore");

      // 2. Closing the Symbols panel preserves the highlighted instances in the file view
      fireEvent.click(within(panel).getByRole("button", { name: "Close symbols" }));
      expect(screen.queryByTestId("file-symbols-panel")).not.toBeInTheDocument();
      expect(toggle).toHaveAttribute("aria-pressed", "false");
      const persistedMarks = viewer.querySelectorAll("mark[data-stravin-symbol-match]");
      expect(persistedMarks).toHaveLength(2);
      expect(persistedMarks[0]).toHaveTextContent("agy_acp");

      // 3. Clicking a different symbol updates highlights and reopens Symbols panel
      const line8 = viewer.querySelector('[data-line="8"]') as HTMLElement;
      docWithCaret.caretRangeFromPoint = () =>
        ({
          startContainer: line8.firstChild as Node,
          startOffset: (line8.textContent ?? "").indexOf("main") + 1,
        }) as Range;
      fireEvent.click(line8);

      const reopenedPanel = screen.getByTestId("file-symbols-panel");
      expect(within(reopenedPanel).getByTestId("selected-symbol-name")).toHaveTextContent("main");
      const newMarks = viewer.querySelectorAll("mark[data-stravin-symbol-match]");
      expect(newMarks).toHaveLength(2);
      expect(newMarks[0]).toHaveTextContent("main");
      expect(newMarks[1]).toHaveTextContent("main");

      // 4. "<- All symbols" navigates back to extracted symbols list
      fireEvent.click(within(reopenedPanel).getByRole("button", { name: /All symbols/i }));
      expect(reopenedPanel).toHaveAttribute("data-symbols-view", "list");
      expect(within(reopenedPanel).getByRole("heading", { name: "Symbols" })).toBeInTheDocument();
      expect(within(reopenedPanel).getByRole("button", { name: /bootstrap/i })).toBeInTheDocument();
    } finally {
      docWithCaret.caretRangeFromPoint = originalCaretRange;
    }
  });
});

describe("Single-child directory compaction (#232)", () => {
  const COMPACTED_ROOT_ENTRIES: TreeEntryWithCommit[] = [
    {
      name: ".github/workflows",
      path: ".github/workflows",
      mode: "040000",
      type: "tree",
      oid: "tree_workflows",
      size_bytes: 0,
      last_commit: {
        oid: "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111",
        short_oid: "aaaa111",
        subject: "fix(ci): unblock semantic-release",
        author_name: "benwart",
        author_time: "2026-11-30T10:00:00Z",
      },
    },
    {
      name: "docs",
      path: "docs",
      mode: "040000",
      type: "tree",
      oid: "tree_docs",
      size_bytes: 0,
      last_commit: {
        oid: "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222",
        short_oid: "bbbb222",
        subject: "docs(acp): update architecture",
        author_name: "benwart",
        author_time: "2026-11-29T10:00:00Z",
      },
    },
    {
      name: "src/agy_acp",
      path: "src/agy_acp",
      mode: "040000",
      type: "tree",
      oid: "tree_agy_acp",
      size_bytes: 0,
      last_commit: {
        oid: "cccc3333cccc3333cccc3333cccc3333cccc3333",
        short_oid: "cccc333",
        subject: "chore(release): 1.12.3",
        author_name: "benwart",
        author_time: "2026-11-28T10:00:00Z",
      },
    },
    {
      name: "README.md",
      path: "README.md",
      mode: "100644",
      type: "blob",
      oid: "blob_readme",
      size_bytes: 42,
    },
  ];

  const WORKFLOW_ENTRIES: TreeEntryWithCommit[] = [
    {
      name: "docs.yml",
      path: ".github/workflows/docs.yml",
      mode: "100644",
      type: "blob",
      oid: "blob_docs_yml",
      size_bytes: 128,
    },
    {
      name: "release.yml",
      path: ".github/workflows/release.yml",
      mode: "100644",
      type: "blob",
      oid: "blob_release_yml",
      size_bytes: 256,
    },
  ];

  const DOCS_ENTRIES: TreeEntryWithCommit[] = [
    {
      name: "index.md",
      path: "docs/index.md",
      mode: "100644",
      type: "blob",
      oid: "blob_docs_index",
      size_bytes: 64,
    },
  ];

  it("displays compacted folder names in RepoOverviewPage Code view and navigates to compacted and intermediate paths", async () => {
    clearFileTreeSessionCache();
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/overview")) {
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          entries: COMPACTED_ROOT_ENTRIES,
          readme: { present: false },
        });
      }
      if (url.includes("/tree?") && url.includes("path=.github%2Fworkflows")) {
        return jsonResponse({
          ref: "main",
          path: ".github/workflows",
          entries: WORKFLOW_ENTRIES,
        });
      }
      if (url.includes("/tree?") && url.includes("path=.github")) {
        return jsonResponse({
          ref: "main",
          path: ".github",
          entries: [
            {
              name: "workflows",
              path: ".github/workflows",
              mode: "040000",
              type: "tree",
              oid: "tree_workflows",
              size_bytes: 0,
            },
          ],
        });
      }
      if (url.includes("/tree?")) {
        return jsonResponse({
          ref: "main",
          path: "",
          entries: COMPACTED_ROOT_ENTRIES,
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<RepoOverviewPage org="stravin-dev" repo="compact-view" client={client} />);

    // Compacted folder names and uncompacted single-file folder render in table
    const ghBtn = await screen.findByRole("button", { name: ".github/workflows" });
    expect(screen.getByRole("button", { name: "src/agy_acp" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "docs" })).toBeInTheDocument();
    expect(ghBtn.previousElementSibling).toHaveAttribute("data-testid", "repo-entry-icon-folder");

    // Clicking compacted folder navigates to .github/workflows and opens FileTreePanel expanded to its children
    fireEvent.click(ghBtn);
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/stravin-dev/compact-view/tree?ref=main&path=.github%2Fworkflows"),
        expect.anything(),
      );
    });

    const panel = await screen.findByTestId("file-tree-panel");
    const shadowRoot = (panel.querySelector("file-tree-container") as HTMLElement).shadowRoot!;
    await waitFor(() => {
      const itemPaths = Array.from(shadowRoot.querySelectorAll("[data-item-path]")).map((el) =>
        el.getAttribute("data-item-path"),
      );
      expect(itemPaths).toContain(".github/workflows/");
      expect(itemPaths).toContain(".github/workflows/docs.yml");
      expect(itemPaths).toContain(".github/workflows/release.yml");
      expect(itemPaths).not.toContain(".github/");
    });

    // Clicking intermediate breadcrumb segment `.github` still fetches `/tree?path=.github`
    fireEvent.click(screen.getByRole("button", { name: ".github" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/stravin-dev/compact-view/tree?ref=main&path=.github"),
        expect.anything(),
      );
    });
  });

  it("flattens single-child directories in FileTreePanel and lazy-loads compacted folders cleanly", async () => {
    clearFileTreeSessionCache();
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/tree?") && url.includes("path=.github%2Fworkflows")) {
        return jsonResponse({
          ref: "main",
          path: ".github/workflows",
          entries: WORKFLOW_ENTRIES,
        });
      }
      if (url.includes("/tree?") && url.includes("path=.github")) {
        return jsonResponse({
          ref: "main",
          path: ".github",
          entries: [
            {
              name: "workflows",
              path: ".github/workflows",
              mode: "040000",
              type: "tree",
              oid: "tree_workflows",
              size_bytes: 0,
            },
          ],
        });
      }
      if (url.includes("/tree?") && url.includes("path=docs")) {
        return jsonResponse({
          ref: "main",
          path: "docs",
          entries: DOCS_ENTRIES,
        });
      }
      return jsonResponse({ ref: "main", path: "", entries: [] });
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onSelectFile = vi.fn();

    render(
      <FileTreePanel
        org="stravin-dev"
        repo="compact-tree"
        activeRef="main"
        currentPath="README.md"
        rootEntries={COMPACTED_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={onSelectFile}
        client={client}
      />,
    );

    const panel = screen.getByTestId("file-tree-panel");
    const treeHost = panel.querySelector("file-tree-container") as HTMLElement | null;
    expect(treeHost).not.toBeNull();
    const shadowRoot = treeHost!.shadowRoot!;
    expect(shadowRoot).not.toBeNull();

    // Flattened single-child folders render as single rows (no standalone `.github` or `src` row)
    await waitFor(() => {
      const itemPaths = Array.from(shadowRoot.querySelectorAll("[data-item-path]")).map((el) =>
        el.getAttribute("data-item-path"),
      );
      expect(itemPaths).toContain(".github/workflows/");
      expect(itemPaths).toContain("src/agy_acp/");
      expect(itemPaths).toContain("docs/");
      expect(itemPaths).not.toContain(".github/");
      expect(itemPaths).not.toContain("src/");
    });

    // Clicking `.github/workflows/` expands and lazy-loads its children
    const workflowsRow = shadowRoot.querySelector(
      '[data-item-path=".github/workflows/"]',
    ) as HTMLElement | null;
    expect(workflowsRow).not.toBeNull();
    expect(workflowsRow!.textContent).toContain(".github");
    expect(workflowsRow!.textContent).toContain("workflows");

    fireEvent.click(workflowsRow!);

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/v1/repos/stravin-dev/compact-tree/tree?ref=main&path=.github%2Fworkflows"),
        expect.anything(),
      );
      const itemPaths = Array.from(shadowRoot.querySelectorAll("[data-item-path]")).map((el) =>
        el.getAttribute("data-item-path"),
      );
      expect(itemPaths).toContain(".github/workflows/docs.yml");
      expect(itemPaths).toContain(".github/workflows/release.yml");
    });

    // Clicking a directory does NOT fire onSelectFile
    expect(onSelectFile).not.toHaveBeenCalled();

    // Expanding single-file dir `docs/` shows `docs/index.md` under `docs` (not compacted)
    const docsRow = shadowRoot.querySelector('[data-item-path="docs/"]') as HTMLElement | null;
    expect(docsRow).not.toBeNull();
    fireEvent.click(docsRow!);

    await waitFor(() => {
      const itemPaths = Array.from(shadowRoot.querySelectorAll("[data-item-path]")).map((el) =>
        el.getAttribute("data-item-path"),
      );
      expect(itemPaths).toContain("docs/");
      expect(itemPaths).toContain("docs/index.md");
    });
  });

  it("expands and selects currentPath inside a compacted folder in FileTreePanel without error", async () => {
    clearFileTreeSessionCache();
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/tree?") && url.includes("path=.github%2Fworkflows")) {
        return jsonResponse({
          ref: "main",
          path: ".github/workflows",
          entries: WORKFLOW_ENTRIES,
        });
      }
      if (url.includes("/tree?") && url.includes("path=.github")) {
        return jsonResponse({
          ref: "main",
          path: ".github",
          entries: [
            {
              name: "workflows",
              path: ".github/workflows",
              mode: "040000",
              type: "tree",
              oid: "tree_workflows",
              size_bytes: 0,
            },
          ],
        });
      }
      return jsonResponse({ ref: "main", path: "", entries: [] });
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <FileTreePanel
        org="stravin-dev"
        repo="compact-select"
        activeRef="main"
        currentPath=".github/workflows/docs.yml"
        rootEntries={COMPACTED_ROOT_ENTRIES}
        resolvedTheme="dark"
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    const panel = screen.getByTestId("file-tree-panel");
    const shadowRoot = (panel.querySelector("file-tree-container") as HTMLElement).shadowRoot!;

    await waitFor(() => {
      const itemPaths = Array.from(shadowRoot.querySelectorAll("[data-item-path]")).map((el) =>
        el.getAttribute("data-item-path"),
      );
      expect(itemPaths).toContain(".github/workflows/");
      expect(itemPaths).toContain(".github/workflows/docs.yml");
      expect(itemPaths).toContain(".github/workflows/release.yml");
      expect(itemPaths).not.toContain(".github/");
    });
  });
});

describe("File/folder More (•••) menu, Jump to line, and View options (#239)", () => {
  function createMockClient(blobOverride?: Partial<RepoBlobResponse>) {
    const defaultBlob: RepoBlobResponse = {
      ref: "main",
      path: "cmd/edge/main.go",
      name: "main.go",
      oid: "blob_main_go_239",
      size_bytes: 210,
      is_binary: false,
      is_svg: false,
      truncated: false,
      content_type: "text/plain; charset=utf-8",
      content: [
        "package main",
        "",
        "func StartServer() {",
        "  port := 8080",
        "  _ = port",
        "}",
        "",
        "func main() {",
        "  StartServer()",
        "}",
      ].join("\n"),
      ...blobOverride,
    };

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/overview")) return jsonResponse(SAMPLE_OVERVIEW);
      if (url.includes("/readme")) {
        return jsonResponse({
          ref: "main",
          path: "README.md",
          sanitized_html: "<p>README</p>",
          raw_markdown: "README",
        });
      }
      if (url.includes("/blob?")) return jsonResponse(defaultBlob);
      if (url.includes("/tree?")) {
        return jsonResponse({
          ref: "main",
          path: "cmd/edge",
          entries: [
            {
              name: "main.go",
              path: "cmd/edge/main.go",
              mode: "100644",
              type: "blob",
              oid: "blob_main_go_239",
              size_bytes: 210,
            },
          ],
        });
      }
      return jsonResponse({ refs: SAMPLE_OVERVIEW.refs });
    });

    return new StravinApiClient({ fetchImpl: fetchMock });
  }

  it("keeps Clone button on repo root and replaces it with More (•••) button on folder and file views", async () => {
    const client = createMockClient();

    // 1. Root overview keeps Clone and has no More options button
    const { unmount } = render(
      <RepoOverviewPage org="stravin-dev" repo="core" client={client} />,
    );
    await waitFor(() => {
      expect(screen.getByRole("button", { name: /clone/i })).toBeInTheDocument();
    });
    expect(screen.queryByRole("button", { name: "More options" })).not.toBeInTheDocument();
    unmount();

    // 2. Folder split view replaces Clone with More options button
    const folderRender = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="tree"
        initialPath="cmd/edge"
        client={client}
      />,
    );
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "More options" })).toBeInTheDocument();
    });
    expect(screen.queryByRole("button", { name: /clone/i })).not.toBeInTheDocument();
    folderRender.unmount();

    // 3. File split view replaces Clone with More options button
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="cmd/edge/main.go"
        client={client}
      />,
    );
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "More options" })).toBeInTheDocument();
    });
    expect(screen.queryByRole("button", { name: /clone/i })).not.toBeInTheDocument();
  });

  it("renders folder More menu with Download directory, Copy path, Copy permalink and excludes destructive/center items", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const client = createMockClient();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="tree"
        initialPath="cmd/edge"
        client={client}
      />,
    );

    const moreBtn = await screen.findByRole("button", { name: "More options" });
    fireEvent.click(moreBtn);

    const menu = screen.getByRole("menu", { name: "Directory options" });
    const downloadLink = within(menu).getByRole("menuitem", { name: "Download directory" });
    expect(downloadLink).toHaveAttribute(
      "href",
      "/api/v1/repos/stravin-dev/core/archive?ref=main&path=cmd%2Fedge",
    );
    expect(downloadLink).toHaveAttribute("download", "edge.zip");

    expect(within(menu).queryByText("Delete directory")).not.toBeInTheDocument();
    expect(within(menu).queryByText("Center content")).not.toBeInTheDocument();
    expect(within(menu).queryByText("View options")).not.toBeInTheDocument();

    // Copy path
    fireEvent.click(within(menu).getByRole("menuitem", { name: /Copy path/i }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith("cmd/edge");
    });

    // Reopen and Copy permalink
    fireEvent.click(moreBtn);
    const reopenedMenu = screen.getByRole("menu", { name: "Directory options" });
    fireEvent.click(within(reopenedMenu).getByRole("menuitem", { name: /Copy permalink/i }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(
        `${window.location.origin}/stravin-dev/core/tree/${SAMPLE_OVERVIEW.head_oid}/cmd/edge`,
      );
    });
  });

  it("renders file More menu items, hides Delete file & Center content, and supports Jump to line via menu and L key", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const client = createMockClient();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="cmd/edge/main.go"
        client={client}
      />,
    );

    const moreBtn = await screen.findByRole("button", { name: "More options" });
    await screen.findByTestId("code-blob-viewer");
    fireEvent.click(moreBtn);

    const menu = screen.getByRole("menu", { name: "File options" });
    expect(within(menu).getByText("Raw file content")).toBeInTheDocument();
    const downloadItem = within(menu).getByRole("menuitem", { name: /Download/i });
    expect(downloadItem).toHaveAttribute(
      "href",
      "/api/v1/repos/stravin-dev/core/blob?ref=main&path=cmd%2Fedge%2Fmain.go&raw=true",
    );
    expect(downloadItem).toHaveAttribute("download", "main.go");

    expect(within(menu).getByRole("menuitem", { name: /Jump to line/i })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: /Copy path/i })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: /Copy permalink/i })).toBeInTheDocument();
    expect(within(menu).getByText("View options")).toBeInTheDocument();
    expect(
      within(menu).getByRole("menuitemcheckbox", { name: "Show code folding buttons" }),
    ).toHaveAttribute("aria-checked", "true");
    expect(
      within(menu).getByRole("menuitemcheckbox", { name: "Wrap lines" }),
    ).toHaveAttribute("aria-checked", "false");
    expect(
      within(menu).getByRole("menuitemcheckbox", { name: "Open symbols on click" }),
    ).toHaveAttribute("aria-checked", "true");

    expect(within(menu).queryByText("Delete file")).not.toBeInTheDocument();
    expect(within(menu).queryByText("Center content")).not.toBeInTheDocument();

    // Jump to line via menu click
    fireEvent.click(within(menu).getByRole("menuitem", { name: /Jump to line/i }));
    const dialog = screen.getByRole("dialog", { name: "Jump to line" });
    const lineInput = within(dialog).getByLabelText("Line number");
    fireEvent.change(lineInput, { target: { value: "9" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Go" }));

    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Jump to line" })).not.toBeInTheDocument();
      expect(screen.getByTestId("pierre-diffs-file")).toHaveAttribute("data-selected-line", "9");
    });

    // Jump to line via 'L' keyboard shortcut
    fireEvent.keyDown(window, { key: "l" });
    const dialogByKey = screen.getByRole("dialog", { name: "Jump to line" });
    const keyInput = within(dialogByKey).getByLabelText("Line number");
    fireEvent.change(keyInput, { target: { value: "3" } });
    fireEvent.submit(keyInput.closest("form")!);

    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Jump to line" })).not.toBeInTheDocument();
      expect(screen.getByTestId("pierre-diffs-file")).toHaveAttribute("data-selected-line", "3");
    });

    // Copy permalink via keyboard shortcut Mod+Shift+<
    fireEvent.keyDown(window, { key: "<", metaKey: true, shiftKey: true });
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(
        `${window.location.origin}/stravin-dev/core/blob/${SAMPLE_OVERVIEW.head_oid}/cmd/edge/main.go`,
      );
    });
  });

  it("persists View options in localStorage and toggles Wrap lines, Open symbols on click, and code folding buttons", async () => {
    const client = createMockClient();
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialMode="blob"
        initialPath="cmd/edge/main.go"
        client={client}
      />,
    );

    const viewer = await screen.findByTestId("code-blob-viewer");
    const diffsFile = screen.getByTestId("pierre-diffs-file");

    // Defaults: scroll overflow, code folding enabled (fold buttons rendered for lines 3 and 8)
    expect(diffsFile).toHaveAttribute("data-overflow", "scroll");
    expect(viewer).toHaveAttribute("data-code-folding", "true");
    await waitFor(() => {
      const foldBtns = viewer.querySelectorAll("button[data-stravin-fold-button]");
      expect(foldBtns.length).toBeGreaterThanOrEqual(2);
    });

    // Clicking fold button on line 3 collapses lines 4-6
    const foldBtnLine3 = viewer.querySelector(
      'button[data-stravin-fold-button][data-fold-line="3"]',
    ) as HTMLButtonElement;
    expect(foldBtnLine3).toBeTruthy();
    fireEvent.click(foldBtnLine3);
    await waitFor(() => {
      const line4 = viewer.querySelector('[data-line="4"]') as HTMLElement;
      expect(line4.getAttribute("data-stravin-folded-hidden")).toBe("true");
      expect(viewer.querySelector("button[data-stravin-fold-indicator]")).toBeTruthy();
    });

    // Open More menu and toggle all 3 view options
    fireEvent.click(screen.getByRole("button", { name: "More options" }));
    const menu = screen.getByRole("menu", { name: "File options" });

    // 1. Toggle Wrap lines -> ON
    const wrapToggle = within(menu).getByRole("menuitemcheckbox", { name: "Wrap lines" });
    fireEvent.click(wrapToggle);
    expect(wrapToggle).toHaveAttribute("aria-checked", "true");
    expect(screen.getByTestId("pierre-diffs-file")).toHaveAttribute("data-overflow", "wrap");

    // 2. Toggle Show code folding buttons -> OFF (unfolds hidden lines and removes fold buttons)
    const foldToggle = within(menu).getByRole("menuitemcheckbox", {
      name: "Show code folding buttons",
    });
    fireEvent.click(foldToggle);
    expect(foldToggle).toHaveAttribute("aria-checked", "false");
    await waitFor(() => {
      expect(viewer.querySelectorAll("button[data-stravin-fold-button]").length).toBe(0);
      const line4 = viewer.querySelector('[data-line="4"]') as HTMLElement;
      expect(line4.getAttribute("data-stravin-folded-hidden")).toBeNull();
    });

    // 3. Toggle Open symbols on click -> OFF
    const symbolsToggle = within(menu).getByRole("menuitemcheckbox", {
      name: "Open symbols on click",
    });
    fireEvent.click(symbolsToggle);
    expect(symbolsToggle).toHaveAttribute("aria-checked", "false");

    // Verify localStorage persistence
    const stored = JSON.parse(window.localStorage.getItem(CODE_VIEW_OPTIONS_STORAGE_KEY) || "{}");
    expect(stored).toEqual({
      showCodeFolding: false,
      wrapLines: true,
      openSymbolsOnClick: false,
    });

    // Clicking a symbol in CodeBlobViewer highlights it WITHOUT opening Symbols side panel
    const line9 = viewer.querySelector('[data-line="9"]') as HTMLElement;
    const span = document.createElement("span");
    span.textContent = "StartServer";
    line9.appendChild(span);
    fireEvent.click(span);

    await waitFor(() => {
      expect(viewer).toHaveAttribute("data-highlighted-symbol", "StartServer");
    });
    expect(screen.queryByRole("complementary", { name: "Symbols" })).not.toBeInTheDocument();
  });

  it("computes foldable ranges for both brace and indentation blocks", () => {
    const goRanges = computeFoldableRanges("func main() {\n  x := 1\n  _ = x\n}");
    expect(goRanges).toEqual([{ startLine: 1, endLine: 4 }]);

    const pyRanges = computeFoldableRanges("def greet():\n  msg = 'hi'\n  print(msg)\n\nprint('done')");
    expect(pyRanges).toEqual([{ startLine: 1, endLine: 3 }]);
  });
});

describe("Per-repo persisted branch/ref behavior (#240)", () => {
  it("loads persisted ref when RepoOverviewPage mounts without initialRef", async () => {
    setPersistedRepoRef("stravin-dev", "core", "feat/lsm-pack", "main");
    const overviewCalls: string[] = [];
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/overview")) {
        overviewCalls.push(url);
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          ref: "feat/lsm-pack",
          readme: { present: false, path: "" },
        });
      }
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} />);

    await waitFor(() => {
      expect(overviewCalls.some((u) => u.includes("ref=feat%2Flsm-pack"))).toBe(true);
    });
    expect(screen.getByRole("button", { name: /feat\/lsm-pack/i })).toBeInTheDocument();
  });

  it("falls back to default branch and clears persisted ref when persisted branch returns 404", async () => {
    setPersistedRepoRef("stravin-dev", "core", "deleted/stale-branch", "main");
    const overviewCalls: string[] = [];
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/overview")) {
        overviewCalls.push(url);
        if (url.includes("ref=deleted%2Fstale-branch")) {
          return new Response(JSON.stringify({ error: "ref not found" }), {
            status: 404,
            headers: { "Content-Type": "application/json" },
          });
        }
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          ref: "main",
          default_branch: "main",
          readme: { present: false, path: "" },
        });
      }
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<RepoOverviewPage org="stravin-dev" repo="core" client={client} />);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /main/i })).toBeInTheDocument();
    });
    expect(overviewCalls.length).toBeGreaterThanOrEqual(2);
    expect(getPersistedRepoRef("stravin-dev", "core")).toBeUndefined();
  });

  it("uses persisted ref in CommitLogPage when initialRef is omitted and preserves it on back-to-code", async () => {
    setPersistedRepoRef("stravin-dev", "core", "feat/lsm-pack", "main");
    const commitCalls: string[] = [];
    const onNavigate = vi.fn();
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/commits")) {
        commitCalls.push(url);
        return jsonResponse({
          ref: "feat/lsm-pack",
          total_commits: 1,
          has_more: false,
          commits: [
            {
              oid: "2222222000000000000000000000000000000000",
              short_oid: "2222222",
              tree_oid: "t2",
              parent_oids: [],
              subject: "feat: lsm pack",
              author_name: "Ada",
              author_email: "ada@stravin.dev",
              author_time: "2026-11-27T12:00:00Z",
              committer_name: "Ada",
              committer_email: "ada@stravin.dev",
              committer_time: "2026-11-27T12:00:00Z",
              verified: false,
              verification_status: "UNVERIFIED",
              verification_reason: "unsigned",
            },
          ],
        } satisfies RepoCommitsResponse);
      }
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<CommitLogPage org="stravin-dev" repo="core" onNavigate={onNavigate} client={client} />);

    await waitFor(() => {
      expect(commitCalls.some((u) => u.includes("ref=feat%2Flsm-pack"))).toBe(true);
    });

    fireEvent.click(screen.getByRole("button", { name: "← Code" }));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/tree/feat/lsm-pack");
  });

  it("updates and clears persisted ref when selecting default or non-default branch in BranchesPage", async () => {
    setPersistedRepoRef("stravin-dev", "core", "feat/lsm-pack", "main");
    const onNavigate = vi.fn();
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/refs")) {
        return jsonResponse({
          default_branch: "main",
          refs: [
            {
              name: "refs/heads/main",
              short_name: "main",
              target_oid: "1111111",
              kind: "branch",
              is_default: true,
            },
            {
              name: "refs/heads/feat/lsm-pack",
              short_name: "feat/lsm-pack",
              target_oid: "2222222",
              kind: "branch",
            },
          ],
        });
      }
      return jsonResponse({});
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(<BranchesPage org="stravin-dev" repo="core" onNavigate={onNavigate} client={client} />);

    const mainBtn = await screen.findByRole("button", { name: "main" });
    fireEvent.click(mainBtn);
    expect(getPersistedRepoRef("stravin-dev", "core")).toBeUndefined();
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");
  });
});

describe("FileTreePanel Files header font and height alignment (#353)", () => {
  it("renders non-monospace Files header matching the file viewer header height in sidebar, drawer, and collapsed states", () => {
    const fetchMock = vi.fn<typeof fetch>(async () =>
      jsonResponse({ ref: "main", path: "", entries: SAMPLE_OVERVIEW.entries }),
    );
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    const { rerender } = render(
      <FileTreePanel
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="dark"
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    const sidebarPanel = screen.getByTestId("file-tree-panel");
    const sidebarHeader = sidebarPanel.querySelector("header");
    expect(sidebarHeader).not.toBeNull();
    expect(sidebarHeader!.className).toContain("min-h-8");
    expect(sidebarHeader!.className).not.toContain("min-h-[53px]");
    const sidebarLabel = within(sidebarHeader!).getByText("Files");
    expect(sidebarLabel.className).not.toContain("font-mono");
    expect(sidebarLabel.className).toContain("font-display");

    rerender(
      <FileTreePanel
        variant="drawer"
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="dark"
        onSelectFile={vi.fn()}
        onCloseDrawer={vi.fn()}
        client={client}
      />,
    );

    const drawerPanel = screen.getByTestId("mobile-file-tree-panel");
    const drawerHeader = drawerPanel.querySelector("header");
    expect(drawerHeader).not.toBeNull();
    expect(drawerHeader!.className).toContain("min-h-[53px]");
    const drawerLabel = within(drawerHeader!).getByText("Files");
    expect(drawerLabel.className).not.toContain("font-mono");
    expect(drawerLabel.className).toContain("font-display");

    rerender(
      <FileTreePanel
        org="stravin-dev"
        repo="core"
        activeRef="main"
        currentPath="README.md"
        rootEntries={SAMPLE_OVERVIEW.entries}
        resolvedTheme="dark"
        collapsible
        collapsed
        onSelectFile={vi.fn()}
        client={client}
      />,
    );

    const expandBtn = screen.getByRole("button", { name: "Expand file tree" });
    expect(expandBtn.className).not.toContain("font-mono");
  });
});

describe("Repo file viewer top path bar and single-line latest commit bar (#357)", () => {
  const FILE_COMMIT_OID = "f023e9f1234567890abcdef1234567890abcdef1";
  const SAMPLE_FILE_COMMIT = {
    oid: FILE_COMMIT_OID,
    short_oid: "f023e9f",
    author_name: "benwart",
    author_email: "ben@stravin.dev",
    author_time: "2026-11-27T10:00:00Z",
    committer_name: "benwart",
    committer_email: "ben@stravin.dev",
    committer_time: "2026-11-27T10:00:00Z",
    subject: "chore: add pre-commit config",
    verified: true,
    verification_status: "VERIFIED" as const,
  };

  function createFileViewerFetchMock(options?: {
    commitsHandler?: (url: string) => Promise<Response>;
  }) {
    return vi.fn<typeof fetch>(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/overview")) return jsonResponse(SAMPLE_OVERVIEW);
      if (url.includes("/blob")) return jsonResponse(SAMPLE_TEXT_BLOB);
      if (url.includes("/tree")) return jsonResponse(SAMPLE_SUBTREE);
      if (url.includes("/commits")) {
        if (options?.commitsHandler) return options.commitsHandler(url);
        return jsonResponse({
          ref: "main",
          path: "cmd/main.go",
          total_commits: 1,
          commits: [SAMPLE_FILE_COMMIT],
          has_more: false,
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });
  }

  it("renders path breadcrumb + copy above file box aligned with Files header, single-line commit bar below it, and removes duplicate path from file box header", async () => {
    const fetchMock = createFileViewerFetchMock();
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    const fileViewer = await screen.findByLabelText("File viewer for cmd/main.go");
    const pathBar = screen.getByRole("navigation", { name: "Repository path breadcrumb" });
    const commitBar = await waitFor(() => {
      const bar = screen.getByTestId("file-latest-commit-bar");
      expect(bar).not.toHaveAttribute("data-loading", "true");
      return bar;
    });
    const treePanel = screen.getByTestId("file-tree-panel");

    // 1. Path bar sits in the right column alongside FileTreePanel, above commit bar & file viewer
    expect(treePanel.contains(pathBar)).toBe(false);
    expect(fileViewer.contains(pathBar)).toBe(false);
    expect(
      pathBar.compareDocumentPosition(commitBar) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      commitBar.compareDocumentPosition(fileViewer) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // Matches compact Files header height and font classes (#361)
    expect(pathBar.className).toContain("min-h-8");
    expect(pathBar.className).not.toContain("min-h-[53px]");
    expect(pathBar.className).toContain("items-center");
    expect(pathBar.className).toContain("font-display");
    expect(pathBar.className).toContain("text-sm");
    expect(pathBar.className).toContain("font-semibold");
    expect(pathBar.className).not.toContain("font-mono");
    expect(within(pathBar).getByRole("button", { name: "core" })).toBeInTheDocument();
    expect(within(pathBar).getByRole("button", { name: "cmd" })).toBeInTheDocument();
    expect(within(pathBar).getByText("main.go")).toBeInTheDocument();
    expect(within(pathBar).getByRole("button", { name: "Copy path" })).toBeInTheDocument();

    // 2. Single-line latest-commit bar fetches commits filtered by path with limit=1
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringMatching(/\/api\/v1\/repos\/stravin-dev\/core\/commits\?.*ref=main.*path=cmd%2Fmain\.go.*limit=1/),
      expect.anything(),
    );
    expect(commitBar.className).toContain("rounded-lg");
    expect(commitBar.className).toContain("border-border-subtle");
    expect(commitBar.className).toContain("bg-surface");
    expect(within(commitBar).getByText("benwart")).toBeInTheDocument();
    const subjectLink = within(commitBar).getByRole("link", {
      name: /add pre-commit config/i,
    });
    expect(subjectLink).toHaveAttribute(
      "href",
      `/stravin-dev/core/commit/${FILE_COMMIT_OID}`,
    );
    fireEvent.click(subjectLink);
    expect(onNavigate).toHaveBeenCalledWith(`/stravin-dev/core/commit/${FILE_COMMIT_OID}`);

    // Stravin-styled CommitShaActions pill + relative timestamp
    const shaLink = within(commitBar).getByRole("link", { name: "f023e9f" });
    expect(shaLink).toHaveAttribute("href", `/stravin-dev/core/commit/${FILE_COMMIT_OID}`);
    expect(
      within(commitBar).getByRole("button", { name: "Copy full commit SHA" }),
    ).toBeInTheDocument();
    expect(commitBar.textContent).toMatch(/ago|just now/);

    // 3. File box header has mode toggle, metadata, actions — and NO duplicate path or Copy path button
    const fileBoxHeader = fileViewer.querySelector("header");
    expect(fileBoxHeader).not.toBeNull();
    expect(within(fileBoxHeader!).getByTestId("file-view-mode-toggle")).toBeInTheDocument();
    expect(within(fileBoxHeader!).getByText(/3 lines/i)).toBeInTheDocument();
    expect(within(fileBoxHeader!).getByText("42 B")).toBeInTheDocument();
    expect(within(fileBoxHeader!).getByTestId("file-blob-actions")).toBeInTheDocument();
    expect(within(fileBoxHeader!).queryByText("cmd/main.go")).not.toBeInTheDocument();
    expect(
      within(fileBoxHeader!).queryByRole("button", { name: "Copy path" }),
    ).not.toBeInTheDocument();
  });

  it("handles loading and missing file commit gracefully without errors or layout shift", async () => {
    let resolveCommits!: (res: Response) => void;
    const commitsPromise = new Promise<Response>((resolve) => {
      resolveCommits = resolve;
    });

    const fetchMock = createFileViewerFetchMock({
      commitsHandler: () => commitsPromise,
    });
    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        client={client}
      />,
    );

    await screen.findByLabelText("File viewer for cmd/main.go");

    // Loading state renders a placeholder bar with matching height
    const loadingBar = screen.getByTestId("file-latest-commit-bar");
    expect(loadingBar).toHaveAttribute("data-loading", "true");
    expect(loadingBar.className).toContain("min-h-[44px]");

    // Resolve with empty commits -> bar disappears cleanly with no error alert
    resolveCommits(
      jsonResponse({
        ref: "main",
        path: "cmd/main.go",
        total_commits: 0,
        commits: [],
        has_more: false,
      }),
    );

    await waitFor(() => {
      expect(screen.queryByTestId("file-latest-commit-bar")).not.toBeInTheDocument();
    });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("places Files header above the bordered file tree box aligned with the path bar, omits tree search input, and keeps collapse/expand & file click working (#359)", async () => {
    const fetchMock = createFileViewerFetchMock();
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    await screen.findByLabelText("File viewer for cmd/main.go");

    const treePanel = screen.getByTestId("file-tree-panel");
    const treeHeader = screen.getByTestId("file-tree-header");
    const treeBox = screen.getByTestId("file-tree-box");
    const pathBar = screen.getByTestId("file-viewer-path-bar");
    const rightColumn = pathBar.parentElement!;

    // 1. Files header sits outside & above the bordered file tree box
    expect(treeBox.contains(treeHeader)).toBe(false);
    expect(
      treeHeader.compareDocumentPosition(treeBox) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // Border/surface card styling lives on the file tree box, not the outer aside or header;
    // compact spacing matches Repo Overview rhythm (#359, #361)
    expect(screen.getByTestId("repo-code-column").className).toContain("space-y-2");
    expect(treePanel.className).not.toContain("border-border-subtle");
    expect(treePanel.className).toContain("gap-2");
    expect(rightColumn.className).toContain("gap-2");
    expect(treeHeader.className).toContain("min-h-8");
    expect(pathBar.className).toContain("min-h-8");
    expect(treeHeader.className).not.toContain("min-h-[53px]");
    expect(pathBar.className).not.toContain("min-h-[53px]");
    expect(treeHeader.className).not.toContain("border-b");
    expect(treeBox.className).toContain("rounded-lg");
    expect(treeBox.className).toContain("border");
    expect(treeBox.className).toContain("border-border-subtle");
    expect(treeBox.className).toContain("bg-surface");

    // 2. No file tree search input rendered in shadow DOM
    const treeHost = treeBox.querySelector("file-tree-container") as HTMLElement | null;
    expect(treeHost).not.toBeNull();
    expect(treeHost!.shadowRoot?.querySelector("[data-file-tree-search-container]")).toBeNull();
    expect(treeHost!.shadowRoot?.querySelector("[data-file-tree-search-input]")).toBeNull();

    // 3. Files sidebar is non-collapsible (no collapse/expand button) (#365)
    expect(within(treeHeader).queryByRole("button", { name: "Collapse file tree" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Expand file tree" })).not.toBeInTheDocument();
    expect(screen.getByTestId("file-tree-panel")).toHaveAttribute("data-collapsed", "false");
    expect(screen.getByTestId("file-tree-box")).toBeInTheDocument();

    // 4. Clicking a file in the tree still navigates and loads it
    const refreshedHost = screen
      .getByTestId("file-tree-box")
      .querySelector("file-tree-container") as HTMLElement | null;
    const readmeItem = await waitFor(() => {
      const item = refreshedHost?.shadowRoot?.querySelector(
        '[data-item-path="README.md"]',
      ) as HTMLElement | null;
      expect(item).not.toBeNull();
      return item!;
    });
    fireEvent.click(readmeItem);
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/blob/main/README.md");
  });

  it("moves branch selector, Search this repo, and Jump to file under Files header, shows repo prefix + '/', right-aligns '...' on path row, and matches left/right top spacing (#363, #375)", async () => {
    const fetchMock = createFileViewerFetchMock();
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();
    const onSearchRepo = vi.fn();

    const { unmount } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="cmd/main.go"
        onNavigate={onNavigate}
        onSearchRepo={onSearchRepo}
        client={client}
      />,
    );

    await screen.findByLabelText("File viewer for cmd/main.go");
    const commitBar = await waitFor(() => {
      const bar = screen.getByTestId("file-latest-commit-bar");
      expect(bar).not.toHaveAttribute("data-loading", "true");
      return bar;
    });

    // 1. No separate full-width toolbar above the split view on file view
    expect(screen.queryByTestId("repo-overview-toolbar")).not.toBeInTheDocument();

    // 2. Left sidebar: Files header -> controls (branch selector + Search this repo, Go to file) -> file tree box
    const treePanel = screen.getByTestId("file-tree-panel");
    const treeHeader = screen.getByTestId("file-tree-header");
    const treeControls = screen.getByTestId("file-tree-controls");
    const treeBox = screen.getByTestId("file-tree-box");

    expect(treePanel.contains(treeControls)).toBe(true);
    expect(
      treeHeader.compareDocumentPosition(treeControls) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      treeControls.compareDocumentPosition(treeBox) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    const branchBtn = within(treeControls).getByRole("button", {
      name: /Switch branch or tag, current ref main/i,
    });
    expect(branchBtn.parentElement?.className).toContain("flex-1");
    expect(branchBtn.parentElement?.className).toContain("min-w-0");

    const searchRepoBtn = within(treeControls).getByRole("button", {
      name: "Search this repository",
    });
    expect(searchRepoBtn).toHaveAttribute("title", "Search this repository");
    fireEvent.click(searchRepoBtn);
    expect(onSearchRepo).toHaveBeenCalledWith("repo:stravin-dev/core ");

    const goToFileInput = within(treeControls).getByRole("combobox", { name: "Go to file" });
    expect(goToFileInput).toHaveAttribute("placeholder", "Go to file");
    expect(
      branchBtn.compareDocumentPosition(goToFileInput) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    // 3. Right column file path header row: shows repo name + '/' + dir link + file + copy + right-aligned '...' menu (#363, #375)
    const pathRow = screen.getByTestId("file-viewer-path-bar");
    const breadcrumbNav = within(pathRow).getByRole("navigation", {
      name: "Repository path breadcrumb",
    });
    expect(within(breadcrumbNav).getByRole("button", { name: "core" })).toBeInTheDocument();
    expect(within(breadcrumbNav).getByRole("button", { name: "cmd" })).toBeInTheDocument();
    expect(within(breadcrumbNav).getByText("main.go")).toBeInTheDocument();
    expect(within(breadcrumbNav).getByRole("button", { name: "Copy path" })).toBeInTheDocument();
    // Two '/' separators: 'core / cmd / main.go'
    expect(within(breadcrumbNav).getAllByText("/")).toHaveLength(2);

    const moreBtn = within(pathRow).getByRole("button", { name: "More options" });
    expect(moreBtn.parentElement?.className).toContain("ml-auto");
    fireEvent.click(moreBtn);
    expect(screen.getByRole("menu", { name: "File options" })).toBeInTheDocument();

    // 4. Matched top header height and vertical gap between left and right columns (#363)
    const rightColumn = screen.getByTestId("file-viewer-main-column");
    expect(treePanel.className).toContain("gap-2");
    expect(rightColumn.className).toContain("gap-2");
    expect(treeHeader.className).toContain("min-h-8");
    expect(pathRow.className).toContain("min-h-8");
    expect(treeControls.className).not.toMatch(/\bmt-/);
    expect(commitBar.className).not.toMatch(/\bmt-/);

    // Clicking intermediate directory segment navigates to that directory
    fireEvent.click(within(breadcrumbNav).getByRole("button", { name: "cmd" }));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/tree/main/cmd");

    unmount();

    // 5. Fallback navigation when onSearchRepo is not provided + top-level file shows 'core / README.md' (#375)
    onNavigate.mockClear();
    const { unmount: unmountFallback } = render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="README.md"
        onNavigate={onNavigate}
        client={client}
      />,
    );
    const rootFileNav = await screen.findByRole("navigation", {
      name: "Repository path breadcrumb",
    });
    expect(within(rootFileNav).getByRole("button", { name: "core" })).toBeInTheDocument();
    expect(within(rootFileNav).getAllByText("/")).toHaveLength(1);
    expect(within(rootFileNav).getByText("README.md")).toBeInTheDocument();
    expect(within(rootFileNav).getByRole("button", { name: "Copy path" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Search this repository" }));
    expect(onNavigate).toHaveBeenCalledWith("/search?q=repo%3Astravin-dev%2Fcore");

    // Clicking repo name navigates back to repo overview root
    fireEvent.click(within(rootFileNav).getByRole("button", { name: "core" }));
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");
    unmountFallback();

    // 6. Repo Overview (directory view) keeps its normal top toolbar unchanged
    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        onNavigate={onNavigate}
        client={client}
      />,
    );
    const overviewToolbar = await screen.findByTestId("repo-overview-toolbar");
    expect(
      within(overviewToolbar).getByRole("button", { name: /Switch branch or tag/i }),
    ).toBeInTheDocument();
    expect(within(overviewToolbar).getByRole("button", { name: /Go to file/i })).toBeInTheDocument();
    expect(within(overviewToolbar).getByRole("button", { name: /clone/i })).toBeInTheDocument();
    expect(screen.queryByTestId("file-tree-panel")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Search this repository" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "More options" })).not.toBeInTheDocument();
  });

  it("clears loaded file, resets to repo root empty viewer, and resets file tree to new branch files when switching branches (#366)", async () => {
    clearFileTreeSessionCache();
    const treeRequests: Array<{ ref: string | null; path: string | null }> = [];
    const blobRequests: Array<{ ref: string | null; path: string | null }> = [];
    const overviewRequests: Array<string | null> = [];

    const refs = [
      {
        name: "refs/heads/main",
        short_name: "main",
        kind: "branch",
        target_oid: "5c923c7d1d46ddcf99519153a5725e296745c8fb",
        is_default: true,
      },
      {
        name: "refs/heads/layer2",
        short_name: "layer2",
        kind: "branch",
        target_oid: "9f8e7d6c5b4a3210fedcba9876543210abcdef12",
      },
    ];

    const mainEntries = [
      {
        name: "hello.md",
        path: "hello.md",
        type: "blob" as const,
        oid: "main_hello",
        size_bytes: 24,
        last_commit: SAMPLE_OVERVIEW.latest_commit,
      },
      {
        name: "README.md",
        path: "README.md",
        type: "blob" as const,
        oid: "main_readme",
        size_bytes: 42,
        last_commit: SAMPLE_OVERVIEW.latest_commit,
      },
    ];

    const layer2Entries = [
      {
        name: ".stravin",
        path: ".stravin",
        type: "tree" as const,
        oid: "layer2_stravin_dir",
        size_bytes: 0,
        last_commit: SAMPLE_OVERVIEW.latest_commit,
      },
      ...mainEntries,
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      const ref = url.searchParams.get("ref");
      const path = url.searchParams.get("path");

      if (url.pathname.endsWith("/overview")) {
        overviewRequests.push(ref);
        if (ref === "layer2") {
          return jsonResponse({
            ...SAMPLE_OVERVIEW,
            ref: "layer2",
            head_oid: "9f8e7d6c5b4a3210fedcba9876543210abcdef12",
            refs,
            entries: layer2Entries,
          });
        }
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          ref: "main",
          head_oid: "5c923c7d1d46ddcf99519153a5725e296745c8fb",
          refs,
          entries: mainEntries,
        });
      }

      if (url.pathname.endsWith("/tree")) {
        treeRequests.push({ ref, path });
        if (ref === "layer2" && path === ".stravin") {
          return jsonResponse({
            ref: "layer2",
            path: ".stravin",
            entries: [
              {
                name: "workflows",
                path: ".stravin/workflows",
                type: "tree",
                oid: "layer2_workflows_dir",
                size_bytes: 0,
              },
            ],
          });
        }
        if (ref === "layer2" && path === ".stravin/workflows") {
          return jsonResponse({
            ref: "layer2",
            path: ".stravin/workflows",
            entries: [
              {
                name: "pre-commit.yml",
                path: ".stravin/workflows/pre-commit.yml",
                type: "blob",
                oid: "layer2_precommit_blob",
                size_bytes: 175,
              },
            ],
          });
        }
        return jsonResponse(
          {
            error: `gitdata ListTree: rpc error: code = NotFound desc = gitdata: tree 5c923c7d1d46ddcf99519153a5725e296745c8fb:${path} not found`,
          },
          404,
        );
      }

      if (url.pathname.endsWith("/blob")) {
        blobRequests.push({ ref, path });
        if (ref === "layer2" && path === ".stravin/workflows/pre-commit.yml") {
          return jsonResponse({
            ref: "layer2",
            path: ".stravin/workflows/pre-commit.yml",
            name: "pre-commit.yml",
            oid: "layer2_precommit_blob",
            size_bytes: 175,
            is_binary: false,
            is_svg: false,
            truncated: false,
            content_type: "text/yaml",
            content: "name: Pre-commit\non: push\n",
          });
        }
        if (ref === "main" && path === "hello.md") {
          return jsonResponse({
            ref: "main",
            path: "hello.md",
            name: "hello.md",
            oid: "main_hello",
            size_bytes: 24,
            is_binary: false,
            is_svg: false,
            truncated: false,
            content_type: "text/markdown",
            content: "# Hello on main\n",
          });
        }
        return jsonResponse(
          {
            error: `gitdata GetBlob: rpc error: code = NotFound desc = gitdata: path ${path} not found`,
          },
          404,
        );
      }

      if (url.pathname.endsWith("/commits")) {
        return jsonResponse({ commits: [SAMPLE_OVERVIEW.latest_commit], total_count: 1 });
      }

      if (url.pathname.endsWith("/readme")) {
        return jsonResponse({ error: "not found" }, 404);
      }

      return jsonResponse({ error: `unhandled ${url.pathname}` }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="layer2"
        initialMode="blob"
        initialPath=".stravin/workflows/pre-commit.yml"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    // 1. Nested file is loaded on branch layer2 and visible in the file tree
    await screen.findByLabelText("File viewer for .stravin/workflows/pre-commit.yml");
    const getVisibleTreePaths = (): string[] => {
      const panel = screen.getByTestId("file-tree-panel");
      const host = panel.querySelector("file-tree-container") as HTMLElement | null;
      const shadow = host?.shadowRoot;
      if (!shadow) return [];
      return Array.from(shadow.querySelectorAll("[data-item-path]"))
        .map((el) => el.getAttribute("data-item-path"))
        .filter((p): p is string => Boolean(p));
    };

    await waitFor(() => {
      expect(getVisibleTreePaths()).toContain(".stravin/workflows/pre-commit.yml");
    });

    // Clear request trackers before switching branch
    treeRequests.length = 0;
    blobRequests.length = 0;
    overviewRequests.length = 0;
    onNavigate.mockClear();

    // 2. Switch branch from layer2 -> main
    const treeControls = screen.getByTestId("file-tree-controls");
    fireEvent.click(
      within(treeControls).getByRole("button", {
        name: /Switch branch or tag, current ref layer2/i,
      }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: /^main/i }));

    // 3. Viewer resets to split empty state at repo root on main with zero errors,
    // keeping file-viewer-path-bar rendered with repo name only (no '/' or Copy path) to prevent vertical shift (#366, #375)
    const emptyState = await screen.findByTestId("file-viewer-empty-state");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(
      screen.queryByLabelText("File viewer for .stravin/workflows/pre-commit.yml"),
    ).not.toBeInTheDocument();
    const rootPathBar = screen.getByTestId("file-viewer-path-bar");
    expect(rootPathBar.className).toContain("min-h-8");
    expect(screen.getByTestId("file-viewer-main-column").className).toContain("gap-2");
    expect(
      rootPathBar.compareDocumentPosition(emptyState) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    const rootBreadcrumb = within(rootPathBar).getByRole("navigation", {
      name: "Repository path breadcrumb",
    });
    expect(within(rootBreadcrumb).getByRole("button", { name: "core" })).toBeInTheDocument();
    expect(within(rootBreadcrumb).queryByText("/")).not.toBeInTheDocument();
    expect(within(rootBreadcrumb).queryByRole("button", { name: "Copy path" })).not.toBeInTheDocument();
    const rootMoreBtn = within(rootPathBar).getByRole("button", { name: "More options" });
    expect(rootMoreBtn.parentElement?.className).toContain("ml-auto");
    expect(
      within(emptyState).getByText("Select a file from the tree to view its contents."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("file-latest-commit-bar")).not.toBeInTheDocument();
    expect(
      within(screen.getByTestId("file-tree-controls")).getByRole("button", {
        name: /Switch branch or tag, current ref main/i,
      }),
    ).toBeInTheDocument();

    // 4. URL updated cleanly to repo root (default branch) and overview loaded for main
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core");
    expect(overviewRequests).toEqual(["main"]);

    // 5. GetBlob probed main for the old file (404 swallowed silently); no ListTree fired for old nested dirs
    expect(treeRequests).toEqual([]);
    expect(blobRequests).toEqual([{ ref: "main", path: ".stravin/workflows/pre-commit.yml" }]);

    // 6. File tree shows ONLY main's files — layer2-only files are completely gone and nothing is selected
    await waitFor(() => {
      const paths = getVisibleTreePaths();
      expect(paths).toContain("hello.md");
      expect(paths).toContain("README.md");
      expect(paths).not.toContain(".stravin");
      expect(paths).not.toContain(".stravin/");
      expect(paths).not.toContain(".stravin/workflows");
      expect(paths).not.toContain(".stravin/workflows/");
      expect(paths).not.toContain(".stravin/workflows/pre-commit.yml");
    });

    const panel = screen.getByTestId("file-tree-panel");
    const shadow = (panel.querySelector("file-tree-container") as HTMLElement).shadowRoot!;
    expect(shadow.querySelectorAll('[aria-selected="true"], [data-selected="true"]')).toHaveLength(
      0,
    );

    // 7. Clicking a file on main opens it cleanly on main
    const helloItem = shadow.querySelector('[data-item-path="hello.md"]');
    expect(helloItem).not.toBeNull();
    fireEvent.click(helloItem!);
    await screen.findByLabelText("File viewer for hello.md");
    expect(blobRequests).toEqual([
      { ref: "main", path: ".stravin/workflows/pre-commit.yml" },
      { ref: "main", path: "hello.md" },
    ]);
  });

  it("keeps current file open and reloads content, latest-commit bar, blame, and tree selection when file exists on new branch (#376)", async () => {
    clearFileTreeSessionCache();
    const refs = [
      {
        name: "refs/heads/main",
        short_name: "main",
        kind: "branch",
        target_oid: "5c923c7d1d46ddcf99519153a5725e296745c8fb",
        is_default: true,
      },
      {
        name: "refs/heads/layer2",
        short_name: "layer2",
        kind: "branch",
        target_oid: "9f8e7d6c5b4a3210fedcba9876543210abcdef12",
      },
    ];

    const mainCommit = {
      ...SAMPLE_OVERVIEW.latest_commit!,
      oid: "1111111222222233333334444444555555566666",
      short_oid: "1111111",
      subject: "docs: update guide on main",
      message: "docs: update guide on main\n",
    };

    const layer2Commit = {
      ...SAMPLE_OVERVIEW.latest_commit!,
      oid: "aaaaaaa111111122222223333333444444455555",
      short_oid: "aaaaaaa",
      subject: "docs: update guide on layer2",
      message: "docs: update guide on layer2\n",
    };

    const mainEntries = [
      {
        name: "docs",
        path: "docs",
        type: "tree" as const,
        oid: "main_docs_dir",
        size_bytes: 0,
        last_commit: mainCommit,
      },
      {
        name: "README.md",
        path: "README.md",
        type: "blob" as const,
        oid: "main_readme",
        size_bytes: 42,
        last_commit: mainCommit,
      },
    ];

    const layer2Entries = [
      {
        name: ".stravin",
        path: ".stravin",
        type: "tree" as const,
        oid: "layer2_stravin_dir",
        size_bytes: 0,
        last_commit: layer2Commit,
      },
      ...mainEntries,
    ];

    const blameRequests: Array<{ ref: string | null; path: string | null }> = [];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      const ref = url.searchParams.get("ref");
      const path = url.searchParams.get("path");

      if (url.pathname.endsWith("/overview")) {
        if (ref === "layer2") {
          return jsonResponse({
            ...SAMPLE_OVERVIEW,
            ref: "layer2",
            head_oid: layer2Commit.oid,
            latest_commit: layer2Commit,
            refs,
            entries: layer2Entries,
          });
        }
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          ref: "main",
          head_oid: mainCommit.oid,
          latest_commit: mainCommit,
          refs,
          entries: mainEntries,
        });
      }

      if (url.pathname.endsWith("/tree")) {
        if (path === "docs") {
          return jsonResponse({
            ref: ref ?? "main",
            path: "docs",
            entries: [
              {
                name: "guide.md",
                path: "docs/guide.md",
                type: "blob",
                oid: ref === "layer2" ? "layer2_guide_oid" : "main_guide_oid",
                size_bytes: 32,
              },
            ],
          });
        }
        return jsonResponse({ error: "tree not found" }, 404);
      }

      if (url.pathname.endsWith("/blob")) {
        if (path === "docs/guide.md" && ref === "layer2") {
          return jsonResponse({
            ref: "layer2",
            path: "docs/guide.md",
            name: "guide.md",
            oid: "layer2_guide_oid",
            size_bytes: 28,
            is_binary: false,
            is_svg: false,
            truncated: false,
            content_type: "text/markdown",
            content: "# Guide on layer2\n",
          });
        }
        if (path === "docs/guide.md" && ref === "main") {
          return jsonResponse({
            ref: "main",
            path: "docs/guide.md",
            name: "guide.md",
            oid: "main_guide_oid",
            size_bytes: 26,
            is_binary: false,
            is_svg: false,
            truncated: false,
            content_type: "text/markdown",
            content: "# Guide on main\n",
          });
        }
        return jsonResponse({ error: "blob not found" }, 404);
      }

      if (url.pathname.endsWith("/commits")) {
        if (ref === "layer2" && path === "docs/guide.md") {
          return jsonResponse({ commits: [layer2Commit], total_count: 1 });
        }
        if (ref === "main" && path === "docs/guide.md") {
          return jsonResponse({ commits: [mainCommit], total_count: 1 });
        }
        return jsonResponse({ commits: [mainCommit], total_count: 1 });
      }

      if (url.pathname.endsWith("/blame")) {
        blameRequests.push({ ref, path });
        const commit = ref === "layer2" ? layer2Commit : mainCommit;
        return jsonResponse({
          ref: ref ?? "main",
          path: path ?? "docs/guide.md",
          lines: [
            {
              line_number: 1,
              content: ref === "layer2" ? "# Guide on layer2" : "# Guide on main",
              commit_oid: commit.oid,
              short_oid: commit.short_oid,
              author_name: commit.author_name,
              author_email: commit.author_email,
              authored_at: commit.author_time,
              summary: commit.subject,
            },
          ],
        });
      }

      if (url.pathname.endsWith("/readme")) {
        return jsonResponse({ error: "not found" }, 404);
      }

      return jsonResponse({ error: `unhandled ${url.pathname}` }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="layer2"
        initialMode="blob"
        initialPath="docs/guide.md"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    // 1. File is loaded on layer2 with layer2 content and commit bar
    await screen.findByLabelText("File viewer for docs/guide.md");
    await screen.findByText("Guide on layer2");
    await waitFor(() => {
      const commitBar = screen.getByTestId("file-latest-commit-bar");
      expect(commitBar).not.toHaveAttribute("data-loading", "true");
      expect(within(commitBar).getByText("update guide on layer2")).toBeInTheDocument();
      expect(within(commitBar).getByText("aaaaaaa")).toBeInTheDocument();
    });

    // Activate Blame mode before switching branches to verify blame reloads for new branch
    fireEvent.click(screen.getByRole("button", { name: "Blame" }));
    await waitFor(() => {
      expect(blameRequests).toContainEqual({ ref: "layer2", path: "docs/guide.md" });
    });

    onNavigate.mockClear();
    blameRequests.length = 0;

    // 2. Switch branch from layer2 -> main
    const treeControls = screen.getByTestId("file-tree-controls");
    fireEvent.click(
      within(treeControls).getByRole("button", {
        name: /Switch branch or tag, current ref layer2/i,
      }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: /^main/i }));

    // 3. Stays on docs/guide.md with main's content, commit bar, blame, and URL; zero errors
    await waitFor(() => {
      expect(screen.getByLabelText("File viewer for docs/guide.md")).toBeInTheDocument();
      expect(blameRequests).toContainEqual({ ref: "main", path: "docs/guide.md" });
    });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByTestId("file-viewer-empty-state")).not.toBeInTheDocument();
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/blob/main/docs/guide.md");

    await waitFor(() => {
      const updatedCommitBar = screen.getByTestId("file-latest-commit-bar");
      expect(updatedCommitBar).not.toHaveAttribute("data-loading", "true");
      expect(within(updatedCommitBar).getByText("update guide on main")).toBeInTheDocument();
      expect(within(updatedCommitBar).getByText("1111111")).toBeInTheDocument();
    });

    // Switch back to Preview to verify blob contents are main's version
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Guide on main");
    expect(screen.queryByText("Guide on layer2")).not.toBeInTheDocument();

    // 4. File tree shows main's tree with docs/guide.md expanded & selected, and no layer2-only files
    const getVisibleTreePaths = (): string[] => {
      const panel = screen.getByTestId("file-tree-panel");
      const host = panel.querySelector("file-tree-container") as HTMLElement | null;
      const shadow = host?.shadowRoot;
      if (!shadow) return [];
      return Array.from(shadow.querySelectorAll("[data-item-path]"))
        .map((el) => el.getAttribute("data-item-path"))
        .filter((p): p is string => Boolean(p));
    };

    await waitFor(() => {
      const paths = getVisibleTreePaths();
      expect(paths).toContain("docs/guide.md");
      expect(paths).toContain("README.md");
      expect(paths).not.toContain(".stravin");
      expect(paths).not.toContain(".stravin/");
    });

    const panel = screen.getByTestId("file-tree-panel");
    const shadow = (panel.querySelector("file-tree-container") as HTMLElement).shadowRoot!;
    const selectedItem = shadow.querySelector(
      '[data-item-path="docs/guide.md"][aria-selected="true"], [data-item-path="docs/guide.md"][data-selected="true"]',
    );
    expect(selectedItem).not.toBeNull();
  });

  it("ignores stale responses when switching branches rapidly (#376)", async () => {
    clearFileTreeSessionCache();
    const refs = [
      {
        name: "refs/heads/main",
        short_name: "main",
        kind: "branch",
        target_oid: "5c923c7d1d46ddcf99519153a5725e296745c8fb",
        is_default: true,
      },
      {
        name: "refs/heads/layer2",
        short_name: "layer2",
        kind: "branch",
        target_oid: "9f8e7d6c5b4a3210fedcba9876543210abcdef12",
      },
      {
        name: "refs/heads/slow-branch",
        short_name: "slow-branch",
        kind: "branch",
        target_oid: "2222222222222222222222222222222222222222",
      },
    ];

    let resolveSlowBlob!: (value: Response) => void;
    const slowBlobPromise = new Promise<Response>((resolve) => {
      resolveSlowBlob = resolve;
    });

    const entries = [
      {
        name: "README.md",
        path: "README.md",
        type: "blob" as const,
        oid: "readme_oid",
        size_bytes: 30,
        last_commit: SAMPLE_OVERVIEW.latest_commit,
      },
    ];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      const ref = url.searchParams.get("ref");
      const path = url.searchParams.get("path");

      if (url.pathname.endsWith("/overview")) {
        return jsonResponse({
          ...SAMPLE_OVERVIEW,
          ref: ref ?? "main",
          refs,
          entries,
        });
      }

      if (url.pathname.endsWith("/blob") && path === "README.md") {
        if (ref === "slow-branch") {
          return slowBlobPromise;
        }
        return jsonResponse({
          ref: ref ?? "main",
          path: "README.md",
          name: "README.md",
          oid: `${ref ?? "main"}_readme_oid`,
          size_bytes: 30,
          is_binary: false,
          is_svg: false,
          truncated: false,
          content_type: "text/markdown",
          content: `# README on ${ref ?? "main"}\n`,
        });
      }

      if (url.pathname.endsWith("/commits")) {
        return jsonResponse({ commits: [SAMPLE_OVERVIEW.latest_commit], total_count: 1 });
      }

      return jsonResponse({ error: `unhandled ${url.pathname}` }, 404);
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="layer2"
        initialMode="blob"
        initialPath="README.md"
        client={client}
      />,
    );

    await screen.findByText("README on layer2");

    // Rapidly switch layer2 -> slow-branch -> main
    fireEvent.click(
      within(screen.getByTestId("file-tree-controls")).getByRole("button", {
        name: /Switch branch or tag, current ref layer2/i,
      }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: /^slow-branch/i }));

    fireEvent.click(
      within(screen.getByTestId("file-tree-controls")).getByRole("button", {
        name: /Switch branch or tag, current ref slow-branch/i,
      }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: /^main/i }));

    await screen.findByText("README on main");

    // Resolve stale slow-branch response after main already rendered
    resolveSlowBlob(
      jsonResponse({
        ref: "slow-branch",
        path: "README.md",
        name: "README.md",
        oid: "slow_readme_oid",
        size_bytes: 30,
        is_binary: false,
        is_svg: false,
        truncated: false,
        content_type: "text/markdown",
        content: "# README on slow-branch\n",
      }),
    );

    await waitFor(() => {
      expect(screen.getByText("README on main")).toBeInTheDocument();
    });
    expect(screen.queryByText("README on slow-branch")).not.toBeInTheDocument();
  });
});

describe("Repo file viewer non-collapsible Files sidebar & Go to file prefix dropdown (#365)", () => {
  function createNestedRepoClient() {
    const overview: RepoOverviewResponse = {
      ...SAMPLE_OVERVIEW,
      entries: [
        {
          name: "README.md",
          path: "README.md",
          mode: "100644",
          type: "blob",
          oid: "b_readme",
          size_bytes: 120,
        },
        {
          name: "cmd",
          path: "cmd",
          mode: "040000",
          type: "tree",
          oid: "t_cmd",
          size_bytes: 0,
        },
        {
          name: "pkg",
          path: "pkg",
          mode: "040000",
          type: "tree",
          oid: "t_pkg",
          size_bytes: 0,
        },
        {
          name: "icon.svg",
          path: "icon.svg",
          mode: "100644",
          type: "blob",
          oid: "b_svg",
          size_bytes: 64,
        },
      ],
    };

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname === "/api/v1/repos/stravin-dev/core/overview") {
        return jsonResponse(overview);
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/tree") {
        const path = url.searchParams.get("path") || "";
        if (path === "cmd") {
          return jsonResponse({
            ref: "main",
            path: "cmd",
            entries: [
              {
                name: "main.go",
                path: "cmd/main.go",
                mode: "100644",
                type: "blob",
                oid: "b_main",
                size_bytes: 42,
              },
              {
                name: "stravin-run",
                path: "cmd/stravin-run",
                mode: "040000",
                type: "tree",
                oid: "t_run",
                size_bytes: 0,
              },
            ],
          });
        }
        if (path === "cmd/stravin-run") {
          return jsonResponse({
            ref: "main",
            path: "cmd/stravin-run",
            entries: [
              {
                name: "main.go",
                path: "cmd/stravin-run/main.go",
                mode: "100644",
                type: "blob",
                oid: "b_run_main",
                size_bytes: 58,
              },
            ],
          });
        }
        if (path === "pkg") {
          return jsonResponse({
            ref: "main",
            path: "pkg",
            entries: [
              {
                name: "api",
                path: "pkg/api",
                mode: "040000",
                type: "tree",
                oid: "t_api",
                size_bytes: 0,
              },
            ],
          });
        }
        if (path === "pkg/api") {
          return jsonResponse({
            ref: "main",
            path: "pkg/api",
            entries: [
              {
                name: "server.go",
                path: "pkg/api/server.go",
                mode: "100644",
                type: "blob",
                oid: "b_server",
                size_bytes: 64,
              },
            ],
          });
        }
        return jsonResponse({ ref: "main", path: "", entries: overview.entries });
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/blob") {
        const path = url.searchParams.get("path") || "";
        if (path === "cmd/main.go") return jsonResponse(SAMPLE_TEXT_BLOB);
        if (path === "cmd/stravin-run/main.go") {
          return jsonResponse({
            ...SAMPLE_TEXT_BLOB,
            path: "cmd/stravin-run/main.go",
            name: "main.go",
            oid: "b_run_main",
            content: "package main\n\nfunc run() {}",
          });
        }
        if (path === "pkg/api/server.go") {
          return jsonResponse({
            ...SAMPLE_TEXT_BLOB,
            path: "pkg/api/server.go",
            name: "server.go",
            oid: "b_server",
            content: "package api\n\nfunc Serve() {}",
          });
        }
        if (path === "README.md") {
          return jsonResponse({
            ...SAMPLE_TEXT_BLOB,
            path: "README.md",
            name: "README.md",
            oid: "b_readme",
            content: "# Stravin Core",
          });
        }
      }
      if (url.pathname === "/api/v1/repos/stravin-dev/core/commits") {
        return jsonResponse({
          ref: "main",
          path: url.searchParams.get("path") || "",
          total_commits: 0,
          commits: [],
          has_more: false,
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    return { fetchMock, client: new StravinApiClient({ fetchImpl: fetchMock }) };
  }

  it("renders non-collapsible Files sidebar, filters strictly by prefix with bold highlight, and opens clicked file while revealing it in tree", async () => {
    const { client } = createNestedRepoClient();
    const onNavigate = vi.fn();

    render(
      <RepoOverviewPage
        org="stravin-dev"
        repo="core"
        initialRef="main"
        initialMode="blob"
        initialPath="README.md"
        onNavigate={onNavigate}
        client={client}
      />,
    );

    await screen.findByLabelText("File viewer for README.md");

    // 1. No collapse/expand button on Files sidebar
    expect(screen.queryByRole("button", { name: "Collapse file tree" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Expand file tree" })).not.toBeInTheDocument();

    // 2. Inline Go to file input shows T kbd badge when empty
    const controls = screen.getByTestId("file-tree-controls");
    const input = within(controls).getByRole("combobox", { name: "Go to file" });
    expect(within(controls).getByText("T")).toBeInTheDocument();
    expect(screen.queryByTestId("go-to-file-dropdown")).not.toBeInTheDocument();

    // 3. Typing a prefix matches only files starting with that prefix (handles optional leading '/')
    fireEvent.change(input, { target: { value: "/cmd" } });
    const dropdown = await screen.findByTestId("go-to-file-dropdown");
    expect(within(controls).getByRole("button", { name: "Clear Go to file" })).toBeInTheDocument();

    const options = await waitFor(() => {
      const opts = within(dropdown).getAllByRole("option");
      expect(opts).toHaveLength(2);
      return opts;
    });
    expect(options[0]?.textContent).toBe("cmd/main.go");
    expect(options[1]?.textContent).toBe("cmd/stravin-run/main.go");
    // Bold matched prefix
    expect(options[0]?.querySelector("strong")?.textContent).toBe("cmd");
    expect(options[1]?.querySelector("strong")?.textContent).toBe("cmd");

    // 4. Typing a middle-of-path substring does NOT match (prefix-only)
    fireEvent.change(input, { target: { value: "main.go" } });
    await waitFor(() => {
      expect(within(screen.getByTestId("go-to-file-dropdown")).getByText("No matching files")).toBeInTheDocument();
    });

    // 5. Typing nested prefix & clicking selects file in tree (expanding ancestors) and opens it in viewer
    fireEvent.change(input, { target: { value: "pkg/api" } });
    const serverOption = await waitFor(() =>
      within(screen.getByTestId("go-to-file-dropdown")).getByRole("option", {
        name: "pkg/api/server.go",
      }),
    );
    expect(serverOption.querySelector("strong")?.textContent).toBe("pkg/api");
    fireEvent.click(serverOption);

    // Dropdown closes and input clears
    expect(screen.queryByTestId("go-to-file-dropdown")).not.toBeInTheDocument();
    expect((input as HTMLInputElement).value).toBe("");

    // File opens in file viewer & URL updates
    expect(await screen.findByLabelText("File viewer for pkg/api/server.go")).toBeInTheDocument();
    expect(await screen.findByText(/func Serve/)).toBeInTheDocument();
    expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/blob/main/pkg/api/server.go");

    // FileTreePanel expands ancestor directories and selects pkg/api/server.go
    const treeHost = screen
      .getByTestId("file-tree-box")
      .querySelector("file-tree-container") as HTMLElement | null;
    await waitFor(() => {
      const item = treeHost?.shadowRoot?.querySelector(
        '[data-item-path="pkg/api/server.go"]',
      ) as HTMLElement | null;
      expect(item).not.toBeNull();
      expect(item?.getAttribute("data-item-selected")).toBe("true");
    });
  });

  it("focuses Go to file on 't', navigates with ArrowDown/ArrowUp/Enter, and dismisses on Escape or outside click", async () => {
    const { client } = createNestedRepoClient();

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

    await screen.findByLabelText("File viewer for README.md");

    const input = screen.getByRole("combobox", { name: "Go to file" });

    // Pressing 't' focuses Go to file input without opening legacy filter bar
    fireEvent.keyDown(window, { key: "t" });
    expect(document.activeElement).toBe(input);
    expect(
      screen.queryByRole("searchbox", { name: "Filter files in current directory" }),
    ).not.toBeInTheDocument();

    // Type prefix and navigate with ArrowDown + Enter
    fireEvent.change(input, { target: { value: "cmd" } });
    const dropdown = await screen.findByTestId("go-to-file-dropdown");
    await waitFor(() => {
      expect(within(dropdown).getAllByRole("option")).toHaveLength(2);
    });

    const opts = within(dropdown).getAllByRole("option");
    expect(opts[0]).toHaveAttribute("aria-selected", "true");
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(opts[1]).toHaveAttribute("aria-selected", "true");
    fireEvent.keyDown(input, { key: "Enter" });

    expect(screen.queryByTestId("go-to-file-dropdown")).not.toBeInTheDocument();
    expect(await screen.findByLabelText("File viewer for cmd/stravin-run/main.go")).toBeInTheDocument();
    expect(await screen.findByText(/func run/)).toBeInTheDocument();

    // Escape closes dropdown
    fireEvent.change(input, { target: { value: "read" } });
    expect(await screen.findByTestId("go-to-file-dropdown")).toBeInTheDocument();
    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByTestId("go-to-file-dropdown")).not.toBeInTheDocument();

    // Outside click closes dropdown
    fireEvent.change(input, { target: { value: "icon" } });
    expect(await screen.findByTestId("go-to-file-dropdown")).toBeInTheDocument();
    fireEvent.mouseDown(document.body);
    expect(screen.queryByTestId("go-to-file-dropdown")).not.toBeInTheDocument();
  });
});
