package manager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"conduitvpn/internal/node"
	"conduitvpn/internal/purity"
	"conduitvpn/internal/state"
)

func TestSoftFailureCooldownAndEscalation(t *testing.T) {
	mgr := testManager(t, "country", "US", "")
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mgr.nowFunc = func() time.Time { return now }
	mgr.softFailureCooldown = 10 * time.Minute
	mgr.softFailureThreshold = 2

	softNode := &node.Node{HostName: "vpn-us-soft", IP: "50.53.114.137", CountryShort: "US"}
	hardNode := &node.Node{HostName: "vpn-us-hard", IP: "69.9.132.207", CountryShort: "US"}

	mgr.markBlacklisted(softNode, `initial probe degraded: Get "https://8.8.8.8:443/generate_204": context deadline exceeded`)
	if mgr.isBlacklisted(softNode) {
		t.Fatal("first soft probe failure should enter cooldown rather than permanent blacklist")
	}
	if !mgr.isCoolingDown(softNode) {
		t.Fatal("first soft probe failure must place node in cooldown")
	}
	if mgr.defaultSlot.hasEligibleCandidate([]*node.Node{softNode}) {
		t.Fatal("cooling-down node must not be eligible in country mode")
	}
	if rem := mgr.earliestCooldownRemaining([]*node.Node{softNode}); rem != 10*time.Minute {
		t.Fatalf("earliestCooldownRemaining = %v, want 10m", rem)
	}

	if err := mgr.SetRouteConfig("fixed", "", softNode.HostName); err != nil {
		t.Fatal(err)
	}
	if !mgr.defaultSlot.hasEligibleCandidate([]*node.Node{softNode}) {
		t.Fatal("fixed mode must bypass soft cooldown")
	}
	if err := mgr.SetRouteConfig("country", "US", ""); err != nil {
		t.Fatal(err)
	}

	now = now.Add(11 * time.Minute)
	if mgr.isCoolingDown(softNode) {
		t.Fatal("cooldown should expire after duration elapses")
	}
	if !mgr.defaultSlot.hasEligibleCandidate([]*node.Node{softNode}) {
		t.Fatal("node should become eligible again once cooldown expires")
	}

	mgr.markBlacklisted(softNode, "initial probe degraded: context deadline exceeded")
	if !mgr.isBlacklisted(softNode) {
		t.Fatal("second consecutive soft failure must escalate to auto blacklist")
	}
	if mgr.isCoolingDown(softNode) {
		t.Fatal("escalated node should be removed from soft cooldown map")
	}

	mgr.markBlacklisted(hardNode, "authentication failed: AUTH_FAILED")
	if !mgr.isBlacklisted(hardNode) {
		t.Fatal("hard failure must blacklist immediately")
	}
}

func TestVerifiedSuccessAutoUnblacklistsOnlyAutoEntries(t *testing.T) {
	mgr := testManager(t, "fixed", "", "vpn-auto-bl")
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mgr.nowFunc = func() time.Time { return now }

	autoNode := &node.Node{HostName: "vpn-auto-bl", IP: "50.53.114.137", CountryShort: "US"}
	manualNode := &node.Node{HostName: "vpn-manual-bl", IP: "47.141.29.68", CountryShort: "US"}
	softNode := &node.Node{HostName: "vpn-soft-reset", IP: "103.215.74.106", CountryShort: "US"}

	mgr.markBlacklisted(autoNode, "handshake timeout after 40s")
	if _, err := mgr.BlacklistHost(manualNode.HostName, "captcha"); err != nil {
		t.Fatal(err)
	}
	mgr.markBlacklisted(softNode, "initial probe degraded: timeout")

	mgr.markNodeAlive(autoNode)
	if mgr.isBlacklisted(autoNode) {
		t.Fatal("verified connection must auto-remove auto-blacklisted node")
	}
	persisted, err := mgr.store.LoadBlacklist()
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := persisted[autoNode.HostName]; exists {
		t.Fatal("auto-recovered node must be removed from persisted blacklist")
	}

	mgr.markNodeAlive(manualNode)
	if !mgr.isBlacklisted(manualNode) {
		t.Fatal("manually blacklisted node must NOT be auto-removed on verified success")
	}

	mgr.markNodeAlive(softNode)
	if mgr.isCoolingDown(softNode) {
		t.Fatal("verified connection must clear soft cooldown")
	}
	mgr.markBlacklisted(softNode, "initial probe degraded: timeout")
	if mgr.isBlacklisted(softNode) {
		t.Fatal("soft failure counter should have been reset after verified success")
	}
}

func TestSelectCandidatesMatchesEffectivePurityCountry(t *testing.T) {
	mgr := testManager(t, "country", "US", "")
	if err := mgr.store.SavePurity(map[string]purity.Record{
		"103.215.74.106": {Source: "isp", Country: "US", City: "Dallas"},
		"203.0.113.20":   {Source: "isp", Country: "JP", City: "Tokyo"},
		"203.0.113.30":   {Error: "lookup failed", Country: "GB"},
	}); err != nil {
		t.Fatal(err)
	}

	pool := []*node.Node{
		{HostName: "vpn-purity-us", IP: "103.215.74.106", CountryShort: "JP", Score: 100},
		{HostName: "vpn-purity-jp", IP: "203.0.113.20", CountryShort: "US", Score: 200},
		{HostName: "vpn-fallback-us", IP: "203.0.113.30", CountryShort: "US", Score: 150},
		{HostName: "vpn-raw-us", IP: "50.53.114.137", CountryShort: "US", Score: 120},
	}

	selected := mgr.selectCandidates(pool)
	got := make(map[string]bool, len(selected))
	for _, n := range selected {
		got[n.HostName] = true
	}
	if !got["vpn-purity-us"] || !got["vpn-fallback-us"] || !got["vpn-raw-us"] || got["vpn-purity-jp"] {
		t.Fatalf("unexpected US candidates: %+v", got)
	}
}

func TestTryRecoverBlacklistedCandidates(t *testing.T) {
	mgr := testManager(t, "country", "US", "")
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mgr.nowFunc = func() time.Time { return now }
	mgr.autoRecoveryInterval = 2 * time.Minute

	recNode := &node.Node{HostName: "vpn-us-ok", IP: "50.53.114.137", CountryShort: "US"}
	deadNode := &node.Node{HostName: "vpn-us-dead", IP: "69.9.132.207", CountryShort: "US"}
	manualNode := &node.Node{HostName: "vpn-us-manual", IP: "47.141.29.68", CountryShort: "US"}

	mgr.markBlacklisted(recNode, "handshake timeout after 40s")
	mgr.markBlacklisted(deadNode, "handshake timeout after 40s")
	if _, err := mgr.BlacklistHost(manualNode.HostName, "manual"); err != nil {
		t.Fatal(err)
	}

	probed := map[string]int{}
	mgr.blacklistVerifier = func(_ context.Context, n *node.Node) error {
		probed[n.HostName]++
		if n.HostName == recNode.HostName {
			return nil
		}
		return errors.New("still unreachable")
	}

	candidates := []*node.Node{recNode, deadNode, manualNode}
	recovered := mgr.tryRecoverBlacklistedCandidates(context.Background(), "rg-us", candidates)
	if recovered != 1 {
		t.Fatalf("recovered = %d, want 1", recovered)
	}
	if mgr.isBlacklisted(recNode) {
		t.Fatal("recNode should be restored after passing auto-recovery")
	}
	if !mgr.isBlacklisted(deadNode) {
		t.Fatal("deadNode should remain blacklisted")
	}
	if !mgr.isBlacklisted(manualNode) || probed[manualNode.HostName] != 0 {
		t.Fatalf("manualNode must never be auto-recovered; probed=%d", probed[manualNode.HostName])
	}

	if again := mgr.tryRecoverBlacklistedCandidates(context.Background(), "rg-us", candidates); again != 0 {
		t.Fatalf("rate-limited repeat recovery = %d, want 0", again)
	}
	if probed[deadNode.HostName] != 1 {
		t.Fatalf("deadNode probed %d times during cooldown, want 1", probed[deadNode.HostName])
	}

	now = now.Add(3 * time.Minute)
	_ = mgr.tryRecoverBlacklistedCandidates(context.Background(), "rg-us", candidates)
	if probed[deadNode.HostName] != 2 {
		t.Fatalf("deadNode should be re-probed after recovery interval, got %d", probed[deadNode.HostName])
	}
}

func TestStartBlacklistTestWithOptionsScoped(t *testing.T) {
	mgr := testManager(t, "auto", "", "")
	nodes := []*node.Node{
		{HostName: "vpn-us-raw", IP: "50.53.114.137", CountryShort: "US"},
		{HostName: "vpn-us-purity", IP: "103.215.74.106", CountryShort: "JP"},
		{HostName: "vpn-jp", IP: "219.100.37.28", CountryShort: "JP"},
	}
	if err := mgr.store.SaveNodes(nodes); err != nil {
		t.Fatal(err)
	}
	if err := mgr.store.SavePurity(map[string]purity.Record{
		"103.215.74.106": {Source: "isp", Country: "US"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.store.SaveBlacklist(map[string]state.BlacklistEntry{
		"vpn-us-raw":    {Reason: "timeout", MarkedAt: "2026-12-23T00:00:00Z", Source: state.BlacklistSourceAuto},
		"vpn-us-purity": {Reason: "timeout", MarkedAt: "2026-12-23T00:00:00Z", Source: state.BlacklistSourceAuto},
		"vpn-jp":        {Reason: "timeout", MarkedAt: "2026-12-23T00:00:00Z", Source: state.BlacklistSourceAuto},
		"vpn-offline":   {Reason: "timeout", MarkedAt: "2026-12-23T00:00:00Z", Source: state.BlacklistSourceAuto},
	}); err != nil {
		t.Fatal(err)
	}
	mgr.loadBlacklist()
	mgr.blacklistVerifier = func(_ context.Context, _ *node.Node) error { return nil }

	if err := mgr.StartBlacklistTestWithOptions(BlacklistTestOptions{Country: "US", InPoolOnly: true}); err != nil {
		t.Fatal(err)
	}
	status := waitBlacklistTestDone(t, mgr)
	if status.Total != 2 || len(status.Results) != 2 {
		t.Fatalf("scoped country test results = %+v, want 2 US hosts", status)
	}
	tested := map[string]bool{}
	for _, res := range status.Results {
		tested[res.Host] = true
	}
	if !tested["vpn-us-raw"] || !tested["vpn-us-purity"] {
		t.Fatalf("expected both raw and purity US hosts tested, got %+v", tested)
	}

	if err := mgr.StartBlacklistTestWithOptions(BlacklistTestOptions{Hosts: []string{"vpn-jp"}}); err != nil {
		t.Fatal(err)
	}
	status2 := waitBlacklistTestDone(t, mgr)
	if status2.Total != 1 || len(status2.Results) != 1 || status2.Results[0].Host != "vpn-jp" {
		t.Fatalf("scoped host test results = %+v, want only vpn-jp", status2)
	}

	restored, err := mgr.RestoreAvailableBlacklist()
	if err != nil || restored != 1 {
		t.Fatalf("RestoreAvailableBlacklist() = (%d, %v), want (1, nil)", restored, err)
	}
	if mgr.isBlacklisted(&node.Node{HostName: "vpn-jp"}) {
		t.Fatal("vpn-jp should have been restored")
	}
}

func TestTryRecoverBlacklistedCandidatesRotatesPastPersistentFailures(t *testing.T) {
	mgr := testManager(t, "country", "US", "")
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mgr.nowFunc = func() time.Time { return now }
	mgr.autoRecoveryInterval = time.Minute

	candidates := make([]*node.Node, 0, 6)
	for i := 1; i <= 6; i++ {
		n := &node.Node{
			HostName: fmt.Sprintf("vpn-us-%d", i),
			IP:       fmt.Sprintf("50.53.114.%d", i),
			CountryShort: "US",
		}
		candidates = append(candidates, n)
		mgr.markBlacklisted(n, "handshake timeout after 40s")
		now = now.Add(time.Second)
	}

	var probedOrder []string
	mgr.blacklistVerifier = func(_ context.Context, n *node.Node) error {
		probedOrder = append(probedOrder, n.HostName)
		if n.HostName == "vpn-us-5" {
			return nil
		}
		return errors.New("still dead")
	}

	// Batch 1 probes the first 4 oldest nodes (vpn-us-1..4), all fail.
	if got := mgr.tryRecoverBlacklistedCandidates(context.Background(), "rg-us", candidates); got != 0 {
		t.Fatalf("batch 1 recovered = %d, want 0", got)
	}
	if len(probedOrder) != 4 {
		t.Fatalf("batch 1 probed = %v, want 4 hosts", probedOrder)
	}

	// Batch 2 after interval must rotate to unattempted nodes (vpn-us-5, vpn-us-6) and recover vpn-us-5.
	now = now.Add(2 * time.Minute)
	if got := mgr.tryRecoverBlacklistedCandidates(context.Background(), "rg-us", candidates); got != 1 {
		t.Fatalf("batch 2 recovered = %d, want 1", got)
	}
	if mgr.isBlacklisted(candidates[4]) {
		t.Fatal("vpn-us-5 should have been recovered on second batch")
	}
}

func TestRestoreAvailableBlacklistSkipsReblacklistedEntries(t *testing.T) {
	mgr := testManager(t, "auto", "", "")
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mgr.nowFunc = func() time.Time { return now }

	nodes := []*node.Node{
		{HostName: "vpn-a", IP: "50.53.114.10", CountryShort: "US"},
		{HostName: "vpn-b", IP: "50.53.114.11", CountryShort: "US"},
	}
	if err := mgr.store.SaveNodes(nodes); err != nil {
		t.Fatal(err)
	}
	mgr.markBlacklisted(nodes[0], "handshake timeout after 40s")
	mgr.markBlacklisted(nodes[1], "handshake timeout after 40s")
	mgr.blacklistVerifier = func(_ context.Context, _ *node.Node) error { return nil }

	if err := mgr.StartBlacklistTest(); err != nil {
		t.Fatal(err)
	}
	_ = waitBlacklistTestDone(t, mgr)

	// Re-blacklist vpn-a manually after the test snapshot was captured.
	now = now.Add(time.Minute)
	if _, err := mgr.BlacklistHost("vpn-a", "manual-ban"); err != nil {
		t.Fatal(err)
	}

	restored, err := mgr.RestoreAvailableBlacklist()
	if err != nil {
		t.Fatal(err)
	}
	if restored != 1 {
		t.Fatalf("restored = %d, want 1 (only vpn-b)", restored)
	}
	if !mgr.isBlacklisted(nodes[0]) {
		t.Fatal("re-blacklisted vpn-a must NOT be removed by stale verification result")
	}
	if mgr.isBlacklisted(nodes[1]) {
		t.Fatal("unchanged vpn-b should have been restored")
	}
}

func TestWakeSlotsAfterBlacklistRestoreUnblocksWaitBackoff(t *testing.T) {
	mgr := testManager(t, "country", "US", "")
	slot := mgr.defaultSlot
	slot.drainRecoverySignals()

	n := &node.Node{HostName: "vpn-us-wake", IP: "50.53.114.99", CountryShort: "US"}
	mgr.markBlacklisted(n, "handshake timeout after 40s")

	done := make(chan bool, 1)
	go func() {
		done <- slot.waitBackoff(context.Background(), 5*time.Minute)
	}()
	time.Sleep(15 * time.Millisecond)

	start := time.Now()
	if _, _, err := mgr.RestoreBlacklistHost(n.HostName); err != nil {
		t.Fatal(err)
	}

	select {
	case timedOut := <-done:
		if timedOut {
			t.Fatal("waitBackoff reported timeout instead of recovery wake")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("waitBackoff wake took %v, want immediate", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitBackoff remained blocked after RestoreBlacklistHost")
	}
}

func waitBlacklistTestDone(t *testing.T, mgr *Manager) BlacklistTestStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status := mgr.BlacklistTestStatus()
		if !status.Running {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("blacklist test did not finish in time: %+v", mgr.BlacklistTestStatus())
	return BlacklistTestStatus{}
}
