import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  StravinApiClient,
  type RepoBlobResponse,
  type RepoOverviewResponse,
  type RepoReadmeResponse,
  type RepoTreeResponse,
} from "@stravin/ui";
import { RepoOverviewPage, SafeHtmlRenderer, sortTreeEntries } from "./index";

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

    // About sidebar
    expect(screen.getByText("v1.12.1")).toBeInTheDocument();
    expect(screen.getByText("Latest")).toBeInTheDocument();
    expect(screen.getByText("88.4%")).toBeInTheDocument();

    // README card
    expect(await screen.findByText("Stravin Core")).toBeInTheDocument();
    expect(screen.getByText("Sanitized Markdown")).toBeInTheDocument();

    // Drill into directory `cmd`
    fireEvent.click(screen.getByRole("button", { name: "cmd" }));
    expect(await screen.findByRole("button", { name: "main.go" })).toBeInTheDocument();

    // Open text blob `cmd/main.go`
    fireEvent.click(screen.getByRole("button", { name: "main.go" }));
    expect(await screen.findByText("package main")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Raw" })).toHaveAttribute(
      "href",
      expect.stringContaining("raw=true"),
    );

    // Return to root and open SVG blob (sandboxed fallback, never inline SVG)
    fireEvent.click(screen.getByRole("button", { name: "core" }));
    const svgBtn = await screen.findByRole("button", { name: "icon.svg" });
    fireEvent.click(svgBtn);
    expect(await screen.findByText(/SVG \(Sandboxed Download Only\)/i)).toBeInTheDocument();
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
      expect(onNavigate).toHaveBeenCalledWith("/stravin-dev/core/tree/feat%2Flsm-pack");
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
});
