import type { DiffFileDescriptor } from "./diff/registry";

export interface PRFileTreeDirNode {
  kind: "dir";
  name: string;
  path: string;
  children: PRFileTreeNode[];
  fileCount: number;
}

export interface PRFileTreeFileNode {
  kind: "file";
  name: string;
  path: string;
  file: DiffFileDescriptor;
}

export type PRFileTreeNode = PRFileTreeDirNode | PRFileTreeFileNode;

export interface BuildPRFileTreeOptions {
  compactSingleChildDirs?: boolean;
}

interface MutableDirNode {
  name: string;
  path: string;
  dirs: Map<string, MutableDirNode>;
  files: PRFileTreeFileNode[];
}

function normalizePath(rawPath: string): string {
  let start = 0;
  let end = rawPath.length;
  while (start < end && rawPath.charCodeAt(start) === 47) start += 1;
  while (end > start && rawPath.charCodeAt(end - 1) === 47) end -= 1;
  return rawPath.slice(start, end);
}

function compareNames(left: string, right: string): number {
  const lowerCmp = left.toLowerCase().localeCompare(right.toLowerCase());
  return lowerCmp !== 0 ? lowerCmp : left.localeCompare(right);
}

function finalizeDirectory(
  dir: MutableDirNode,
  compactSingleChildDirs: boolean,
): PRFileTreeDirNode {
  const childDirs = Array.from(dir.dirs.values())
    .sort((a, b) => compareNames(a.name, b.name))
    .map((child) => finalizeDirectory(child, compactSingleChildDirs));

  const childFiles = [...dir.files].sort((a, b) => compareNames(a.name, b.name));
  const children: PRFileTreeNode[] = [...childDirs, ...childFiles];

  if (
    compactSingleChildDirs &&
    children.length === 1 &&
    children[0]?.kind === "dir"
  ) {
    const onlyChild = children[0];
    return {
      kind: "dir",
      name: `${dir.name}/${onlyChild.name}`,
      path: onlyChild.path,
      children: onlyChild.children,
      fileCount: onlyChild.fileCount,
    };
  }

  const fileCount =
    childFiles.length + childDirs.reduce((sum, child) => sum + child.fileCount, 0);

  return {
    kind: "dir",
    name: dir.name,
    path: dir.path,
    children,
    fileCount,
  };
}

/**
 * Builds a sorted hierarchical directory tree from a flat list of PR diff files.
 * Directories sort before files alphabetically at every level, matching the repo file viewer.
 */
export function buildPRFileTree(
  files: readonly DiffFileDescriptor[],
  options?: BuildPRFileTreeOptions,
): PRFileTreeNode[] {
  const compactSingleChildDirs = options?.compactSingleChildDirs ?? true;
  const root: MutableDirNode = {
    name: "",
    path: "",
    dirs: new Map(),
    files: [],
  };

  for (const file of files) {
    const cleanPath = normalizePath(file.path);
    if (!cleanPath) continue;

    const segments = cleanPath.split("/").filter(Boolean);
    const fileName = segments.pop();
    if (!fileName) continue;

    let current = root;
    let currentPath = "";
    for (const segment of segments) {
      currentPath = currentPath ? `${currentPath}/${segment}` : segment;
      let nextDir = current.dirs.get(segment);
      if (!nextDir) {
        nextDir = {
          name: segment,
          path: currentPath,
          dirs: new Map(),
          files: [],
        };
        current.dirs.set(segment, nextDir);
      }
      current = nextDir;
    }

    current.files.push({
      kind: "file",
      name: fileName,
      path: file.path,
      file,
    });
  }

  const topDirs = Array.from(root.dirs.values())
    .sort((a, b) => compareNames(a.name, b.name))
    .map((dir) => finalizeDirectory(dir, compactSingleChildDirs));

  const topFiles = [...root.files].sort((a, b) => compareNames(a.name, b.name));

  return [...topDirs, ...topFiles];
}

function fileMatchesQuery(file: DiffFileDescriptor, normalizedQuery: string): boolean {
  if (file.path.toLowerCase().includes(normalizedQuery)) {
    return true;
  }
  if (file.oldPath && file.oldPath.toLowerCase().includes(normalizedQuery)) {
    return true;
  }
  return false;
}

/**
 * Filters a PR file tree by path substring, preserving matching files and their ancestor folders.
 */
export function filterPRFileTree(
  nodes: readonly PRFileTreeNode[],
  rawQuery: string,
): PRFileTreeNode[] {
  const query = rawQuery.trim().toLowerCase();
  if (!query) {
    return [...nodes];
  }

  const result: PRFileTreeNode[] = [];
  for (const node of nodes) {
    if (node.kind === "file") {
      if (fileMatchesQuery(node.file, query)) {
        result.push(node);
      }
      continue;
    }

    const filteredChildren = filterPRFileTree(node.children, query);
    if (filteredChildren.length === 0) {
      continue;
    }

    const fileCount = filteredChildren.reduce(
      (sum, child) => sum + (child.kind === "file" ? 1 : child.fileCount),
      0,
    );
    result.push({
      ...node,
      children: filteredChildren,
      fileCount,
    });
  }

  return result;
}

export function collectDirectoryPaths(nodes: readonly PRFileTreeNode[]): string[] {
  const paths: string[] = [];
  for (const node of nodes) {
    if (node.kind === "dir") {
      paths.push(node.path);
      paths.push(...collectDirectoryPaths(node.children));
    }
  }
  return paths;
}

export function countTreeFiles(nodes: readonly PRFileTreeNode[]): number {
  let count = 0;
  for (const node of nodes) {
    count += node.kind === "file" ? 1 : node.fileCount;
  }
  return count;
}

export function diffFileAnchorId(filePath: string): string {
  const replaced = filePath.replace(/[^a-zA-Z0-9_-]+/g, "-");
  let start = 0;
  let end = replaced.length;
  while (start < end && replaced.charCodeAt(start) === 45) start += 1;
  while (end > start && replaced.charCodeAt(end - 1) === 45) end -= 1;
  const sanitized = replaced.slice(start, end);
  return `diff-file-${sanitized || "root"}`;
}
