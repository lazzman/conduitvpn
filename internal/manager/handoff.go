package manager

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"conduitvpn/internal/health"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/node"
	"conduitvpn/internal/tunnel"
)

// errLocalFailure marks local host/runtime failures (TUN unavailable, local
// config/process I/O, or kernel egress routing setup) so healthy remote nodes
// are never written into the shared persistent blacklist.
var errLocalFailure = errors.New("local runtime failure")

func connectPlan(live bool, currentHost, nextHost string) string {
	if live && currentHost != "" && currentHost == nextHost {
		return "reuse"
	}
	if live {
		return "handoff"
	}
	return "cold"
}

func (s *tunnelSlot) connectAndVerify(ctx context.Context, n *node.Node) error {
	if n == nil {
		return errors.New("nil node")
	}
	cur := s.currentNode()
	currentHost := ""
	if cur != nil {
		currentHost = cur.HostName
	}
	switch connectPlan(s.liveTunnel(), currentHost, n.HostName) {
	case "reuse":
		s.setState(StateConnected, n.HostName)
		logx.Info("already on target node", "group", s.id, "host", n.HostName)
		return nil
	case "handoff":
		return s.switchTo(ctx, n)
	default:
		if s.tun != nil {
			s.stopTunnel()
		}
		return s.coldStart(ctx, n)
	}
}

func (s *tunnelSlot) coldStart(ctx context.Context, n *node.Node) error {
	s.setTarget(n)
	s.setState(StateConnecting, n.HostName)

	fail := func(err error) error {
		s.clearTarget()
		s.stopTunnel()
		return err
	}

	cfgPath, authPath, err := s.prepareFiles(n)
	if err != nil {
		return fail(fmt.Errorf("%w: prepare files: %v", errLocalFailure, err))
	}

	// All isolated tunnel slots run with --route-nopull so multiple tunnels
	// coexist safely without hijacking the global default route.
	tun := tunnel.New()
	if err := tun.Start(tunnel.Options{
		ConfigFile:  cfgPath,
		AuthFile:    authPath,
		RouteNoPull: true,
	}); err != nil {
		return fail(fmt.Errorf("%w: spawn openvpn: %v", errLocalFailure, err))
	}
	s.tun = tun
	if err := tun.WaitHandshakeContext(ctx, s.mgr.cfg.ConnectTimeout); err != nil {
		if errors.Is(err, tunnel.ErrTunUnavailable) {
			return fail(fmt.Errorf("%w: %v", errLocalFailure, err))
		}
		return fail(err)
	}

	if !sleepCtx(ctx, s.mgr.cfg.ProbeSettle) {
		return fail(ctx.Err())
	}
	device := tun.Device()
	if device == "" {
		return fail(errors.New("OpenVPN did not report a tunnel device"))
	}

	// Verify connectivity via an isolated temporary device prober BEFORE
	// configuring the serving egress controller, so proxy sockets fail closed
	// until the tunnel is proven healthy.
	prober, cleanupRoute, err := health.NewDeviceProber(s.mgr.cfg.HealthAddr, s.mgr.cfg.ProbeTimeout, device)
	if err != nil {
		return fail(fmt.Errorf("%w: %v", errLocalFailure, err))
	}
	var cleanupOnce sync.Once
	runCleanup := func() { cleanupOnce.Do(cleanupRoute) }
	defer runCleanup()
	// On failure, release the probe route BEFORE stopping OpenVPN so another
	// concurrent slot reusing the same utunN device cannot inherit a stale ref.
	failWithCleanup := func(err error) error {
		runCleanup()
		return fail(err)
	}

	tries := s.mgr.cfg.InitialProbeTries
	if tries < 1 {
		tries = 1
	}
	var lastErr error
	healthy := false
	for i := 0; i < tries; i++ {
		probeErr := prober.Check(ctx)
		if probeErr == nil {
			healthy = true
			break
		}
		lastErr = probeErr
		logx.Warn("initial probe failed", "group", s.id, "host", n.HostName, "try", i+1, "err", probeErr)
		if i+1 < tries && !sleepCtx(ctx, s.mgr.cfg.ProbeInterval) {
			return failWithCleanup(ctx.Err())
		}
	}
	if !healthy {
		return failWithCleanup(fmt.Errorf("initial probe degraded: %v", lastErr))
	}

	if s.egress.Isolated() {
		if err := s.egress.Configure(device); err != nil {
			return failWithCleanup(fmt.Errorf("%w: configure tunnel egress: %v", errLocalFailure, err))
		}
	}

	s.setCurrent(n)
	s.clearTarget()
	s.mgr.markNodeAlive(n)
	s.setState(StateConnected, n.HostName)
	logx.Info("tunnel healthy", "group", s.id, "host", n.HostName, "remote", n.RemoteAddr(), "device", device)
	return nil
}

// switchTo brings up a route-nopull standby tunnel and cuts over only after
// handshake and health checks succeed. On failure the serving tunnel is kept.
func (s *tunnelSlot) switchTo(ctx context.Context, n *node.Node) error {
	from := ""
	if cur := s.currentNode(); cur != nil {
		from = cur.HostName
	}
	s.setTarget(n)
	s.setState(StateConnecting, n.HostName)
	logx.Info("preparing tunnel handoff", "group", s.id, "from", from, "to", n.HostName)

	fail := func(err error) error {
		s.clearTarget()
		if cur := s.currentNode(); cur != nil && s.liveTunnel() {
			s.setState(StateConnected, cur.HostName)
		}
		logx.Warn("standby failed, keeping current tunnel", "group", s.id, "host", n.HostName, "err", err)
		return err
	}

	cfgPath, authPath, err := s.prepareFiles(n)
	if err != nil {
		return fail(fmt.Errorf("%w: prepare files: %v", errLocalFailure, err))
	}

	next := tunnel.New()
	if err := next.Start(tunnel.Options{
		ConfigFile:  cfgPath,
		AuthFile:    authPath,
		RouteNoPull: true,
	}); err != nil {
		return fail(fmt.Errorf("%w: spawn standby openvpn: %v", errLocalFailure, err))
	}

	failStandby := func(err error) error {
		_ = next.Stop()
		return fail(err)
	}

	if err := next.WaitHandshakeContext(ctx, s.mgr.cfg.ConnectTimeout); err != nil {
		if errors.Is(err, tunnel.ErrTunUnavailable) {
			return failStandby(fmt.Errorf("%w: %v", errLocalFailure, err))
		}
		return failStandby(err)
	}
	logx.Info("standby handshake ok", "group", s.id, "host", n.HostName, "device", next.Device())

	if !sleepCtx(ctx, s.mgr.cfg.ProbeSettle) {
		return failStandby(ctx.Err())
	}
	device := next.Device()
	if device == "" {
		return failStandby(errors.New("OpenVPN did not report a tunnel device"))
	}

	prober, cleanupRoute, err := health.NewDeviceProber(s.mgr.cfg.HealthAddr, s.mgr.cfg.ProbeTimeout, device)
	if err != nil {
		return failStandby(fmt.Errorf("%w: %v", errLocalFailure, err))
	}
	var cleanupOnce sync.Once
	runCleanup := func() { cleanupOnce.Do(cleanupRoute) }
	defer runCleanup()
	failStandbyWithCleanup := func(err error) error {
		runCleanup()
		return failStandby(err)
	}

	tries := s.mgr.cfg.InitialProbeTries
	if tries < 1 {
		tries = 1
	}
	var lastErr error
	healthy := false
	for i := 0; i < tries; i++ {
		probeErr := prober.Check(ctx)
		if probeErr == nil {
			healthy = true
			break
		}
		lastErr = probeErr
		logx.Warn("standby probe failed", "group", s.id, "host", n.HostName, "try", i+1, "err", probeErr)
		if i+1 < tries && !sleepCtx(ctx, s.mgr.cfg.ProbeInterval) {
			return failStandbyWithCleanup(ctx.Err())
		}
	}
	if !healthy {
		return failStandbyWithCleanup(fmt.Errorf("initial probe degraded: %v", lastErr))
	}
	logx.Info("standby probe ok", "group", s.id, "host", n.HostName)

	logx.Info("cutting over", "group", s.id, "from", from, "to", n.HostName, "device", device)
	if err := s.cutOver(next); err != nil {
		return failStandbyWithCleanup(fmt.Errorf("%w: %v", errLocalFailure, err))
	}
	s.adoptTunnel(next, n)
	s.mgr.markNodeAlive(n)
	s.setState(StateConnected, n.HostName)
	logx.Info("handoff complete", "group", s.id, "host", n.HostName, "remote", n.RemoteAddr())
	return nil
}

func (s *tunnelSlot) cutOver(next *tunnel.Tunnel) error {
	device := next.Device()
	if device == "" {
		return errors.New("OpenVPN did not report a tunnel device")
	}
	if s.egress.Isolated() {
		return s.egress.Switch(device)
	}
	return nil
}

func (s *tunnelSlot) adoptTunnel(next *tunnel.Tunnel, n *node.Node) {
	old := s.tun
	s.tun = next
	s.mu.Lock()
	s.current = cloneNode(n)
	s.target = nil
	s.mu.Unlock()
	if old != nil {
		_ = old.Stop()
	}
}

// Thin default-group wrappers preserved for existing unit tests.
func (m *Manager) currentNode() *node.Node      { return m.defaultSlot.currentNode() }
func (m *Manager) setCurrent(n *node.Node)      { m.defaultSlot.setCurrent(n) }
func (m *Manager) setTarget(n *node.Node)       { m.defaultSlot.setTarget(n) }
func (m *Manager) adoptTunnel(t *tunnel.Tunnel, n *node.Node) {
	m.defaultSlot.adoptTunnel(t, n)
}
func (m *Manager) measureLiveLatency(ctx context.Context, n *node.Node) {
	m.defaultSlot.measureLiveLatency(ctx, n)
}
func (m *Manager) prepareFiles(n *node.Node) (string, string, error) {
	return m.defaultSlot.prepareFiles(n)
}
