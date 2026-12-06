import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import { SettingsPage } from "./SettingsPage";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
  expires_at: "2026-12-01T00:00:00Z",
};

function makeClient() {
  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";

    if (url.startsWith("/api/v1/auth/ssh-keys") && method === "GET") {
      return new Response(
        JSON.stringify({
          keys: [
            {
              id: "ssh-1",
              tenant_id: "default",
              principal_id: "usr-1",
              title: "Existing Laptop",
              algorithm: "ssh-ed25519",
              fingerprint: "SHA256:existingfp123",
              public_key_material: "ssh-ed25519 AAAA...",
              signing_enabled: true,
              created_at: "2026-11-27T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/auth/ssh-keys" && method === "POST") {
      return new Response(
        JSON.stringify({
          id: "ssh-2",
          tenant_id: "default",
          principal_id: "usr-1",
          title: "YubiKey",
          algorithm: "ssh-ed25519",
          fingerprint: "SHA256:newfp456",
          public_key_material: "ssh-ed25519 BBBB...",
          signing_enabled: true,
          created_at: "2026-11-27T00:00:00Z",
        }),
        { status: 201, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/auth/pats") && method === "GET") {
      return new Response(JSON.stringify({ tokens: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url === "/api/v1/auth/pats" && method === "POST") {
      return new Response(
        JSON.stringify({
          token: {
            id: "pat-1",
            tenant_id: "default",
            principal_id: "usr-1",
            name: "ci-bot",
            token_prefix: "strv_pat_abcdef",
            scopes: ["git:read", "review:read"],
            created_at: "2026-11-27T00:00:00Z",
          },
          plaintext_secret: "strv_pat_abcdef_secret_once_value",
        }),
        { status: 201, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.endsWith("/policies") && method === "GET") {
      return new Response(JSON.stringify({ policies: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/gate/repos/") && url.endsWith("/policies") && method === "PUT") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    return new Response(JSON.stringify({ keys: [] }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });

  return new StravinApiClient({ fetchImpl: fetchMock });
}

describe("SettingsPage", () => {
  it("lists and registers SSH keys", async () => {
    const client = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage />
      </AuthProvider>,
    );

    expect(await screen.findByText("SHA256:existingfp123")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Key title"), {
      target: { value: "YubiKey" },
    });
    fireEvent.change(screen.getByLabelText("OpenSSH public key"), {
      target: { value: "ssh-ed25519 BBBB..." },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add SSH Key" }));

    expect(await screen.findByText("SHA256:newfp456")).toBeInTheDocument();
  });

  it("creates a scoped PAT and shows the plaintext strv_pat_ secret once", async () => {
    const client = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByText("Personal Access Tokens")[0]!);

    fireEvent.change(await screen.findByLabelText("Token name"), {
      target: { value: "ci-bot" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Generate PAT" }));

    await waitFor(() => {
      expect(screen.getByTestId("pat-secret-banner")).toHaveTextContent(
        "strv_pat_abcdef_secret_once_value",
      );
    });
  });

  it("configures Branch Protection & Gate rules with app_id-bound checks", async () => {
    const client = makeClient();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage repoId="core" />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByText("Branches & Gate")[0]!);

    expect(await screen.findByText("Active · Tier 1 Wasm Hook")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Check name"), {
      target: { value: "integration-floci" },
    });
    fireEvent.click(screen.getByRole("button", { name: "+ Add check" }));
    expect(screen.getByText("integration-floci")).toBeInTheDocument();

    fireEvent.click(screen.getByLabelText("Require signed commits"));
    fireEvent.click(screen.getByRole("button", { name: "Save Changes" }));

    expect(
      await screen.findByText('Saved branch protection policy for "main".'),
    ).toBeInTheDocument();
  });

  it("allows editing branch pattern when a policy exists and encodes nested org repoId", async () => {
    const requestedUrls: string[] = [];
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      requestedUrls.push(`${method} ${url}`);

      if (url === "/api/v1/gate/repos/hello%2Fworld%2Fbar/policies" && method === "GET") {
        return new Response(
          JSON.stringify({
            policies: [
              {
                repo_id: "hello/world/bar",
                branch_pattern: "main",
                required_approvals: 2,
                require_signed_commits: true,
                require_linear_history: true,
                required_checks: [],
                allow_tree_oid_reuse: true,
                merge_queue_enabled: false,
                default_stack_merge_mode: "FULL_STACK_ATOMIC",
                max_batch_size: 4,
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url === "/api/v1/gate/repos/hello%2Fworld%2Fbar/policies" && method === "PUT") {
        const body = init?.body ? JSON.parse(String(init.body)) : {};
        return new Response(JSON.stringify(body), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      return new Response(JSON.stringify({ keys: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage repoId="hello/world/bar" />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByText("Branches & Gate")[0]!);
    expect(await screen.findByDisplayValue("2")).toBeInTheDocument();

    const patternInput = screen.getByLabelText("Branch pattern");
    fireEvent.change(patternInput, { target: { value: "release/*" } });
    expect(patternInput).toHaveValue("release/*");

    fireEvent.click(screen.getByRole("button", { name: "Save Changes" }));
    expect(
      await screen.findByText('Saved branch protection policy for "release/*".'),
    ).toBeInTheDocument();
    expect(requestedUrls).toContain("GET /api/v1/gate/repos/hello%2Fworld%2Fbar/policies");
    expect(requestedUrls).toContain("PUT /api/v1/gate/repos/hello%2Fworld%2Fbar/policies");
    expect(
      requestedUrls.filter((u) => u === "GET /api/v1/gate/repos/hello%2Fworld%2Fbar/policies"),
    ).toHaveLength(1);
  });

  it("surfaces errors when loading branch policies fails", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.startsWith("/api/v1/gate/repos/") && url.endsWith("/policies") && method === "GET") {
        return new Response(JSON.stringify({ error: "gate database schema error" }), {
          status: 500,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ keys: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage repoId="hello/bar" />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByText("Branches & Gate")[0]!);
    expect(await screen.findByText("gate database schema error")).toBeInTheDocument();
  });

  it("uploads, replaces, and deletes user avatar in Profile & Avatar section", async () => {
    let avatarUrl = "/api/v1/avatars/users/alice";
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";

      if (url === "/api/v1/users/alice" && method === "GET") {
        return new Response(
          JSON.stringify({
            principal_id: "usr-1",
            tenant_id: "default",
            username: "alice",
            display_name: "Alice",
            bio: "",
            company: "",
            location: "",
            website_url: "",
            avatar_url: avatarUrl,
            pinned_repo_ids: [],
            follower_count: 0,
            following_count: 0,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url === "/api/v1/users/alice/avatar" && method === "PUT") {
        avatarUrl = "/api/v1/avatars/users/alice?v=userv1";
        return new Response(
          JSON.stringify({
            principal_id: "usr-1",
            tenant_id: "default",
            username: "alice",
            display_name: "Alice",
            bio: "",
            company: "",
            location: "",
            website_url: "",
            avatar_url: avatarUrl,
            pinned_repo_ids: [],
            follower_count: 0,
            following_count: 0,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url === "/api/v1/users/alice/avatar" && method === "DELETE") {
        avatarUrl = "/api/v1/avatars/users/alice";
        return new Response(
          JSON.stringify({
            principal_id: "usr-1",
            tenant_id: "default",
            username: "alice",
            display_name: "Alice",
            bio: "",
            company: "",
            location: "",
            website_url: "",
            avatar_url: avatarUrl,
            pinned_repo_ids: [],
            follower_count: 0,
            following_count: 0,
            is_following: false,
            ssh_signing_verified: false,
            gpg_signing_verified: false,
            commit_signing_verified: false,
            organizations: [],
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url === "/api/v1/me") {
        return new Response(
          JSON.stringify({ ...signedInSession, avatar_url: avatarUrl }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      return new Response(JSON.stringify({ keys: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByText("Profile & Avatar")[0]!);
    const input = await screen.findByLabelText("Upload profile avatar");

    const pngFile = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "me.png", {
      type: "image/png",
    });
    fireEvent.change(input, { target: { files: [pngFile] } });

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Replace avatar" })).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Remove custom avatar" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Upload avatar" })).toBeInTheDocument();
    });
  });

  it("constrains single-column settings forms to max-w-xl (#409)", async () => {
    const fetchMock = vi.fn<typeof fetch>(async () =>
      new Response(JSON.stringify({ keys: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage />
      </AuthProvider>,
    );

    const sshTitleInput = await screen.findByLabelText("Key title");
    expect(sshTitleInput.closest("form")).toHaveClass("max-w-xl");
  });
});
