package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"conduitvpn/internal/egress"
	"conduitvpn/internal/health"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/node"
	"conduitvpn/internal/state"
	"conduitvpn/internal/tunnel"
	"conduitvpn/internal/vpngate"
)

const MaxRouteGroups = 16

var (
	ErrRouteGroupNotFound       = errors.New("route group not found")
	ErrRouteGroupExists         = errors.New("route group id already exists")
	ErrRouteGroupInvalid        = errors.New("invalid route group configuration")
	ErrRouteGroupLimit          = errors.New("route group limit reached")
	ErrCannotDeleteDefaultGroup = errors.New("default route group cannot be deleted")
	ErrRouteGroupInUse          = errors.New("route group is still bound to active proxy ports")
	ErrRouteGroupFixed          = errors.New("fixed route group cannot switch to another node")
	ErrRouteGroupDisabled       = errors.New("route group is disabled")
	ErrNoAlternativeNode        = errors.New("no alternative candidate node available")
	ErrManagerShuttingDown      = errors.New("manager is shutting down")
)

// RouteGroupSnapshot is the point-in-time status of one reusable route group
// and its dedicated OpenVPN tunnel slot.
type RouteGroupSnapshot struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Mode         string     `json:"mode"`
	Country      string     `json:"country,omitempty"`
	Node         string     `json:"node,omitempty"`
	Enabled      bool       `json:"enabled"`
	State        string     `json:"state"`
	Detail       string     `json:"detail"`
	CurrentNode  *node.Node `json:"current_node,omitempty"`
	TargetNode   *node.Node `json:"target_node,omitempty"`
	TunnelDevice string     `json:"tunnel_device,omitempty"`
	EgressMark   int        `json:"egress_mark,omitempty"`
	EgressTable  int        `json:"egress_table,omitempty"`
	Ready        bool       `json:"ready"`
}

// tunnelSlot owns one independent VPN tunnel lifecycle for a reusable
// RouteGroup while drawing candidates from the Manager's shared node pool.
type tunnelSlot struct {
	mgr    *Manager
	id     string
	policy egress.Policy
	egress *egress.Controller
	prober *health.Prober

	mu          sync.Mutex
	name        string
	mode        string
	country     string
	node        string
	enabled     bool
	state       State
	stateDetail string
	current     *node.Node
	target      *node.Node
	rotateFrom  string

	// tun is owned exclusively by the slot's supervisor goroutine (or tests).
	tun *tunnel.Tunnel

	standbyMu       sync.Mutex
	standby         *warmStandby
	standbyCancel   context.CancelFunc
	standbyDone     chan struct{}
	standbyRouteKey string
	standbyExclude  string
	standbyWakeCh   chan struct{}

	cleanup asyncTracker

	modeCh      chan struct{}
	candidateCh chan struct{}
	recoveryCh  chan struct{}

	// lifecycleMu serializes start/stop/reconcile/destroy transitions for this
	// slot so concurrent UpdateRouteGroup/DeleteRouteGroup calls cannot race
	// and leave an enabled slot stopped or clear a recycled egress policy.
	lifecycleMu sync.Mutex
	destroyed   bool

	runMu   sync.Mutex
	running bool
	cancel  context.CancelFunc
	done    chan struct{}

	// runFn overrides s.run in unit tests that exercise lifecycle concurrency.
	runFn func(context.Context)

	// Optional test hooks for deterministic connectLoop verification.
	testLiveFn      func() bool
	testConnectFn   func(context.Context, *node.Node) error
	testMonitorFn   func(context.Context, *node.Node, time.Duration) error
	testDialFn      func(context.Context, *node.Node) (*dialedCandidate, error)
	testPromoteFn   func(*warmStandby) error
	testVerifyDevFn func(context.Context, string, time.Duration) error
}

var tmpFileSeq atomic.Uint64

func newTunnelSlot(m *Manager, rg state.RouteGroup, policy egress.Policy, ctl *egress.Controller) *tunnelSlot {
	return &tunnelSlot{
		mgr:         m,
		id:          rg.ID,
		policy:      policy,
		egress:      ctl,
		prober:      health.NewProber(m.cfg.HealthAddr, m.probeTimeout(), ctl),
		name:        rg.Name,
		mode:        rg.Mode,
		country:     rg.Country,
		node:        rg.Node,
		enabled:     rg.Enabled,
		state:       StateIdle,
		modeCh:      make(chan struct{}, 1),
		candidateCh: make(chan struct{}, 1),
		recoveryCh:  make(chan struct{}, 1),
		standbyWakeCh: make(chan struct{}, 1),
	}
}

func (s *tunnelSlot) config() state.RouteGroup {
	s.mu.Lock()
	defer s.mu.Unlock()
	return state.RouteGroup{
		ID:      s.id,
		Name:    s.name,
		Mode:    s.mode,
		Country: s.country,
		Node:    s.node,
		Enabled: s.enabled,
	}
}

func (s *tunnelSlot) routeConfig() (mode, country, nodeName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode, s.country, s.node
}

func (s *tunnelSlot) isEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *tunnelSlot) snapshot() RouteGroupSnapshot {
	s.mu.Lock()
	snap := RouteGroupSnapshot{
		ID:           s.id,
		Name:         s.name,
		Mode:         s.mode,
		Country:      s.country,
		Node:         s.node,
		Enabled:      s.enabled,
		State:        string(s.state),
		Detail:       s.stateDetail,
		CurrentNode:  cloneNode(s.current),
		TargetNode:   cloneNode(s.target),
		TunnelDevice: s.egress.Device(),
		EgressMark:   s.egress.Mark(),
		EgressTable:  s.egress.Table(),
		Ready:        s.egress.Ready(),
	}
	s.mu.Unlock()
	return snap
}

func (s *tunnelSlot) setState(st State, detail string) {
	s.mu.Lock()
	s.state = st
	s.stateDetail = detail
	s.mu.Unlock()
	logx.Info("state", "group", s.id, "state", string(st), "detail", detail)
}

func (s *tunnelSlot) currentNode() *node.Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

func (s *tunnelSlot) setCurrent(n *node.Node) {
	s.mu.Lock()
	s.current = cloneNode(n)
	s.mu.Unlock()
}

func (s *tunnelSlot) setTarget(n *node.Node) {
	s.mu.Lock()
	s.target = cloneNode(n)
	s.mu.Unlock()
}

func (s *tunnelSlot) clearTarget() {
	s.mu.Lock()
	s.target = nil
	s.mu.Unlock()
}

func (s *tunnelSlot) setRotateFrom(host string) {
	s.mu.Lock()
	s.rotateFrom = strings.TrimSpace(host)
	s.mu.Unlock()
}

func (s *tunnelSlot) takeRotateFrom() string {
	s.mu.Lock()
	host := s.rotateFrom
	s.rotateFrom = ""
	s.mu.Unlock()
	return host
}

func (s *tunnelSlot) liveTunnel() bool {
	if s.testLiveFn != nil {
		return s.testLiveFn()
	}
	return s.tun != nil && s.tun.Running()
}

func (s *tunnelSlot) stopTunnel() {
	s.clearStandby(true)
	s.egress.Clear()
	if s.tun != nil {
		_ = s.tun.Stop()
		s.tun = nil
	}
	s.cleanup.Wait()
	s.mu.Lock()
	s.current = nil
	s.target = nil
	s.mu.Unlock()
}

func (s *tunnelSlot) stopTunnelAsync(tun *tunnel.Tunnel) {
	if tun == nil {
		return
	}
	s.cleanup.Go(func() {
		_ = tun.Stop()
	})
}

func (s *tunnelSlot) notifyCandidates() {
	select {
	case s.candidateCh <- struct{}{}:
	default:
	}
}

func (s *tunnelSlot) notifyModeChanged() {
	select {
	case s.modeCh <- struct{}{}:
	default:
	}
}

func (s *tunnelSlot) notifyRecovery() {
	select {
	case s.recoveryCh <- struct{}{}:
	default:
	}
}

func (s *tunnelSlot) drainRecoverySignals() {
	for {
		select {
		case <-s.recoveryCh:
		default:
			return
		}
	}
}

func (s *tunnelSlot) drainCandidateSignals() {
	for {
		select {
		case <-s.candidateCh:
		default:
			return
		}
	}
}

func (s *tunnelSlot) wait(ctx context.Context, d time.Duration) bool {
	ctx = nonNilContext(ctx)
	if d < 0 {
		d = 0
	}
	select {
	case <-ctx.Done():
		return false
	case <-s.candidateCh:
		return false
	case <-s.modeCh:
		return false
	case <-time.After(d):
		return true
	}
}

// start launches the slot's independent supervisor goroutine if enabled and
// not already running.
func (s *tunnelSlot) start(parentCtx context.Context) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.startLocked(parentCtx)
}

func (s *tunnelSlot) startLocked(parentCtx context.Context) {
	parentCtx = nonNilContext(parentCtx)
	if s.destroyed || !s.isEnabled() || parentCtx.Err() != nil {
		return
	}
	s.runMu.Lock()
	if s.running {
		s.runMu.Unlock()
		return
	}
	slotCtx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})
	s.running = true
	s.cancel = cancel
	s.done = done
	runFn := s.runFn
	if runFn == nil {
		runFn = s.run
	}
	s.runMu.Unlock()

	go func() {
		defer func() {
			s.stopTunnel()
			s.mu.Lock()
			s.current = nil
			s.target = nil
			s.state = StateIdle
			s.stateDetail = ""
			s.mu.Unlock()
			s.runMu.Lock()
			s.running = false
			s.cancel = nil
			s.runMu.Unlock()
			close(done)
		}()
		runFn(slotCtx)
	}()
}

// stop cancels the slot's supervisor goroutine and waits for its tunnel and
// kernel routing policy to be torn down cleanly.
func (s *tunnelSlot) stop() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.stopLocked()
}

func (s *tunnelSlot) stopLocked() {
	if s.destroyed {
		return
	}
	s.runMu.Lock()
	cancel := s.cancel
	done := s.done
	running := s.running
	s.runMu.Unlock()
	if !running {
		s.stopTunnel()
		s.mu.Lock()
		s.current = nil
		s.target = nil
		s.state = StateIdle
		s.stateDetail = ""
		s.mu.Unlock()
		return
	}
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// destroy permanently stops the slot and removes all kernel policy rules
// before its policy slot is returned to the allocator. Subsequent calls to
// start/stop/reconcile become no-ops so a deleted slot can never clear a
// recycled policy now owned by a newer route group.
func (s *tunnelSlot) destroy() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.destroyed {
		return
	}
	s.stopLocked()
	s.egress.Destroy()
	s.destroyed = true
}

// reconcile aligns the slot's running supervisor with its latest enabled
// state and manager lifecycle. Holding lifecycleMu ensures overlapping
// disable/enable updates always converge to the final persisted state.
func (s *tunnelSlot) reconcile(parentCtx context.Context, modeChanged bool) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.destroyed {
		return
	}

	parentCtx = nonNilContext(parentCtx)
	if !s.isEnabled() || !s.mgr.isRunning() || parentCtx.Err() != nil {
		s.stopLocked()
		return
	}

	s.runMu.Lock()
	running := s.running
	s.runMu.Unlock()
	if running {
		if modeChanged {
			s.notifyModeChanged()
		}
		return
	}
	s.startLocked(parentCtx)
}

func (s *tunnelSlot) hasEligibleCandidate(candidates []*node.Node) bool {
	for _, n := range candidates {
		if n == nil {
			continue
		}
		if !s.isCandidateBlocked(n) {
			return true
		}
	}
	return false
}

func (s *tunnelSlot) isCandidateBlocked(n *node.Node) bool {
	if n == nil {
		return true
	}
	if s.isFixedNode(n) {
		return false
	}
	return s.mgr.isBlacklisted(n) || s.mgr.isCoolingDown(n)
}

func routeCandidateDetail(mode, country, fixed string) string {
	switch mode {
	case "country":
		country = strings.TrimSpace(country)
		if country != "" {
			return "no candidates for country: " + strings.ToUpper(country)
		}
	case "fixed":
		fixed = strings.TrimSpace(fixed)
		if fixed != "" {
			return "locked node not found in candidate pool: " + fixed
		}
	}
	return "no candidates for route mode"
}

func (s *tunnelSlot) waitBackoff(ctx context.Context, d time.Duration) bool {
	ctx = nonNilContext(ctx)
	if d <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-s.modeCh:
		return false
	case <-s.recoveryCh:
		return false
	case <-time.After(d):
		return true
	}
}

func (s *tunnelSlot) run(ctx context.Context) {
	s.drainCandidateSignals()
	s.drainRecoverySignals()
	nodes := s.mgr.candidateSnapshot()
	var lastExhaustRefresh time.Time
	exhaustBackoff := 30 * time.Second
	const maxExhaustBackoff = 5 * time.Minute

	for {
		if ctx.Err() != nil {
			return
		}
		if len(nodes) == 0 {
			nodes = s.mgr.candidateSnapshot()
		}
		if len(nodes) == 0 {
			logx.Warn("no candidate nodes available; waiting for the next refresh", "group", s.id)
			if lastExhaustRefresh.IsZero() || time.Since(lastExhaustRefresh) >= time.Minute {
				lastExhaustRefresh = time.Now()
				s.mgr.requestRefresh()
			}
			if !s.wait(ctx, s.mgr.refreshInterval()) && ctx.Err() != nil {
				return
			}
			nodes = s.mgr.candidateSnapshot()
			continue
		}
		candidates := s.selectCandidates(nodes)
		if len(candidates) == 0 {
			mode, country, fixed := s.routeConfig()
			detail := routeCandidateDetail(mode, country, fixed)
			s.setState(StateDrifting, detail)
			logx.Error("no candidates for current route mode", "group", s.id, "mode", mode, "country", country, "node", fixed, "detail", detail)
			if !s.wait(ctx, s.mgr.refreshInterval()) && ctx.Err() != nil {
				return
			}
			nodes = s.mgr.candidateSnapshot()
			continue
		}
		if !s.hasEligibleCandidate(candidates) {
			cooldownRem := s.mgr.earliestCooldownRemaining(candidates)
			if cooldownRem > 0 {
				s.setState(StateDrifting, "all candidates in cooldown")
			} else {
				s.setState(StateDrifting, "all candidates blacklisted")
				if recovered := s.mgr.tryRecoverBlacklistedCandidates(ctx, s.id, candidates); recovered > 0 {
					exhaustBackoff = 30 * time.Second
					nodes = s.mgr.candidateSnapshot()
					continue
				}
			}
			if lastExhaustRefresh.IsZero() || time.Since(lastExhaustRefresh) >= exhaustBackoff {
				lastExhaustRefresh = time.Now()
				s.mgr.requestRefresh()
			}
			waitFor := exhaustBackoff
			if ri := s.mgr.refreshInterval(); ri < waitFor {
				waitFor = ri
			}
			if cooldownRem > 0 && cooldownRem < waitFor {
				waitFor = cooldownRem
			}
			if !s.waitBackoff(ctx, waitFor) && ctx.Err() != nil {
				return
			}
			if ctx.Err() == nil && s.hasEligibleCandidate(s.selectCandidates(s.mgr.candidateSnapshot())) {
				exhaustBackoff = 30 * time.Second
				nodes = s.mgr.candidateSnapshot()
				continue
			}
			if exhaustBackoff < maxExhaustBackoff {
				exhaustBackoff *= 2
				if exhaustBackoff > maxExhaustBackoff {
					exhaustBackoff = maxExhaustBackoff
				}
			}
			nodes = s.mgr.candidateSnapshot()
			continue
		}
		err := s.connectLoop(ctx, candidates)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errModeChanged) {
			exhaustBackoff = 30 * time.Second
			logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
			nodes = s.mgr.candidateSnapshot()
			continue
		}
		s.setState(StateDrifting, "all candidates exhausted")
		logx.Error("connect loop exhausted candidates", "group", s.id, "err", err)
		if lastExhaustRefresh.IsZero() || time.Since(lastExhaustRefresh) >= exhaustBackoff {
			lastExhaustRefresh = time.Now()
			s.mgr.requestRefresh()
		}
		waitFor := exhaustBackoff
		if ri := s.mgr.refreshInterval(); ri < waitFor {
			waitFor = ri
		}
		if !s.wait(ctx, waitFor) && ctx.Err() != nil {
			return
		}
		if exhaustBackoff < maxExhaustBackoff {
			exhaustBackoff *= 2
			if exhaustBackoff > maxExhaustBackoff {
				exhaustBackoff = maxExhaustBackoff
			}
		}
		nodes = s.mgr.candidateSnapshot()
	}
}

func deprioritizeHost(nodes []*node.Node, host string) []*node.Node {
	if host == "" || len(nodes) <= 1 {
		return nodes
	}
	out := make([]*node.Node, 0, len(nodes))
	var deferred []*node.Node
	for _, n := range nodes {
		if n != nil && n.HostName == host {
			deferred = append(deferred, n)
		} else if n != nil {
			out = append(out, n)
		}
	}
	return append(out, deferred...)
}

func (s *tunnelSlot) connectLoop(ctx context.Context, nodes []*node.Node) error {
	if s.testConnectFn != nil {
		return s.connectLoopSerial(ctx, nodes)
	}
	return s.connectLoopParallel(ctx, nodes)
}

func (s *tunnelSlot) monitorActive(ctx context.Context, n *node.Node) error {
	if s.testMonitorFn != nil {
		return s.testMonitorFn(ctx, n, 0)
	}
	return s.monitor(ctx, n)
}

func (s *tunnelSlot) connectLoopParallel(ctx context.Context, nodes []*node.Node) error {
	keepOnExhaust := s.liveTunnel()
	attempted := make(map[string]bool)
	rotateHost := s.takeRotateFrom()
	if rotateHost != "" {
		nodes = deprioritizeHost(nodes, rotateHost)
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		eligible := make([]*node.Node, 0, len(nodes))
		for _, cand := range nodes {
			if cand == nil || attempted[candidateKey(cand)] {
				continue
			}
			if s.isCandidateBlocked(cand) {
				continue
			}
			eligible = append(eligible, cand)
		}

		if len(eligible) == 0 {
			if keepOnExhaust && s.liveTunnel() {
				cur := s.currentNode()
				if cur == nil {
					s.stopTunnel()
					return errors.New("all candidates exhausted")
				}
				logx.Warn("all candidates failed; keeping current tunnel", "group", s.id, "host", cur.HostName)
				err := s.monitorActive(ctx, cur)
				if ctx.Err() != nil {
					s.stopTunnel()
					return ctx.Err()
				}
				if errors.Is(err, errModeChanged) {
					next, ok := s.cachedCandidates()
					if !ok {
						return errModeChanged
					}
					rotateHost = s.takeRotateFrom()
					nodes = deprioritizeHost(next, rotateHost)
					keepOnExhaust = true
					attempted = make(map[string]bool)
					logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
					continue
				}
				logx.Warn("node degraded, drifting", "group", s.id, "host", cur.HostName, "err", err)
				s.mgr.markBlacklisted(cur, err.Error())
				s.stopTunnel()
				return err
			}
			if s.tun != nil || s.egress.Ready() {
				s.stopTunnel()
			}
			return errors.New("all candidates exhausted")
		}

		var activeNode *node.Node
		cur := s.currentNode()
		currentHost := ""
		if cur != nil {
			currentHost = cur.HostName
		}

		// Reuse the active tunnel immediately when the top eligible candidate is
		// already serving and not being rotated away.
		if s.liveTunnel() && currentHost != "" && eligible[0].HostName == currentHost && currentHost != rotateHost {
			activeNode = eligible[0]
			attempted[candidateKey(activeNode)] = true
			s.setState(StateConnected, activeNode.HostName)
			logx.Info("already on target node", "group", s.id, "host", activeNode.HostName)
		}

		// Fast path: promote a pre-warmed, health-verified standby tunnel in milliseconds.
		mode, _, _ := s.routeConfig()
		if activeNode == nil && mode != "fixed" {
			exclude := map[string]bool{}
			if rotateHost != "" {
				exclude[rotateHost] = true
			}
			if currentHost != "" {
				exclude[currentHost] = true
			}
			promoted, ok, perr := s.tryPromoteStandby(ctx, exclude)
			if perr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if errors.Is(perr, errLocalFailure) {
					done, nextNodes, nextRotate, retErr := s.handleLocalFailure(ctx, perr)
					if done {
						return retErr
					}
					if nextNodes != nil {
						nodes = nextNodes
					}
					rotateHost = nextRotate
					keepOnExhaust = true
					attempted = make(map[string]bool)
					continue
				}
			}
			if ok {
				activeNode = promoted
				rotateHost = ""
				attempted[candidateKey(activeNode)] = true
			}
		}

		// If the current tunnel was already blacklisted (degraded) and standby
		// promotion missed, tear down the dead tunnel before racing.
		if activeNode == nil && s.liveTunnel() && cur != nil && s.mgr.isBlacklisted(cur) && !s.isFixedNode(cur) {
			s.stopTunnel()
			keepOnExhaust = false
		}

		// Parallel race across multiple candidates when no warm standby is available.
		if activeNode == nil {
			conc := s.mgr.connectConcurrency()
			if mode == "fixed" || len(eligible) <= 1 {
				conc = 1
			}
			winner, failedKeys, err := s.raceConnect(ctx, eligible, conc)
			for _, key := range failedKeys {
				attempted[key] = true
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if errors.Is(err, errModeChanged) {
					next, ok := s.cachedCandidates()
					if !ok {
						return errModeChanged
					}
					rotateHost = s.takeRotateFrom()
					nodes = deprioritizeHost(next, rotateHost)
					keepOnExhaust = s.liveTunnel()
					attempted = make(map[string]bool)
					logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
					continue
				}
				if errors.Is(err, errLocalFailure) {
					done, nextNodes, nextRotate, retErr := s.handleLocalFailure(ctx, err)
					if done {
						return retErr
					}
					if nextNodes != nil {
						nodes = nextNodes
					}
					rotateHost = nextRotate
					keepOnExhaust = true
					attempted = make(map[string]bool)
					continue
				}
				for _, cand := range eligible {
					attempted[candidateKey(cand)] = true
				}
				if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
					nodes = s.selectCandidates(latest)
					if rotateHost != "" {
						nodes = deprioritizeHost(nodes, rotateHost)
					}
				}
				continue
			}
			activeNode = winner
			rotateHost = ""
			attempted[candidateKey(activeNode)] = true
		}

		err := s.monitorActive(ctx, activeNode)
		if ctx.Err() != nil {
			s.stopTunnel()
			return ctx.Err()
		}
		if errors.Is(err, errModeChanged) {
			next, ok := s.cachedCandidates()
			if !ok {
				return errModeChanged
			}
			rotateHost = s.takeRotateFrom()
			nodes = deprioritizeHost(next, rotateHost)
			keepOnExhaust = true
			attempted = make(map[string]bool)
			logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
			continue
		}
		logx.Warn("node degraded, drifting", "group", s.id, "host", activeNode.HostName, "err", err)
		s.mgr.markBlacklisted(activeNode, err.Error())
		if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
			nodes = s.selectCandidates(latest)
		}
		attempted = make(map[string]bool)
		rotateHost = ""
		// If a warm standby is already verified, keep the current egress slot intact
		// for an instant make-before-break Switch on the next iteration; otherwise
		// tear down the dead tunnel immediately so failover races cleanly.
		if s.hasReadyStandbyExcluding(activeNode.HostName) {
			keepOnExhaust = false
		} else {
			s.stopTunnel()
			keepOnExhaust = false
		}
	}
}

func (s *tunnelSlot) handleLocalFailure(ctx context.Context, err error) (done bool, nextNodes []*node.Node, nextRotate string, retErr error) {
	if s.liveTunnel() {
		cur := s.currentNode()
		if cur == nil {
			s.stopTunnel()
			return true, nil, "", err
		}
		monitorFn := s.monitorFor
		if s.testMonitorFn != nil {
			monitorFn = s.testMonitorFn
		}
		merr := monitorFn(ctx, cur, s.mgr.cfg.ProbeInterval)
		if ctx.Err() != nil {
			s.stopTunnel()
			return true, nil, "", ctx.Err()
		}
		if errors.Is(merr, errModeChanged) {
			next, ok := s.cachedCandidates()
			if !ok {
				return true, nil, "", errModeChanged
			}
			rot := s.takeRotateFrom()
			logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
			return false, deprioritizeHost(next, rot), rot, nil
		}
		if errors.Is(merr, errLocalRetry) {
			if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
				return false, s.selectCandidates(latest), "", nil
			}
			return false, nil, "", nil
		}
		logx.Warn("preserved tunnel degraded during local-failure backoff", "group", s.id, "host", cur.HostName, "err", merr)
		s.mgr.markBlacklisted(cur, merr.Error())
		s.stopTunnel()
		return true, nil, "", merr
	}
	if !sleepCtx(ctx, s.mgr.cfg.ProbeInterval) {
		return true, nil, "", ctx.Err()
	}
	return true, nil, "", err
}

func (s *tunnelSlot) connectLoopSerial(ctx context.Context, nodes []*node.Node) error {
	keepOnExhaust := s.liveTunnel()
	attempted := make(map[string]bool)
	if rotateHost := s.takeRotateFrom(); rotateHost != "" {
		nodes = deprioritizeHost(nodes, rotateHost)
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var n *node.Node
		for _, candidate := range nodes {
			if candidate != nil && !attempted[candidateKey(candidate)] {
				n = candidate
				break
			}
		}
		if n == nil {
			if keepOnExhaust && s.liveTunnel() {
				cur := s.currentNode()
				if cur == nil {
					s.stopTunnel()
					return errors.New("all candidates exhausted")
				}
				logx.Warn("all candidates failed; keeping current tunnel", "group", s.id, "host", cur.HostName)
				err := s.monitor(ctx, cur)
				if ctx.Err() != nil {
					s.stopTunnel()
					return ctx.Err()
				}
				if errors.Is(err, errModeChanged) {
					next, ok := s.cachedCandidates()
					if !ok {
						return errModeChanged
					}
					nodes = deprioritizeHost(next, s.takeRotateFrom())
					keepOnExhaust = true
					attempted = make(map[string]bool)
					logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
					continue
				}
				logx.Warn("node degraded, drifting", "group", s.id, "host", cur.HostName, "err", err)
				s.mgr.markBlacklisted(cur, err.Error())
				s.stopTunnel()
				return err
			}
			if s.tun != nil || s.egress.Ready() {
				s.stopTunnel()
			}
			return errors.New("all candidates exhausted")
		}
		attempted[candidateKey(n)] = true
		if s.isCandidateBlocked(n) {
			continue
		}
		connectFn := s.connectAndVerify
		if s.testConnectFn != nil {
			connectFn = s.testConnectFn
		}
		if err := connectFn(ctx, n); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errLocalFailure) {
				logx.Warn("local runtime/egress failure, preserving node reputation", "group", s.id, "host", n.HostName, "err", err)
				if s.liveTunnel() {
					// Keep monitoring the preserved serving tunnel during the
					// retry backoff so exit events and health probes never stall.
					cur := s.currentNode()
					if cur == nil {
						s.stopTunnel()
						return err
					}
					monitorFn := s.monitorFor
					if s.testMonitorFn != nil {
						monitorFn = s.testMonitorFn
					}
					merr := monitorFn(ctx, cur, s.mgr.cfg.ProbeInterval)
					if ctx.Err() != nil {
						s.stopTunnel()
						return ctx.Err()
					}
					if errors.Is(merr, errModeChanged) {
						next, ok := s.cachedCandidates()
						if !ok {
							return errModeChanged
						}
						nodes = deprioritizeHost(next, s.takeRotateFrom())
						keepOnExhaust = true
						attempted = make(map[string]bool)
						logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
						continue
					}
					if errors.Is(merr, errLocalRetry) {
						if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
							nodes = s.selectCandidates(latest)
						}
						keepOnExhaust = true
						attempted = make(map[string]bool)
						continue
					}
					logx.Warn("preserved tunnel degraded during local-failure backoff", "group", s.id, "host", cur.HostName, "err", merr)
					s.mgr.markBlacklisted(cur, merr.Error())
					s.stopTunnel()
					return merr
				}
				if !sleepCtx(ctx, s.mgr.cfg.ProbeInterval) {
					return ctx.Err()
				}
				return err
			}
			logx.Warn("node failed", "group", s.id, "host", n.HostName, "err", err)
			s.mgr.markBlacklisted(n, err.Error())
			if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
				nodes = s.selectCandidates(latest)
			}
			continue
		}
		err := s.monitor(ctx, n)
		if ctx.Err() != nil {
			s.stopTunnel()
			return ctx.Err()
		}
		if errors.Is(err, errModeChanged) {
			next, ok := s.cachedCandidates()
			if !ok {
				return errModeChanged
			}
			nodes = deprioritizeHost(next, s.takeRotateFrom())
			keepOnExhaust = true
			attempted = make(map[string]bool)
			logx.Info("route mode changed; re-evaluating candidates", "group", s.id)
			continue
		}
		logx.Warn("node degraded, drifting", "group", s.id, "host", n.HostName, "err", err)
		s.mgr.markBlacklisted(n, err.Error())
		if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
			nodes = s.selectCandidates(latest)
		}
		if !s.liveTunnel() {
			s.stopTunnel()
			keepOnExhaust = false
		} else {
			keepOnExhaust = true
		}
	}
}

func (s *tunnelSlot) monitor(ctx context.Context, n *node.Node) error {
	return s.monitorFor(ctx, n, 0)
}

func (s *tunnelSlot) monitorFor(ctx context.Context, n *node.Node, retryAfter time.Duration) error {
	s.setState(StateConnected, n.HostName)
	if retryAfter == 0 {
		s.ensureStandbyWarmer(ctx, n.HostName)
	}
	fails := 0
	var lastAliveMark time.Time
	ticker := time.NewTicker(s.mgr.cfg.ProbeInterval)
	defer ticker.Stop()
	latTicker := time.NewTicker(s.mgr.cfg.LatencyInterval)
	defer latTicker.Stop()

	var retryC <-chan time.Time
	if retryAfter > 0 {
		retryTimer := time.NewTimer(retryAfter)
		defer retryTimer.Stop()
		retryC = retryTimer.C
	}

	tunEvents := s.tun.Events()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.modeCh:
			return errModeChanged
		case <-retryC:
			return errLocalRetry
		case ev, ok := <-tunEvents:
			if !ok {
				return errors.New("tunnel event channel closed")
			}
			if ev.Type == tunnel.EventExit {
				return fmt.Errorf("openvpn exited: %s", ev.Line)
			}
		case <-ticker.C:
			if err := s.prober.Check(ctx); err != nil {
				fails++
				logx.Warn("probe failed", "group", s.id, "host", n.HostName, "fails", fails, "err", err)
				if fails >= s.mgr.cfg.HealthMaxFails {
					return errors.New("health degraded: consecutive probe failures")
				}
			} else {
				if fails > 0 {
					logx.Info("probe recovered", "group", s.id, "host", n.HostName, "after_fails", fails)
				}
				fails = 0
				now := s.mgr.now()
				if lastAliveMark.IsZero() || now.Sub(lastAliveMark) >= time.Minute {
					s.mgr.markNodeAlive(n)
					lastAliveMark = now
				}
			}
		case <-latTicker.C:
			s.measureLiveLatency(ctx, n)
		}
	}
}

func (s *tunnelSlot) measureLiveLatency(ctx context.Context, n *node.Node) {
	start := time.Now()
	conn, err := s.egress.DialContext(ctx, "tcp", n.RemoteAddr(), 3*time.Second, 0)
	if err != nil {
		return
	}
	_ = conn.Close()
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	s.mu.Lock()
	if s.current != nil && s.current.HostName == n.HostName {
		c := cloneNode(s.current)
		c.LatencyMS = ms
		s.current = c
	}
	s.mu.Unlock()
	logx.Debug("live latency", "group", s.id, "host", n.HostName, "ms", ms)
}

func (s *tunnelSlot) prepareFiles(n *node.Node) (string, string, error) {
	safeConfig, err := vpngate.ValidateOpenVPNProfile(n.ConfigText, n.IP)
	if err != nil {
		return "", "", fmt.Errorf("unsafe OpenVPN profile: %w", err)
	}
	// Isolate config/auth files per route group so concurrent slots never race
	// when writing OpenVPN profiles for the same node.
	cfgDir := filepath.Join(s.mgr.cfg.DataDir, "configs", sanitizeName(s.id))
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return "", "", err
	}
	if err := os.Chmod(cfgDir, 0o700); err != nil {
		return "", "", err
	}
	name := sanitizeName(n.HostName)
	if name == "" {
		name = sanitizeName(n.IP)
	}
	cfgPath := filepath.Join(cfgDir, name+".ovpn")
	if err := writePrivateFile(cfgPath, []byte(safeConfig)); err != nil {
		return "", "", err
	}
	authPath := filepath.Join(cfgDir, "openvpn.auth")
	auth := fmt.Sprintf("%s\n%s\n", s.mgr.cfg.OpenVPNAuthUser, s.mgr.cfg.OpenVPNAuthPass)
	if err := writePrivateFile(authPath, []byte(auth)); err != nil {
		return "", "", err
	}
	return cfgPath, authPath, nil
}

func writePrivateFile(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, time.Now().UnixNano(), tmpFileSeq.Add(1))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *tunnelSlot) selectCandidates(nodes []*node.Node) []*node.Node {
	mode, country, fixed := s.routeConfig()
	switch mode {
	case "country":
		wanted := map[string]bool{}
		for _, c := range strings.Split(country, ",") {
			c = strings.ToUpper(strings.TrimSpace(c))
			if c != "" {
				wanted[c] = true
			}
		}
		s.mgr.purityMu.Lock()
		purityCache := s.mgr.loadPurityCache()
		s.mgr.purityMu.Unlock()
		var out []*node.Node
		for _, n := range nodes {
			if n != nil && wanted[s.mgr.effectiveCountryCode(n, purityCache)] {
				out = append(out, n)
			}
		}
		return s.mgr.preferNonHosting(out)
	case "fixed":
		for _, n := range nodes {
			if n != nil && (n.HostName == fixed || n.IP == fixed) {
				return []*node.Node{n}
			}
		}
		return nil
	default:
		out := make([]*node.Node, 0, len(nodes))
		for _, n := range nodes {
			if n != nil {
				out = append(out, n)
			}
		}
		return s.mgr.preferNonHosting(out)
	}
}

func (s *tunnelSlot) isFixedNode(n *node.Node) bool {
	if n == nil {
		return false
	}
	mode, _, fixed := s.routeConfig()
	return mode == "fixed" && fixed != "" && (n.HostName == fixed || n.IP == fixed)
}

func (s *tunnelSlot) cachedCandidates() ([]*node.Node, bool) {
	if latest := s.mgr.candidateSnapshot(); len(latest) > 0 {
		out := s.selectCandidates(latest)
		if len(out) > 0 {
			return out, true
		}
	}
	cached, err := s.mgr.store.LoadNodes()
	if err != nil || len(cached) == 0 {
		return nil, false
	}
	return s.selectCandidates(cached), true
}

func (s *tunnelSlot) eligibleCandidates(nodes []*node.Node) []*node.Node {
	candidates := s.selectCandidates(nodes)
	eligible := make([]*node.Node, 0, len(candidates))
	for _, n := range candidates {
		if n == nil {
			continue
		}
		if !s.isCandidateBlocked(n) {
			eligible = append(eligible, n)
		}
	}
	return eligible
}

func (s *tunnelSlot) updateDemoCurrent(nodes []*node.Node) {
	if !s.isEnabled() {
		s.mu.Lock()
		s.current = nil
		s.target = nil
		s.state = StateIdle
		s.stateDetail = "disabled"
		s.mu.Unlock()
		return
	}
	candidates := s.selectCandidates(nodes)
	if len(candidates) == 0 {
		s.mu.Lock()
		s.current = nil
		s.target = nil
		s.state = StateDrifting
		s.stateDetail = "demo route has no matching node"
		s.mu.Unlock()
		return
	}
	eligible := s.eligibleCandidates(nodes)
	if len(eligible) == 0 {
		s.mu.Lock()
		s.current = nil
		s.target = nil
		s.state = StateDrifting
		s.stateDetail = "all candidates blacklisted"
		s.mu.Unlock()
		return
	}
	chosen := eligible[0]
	if cur := s.currentNode(); cur != nil {
		for _, cand := range eligible {
			if cand.HostName == cur.HostName {
				chosen = cand
				break
			}
		}
	}
	s.mu.Lock()
	s.current = cloneNode(chosen)
	s.target = nil
	s.state = StateConnected
	s.stateDetail = chosen.HostName
	s.mu.Unlock()
	logx.Info("state", "group", s.id, "state", string(StateConnected), "detail", chosen.HostName)
}

func normalizeAndValidateRouteGroup(rg state.RouteGroup, allowEmptyID bool) (state.RouteGroup, error) {
	rg.ID = strings.ToLower(strings.TrimSpace(rg.ID))
	rg.Name = strings.TrimSpace(rg.Name)
	rg.Mode = strings.ToLower(strings.TrimSpace(rg.Mode))
	rg.Country = strings.ToUpper(strings.TrimSpace(rg.Country))
	rg.Node = strings.TrimSpace(rg.Node)

	if rg.Mode == "" {
		rg.Mode = "auto"
	}
	if err := validateRouteParams(rg.Mode, rg.Country, rg.Node); err != nil {
		return state.RouteGroup{}, fmt.Errorf("%w: %v", ErrRouteGroupInvalid, err)
	}
	switch rg.Mode {
	case "auto":
		rg.Country = ""
		rg.Node = ""
	case "country":
		rg.Node = ""
	case "fixed":
		rg.Country = ""
	}
	if rg.ID == "" {
		if !allowEmptyID {
			return state.RouteGroup{}, fmt.Errorf("%w: route group id is required", ErrRouteGroupInvalid)
		}
	} else if !validRouteGroupID(rg.ID) {
		return state.RouteGroup{}, fmt.Errorf("%w: invalid id %q (use 1-32 lowercase letters, digits, or hyphens)", ErrRouteGroupInvalid, rg.ID)
	}
	if rg.Name == "" && rg.ID != "" {
		if rg.ID == state.DefaultRouteGroupID {
			rg.Name = "Default"
		} else {
			rg.Name = rg.ID
		}
	}
	return rg, nil
}

func validateRouteParams(mode, country, nodeName string) error {
	switch mode {
	case "auto", "country", "fixed":
	default:
		return fmt.Errorf("invalid route mode %q (want auto|country|fixed)", mode)
	}
	if mode == "country" && country == "" {
		return errors.New("country mode requires a country code (e.g. JP)")
	}
	if mode == "fixed" && nodeName == "" {
		return errors.New("fixed mode requires a node hostname or IP")
	}
	return nil
}

func validRouteGroupID(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	for i, r := range id {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && r != '-' {
			return false
		}
	}
	return true
}

func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func slugifyRouteGroupBase(name string, maxLen int) string {
	var builder strings.Builder
	prevDash := false
	for _, ch := range strings.ToLower(strings.TrimSpace(name)) {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			builder.WriteRune(ch)
			prevDash = false
		} else if !prevDash && builder.Len() > 0 {
			builder.WriteByte('-')
			prevDash = true
		}
		if builder.Len() >= maxLen {
			break
		}
	}
	return strings.Trim(builder.String(), "-")
}

func generateUniqueRouteGroupID(rawName string, exists func(string) bool) string {
	isTaken := func(id string) bool {
		return id == state.DefaultRouteGroupID || (exists != nil && exists(id))
	}
	slug := slugifyRouteGroupBase(rawName, 24)
	if slug != "" {
		base := slug
		if isAllDigits(slug) {
			base = "rg-" + slug
			if len(base) > 24 {
				base = strings.TrimRight(base[:24], "-")
			}
		}
		if validRouteGroupID(base) && !isTaken(base) {
			return base
		}
		for num := 2; num <= 9999; num++ {
			suffix := fmt.Sprintf("-%d", num)
			prefix := base
			if maxPrefix := 32 - len(suffix); len(prefix) > maxPrefix {
				prefix = strings.TrimRight(prefix[:maxPrefix], "-")
			}
			if prefix == "" {
				prefix = "rg"
			}
			cand := prefix + suffix
			if validRouteGroupID(cand) && !isTaken(cand) {
				return cand
			}
		}
	}

	for attempt := 0; attempt < 64; attempt++ {
		var buf [4]byte
		if _, err := rand.Read(buf[:]); err == nil {
			cand := "rg-" + hex.EncodeToString(buf[:])
			if validRouteGroupID(cand) && !isTaken(cand) {
				return cand
			}
		}
	}
	for num := 1; ; num++ {
		cand := fmt.Sprintf("rg-%d", num)
		if validRouteGroupID(cand) && !isTaken(cand) {
			return cand
		}
	}
}
