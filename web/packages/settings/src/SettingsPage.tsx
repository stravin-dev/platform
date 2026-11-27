const settingSections = [
  { name: "SSH Keys", desc: "Register Ed25519/ECDSA/RSA keys for Git auth and commit signing." },
  { name: "GPG Keys", desc: "Manage GPG public keys for Verified commit badges." },
  { name: "Personal Access Tokens", desc: "Mint tenant- and repo-scoped stv_pat_ tokens." },
  { name: "Authentication", desc: "Standalone passkeys (WebAuthn), Argon2id password, and RBAC." },
] as const;

export function SettingsPage() {
  return (
    <section className="mx-auto max-w-6xl space-y-4">
      <header className="flex items-center justify-between border-b border-border-subtle pb-4">
        <div>
          <h1 className="font-display text-xl font-semibold text-text-primary">
            Settings
          </h1>
          <p className="text-sm text-text-muted">
            Stravin Auth &amp; repository administration.
          </p>
        </div>
        <span className="rounded-md bg-strata-teal/15 px-2.5 py-1 font-mono text-xs text-glacier-mint">
          @stravin/settings
        </span>
      </header>
      <div className="grid gap-3 md:grid-cols-2">
        {settingSections.map((item) => (
          <div
            key={item.name}
            className="rounded-lg border border-border-subtle bg-surface p-4"
          >
            <h2 className="font-display text-sm font-medium text-text-primary">
              {item.name}
            </h2>
            <p className="mt-1 text-xs text-text-muted">{item.desc}</p>
          </div>
        ))}
      </div>
    </section>
  );
}

export default SettingsPage;
