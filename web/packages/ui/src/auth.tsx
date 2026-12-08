import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import {
  ApiError,
  apiClient,
  type SSOProvider,
  type SessionUser,
  type StravinApiClient,
} from "./api";
import { AlertBanner } from "./AlertBanner";
import { Button, StravinMark } from "./components";
import { ModalDialog } from "./ModalDialog";
import { isWebAuthnSupported, runPasskeyLogin } from "./webauthn";

export interface OpenAuthModalOptions {
  returnTo?: string;
}

export interface AuthContextValue {
  session: SessionUser;
  loading: boolean;
  error: string | null;
  client: StravinApiClient;
  refresh: () => Promise<void>;
  signOut: () => Promise<void>;
  openAuthModal: (mode?: "signin" | "signup", opts?: OpenAuthModalOptions) => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export interface AuthProviderProps {
  client?: StravinApiClient;
  initialSession?: SessionUser;
  onAuthSuccess?: (returnTo?: string) => void;
  children: ReactNode;
}

const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;
const SANITIZE_BASE_ORIGIN = "https://stravin.invalid";
export const SSO_CALLBACK_PATH = "/auth/sso/callback";
export const SSO_RETURN_TO_STORAGE_KEY = "stravin.auth.sso_return_to";

export function sanitizeReturnTo(raw?: string): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  if (!trimmed.startsWith("/") || trimmed.startsWith("//")) {
    return undefined;
  }
  if (trimmed.includes("\\") || CONTROL_CHAR_RE.test(trimmed)) {
    return undefined;
  }
  try {
    const parsed = new URL(trimmed, SANITIZE_BASE_ORIGIN);
    if (parsed.origin !== SANITIZE_BASE_ORIGIN) {
      return undefined;
    }
    const normalizedPath = parsed.pathname.replace(/\/+$/, "") || "/";
    if (
      normalizedPath === SSO_CALLBACK_PATH ||
      normalizedPath.startsWith(`${SSO_CALLBACK_PATH}/`)
    ) {
      return undefined;
    }
  } catch {
    return undefined;
  }
  return trimmed;
}

function captureCurrentLocation(): string | undefined {
  if (typeof window === "undefined") return undefined;
  return sanitizeReturnTo(
    `${window.location.pathname}${window.location.search}${window.location.hash}`,
  );
}

export function persistSSOReturnTo(returnTo?: string): void {
  if (typeof window === "undefined") return;
  try {
    const safe = sanitizeReturnTo(returnTo);
    if (safe) {
      window.sessionStorage.setItem(SSO_RETURN_TO_STORAGE_KEY, safe);
    } else {
      window.sessionStorage.removeItem(SSO_RETURN_TO_STORAGE_KEY);
    }
  } catch {
    // Ignore storage access errors in restricted browsing contexts.
  }
}

export function consumeSSOReturnTo(): string {
  if (typeof window === "undefined") return "/";
  try {
    const raw = window.sessionStorage.getItem(SSO_RETURN_TO_STORAGE_KEY);
    window.sessionStorage.removeItem(SSO_RETURN_TO_STORAGE_KEY);
    return sanitizeReturnTo(raw ?? undefined) ?? "/";
  } catch {
    return "/";
  }
}

export function AuthProvider({
  client = apiClient,
  initialSession,
  onAuthSuccess,
  children,
}: AuthProviderProps) {
  const [session, setSession] = useState<SessionUser>(
    initialSession ?? { authenticated: false },
  );
  const [loading, setLoading] = useState(!initialSession);
  const [error, setError] = useState<string | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [modalMode, setModalMode] = useState<"signin" | "signup">("signin");
  const [pendingReturnTo, setPendingReturnTo] = useState<string | undefined>(undefined);
  const pendingReturnToRef = useRef<string | undefined>(undefined);

  const refresh = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const me = await client.getMe();
      setSession(me);
    } catch (err) {
      setSession({ authenticated: false });
      setError(err instanceof Error ? err.message : "Failed to load session");
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    if (initialSession) return;
    void refresh();
  }, [initialSession, refresh]);

  const signOut = useCallback(async () => {
    await client.logout();
    setSession({ authenticated: false });
  }, [client]);

  const openAuthModal = useCallback(
    (mode: "signin" | "signup" = "signin", opts?: OpenAuthModalOptions) => {
      const resolved =
        opts?.returnTo !== undefined
          ? sanitizeReturnTo(opts.returnTo)
          : captureCurrentLocation();
      pendingReturnToRef.current = resolved;
      setPendingReturnTo(resolved);
      setModalMode(mode);
      setModalOpen(true);
    },
    [],
  );

  return (
    <AuthContext.Provider
      value={{
        session,
        loading,
        error,
        client,
        refresh,
        signOut,
        openAuthModal,
      }}
    >
      {children}
      <AuthModal
        open={modalOpen}
        mode={modalMode}
        client={client}
        returnTo={pendingReturnTo ?? "/"}
        onModeChange={setModalMode}
        onClose={() => {
          pendingReturnToRef.current = undefined;
          setPendingReturnTo(undefined);
          setModalOpen(false);
        }}
        onAuthenticated={async () => {
          const returnTo = pendingReturnToRef.current;
          pendingReturnToRef.current = undefined;
          setPendingReturnTo(undefined);
          setModalOpen(false);
          await refresh();
          onAuthSuccess?.(returnTo);
        }}
      />
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthProvider");
  }
  return ctx;
}

export function useOptionalAuth(): AuthContextValue | null {
  return useContext(AuthContext);
}

export interface AuthModalProps {
  open: boolean;
  mode: "signin" | "signup";
  client?: StravinApiClient;
  returnTo?: string;
  onModeChange: (mode: "signin" | "signup") => void;
  onClose: () => void;
  onAuthenticated: () => Promise<void> | void;
}

const AUTH_INPUT_CLASS =
  "mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary placeholder:text-text-muted/70 outline-none focus:border-link focus:ring-1 focus:ring-link";

export function AuthModal({
  open,
  mode,
  client = apiClient,
  returnTo,
  onModeChange,
  onClose,
  onAuthenticated,
}: AuthModalProps) {
  const [username, setUsername] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [ssoProviders, setSsoProviders] = useState<SSOProvider[]>([]);

  useEffect(() => {
    if (!open || mode !== "signin") return;
    let active = true;
    client
      .listSSOProviders()
      .then((list) => {
        if (active) setSsoProviders(list.filter((p) => p.enabled));
      })
      .catch(() => {
        if (active) setSsoProviders([]);
      });
    return () => {
      active = false;
    };
  }, [client, mode, open]);

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      if (mode === "signup") {
        await client.createPrincipal({ username, email, password });
      }
      await client.loginWithPassword({ username, password });
      setPassword("");
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : err instanceof Error ? err.message : "Authentication failed");
    } finally {
      setSubmitting(false);
    }
  };

  const handlePasskeySignIn = async () => {
    setError(null);
    setSubmitting(true);
    try {
      await runPasskeyLogin(client, username.trim() || undefined);
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Passkey sign-in failed");
    } finally {
      setSubmitting(false);
    }
  };

  const handleSSOSignIn = async (provider: SSOProvider) => {
    setError(null);
    setSubmitting(true);
    try {
      const res = await client.beginSSOLogin(
        provider.id,
        typeof window !== "undefined" ? `${window.location.origin}${SSO_CALLBACK_PATH}` : undefined,
      );
      if (res.authorization_url && typeof window !== "undefined") {
        const ssoReturnTo =
          returnTo !== undefined ? sanitizeReturnTo(returnTo) : captureCurrentLocation();
        persistSSOReturnTo(ssoReturnTo ?? "/");
        window.location.assign(res.authorization_url);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "SSO sign-in failed");
      setSubmitting(false);
    }
  };

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      size="sm"
      closeLabel="Close sign in dialog"
      titleIcon={<StravinMark className="h-6 w-6 shrink-0" />}
      title={mode === "signin" ? "Sign in to Stravin" : "Create Stravin account"}
    >
        <p className="text-xs text-text-muted">
          Cookie-terminated BFF session backed by <code className="font-mono text-link">stravin-auth</code>.
        </p>

        <div
          role="group"
          aria-label="Authentication mode"
          className="mt-4 grid grid-cols-2 gap-1 rounded-lg border border-border-subtle bg-canvas p-1 text-xs"
        >
          <button
            type="button"
            aria-pressed={mode === "signin"}
            onClick={() => {
              setError(null);
              onModeChange("signin");
            }}
            className={`cursor-pointer rounded-md py-1.5 font-medium transition-colors ${
              mode === "signin"
                ? "border border-border-subtle bg-surface text-text-primary shadow-sm"
                : "border border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Sign In
          </button>
          <button
            type="button"
            aria-pressed={mode === "signup"}
            onClick={() => {
              setError(null);
              onModeChange("signup");
            }}
            className={`cursor-pointer rounded-md py-1.5 font-medium transition-colors ${
              mode === "signup"
                ? "border border-border-subtle bg-surface text-text-primary shadow-sm"
                : "border border-transparent text-text-muted hover:text-text-primary"
            }`}
          >
            Sign Up
          </button>
        </div>

        <form onSubmit={handleSubmit} className="mt-4 space-y-3">
          <div>
            <label htmlFor="auth-username" className="block text-xs font-medium text-text-muted">
              Username
            </label>
            <input
              id="auth-username"
              name="username"
              type="text"
              required
              autoComplete="username webauthn"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder="alice"
              className={AUTH_INPUT_CLASS}
            />
          </div>

          {mode === "signup" && (
            <div>
              <label htmlFor="auth-email" className="block text-xs font-medium text-text-muted">
                Email
              </label>
              <input
                id="auth-email"
                name="email"
                type="email"
                required
                autoComplete="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder="alice@stravin.dev"
                className={AUTH_INPUT_CLASS}
              />
            </div>
          )}

          <div>
            <label htmlFor="auth-password" className="block text-xs font-medium text-text-muted">
              Password (Argon2id)
            </label>
            <input
              id="auth-password"
              name="password"
              type="password"
              required
              minLength={8}
              autoComplete={mode === "signin" ? "current-password" : "new-password"}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className={AUTH_INPUT_CLASS}
            />
          </div>

          {error && <AlertBanner variant="error">{error}</AlertBanner>}

          <Button type="submit" variant="primary" disabled={submitting} className="w-full">
            {submitting
              ? "Working…"
              : mode === "signin"
                ? "Sign in with password"
                : "Create account & sign in"}
          </Button>
        </form>

        {mode === "signin" && (
          <div className="mt-4 space-y-2 border-t border-border-subtle pt-4">
            <Button
              variant="secondary"
              disabled={submitting || !isWebAuthnSupported()}
              onClick={handlePasskeySignIn}
              className="w-full"
            >
              Sign in with Passkey (WebAuthn)
            </Button>
            {ssoProviders.map((provider) => (
              <Button
                key={provider.id}
                variant="ghost"
                disabled={submitting}
                onClick={() => void handleSSOSignIn(provider)}
                className="w-full"
              >
                Sign in with {provider.display_name || "SSO / Google"}
              </Button>
            ))}
          </div>
        )}
    </ModalDialog>
  );
}
