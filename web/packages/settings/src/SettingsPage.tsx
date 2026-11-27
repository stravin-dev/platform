import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  ApiError,
  Badge,
  Button,
  EmptyState,
  Panel,
  ResponsiveDrawer,
  isWebAuthnSupported,
  runPasskeyRegistration,
  useAuth,
  type GPGPublicKey,
  type PersonalAccessToken,
  type SSHPublicKey,
} from "@stravin/ui";

type SettingsSection = "ssh" | "gpg" | "pats" | "security";

const SECTIONS: { id: SettingsSection; label: string; blurb: string }[] = [
  { id: "ssh", label: "SSH Keys", blurb: "Git transport auth & SSH commit signing" },
  { id: "gpg", label: "GPG Keys", blurb: "OpenPGP public keys for Verified badges" },
  { id: "pats", label: "Personal Access Tokens", blurb: "Scoped strv_pat_ credentials" },
  { id: "security", label: "Auth & Security", blurb: "Passkeys (WebAuthn), Argon2id & sessions" },
];

const PAT_SCOPES = [
  "git:read",
  "git:write",
  "git:bundle:read",
  "review:read",
  "review:write",
  "admin",
] as const;

export function SettingsPage() {
  const { session, client, openAuthModal, signOut } = useAuth();
  const [section, setSection] = useState<SettingsSection>("ssh");
  const [drawerOpen, setDrawerOpen] = useState(false);

  const [sshKeys, setSshKeys] = useState<SSHPublicKey[]>([]);
  const [gpgKeys, setGpgKeys] = useState<GPGPublicKey[]>([]);
  const [pats, setPats] = useState<PersonalAccessToken[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  // SSH form state
  const [sshTitle, setSshTitle] = useState("");
  const [sshMaterial, setSshMaterial] = useState("");
  const [sshSigning, setSshSigning] = useState(true);

  // GPG form state
  const [gpgArmored, setGpgArmored] = useState("");

  // PAT form state
  const [patName, setPatName] = useState("");
  const [patScopes, setPatScopes] = useState<string[]>(["git:read", "review:read"]);
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  // Passkey form state
  const [passkeyName, setPasskeyName] = useState("");

  const principalId = session.user_id ?? "";

  const loadSectionData = useCallback(async () => {
    if (!session.authenticated || !principalId) return;
    setLoading(true);
    setError(null);
    try {
      if (section === "ssh") {
        setSshKeys(await client.listSshKeys(principalId));
      } else if (section === "gpg") {
        setGpgKeys(await client.listGpgKeys(principalId));
      } else if (section === "pats") {
        setPats(await client.listPats(principalId));
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Failed to load settings data");
    } finally {
      setLoading(false);
    }
  }, [client, principalId, section, session.authenticated]);

  useEffect(() => {
    void loadSectionData();
  }, [loadSectionData]);

  const handleAddSshKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!principalId) return;
    setError(null);
    setStatusMsg(null);
    try {
      const created = await client.registerSshKey({
        principal_id: principalId,
        title: sshTitle.trim(),
        public_key_material: sshMaterial.trim(),
        signing_enabled: sshSigning,
      });
      setSshKeys((prev) => [created, ...prev]);
      setSshTitle("");
      setSshMaterial("");
      setStatusMsg(`Registered SSH key "${created.title}".`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to register SSH key");
    }
  };

  const handleDeleteSshKey = async (id: string) => {
    setError(null);
    try {
      await client.deleteSshKey(id);
      setSshKeys((prev) => prev.filter((k) => k.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete SSH key");
    }
  };

  const handleAddGpgKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!principalId) return;
    setError(null);
    setStatusMsg(null);
    try {
      const created = await client.registerGpgKey({
        principal_id: principalId,
        armored_key: gpgArmored.trim(),
      });
      setGpgKeys((prev) => [created, ...prev]);
      setGpgArmored("");
      setStatusMsg(`Registered GPG key ${created.key_id}.`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to register GPG key");
    }
  };

  const handleDeleteGpgKey = async (id: string) => {
    setError(null);
    try {
      await client.deleteGpgKey(id);
      setGpgKeys((prev) => prev.filter((k) => k.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to delete GPG key");
    }
  };

  const toggleScope = (scope: string) => {
    setPatScopes((prev) =>
      prev.includes(scope) ? prev.filter((s) => s !== scope) : [...prev, scope],
    );
  };

  const handleCreatePat = async (event: FormEvent) => {
    event.preventDefault();
    if (!principalId) return;
    setError(null);
    setStatusMsg(null);
    setCreatedSecret(null);
    setCopiedSecret(false);
    try {
      const res = await client.createPat({
        principal_id: principalId,
        name: patName.trim(),
        scopes: patScopes,
      });
      setPats((prev) => [res.token, ...prev]);
      setCreatedSecret(res.plaintext_secret);
      setPatName("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create PAT");
    }
  };

  const handleRevokePat = async (id: string) => {
    setError(null);
    try {
      await client.revokePat(id);
      setPats((prev) =>
        prev.map((p) =>
          p.id === id ? { ...p, revoked_at: new Date().toISOString() } : p,
        ),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to revoke PAT");
    }
  };

  const handleCopySecret = async () => {
    if (!createdSecret || !navigator.clipboard) return;
    await navigator.clipboard.writeText(createdSecret);
    setCopiedSecret(true);
  };

  const handleRegisterPasskey = async () => {
    if (!principalId || !session.username) return;
    setError(null);
    setStatusMsg(null);
    try {
      const cred = await runPasskeyRegistration(client, {
        principalId,
        username: session.username,
        name: passkeyName,
      });
      setPasskeyName("");
      setStatusMsg(`Registered passkey "${cred.name}" (${cred.credential_id.slice(0, 12)}…).`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Passkey registration failed");
    }
  };

  const handleRevokeCurrentSession = async () => {
    setError(null);
    try {
      await signOut();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to revoke session");
    }
  };

  if (!session.authenticated) {
    return (
      <EmptyState
        title="Sign in to manage account settings"
        description="Create an account or sign in via stravin-auth to manage SSH keys, GPG commit-signing keys, Personal Access Tokens, and Passkeys."
        action={
          <div className="flex flex-wrap items-center justify-center gap-2">
            <Button variant="primary" onClick={() => openAuthModal("signup")}>
              Sign up
            </Button>
            <Button variant="ghost" onClick={() => openAuthModal("signin")}>
              Sign in
            </Button>
          </div>
        }
      />
    );
  }

  const navItems = (
    <ul className="space-y-1">
      {SECTIONS.map((item) => {
        const active = section === item.id;
        return (
          <li key={item.id}>
            <button
              type="button"
              onClick={() => {
                setSection(item.id);
                setDrawerOpen(false);
                setError(null);
                setStatusMsg(null);
              }}
              aria-current={active ? "page" : undefined}
              className={`w-full cursor-pointer rounded-md border px-3 py-2 text-left transition-colors ${
                active
                  ? "border-strata-teal/50 bg-strata-teal/15 text-limestone-50"
                  : "border-transparent text-text-muted hover:bg-slate-800/40 hover:text-text-primary"
              }`}
            >
              <div className="text-sm font-medium">{item.label}</div>
              <div className="text-[11px] opacity-75">{item.blurb}</div>
            </button>
          </li>
        );
      })}
    </ul>
  );

  const activeSectionMeta = SECTIONS.find((s) => s.id === section) ?? SECTIONS[0];

  return (
    <div className="w-full space-y-4">
      <div className="flex items-center justify-between lg:hidden">
        <Button size="sm" variant="ghost" onClick={() => setDrawerOpen(true)}>
          Section: {activeSectionMeta?.label} ▾
        </Button>
        <Badge variant="core">stravin-auth</Badge>
      </div>

      <ResponsiveDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        title="Settings"
      >
        {navItems}
      </ResponsiveDrawer>

      <div className="grid gap-5 lg:grid-cols-[220px_minmax(0,1fr)] 2xl:grid-cols-[240px_minmax(0,1fr)]">
        <aside className="hidden lg:block" aria-label="Settings navigation">
          <div className="sticky top-4 rounded-lg border border-border-subtle bg-slate-900 p-3">
            <p className="px-2 pb-2 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
              Account Settings
            </p>
            {navItems}
          </div>
        </aside>

        <div className="min-w-0 space-y-4">
          <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3">
            <div>
              <h1 className="font-display text-lg font-semibold text-limestone-50">
                {activeSectionMeta?.label}
              </h1>
              <p className="text-xs text-text-muted">{activeSectionMeta?.blurb}</p>
            </div>
            <Badge variant="core">Standalone Active</Badge>
          </header>
          {error && (
            <p role="alert" className="rounded-md border border-rivet-terracotta/40 bg-rivet-terracotta/10 px-3 py-2 text-xs text-rivet-terracotta">
              {error}
            </p>
          )}
          {statusMsg && (
            <p role="status" className="rounded-md border border-glacier-mint/40 bg-abyss-teal/30 px-3 py-2 text-xs text-glacier-mint">
              {statusMsg}
            </p>
          )}

          {section === "ssh" && (
            <>
              <Panel
                title="Add SSH Public Key"
                description="Paste an OpenSSH public key (Ed25519, ECDSA, or RSA) for Git transport and commit signing."
              >
                <form onSubmit={handleAddSshKey} className="space-y-3">
                  <div>
                    <label htmlFor="ssh-title" className="block text-xs font-medium text-text-muted">
                      Key title
                    </label>
                    <input
                      id="ssh-title"
                      required
                      value={sshTitle}
                      onChange={(e) => setSshTitle(e.target.value)}
                      placeholder="MacBook Pro Ed25519"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <div>
                    <label htmlFor="ssh-material" className="block text-xs font-medium text-text-muted">
                      OpenSSH public key
                    </label>
                    <textarea
                      id="ssh-material"
                      required
                      rows={3}
                      value={sshMaterial}
                      onChange={(e) => setSshMaterial(e.target.value)}
                      placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA..."
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <label className="flex items-center gap-2 text-xs text-text-muted">
                    <input
                      type="checkbox"
                      checked={sshSigning}
                      onChange={(e) => setSshSigning(e.target.checked)}
                      className="accent-strata-teal"
                    />
                    Enable for Git commit signature verification
                  </label>
                  <Button type="submit" variant="secondary">
                    Add SSH Key
                  </Button>
                </form>
              </Panel>

              <Panel title="Registered SSH Keys" actions={<Badge variant="neutral">{sshKeys.length}</Badge>}>
                {loading ? (
                  <p className="text-xs text-text-muted">Loading SSH keys…</p>
                ) : sshKeys.length === 0 ? (
                  <EmptyState
                    title="No SSH keys registered"
                    description="Add your OpenSSH public key above to authenticate Git pushes and sign commits."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {sshKeys.map((key) => (
                      <li key={key.id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{key.title}</span>
                            <Badge variant="core">{key.algorithm}</Badge>
                            {key.signing_enabled && <Badge variant="success">Signing</Badge>}
                          </div>
                          <p className="mt-1 truncate font-mono text-xs text-text-muted">
                            {key.fingerprint}
                          </p>
                        </div>
                        <Button size="sm" variant="danger" onClick={() => handleDeleteSshKey(key.id)}>
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </>
          )}

          {section === "gpg" && (
            <>
              <Panel
                title="Add GPG Public Key"
                description="Paste an ASCII-armored OpenPGP public key block to verify signed commits."
              >
                <form onSubmit={handleAddGpgKey} className="space-y-3">
                  <div>
                    <label htmlFor="gpg-armored" className="block text-xs font-medium text-text-muted">
                      Armored OpenPGP public key
                    </label>
                    <textarea
                      id="gpg-armored"
                      required
                      rows={5}
                      value={gpgArmored}
                      onChange={(e) => setGpgArmored(e.target.value)}
                      placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <Button type="submit" variant="secondary">
                    Add GPG Key
                  </Button>
                </form>
              </Panel>

              <Panel title="Registered GPG Keys" actions={<Badge variant="neutral">{gpgKeys.length}</Badge>}>
                {loading ? (
                  <p className="text-xs text-text-muted">Loading GPG keys…</p>
                ) : gpgKeys.length === 0 ? (
                  <EmptyState
                    title="No GPG keys registered"
                    description="Register your OpenPGP public key to enable Verified badges on GPG-signed commits."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {gpgKeys.map((key) => (
                      <li key={key.id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-mono text-sm font-semibold text-text-primary">
                              {key.key_id}
                            </span>
                            <Badge variant="core">{key.algorithm}</Badge>
                          </div>
                          <p className="truncate font-mono text-xs text-text-muted">
                            {key.fingerprint}
                          </p>
                          {key.emails.length > 0 && (
                            <p className="text-xs text-text-muted">
                              UIDs: {key.emails.join(", ")}
                            </p>
                          )}
                        </div>
                        <Button size="sm" variant="danger" onClick={() => handleDeleteGpgKey(key.id)}>
                          Delete
                        </Button>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </>
          )}

          {section === "pats" && (
            <>
              <Panel
                title="Create Personal Access Token"
                description="Tokens are prefixed with strv_pat_ and displayed once upon creation."
              >
                <form onSubmit={handleCreatePat} className="space-y-3">
                  <div>
                    <label htmlFor="pat-name" className="block text-xs font-medium text-text-muted">
                      Token name
                    </label>
                    <input
                      id="pat-name"
                      required
                      value={patName}
                      onChange={(e) => setPatName(e.target.value)}
                      placeholder="ci-automation"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <fieldset>
                    <legend className="text-xs font-medium text-text-muted">Scopes</legend>
                    <div className="mt-1.5 flex flex-wrap gap-2">
                      {PAT_SCOPES.map((scope) => {
                        const checked = patScopes.includes(scope);
                        return (
                          <label
                            key={scope}
                            className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-xs ${
                              checked
                                ? "border-strata-teal bg-strata-teal/15 text-glacier-mint"
                                : "border-border-subtle bg-canvas text-text-muted"
                            }`}
                          >
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={() => toggleScope(scope)}
                              className="accent-strata-teal"
                            />
                            {scope}
                          </label>
                        );
                      })}
                    </div>
                  </fieldset>
                  <Button type="submit" variant="primary" disabled={patScopes.length === 0}>
                    Generate PAT
                  </Button>
                </form>

                {createdSecret && (
                  <div
                    role="status"
                    data-testid="pat-secret-banner"
                    className="mt-4 rounded-lg border border-glacier-mint/50 bg-abyss-teal/25 p-3"
                  >
                    <p className="text-xs font-semibold text-glacier-mint">
                      Copy your new Personal Access Token now — it will not be shown again.
                    </p>
                    <div className="mt-2 flex flex-wrap items-center gap-2">
                      <code className="flex-1 break-all rounded bg-canvas px-2.5 py-1.5 font-mono text-xs text-limestone-50">
                        {createdSecret}
                      </code>
                      <Button size="sm" variant="secondary" onClick={handleCopySecret}>
                        {copiedSecret ? "Copied" : "Copy"}
                      </Button>
                    </div>
                  </div>
                )}
              </Panel>

              <Panel title="Active Personal Access Tokens" actions={<Badge variant="neutral">{pats.length}</Badge>}>
                {loading ? (
                  <p className="text-xs text-text-muted">Loading tokens…</p>
                ) : pats.length === 0 ? (
                  <EmptyState
                    title="No Personal Access Tokens"
                    description="Create a scoped strv_pat_ token for CLI Git operations or API integrations."
                  />
                ) : (
                  <ul className="divide-y divide-border-subtle">
                    {pats.map((tok) => (
                      <li key={tok.id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-medium text-text-primary">{tok.name}</span>
                            <code className="font-mono text-xs text-text-muted">{tok.token_prefix}…</code>
                            {tok.revoked_at && <Badge variant="danger">Revoked</Badge>}
                          </div>
                          <div className="flex flex-wrap gap-1">
                            {tok.scopes.map((s) => (
                              <Badge key={s} variant="gate">{s}</Badge>
                            ))}
                          </div>
                        </div>
                        {!tok.revoked_at && (
                          <Button size="sm" variant="danger" onClick={() => handleRevokePat(tok.id)}>
                            Revoke
                          </Button>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            </>
          )}

          {section === "security" && (
            <>
              <Panel
                title="Passkeys (WebAuthn)"
                description="Register hardware security keys or platform authenticators (Touch ID, YubiKey) for passwordless login."
              >
                <div className="flex flex-wrap items-end gap-3">
                  <div className="min-w-[14rem] flex-1">
                    <label htmlFor="passkey-name" className="block text-xs font-medium text-text-muted">
                      Passkey label
                    </label>
                    <input
                      id="passkey-name"
                      value={passkeyName}
                      onChange={(e) => setPasskeyName(e.target.value)}
                      placeholder="MacBook Touch ID"
                      className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-sm text-text-primary outline-none focus:border-glacier-mint"
                    />
                  </div>
                  <Button
                    variant="secondary"
                    disabled={!isWebAuthnSupported()}
                    onClick={handleRegisterPasskey}
                  >
                    Register Passkey
                  </Button>
                </div>
              </Panel>

              <Panel
                title="Active Browser Session"
                description="Sessions are stored in HttpOnly, SameSite=Lax cookies terminated by stravin-web and backed by stravin-auth."
              >
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="space-y-1 text-xs">
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-text-primary">{session.username}</span>
                      <Badge variant="success">Active</Badge>
                      {session.role && <Badge variant="gate">{session.role}</Badge>}
                    </div>
                    <p className="font-mono text-text-muted">
                      Session: {session.session_id ?? "current"} · Tenant: {session.tenant_id ?? "default"}
                    </p>
                    {session.expires_at && (
                      <p className="text-text-muted">
                        Expires: {new Date(session.expires_at).toLocaleString()}
                      </p>
                    )}
                  </div>
                  <Button size="sm" variant="danger" onClick={handleRevokeCurrentSession}>
                    Revoke Session &amp; Sign Out
                  </Button>
                </div>
              </Panel>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

export default SettingsPage;
