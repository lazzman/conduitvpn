package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"conduitvpn/internal/config"
	"conduitvpn/internal/inbound"
	"conduitvpn/internal/manager"
	"conduitvpn/internal/node"
	"conduitvpn/internal/purity"
	"conduitvpn/internal/state"
	"conduitvpn/internal/vpngate"
)

func TestStaticAssetVersionStable(t *testing.T) {
	fsys := fstest.MapFS{
		"static/index.html":                 &fstest.MapFile{Data: []byte("index")},
		"static/login.html":                 &fstest.MapFile{Data: []byte("login")},
		"static/styles.css":                 &fstest.MapFile{Data: []byte("styles")},
		"static/i18n.js":                    &fstest.MapFile{Data: []byte("i18n script")},
		"static/theme.js":                   &fstest.MapFile{Data: []byte("theme script")},
		"static/qr.js":                      &fstest.MapFile{Data: []byte("qr script")},
		"static/app.js":                     &fstest.MapFile{Data: []byte("app")},
		"static/login.js":                   &fstest.MapFile{Data: []byte("login script")},
		"static/brand-mark.png":             &fstest.MapFile{Data: []byte("brand mark")},
		"static/favicon.ico":                &fstest.MapFile{Data: []byte("favicon")},
		"static/favicon-16x16.png":          &fstest.MapFile{Data: []byte("favicon 16")},
		"static/favicon-32x32.png":          &fstest.MapFile{Data: []byte("favicon 32")},
		"static/apple-touch-icon.png":       &fstest.MapFile{Data: []byte("apple icon")},
		"static/android-chrome-192x192.png": &fstest.MapFile{Data: []byte("android 192")},
		"static/android-chrome-512x512.png": &fstest.MapFile{Data: []byte("android 512")},
		"static/site.webmanifest":           &fstest.MapFile{Data: []byte("manifest")},
	}

	first := staticAssetVersion(fsys)
	second := staticAssetVersion(fsys)
	if first != second {
		t.Fatalf("same assets produced different versions: %q != %q", first, second)
	}
	if len(first) != 16 {
		t.Fatalf("expected 8-byte hex version, got %q", first)
	}
}

func TestStaticAssetVersionChangesWithContent(t *testing.T) {
	fsys := fstest.MapFS{
		"static/index.html":                 &fstest.MapFile{Data: []byte("index")},
		"static/login.html":                 &fstest.MapFile{Data: []byte("login")},
		"static/styles.css":                 &fstest.MapFile{Data: []byte("styles")},
		"static/i18n.js":                    &fstest.MapFile{Data: []byte("i18n script")},
		"static/theme.js":                   &fstest.MapFile{Data: []byte("theme script")},
		"static/qr.js":                      &fstest.MapFile{Data: []byte("qr script")},
		"static/app.js":                     &fstest.MapFile{Data: []byte("app")},
		"static/login.js":                   &fstest.MapFile{Data: []byte("login script")},
		"static/brand-mark.png":             &fstest.MapFile{Data: []byte("brand mark")},
		"static/favicon.ico":                &fstest.MapFile{Data: []byte("favicon")},
		"static/favicon-16x16.png":          &fstest.MapFile{Data: []byte("favicon 16")},
		"static/favicon-32x32.png":          &fstest.MapFile{Data: []byte("favicon 32")},
		"static/apple-touch-icon.png":       &fstest.MapFile{Data: []byte("apple icon")},
		"static/android-chrome-192x192.png": &fstest.MapFile{Data: []byte("android 192")},
		"static/android-chrome-512x512.png": &fstest.MapFile{Data: []byte("android 512")},
		"static/site.webmanifest":           &fstest.MapFile{Data: []byte("manifest")},
	}

	for _, name := range versionedAssets {
		before := staticAssetVersion(fsys)
		fsys[name] = &fstest.MapFile{Data: append(fsys[name].Data, 'x')}
		after := staticAssetVersion(fsys)
		if before == after {
			t.Fatalf("changing %s did not change asset version: %q", name, before)
		}
	}
}

func TestEmbeddedBrandAssets(t *testing.T) {
	for _, name := range []string{
		"static/brand-mark.png",
		"static/favicon.ico",
		"static/favicon-16x16.png",
		"static/favicon-32x32.png",
		"static/apple-touch-icon.png",
		"static/android-chrome-192x192.png",
		"static/android-chrome-512x512.png",
		"static/site.webmanifest",
	} {
		if _, err := staticFS.ReadFile(name); err != nil {
			t.Errorf("read embedded asset %s: %v", name, err)
		}
	}

	for _, name := range []string{"static/index.html", "static/login.html"} {
		page, err := staticFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`./brand-mark.png?v=__VER__`,
			`./favicon.ico?v=__VER__`,
			`./favicon-16x16.png?v=__VER__`,
			`./favicon-32x32.png?v=__VER__`,
			`./apple-touch-icon.png?v=__VER__`,
			`./site.webmanifest?v=__VER__`,
		} {
			if !strings.Contains(string(page), want) {
				t.Errorf("%s is missing %q", name, want)
			}
		}
	}
}

func TestEmbeddedI18nUI(t *testing.T) {
	for _, name := range []string{"static/index.html", "static/login.html"} {
		page, err := staticFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`src="./i18n.js?v=__VER__"`, "data-language-control", "data-language-menu", "data-i18n"} {
			if !strings.Contains(string(page), want) {
				t.Errorf("%s is missing %q", name, want)
			}
		}
	}
	data, err := staticFS.ReadFile("static/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"zh-CN", "zh-TW", "navigator.languages", "Intl.DisplayNames", "conduit-language",
		"中国香港", "中国澳门", "中国台湾",
		"中國香港", "中國澳門", "中國台灣",
		"Hong Kong, China", "Macao, China", "Taiwan, China",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("i18n.js is missing %q", want)
		}
	}
}

func TestEmbeddedScriptsDoNotUseHTMLInjection(t *testing.T) {
	for _, name := range []string{"static/i18n.js", "static/theme.js", "static/qr.js", "static/app.js", "static/login.js"} {
		data, err := staticFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "innerHTML") || strings.Contains(string(data), "insertAdjacentHTML") {
			t.Fatalf("%s contains an HTML injection API", name)
		}
	}
}

func TestEmbeddedLoginThemeUI(t *testing.T) {
	login, err := staticFS.ReadFile("static/login.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(login)
	for _, want := range []string{
		`src="./theme.js?v=__VER__"`,
		`data-theme-control`,
		`data-theme-button`,
		`data-theme-menu`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("login.html is missing %q", want)
		}
	}
	if strings.Contains(page, "<script>\n") {
		t.Fatal("login.html contains an inline script blocked by CSP")
	}
}

func TestDemoRootRedirectsToSecretPath(t *testing.T) {
	s := testServer(t, true)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.handleAll(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("demo root status = %d, want %d", w.Code, http.StatusFound)
	}
	if want := "/" + s.SecretPath() + "/"; w.Header().Get("Location") != want {
		t.Fatalf("demo redirect = %q, want %q", w.Header().Get("Location"), want)
	}
}

func TestProductionRootRemainsNotFound(t *testing.T) {
	s := testServer(t, false)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.handleAll(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("production root status = %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestUnauthenticatedBrandAssetsLoadFromSecretPath(t *testing.T) {
	s := testServer(t, false)
	for _, name := range []string{
		"brand-mark.png",
		"favicon.ico",
		"favicon-16x16.png",
		"favicon-32x32.png",
		"apple-touch-icon.png",
		"android-chrome-192x192.png",
		"android-chrome-512x512.png",
		"site.webmanifest",
	} {
		r := httptest.NewRequest(http.MethodGet, "/"+s.SecretPath()+"/"+name, nil)
		w := httptest.NewRecorder()
		s.handleAll(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want %d", name, w.Code, http.StatusOK)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", name, got)
		}
		if name == "site.webmanifest" && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/manifest+json") {
			t.Errorf("GET %s Content-Type = %q, want application/manifest+json", name, w.Header().Get("Content-Type"))
		}
	}
}

func TestDemoLoginShowsCredentialsOnlyInDemo(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	demo := httptest.NewRecorder()
	serveLogin(demo, request, true)
	if !strings.Contains(demo.Body.String(), "Demo account: admin") {
		t.Fatal("demo login is missing credential hint")
	}

	production := httptest.NewRecorder()
	serveLogin(production, request, false)
	if strings.Contains(production.Body.String(), "Demo account: admin") {
		t.Fatal("production login leaked demo credential hint")
	}
}

func TestLoginUsesPrivateHashedCredentialsAndStrictCookie(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	password := "0123456789abcdef"
	if err := store.EnsureAuthConfigured("admin", password, false); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir}
	s := New(cfg, store, manager.New(cfg))
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"username":"admin","password":"0123456789abcdef"}`))
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	s.apiLogin(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].MaxAge != int(sessionTTL.Seconds()) {
		t.Fatalf("unexpected session cookie: %+v", cookies)
	}
}

func TestAPIErrorsHaveStableCodes(t *testing.T) {
	s := testServer(t, false)
	w := httptest.NewRecorder()
	s.apiLogin(w, httptest.NewRequest(http.MethodGet, "/api/login", nil))
	if w.Code != http.StatusMethodNotAllowed || !strings.Contains(w.Body.String(), `"code":"method_not_allowed"`) {
		t.Fatalf("login method error = %d %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	s.apiRoute(w, httptest.NewRequest(http.MethodPut, "/api/route", bytes.NewBufferString(`{"mode":"invalid"}`)))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"route_invalid"`) {
		t.Fatalf("route error = %d %s", w.Code, w.Body.String())
	}
}

func TestSecurityHeadersAreSet(t *testing.T) {
	s := testServer(t, false)
	r := httptest.NewRequest(http.MethodGet, "/"+s.SecretPath()+"/", nil)
	w := httptest.NewRecorder()
	s.handleAll(w, r)
	if got := w.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("CSP header is missing")
	}
	if got := w.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q", got)
	}
}

func TestBlacklistActionAPIs(t *testing.T) {
	s := testServer(t, false)

	get := httptest.NewRecorder()
	s.apiTestBlacklist(get, httptest.NewRequest(http.MethodGet, "/api/actions/test-blacklist", nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"running"`) {
		t.Fatalf("GET test-blacklist = %d %s", get.Code, get.Body.String())
	}

	post := httptest.NewRecorder()
	s.apiTestBlacklist(post, httptest.NewRequest(http.MethodPost, "/api/actions/test-blacklist", nil))
	if post.Code != http.StatusAccepted {
		t.Fatalf("POST test-blacklist = %d %s", post.Code, post.Body.String())
	}

	badMethod := httptest.NewRecorder()
	s.apiTestBlacklist(badMethod, httptest.NewRequest(http.MethodPut, "/api/actions/test-blacklist", nil))
	if badMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT test-blacklist = %d", badMethod.Code)
	}

	restoreServer := testServer(t, false)
	restore := httptest.NewRecorder()
	restoreServer.apiRestoreAvailableBlacklist(restore, httptest.NewRequest(http.MethodPost, "/api/actions/restore-available-blacklist", nil))
	if restore.Code != http.StatusOK || !strings.Contains(restore.Body.String(), `"restored":0`) {
		t.Fatalf("POST restore blacklist = %d %s", restore.Code, restore.Body.String())
	}
}

func TestEmbeddedBlacklistManagerUI(t *testing.T) {
	page, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"btn-blacklist", "blacklist-dialog", "btn-blacklist-test", "btn-blacklist-restore"} {
		if !strings.Contains(string(page), selector) {
			t.Fatalf("index.html missing %q", selector)
		}
	}
}

func TestVPNGateSourcesAPIGetPutAndClear(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	if _, _, err := store.EnsureAuth(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, Demo: true, APIURL: "https://official.example/api/iphone/"}
	mgr := manager.NewDemo(cfg)
	s := New(cfg, store, mgr)

	get := httptest.NewRecorder()
	s.apiVPNGateSources(get, httptest.NewRequest(http.MethodGet, "/api/vpngate-sources", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", get.Code, get.Body.String())
	}
	var initial manager.VPNGateSourceStatus
	if err := json.Unmarshal(get.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.OfficialURL != cfg.APIURL || initial.Mirrors == nil || initial.Attempts == nil {
		t.Fatalf("initial source status = %+v", initial)
	}

	putBody := `{"text":"http://EXAMPLE.com/cn/ (Japan)\nhttps://example.com:443/api/iphone/\nexample.net:8080"}`
	put := httptest.NewRecorder()
	s.apiVPNGateSources(put, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", bytes.NewBufferString(putBody)))
	if put.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", put.Code, put.Body.String())
	}
	var saved map[string]any
	if err := json.Unmarshal(put.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved["ok"] != true {
		t.Fatalf("PUT response = %#v", saved)
	}
	mirrors, ok := saved["mirrors"].([]any)
	if !ok || len(mirrors) != 2 || mirrors[0] != "http://example.com" || mirrors[1] != "https://example.com" {
		t.Fatalf("normalized mirrors = %#v", saved["mirrors"])
	}
	if issues, ok := saved["issues"].([]any); !ok || len(issues) == 0 {
		t.Fatalf("expected bare-address issue, response = %#v", saved)
	}

	clear := httptest.NewRecorder()
	s.apiVPNGateSources(clear, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", bytes.NewBufferString(`{"text":""}`)))
	if clear.Code != http.StatusOK || !strings.Contains(clear.Body.String(), `"mirrors":[]`) {
		t.Fatalf("clear response = %d %s", clear.Code, clear.Body.String())
	}
	loaded, err := store.LoadVPNGateSources()
	if err != nil || loaded.Mirrors == nil || len(loaded.Mirrors) != 0 {
		t.Fatalf("persisted clear = %#v, err=%v", loaded, err)
	}
}

func TestVPNGateSourcesAPIRedactsMirrorCredentialsAndPreservesThem(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	if _, _, err := store.EnsureAuth(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, Demo: true}
	mgr := manager.NewDemo(cfg)
	s := New(cfg, store, mgr)

	const password = "mirror-password"
	const authenticated = "https://mirror-password@secure.example/cn/"
	put := httptest.NewRecorder()
	s.apiVPNGateSources(put, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", strings.NewReader(fmt.Sprintf(`{"text":%q}`, authenticated))))
	if put.Code != http.StatusOK {
		t.Fatalf("authenticated PUT = %d %s", put.Code, put.Body.String())
	}
	if strings.Contains(put.Body.String(), password) {
		t.Fatalf("PUT response leaked mirror password: %s", put.Body.String())
	}
	var response struct {
		Mirrors []string `json:"mirrors"`
	}
	if err := json.Unmarshal(put.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Mirrors) != 1 || response.Mirrors[0] != "https://secure.example" {
		t.Fatalf("public mirrors = %#v", response.Mirrors)
	}
	persisted, err := store.LoadVPNGateSources()
	if err != nil || len(persisted.Mirrors) != 1 || persisted.Mirrors[0] != "https://mirror-password@secure.example" {
		t.Fatalf("stored mirrors = %#v, err=%v", persisted.Mirrors, err)
	}

	get := httptest.NewRecorder()
	s.apiVPNGateSources(get, httptest.NewRequest(http.MethodGet, "/api/vpngate-sources", nil))
	if get.Code != http.StatusOK || strings.Contains(get.Body.String(), password) {
		t.Fatalf("GET response leaked mirror password: %d %s", get.Code, get.Body.String())
	}

	// The browser receives the redacted value, so saving it unchanged must not
	// remove the persisted credential.
	resave := httptest.NewRecorder()
	s.apiVPNGateSources(resave, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", strings.NewReader(`{"text":"https://secure.example"}`)))
	if resave.Code != http.StatusOK {
		t.Fatalf("redacted resave = %d %s", resave.Code, resave.Body.String())
	}
	persisted, err = store.LoadVPNGateSources()
	if err != nil || len(persisted.Mirrors) != 1 || persisted.Mirrors[0] != "https://mirror-password@secure.example" {
		t.Fatalf("redacted resave lost credential: %#v, err=%v", persisted.Mirrors, err)
	}
}

func TestVPNGateSourcesAPIErrorsPreserveOldConfig(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	if _, _, err := store.EnsureAuth(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, Demo: true}
	mgr := manager.NewDemo(cfg)
	if _, err := mgr.SetVPNGateMirrors(nil, "http://old.example"); err != nil {
		t.Fatal(err)
	}
	s := New(cfg, store, mgr)

	bad := httptest.NewRecorder()
	s.apiVPNGateSources(bad, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", bytes.NewBufferString(`{"text":"not-a-url"}`)))
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), `"code":"sources_invalid"`) {
		t.Fatalf("invalid PUT = %d %s", bad.Code, bad.Body.String())
	}
	missing := httptest.NewRecorder()
	s.apiVPNGateSources(missing, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", bytes.NewBufferString(`{}`)))
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), `"code":"sources_invalid"`) {
		t.Fatalf("missing text PUT = %d %s", missing.Code, missing.Body.String())
	}
	status := mgr.VPNGateSourceStatus()
	if len(status.Mirrors) != 1 || status.Mirrors[0] != "http://old.example" {
		t.Fatalf("old config was changed: %+v", status)
	}

	var b strings.Builder
	for i := 0; i < vpngate.MaxMirrorCount+1; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "http://mirror-%d.example", i)
	}
	tooMany := httptest.NewRecorder()
	s.apiVPNGateSources(tooMany, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", strings.NewReader(fmt.Sprintf(`{"text":%q}`, b.String()))))
	if tooMany.Code != http.StatusBadRequest || !strings.Contains(tooMany.Body.String(), `"code":"sources_too_large"`) {
		t.Fatalf("too many mirrors = %d %s", tooMany.Code, tooMany.Body.String())
	}

	method := httptest.NewRecorder()
	s.apiVPNGateSources(method, httptest.NewRequest(http.MethodPost, "/api/vpngate-sources", nil))
	if method.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, body = %s", method.Code, method.Body.String())
	}

	largeBody := strings.NewReader(`{"text":"` + strings.Repeat("x", 150000) + `"}`)
	tooLarge := httptest.NewRecorder()
	s.apiVPNGateSources(tooLarge, httptest.NewRequest(http.MethodPut, "/api/vpngate-sources", largeBody))
	if tooLarge.Code != http.StatusBadRequest || !strings.Contains(tooLarge.Body.String(), `"code":"sources_too_large"`) {
		t.Fatalf("oversized request = %d %s", tooLarge.Code, tooLarge.Body.String())
	}
}

func TestEmbeddedVPNGateSourcesUI(t *testing.T) {
	page, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	for _, want := range []string{"btn-sources", "sources-dialog", "sources-text", "data-i18n=\"sources.title\"", "data-i18n=\"sources.authHint\"", "data-i18n-placeholder=\"sources.placeholder\""} {
		if !strings.Contains(text, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"normalizePastedURLs", "api/vpngate-sources", "clipboardData", "const userinfo", "url.username"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	i18n, err := staticFS.ReadFile("static/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sources.authHint", "https://<password>@host"} {
		if !strings.Contains(string(i18n), want) {
			t.Errorf("i18n.js missing %q", want)
		}
	}
}

func TestAPINodesStripsOpenVPNConfig(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	nodes := []*node.Node{
		{HostName: "safe-node", IP: "8.8.8.8", ConfigText: "<key>private material</key>"},
		nil,
	}
	if err := store.SaveNodes(nodes); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir}
	s := New(cfg, store, manager.New(cfg))
	w := httptest.NewRecorder()
	s.apiNodes(w, httptest.NewRequest(http.MethodGet, "/api/nodes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET nodes status = %d, body = %s", w.Code, w.Body.String())
	}
	var got []*node.Node
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ConfigText != "" {
		t.Fatalf("nodes response leaked config: %#v", got)
	}
}

func testServer(t *testing.T, demo bool) *Server {
	t.Helper()
	dir := t.TempDir()
	store := state.NewStore(dir)
	if _, _, err := store.EnsureAuth(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, Demo: demo}
	return New(cfg, store, manager.New(cfg))
}

func TestAPINodesStripsConfigAndMergesPurity(t *testing.T) {
	s := testServer(t, false)
	nodes := []*node.Node{{
		HostName: "vpn-jp-1", IP: "203.0.113.10", CountryShort: "JP", ConfigText: "SECRET-PROFILE",
	}}
	if err := s.store.SaveNodes(nodes); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SavePurity(map[string]purity.Record{
		"203.0.113.10": {Source: "isp", Country: "KR", Postal: "03121", City: "Seoul"},
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.apiNodes(w, httptest.NewRequest(http.MethodGet, "/api/nodes", nil))
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
	if strings.Contains(body, "SECRET-PROFILE") {
		t.Fatalf("config leaked: %s", body)
	}
	if !strings.Contains(body, `"source":"isp"`) || !strings.Contains(body, `"country":"KR"`) || !strings.Contains(body, `"postal":"03121"`) {
		t.Fatalf("purity missing: %s", body)
	}
}

func TestAPINodesPendingWithoutCache(t *testing.T) {
	s := testServer(t, false)
	if err := s.store.SaveNodes([]*node.Node{{HostName: "vpn-1", IP: "203.0.113.99", CountryShort: "US"}}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.apiNodes(w, httptest.NewRequest(http.MethodGet, "/api/nodes", nil))
	body := w.Body.String()
	if !strings.Contains(body, `"status":"pending"`) {
		t.Fatalf("pending missing: %s", body)
	}
}

func TestEmbeddedNodePurityUI(t *testing.T) {
	page, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"filter-country", "filter-source", "filter-attr", "nodes.sourceRisk", "nodes.hostIp", "nodes.metricLegend"} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("index.html missing %q", want)
		}
	}
}

func TestSanitizeNodeStripsConfig(t *testing.T) {
	n := &node.Node{HostName: "vpn-1", ConfigText: "SECRET-PROFILE"}
	got := sanitizeNode(n)
	if got == nil || got.ConfigText != "" {
		t.Fatalf("config not stripped: %+v", got)
	}
	if n.ConfigText != "SECRET-PROFILE" {
		t.Fatal("sanitizeNode mutated the original node")
	}
}

func TestAPIStateIncludesTargetNode(t *testing.T) {
	s := testServer(t, false)
	w := httptest.NewRecorder()
	s.apiState(w, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
	if !strings.Contains(body, `"target_node"`) {
		t.Fatalf("target_node missing: %s", body)
	}
}

func TestEmbeddedSwitchHintUI(t *testing.T) {
	page, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `id="switch-hint"`) {
		t.Fatal("index.html missing switch-hint")
	}
	app, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"target_node", "card.switching"} {
		if !strings.Contains(string(app), want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
	i18n, err := staticFS.ReadFile("static/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(i18n), `"card.switching"`) < 3 {
		t.Fatal("i18n.js missing card.switching in all languages")
	}
}

func TestAPIRouteGroupsCRUDAndSanitization(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	if _, _, err := store.EnsureAuth(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, Demo: true}
	s := New(cfg, store, manager.NewDemo(cfg))

	// GET /api/route-groups returns the default group.
	w := httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/route-groups", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/route-groups status=%d body=%s", w.Code, w.Body.String())
	}
	var groups []manager.RouteGroupSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &groups); err != nil {
		t.Fatalf("decode route groups: %v", err)
	}
	if len(groups) != 1 || groups[0].ID != state.DefaultRouteGroupID {
		t.Fatalf("initial route groups = %+v", groups)
	}

	// POST /api/route-groups creates a new country group (enabled defaults to true).
	createBody := bytes.NewBufferString(`{"id":"jp","name":"Japan","mode":"country","country":"jp"}`)
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/route-groups", createBody))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /api/route-groups status=%d body=%s", w.Code, w.Body.String())
	}
	var created manager.RouteGroupSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created group: %v", err)
	}
	if created.ID != "jp" || created.Country != "JP" || !created.Enabled || created.CurrentNode == nil || created.CurrentNode.CountryShort != "JP" {
		t.Fatalf("created group = %+v", created)
	}

	// Duplicate creation returns 409 Conflict.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/route-groups", bytes.NewBufferString(`{"id":"jp","mode":"auto"}`)))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate create status=%d, want 409", w.Code)
	}

	// PUT /api/route-groups/jp disables the group while preserving omitted fields.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/route-groups/jp", bytes.NewBufferString(`{"enabled":false}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/route-groups/jp status=%d body=%s", w.Code, w.Body.String())
	}
	var updated manager.RouteGroupSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated group: %v", err)
	}
	if updated.Enabled || updated.Country != "JP" || updated.State != string(manager.StateIdle) {
		t.Fatalf("updated group = %+v", updated)
	}

	// GET /api/state includes route_groups.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"route_groups"`) {
		t.Fatalf("GET /api/state missing route_groups: status=%d body=%s", w.Code, w.Body.String())
	}

	// DELETE default group is rejected with 400.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/route-groups/default", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("DELETE default status=%d, want 400", w.Code)
	}

	// DELETE custom group succeeds.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/route-groups/jp", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE jp status=%d body=%s", w.Code, w.Body.String())
	}

	// Sanitizer strips ConfigText from route group snapshots.
	dirty := manager.Snapshot{
		CurrentNode: &node.Node{HostName: "a", ConfigText: "SECRET-A"},
		RouteGroups: []manager.RouteGroupSnapshot{
			{
				ID:          "default",
				CurrentNode: &node.Node{HostName: "a", ConfigText: "SECRET-A"},
				TargetNode:  &node.Node{HostName: "b", ConfigText: "SECRET-B"},
			},
		},
	}
	clean := sanitizeSnapshot(dirty)
	raw, _ := json.Marshal(clean)
	if strings.Contains(string(raw), "SECRET-") {
		t.Fatalf("sanitizeSnapshot leaked config: %s", raw)
	}
}

func TestAPIInboundsCRUDToggleAndRouteGroupProtection(t *testing.T) {
	dir := t.TempDir()
	store := state.NewStore(dir)
	if _, _, err := store.EnsureAuth(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: dir, Demo: true, UIPort: 8787, LocalProxyHost: "127.0.0.1", LocalProxyPort: 7928}
	mgr := manager.NewDemo(cfg)
	im := inbound.New(cfg, store, mgr)
	mgr.SetGroupInUseFunc(im.HasBoundGroup)

	s := New(cfg, store, mgr)
	s.SetInbounds(im)

	// Create a Japan route group first.
	w := httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/route-groups", bytes.NewBufferString(`{"id":"jp","name":"Japan","mode":"country","country":"JP"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create jp group status=%d body=%s", w.Code, w.Body.String())
	}

	// Create a VLESS WS+TLS inbound bound to "jp".
	req := httptest.NewRequest(http.MethodPost, "/api/inbounds?host=vpn.example.com", bytes.NewBufferString(`{
		"id":"vless-jp",
		"name":"Japan VLESS",
		"protocol":"vless",
		"listen":"0.0.0.0",
		"port":8443,
		"route_group_id":"jp",
		"transport":"ws",
		"ws_path":"/ws"
	}`))
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /api/inbounds status=%d body=%s", w.Code, w.Body.String())
	}
	var created inbound.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created inbound: %v", err)
	}
	if created.ID != "vless-jp" || !created.Enabled || created.Status != inbound.StatusListening || created.UUID == "" {
		t.Fatalf("created inbound = %+v", created)
	}
	if !strings.HasPrefix(created.ShareURIs["vless"], "vless://") || !strings.Contains(created.ShareURIs["vless"], "vpn.example.com:8443") {
		t.Fatalf("unexpected share uri: %+v", created.ShareURIs)
	}

	// Create a VMess TCP inbound on another port.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/inbounds", bytes.NewBufferString(`{
		"id":"vmess-def",
		"protocol":"vmess",
		"listen":"0.0.0.0",
		"port":10086,
		"route_group_id":"default",
		"transport":"tcp"
	}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST vmess status=%d body=%s", w.Code, w.Body.String())
	}

	// Port conflict on TCP 8443 returns 409 Conflict.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/inbounds", bytes.NewBufferString(`{
		"id":"vmess-dup",
		"protocol":"vmess",
		"listen":"0.0.0.0",
		"port":8443,
		"route_group_id":"default"
	}`)))
	if w.Code != http.StatusConflict {
		t.Fatalf("port conflict status=%d, want 409", w.Code)
	}

	// Deleting route group "jp" while bound to vless-jp returns 409 Conflict.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/route-groups/jp", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("delete bound route group status=%d, want 409", w.Code)
	}

	// Toggle vless-jp off via /toggle endpoint.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/inbounds/vless-jp/toggle", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("toggle off status=%d body=%s", w.Code, w.Body.String())
	}
	var toggled inbound.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &toggled); err != nil {
		t.Fatal(err)
	}
	if toggled.Enabled || toggled.Status != inbound.StatusStopped {
		t.Fatalf("toggled off = %+v", toggled)
	}

	// PUT updates route group binding and re-enables.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/inbounds/vless-jp", bytes.NewBufferString(`{"enabled":true,"route_group_id":"default"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT vless-jp status=%d body=%s", w.Code, w.Body.String())
	}

	// GET /api/state includes credential-free inbound summaries (no UUID leak).
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	stateBody := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(stateBody, `"inbounds"`) {
		t.Fatalf("GET /api/state missing inbounds: %d %s", w.Code, stateBody)
	}
	if strings.Contains(stateBody, created.UUID) {
		t.Fatalf("GET /api/state leaked inbound UUID: %s", stateBody)
	}

	// Now "jp" has no bound inbounds and can be deleted cleanly.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/route-groups/jp", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("delete unbound jp group status=%d body=%s", w.Code, w.Body.String())
	}

	// DELETE vless-jp succeeds.
	w = httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/inbounds/vless-jp", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE vless-jp status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestEmbeddedMultiPortAndRouteGroupUI(t *testing.T) {
	page, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<h1 class="sr-only"`,
		`id="conn-banner"`,
		`id="view-tabs"`,
		`id="route-groups-panel"`,
		`id="inbounds-panel"`,
		`id="group-dialog"`,
		`id="inbound-dialog"`,
		`id="if-access-scope"`,
		`id="if-advanced"`,
		`id="share-dialog"`,
		`id="share-stale-note"`,
		`id="share-listen-warn"`,
		`id="share-qr-wrap"`,
		`id="if-proto-guide"`,
		`id="btn-route-reset"`,
		`id="node-sort-mobile"`,
		`id="btn-blacklist-nodes"`,
		`src="./qr.js?v=__VER__"`,
		`id="confirm-dialog"`,
		`id="toast-region"`,
		`id="log-search"`,
		`id="btn-clear-node-filters"`,
		`aria-sort="ascending"`,
		`role="radiogroup"`,
		`value="vless"`,
		`value="vmess"`,
		`value="hysteria2"`,
	} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("index.html missing %q", want)
		}
	}
	if strings.Index(string(page), `id="route-groups-panel"`) > strings.Index(string(page), `id="inbounds-panel"`) {
		t.Fatal("route-groups-panel must appear before inbounds-panel")
	}
	if strings.Index(string(page), `id="btn-confirm-cancel"`) > strings.Index(string(page), `id="btn-confirm-ok"`) {
		t.Fatal("confirm-dialog Cancel button must precede dangerous Confirm button in DOM order")
	}

	app, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"./api/route-groups",
		"./api/inbounds",
		"/toggle",
		"openShareDialog",
		"editInboundByID",
		"openConfirmDialog",
		"showToast",
		"nextAvailablePort",
		"patchRouteGroupRow",
		"patchInboundRow",
		"apiFetch",
		"computeGatewayHealthState",
		"copyPrimaryShareURI",
		"logMatchesFilters",
		"isLoopbackListen",
		"isInvalidShareHost",
		"latSeriesByGroup",
		"routeDraftsByGroup",
		"recomputeRouteDraftDirty",
		"syncShareStaleState",
		"seedTableLoadingSkeleton",
		"ResizeObserver",
		"canQuickCopyInbound",
		"rg-select-btn",
		"formatCompactScore",
		`e.code === "Digit1"`,
		"window.ConduitQR",
		"if (Array.isArray(snap.inbounds))",
	} {
		if !strings.Contains(string(app), want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
	if strings.Contains(string(app), "Array.isArray(snap.inbounds) && snap.inbounds.length > 0") {
		t.Fatal("app.js must not skip mergeInboundSummaries when snap.inbounds is empty")
	}
	if strings.Contains(string(app), "window.confirm(") {
		t.Fatal("app.js should use unified confirm-dialog instead of window.confirm")
	}

	i18n, err := staticFS.ReadFile("static/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"inbounds.section"`, `"groups.section"`, `"share.title"`, `"proto.vless"`, `"proto.vmess"`,
		`"tabs.gateway"`, `"tabs.nodes"`, `"tabs.logs"`, `"form.advanced"`, `"share.loopbackWarn"`,
	} {
		if strings.Count(string(i18n), key) < 3 {
			t.Fatalf("i18n.js missing %s across all 3 locales", key)
		}
	}
}

func TestSSEStateIncludesEmptyInboundsArray(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, Demo: true, NetworkMode: "host", UIPort: 8787, LocalProxyPort: 7928, LocalProxyHost: "127.0.0.1"}
	st := state.NewStore(dir)
	mgr := manager.NewDemo(cfg)

	// Without an inbound manager attached, "inbounds" remains omitted, while network_mode is exposed.
	sNoInbounds := New(cfg, st, mgr)
	rawNoInbounds, err := json.Marshal(sNoInbounds.sseStatePayload())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawNoInbounds), `"inbounds"`) {
		t.Fatalf("expected inbounds omitted when nil, got %s", rawNoInbounds)
	}
	if !strings.Contains(string(rawNoInbounds), `"network_mode":"host"`) {
		t.Fatalf("expected network_mode in SSE payload, got %s", rawNoInbounds)
	}

	// With an inbound manager whose last inbound was deleted, SSE must emit
	// an explicit empty array so connected clients clear stale rows.
	im := inbound.New(cfg, st, mgr)
	for _, item := range im.List("") {
		if err := im.Delete(item.ID); err != nil {
			t.Fatalf("delete initial inbound %s: %v", item.ID, err)
		}
	}
	s := New(cfg, st, mgr)
	s.SetInbounds(im)
	raw, err := json.Marshal(s.sseStatePayload())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"inbounds":[]`) {
		t.Fatalf("expected explicit empty inbounds array in SSE payload, got %s", raw)
	}
	if !strings.Contains(string(raw), `"ui_port":8787`) || !strings.Contains(string(raw), `"proxy_port":7928`) {
		t.Fatalf("expected ui_port and proxy_port in SSE payload, got %s", raw)
	}

	// Invalid ?host= query parameter must be rejected with 400 invalid_host.
	wBadHost := httptest.NewRecorder()
	s.api.ServeHTTP(wBadHost, httptest.NewRequest(http.MethodGet, "/api/inbounds?host=evil.com%3Fsecurity%3Dnone%23", nil))
	if wBadHost.Code != http.StatusBadRequest || !strings.Contains(wBadHost.Body.String(), `"invalid_host"`) {
		t.Fatalf("invalid share host status=%d body=%s", wBadHost.Code, wBadHost.Body.String())
	}

	// GET /api/state also exposes network_mode.
	w := httptest.NewRecorder()
	s.api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"network_mode":"host"`) {
		t.Fatalf("GET /api/state missing network_mode: %d %s", w.Code, w.Body.String())
	}
}

func TestOperatorSwitchBlacklistAndRestoreAPI(t *testing.T) {
	cfg := config.Load()
	cfg.Demo = true
	cfg.DataDir = t.TempDir()
	st := state.NewStore(cfg.DataDir)
	mgr := manager.NewDemo(cfg)
	s := New(cfg, st, mgr)

	// Switch node on default route group.
	wSwitch := httptest.NewRecorder()
	s.api.ServeHTTP(wSwitch, httptest.NewRequest(http.MethodPost, "/api/route-groups/default/switch", nil))
	if wSwitch.Code != http.StatusOK {
		t.Fatalf("POST switch = %d %s", wSwitch.Code, wSwitch.Body.String())
	}
	var switched map[string]any
	if err := json.Unmarshal(wSwitch.Body.Bytes(), &switched); err != nil {
		t.Fatal(err)
	}
	curMap, _ := switched["current_node"].(map[string]any)
	host, _ := curMap["host_name"].(string)
	if host == "" || host == "demo-tokyo-01" {
		t.Fatalf("expected rotated host, got %q", host)
	}

	// Manually blacklist that host via POST /api/blacklist.
	wBL := httptest.NewRecorder()
	s.api.ServeHTTP(wBL, httptest.NewRequest(http.MethodPost, "/api/blacklist", bytes.NewBufferString(`{"host":"`+host+`","reason":"manual"}`)))
	if wBL.Code != http.StatusOK || !strings.Contains(wBL.Body.String(), `"blacklist_count":1`) {
		t.Fatalf("POST blacklist = %d %s", wBL.Code, wBL.Body.String())
	}

	// Restore single host via POST /api/actions/restore-blacklist-node.
	wRestore := httptest.NewRecorder()
	s.api.ServeHTTP(wRestore, httptest.NewRequest(http.MethodPost, "/api/actions/restore-blacklist-node", bytes.NewBufferString(`{"host":"`+host+`"}`)))
	if wRestore.Code != http.StatusOK || !strings.Contains(wRestore.Body.String(), `"restored":true`) {
		t.Fatalf("POST restore-blacklist-node = %d %s", wRestore.Code, wRestore.Body.String())
	}

	// Verify embedded UI contains new workspace, logout, health banner, popover, and help elements.
	page, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="btn-logout"`,
		`id="workspace-group-bar"`,
		`id="btn-switch-node"`,
		`id="btn-blacklist-current"`,
		`id="health-banner"`,
		`id="status-popover"`,
		`id="quick-route-drawer"`,
		`id="help-dialog"`,
		`id="btn-copy-log"`,
		`class="skip-link"`,
		`id="filter-blacklist"`,
		`id="btn-nodes-batch-restore"`,
		`id="btn-recover-group-blacklist"`,
		`id="blacklist-filter-text"`,
		`id="blacklist-filter-country"`,
		`id="blacklist-filter-scope"`,
	} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("index.html missing %q", want)
		}
	}
}

func TestAPINodesIncludesBlacklistMetadata(t *testing.T) {
	s := testServer(t, false)
	if err := s.store.SaveNodes([]*node.Node{
		{HostName: "vpn-us-bl", IP: "50.53.114.137", CountryShort: "US"},
		{HostName: "vpn-us-ok", IP: "103.215.74.106", CountryShort: "US"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.mgr.BlacklistHost("vpn-us-bl", "captcha"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.apiNodes(w, httptest.NewRequest(http.MethodGet, "/api/nodes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", w.Code, w.Body.String())
	}
	var got []apiNode
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	byHost := map[string]apiNode{}
	for _, item := range got {
		byHost[item.HostName] = item
	}
	blItem := byHost["vpn-us-bl"]
	if blItem.Blacklist == nil || blItem.Blacklist.Reason != "captcha" || blItem.Blacklist.Source != state.BlacklistSourceManual {
		t.Fatalf("blacklisted node metadata = %+v", blItem.Blacklist)
	}
	if byHost["vpn-us-ok"].Blacklist != nil {
		t.Fatalf("clean node should not have blacklist metadata: %+v", byHost["vpn-us-ok"].Blacklist)
	}
}

func TestAPITestBlacklistScopedOptions(t *testing.T) {
	s := testServer(t, false)
	bad := httptest.NewRecorder()
	s.apiTestBlacklist(bad, httptest.NewRequest(http.MethodPost, "/api/actions/test-blacklist", bytes.NewBufferString("{bad")))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON status = %d, want 400", bad.Code)
	}

	scoped := httptest.NewRecorder()
	s.apiTestBlacklist(scoped, httptest.NewRequest(http.MethodPost, "/api/actions/test-blacklist", bytes.NewBufferString(`{"country":"US","in_pool_only":true}`)))
	if scoped.Code != http.StatusAccepted {
		t.Fatalf("scoped POST status = %d body = %s", scoped.Code, scoped.Body.String())
	}
}
