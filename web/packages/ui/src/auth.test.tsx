import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import {
  AuthModal,
  AuthProvider,
  SSO_RETURN_TO_STORAGE_KEY,
  consumeSSOReturnTo,
  persistSSOReturnTo,
  sanitizeReturnTo,
  useAuth,
} from "./auth";
import type { SSOProvider, StravinApiClient } from "./api";

function makeStubClient(
  loginReject?: Error,
  ssoProviders: SSOProvider[] = [],
): StravinApiClient {
  return {
    getMe: vi.fn().mockResolvedValue({ authenticated: true, username: "alice" }),
    logout: vi.fn().mockResolvedValue({ revoked: true }),
    listSSOProviders: vi.fn().mockResolvedValue(ssoProviders),
    beginSSOLogin: vi.fn().mockResolvedValue({
      authorization_url: "https://idp.example.test/authorize?state=abc",
      state: "abc",
    }),
    loginWithPassword: loginReject
      ? vi.fn().mockRejectedValue(loginReject)
      : vi.fn().mockResolvedValue(undefined),
    createPrincipal: vi.fn().mockResolvedValue(undefined),
  } as unknown as StravinApiClient;
}

afterEach(() => {
  cleanup();
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/");
  vi.restoreAllMocks();
});

describe("AuthModal semantic theme tokens", () => {
  it("uses semantic theme tokens on dialog, heading, code, mode toggle, and inputs", () => {
    const { container, rerender } = render(
      <AuthModal
        open={true}
        mode="signin"
        client={makeStubClient()}
        onModeChange={() => {}}
        onClose={() => {}}
        onAuthenticated={() => {}}
      />,
    );

    const dialog = container.querySelector("dialog");
    expect(dialog).toHaveClass("bg-surface", "border-border-subtle", "text-text-primary");
    expect(dialog).not.toHaveClass("bg-slate-900", "border-slate-800");

    const heading = screen.getByRole("heading", { name: "Sign in to Stravin" });
    expect(heading).toHaveClass("text-text-primary");
    expect(heading).not.toHaveClass("text-limestone-50");

    const code = screen.getByText("stravin-auth");
    expect(code).toHaveClass("text-link");
    expect(code).not.toHaveClass("text-glacier-mint");

    const modeGroup = screen.getByRole("group", { name: "Authentication mode" });
    expect(modeGroup).toHaveClass("bg-canvas", "border-border-subtle");
    expect(modeGroup).not.toHaveClass("bg-basalt-950", "border-slate-800");

    const signInBtn = screen.getByRole("button", { name: "Sign In" });
    expect(signInBtn).toHaveClass("bg-surface", "border-border-subtle", "text-text-primary");
    expect(signInBtn).not.toHaveClass("bg-slate-800", "border-slate-800", "text-limestone-50");

    const signUpBtn = screen.getByRole("button", { name: "Sign Up" });
    expect(signUpBtn).toHaveClass("border-transparent", "text-text-muted");

    rerender(
      <AuthModal
        open={true}
        mode="signup"
        client={makeStubClient()}
        onModeChange={() => {}}
        onClose={() => {}}
        onAuthenticated={() => {}}
      />,
    );

    const inputs = [
      screen.getByLabelText("Username"),
      screen.getByLabelText("Email"),
      screen.getByLabelText("Password (Argon2id)"),
    ];
    for (const input of inputs) {
      expect(input).toHaveClass(
        "bg-canvas",
        "border-border-subtle",
        "text-text-primary",
        "focus:border-link",
        "focus:ring-link",
      );
      expect(input).not.toHaveClass("bg-basalt-950", "border-slate-800");
    }
  });

  it("renders error alert with semantic accent tokens", async () => {
    render(
      <AuthModal
        open={true}
        mode="signin"
        client={makeStubClient(new Error("Invalid credentials"))}
        onModeChange={() => {}}
        onClose={() => {}}
        onAuthenticated={() => {}}
      />,
    );

    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password123" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent("Invalid credentials");
      expect(alert).toHaveClass("border-danger-fg/40", "bg-danger-subtle", "text-danger-fg");
      expect(alert).not.toHaveClass("text-rivet-terracotta");
    });
  });
});

describe("sanitizeReturnTo and sign-in returnTo preservation (#465)", () => {
  it("allows safe same-origin relative paths and preserves query + hash", () => {
    expect(sanitizeReturnTo("/")).toBe("/");
    expect(sanitizeReturnTo("/acme/widget")).toBe("/acme/widget");
    expect(sanitizeReturnTo("/acme/widget/pulls?state=open#top")).toBe(
      "/acme/widget/pulls?state=open#top",
    );
    expect(sanitizeReturnTo("  /acme/widget?tab=code#readme  ")).toBe(
      "/acme/widget?tab=code#readme",
    );
  });

  it("rejects empty, open-redirect, control-char, and auth callback targets", () => {
    expect(sanitizeReturnTo(undefined)).toBeUndefined();
    expect(sanitizeReturnTo("")).toBeUndefined();
    expect(sanitizeReturnTo("   ")).toBeUndefined();
    expect(sanitizeReturnTo("//evil.com")).toBeUndefined();
    expect(sanitizeReturnTo("//evil.com/path")).toBeUndefined();
    expect(sanitizeReturnTo("/\\evil.com")).toBeUndefined();
    expect(sanitizeReturnTo("https://evil.com/acme")).toBeUndefined();
    expect(sanitizeReturnTo("javascript:alert(1)")).toBeUndefined();
    expect(sanitizeReturnTo("acme/widget")).toBeUndefined();
    expect(sanitizeReturnTo("/acme\nLocation: https://evil.com")).toBeUndefined();
    expect(sanitizeReturnTo("/acme\r\nfoo")).toBeUndefined();
    expect(sanitizeReturnTo("/acme\tbar")).toBeUndefined();
    expect(sanitizeReturnTo("/auth/sso/callback")).toBeUndefined();
    expect(sanitizeReturnTo("/auth/sso/callback/")).toBeUndefined();
    expect(sanitizeReturnTo("/auth/sso/callback?code=123&state=xyz")).toBeUndefined();
    expect(sanitizeReturnTo("/auth/sso/callback/extra")).toBeUndefined();
    expect(sanitizeReturnTo("/acme/../auth/sso/callback")).toBeUndefined();
  });

  it("captures current pathname + search + hash when openAuthModal has no explicit returnTo", async () => {
    window.history.replaceState(null, "", "/acme/widget/pulls?state=open#top");
    const onAuthSuccess = vi.fn();

    function Trigger() {
      const { openAuthModal } = useAuth();
      return (
        <button type="button" onClick={() => openAuthModal("signin")}>
          Trigger sign in
        </button>
      );
    }

    render(
      <AuthProvider
        client={makeStubClient()}
        initialSession={{ authenticated: false }}
        onAuthSuccess={onAuthSuccess}
      >
        <Trigger />
      </AuthProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Trigger sign in" }));
    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password1234" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      expect(onAuthSuccess).toHaveBeenCalledWith("/acme/widget/pulls?state=open#top");
    });
  });

  it("prefers explicit returnTo over current route and rejects unsafe explicit returnTo", async () => {
    window.history.replaceState(null, "", "/acme/widget");
    const onAuthSuccess = vi.fn();

    function Triggers() {
      const { openAuthModal } = useAuth();
      return (
        <div>
          <button
            type="button"
            onClick={() => openAuthModal("signin", { returnTo: "/settings?tab=keys#ssh" })}
          >
            Explicit valid
          </button>
          <button
            type="button"
            onClick={() => openAuthModal("signin", { returnTo: "//evil.com" })}
          >
            Explicit unsafe
          </button>
        </div>
      );
    }

    render(
      <AuthProvider
        client={makeStubClient()}
        initialSession={{ authenticated: false }}
        onAuthSuccess={onAuthSuccess}
      >
        <Triggers />
      </AuthProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Explicit valid" }));
    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password1234" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      expect(onAuthSuccess).toHaveBeenCalledWith("/settings?tab=keys#ssh");
    });

    onAuthSuccess.mockClear();

    fireEvent.click(screen.getByRole("button", { name: "Explicit unsafe" }));
    fireEvent.change(screen.getByLabelText("Username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByLabelText("Password (Argon2id)"), {
      target: { value: "password1234" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Sign in with password" }));

    await waitFor(() => {
      expect(onAuthSuccess).toHaveBeenCalledWith(undefined);
    });
  });

  it("persists sanitized returnTo to sessionStorage before SSO redirect and consumes/clears it", async () => {
    window.history.replaceState(null, "", "/acme/widget/pulls?state=open#top");
    const provider: SSOProvider = {
      id: "sso-okta",
      tenant_id: "default",
      protocol: "oidc",
      display_name: "Okta",
      client_id: "okta-client-1",
      auto_provision: true,
      enabled: true,
    };
    const client = makeStubClient(undefined, [provider]);

    function Trigger() {
      const { openAuthModal } = useAuth();
      return (
        <button type="button" onClick={() => openAuthModal("signin")}>
          Open SSO
        </button>
      );
    }

    render(
      <AuthProvider client={client} initialSession={{ authenticated: false }}>
        <Trigger />
      </AuthProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Open SSO" }));
    const ssoBtn = await screen.findByRole("button", { name: "Sign in with Okta" });
    fireEvent.click(ssoBtn);

    await waitFor(() => {
      expect(client.beginSSOLogin).toHaveBeenCalledWith(
        "sso-okta",
        `${window.location.origin}/auth/sso/callback`,
      );
      expect(window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY)).toBe(
        "/acme/widget/pulls?state=open#top",
      );
    });

    expect(consumeSSOReturnTo()).toBe("/acme/widget/pulls?state=open#top");
    expect(window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY)).toBeNull();
    expect(consumeSSOReturnTo()).toBe("/");

    // Unsafe stored values fall back to "/" and are cleared
    window.sessionStorage.setItem(SSO_RETURN_TO_STORAGE_KEY, "//evil.com");
    expect(consumeSSOReturnTo()).toBe("/");
    expect(window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY)).toBeNull();

    persistSSOReturnTo("/auth/sso/callback?code=1");
    expect(window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY)).toBeNull();
  });
});
