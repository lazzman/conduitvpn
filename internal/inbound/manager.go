package inbound

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"conduitvpn/internal/config"
	"conduitvpn/internal/egress"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/proxy"
	"conduitvpn/internal/state"
)

const (
	StatusListening = "listening"
	StatusStopped   = "stopped"
	StatusError     = "error"
)

// GroupResolver resolves a RouteGroup ID to its dedicated egress controller.
// Implemented by *manager.Manager.
type GroupResolver interface {
	EgressForGroup(id string) (*egress.Controller, error)
}

// Snapshot is the runtime view of one managed inbound listener.
type Snapshot struct {
	state.Inbound
	Status    string            `json:"status"`
	Error     string            `json:"error,omitempty"`
	ShareURIs map[string]string `json:"share_uris,omitempty"`
}

// Summary is a credential-free runtime summary suitable for /api/state and SSE.
type Summary struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Protocol     string `json:"protocol"`
	Enabled      bool   `json:"enabled"`
	Listen       string `json:"listen"`
	Port         int    `json:"port"`
	RouteGroupID string `json:"route_group_id"`
	Transport    string `json:"transport,omitempty"`
	TLS          bool   `json:"tls"`
	Status       string `json:"status"`
	Error        string `json:"error,omitempty"`
}

// InboundPatch holds optional fields for atomic partial updates to an inbound.
type InboundPatch struct {
	Name         *string
	Protocol     *string
	Enabled      *bool
	Listen       *string
	Port         *int
	RouteGroupID *string
	Username     *string
	Password     *string
	UUID         *string
	Transport    *string
	WSPath       *string
	WSHost       *string
	TLS          *bool
	ServerName   *string
	TLSCertPath  *string
	TLSKeyPath   *string
	ObfsPassword *string
}

type runtimeStatus struct {
	status string
	errMsg string
}

// Manager orchestrates all dynamic proxy inbounds: Go-native HTTP/SOCKS5
// listeners and a unified sing-box runtime for VLESS, VMess, and Hysteria2.
//
// Lock hierarchy: opMu -> manager.Manager.slotsMu (via resolver) -> mu.
// mu is a leaf lock protecting only order, items, and status; resolver calls
// must never run while mu is held so DeleteRouteGroup -> HasBoundGroup cannot
// invert lock order.
type Manager struct {
	cfg      config.Config
	store    *state.Store
	resolver GroupResolver

	opMu         sync.Mutex
	ctx          context.Context
	started      bool
	loadErr      error
	mixedServers map[string]*proxy.Server
	bridges      map[string]*proxy.Server
	bridgePorts  map[string]int
	singbox      singboxEngine
	lastCertSnaps []*certSnapshot

	mu           sync.Mutex
	order        []string
	items        map[string]state.Inbound
	status       map[string]runtimeStatus
	pinnedGroups map[string]int
}

// New initializes the inbound manager, loading inbounds.json or migrating
// legacy LOCAL_PROXY_* and HY2_* environment variables on first run.
func New(cfg config.Config, store *state.Store, resolver GroupResolver) *Manager {
	m := &Manager{
		cfg:          cfg,
		store:        store,
		resolver:     resolver,
		ctx:          context.Background(),
		items:        map[string]state.Inbound{},
		status:       map[string]runtimeStatus{},
		pinnedGroups: map[string]int{},
		mixedServers: map[string]*proxy.Server{},
		bridges:      map[string]*proxy.Server{},
		bridgePorts:  map[string]int{},
	}
	m.singbox = newExecSingboxEngine(m.handleSingboxRuntimeError)
	m.loadInitial()
	return m
}

func (m *Manager) handleSingboxRuntimeError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.order {
		in := m.items[id]
		if !in.Enabled || !isSingboxProtocol(in.Protocol) {
			continue
		}
		if err != nil {
			m.status[id] = runtimeStatus{status: StatusError, errMsg: err.Error()}
		} else {
			m.status[id] = runtimeStatus{status: StatusListening}
		}
	}
}

func (m *Manager) loadInitial() {
	loaded, err := m.store.LoadInbounds()
	fromFile := err == nil
	migrated := false
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			loaded = m.migrateLegacyInbounds()
			migrated = true
		} else {
			m.loadErr = fmt.Errorf("load persisted inbounds: %w", err)
			logx.Error("failed to load persisted inbounds; refusing to overwrite with legacy env", "err", err)
			return
		}
	}
	mutated := false
	for _, raw := range loaded {
		if len(m.order) >= MaxInbounds {
			break
		}
		in, verr := normalizeAndValidate(raw, m.cfg.UIPort, false)
		if verr != nil {
			if migrated {
				m.loadErr = fmt.Errorf("migrate legacy inbound %q (%s:%d): %w (use an IP literal or localhost for LOCAL_PROXY_HOST / HY2_BIND)", raw.ID, raw.Listen, raw.Port, verr)
				logx.Error("legacy inbound migration failed", "id", raw.ID, "listen", raw.Listen, "port", raw.Port, "err", verr)
				return
			}
			logx.Warn("skipping invalid persisted inbound", "id", raw.ID, "err", verr)
			continue
		}
		if _, dup := m.items[in.ID]; dup {
			continue
		}
		missingGroup := false
		if _, err := m.resolver.EgressForGroup(in.RouteGroupID); err != nil {
			logx.Warn("inbound route group missing; disabling inbound to preserve exit isolation", "id", in.ID, "group", in.RouteGroupID)
			if in.Enabled {
				in.Enabled = false
				mutated = true
			}
			missingGroup = true
		}
		m.items[in.ID] = in
		m.order = append(m.order, in.ID)
		if missingGroup {
			m.status[in.ID] = runtimeStatus{
				status: StatusError,
				errMsg: fmt.Sprintf("route group %q not found; inbound disabled to preserve exit isolation", in.RouteGroupID),
			}
		} else if m.cfg.Demo && in.Enabled {
			m.status[in.ID] = runtimeStatus{status: StatusListening}
		} else {
			m.status[in.ID] = runtimeStatus{status: StatusStopped}
		}
	}
	if fromFile && mutated && !m.cfg.Demo {
		if perr := m.persist(); perr != nil {
			logx.Warn("failed to persist auto-disabled inbounds with missing route group", "err", perr)
		}
	}
}

func (m *Manager) migrateLegacyInbounds() []state.Inbound {
	var out []state.Inbound
	if m.cfg.LocalProxyPort > 0 {
		host := m.cfg.LocalProxyHost
		if host == "" {
			host = "127.0.0.1"
		}
		out = append(out, state.Inbound{
			ID:           "default-mixed",
			Name:         "Default HTTP/SOCKS5",
			Protocol:     ProtoMixed,
			Enabled:      true,
			Listen:       host,
			Port:         m.cfg.LocalProxyPort,
			RouteGroupID: state.DefaultRouteGroupID,
			Username:     m.cfg.ProxyUser,
			Password:     m.cfg.ProxyPass,
		})
	}
	if m.cfg.HY2Port > 0 {
		bind := m.cfg.HY2Bind
		if bind == "" {
			bind = "0.0.0.0"
		}
		out = append(out, state.Inbound{
			ID:           "default-hy2",
			Name:         "Default Hysteria2",
			Protocol:     ProtoHysteria2,
			Enabled:      true,
			Listen:       bind,
			Port:         m.cfg.HY2Port,
			RouteGroupID: state.DefaultRouteGroupID,
			Password:     m.cfg.HY2Password,
			ObfsPassword: m.cfg.HY2ObfsPassword,
			TLS:          true,
			ServerName:   DefaultServerName,
		})
	}
	return out
}

// Start launches all enabled inbounds. In demo mode, no real sockets or
// subprocesses are opened.
func (m *Manager) Start(ctx context.Context) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.loadErr != nil {
		return m.loadErr
	}
	if ctx != nil {
		m.ctx = ctx
	}
	m.started = true
	if m.cfg.Demo {
		m.mu.Lock()
		for _, id := range m.order {
			if m.items[id].Enabled {
				m.status[id] = runtimeStatus{status: StatusListening}
			} else if m.status[id].status != StatusError {
				m.status[id] = runtimeStatus{status: StatusStopped}
			}
		}
		m.mu.Unlock()
		return nil
	}

	m.mu.Lock()
	var mixedItems []state.Inbound
	for _, id := range m.order {
		in := m.items[id]
		if in.Enabled && in.Protocol == ProtoMixed {
			mixedItems = append(mixedItems, in)
		}
	}
	m.mu.Unlock()

	var firstErr error
	for _, in := range mixedItems {
		if err := m.startMixed(in); err != nil {
			m.setStatus(in.ID, runtimeStatus{status: StatusError, errMsg: err.Error()})
			logx.Error("mixed inbound start failed", "id", in.ID, "port", in.Port, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}

	if err := m.reconcileSingbox(); err != nil {
		logx.Error("sing-box inbounds start failed", "err", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Close shuts down every active listener, loopback bridge, and sing-box engine.
func (m *Manager) Close() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.started = false
	for id, srv := range m.mixedServers {
		_ = srv.Close()
		delete(m.mixedServers, id)
	}
	m.singbox.Stop()
	for gid, srv := range m.bridges {
		_ = srv.Close()
		delete(m.bridges, gid)
		delete(m.bridgePorts, gid)
	}
	m.mu.Lock()
	for _, id := range m.order {
		m.status[id] = runtimeStatus{status: StatusStopped}
	}
	m.mu.Unlock()
	return nil
}

// HasBoundGroup reports whether any configured or in-flight inbound references
// groupID. Registered on manager.Manager.SetGroupInUseFunc to protect active
// bindings and rollback targets from concurrent route group deletion.
func (m *Manager) HasBoundGroup(groupID string) bool {
	groupID = strings.ToLower(strings.TrimSpace(groupID))
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pinnedGroups[groupID] > 0 {
		return true
	}
	for _, in := range m.items {
		if in.RouteGroupID == groupID {
			return true
		}
	}
	return false
}

func (m *Manager) pinGroup(groupID string) {
	if groupID == "" {
		return
	}
	m.mu.Lock()
	m.pinnedGroups[groupID]++
	m.mu.Unlock()
}

func (m *Manager) unpinGroup(groupID string) {
	if groupID == "" {
		return
	}
	m.mu.Lock()
	if m.pinnedGroups[groupID] > 1 {
		m.pinnedGroups[groupID]--
	} else {
		delete(m.pinnedGroups, groupID)
	}
	m.mu.Unlock()
}

// List returns all inbounds with their runtime status and client share URIs.
func (m *Manager) List(publicHost string) []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.snapshotLocked(id, publicHost))
	}
	return out
}

// Summaries returns credential-free runtime summaries for /api/state and SSE.
func (m *Manager) Summaries() []Summary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Summary, 0, len(m.order))
	for _, id := range m.order {
		in := m.items[id]
		st := m.status[id]
		statusStr := st.status
		if statusStr == "" {
			statusStr = StatusStopped
		}
		out = append(out, Summary{
			ID:           in.ID,
			Name:         in.Name,
			Protocol:     in.Protocol,
			Enabled:      in.Enabled,
			Listen:       in.Listen,
			Port:         in.Port,
			RouteGroupID: in.RouteGroupID,
			Transport:    in.Transport,
			TLS:          in.TLS,
			Status:       statusStr,
			Error:        st.errMsg,
		})
	}
	return out
}

// Get returns a single inbound snapshot by ID.
func (m *Manager) Get(id, publicHost string) (Snapshot, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[id]; !ok {
		return Snapshot{}, false
	}
	return m.snapshotLocked(id, publicHost), true
}

// Create validates, persists, and (if enabled) starts a new inbound listener.
func (m *Manager) Create(raw state.Inbound, publicHost string) (Snapshot, error) {
	in, err := normalizeAndValidate(raw, m.cfg.UIPort, true)
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := m.resolver.EgressForGroup(in.RouteGroupID); err != nil {
		return Snapshot{}, fmt.Errorf("%w: %s", ErrRouteGroupMissing, in.RouteGroupID)
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	if len(m.order) >= MaxInbounds {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("%w (max %d)", ErrInboundLimit, MaxInbounds)
	}
	if in.ID == "" {
		in.ID = generateUniqueInboundID(raw.Name, in.Protocol, func(id string) bool {
			_, exists := m.items[id]
			return exists
		})
	} else if _, exists := m.items[in.ID]; exists {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("%w: %s", ErrInboundExists, in.ID)
	}
	if err := m.checkPortConflictLocked(in, ""); err != nil {
		m.mu.Unlock()
		return Snapshot{}, err
	}
	// Pin the target route group across runtime startup, persistence, and any
	// rollback so concurrent DeleteRouteGroup cannot destroy its egress policy
	// before rollback finishes stopping the listener/sing-box runtime.
	m.pinnedGroups[in.RouteGroupID]++
	m.items[in.ID] = in
	m.order = append(m.order, in.ID)
	m.status[in.ID] = runtimeStatus{status: StatusStopped}
	m.mu.Unlock()
	defer m.unpinGroup(in.RouteGroupID)

	rollbackCreate := func() {
		m.mu.Lock()
		delete(m.items, in.ID)
		delete(m.status, in.ID)
		m.order = m.order[:len(m.order)-1]
		m.mu.Unlock()
	}

	// Re-check after provisional insertion (outside mu) so a concurrent
	// DeleteRouteGroup either already completed (caught here) or now sees
	// HasBoundGroup == true and refuses deletion.
	if _, err := m.resolver.EgressForGroup(in.RouteGroupID); err != nil {
		rollbackCreate()
		return Snapshot{}, fmt.Errorf("%w: %s", ErrRouteGroupMissing, in.RouteGroupID)
	}

	if err := m.applyRuntime(nil, &in); err != nil {
		rollbackCreate()
		if isSingboxProtocol(in.Protocol) {
			_ = m.reconcileSingbox()
		}
		return Snapshot{}, err
	}

	if err := m.persist(); err != nil {
		// Roll back runtime state if persistence fails.
		rollbackCreate()
		restoreCertBackups(m.takeLastCertBackups())
		_ = m.applyRuntime(&in, nil)
		return Snapshot{}, err
	}
	m.clearLastCertBackups()

	logx.Info("inbound created", "id", in.ID, "protocol", in.Protocol, "listen", in.Listen, "port", in.Port, "group", in.RouteGroupID, "enabled", in.Enabled)
	m.mu.Lock()
	snap := m.snapshotLocked(in.ID, publicHost)
	m.mu.Unlock()
	return snap, nil
}

// Update modifies an existing inbound's protocol settings, port, route group
// binding, or enabled state and applies the change live.
func (m *Manager) Update(id string, raw state.Inbound, publicHost string) (Snapshot, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.updateOpLocked(id, raw, publicHost)
}

// Patch atomically merges non-nil fields into an existing inbound under opMu
// so concurrent updates cannot clobber unrelated fields.
func (m *Manager) Patch(id string, patch InboundPatch, publicHost string) (Snapshot, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	prev, ok := m.items[id]
	m.mu.Unlock()
	if !ok {
		return Snapshot{}, fmt.Errorf("%w: %s", ErrInboundNotFound, id)
	}
	next := prev
	if patch.Name != nil {
		next.Name = *patch.Name
	}
	if patch.Protocol != nil {
		next.Protocol = *patch.Protocol
	}
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.Listen != nil {
		next.Listen = *patch.Listen
	}
	if patch.Port != nil {
		next.Port = *patch.Port
	}
	if patch.RouteGroupID != nil {
		next.RouteGroupID = *patch.RouteGroupID
	}
	if patch.Username != nil {
		next.Username = *patch.Username
	}
	if patch.Password != nil {
		next.Password = *patch.Password
	}
	if patch.UUID != nil {
		next.UUID = *patch.UUID
	}
	if patch.Transport != nil {
		next.Transport = *patch.Transport
	}
	if patch.WSPath != nil {
		next.WSPath = *patch.WSPath
	}
	if patch.WSHost != nil {
		next.WSHost = *patch.WSHost
	}
	if patch.TLS != nil {
		next.TLS = *patch.TLS
	}
	if patch.ServerName != nil {
		next.ServerName = *patch.ServerName
	}
	if patch.TLSCertPath != nil {
		next.TLSCertPath = *patch.TLSCertPath
	}
	if patch.TLSKeyPath != nil {
		next.TLSKeyPath = *patch.TLSKeyPath
	}
	if patch.ObfsPassword != nil {
		next.ObfsPassword = *patch.ObfsPassword
	}
	return m.updateOpLocked(id, next, publicHost)
}

// Toggle atomically sets or flips an inbound's enabled state under opMu.
// When enabled is nil, the current enabled state is inverted.
func (m *Manager) Toggle(id string, enabled *bool, publicHost string) (Snapshot, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	cur, ok := m.items[id]
	m.mu.Unlock()
	if !ok {
		return Snapshot{}, fmt.Errorf("%w: %s", ErrInboundNotFound, id)
	}
	if enabled != nil {
		cur.Enabled = *enabled
	} else {
		cur.Enabled = !cur.Enabled
	}
	return m.updateOpLocked(id, cur, publicHost)
}

// SetEnabled dynamically toggles an inbound listener on or off atomically.
func (m *Manager) SetEnabled(id string, enabled bool, publicHost string) (Snapshot, error) {
	return m.Toggle(id, &enabled, publicHost)
}

func (m *Manager) updateOpLocked(id string, raw state.Inbound, publicHost string) (Snapshot, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	raw.ID = id
	in, err := normalizeAndValidate(raw, m.cfg.UIPort, false)
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := m.resolver.EgressForGroup(in.RouteGroupID); err != nil {
		return Snapshot{}, fmt.Errorf("%w: %s", ErrRouteGroupMissing, in.RouteGroupID)
	}

	m.mu.Lock()
	prev, ok := m.items[id]
	if !ok {
		m.mu.Unlock()
		return Snapshot{}, fmt.Errorf("%w: %s", ErrInboundNotFound, id)
	}
	if err := m.checkPortConflictLocked(in, id); err != nil {
		m.mu.Unlock()
		return Snapshot{}, err
	}
	// Pin the previous route group until persistence completes so a concurrent
	// DeleteRouteGroup cannot remove it before rollback finishes.
	m.pinnedGroups[prev.RouteGroupID]++
	if in.RouteGroupID != prev.RouteGroupID {
		m.pinnedGroups[in.RouteGroupID]++
	}
	m.items[id] = in
	m.mu.Unlock()
	defer m.unpinGroup(prev.RouteGroupID)
	if in.RouteGroupID != prev.RouteGroupID {
		defer m.unpinGroup(in.RouteGroupID)
	}

	restorePrev := func() {
		m.mu.Lock()
		m.items[id] = prev
		m.mu.Unlock()
	}

	if _, err := m.resolver.EgressForGroup(in.RouteGroupID); err != nil {
		restorePrev()
		return Snapshot{}, fmt.Errorf("%w: %s", ErrRouteGroupMissing, in.RouteGroupID)
	}

	if err := m.applyRuntime(&prev, &in); err != nil {
		restorePrev()
		_ = m.applyRuntime(&in, &prev)
		return Snapshot{}, err
	}
	if err := m.persist(); err != nil {
		restorePrev()
		restoreCertBackups(m.takeLastCertBackups())
		_ = m.applyRuntime(&in, &prev)
		return Snapshot{}, err
	}
	m.clearLastCertBackups()

	logx.Info("inbound updated", "id", in.ID, "protocol", in.Protocol, "listen", in.Listen, "port", in.Port, "group", in.RouteGroupID, "enabled", in.Enabled)
	m.mu.Lock()
	snap := m.snapshotLocked(id, publicHost)
	m.mu.Unlock()
	return snap, nil
}

// Delete stops and removes an inbound listener.
func (m *Manager) Delete(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	prev, ok := m.items[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrInboundNotFound, id)
	}
	prevOrder := append([]string(nil), m.order...)
	prevStatus := m.status[id]
	// Pin prev.RouteGroupID until persist succeeds so rollback always has a
	// valid group if runtime reconciliation or persistence fails.
	m.pinnedGroups[prev.RouteGroupID]++
	delete(m.items, id)
	delete(m.status, id)
	nextOrder := make([]string, 0, len(m.order)-1)
	for _, cur := range m.order {
		if cur != id {
			nextOrder = append(nextOrder, cur)
		}
	}
	m.order = nextOrder
	m.mu.Unlock()
	defer m.unpinGroup(prev.RouteGroupID)

	restoreDeleted := func() {
		m.mu.Lock()
		m.items[id] = prev
		m.order = prevOrder
		m.status[id] = prevStatus
		m.mu.Unlock()
	}

	if err := m.applyRuntime(&prev, nil); err != nil {
		restoreDeleted()
		_ = m.applyRuntime(nil, &prev)
		return err
	}
	if err := m.persist(); err != nil {
		restoreDeleted()
		_ = m.applyRuntime(nil, &prev)
		return err
	}
	removeSelfSignedCertDir(m.cfg.DataDir, id)
	logx.Info("inbound deleted", "id", id)
	return nil
}

func (m *Manager) setStatus(id string, st runtimeStatus) {
	m.mu.Lock()
	if _, exists := m.items[id]; exists {
		m.status[id] = st
	}
	m.mu.Unlock()
}

func (m *Manager) checkPortConflictLocked(candidate state.Inbound, ignoreID string) error {
	wantNet := networkProto(candidate.Protocol)
	for id, other := range m.items {
		if id == ignoreID {
			continue
		}
		if other.Port == candidate.Port && networkProto(other.Protocol) == wantNet {
			return fmt.Errorf("%w: %s port %d is already used by %q", ErrPortConflict, strings.ToUpper(wantNet), candidate.Port, other.ID)
		}
	}
	return nil
}

// applyRuntime reconciles live listeners and sing-box. Caller must hold opMu
// and must NOT hold mu.
func (m *Manager) applyRuntime(prev, next *state.Inbound) error {
	if m.cfg.Demo {
		if next != nil {
			if next.Enabled {
				m.setStatus(next.ID, runtimeStatus{status: StatusListening})
			} else {
				m.setStatus(next.ID, runtimeStatus{status: StatusStopped})
			}
		}
		return nil
	}
	if !m.started {
		if next != nil {
			m.setStatus(next.ID, runtimeStatus{status: StatusStopped})
		}
		return nil
	}

	// When transitioning a sing-box protocol (e.g. VLESS/VMess) to a Go-native
	// mixed listener (potentially reusing the same TCP port), reconcile
	// sing-box FIRST so it releases the socket before mixed binds the port.
	singboxToMixed := prev != nil && isSingboxProtocol(prev.Protocol) &&
		next != nil && next.Protocol == ProtoMixed && next.Enabled
	if singboxToMixed {
		if err := m.reconcileSingbox(); err != nil {
			return err
		}
		if err := m.startMixed(*next); err != nil {
			m.setStatus(next.ID, runtimeStatus{status: StatusError, errMsg: err.Error()})
			return err
		}
		return nil
	}

	// Handle mixed (Go-native HTTP+SOCKS5) listener transitions.
	// Stopping old mixed first guarantees port release for mixed->sing-box
	// transitions on the same port.
	if prev != nil && prev.Protocol == ProtoMixed {
		m.stopMixed(prev.ID)
	}
	if next != nil && next.Protocol == ProtoMixed {
		if next.Enabled {
			if err := m.startMixed(*next); err != nil {
				m.setStatus(next.ID, runtimeStatus{status: StatusError, errMsg: err.Error()})
				return err
			}
		} else {
			m.setStatus(next.ID, runtimeStatus{status: StatusStopped})
		}
	}

	// Reconcile sing-box runtime whenever a sing-box protocol was touched.
	touchedSingbox := (prev != nil && isSingboxProtocol(prev.Protocol)) || (next != nil && isSingboxProtocol(next.Protocol))
	if touchedSingbox {
		if err := m.reconcileSingbox(); err != nil {
			if next != nil && isSingboxProtocol(next.Protocol) && next.Enabled {
				m.setStatus(next.ID, runtimeStatus{status: StatusError, errMsg: err.Error()})
			}
			return err
		}
	}
	return nil
}

func (m *Manager) startMixed(in state.Inbound) error {
	ctl, err := m.resolver.EgressForGroup(in.RouteGroupID)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrRouteGroupMissing, in.RouteGroupID)
	}
	srv := proxy.New(in.Listen, in.Port, in.Username, in.Password, m.cfg.DNSServer, m.cfg.ProxyMaxConns, ctl)
	if err := srv.Start(); err != nil {
		return err
	}
	m.mixedServers[in.ID] = srv
	m.setStatus(in.ID, runtimeStatus{status: StatusListening})
	logx.Info("mixed inbound listening", "id", in.ID, "addr", srv.Addr().String(), "group", in.RouteGroupID)
	return nil
}

func (m *Manager) stopMixed(id string) {
	if srv, ok := m.mixedServers[id]; ok {
		_ = srv.Close()
		delete(m.mixedServers, id)
	}
	m.setStatus(id, runtimeStatus{status: StatusStopped})
}

func (m *Manager) reconcileSingbox() error {
	var active []state.Inbound
	var tcpProbeAddrs []string
	neededGroups := map[string]bool{}

	m.mu.Lock()
	for _, id := range m.order {
		in := m.items[id]
		if !isSingboxProtocol(in.Protocol) {
			continue
		}
		if !in.Enabled {
			if m.status[id].status != StatusError {
				m.status[id] = runtimeStatus{status: StatusStopped}
			}
			continue
		}
		active = append(active, in)
		neededGroups[in.RouteGroupID] = true
		if networkProto(in.Protocol) == "tcp" {
			tcpProbeAddrs = append(tcpProbeAddrs, probeTargetAddr(in.Listen, in.Port))
		}
	}
	m.mu.Unlock()

	if len(active) == 0 {
		m.singbox.Stop()
		m.pruneUnusedBridges(neededGroups)
		return nil
	}

	targets := make(map[string]singboxTarget, len(neededGroups))
	for gid := range neededGroups {
		ctl, err := m.resolver.EgressForGroup(gid)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrRouteGroupMissing, gid)
		}
		if shouldUseRoutingMark(ctl) {
			targets[gid] = singboxTarget{GroupID: gid, RoutingMark: ctl.Mark()}
		} else {
			port, err := m.ensureBridge(gid, ctl)
			if err != nil {
				return fmt.Errorf("loopback bridge for group %s: %w", gid, err)
			}
			targets[gid] = singboxTarget{GroupID: gid, BridgePort: port}
		}
	}

	sbCfg, certBackups, err := buildSingboxConfigWithBackups(m.cfg.DataDir, m.cfg.DNSServer, active, targets)
	if err != nil {
		return err
	}
	stagePath, cfgPath, err := writeSingboxStageConfigFile(m.cfg.DataDir, sbCfg)
	if err != nil {
		restoreCertBackups(certBackups)
		return err
	}
	if err := m.singbox.Apply(m.ctx, stagePath, cfgPath, tcpProbeAddrs); err != nil {
		restoreCertBackups(certBackups)
		m.mu.Lock()
		for _, in := range active {
			if _, exists := m.items[in.ID]; exists {
				m.status[in.ID] = runtimeStatus{status: StatusError, errMsg: err.Error()}
			}
		}
		m.mu.Unlock()
		return err
	}
	m.lastCertSnaps = certBackups

	m.mu.Lock()
	for _, in := range active {
		if _, exists := m.items[in.ID]; exists {
			m.status[in.ID] = runtimeStatus{status: StatusListening}
		}
	}
	m.mu.Unlock()
	m.pruneUnusedBridges(neededGroups)
	logx.Info("sing-box inbounds reloaded", "count", len(active))
	return nil
}

func (m *Manager) takeLastCertBackups() []*certSnapshot {
	snaps := m.lastCertSnaps
	m.lastCertSnaps = nil
	return snaps
}

func (m *Manager) clearLastCertBackups() {
	m.lastCertSnaps = nil
}

func (m *Manager) ensureBridge(groupID string, ctl *egress.Controller) (int, error) {
	if port, ok := m.bridgePorts[groupID]; ok && m.bridges[groupID] != nil {
		return port, nil
	}
	srv, port, err := startLoopbackBridge(m.cfg.DNSServer, m.cfg.ProxyMaxConns, ctl)
	if err != nil {
		return 0, err
	}
	m.bridges[groupID] = srv
	m.bridgePorts[groupID] = port
	return port, nil
}

func (m *Manager) pruneUnusedBridges(needed map[string]bool) {
	for gid, srv := range m.bridges {
		if !needed[gid] {
			_ = srv.Close()
			delete(m.bridges, gid)
			delete(m.bridgePorts, gid)
		}
	}
}

func (m *Manager) persist() error {
	if m.loadErr != nil {
		return m.loadErr
	}
	m.mu.Lock()
	list := make([]state.Inbound, 0, len(m.order))
	for _, id := range m.order {
		list = append(list, m.items[id])
	}
	m.mu.Unlock()
	return m.store.SaveInbounds(list)
}

func (m *Manager) snapshotLocked(id, publicHost string) Snapshot {
	in := m.items[id]
	st := m.status[id]
	statusStr := st.status
	if statusStr == "" {
		statusStr = StatusStopped
	}
	return Snapshot{
		Inbound:   in,
		Status:    statusStr,
		Error:     st.errMsg,
		ShareURIs: BuildShareURIs(in, publicHost),
	}
}
