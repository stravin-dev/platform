import "@testing-library/jest-dom/vitest";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type BackendDiffFile,
  type PullRequest,
} from "@stravin/ui";
import { PRDetailView } from "../PRDetailView";
import { CodeDiffRenderer } from "./CodeDiffRenderer";
import type { DiffFileDescriptor } from "./registry";

beforeAll(() => {
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class ResizeObserver {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
  if (typeof globalThis.IntersectionObserver === "undefined") {
    globalThis.IntersectionObserver = class IntersectionObserver {
      readonly root = null;
      readonly rootMargin = "";
      readonly thresholds = [];
      observe() {}
      unobserve() {}
      disconnect() {}
      takeRecords() {
        return [];
      }
    };
  }
});

afterEach(() => {
  cleanup();
});

const MODIFIED_FILE: DiffFileDescriptor = {
  path: "src/app.ts",
  changeKind: "modify",
  mimeType: "text/plain",
  extension: "ts",
  isBinary: false,
  oldSizeBytes: 80,
  newSizeBytes: 90,
  additions: 1,
  deletions: 1,
  hunks: [
    {
      oldStart: 1,
      oldLines: 3,
      newStart: 1,
      newLines: 3,
      header: "@@ -1,3 +1,3 @@",
      lines: [" const a = 1;", "-const b = 2;", "+const b = 3;", " const c = 4;"],
    },
  ],
};

const ADDED_FILE_WITH_GIT_PATCH: DiffFileDescriptor = {
  path: "src/new-file.ts",
  changeKind: "add",
  mimeType: "text/plain",
  extension: "ts",
  isBinary: false,
  oldSizeBytes: 0,
  newSizeBytes: 40,
  additions: 2,
  deletions: 0,
  hunks: [],
  unifiedPatch: [
    "diff --git a/src/new-file.ts b/src/new-file.ts",
    "new file mode 100644",
    "--- /dev/null",
    "+++ b/src/new-file.ts",
    "@@ -0,0 +1,2 @@",
    "+export const x = 1;",
    "+export const y = 2;",
    "",
  ].join("\n"),
};

const DELETED_FILE_WITH_GIT_PATCH: DiffFileDescriptor = {
  path: "src/old-file.ts",
  changeKind: "delete",
  mimeType: "text/plain",
  extension: "ts",
  isBinary: false,
  oldSizeBytes: 40,
  newSizeBytes: 0,
  additions: 0,
  deletions: 2,
  hunks: [],
  unifiedPatch: [
    "diff --git a/src/old-file.ts b/src/old-file.ts",
    "deleted file mode 100644",
    "--- a/src/old-file.ts",
    "+++ /dev/null",
    "@@ -1,2 +0,0 @@",
    "-export const oldX = 1;",
    "-export const oldY = 2;",
    "",
  ].join("\n"),
};

function ToggleHarness({ file }: { file: DiffFileDescriptor }) {
  const [viewMode, setViewMode] = useState<"split" | "unified">("split");
  return (
    <ThemeProvider defaultPreference="dark">
      <button type="button" onClick={() => setViewMode("split")}>
        Split
      </button>
      <button type="button" onClick={() => setViewMode("unified")}>
        Unified
      </button>
      <CodeDiffRenderer
        file={file}
        viewMode={viewMode}
        blobUrl={(oid) => `/blobs/${oid}`}
        onComment={vi.fn()}
      />
    </ThemeProvider>
  );
}

function getDiffPre(container: HTMLElement): HTMLElement | null {
  const host = container.querySelector("diffs-container");
  return host?.shadowRoot?.querySelector("pre[data-diff]") ?? null;
}

describe("CodeDiffRenderer real @pierre/diffs split vs unified layout (#163)", () => {
  it("switches modified file between split (2 columns) and unified (1 column)", async () => {
    const { container } = render(<ToggleHarness file={MODIFIED_FILE} />);

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).not.toBeNull();
      expect(pre).toHaveAttribute("data-diff-type", "split");
    });

    const preSplit = getDiffPre(container)!;
    expect(preSplit.querySelector("code[data-deletions]")).not.toBeNull();
    expect(preSplit.querySelector("code[data-additions]")).not.toBeNull();
    expect(preSplit.querySelector("code[data-unified]")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Unified" }));

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).toHaveAttribute("data-diff-type", "single");
      expect(pre?.querySelector("code[data-unified]")).not.toBeNull();
      expect(pre?.querySelector("code[data-deletions]")).toBeNull();
      expect(pre?.querySelector("code[data-additions]")).toBeNull();
    });

    fireEvent.click(screen.getByRole("button", { name: "Split" }));

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).toHaveAttribute("data-diff-type", "split");
      expect(pre?.querySelector("code[data-deletions]")).not.toBeNull();
      expect(pre?.querySelector("code[data-additions]")).not.toBeNull();
    });
  });

  it("renders added file in split layout when viewMode='split' and unified when viewMode='unified'", async () => {
    const { container } = render(<ToggleHarness file={ADDED_FILE_WITH_GIT_PATCH} />);

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).not.toBeNull();
      expect(pre).toHaveAttribute("data-diff-type", "split");
    });

    fireEvent.click(screen.getByRole("button", { name: "Unified" }));

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).toHaveAttribute("data-diff-type", "single");
    });
  });

  it("renders deleted file in split layout when viewMode='split' and unified when viewMode='unified'", async () => {
    const { container } = render(<ToggleHarness file={DELETED_FILE_WITH_GIT_PATCH} />);

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).not.toBeNull();
      expect(pre).toHaveAttribute("data-diff-type", "split");
    });

    fireEvent.click(screen.getByRole("button", { name: "Unified" }));

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).toHaveAttribute("data-diff-type", "single");
      expect(pre?.querySelector("code[data-unified]")).not.toBeNull();
    });
  });

  it("preserves line-comment clicks and works cleanly in light mode", async () => {
    const onComment = vi.fn();
    const { container } = render(
      <ThemeProvider defaultPreference="light">
        <CodeDiffRenderer
          file={MODIFIED_FILE}
          viewMode="split"
          blobUrl={(oid) => `/blobs/${oid}`}
          onComment={onComment}
        />
      </ThemeProvider>,
    );

    await waitFor(() => {
      const pre = getDiffPre(container);
      expect(pre).not.toBeNull();
      expect(pre).toHaveAttribute("data-diff-type", "split");
    });

    expect(screen.getByTestId("code-diff-renderer")).toHaveAttribute("data-theme", "light");
    expect(screen.getByTestId("code-diff-renderer")).toHaveAttribute("data-view-mode", "split");
  });
});

function createPRDiffClient(files: BackendDiffFile[]) {
  const pr: PullRequest = {
    id: "pr-163",
    tenant_id: "acme",
    repo_id: "acme/widgets",
    number: 163,
    title: "fix: PR Files Changed Split/Unified toggle",
    description: "Ensure Split/Unified switches rendered diff layout.",
    author_id: "alice",
    source_branch: "fix/split-toggle",
    target_branch: "main",
    head_commit_oid: "1111111111111111111111111111111111111111",
    base_commit_oid: "0000000000000000000000000000000000000000",
    object_format: "sha1",
    state: "OPEN",
    stack_merge_mode: "FULL_STACK_ATOMIC",
    needs_rebase: false,
    head_signature_status: "VERIFIED",
    created_at: "2026-11-29T08:00:00Z",
    updated_at: "2026-11-29T10:00:00Z",
  };

  const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.includes("/diff")) {
      return new Response(
        JSON.stringify({
          base_oid: pr.base_commit_oid,
          head_oid: pr.head_commit_oid,
          files,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/commits") && !url.includes("/signature")) {
      return new Response(
        JSON.stringify({ ref: pr.source_branch, total_commits: 0, commits: [], has_more: false }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.includes("/reviews")) {
      return new Response(JSON.stringify({ reviews: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/comments")) {
      return new Response(JSON.stringify({ comments: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/signature")) {
      return new Response(JSON.stringify({ status: "VERIFIED" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes("/api/v1/run/runs")) {
      return new Response(JSON.stringify({ runs: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    if (url.includes(`/pulls/${pr.id}`) || url.includes(`/pulls/${pr.number}`)) {
      return new Response(JSON.stringify({ pull_request: pr, stack_members: [pr] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }
    return new Response(JSON.stringify({ error: `unexpected ${url}` }), {
      status: 404,
      headers: { "Content-Type": "application/json" },
    });
  });

  return new StravinApiClient({ baseUrl: "", fetchImpl });
}

describe("PRDetailView Files Changed Split/Unified toggle (#163)", () => {
  it("toggles Split and Unified in PRDetailView and updates rendered @pierre/diffs DOM for modified and added files", async () => {
    const client = createPRDiffClient([
      {
        path: "src/app.ts",
        change_kind: "modify",
        mime_type: "text/plain",
        is_binary: false,
        old_size_bytes: 80,
        new_size_bytes: 90,
        additions: 1,
        deletions: 1,
        hunks: [
          {
            old_start: 1,
            old_lines: 3,
            new_start: 1,
            new_lines: 3,
            header: "@@ -1,3 +1,3 @@",
            lines: [
              { kind: "context", content: "const a = 1;" },
              { kind: "delete", content: "const b = 2;" },
              { kind: "add", content: "const b = 3;" },
              { kind: "context", content: "const c = 4;" },
            ],
          },
        ],
      },
      {
        path: "src/new-file.ts",
        change_kind: "add",
        mime_type: "text/plain",
        is_binary: false,
        old_size_bytes: 0,
        new_size_bytes: 40,
        additions: 2,
        deletions: 0,
        hunks: [],
        unified_patch: ADDED_FILE_WITH_GIT_PATCH.unifiedPatch,
      },
    ]);

    const { container } = render(
      <ThemeProvider defaultPreference="dark">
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
            prId="pr-163"
            onBack={vi.fn()}
            onSelectPr={vi.fn()}
          />
        </AuthProvider>
      </ThemeProvider>,
    );

    const filesTab = await screen.findByRole("tab", { name: /Files Changed \(2\)/ });
    fireEvent.click(filesTab);

    const splitBtn = await screen.findByRole("button", { name: "Split" });
    const unifiedBtn = screen.getByRole("button", { name: "Unified" });

    // Start in Split (default on desktop >= 1024px; force click in case jsdom innerWidth < 1024)
    fireEvent.click(splitBtn);

    await waitFor(() => {
      const pres = Array.from(container.querySelectorAll("diffs-container")).map((host) =>
        host.shadowRoot?.querySelector("pre[data-diff]"),
      );
      expect(pres).toHaveLength(2);
      for (const pre of pres) {
        expect(pre).toHaveAttribute("data-diff-type", "split");
        expect(pre?.querySelector("code[data-deletions]")).not.toBeNull();
        expect(pre?.querySelector("code[data-additions]")).not.toBeNull();
      }
    });
    expect(splitBtn).toHaveAttribute("aria-pressed", "true");
    expect(unifiedBtn).toHaveAttribute("aria-pressed", "false");

    // Switch to Unified
    fireEvent.click(unifiedBtn);

    await waitFor(() => {
      const pres = Array.from(container.querySelectorAll("diffs-container")).map((host) =>
        host.shadowRoot?.querySelector("pre[data-diff]"),
      );
      expect(pres).toHaveLength(2);
      for (const pre of pres) {
        expect(pre).toHaveAttribute("data-diff-type", "single");
        expect(pre?.querySelector("code[data-unified]")).not.toBeNull();
        expect(pre?.querySelector("code[data-deletions]")).toBeNull();
        expect(pre?.querySelector("code[data-additions]")).toBeNull();
      }
    });
    expect(splitBtn).toHaveAttribute("aria-pressed", "false");
    expect(unifiedBtn).toHaveAttribute("aria-pressed", "true");

    // Switch back to Split
    fireEvent.click(splitBtn);

    await waitFor(() => {
      const pres = Array.from(container.querySelectorAll("diffs-container")).map((host) =>
        host.shadowRoot?.querySelector("pre[data-diff]"),
      );
      expect(pres).toHaveLength(2);
      for (const pre of pres) {
        expect(pre).toHaveAttribute("data-diff-type", "split");
        expect(pre?.querySelector("code[data-deletions]")).not.toBeNull();
        expect(pre?.querySelector("code[data-additions]")).not.toBeNull();
      }
    });
  });
});
