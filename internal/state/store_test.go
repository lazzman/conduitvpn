package state

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"conduitvpn/internal/purity"
)

func TestVPNGateSourcesRoundTripAndPermissions(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	sources := []string{"http://one.example", "https://source-password@two.example:8443"}
	if err := s.SaveVPNGateSources(VPNGateSources{Mirrors: sources}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadVPNGateSources()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Mirrors) != len(sources) || got.Mirrors[0] != sources[0] || got.Mirrors[1] != sources[1] {
		t.Fatalf("sources = %#v, want %#v", got.Mirrors, sources)
	}
	info, err := os.Stat(s.VPNGateSourcesPath())
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("sources mode = %o, want 600", got)
	}

	// A fresh Store instance reads the same persisted configuration.
	restarted, err := NewStore(dir).LoadVPNGateSources()
	if err != nil || len(restarted.Mirrors) != 2 {
		t.Fatalf("restarted sources = %#v, err=%v", restarted, err)
	}
}

func TestVPNGateSourcesEmptyListIsStableJSONArray(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.SaveVPNGateSources(VPNGateSources{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.VPNGateSourcesPath())
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["mirrors"]) != "[]" {
		t.Fatalf("persisted mirrors = %s, want []", raw["mirrors"])
	}
	got, err := s.LoadVPNGateSources()
	if err != nil || got.Mirrors == nil {
		t.Fatalf("loaded empty mirrors = %#v, err=%v; want non-nil empty slice", got.Mirrors, err)
	}
}

func TestEnsureAuthGeneratesCreds(t *testing.T) {
	s := NewStore(t.TempDir())
	u, p, err := s.EnsureAuth()
	if err != nil {
		t.Fatal(err)
	}
	if len(u) != 12 || len(p) != 16 {
		t.Fatalf("cred length: user=%d pass=%d", len(u), len(p))
	}
	// second call: stable, no regeneration
	u2, p2, err := s.EnsureAuth()
	if err != nil {
		t.Fatal(err)
	}
	if u2 != "" || p2 != "" {
		t.Fatalf("should not regenerate: %q %q", u2, p2)
	}
	auth, _ := s.LoadAuth()
	if auth.Username != u || auth.Password != "" || !auth.VerifyPassword(p) {
		t.Fatalf("persisted creds mismatch")
	}
	if len(auth.SecretPath) != 24 {
		t.Fatalf("secret path length: %d", len(auth.SecretPath))
	}
}

func TestEnsureAuthWithDefaults(t *testing.T) {
	s := NewStore(t.TempDir())
	u, p, err := s.EnsureAuthWithDefaults("admin", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if u != "admin" || p != "demo" {
		t.Fatalf("generated credentials = %q/%q", u, p)
	}
	_, _, err = s.EnsureAuthWithDefaults("other", "other")
	if err != nil {
		t.Fatal(err)
	}
	auth, err := s.LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	if auth.Username != "admin" || auth.Password != "" || !auth.VerifyPassword("demo") {
		t.Fatalf("existing credentials were overwritten: %+v", auth)
	}
}

func TestLegacyAuthMigratesWithoutChangingPassword(t *testing.T) {
	s := NewStore(t.TempDir())
	legacy := UIAuth{SecretPath: "0123456789abcdef01234567", Username: "admin", Password: "correct horse battery staple"}
	if err := writeJSON(s.AuthPath(), legacy); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureAuthConfigured("", "", false); err != nil {
		t.Fatal(err)
	}
	auth, err := s.LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	if auth.Password != "" || !auth.VerifyPassword("correct horse battery staple") {
		t.Fatalf("legacy credential was not migrated: %+v", auth)
	}
}

func TestPBKDF2SHA256RFCVector(t *testing.T) {
	got := hex.EncodeToString(pbkdf2SHA256([]byte("password"), []byte("salt"), 1, 32))
	const want = "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"
	if got != want {
		t.Fatalf("PBKDF2 result = %s, want %s", got, want)
	}
}

func TestStateFilesArePrivate(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.SaveRoute(Route{Mode: "auto"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.RoutePath())
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("route mode = %o, want 600", got)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("data dir mode = %o, want 700", got)
	}
}

func TestSecureDirRepairsExistingPermissions(t *testing.T) {
	dir := t.TempDir()
	nested := dir + "/nested"
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	path := nested + "/old.json"
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SecureDir(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file permission = %v, err = %v", info.Mode(), err)
	}
	info, err = os.Stat(nested)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory permission = %v, err = %v", info.Mode(), err)
	}
}

func TestEnsureStartupTemplate(t *testing.T) {
	dir := t.TempDir()
	if err := SecureDir(dir); err != nil {
		t.Fatal(err)
	}
	created, err := EnsureStartupTemplate(dir)
	if err != nil || !created {
		t.Fatalf("template created=%v err=%v", created, err)
	}
	path := dir + "/" + startupTemplateName
	contents, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(contents), "NETWORK_MODE=host") {
		t.Fatalf("template contents=%q err=%v", contents, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("template permissions=%v err=%v", info.Mode(), err)
	}
	created, err = EnsureStartupTemplate(dir)
	if err != nil || created {
		t.Fatalf("existing template created=%v err=%v", created, err)
	}
}

func TestRandomCredShape(t *testing.T) {
	for i := 0; i < 50; i++ {
		c := randomCred(12)
		hasLower, hasUpper, hasDigit := false, false, false
		for _, r := range c {
			if r >= 'a' && r <= 'z' {
				hasLower = true
			}
			if r >= 'A' && r <= 'Z' {
				hasUpper = true
			}
			if r >= '0' && r <= '9' {
				hasDigit = true
			}
		}
		if !hasLower || !hasUpper || !hasDigit {
			t.Fatalf("bad cred %q", c)
		}
	}
}

func TestPurityCacheRoundTrip(t *testing.T) {
	s := NewStore(t.TempDir())
	got, err := s.LoadPurity()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing file should be empty: %v %#v", err, got)
	}
	want := map[string]purity.Record{
		"1.2.3.4": {Source: "isp", Country: "CN", Postal: "230000"},
		"8.8.8.8": {Source: "hosting", Hosting: true, Attrs: []string{"hosting"}},
	}
	if err := s.SavePurity(want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.PurityPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("purity file perm=%v err=%v", info.Mode(), err)
	}
	got, err = s.LoadPurity()
	if err != nil {
		t.Fatal(err)
	}
	if got["1.2.3.4"].Source != "isp" || got["1.2.3.4"].Postal != "230000" {
		t.Fatalf("got %#v", got)
	}
	if !got["8.8.8.8"].Hosting {
		t.Fatalf("hosting not round-tripped: %#v", got["8.8.8.8"])
	}
}

func TestPurityCacheCorruptFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := os.WriteFile(s.PurityPath(), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadPurity()
	if err == nil {
		t.Fatal("expected corrupt error")
	}
	if got == nil {
		t.Fatal("corrupt load should still return a map")
	}
}

func TestRouteGroupsRoundTripAndPermissions(t *testing.T) {
	s := NewStore(t.TempDir())
	want := []RouteGroup{
		{ID: DefaultRouteGroupID, Name: "Default", Mode: "auto", Enabled: true},
		{ID: "jp", Name: "Japan", Mode: "country", Country: "JP", Enabled: true},
		{ID: "us-fixed", Name: "US Fixed", Mode: "fixed", Node: "vpn-us-01", Enabled: false},
	}
	if err := s.SaveRouteGroups(want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.RouteGroupsPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("route_groups mode = %v, err = %v", info.Mode(), err)
	}
	got, err := s.LoadRouteGroups()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("len(groups) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("group[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRouteGroupsEmptyListIsStableJSONArray(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.SaveRouteGroups(nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.RouteGroupsPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "[]" {
		t.Fatalf("empty route_groups = %q, want []", string(data))
	}
}

func TestInboundsRoundTripAndPermissions(t *testing.T) {
	s := NewStore(t.TempDir())
	want := []Inbound{
		{
			ID:           "default-mixed",
			Name:         "Default HTTP/SOCKS5",
			Protocol:     "mixed",
			Enabled:      true,
			Listen:       "127.0.0.1",
			Port:         7928,
			RouteGroupID: DefaultRouteGroupID,
		},
		{
			ID:           "vless-jp",
			Name:         "Japan VLESS WS",
			Protocol:     "vless",
			Enabled:      true,
			Listen:       "0.0.0.0",
			Port:         8443,
			RouteGroupID: "jp",
			UUID:         "11111111-2222-4333-8444-555555555555",
			Transport:    "ws",
			WSPath:       "/ws",
			WSHost:       "cdn.example.com",
			TLS:          true,
			ServerName:   "cdn.example.com",
		},
		{
			ID:           "vmess-us",
			Name:         "US VMess TCP",
			Protocol:     "vmess",
			Enabled:      false,
			Listen:       "0.0.0.0",
			Port:         10086,
			RouteGroupID: "us",
			UUID:         "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
			Transport:    "tcp",
			TLS:          false,
		},
	}
	if err := s.SaveInbounds(want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.InboundsPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("inbounds mode = %v, err = %v", info.Mode(), err)
	}
	got, err := s.LoadInbounds()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("len(inbounds) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("inbound[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestInboundsEmptyListIsStableJSONArray(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.SaveInbounds(nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.InboundsPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "[]" {
		t.Fatalf("empty inbounds = %q, want []", string(data))
	}
}

func TestBlacklistEntrySourceAndIsManual(t *testing.T) {
	cases := []struct {
		name  string
		entry BlacklistEntry
		want  bool
	}{
		{name: "explicit manual with custom reason", entry: BlacklistEntry{Reason: "captcha", Source: BlacklistSourceManual}, want: true},
		{name: "explicit auto", entry: BlacklistEntry{Reason: "manual", Source: BlacklistSourceAuto}, want: false},
		{name: "legacy manual reason without source", entry: BlacklistEntry{Reason: "manual"}, want: true},
		{name: "legacy custom manual reason without source", entry: BlacklistEntry{Reason: "captcha"}, want: true},
		{name: "legacy empty reason without source", entry: BlacklistEntry{Reason: ""}, want: true},
		{name: "legacy auto reason without source", entry: BlacklistEntry{Reason: "handshake timeout after 40s"}, want: false},
		{name: "legacy auto probe reason without source", entry: BlacklistEntry{Reason: "initial probe degraded: timeout"}, want: false},
	}
	for _, tc := range cases {
		if got := tc.entry.IsManual(); got != tc.want {
			t.Fatalf("%s: IsManual() = %v, want %v", tc.name, got, tc.want)
		}
	}

	store := NewStore(t.TempDir())
	want := map[string]BlacklistEntry{
		"vpn-manual": {Reason: "captcha", MarkedAt: "2026-12-23T00:00:00Z", Source: BlacklistSourceManual},
		"vpn-auto":   {Reason: "handshake timeout", MarkedAt: "2026-12-23T00:01:00Z", Source: BlacklistSourceAuto},
	}
	if err := store.SaveBlacklist(want); err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadBlacklist()
	if err != nil {
		t.Fatal(err)
	}
	if !got["vpn-manual"].IsManual() || got["vpn-manual"].Source != BlacklistSourceManual {
		t.Fatalf("manual entry mismatch: %+v", got["vpn-manual"])
	}
	if got["vpn-auto"].IsManual() || got["vpn-auto"].Source != BlacklistSourceAuto {
		t.Fatalf("auto entry mismatch: %+v", got["vpn-auto"])
	}
}
