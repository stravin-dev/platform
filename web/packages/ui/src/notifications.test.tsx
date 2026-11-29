import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  AuthModal,
  AuthProvider,
  NotificationBell,
  StravinApiClient,
  type SessionUser,
} from "./index";

const signedInSession: SessionUser = {
  authenticated: true,
  session_id: "ses-1",
  tenant_id: "default",
  user_id: "usr-1",
  username: "alice",
  email: "alice@stravin.dev",
  role: "admin",
};

class MockEventSource {
  readonly url: string;
  private listeners = new Map<string, Set<EventListener>>();
  closed = false;

  constructor(url: string) {
    this.url = url;
  }

  addEventListener(type: string, listener: EventListener): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListener): void {
    this.listeners.get(type)?.delete(listener);
  }

  emit(type: string, data: unknown): void {
    const ev = new MessageEvent(type, { data: JSON.stringify(data) });
    for (const listener of this.listeners.get(type) ?? []) {
      listener(ev);
    }
  }

  close(): void {
    this.closed = true;
  }
}

describe("NotificationBell", () => {
  it("loads inbox, shows live SSE toast popups, and marks notifications read", async () => {
    let mockEs: MockEventSource | null = null;
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";

      if (url.startsWith("/api/v1/notify/inbox") && method === "GET") {
        return new Response(
          JSON.stringify({
            unread_count: 1,
            items: [
              {
                notification_id: "ntf-1",
                tenant_id: "default",
                principal_id: "usr-1",
                repo_id: "platform",
                event_id: "ev-1",
                thread_key: "pr-25",
                trigger_type: "review.requested",
                title: "Review requested on PR #25",
                body_snippet: "Please review Wave 4 UI changes.",
                state: "unread",
                created_at: "2026-11-27T12:00:00Z",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url.endsWith("/read") && method === "POST") {
        return new Response(
          JSON.stringify({ notification_id: "ntf-2", state: "read" }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url.endsWith("/mark-all-read") && method === "POST") {
        return new Response(JSON.stringify({ updated_count: 1 }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      return new Response("{}", { status: 404 });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    client.setFallbackCsrfToken("csrf-tok");

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <NotificationBell
          eventSourceFactory={(url) => {
            mockEs = new MockEventSource(url);
            return mockEs as unknown as EventSource;
          }}
        />
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("notification-unread-badge")).toHaveTextContent("1");
    });

    // Simulate incoming live SSE notification
    act(() => {
      mockEs?.emit("notification", {
        notification_id: "ntf-2",
        tenant_id: "default",
        principal_id: "usr-1",
        repo_id: "platform",
        event_id: "ev-2",
        thread_key: "gate-1",
        trigger_type: "gate.merged",
        title: "PR #25 merged by Gate",
        body_snippet: "Speculative batch passed.",
        state: "unread",
        created_at: "2026-11-27T12:05:00Z",
      });
    });

    expect(screen.getByTestId("notification-unread-badge")).toHaveTextContent("2");
    expect(screen.getByTestId("notification-toast-stack")).toHaveTextContent(
      "PR #25 merged by Gate",
    );

    // Click Mark read on toast
    fireEvent.click(screen.getByRole("button", { name: "Mark read" }));
    await waitFor(() => {
      expect(screen.getByTestId("notification-unread-badge")).toHaveTextContent("1");
    });

    // Open inbox dropdown and mark all read
    fireEvent.click(screen.getByRole("button", { name: /Notifications/i }));
    expect(screen.getByTestId("notification-inbox-dropdown")).toHaveTextContent(
      "Review requested on PR #25",
    );
    fireEvent.click(screen.getByRole("button", { name: "Mark all read" }));
    await waitFor(() => {
      expect(screen.queryByTestId("notification-unread-badge")).not.toBeInTheDocument();
    });
  });

  it("closes dropdown on outside click, focus blur, and Escape while keeping internal clicks open", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";

      if (url.startsWith("/api/v1/notify/inbox") && method === "GET") {
        return new Response(
          JSON.stringify({
            unread_count: 1,
            items: [
              {
                notification_id: "ntf-1",
                tenant_id: "default",
                principal_id: "usr-1",
                repo_id: "platform",
                event_id: "ev-1",
                thread_key: "pr-25",
                trigger_type: "review.requested",
                title: "Review requested on PR #25",
                body_snippet: "Please review Wave 4 UI changes.",
                state: "unread",
                created_at: "2026-11-27T12:00:00Z",
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }

      if (url.endsWith("/mark-all-read") && method === "POST") {
        return new Response(JSON.stringify({ updated_count: 1 }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      return new Response("{}", { status: 404 });
    });

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    client.setFallbackCsrfToken("csrf-tok");

    render(
      <AuthProvider client={client} initialSession={signedInSession}>
        <div>
          <NotificationBell
            eventSourceFactory={(url) =>
              new MockEventSource(url) as unknown as EventSource
            }
          />
          <button type="button">Outside button</button>
        </div>
      </AuthProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("notification-unread-badge")).toHaveTextContent("1");
    });

    const trigger = screen.getByRole("button", { name: /Notifications/i });
    const outside = screen.getByRole("button", { name: "Outside button" });

    // 1. Pressing Escape closes the dropdown and returns focus to the bell trigger
    fireEvent.click(trigger);
    expect(screen.getByTestId("notification-inbox-dropdown")).toBeInTheDocument();
    const markAllBeforeEscape = screen.getByRole("button", { name: "Mark all read" });
    markAllBeforeEscape.focus();
    expect(document.activeElement).toBe(markAllBeforeEscape);
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByTestId("notification-inbox-dropdown")).not.toBeInTheDocument();
    expect(document.activeElement).toBe(trigger);

    // 2. Clicking inside the dropdown does NOT prematurely close it
    fireEvent.click(trigger);
    const dropdown = screen.getByTestId("notification-inbox-dropdown");
    fireEvent.mouseDown(dropdown);
    expect(screen.getByTestId("notification-inbox-dropdown")).toBeInTheDocument();

    const markAllButton = screen.getByRole("button", { name: "Mark all read" });
    fireEvent.mouseDown(markAllButton);
    fireEvent.click(markAllButton);
    expect(screen.getByTestId("notification-inbox-dropdown")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByTestId("notification-unread-badge")).not.toBeInTheDocument();
    });

    // 3. Clicking outside (mousedown) closes the dropdown
    fireEvent.mouseDown(outside);
    expect(screen.queryByTestId("notification-inbox-dropdown")).not.toBeInTheDocument();

    // 4. Pointerdown outside closes the dropdown
    fireEvent.click(trigger);
    expect(screen.getByTestId("notification-inbox-dropdown")).toBeInTheDocument();
    fireEvent.pointerDown(outside);
    expect(screen.queryByTestId("notification-inbox-dropdown")).not.toBeInTheDocument();

    // 5. Moving focus outside the container (blur / Tab out) closes the dropdown
    fireEvent.click(trigger);
    expect(screen.getByTestId("notification-inbox-dropdown")).toBeInTheDocument();
    fireEvent.blur(trigger, { relatedTarget: outside });
    expect(screen.queryByTestId("notification-inbox-dropdown")).not.toBeInTheDocument();

    // 6. Window blur closes the dropdown
    fireEvent.click(trigger);
    expect(screen.getByTestId("notification-inbox-dropdown")).toBeInTheDocument();
    fireEvent.blur(window);
    expect(screen.queryByTestId("notification-inbox-dropdown")).not.toBeInTheDocument();
  });
});

describe("AuthModal SSO discovery", () => {
  it("renders Sign in with SSO / Google button when provider is configured", async () => {
    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url === "/api/v1/auth/sso/providers") {
        return new Response(
          JSON.stringify({
            providers: [
              {
                id: "idp-google",
                protocol: "oidc",
                display_name: "Google Workspace",
                issuer_url: "https://accounts.google.com",
                client_id: "abc.apps.googleusercontent.com",
                hosted_domain: "acme.com",
                auto_provision: true,
                enabled: true,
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
      <AuthModal
        open={true}
        mode="signin"
        client={client}
        onModeChange={vi.fn()}
        onClose={vi.fn()}
        onAuthenticated={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Sign in with Google Workspace" }),
      ).toBeInTheDocument();
    });
  });
});
