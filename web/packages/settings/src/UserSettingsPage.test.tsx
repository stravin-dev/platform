import "@testing-library/jest-dom/vitest";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  AuthProvider,
  StravinApiClient,
  ThemeProvider,
  type SessionUser,
} from "@stravin/ui";
import { UserSettingsPage } from "./UserSettingsPage";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-42",
  tenant_id: "default",
  user_id: "usr-1",
  username: "benwart",
  email: "ben@stravin.dev",
  role: "admin",
  expires_at: "2026-12-31T00:00:00Z",
};

function makeUserSettingsClient() {
  let profile = {
    principal_id: "usr-1",
    tenant_id: "default",
    username: "benwart",
    display_name: "Ben Wart",
    bio: "Building Stravin",
    company: "Stravin",
    location: "Seattle, WA",
    website_url: "https://stravin.dev",
    avatar_url: "/api/v1/avatars/users/benwart",
    pinned_repo_ids: [],
    follower_count: 10,
    following_count: 5,
    is_following: false,
    ssh_signing_verified: true,
    gpg_signing_verified: false,
    commit_signing_verified: true,
    organizations: [],
    updated_at: "2026-12-01T00:00:00Z",
  };

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";

    if (url === "/api/v1/users/benwart" && method === "GET") {
      return new Response(JSON.stringify(profile), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url === "/api/v1/users/benwart" && method === "PATCH") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const nextSettings =
        body.settings && typeof body.settings === "object"
          ? {
              ...((profile as Record<string, unknown>).settings as Record<string, unknown> | undefined),
              ...body.settings,
            }
          : (profile as Record<string, unknown>).settings;
      profile = { ...profile, ...body, settings: nextSettings };
      return new Response(JSON.stringify(profile), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url === "/api/v1/users/benwart/orgs" && method === "GET") {
      return new Response(
        JSON.stringify({
          organizations: [
            {
              org_id: "org-1",
              slug: "stravin-dev",
              full_path: "stravin-dev",
              display_name: "Stravin Dev",
              domain_verified: true,
              role: "owner",
              visibility: "public",
            },
            {
              org_id: "org-2",
              slug: "isotrace-xyz",
              full_path: "isotrace-xyz",
              display_name: "Isotrace",
              domain_verified: false,
              role: "admin",
              visibility: "public",
            },
            {
              org_id: "org-3",
              slug: "platform",
              full_path: "stravin-dev/platform",
              display_name: "Stravin Platform",
              domain_verified: false,
              role: "owner",
              visibility: "private",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/me") {
      return new Response(JSON.stringify(signedInSession), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/auth/ssh-keys") && method === "GET") {
      return new Response(
        JSON.stringify({
          keys: [
            {
              id: "ssh-1",
              tenant_id: "default",
              principal_id: "usr-1",
              title: "MacBook Pro",
              algorithm: "ssh-ed25519",
              fingerprint: "SHA256:userfp123",
              public_key_material: "ssh-ed25519 AAAA...",
              signing_enabled: true,
              created_at: "2026-12-01T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/auth/gpg-keys") && method === "GET") {
      return new Response(JSON.stringify({ keys: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/auth/pats") && method === "GET") {
      return new Response(JSON.stringify({ tokens: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/notify/preferences") && method === "GET") {
      return new Response(
        JSON.stringify({
          default_level: "participating",
          digest_cadence: "instant",
          channels: { in_app: true, email: true, slack: false, teams: false },
          quiet_hours: {
            enabled: false,
            start_local: "22:00",
            end_local: "08:00",
            timezone: "UTC",
            allow_security_alerts: true,
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/notify/preferences" && method === "PUT") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    return new Response(JSON.stringify({}), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });

  const client = new StravinApiClient({ fetchImpl: fetchMock });
  client.setFallbackCsrfToken("csrf-tok");
  return { client, fetchMock };
}

function renderUserSettings(onNavigate = vi.fn()) {
  const { client, fetchMock } = makeUserSettingsClient();
  const utils = render(
    <ThemeProvider defaultPreference="dark">
      <AuthProvider client={client} initialSession={signedInSession}>
        <UserSettingsPage onNavigate={onNavigate} />
      </AuthProvider>
    </ThemeProvider>,
  );
  return { ...utils, client, fetchMock, onNavigate };
}

describe("UserSettingsPage", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("renders user-only grouped sidebar sections without in-page header or Switch settings context (#287)", async () => {
    const { container } = renderUserSettings();

    expect(await screen.findByDisplayValue("Ben Wart")).toBeInTheDocument();
    expect(container.querySelector("header")).toBeNull();
    expect(screen.queryByRole("button", { name: /Switch settings context/i })).toBeNull();

    const nav = screen.getAllByRole("navigation", { name: "User settings navigation" })[0]!;
    expect(within(nav).getByText("Access")).toBeInTheDocument();
    expect(within(nav).getByText("Code, planning, and automation")).toBeInTheDocument();

    const expectedItems = [
      "Public profile",
      "Account",
      "Appearance",
      "Accessibility",
      "Notifications",
      "Emails",
      "Password & security",
      "Sessions",
      "SSH and GPG keys",
      "Credentials",
      "Organizations",
      "Teams",
      "Repositories",
      "Saved replies",
    ];
    for (const label of expectedItems) {
      expect(within(nav).getByRole("button", { name: label })).toBeInTheDocument();
    }
    expect(within(nav).queryByRole("button", { name: "Password and authentication" })).toBeNull();

    // Selecting shortened "Password & security" nav item still opens password-auth panel (#410)
    fireEvent.click(within(nav).getByRole("button", { name: "Password & security" }));
    expect(await screen.findByText("Passkeys (WebAuthn)")).toBeInTheDocument();

    // Repo-only and org-only sections must NOT appear
    expect(screen.queryByText("Branches & Gate")).not.toBeInTheDocument();
    expect(screen.queryByText("Webhooks & DLQ")).not.toBeInTheDocument();
    expect(screen.queryByText("Enterprise SSO & SCIM")).not.toBeInTheDocument();
  });

  it("keeps section Save buttons disabled until a field changes and re-disables after saving", async () => {
    const { fetchMock } = renderUserSettings();

    // Wait for profile to populate
    expect(await screen.findByDisplayValue("Ben Wart")).toBeInTheDocument();

    const saveProfileBtn = screen.getByRole("button", { name: "Update profile" });
    expect(saveProfileBtn).toBeDisabled();

    // Modify Name -> Save enables
    const nameInput = screen.getByLabelText("Name");
    fireEvent.change(nameInput, { target: { value: "Benjamin Wart" } });
    expect(saveProfileBtn).toBeEnabled();

    // Save -> calls PATCH and re-disables
    fireEvent.click(saveProfileBtn);
    expect(await screen.findByText("Public profile updated.")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Update profile" })).toBeDisabled();
    });

    const patchCall = fetchMock.mock.calls.find(
      ([u, i]) => String(u) === "/api/v1/users/benwart" && i?.method === "PATCH",
    );
    expect(patchCall).toBeTruthy();

    // Appearance section dirty-tracked Save button
    const nav = screen.getAllByRole("navigation", { name: "User settings navigation" })[0]!;
    fireEvent.click(within(nav).getByRole("button", { name: "Appearance" }));

    const saveAppearanceBtn = screen.getByRole("button", { name: "Save appearance" });
    expect(saveAppearanceBtn).toBeDisabled();

    fireEvent.click(screen.getByRole("radio", { name: /^Light\b/i }));
    expect(saveAppearanceBtn).toBeEnabled();

    fireEvent.click(saveAppearanceBtn);
    expect(await screen.findByText(/Appearance theme saved/i)).toBeInTheDocument();
    expect(saveAppearanceBtn).toBeDisabled();

    // Notifications section dirty-tracked Save button
    fireEvent.click(within(nav).getByRole("button", { name: "Notifications" }));
    const saveNotifyBtn = await screen.findByRole("button", {
      name: "Save Notification Preferences",
    });
    expect(saveNotifyBtn).toBeDisabled();

    fireEvent.click(screen.getByLabelText("Slack notifications"));
    expect(saveNotifyBtn).toBeEnabled();

    fireEvent.click(saveNotifyBtn);
    expect(await screen.findByText("Saved notification preferences.")).toBeInTheDocument();
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Save Notification Preferences" }),
      ).toBeDisabled();
    });
  });

  it("loads reused SSH keys inside the SSH and GPG keys section", async () => {
    renderUserSettings();
    const nav = screen.getAllByRole("navigation", { name: "User settings navigation" })[0]!;
    fireEvent.click(within(nav).getByRole("button", { name: "SSH and GPG keys" }));

    expect(await screen.findByText("SHA256:userfp123")).toBeInTheDocument();
    expect(screen.getByText("MacBook Pro")).toBeInTheDocument();
  });

  it("uses full-width left-aligned layout, inline profile picture, and Stravin active nav highlight", async () => {
    const { container } = renderUserSettings();

    expect(await screen.findByDisplayValue("Ben Wart")).toBeInTheDocument();

    const root = container.firstElementChild as HTMLElement;
    expect(root).toHaveClass("w-full");
    expect(root.className).not.toMatch(/mx-auto|max-w-/);
    expect(container.querySelector('[class*="grid-cols-[minmax(0,1fr)_"]')).toBeNull();
    expect(screen.getByText("Profile picture")).toBeInTheDocument();

    const nav = screen.getAllByRole("navigation", { name: "User settings navigation" })[0]!;
    const profileBtn = within(nav).getByRole("button", { name: "Public profile" });
    expect(profileBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");

    const accountBtn = within(nav).getByRole("button", { name: "Account" });
    fireEvent.click(accountBtn);
    expect(accountBtn).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle");
    expect(profileBtn).not.toHaveClass("bg-accent-fg-subtle");
  });

  it("does not render a Pronouns setting on the Public profile form (#294)", async () => {
    renderUserSettings();

    expect(await screen.findByDisplayValue("Ben Wart")).toBeInTheDocument();
    expect(screen.queryByLabelText(/Pronouns/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Pronouns/i)).not.toBeInTheDocument();
  });

  it("persists user account preferences via PATCH and hydrates them on reload", async () => {
    const { client } = makeUserSettingsClient();
    const { unmount } = render(
      <ThemeProvider defaultPreference="dark">
        <AuthProvider client={client} initialSession={signedInSession}>
          <UserSettingsPage initialSection="account" />
        </AuthProvider>
      </ThemeProvider>,
    );

    const branchInput = await screen.findByLabelText(/Default branch name/i);
    fireEvent.change(branchInput, { target: { value: "trunk" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("Account preferences saved.");
    });

    window.localStorage.clear();
    unmount();
    render(
      <ThemeProvider defaultPreference="dark">
        <AuthProvider client={client} initialSession={signedInSession}>
          <UserSettingsPage initialSection="account" />
        </AuthProvider>
      </ThemeProvider>,
    );

    expect(await screen.findByDisplayValue("trunk")).toBeInTheDocument();
  });

  it("constrains single-column settings forms to max-w-xl while keeping lists fluid (#409)", async () => {
    renderUserSettings();

    const nameInput = await screen.findByLabelText("Name");
    expect(nameInput.closest("form")).toHaveClass("max-w-xl");

    const nav = screen.getAllByRole("navigation", { name: "User settings navigation" })[0]!;
    fireEvent.click(within(nav).getByRole("button", { name: "SSH and GPG keys" }));

    const sshTitleInput = await screen.findByLabelText("Key title");
    expect(sshTitleInput.closest("form")).toHaveClass("max-w-xl");

    const registeredKeyItem = await screen.findByText("MacBook Pro");
    expect(registeredKeyItem.closest(".max-w-xl")).toBeNull();
  });
});
