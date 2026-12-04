import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Avatar, AvatarUploader, isSafeAvatarSrc, MAX_AVATAR_BYTES } from "./Avatar";

describe("isSafeAvatarSrc", () => {
  it("allows relative avatar API paths and https URLs, and rejects blob/data/javascript/http", () => {
    expect(isSafeAvatarSrc("/api/v1/avatars/users/alice?v=1")).toBe("/api/v1/avatars/users/alice?v=1");
    expect(isSafeAvatarSrc("https://cdn.example.com/a.png")).toBe("https://cdn.example.com/a.png");

    expect(isSafeAvatarSrc("blob:https://example.com/1234")).toBeNull();
    expect(isSafeAvatarSrc("javascript:alert(1)")).toBeNull();
    expect(isSafeAvatarSrc("data:image/svg+xml,<svg/>")).toBeNull();
    expect(isSafeAvatarSrc("http://example.com/a.png")).toBeNull();
    expect(isSafeAvatarSrc("//evil.example/a.png")).toBeNull();
  });
});

describe("Avatar", () => {
  it("rejects unsafe blob/javascript src and falls back to initials when no seed is provided", () => {
    render(<Avatar kind="user" src="blob:https://example.com/1234" name="Alice Builder" size="md" />);
    const fallback = screen.getByRole("img", { name: "Alice Builder avatar" });
    expect(fallback.tagName).toBe("SPAN");
    expect(fallback).toHaveTextContent("AB");
  });

  it("renders user avatar as a circle (rounded-full) and falls back to initials on error", () => {
    render(<Avatar kind="user" seed="alice" name="Alice Builder" size="md" />);
    const img = screen.getByRole("img", { name: "Alice Builder avatar" });
    expect(img).toHaveAttribute("src", "/api/v1/avatars/users/alice");
    expect(img).toHaveAttribute("data-avatar-kind", "user");
    expect(img.className).toContain("rounded-full");

    fireEvent.error(img);
    const fallback = screen.getByRole("img", { name: "Alice Builder avatar" });
    expect(fallback.tagName).toBe("SPAN");
    expect(fallback).toHaveTextContent("AB");
    expect(fallback.className).toContain("rounded-full");
  });

  it("renders org avatar as a rounded square with URL-encoded nested full_path", () => {
    render(<Avatar kind="org" seed="hello/world" name="World Org" size="xl" />);
    const img = screen.getByRole("img", { name: "World Org avatar" });
    expect(img).toHaveAttribute("src", "/api/v1/avatars/orgs/hello%2Fworld");
    expect(img).toHaveAttribute("data-avatar-kind", "org");
    expect(img.className).toContain("rounded-lg");
    expect(img.className).not.toContain("rounded-full");
  });
});

describe("AvatarUploader", () => {
  it("rejects oversized (> 1 MB) and invalid MIME files client-side", async () => {
    const onUpload = vi.fn(async () => undefined);
    const onDelete = vi.fn(async () => undefined);

    render(
      <AvatarUploader
        kind="user"
        name="alice"
        seed="alice"
        avatarUrl="/api/v1/avatars/users/alice"
        onUpload={onUpload}
        onDelete={onDelete}
      />,
    );

    const input = screen.getByLabelText("Upload profile avatar");

    // Reject SVG
    const svgFile = new File(["<svg/>"], "evil.svg", { type: "image/svg+xml" });
    fireEvent.change(input, { target: { files: [svgFile] } });
    expect(await screen.findByRole("alert")).toHaveTextContent(/Unsupported file type/i);
    expect(onUpload).not.toHaveBeenCalled();

    // Reject > 1 MB PNG
    const bigPng = new File([new Uint8Array(MAX_AVATAR_BYTES + 1)], "huge.png", {
      type: "image/png",
    });
    fireEvent.change(input, { target: { files: [bigPng] } });
    expect(await screen.findByRole("alert")).toHaveTextContent(/1 MB or smaller/i);
    expect(onUpload).not.toHaveBeenCalled();
  });

  it("supports upload, replace, and delete flows for valid images", async () => {
    const onUpload = vi.fn(async () => undefined);
    const onDelete = vi.fn(async () => undefined);

    const { rerender } = render(
      <AvatarUploader
        kind="user"
        name="alice"
        seed="alice"
        avatarUrl="/api/v1/avatars/users/alice"
        onUpload={onUpload}
        onDelete={onDelete}
      />,
    );

    expect(screen.getByRole("button", { name: "Upload avatar" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove custom avatar" })).not.toBeInTheDocument();

    const validWebp = new File([new Uint8Array([1, 2, 3, 4])], "me.webp", {
      type: "image/webp",
    });
    const createObjectUrlSpy = vi.spyOn(URL, "createObjectURL");
    fireEvent.change(screen.getByLabelText("Upload profile avatar"), {
      target: { files: [validWebp] },
    });
    expect(createObjectUrlSpy).not.toHaveBeenCalled();
    expect(screen.getByRole("img", { name: "alice avatar preview" })).toHaveAttribute(
      "src",
      "/api/v1/avatars/users/alice",
    );
    createObjectUrlSpy.mockRestore();
    await waitFor(() => expect(onUpload).toHaveBeenCalledWith(validWebp));
    expect(await screen.findByRole("status")).toHaveTextContent("Avatar updated.");

    rerender(
      <AvatarUploader
        kind="user"
        name="alice"
        seed="alice"
        avatarUrl="/api/v1/avatars/users/alice?v=abc123"
        onUpload={onUpload}
        onDelete={onDelete}
      />,
    );
    expect(screen.getByRole("button", { name: "Replace avatar" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Remove custom avatar" }));
    await waitFor(() => expect(onDelete).toHaveBeenCalledTimes(1));
  });
});
