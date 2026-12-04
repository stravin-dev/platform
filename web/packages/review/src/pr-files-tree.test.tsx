import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type PullRequest } from "@stravin/ui";
import {
  PRDetailView,
  PRFilesTreeSidebar,
  buildPRFileTree,
  collectDirectoryPaths,
  diffFileAnchorId,
  filterPRFileTree,
  type DiffFileDescriptor,
} from "./index";

function makeDiffFile(
  path: string,
  overrides: Partial<DiffFileDescriptor> = {},
): DiffFileDescriptor {
  const base = path.split("/").pop() ?? path;
  const dot = base.lastIndexOf(".");
  return {
    path,
    changeKind: "modify",
    mimeType: "text/plain",
    extension: dot > 0 ? base.slice(dot + 1) : "",
    isBinary: false,
    oldSizeBytes: 100,
    newSizeBytes: 120,
    additions: 4,
    deletions: 2,
    hunks: [
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 2,
        header: "@@ -1,1 +1,2 @@",
        lines: [" line1", "+line2"],
      },
    ],
    ...overrides,
  };
}

describe("buildPRFileTree & filterPRFileTree (#349)", () => {
  it("builds a nested hierarchy with root files and sorts directories before files alphabetically", () => {
    const files = [
      makeDiffFile("README.md"),
      makeDiffFile("src/zeta.ts"),
      makeDiffFile("src/alpha.ts"),
      makeDiffFile("src/components/Button.tsx"),
      makeDiffFile("package.json"),
      makeDiffFile("docs/guide.md"),
    ];

    const tree = buildPRFileTree(files);

    // Top level: directories first (docs, src), then root files (package.json, README.md)
    expect(tree.map((n) => `${n.kind}:${n.name}`)).toEqual([
      "dir:docs",
      "dir:src",
      "file:package.json",
      "file:README.md",
    ]);

    const srcDir = tree[1];
    expect(srcDir?.kind).toBe("dir");
    if (srcDir?.kind === "dir") {
      expect(srcDir.fileCount).toBe(3);
      expect(srcDir.children.map((n) => `${n.kind}:${n.name}`)).toEqual([
        "dir:components",
        "file:alpha.ts",
        "file:zeta.ts",
      ]);
    }
  });

  it("compacts single-child directory chains by default and preserves full nesting when disabled", () => {
    const files = [
      makeDiffFile("web/packages/review/src/PRDetailView.tsx"),
      makeDiffFile("web/packages/review/src/PRFilesTreeSidebar.tsx"),
    ];

    const compacted = buildPRFileTree(files);
    expect(compacted).toHaveLength(1);
    expect(compacted[0]?.kind).toBe("dir");
    if (compacted[0]?.kind === "dir") {
      expect(compacted[0].name).toBe("web/packages/review/src");
      expect(compacted[0].path).toBe("web/packages/review/src");
      expect(compacted[0].fileCount).toBe(2);
      expect(compacted[0].children.map((c) => c.name)).toEqual([
        "PRDetailView.tsx",
        "PRFilesTreeSidebar.tsx",
      ]);
    }

    const uncompacted = buildPRFileTree(files, { compactSingleChildDirs: false });
    expect(collectDirectoryPaths(uncompacted)).toEqual([
      "web",
      "web/packages",
      "web/packages/review",
      "web/packages/review/src",
    ]);
  });

  it("filters tree nodes case-insensitively while preserving ancestor directories and rename oldPath", () => {
    const files = [
      makeDiffFile("src/components/Button.tsx"),
      makeDiffFile("src/utils/format.ts", {
        changeKind: "rename",
        oldPath: "src/helpers/legacyFormat.ts",
      }),
      makeDiffFile("README.md"),
    ];
    const tree = buildPRFileTree(files);

    const byName = filterPRFileTree(tree, "button");
    expect(byName).toHaveLength(1);
    expect(byName[0]?.kind).toBe("dir");
    if (byName[0]?.kind === "dir") {
      expect(byName[0].name).toBe("src");
      expect(byName[0].fileCount).toBe(1);
      expect(byName[0].children.map((c) => c.name)).toEqual(["components"]);
    }

    const byOldPath = filterPRFileTree(tree, "legacyFormat");
    expect(byOldPath).toHaveLength(1);
    expect(byOldPath[0]?.kind).toBe("dir");
    if (byOldPath[0]?.kind === "dir") {
      expect(byOldPath[0].fileCount).toBe(1);
    }

    expect(filterPRFileTree(tree, "   ")).toEqual(tree);
  });
});

describe("PRFilesTreeSidebar (#349)", () => {
  const sampleFiles: DiffFileDescriptor[] = [
    makeDiffFile("src/components/Button.tsx", {
      changeKind: "add",
      additions: 42,
      deletions: 0,
    }),
    makeDiffFile("src/utils/format.ts", {
      changeKind: "modify",
      additions: 5,
      deletions: 3,
    }),
    makeDiffFile("assets/logo.png", {
      changeKind: "rename",
      isBinary: true,
      additions: 0,
      deletions: 0,
    }),
    makeDiffFile("OLD_NOTES.md", {
      changeKind: "delete",
      additions: 0,
      deletions: 18,
    }),
  ];

  it("expands folders by default and toggles collapse/expand with aria-expanded and chevron rotation", () => {
    render(
      <PRFilesTreeSidebar
        files={sampleFiles}
        selectedFile={null}
        viewedFiles={new Set()}
        onSelectFile={vi.fn()}
      />,
    );

    const srcDirBtn = screen.getByTestId("tree-dir-src");
    expect(srcDirBtn).toHaveAttribute("aria-expanded", "true");
    const chevron = srcDirBtn.querySelector('svg[data-icon-name="file-tree-icon-chevron"]');
    expect(chevron).not.toBeNull();
    expect(chevron?.getAttribute("class")).not.toContain("-rotate-90");
    expect(screen.getByTestId("tree-file-src/components/Button.tsx")).toBeInTheDocument();
    expect(screen.getByTestId("tree-file-src/utils/format.ts")).toBeInTheDocument();

    // Collapse `src`
    fireEvent.click(srcDirBtn);
    expect(srcDirBtn).toHaveAttribute("aria-expanded", "false");
    expect(chevron?.getAttribute("class")).toContain("-rotate-90");
    expect(screen.queryByTestId("tree-file-src/components/Button.tsx")).not.toBeInTheDocument();
    expect(screen.queryByTestId("tree-file-src/utils/format.ts")).not.toBeInTheDocument();

    // Re-expand `src`
    fireEvent.click(srcDirBtn);
    expect(srcDirBtn).toHaveAttribute("aria-expanded", "true");
    expect(chevron?.getAttribute("class")).not.toContain("-rotate-90");
    expect(screen.getByTestId("tree-file-src/components/Button.tsx")).toBeInTheDocument();
  });

  it("filters matching files, auto-expands collapsed ancestor folders, and clears cleanly", () => {
    render(
      <PRFilesTreeSidebar
        files={sampleFiles}
        selectedFile={null}
        viewedFiles={new Set()}
        onSelectFile={vi.fn()}
      />,
    );

    // Collapse `src` before searching
    fireEvent.click(screen.getByTestId("tree-dir-src"));
    expect(screen.queryByTestId("tree-file-src/components/Button.tsx")).not.toBeInTheDocument();

    const searchInput = screen.getByRole("searchbox", { name: "Filter changed files" });
    fireEvent.change(searchInput, { target: { value: "Button" } });

    expect(screen.getByText("Files (1/4)")).toBeInTheDocument();
    expect(screen.getByTestId("tree-dir-src")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("tree-file-src/components/Button.tsx")).toBeInTheDocument();
    expect(screen.queryByTestId("tree-file-OLD_NOTES.md")).not.toBeInTheDocument();

    // No-match empty state
    fireEvent.change(searchInput, { target: { value: "does-not-exist" } });
    expect(screen.getByText("Files (0/4)")).toBeInTheDocument();
    expect(screen.getByText("No matching files")).toBeInTheDocument();

    // Clear filter restores all files
    fireEvent.click(screen.getByRole("button", { name: "Clear file filter" }));
    expect(screen.getByText("Files (4)")).toBeInTheDocument();
    expect(screen.getByTestId("tree-file-OLD_NOTES.md")).toBeInTheDocument();
  });

  it("selects and deselects files and displays diff status, diffstat, binary, and viewed indicators", () => {
    const onSelectFile = vi.fn();
    const { rerender } = render(
      <PRFilesTreeSidebar
        files={sampleFiles}
        selectedFile="src/components/Button.tsx"
        viewedFiles={new Set(["src/utils/format.ts"])}
        onSelectFile={onSelectFile}
      />,
    );

    const addedFileBtn = screen.getByTestId("tree-file-src/components/Button.tsx");
    expect(addedFileBtn).toHaveAttribute("data-selected", "true");
    expect(addedFileBtn).toHaveAttribute("aria-current", "page");
    expect(within(addedFileBtn).getByTitle("Added")).toHaveTextContent("A");
    expect(within(addedFileBtn).getByText("+42")).toBeInTheDocument();

    const modifiedFileBtn = screen.getByTestId("tree-file-src/utils/format.ts");
    expect(modifiedFileBtn).toHaveAttribute("data-viewed", "true");
    expect(screen.getByTestId("tree-file-viewed-src/utils/format.ts")).toBeInTheDocument();
    expect(within(modifiedFileBtn).getByTitle("Modified")).toHaveTextContent("M");
    expect(within(modifiedFileBtn).getByText("+5")).toBeInTheDocument();
    expect(within(modifiedFileBtn).getByText("-3")).toBeInTheDocument();

    const binaryFileBtn = screen.getByTestId("tree-file-assets/logo.png");
    expect(within(binaryFileBtn).getByTitle("Renamed")).toHaveTextContent("R");
    expect(within(binaryFileBtn).getByText("BIN")).toBeInTheDocument();

    const deletedFileBtn = screen.getByTestId("tree-file-OLD_NOTES.md");
    expect(within(deletedFileBtn).getByTitle("Deleted")).toHaveTextContent("D");
    expect(within(deletedFileBtn).getByText("-18")).toBeInTheDocument();

    // Clicking an unselected file selects it
    fireEvent.click(modifiedFileBtn);
    expect(onSelectFile).toHaveBeenCalledWith("src/utils/format.ts");

    // Clicking the already selected file clears selection
    fireEvent.click(addedFileBtn);
    expect(onSelectFile).toHaveBeenCalledWith(null);

    // Header "All" button clears selection
    onSelectFile.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "All" }));
    expect(onSelectFile).toHaveBeenCalledWith(null);

    rerender(
      <PRFilesTreeSidebar
        files={sampleFiles}
        selectedFile={null}
        viewedFiles={new Set()}
        onSelectFile={onSelectFile}
      />,
    );
    expect(screen.queryByRole("button", { name: "All" })).not.toBeInTheDocument();
  });

  it("matches FileTreePanel (@pierre/trees) icons and typography (#352)", () => {
    render(
      <PRFilesTreeSidebar
        files={sampleFiles}
        selectedFile="src/components/Button.tsx"
        viewedFiles={new Set()}
        onSelectFile={vi.fn()}
      />,
    );

    const sidebar = screen.getByTestId("pr-files-tree-sidebar");
    // Built-in @pierre/trees sprite sheet is mounted
    const sprite = sidebar.querySelector("svg[data-icon-sprite]");
    expect(sprite).not.toBeNull();
    expect(sprite?.querySelector("#file-tree-icon-chevron")).not.toBeNull();
    expect(sprite?.querySelector("#file-tree-builtin-react")).not.toBeNull();
    expect(sprite?.querySelector("#file-tree-builtin-typescript")).not.toBeNull();

    // Directory rows use @pierre/trees system-ui 13px font and chevron-only icon
    const srcDirBtn = screen.getByTestId("tree-dir-src");
    expect(srcDirBtn.className).toContain("font-[system-ui]");
    expect(srcDirBtn.className).toContain("text-[13px]");
    expect(srcDirBtn.className).toContain("font-normal");
    expect(srcDirBtn.className).toContain("h-[30px]");
    expect(srcDirBtn.className).toContain("text-text-primary");
    expect(srcDirBtn.className).not.toContain("font-mono");
    const dirSvgs = srcDirBtn.querySelectorAll("svg");
    expect(dirSvgs).toHaveLength(1);
    expect(dirSvgs[0]?.getAttribute("data-icon-name")).toBe("file-tree-icon-chevron");
    expect(dirSvgs[0]?.querySelector("use")?.getAttribute("href")).toBe("#file-tree-icon-chevron");

    // File rows use @pierre/trees system-ui 13px font and resolved per-type icons
    const reactFileBtn = screen.getByTestId("tree-file-src/components/Button.tsx");
    expect(reactFileBtn.className).toContain("font-[system-ui]");
    expect(reactFileBtn.className).toContain("text-[13px]");
    expect(reactFileBtn.className).toContain("font-normal");
    expect(reactFileBtn.className).toContain("h-[30px]");
    expect(reactFileBtn.className).not.toContain("font-mono");
    const reactIcon = reactFileBtn.querySelector('svg[data-icon-name="file-tree-icon-file"]');
    expect(reactIcon?.getAttribute("data-icon-token")).toBe("react");
    expect(reactIcon?.querySelector("use")?.getAttribute("href")).toBe("#file-tree-builtin-react");
    expect(reactIcon?.getAttribute("style")).toContain("var(--color-link)");

    const tsFileBtn = screen.getByTestId("tree-file-src/utils/format.ts");
    expect(tsFileBtn.className).toContain("text-text-primary");
    const tsIcon = tsFileBtn.querySelector('svg[data-icon-name="file-tree-icon-file"]');
    expect(tsIcon?.getAttribute("data-icon-token")).toBe("typescript");
    expect(tsIcon?.querySelector("use")?.getAttribute("href")).toBe("#file-tree-builtin-typescript");

    const imgFileBtn = screen.getByTestId("tree-file-assets/logo.png");
    const imgIcon = imgFileBtn.querySelector('svg[data-icon-name="file-tree-icon-file"]');
    expect(imgIcon?.getAttribute("data-icon-token")).toBe("image");
    expect(imgIcon?.querySelector("use")?.getAttribute("href")).toBe("#file-tree-builtin-image");

    const mdFileBtn = screen.getByTestId("tree-file-OLD_NOTES.md");
    const mdIcon = mdFileBtn.querySelector('svg[data-icon-name="file-tree-icon-file"]');
    expect(mdIcon?.getAttribute("data-icon-token")).toBe("markdown");
    expect(mdIcon?.querySelector("use")?.getAttribute("href")).toBe("#file-tree-builtin-markdown");

    // Filter input matches @pierre/trees search input font
    const searchInput = screen.getByRole("searchbox", { name: "Filter changed files" });
    expect(searchInput.className).toContain("font-[system-ui]");
    expect(searchInput.className).toContain("text-[13px]");
    expect(searchInput.className).not.toContain("font-mono");
  });

  it("renders non-monospace Files header matching the PR diff file header height (#353)", () => {
    render(
      <PRFilesTreeSidebar
        files={sampleFiles}
        selectedFile={null}
        viewedFiles={new Set()}
        onSelectFile={vi.fn()}
      />,
    );

    const sidebar = screen.getByTestId("pr-files-tree-sidebar");
    const header = sidebar.querySelector("header");
    expect(header).not.toBeNull();
    expect(header!.className).toContain("min-h-[49px]");
    const label = within(header!).getByText("Files (4)");
    expect(label.className).not.toContain("font-mono");
    expect(label.className).toContain("font-display");
  });
});

describe("PRDetailView Files Changed directory tree integration (#349)", () => {
  it("renders collapsible file tree, jumps/filters on file click, and reflects Viewed state", async () => {
    const samplePr: PullRequest = {
      id: "pr-349",
      tenant_id: "acme",
      repo_id: "acme/widgets",
      number: 349,
      title: "feat: collapsible PR file tree",
      description: "",
      author_id: "alice",
      source_branch: "feat/file-tree",
      target_branch: "main",
      head_commit_oid: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      base_commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      object_format: "sha1",
      state: "OPEN",
      stack_merge_mode: "FULL_STACK_ATOMIC",
      needs_rebase: false,
      head_signature_status: "VERIFIED",
      created_at: "2026-12-01T10:00:00Z",
      updated_at: "2026-12-01T10:00:00Z",
    };

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/diff")) {
        return new Response(
          JSON.stringify({
            base_oid: samplePr.base_commit_oid,
            head_oid: samplePr.head_commit_oid,
            files: [
              {
                path: "web/src/App.tsx",
                change_kind: "modify",
                mime_type: "text/typescript",
                is_binary: false,
                old_size_bytes: 100,
                new_size_bytes: 140,
                additions: 6,
                deletions: 1,
                hunks: [],
              },
              {
                path: "README.md",
                change_kind: "add",
                mime_type: "text/markdown",
                is_binary: false,
                old_size_bytes: 0,
                new_size_bytes: 80,
                additions: 10,
                deletions: 0,
                hunks: [],
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/commits")) {
        return new Response(
          JSON.stringify({ ref: "", total_commits: 0, commits: [], has_more: false }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/reviews") || url.includes("/comments") || url.includes("/runs")) {
        return new Response(JSON.stringify([]), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(
        JSON.stringify({ pull_request: samplePr, stack_members: [samplePr] }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    render(
      <AuthProvider
        client={client}
        initialSession={{
          authenticated: true,
          user_id: "user-alice",
          username: "alice",
          tenant_id: "acme",
        }}
      >
        <PRDetailView
          repoId="acme/widgets"
          prId="349"
          activeTab="files"
          onBack={vi.fn()}
          onSelectPr={vi.fn()}
        />
      </AuthProvider>,
    );

    const sidebar = await screen.findByTestId("pr-files-tree-sidebar");
    expect(within(sidebar).getByTestId("tree-dir-web/src")).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(within(sidebar).getByTestId("tree-file-web/src/App.tsx")).toBeInTheDocument();
    expect(within(sidebar).getByTestId("tree-file-README.md")).toBeInTheDocument();

    // Selecting a file narrows the diff pane to that file card with its anchor ID
    fireEvent.click(within(sidebar).getByTestId("tree-file-web/src/App.tsx"));
    const appCard = document.getElementById(diffFileAnchorId("web/src/App.tsx"));
    expect(appCard).not.toBeNull();
    expect(document.getElementById(diffFileAnchorId("README.md"))).toBeNull();

    // Marking the file as Viewed updates the sidebar tree indicator
    const viewedCheckbox = within(appCard!).getByRole("checkbox", { name: /Viewed/i });
    fireEvent.click(viewedCheckbox);
    expect(within(sidebar).getByTestId("tree-file-viewed-web/src/App.tsx")).toBeInTheDocument();
  });

  it("normalizes long adversarial slash and dash paths in linear time", () => {
    const start = performance.now();
    const longSlashes = `${"/".repeat(50_000)}src/file.ts${"/".repeat(50_000)}`;
    const tree = buildPRFileTree([makeDiffFile(longSlashes)]);
    expect(tree).toHaveLength(1);
    expect(diffFileAnchorId(`${"-".repeat(50_000)}a${"-".repeat(50_000)}`)).toBe("diff-file-a");
    expect(diffFileAnchorId("-".repeat(50_000))).toBe("diff-file-root");
    expect(performance.now() - start).toBeLessThan(250);
  });
});
