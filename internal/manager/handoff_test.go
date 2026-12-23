package manager

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"conduitvpn/internal/node"
)

func TestConnectPlan(t *testing.T) {
	cases := []struct {
		live          bool
		current, next string
		want          string
	}{
		{true, "vpn-a", "vpn-a", "reuse"},
		{true, "vpn-a", "vpn-b", "handoff"},
		{false, "vpn-a", "vpn-b", "cold"},
		{false, "", "vpn-b", "cold"},
		{true, "", "vpn-b", "handoff"},
	}
	for _, tc := range cases {
		if got := connectPlan(tc.live, tc.current, tc.next); got != tc.want {
			t.Fatalf("connectPlan(%v, %q, %q) = %q, want %q", tc.live, tc.current, tc.next, got, tc.want)
		}
	}
}

func TestSnapshotIncludesTargetNode(t *testing.T) {
	m := testManager(t, "auto", "", "")
	cur := &node.Node{HostName: "vpn-a", IP: "203.0.113.10", ConfigText: "SECRET-A"}
	tgt := &node.Node{HostName: "vpn-b", IP: "203.0.113.20", ConfigText: "SECRET-B"}
	m.defaultSlot.mu.Lock()
	m.defaultSlot.current = cur
	m.defaultSlot.target = tgt
	m.defaultSlot.state = StateConnecting
	m.defaultSlot.stateDetail = tgt.HostName
	m.defaultSlot.mu.Unlock()

	snap := m.Snapshot()
	if snap.State != string(StateConnecting) {
		t.Fatalf("state = %s", snap.State)
	}
	if snap.CurrentNode == nil || snap.CurrentNode.HostName != "vpn-a" {
		t.Fatalf("current = %+v", snap.CurrentNode)
	}
	if snap.TargetNode == nil || snap.TargetNode.HostName != "vpn-b" {
		t.Fatalf("target = %+v", snap.TargetNode)
	}
}

func TestCurrentNodeMutationsDoNotRaceWithCandidateReaders(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	tcpAddr := ln.Addr().(*net.TCPAddr)

	m := testManager(t, "auto", "", "")
	initial := []*node.Node{
		{
			HostName:    "vpn-a",
			IP:          "1.1.1.1",
			Score:       9000,
			ConfigText:  "client\ndev tun\nremote 1.1.1.1 443 tcp\n",
			RemoteHost:  "127.0.0.1",
			RemotePort:  tcpAddr.Port,
			RemoteProto: "tcp",
			Tested:      true,
			LatencyMS:   40,
			LastAliveAt: time.Now().UTC().Format(time.RFC3339),
		},
	}
	m.setCandidatePool(initial)

	snapNodes := m.candidateSnapshot()
	m.setCurrent(snapNodes[0])

	// Verify setCurrent isolates m.current from the candidate pool pointer.
	if m.currentNode() == snapNodes[0] {
		t.Fatal("m.current must not share a mutable *node.Node pointer with candidatePool")
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			m.markNodeAlive(snapNodes[0])
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.measureLiveLatency(ctx, snapNodes[0])
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			existing := m.existingNodesForMerge()
			_ = m.collectRetainedHistory(existing, map[string]struct{}{}, time.Now().UTC(), time.Hour)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			cur := m.currentNode()
			if cur != nil {
				_ = cur.LastAliveAt
				_ = cur.LatencyMS
			}
			_ = m.Snapshot()
		}
	}()
	wg.Wait()
}

func TestAdoptTunnelIsolatesCurrentNode(t *testing.T) {
	m := testManager(t, "auto", "", "")
	src := &node.Node{HostName: "vpn-next", IP: "1.1.1.1", LatencyMS: 35}
	m.setTarget(src)
	m.adoptTunnel(nil, src)

	src.LatencyMS = 999
	cur := m.currentNode()
	if cur == nil {
		t.Fatal("current node is nil after adoptTunnel")
	}
	if cur == src || cur.LatencyMS != 35 {
		t.Fatalf("adoptTunnel did not isolate current node: cur=%+v", cur)
	}
	if snap := m.Snapshot(); snap.TargetNode != nil {
		t.Fatalf("target node not cleared after adoptTunnel: %+v", snap.TargetNode)
	}
}

func TestRaceConnectPicksFastestWinnerWithoutBlacklistingCancelledNodes(t *testing.T) {
	m := testManager(t, "auto", "", "")
	slot := m.defaultSlot

	candidates := []*node.Node{
		{HostName: "vpn-hang-1", IP: "203.0.113.1"},
		{HostName: "vpn-auth-fail", IP: "203.0.113.2"},
		{HostName: "vpn-fast-ok", IP: "203.0.113.3"},
		{HostName: "vpn-hang-2", IP: "203.0.113.4"},
	}

	var probeCleaned atomic.Int32
	slot.testDialFn = func(ctx context.Context, n *node.Node) (*dialedCandidate, error) {
		switch n.HostName {
		case "vpn-auth-fail":
			return nil, errors.New("authentication failed: AUTH_FAILED")
		case "vpn-fast-ok":
			time.Sleep(20 * time.Millisecond)
			return &dialedCandidate{
				node:         n,
				device:       "tun9",
				cleanupProbe: func() { probeCleaned.Add(1) },
			}, nil
		default:
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}

	start := time.Now()
	winner, _, err := slot.raceConnect(context.Background(), candidates, 4)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("raceConnect failed: %v", err)
	}
	if winner == nil || winner.HostName != "vpn-fast-ok" {
		t.Fatalf("winner = %+v, want vpn-fast-ok", winner)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("raceConnect took %v, expected parallel fast win", elapsed)
	}
	slot.cleanup.Wait()
	if probeCleaned.Load() != 1 {
		t.Fatalf("winner cleanupProbe called %d times, want 1", probeCleaned.Load())
	}
	if !m.isBlacklisted(candidates[1]) {
		t.Fatal("genuinely failed vpn-auth-fail should be blacklisted")
	}
	if m.isBlacklisted(candidates[0]) || m.isBlacklisted(candidates[3]) {
		t.Fatal("cancelled losing racers must NOT be blacklisted")
	}
	if cur := slot.currentNode(); cur == nil || cur.HostName != "vpn-fast-ok" {
		t.Fatalf("slot current = %+v, want vpn-fast-ok", cur)
	}
}

func TestRaceConnectAbortsImmediatelyOnModeChange(t *testing.T) {
	m := testManager(t, "auto", "", "")
	slot := m.defaultSlot

	candidates := []*node.Node{
		{HostName: "vpn-slow-1", IP: "203.0.113.11"},
		{HostName: "vpn-slow-2", IP: "203.0.113.12"},
	}
	slot.testDialFn = func(ctx context.Context, _ *node.Node) (*dialedCandidate, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	go func() {
		time.Sleep(25 * time.Millisecond)
		slot.notifyModeChanged()
	}()

	start := time.Now()
	winner, _, err := slot.raceConnect(context.Background(), candidates, 2)
	elapsed := time.Since(start)
	if !errors.Is(err, errModeChanged) || winner != nil {
		t.Fatalf("raceConnect = (%v, %v), want (nil, errModeChanged)", winner, err)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("mode change abort took %v, expected immediate cancel", elapsed)
	}
	slot.cleanup.Wait()
	for _, c := range candidates {
		if m.isBlacklisted(c) {
			t.Fatalf("mode-aborted node %s must NOT be blacklisted", c.HostName)
		}
	}
}

func TestWarmStandbyInstantPromotionAndInvalidation(t *testing.T) {
	m := testManager(t, "country", "US", "")
	slot := m.defaultSlot

	standbyNode := &node.Node{HostName: "vpn-us-standby", IP: "203.0.113.44", CountryShort: "US"}
	var promotedDevice string
	slot.testPromoteFn = func(sb *warmStandby) error {
		promotedDevice = sb.device
		return nil
	}
	slot.setWarmStandby(&warmStandby{
		node:       standbyNode,
		device:     "tun7",
		routeKey:   slot.routeKey(),
		verifiedAt: m.now(),
	})

	// Excluded host must not be promoted.
	if got, ok, err := slot.tryPromoteStandby(context.Background(), map[string]bool{"vpn-us-standby": true}); ok || err != nil || got != nil {
		t.Fatalf("excluded standby should not promote: got=%v ok=%v err=%v", got, ok, err)
	}

	// Re-arm standby and promote instantly.
	slot.setWarmStandby(&warmStandby{
		node:       standbyNode,
		device:     "tun7",
		routeKey:   slot.routeKey(),
		verifiedAt: m.now(),
	})
	start := time.Now()
	got, ok, err := slot.tryPromoteStandby(context.Background(), map[string]bool{"vpn-us-old": true})
	if err != nil || !ok || got == nil || got.HostName != "vpn-us-standby" {
		t.Fatalf("tryPromoteStandby = (%+v, %v, %v), want vpn-us-standby", got, ok, err)
	}
	if promotedDevice != "tun7" {
		t.Fatalf("promotedDevice = %q, want tun7", promotedDevice)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("standby promotion was unexpectedly slow: %v", time.Since(start))
	}
	if cur := slot.currentNode(); cur == nil || cur.HostName != "vpn-us-standby" {
		t.Fatalf("current node = %+v, want vpn-us-standby", cur)
	}

	// Blacklisting invalidates a matching warm standby.
	slot.setWarmStandby(&warmStandby{
		node:       standbyNode,
		device:     "tun8",
		routeKey:   slot.routeKey(),
		verifiedAt: m.now(),
	})
	slot.invalidateStandbyIfHost("vpn-us-standby")
	if slot.hasReadyStandbyExcluding("") {
		t.Fatal("blacklisted standby should be invalidated")
	}
}

func TestSelectCandidatesDemotesKnownDeadTCPNodes(t *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	m := testManager(t, "auto", "", "")
	m.nowFunc = func() time.Time { return now }

	nodes := []*node.Node{
		{HostName: "dead-tcp", IP: "1.1.1.1", Score: 99999, RemoteProto: "tcp", Tested: true, LatencyMS: 0},
		{HostName: "udp-unmeasured", IP: "1.1.1.2", Score: 5000, RemoteProto: "udp", Tested: true, LatencyMS: 0},
		{HostName: "live-tcp", IP: "1.1.1.3", Score: 4000, RemoteProto: "tcp", Tested: true, LatencyMS: 45},
		{HostName: "verified-node", IP: "1.1.1.4", Score: 100, RemoteProto: "tcp", Tested: true, LatencyMS: 0, LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339)},
	}
	got := m.selectCandidates(nodes)
	want := []string{"verified-node", "udp-unmeasured", "live-tcp", "dead-tcp"}
	for i, host := range want {
		if got[i].HostName != host {
			t.Fatalf("order[%d] = %s, want %v (full: %s,%s,%s,%s)", i, got[i].HostName, want, got[0].HostName, got[1].HostName, got[2].HostName, got[3].HostName)
		}
	}
}

func TestTCPPreflightRejectsRefusedPortFast(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	tcpNode := &node.Node{HostName: "closed-tcp", RemoteHost: "127.0.0.1", RemotePort: port, RemoteProto: "tcp"}
	start := time.Now()
	if err := tcpPreflight(context.Background(), tcpNode, 5*time.Second); err == nil {
		t.Fatal("expected tcpPreflight to fail on closed port")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("tcpPreflight took too long on refused port: %v", time.Since(start))
	}

	udpNode := &node.Node{HostName: "udp-node", RemoteHost: "127.0.0.1", RemotePort: port, RemoteProto: "udp"}
	if err := tcpPreflight(context.Background(), udpNode, 5*time.Second); err != nil {
		t.Fatalf("tcpPreflight should skip UDP nodes, got %v", err)
	}
}

func TestWaitForDeviceReadyTimeoutReturnsLocalFailure(t *testing.T) {
	orig := deviceReadyMaxWait
	deviceReadyMaxWait = 60 * time.Millisecond
	defer func() { deviceReadyMaxWait = orig }()

	err := waitForDeviceReady(context.Background(), "nonexistent-tun-999", 0)
	if err == nil {
		t.Fatal("waitForDeviceReady should fail on timeout instead of returning nil")
	}
	if !errors.Is(err, errLocalFailure) {
		t.Fatalf("waitForDeviceReady timeout err = %v, want errLocalFailure", err)
	}
}

func TestInvalidateStandbyTriggersImmediateRewarm(t *testing.T) {
	origDelay := standbyRewarmDelay
	standbyRewarmDelay = 10 * time.Millisecond
	defer func() { standbyRewarmDelay = origDelay }()

	m := testManager(t, "country", "US", "")
	slot := m.defaultSlot
	cur := &node.Node{HostName: "vpn-us-cur", IP: "203.0.113.10", CountryShort: "US"}
	sb1 := &node.Node{HostName: "vpn-us-sb1", IP: "203.0.113.11", CountryShort: "US"}
	sb2 := &node.Node{HostName: "vpn-us-sb2", IP: "203.0.113.12", CountryShort: "US"}
	m.setCandidatePool([]*node.Node{cur, sb1, sb2})
	slot.setCurrent(cur)

	slot.testDialFn = func(_ context.Context, n *node.Node) (*dialedCandidate, error) {
		return &dialedCandidate{
			node:   n,
			device: "tun-" + n.HostName,
		}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		slot.clearStandby(true)
		slot.cleanup.Wait()
	}()

	done := make(chan struct{})
	slot.standbyMu.Lock()
	slot.standbyCancel = cancel
	slot.standbyDone = done
	slot.standbyRouteKey = slot.routeKey()
	slot.standbyExclude = cur.HostName
	slot.standbyMu.Unlock()
	slot.cleanup.Go(func() {
		defer close(done)
		slot.runStandbyWarmer(ctx, slot.routeKey(), cur.HostName)
	})

	waitForStandby := func(pred func(string) bool, desc string) string {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			slot.standbyMu.Lock()
			got := ""
			if slot.standby != nil && slot.standby.node != nil {
				got = slot.standby.node.HostName
			}
			slot.standbyMu.Unlock()
			if got != "" && pred(got) {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for warm standby (%s)", desc)
		return ""
	}

	first := waitForStandby(func(h string) bool { return h == "vpn-us-sb1" || h == "vpn-us-sb2" }, "initial standby")
	wantSecond := "vpn-us-sb2"
	if first == "vpn-us-sb2" {
		wantSecond = "vpn-us-sb1"
	}

	// Blacklisting the active warm standby must invalidate it AND immediately rewarm the replacement.
	if _, err := m.BlacklistHost(first, "manual"); err != nil {
		t.Fatalf("BlacklistHost: %v", err)
	}
	waitForStandby(func(h string) bool { return h == wantSecond }, "replacement "+wantSecond)
}

func TestRaceDialCandidatesFailedKeysSnapshotNoRace(t *testing.T) {
	for round := 0; round < 25; round++ {
		m := testManager(t, "auto", "", "")
		slot := m.defaultSlot
		candidates := []*node.Node{
			{HostName: "vpn-fail-1", IP: "203.0.113.21"},
			{HostName: "vpn-fail-2", IP: "203.0.113.22"},
			{HostName: "vpn-fail-3", IP: "203.0.113.23"},
			{HostName: "vpn-win", IP: "203.0.113.24"},
		}
		slot.testDialFn = func(_ context.Context, n *node.Node) (*dialedCandidate, error) {
			if n.HostName == "vpn-win" {
				time.Sleep(2 * time.Millisecond)
				return &dialedCandidate{node: n, device: "tun0"}, nil
			}
			time.Sleep(2 * time.Millisecond)
			return nil, errors.New("authentication failed")
		}
		winner, failedKeys, err := slot.raceDialCandidates(context.Background(), candidates, 4, nil, "test")
		if err != nil || winner == nil || winner.node.HostName != "vpn-win" {
			t.Fatalf("round %d: winner=%v err=%v", round, winner, err)
		}
		// Read returned failedKeys immediately while losing workers may still be exiting.
		seen := make(map[string]bool, len(failedKeys))
		for _, k := range failedKeys {
			seen[k] = true
		}
		slot.cleanup.Wait()
	}
}

func TestAsyncTrackerConcurrentGoAndWaitNoRace(t *testing.T) {
	m := testManager(t, "auto", "", "")
	slot := m.defaultSlot

	var completed atomic.Int32
	var outer sync.WaitGroup
	for i := 0; i < 40; i++ {
		outer.Add(2)
		go func() {
			defer outer.Done()
			slot.cleanup.Go(func() {
				time.Sleep(time.Millisecond)
				completed.Add(1)
			})
		}()
		go func() {
			defer outer.Done()
			slot.cleanup.Wait()
		}()
	}
	outer.Wait()
	slot.cleanup.Wait()
	if completed.Load() != 40 {
		t.Fatalf("completed = %d, want 40", completed.Load())
	}
}
