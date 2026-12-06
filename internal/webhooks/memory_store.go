package webhooks

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"stravin.dev/platform/pkg/tenant"
)

// MemoryStore is an in-memory, thread-safe Store implementation with strict tenant isolation.
type MemoryStore struct {
	mu         sync.RWMutex
	endpoints  map[string]Endpoint
	deliveries map[string]Delivery
	dlq        map[string]DLQEntry
}

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		endpoints:  make(map[string]Endpoint),
		deliveries: make(map[string]Delivery),
		dlq:        make(map[string]DLQEntry),
	}
}

func compositeKey(tenantID, id string) string {
	return tenantID + "\x00" + id
}

func cloneEndpoint(ep Endpoint) Endpoint {
	ep.Events = slices.Clone(ep.Events)
	ep.RefGlobs = slices.Clone(ep.RefGlobs)
	ep.SigningSecretCiphertext = slices.Clone(ep.SigningSecretCiphertext)
	ep.PreviousSecretCiphertext = slices.Clone(ep.PreviousSecretCiphertext)
	return ep
}

func cloneDelivery(d Delivery) Delivery {
	if d.RequestHeaders != nil {
		d.RequestHeaders = maps.Clone(d.RequestHeaders)
	}
	return d
}

func cloneDLQ(e DLQEntry) DLQEntry {
	e.PayloadJSON = slices.Clone(e.PayloadJSON)
	return e
}

func (m *MemoryStore) CreateEndpoint(_ context.Context, ep Endpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endpoints[compositeKey(ep.TenantID, ep.ID)] = cloneEndpoint(ep)
	return nil
}

func (m *MemoryStore) GetEndpoint(_ context.Context, tenantID, endpointID string) (Endpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ep, ok := m.endpoints[compositeKey(tenantID, endpointID)]
	if !ok || !tenant.Match(tenantID, ep.TenantID) {
		return Endpoint{}, ErrNotFound
	}
	return cloneEndpoint(ep), nil
}

func (m *MemoryStore) ListEndpoints(_ context.Context, tenantID, repoID string) ([]Endpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Endpoint
	for _, ep := range m.endpoints {
		if !tenant.Match(tenantID, ep.TenantID) {
			continue
		}
		if repoID != "" && ep.RepoID != repoID && ep.RepoID != "*" {
			continue
		}
		out = append(out, cloneEndpoint(ep))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) UpdateEndpoint(_ context.Context, ep Endpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := compositeKey(ep.TenantID, ep.ID)
	existing, ok := m.endpoints[key]
	if !ok || !tenant.Match(ep.TenantID, existing.TenantID) {
		return ErrNotFound
	}
	m.endpoints[key] = cloneEndpoint(ep)
	return nil
}

func (m *MemoryStore) DeleteEndpoint(_ context.Context, tenantID, endpointID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := compositeKey(tenantID, endpointID)
	existing, ok := m.endpoints[key]
	if !ok || !tenant.Match(tenantID, existing.TenantID) {
		return ErrNotFound
	}
	delete(m.endpoints, key)
	return nil
}

func (m *MemoryStore) MatchEndpoints(_ context.Context, tenantID, repoID, eventType string) ([]Endpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Endpoint
	for _, ep := range m.endpoints {
		if !tenant.Match(tenantID, ep.TenantID) || !ep.Active {
			continue
		}
		if ep.RepoID != "*" && repoID != "" && ep.RepoID != repoID {
			continue
		}
		if !matchesEventType(ep.Events, eventType) {
			continue
		}
		out = append(out, cloneEndpoint(ep))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func matchesEventType(subscribed []string, eventType string) bool {
	optIn := IsOptInEvent(eventType)
	for _, ev := range subscribed {
		if ev == eventType {
			return true
		}
		if optIn {
			continue
		}
		if ev == "*" {
			return true
		}
		if prefix, ok := strings.CutSuffix(ev, ".*"); ok && strings.HasPrefix(eventType, prefix+".") {
			return true
		}
	}
	return false
}

func (m *MemoryStore) SaveDelivery(_ context.Context, d Delivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliveries[compositeKey(d.TenantID, d.ID)] = cloneDelivery(d)
	return nil
}

func (m *MemoryStore) GetDelivery(_ context.Context, tenantID, deliveryID string) (Delivery, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.deliveries[compositeKey(tenantID, deliveryID)]
	if !ok || !tenant.Match(tenantID, d.TenantID) {
		return Delivery{}, ErrNotFound
	}
	return cloneDelivery(d), nil
}

func (m *MemoryStore) ListDeliveries(_ context.Context, tenantID, endpointID string, status DeliveryStatus, limit int) ([]Delivery, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Delivery
	for _, d := range m.deliveries {
		if !tenant.Match(tenantID, d.TenantID) {
			continue
		}
		if endpointID != "" && d.EndpointID != endpointID {
			continue
		}
		if status != "" && d.Status != status {
			continue
		}
		out = append(out, cloneDelivery(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) SaveDLQEntry(_ context.Context, entry DLQEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dlq[compositeKey(entry.TenantID, entry.ID)] = cloneDLQ(entry)
	return nil
}

func (m *MemoryStore) GetDLQEntry(_ context.Context, tenantID, dlqID string) (DLQEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.dlq[compositeKey(tenantID, dlqID)]
	if !ok || !tenant.Match(tenantID, e.TenantID) {
		return DLQEntry{}, ErrNotFound
	}
	return cloneDLQ(e), nil
}

func (m *MemoryStore) GetDLQEntryByDeliveryID(_ context.Context, tenantID, deliveryID string) (DLQEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.dlq {
		if tenant.Match(tenantID, e.TenantID) && e.DeliveryID == deliveryID {
			return cloneDLQ(e), nil
		}
	}
	return DLQEntry{}, ErrNotFound
}

func (m *MemoryStore) ListDLQEntries(_ context.Context, tenantID, repoID, endpointID string, limit int) ([]DLQEntry, error) {
	repoID = strings.TrimSpace(repoID)
	endpointID = strings.TrimSpace(endpointID)
	if repoID == "" {
		return nil, ErrInvalidArgument
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []DLQEntry
	for _, e := range m.dlq {
		if !tenant.Match(tenantID, e.TenantID) {
			continue
		}
		if endpointID != "" && e.EndpointID != endpointID {
			continue
		}
		if repoID != "*" {
			ep, ok := m.endpoints[compositeKey(tenantID, e.EndpointID)]
			if !ok || !tenant.Match(tenantID, ep.TenantID) || ep.RepoID != repoID {
				continue
			}
		}
		out = append(out, cloneDLQ(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeadLetteredAt.After(out[j].DeadLetteredAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) MarkDLQReplayed(_ context.Context, tenantID, dlqID string, replayedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := compositeKey(tenantID, dlqID)
	e, ok := m.dlq[key]
	if !ok || !tenant.Match(tenantID, e.TenantID) {
		return ErrNotFound
	}
	e.ReplayedAt = &replayedAt
	m.dlq[key] = e
	return nil
}
