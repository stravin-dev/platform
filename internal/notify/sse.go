package notify

import (
	"encoding/json"
	"sync"
)

// SSEEvent is a server-sent event pushed to connected browser/CLI clients.
type SSEEvent struct {
	ID    string          `json:"id"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// SSEHub manages live per-(tenant, principal) SSE subscriptions with instant revocation support.
type SSEHub struct {
	mu   sync.RWMutex
	subs map[string]map[chan SSEEvent]struct{}
}

// NewSSEHub constructs an empty SSEHub.
func NewSSEHub() *SSEHub {
	return &SSEHub{
		subs: make(map[string]map[chan SSEEvent]struct{}),
	}
}

func principalKey(tenantID, principalID string) string {
	return tenantID + "\x00" + principalID
}

// Subscribe registers a buffered event channel for (tenantID, principalID) and returns an unsubscribe func.
func (h *SSEHub) Subscribe(tenantID, principalID string) (<-chan SSEEvent, func()) {
	ch := make(chan SSEEvent, 32)
	key := principalKey(tenantID, principalID)

	h.mu.Lock()
	if h.subs[key] == nil {
		h.subs[key] = make(map[chan SSEEvent]struct{})
	}
	h.subs[key][ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if set, ok := h.subs[key]; ok {
				if _, exists := set[ch]; exists {
					delete(set, ch)
					close(ch)
				}
				if len(set) == 0 {
					delete(h.subs, key)
				}
			}
			h.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// Publish fans out ev to all active subscribers of (tenantID, principalID) without blocking.
func (h *SSEHub) Publish(tenantID, principalID string, ev SSEEvent) int {
	key := principalKey(tenantID, principalID)
	h.mu.RLock()
	defer h.mu.RUnlock()

	set := h.subs[key]
	delivered := 0
	for ch := range set {
		select {
		case ch <- ev:
			delivered++
		default:
			// Slow consumer; drop ephemeral toast while persisted inbox item stays intact.
		}
	}
	return delivered
}

// RevokePrincipal immediately closes all active SSE streams for (tenantID, principalID).
func (h *SSEHub) RevokePrincipal(tenantID, principalID string) int {
	key := principalKey(tenantID, principalID)
	h.mu.Lock()
	defer h.mu.Unlock()

	set := h.subs[key]
	count := len(set)
	for ch := range set {
		close(ch)
	}
	delete(h.subs, key)
	return count
}

// ActiveSubscribers returns the number of open SSE streams for (tenantID, principalID).
func (h *SSEHub) ActiveSubscribers(tenantID, principalID string) int {
	key := principalKey(tenantID, principalID)
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[key])
}
