package config

import (
	"testing"
	"time"
)

func TestValidateSecurityBoundaries(t *testing.T) {
	base := Config{
		NetworkMode:    "container",
		UIHost:         "127.0.0.1",
		UIPort:         8787,
		LocalProxyHost: "127.0.0.1",
		LocalProxyPort: 7928,
		ProxyMaxConns:  128,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("loopback config rejected: %v", err)
	}
	partialTLS := base
	partialTLS.UITLSCert = "cert.pem"
	if err := partialTLS.Validate(); err == nil {
		t.Fatal("partial TLS configuration should be rejected")
	}
	remoteProxy := base
	remoteProxy.LocalProxyHost = "0.0.0.0"
	if err := remoteProxy.Validate(); err == nil {
		t.Fatal("remote unauthenticated proxy should be rejected")
	}
	remoteProxy.ProxyUser, remoteProxy.ProxyPass = "proxy", "1234567890123456"
	if err := remoteProxy.Validate(); err != nil {
		t.Fatalf("authenticated remote proxy rejected: %v", err)
	}
	weakHY2 := base
	weakHY2.HY2Port, weakHY2.HY2Password = 7929, "short"
	if err := weakHY2.Validate(); err == nil {
		t.Fatal("weak hy2 password should be rejected")
	}
}

func TestValidateNetworkMode(t *testing.T) {
	base := Config{
		UIHost: "127.0.0.1", UIPort: 8787,
		LocalProxyHost: "127.0.0.1", LocalProxyPort: 7928, ProxyMaxConns: 128,
	}
	if err := base.Validate(); err == nil {
		t.Fatal("production config without NETWORK_MODE should be rejected")
	}
	base.NetworkMode = "invalid"
	if err := base.Validate(); err == nil {
		t.Fatal("invalid NETWORK_MODE should be rejected")
	}
	base.NetworkMode, base.HY2Port, base.HY2Password = "host", 7929, "1234567890123456"
	if err := base.Validate(); err == nil {
		t.Fatal("host mode with hy2 should be rejected")
	}
	base.HY2Port = 0
	if err := base.Validate(); err != nil {
		t.Fatalf("valid host mode rejected: %v", err)
	}
}

func TestDemoDataDir(t *testing.T) {
	t.Setenv("CONDUIT_DATA_DIR", "")
	if got := DemoDataDir(); got != ".conduitvpn-demo" {
		t.Fatalf("default demo data dir = %q", got)
	}
	t.Setenv("CONDUIT_DATA_DIR", "/tmp/conduit-demo")
	if got := DemoDataDir(); got != "/tmp/conduit-demo" {
		t.Fatalf("explicit demo data dir = %q", got)
	}
}

func TestDataDirDefaultsByNetworkMode(t *testing.T) {
	t.Setenv("CONDUIT_DATA_DIR", "")
	t.Setenv("NETWORK_MODE", "host")
	if got := Load().DataDir; got != "./data" {
		t.Fatalf("host data dir = %q, want ./data", got)
	}
	t.Setenv("NETWORK_MODE", "container")
	if got := Load().DataDir; got != "/data/conduitvpn" {
		t.Fatalf("container data dir = %q, want /data/conduitvpn", got)
	}
	t.Setenv("CONDUIT_DATA_DIR", "/tmp/conduitvpn-custom")
	if got := Load().DataDir; got != "/tmp/conduitvpn-custom" {
		t.Fatalf("explicit data dir = %q", got)
	}
}

func TestNodeHistoryTTLConfig(t *testing.T) {
	t.Setenv("NODE_HISTORY_TTL_SECONDS", "")
	if got := Load().NodeHistoryTTL; got != DefaultNodeHistoryTTL {
		t.Fatalf("default NodeHistoryTTL = %v, want %v", got, DefaultNodeHistoryTTL)
	}
	t.Setenv("NODE_HISTORY_TTL_SECONDS", "3600")
	if got := Load().NodeHistoryTTL; got != time.Hour {
		t.Fatalf("custom NodeHistoryTTL = %v, want 1h", got)
	}
	t.Setenv("NODE_HISTORY_TTL_SECONDS", "0")
	if got := Load().NodeHistoryTTL; got >= 0 {
		t.Fatalf("disabled NodeHistoryTTL = %v, want < 0", got)
	}
	t.Setenv("NODE_HISTORY_TTL_SECONDS", "10000000000")
	if got := Load().NodeHistoryTTL; got != maxDuration {
		t.Fatalf("overflow NodeHistoryTTL = %v, want %v", got, maxDuration)
	}
}

func TestBuiltinMirrorsConfig(t *testing.T) {
	t.Setenv("VPNGATE_BUILTIN_MIRRORS", "")
	if !Load().BuiltinMirrors {
		t.Fatal("BuiltinMirrors should default to true")
	}
	for _, off := range []string{"0", "false", "FALSE", "off", "no"} {
		t.Setenv("VPNGATE_BUILTIN_MIRRORS", off)
		if Load().BuiltinMirrors {
			t.Fatalf("VPNGATE_BUILTIN_MIRRORS=%q should disable BuiltinMirrors", off)
		}
	}
	for _, on := range []string{"1", "true", "YES", "on", "invalid"} {
		t.Setenv("VPNGATE_BUILTIN_MIRRORS", on)
		if !Load().BuiltinMirrors {
			t.Fatalf("VPNGATE_BUILTIN_MIRRORS=%q should enable BuiltinMirrors", on)
		}
	}
}

func TestFastConnectDefaultsAndEnvOverrides(t *testing.T) {
	for _, key := range []string{
		"CONNECT_TIMEOUT_SECONDS",
		"CONNECT_CONCURRENCY",
		"WARM_STANDBY",
		"PROBE_SETTLE_SECONDS",
		"PROBE_TIMEOUT_SECONDS",
		"INITIAL_PROBE_TRIES",
		"BENCH_TIMEOUT_SECONDS",
	} {
		t.Setenv(key, "")
	}
	cfg := Load()
	if cfg.ConnectTimeout != 15*time.Second {
		t.Fatalf("ConnectTimeout = %v, want 15s", cfg.ConnectTimeout)
	}
	if cfg.ConnectConcurrency != 4 {
		t.Fatalf("ConnectConcurrency = %d, want 4", cfg.ConnectConcurrency)
	}
	if !cfg.WarmStandby {
		t.Fatal("WarmStandby should default to true")
	}
	if cfg.ProbeSettle != 0 {
		t.Fatalf("ProbeSettle = %v, want 0", cfg.ProbeSettle)
	}
	if cfg.ProbeTimeout != 4*time.Second {
		t.Fatalf("ProbeTimeout = %v, want 4s", cfg.ProbeTimeout)
	}
	if cfg.InitialProbeTries != 2 {
		t.Fatalf("InitialProbeTries = %d, want 2", cfg.InitialProbeTries)
	}
	if cfg.BenchTimeout != 4*time.Second {
		t.Fatalf("BenchTimeout = %v, want 4s", cfg.BenchTimeout)
	}

	t.Setenv("CONNECT_CONCURRENCY", "99")
	if got := Load().ConnectConcurrency; got != 12 {
		t.Fatalf("clamped high ConnectConcurrency = %d, want 12", got)
	}
	t.Setenv("CONNECT_CONCURRENCY", "0")
	if got := Load().ConnectConcurrency; got != 1 {
		t.Fatalf("clamped low ConnectConcurrency = %d, want 1", got)
	}
	t.Setenv("WARM_STANDBY", "false")
	if Load().WarmStandby {
		t.Fatal("WARM_STANDBY=false should disable WarmStandby")
	}
}

func TestParseProxyValue(t *testing.T) {
	cases := []struct {
		name       string
		val        string
		forcedType string
		wantType   string
		wantAddr   string
		wantUser   string
		wantPass   string
	}{
		{"bare host:port", "127.0.0.1:7890", "", "http", "127.0.0.1:7890", "", ""},
		{"bare host", "proxy.local", "", "http", "proxy.local:10808", "", ""},
		{"socks url", "socks5://u:p@1.2.3.4:1080", "", "socks5", "1.2.3.4:1080", "u", "p"},
		{"socks url no port", "socks5://1.2.3.4", "", "socks5", "1.2.3.4:10808", "", ""},
		{"http url", "http://5.6.7.8:3128", "", "http", "5.6.7.8:3128", "", ""},
		{"forced socks", "proxy.local:1080", "socks5", "socks5", "proxy.local:1080", "", ""},
		{"forced http overrides url scheme", "socks5://1.2.3.4:1", "http", "http", "1.2.3.4:1", "", ""},
		{"empty", "", "", "", "", "", ""},
	}
	for _, c := range cases {
		p, ok := parseProxyValue(c.val, c.forcedType)
		if c.wantAddr == "" {
			if ok {
				t.Errorf("%s: expected parse to fail, got %+v", c.name, p)
			}
			continue
		}
		if !ok {
			t.Errorf("%s: parse failed", c.name)
			continue
		}
		if p.Type != c.wantType || p.Addr != c.wantAddr || p.User != c.wantUser || p.Pass != c.wantPass {
			t.Errorf("%s: got %+v, want type=%s addr=%s user=%s pass=%s",
				c.name, p, c.wantType, c.wantAddr, c.wantUser, c.wantPass)
		}
	}
}

func TestParseUpstreamProxyPrecedence(t *testing.T) {
	t.Setenv("OPENVPN_UPSTREAM_SOCKS", "")
	t.Setenv("OPENVPN_UPSTREAM_HTTP", "")
	t.Setenv("http_proxy", "")

	t.Setenv("OPENVPN_UPSTREAM_SOCKS", "socks5://1.2.3.4:1080")
	p := parseUpstreamProxy()
	if p == nil || p.Type != "socks5" || p.Addr != "1.2.3.4:1080" {
		t.Fatalf("socks env not parsed: %+v", p)
	}

	// explicit socks should win over HTTP_PROXY
	t.Setenv("http_proxy", "http://9.9.9.9:3128")
	p = parseUpstreamProxy()
	if p == nil || p.Type != "socks5" {
		t.Fatalf("precedence broken, got %+v", p)
	}

	// fall back to HTTP_PROXY when no explicit upstream
	t.Setenv("OPENVPN_UPSTREAM_SOCKS", "")
	t.Setenv("OPENVPN_UPSTREAM_HTTP", "")
	p = parseUpstreamProxy()
	if p == nil || p.Type != "http" || p.Addr != "9.9.9.9:3128" {
		t.Fatalf("http_proxy fallback failed: %+v", p)
	}

	// explicit user/pass env for bare values
	t.Setenv("OPENVPN_UPSTREAM_HTTP", "1.2.3.4:7890")
	t.Setenv("OPENVPN_UPSTREAM_USER", "alice")
	t.Setenv("OPENVPN_UPSTREAM_PASS", "s3cret")
	p = parseUpstreamProxy()
	if p == nil || p.User != "alice" || p.Pass != "s3cret" {
		t.Fatalf("auth env not applied: %+v", p)
	}

	// nothing set → nil
	t.Setenv("OPENVPN_UPSTREAM_HTTP", "")
	t.Setenv("OPENVPN_UPSTREAM_USER", "")
	t.Setenv("http_proxy", "")
	if p := parseUpstreamProxy(); p != nil {
		t.Fatalf("expected nil proxy, got %+v", p)
	}
}

func TestParseUpstreamProxyBOIgnored(t *testing.T) {
	// BO_* vars must NOT be picked up — an HTTP proxy goes through the
	// standard http_proxy/HTTP_PROXY vars instead.
	t.Setenv("OPENVPN_UPSTREAM_SOCKS", "")
	t.Setenv("OPENVPN_UPSTREAM_HTTP", "")
	t.Setenv("BO_HTTP_PROXY", "http://10.0.0.5:810")
	t.Setenv("BO_USER", "bob")
	t.Setenv("BO_PASSWORD", "s3cret")
	if p := parseUpstreamProxy(); p != nil {
		t.Fatalf("BO_* should be ignored, got %+v", p)
	}

	// the same proxy expressed via standard vars (credentials in URL)
	t.Setenv("http_proxy", "http://bob:s3cret@10.0.0.5:810")
	p := parseUpstreamProxy()
	if p == nil || p.Type != "http" || p.Addr != "10.0.0.5:810" || p.User != "bob" || p.Pass != "s3cret" {
		t.Fatalf("http_proxy with creds failed: %+v", p)
	}
}
