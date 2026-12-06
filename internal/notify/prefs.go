package notify

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultPreferences returns sensible defaults for a user who has not customized settings.
func DefaultPreferences(tenantID, principalID, repoID string) Preferences {
	now := time.Now().UTC()
	return Preferences{
		TenantID:      tenantID,
		PrincipalID:   principalID,
		RepoID:        repoID,
		DefaultLevel:  NotificationLevelParticipating,
		DigestCadence: DigestCadenceInstant,
		QuietHours: QuietHours{
			Enabled:             false,
			Timezone:            "UTC",
			AllowSecurityAlerts: true,
		},
		Channels: map[ChannelKind]bool{
			ChannelInApp: true,
			ChannelEmail: true,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// ValidateQuietHours validates quiet-hours start/end HH:MM format and IANA timezone.
func ValidateQuietHours(qh QuietHours) error {
	if !qh.Enabled {
		return nil
	}
	if _, err := parseHHMM(qh.StartLocal); err != nil {
		return fmt.Errorf("%w: invalid quiet_hours.start_local: %w", ErrInvalidArgument, err)
	}
	if _, err := parseHHMM(qh.EndLocal); err != nil {
		return fmt.Errorf("%w: invalid quiet_hours.end_local: %w", ErrInvalidArgument, err)
	}
	tz := strings.TrimSpace(qh.Timezone)
	if tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return fmt.Errorf("%w: invalid quiet_hours.timezone %q: %w", ErrInvalidArgument, tz, err)
		}
	}
	return nil
}

// IsWithinQuietHours reports whether now falls inside qh's local quiet window,
// supporting both same-day (e.g. 09:00-17:00) and overnight wrap-around (e.g. 22:00-07:00) windows.
func IsWithinQuietHours(qh QuietHours, now time.Time) bool {
	if !qh.Enabled {
		return false
	}
	startMin, err := parseHHMM(qh.StartLocal)
	if err != nil {
		return false
	}
	endMin, err := parseHHMM(qh.EndLocal)
	if err != nil {
		return false
	}
	loc := time.UTC
	if tz := strings.TrimSpace(qh.Timezone); tz != "" {
		if loaded, loadErr := time.LoadLocation(tz); loadErr == nil {
			loc = loaded
		}
	}
	localNow := now.In(loc)
	curMin := localNow.Hour()*60 + localNow.Minute()

	if startMin == endMin {
		return true // full 24h quiet window
	}
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	// Overnight wrap-around (e.g., 22:00 -> 07:00).
	return curMin >= startMin || curMin < endMin
}

// IsHighPriorityTrigger reports whether triggerType is a high-priority security or governance alert
// that bypasses digest batching, mute filters, and (when allowed) quiet hours (ADR-0007 §4.6).
func IsHighPriorityTrigger(triggerType string) bool {
	switch strings.TrimSpace(triggerType) {
	case "auth.security_alert",
		"gate.rule.bypassed",
		"gate.ruleset.enforcement_downgraded",
		"gate.audit.verification_failed":
		return true
	default:
		return false
	}
}

// ShouldBypassQuietHours reports whether a critical security or governance alert bypasses quiet hours.
func ShouldBypassQuietHours(qh QuietHours, triggerType string) bool {
	return qh.AllowSecurityAlerts && IsHighPriorityTrigger(triggerType)
}

// ShouldDeferExternal determines whether external channel delivery should be deferred
// into the digest queue due to quiet hours or hourly/daily digest batching.
func ShouldDeferExternal(prefs Preferences, triggerType string, now time.Time) (bool, ChannelDeliveryStatus) {
	if IsWithinQuietHours(prefs.QuietHours, now) && !ShouldBypassQuietHours(prefs.QuietHours, triggerType) {
		return true, ChannelDeliveryStatusHeldQuietHours
	}
	if IsHighPriorityTrigger(triggerType) {
		return false, ""
	}
	if prefs.DigestCadence == DigestCadenceHourly || prefs.DigestCadence == DigestCadenceDaily {
		return true, ChannelDeliveryStatusPending
	}
	return false, ""
}

func parseHHMM(raw string) (int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("expected HH:MM, got %q", raw)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour in %q", raw)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute in %q", raw)
	}
	return h*60 + m, nil
}
