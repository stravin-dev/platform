import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import { SearchPage, SymbolHoverPopover } from "./index";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

describe("@stravin/index-client", () => {
  it("runs trigram code search and highlights matching snippets", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/index/search")) {
        return new Response(
          JSON.stringify({
            total_match_count: 1,
            hits: [
              {
                repo_id: "platform",
                ref_name: "refs/heads/main",
                commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                path: "internal/web/handler.go",
                language: "go",
                score: 1.0,
                lines: [
                  {
                    line_number: 40,
                    line_text: "func NewHandler(cfg Config) (http.Handler, error) {",
                    snippet: "func NewHandler(cfg Config) (http.Handler, error) {",
                    match_start_col: 5,
                    match_end_col: 15,
                  },
                ],
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 404 });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SearchPage repoId="platform" />
      </AuthProvider>,
    );

    fireEvent.change(screen.getByLabelText("Search query"), {
      target: { value: "NewHandler" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() => {
      expect(screen.getByText("internal/web/handler.go")).toBeInTheDocument();
    });
    expect(screen.getByText("40")).toBeInTheDocument();
    expect(screen.getByText("NewHandler").tagName).toBe("MARK");
    expect(screen.getByText("main")).toBeInTheDocument();
  });

  it("displays stripped branch badges for multi-branch hits and encodes org/repo repo_id", async () => {
    let requestedUrl = "";
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/index/search")) {
        requestedUrl = url;
        return new Response(
          JSON.stringify({
            total_match_count: 2,
            hits: [
              {
                repo_id: "hello/bar",
                ref_name: "refs/heads/layer-1",
                commit_oid: "1111111111111111111111111111111111111111",
                path: "layer1.md",
                language: "markdown",
                score: 1.0,
                lines: [
                  {
                    line_number: 1,
                    line_text: "first layer markdown",
                    snippet: "first layer markdown",
                    match_start_col: 6,
                    match_end_col: 11,
                  },
                ],
              },
              {
                repo_id: "hello/bar",
                ref_name: "refs/heads/layer2",
                commit_oid: "2222222222222222222222222222222222222222",
                path: "layer2.md",
                language: "markdown",
                score: 1.0,
                lines: [
                  {
                    line_number: 1,
                    line_text: "second layer markdown",
                    snippet: "second layer markdown",
                    match_start_col: 7,
                    match_end_col: 12,
                  },
                ],
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 404 });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SearchPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.change(screen.getByLabelText("Search query"), {
      target: { value: "layer" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() => {
      expect(screen.getByText("layer1.md")).toBeInTheDocument();
      expect(screen.getByText("layer2.md")).toBeInTheDocument();
    });
    expect(requestedUrl).toContain("repo_id=hello%2Fbar");
    expect(screen.getByText("layer-1")).toBeInTheDocument();
    expect(screen.getByText("layer2")).toBeInTheDocument();
  });

  it("loads symbol hover signature and go-to-definition locations", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/index/hover")) {
        return new Response(
          JSON.stringify({
            freshness: "EXACT",
            symbol_name: "NewHandler",
            kind: "function",
            signature: "func NewHandler(cfg Config) (http.Handler, error)",
            documentation_markdown: "Builds the stravin-web BFF handler.",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.startsWith("/api/v1/index/definition")) {
        return new Response(
          JSON.stringify({
            freshness: "EXACT",
            locations: [
              {
                repo_id: "platform",
                commit_oid: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                path: "internal/web/handler.go",
                start_line: 39,
                start_col: 5,
                end_line: 39,
                end_col: 15,
                preview_line: "func NewHandler(cfg Config) (http.Handler, error) {",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 404 });
    });

    const onClose = vi.fn();
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SymbolHoverPopover
          repoId="platform"
          path="internal/web/proxy.go"
          symbol="NewHandler"
          onClose={onClose}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(
        screen.getByText("func NewHandler(cfg Config) (http.Handler, error)"),
      ).toBeInTheDocument();
    });
    expect(screen.getByText("EXACT")).toBeInTheDocument();
    expect(screen.getByText("internal/web/handler.go:40")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Close symbol popover" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
