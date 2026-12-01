import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { act, render, screen } from "@testing-library/react";
import {
  REPO_REF_STORAGE_KEY,
  buildCommitsPath,
  clearPersistedRepoRef,
  clearPersistedRepoRefs,
  getPersistedRepoRef,
  setPersistedRepoRef,
  usePersistedRepoRef,
} from "./index";

function RefDisplay({ org, repo }: { org: string; repo: string }) {
  const ref = usePersistedRepoRef(org, repo);
  return <div data-testid="persisted-ref">{ref ?? "(none)"}</div>;
}

describe("repoRefStore (#240)", () => {
  beforeEach(() => {
    clearPersistedRepoRefs();
    window.sessionStorage.clear();
  });

  afterEach(() => {
    clearPersistedRepoRefs();
    window.sessionStorage.clear();
  });

  it("persists and normalizes per-repo refs in sessionStorage without cross-repo leakage", () => {
    setPersistedRepoRef("acme", "widgets", "refs/heads/feat/lsm-pack", "main");
    setPersistedRepoRef("acme/eng", "ledger", "refs/tags/v1.2.0", "main");

    expect(getPersistedRepoRef("acme", "widgets")).toBe("feat/lsm-pack");
    expect(getPersistedRepoRef("acme/eng", "ledger")).toBe("v1.2.0");
    expect(getPersistedRepoRef("acme", "other")).toBeUndefined();

    const stored = JSON.parse(window.sessionStorage.getItem(REPO_REF_STORAGE_KEY) ?? "{}");
    expect(stored).toEqual({
      "acme/widgets": "feat/lsm-pack",
      "acme/eng/ledger": "v1.2.0",
    });
  });

  it("clears persisted ref when selecting the default branch or calling clearPersistedRepoRef", () => {
    setPersistedRepoRef("acme", "widgets", "dev", "main");
    expect(getPersistedRepoRef("acme", "widgets")).toBe("dev");

    setPersistedRepoRef("acme", "widgets", "refs/heads/main", "main");
    expect(getPersistedRepoRef("acme", "widgets")).toBeUndefined();

    setPersistedRepoRef("acme", "widgets", "release/v2", "main");
    clearPersistedRepoRef("acme", "widgets");
    expect(getPersistedRepoRef("acme", "widgets")).toBeUndefined();
  });

  it("notifies usePersistedRepoRef subscribers immediately on updates", () => {
    render(<RefDisplay org="acme" repo="widgets" />);
    expect(screen.getByTestId("persisted-ref")).toHaveTextContent("(none)");

    act(() => {
      setPersistedRepoRef("acme", "widgets", "feat/branch-persist", "main");
    });
    expect(screen.getByTestId("persisted-ref")).toHaveTextContent("feat/branch-persist");

    act(() => {
      setPersistedRepoRef("acme", "widgets", "main", "main");
    });
    expect(screen.getByTestId("persisted-ref")).toHaveTextContent("(none)");
  });

  it("builds commits URLs preserving slashes and nested-org separators", () => {
    expect(buildCommitsPath("acme", "widgets")).toBe("/acme/widgets/commits");
    expect(buildCommitsPath("acme", "widgets", "main")).toBe("/acme/widgets/commits/main");
    expect(buildCommitsPath("acme", "widgets", "refs/heads/feat/lsm-pack")).toBe(
      "/acme/widgets/commits/feat/lsm-pack",
    );
    expect(buildCommitsPath("acme/eng", "ledger", "feat/lsm-pack")).toBe(
      "/acme/eng/ledger/-/commits/feat/lsm-pack",
    );
  });
});
