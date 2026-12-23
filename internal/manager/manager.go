// Package manager is the supervisor: it owns the shared VPNGate node pool
// (fetch, benchmark, IP purity, blacklist) and supervises one independent
// tunnelSlot per reusable RouteGroup so multiple proxy ports can share a
// route group or each route through a different VPN tunnel concurrently.
package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"conduitvpn/internal/benchmark"
	"conduitvpn/internal/config"
	"conduitvpn/internal/egress"
	"conduitvpn/internal/health"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/node"
	"conduitvpn/internal/purity"
	"conduitvpn/internal/state"
	"conduitvpn/internal/tunnel"
	"conduitvpn/internal/upstream"
	"conduitvpn/internal/vpngate"
)

type State string

const (
	StateIdle       State = "idle"
	StateFetching   State = "fetching"
	StateConnecting State = "connecting"
	StateConnected  State = "connected"
	StateDrifting   State = "drifting"
)

type Manager struct {
	cfg   config.Config
	store *state.Store

	// Route groups and their isolated tunnel slots.
	egressAlloc     *egress.Allocator
	dialSem         chan struct{}
	standbySem      chan struct{}
	slotsMu         sync.RWMutex
	slots           map[string]*tunnelSlot
	slotOrder       []string
	defaultSlot     *tunnelSlot
	running         bool
	shuttingDown    bool
	failClosedArmed bool
	groupInUse      func(id string) bool
	beforeDestroy   func()
	deleteWG        sync.WaitGroup

	blacklist               map[string]state.BlacklistEntry
	blacklistTest           BlacklistTestStatus
	blacklistTestSnapshot   map[string]state.BlacklistEntry
	blacklistVerifier       func(context.Context, *node.Node) error
	softFailures            map[string]softFailureState
	softFailureCooldown     time.Duration
	softFailureThreshold    int
	autoRecoveryInterval    time.Duration
	lastAutoRecovery        map[string]time.Time
	lastHostRecoveryAttempt map[string]time.Time
	taskCtx           context.Context
	mu                sync.Mutex

	// Effective upstream for node fetching (sing-box or legacy)
	fetchUpstream *config.UpstreamProxy
	upstreamRT    *upstream.Runtime

	// VPNGate source configuration and ephemeral refresh status.
	sourceMu          sync.Mutex
	mirrors           []string
	sourceStatus      VPNGateSourceStatus
	builtinCSVURLs    []string
	officialSitesURL  string
	discoveredMirrors []string
	discoveredAt      time.Time
	discoveredOK      bool
	// mirrorValidator is injectable for deterministic manager tests; the
	// production default is vpngate.ValidateMirrorOrigin.
	mirrorValidator func(context.Context, string) error
	// benchRunner and nowFunc are injectable for deterministic tests.
	benchRunner func(context.Context, []*node.Node, int, time.Duration)
	nowFunc     func() time.Time
	refreshMu   sync.Mutex

	// The latest benchmarked pool can be replaced while tunnels are
	// being monitored. Readers always receive a snapshot of the slice.
	candidateMu   sync.RWMutex
	candidatePool []*node.Node

	startedAt        time.Time
	refreshCh        chan struct{}
	refreshPendingMu sync.Mutex
	refreshSeq       uint64
	refreshConsumed  uint64
	demo             bool
	demoRefresh      uint32
	loadErr          error

	purityLookup  func(context.Context, string) (purity.Record, error)
	purityMu      sync.Mutex
	purityPending atomic.Int32
	purityRunMu   sync.Mutex
	purityRunning bool
	purityQueued  []string
}

// errModeChanged aborts the current connect/monitor cycle so a slot
// re-evaluates candidates under the new route mode without blacklisting
// the node that was just disconnected.
var (
	errModeChanged = errors.New("route mode changed")
	errLocalRetry  = errors.New("retry after local failure backoff")
)

// Snapshot is a point-in-time view for the web UI. Top-level fields reflect
// the default route group for backward compatibility; RouteGroups carries all
// configured route groups and their live tunnel status.
type Snapshot struct {
	State          string               `json:"state"`
	Detail         string               `json:"detail"`
	CurrentNode    *node.Node           `json:"current_node,omitempty"`
	TargetNode     *node.Node           `json:"target_node,omitempty"`
	BlacklistCount int                  `json:"blacklist_count"`
	UptimeSec      int64                `json:"uptime_sec"`
	RouteMode      string               `json:"route_mode"`
	RouteCountry   string               `json:"route_country,omitempty"`
	RouteNode      string               `json:"route_node,omitempty"`
	PurityPending  int                  `json:"purity_pending"`
	RouteGroups    []RouteGroupSnapshot `json:"route_groups,omitempty"`
}

const (
	BlacklistTestPending = "pending"
	BlacklistTestRunning = "running"
	BlacklistTestPassed  = "passed"
	BlacklistTestFailed  = "failed"
	BlacklistTestSkipped = "skipped"
)

var ErrBlacklistTestRunning = errors.New("blacklist verification is already running")
var ErrBlacklistInvalid = errors.New("blacklist host is required")

// BlacklistTestResult is the ephemeral result of one isolated VPN check.
// Results are intentionally not persisted: a restart requires a fresh check.
type BlacklistTestResult struct {
	Host     string `json:"host"`
	Status   string `json:"status"`
	Code     string `json:"code,omitempty"`
	Error    string `json:"error,omitempty"`
	TestedAt string `json:"tested_at,omitempty"`
}

// BlacklistTestStatus represents the current or most recent batch job.
type BlacklistTestStatus struct {
	Running    bool                  `json:"running"`
	StartedAt  string                `json:"started_at,omitempty"`
	FinishedAt string                `json:"finished_at,omitempty"`
	Total      int                   `json:"total"`
	Completed  int                   `json:"completed"`
	Results    []BlacklistTestResult `json:"results"`
}

type BlacklistTestOptions struct {
	Hosts      []string `json:"hosts,omitempty"`
	Country    string   `json:"country,omitempty"`
	InPoolOnly bool     `json:"in_pool_only,omitempty"`
}

type softFailureState struct {
	count  int
	until  time.Time
	reason string
}

const (
	defaultSoftFailureCooldown  = 15 * time.Minute
	defaultSoftFailureThreshold = 2
	defaultAutoRecoveryInterval = 2 * time.Minute
	autoRecoveryBatchSize       = 4
)

func New(cfg config.Config) *Manager {
	m := &Manager{
		cfg:          cfg,
		store:        state.NewStore(cfg.DataDir),
		egressAlloc:  egress.NewGroupAllocator(),
		dialSem:      make(chan struct{}, maxGlobalDialConcurrency),
		standbySem:   make(chan struct{}, maxGlobalStandbyConcurrency),
		slots:        map[string]*tunnelSlot{},
		blacklist:    map[string]state.BlacklistEntry{},
		softFailures:     map[string]softFailureState{},
		lastAutoRecovery: map[string]time.Time{},
		lastHostRecoveryAttempt: map[string]time.Time{},
		sourceStatus: VPNGateSourceStatus{Mirrors: []string{}, Attempts: []VPNGateSourceAttempt{}},
		taskCtx:      context.Background(),
		startedAt:    time.Now(),
		refreshCh:    make(chan struct{}, 1),
		purityLookup: purity.NewClient(12 * time.Second).Lookup,
	}
	m.mirrorValidator = vpngate.ValidateMirrorOrigin
	m.builtinCSVURLs = vpngate.BuiltinCSVFeedURLs()
	m.officialSitesURL = vpngate.OfficialMirrorListURL
	m.benchRunner = benchmark.Run
	m.nowFunc = time.Now
	m.loadVPNGateSources()
	m.blacklistVerifier = m.verifyBlacklistedNode
	m.loadRouteGroups()
	m.loadBlacklist()
	return m
}

func (m *Manager) useIsolatedEgress() bool {
	return m.cfg.NetworkMode == "container" || m.cfg.NetworkMode == "host"
}

func (m *Manager) connectConcurrency() int {
	n := m.cfg.ConnectConcurrency
	if n <= 0 {
		return defaultConnectConcurrency
	}
	if n > maxConnectConcurrency {
		return maxConnectConcurrency
	}
	return n
}

func (m *Manager) warmStandbyEnabled() bool {
	return m.cfg.WarmStandby && !m.demo
}

func (m *Manager) connectTimeout() time.Duration {
	if m.cfg.ConnectTimeout > 0 {
		return m.cfg.ConnectTimeout
	}
	return defaultConnectTimeout
}

func (m *Manager) probeTimeout() time.Duration {
	if m.cfg.ProbeTimeout > 0 {
		return m.cfg.ProbeTimeout
	}
	return defaultProbeTimeout
}

func (m *Manager) allocateSlotEgress() (egress.Policy, *egress.Controller, error) {
	if !m.useIsolatedEgress() {
		return egress.Policy{}, egress.New(m.cfg.NetworkMode), nil
	}
	policy, err := m.egressAlloc.Allocate()
	if err != nil {
		return egress.Policy{}, nil, err
	}
	return policy, egress.NewIsolated(policy), nil
}

func (m *Manager) releaseSlotPolicy(p egress.Policy) {
	if p.Valid() {
		m.egressAlloc.Release(p)
	}
}

func (m *Manager) migrateLegacyRouteGroup() []state.RouteGroup {
	mode, country, nodeName := m.cfg.RouteMode, m.cfg.RouteCountry, m.cfg.RouteNode
	if r, rerr := m.store.LoadRoute(); rerr == nil && r.Mode != "" {
		mode, country, nodeName = r.Mode, r.Country, r.Node
		logx.Info("route config loaded", "mode", r.Mode, "country", r.Country, "node", r.Node)
	}
	if strings.TrimSpace(mode) == "" {
		mode = "auto"
	}
	return []state.RouteGroup{{
		ID:      state.DefaultRouteGroupID,
		Name:    "Default",
		Mode:    mode,
		Country: country,
		Node:    nodeName,
		Enabled: true,
	}}
}

// LoadErr returns any fatal persistence error encountered when loading
// route_groups.json (for example, corrupt JSON or unreadable file). Callers
// should abort startup rather than silently replacing saved routing policies.
func (m *Manager) LoadErr() error {
	return m.loadErr
}

func (m *Manager) loadRouteGroups() {
	groups, err := m.store.LoadRouteGroups()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// First boot without route_groups.json: migrate from legacy route.json or env.
			groups = m.migrateLegacyRouteGroup()
		} else {
			m.loadErr = fmt.Errorf("load persisted route groups: %w", err)
			logx.Error("failed to load persisted route groups; refusing to fall back to legacy defaults", "err", err)
			// Install a disabled in-memory default placeholder so callers inspecting
			// Manager before checking LoadErr cannot panic on nil defaultSlot.
			policy, ctl, _ := m.allocateSlotEgress()
			placeholder := newTunnelSlot(m, state.RouteGroup{
				ID:      state.DefaultRouteGroupID,
				Name:    "Default",
				Mode:    "auto",
				Enabled: false,
			}, policy, ctl)
			m.slots[state.DefaultRouteGroupID] = placeholder
			m.slotOrder = []string{state.DefaultRouteGroupID}
			m.defaultSlot = placeholder
			return
		}
	} else if len(groups) == 0 {
		m.loadErr = errors.New("load persisted route groups: route_groups.json is empty (at least the default group is required)")
		logx.Error("persisted route_groups.json is empty; refusing to overwrite with legacy defaults")
		policy, ctl, _ := m.allocateSlotEgress()
		placeholder := newTunnelSlot(m, state.RouteGroup{
			ID:      state.DefaultRouteGroupID,
			Name:    "Default",
			Mode:    "auto",
			Enabled: false,
		}, policy, ctl)
		m.slots[state.DefaultRouteGroupID] = placeholder
		m.slotOrder = []string{state.DefaultRouteGroupID}
		m.defaultSlot = placeholder
		return
	}

	seen := map[string]bool{}
	normalized := make([]state.RouteGroup, 0, len(groups)+1)
	hasDefault := false
	for _, raw := range groups {
		rg, verr := normalizeAndValidateRouteGroup(raw, false)
		if verr != nil {
			// Fall back to safe auto mode for a corrupted default entry so startup
			// never fails silently with a missing default slot.
			if strings.EqualFold(strings.TrimSpace(raw.ID), state.DefaultRouteGroupID) {
				rg = state.RouteGroup{
					ID:      state.DefaultRouteGroupID,
					Name:    "Default",
					Mode:    "auto",
					Enabled: raw.Enabled,
				}
			} else {
				logx.Warn("skipping invalid persisted route group", "id", raw.ID, "err", verr)
				continue
			}
		}
		if seen[rg.ID] {
			continue
		}
		seen[rg.ID] = true
		if rg.ID == state.DefaultRouteGroupID {
			hasDefault = true
			normalized = append([]state.RouteGroup{rg}, normalized...)
		} else {
			normalized = append(normalized, rg)
		}
	}
	if !hasDefault {
		mode := m.cfg.RouteMode
		if strings.TrimSpace(mode) == "" {
			mode = "auto"
		}
		def := state.RouteGroup{
			ID:      state.DefaultRouteGroupID,
			Name:    "Default",
			Mode:    mode,
			Country: m.cfg.RouteCountry,
			Node:    m.cfg.RouteNode,
			Enabled: true,
		}
		if v, verr := normalizeAndValidateRouteGroup(def, false); verr == nil {
			def = v
		} else {
			def = state.RouteGroup{ID: state.DefaultRouteGroupID, Name: "Default", Mode: "auto", Enabled: true}
		}
		normalized = append([]state.RouteGroup{def}, normalized...)
	}

	m.slotsMu.Lock()
	defer m.slotsMu.Unlock()
	for _, rg := range normalized {
		if len(m.slotOrder) >= MaxRouteGroups {
			logx.Warn("ignoring persisted route group beyond limit", "id", rg.ID, "limit", MaxRouteGroups)
			break
		}
		policy, ctl, aerr := m.allocateSlotEgress()
		if aerr != nil {
			logx.Warn("failed to allocate egress policy for route group", "id", rg.ID, "err", aerr)
			continue
		}
		slot := newTunnelSlot(m, rg, policy, ctl)
		m.slots[rg.ID] = slot
		m.slotOrder = append(m.slotOrder, rg.ID)
		if rg.ID == state.DefaultRouteGroupID {
			m.defaultSlot = slot
		}
	}
}

// SetGroupInUseFunc registers an optional predicate invoked before deleting a
// route group (used by the multi-port inbound registry in Phase 2).
func (m *Manager) SetGroupInUseFunc(fn func(id string) bool) {
	m.slotsMu.Lock()
	m.groupInUse = fn
	m.slotsMu.Unlock()
}

// Egress exposes the default route group's egress controller for backward
// compatibility with single-port callers.
func (m *Manager) Egress() *egress.Controller {
	return m.defaultSlot.egress
}

// EgressForGroup returns the dedicated egress controller for the given route
// group ID so any inbound listener can bind to any reusable route group.
func (m *Manager) EgressForGroup(id string) (*egress.Controller, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		id = state.DefaultRouteGroupID
	}
	m.slotsMu.RLock()
	slot, ok := m.slots[id]
	m.slotsMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrRouteGroupNotFound, id)
	}
	return slot.egress, nil
}

// ListRouteGroups returns ordered snapshots of all configured route groups.
func (m *Manager) ListRouteGroups() []RouteGroupSnapshot {
	m.slotsMu.RLock()
	slots := make([]*tunnelSlot, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		if s, ok := m.slots[id]; ok {
			slots = append(slots, s)
		}
	}
	m.slotsMu.RUnlock()

	out := make([]RouteGroupSnapshot, 0, len(slots))
	for _, s := range slots {
		out = append(out, s.snapshot())
	}
	return out
}

// GetRouteGroup returns the snapshot of a single route group by ID.
func (m *Manager) GetRouteGroup(id string) (RouteGroupSnapshot, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	m.slotsMu.RLock()
	slot, ok := m.slots[id]
	m.slotsMu.RUnlock()
	if !ok {
		return RouteGroupSnapshot{}, false
	}
	return slot.snapshot(), true
}

// SetBeforeDestroyFunc registers a hook invoked during Manager.Run shutdown
// BEFORE tunnel slots and kernel fail-closed policy rules are destroyed (used
// to stop Web UI and proxy inbounds first so external marked sockets never
// outlive their fail-closed rules).
func (m *Manager) SetBeforeDestroyFunc(fn func()) {
	m.slotsMu.Lock()
	m.beforeDestroy = fn
	m.slotsMu.Unlock()
}

// ArmFailClosed installs kernel-level fail-closed policy rules for all
// currently loaded route group slots before external listeners (sing-box)
// start accepting traffic. It is serialized with route-group mutations,
// idempotent once armed, and rolls back previously armed slots if any fails.
func (m *Manager) ArmFailClosed() error {
	if m.loadErr != nil {
		return m.loadErr
	}
	if m.demo || !m.useIsolatedEgress() {
		return nil
	}
	m.slotsMu.Lock()
	defer m.slotsMu.Unlock()
	if m.failClosedArmed {
		return nil
	}
	if m.shuttingDown {
		return ErrManagerShuttingDown
	}
	armed := make([]*tunnelSlot, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		slot, ok := m.slots[id]
		if !ok {
			continue
		}
		if err := slot.egress.ArmFailClosed(); err != nil {
			for _, prev := range armed {
				prev.egress.Destroy()
			}
			return fmt.Errorf("arm fail-closed policy for group %q: %w", slot.id, err)
		}
		armed = append(armed, slot)
	}
	m.failClosedArmed = true
	return nil
}

// DestroyPolicies runs the beforeDestroy hook (stopping Web UI and proxy
// inbounds first) and tears down every route group slot and its kernel routing
// policies. Safe to call multiple times, including on startup failure paths.
func (m *Manager) DestroyPolicies() {
	m.slotsMu.Lock()
	m.running = false
	m.shuttingDown = true
	m.failClosedArmed = false
	beforeDestroy := m.beforeDestroy
	activeSlots := make([]*tunnelSlot, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		if s, ok := m.slots[id]; ok {
			activeSlots = append(activeSlots, s)
		}
	}
	m.slotsMu.Unlock()

	if beforeDestroy != nil {
		beforeDestroy()
	}

	var wg sync.WaitGroup
	for _, slot := range activeSlots {
		wg.Add(1)
		go func(s *tunnelSlot) {
			defer wg.Done()
			s.destroy()
		}(slot)
	}
	wg.Wait()
	m.deleteWG.Wait()
}

// RouteGroupPatch holds optional fields for atomic partial updates to a route group.
type RouteGroupPatch struct {
	Name    *string
	Mode    *string
	Country *string
	Node    *string
	Enabled *bool
}

// CreateRouteGroup creates, persists, and (if enabled and running) immediately
// starts a new reusable route group backed by its own tunnel slot.
func (m *Manager) CreateRouteGroup(raw state.RouteGroup) (RouteGroupSnapshot, error) {
	rg, err := normalizeAndValidateRouteGroup(raw, true)
	if err != nil {
		return RouteGroupSnapshot{}, err
	}

	m.slotsMu.Lock()
	if m.shuttingDown {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, ErrManagerShuttingDown
	}
	if len(m.slotOrder) >= MaxRouteGroups {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, fmt.Errorf("%w (max %d)", ErrRouteGroupLimit, MaxRouteGroups)
	}
	if rg.ID == "" {
		rg.ID = generateUniqueRouteGroupID(rg.Name, func(id string) bool {
			_, exists := m.slots[id]
			return exists
		})
		if rg.Name == "" {
			rg.Name = rg.ID
		}
	} else if _, exists := m.slots[rg.ID]; exists {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, fmt.Errorf("%w: %s", ErrRouteGroupExists, rg.ID)
	}
	policy, ctl, err := m.allocateSlotEgress()
	if err != nil {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, err
	}
	requireFailClosed := !m.demo && m.useIsolatedEgress() && m.failClosedArmed
	if requireFailClosed {
		if err := ctl.ArmFailClosed(); err != nil {
			m.releaseSlotPolicy(policy)
			m.slotsMu.Unlock()
			return RouteGroupSnapshot{}, fmt.Errorf("arm fail-closed policy for group %q: %w", rg.ID, err)
		}
	}
	slot := newTunnelSlot(m, rg, policy, ctl)
	m.slots[rg.ID] = slot
	m.slotOrder = append(m.slotOrder, rg.ID)
	configs := m.snapshotRouteGroupConfigsLocked()
	if err := m.store.SaveRouteGroups(configs); err != nil {
		delete(m.slots, rg.ID)
		m.slotOrder = m.slotOrder[:len(m.slotOrder)-1]
		if requireFailClosed {
			ctl.Destroy()
		}
		m.releaseSlotPolicy(policy)
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, err
	}
	running := m.running
	m.slotsMu.Unlock()

	if m.demo {
		if nodes, err := m.store.LoadNodes(); err == nil {
			slot.updateDemoCurrent(nodes)
		}
	} else {
		if running && rg.Enabled {
			m.mu.Lock()
			parentCtx := m.taskCtx
			m.mu.Unlock()
			slot.start(parentCtx)
		}
	}
	logx.Info("route group created", "id", rg.ID, "name", rg.Name, "mode", rg.Mode, "country", rg.Country, "node", rg.Node, "enabled", rg.Enabled)
	return slot.snapshot(), nil
}

// UpdateRouteGroup updates a route group's name, routing mode, or enabled
// state. Changes take effect immediately: enabling starts its tunnel slot,
// disabling stops and cleans up its tunnel, and mode changes trigger handoff.
func (m *Manager) UpdateRouteGroup(id string, raw state.RouteGroup) (RouteGroupSnapshot, error) {
	return m.PatchRouteGroup(id, RouteGroupPatch{
		Name:    &raw.Name,
		Mode:    &raw.Mode,
		Country: &raw.Country,
		Node:    &raw.Node,
		Enabled: &raw.Enabled,
	})
}

// PatchRouteGroup atomically merges non-nil fields into an existing route
// group under slotsMu, eliminating read-modify-write races across concurrent API
// updates and clearing stale fields when switching routing mode.
func (m *Manager) PatchRouteGroup(id string, patch RouteGroupPatch) (RouteGroupSnapshot, error) {
	id = strings.ToLower(strings.TrimSpace(id))

	m.slotsMu.Lock()
	if m.shuttingDown {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, ErrManagerShuttingDown
	}
	slot, ok := m.slots[id]
	if !ok {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, fmt.Errorf("%w: %s", ErrRouteGroupNotFound, id)
	}
	prev := slot.config()
	next := prev
	if patch.Name != nil {
		next.Name = *patch.Name
	}
	if patch.Mode != nil {
		nextMode := strings.ToLower(strings.TrimSpace(*patch.Mode))
		if nextMode != prev.Mode {
			next.Country = ""
			next.Node = ""
		}
		next.Mode = nextMode
	}
	if patch.Country != nil {
		next.Country = *patch.Country
	}
	if patch.Node != nil {
		next.Node = *patch.Node
	}
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	next.ID = id
	rg, err := normalizeAndValidateRouteGroup(next, false)
	if err != nil {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, err
	}

	// Persist the candidate configuration BEFORE mutating live slot fields so
	// background connect loops never observe unpersisted changes if saving fails.
	configs := m.snapshotRouteGroupConfigsWithOverrideLocked(id, rg)
	if err := m.store.SaveRouteGroups(configs); err != nil {
		m.slotsMu.Unlock()
		return RouteGroupSnapshot{}, err
	}

	slot.mu.Lock()
	slot.name = rg.Name
	slot.mode = rg.Mode
	slot.country = rg.Country
	slot.node = rg.Node
	slot.enabled = rg.Enabled
	slot.mu.Unlock()
	running := m.running
	m.slotsMu.Unlock()

	if id == state.DefaultRouteGroupID {
		if err := m.store.SaveRoute(state.Route{Mode: rg.Mode, Country: rg.Country, Node: rg.Node}); err != nil {
			logx.Warn("save legacy route config failed", "err", err)
		}
	}

	if m.demo {
		if nodes, err := m.store.LoadNodes(); err == nil {
			slot.updateDemoCurrent(nodes)
		}
	} else if running {
		m.mu.Lock()
		parentCtx := m.taskCtx
		m.mu.Unlock()
		modeChanged := prev.Mode != rg.Mode || prev.Country != rg.Country || prev.Node != rg.Node
		slot.reconcile(parentCtx, modeChanged)
	}

	logx.Info("route group updated", "id", rg.ID, "name", rg.Name, "mode", rg.Mode, "country", rg.Country, "node", rg.Node, "enabled", rg.Enabled)
	return slot.snapshot(), nil
}

// DeleteRouteGroup removes a non-default route group, stops its tunnel,
// destroys its kernel routing policy, and returns its policy slot to the allocator.
func (m *Manager) DeleteRouteGroup(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == state.DefaultRouteGroupID {
		return ErrCannotDeleteDefaultGroup
	}

	m.slotsMu.Lock()
	if m.shuttingDown {
		m.slotsMu.Unlock()
		return ErrManagerShuttingDown
	}
	slot, ok := m.slots[id]
	if !ok {
		m.slotsMu.Unlock()
		return fmt.Errorf("%w: %s", ErrRouteGroupNotFound, id)
	}
	if m.groupInUse != nil && m.groupInUse(id) {
		m.slotsMu.Unlock()
		return fmt.Errorf("%w: %s", ErrRouteGroupInUse, id)
	}
	prevOrder := append([]string(nil), m.slotOrder...)
	slot.mu.Lock()
	prevEnabled := slot.enabled
	slot.enabled = false
	slot.mu.Unlock()
	delete(m.slots, id)
	nextOrder := make([]string, 0, len(m.slotOrder)-1)
	for _, cur := range m.slotOrder {
		if cur != id {
			nextOrder = append(nextOrder, cur)
		}
	}
	m.slotOrder = nextOrder
	configs := m.snapshotRouteGroupConfigsLocked()
	if err := m.store.SaveRouteGroups(configs); err != nil {
		slot.mu.Lock()
		slot.enabled = prevEnabled
		slot.mu.Unlock()
		m.slots[id] = slot
		m.slotOrder = prevOrder
		m.slotsMu.Unlock()
		return err
	}
	m.deleteWG.Add(1)
	m.slotsMu.Unlock()
	defer m.deleteWG.Done()

	slot.destroy()
	m.releaseSlotPolicy(slot.policy)
	logx.Info("route group deleted", "id", id)
	return nil
}

func (m *Manager) isRunning() bool {
	m.slotsMu.RLock()
	defer m.slotsMu.RUnlock()
	return m.running
}

func (m *Manager) snapshotRouteGroupConfigsLocked() []state.RouteGroup {
	out := make([]state.RouteGroup, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		if s, ok := m.slots[id]; ok {
			out = append(out, s.config())
		}
	}
	return out
}

func (m *Manager) snapshotRouteGroupConfigsWithOverrideLocked(overrideID string, override state.RouteGroup) []state.RouteGroup {
	out := make([]state.RouteGroup, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		if id == overrideID {
			out = append(out, override)
			continue
		}
		if s, ok := m.slots[id]; ok {
			out = append(out, s.config())
		}
	}
	return out
}

func (m *Manager) allSlots() []*tunnelSlot {
	m.slotsMu.RLock()
	defer m.slotsMu.RUnlock()
	out := make([]*tunnelSlot, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		if s, ok := m.slots[id]; ok {
			out = append(out, s)
		}
	}
	return out
}

func (m *Manager) broadcastCandidates() {
	for _, s := range m.allSlots() {
		s.notifyCandidates()
	}
}

func (m *Manager) isProtectedNode(n *node.Node) bool {
	if n == nil {
		return false
	}
	for _, s := range m.allSlots() {
		if !s.isEnabled() {
			continue
		}
		if isSameNode(n, s.currentNode()) || s.isFixedNode(n) {
			return true
		}
	}
	return false
}

// NewDemo returns a manager backed by deterministic sample data. It never
// starts an upstream, tunnel, benchmark, or health probe.
func NewDemo(cfg config.Config) *Manager {
	m := New(cfg)
	m.demo = true
	m.refreshDemoNodes()
	logx.Info("demo manager ready", "nodes", len(demoNodes(0)))
	return m
}

// Snapshot returns the current supervisor view.
func (m *Manager) Snapshot() Snapshot {
	def := m.defaultSlot.snapshot()
	groups := m.ListRouteGroups()
	m.mu.Lock()
	blCount := len(m.blacklist)
	m.mu.Unlock()
	return Snapshot{
		State:          def.State,
		Detail:         def.Detail,
		CurrentNode:    def.CurrentNode,
		TargetNode:     def.TargetNode,
		BlacklistCount: blCount,
		UptimeSec:      int64(time.Since(m.startedAt).Seconds()),
		RouteMode:      def.Mode,
		RouteCountry:   def.Country,
		RouteNode:      def.Node,
		PurityPending:  int(m.purityPending.Load()),
		RouteGroups:    groups,
	}
}

// TriggerFetch asks the supervisor to refresh the node pool now.
func (m *Manager) TriggerFetch() {
	if m.demo {
		m.refreshDemoNodes()
		return
	}
	m.requestRefresh()
}

func (m *Manager) refreshDemoNodes() {
	refresh := atomic.AddUint32(&m.demoRefresh, 1)
	nodes := demoNodes(refresh)
	if err := m.store.SaveNodes(nodes); err != nil {
		logx.Warn("save demo nodes failed", "err", err)
	}
	m.setCandidatePool(nodes)
	m.seedDemoPurity(nodes)
	for _, s := range m.allSlots() {
		s.updateDemoCurrent(nodes)
	}
	logx.Info("demo nodes refreshed", "count", len(nodes))
}

func demoNodes(refresh uint32) []*node.Node {
	latencyOffset := int(refresh%3) * 7
	return []*node.Node{
		{HostName: "demo-tokyo-01", IP: "203.0.113.10", Score: 9821, Ping: 18, Speed: 180000000, CountryLong: "Japan", CountryShort: "JP", Sessions: 42, Uptime: 864000, Operator: "Demo Tokyo", RemoteHost: "203.0.113.10", RemotePort: 1194, RemoteProto: "udp", Tested: true, LatencyMS: 48 + latencyOffset},
		{HostName: "demo-seoul-01", IP: "203.0.113.20", Score: 9140, Ping: 25, Speed: 150000000, CountryLong: "South Korea", CountryShort: "KR", Sessions: 31, Uptime: 640000, Operator: "Demo Seoul", RemoteHost: "203.0.113.20", RemotePort: 1194, RemoteProto: "udp", Tested: true, LatencyMS: 72 + latencyOffset},
		{HostName: "demo-singapore-01", IP: "203.0.113.30", Score: 8860, Ping: 39, Speed: 120000000, CountryLong: "Singapore", CountryShort: "SG", Sessions: 24, Uptime: 432000, Operator: "Demo Singapore", RemoteHost: "203.0.113.30", RemotePort: 443, RemoteProto: "tcp", Tested: true, LatencyMS: 96 + latencyOffset},
		{HostName: "demo-frankfurt-01", IP: "203.0.113.40", Score: 8010, Ping: 53, Speed: 95000000, CountryLong: "Germany", CountryShort: "DE", Sessions: 18, Uptime: 259200, Operator: "Demo Frankfurt", RemoteHost: "203.0.113.40", RemotePort: 1194, RemoteProto: "udp", Tested: true, LatencyMS: 164 + latencyOffset},
		{HostName: "demo-newyork-01", IP: "203.0.113.50", Score: 7450, Ping: 78, Speed: 76000000, CountryLong: "United States", CountryShort: "US", Sessions: 11, Uptime: 172800, Operator: "Demo New York", RemoteHost: "203.0.113.50", RemotePort: 443, RemoteProto: "tcp", Tested: true, LatencyMS: 218 + latencyOffset},
	}
}

// Run supervises the shared node-refresh loop and all enabled route group
// tunnel slots. It blocks until ctx is cancelled and tears down all tunnels
// before returning.
func (m *Manager) Run(ctx context.Context) error {
	if m.loadErr != nil {
		return m.loadErr
	}
	ctx = nonNilContext(ctx)
	m.mu.Lock()
	m.taskCtx = ctx
	m.mu.Unlock()
	if m.demo {
		<-ctx.Done()
		return nil
	}
	// Resolve the effective upstream: sing-box sources take precedence
	// over the legacy OPENVPN_UPSTREAM_*/BO_* envs.
	defer m.DestroyPolicies()

	proxy, rt, err := upstream.Start(ctx, &m.cfg, m.cfg.DataDir)
	if err != nil {
		return fmt.Errorf("upstream init: %w", err)
	}
	m.fetchUpstream = proxy
	m.upstreamRT = rt
	if rt != nil {
		defer rt.Stop()
	}
	if m.fetchUpstream != nil {
		logx.Info("using upstream proxy for node fetch", "type", m.fetchUpstream.Type, "addr", m.fetchUpstream.Addr)
	}
	if err := m.ArmFailClosed(); err != nil {
		return err
	}
	// The first fetch remains synchronous so startup has a candidate pool
	// before tunnel selection loops begin. Later refreshes run in the
	// background and broadcast updates to all route groups.
	_ = m.fetchAndBench(ctx)
	if ctx.Err() != nil {
		return nil
	}
	go m.refreshLoop(ctx)

	m.slotsMu.Lock()
	m.running = true
	m.shuttingDown = false
	initialSlots := make([]*tunnelSlot, 0, len(m.slotOrder))
	for _, id := range m.slotOrder {
		if s, ok := m.slots[id]; ok {
			initialSlots = append(initialSlots, s)
		}
	}
	m.slotsMu.Unlock()

	for _, slot := range initialSlots {
		if slot.isEnabled() {
			slot.start(ctx)
		}
	}

	<-ctx.Done()
	return nil
}

func (m *Manager) refreshInterval() time.Duration {
	if m.cfg.FetchInterval > 0 {
		return m.cfg.FetchInterval
	}
	return 1260 * time.Second
}

// fetchAndBench refreshes the candidate pool. On network failure it falls
// back to the last persisted node list so a transient outage does not
// kill the daemon.
func (m *Manager) fetchAndBench(ctx context.Context) []*node.Node {
	return m.refreshNodes(ctx, true)
}

func candidateKey(n *node.Node) string {
	if n == nil {
		return ""
	}
	if n.HostName != "" {
		return "host:" + n.HostName
	}
	return fmt.Sprintf("node:%s:%d:%s", n.IP, n.RemotePort, n.RemoteProto)
}

// StartBlacklistTest launches one serial validation job. The job uses a
// snapshot so nodes newly blacklisted while it runs are not restored by a
// result they did not participate in.
func (m *Manager) StartBlacklistTest() error {
	return m.StartBlacklistTestWithOptions(BlacklistTestOptions{})
}

func (m *Manager) StartBlacklistTestWithOptions(opts BlacklistTestOptions) error {
	nodes, err := m.store.LoadNodes()
	if err != nil {
		nodes = nil
	}
	byHost := make(map[string]*node.Node, len(nodes))
	for _, n := range nodes {
		if n == nil || n.HostName == "" {
			continue
		}
		nodeCopy := *n
		byHost[n.HostName] = &nodeCopy
	}

	var hostFilter map[string]bool
	if len(opts.Hosts) > 0 {
		hostFilter = make(map[string]bool, len(opts.Hosts))
		for _, raw := range opts.Hosts {
			trimmed := strings.TrimSpace(raw)
			if trimmed != "" {
				hostFilter[trimmed] = true
			}
		}
	}

	var countryFilter map[string]bool
	if strings.TrimSpace(opts.Country) != "" {
		countryFilter = make(map[string]bool)
		for _, code := range strings.Split(opts.Country, ",") {
			clean := strings.ToUpper(strings.TrimSpace(code))
			if clean != "" {
				countryFilter[clean] = true
			}
		}
	}

	var purityCache map[string]purity.Record
	if len(countryFilter) > 0 {
		m.purityMu.Lock()
		purityCache = m.loadPurityCache()
		m.purityMu.Unlock()
	}

	m.mu.Lock()
	if m.blacklistTest.Running {
		m.mu.Unlock()
		return ErrBlacklistTestRunning
	}
	hosts := make([]string, 0, len(m.blacklist))
	for host := range m.blacklist {
		if len(hostFilter) > 0 && !hostFilter[host] {
			continue
		}
		cand, inPool := byHost[host]
		if opts.InPoolOnly && !inPool {
			continue
		}
		if len(countryFilter) > 0 {
			if !inPool || !countryFilter[m.effectiveCountryCode(cand, purityCache)] {
				continue
			}
		}
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	results := make([]BlacklistTestResult, 0, len(hosts))
	snapshot := make(map[string]state.BlacklistEntry, len(hosts))
	for _, host := range hosts {
		results = append(results, BlacklistTestResult{Host: host, Status: BlacklistTestPending})
		snapshot[host] = m.blacklist[host]
	}
	m.blacklistTest = BlacklistTestStatus{
		Running:   true,
		StartedAt: time.Now().Format(time.RFC3339),
		Total:     len(hosts),
		Results:   results,
	}
	m.blacklistTestSnapshot = snapshot
	taskCtx := m.taskCtx
	m.mu.Unlock()

	logx.Info("blacklist verification started", "count", len(hosts))
	go m.runBlacklistTest(taskCtx, hosts, byHost)
	return nil
}

func (m *Manager) runBlacklistTest(ctx context.Context, hosts []string, byHost map[string]*node.Node) {
	for index, host := range hosts {
		result := BlacklistTestResult{Host: host, Status: BlacklistTestRunning}
		m.setBlacklistTestResult(index, result, false)

		n, ok := byHost[host]
		if !ok {
			result.Status = BlacklistTestSkipped
			result.Code = "node_not_found"
			result.Error = "当前节点池未找到，无法验证"
		} else if err := m.blacklistVerifier(ctx, n); err != nil {
			result.Status = BlacklistTestFailed
			result.Code = "verification_failed"
			result.Error = err.Error()
			logx.Warn("blacklist verification failed", "host", host, "err", err)
		} else {
			result.Status = BlacklistTestPassed
			logx.Info("blacklist verification passed", "host", host)
		}
		result.TestedAt = time.Now().Format(time.RFC3339)
		m.setBlacklistTestResult(index, result, true)
	}

	m.mu.Lock()
	m.blacklistTest.Running = false
	m.blacklistTest.FinishedAt = time.Now().Format(time.RFC3339)
	completed := m.blacklistTest.Completed
	total := m.blacklistTest.Total
	m.mu.Unlock()
	logx.Info("blacklist verification finished", "completed", completed, "total", total)
}

func (m *Manager) setBlacklistTestResult(index int, result BlacklistTestResult, completed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index >= len(m.blacklistTest.Results) {
		return
	}
	m.blacklistTest.Results[index] = result
	if completed {
		m.blacklistTest.Completed++
	}
}

// BlacklistTestStatus returns a copy suitable for API serialization.
func (m *Manager) BlacklistTestStatus() BlacklistTestStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	status := m.blacklistTest
	status.Results = append([]BlacklistTestResult(nil), m.blacklistTest.Results...)
	return status
}

// RestoreAvailableBlacklist removes only nodes that passed the most recent
// completed validation job. The map update and persistence share one lock so
// a concurrent automatic blacklist update cannot be lost.
func (m *Manager) RestoreAvailableBlacklist() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blacklistTest.Running {
		return 0, ErrBlacklistTestRunning
	}
	updated := make(map[string]state.BlacklistEntry, len(m.blacklist))
	for host, entry := range m.blacklist {
		updated[host] = entry
	}
	restored := 0
	restoredHosts := make([]string, 0, len(m.blacklistTest.Results))
	for _, result := range m.blacklistTest.Results {
		if result.Status != BlacklistTestPassed {
			continue
		}
		cur, ok := updated[result.Host]
		if !ok {
			continue
		}
		if snap, hasSnap := m.blacklistTestSnapshot[result.Host]; hasSnap && cur != snap {
			continue
		}
		delete(updated, result.Host)
		restoredHosts = append(restoredHosts, result.Host)
		restored++
	}
	if restored == 0 {
		return 0, nil
	}
	if err := m.store.SaveBlacklist(updated); err != nil {
		return 0, err
	}
	m.blacklist = updated
	for _, host := range restoredHosts {
		delete(m.softFailures, host)
		delete(m.lastHostRecoveryAttempt, host)
	}
	logx.Info("blacklist nodes restored", "count", restored)
	m.mu.Unlock()
	m.wakeSlotsAfterBlacklistRestore()
	m.mu.Lock()
	return restored, nil
}

func (m *Manager) BlacklistHost(host, reason string) (int, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return 0, ErrBlacklistInvalid
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "manual"
	}
	m.mu.Lock()
	updated := make(map[string]state.BlacklistEntry, len(m.blacklist)+1)
	for k, v := range m.blacklist {
		updated[k] = v
	}
	updated[host] = state.BlacklistEntry{
		Reason:   reason,
		MarkedAt: m.now().UTC().Format(time.RFC3339),
		Source:   state.BlacklistSourceManual,
	}
	if err := m.store.SaveBlacklist(updated); err != nil {
		m.mu.Unlock()
		return 0, err
	}
	m.blacklist = updated
	delete(m.softFailures, host)
	delete(m.lastHostRecoveryAttempt, host)
	count := len(m.blacklist)
	m.mu.Unlock()

	logx.Warn("node manually blacklisted", "host", host, "reason", reason)
	if m.demo {
		nodes := m.candidateSnapshot()
		for _, s := range m.allSlots() {
			if cur := s.currentNode(); cur != nil && cur.HostName == host && !s.isFixedNode(cur) {
				s.updateDemoCurrent(nodes)
			}
		}
	} else {
		for _, s := range m.allSlots() {
			if !s.isEnabled() {
				continue
			}
			s.invalidateStandbyIfHost(host)
			if cur := s.currentNode(); cur != nil && cur.HostName == host && !s.isFixedNode(cur) {
				s.notifyModeChanged()
			}
		}
	}
	return count, nil
}

func (m *Manager) RestoreBlacklistHost(host string) (bool, int, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return false, 0, ErrBlacklistInvalid
	}
	m.mu.Lock()
	if m.blacklistTest.Running {
		m.mu.Unlock()
		return false, 0, ErrBlacklistTestRunning
	}
	if _, exists := m.blacklist[host]; !exists {
		count := len(m.blacklist)
		m.mu.Unlock()
		return false, count, nil
	}
	updated := make(map[string]state.BlacklistEntry, len(m.blacklist)-1)
	for k, v := range m.blacklist {
		if k != host {
			updated[k] = v
		}
	}
	if err := m.store.SaveBlacklist(updated); err != nil {
		m.mu.Unlock()
		return false, 0, err
	}
	m.blacklist = updated
	delete(m.softFailures, host)
	delete(m.lastHostRecoveryAttempt, host)
	count := len(m.blacklist)
	m.mu.Unlock()

	logx.Info("blacklist node restored", "host", host)
	m.wakeSlotsAfterBlacklistRestore()
	return true, count, nil
}

func (m *Manager) wakeSlotsAfterBlacklistRestore() {
	if m.demo {
		nodes := m.candidateSnapshot()
		for _, s := range m.allSlots() {
			if s.isEnabled() && s.currentNode() == nil {
				s.updateDemoCurrent(nodes)
			}
		}
		return
	}
	for _, s := range m.allSlots() {
		if s.isEnabled() {
			s.notifyRecovery()
			s.notifyCandidates()
		}
	}
}

func (m *Manager) SwitchRouteGroupNode(id string) (RouteGroupSnapshot, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	m.slotsMu.RLock()
	s := m.slots[id]
	m.slotsMu.RUnlock()
	if s == nil {
		return RouteGroupSnapshot{}, ErrRouteGroupNotFound
	}
	if !s.isEnabled() {
		return RouteGroupSnapshot{}, ErrRouteGroupDisabled
	}
	mode, _, _ := s.routeConfig()
	if mode == "fixed" {
		return RouteGroupSnapshot{}, ErrRouteGroupFixed
	}
	nodes := m.candidateSnapshot()
	if len(nodes) == 0 {
		if cached, err := m.store.LoadNodes(); err == nil {
			nodes = cached
		}
	}
	eligible := s.eligibleCandidates(nodes)
	cur := s.currentNode()
	if len(eligible) == 0 || (cur != nil && len(eligible) == 1 && eligible[0].HostName == cur.HostName) {
		return RouteGroupSnapshot{}, ErrNoAlternativeNode
	}
	if m.demo {
		next := eligible[0]
		if cur != nil {
			for idx, cand := range eligible {
				if cand.HostName == cur.HostName {
					next = eligible[(idx+1)%len(eligible)]
					break
				}
			}
		}
		s.mu.Lock()
		s.current = cloneNode(next)
		s.target = nil
		s.state = StateConnected
		s.stateDetail = next.HostName
		s.mu.Unlock()
		logx.Info("demo node switched", "group", s.id, "host", next.HostName)
		return s.snapshot(), nil
	}
	if cur != nil {
		s.setRotateFrom(cur.HostName)
	}
	s.notifyModeChanged()
	logx.Info("manual node switch requested", "group", s.id)
	return s.snapshot(), nil
}

func (m *Manager) verifyBlacklistedNode(ctx context.Context, n *node.Node) error {
	cfgPath, authPath, cleanup, err := m.prepareProbeFiles(n)
	if err != nil {
		return err
	}
	defer cleanup()

	tun := tunnel.New()
	if err := tun.Start(tunnel.Options{
		ConfigFile:  cfgPath,
		AuthFile:    authPath,
		RouteNoPull: true,
	}); err != nil {
		return err
	}
	defer tun.Stop()
	if err := tun.WaitHandshakeContext(ctx, m.connectTimeout()); err != nil {
		return err
	}
	device := tun.Device()
	if device == "" {
		return errors.New("OpenVPN did not report a tunnel device")
	}
	if err := waitForDeviceReady(ctx, device, m.cfg.ProbeSettle); err != nil {
		return err
	}

	prober, cleanupRoute, err := health.NewDeviceProber(m.cfg.HealthAddr, m.probeTimeout(), device)
	if err != nil {
		return err
	}
	defer cleanupRoute()
	tries := m.cfg.InitialProbeTries
	if tries < 1 {
		tries = 1
	}
	var lastErr error
	for i := 0; i < tries; i++ {
		if err := prober.Check(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i+1 < tries && !sleepCtx(ctx, initialProbeRetryDelay) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("tunnel health check failed: %w", lastErr)
}

func (m *Manager) prepareProbeFiles(n *node.Node) (cfgPath, authPath string, cleanup func(), err error) {
	safeConfig, err := vpngate.ValidateOpenVPNProfile(n.ConfigText, n.IP)
	if err != nil {
		return "", "", nil, fmt.Errorf("unsafe OpenVPN profile: %w", err)
	}
	if err := os.MkdirAll(m.cfg.DataDir, 0o700); err != nil {
		return "", "", nil, err
	}
	cfgFile, err := os.CreateTemp(m.cfg.DataDir, "blacklist-probe-*.ovpn")
	if err != nil {
		return "", "", nil, err
	}
	cfgPath = cfgFile.Name()
	if err = cfgFile.Chmod(0o600); err == nil {
		_, err = cfgFile.WriteString(safeConfig)
	}
	if closeErr := cfgFile.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(cfgPath)
		return "", "", nil, err
	}

	authFile, err := os.CreateTemp(m.cfg.DataDir, "blacklist-probe-*.auth")
	if err != nil {
		_ = os.Remove(cfgPath)
		return "", "", nil, err
	}
	authPath = authFile.Name()
	auth := fmt.Sprintf("%s\n%s\n", m.cfg.OpenVPNAuthUser, m.cfg.OpenVPNAuthPass)
	if err = authFile.Chmod(0o600); err == nil {
		_, err = authFile.WriteString(auth)
	}
	if closeErr := authFile.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(cfgPath)
		_ = os.Remove(authPath)
		return "", "", nil, err
	}
	return cfgPath, authPath, func() {
		_ = os.Remove(cfgPath)
		_ = os.Remove(authPath)
	}, nil
}

func (m *Manager) loadBlacklist() {
	bl, err := m.store.LoadBlacklist()
	if err != nil {
		logx.Debug("no blacklist yet", "err", err)
		return
	}
	m.mu.Lock()
	m.blacklist = bl
	m.mu.Unlock()
	logx.Info("blacklist loaded", "count", len(bl))
}

func (m *Manager) isBlacklisted(n *node.Node) bool {
	if n == nil || n.HostName == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.blacklist[n.HostName]
	return ok
}

func (m *Manager) softCooldownDuration() time.Duration {
	if m.softFailureCooldown > 0 {
		return m.softFailureCooldown
	}
	return defaultSoftFailureCooldown
}

func (m *Manager) softFailureLimit() int {
	if m.softFailureThreshold > 0 {
		return m.softFailureThreshold
	}
	return defaultSoftFailureThreshold
}

func (m *Manager) recoveryInterval() time.Duration {
	if m.autoRecoveryInterval > 0 {
		return m.autoRecoveryInterval
	}
	return defaultAutoRecoveryInterval
}

func isSoftFailureReason(reason string) bool {
	lower := strings.ToLower(strings.TrimSpace(reason))
	return strings.HasPrefix(lower, "initial probe degraded") ||
		strings.HasPrefix(lower, "standby health degraded") ||
		strings.HasPrefix(lower, "standby stale probe failed")
}

func (m *Manager) isCoolingDown(n *node.Node) bool {
	if n == nil || n.HostName == "" {
		return false
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	sf, ok := m.softFailures[n.HostName]
	return ok && now.Before(sf.until)
}

func (m *Manager) earliestCooldownRemaining(candidates []*node.Node) time.Duration {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	var earliest time.Duration
	for _, cand := range candidates {
		if cand == nil || cand.HostName == "" {
			continue
		}
		if _, bl := m.blacklist[cand.HostName]; bl {
			continue
		}
		sf, ok := m.softFailures[cand.HostName]
		if !ok || !now.Before(sf.until) {
			continue
		}
		rem := sf.until.Sub(now)
		if earliest == 0 || rem < earliest {
			earliest = rem
		}
	}
	return earliest
}

func (m *Manager) markBlacklisted(n *node.Node, reason string) {
	if n == nil || strings.TrimSpace(n.HostName) == "" {
		return
	}
	host := n.HostName
	now := m.now()
	m.mu.Lock()
	existing, alreadyBlacklisted := m.blacklist[host]
	if !alreadyBlacklisted && isSoftFailureReason(reason) {
		sf := m.softFailures[host]
		sf.count++
		sf.reason = reason
		if sf.count < m.softFailureLimit() {
			sf.until = now.Add(m.softCooldownDuration())
			m.softFailures[host] = sf
			m.mu.Unlock()
			logx.Warn("node placed in soft cooldown", "host", host, "reason", reason, "failures", sf.count, "until", sf.until.UTC().Format(time.RFC3339))
			return
		}
		delete(m.softFailures, host)
	} else {
		delete(m.softFailures, host)
	}
	source := state.BlacklistSourceAuto
	if alreadyBlacklisted && existing.IsManual() {
		source = state.BlacklistSourceManual
	}
	m.blacklist[host] = state.BlacklistEntry{
		Reason:   reason,
		MarkedAt: now.UTC().Format(time.RFC3339),
		Source:   source,
	}
	if err := m.store.SaveBlacklist(m.blacklist); err != nil {
		logx.Warn("save blacklist failed", "err", err)
	}
	m.mu.Unlock()
	logx.Warn("node blacklisted", "host", host, "reason", reason, "source", source)
}

func (m *Manager) recordNodeVerifiedSuccess(n *node.Node) {
	if n == nil || strings.TrimSpace(n.HostName) == "" {
		return
	}
	host := n.HostName
	m.mu.Lock()
	delete(m.softFailures, host)
	entry, exists := m.blacklist[host]
	if !exists || entry.IsManual() {
		m.mu.Unlock()
		return
	}
	updated := make(map[string]state.BlacklistEntry, len(m.blacklist)-1)
	for k, v := range m.blacklist {
		if k != host {
			updated[k] = v
		}
	}
	if err := m.store.SaveBlacklist(updated); err != nil {
		m.mu.Unlock()
		logx.Warn("auto-unblacklist save failed", "host", host, "err", err)
		return
	}
	m.blacklist = updated
	delete(m.lastHostRecoveryAttempt, host)
	m.mu.Unlock()
	logx.Info("auto-blacklisted node recovered on verified connection", "host", host)
	m.wakeSlotsAfterBlacklistRestore()
}

func (m *Manager) tryRecoverBlacklistedCandidates(ctx context.Context, groupID string, candidates []*node.Node) int {
	if m.demo || m.blacklistVerifier == nil || len(candidates) == 0 || ctx.Err() != nil {
		return 0
	}
	now := m.now()
	type recoveryItem struct {
		node        *node.Node
		markedAt    time.Time
		lastAttempt time.Time
		deadTCP     bool
	}
	m.mu.Lock()
	if m.blacklistTest.Running {
		m.mu.Unlock()
		return 0
	}
	if lastAt, ok := m.lastAutoRecovery[groupID]; ok && now.Sub(lastAt) < m.recoveryInterval() {
		m.mu.Unlock()
		return 0
	}
	items := make([]recoveryItem, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		if cand == nil || cand.HostName == "" || seen[cand.HostName] {
			continue
		}
		seen[cand.HostName] = true
		entry, exists := m.blacklist[cand.HostName]
		if !exists || entry.IsManual() {
			continue
		}
		markedAt, _ := time.Parse(time.RFC3339, entry.MarkedAt)
		items = append(items, recoveryItem{
			node:        cloneNode(cand),
			markedAt:    markedAt,
			lastAttempt: m.lastHostRecoveryAttempt[cand.HostName],
			deadTCP:     isKnownDeadTCP(cand),
		})
	}
	if len(items) == 0 {
		m.mu.Unlock()
		return 0
	}
	m.lastAutoRecovery[groupID] = now
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].lastAttempt.Equal(items[j].lastAttempt) {
			return items[i].lastAttempt.Before(items[j].lastAttempt)
		}
		if items[i].deadTCP != items[j].deadTCP {
			return !items[i].deadTCP
		}
		if !items[i].markedAt.Equal(items[j].markedAt) {
			return items[i].markedAt.Before(items[j].markedAt)
		}
		return items[i].node.HostName < items[j].node.HostName
	})
	if len(items) > autoRecoveryBatchSize {
		items = items[:autoRecoveryBatchSize]
	}
	for _, item := range items {
		m.lastHostRecoveryAttempt[item.node.HostName] = now
	}
	m.mu.Unlock()

	recovered := 0
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		if err := m.blacklistVerifier(ctx, item.node); err != nil {
			logx.Debug("auto-recovery probe failed", "group", groupID, "host", item.node.HostName, "err", err)
			continue
		}
		m.mu.Lock()
		entry, exists := m.blacklist[item.node.HostName]
		if !exists || entry.IsManual() {
			m.mu.Unlock()
			continue
		}
		updated := make(map[string]state.BlacklistEntry, len(m.blacklist)-1)
		for k, v := range m.blacklist {
			if k != item.node.HostName {
				updated[k] = v
			}
		}
		if err := m.store.SaveBlacklist(updated); err != nil {
			m.mu.Unlock()
			logx.Warn("auto-recovery save blacklist failed", "group", groupID, "host", item.node.HostName, "err", err)
			continue
		}
		m.blacklist = updated
		delete(m.softFailures, item.node.HostName)
		delete(m.lastHostRecoveryAttempt, item.node.HostName)
		m.mu.Unlock()
		recovered++
		logx.Info("auto-recovered blacklisted candidate", "group", groupID, "host", item.node.HostName)
	}
	if recovered > 0 {
		m.wakeSlotsAfterBlacklistRestore()
	}
	return recovered
}

func (m *Manager) setState(s State, detail string) {
	m.defaultSlot.setState(s, detail)
}

// --- default route mode compatibility wrappers ---

func (m *Manager) selectCandidates(nodes []*node.Node) []*node.Node {
	return m.defaultSlot.selectCandidates(nodes)
}

func (m *Manager) isFixedNode(n *node.Node) bool {
	return m.defaultSlot.isFixedNode(n)
}

// RouteConfig returns the default route group's routing mode, country and node.
func (m *Manager) RouteConfig() (mode, country, node string) {
	return m.defaultSlot.routeConfig()
}

// SetRouteConfig validates and applies a new routing mode on the default route
// group, persists it and wakes the default supervisor slot immediately.
func (m *Manager) SetRouteConfig(mode, country, node string) error {
	_, err := m.PatchRouteGroup(state.DefaultRouteGroupID, RouteGroupPatch{
		Mode:    &mode,
		Country: &country,
		Node:    &node,
	})
	return err
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
