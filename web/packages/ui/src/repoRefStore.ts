import { useSyncExternalStore } from "react";
import { shortenRefName } from "./refUrl";

export const REPO_REF_STORAGE_KEY = "stravin:repo-selected-refs:v1";

const memoryStore = new Map<string, string>();
const listeners = new Set<() => void>();
let hydrated = false;

function repoStorageKey(org: string, repo: string): string {
  return `${org.trim()}/${repo.trim()}`;
}

function hydrateFromSessionStorage(): void {
  if (hydrated) return;
  hydrated = true;
  if (typeof window === "undefined") return;
  try {
    const raw = window.sessionStorage.getItem(REPO_REF_STORAGE_KEY);
    if (!raw) return;
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return;
    for (const [key, value] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof value === "string") {
        const short = shortenRefName(value);
        if (key && short) {
          memoryStore.set(key, short);
        }
      }
    }
  } catch {
    // Ignore storage read or parse errors in restricted environments.
  }
}

function flushToSessionStorage(): void {
  if (typeof window === "undefined") return;
  try {
    if (memoryStore.size === 0) {
      window.sessionStorage.removeItem(REPO_REF_STORAGE_KEY);
      return;
    }
    const obj: Record<string, string> = {};
    for (const [key, value] of memoryStore.entries()) {
      obj[key] = value;
    }
    window.sessionStorage.setItem(REPO_REF_STORAGE_KEY, JSON.stringify(obj));
  } catch {
    // Ignore storage quota or security errors.
  }
}

function notifyListeners(): void {
  for (const listener of listeners) {
    listener();
  }
}

export function getPersistedRepoRef(org: string, repo: string): string | undefined {
  if (!org.trim() || !repo.trim()) return undefined;
  hydrateFromSessionStorage();
  return memoryStore.get(repoStorageKey(org, repo));
}

export function setPersistedRepoRef(
  org: string,
  repo: string,
  ref: string,
  defaultBranch?: string,
): void {
  if (!org.trim() || !repo.trim()) return;
  hydrateFromSessionStorage();
  const key = repoStorageKey(org, repo);
  const shortRef = shortenRefName(ref);
  const shortDefault = defaultBranch ? shortenRefName(defaultBranch) : "";

  if (!shortRef || (shortDefault && shortRef === shortDefault)) {
    if (memoryStore.delete(key)) {
      flushToSessionStorage();
      notifyListeners();
    }
    return;
  }

  if (memoryStore.get(key) === shortRef) return;
  memoryStore.set(key, shortRef);
  flushToSessionStorage();
  notifyListeners();
}

export function clearPersistedRepoRef(org: string, repo: string): void {
  if (!org.trim() || !repo.trim()) return;
  hydrateFromSessionStorage();
  const key = repoStorageKey(org, repo);
  if (memoryStore.delete(key)) {
    flushToSessionStorage();
    notifyListeners();
  }
}

export function clearPersistedRepoRefs(): void {
  memoryStore.clear();
  hydrated = false;
  if (typeof window !== "undefined") {
    try {
      window.sessionStorage.removeItem(REPO_REF_STORAGE_KEY);
    } catch {
      // Ignore storage errors.
    }
  }
  notifyListeners();
}

export function subscribePersistedRepoRefs(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function usePersistedRepoRef(
  org: string | null | undefined,
  repo: string | null | undefined,
): string | undefined {
  return useSyncExternalStore(
    subscribePersistedRepoRefs,
    () => (org && repo ? getPersistedRepoRef(org, repo) : undefined),
    () => undefined,
  );
}
