import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { AuthProvider, StravinApiClient, type SessionUser } from "@stravin/ui";
import { OrgProfilePage } from "./OrgProfilePage";

const ownerSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
  expires_at: "2026-12-01T00:00:00Z",
};

describe("OrgProfilePage avatar upload & delete", () => {
  it("allows org admin to upload, replace, and delete custom org avatar in Settings tab", async () => {
    let currentAvatarUrl = "/api/v1/avatars/orgs/acme";
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";

      if (url === "/api/v1/orgs/acme" && method === "GET") {
        return new Response(
          JSON.stringify({
            id: "org-1",
            tenant_id: "default",
            slug: "acme",
            full_path: "acme",
            depth: 0,
            ancestor_ids: [],
            display_name: "Acme Corp",
            description: "Org desc",
            verified_domain: "",
            domain_verified: false,
            location: "",
            website_url: "",
            avatar_url: currentAvatarUrl,
            pinned_repo_ids: [],
            is_personal: false,
            member_count: 1,
            team_count: 0,
            created_at: "2026-11-27T00:00:00Z",
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url === "/api/v1/orgs/acme/avatar" && method === "PUT") {
        currentAvatarUrl = "/api/v1/avatars/orgs/acme?v=orgv1";
        return new Response(
          JSON.stringify({
            id: "org-1",
            tenant_id: "default",
            slug: "acme",
            full_path: "acme",
            depth: 0,
            ancestor_ids: [],
            display_name: "Acme Corp",
            description: "Org desc",
            verified_domain: "",
            domain_verified: false,
            location: "",
            website_url: "",
            avatar_url: currentAvatarUrl,
            pinned_repo_ids: [],
            is_personal: false,
            member_count: 1,
            team_count: 0,
            created_at: "2026-11-27T00:00:00Z",
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url === "/api/v1/orgs/acme/avatar" && method === "DELETE") {
        currentAvatarUrl = "/api/v1/avatars/orgs/acme";
        return new Response(
          JSON.stringify({
            id: "org-1",
            tenant_id: "default",
            slug: "acme",
            full_path: "acme",
            depth: 0,
            ancestor_ids: [],
            display_name: "Acme Corp",
            description: "Org desc",
            verified_domain: "",
            domain_verified: false,
            location: "",
            website_url: "",
            avatar_url: currentAvatarUrl,
            pinned_repo_ids: [],
            is_personal: false,
            member_count: 1,
            team_count: 0,
            created_at: "2026-11-27T00:00:00Z",
            updated_at: "2026-11-27T00:00:00Z",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url.startsWith("/api/v1/orgs/acme/members")) {
        return new Response(
          JSON.stringify({
            members: [
              {
                org_id: "org-1",
                principal_id: "usr-1",
                username: "alice",
                display_name: "Alice",
                avatar_url: "/api/v1/avatars/users/alice",
                role: "owner",
                visibility: "public",
                created_at: "2026-11-27T00:00:00Z",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      return new Response(JSON.stringify({ repositories: [], organizations: [], teams: [], invitations: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    render(
      <AuthProvider client={client} initialSession={ownerSession}>
        <OrgProfilePage org="acme" initialTab="settings" client={client} />
      </AuthProvider>,
    );

    const fileInput = await screen.findByLabelText("Upload organization avatar");
    const pngFile = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "logo.png", {
      type: "image/png",
    });
    fireEvent.change(fileInput, { target: { files: [pngFile] } });

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Replace avatar" })).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Remove custom avatar" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Upload avatar" })).toBeInTheDocument();
    });
  });
});
