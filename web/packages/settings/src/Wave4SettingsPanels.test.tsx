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

function makeWave4Client() {
  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const url = String(input);
    const method = init?.method ?? "GET";

    if (url.startsWith("/api/v1/auth/ssh-keys")) {
      return new Response(JSON.stringify({ keys: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url.startsWith("/api/v1/webhooks/endpoints") && method === "GET") {
      return new Response(
        JSON.stringify({
          endpoints: [
            {
              endpoint_id: "wh-1",
              tenant_id: "default",
              repo_id: "platform",
              url: "https://hooks.acme.dev/events",
              events: ["push"],
              active: true,
              max_deliveries_per_second: 10,
              circuit_state: "closed",
              consecutive_failures: 0,
              created_at: "2026-11-27T00:00:00Z",
              updated_at: "2026-11-27T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/webhooks/endpoints" && method === "POST") {
      return new Response(
        JSON.stringify({
          endpoint: {
            endpoint_id: "wh-2",
            tenant_id: "default",
            repo_id: "platform",
            url: "https://hooks.acme.dev/ci",
            events: ["push", "pull_request.opened"],
            active: true,
            max_deliveries_per_second: 10,
            circuit_state: "closed",
            consecutive_failures: 0,
            created_at: "2026-11-27T00:00:00Z",
            updated_at: "2026-11-27T00:00:00Z",
          },
          signing_secret_once: "whsec_one_time_secret_123",
        }),
        { status: 201, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url.startsWith("/api/v1/webhooks/dlq") && method === "GET") {
      return new Response(
        JSON.stringify({
          entries: [
            {
              id: "dlq-1",
              tenant_id: "default",
              endpoint_id: "wh-1",
              delivery_id: "del-1",
              event_id: "ev-1",
              event_type: "pull_request.opened",
              failure_reason: "HTTP 502 Bad Gateway",
              attempt_count: 5,
              dead_lettered_at: "2026-11-27T10:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/webhooks/dlq/dlq-1/replay" && method === "POST") {
      return new Response(
        JSON.stringify({
          delivery_id: "del-2",
          status: "success",
          http_status_code: 200,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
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

    if (url === "/api/v1/auth/sso/providers" && method === "GET") {
      return new Response(JSON.stringify({ providers: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }

    if (url === "/api/v1/auth/sso/providers" && method === "PUT") {
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      return new Response(
        JSON.stringify({
          id: "idp-google-1",
          protocol: "oidc",
          display_name: body.display_name || "Google Workspace",
          issuer_url: body.issuer_url || "https://accounts.google.com",
          client_id: body.client_id,
          hosted_domain: body.hosted_domain,
          auto_provision: true,
          enabled: true,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/auth/scim/tokens" && method === "GET") {
      return new Response(
        JSON.stringify({
          tokens: [
            {
              id: "scim-existing",
              tenant_id: "default",
              name: "Existing Okta Sync",
              token_prefix: "strv_scim_init",
              created_at: "2026-11-26T00:00:00Z",
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }

    if (url === "/api/v1/auth/scim/tokens" && method === "POST") {
      return new Response(
        JSON.stringify({
          token: {
            id: "scim-1",
            tenant_id: "default",
            name: "Okta SCIM 2.0",
            token_prefix: "strv_scim_abc",
            created_at: "2026-11-27T00:00:00Z",
          },
          plaintext_secret: "strv_scim_abc_plaintext_once",
        }),
        { status: 201, headers: { "Content-Type": "application/json" } },
      );
    }

    return new Response("{}", { status: 404 });
  });

  const client = new StravinApiClient({ fetchImpl: fetchMock });
  client.setFallbackCsrfToken("csrf-tok");
  return { client, fetchMock };
}

describe("SettingsPage Wave 4 tabs (Webhooks DLQ, Notifications, Enterprise SSO & SCIM)", () => {
  it("manages webhook endpoints and replays DLQ failed deliveries", async () => {
    const { client, fetchMock } = makeWave4Client();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage repoId="platform" />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByRole("button", { name: /Webhooks & DLQ/i })[0]!);

    await waitFor(() => {
      expect(screen.getByText("https://hooks.acme.dev/events")).toBeInTheDocument();
      expect(screen.getByText("HTTP 502 Bad Gateway")).toBeInTheDocument();
    });

    const dlqCall = fetchMock.mock.calls.find(
      ([u, i]) => String(u).startsWith("/api/v1/webhooks/dlq") && (i?.method ?? "GET") === "GET",
    );
    expect(dlqCall?.[0]).toBe("/api/v1/webhooks/dlq?repo_id=platform");

    fireEvent.change(screen.getByLabelText("Payload HTTPS URL"), {
      target: { value: "https://hooks.acme.dev/ci" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add Webhook Endpoint" }));

    await waitFor(() => {
      expect(screen.getByTestId("webhook-secret-banner")).toHaveTextContent(
        "whsec_one_time_secret_123",
      );
    });

    fireEvent.click(screen.getByRole("button", { name: "Replay" }));
    await waitFor(() => {
      expect(screen.getByText(/Replayed DLQ entry dlq-1/)).toBeInTheDocument();
    });
  });

  it("updates notification channel toggles, quiet hours, and digest cadence", async () => {
    const { client, fetchMock } = makeWave4Client();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage repoId="platform" />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByRole("button", { name: /Notifications/i })[0]!);

    await waitFor(() => {
      expect(screen.getByLabelText("Slack notifications")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByLabelText("Slack notifications"));
    fireEvent.click(screen.getByLabelText("Enable quiet hours"));
    fireEvent.click(screen.getByLabelText("Delivery mode"));
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Daily digest" }));
    fireEvent.change(screen.getByLabelText("Timezone (IANA)"), {
      target: { value: "America/Los_Angeles" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save Notification Preferences" }));

    await waitFor(() => {
      expect(screen.getByText("Saved notification preferences.")).toBeInTheDocument();
    });

    const putCall = fetchMock.mock.calls.find(
      ([u, i]) => String(u) === "/api/v1/notify/preferences" && i?.method === "PUT",
    );
    expect(putCall).toBeTruthy();
    const sent = JSON.parse(String(putCall?.[1]?.body));
    expect(sent.channels.slack).toBe(true);
    expect(sent.digest_cadence).toBe("daily");
    expect(sent.quiet_hours.enabled).toBe(true);
    expect(sent.quiet_hours.timezone).toBe("America/Los_Angeles");
  });

  it("configures Google OIDC with Workspace hd domain and generates a SCIM 2.0 token", async () => {
    const { client, fetchMock } = makeWave4Client();
    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <SettingsPage repoId="platform" />
      </AuthProvider>,
    );

    fireEvent.click(screen.getAllByRole("button", { name: /Enterprise SSO & SCIM/i })[0]!);

    await waitFor(() => {
      expect(screen.getByLabelText("Client ID")).toBeInTheDocument();
      expect(screen.getByText("Existing Okta Sync")).toBeInTheDocument();
      expect(screen.getByText("strv_scim_init…")).toBeInTheDocument();
    });

    expect(
      fetchMock.mock.calls.some(
        ([u, i]) => String(u) === "/api/v1/auth/scim/tokens" && (i?.method ?? "GET") === "GET",
      ),
    ).toBe(true);

    fireEvent.change(screen.getByLabelText("Client ID"), {
      target: { value: "999.apps.googleusercontent.com" },
    });
    fireEvent.change(screen.getByLabelText(/Google Workspace Hosted Domain/i), {
      target: { value: "acme.com" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save SSO Provider" }));

    await waitFor(() => {
      expect(screen.getByText("hd: acme.com")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Generate SCIM Token" }));
    await waitFor(() => {
      expect(screen.getByTestId("scim-secret-banner")).toHaveTextContent(
        "strv_scim_abc_plaintext_once",
      );
    });
  });
});
