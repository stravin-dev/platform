import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { AuthModal } from "./auth";
import type { StravinApiClient } from "./api";

function makeStubClient(loginReject?: Error): StravinApiClient {
  return {
    listSSOProviders: vi.fn().mockResolvedValue([]),
    loginWithPassword: loginReject
      ? vi.fn().mockRejectedValue(loginReject)
      : vi.fn().mockResolvedValue(undefined),
    createPrincipal: vi.fn().mockResolvedValue(undefined),
  } as unknown as StravinApiClient;
}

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
      expect(alert).toHaveClass("border-accent-fg/40", "bg-accent-fg-subtle", "text-accent-fg");
      expect(alert).not.toHaveClass("text-rivet-terracotta");
    });
  });
});
