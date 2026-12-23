package manager

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"conduitvpn/internal/config"
	"conduitvpn/internal/node"
	"conduitvpn/internal/state"
)

func managerTestVPNGateCSV(host string) []byte {
	return managerTestVPNGateCSVRows([]testCSVRow{{host: host, ip: "8.8.8.8", score: 9000, proto: "udp"}})
}

type testCSVRow struct {
	host  string
	ip    string
	score int
	proto string
}

func managerTestVPNGateCSVRows(rows []testCSVRow) []byte {
	var b strings.Builder
	b.WriteString("*vpn_servers\n#HostName,IP,Score,Ping,Speed,CountryLong,CountryShort,NumVpnSessions,Uptime,LogType,Operator,Message,OpenVPN_ConfigData_Base64\n")
	for _, r := range rows {
		proto := r.proto
		if proto == "" {
			proto = "udp"
		}
		port := 1194
		if proto == "tcp" {
			port = 443
		}
		profile := fmt.Sprintf("client\ndev tun\nproto %s\nremote %s %d %s\nresolv-retry infinite\nnobind\npersist-key\npersist-tun\nauth-nocache\nremote-cert-tls server\ncipher AES-256-GCM\nauth SHA256\nverb 3\n", proto, r.ip, port, proto)
		encoded := base64.StdEncoding.EncodeToString([]byte(profile))
		fmt.Fprintf(&b, "%s,%s,%d,20,1000000,Japan,JP,1,100,OpenVPN,Test,,%s\n", r.host, r.ip, r.score, encoded)
	}
	b.WriteString("*END\n")
	return []byte(b.String())
}

func managerSourceTestConfig(t *testing.T, officialURL string) *Manager {
	t.Helper()
	cfg := config.Config{
		DataDir:          t.TempDir(),
		APIURL:           officialURL,
		FetchTimeout:     time.Second,
		FetchInterval:    20 * time.Millisecond,
		MaxScanRows:      10,
		BenchConcurrency: 1,
		BenchTimeout:     time.Millisecond,
	}
	m := New(cfg)
	m.mirrorValidator = func(context.Context, string) error { return nil }
	m.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		for _, n := range nodes {
			n.Tested = true
		}
	}
	return m
}

func TestRefreshSourcesOfficialThenMirrorFallback(t *testing.T) {
	var pathsMu sync.Mutex
	paths := map[string]bool{}
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths["official:"+r.URL.Path] = true
		pathsMu.Unlock()
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}))
	defer official.Close()
	mirrorBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths["bad:"+r.URL.Path] = true
		pathsMu.Unlock()
		_, _ = w.Write([]byte("not csv"))
	}))
	defer mirrorBad.Close()
	mirrorGood := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths["good:"+r.URL.Path] = true
		pathsMu.Unlock()
		_, _ = w.Write(managerTestVPNGateCSV("mirror-good"))
	}))
	defer mirrorGood.Close()

	m := managerSourceTestConfig(t, official.URL)
	m.mirrors = []string{mirrorBad.URL, mirrorGood.URL}
	got := m.refreshNodes(context.Background(), true)
	if len(got) != 1 || got[0].HostName != "mirror-good" {
		t.Fatalf("nodes = %#v, want mirror-good", got)
	}
	status := m.VPNGateSourceStatus()
	if status.CurrentSource != mirrorGood.URL+mirrorAPIPath || len(status.Attempts) != 3 {
		t.Fatalf("source status = %+v", status)
	}
	if !status.Attempts[2].OK || status.Attempts[0].OK || status.Attempts[1].OK {
		t.Fatalf("attempts = %#v", status.Attempts)
	}
	pathsMu.Lock()
	for _, want := range []string{"official:/", "bad:" + mirrorAPIPath, "good:" + mirrorAPIPath} {
		if !paths[want] {
			t.Fatalf("missing request %q in %#v", want, paths)
		}
	}
	pathsMu.Unlock()
	if status.Refreshing {
		t.Fatal("refreshing remained true after refresh")
	}
}

func TestMirrorEndpointAlwaysUsesVPNGateAPIPath(t *testing.T) {
	if got := mirrorEndpoint("HTTP://Example.com:80/cn/"); got != "http://example.com/api/iphone/" {
		t.Fatalf("mirror endpoint = %q", got)
	}
}

func TestVPNGateSourceStatusRedactsURLUserInfo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "source-password" || password != "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(managerTestVPNGateCSV("authenticated-source"))
	}))
	defer server.Close()

	authenticatedURL := strings.Replace(server.URL, "://", "://source-password@", 1)
	m := managerSourceTestConfig(t, authenticatedURL)
	if got := m.refreshNodes(context.Background(), false); len(got) != 1 {
		t.Fatalf("nodes = %#v", got)
	}

	status := m.VPNGateSourceStatus()
	if status.OfficialURL != server.URL || status.CurrentSource != server.URL {
		t.Fatalf("source status = %+v, want redacted URL %q", status, server.URL)
	}
	if len(status.Attempts) != 1 || status.Attempts[0].URL != server.URL {
		t.Fatalf("attempts = %#v, want redacted URL %q", status.Attempts, server.URL)
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "source-password") {
		t.Fatalf("source password leaked in status: %s", encoded)
	}
}

func TestAuthenticatedMirrorUsesBasicAuthAndRedactsConfiguration(t *testing.T) {
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "official unavailable", http.StatusBadGateway)
	}))
	defer official.Close()

	var authMu sync.Mutex
	authOK := false
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		authMu.Lock()
		authOK = ok && user == "mirror-password" && password == ""
		authMu.Unlock()
		if !ok || user != "mirror-password" || password != "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(managerTestVPNGateCSV("authenticated-mirror"))
	}))
	defer mirror.Close()

	authenticatedMirror := strings.Replace(mirror.URL, "://", "://mirror-password@", 1)
	m := managerSourceTestConfig(t, official.URL)
	update, err := m.SetVPNGateMirrors(context.Background(), authenticatedMirror+"/cn/")
	if err != nil {
		t.Fatal(err)
	}
	if len(update.Mirrors) != 1 || update.Mirrors[0] != mirror.URL {
		t.Fatalf("public update mirrors = %#v, want redacted %q", update.Mirrors, mirror.URL)
	}
	updateJSON, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(updateJSON), "mirror-password") {
		t.Fatalf("update leaked mirror password: %s", updateJSON)
	}
	persisted, err := m.store.LoadVPNGateSources()
	if err != nil || len(persisted.Mirrors) != 1 || persisted.Mirrors[0] != authenticatedMirror {
		t.Fatalf("persisted mirror = %#v, err=%v", persisted.Mirrors, err)
	}

	if got := m.refreshNodes(context.Background(), false); len(got) != 1 || got[0].HostName != "authenticated-mirror" {
		t.Fatalf("nodes = %#v", got)
	}
	authMu.Lock()
	gotAuth := authOK
	authMu.Unlock()
	if !gotAuth {
		t.Fatal("mirror request did not use Basic Auth from URL userinfo")
	}
	status := m.VPNGateSourceStatus()
	if len(status.Mirrors) != 1 || status.Mirrors[0] != mirror.URL || status.CurrentSource != mirror.URL+mirrorAPIPath {
		t.Fatalf("source status = %+v", status)
	}
	statusJSON, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(statusJSON), "mirror-password") {
		t.Fatalf("status leaked mirror password: %s", statusJSON)
	}

	// The GET response displays a redacted source. Saving that unchanged value
	// must keep the stored credential so an administrator does not lose it.
	if _, err := m.SetVPNGateMirrors(context.Background(), mirror.URL); err != nil {
		t.Fatal(err)
	}
	persisted, err = m.store.LoadVPNGateSources()
	if err != nil || len(persisted.Mirrors) != 1 || persisted.Mirrors[0] != authenticatedMirror {
		t.Fatalf("saved redacted mirror lost its credential: %#v, err=%v", persisted.Mirrors, err)
	}
	restarted := New(m.cfg)
	if len(restarted.mirrors) != 1 || restarted.mirrors[0] != authenticatedMirror {
		t.Fatalf("restarted manager lost mirror credential: %#v", restarted.mirrors)
	}
	if got := restarted.VPNGateSourceStatus().Mirrors; len(got) != 1 || got[0] != mirror.URL {
		t.Fatalf("restarted status exposed or lost mirror source: %#v", got)
	}
}

func TestRefreshSourcesAggregatesAndDeduplicatesByIP(t *testing.T) {
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "official-a", ip: "8.8.8.8", score: 9000, proto: "tcp"},
			{host: "dup-low", ip: "1.1.1.1", score: 5000, proto: "tcp"},
			{host: "", ip: "4.2.2.4", score: 6000, proto: "tcp"},
		}))
	}))
	defer official.Close()
	mirror1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "dup-high", ip: "1.1.1.1", score: 8000, proto: "tcp"},
			{host: "mirror-tie-explicit", ip: "4.2.2.4", score: 6000, proto: "tcp"},
			{host: "mirror-c", ip: "9.9.9.9", score: 7000, proto: "tcp"},
		}))
	}))
	defer mirror1.Close()
	mirrorFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "mirror down", http.StatusBadGateway)
	}))
	defer mirrorFail.Close()

	m := managerSourceTestConfig(t, official.URL)
	m.mirrors = []string{mirror1.URL, mirrorFail.URL}
	got := m.refreshNodes(context.Background(), false)
	if len(got) != 4 {
		t.Fatalf("aggregated nodes = %d (%#v), want 4", len(got), got)
	}
	if got[0].HostName != "official-a" || got[1].HostName != "dup-high" || got[2].HostName != "mirror-c" || got[3].HostName != "4.2.2.4" {
		t.Fatalf("deduplicated order/selection = [%s, %s, %s, %s], want [official-a, dup-high, mirror-c, 4.2.2.4]",
			got[0].HostName, got[1].HostName, got[2].HostName, got[3].HostName)
	}
	status := m.VPNGateSourceStatus()
	if len(status.Attempts) != 3 || !status.Attempts[0].OK || !status.Attempts[1].OK || status.Attempts[2].OK {
		t.Fatalf("attempts = %#v", status.Attempts)
	}
	if want := official.URL + " (+1)"; status.CurrentSource != want {
		t.Fatalf("CurrentSource = %q, want %q", status.CurrentSource, want)
	}
}

func TestRefreshRetainsAliveHistoryAndEvictsDeadOrExpired(t *testing.T) {
	var roundMu sync.Mutex
	round := 1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		roundMu.Lock()
		r := round
		roundMu.Unlock()
		switch r {
		case 1:
			_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
				{host: "node-a", ip: "8.8.8.8", score: 9000, proto: "tcp"},
				{host: "node-b", ip: "1.1.1.1", score: 8500, proto: "tcp"},
				{host: "node-c", ip: "9.9.9.9", score: 8000, proto: "tcp"},
				{host: "node-d", ip: "4.2.2.1", score: 7500, proto: "tcp"},
			}))
		case 2:
			_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
				{host: "node-e", ip: "4.2.2.2", score: 7000, proto: "tcp"},
			}))
		default:
			_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
				{host: "node-f", ip: "4.2.2.3", score: 6500, proto: "tcp"},
			}))
		}
	}))
	defer server.Close()

	now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	m := managerSourceTestConfig(t, server.URL)
	m.cfg.NodeHistoryTTL = 6 * time.Hour
	m.nowFunc = func() time.Time { return now }

	latencies := map[string]int{
		"8.8.8.8": 20, // node-a alive
		"1.1.1.1": 30, // node-b alive in round 1
		"9.9.9.9": 40, // node-c alive in round 1, then blacklisted
		"4.2.2.1": 0,  // node-d never reachable
	}
	m.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		for _, n := range nodes {
			n.Tested = true
			n.LatencyMS = latencies[n.IP]
		}
	}

	got1 := m.refreshNodes(context.Background(), false)
	if len(got1) != 4 {
		t.Fatalf("round 1 nodes = %d, want 4", len(got1))
	}
	// TCP reachability is not VPN health. Mark node-a alive through the same
	// path used after a successful tunnel probe so the history test exercises
	// real health evidence.
	verifiedAt := now.Format(time.RFC3339)
	m.markNodeAlive(&node.Node{HostName: "node-a", IP: "8.8.8.8"})
	m.markBlacklisted(&node.Node{HostName: "node-c", IP: "9.9.9.9"}, "probe failed")

	// Round 2 (1 hour later): node-a stays alive, node-b dies on re-benchmark,
	// node-c is blacklisted, node-d was never alive, node-e is fresh.
	now = now.Add(time.Hour)
	roundMu.Lock()
	round = 2
	roundMu.Unlock()
	latencies = map[string]int{
		"8.8.8.8": 25,
		"1.1.1.1": 0,
		"4.2.2.2": 15,
	}
	got2 := m.refreshNodes(context.Background(), false)
	hosts2 := make(map[string]*node.Node, len(got2))
	for _, n := range got2 {
		hosts2[n.HostName] = n
	}
	if len(got2) != 2 || hosts2["node-a"] == nil || hosts2["node-e"] == nil {
		t.Fatalf("round 2 nodes = %#v, want only node-a and node-e", got2)
	}
	if hosts2["node-a"].LatencyMS != 25 || hosts2["node-a"].LastTunnelVerifiedAt != verifiedAt {
		t.Fatalf("retained node-a not updated: %+v", hosts2["node-a"])
	}

	// Round 3 (7 hours later, beyond 6h TTL): node-a expires and is evicted.
	now = now.Add(7 * time.Hour)
	roundMu.Lock()
	round = 3
	roundMu.Unlock()
	latencies = map[string]int{"8.8.8.8": 20, "4.2.2.2": 15, "4.2.2.3": 18}
	got3 := m.refreshNodes(context.Background(), false)
	if len(got3) != 1 || got3[0].HostName != "node-f" {
		t.Fatalf("round 3 nodes = %#v, want only fresh node-f after TTL expiry", got3)
	}
}

func TestRefreshRetainsAliveHistoryAcrossRestartAndRespectsDisabledTTL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "fresh-node", ip: "4.2.2.2", score: 7000, proto: "tcp"},
		}))
	}))
	defer server.Close()

	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	store := state.NewStore(dir)
	seed := []*node.Node{{
		HostName:    "persisted-alive",
		IP:          "8.8.8.8",
		Score:       9500,
		RemoteHost:  "8.8.8.8",
		RemotePort:  443,
		RemoteProto: "tcp",
		ConfigText:  "client\ndev tun\nproto tcp\nremote 8.8.8.8 443 tcp\n",
		Tested:      true,
		LatencyMS:   30,
		LastSeenAt:  now.Add(-time.Hour).Format(time.RFC3339),
		LastAliveAt: now.Add(-time.Hour).Format(time.RFC3339),
	}}
	if err := store.SaveNodes(seed); err != nil {
		t.Fatal(err)
	}

	// Fresh manager instance simulating restart (empty in-memory candidatePool).
	cfg := config.Config{
		DataDir:        dir,
		APIURL:         server.URL,
		FetchTimeout:   time.Second,
		MaxScanRows:    10,
		NodeHistoryTTL: 6 * time.Hour,
	}
	m := New(cfg)
	m.nowFunc = func() time.Time { return now }
	m.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		for _, n := range nodes {
			n.Tested = true
			n.LatencyMS = 22
		}
	}
	got := m.refreshNodes(context.Background(), false)
	if len(got) != 2 {
		t.Fatalf("after restart refresh nodes = %d (%#v), want 2", len(got), got)
	}

	// Disabling history retention (NodeHistoryTTL < 0) drops historical nodes.
	m.cfg.NodeHistoryTTL = -1
	gotDisabled := m.refreshNodes(context.Background(), false)
	if len(gotDisabled) != 1 || gotDisabled[0].HostName != "fresh-node" {
		t.Fatalf("disabled TTL nodes = %#v, want only fresh-node", gotDisabled)
	}
}

func TestRefreshRetainsVerifiedUDPHistoryAndProtectedCurrentNode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "fresh-node", ip: "4.2.2.2", score: 7000, proto: "tcp"},
		}))
	}))
	defer server.Close()

	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	m := managerSourceTestConfig(t, server.URL)
	m.cfg.NodeHistoryTTL = 6 * time.Hour
	m.nowFunc = func() time.Time { return now }

	udpAlive := &node.Node{
		HostName:    "udp-verified",
		IP:          "8.8.8.8",
		Score:       8500,
		RemoteHost:  "8.8.8.8",
		RemotePort:  1194,
		RemoteProto: "udp",
		ConfigText:  "client\ndev tun\nproto udp\nremote 8.8.8.8 1194 udp\n",
		Tested:      true,
		LatencyMS:   0,
		LastSeenAt:  now.Add(-time.Hour).Format(time.RFC3339),
	}
	activeNode := &node.Node{
		HostName:    "active-node",
		IP:          "1.1.1.1",
		Score:       6000,
		RemoteHost:  "1.1.1.1",
		RemotePort:  1194,
		RemoteProto: "udp",
		ConfigText:  "client\ndev tun\nproto udp\nremote 1.1.1.1 1194 udp\n",
		LastSeenAt:  now.Add(-24 * time.Hour).Format(time.RFC3339),
	}
	m.setCandidatePool([]*node.Node{udpAlive, activeNode})
	m.setCurrent(activeNode)
	// Simulate tunnel health verification on udpAlive.
	m.markNodeAlive(udpAlive)

	// TCP benchmark fails for both UDP nodes, succeeds for fresh TCP node.
	m.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		for _, n := range nodes {
			n.Tested = true
			if n.IP == "4.2.2.2" {
				n.LatencyMS = 18
			}
		}
	}

	now = now.Add(2 * time.Hour)
	got := m.refreshNodes(context.Background(), false)
	byHost := make(map[string]*node.Node, len(got))
	for _, n := range got {
		byHost[n.HostName] = n
	}
	if len(got) != 3 || byHost["udp-verified"] == nil || byHost["active-node"] == nil || byHost["fresh-node"] == nil {
		t.Fatalf("nodes = %#v, want fresh-node + udp-verified + active-node", got)
	}
	// udp-verified must not extend its tunnel health timestamp on TCP timeout, so it expires after TTL.
	now = now.Add(5 * time.Hour) // 7h since markNodeAlive
	gotExpired := m.refreshNodes(context.Background(), false)
	byHost = make(map[string]*node.Node, len(gotExpired))
	for _, n := range gotExpired {
		byHost[n.HostName] = n
	}
	if byHost["udp-verified"] != nil {
		t.Fatalf("expired UDP node should have been evicted: %#v", gotExpired)
	}
	if byHost["active-node"] == nil || byHost["fresh-node"] == nil {
		t.Fatalf("active-node and fresh-node must remain: %#v", gotExpired)
	}
}

func TestRefreshRespectsMaxScanRowsWithFreshAndRetained(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "fresh-1", ip: "4.2.2.1", score: 5000, proto: "tcp"},
			{host: "fresh-2", ip: "4.2.2.2", score: 4000, proto: "tcp"},
		}))
	}))
	defer server.Close()

	now := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	m := managerSourceTestConfig(t, server.URL)
	m.cfg.MaxScanRows = 3
	m.cfg.NodeHistoryTTL = 6 * time.Hour
	m.nowFunc = func() time.Time { return now }
	m.setCandidatePool([]*node.Node{
		{HostName: "hist-slow", IP: "8.8.8.8", Score: 9000, RemoteProto: "tcp", ConfigText: "cfg", Tested: true, LatencyMS: 100, LastAliveAt: now.Add(-time.Minute).Format(time.RFC3339)},
		{HostName: "hist-fast", IP: "1.1.1.1", Score: 8000, RemoteProto: "tcp", ConfigText: "cfg", Tested: true, LatencyMS: 10, LastAliveAt: now.Add(-time.Minute).Format(time.RFC3339)},
		{HostName: "hist-mid", IP: "9.9.9.9", Score: 8500, RemoteProto: "tcp", ConfigText: "cfg", Tested: true, LatencyMS: 50, LastAliveAt: now.Add(-time.Minute).Format(time.RFC3339)},
	})
	m.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		lat := map[string]int{"4.2.2.1": 30, "4.2.2.2": 40, "8.8.8.8": 100, "1.1.1.1": 10, "9.9.9.9": 50}
		for _, n := range nodes {
			n.Tested = true
			n.LatencyMS = lat[n.IP]
		}
	}

	got := m.refreshNodes(context.Background(), false)
	if len(got) != 3 {
		t.Fatalf("nodes count = %d (%#v), want 3", len(got), got)
	}
	byHost := make(map[string]bool, len(got))
	for _, n := range got {
		byHost[n.HostName] = true
	}
	if !byHost["fresh-1"] || !byHost["fresh-2"] || !byHost["hist-fast"] {
		t.Fatalf("selected nodes = %#v, want fresh-1, fresh-2, and lowest-latency retained hist-fast", byHost)
	}
}

func TestForegroundRefreshDoesNotLeaveConnectedStateFetching(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSV("connected-refresh"))
	}))
	defer server.Close()
	m := managerSourceTestConfig(t, server.URL)
	m.setState(StateConnected, "existing-node")
	if got := m.refreshNodes(context.Background(), true); len(got) != 1 {
		t.Fatalf("refresh nodes = %#v", got)
	}
	if snap := m.Snapshot(); snap.State != string(StateConnected) {
		t.Fatalf("foreground refresh changed connected state: %+v", snap)
	}
}

func TestRefreshDoesNotMarkTCPBenchmarkAsTunnelAlive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{{host: "tcp-only", ip: "8.8.8.8", score: 9000, proto: "tcp"}}))
	}))
	defer server.Close()

	m := managerSourceTestConfig(t, server.URL)
	m.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		for _, n := range nodes {
			n.Tested = true
			n.LatencyMS = 7
		}
	}

	got := m.refreshNodes(context.Background(), false)
	if len(got) != 1 {
		t.Fatalf("nodes = %#v, want one node", got)
	}
	if !got[0].Tested || got[0].LatencyMS != 7 {
		t.Fatalf("TCP benchmark result was lost: %+v", got[0])
	}
	if got[0].LastAliveAt != "" {
		t.Fatalf("TCP benchmark must not set LastAliveAt: %q", got[0].LastAliveAt)
	}
	if got[0].LastTunnelVerifiedAt != "" {
		t.Fatalf("TCP benchmark must not set LastTunnelVerifiedAt: %q", got[0].LastTunnelVerifiedAt)
	}
	if got[0].LastTCPReachableAt == "" {
		t.Fatal("successful TCP benchmark must record endpoint reachability")
	}
}

func TestLegacyTCPAliveTimestampDoesNotOverrideVerifiedTunnel(test *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := testManager(test, "auto", "", "")
	manager.nowFunc = func() time.Time { return now }

	legacyJSON := fmt.Sprintf(`[
		{"host_name":"tcp-only-legacy","ip":"8.8.8.8","score":10000,"remote_host":"8.8.8.8","remote_port":443,"remote_proto":"tcp","tested":true,"latency_ms":5,"last_alive_at":%q},
		{"host_name":"verified-udp","ip":"1.1.1.1","score":1,"remote_host":"1.1.1.1","remote_port":1194,"remote_proto":"udp","tested":true,"latency_ms":0,"last_seen_at":%q,"last_tunnel_verified_at":%q}
	]`,
		now.Add(-time.Minute).Format(time.RFC3339),
		now.Add(-10*time.Minute).Format(time.RFC3339),
		now.Add(-2*time.Minute).Format(time.RFC3339),
	)
	if err := os.WriteFile(manager.store.NodesPath(), []byte(legacyJSON), 0o600); err != nil {
		test.Fatal(err)
	}
	restored, err := manager.store.LoadNodes()
	if err != nil {
		test.Fatal(err)
	}
	if restored[0].LastAliveAt == "" || restored[0].LastTunnelVerifiedAt != "" {
		test.Fatalf("legacy record not distinguished from a tunnel verification: %+v", restored[0])
	}
	got := manager.selectCandidates(restored)
	if got[0].HostName != "verified-udp" {
		test.Fatalf("legacy TCP benchmark was ranked as tunnel health: order starts with %s", got[0].HostName)
	}
}

func TestRefreshKeepsVerifiedHistoryInsideFullCandidateLimit(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "fresh-a", ip: "4.2.2.1", score: 9000, proto: "tcp"},
			{host: "fresh-b", ip: "4.2.2.2", score: 8000, proto: "tcp"},
		}))
	}))
	defer server.Close()

	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	manager := managerSourceTestConfig(test, server.URL)
	manager.cfg.MaxScanRows = 2
	manager.purityLookup = nil
	manager.nowFunc = func() time.Time { return now }
	manager.setCandidatePool([]*node.Node{{
		HostName: "verified-spare", IP: "8.8.8.8", Score: 1,
		RemoteHost: "8.8.8.8", RemotePort: 1194, RemoteProto: "udp",
		ConfigText:           "client\ndev tun\nproto udp\nremote 8.8.8.8 1194 udp\n",
		Tested:               true,
		LatencyMS:            5,
		LastSeenAt:           now.Add(-time.Minute).Format(time.RFC3339),
		LastTunnelVerifiedAt: now.Add(-2 * time.Minute).Format(time.RFC3339),
	}})
	manager.benchRunner = func(_ context.Context, nodes []*node.Node, _ int, _ time.Duration) {
		for _, candidate := range nodes {
			candidate.Tested = true
			if candidate.HostName != "verified-spare" {
				candidate.LatencyMS = 10
			}
		}
	}

	got := manager.refreshNodes(context.Background(), false)
	if len(got) != 2 {
		test.Fatalf("candidate count = %d, want MaxScanRows=2: %#v", len(got), got)
	}
	hosts := make(map[string]bool, len(got))
	for _, candidate := range got {
		hosts[candidate.HostName] = true
	}
	if !hosts["verified-spare"] || !hosts["fresh-a"] || hosts["fresh-b"] {
		test.Fatalf("bounded refreshed candidates = %#v, want verified-spare + highest-ranked fresh-a", hosts)
	}
	selected := manager.selectCandidates(got)
	if selected[0].HostName != "verified-spare" || selected[0].LastTunnelVerifiedAt != now.Add(-2*time.Minute).Format(time.RFC3339) {
		test.Fatalf("verified spare was not first or its health was overwritten by TCP benchmark: %+v", selected[0])
	}
}

func TestSourceStatusReportsRefreshingDuringNetworkRound(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = w.Write(managerTestVPNGateCSV("blocked-refresh"))
	}))
	defer server.Close()
	m := managerSourceTestConfig(t, server.URL)
	done := make(chan struct{})
	go func() {
		m.refreshNodes(context.Background(), false)
		close(done)
	}()
	<-started
	status := m.VPNGateSourceStatus()
	if !status.Refreshing || status.Attempts == nil {
		t.Fatalf("in-flight status = %+v", status)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("refresh did not finish")
	}
	if m.VPNGateSourceStatus().Refreshing {
		t.Fatal("refreshing remained true")
	}
}

func TestMirrorConfigChangeAppliesOnNextRefreshRound(t *testing.T) {
	firstStarted := make(chan struct{})
	firstRelease := make(chan struct{})
	var mu sync.Mutex
	var requests []string
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		count := len(requests)
		mu.Unlock()
		if count == 1 {
			close(firstStarted)
			<-firstRelease
			http.Error(w, "first round failed", http.StatusBadGateway)
			return
		}
		http.Error(w, "official unavailable", http.StatusBadGateway)
	}))
	defer official.Close()
	oldMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "old mirror should be used only in first round", http.StatusBadGateway)
	}))
	defer oldMirror.Close()
	newMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, "new:"+r.URL.Path)
		mu.Unlock()
		_, _ = w.Write(managerTestVPNGateCSV("new-mirror"))
	}))
	defer newMirror.Close()
	m := managerSourceTestConfig(t, official.URL)
	m.mirrors = []string{oldMirror.URL}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.refreshLoop(ctx)
		close(done)
	}()
	m.requestRefresh()
	<-firstStarted
	if _, err := m.SetVPNGateMirrors(ctx, newMirror.URL); err != nil {
		t.Fatal(err)
	}
	close(firstRelease)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		found := false
		for _, path := range requests {
			if path == "new:"+mirrorAPIPath {
				found = true
			}
		}
		mu.Unlock()
		if found {
			break
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	gotRequests := append([]string{}, requests...)
	mu.Unlock()
	cancel()
	<-done
	if len(gotRequests) < 2 || !strings.Contains(strings.Join(gotRequests, "\n"), "new:"+mirrorAPIPath) {
		t.Fatalf("requests = %#v, expected next-round new mirror", gotRequests)
	}
}

func TestRefreshRejectsRedirectAndPreservesCandidatePool(t *testing.T) {
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSV("redirect-target"))
	}))
	defer redirectTarget.Close()
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
	}))
	defer official.Close()
	m := managerSourceTestConfig(t, official.URL)
	old := []*node.Node{{HostName: "cached-node", IP: "8.8.8.8"}}
	m.setCandidatePool(old)
	m.setState(StateConnected, "cached-node")
	got := m.refreshNodes(context.Background(), false)
	if len(got) != 1 || got[0].HostName != "cached-node" {
		t.Fatalf("fallback nodes = %#v", got)
	}
	if pool := m.candidateSnapshot(); len(pool) != 1 || pool[0].HostName != "cached-node" {
		t.Fatalf("candidate pool was replaced: %#v", pool)
	}
	if snap := m.Snapshot(); snap.State != string(StateConnected) {
		t.Fatalf("state changed during background failure: %+v", snap)
	}
	status := m.VPNGateSourceStatus()
	if len(status.Attempts) != 1 || status.Attempts[0].OK || !strings.Contains(status.Attempts[0].Error, "unexpected status 302") {
		t.Fatalf("redirect attempt = %#v", status.Attempts)
	}
}

func TestRefreshRequestSequenceCoalescesAndDoesNotLosePending(t *testing.T) {
	m := testManager(t, "auto", "", "")
	m.requestRefresh()
	m.requestRefresh()
	if !m.takeRefreshRequest() {
		t.Fatal("expected pending refresh")
	}
	// A request arriving after the first one was consumed must schedule the
	// next round independently.
	m.requestRefresh()
	if !m.takeRefreshRequest() {
		t.Fatal("pending refresh was lost")
	}
	if m.takeRefreshRequest() {
		t.Fatal("unexpected extra refresh")
	}
}

func TestRefreshLoopHonorsTickerAndKeepsConnectedState(t *testing.T) {
	var requestsMu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestsMu.Lock()
		requests++
		requestsMu.Unlock()
		_, _ = w.Write(managerTestVPNGateCSV("ticker-node"))
	}))
	defer server.Close()
	m := managerSourceTestConfig(t, server.URL)
	m.cfg.FetchInterval = 15 * time.Millisecond
	m.setState(StateConnected, "existing-node")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.refreshLoop(ctx)
		close(done)
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		requestsMu.Lock()
		count := requests
		requestsMu.Unlock()
		if count >= 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("refresh loop did not stop")
	}
	requestsMu.Lock()
	count := requests
	requestsMu.Unlock()
	if count < 2 {
		t.Fatalf("ticker requests = %d, want at least 2", count)
	}
	if snap := m.Snapshot(); snap.State != string(StateConnected) {
		t.Fatalf("background ticker changed state: %+v", snap)
	}
}

func TestVPNGateSourceStatusUsesEmptyArrays(t *testing.T) {
	m := testManager(t, "auto", "", "")
	data, err := json.Marshal(m.VPNGateSourceStatus())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"mirrors":[]`) || !strings.Contains(string(data), `"attempts":[]`) {
		t.Fatalf("status JSON = %s", data)
	}
}

func TestSetVPNGateMirrorsPartiallyFiltersDNSFailures(t *testing.T) {
	m := testManager(t, "auto", "", "")
	m.mirrorValidator = func(_ context.Context, origin string) error {
		if strings.Contains(origin, "blocked") {
			return errors.New("mirror host resolves to non-public IP")
		}
		return nil
	}
	update, err := m.SetVPNGateMirrors(context.Background(), "http://ok.example/path\nhttp://blocked.example/path")
	if err != nil {
		t.Fatalf("partial update failed: %v", err)
	}
	if len(update.Mirrors) != 1 || update.Mirrors[0] != "http://ok.example" || len(update.Issues) != 1 {
		t.Fatalf("update = %+v", update)
	}
	status := m.VPNGateSourceStatus()
	if len(status.Mirrors) != 1 || status.Mirrors[0] != "http://ok.example" {
		t.Fatalf("saved mirrors = %#v", status.Mirrors)
	}
}

func TestSetVPNGateMirrorsAllInvalidLeavesOldConfiguration(t *testing.T) {
	m := testManager(t, "auto", "", "")
	m.mirrorValidator = func(context.Context, string) error { return errors.New("DNS failure") }
	if _, err := m.SetVPNGateMirrors(context.Background(), "http://old.example"); err == nil {
		t.Fatal("expected all-invalid update to fail")
	}
	if _, err := m.SetVPNGateMirrors(context.Background(), "http://new.example"); err == nil {
		t.Fatal("expected second all-invalid update to fail")
	}
	if got := m.VPNGateSourceStatus().Mirrors; len(got) != 0 {
		t.Fatalf("old configuration unexpectedly changed: %#v", got)
	}
}

func TestVPNGateMirrorsReloadAcrossManagerRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, Demo: true}
	m := NewDemo(cfg)
	if _, err := m.SetVPNGateMirrors(context.Background(), "http://mirror.example/cn/\nhttps://mirror.example:443"); err != nil {
		t.Fatal(err)
	}
	m2 := New(config.Config{DataDir: dir})
	got := m2.VPNGateSourceStatus().Mirrors
	want := []string{"http://mirror.example", "https://mirror.example"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reloaded mirrors = %#v, want %#v", got, want)
	}
}

func TestDemoMirrorSaveSkipsNetworkValidation(t *testing.T) {
	m := NewDemo(config.Config{DataDir: t.TempDir(), Demo: true})
	update, err := m.SetVPNGateMirrors(context.Background(), "http://127.0.0.1:9/cn/")
	if err != nil || len(update.Mirrors) != 1 || update.Mirrors[0] != "http://127.0.0.1:9" {
		t.Fatalf("demo mirror update = %+v, err=%v", update, err)
	}
}

func testManager(t *testing.T, mode, country, node string) *Manager {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir(), RouteMode: mode, RouteCountry: country, RouteNode: node}
	m := New(cfg)
	// Prefer in-memory config over any persisted file (temp dir is clean).
	return m
}

func TestNewDemoSeedsInteractiveNodes(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), RouteMode: "auto"}
	m := NewDemo(cfg)
	snap := m.Snapshot()
	if snap.State != string(StateConnected) || snap.CurrentNode == nil {
		t.Fatalf("demo snapshot = %+v", snap)
	}
	nodes, err := m.store.LoadNodes()
	if err != nil || len(nodes) < 4 {
		t.Fatalf("demo nodes = %d, err = %v", len(nodes), err)
	}
	before := nodes[0].LatencyMS
	m.TriggerFetch()
	nodes, err = m.store.LoadNodes()
	if err != nil || nodes[0].LatencyMS == before {
		t.Fatalf("demo refresh did not update nodes: before=%d after=%d err=%v", before, nodes[0].LatencyMS, err)
	}
	if err := m.SetRouteConfig("fixed", "", "demo-newyork-01"); err != nil {
		t.Fatal(err)
	}
	if got := m.Snapshot().CurrentNode; got == nil || got.HostName != "demo-newyork-01" {
		t.Fatalf("fixed demo node = %+v", got)
	}
}

func fakeNodes() []*node.Node {
	mk := func(host, ip, cc string) *node.Node {
		return &node.Node{HostName: host, IP: ip, CountryShort: cc, Tested: true, LatencyMS: 50}
	}
	return []*node.Node{
		mk("vpn-jp-1", "1.1.1.1", "JP"),
		mk("vpn-jp-2", "1.1.1.2", "JP"),
		mk("vpn-kr-1", "1.1.1.3", "KR"),
		mk("vpn-us-1", "1.1.1.4", "US"),
	}
}

func TestSelectCandidatesAuto(t *testing.T) {
	m := testManager(t, "auto", "", "")
	got := m.selectCandidates(fakeNodes())
	if len(got) != 4 {
		t.Fatalf("auto mode should keep all nodes, got %d", len(got))
	}
}

func TestSelectCandidatesPrefersRecentlyVerifiedTunnel(t *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	m := testManager(t, "auto", "", "")
	m.nowFunc = func() time.Time { return now }
	nodes := []*node.Node{
		{HostName: "tcp-only-high-score", IP: "1.1.1.1", Score: 10000, Tested: true, LatencyMS: 3},
		{HostName: "verified-old", IP: "1.1.1.2", Score: 9000, LastTunnelVerifiedAt: now.Add(-30 * time.Minute).Format(time.RFC3339)},
		{HostName: "verified-recent", IP: "1.1.1.3", Score: 1, LastTunnelVerifiedAt: now.Add(-time.Minute).Format(time.RFC3339)},
	}

	got := m.selectCandidates(nodes)
	if len(got) != len(nodes) {
		t.Fatalf("candidate count = %d, want %d", len(got), len(nodes))
	}
	want := []string{"verified-recent", "verified-old", "tcp-only-high-score"}
	for i, host := range want {
		if got[i].HostName != host {
			t.Fatalf("candidate order = [%s, %s, %s], want %v", got[0].HostName, got[1].HostName, got[2].HostName, want)
		}
	}
}

func TestSelectCandidatesCountry(t *testing.T) {
	m := testManager(t, "country", "jp", "")
	got := m.selectCandidates(fakeNodes())
	if len(got) != 2 {
		t.Fatalf("country JP should yield 2 nodes, got %d", len(got))
	}
	for _, n := range got {
		if n.CountryShort != "JP" {
			t.Fatalf("unexpected country %s", n.CountryShort)
		}
	}

	// comma-separated list
	m2 := testManager(t, "country", "JP,KR", "")
	if got := m2.selectCandidates(fakeNodes()); len(got) != 3 {
		t.Fatalf("JP,KR should yield 3 nodes, got %d", len(got))
	}

	// no match → empty
	m3 := testManager(t, "country", "DE", "")
	if got := m3.selectCandidates(fakeNodes()); len(got) != 0 {
		t.Fatalf("DE should yield 0 nodes, got %d", len(got))
	}
}

func TestSelectCandidatesFixed(t *testing.T) {
	m := testManager(t, "fixed", "", "vpn-kr-1")
	got := m.selectCandidates(fakeNodes())
	if len(got) != 1 || got[0].HostName != "vpn-kr-1" {
		t.Fatalf("fixed mode should lock to vpn-kr-1, got %v", got)
	}

	// match by IP
	m2 := testManager(t, "fixed", "", "1.1.1.4")
	got = m2.selectCandidates(fakeNodes())
	if len(got) != 1 || got[0].HostName != "vpn-us-1" {
		t.Fatalf("fixed by IP failed, got %v", got)
	}

	// unknown node → empty
	m3 := testManager(t, "fixed", "", "vpn-zz-9")
	if got := m3.selectCandidates(fakeNodes()); len(got) != 0 {
		t.Fatalf("unknown fixed node should yield 0, got %d", len(got))
	}
}

func TestSetRouteConfigValidation(t *testing.T) {
	m := testManager(t, "auto", "", "")
	if err := m.SetRouteConfig("bogus", "", ""); err == nil {
		t.Fatal("bogus mode should be rejected")
	}
	if err := m.SetRouteConfig("country", "", ""); err == nil {
		t.Fatal("country mode without code should be rejected")
	}
	if err := m.SetRouteConfig("fixed", "", ""); err == nil {
		t.Fatal("fixed mode without node should be rejected")
	}
	if err := m.SetRouteConfig("country", "jp", ""); err != nil {
		t.Fatalf("valid country mode rejected: %v", err)
	}
	mode, country, _ := m.RouteConfig()
	if mode != "country" || country != "JP" {
		t.Fatalf("route config not applied: %s/%s", mode, country)
	}
	// persisted
	loaded, err := m.store.LoadRoute()
	if err != nil || loaded.Mode != "country" || loaded.Country != "JP" {
		t.Fatalf("route not persisted: %+v err=%v", loaded, err)
	}
}

func TestRouteConfigFileWinsOverEnv(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, RouteMode: "auto"}
	m := New(cfg)
	if err := m.SetRouteConfig("fixed", "", "vpn-jp-1"); err != nil {
		t.Fatal(err)
	}
	// A second manager instance should pick up the persisted fixed mode.
	m2 := New(config.Config{DataDir: dir, RouteMode: "auto"})
	mode, _, node := m2.RouteConfig()
	if mode != "fixed" || node != "vpn-jp-1" {
		t.Fatalf("persisted route should win: %s/%s", mode, node)
	}
	_ = filepath.Join(dir) // keep filepath import meaningful
}

func TestPrepareFilesRevalidatesCachedProfile(t *testing.T) {
	m := testManager(t, "auto", "", "")
	n := &node.Node{
		HostName: "vpn-test",
		IP:       "8.8.8.8",
		ConfigText: "client\n" +
			"dev tun\n" +
			"remote 8.8.8.8 1194 udp\n" +
			"script-security 2\n",
	}
	if _, _, err := m.prepareFiles(n); err == nil {
		t.Fatal("unsafe cached profile should not be written")
	}
}

func setupBlacklistTestManager(t *testing.T, hosts ...string) *Manager {
	t.Helper()
	m := testManager(t, "auto", "", "")
	if err := m.store.SaveNodes(fakeNodes()); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	for _, host := range hosts {
		m.blacklist[host] = state.BlacklistEntry{Reason: "test", MarkedAt: "2026-01-01T00:00:00Z"}
	}
	m.mu.Unlock()
	if err := m.store.SaveBlacklist(m.blacklist); err != nil {
		t.Fatal(err)
	}
	return m
}

func waitBlacklistTest(t *testing.T, m *Manager) BlacklistTestStatus {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		status := m.BlacklistTestStatus()
		if !status.Running {
			return status
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("blacklist test did not finish")
	return BlacklistTestStatus{}
}

func TestBlacklistTestSerialAndMissingNode(t *testing.T) {
	m := setupBlacklistTestManager(t, "vpn-jp-1", "vpn-kr-1", "gone-node")
	var mu sync.Mutex
	var verified []string
	m.blacklistVerifier = func(_ context.Context, n *node.Node) error {
		mu.Lock()
		verified = append(verified, n.HostName)
		mu.Unlock()
		if n.HostName == "vpn-kr-1" {
			return errors.New("handshake timeout")
		}
		return nil
	}
	if err := m.StartBlacklistTest(); err != nil {
		t.Fatal(err)
	}
	status := waitBlacklistTest(t, m)
	if status.Total != 3 || status.Completed != 3 || len(status.Results) != 3 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if got := status.Results[0]; got.Host != "gone-node" || got.Status != BlacklistTestSkipped {
		t.Fatalf("missing-node result = %+v", got)
	}
	if got := status.Results[1]; got.Host != "vpn-jp-1" || got.Status != BlacklistTestPassed {
		t.Fatalf("successful result = %+v", got)
	}
	if got := status.Results[2]; got.Host != "vpn-kr-1" || got.Status != BlacklistTestFailed {
		t.Fatalf("failed result = %+v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(verified) != 2 || verified[0] != "vpn-jp-1" || verified[1] != "vpn-kr-1" {
		t.Fatalf("verification order = %v", verified)
	}
}

func TestBlacklistTestRejectsConcurrentRun(t *testing.T) {
	m := setupBlacklistTestManager(t, "vpn-jp-1")
	started := make(chan struct{})
	release := make(chan struct{})
	m.blacklistVerifier = func(_ context.Context, _ *node.Node) error {
		close(started)
		<-release
		return nil
	}
	if err := m.StartBlacklistTest(); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := m.StartBlacklistTest(); !errors.Is(err, ErrBlacklistTestRunning) {
		t.Fatalf("concurrent start error = %v", err)
	}
	close(release)
	_ = waitBlacklistTest(t, m)
}

func TestRestoreAvailableBlacklistOnlyRestoresPassed(t *testing.T) {
	m := setupBlacklistTestManager(t, "vpn-jp-1", "vpn-kr-1")
	m.mu.Lock()
	m.blacklistTest = BlacklistTestStatus{Results: []BlacklistTestResult{
		{Host: "vpn-jp-1", Status: BlacklistTestPassed},
		{Host: "vpn-kr-1", Status: BlacklistTestFailed},
		{Host: "gone-node", Status: BlacklistTestPassed},
	}}
	m.mu.Unlock()
	restored, err := m.RestoreAvailableBlacklist()
	if err != nil || restored != 1 {
		t.Fatalf("restore = %d, %v", restored, err)
	}
	m.mu.Lock()
	_, jp := m.blacklist["vpn-jp-1"]
	_, kr := m.blacklist["vpn-kr-1"]
	m.mu.Unlock()
	if jp || !kr {
		t.Fatalf("blacklist after restore: jp=%t kr=%t", jp, kr)
	}
	persisted, err := m.store.LoadBlacklist()
	if err != nil || len(persisted) != 1 || persisted["vpn-kr-1"].Reason != "test" {
		t.Fatalf("persisted blacklist = %+v, err = %v", persisted, err)
	}
}

func TestRefreshAggregatesBuiltinCSVAndDiscoveredOfficialMirrors(t *testing.T) {
	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "official-a", ip: "8.8.8.8", score: 9000, proto: "tcp"},
		}))
	}))
	defer official.Close()

	discoveredMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != mirrorAPIPath {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "discovered-b", ip: "1.1.1.1", score: 8500, proto: "tcp"},
		}))
	}))
	defer discoveredMirror.Close()

	builtinCSV := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/data/vpngate.csv" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(managerTestVPNGateCSVRows([]testCSVRow{
			{host: "csv-c", ip: "9.9.9.9", score: 8000, proto: "tcp"},
			{host: "dup-low", ip: "8.8.8.8", score: 1000, proto: "tcp"},
		}))
	}))
	defer builtinCSV.Close()

	var sitesHitsMu sync.Mutex
	sitesHits := 0
	sitesPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sitesHitsMu.Lock()
		sitesHits++
		sitesHitsMu.Unlock()
		fmt.Fprintf(w, "<ul class='listBigArrow'><li><a href='%s/en/'>m1</a></li></ul>", discoveredMirror.URL)
	}))
	defer sitesPage.Close()

	now := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)
	m := managerSourceTestConfig(t, official.URL)
	m.cfg.BuiltinMirrors = true
	m.nowFunc = func() time.Time { return now }
	m.officialSitesURL = sitesPage.URL
	m.builtinCSVURLs = []string{builtinCSV.URL + "/data/vpngate.csv"}

	got := m.refreshNodes(context.Background(), false)
	if len(got) != 3 {
		t.Fatalf("aggregated nodes = %d (%#v), want 3", len(got), got)
	}
	if got[0].HostName != "official-a" || got[1].HostName != "discovered-b" || got[2].HostName != "csv-c" {
		t.Fatalf("nodes = [%s, %s, %s]", got[0].HostName, got[1].HostName, got[2].HostName)
	}
	status := m.VPNGateSourceStatus()
	if len(status.Mirrors) != 0 {
		t.Fatalf("user mirrors polluted with built-in sources: %#v", status.Mirrors)
	}
	if len(status.Attempts) != 3 {
		t.Fatalf("attempts = %#v, want 3", status.Attempts)
	}
	if want := official.URL + " (+2)"; status.CurrentSource != want {
		t.Fatalf("CurrentSource = %q, want %q", status.CurrentSource, want)
	}

	// Second refresh within cache TTL must reuse discovered mirrors without re-fetching sites.aspx.
	now = now.Add(10 * time.Minute)
	_ = m.refreshNodes(context.Background(), false)
	sitesHitsMu.Lock()
	hitsAfterCache := sitesHits
	sitesHitsMu.Unlock()
	if hitsAfterCache != 1 {
		t.Fatalf("sites.aspx hits within TTL = %d, want 1", hitsAfterCache)
	}

	// Refresh after cache TTL expires must re-fetch sites.aspx.
	now = now.Add(officialMirrorCacheTTL)
	_ = m.refreshNodes(context.Background(), false)
	sitesHitsMu.Lock()
	hitsAfterExpire := sitesHits
	sitesHitsMu.Unlock()
	if hitsAfterExpire != 2 {
		t.Fatalf("sites.aspx hits after TTL = %d, want 2", hitsAfterExpire)
	}

	// Disabling BuiltinMirrors skips both sites.aspx and built-in CSV feeds.
	m.cfg.BuiltinMirrors = false
	gotDisabled := m.refreshNodes(context.Background(), false)
	statusDisabled := m.VPNGateSourceStatus()
	if len(statusDisabled.Attempts) != 1 || statusDisabled.Attempts[0].URL != official.URL {
		t.Fatalf("disabled BuiltinMirrors attempts = %#v, want only official", statusDisabled.Attempts)
	}
	if len(gotDisabled) == 0 || gotDisabled[0].HostName != "official-a" {
		t.Fatalf("disabled BuiltinMirrors nodes = %#v", gotDisabled)
	}
}

func TestDiscoverOfficialMirrorsBackoffAndKeepsCacheOnFailure(t *testing.T) {
	var failMu sync.Mutex
	fail := false
	hits := 0
	sitesPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		failMu.Lock()
		hits++
		shouldFail := fail
		failMu.Unlock()
		if shouldFail {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("<ul class='listBigArrow'><li><a href='http://150.40.105.5:32536/en/'>m1</a></li></ul>"))
	}))
	defer sitesPage.Close()

	now := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	m := managerSourceTestConfig(t, "http://127.0.0.1:1")
	m.cfg.BuiltinMirrors = true
	m.nowFunc = func() time.Time { return now }
	m.officialSitesURL = sitesPage.URL

	first := m.discoverOfficialMirrors(context.Background())
	if len(first) != 1 || first[0] != "http://150.40.105.5:32536" {
		t.Fatalf("first discovery = %#v", first)
	}

	// Expire cache and simulate sites.aspx outage: previously discovered mirrors stay usable and failure backs off.
	now = now.Add(officialMirrorCacheTTL + time.Minute)
	failMu.Lock()
	fail = true
	failMu.Unlock()

	second := m.discoverOfficialMirrors(context.Background())
	if len(second) != 1 || second[0] != "http://150.40.105.5:32536" {
		t.Fatalf("cached fallback on outage = %#v", second)
	}

	// Within retry backoff window, sites.aspx is not hit again.
	now = now.Add(time.Minute)
	_ = m.discoverOfficialMirrors(context.Background())
	failMu.Lock()
	gotHits := hits
	failMu.Unlock()
	if gotHits != 2 {
		t.Fatalf("hits during backoff = %d, want 2", gotHits)
	}
}

func TestAppendBuiltinSourcesDeduplicatesAuthenticatedUserMirror(t *testing.T) {
	base := buildSourceList("https://www.vpngate.net/api/iphone/", []string{"https://secret@mirror.example"})
	got := appendBuiltinSources(
		base,
		[]string{"https://mirror.example", "http://150.40.105.5:32536"},
		[]string{"https://raw.githubusercontent.com/example/repo/main/vpngate.csv"},
	)
	if len(got) != 4 {
		t.Fatalf("sources = %#v, want 4", got)
	}
	if got[1].URL != "https://secret@mirror.example/api/iphone/" || got[1].Builtin {
		t.Fatalf("user authenticated mirror altered or lost: %+v", got[1])
	}
	if got[2].URL != "http://150.40.105.5:32536/api/iphone/" || !got[2].Builtin {
		t.Fatalf("discovered mirror = %+v", got[2])
	}
	if got[3].URL != "https://raw.githubusercontent.com/example/repo/main/vpngate.csv" || !got[3].Builtin {
		t.Fatalf("builtin CSV = %+v", got[3])
	}
}
