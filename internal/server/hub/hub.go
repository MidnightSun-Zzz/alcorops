package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/alcorops/alcorops/internal/shared/protocol"
	"github.com/alcorops/alcorops/internal/shared/tunnel"
)

type nodeEntry struct {
	session           *yamux.Session
	client            *http.Client
	connected         time.Time
	receivedHeartbeat bool
}

type Hub struct {
	mu          sync.RWMutex
	conns       map[string]*nodeEntry
	snapshots   map[string]protocol.HeartbeatPayload
	subscribers map[chan struct{}]struct{}
}

func New() *Hub {
	return &Hub{
		conns:       make(map[string]*nodeEntry),
		snapshots:   make(map[string]protocol.HeartbeatPayload),
		subscribers: make(map[chan struct{}]struct{}),
	}
}

// Attach registers a node's yamux session and blocks serving inbound heartbeats
// from the agent until the tunnel disconnects.
func (h *Hub) Attach(nodeID string, sess *yamux.Session, onHeartbeat func(protocol.HeartbeatPayload)) error {
	entry := &nodeEntry{
		session:   sess,
		client:    tunnel.NewHTTPClient(sess, 0),
		connected: time.Now().UTC(),
	}

	h.mu.Lock()
	if old, exists := h.conns[nodeID]; exists && old.session != nil {
		_ = old.session.Close()
	}
	h.conns[nodeID] = entry
	h.mu.Unlock()
	h.notify()

	defer func() {
		h.mu.Lock()
		if cur, ok := h.conns[nodeID]; ok && cur == entry {
			delete(h.conns, nodeID)
		}
		h.mu.Unlock()
		_ = sess.Close()
		h.notify()
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/internal/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		var hb protocol.HeartbeatPayload
		if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hb.NodeID = nodeID
		protocol.MaskAppsSecretEnv(hb.Apps)
		h.mu.Lock()
		if h.conns[nodeID] != entry {
			h.mu.Unlock()
			w.WriteHeader(http.StatusConflict)
			return
		}
		entry.receivedHeartbeat = true
		h.snapshots[nodeID] = hb

		h.mu.Unlock()
		if onHeartbeat != nil {
			onHeartbeat(hb)
		}
		h.notify()
		w.WriteHeader(http.StatusOK)
	})

	srv := &http.Server{Handler: mux}
	return srv.Serve(sess)
}

func (h *Hub) ClientFor(nodeID string) (*http.Client, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry, ok := h.conns[nodeID]
	if !ok || entry.session == nil || entry.session.IsClosed() {
		return nil, fmt.Errorf("node %q is offline", nodeID)
	}
	return entry.client, nil
}

func (h *Hub) IsOnline(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry, ok := h.conns[nodeID]
	return ok && entry.session != nil && !entry.session.IsClosed()
}

// Disconnect terminates a live node tunnel session and clears its cached snapshot.
func (h *Hub) Disconnect(nodeID string) {
	h.mu.Lock()
	entry, ok := h.conns[nodeID]
	if ok {
		delete(h.conns, nodeID)
	}
	delete(h.snapshots, nodeID)
	h.mu.Unlock()
	if ok && entry != nil && entry.session != nil {
		_ = entry.session.Close()
	}
	h.notify()
	h.notify()
}

func (h *Hub) Snapshot(nodeID string) (protocol.HeartbeatPayload, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.snapshots[nodeID]
	return s, ok
}

// ConnectedHeartbeat returns a snapshot only if the current tunnel has sent it.
func (h *Hub) ConnectedHeartbeat(nodeID string) (protocol.HeartbeatPayload, time.Time, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry := h.conns[nodeID]
	if entry == nil || entry.session.IsClosed() || !entry.receivedHeartbeat {
		return protocol.HeartbeatPayload{}, time.Time{}, false
	}
	return h.snapshots[nodeID], entry.connected, true
}

func (h *Hub) AllSnapshots() map[string]protocol.HeartbeatPayload {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]protocol.HeartbeatPayload, len(h.snapshots))
	for k, v := range h.snapshots {
		out[k] = v
	}
	return out
}

func (h *Hub) UpdateSnapshotApps(nodeID string, apps []protocol.AppSummary) {
	protocol.MaskAppsSecretEnv(apps)
	h.mu.Lock()
	snap, ok := h.snapshots[nodeID]
	if ok {
		copied := make([]protocol.AppSummary, len(apps))
		copy(copied, apps)
		for i := range copied {
			copied[i].NodeID = nodeID
		}
		snap.Apps = copied
		snap.Timestamp = time.Now().UTC()
		h.snapshots[nodeID] = snap
	}
	h.mu.Unlock()
	if ok {
		h.notify()
	}
}

func (h *Hub) PatchAppSettings(nodeID, appID string, multiInstance bool, name string) {
	h.mu.Lock()
	snap, ok := h.snapshots[nodeID]
	updated := false
	if ok && len(snap.Apps) > 0 {
		copied := make([]protocol.AppSummary, len(snap.Apps))
		copy(copied, snap.Apps)
		for i := range copied {
			if copied[i].ID == appID {
				copied[i].MultiInstance = multiInstance
				if name != "" {
					copied[i].Name = name
				}
				updated = true
			}
		}
		if updated {
			snap.Apps = copied
			snap.Timestamp = time.Now().UTC()
			h.snapshots[nodeID] = snap
		}
	}
	h.mu.Unlock()
	if updated {
		h.notify()
	}
}

func (h *Hub) Subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	h.subscribers[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subscribers, ch)
		h.mu.Unlock()
	}
}

func (h *Hub) notify() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
