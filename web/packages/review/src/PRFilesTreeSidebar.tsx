import { useCallback, useMemo, useState } from "react";
import type { DiffFileDescriptor } from "./diff/registry";
import {
  buildPRFileTree,
  countTreeFiles,
  filterPRFileTree,
  type PRFileTreeDirNode,
  type PRFileTreeFileNode,
  type PRFileTreeNode,
} from "./prFilesTree";

const INDENT_BASE_PX = 8;
const INDENT_STEP_PX = 12;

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
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      className={`h-3 w-3 shrink-0 text-text-muted transition-transform duration-150 ${
        expanded ? "rotate-90" : ""
      }`}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M6 3.5L10.5 8L6 12.5" />
    </svg>
  );
}

function FolderIcon({ open }: { open: boolean }) {
  if (open) {
    return (
      <svg
        aria-hidden="true"
        viewBox="0 0 16 16"
        className="h-3.5 w-3.5 shrink-0 text-text-muted"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d="M1.75 4.25C1.75 3.42 2.42 2.75 3.25 2.75H6.1L7.45 4.25H12.75C13.58 4.25 14.25 4.92 14.25 5.75V6.5H3.35L1.95 12.25H1.75V4.25Z" />
        <path d="M2.25 12.5L3.65 6.5H14.5L13.1 12.5H2.25Z" />
      </svg>
    );
  }
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      className="h-3.5 w-3.5 shrink-0 text-text-muted"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.35"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M1.75 4.25C1.75 3.42 2.42 2.75 3.25 2.75H6.1L7.45 4.25H12.75C13.58 4.25 14.25 4.92 14.25 5.75V11.75C14.25 12.58 13.58 13.25 12.75 13.25H3.25C2.42 13.25 1.75 12.58 1.75 11.75V4.25Z" />
    </svg>
  );
}

function FileIcon({ selected }: { selected: boolean }) {
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 16 16"
      className={`h-3.5 w-3.5 shrink-0 ${selected ? "text-link" : "text-text-muted"}`}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.35"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M4 1.75H9.5L12.75 5V13.25C12.75 13.8 12.3 14.25 11.75 14.25H4C3.45 14.25 3 13.8 3 13.25V2.75C3 2.2 3.45 1.75 4 1.75Z" />
      <path d="M9.25 1.75V5.25H12.75" />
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
          style={{ left: `${INDENT_BASE_PX + level * INDENT_STEP_PX + 5}px` }}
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
        className="relative flex w-full cursor-pointer items-center gap-1.5 rounded px-2 py-1 text-left font-mono text-xs text-text-muted transition-colors hover:bg-surface-elevated/40 hover:text-text-primary"
      >
        <IndentGuides depth={depth} />
        <ChevronIcon expanded={isExpanded} />
        <FolderIcon open={isExpanded} />
        <span className="min-w-0 flex-1 truncate text-text-primary">{node.name}</span>
      </button>
      {isExpanded && (
        <ul role="group" className="space-y-0.5">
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
        style={{ paddingLeft: `${INDENT_BASE_PX + depth * INDENT_STEP_PX + 16}px` }}
        className={`relative flex w-full cursor-pointer items-center justify-between gap-1.5 rounded px-2 py-1 text-left font-mono text-xs transition-colors ${
          isSelected
            ? "bg-surface-elevated text-link"
            : "text-text-muted hover:bg-surface-elevated/40 hover:text-text-primary"
        }`}
      >
        <IndentGuides depth={depth} />
        <span className="flex min-w-0 flex-1 items-center gap-1.5">
          <FileIcon selected={isSelected} />
          <span className={`truncate ${isViewed && !isSelected ? "opacity-65" : ""}`}>
            {node.name}
          </span>
        </span>
        <span className="flex shrink-0 items-center gap-1 text-[10px]">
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
        <header className="flex items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-3 py-2">
          <span className="truncate font-mono text-xs font-semibold text-text-primary">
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
              className="w-full min-w-0 rounded border border-border-subtle bg-canvas py-1 pl-7 pr-6 font-mono text-xs text-text-primary placeholder:text-text-muted outline-none transition-colors focus:border-link"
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
          className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden p-1"
        >
          {visibleTree.length === 0 ? (
            <p className="px-2 py-3 text-center text-xs text-text-muted">No matching files</p>
          ) : (
            <ul role="tree" aria-label="Changed files" className="space-y-0.5 text-xs">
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
