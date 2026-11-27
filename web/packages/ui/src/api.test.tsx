import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import {
  CSRF_COOKIE_NAME,
  CSRF_HEADER_NAME,
  StravinApiClient,
  VerifiedBadge,
  readCsrfCookie,
} from "./index";

describe("readCsrfCookie", () => {
  it("extracts stravin_csrf from a cookie string", () => {
    expect(readCsrfCookie(`foo=bar; ${CSRF_COOKIE_NAME}=tok_abc123; baz=qux`)).toBe(
      "tok_abc123",
    );
  });

  it("returns empty string when missing", () => {
    expect(readCsrfCookie("other=1")).toBe("");
  });
});

describe("StravinApiClient CSRF and credentials", () => {
  it("attaches credentials: include and X-CSRF-Token on mutating requests", async () => {
    document.cookie = `${CSRF_COOKIE_NAME}=csrf_live_999; path=/`;

    const fetchMock = vi.fn<typeof fetch>(async () =>
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const client = new StravinApiClient({ fetchImpl: fetchMock });

    await client.request("/api/v1/review/repos/platform/pulls", {
      method: "POST",
      body: { title: "Test PR" },
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [, init] = fetchMock.mock.calls[0]!;
    expect(init?.credentials).toBe("include");
    expect((init?.headers as Record<string, string>)[CSRF_HEADER_NAME]).toBe(
      "csrf_live_999",
    );
  });

  it("does not attach X-CSRF-Token on GET requests", async () => {
    document.cookie = `${CSRF_COOKIE_NAME}=csrf_live_999; path=/`;

    const fetchMock = vi.fn<typeof fetch>(async () =>
      new Response(JSON.stringify({ pull_requests: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    const client = new StravinApiClient({ fetchImpl: fetchMock });
    await client.listPullRequests("platform", "OPEN");

    const [, init] = fetchMock.mock.calls[0]!;
    expect(init?.credentials).toBe("include");
    expect((init?.headers as Record<string, string>)[CSRF_HEADER_NAME]).toBeUndefined();
  });
});

describe("VerifiedBadge", () => {
  it("renders Verified status with key fingerprint and signer tooltip", () => {
    render(
      <VerifiedBadge
        status="VERIFIED"
        keyFingerprint="SHA256:abcdef1234567890"
        signerEmail="alice@stravin.dev"
      />,
    );

    const badge = screen.getByText("Verified").closest("[title]");
    expect(badge).toBeInTheDocument();
    expect(badge?.getAttribute("title")).toContain("SHA256:abcdef1234567890");
    expect(badge?.getAttribute("title")).toContain("alice@stravin.dev");
  });

  it("renders Invalid Sig for INVALID_SIGNATURE", () => {
    render(<VerifiedBadge status="INVALID_SIGNATURE" />);
    expect(screen.getByText("Invalid Sig")).toBeInTheDocument();
  });
});
