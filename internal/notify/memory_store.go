package notify

import (
	"context"
	"maps"
	"sort"
	"sync"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// MemoryStore is a thread-safe in-memory Store with strict tenant & principal isolation.
type MemoryStore struct {
	mu         sync.RWMutex
	prefs      map[string]Preferences
	inbox      map[string]InboxItem
	inboxDedup map[string]string // tenant\x00event\x00principal -> itemID
	deliveries map[string]ChannelDelivery
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		prefs:      make(map[string]Preferences),
		inbox:      make(map[string]InboxItem),
		inboxDedup: make(map[string]string),
		deliveries: make(map[string]ChannelDelivery),
	}
}

func prefKey(tenantID, principalID, repoID string) string {
	return tenantID + "\x00" + principalID + "\x00" + repoID
}

func itemKey(tenantID, id string) string {
	return tenantID + "\x00" + id
}

func dedupKey(tenantID, eventID, principalID string) string {
	return tenantID + "\x00" + eventID + "\x00" + principalID
}

func clonePrefs(p Preferences) Preferences {
	if p.Channels != nil {
		p.Channels = maps.Clone(p.Channels)
	}
	return p
}

func (m *MemoryStore) GetPreferences(_ context.Context, tenantID, principalID, repoID string) (Preferences, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.prefs[prefKey(tenantID, principalID, repoID)]
	if !ok || !tenant.Match(tenantID, p.TenantID) {
		return Preferences{}, ErrNotFound
	}
	return clonePrefs(p), nil
}

func (m *MemoryStore) UpsertPreferences(_ context.Context, prefs Preferences) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prefs[prefKey(prefs.TenantID, prefs.PrincipalID, prefs.RepoID)] = clonePrefs(prefs)
	return nil
}

func (m *MemoryStore) CreateInboxItem(_ context.Context, item InboxItem) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dk := dedupKey(item.TenantID, item.EventID, item.PrincipalID)
	if _, exists := m.inboxDedup[dk]; exists {
		return false, nil
	}
	m.inbox[itemKey(item.TenantID, item.ID)] = item
	m.inboxDedup[dk] = item.ID
	return true, nil
}

func (m *MemoryStore) ListInboxItems(_ context.Context, tenantID, principalID string, state InboxItemState, limit int) ([]InboxItem, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var (
		out         []InboxItem
		unreadCount int
	)
	for _, it := range m.inbox {
		if !tenant.Match(tenantID, it.TenantID) || it.PrincipalID != principalID {
			continue
		}
		if it.State == InboxItemStateUnread {
			unreadCount++
		}
		if state != "" && it.State != state {
			continue
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, unreadCount, nil
}

func (m *MemoryStore) MarkInboxItemRead(_ context.Context, tenantID, principalID, itemID string, readAt time.Time) (InboxItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := itemKey(tenantID, itemID)
	it, ok := m.inbox[k]
	if !ok || !tenant.Match(tenantID, it.TenantID) || it.PrincipalID != principalID {
		return InboxItem{}, ErrNotFound
	}
	it.State = InboxItemStateRead
	it.ReadAt = &readAt
	m.inbox[k] = it
	return it, nil
}

func (m *MemoryStore) MarkAllInboxRead(_ context.Context, tenantID, principalID string, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	updated := 0
	now := time.Now().UTC()
	for k, it := range m.inbox {
		if !tenant.Match(tenantID, it.TenantID) || it.PrincipalID != principalID {
			continue
		}
		if it.State != InboxItemStateUnread {
			continue
		}
		if !before.IsZero() && it.CreatedAt.After(before) {
			continue
		}
		it.State = InboxItemStateRead
		it.ReadAt = &now
		m.inbox[k] = it
		updated++
	}
	return updated, nil
}

func (m *MemoryStore) ArchiveInboxItem(_ context.Context, tenantID, principalID, itemID string, archivedAt time.Time) (InboxItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := itemKey(tenantID, itemID)
	it, ok := m.inbox[k]
	if !ok || !tenant.Match(tenantID, it.TenantID) || it.PrincipalID != principalID {
		return InboxItem{}, ErrNotFound
	}
	it.State = InboxItemStateArchived
	it.ArchivedAt = &archivedAt
	m.inbox[k] = it
	return it, nil
}

func (m *MemoryStore) SaveChannelDelivery(_ context.Context, d ChannelDelivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliveries[itemKey(d.TenantID, d.ID)] = d
	return nil
}

func (m *MemoryStore) ListChannelDeliveries(_ context.Context, tenantID, inboxItemID string, limit int) ([]ChannelDelivery, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ChannelDelivery
	for _, d := range m.deliveries {
		if !tenant.Match(tenantID, d.TenantID) {
			continue
		}
		if inboxItemID != "" && d.InboxItemID != inboxItemID {
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
