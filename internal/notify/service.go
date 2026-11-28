package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

// ServiceOption customizes a notify Service instance.
type ServiceOption func(*Service)

// WithAccessChecker injects the RBAC leak-prevention filter (stravin-auth).
func WithAccessChecker(c AccessChecker) ServiceOption {
	return func(s *Service) {
		if c != nil {
			s.access = c
		}
	}
}

// WithAdapter registers a pluggable ChannelAdapter (e.g. in_app, email, slack, teams).
func WithAdapter(a ChannelAdapter) ServiceOption {
	return func(s *Service) {
		if a != nil {
			s.adapters[a.Channel()] = a
		}
	}
}

// WithSSEHub injects a shared SSEHub for live browser/CLI notification streams.
func WithSSEHub(h *SSEHub) ServiceOption {
	return func(s *Service) {
		if h != nil {
			s.hub = h
		}
	}
}

// WithClock overrides time.Now for deterministic quiet-hours and digest testing.
func WithClock(fn func() time.Time) ServiceOption {
	return func(s *Service) {
		if fn != nil {
			s.now = fn
		}
	}
}

// WithLogger sets the structured logger for stravin-notify.
func WithLogger(l *slog.Logger) ServiceOption {
	return func(s *Service) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithWebBaseURL sets the optional web origin prepended to transactional invite links
// (e.g. "https://app.stravin.dev" -> "https://app.stravin.dev/invitations/{token}").
func WithWebBaseURL(baseURL string) ServiceOption {
	return func(s *Service) {
		s.webBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

// Service orchestrates user notification preferences, RBAC leak-prevention filtering,
// quiet-hours & digest batching, in-app inbox state, live SSE fan-out, and ChannelAdapters.
type Service struct {
	store      Store
	access     AccessChecker
	hub        *SSEHub
	adapters   map[ChannelKind]ChannelAdapter
	now        func() time.Time
	logger     *slog.Logger
	webBaseURL string

	digestMu       sync.Mutex
	digestQueue    map[string][]DigestItem // principalKey(tenant, principal) -> buffered items
	inviteDedupMu  sync.Mutex
	inviteDedupSet map[string]struct{} // tenantID + ":" + eventID + ":" + inviteID
}

// NewService constructs a notify Service backed by store.
// By default, AccessChecker fails closed (DenyAllAccessChecker) unless configured via WithAccessChecker.
func NewService(store Store, opts ...ServiceOption) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalidArgument)
	}
	hub := NewSSEHub()
	svc := &Service{
		store:          store,
		access:         DenyAllAccessChecker{},
		hub:            hub,
		adapters:       make(map[ChannelKind]ChannelAdapter),
		now:            func() time.Time { return time.Now().UTC() },
		logger:         slog.Default(),
		digestQueue:    make(map[string][]DigestItem),
		inviteDedupSet: make(map[string]struct{}),
	}
	for _, opt := range opts {
		opt(svc)
	}
	// Ensure in_app adapter is always wired to the active SSEHub unless explicitly overridden.
	if _, ok := svc.adapters[ChannelInApp]; !ok {
		svc.adapters[ChannelInApp] = NewInAppAdapter(svc.hub)
	}
	if _, ok := svc.adapters[ChannelEmail]; !ok {
		svc.adapters[ChannelEmail] = NewEmailAdapter("", nil)
	}
	return svc, nil
}

// Hub returns the live SSEHub backing /v1/notify/stream.
func (s *Service) Hub() *SSEHub { return s.hub }

// GetPreferences returns the user's preferences (falling back to global then defaults).
func (s *Service) GetPreferences(ctx context.Context, principalID, repoID string) (Preferences, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Preferences{}, err
	}
	if strings.TrimSpace(principalID) == "" {
		return Preferences{}, ErrMissingPrincipal
	}
	prefs, err := s.store.GetPreferences(ctx, tenantID, principalID, repoID)
	if errors.Is(err, ErrNotFound) && repoID != "" {
		prefs, err = s.store.GetPreferences(ctx, tenantID, principalID, "")
	}
	if errors.Is(err, ErrNotFound) {
		return DefaultPreferences(tenantID, principalID, repoID), nil
	}
	return prefs, err
}

// UpdatePreferences validates and persists a user's notification preferences.
func (s *Service) UpdatePreferences(ctx context.Context, principalID string, in Preferences) (Preferences, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return Preferences{}, err
	}
	if strings.TrimSpace(principalID) == "" {
		return Preferences{}, ErrMissingPrincipal
	}
	if err := ValidateQuietHours(in.QuietHours); err != nil {
		return Preferences{}, err
	}
	if in.DefaultLevel == "" {
		in.DefaultLevel = NotificationLevelParticipating
	}
	if in.DigestCadence == "" {
		in.DigestCadence = DigestCadenceInstant
	}
	if in.QuietHours.Timezone == "" {
		in.QuietHours.Timezone = "UTC"
	}
	if len(in.Channels) == 0 {
		in.Channels = map[ChannelKind]bool{
			ChannelInApp: true,
			ChannelEmail: true,
		}
	}

	now := s.now()
	existing, err := s.store.GetPreferences(ctx, tenantID, principalID, in.RepoID)
	if err == nil {
		in.ID = existing.ID
		in.CreatedAt = existing.CreatedAt
	} else {
		rawID, idErr := id.NewID()
		if idErr != nil {
			return Preferences{}, idErr
		}
		in.ID = "npref_" + rawID
		in.CreatedAt = now
	}
	in.TenantID = tenantID
	in.PrincipalID = principalID
	in.UpdatedAt = now

	if err := s.store.UpsertPreferences(ctx, in); err != nil {
		return Preferences{}, err
	}
	return in, nil
}

// ListInbox returns a principal's inbox items and unread badge count.
func (s *Service) ListInbox(ctx context.Context, principalID string, state InboxItemState, limit int) ([]InboxItem, int, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(principalID) == "" {
		return nil, 0, ErrMissingPrincipal
	}
	return s.store.ListInboxItems(ctx, tenantID, principalID, state, limit)
}

// MarkInboxRead marks a single notification read for the authenticated principal.
func (s *Service) MarkInboxRead(ctx context.Context, principalID, notificationID string) (InboxItem, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return InboxItem{}, err
	}
	if strings.TrimSpace(principalID) == "" {
		return InboxItem{}, ErrMissingPrincipal
	}
	return s.store.MarkInboxItemRead(ctx, tenantID, principalID, notificationID, s.now())
}

// MarkAllInboxRead marks all unread notifications read up to before.
func (s *Service) MarkAllInboxRead(ctx context.Context, principalID string, before time.Time) (int, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(principalID) == "" {
		return 0, ErrMissingPrincipal
	}
	return s.store.MarkAllInboxRead(ctx, tenantID, principalID, before)
}

// ArchiveInboxItem moves a notification out of the active inbox.
func (s *Service) ArchiveInboxItem(ctx context.Context, principalID, notificationID string) (InboxItem, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return InboxItem{}, err
	}
	if strings.TrimSpace(principalID) == "" {
		return InboxItem{}, ErrMissingPrincipal
	}
	return s.store.ArchiveInboxItem(ctx, tenantID, principalID, notificationID, s.now())
}

// ProcessEvent evaluates RBAC visibility, user preferences, quiet hours, digest batching,
// in-app inbox persistence, and pluggable ChannelAdapter dispatch for a platform event.
func (s *Service) ProcessEvent(ctx context.Context, ev NotificationEvent) (int, error) {
	if strings.TrimSpace(ev.TenantID) == "" {
		return 0, fmt.Errorf("%w: tenant_id is required", ErrInvalidArgument)
	}

	// Instant stream termination & digest purge on principal revocation.
	if ev.TriggerType == "auth.principal_revoked" || ev.TriggerType == "auth.principal.revoked" {
		target := strings.TrimSpace(ev.RevokedPrincipalID)
		if target == "" && len(ev.CandidatePrincipals) > 0 {
			target = ev.CandidatePrincipals[0]
		}
		if target != "" {
			s.RevokePrincipal(ev.TenantID, target)
		}
		return 0, nil
	}

	candidates := dedupeStrings(append(slices.Clone(ev.CandidatePrincipals), ev.MentionedPrincipals...))
	if len(candidates) == 0 {
		return 0, nil
	}

	// Strict RBAC leak-prevention filter before persisting or dispatching anything.
	allowed := candidates
	if ev.RepoID != "" {
		var err error
		allowed, err = s.access.FilterAuthorized(ctx, ev.TenantID, ev.RepoID, "repo:read", candidates)
		if err != nil {
			// Fail closed: never leak private PR titles/comments if auth check fails.
			return 0, fmt.Errorf("rbac filter failed (fail-closed): %w", err)
		}
	}
	if len(allowed) == 0 {
		return 0, nil
	}

	now := s.now()
	occurred := ev.OccurredAt
	if occurred.IsZero() {
		occurred = now
	}
	ctxWithTenant := tenant.WithTenant(ctx, ev.TenantID)
	deliveredUsers := 0

	for _, principalID := range allowed {
		prefs, err := s.GetPreferences(ctxWithTenant, principalID, ev.RepoID)
		if err != nil {
			s.logger.Warn("load notify preferences failed", "principal_id", principalID, "err", err)
			continue
		}
		if !shouldNotifyForLevel(prefs.DefaultLevel, ev, principalID) {
			continue
		}

		rawItemID, err := id.NewID()
		if err != nil {
			return deliveredUsers, err
		}
		item := InboxItem{
			ID:          "ntf_" + rawItemID,
			TenantID:    ev.TenantID,
			PrincipalID: principalID,
			RepoID:      ev.RepoID,
			EventID:     ev.EventID,
			ThreadKey:   ev.ThreadKey,
			TriggerType: ev.TriggerType,
			Title:       ev.Title,
			BodySnippet: ev.BodySnippet,
			DeepLinkURL: ev.DeepLinkURL,
			State:       InboxItemStateUnread,
			CreatedAt:   occurred,
		}
		created, err := s.store.CreateInboxItem(ctx, item)
		if err != nil {
			s.logger.Error("persist inbox item failed", "principal_id", principalID, "err", err)
			continue
		}
		if !created {
			continue // Duplicate JetStream event already processed for this principal.
		}
		deliveredUsers++

		inQuiet := IsWithinQuietHours(prefs.QuietHours, now) && !ShouldBypassQuietHours(prefs.QuietHours, ev.TriggerType)
		rendered := RenderedNotification{
			NotificationID: item.ID,
			TenantID:       ev.TenantID,
			PrincipalID:    principalID,
			RepoID:         ev.RepoID,
			EventID:        ev.EventID,
			ThreadKey:      ev.ThreadKey,
			TriggerType:    ev.TriggerType,
			Title:          ev.Title,
			BodySnippet:    ev.BodySnippet,
			DeepLinkURL:    ev.DeepLinkURL,
			Silent:         inQuiet,
			OccurredAt:     occurred,
		}

		// Always evaluate in_app if enabled (silent during quiet hours: inbox persisted, no toast).
		if enabled, ok := prefs.Channels[ChannelInApp]; !ok || enabled {
			s.dispatchChannel(ctx, item, ChannelInApp, rendered)
		}

		// External channels respect quiet hours and digest cadence.
		deferExt, deferStatus := ShouldDeferExternal(prefs, ev.TriggerType, now)
		for ch, enabled := range prefs.Channels {
			if !enabled || ch == ChannelInApp {
				continue
			}
			if _, registered := s.adapters[ch]; !registered {
				continue
			}
			if deferExt {
				s.enqueueDigest(DigestItem{
					TenantID:     ev.TenantID,
					PrincipalID:  principalID,
					RepoID:       ev.RepoID,
					InboxItemID:  item.ID,
					Channel:      ch,
					Notification: rendered,
					QueuedAt:     now,
				})
				s.recordDelivery(ctx, item, ch, deferStatus, "", "")
				continue
			}
			s.dispatchChannel(ctx, item, ch, rendered)
		}
	}

	return deliveredUsers, nil
}

// ProcessOrgInviteEvent delivers an immediate transactional organization invitation email,
// bypassing quiet hours, digest batching, and repo RBAC checks (the invitee is not yet a member).
// The raw invitation token is NEVER written to structured logs.
func (s *Service) ProcessOrgInviteEvent(ctx context.Context, ev OrgInviteEvent) error {
	if strings.TrimSpace(ev.TenantID) == "" || strings.TrimSpace(ev.Email) == "" || strings.TrimSpace(ev.Token) == "" {
		return fmt.Errorf("%w: tenant_id, email, and token are required for org invite", ErrInvalidArgument)
	}
	dedupKey := ev.TenantID + ":" + ev.EventID + ":" + ev.InviteID
	if ev.EventID != "" {
		s.inviteDedupMu.Lock()
		if _, seen := s.inviteDedupSet[dedupKey]; seen {
			s.inviteDedupMu.Unlock()
			return nil
		}
		s.inviteDedupSet[dedupKey] = struct{}{}
		s.inviteDedupMu.Unlock()
	}

	adapter, ok := s.adapters[ChannelEmail]
	if !ok {
		return fmt.Errorf("%w: email channel adapter not configured", ErrInvalidArgument)
	}

	orgName := strings.TrimSpace(ev.OrgDisplayName)
	if orgName == "" {
		orgName = strings.TrimSpace(ev.OrgSlug)
	}
	acceptPath := "/invitations/" + strings.TrimSpace(ev.Token)
	acceptURL := acceptPath
	if s.webBaseURL != "" {
		acceptURL = s.webBaseURL + acceptPath
	}
	expiryStr := "7 days"
	if !ev.ExpiresAt.IsZero() {
		expiryStr = ev.ExpiresAt.UTC().Format(time.RFC3339)
	}
	occurred := ev.OccurredAt
	if occurred.IsZero() {
		occurred = s.now()
	}

	rendered := RenderedNotification{
		NotificationID: "inv_" + ev.InviteID,
		TenantID:       ev.TenantID,
		PrincipalID:    strings.TrimSpace(ev.Email),
		EventID:        ev.EventID,
		ThreadKey:      fmt.Sprintf("%s:org:%s:invite:%s", ev.TenantID, ev.OrgSlug, ev.InviteID),
		TriggerType:    "auth.org.invite_created",
		Title:          fmt.Sprintf("You're invited to join %s on Stravin", orgName),
		BodySnippet: fmt.Sprintf(
			"%s invited you to join %s (%s) with the %s role. Accept this invitation before %s.",
			ev.InvitedBy, orgName, ev.OrgSlug, ev.Role, expiryStr,
		),
		DeepLinkURL: acceptURL,
		Silent:      false,
		Metadata: map[string]string{
			"org_slug":  ev.OrgSlug,
			"org_name":  orgName,
			"invite_id": ev.InviteID,
			"role":      ev.Role,
			"inviter":   ev.InvitedBy,
			"expires":   expiryStr,
		},
		OccurredAt: occurred,
	}

	receipt, err := adapter.Deliver(ctx, rendered)
	if err != nil {
		if ev.EventID != "" {
			s.inviteDedupMu.Lock()
			delete(s.inviteDedupSet, dedupKey)
			s.inviteDedupMu.Unlock()
		}
		// Never log ev.Token or acceptURL.
		s.logger.Error("transactional org invite email failed",
			"tenant_id", ev.TenantID,
			"org_slug", ev.OrgSlug,
			"invite_id", ev.InviteID,
			"role", ev.Role,
			"token", "[REDACTED]",
			"err", err,
		)
		return err
	}

	// Never log ev.Token or acceptURL.
	s.logger.Info("transactional org invite email dispatched",
		"tenant_id", ev.TenantID,
		"org_slug", ev.OrgSlug,
		"invite_id", ev.InviteID,
		"role", ev.Role,
		"token", "[REDACTED]",
		"provider_message_id", receipt.ProviderMessageID,
	)
	return nil
}

// RevokePrincipal immediately closes active SSE streams and purges pending digest items.
func (s *Service) RevokePrincipal(tenantID, principalID string) {
	s.hub.RevokePrincipal(tenantID, principalID)
	s.digestMu.Lock()
	delete(s.digestQueue, principalKey(tenantID, principalID))
	s.digestMu.Unlock()
}

// PendingDigestCount returns the number of queued digest/quiet-hours notifications for a principal.
func (s *Service) PendingDigestCount(tenantID, principalID string) int {
	s.digestMu.Lock()
	defer s.digestMu.Unlock()
	return len(s.digestQueue[principalKey(tenantID, principalID)])
}

// FlushDigest re-verifies RBAC via stravin-auth for every buffered item before dispatching,
// guaranteeing users removed from a private repo during quiet hours / digest windows receive zero leaks.
func (s *Service) FlushDigest(ctx context.Context, tenantID, principalID string) (int, error) {
	key := principalKey(tenantID, principalID)
	s.digestMu.Lock()
	items := s.digestQueue[key]
	delete(s.digestQueue, key)
	s.digestMu.Unlock()

	flushed := 0
	for _, di := range items {
		if di.RepoID != "" {
			allowed, err := s.access.FilterAuthorized(ctx, tenantID, di.RepoID, "repo:read", []string{principalID})
			if err != nil {
				return flushed, fmt.Errorf("rbac re-check during digest flush: %w", err)
			}
			if !slices.Contains(allowed, principalID) {
				s.recordDelivery(ctx, InboxItem{
					ID:          di.InboxItemID,
					TenantID:    tenantID,
					PrincipalID: principalID,
				}, di.Channel, ChannelDeliveryStatusDroppedRBAC, "", "access revoked prior to digest flush")
				continue
			}
		}

		adapter, ok := s.adapters[di.Channel]
		if !ok {
			continue
		}
		di.Notification.Silent = false
		receipt, err := adapter.Deliver(ctx, di.Notification)
		if err != nil {
			s.recordDelivery(ctx, InboxItem{
				ID:          di.InboxItemID,
				TenantID:    tenantID,
				PrincipalID: principalID,
			}, di.Channel, ChannelDeliveryStatusFailed, "", err.Error())
			continue
		}
		s.recordDelivery(ctx, InboxItem{
			ID:          di.InboxItemID,
			TenantID:    tenantID,
			PrincipalID: principalID,
		}, di.Channel, ChannelDeliveryStatusDelivered, receipt.ProviderMessageID, "")
		flushed++
	}
	return flushed, nil
}

func (s *Service) enqueueDigest(item DigestItem) {
	key := principalKey(item.TenantID, item.PrincipalID)
	s.digestMu.Lock()
	s.digestQueue[key] = append(s.digestQueue[key], item)
	s.digestMu.Unlock()
}

func (s *Service) dispatchChannel(ctx context.Context, item InboxItem, ch ChannelKind, rendered RenderedNotification) {
	adapter, ok := s.adapters[ch]
	if !ok {
		return
	}
	receipt, err := adapter.Deliver(ctx, rendered)
	if err != nil {
		s.logger.Warn("channel delivery failed", "channel", ch, "principal_id", item.PrincipalID, "err", err)
		s.recordDelivery(ctx, item, ch, ChannelDeliveryStatusFailed, "", err.Error())
		return
	}
	s.recordDelivery(ctx, item, ch, ChannelDeliveryStatusDelivered, receipt.ProviderMessageID, "")
}

func (s *Service) recordDelivery(ctx context.Context, item InboxItem, ch ChannelKind, status ChannelDeliveryStatus, providerMsgID, errMsg string) {
	rawID, _ := id.NewID()
	now := s.now()
	d := ChannelDelivery{
		ID:                "ndel_" + rawID,
		TenantID:          item.TenantID,
		InboxItemID:       item.ID,
		PrincipalID:       item.PrincipalID,
		Channel:           ch,
		Status:            status,
		ProviderMessageID: providerMsgID,
		AttemptCount:      1,
		ErrorMessage:      errMsg,
		CreatedAt:         now,
	}
	if status == ChannelDeliveryStatusDelivered {
		d.DeliveredAt = &now
	}
	_ = s.store.SaveChannelDelivery(ctx, d)
	if c, err := otel.Meter("stravin-notify").Int64Counter("stravin_notify_dispatches_total"); err == nil {
		c.Add(ctx, 1, metric.WithAttributes(
			attribute.String("channel", string(ch)),
			attribute.String("status", string(status)),
		))
	}
}

func shouldNotifyForLevel(level NotificationLevel, ev NotificationEvent, principalID string) bool {
	if ev.TriggerType == "auth.security_alert" {
		return true
	}
	switch level {
	case NotificationLevelMute:
		return false
	case NotificationLevelMention:
		return slices.Contains(ev.MentionedPrincipals, principalID)
	default:
		return true
	}
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}
