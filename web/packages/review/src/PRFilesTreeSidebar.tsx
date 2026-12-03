import { useCallback, useMemo, useState } from "react";
import { createFileTreeIconResolver, getBuiltInSpriteSheet } from "@pierre/trees";
import type { DiffFileDescriptor } from "./diff/registry";
import {
  buildPRFileTree,
  countTreeFiles,
  filterPRFileTree,
  type PRFileTreeDirNode,
  type PRFileTreeFileNode,
  type PRFileTreeNode,
} from "./prFilesTree";

// Match @pierre/trees row geometry & typography used by FileTreePanel (web/packages/code/src/FileTreePanel.tsx)
const INDENT_BASE_PX = 8;
const INDENT_STEP_PX = 16;

const TREE_ICON_RESOLVER = createFileTreeIconResolver("complete");
const TREE_ICON_SPRITE_SHEET = getBuiltInSpriteSheet("complete");

// Exact @pierre/trees colored icon palette (mirrors @pierre/trees/dist/style.js)
const TREE_ICON_COLORS = {
  gray: "light-dark(#84848a, #adadb1)",
  red: "light-dark(#d52c36, #ff6762)",
  vermilion: "light-dark(#ff8c5b, #d5512f)",
  orange: "light-dark(#d47628, #ffa359)",
  yellow: "light-dark(#d5a910, #ffd452)",
  green: "light-dark(#199f43, #5ecc71)",
  teal: "light-dark(#17a5af, #64d1db)",
  cyan: "light-dark(#1ca1c7, #68cdf2)",
  blue: "light-dark(#1a85d4, #69b1ff)",
  indigo: "light-dark(#693acf, #9d6afb)",
  purple: "light-dark(#a631be, #d568ea)",
  pink: "light-dark(#d32a61, #ff678d)",
  mauve: "light-dark(#594c5b, #79697b)",
} as const;

const FILE_ICON_TOKEN_COLORS: Record<string, string> = {
  astro: TREE_ICON_COLORS.purple,
  babel: TREE_ICON_COLORS.yellow,
  bash: TREE_ICON_COLORS.green,
  biome: TREE_ICON_COLORS.blue,
  bootstrap: TREE_ICON_COLORS.indigo,
  browserslist: TREE_ICON_COLORS.yellow,
  bun: TREE_ICON_COLORS.mauve,
  c: TREE_ICON_COLORS.blue,
  claude: TREE_ICON_COLORS.orange,
  cpp: TREE_ICON_COLORS.blue,
  css: TREE_ICON_COLORS.indigo,
  database: TREE_ICON_COLORS.purple,
  default: TREE_ICON_COLORS.gray,
  docker: TREE_ICON_COLORS.blue,
  eslint: TREE_ICON_COLORS.indigo,
  git: TREE_ICON_COLORS.vermilion,
  go: TREE_ICON_COLORS.cyan,
  graphql: TREE_ICON_COLORS.pink,
  html: TREE_ICON_COLORS.orange,
  image: TREE_ICON_COLORS.pink,
  javascript: TREE_ICON_COLORS.yellow,
  json: TREE_ICON_COLORS.orange,
  markdown: TREE_ICON_COLORS.green,
  mcp: TREE_ICON_COLORS.teal,
  npm: TREE_ICON_COLORS.red,
  oxc: TREE_ICON_COLORS.cyan,
  postcss: TREE_ICON_COLORS.red,
  prettier: TREE_ICON_COLORS.teal,
  python: TREE_ICON_COLORS.blue,
  react: TREE_ICON_COLORS.cyan,
  ruby: TREE_ICON_COLORS.red,
  rust: TREE_ICON_COLORS.orange,
  sass: TREE_ICON_COLORS.pink,
  svelte: TREE_ICON_COLORS.red,
  svg: TREE_ICON_COLORS.orange,
  svgo: TREE_ICON_COLORS.green,
  swift: TREE_ICON_COLORS.orange,
  table: TREE_ICON_COLORS.teal,
  tailwind: TREE_ICON_COLORS.cyan,
  terraform: TREE_ICON_COLORS.indigo,
  text: TREE_ICON_COLORS.gray,
  typescript: TREE_ICON_COLORS.blue,
  vite: TREE_ICON_COLORS.purple,
  vscode: TREE_ICON_COLORS.blue,
  vue: TREE_ICON_COLORS.green,
  wasm: TREE_ICON_COLORS.indigo,
  webpack: TREE_ICON_COLORS.blue,
  yml: TREE_ICON_COLORS.red,
  zig: TREE_ICON_COLORS.orange,
  zip: TREE_ICON_COLORS.orange,
};

const CHANGE_KIND_META: Record<
  DiffFileDescriptor["changeKind"],
  { code: string; label: string; className: string }
> = {
  add: { code: "A", label: "Added", className: "text-glacier-mint" },
  modify: { code: "M", label: "Modified", className: "text-accent-index" },
  delete: { code: "D", label: "Deleted", className: "text-rivet-terracotta" },
  rename: { code: "R", label: "Renamed", className: "text-accent-review" },
};

function ChevronIcon({ expanded }: { expanded: boolean }) {
  const icon = TREE_ICON_RESOLVER.resolveIcon("file-tree-icon-chevron");
  return (
    <svg
      aria-hidden="true"
      data-icon-name="file-tree-icon-chevron"
      viewBox="0 0 16 16"
      width={16}
      height={16}
      fill="currentColor"
      className={`h-4 w-4 shrink-0 text-text-muted transition-transform duration-150 ${
        expanded ? "translate-y-px" : "-rotate-90"
      }`}
    >
      <use href={`#${icon.name}`} />
    </svg>
  );
}

function FileIcon({ path, selected }: { path: string; selected: boolean }) {
  const icon = TREE_ICON_RESOLVER.resolveIcon("file-tree-icon-file", path);
  const iconColor = selected
    ? "var(--color-link)"
    : (icon.token ? FILE_ICON_TOKEN_COLORS[icon.token] : undefined) ?? "var(--color-text-muted)";
  return (
    <svg
      aria-hidden="true"
      data-icon-name="file-tree-icon-file"
      data-icon-token={icon.token}
      viewBox="0 0 16 16"
      width={16}
      height={16}
      fill="currentColor"
      style={{ color: iconColor }}
      className="h-4 w-4 shrink-0"
    >
      <use href={`#${icon.name}`} />
    </svg>
  );
}

function SearchIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      className="pointer-events-none h-3.5 w-3.5 shrink-0 text-text-muted"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <circle cx="7" cy="7" r="4.5" />
      <path d="M10.5 10.5L13.75 13.75" />
    </svg>
  );
}

function ViewedCheckIcon() {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      className="h-3 w-3 shrink-0 text-glacier-mint"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M3.25 8.5L6.25 11.5L12.75 4.5" />
    </svg>
  );
}

function IndentGuides({ depth }: { depth: number }) {
  if (depth <= 0) return null;
  return (
    <>
      {Array.from({ length: depth }, (_, level) => (
        <span
          key={level}
          aria-hidden="true"
          style={{ left: `${INDENT_BASE_PX + level * INDENT_STEP_PX + 8}px` }}
          className="pointer-events-none absolute inset-y-0 w-px bg-border-subtle/70"
        />
      ))}
    </>
  );
}

interface TreeBranchProps {
  nodes: readonly PRFileTreeNode[];
  depth: number;
  selectedFile: string | null;
  viewedFiles: ReadonlySet<string>;
  collapsedDirs: ReadonlySet<string>;
  forceExpandAll: boolean;
  onToggleDir: (dirPath: string) => void;
  onSelectFile: (filePath: string | null) => void;
}

function TreeBranch({
  nodes,
  depth,
  selectedFile,
  viewedFiles,
  collapsedDirs,
  forceExpandAll,
  onToggleDir,
  onSelectFile,
}: TreeBranchProps) {
  return (
    <>
      {nodes.map((node) =>
        node.kind === "dir" ? (
          <TreeDirItem
            key={node.path}
            node={node}
            depth={depth}
            selectedFile={selectedFile}
            viewedFiles={viewedFiles}
            collapsedDirs={collapsedDirs}
            forceExpandAll={forceExpandAll}
            onToggleDir={onToggleDir}
            onSelectFile={onSelectFile}
          />
        ) : (
          <TreeFileItem
            key={node.path}
            node={node}
            depth={depth}
            isSelected={selectedFile === node.path}
            isViewed={viewedFiles.has(node.path)}
            onSelectFile={onSelectFile}
          />
        ),
      )}
    </>
  );
}

interface TreeDirItemProps {
  node: PRFileTreeDirNode;
  depth: number;
  selectedFile: string | null;
  viewedFiles: ReadonlySet<string>;
  collapsedDirs: ReadonlySet<string>;
  forceExpandAll: boolean;
  onToggleDir: (dirPath: string) => void;
  onSelectFile: (filePath: string | null) => void;
}

function TreeDirItem({
  node,
  depth,
  selectedFile,
  viewedFiles,
  collapsedDirs,
  forceExpandAll,
  onToggleDir,
  onSelectFile,
}: TreeDirItemProps) {
  const isExpanded = forceExpandAll || !collapsedDirs.has(node.path);

  return (
    <li role="treeitem" aria-expanded={isExpanded}>
      <button
        type="button"
        aria-expanded={isExpanded}
        data-testid={`tree-dir-${node.path}`}
        title={node.path}
        onClick={() => onToggleDir(node.path)}
        style={{ paddingLeft: `${INDENT_BASE_PX + depth * INDENT_STEP_PX}px` }}
        className="relative flex h-[30px] w-full cursor-pointer items-center gap-1.5 rounded-none px-2 text-left font-[system-ui] text-[13px] font-normal leading-[30px] text-text-primary transition-colors hover:bg-canvas"
      >
        <IndentGuides depth={depth} />
        <ChevronIcon expanded={isExpanded} />
        <span className="min-w-0 flex-1 truncate">{node.name}</span>
      </button>
      {isExpanded && (
        <ul role="group">
          <TreeBranch
            nodes={node.children}
            depth={depth + 1}
            selectedFile={selectedFile}
            viewedFiles={viewedFiles}
            collapsedDirs={collapsedDirs}
            forceExpandAll={forceExpandAll}
            onToggleDir={onToggleDir}
            onSelectFile={onSelectFile}
          />
        </ul>
      )}
    </li>
  );
}

interface TreeFileItemProps {
  node: PRFileTreeFileNode;
  depth: number;
  isSelected: boolean;
  isViewed: boolean;
  onSelectFile: (filePath: string | null) => void;
}

function TreeFileItem({
  node,
  depth,
  isSelected,
  isViewed,
  onSelectFile,
}: TreeFileItemProps) {
  const { file } = node;
  const statusMeta = CHANGE_KIND_META[file.changeKind];
  const additions = file.additions ?? 0;
  const deletions = file.deletions ?? 0;

  return (
    <li role="treeitem" aria-selected={isSelected}>
      <button
        type="button"
        data-testid={`tree-file-${node.path}`}
        data-selected={isSelected ? "true" : "false"}
        data-viewed={isViewed ? "true" : "false"}
        aria-current={isSelected ? "page" : undefined}
        title={file.path}
        onClick={() => onSelectFile(isSelected ? null : file.path)}
        style={{ paddingLeft: `${INDENT_BASE_PX + depth * INDENT_STEP_PX}px` }}
        className={`relative flex h-[30px] w-full cursor-pointer items-center justify-between gap-1.5 rounded-none px-2 text-left font-[system-ui] text-[13px] font-normal leading-[30px] transition-colors ${
          isSelected
            ? "bg-surface text-link hover:bg-canvas"
            : "text-text-primary hover:bg-canvas"
        }`}
      >
        <IndentGuides depth={depth} />
        <span className="flex min-w-0 flex-1 items-center gap-1.5">
          <FileIcon path={file.path} selected={isSelected} />
          <span className={`truncate ${isViewed && !isSelected ? "opacity-65" : ""}`}>
            {node.name}
          </span>
        </span>
        <span className="flex shrink-0 items-center gap-1 font-mono text-[10px] leading-none">
          {isViewed && (
            <span
              data-testid={`tree-file-viewed-${node.path}`}
              aria-label="Viewed"
              title="Viewed"
              className="inline-flex items-center"
            >
              <ViewedCheckIcon />
            </span>
          )}
          <span
            data-change-kind={file.changeKind}
            title={statusMeta.label}
            className={`font-semibold ${statusMeta.className}`}
          >
            {statusMeta.code}
          </span>
          {file.isBinary ? (
            <span className="text-text-muted">BIN</span>
          ) : (
            <span className="inline-flex items-center gap-0.5 tabular-nums">
              {additions > 0 && <span className="text-glacier-mint">+{additions}</span>}
              {deletions > 0 && <span className="text-rivet-terracotta">-{deletions}</span>}
              {additions === 0 && deletions === 0 && (
                <span className="text-text-muted">0</span>
              )}
            </span>
          )}
        </span>
      </button>
    </li>
  );
}

export interface PRFilesTreeSidebarProps {
  files: readonly DiffFileDescriptor[];
  selectedFile: string | null;
  viewedFiles: ReadonlySet<string>;
  onSelectFile: (filePath: string | null) => void;
}

export function PRFilesTreeSidebar({
  files,
  selectedFile,
  viewedFiles,
  onSelectFile,
}: PRFilesTreeSidebarProps) {
  const [filterQuery, setFilterQuery] = useState("");
  const [collapsedDirs, setCollapsedDirs] = useState<Set<string>>(() => new Set());

  const tree = useMemo(() => buildPRFileTree(files), [files]);
  const isFiltering = filterQuery.trim().length > 0;
  const visibleTree = useMemo(
    () => (isFiltering ? filterPRFileTree(tree, filterQuery) : tree),
    [tree, filterQuery, isFiltering],
  );
  const matchingCount = useMemo(
    () => (isFiltering ? countTreeFiles(visibleTree) : files.length),
    [isFiltering, visibleTree, files.length],
  );

  const handleToggleDir = useCallback((dirPath: string) => {
    setCollapsedDirs((prev) => {
      const next = new Set(prev);
      if (next.has(dirPath)) {
        next.delete(dirPath);
      } else {
        next.add(dirPath);
      }
      return next;
    });
  }, []);

  return (
    <aside
      aria-label="Changed file tree"
      data-testid="pr-files-tree-sidebar"
      className="hidden 2xl:block"
    >
      <div className="sticky top-16 flex max-h-[calc(100dvh-5.25rem)] flex-col overflow-hidden rounded-lg border border-border-subtle bg-surface">
        <header className="flex min-h-[49px] items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-3 py-2">
          <span className="truncate font-display text-sm font-semibold text-text-primary">
            {isFiltering ? `Files (${matchingCount}/${files.length})` : `Files (${files.length})`}
          </span>
          {selectedFile && (
            <button
              type="button"
              onClick={() => onSelectFile(null)}
              className="cursor-pointer rounded px-1.5 py-0.5 font-mono text-[10px] text-link transition-colors hover:bg-surface-elevated"
            >
              All
            </button>
          )}
        </header>

        <div className="border-b border-border-subtle px-2 py-1.5">
          <div className="relative flex items-center">
            <span className="pointer-events-none absolute left-2 flex items-center">
              <SearchIcon />
            </span>
            <input
              type="search"
              value={filterQuery}
              onChange={(e) => setFilterQuery(e.target.value)}
              aria-label="Filter changed files"
              placeholder="Filter files…"
              className="h-[30px] w-full min-w-0 rounded-none border border-border-subtle bg-canvas pl-7 pr-6 font-[system-ui] text-[13px] leading-[30px] text-text-primary placeholder:text-text-muted outline-none transition-colors focus:border-link"
            />
            {filterQuery && (
              <button
                type="button"
                onClick={() => setFilterQuery("")}
                aria-label="Clear file filter"
                className="absolute right-1.5 cursor-pointer rounded px-1 text-[10px] text-text-muted hover:text-text-primary"
              >
                ✕
              </button>
            )}
          </div>
        </div>

        <div
          data-testid="pr-files-tree-scroll"
          className="relative min-h-0 flex-1 overflow-y-auto overflow-x-hidden p-1 font-[system-ui] text-[13px]"
        >
          <span
            aria-hidden="true"
            className="pointer-events-none absolute h-0 w-0 overflow-hidden"
            dangerouslySetInnerHTML={{ __html: TREE_ICON_SPRITE_SHEET }}
          />
          {visibleTree.length === 0 ? (
            <p className="px-2 py-3 text-center text-[13px] text-text-muted">No matching files</p>
          ) : (
            <ul role="tree" aria-label="Changed files" className="font-[system-ui] text-[13px]">
              <TreeBranch
                nodes={visibleTree}
                depth={0}
                selectedFile={selectedFile}
                viewedFiles={viewedFiles}
                collapsedDirs={collapsedDirs}
                forceExpandAll={isFiltering}
                onToggleDir={handleToggleDir}
                onSelectFile={onSelectFile}
              />
            </ul>
          )}
        </div>
      </div>
    </aside>
  );
}
