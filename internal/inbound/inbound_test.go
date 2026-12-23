package inbound

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"conduitvpn/internal/config"
	"conduitvpn/internal/egress"
	"conduitvpn/internal/manager"
	"conduitvpn/internal/state"
)

type fakeSingboxEngine struct {
	mu             sync.Mutex
	calls          int
	stopped        int
	lastCfg        string
	lastBody       []byte
	lastProbeAddrs []string
	failErr        error
}

func (f *fakeSingboxEngine) Apply(_ context.Context, stagePath, cfgPath string, probeAddrs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil {
		_ = os.Remove(stagePath)
		return f.failErr
	}
	data, err := os.ReadFile(stagePath)
	if err != nil {
		return err
	}
	if stagePath != cfgPath {
		if err := os.Rename(stagePath, cfgPath); err != nil {
			return err
		}
	}
	f.calls++
	f.lastCfg = cfgPath
	f.lastBody = data
	f.lastProbeAddrs = append([]string(nil), probeAddrs...)
	return nil
}

func (f *fakeSingboxEngine) Stop() {
	f.mu.Lock()
	f.stopped++
	f.mu.Unlock()
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestLegacyEnvMigration(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:        dir,
		NetworkMode:    "container",
		UIPort:         8787,
		LocalProxyHost: "127.0.0.1",
		LocalProxyPort: 7928,
		HY2Port:        7929,
		HY2Bind:        "0.0.0.0",
		HY2Password:    "0123456789abcdef",
		HY2ObfsPassword: "{{SECRET_obfs1234}}",
		ProxyMaxConns:  64,
		DNSServer:      "8.8.8.8",
	}
	store := state.NewStore(dir)
	mgr := manager.New(cfg)
	im := New(cfg, store, mgr)

	list := im.List("example.com")
	if len(list) != 2 {
		t.Fatalf("migrated inbounds = %d, want 2: %+v", len(list), list)
	}
	if list[0].ID != "default-mixed" || list[0].Protocol != ProtoMixed || list[0].Port != 7928 {
		t.Fatalf("first migrated inbound = %+v", list[0])
	}
	if list[1].ID != "default-hy2" || list[1].Protocol != ProtoHysteria2 || list[1].Port != 7929 {
		t.Fatalf("second migrated inbound = %+v", list[1])
	}
}

func TestMixedInboundDynamicStartToggleAndPortRelease(t *testing.T) {
	dir := t.TempDir()
	port1 := freeTCPPort(t)
	port2 := freeTCPPort(t)
	cfg := config.Config{
		DataDir:        dir,
		UIPort:         8787,
		LocalProxyHost: "127.0.0.1",
		LocalProxyPort: port1,
		ProxyMaxConns:  32,
		DNSServer:      "8.8.8.8",
	}
	store := state.NewStore(dir)
	mgr := manager.New(cfg)
	if _, err := mgr.CreateRouteGroup(state.RouteGroup{ID: "jp", Name: "Japan", Mode: "country", Country: "JP", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	im := New(cfg, store, mgr)
	fakeSB := &fakeSingboxEngine{}
	im.singbox = fakeSB

	if err := im.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer im.Close()

	// Default mixed port is listening.
	if c, derr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port1))); derr != nil {
		t.Fatalf("expected default mixed port %d listening: %v", port1, derr)
	} else {
		_ = c.Close()
	}

	// Create a second mixed inbound bound to "jp" route group.
	created, err := im.Create(state.Inbound{
		ID:           "jp-mixed",
		Name:         "Japan Local",
		Protocol:     ProtoMixed,
		Enabled:      true,
		Listen:       "127.0.0.1",
		Port:         port2,
		RouteGroupID: "jp",
	}, "")
	if err != nil {
		t.Fatalf("create jp-mixed: %v", err)
	}
	if created.Status != StatusListening || created.RouteGroupID != "jp" {
		t.Fatalf("created = %+v", created)
	}
	if c, derr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port2))); derr != nil {
		t.Fatalf("expected jp-mixed port %d listening: %v", port2, derr)
	} else {
		_ = c.Close()
	}

	// Route group deletion is blocked while bound.
	mgr.SetGroupInUseFunc(im.HasBoundGroup)
	if err := mgr.DeleteRouteGroup("jp"); !errors.Is(err, manager.ErrRouteGroupInUse) {
		t.Fatalf("delete bound route group err = %v, want ErrRouteGroupInUse", err)
	}

	// Toggle off releases the TCP listener immediately.
	toggled, err := im.SetEnabled("jp-mixed", false, "")
	if err != nil {
		t.Fatalf("disable jp-mixed: %v", err)
	}
	if toggled.Enabled || toggled.Status != StatusStopped {
		t.Fatalf("disabled jp-mixed = %+v", toggled)
	}
	if c, derr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port2))); derr == nil {
		_ = c.Close()
		t.Fatalf("port %d should be closed after toggle off", port2)
	}

	// Delete unbinds the route group so it can now be removed.
	if err := im.Delete("jp-mixed"); err != nil {
		t.Fatalf("delete jp-mixed: %v", err)
	}
	if err := mgr.DeleteRouteGroup("jp"); err != nil {
		t.Fatalf("delete unbound route group: %v", err)
	}
}

func TestSingboxMultiProtocolRoutingAndRollback(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:       dir,
		UIPort:        8787,
		ProxyMaxConns: 32,
		DNSServer:     "8.8.8.8",
	}
	store := state.NewStore(dir)
	mgr := manager.New(cfg)
	if _, err := mgr.CreateRouteGroup(state.RouteGroup{ID: "jp", Name: "Japan", Mode: "country", Country: "JP", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CreateRouteGroup(state.RouteGroup{ID: "us", Name: "US", Mode: "country", Country: "US", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	im := New(cfg, store, mgr)
	fakeSB := &fakeSingboxEngine{}
	im.singbox = fakeSB
	if err := im.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer im.Close()

	// Create VLESS WS+TLS bound to jp on TCP 8443.
	vlessSnap, err := im.Create(state.Inbound{
		ID:           "vless-jp",
		Name:         "JP VLESS WS",
		Protocol:     ProtoVLESS,
		Enabled:      true,
		Listen:       "0.0.0.0",
		Port:         8443,
		RouteGroupID: "jp",
		Transport:    TransportWS,
		WSPath:       "vless-ws",
		WSHost:       "jp.example.com",
		ServerName:   "jp.example.com",
	}, "vpn.example.com")
	if err != nil {
		t.Fatalf("create vless-jp: %v", err)
	}
	if !validUUID(vlessSnap.UUID) || !vlessSnap.TLS || vlessSnap.WSPath != "/vless-ws" || vlessSnap.Status != StatusListening {
		t.Fatalf("vless snap = %+v", vlessSnap)
	}

	// Create Hysteria2 on UDP 8443 (same port number as TCP VLESS is allowed!) bound to jp.
	hy2Snap, err := im.Create(state.Inbound{
		ID:           "hy2-jp",
		Name:         "JP HY2",
		Protocol:     ProtoHysteria2,
		Enabled:      true,
		Listen:       "0.0.0.0",
		Port:         8443,
		RouteGroupID: "jp",
		ObfsPassword: "{{SECRET_obfs5678}}",
	}, "vpn.example.com")
	if err != nil {
		t.Fatalf("create hy2-jp on UDP 8443: %v", err)
	}
	if len(hy2Snap.Password) < 16 || hy2Snap.Status != StatusListening {
		t.Fatalf("hy2 snap = %+v", hy2Snap)
	}

	// Create VMess TCP (no TLS) bound to us on TCP 10086.
	vmessSnap, err := im.Create(state.Inbound{
		ID:           "vmess-us",
		Name:         "US VMess",
		Protocol:     ProtoVMess,
		Enabled:      true,
		Listen:       "0.0.0.0",
		Port:         10086,
		RouteGroupID: "us",
		Transport:    TransportTCP,
		TLS:          false,
	}, "vpn.example.com")
	if err != nil {
		t.Fatalf("create vmess-us: %v", err)
	}
	if !validUUID(vmessSnap.UUID) || vmessSnap.TLS {
		t.Fatalf("vmess snap = %+v", vmessSnap)
	}

	// Verify rendered sing-box JSON contains all 3 inbounds and routes them to rg-jp and rg-us.
	var rendered struct {
		Inbounds  []map[string]any `json:"inbounds"`
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			Rules []struct {
				Inbound  []string `json:"inbound"`
				Outbound string   `json:"outbound"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(fakeSB.lastBody, &rendered); err != nil {
		t.Fatalf("unmarshal singbox config: %v", err)
	}
	if len(rendered.Inbounds) != 3 {
		t.Fatalf("singbox inbounds = %d, want 3", len(rendered.Inbounds))
	}
	if len(rendered.Outbounds) != 2 {
		t.Fatalf("singbox outbounds = %d, want 2 (rg-jp, rg-us)", len(rendered.Outbounds))
	}
	ruleMap := map[string][]string{}
	for _, r := range rendered.Route.Rules {
		ruleMap[r.Outbound] = r.Inbound
	}
	if len(ruleMap["rg-jp"]) != 2 || len(ruleMap["rg-us"]) != 1 {
		t.Fatalf("unexpected route rules: %+v", ruleMap)
	}

	// Test rollback when sing-box check/reload fails on create.
	fakeSB.failErr = errors.New("simulated sing-box check failure")
	if _, err := im.Create(state.Inbound{
		ID:           "vless-fail",
		Protocol:     ProtoVLESS,
		Enabled:      true,
		Listen:       "0.0.0.0",
		Port:         9443,
		RouteGroupID: "us",
	}, ""); err == nil {
		t.Fatal("expected error when sing-box apply fails")
	}
	if _, exists := im.Get("vless-fail", ""); exists {
		t.Fatal("failed inbound was not rolled back")
	}
	fakeSB.failErr = nil

	// Disabling all sing-box inbounds stops the sing-box engine cleanly.
	for _, id := range []string{"vless-jp", "hy2-jp", "vmess-us"} {
		if _, err := im.SetEnabled(id, false, ""); err != nil {
			t.Fatalf("disable %s: %v", id, err)
		}
	}
	if fakeSB.stopped == 0 {
		t.Fatal("expected sing-box engine to stop when no sing-box inbounds are enabled")
	}

	// Verify persistence across restart.
	restarted := New(cfg, store, mgr)
	if got := len(restarted.List("")); got != 3 {
		t.Fatalf("restarted inbound count = %d, want 3", got)
	}
}

func TestBuildSingboxConfigUsesRoutingMarkWhenProvided(t *testing.T) {
	dir := t.TempDir()
	items := []state.Inbound{
		{
			ID:           "vless-tls",
			Protocol:     ProtoVLESS,
			Enabled:      true,
			Listen:       "0.0.0.0",
			Port:         8443,
			RouteGroupID: "jp",
			UUID:         "11111111-2222-4333-8444-555555555555",
			Transport:    TransportTCP,
			TLS:          true,
			ServerName:   "jp.example.com",
		},
	}
	cfg, err := buildSingboxConfig(dir, "8.8.8.8", items, map[string]singboxTarget{
		"jp": {GroupID: "jp", RoutingMark: 0xc101},
	})
	if err != nil {
		t.Fatal(err)
	}
	obs := cfg["outbounds"].([]any)
	ob := obs[0].(map[string]any)
	if ob["type"] != "direct" || ob["tag"] != "rg-jp" || ob["routing_mark"] != 0xc101 {
		t.Fatalf("unexpected direct outbound: %+v", ob)
	}
	dnsCfg, ok := cfg["dns"].(map[string]any)
	if !ok {
		t.Fatalf("expected dns config section to prevent DNS leak: %+v", cfg)
	}
	dnsServers := dnsCfg["servers"].([]any)
	ds := dnsServers[0].(map[string]any)
	if ds["tag"] != "dns-jp" || ds["detour"] != "rg-jp" || ds["address"] != "udp://8.8.8.8:53" {
		t.Fatalf("unexpected dns server config: %+v", ds)
	}
}

func TestValidationAndPortConflicts(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, UIPort: 8787}
	mgr := manager.New(cfg)
	im := New(cfg, state.NewStore(dir), mgr)

	// UI port conflict.
	if _, err := im.Create(state.Inbound{Protocol: ProtoVLESS, Listen: "127.0.0.1", Port: 8787}, ""); !errors.Is(err, ErrPortConflict) {
		t.Fatalf("ui port conflict err = %v, want ErrPortConflict", err)
	}
	// Non-loopback mixed without auth.
	if _, err := im.Create(state.Inbound{Protocol: ProtoMixed, Listen: "0.0.0.0", Port: 9000}, ""); !errors.Is(err, ErrInboundInvalid) {
		t.Fatalf("remote unauth mixed err = %v, want ErrInboundInvalid", err)
	}
	// Short hysteria2 password.
	if _, err := im.Create(state.Inbound{Protocol: ProtoHysteria2, Listen: "0.0.0.0", Port: 9001, Password: "short"}, ""); !errors.Is(err, ErrInboundInvalid) {
		t.Fatalf("short hy2 password err = %v, want ErrInboundInvalid", err)
	}
	// Missing route group.
	if _, err := im.Create(state.Inbound{Protocol: ProtoVLESS, Listen: "127.0.0.1", Port: 9002, RouteGroupID: "ghost"}, ""); !errors.Is(err, ErrRouteGroupMissing) {
		t.Fatalf("missing group err = %v, want ErrRouteGroupMissing", err)
	}
	// TCP conflict between VLESS and VMess on same port.
	if _, err := im.Create(state.Inbound{ID: "v1", Protocol: ProtoVLESS, Listen: "127.0.0.1", Port: 9003}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := im.Create(state.Inbound{ID: "v2", Protocol: ProtoVMess, Listen: "127.0.0.1", Port: 9003}, ""); !errors.Is(err, ErrPortConflict) {
		t.Fatalf("tcp port conflict err = %v, want ErrPortConflict", err)
	}
}

func TestShareURIs(t *testing.T) {
	// VLESS WS+TLS
	vlessURIs := BuildShareURIs(state.Inbound{
		Name:       "Tokyo VLESS",
		Protocol:   ProtoVLESS,
		Listen:     "0.0.0.0",
		Port:       8443,
		UUID:       "11111111-2222-4333-8444-555555555555",
		Transport:  TransportWS,
		WSPath:     "/ws",
		WSHost:     "cdn.example.com",
		TLS:        true,
		ServerName: "cdn.example.com",
	}, "vpn.example.com:8787")
	u, err := url.Parse(vlessURIs["vless"])
	if err != nil {
		t.Fatalf("parse vless uri: %v", err)
	}
	if u.Scheme != "vless" || u.Host != "vpn.example.com:8443" || u.Query().Get("type") != "ws" || u.Query().Get("path") != "/ws" || u.Query().Get("security") != "tls" {
		t.Fatalf("unexpected vless uri: %s", vlessURIs["vless"])
	}

	// VMess WS+TLS
	vmessURIs := BuildShareURIs(state.Inbound{
		Name:       "US VMess",
		Protocol:   ProtoVMess,
		Listen:     "0.0.0.0",
		Port:       10086,
		UUID:       "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
		Transport:  TransportWS,
		WSPath:     "/vm",
		TLS:        true,
		ServerName: "us.example.com",
	}, "vpn.example.com")
	encoded := strings.TrimPrefix(vmessURIs["vmess"], "vmess://")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode vmess base64: %v", err)
	}
	var vm map[string]string
	if err := json.Unmarshal(raw, &vm); err != nil {
		t.Fatalf("unmarshal vmess json: %v", err)
	}
	if vm["add"] != "vpn.example.com" || vm["port"] != "10086" || vm["net"] != "ws" || vm["path"] != "/vm" || vm["tls"] != "tls" || vm["allowInsecure"] != "1" {
		t.Fatalf("unexpected self-signed vmess payload: %+v", vm)
	}

	// VMess TLS with custom cert/key must NOT set allowInsecure.
	vmessCustomURIs := BuildShareURIs(state.Inbound{
		Name:        "US VMess Custom Cert",
		Protocol:    ProtoVMess,
		Listen:      "0.0.0.0",
		Port:        10087,
		UUID:        "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
		Transport:   TransportTCP,
		TLS:         true,
		ServerName:  "us.example.com",
		TLSCertPath: "/etc/ssl/cert.pem",
		TLSKeyPath:  "/etc/ssl/key.pem",
	}, "vpn.example.com")
	rawCustom, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(vmessCustomURIs["vmess"], "vmess://"))
	if err != nil {
		t.Fatalf("decode custom-cert vmess base64: %v", err)
	}
	var vmCustom map[string]string
	if err := json.Unmarshal(rawCustom, &vmCustom); err != nil {
		t.Fatalf("unmarshal custom-cert vmess json: %v", err)
	}
	if _, hasInsecure := vmCustom["allowInsecure"]; hasInsecure {
		t.Fatalf("custom-cert vmess should not set allowInsecure: %+v", vmCustom)
	}

	// VMess without TLS must NOT set allowInsecure.
	vmessPlainURIs := BuildShareURIs(state.Inbound{
		Name:      "US VMess Plain",
		Protocol:  ProtoVMess,
		Listen:    "0.0.0.0",
		Port:      10088,
		UUID:      "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
		Transport: TransportTCP,
		TLS:       false,
	}, "vpn.example.com")
	rawPlain, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(vmessPlainURIs["vmess"], "vmess://"))
	if err != nil {
		t.Fatalf("decode plain vmess base64: %v", err)
	}
	var vmPlain map[string]string
	if err := json.Unmarshal(rawPlain, &vmPlain); err != nil {
		t.Fatalf("unmarshal plain vmess json: %v", err)
	}
	if _, hasInsecure := vmPlain["allowInsecure"]; hasInsecure {
		t.Fatalf("plain vmess should not set allowInsecure: %+v", vmPlain)
	}

	// Hysteria2
	hy2URIs := BuildShareURIs(state.Inbound{
		Name:         "JP HY2",
		Protocol:     ProtoHysteria2,
		Listen:       "0.0.0.0",
		Port:         7929,
		Password:     "0123456789abcdef",
		ObfsPassword: "{{SECRET_obfs5678}}",
		ServerName:   "hy2.example.com",
		TLS:          true,
	}, "vpn.example.com")
	if !strings.HasPrefix(hy2URIs["hysteria2"], "hysteria2://") || !strings.Contains(hy2URIs["hysteria2"], "obfs=salamander") {
		t.Fatalf("unexpected hy2 uri: %s", hy2URIs["hysteria2"])
	}
}

func TestProbeTargetAddrAndWaitSingboxReady(t *testing.T) {
	cases := []struct {
		listen string
		port   int
		want   string
	}{
		{"", 8443, "127.0.0.1:8443"},
		{"0.0.0.0", 8443, "127.0.0.1:8443"},
		{"::", 8443, "[::1]:8443"},
		{"127.0.0.1", 8443, "127.0.0.1:8443"},
		{"::1", 8443, "[::1]:8443"},
		{"192.168.10.25", 9443, "192.168.10.25:9443"},
	}
	for _, tc := range cases {
		if got := probeTargetAddr(tc.listen, tc.port); got != tc.want {
			t.Errorf("probeTargetAddr(%q, %d) = %q, want %q", tc.listen, tc.port, got, tc.want)
		}
	}

	// Verify reconcileSingbox passes exact per-inbound probe targets rather than
	// hardcoding 127.0.0.1.
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, UIPort: 8787, ProxyMaxConns: 32, DNSServer: "8.8.8.8"}
	mgr := manager.New(cfg)
	im := New(cfg, state.NewStore(dir), mgr)
	fakeSB := &fakeSingboxEngine{}
	im.singbox = fakeSB
	if err := im.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer im.Close()

	if _, err := im.Create(state.Inbound{
		ID:           "vless-lan",
		Protocol:     ProtoVLESS,
		Enabled:      true,
		Listen:       "192.168.10.25",
		Port:         9443,
		RouteGroupID: "default",
	}, ""); err != nil {
		t.Fatalf("create vless-lan: %v", err)
	}
	if _, err := im.Create(state.Inbound{
		ID:           "vmess-v6",
		Protocol:     ProtoVMess,
		Enabled:      true,
		Listen:       "::1",
		Port:         9444,
		RouteGroupID: "default",
	}, ""); err != nil {
		t.Fatalf("create vmess-v6: %v", err)
	}
	if len(fakeSB.lastProbeAddrs) != 2 || fakeSB.lastProbeAddrs[0] != "192.168.10.25:9443" || fakeSB.lastProbeAddrs[1] != "[::1]:9444" {
		t.Fatalf("lastProbeAddrs = %v, want [192.168.10.25:9443 [::1]:9444]", fakeSB.lastProbeAddrs)
	}

	// Exercise waitSingboxReady directly against an IPv6 loopback listener
	// where dialing 127.0.0.1 would fail with connection refused.
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err == nil {
		defer ln.Close()
		port := ln.Addr().(*net.TCPAddr).Port
		addr := probeTargetAddr("::1", port)
		if err := waitSingboxReady(context.Background(), nil, []string{addr}, time.Second); err != nil {
			t.Fatalf("waitSingboxReady(%s) failed: %v", addr, err)
		}
	}
}

func TestConcurrentInboundAndRouteGroupDeleteNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, UIPort: 8787, ProxyMaxConns: 32, DNSServer: "8.8.8.8"}
	mgr := manager.New(cfg)
	im := New(cfg, state.NewStore(dir), mgr)
	im.singbox = &fakeSingboxEngine{}
	mgr.SetGroupInUseFunc(im.HasBoundGroup)

	if err := im.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer im.Close()

	groupIDs := []string{"g1", "g2", "g3"}
	for _, gid := range groupIDs {
		if _, err := mgr.CreateRouteGroup(state.RouteGroup{ID: gid, Mode: "auto", Enabled: false}); err != nil {
			t.Fatalf("create group %s: %v", gid, err)
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		wg.Add(3)

		// Worker 1: repeatedly creates, updates, and deletes sing-box inbounds
		// (exercises opMu -> EgressForGroup -> slotsMu.RLock).
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				gid := groupIDs[i%len(groupIDs)]
				id := "vless-race"
				if _, err := im.Create(state.Inbound{
					ID:           id,
					Protocol:     ProtoVLESS,
					Enabled:      true,
					Listen:       "127.0.0.1",
					Port:         19000 + (i % 5),
					RouteGroupID: gid,
				}, ""); err == nil {
					_, _ = im.Update(id, state.Inbound{
						Protocol:     ProtoVLESS,
						Enabled:      true,
						Listen:       "127.0.0.1",
						Port:         19010 + (i % 5),
						RouteGroupID: "default",
					}, "")
					_ = im.Delete(id)
				}
			}
		}()

		// Worker 2: repeatedly creates and deletes mixed inbounds
		// (exercises startMixed -> EgressForGroup -> slotsMu.RLock).
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				gid := groupIDs[(i+1)%len(groupIDs)]
				id := "mixed-race"
				if _, err := im.Create(state.Inbound{
					ID:           id,
					Protocol:     ProtoMixed,
					Enabled:      true,
					Listen:       "127.0.0.1",
					Port:         freeTCPPort(t),
					RouteGroupID: gid,
				}, ""); err == nil {
					_ = im.Delete(id)
				}
			}
		}()

		// Worker 3: repeatedly attempts to delete and recreate route groups
		// (exercises slotsMu.Lock -> HasBoundGroup -> inbound.Manager.mu).
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				gid := groupIDs[i%len(groupIDs)]
				if err := mgr.DeleteRouteGroup(gid); err == nil {
					_, _ = mgr.CreateRouteGroup(state.RouteGroup{ID: gid, Mode: "auto", Enabled: false})
				}
			}
		}()

		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock detected between inbound lifecycle operations and DeleteRouteGroup")
	}

	// Post-condition: every surviving inbound must reference an existing group.
	for _, snap := range im.List("") {
		if _, err := mgr.EgressForGroup(snap.RouteGroupID); err != nil {
			t.Fatalf("inbound %s references deleted route group %s", snap.ID, snap.RouteGroupID)
		}
	}
}

func TestExecSingboxEngineReadyFailureDoesNotDeadlockAndDetectsEarlyExit(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "singbox.json.stage")
	final := filepath.Join(dir, "singbox.json")
	if err := os.WriteFile(stage, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	eng := &execSingboxEngine{
		readyTimeout: 2 * time.Second,
		respawnDelay: 50 * time.Millisecond,
		checkFn:      func(context.Context, string) error { return nil },
		spawnFn: func(ctx context.Context, _ string) (*managedProc, error) {
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "exit 1")
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			return newManagedProc(cmd), nil
		},
	}

	// UDP-only (empty tcpProbeAddrs) must detect premature exit rather than
	// falsely reporting healthy after 250ms, and must not deadlock.
	done := make(chan error, 1)
	go func() {
		done <- eng.Apply(context.Background(), stage, final, nil)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error when UDP sing-box exits prematurely")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("execSingboxEngine.Apply deadlocked on readiness failure")
	}

	// TCP readiness failure must also return promptly without deadlocking Stop().
	if err := os.WriteFile(stage, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		done <- eng.Apply(context.Background(), stage, final, []string{"127.0.0.1:1"})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error when TCP sing-box exits prematurely")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("execSingboxEngine.Apply deadlocked on TCP readiness failure")
	}
}

func TestListenNormalizationShareSecurityAndCorruptPersistence(t *testing.T) {
	// Normalize "localhost" and "[::1]".
	in1, err := normalizeAndValidate(state.Inbound{ID: "a", Protocol: ProtoVLESS, Listen: "localhost", Port: 8443}, 8787, false)
	if err != nil || in1.Listen != "127.0.0.1" {
		t.Fatalf("localhost normalized = %q, err=%v", in1.Listen, err)
	}
	in2, err := normalizeAndValidate(state.Inbound{ID: "b", Protocol: ProtoVMess, Listen: "[::1]", Port: 10086, TLS: false, ServerName: "stale.local", TLSCertPath: "/a", TLSKeyPath: "/b"}, 8787, false)
	if err != nil || in2.Listen != "::1" || in2.ServerName != "" || in2.TLSCertPath != "" || in2.TLSKeyPath != "" {
		t.Fatalf("ipv6 / vmess plain normalize = %+v, err=%v", in2, err)
	}

	// Share host validation rejects URI injection; Hysteria2 encodes spaces as %20 not +.
	if _, ok := ValidateShareHost("evil.com?security=none#"); ok {
		t.Fatal("expected URI injection host to be rejected")
	}
	if h, ok := ValidateShareHost("vpn.example.com:8787"); !ok || h != "vpn.example.com" {
		t.Fatalf("valid share host = (%q, %v)", h, ok)
	}
	spacedSecret := strings.Join([]string{"alpha", "beta", "gamma", "delta"}, " ")
	hy2 := BuildShareURIs(state.Inbound{
		Name:     "My HY2 Node",
		Protocol: ProtoHysteria2,
		Listen:   "192.168.10.25",
		Port:     7929,
		Password: spacedSecret,
	}, "127.0.0.1:8787")["hysteria2"]
	if strings.Contains(hy2, "127.0.0.1") || !strings.Contains(hy2, "192.168.10.25:7929") {
		t.Fatalf("loopback publicHost overwrote concrete LAN bind IP: %s", hy2)
	}
	if strings.Contains(hy2, "+") || !strings.Contains(hy2, "alpha%20beta%20gamma%20delta") || !strings.Contains(hy2, "#My%20HY2%20Node") {
		t.Fatalf("expected RFC 3986 percent-encoding without '+': %s", hy2)
	}

	// Custom TLS path pointing to non-regular file (/dev/null) is rejected.
	if _, _, err := ensureTLSFiles(t.TempDir(), "test", "example.com", "/dev/null", "/dev/null"); err == nil {
		t.Fatal("expected non-regular custom TLS file to be rejected")
	}

	// Corrupted inbounds.json must not silently fall back to legacy env and overwrite data.
	dir := t.TempDir()
	st := state.NewStore(dir)
	if err := os.WriteFile(st.InboundsPath(), []byte("{corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, UIPort: 8787, LocalProxyPort: 7928, LocalProxyHost: "127.0.0.1"}
	mgr := manager.New(cfg)
	im := New(cfg, st, mgr)
	if err := im.Start(context.Background()); err == nil {
		t.Fatal("expected Start() to fail loudly on corrupted inbounds.json")
	}
}

type tcpBindingSingboxEngine struct {
	mu       sync.Mutex
	listener net.Listener
}

func (e *tcpBindingSingboxEngine) Apply(_ context.Context, stagePath, cfgPath string, tcpProbeAddrs []string) error {
	e.Stop()
	if err := os.Rename(stagePath, cfgPath); err != nil {
		return err
	}
	if len(tcpProbeAddrs) == 0 {
		return nil
	}
	ln, err := net.Listen("tcp", tcpProbeAddrs[0])
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.listener = ln
	e.mu.Unlock()
	return nil
}

func (e *tcpBindingSingboxEngine) Stop() {
	e.mu.Lock()
	ln := e.listener
	e.listener = nil
	e.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
}

func TestSamePortProtocolTransitionSingboxToMixedAndBack(t *testing.T) {
	// Allocate a free localhost TCP port for the test.
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	dir := t.TempDir()
	st := state.NewStore(dir)
	if err := st.SaveInbounds([]state.Inbound{}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, NetworkMode: "host", UIPort: 8787}
	mgr := manager.New(cfg)
	im := New(cfg, st, mgr)
	eng := &tcpBindingSingboxEngine{}
	im.singbox = eng
	if err := im.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer im.Close()

	// 1. Create VLESS inbound occupying 127.0.0.1:<port> via sing-box.
	created, err := im.Create(state.Inbound{
		ID:           "edge",
		Name:         "Edge",
		Protocol:     ProtoVLESS,
		Enabled:      true,
		Listen:       "127.0.0.1",
		Port:         port,
		RouteGroupID: state.DefaultRouteGroupID,
		UUID:         "11111111-1111-4111-8111-111111111111",
		TLS:          false,
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("Create VLESS: %v", err)
	}
	if created.Status != StatusListening {
		t.Fatalf("VLESS status = %q, want listening", created.Status)
	}

	// 2. Switch the SAME inbound in-place on the SAME port from VLESS to mixed.
	// Sing-box must release the TCP socket before mixed binds it.
	toMixed, err := im.Update("edge", state.Inbound{
		ID:           "edge",
		Name:         "Edge Mixed",
		Protocol:     ProtoMixed,
		Enabled:      true,
		Listen:       "127.0.0.1",
		Port:         port,
		RouteGroupID: state.DefaultRouteGroupID,
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("Update VLESS -> mixed on same port failed: %v", err)
	}
	if toMixed.Protocol != ProtoMixed || toMixed.Status != StatusListening {
		t.Fatalf("after VLESS->mixed: protocol=%q status=%q", toMixed.Protocol, toMixed.Status)
	}

	// 3. Switch back on the SAME port from mixed to VLESS.
	toVLESS, err := im.Update("edge", state.Inbound{
		ID:           "edge",
		Name:         "Edge VLESS",
		Protocol:     ProtoVLESS,
		Enabled:      true,
		Listen:       "127.0.0.1",
		Port:         port,
		RouteGroupID: state.DefaultRouteGroupID,
		UUID:         "22222222-2222-4222-8222-222222222222",
		TLS:          false,
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("Update mixed -> VLESS on same port failed: %v", err)
	}
	if toVLESS.Protocol != ProtoVLESS || toVLESS.Status != StatusListening {
		t.Fatalf("after mixed->VLESS: protocol=%q status=%q", toVLESS.Protocol, toVLESS.Status)
	}
}

func TestLoadInitialDisablesInboundWithMissingRouteGroup(t *testing.T) {
	dir := t.TempDir()
	st := state.NewStore(dir)
	if err := st.SaveInbounds([]state.Inbound{{
		ID:           "orphan",
		Name:         "Orphan Group",
		Protocol:     ProtoMixed,
		Enabled:      true,
		Listen:       "127.0.0.1",
		Port:         17999,
		RouteGroupID: "deleted-jp",
	}}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, NetworkMode: "host", UIPort: 8787}
	mgr := manager.New(cfg)
	im := New(cfg, st, mgr)
	if err := im.Start(context.Background()); err != nil {
		t.Fatalf("Start should not fail healthy startup because of disabled orphan: %v", err)
	}
	defer im.Close()

	snap, ok := im.Get("orphan", "127.0.0.1")
	if !ok {
		t.Fatal("expected orphan inbound to remain visible")
	}
	if snap.Enabled {
		t.Fatal("orphan inbound must be disabled rather than silently rebound")
	}
	if snap.RouteGroupID != "deleted-jp" {
		t.Fatalf("RouteGroupID = %q, want original %q (must not silently rebind to default)", snap.RouteGroupID, "deleted-jp")
	}
	if snap.Status != StatusError || !strings.Contains(snap.Error, "deleted-jp") {
		t.Fatalf("expected StatusError mentioning deleted-jp, got status=%q err=%q", snap.Status, snap.Error)
	}

	// Persisted inbounds.json must reflect the disabled state so recreating a
	// same-name route group later does not silently re-enable the inbound.
	persisted, err := st.LoadInbounds()
	if err != nil {
		t.Fatalf("LoadInbounds: %v", err)
	}
	if len(persisted) != 1 || persisted[0].Enabled {
		t.Fatalf("expected disabled orphan state persisted to disk, got %+v", persisted)
	}
}

func TestCustomCertKeepsEmptySNIAndMixedCredentialLimits(t *testing.T) {
	// Custom cert/key with empty ServerName must NOT be forced to conduitvpn.local.
	in, err := normalizeAndValidate(state.Inbound{
		ID:          "vless-custom",
		Protocol:    ProtoVLESS,
		Listen:      "0.0.0.0",
		Port:        18443,
		TLSCertPath: "/etc/ssl/cert.pem",
		TLSKeyPath:  "/etc/ssl/key.pem",
	}, 8787, false)
	if err != nil {
		t.Fatalf("normalize custom cert VLESS: %v", err)
	}
	if in.ServerName != "" {
		t.Fatalf("custom cert ServerName = %q, want empty", in.ServerName)
	}

	// Mixed username containing ':' must be rejected.
	if _, err := normalizeAndValidate(state.Inbound{
		ID:       "bad-colon",
		Protocol: ProtoMixed,
		Listen:   "127.0.0.1",
		Port:     18080,
		Username: "bad:user",
		Password: "secret",
	}, 8787, false); !errors.Is(err, ErrInboundInvalid) {
		t.Fatalf("colon in mixed username err = %v, want ErrInboundInvalid", err)
	}

	// Mixed username/password exceeding 255 bytes must be rejected (RFC 1929).
	longStr := strings.Repeat("a", 256)
	if _, err := normalizeAndValidate(state.Inbound{
		ID:       "bad-user-len",
		Protocol: ProtoMixed,
		Listen:   "127.0.0.1",
		Port:     18081,
		Username: longStr,
		Password: "valid-password-1234",
	}, 8787, false); !errors.Is(err, ErrInboundInvalid) {
		t.Fatalf("256B mixed username err = %v, want ErrInboundInvalid", err)
	}
	if _, err := normalizeAndValidate(state.Inbound{
		ID:       "bad-pass-len",
		Protocol: ProtoMixed,
		Listen:   "127.0.0.1",
		Port:     18082,
		Username: "alice",
		Password: longStr,
	}, 8787, false); !errors.Is(err, ErrInboundInvalid) {
		t.Fatalf("256B mixed password err = %v, want ErrInboundInvalid", err)
	}

	// Wildcard "::" listen without publicHost falls back to "::1".
	uris := BuildShareURIs(state.Inbound{
		ID:       "v6-mixed",
		Name:     "IPv6 Mixed",
		Protocol: ProtoMixed,
		Listen:   "::",
		Port:     18083,
	}, "")
	if uris["http"] != "http://[::1]:18083" || uris["socks5"] != "socks5://[::1]:18083" {
		t.Fatalf("unexpected :: fallback URIs: %+v", uris)
	}
}

func TestBuildSingboxConfigSecurityRulesAndBridgeTCPDNS(t *testing.T) {
	dir := t.TempDir()
	items := []state.Inbound{
		{
			ID:           "vless-bridge",
			Protocol:     ProtoVLESS,
			Enabled:      true,
			Listen:       "127.0.0.1",
			Port:         18444,
			RouteGroupID: "us",
			UUID:         "11111111-2222-4333-8444-555555555555",
			Transport:    TransportTCP,
			TLS:          true,
			ServerName:   "us.example.com",
		},
	}
	cfg, err := buildSingboxConfig(dir, "8.8.8.8", items, map[string]singboxTarget{
		"us": {GroupID: "us", BridgePort: 41234},
	})
	if err != nil {
		t.Fatal(err)
	}
	dnsServers := cfg["dns"].(map[string]any)["servers"].([]any)
	ds := dnsServers[0].(map[string]any)
	if ds["address"] != "tcp://8.8.8.8:53" {
		t.Fatalf("bridge DNS address = %v, want tcp://8.8.8.8:53", ds["address"])
	}
	routeRules := cfg["route"].(map[string]any)["rules"].([]any)
	var hasV6Reject, hasLoopbackReject, hasBridgeUDPReject bool
	for _, raw := range routeRules {
		r := raw.(map[string]any)
		if r["action"] == "reject" && r["ip_version"] == 6 {
			hasV6Reject = true
		}
		if r["action"] == "reject" && r["ip_cidr"] != nil {
			hasLoopbackReject = true
		}
		if r["action"] == "reject" && r["network"] == "udp" {
			hasBridgeUDPReject = true
		}
	}
	if !hasV6Reject || !hasLoopbackReject || !hasBridgeUDPReject {
		t.Fatalf("missing security/bridge rules: v6=%v loopback=%v bridgeUDP=%v rules=%+v",
			hasV6Reject, hasLoopbackReject, hasBridgeUDPReject, routeRules)
	}
}

func TestSelfSignedCertRestoredOnFailedSingboxApply(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, NetworkMode: "host", UIPort: 8787}
	mgr := manager.New(cfg)
	st := state.NewStore(dir)
	im := New(cfg, st, mgr)
	fake := &fakeSingboxEngine{}
	im.singbox = fake
	if err := im.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer im.Close()

	created, err := im.Create(state.Inbound{
		ID:         "vless-cert",
		Name:       "VLESS Cert",
		Protocol:   ProtoVLESS,
		Enabled:    true,
		Listen:     "127.0.0.1",
		Port:       18445,
		ServerName: "a.local",
	}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "inbounds", "certs", created.ID, "cert.pem")
	keyPath := filepath.Join(dir, "inbounds", "certs", created.ID, "key.pem")
	origCert, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	origKey, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	// Fail next Apply when updating SNI -> original cert & key bytes must be restored.
	fake.failErr = errors.New("apply failed")
	newSNI := "b.local"
	if _, err := im.Patch(created.ID, InboundPatch{ServerName: &newSNI}, "127.0.0.1"); err == nil {
		t.Fatal("expected Patch to fail when sing-box apply fails")
	}
	fake.failErr = nil
	afterCert, _ := os.ReadFile(certPath)
	afterKey, _ := os.ReadFile(keyPath)
	if string(afterCert) != string(origCert) || string(afterKey) != string(origKey) {
		t.Fatal("failed SNI update clobbered original self-signed cert/key instead of restoring it")
	}
}

func TestExecSingboxEngineRejectsForeignPortAndWatchRetriesWithBackoff(t *testing.T) {
	// 1. Foreign process occupying TCP port must be rejected rather than falsely reported ready.
	foreignLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer foreignLn.Close()

	dir := t.TempDir()
	stage := filepath.Join(dir, "singbox.json.stage")
	final := filepath.Join(dir, "singbox.json")
	if err := os.WriteFile(stage, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := &execSingboxEngine{
		readyTimeout: time.Second,
		checkFn:      func(context.Context, string) error { return nil },
		spawnFn: func(ctx context.Context, _ string) (*managedProc, error) {
			t.Error("spawnFn must not be called when port is already occupied by foreign listener")
			return nil, errors.New("unexpected spawn")
		},
	}
	if err := eng.Apply(context.Background(), stage, final, []string{foreignLn.Addr().String()}); err == nil {
		t.Fatal("expected Apply to reject already-occupied foreign TCP address")
	}

	// 2. Watch loop must retry after respawn failure and report error -> recovery.
	var mu sync.Mutex
	var attempts int
	var statusEvents []string
	recovered := make(chan struct{}, 1)

	watchEng := &execSingboxEngine{
		readyTimeout:   time.Second,
		respawnDelay:   20 * time.Millisecond,
		maxRespawnWait: 50 * time.Millisecond,
		checkFn:        func(context.Context, string) error { return nil },
		onRuntimeError: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				statusEvents = append(statusEvents, "err")
			} else {
				statusEvents = append(statusEvents, "ok")
				select {
				case recovered <- struct{}{}:
				default:
				}
			}
		},
		spawnFn: func(ctx context.Context, _ string) (*managedProc, error) {
			mu.Lock()
			attempts++
			n := attempts
			mu.Unlock()
			switch n {
			case 1:
				// Initial spawn exits shortly after ready check passes.
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 0.35; exit 1")
				if err := cmd.Start(); err != nil {
					return nil, err
				}
				return newManagedProc(cmd), nil
			case 2:
				// First respawn fails — watch must NOT give up.
				return nil, errors.New("transient spawn failure")
			default:
				// Second respawn succeeds and stays alive until Stop().
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 5")
				if err := cmd.Start(); err != nil {
					return nil, err
				}
				return newManagedProc(cmd), nil
			}
		},
	}
	if err := os.WriteFile(stage, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := watchEng.Apply(context.Background(), stage, final, nil); err != nil {
		t.Fatalf("initial Apply failed: %v", err)
	}
	defer watchEng.Stop()

	select {
	case <-recovered:
	case <-time.After(3 * time.Second):
		mu.Lock()
		t.Fatalf("watch did not recover after transient respawn failure (attempts=%d events=%v)", attempts, statusEvents)
		mu.Unlock()
	}
}

func TestLegacyMigrationInvalidHostnameFailsStartWithGuidance(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:        dir,
		NetworkMode:    "host",
		UIPort:         8787,
		LocalProxyHost: "proxy.internal.local",
		LocalProxyPort: 17928,
		ProxyUser:      "alice",
		ProxyPass:      "0123456789abcdef",
	}
	mgr := manager.New(cfg)
	im := New(cfg, state.NewStore(dir), mgr)
	err := im.Start(context.Background())
	if err == nil {
		_ = im.Close()
		t.Fatal("expected Start to fail when legacy LOCAL_PROXY_HOST cannot be migrated")
	}
	if !strings.Contains(err.Error(), "LOCAL_PROXY_HOST") {
		t.Fatalf("expected actionable guidance mentioning LOCAL_PROXY_HOST, got: %v", err)
	}
}

type hookSingboxEngine struct {
	mu      sync.Mutex
	onApply func(call int, stagePath, cfgPath string) error
	onStop  func()
	calls   int
}

func (h *hookSingboxEngine) Apply(_ context.Context, stagePath, cfgPath string, _ []string) error {
	h.mu.Lock()
	h.calls++
	n := h.calls
	fn := h.onApply
	h.mu.Unlock()
	if fn != nil {
		return fn(n, stagePath, cfgPath)
	}
	if stagePath != cfgPath {
		_ = os.Rename(stagePath, cfgPath)
	}
	return nil
}

func (h *hookSingboxEngine) Stop() {
	h.mu.Lock()
	fn := h.onStop
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func TestCreateAndRebindRollbackKeepRouteGroupsPinnedUntilRuntimeStops(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, NetworkMode: "host", UIPort: 8787}
	mgr := manager.New(cfg)
	st := state.NewStore(dir)
	im := New(cfg, st, mgr)
	mgr.SetGroupInUseFunc(im.HasBoundGroup)

	if _, err := mgr.CreateRouteGroup(state.RouteGroup{
		ID: "jp", Name: "Japan", Mode: "country", Country: "JP", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.CreateRouteGroup(state.RouteGroup{
		ID: "us", Name: "US", Mode: "country", Country: "US", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Update rebinding jp -> us fails in runtime apply; while rollback is paused,
	// concurrent DeleteRouteGroup("us") AND DeleteRouteGroup("jp") must both return ErrRouteGroupInUse.
	inRollback := make(chan struct{})
	releaseRollback := make(chan struct{})
	eng := &hookSingboxEngine{}
	im.singbox = eng
	if err := im.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer im.Close()

	created, err := im.Create(state.Inbound{
		ID:           "vless-pin",
		Name:         "VLESS Pin",
		Protocol:     ProtoVLESS,
		Enabled:      true,
		Listen:       "127.0.0.1",
		Port:         18460,
		RouteGroupID: "jp",
	}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	// Next Apply (#2) fails (rebind jp->us), triggering rollback Apply (#3) which pauses.
	eng.onApply = func(call int, stagePath, cfgPath string) error {
		if call == 2 {
			_ = os.Remove(stagePath)
			return errors.New("rebind apply failed")
		}
		if call == 3 {
			close(inRollback)
			<-releaseRollback
		}
		if stagePath != cfgPath {
			_ = os.Rename(stagePath, cfgPath)
		}
		return nil
	}

	updateErrCh := make(chan error, 1)
	go func() {
		us := "us"
		_, uerr := im.Patch(created.ID, InboundPatch{RouteGroupID: &us}, "127.0.0.1")
		updateErrCh <- uerr
	}()

	<-inRollback
	if derr := mgr.DeleteRouteGroup("us"); !errors.Is(derr, manager.ErrRouteGroupInUse) {
		t.Fatalf("DeleteRouteGroup(us) during rebind rollback = %v, want ErrRouteGroupInUse", derr)
	}
	if derr := mgr.DeleteRouteGroup("jp"); !errors.Is(derr, manager.ErrRouteGroupInUse) {
		t.Fatalf("DeleteRouteGroup(jp) during rebind rollback = %v, want ErrRouteGroupInUse", derr)
	}
	close(releaseRollback)
	if uerr := <-updateErrCh; uerr == nil {
		t.Fatal("expected rebind Patch to fail")
	}

	// 2. Create persistence failure: while rollback stops runtime, target group "us"
	// remains pinned AND newly generated self-signed cert files are cleaned up.
	inCreateRollback := make(chan struct{})
	releaseCreateRollback := make(chan struct{})
	eng.onApply = func(call int, stagePath, cfgPath string) error {
		if call == 5 {
			// Rollback reconcileSingbox after persist failure.
			close(inCreateRollback)
			<-releaseCreateRollback
		}
		if stagePath != cfgPath {
			_ = os.Rename(stagePath, cfgPath)
		}
		return nil
	}
	// Make inbounds.json a directory so store.SaveInbounds fails deterministically.
	inboundsPath := filepath.Join(dir, "inbounds.json")
	_ = os.Remove(inboundsPath)
	if err := os.Mkdir(inboundsPath, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(inboundsPath) })

	createErrCh := make(chan error, 1)
	go func() {
		_, cerr := im.Create(state.Inbound{
			ID:           "vless-create-fail",
			Name:         "VLESS Create Fail",
			Protocol:     ProtoVLESS,
			Enabled:      true,
			Listen:       "127.0.0.1",
			Port:         18461,
			RouteGroupID: "us",
		}, "127.0.0.1")
		createErrCh <- cerr
	}()

	<-inCreateRollback
	if derr := mgr.DeleteRouteGroup("us"); !errors.Is(derr, manager.ErrRouteGroupInUse) {
		t.Fatalf("DeleteRouteGroup(us) during Create persist-failure rollback = %v, want ErrRouteGroupInUse", derr)
	}
	close(releaseCreateRollback)
	if cerr := <-createErrCh; cerr == nil {
		t.Fatal("expected Create to fail when persist fails")
	}
	// Newly generated self-signed cert for failed Create must be cleaned up.
	if _, statErr := os.Stat(filepath.Join(dir, "inbounds", "certs", "vless-create-fail", "cert.pem")); !os.IsNotExist(statErr) {
		t.Fatalf("expected self-signed cert from failed Create to be removed, statErr=%v", statErr)
	}
	// After rollback completes, "us" is unpinned and can be deleted cleanly.
	if derr := mgr.DeleteRouteGroup("us"); derr != nil {
		t.Fatalf("DeleteRouteGroup(us) after rollback completed = %v, want nil", derr)
	}
}

// Compile-time check that *egress.Controller satisfies expected Mark accessor.
var _ = (*egress.Controller).Mark

func TestCreateAutoGeneratesUniqueInboundIDs(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, NetworkMode: "host", UIPort: 8787}
	mgr := manager.New(cfg)
	store := state.NewStore(dir)
	im := New(cfg, store, mgr)
	im.singbox = &fakeSingboxEngine{}

	first, err := im.Create(state.Inbound{
		Name:     "JP VLESS",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19101,
	}, "")
	if err != nil {
		t.Fatalf("create first jp vless: %v", err)
	}
	if first.ID != "jp-vless" {
		t.Fatalf("first.ID = %q, want %q", first.ID, "jp-vless")
	}

	second, err := im.Create(state.Inbound{
		Name:     "JP VLESS",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19102,
	}, "")
	if err != nil {
		t.Fatalf("create duplicate-name jp vless: %v", err)
	}
	if second.ID != "jp-vless-2" {
		t.Fatalf("second.ID = %q, want %q", second.ID, "jp-vless-2")
	}

	if _, err := im.Create(state.Inbound{
		ID:       "jp-vless",
		Name:     "Explicit Collision",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19103,
	}, ""); !errors.Is(err, ErrInboundExists) {
		t.Fatalf("explicit duplicate id err = %v, want ErrInboundExists", err)
	}

	cnMix1, err := im.Create(state.Inbound{
		Name:     "日本 VLESS",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19104,
	}, "")
	if err != nil {
		t.Fatalf("create cnMix1: %v", err)
	}
	cnMix2, err := im.Create(state.Inbound{
		Name:     "美国 VLESS",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19105,
	}, "")
	if err != nil {
		t.Fatalf("create cnMix2: %v", err)
	}
	if cnMix1.ID != "vless" || cnMix2.ID != "vless-2" {
		t.Fatalf("mixed CJK/ASCII ids = (%q, %q), want (vless, vless-2)", cnMix1.ID, cnMix2.ID)
	}

	num1, err := im.Create(state.Inbound{
		Name:     "日本节点 1",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19106,
	}, "")
	if err != nil {
		t.Fatalf("create num1: %v", err)
	}
	num2, err := im.Create(state.Inbound{
		Name:     "美国节点 1",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19107,
	}, "")
	if err != nil {
		t.Fatalf("create num2: %v", err)
	}
	if num1.ID != "vless-1" || num2.ID != "vless-1-2" {
		t.Fatalf("numeric-only slug ids = (%q, %q), want (vless-1, vless-1-2)", num1.ID, num2.ID)
	}

	long1, err := im.Create(state.Inbound{
		Name:     "company-gateway-production-jp-edge",
		Protocol: ProtoVMess,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19108,
	}, "")
	if err != nil {
		t.Fatalf("create long1: %v", err)
	}
	long2, err := im.Create(state.Inbound{
		Name:     "company-gateway-production-us-edge",
		Protocol: ProtoVMess,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19109,
	}, "")
	if err != nil {
		t.Fatalf("create long2: %v", err)
	}
	if !validInboundID(long1.ID) || !validInboundID(long2.ID) || long1.ID == long2.ID || !strings.HasSuffix(long2.ID, "-2") {
		t.Fatalf("long prefix ids = (%q, %q)", long1.ID, long2.ID)
	}

	unnamed, err := im.Create(state.Inbound{
		Name:     "",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19110,
	}, "")
	if err != nil {
		t.Fatalf("create unnamed: %v", err)
	}
	if !strings.HasPrefix(unnamed.ID, "vless-") || unnamed.ID == "vless-19110" || !validInboundID(unnamed.ID) {
		t.Fatalf("unnamed.ID = %q, want random vless-<hex> decoupled from port", unnamed.ID)
	}
	if unnamed.Name != "VLESS-19110" {
		t.Fatalf("unnamed.Name = %q, want VLESS-19110", unnamed.Name)
	}
	movedPort := 19111
	if _, err := im.Patch(unnamed.ID, InboundPatch{Port: &movedPort}, ""); err != nil {
		t.Fatalf("patch unnamed port: %v", err)
	}
	reusedPort, err := im.Create(state.Inbound{
		Name:     "纯中文代理",
		Protocol: ProtoVLESS,
		Enabled:  false,
		Listen:   "127.0.0.1",
		Port:     19110,
	}, "")
	if err != nil {
		t.Fatalf("create chinese-named inbound on freed port: %v", err)
	}
	if !strings.HasPrefix(reusedPort.ID, "vless-") || reusedPort.ID == unnamed.ID || !validInboundID(reusedPort.ID) {
		t.Fatalf("reusedPort.ID = %q (prev %q)", reusedPort.ID, unnamed.ID)
	}
}

func TestCreateAutoGeneratedInboundIDsConcurrent(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, NetworkMode: "host", UIPort: 8787}
	mgr := manager.New(cfg)
	store := state.NewStore(dir)
	im := New(cfg, store, mgr)
	im.singbox = &fakeSingboxEngine{}

	const workers = 8
	var waitGroup sync.WaitGroup
	results := make(chan Snapshot, workers)
	errs := make(chan error, workers)

	for idx := 0; idx < workers; idx++ {
		port := 19200 + idx
		waitGroup.Add(1)
		go func(listenPort int) {
			defer waitGroup.Done()
			snap, err := im.Create(state.Inbound{
				Name:     "Team Proxy",
				Protocol: ProtoVLESS,
				Enabled:  false,
				Listen:   "127.0.0.1",
				Port:     listenPort,
			}, "")
			if err != nil {
				errs <- err
				return
			}
			results <- snap
		}(port)
	}
	waitGroup.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent Create error: %v", err)
	}
	seen := make(map[string]struct{}, workers)
	for snap := range results {
		if !validInboundID(snap.ID) {
			t.Fatalf("invalid generated id: %q", snap.ID)
		}
		if _, dup := seen[snap.ID]; dup {
			t.Fatalf("duplicate generated id: %q", snap.ID)
		}
		seen[snap.ID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("unique ids = %d, want %d", len(seen), workers)
	}
}
