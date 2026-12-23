package manager

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"conduitvpn/internal/node"
	"conduitvpn/internal/state"
)

func TestRecentTunnelVerifiedAtRequiresIndependentEvidence(test *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	ttl := time.Hour
	cases := []struct {
		name string
		node *node.Node
		ttl  time.Duration
		want bool
	}{
		{name: "nil", ttl: ttl},
		{name: "missing", node: &node.Node{}, ttl: ttl},
		{name: "legacy TCP", node: &node.Node{RemoteProto: "tcp", Tested: true, LatencyMS: 5, LastAliveAt: now.Add(-time.Minute).Format(time.RFC3339)}, ttl: ttl},
		{name: "legacy UDP", node: &node.Node{RemoteProto: "udp", Tested: true, LastSeenAt: now.Add(-time.Hour).Format(time.RFC3339), LastAliveAt: now.Add(-time.Minute).Format(time.RFC3339)}, ttl: ttl},
		{name: "TCP timestamp", node: &node.Node{LastTCPReachableAt: now.Add(-time.Minute).Format(time.RFC3339)}, ttl: ttl},
		{name: "verified", node: &node.Node{LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339)}, ttl: ttl, want: true},
		{name: "expiry boundary", node: &node.Node{LastTunnelVerifiedAt: now.Add(-ttl).Format(time.RFC3339)}, ttl: ttl, want: true},
		{name: "expired", node: &node.Node{LastTunnelVerifiedAt: now.Add(-ttl - time.Second).Format(time.RFC3339)}, ttl: ttl},
		{name: "future", node: &node.Node{LastTunnelVerifiedAt: now.Add(time.Minute).Format(time.RFC3339)}, ttl: ttl},
		{name: "invalid with legacy fallback", node: &node.Node{LastTunnelVerifiedAt: "invalid", RemoteProto: "udp", Tested: true, LastSeenAt: now.Add(-time.Hour).Format(time.RFC3339), LastAliveAt: now.Add(-time.Minute).Format(time.RFC3339)}, ttl: ttl},
		{name: "disabled", node: &node.Node{LastTunnelVerifiedAt: now.Format(time.RFC3339)}},
	}
	for _, tc := range cases {
		test.Run(tc.name, func(test *testing.T) {
			verifiedAt, ok := recentTunnelVerifiedAt(tc.node, now, tc.ttl)
			if ok != tc.want {
				test.Fatalf("verification accepted = %t, want %t", ok, tc.want)
			}
			if !tc.want && !verifiedAt.IsZero() {
				test.Fatalf("unverified node returned health time %s", verifiedAt)
			}
		})
	}
}

func TestTunnelVerificationSurvivesRestartAndSourceMerge(test *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := testManager(test, "auto", "", "")
	manager.nowFunc = func() time.Time { return now }
	verified := &node.Node{HostName: "verified", IP: "8.8.8.8", Score: 1, RemoteProto: "udp"}
	legacy := &node.Node{HostName: "legacy", IP: "1.1.1.1", Score: 9000, RemoteProto: "tcp", LastAliveAt: now.Format(time.RFC3339)}
	manager.setCandidatePool([]*node.Node{legacy, verified})
	manager.setCurrent(verified)
	manager.markNodeAlive(verified)
	if got := manager.Snapshot().CurrentNode.LastTunnelVerifiedAt; got != now.Format(time.RFC3339) {
		test.Fatalf("current tunnel verification = %q", got)
	}
	if verified.LastTunnelVerifiedAt != "" {
		test.Fatal("health update mutated the input node")
	}
	if err := manager.store.SaveNodes(manager.candidateSnapshot()); err != nil {
		test.Fatal(err)
	}
	restarted := New(manager.cfg)
	restarted.nowFunc = func() time.Time { return now.Add(time.Minute) }
	restored, err := restarted.store.LoadNodes()
	if err != nil {
		test.Fatal(err)
	}
	got := restarted.selectCandidates(restored)
	if len(got) != 2 || got[0].HostName != "verified" || got[1].LastTunnelVerifiedAt != "" {
		test.Fatalf("restored health selection = %+v", got)
	}
	merged, _ := mergeFetchedNodes([][]*node.Node{{{HostName: "source-renamed", IP: verified.IP, RemoteProto: "udp"}}}, indexNodesByDedupKey(restored), now.Add(time.Minute).Format(time.RFC3339))
	if len(merged) != 1 || merged[0].LastTunnelVerifiedAt != now.Format(time.RFC3339) || merged[0].LastAliveAt != now.Format(time.RFC3339) {
		test.Fatalf("merged verification history = %+v", merged)
	}
}

func TestLegacyUDPTimestampOnlyProvidesTemporaryRetention(test *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := testManager(test, "auto", "", "")
	manager.nowFunc = func() time.Time { return now }
	legacyNode := &node.Node{
		HostName: "legacy-udp", IP: "8.8.8.8", RemoteProto: "udp",
		ConfigText: "client\ndev tun\nproto udp\nremote 8.8.8.8 1194 udp\n",
		Tested:     true, LatencyMS: 0, LastAliveAt: now.Add(-time.Hour).Format(time.RFC3339),
		LastSeenAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
	}
	retained := manager.collectRetainedHistory([]*node.Node{legacyNode}, nil, now, 3*time.Hour)
	if len(retained) != 1 {
		test.Fatal("legacy UDP node should remain temporarily available for real revalidation")
	}
	if _, verified := recentTunnelVerifiedAt(retained[0].node, now, 3*time.Hour); verified {
		test.Fatal("legacy UDP timestamp must not grant verified-first preference")
	}
	kept := selectAliveRetained(retained, now, 3*time.Hour)
	if len(kept) != 1 {
		test.Fatal("legacy UDP grace retention was discarded before the TTL")
	}
	expired := selectAliveRetained(retained, now.Add(4*time.Hour), 3*time.Hour)
	if len(expired) != 0 {
		test.Fatal("legacy UDP grace retention should expire with the configured history window")
	}
}

func TestAssembleCandidatePoolKeepsBestVerifiedNodesWithinBudget(test *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := testManager(test, "auto", "", "")
	fresh := []*node.Node{
		{HostName: "fresh-high-score", Score: 9000},
		{HostName: "fresh-verified", Score: 1, LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339)},
	}
	retained := []retainedCandidate{
		{node: &node.Node{HostName: "history-verified", Score: 2, LastTunnelVerifiedAt: now.Add(-2 * time.Minute).Format(time.RFC3339)}},
		{node: &node.Node{HostName: "history-legacy", Score: 10000, LastAliveAt: now.Format(time.RFC3339)}},
	}
	cases := []struct {
		name     string
		limit    int
		retained []retainedCandidate
		want     map[string]bool
		count    int
	}{
		{name: "one best verified", limit: 1, retained: retained, want: map[string]bool{"fresh-verified": true}},
		{name: "both verified", limit: 2, retained: retained, want: map[string]bool{"fresh-verified": true, "history-verified": true}, count: 1},
		{name: "protected first", limit: 1, retained: []retainedCandidate{{node: &node.Node{HostName: "locked"}, protected: true}}, want: map[string]bool{"locked": true}, count: 1},
		{name: "unlimited", retained: retained, want: map[string]bool{"fresh-high-score": true, "fresh-verified": true, "history-verified": true, "history-legacy": true}, count: 2},
	}
	for _, tc := range cases {
		test.Run(tc.name, func(test *testing.T) {
			pool, count := manager.assembleCandidatePool(fresh, tc.retained, tc.limit, now, time.Hour)
			hosts := make(map[string]bool, len(pool))
			for _, candidate := range pool {
				hosts[candidate.HostName] = true
			}
			if !reflect.DeepEqual(hosts, tc.want) || count != tc.count {
				test.Fatalf("pool = %v, retained = %d; want %v, %d", hosts, count, tc.want, tc.count)
			}
		})
	}
}

func TestRefreshKeepsVerifiedFreshNodeBeforeInitialScanLimit(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "fresh-high-score", ip: "1.1.1.1", score: 9000, proto: "tcp"},
			{host: "fresh-second-score", ip: "9.9.9.9", score: 8000, proto: "tcp"},
			{host: "fresh-verified", ip: "8.8.8.8", score: 1, proto: "tcp"},
		}))
	}))
	defer server.Close()
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := managerSourceTestConfig(test, server.URL)
	manager.cfg.MaxScanRows = 2
	manager.purityLookup = nil
	manager.nowFunc = func() time.Time { return now }
	manager.setCandidatePool([]*node.Node{{
		HostName: "fresh-verified", IP: "8.8.8.8", RemoteProto: "tcp",
		LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339),
	}})
	benchCount := 0
	manager.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		benchCount = len(nodes)
		for _, candidate := range nodes {
			candidate.Tested = true
			candidate.LatencyMS = 10
		}
	}
	refreshed := manager.refreshNodes(context.Background(), false)
	if len(refreshed) != 2 || benchCount != 2 {
		test.Fatalf("pool size = %d, benchmark size = %d; want 2 each", len(refreshed), benchCount)
	}
	selected := manager.selectCandidates(refreshed)
	if selected[0].HostName != "fresh-verified" || selected[1].HostName != "fresh-high-score" {
		test.Fatalf("fresh selection = [%s, %s], want [fresh-verified, fresh-high-score]", selected[0].HostName, selected[1].HostName)
	}
	stored, err := manager.store.LoadNodes()
	if err != nil {
		test.Fatal(err)
	}
	if selected := manager.selectCandidates(stored); selected[0].LastTunnelVerifiedAt != now.Add(-time.Minute).Format(time.RFC3339) {
		test.Fatalf("stored real health was overwritten by TCP benchmark: %+v", selected[0])
	}
}

func TestRefreshKeepsFreshProtectedTargetsAtBothLimits(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "high-score", ip: "1.1.1.1", score: 9000, proto: "tcp"},
			{host: "protected-target", ip: "8.8.8.8", score: 1, proto: "tcp"},
		}))
	}))
	defer server.Close()
	for _, mode := range []string{"current", "fixed"} {
		test.Run(mode, func(test *testing.T) {
			now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
			manager := managerSourceTestConfig(test, server.URL)
			manager.cfg.MaxScanRows = 1
			manager.purityLookup = nil
			manager.nowFunc = func() time.Time { return now }
			manager.setCandidatePool([]*node.Node{{
				HostName: "verified-spare", IP: "9.9.9.9", RemoteProto: "udp",
				ConfigText:           "client\ndev tun\nproto udp\nremote 9.9.9.9 1194 udp\n",
				LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339),
			}})
			target := &node.Node{HostName: "protected-target", IP: "8.8.8.8"}
			if mode == "current" {
				manager.setCurrent(target)
			} else if err := manager.SetRouteConfig("fixed", "", target.HostName); err != nil {
				test.Fatal(err)
			}
			got := manager.refreshNodes(context.Background(), false)
			if len(got) != 1 || got[0].HostName != target.HostName {
				test.Fatalf("protected %s target was evicted by candidate limits: %+v", mode, got)
			}
		})
	}
}

func TestVerifiedHistoryReservationRespectsPermanentBlacklistAndFixedMode(test *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := testManager(test, "auto", "", "")
	entry := state.BlacklistEntry{Reason: "handshake timeout", MarkedAt: "2020-01-01T00:00:00Z"}
	if err := manager.store.SaveBlacklist(map[string]state.BlacklistEntry{"blocked-verified": entry}); err != nil {
		test.Fatal(err)
	}
	manager = New(manager.cfg)
	manager.nowFunc = func() time.Time { return now }
	candidate := &node.Node{HostName: "blocked-verified", IP: "8.8.8.8", RemoteProto: "udp", ConfigText: "client\ndev tun\nproto udp\nremote 8.8.8.8 1194 udp\n", LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339)}
	if !manager.isBlacklisted(candidate) {
		test.Fatal("old blacklist entry expired on restart")
	}
	if retained := manager.collectRetainedHistory([]*node.Node{candidate}, map[string]struct{}{}, now, time.Hour); len(retained) != 0 {
		test.Fatal("verified history bypassed permanent blacklist in auto mode")
	}
	fresh := &node.Node{HostName: "fresh", Score: 9000}
	if preferred := manager.preferRecentlyVerified([]*node.Node{fresh, candidate}); preferred[0] != fresh {
		test.Fatal("health ranking promoted a permanently blacklisted fresh node")
	}
	pool, _ := manager.assembleCandidatePool([]*node.Node{fresh, candidate}, nil, 1, now, time.Hour)
	if len(pool) != 1 || pool[0] != fresh {
		test.Fatal("a blacklisted fresh node used the healthy candidate reservation")
	}
	if err := manager.SetRouteConfig("fixed", "", candidate.HostName); err != nil {
		test.Fatal(err)
	}
	retained := manager.collectRetainedHistory([]*node.Node{candidate}, map[string]struct{}{}, now, time.Hour)
	if len(retained) != 1 || !retained[0].protected || !manager.defaultSlot.hasEligibleCandidate([]*node.Node{candidate}) {
		test.Fatal("fixed mode no longer preserves its locked blacklisted target")
	}
	persisted, err := manager.store.LoadBlacklist()
	if err != nil || !reflect.DeepEqual(persisted, map[string]state.BlacklistEntry{candidate.HostName: entry}) {
		test.Fatalf("permanent blacklist changed: %+v, %v", persisted, err)
	}
}
