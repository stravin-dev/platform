import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FocusEvent as ReactFocusEvent,
} from "react";
import { useAuth } from "./auth";
import { Badge, Button } from "./components";
import type { NotificationInboxItem } from "./api";

export interface NotificationBellProps {
  /** Optional override for EventSource constructor in tests. */
  eventSourceFactory?: (url: string) => EventSource;
}

export function NotificationBell({ eventSourceFactory }: NotificationBellProps) {
  const { session, client } = useAuth();
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [items, setItems] = useState<NotificationInboxItem[]>([]);
  const [unreadCount, setUnreadCount] = useState(0);
  const [toasts, setToasts] = useState<NotificationInboxItem[]>([]);
  const [loading, setLoading] = useState(false);

  const loadInbox = useCallback(async () => {
    if (!session.authenticated) return;
    setLoading(true);
    try {
      const res = await client.listNotificationInbox({ limit: 25 });
      setItems(res.items);
      setUnreadCount(res.unread_count);
    } catch {
      // Non-fatal: keep bell interactive even if notify service is offline.
    } finally {
      setLoading(false);
    }
  }, [client, session.authenticated]);

  useEffect(() => {
    if (!session.authenticated) {
      setItems([]);
      setUnreadCount(0);
      setToasts([]);
      return;
    }
    void loadInbox();
  }, [loadInbox, session.authenticated]);

  useEffect(() => {
    if (!session.authenticated) return;
    const factory =
      eventSourceFactory ??
      (typeof EventSource !== "undefined"
        ? (url: string) => new EventSource(url, { withCredentials: true })
        : null);
    if (!factory) return;

    const es = factory(client.notifyStreamUrl());
    const onNotification = (event: MessageEvent<string>) => {
      try {
        const parsed = JSON.parse(event.data) as NotificationInboxItem;
        if (!parsed || !parsed.notification_id) return;
        const normalized: NotificationInboxItem = {
          ...parsed,
          state: parsed.state || "unread",
        };
        setItems((prev) => {
          if (prev.some((i) => i.notification_id === normalized.notification_id)) {
            return prev;
          }
          return [normalized, ...prev];
        });
        if (normalized.state === "unread") {
          setUnreadCount((c) => c + 1);
        }
        setToasts((prev) => [normalized, ...prev.slice(0, 2)]);
      } catch {
        // Ignore malformed SSE frames.
      }
    };

    es.addEventListener("notification", onNotification as EventListener);
    return () => {
      es.removeEventListener("notification", onNotification as EventListener);
      es.close();
    };
  }, [client, eventSourceFactory, session.authenticated]);

  const handleMarkRead = async (id: string) => {
    try {
      await client.markNotificationRead(id);
      setItems((prev) =>
        prev.map((item) =>
          item.notification_id === id ? { ...item, state: "read" } : item,
        ),
      );
      setUnreadCount((c) => Math.max(0, c - 1));
      setToasts((prev) => prev.filter((t) => t.notification_id !== id));
    } catch {
      // Ignore transient failure.
    }
  };

  const handleMarkAllRead = async () => {
    try {
      await client.markAllNotificationsRead();
      setItems((prev) => prev.map((item) => ({ ...item, state: "read" })));
      setUnreadCount(0);
      setToasts([]);
    } catch {
      // Ignore transient failure.
    }
  };

  useEffect(() => {
    if (!open) return;

    const onOutsidePointer = (event: MouseEvent | PointerEvent) => {
      if (!containerRef.current?.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
        buttonRef.current?.focus();
      }
    };
    const onWindowBlur = () => {
      setOpen(false);
    };

    document.addEventListener("mousedown", onOutsidePointer);
    document.addEventListener("pointerdown", onOutsidePointer);
    document.addEventListener("keydown", onKeyDown);
    window.addEventListener("blur", onWindowBlur);
    return () => {
      document.removeEventListener("mousedown", onOutsidePointer);
      document.removeEventListener("pointerdown", onOutsidePointer);
      document.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("blur", onWindowBlur);
    };
  }, [open]);

  const handleBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    if (!open) return;
    const next = event.relatedTarget as Node | null;
    if (next && !containerRef.current?.contains(next)) {
      setOpen(false);
    }
  };

  if (!session.authenticated) {
    return null;
  }

  return (
    <div ref={containerRef} className="relative" onBlur={handleBlur}>
      <button
        ref={buttonRef}
        type="button"
        aria-label={`Notifications${unreadCount > 0 ? ` (${unreadCount} unread)` : ""}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        onClick={() => setOpen((v) => !v)}
        className="relative inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md border border-border-subtle bg-canvas text-text-muted transition-colors hover:border-accent-fg/60 hover:text-text-primary"
      >
        <svg
          xmlns="http://www.w3.org/2000/svg"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth={1.8}
          aria-hidden="true"
          className="h-4 w-4"
        >
          <path
            strokeLinecap="round"
            strokeLinejoin="round"
            d="M15 17h5l-1.4-1.4A2 2 0 0 1 18 14.2V11a6 6 0 1 0-12 0v3.2c0 .5-.2 1-.6 1.4L4 17h5m6 0a3 3 0 1 1-6 0"
          />
        </svg>
        {unreadCount > 0 && (
          <span
            data-testid="notification-unread-badge"
            className="absolute -right-1 -top-1 inline-flex min-w-4 items-center justify-center rounded-full bg-rivet-terracotta px-1 font-mono text-[10px] font-bold text-basalt-950"
          >
            {unreadCount > 99 ? "99+" : unreadCount}
          </span>
        )}
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Notification inbox"
          data-testid="notification-inbox-dropdown"
          className="absolute right-0 z-40 mt-2 w-80 max-w-[90vw] rounded-lg border border-border-subtle bg-surface shadow-2xl"
        >
          <div className="flex items-center justify-between border-b border-border-subtle px-3 py-2.5">
            <div className="flex items-center gap-2">
              <span className="font-display text-xs font-semibold text-text-primary">
                Inbox
              </span>
              {unreadCount > 0 && <Badge variant="run">{unreadCount} unread</Badge>}
            </div>
            {unreadCount > 0 && (
              <Button size="sm" variant="ghost" onClick={handleMarkAllRead}>
                Mark all read
              </Button>
            )}
          </div>

          <div className="max-h-80 overflow-y-auto">
            {loading ? (
              <p className="p-4 text-xs text-text-muted">Loading notifications…</p>
            ) : items.length === 0 ? (
              <p className="p-4 text-center text-xs text-text-muted">
                All caught up. No notifications yet.
              </p>
            ) : (
              <ul className="divide-y divide-border-subtle">
                {items.map((item) => {
                  const isUnread = item.state === "unread";
                  return (
                    <li
                      key={item.notification_id}
                      className={`space-y-1 px-3 py-2.5 text-xs ${
                        isUnread ? "bg-surface-elevated/60" : ""
                      }`}
                    >
                      <div className="flex items-start justify-between gap-2">
                        <span className="font-medium text-text-primary">{item.title}</span>
                        {isUnread && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => void handleMarkRead(item.notification_id)}
                          >
                            Mark read
                          </Button>
                        )}
                      </div>
                      {item.body_snippet && (
                        <p className="text-[11px] text-text-muted">{item.body_snippet}</p>
                      )}
                      <div className="flex items-center gap-2 font-mono text-[10px] text-text-muted">
                        <span>{item.trigger_type}</span>
                        {item.repo_id && <span>· {item.repo_id}</span>}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        </div>
      )}

      {toasts.length > 0 && (
        <div
          aria-live="polite"
          data-testid="notification-toast-stack"
          className="fixed bottom-4 right-4 z-50 flex w-80 max-w-[90vw] flex-col gap-2"
        >
          {toasts.map((toast) => (
            <div
              key={toast.notification_id}
              role="status"
              className="rounded-lg border border-link/50 bg-surface p-3 text-xs shadow-2xl"
            >
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <p className="font-semibold text-text-primary">{toast.title}</p>
                  {toast.body_snippet && (
                    <p className="mt-0.5 text-[11px] text-text-muted">{toast.body_snippet}</p>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => void handleMarkRead(toast.notification_id)}
                  >
                    Mark read
                  </Button>
                  <button
                    type="button"
                    aria-label="Dismiss notification"
                    onClick={() =>
                      setToasts((prev) =>
                        prev.filter((t) => t.notification_id !== toast.notification_id),
                      )
                    }
                    className="cursor-pointer px-1 text-text-muted hover:text-text-primary"
                  >
                    ×
                  </button>
                </div>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
