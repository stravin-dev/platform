import { useCallback, useEffect, useState, type FormEvent } from "react";
import {
  Badge,
  Button,
  EmptyState,
  Panel,
  SelectMenu,
  type DigestCadence,
  type NotificationChannelKind,
  type NotificationLevel,
  type NotificationPreferences,
  type SCIMTokenInfo,
  type SSOProvider,
  type SelectMenuOption,
  type StravinApiClient,
  type WebhookDLQEntry,
  type WebhookEndpoint,
} from "@stravin/ui";

const DIGEST_CADENCE_OPTIONS: readonly SelectMenuOption<DigestCadence>[] = [
  { value: "instant", label: "Instant" },
  { value: "hourly", label: "Hourly digest" },
  { value: "daily", label: "Daily digest" },
];

const NOTIFICATION_LEVEL_OPTIONS: readonly SelectMenuOption<NotificationLevel>[] = [
  { value: "watch", label: "Watch all" },
  { value: "participating", label: "Participating" },
  { value: "mention", label: "Mentions only" },
  { value: "mute", label: "Muted" },
];

const WEBHOOK_EVENT_OPTIONS = [
  "push",
  "pull_request.opened",
  "pull_request.merged",
  "review.submitted",
  "run.completed",
  "gate.merged",
] as const;

const NOTIFY_CHANNELS: { id: NotificationChannelKind; label: string; desc: string }[] = [
  { id: "in_app", label: "In-App", desc: "Real-time inbox & SSE toast popups" },
  { id: "email", label: "Email", desc: "Instant or batched email summaries" },
  { id: "slack", label: "Slack", desc: "Direct messages via Slack ChannelAdapter" },
  { id: "teams", label: "Teams", desc: "Microsoft Teams adaptive cards" },
];

export interface Wave4PanelProps {
  client: StravinApiClient;
  repoId?: string;
  onError: (msg: string | null) => void;
  onStatus: (msg: string | null) => void;
}

export function WebhooksSettingsPanel({
  client,
  repoId,
  onError,
  onStatus,
}: Wave4PanelProps) {
  const [endpoints, setEndpoints] = useState<WebhookEndpoint[]>([]);
  const [dlqEntries, setDlqEntries] = useState<WebhookDLQEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [replayingId, setReplayingId] = useState<string | null>(null);

  const [url, setUrl] = useState("");
  const [selectedEvents, setSelectedEvents] = useState<string[]>([
    "push",
    "pull_request.opened",
  ]);
  const [secretOnce, setSecretOnce] = useState<string | null>(null);

  const load = useCallback(async () => {
    if (!repoId) {
      setEndpoints([]);
      setDlqEntries([]);
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const [eps, dlq] = await Promise.all([
        client.listWebhookEndpoints(repoId),
        client.listWebhookDLQ({ repoId }),
      ]);
      setEndpoints(eps);
      setDlqEntries(dlq);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to load webhooks");
    } finally {
      setLoading(false);
    }
  }, [client, onError, repoId]);

  useEffect(() => {
    void load();
  }, [load]);

  const toggleEvent = (ev: string) => {
    setSelectedEvents((prev) =>
      prev.includes(ev) ? prev.filter((e) => e !== ev) : [...prev, ev],
    );
  };

  const handleCreate = async (event: FormEvent) => {
    event.preventDefault();
    if (!repoId) return;
    onError(null);
    onStatus(null);
    setSecretOnce(null);
    try {
      const res = await client.createWebhookEndpoint({
        repo_id: repoId,
        url: url.trim(),
        events: selectedEvents,
        active: true,
      });
      setEndpoints((prev) => [res.endpoint, ...prev]);
      setSecretOnce(res.signing_secret_once);
      setUrl("");
      onStatus(`Created webhook endpoint for ${res.endpoint.url}.`);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to create webhook endpoint");
    }
  };

  const handleDelete = async (id: string) => {
    onError(null);
    try {
      await client.deleteWebhookEndpoint(id);
      setEndpoints((prev) => prev.filter((ep) => ep.endpoint_id !== id));
      onStatus("Deleted webhook endpoint.");
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to delete webhook endpoint");
    }
  };

  const handleReplay = async (entry: WebhookDLQEntry) => {
    onError(null);
    onStatus(null);
    setReplayingId(entry.id);
    try {
      const delivery = await client.replayWebhookDLQ(entry.id);
      setDlqEntries((prev) =>
        prev.map((item) =>
          item.id === entry.id
            ? { ...item, replayed_at: new Date().toISOString() }
            : item,
        ),
      );
      onStatus(
        `Replayed DLQ entry ${entry.id} → HTTP ${delivery.http_status_code || 200} (${delivery.status}).`,
      );
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to replay DLQ delivery");
    } finally {
      setReplayingId(null);
    }
  };

  if (!repoId) {
    return (
      <EmptyState
        title="No repository selected"
        description="Open a repository's Settings tab to manage outbound webhook endpoints and DLQ replays."
      />
    );
  }

  return (
    <div className="space-y-4">
      <Panel
        title="Add Outbound Webhook"
        description="Signed with KMS-encrypted HMAC-SHA256 secrets and protected by SSRF-safe egress dialing."
      >
        <form onSubmit={handleCreate} className="max-w-xl space-y-3">
          <div>
            <label htmlFor="webhook-url" className="block text-xs font-medium text-text-muted">
              Payload HTTPS URL
            </label>
            <input
              id="webhook-url"
              type="url"
              required
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://hooks.example.com/stravin"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-xs text-text-primary outline-none focus:border-glacier-mint"
            />
          </div>

          <fieldset>
            <legend className="text-xs font-medium text-text-muted">Subscribed events</legend>
            <div className="mt-1.5 flex flex-wrap gap-2">
              {WEBHOOK_EVENT_OPTIONS.map((ev) => {
                const checked = selectedEvents.includes(ev);
                return (
                  <label
                    key={ev}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-xs ${
                      checked
                        ? "border-strata-teal bg-strata-teal/15 text-glacier-mint"
                        : "border-border-subtle bg-canvas text-text-muted"
                    }`}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={() => toggleEvent(ev)}
                      className="accent-strata-teal"
                    />
                    {ev}
                  </label>
                );
              })}
            </div>
          </fieldset>

          <Button type="submit" variant="secondary" disabled={selectedEvents.length === 0}>
            Add Webhook Endpoint
          </Button>
        </form>

        {secretOnce && (
          <div
            role="status"
            data-testid="webhook-secret-banner"
            className="mt-4 rounded-lg border border-glacier-mint/50 bg-abyss-teal/25 p-3 text-xs"
          >
            <p className="font-semibold text-link">
              HMAC-SHA256 signing secret (displayed once):
            </p>
            <code className="mt-1 block break-all rounded bg-canvas px-2.5 py-1.5 font-mono text-text-primary">
              {secretOnce}
            </code>
          </div>
        )}
      </Panel>

      <Panel
        title="Configured Endpoints"
        actions={<Badge variant="neutral">{endpoints.length}</Badge>}
      >
        {loading ? (
          <p className="text-xs text-text-muted">Loading webhook endpoints…</p>
        ) : endpoints.length === 0 ? (
          <EmptyState
            title="No webhook endpoints configured"
            description="Register an HTTPS endpoint above to receive signed Stravin platform events."
          />
        ) : (
          <ul className="divide-y divide-border-subtle">
            {endpoints.map((ep) => (
              <li
                key={ep.endpoint_id}
                className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
              >
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="truncate font-mono text-xs font-medium text-text-primary">
                      {ep.url}
                    </span>
                    <Badge variant={ep.circuit_state === "open" ? "danger" : "success"}>
                      {ep.circuit_state || "closed"}
                    </Badge>
                  </div>
                  <div className="flex flex-wrap gap-1">
                    {ep.events.map((ev) => (
                      <Badge key={ev} variant="gate">
                        {ev}
                      </Badge>
                    ))}
                  </div>
                </div>
                <Button
                  size="sm"
                  variant="danger"
                  onClick={() => void handleDelete(ep.endpoint_id)}
                >
                  Delete
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Panel>

      <Panel
        title="Dead-Letter Queue (DLQ)"
        description="Exhausted or failed webhook deliveries eligible for one-click replay."
        actions={<Badge variant={dlqEntries.length > 0 ? "warning" : "neutral"}>{dlqEntries.length}</Badge>}
      >
        {loading ? (
          <p className="text-xs text-text-muted">Loading DLQ deliveries…</p>
        ) : dlqEntries.length === 0 ? (
          <EmptyState
            title="DLQ is empty"
            description="Failed deliveries that exhaust retries will appear here for manual replay."
          />
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-border-subtle text-[11px] uppercase text-text-muted">
                <tr>
                  <th className="py-2 pr-3">Event</th>
                  <th className="py-2 pr-3">Failure Reason</th>
                  <th className="py-2 pr-3">Attempts</th>
                  <th className="py-2 text-right">Action</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border-subtle">
                {dlqEntries.map((entry) => (
                  <tr key={entry.id}>
                    <td className="py-2.5 pr-3 font-mono text-text-primary">
                      {entry.event_type}
                    </td>
                    <td className="py-2.5 pr-3 text-danger-fg">
                      {entry.failure_reason}
                    </td>
                    <td className="py-2.5 pr-3 font-mono text-text-muted">
                      {entry.attempt_count}
                    </td>
                    <td className="py-2.5 text-right">
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={replayingId === entry.id}
                        onClick={() => void handleReplay(entry)}
                      >
                        {replayingId === entry.id
                          ? "Replaying…"
                          : entry.replayed_at
                            ? "Replay again"
                            : "Replay"}
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}

export function NotificationsSettingsPanel({
  client,
  repoId,
  onError,
  onStatus,
}: Wave4PanelProps) {
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [defaultLevel, setDefaultLevel] = useState<NotificationLevel>("participating");
  const [digestCadence, setDigestCadence] = useState<DigestCadence>("instant");
  const [channels, setChannels] = useState<Partial<Record<NotificationChannelKind, boolean>>>({
    in_app: true,
    email: true,
    slack: false,
    teams: false,
  });
  const [quietEnabled, setQuietEnabled] = useState(false);
  const [quietStart, setQuietStart] = useState("22:00");
  const [quietEnd, setQuietEnd] = useState("08:00");
  const [quietTimezone, setQuietTimezone] = useState("UTC");
  const [allowSecurityAlerts, setAllowSecurityAlerts] = useState(true);
  const [savedSnapshot, setSavedSnapshot] = useState<string>(() =>
    JSON.stringify({
      defaultLevel: "participating",
      digestCadence: "instant",
      channels: { in_app: true, email: true, slack: false, teams: false },
      quietEnabled: false,
      quietStart: "22:00",
      quietEnd: "08:00",
      quietTimezone: "UTC",
      allowSecurityAlerts: true,
    }),
  );

  const currentSnapshot = JSON.stringify({
    defaultLevel,
    digestCadence,
    channels: {
      in_app: Boolean(channels.in_app),
      email: Boolean(channels.email),
      slack: Boolean(channels.slack),
      teams: Boolean(channels.teams),
    },
    quietEnabled,
    quietStart,
    quietEnd,
    quietTimezone,
    allowSecurityAlerts,
  });
  const isDirty = currentSnapshot !== savedSnapshot;

  useEffect(() => {
    let active = true;
    setLoading(true);
    client
      .getNotificationPreferences(repoId)
      .then((prefs) => {
        if (!active) return;
        const nextLevel = prefs.default_level || "participating";
        const nextCadence = prefs.digest_cadence || "instant";
        const nextChannels = {
          in_app: prefs.channels?.in_app ?? true,
          email: prefs.channels?.email ?? true,
          slack: prefs.channels?.slack ?? false,
          teams: prefs.channels?.teams ?? false,
        };
        const nextQuietEnabled = Boolean(prefs.quiet_hours?.enabled);
        const nextQuietStart = prefs.quiet_hours?.start_local || "22:00";
        const nextQuietEnd = prefs.quiet_hours?.end_local || "08:00";
        const nextQuietTimezone = prefs.quiet_hours?.timezone || "UTC";
        const nextAllowSecurity = prefs.quiet_hours?.allow_security_alerts ?? true;
        setDefaultLevel(nextLevel);
        setDigestCadence(nextCadence);
        setChannels(nextChannels);
        setQuietEnabled(nextQuietEnabled);
        setQuietStart(nextQuietStart);
        setQuietEnd(nextQuietEnd);
        setQuietTimezone(nextQuietTimezone);
        setAllowSecurityAlerts(nextAllowSecurity);
        setSavedSnapshot(
          JSON.stringify({
            defaultLevel: nextLevel,
            digestCadence: nextCadence,
            channels: nextChannels,
            quietEnabled: nextQuietEnabled,
            quietStart: nextQuietStart,
            quietEnd: nextQuietEnd,
            quietTimezone: nextQuietTimezone,
            allowSecurityAlerts: nextAllowSecurity,
          }),
        );
      })
      .catch(() => {
        // Default preferences remain ready for first save.
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [client, repoId]);

  const handleSave = async (event: FormEvent) => {
    event.preventDefault();
    onError(null);
    onStatus(null);
    setSaving(true);
    try {
      const normalizedTimezone = quietTimezone.trim() || "UTC";
      const payload: NotificationPreferences = {
        repo_id: repoId,
        default_level: defaultLevel,
        digest_cadence: digestCadence,
        channels,
        quiet_hours: {
          enabled: quietEnabled,
          start_local: quietStart,
          end_local: quietEnd,
          timezone: normalizedTimezone,
          allow_security_alerts: allowSecurityAlerts,
        },
      };
      await client.updateNotificationPreferences(payload);
      setQuietTimezone(normalizedTimezone);
      setSavedSnapshot(
        JSON.stringify({
          defaultLevel,
          digestCadence,
          channels: {
            in_app: Boolean(channels.in_app),
            email: Boolean(channels.email),
            slack: Boolean(channels.slack),
            teams: Boolean(channels.teams),
          },
          quietEnabled,
          quietStart,
          quietEnd,
          quietTimezone: normalizedTimezone,
          allowSecurityAlerts,
        }),
      );
      onStatus("Saved notification preferences.");
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to save notification preferences");
    } finally {
      setSaving(false);
    }
  };

  if (loading) {
    return <p className="text-xs text-text-muted">Loading notification preferences…</p>;
  }

  return (
    <form onSubmit={handleSave} className="space-y-4">
      <Panel
        title="Notification Channels"
        description="All human-facing notifications are RBAC-checked via stravin-auth before delivery."
      >
        <div className="max-w-xl space-y-3 text-xs">
          {NOTIFY_CHANNELS.map((ch) => (
            <label
              key={ch.id}
              className="flex cursor-pointer items-center justify-between gap-3"
            >
              <div>
                <span className="font-medium text-text-primary">{ch.label}</span>
                <p className="text-[11px] text-text-muted">{ch.desc}</p>
              </div>
              <input
                type="checkbox"
                aria-label={`${ch.label} notifications`}
                checked={Boolean(channels[ch.id])}
                onChange={(e) =>
                  setChannels((prev) => ({ ...prev, [ch.id]: e.target.checked }))
                }
                className="accent-strata-teal"
              />
            </label>
          ))}
        </div>
      </Panel>

      <Panel
        title="Delivery Cadence & Quiet Hours"
        description="Choose instant push or batched digests and configure local quiet-hours suppression."
      >
        <div className="max-w-xl space-y-4 text-xs">
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="notify-cadence" className="block font-medium text-text-muted">
                Delivery mode
              </label>
              <SelectMenu
                id="notify-cadence"
                value={digestCadence}
                options={DIGEST_CADENCE_OPTIONS}
                onChange={setDigestCadence}
                ariaLabel="Delivery mode"
                fullWidth
                className="mt-1 font-mono"
              />
            </div>
            <div>
              <label htmlFor="notify-level" className="block font-medium text-text-muted">
                Subscription level
              </label>
              <SelectMenu
                id="notify-level"
                value={defaultLevel}
                options={NOTIFICATION_LEVEL_OPTIONS}
                onChange={setDefaultLevel}
                ariaLabel="Subscription level"
                fullWidth
                className="mt-1 font-mono"
              />
            </div>
          </div>

          <label className="flex cursor-pointer items-center justify-between gap-3 border-t border-border-subtle pt-3">
            <div>
              <span className="font-medium text-text-primary">Enable quiet hours</span>
              <p className="text-[11px] text-text-muted">
                Hold non-critical external notifications during your local quiet window.
              </p>
            </div>
            <input
              type="checkbox"
              aria-label="Enable quiet hours"
              checked={quietEnabled}
              onChange={(e) => setQuietEnabled(e.target.checked)}
              className="accent-strata-teal"
            />
          </label>

          <div className="grid gap-3 sm:grid-cols-3">
            <div>
              <label htmlFor="quiet-start" className="block text-text-muted">
                Start (local)
              </label>
              <input
                id="quiet-start"
                type="time"
                value={quietStart}
                onChange={(e) => setQuietStart(e.target.value)}
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
              />
            </div>
            <div>
              <label htmlFor="quiet-end" className="block text-text-muted">
                End (local)
              </label>
              <input
                id="quiet-end"
                type="time"
                value={quietEnd}
                onChange={(e) => setQuietEnd(e.target.value)}
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
              />
            </div>
            <div>
              <label htmlFor="quiet-tz" className="block text-text-muted">
                Timezone (IANA)
              </label>
              <input
                id="quiet-tz"
                value={quietTimezone}
                onChange={(e) => setQuietTimezone(e.target.value)}
                placeholder="America/Los_Angeles"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-2.5 py-1.5 font-mono text-xs text-text-primary"
              />
            </div>
          </div>

          <label className="flex cursor-pointer items-center gap-2 text-text-muted">
            <input
              type="checkbox"
              checked={allowSecurityAlerts}
              onChange={(e) => setAllowSecurityAlerts(e.target.checked)}
              className="accent-strata-teal"
            />
            Always deliver security alerts during quiet hours
          </label>
        </div>
      </Panel>

      <div className="flex justify-end">
        <Button type="submit" variant="primary" disabled={saving || !isDirty}>
          {saving ? "Saving…" : "Save Notification Preferences"}
        </Button>
      </div>
    </form>
  );
}

export function EnterpriseSSOSettingsPanel({
  client,
  onError,
  onStatus,
}: Wave4PanelProps) {
  const [providers, setProviders] = useState<SSOProvider[]>([]);
  const [loading, setLoading] = useState(true);

  const [mode, setMode] = useState<"google" | "oidc" | "workos">("google");
  const [displayName, setDisplayName] = useState("Google Workspace");
  const [issuerUrl, setIssuerUrl] = useState("https://accounts.google.com");
  const [clientId, setClientId] = useState("");
  const [clientSecret, setClientSecret] = useState("");
  const [hostedDomain, setHostedDomain] = useState("");
  const [workosConnId, setWorkosConnId] = useState("");
  const [workosOrgId, setWorkosOrgId] = useState("");
  const [autoProvision, setAutoProvision] = useState(true);

  const [scimName, setScimName] = useState("Okta SCIM 2.0");
  const [scimTokens, setScimTokens] = useState<SCIMTokenInfo[]>([]);
  const [scimSecretOnce, setScimSecretOnce] = useState<string | null>(null);

  const loadProviders = useCallback(async () => {
    setLoading(true);
    try {
      const [loadedProviders, loadedTokens] = await Promise.all([
        client.listSSOProviders(),
        client.listSCIMTokens(),
      ]);
      setProviders(loadedProviders);
      setScimTokens(loadedTokens);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to load SSO providers");
    } finally {
      setLoading(false);
    }
  }, [client, onError]);

  useEffect(() => {
    void loadProviders();
  }, [loadProviders]);

  const handleModeChange = (next: "google" | "oidc" | "workos") => {
    setMode(next);
    if (next === "google") {
      setDisplayName("Google Workspace");
      setIssuerUrl("https://accounts.google.com");
    } else if (next === "oidc") {
      setDisplayName("Enterprise OIDC");
      setIssuerUrl("");
    } else {
      setDisplayName("WorkOS SSO");
      setIssuerUrl("");
    }
  };

  const handleSaveProvider = async (event: FormEvent) => {
    event.preventDefault();
    onError(null);
    onStatus(null);
    try {
      const saved = await client.upsertSSOProvider({
        protocol: mode === "workos" ? "workos" : "oidc",
        preset: mode === "google" ? "google" : undefined,
        display_name: displayName.trim(),
        issuer_url: mode === "workos" ? undefined : issuerUrl.trim(),
        client_id: clientId.trim(),
        client_secret: clientSecret.trim() || undefined,
        hosted_domain: mode === "google" ? hostedDomain.trim() || undefined : undefined,
        workos_connection_id: mode === "workos" ? workosConnId.trim() || undefined : undefined,
        workos_organization_id: mode === "workos" ? workosOrgId.trim() || undefined : undefined,
        auto_provision: autoProvision,
        enabled: true,
      });
      setProviders((prev) => {
        const filtered = prev.filter((p) => p.id !== saved.id);
        return [saved, ...filtered];
      });
      setClientSecret("");
      onStatus(`Saved SSO provider "${saved.display_name}".`);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to save SSO provider");
    }
  };

  const handleDeleteProvider = async (id: string) => {
    onError(null);
    try {
      await client.deleteSSOProvider(id);
      setProviders((prev) => prev.filter((p) => p.id !== id));
      onStatus("Removed SSO provider.");
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to delete SSO provider");
    }
  };

  const handleCreateSCIMToken = async (event: FormEvent) => {
    event.preventDefault();
    onError(null);
    onStatus(null);
    setScimSecretOnce(null);
    try {
      const res = await client.createSCIMToken({
        idp_id: providers[0]?.id,
        name: scimName.trim() || "SCIM Directory Sync",
      });
      setScimTokens((prev) => [res.token, ...prev]);
      setScimSecretOnce(res.plaintext_secret);
      onStatus(`Generated SCIM 2.0 token "${res.token.name}".`);
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to generate SCIM token");
    }
  };

  const handleRevokeSCIMToken = async (id: string) => {
    onError(null);
    try {
      await client.revokeSCIMToken(id);
      setScimTokens((prev) =>
        prev.map((t) =>
          t.id === id ? { ...t, revoked_at: new Date().toISOString() } : t,
        ),
      );
      onStatus("Revoked SCIM token.");
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed to revoke SCIM token");
    }
  };

  return (
    <div className="space-y-4">
      <Panel
        title="Configure Enterprise SSO Provider"
        description="Connect Google OIDC (with optional Workspace hd domain), Native OIDC (Okta, Entra ID), or WorkOS SSO."
      >
        <div className="mb-4 flex flex-wrap gap-2">
          {(
            [
              ["google", "Google OIDC"],
              ["oidc", "Native OIDC"],
              ["workos", "WorkOS SSO"],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              aria-pressed={mode === id}
              onClick={() => handleModeChange(id)}
              className={`cursor-pointer rounded-md border px-3 py-1.5 text-xs font-medium transition-colors ${
                mode === id
                  ? "border-strata-teal bg-strata-teal/15 text-text-primary"
                  : "border-border-subtle bg-canvas text-text-muted hover:text-text-primary"
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        <form onSubmit={handleSaveProvider} className="max-w-xl space-y-3 text-xs">
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="sso-display-name" className="block font-medium text-text-muted">
                Display name
              </label>
              <input
                id="sso-display-name"
                required
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
            <div>
              <label htmlFor="sso-client-id" className="block font-medium text-text-muted">
                Client ID
              </label>
              <input
                id="sso-client-id"
                required
                value={clientId}
                onChange={(e) => setClientId(e.target.value)}
                placeholder={mode === "google" ? "123456.apps.googleusercontent.com" : "client_id"}
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="sso-client-secret" className="block font-medium text-text-muted">
                Client secret / API key
              </label>
              <input
                id="sso-client-secret"
                type="password"
                value={clientSecret}
                onChange={(e) => setClientSecret(e.target.value)}
                placeholder="••••••••••••"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>

            {mode !== "workos" ? (
              <div>
                <label htmlFor="sso-issuer-url" className="block font-medium text-text-muted">
                  OIDC Issuer URL
                </label>
                <input
                  id="sso-issuer-url"
                  type="url"
                  required
                  value={issuerUrl}
                  onChange={(e) => setIssuerUrl(e.target.value)}
                  placeholder="https://accounts.google.com"
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-text-primary outline-none focus:border-glacier-mint"
                />
              </div>
            ) : (
              <div>
                <label htmlFor="sso-workos-conn" className="block font-medium text-text-muted">
                  WorkOS Connection ID
                </label>
                <input
                  id="sso-workos-conn"
                  value={workosConnId}
                  onChange={(e) => setWorkosConnId(e.target.value)}
                  placeholder="conn_01..."
                  className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-text-primary outline-none focus:border-glacier-mint"
                />
              </div>
            )}
          </div>

          {mode === "google" && (
            <div>
              <label htmlFor="sso-hosted-domain" className="block font-medium text-text-muted">
                Google Workspace Hosted Domain (optional <code className="font-mono">hd</code>)
              </label>
              <input
                id="sso-hosted-domain"
                value={hostedDomain}
                onChange={(e) => setHostedDomain(e.target.value)}
                placeholder="acme.com"
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
          )}

          {mode === "workos" && (
            <div>
              <label htmlFor="sso-workos-org" className="block font-medium text-text-muted">
                WorkOS Organization ID (optional)
              </label>
              <input
                id="sso-workos-org"
                value={workosOrgId}
                onChange={(e) => setWorkosOrgId(e.target.value)}
                placeholder="org_01..."
                className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-text-primary outline-none focus:border-glacier-mint"
              />
            </div>
          )}

          <label className="flex cursor-pointer items-center gap-2 text-text-muted">
            <input
              type="checkbox"
              checked={autoProvision}
              onChange={(e) => setAutoProvision(e.target.checked)}
              className="accent-strata-teal"
            />
            Auto-provision (JIT) new users on first SSO login
          </label>

          <Button type="submit" variant="primary">
            Save SSO Provider
          </Button>
        </form>
      </Panel>

      <Panel
        title="Configured SSO Providers"
        actions={<Badge variant="neutral">{providers.length}</Badge>}
      >
        {loading ? (
          <p className="text-xs text-text-muted">Loading SSO providers…</p>
        ) : providers.length === 0 ? (
          <EmptyState
            title="No SSO providers configured"
            description="Local Argon2id and WebAuthn passkeys remain active. Add Google OIDC, Native OIDC, or WorkOS above."
          />
        ) : (
          <ul className="divide-y divide-border-subtle">
            {providers.map((p) => (
              <li
                key={p.id}
                className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"
              >
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium text-text-primary">
                      {p.display_name}
                    </span>
                    <Badge variant="core">{p.protocol.toUpperCase()}</Badge>
                    {p.hosted_domain && (
                      <Badge variant="gate">hd: {p.hosted_domain}</Badge>
                    )}
                    <Badge variant={p.enabled ? "success" : "neutral"}>
                      {p.enabled ? "Enabled" : "Disabled"}
                    </Badge>
                  </div>
                  <p className="truncate font-mono text-xs text-text-muted">
                    {p.issuer_url || p.workos_connection_id || p.client_id}
                  </p>
                </div>
                <Button
                  size="sm"
                  variant="danger"
                  onClick={() => void handleDeleteProvider(p.id)}
                >
                  Remove
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Panel>

      <Panel
        title="SCIM 2.0 Directory Sync"
        description="Generate bearer tokens for Okta, Entra ID, or Google Workspace SCIM 2.0 user/group provisioning and instant Valkey jti revocation."
        actions={<Badge variant="core">/v1/auth/scim/v2</Badge>}
      >
        <form onSubmit={handleCreateSCIMToken} className="flex max-w-xl flex-wrap items-end gap-3 text-xs">
          <div className="min-w-[14rem] flex-1">
            <label htmlFor="scim-token-name" className="block font-medium text-text-muted">
              SCIM token label
            </label>
            <input
              id="scim-token-name"
              required
              value={scimName}
              onChange={(e) => setScimName(e.target.value)}
              placeholder="Okta SCIM 2.0"
              className="mt-1 w-full rounded-md border border-border-subtle bg-canvas px-3 py-2 text-text-primary outline-none focus:border-glacier-mint"
            />
          </div>
          <Button type="submit" variant="secondary">
            Generate SCIM Token
          </Button>
        </form>

        {scimSecretOnce && (
          <div
            role="status"
            data-testid="scim-secret-banner"
            className="mt-4 rounded-lg border border-glacier-mint/50 bg-abyss-teal/25 p-3 text-xs"
          >
            <p className="font-semibold text-link">
              SCIM 2.0 Bearer Token (displayed once):
            </p>
            <code className="mt-1 block break-all rounded bg-canvas px-2.5 py-1.5 font-mono text-text-primary">
              {scimSecretOnce}
            </code>
          </div>
        )}

        {scimTokens.length > 0 && (
          <ul className="mt-4 divide-y divide-border-subtle border-t border-border-subtle pt-3 text-xs">
            {scimTokens.map((tok) => (
              <li key={tok.id} className="flex items-center justify-between gap-2 py-2">
                <div className="flex items-center gap-2">
                  <span className="font-medium text-text-primary">{tok.name}</span>
                  <code className="font-mono text-text-muted">{tok.token_prefix}…</code>
                  {tok.revoked_at && <Badge variant="danger">Revoked</Badge>}
                </div>
                {!tok.revoked_at && (
                  <Button
                    size="sm"
                    variant="danger"
                    onClick={() => void handleRevokeSCIMToken(tok.id)}
                  >
                    Revoke
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </Panel>
    </div>
  );
}
