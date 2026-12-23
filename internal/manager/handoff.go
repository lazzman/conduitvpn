package manager

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"conduitvpn/internal/health"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/node"
	"conduitvpn/internal/tunnel"
)

const (
	defaultConnectConcurrency   = 4
	maxConnectConcurrency       = 12
	maxGlobalDialConcurrency    = 24
	maxGlobalStandbyConcurrency = 4
	defaultConnectTimeout       = 15 * time.Second
	defaultProbeTimeout         = 4 * time.Second
	tcpPreflightTimeout         = 2500 * time.Millisecond
	deviceReadyPollInterval     = 25 * time.Millisecond
	initialProbeRetryDelay      = 250 * time.Millisecond
	standbyReverifyInterval     = 25 * time.Second
	standbyFreshnessLimit       = 35 * time.Second
)

var (
	deviceReadyMaxWait = 1500 * time.Millisecond
	standbyRewarmDelay = 2 * time.Second
)

// errLocalFailure marks local host/runtime failures (TUN unavailable, local
// config/process I/O, or kernel egress routing setup) so healthy remote nodes
// are never written into the shared persistent blacklist.
var errLocalFailure = errors.New("local runtime failure")

// asyncTracker tracks background goroutines without sync.WaitGroup's prohibition
// against concurrent Add(1) from zero while Wait() is active.
type asyncTracker struct {
	mu     sync.Mutex
	active int
	idleCh chan struct{}
}

func (a *asyncTracker) Go(fn func()) {
	a.mu.Lock()
	a.active++
	a.mu.Unlock()
	go func() {
		defer func() {
			a.mu.Lock()
			a.active--
			if a.active == 0 && a.idleCh != nil {
				close(a.idleCh)
				a.idleCh = nil
			}
			a.mu.Unlock()
		}()
		fn()
	}()
}

func (a *asyncTracker) Wait() {
	for {
		a.mu.Lock()
		if a.active == 0 {
			a.mu.Unlock()
			return
		}
		ch := a.idleCh
		if ch == nil {
			ch = make(chan struct{})
			a.idleCh = ch
		}
		a.mu.Unlock()
		<-ch
	}
}

type dialedCandidate struct {
	node         *node.Node
	tun          *tunnel.Tunnel
	device       string
	cleanupProbe func()
}

func (d *dialedCandidate) releaseProbe() {
	if d != nil && d.cleanupProbe != nil {
		fn := d.cleanupProbe
		d.cleanupProbe = nil
		fn()
	}
}

type warmStandby struct {
	node       *node.Node
	tun        *tunnel.Tunnel
	device     string
	routeKey   string
	verifiedAt time.Time
}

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

func isTCPProto(proto string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(proto)), "tcp")
}

func tcpPreflight(ctx context.Context, n *node.Node, connectTimeout time.Duration) error {
	if n == nil || !isTCPProto(n.RemoteProto) {
		return nil
	}
	addr := n.RemoteAddr()
	if strings.TrimSpace(addr) == "" {
		return nil
	}
	timeout := tcpPreflightTimeout
	if connectTimeout > 0 && connectTimeout < timeout {
		timeout = connectTimeout
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return fmt.Errorf("tcp preflight failed: %w", err)
	}
	_ = conn.Close()
	return nil
}

func interfaceHasIPv4(iface *net.Interface) bool {
	if iface == nil || (iface.Flags&net.FlagUp) == 0 {
		return false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip != nil && ip.To4() != nil {
			return true
		}
	}
	return false
}

// waitForDeviceReady replaces the legacy fixed settle sleep with active
// interface readiness polling once OpenVPN reports handshake completion.
// Returning an errLocalFailure on timeout prevents a half-initialized local
// interface from being misattributed as a remote node failure.
func waitForDeviceReady(ctx context.Context, device string, settle time.Duration) error {
	if settle > 0 {
		if !sleepCtx(ctx, settle) {
			return ctx.Err()
		}
	}
	if device == "" {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("%w: empty tunnel device", errLocalFailure)
	}
	if iface, err := net.InterfaceByName(device); err == nil && interfaceHasIPv4(iface) {
		return nil
	}
	maxWait := deviceReadyMaxWait
	deadline := time.Now().Add(maxWait)
	ticker := time.NewTicker(deviceReadyPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if iface, err := net.InterfaceByName(device); err == nil && interfaceHasIPv4(iface) {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%w: tunnel device %s not ready with IPv4 within %s", errLocalFailure, device, maxWait)
			}
		}
	}
}

func acquireSem(ctx context.Context, sem chan struct{}) bool {
	if sem == nil {
		return ctx.Err() == nil
	}
	select {
	case sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func releaseSem(sem chan struct{}) {
	if sem == nil {
		return
	}
	select {
	case <-sem:
	default:
	}
}

func (s *tunnelSlot) verifyDeviceFast(ctx context.Context, device, hostName, label string, timeout time.Duration, tries int) (func(), error) {
	if tries < 1 {
		tries = 1
	}
	prober, cleanupRoute, err := health.NewDeviceProber(s.mgr.cfg.HealthAddr, timeout, device)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errLocalFailure, err)
	}
	var cleanupOnce sync.Once
	runCleanup := func() { cleanupOnce.Do(cleanupRoute) }

	var lastErr error
	for i := 0; i < tries; i++ {
		probeErr := prober.Check(ctx)
		if probeErr == nil {
			return runCleanup, nil
		}
		lastErr = probeErr
		if ctx.Err() != nil {
			runCleanup()
			return nil, ctx.Err()
		}
		logx.Warn(label+" probe failed", "group", s.id, "host", hostName, "try", i+1, "err", probeErr)
		if i+1 < tries && !sleepCtx(ctx, initialProbeRetryDelay) {
			runCleanup()
			return nil, ctx.Err()
		}
	}
	runCleanup()
	return nil, fmt.Errorf("initial probe degraded: %v", lastErr)
}

func (s *tunnelSlot) verifyDeviceOnce(ctx context.Context, device string, timeout time.Duration) error {
	if s.testVerifyDevFn != nil {
		return s.testVerifyDevFn(ctx, device, timeout)
	}
	prober, cleanupRoute, err := health.NewDeviceProber(s.mgr.cfg.HealthAddr, timeout, device)
	if err != nil {
		return fmt.Errorf("%w: %v", errLocalFailure, err)
	}
	defer cleanupRoute()
	return prober.Check(ctx)
}

func (s *tunnelSlot) dialAndVerifyCandidate(ctx context.Context, n *node.Node, sem chan struct{}, label string) (*dialedCandidate, error) {
	if s.testDialFn != nil {
		return s.testDialFn(ctx, n)
	}
	if n == nil {
		return nil, errors.New("nil node")
	}
	if !acquireSem(ctx, sem) {
		return nil, ctx.Err()
	}
	defer releaseSem(sem)

	if err := tcpPreflight(ctx, n, s.mgr.connectTimeout()); err != nil {
		return nil, err
	}
	cfgPath, authPath, err := s.prepareFiles(n)
	if err != nil {
		return nil, fmt.Errorf("%w: prepare files: %v", errLocalFailure, err)
	}

	tun := tunnel.New()
	if err := tun.Start(tunnel.Options{
		ConfigFile:  cfgPath,
		AuthFile:    authPath,
		RouteNoPull: true,
	}); err != nil {
		return nil, fmt.Errorf("%w: spawn openvpn: %v", errLocalFailure, err)
	}

	failTun := func(err error) (*dialedCandidate, error) {
		s.stopTunnelAsync(tun)
		return nil, err
	}

	if err := tun.WaitHandshakeContext(ctx, s.mgr.connectTimeout()); err != nil {
		if errors.Is(err, tunnel.ErrTunUnavailable) {
			return failTun(fmt.Errorf("%w: %v", errLocalFailure, err))
		}
		return failTun(err)
	}

	device := tun.Device()
	if device == "" {
		return failTun(errors.New("OpenVPN did not report a tunnel device"))
	}
	if err := waitForDeviceReady(ctx, device, s.mgr.cfg.ProbeSettle); err != nil {
		return failTun(err)
	}

	cleanupRoute, err := s.verifyDeviceFast(ctx, device, n.HostName, label, s.mgr.probeTimeout(), s.mgr.cfg.InitialProbeTries)
	if err != nil {
		// Release any probe route BEFORE stopping OpenVPN (already done by
		// verifyDeviceFast on error) so another slot reusing utunN stays clean.
		return failTun(err)
	}

	return &dialedCandidate{
		node:         n,
		tun:          tun,
		device:       device,
		cleanupProbe: cleanupRoute,
	}, nil
}

// raceDialCandidates races up to concurrency candidates simultaneously using a
// sliding worker window. The first candidate to complete handshake + health
// probe wins immediately; all remaining workers are cancelled and cleaned up
// asynchronously without blacklisting cancelled nodes.
func (s *tunnelSlot) raceDialCandidates(ctx context.Context, candidates []*node.Node, concurrency int, sem chan struct{}, label string) (*dialedCandidate, []string, error) {
	if len(candidates) == 0 {
		return nil, nil, errors.New("no candidates")
	}
	workers := concurrency
	if workers < 1 {
		workers = 1
	}
	if workers > len(candidates) {
		workers = len(candidates)
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()
	var (
		queueMu    sync.Mutex
		nextIdx    int
		failedKeys []string
		localErr   error
		lastErr    error
		won        bool
	)
	winnerCh := make(chan *dialedCandidate, 1)
	allDone := make(chan struct{})

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		s.cleanup.Go(func() {
			defer wg.Done()
			for {
				if raceCtx.Err() != nil {
					return
				}
				queueMu.Lock()
				if won || nextIdx >= len(candidates) {
					queueMu.Unlock()
					return
				}
				cand := candidates[nextIdx]
				nextIdx++
				queueMu.Unlock()
				if cand == nil {
					continue
				}
				if s.isCandidateBlocked(cand) {
					continue
				}

				dialed, err := s.dialAndVerifyCandidate(raceCtx, cand, sem, label)
				if err != nil {
					// Never blacklist a node whose attempt was cancelled because
					// another racer won, mode changed, or the slot is stopping.
					if raceCtx.Err() != nil || errors.Is(err, context.Canceled) {
						return
					}
					if errors.Is(err, errLocalFailure) {
						queueMu.Lock()
						if localErr == nil {
							localErr = err
						}
						queueMu.Unlock()
						logx.Warn("local runtime/egress failure, preserving node reputation", "group", s.id, "host", cand.HostName, "err", err)
						continue
					}
					queueMu.Lock()
					failedKeys = append(failedKeys, candidateKey(cand))
					lastErr = err
					queueMu.Unlock()
					logx.Warn("node failed", "group", s.id, "host", cand.HostName, "err", err)
					s.mgr.markBlacklisted(cand, err.Error())
					continue
				}

				queueMu.Lock()
				if won {
					queueMu.Unlock()
					dialed.releaseProbe()
					s.stopTunnelAsync(dialed.tun)
					return
				}
				won = true
				queueMu.Unlock()
				cancelRace()
				winnerCh <- dialed
				return
			}
		})
	}

	go func() {
		wg.Wait()
		close(allDone)
	}()

	snapshotFailed := func() []string {
		queueMu.Lock()
		defer queueMu.Unlock()
		if len(failedKeys) == 0 {
			return nil
		}
		return append([]string(nil), failedKeys...)
	}

	select {
	case winner := <-winnerCh:
		// Return an isolated snapshot immediately; losing workers exit
		// asynchronously under s.cleanup without racing on failedKeys.
		return winner, snapshotFailed(), nil
	case <-allDone:
		failedSnapshot := snapshotFailed()
		queueMu.Lock()
		localFailure := localErr
		finalErr := lastErr
		queueMu.Unlock()
		select {
		case winner := <-winnerCh:
			return winner, failedSnapshot, nil
		default:
		}
		if ctx.Err() != nil {
			return nil, failedSnapshot, ctx.Err()
		}
		if localFailure != nil {
			return nil, failedSnapshot, localFailure
		}
		if finalErr != nil {
			return nil, failedSnapshot, finalErr
		}
		return nil, failedSnapshot, errors.New("all candidates failed")
	}
}

// raceConnect runs a mode-interruptible parallel race for the slot's active
// tunnel and cuts over (or configures cold egress) as soon as the first
// candidate passes verification.
func (s *tunnelSlot) raceConnect(ctx context.Context, candidates []*node.Node, concurrency int) (*node.Node, []string, error) {
	if len(candidates) == 0 {
		return nil, nil, errors.New("no candidates")
	}
	hadLive := s.liveTunnel()
	from := ""
	if cur := s.currentNode(); cur != nil {
		from = cur.HostName
	}
	s.setTarget(candidates[0])
	detail := candidates[0].HostName
	if concurrency > 1 && len(candidates) > 1 {
		n := concurrency
		if len(candidates) < n {
			n = len(candidates)
		}
		detail = fmt.Sprintf("%s (+%d)", candidates[0].HostName, n-1)
	}
	s.setState(StateConnecting, detail)
	if hadLive {
		logx.Info("preparing parallel tunnel handoff", "group", s.id, "from", from, "candidates", len(candidates), "concurrency", concurrency)
	} else {
		logx.Info("racing candidate tunnels", "group", s.id, "candidates", len(candidates), "concurrency", concurrency)
	}

	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	modeAbort := make(chan struct{})
	modeWatchDone := make(chan struct{})
	var modeTriggered bool
	var modeMu sync.Mutex
	go func() {
		defer close(modeWatchDone)
		select {
		case <-s.modeCh:
			modeMu.Lock()
			modeTriggered = true
			modeMu.Unlock()
			cancelAttempt()
		case <-attemptCtx.Done():
		case <-modeAbort:
		}
	}()

	label := "initial"
	if hadLive {
		label = "standby"
	}
	winner, failedKeys, err := s.raceDialCandidates(attemptCtx, candidates, concurrency, s.mgr.dialSem, label)
	close(modeAbort)
	cancelAttempt()
	<-modeWatchDone

	restoreOnFail := func(retErr error) (*node.Node, []string, error) {
		s.clearTarget()
		if cur := s.currentNode(); cur != nil && s.liveTunnel() {
			s.setState(StateConnected, cur.HostName)
		}
		return nil, failedKeys, retErr
	}

	modeMu.Lock()
	wasModeChange := modeTriggered
	modeMu.Unlock()
	if wasModeChange && winner == nil {
		return restoreOnFail(errModeChanged)
	}
	if err != nil {
		return restoreOnFail(err)
	}
	if wasModeChange {
		winner.releaseProbe()
		s.stopTunnelAsync(winner.tun)
		return restoreOnFail(errModeChanged)
	}

	if s.liveTunnel() {
		logx.Info("cutting over", "group", s.id, "from", from, "to", winner.node.HostName, "device", winner.device)
		if cerr := s.cutOverDevice(winner.device); cerr != nil {
			winner.releaseProbe()
			s.stopTunnelAsync(winner.tun)
			return restoreOnFail(fmt.Errorf("%w: %v", errLocalFailure, cerr))
		}
		s.adoptTunnel(winner.tun, winner.node)
		winner.releaseProbe()
		s.mgr.markNodeAlive(winner.node)
		s.setState(StateConnected, winner.node.HostName)
		logx.Info("handoff complete", "group", s.id, "host", winner.node.HostName, "remote", winner.node.RemoteAddr())
		return winner.node, failedKeys, nil
	}

	if s.egress.Isolated() {
		if cerr := s.egress.Configure(winner.device); cerr != nil {
			winner.releaseProbe()
			s.stopTunnelAsync(winner.tun)
			return restoreOnFail(fmt.Errorf("%w: configure tunnel egress: %v", errLocalFailure, cerr))
		}
	}
	s.adoptTunnel(winner.tun, winner.node)
	winner.releaseProbe()
	s.mgr.markNodeAlive(winner.node)
	s.setState(StateConnected, winner.node.HostName)
	logx.Info("tunnel healthy", "group", s.id, "host", winner.node.HostName, "remote", winner.node.RemoteAddr(), "device", winner.device)
	return winner.node, failedKeys, nil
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
	if err := tun.WaitHandshakeContext(ctx, s.mgr.connectTimeout()); err != nil {
		if errors.Is(err, tunnel.ErrTunUnavailable) {
			return fail(fmt.Errorf("%w: %v", errLocalFailure, err))
		}
		return fail(err)
	}

	device := tun.Device()
	if device == "" {
		return fail(errors.New("OpenVPN did not report a tunnel device"))
	}
	if err := waitForDeviceReady(ctx, device, s.mgr.cfg.ProbeSettle); err != nil {
		return fail(err)
	}

	// Verify connectivity via an isolated temporary device prober BEFORE
	// configuring the serving egress controller, so proxy sockets fail closed
	// until the tunnel is proven healthy.
	cleanupRoute, err := s.verifyDeviceFast(ctx, device, n.HostName, "initial", s.mgr.probeTimeout(), s.mgr.cfg.InitialProbeTries)
	if err != nil {
		return fail(err)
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

	if err := next.WaitHandshakeContext(ctx, s.mgr.connectTimeout()); err != nil {
		if errors.Is(err, tunnel.ErrTunUnavailable) {
			return failStandby(fmt.Errorf("%w: %v", errLocalFailure, err))
		}
		return failStandby(err)
	}
	logx.Info("standby handshake ok", "group", s.id, "host", n.HostName, "device", next.Device())

	device := next.Device()
	if device == "" {
		return failStandby(errors.New("OpenVPN did not report a tunnel device"))
	}
	if err := waitForDeviceReady(ctx, device, s.mgr.cfg.ProbeSettle); err != nil {
		return failStandby(err)
	}

	cleanupRoute, err := s.verifyDeviceFast(ctx, device, n.HostName, "standby", s.mgr.probeTimeout(), s.mgr.cfg.InitialProbeTries)
	if err != nil {
		return failStandby(err)
	}
	var cleanupOnce sync.Once
	runCleanup := func() { cleanupOnce.Do(cleanupRoute) }
	defer runCleanup()
	failStandbyWithCleanup := func(err error) error {
		runCleanup()
		return failStandby(err)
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
	return s.cutOverDevice(next.Device())
}

func (s *tunnelSlot) cutOverDevice(device string) error {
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
		s.stopTunnelAsync(old)
	}
}

// --- Warm Standby Tunnel Management ---

func (s *tunnelSlot) routeKey() string {
	mode, country, fixed := s.routeConfig()
	return mode + "|" + country + "|" + fixed
}

func (s *tunnelSlot) setWarmStandby(sb *warmStandby) {
	s.standbyMu.Lock()
	old := s.standby
	s.standby = sb
	s.standbyMu.Unlock()
	if old != nil && old.tun != nil && (sb == nil || old.tun != sb.tun) {
		s.stopTunnelAsync(old.tun)
	}
}

func (s *tunnelSlot) hasReadyStandbyExcluding(excludeHost string) bool {
	key := s.routeKey()
	s.standbyMu.Lock()
	sb := s.standby
	s.standbyMu.Unlock()
	if sb == nil || sb.node == nil || sb.routeKey != key {
		return false
	}
	if excludeHost != "" && sb.node.HostName == excludeHost {
		return false
	}
	if s.mgr.isBlacklisted(sb.node) || s.mgr.isCoolingDown(sb.node) {
		return false
	}
	if sb.tun != nil && !sb.tun.Running() {
		return false
	}
	return true
}

func (s *tunnelSlot) invalidateStandbyIfHost(host string) {
	if host == "" {
		return
	}
	s.standbyMu.Lock()
	sb := s.standby
	if sb != nil && sb.node != nil && sb.node.HostName == host {
		s.standby = nil
		// Register async stop while holding standbyMu so stopTunnel's
		// clearStandby + cleanup.Wait cannot miss this tunnel.
		if sb.tun != nil {
			s.stopTunnelAsync(sb.tun)
		}
		select {
		case s.standbyWakeCh <- struct{}{}:
		default:
		}
		s.standbyMu.Unlock()
		return
	}
	s.standbyMu.Unlock()
}

func (s *tunnelSlot) clearStandby(wait bool) {
	s.standbyMu.Lock()
	cancel := s.standbyCancel
	done := s.standbyDone
	sb := s.standby
	s.standbyCancel = nil
	s.standbyDone = nil
	s.standbyRouteKey = ""
	s.standbyExclude = ""
	s.standby = nil
	s.standbyMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if wait && done != nil {
		<-done
	}
	if sb != nil && sb.tun != nil {
		if wait {
			_ = sb.tun.Stop()
		} else {
			s.stopTunnelAsync(sb.tun)
		}
	}
}

func (s *tunnelSlot) ensureStandbyWarmer(ctx context.Context, excludeHost string) {
	if !s.mgr.warmStandbyEnabled() || !s.egress.Isolated() {
		return
	}
	if s.testConnectFn != nil || s.testMonitorFn != nil || s.testLiveFn != nil {
		return
	}
	mode, _, _ := s.routeConfig()
	if mode == "fixed" {
		s.clearStandby(false)
		return
	}
	routeKey := s.routeKey()

	s.standbyMu.Lock()
	if s.standbyCancel != nil {
		samePolicy := s.standbyRouteKey == routeKey && s.standbyExclude == excludeHost
		standbyValid := s.standby == nil || (s.standby.routeKey == routeKey && s.standby.node != nil && s.standby.node.HostName != excludeHost && !s.mgr.isBlacklisted(s.standby.node) && !s.mgr.isCoolingDown(s.standby.node))
		if samePolicy && standbyValid {
			s.standbyMu.Unlock()
			return
		}
		cancel := s.standbyCancel
		s.standbyCancel = nil
		s.standbyDone = nil
		s.standbyRouteKey = ""
		s.standbyExclude = ""
		old := s.standby
		s.standby = nil
		s.standbyMu.Unlock()
		cancel()
		if old != nil && old.tun != nil {
			s.stopTunnelAsync(old.tun)
		}
		s.standbyMu.Lock()
	}
	warmCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.standbyCancel = cancel
	s.standbyDone = done
	s.standbyRouteKey = routeKey
	s.standbyExclude = excludeHost
	s.standbyMu.Unlock()

	s.cleanup.Go(func() {
		defer func() {
			s.standbyMu.Lock()
			if s.standbyDone == done {
				s.standbyCancel = nil
				s.standbyDone = nil
				s.standbyRouteKey = ""
				s.standbyExclude = ""
			}
			s.standbyMu.Unlock()
			close(done)
		}()
		s.runStandbyWarmer(warmCtx, routeKey, excludeHost)
	})
}

func (s *tunnelSlot) runStandbyWarmer(ctx context.Context, routeKey, excludeHost string) {
	for {
		if ctx.Err() != nil || s.routeKey() != routeKey {
			return
		}
		nodes := s.mgr.candidateSnapshot()
		eligible := s.eligibleCandidates(nodes)
		filtered := make([]*node.Node, 0, len(eligible))
		cur := s.currentNode()
		for _, cand := range eligible {
			if cand == nil {
				continue
			}
			if excludeHost != "" && cand.HostName == excludeHost {
				continue
			}
			if cur != nil && cand.HostName == cur.HostName {
				continue
			}
			filtered = append(filtered, cand)
		}
		if len(filtered) == 0 {
			return
		}

		conc := s.mgr.connectConcurrency()
		if conc > 2 {
			conc = 2
		}
		winner, _, err := s.raceDialCandidates(ctx, filtered, conc, s.mgr.standbySem, "warm-standby")
		if err != nil || winner == nil {
			if ctx.Err() != nil {
				return
			}
			if !sleepCtx(ctx, standbyRewarmDelay*5) {
				return
			}
			continue
		}
		// Release the temporary probe route immediately so an idle warm standby
		// consumes zero probeAllocator slots.
		winner.releaseProbe()

		if ctx.Err() != nil || s.routeKey() != routeKey {
			s.stopTunnelAsync(winner.tun)
			return
		}
		if s.mgr.isBlacklisted(winner.node) || s.mgr.isCoolingDown(winner.node) {
			s.stopTunnelAsync(winner.tun)
			continue
		}

		sb := &warmStandby{
			node:       cloneNode(winner.node),
			tun:        winner.tun,
			device:     winner.device,
			routeKey:   routeKey,
			verifiedAt: s.mgr.now(),
		}
		s.setWarmStandby(sb)
		logx.Info("warm standby ready", "group", s.id, "host", sb.node.HostName, "device", sb.device)

		if !s.watchWarmStandby(ctx, sb) {
			return
		}
		if !sleepCtx(ctx, standbyRewarmDelay) {
			return
		}
	}
}

// watchWarmStandby monitors an idle warm standby until it is promoted, the
// context is cancelled, or it dies/degrades (returning true to trigger rewarm).
func (s *tunnelSlot) watchWarmStandby(ctx context.Context, sb *warmStandby) bool {
	var tunEvents <-chan tunnel.Event
	if sb.tun != nil {
		tunEvents = sb.tun.Events()
	}
	ticker := time.NewTicker(standbyReverifyInterval)
	defer ticker.Stop()

	isStillOwner := func() bool {
		s.standbyMu.Lock()
		defer s.standbyMu.Unlock()
		return s.standby == sb
	}
	detachAndStop := func() {
		s.standbyMu.Lock()
		if s.standby == sb {
			s.standby = nil
		}
		s.standbyMu.Unlock()
		if sb.tun != nil {
			s.stopTunnelAsync(sb.tun)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return false
		case <-s.standbyWakeCh:
			if ctx.Err() != nil || s.routeKey() != sb.routeKey {
				return false
			}
			if !isStillOwner() {
				return true
			}
		case ev, ok := <-tunEvents:
			if !isStillOwner() {
				return ctx.Err() == nil && s.routeKey() == sb.routeKey
			}
			if !ok || ev.Type == tunnel.EventExit {
				logx.Debug("warm standby exited; rewarming", "group", s.id, "host", sb.node.HostName)
				detachAndStop()
				return true
			}
		case <-ticker.C:
			if !isStillOwner() {
				return ctx.Err() == nil && s.routeKey() == sb.routeKey
			}
			if s.routeKey() != sb.routeKey {
				detachAndStop()
				return false
			}
			if s.mgr.isBlacklisted(sb.node) {
				detachAndStop()
				return true
			}
			if sb.tun != nil && !sb.tun.Running() {
				detachAndStop()
				return true
			}
			checkTimeout := s.mgr.probeTimeout()
			if checkTimeout > 3*time.Second {
				checkTimeout = 3 * time.Second
			}
			if err := s.verifyDeviceOnce(ctx, sb.device, checkTimeout); err != nil {
				if ctx.Err() != nil || !isStillOwner() {
					return false
				}
				if !errors.Is(err, errLocalFailure) {
					logx.Warn("warm standby probe failed; replacing", "group", s.id, "host", sb.node.HostName, "err", err)
					s.mgr.markBlacklisted(sb.node, "standby health degraded: "+err.Error())
				}
				detachAndStop()
				return true
			}
			s.standbyMu.Lock()
			if s.standby == sb {
				sb.verifiedAt = s.mgr.now()
			}
			s.standbyMu.Unlock()
		}
	}
}

// tryPromoteStandby attempts an instant cutover to an already-verified warm
// standby tunnel matching the current route configuration.
func (s *tunnelSlot) tryPromoteStandby(ctx context.Context, excludeHosts map[string]bool) (*node.Node, bool, error) {
	s.standbyMu.Lock()
	sb := s.standby
	cancel := s.standbyCancel
	s.standby = nil
	s.standbyCancel = nil
	s.standbyDone = nil
	s.standbyRouteKey = ""
	s.standbyExclude = ""
	s.standbyMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sb == nil || sb.node == nil {
		return nil, false, nil
	}

	discard := func() {
		if sb.tun != nil {
			s.stopTunnelAsync(sb.tun)
		}
	}

	if sb.routeKey != s.routeKey() || excludeHosts[sb.node.HostName] || s.mgr.isBlacklisted(sb.node) || s.mgr.isCoolingDown(sb.node) {
		discard()
		return nil, false, nil
	}
	if sb.tun != nil && !sb.tun.Running() {
		discard()
		return nil, false, nil
	}

	if s.mgr.now().Sub(sb.verifiedAt) > standbyFreshnessLimit {
		checkTimeout := s.mgr.probeTimeout()
		if checkTimeout > 2*time.Second {
			checkTimeout = 2 * time.Second
		}
		if err := s.verifyDeviceOnce(ctx, sb.device, checkTimeout); err != nil {
			discard()
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			if errors.Is(err, errLocalFailure) {
				return nil, false, err
			}
			s.mgr.markBlacklisted(sb.node, "standby stale probe failed: "+err.Error())
			return nil, false, nil
		}
	}

	if s.testPromoteFn != nil {
		if err := s.testPromoteFn(sb); err != nil {
			discard()
			return nil, false, err
		}
	} else if s.liveTunnel() {
		if err := s.cutOverDevice(sb.device); err != nil {
			discard()
			return nil, false, fmt.Errorf("%w: %v", errLocalFailure, err)
		}
	} else if s.egress.Isolated() {
		if err := s.egress.Configure(sb.device); err != nil {
			discard()
			return nil, false, fmt.Errorf("%w: configure standby egress: %v", errLocalFailure, err)
		}
	}

	s.adoptTunnel(sb.tun, sb.node)
	s.mgr.markNodeAlive(sb.node)
	s.setState(StateConnected, sb.node.HostName)
	logx.Info("warm standby promoted", "group", s.id, "host", sb.node.HostName, "remote", sb.node.RemoteAddr(), "device", sb.device)
	return sb.node, true, nil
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
