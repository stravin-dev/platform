import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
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
import { Button, StravinMark } from "./components";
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

function sanitizeReturnTo(raw?: string): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed.startsWith("/") || trimmed.startsWith("//")) {
    return undefined;
  }
  return trimmed;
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
      pendingReturnToRef.current = sanitizeReturnTo(opts?.returnTo);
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
        onModeChange={setModalMode}
        onClose={() => {
          pendingReturnToRef.current = undefined;
          setModalOpen(false);
        }}
        onAuthenticated={async () => {
          const returnTo = pendingReturnToRef.current;
          pendingReturnToRef.current = undefined;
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
  onModeChange,
  onClose,
  onAuthenticated,
}: AuthModalProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const headingId = useId();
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

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) {
      if (typeof dialog.showModal === "function") {
        dialog.showModal();
      } else {
        dialog.setAttribute("open", "");
      }
    } else if (!open && dialog.open) {
      if (typeof dialog.close === "function") {
        dialog.close();
      } else {
        dialog.removeAttribute("open");
      }
    }
  }, [open]);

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
        typeof window !== "undefined" ? `${window.location.origin}/auth/sso/callback` : undefined,
      );
      if (res.authorization_url && typeof window !== "undefined") {
        window.location.assign(res.authorization_url);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "SSO sign-in failed");
      setSubmitting(false);
    }
  };

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={headingId}
      onClose={onClose}
      onClick={(event) => {
        if (event.target === dialogRef.current) {
          onClose();
        }
      }}
      className="m-auto w-[min(26rem,92vw)] max-w-md rounded-xl border border-border-subtle bg-surface p-0 text-text-primary shadow-2xl"
    >
      <div className="p-6">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <StravinMark className="h-6 w-6 shrink-0" />
            <h1 id={headingId} className="font-display text-lg font-semibold text-text-primary">
              {mode === "signin" ? "Sign in to Stravin" : "Create Stravin account"}
            </h1>
          </div>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label="Close sign in dialog">
            Close
          </Button>
        </div>

        <p className="mt-1.5 text-xs text-text-muted">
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

          {error && (
            <p role="alert" className="rounded-md border border-accent-fg/40 bg-accent-fg-subtle px-3 py-2 text-xs text-accent-fg">
              {error}
            </p>
          )}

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
      </div>
    </dialog>
  );
}
