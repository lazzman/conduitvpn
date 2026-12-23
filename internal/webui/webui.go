// Package webui serves the embedded management panel behind the same
// auth model as the original Python version: a random secret path, a
// username/password login persisted in ui_auth.json, and in-memory
// sessions issued via an HttpOnly cookie.
package webui

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"conduitvpn/internal/config"
	"conduitvpn/internal/inbound"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/manager"
	"conduitvpn/internal/node"
	"conduitvpn/internal/purity"
	"conduitvpn/internal/state"
	"conduitvpn/internal/vpngate"
)

//go:embed static
var staticFS embed.FS

var versionedAssets = []string{
	"static/index.html",
	"static/login.html",
	"static/styles.css",
	"static/theme.js",
	"static/i18n.js",
	"static/qr.js",
	"static/app.js",
	"static/login.js",
	"static/brand-mark.png",
	"static/favicon.ico",
	"static/favicon-16x16.png",
	"static/favicon-32x32.png",
	"static/apple-touch-icon.png",
	"static/android-chrome-192x192.png",
	"static/android-chrome-512x512.png",
	"static/site.webmanifest",
}

// assetVersion busts proxy caches. It is derived from the embedded assets so
// a new binary cannot accidentally serve a stale JS/CSS pair through a CDN.
var assetVersion = staticAssetVersion(staticFS)

func staticAssetVersion(fsys fs.FS) string {
	h := sha256.New()
	for _, name := range versionedAssets {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			panic(fmt.Sprintf("read embedded asset %q: %v", name, err))
		}
		_, _ = h.Write([]byte(name))
		_, _ = h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

const (
	sessionTTL       = 12 * time.Hour
	maxSessions      = 256
	maxSSEClients    = 32
	maxLoginFailures = 5
	loginWindow      = 15 * time.Minute
	// JSON escaping can expand a 16 KiB UTF-8 source text, so leave room for
	// the envelope while still bounding malformed requests before decoding.
	maxSourceRequestBytes = 128 << 10
)

type loginAttempt struct {
	failed int
	until  time.Time
}

type Server struct {
	cfg      config.Config
	store    *state.Store
	mgr      *manager.Manager
	inbounds *inbound.Manager
	secret   string
	tls      bool

	ln  net.Listener
	srv *http.Server

	mu       sync.Mutex
	sessions map[string]time.Time
	attempts map[string]loginAttempt
	sseLimit chan struct{}

	api    *http.ServeMux
	static http.Handler
}

func New(cfg config.Config, store *state.Store, mgr *manager.Manager) *Server {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	s := &Server{
		cfg:      cfg,
		store:    store,
		mgr:      mgr,
		secret:   store.SecretPath(),
		sessions: map[string]time.Time{},
		attempts: map[string]loginAttempt{},
		sseLimit: make(chan struct{}, maxSSEClients),
		api:      http.NewServeMux(),
		static:   http.FileServer(http.FS(sub)),
	}
	s.registerAPI()

	return s
}

func (s *Server) SecretPath() string { return s.secret }
func (s *Server) Addr() net.Addr     { return s.ln.Addr() }

// SetInbounds attaches the dynamic multi-protocol inbound manager to the web UI.
func (s *Server) SetInbounds(im *inbound.Manager) { s.inbounds = im }

func (s *Server) registerAPI() {
	s.api.HandleFunc("/api/state", s.apiState)
	s.api.HandleFunc("/api/route", s.apiRoute)
	s.api.HandleFunc("/api/route-groups", s.apiRouteGroups)
	s.api.HandleFunc("/api/route-groups/", s.apiRouteGroupItem)
	s.api.HandleFunc("/api/inbounds", s.apiInbounds)
	s.api.HandleFunc("/api/inbounds/", s.apiInboundItem)
	s.api.HandleFunc("/api/vpngate-sources", s.apiVPNGateSources)
	s.api.HandleFunc("/api/nodes", s.apiNodes)
	s.api.HandleFunc("/api/blacklist", s.apiBlacklist)
	s.api.HandleFunc("/api/logs", s.apiLogs)
	s.api.HandleFunc("/api/logs/stream", s.apiLogStream)
	s.api.HandleFunc("/api/actions/update-nodes", s.apiUpdateNodes)
	s.api.HandleFunc("/api/actions/test-blacklist", s.apiTestBlacklist)
	s.api.HandleFunc("/api/actions/restore-available-blacklist", s.apiRestoreAvailableBlacklist)
	s.api.HandleFunc("/api/actions/restore-blacklist-node", s.apiRestoreBlacklistNode)
}

func (s *Server) Start() error {
	ln, err := net.Listen("tcp", net.JoinHostPort(s.cfg.UIHost, fmt.Sprint(s.cfg.UIPort)))
	if err != nil {
		return err
	}
	s.ln = ln

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		s.securityHeaders(w)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/", s.handleAll)

	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if s.cfg.UITLSCert != "" {
		cert, err := tls.LoadX509KeyPair(s.cfg.UITLSCert, s.cfg.UITLSKey)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("load UI TLS certificate: %w", err)
		}
		s.tls = true
		s.srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
		go func() { _ = s.srv.ServeTLS(ln, "", "") }()
		return nil
	}
	go func() { _ = s.srv.Serve(ln) }()
	return nil
}

func (s *Server) Close() error {
	if s.srv != nil {
		return s.srv.Close()
	}
	return nil
}

// handleAll routes every request under the secret path. The demo root is an
// intentional exception so a shared preview URL can be opened directly.
func (s *Server) handleAll(w http.ResponseWriter, r *http.Request) {
	s.securityHeaders(w)
	if s.cfg.Demo && r.URL.Path == "/" {
		http.Redirect(w, r, "/"+s.secret+"/", http.StatusFound)
		return
	}
	eff := s.validatePath(w, r)
	if eff == "" {
		return
	}
	r2 := new(http.Request)
	*r2 = *r
	r2.URL = new(url.URL)
	*r2.URL = *r.URL
	r2.URL.Path = eff

	switch {
	case eff == "/api/login":
		s.apiLogin(w, r)
		return
	case eff == "/api/logout":
		s.apiLogout(w, r)
		return
	}

	if !s.isAuthorized(r) {
		if eff == "/" || eff == "/index.html" {
			serveLogin(w, r, s.cfg.Demo)
			return
		}
		// static assets (styles.css / app.js) carry no secrets and must
		// load for the login page itself; API + panel data stay gated.
		if isStaticAsset(eff) {
			s.serveStatic(w, r2)
			return
		}
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "Unauthorized")
		return
	}

	switch {
	case strings.HasPrefix(eff, "/api/"):
		s.api.ServeHTTP(w, r2)
	case eff == "/" || eff == "/index.html":
		serveIndex(w, r)
	default:
		s.serveStatic(w, r2)
	}
}

// validatePath mirrors the original: /{secret} redirects to /{secret}/,
// /{secret}/... strips the prefix, everything else 404s.
func (s *Server) validatePath(w http.ResponseWriter, r *http.Request) string {
	path := r.URL.Path
	if path == "/"+s.secret {
		http.Redirect(w, r, "/"+s.secret+"/", http.StatusFound)
		return ""
	}
	prefix := "/" + s.secret + "/"
	if strings.HasPrefix(path, prefix) {
		return "/" + strings.TrimPrefix(path, prefix)
	}
	http.NotFound(w, r)
	return ""
}

// --- auth ---

func (s *Server) isAuthorized(r *http.Request) bool {
	c, err := r.Cookie(s.sessionCookieName())
	if err != nil {
		return false
	}
	s.mu.Lock()
	exp, ok := s.sessions[c.Value]
	if ok && !exp.After(time.Now()) {
		delete(s.sessions, c.Value)
		ok = false
	}
	s.mu.Unlock()
	return ok && exp.After(time.Now())
}

func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	remote := clientIP(r)
	if s.loginBlocked(remote) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "登录失败，请稍后重试")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
		return
	}
	auth, err := s.store.LoadAuth()
	if err != nil || auth.Username == "" || auth.PasswordHash == "" || auth.PasswordSalt == "" {
		writeAPIError(w, http.StatusInternalServerError, "auth_not_initialized", "auth not initialized")
		return
	}
	userOK := subtle.ConstantTimeCompare([]byte(body.Username), []byte(auth.Username)) == 1
	passOK := auth.VerifyPassword(body.Password)
	if !userOK || !passOK {
		s.recordLoginFailure(remote)
		writeAPIError(w, http.StatusForbidden, "login_failed", "登录失败")
		return
	}

	token, err := randToken()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "登录失败")
		return
	}
	s.mu.Lock()
	s.pruneSessionsLocked(time.Now())
	if len(s.sessions) >= maxSessions {
		s.mu.Unlock()
		writeAPIError(w, http.StatusServiceUnavailable, "session_capacity", "会话容量已满")
		return
	}
	s.sessions[token] = time.Now().Add(sessionTTL)
	delete(s.attempts, remote)
	s.mu.Unlock()
	cookieName := "conduitvpn_session"
	if s.tls {
		cookieName = "__Secure-conduitvpn-session"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/" + s.secret + "/",
		HttpOnly: true,
		Secure:   s.tls,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	if c, err := r.Cookie(s.sessionCookieName()); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) sessionCookieName() string {
	if s.tls {
		return "__Secure-conduitvpn-session"
	}
	return "conduitvpn_session"
}

func randToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Server) securityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	if s.tls {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeJSONLimit(w, r, dst, 8<<10)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("multiple JSON values")
	}
	return nil
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) loginBlocked(remote string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.attempts[remote]
	return ok && a.failed >= maxLoginFailures && a.until.After(time.Now())
}

func (s *Server) recordLoginFailure(remote string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.attempts[remote]
	if a.until.Before(time.Now()) {
		a = loginAttempt{}
	}
	a.failed++
	if a.failed >= maxLoginFailures {
		a.until = time.Now().Add(loginWindow)
	}
	if len(s.attempts) < 4096 || s.attempts[remote].failed > 0 {
		s.attempts[remote] = a
	}
}

func (s *Server) pruneSessionsLocked(now time.Time) {
	for token, exp := range s.sessions {
		if !exp.After(now) {
			delete(s.sessions, token)
		}
	}
}

// --- pages ---

func serveLogin(w http.ResponseWriter, r *http.Request, demo bool) {
	data, err := staticFS.ReadFile("static/login.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data = bytes.ReplaceAll(data, []byte("__VER__"), []byte(assetVersion))
	demoHint := []byte{}
	if demo {
		demoHint = []byte(`<p class="login-demo-hint" data-i18n="login.demoHint">Demo account: admin · Password: demo</p>`)
	}
	data = bytes.ReplaceAll(data, []byte("__DEMO_HINT__"), demoHint)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func serveIndex(w http.ResponseWriter, r *http.Request) {
	data, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data = bytes.ReplaceAll(data, []byte("__VER__"), []byte(assetVersion))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func isStaticAsset(path string) bool {
	last := path[strings.LastIndex(path, "/")+1:]
	return strings.Contains(last, ".")
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	if strings.HasSuffix(r.URL.Path, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	}
	s.static.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "code": code, "error": message})
}

// --- api handlers ---

func (s *Server) apiState(w http.ResponseWriter, r *http.Request) {
	snap := s.mgr.Snapshot()
	payload := map[string]any{
		"state":           snap.State,
		"detail":          snap.Detail,
		"current_node":    sanitizeNode(snap.CurrentNode),
		"target_node":     sanitizeNode(snap.TargetNode),
		"blacklist_count": snap.BlacklistCount,
		"uptime_sec":      snap.UptimeSec,
		"proxy_port":      s.cfg.LocalProxyPort,
		"ui_port":         s.cfg.UIPort,
		"network_mode":    s.cfg.NetworkMode,
		"route_mode":      snap.RouteMode,
		"route_country":   snap.RouteCountry,
		"route_node":      snap.RouteNode,
		"purity_pending":  snap.PurityPending,
		"route_groups":    sanitizeRouteGroups(snap.RouteGroups),
	}
	if s.inbounds != nil {
		payload["inbounds"] = s.inbounds.Summaries()
	}
	writeJSON(w, http.StatusOK, payload)
}

func requestShareHost(r *http.Request) (string, bool) {
	if raw := strings.TrimSpace(r.URL.Query().Get("host")); raw != "" {
		clean, ok := inbound.ValidateShareHost(raw)
		return clean, ok
	}
	clean, ok := inbound.ValidateShareHost(r.Host)
	if !ok {
		return "", true
	}
	return clean, true
}

func (s *Server) apiInbounds(w http.ResponseWriter, r *http.Request) {
	if s.inbounds == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "inbounds_unavailable", "inbound manager is not initialized")
		return
	}
	shareHost, ok := requestShareHost(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_host", "invalid share host")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.inbounds.List(shareHost))
	case http.MethodPost:
		var body struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Protocol     string `json:"protocol"`
			Enabled      *bool  `json:"enabled"`
			Listen       string `json:"listen"`
			Port         int    `json:"port"`
			RouteGroupID string `json:"route_group_id"`
			Username     string `json:"username"`
			Password     string `json:"password"`
			UUID         string `json:"uuid"`
			Transport    string `json:"transport"`
			WSPath       string `json:"ws_path"`
			WSHost       string `json:"ws_host"`
			TLS          bool   `json:"tls"`
			ServerName   string `json:"server_name"`
			TLSCertPath  string `json:"tls_cert_path"`
			TLSKeyPath   string `json:"tls_key_path"`
			ObfsPassword string `json:"obfs_password"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
			return
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		created, err := s.inbounds.Create(state.Inbound{
			ID:           body.ID,
			Name:         body.Name,
			Protocol:     body.Protocol,
			Enabled:      enabled,
			Listen:       body.Listen,
			Port:         body.Port,
			RouteGroupID: body.RouteGroupID,
			Username:     body.Username,
			Password:     body.Password,
			UUID:         body.UUID,
			Transport:    body.Transport,
			WSPath:       body.WSPath,
			WSHost:       body.WSHost,
			TLS:          body.TLS,
			ServerName:   body.ServerName,
			TLSCertPath:  body.TLSCertPath,
			TLSKeyPath:   body.TLSKeyPath,
			ObfsPassword: body.ObfsPassword,
		}, shareHost)
		if err != nil {
			s.writeInboundError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

func (s *Server) apiInboundItem(w http.ResponseWriter, r *http.Request) {
	if s.inbounds == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "inbounds_unavailable", "inbound manager is not initialized")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/inbounds/")
	if rest == "" {
		writeAPIError(w, http.StatusNotFound, "inbound_not_found", "inbound not found")
		return
	}
	shareHost, ok := requestShareHost(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_host", "invalid share host")
		return
	}

	// POST /api/inbounds/{id}/toggle
	if strings.HasSuffix(rest, "/toggle") {
		id := strings.TrimSuffix(rest, "/toggle")
		if id == "" || strings.Contains(id, "/") {
			writeAPIError(w, http.StatusNotFound, "inbound_not_found", "inbound not found")
			return
		}
		if r.Method != http.MethodPost {
			writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
			return
		}
		var enabled *bool
		if r.Body != nil {
			var body struct {
				Enabled *bool `json:"enabled"`
			}
			if err := decodeJSON(w, r, &body); err != nil && !errors.Is(err, io.EOF) {
				writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
				return
			} else if err == nil && body.Enabled != nil {
				enabled = body.Enabled
			}
		}
		updated, err := s.inbounds.Toggle(id, enabled, shareHost)
		if err != nil {
			s.writeInboundError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
		return
	}

	if strings.Contains(rest, "/") {
		writeAPIError(w, http.StatusNotFound, "inbound_not_found", "inbound not found")
		return
	}
	id := rest

	switch r.Method {
	case http.MethodGet:
		item, ok := s.inbounds.Get(id, shareHost)
		if !ok {
			writeAPIError(w, http.StatusNotFound, "inbound_not_found", "inbound not found")
			return
		}
		writeJSON(w, http.StatusOK, item)
	case http.MethodPut:
		var body struct {
			Name         *string `json:"name"`
			Protocol     *string `json:"protocol"`
			Enabled      *bool   `json:"enabled"`
			Listen       *string `json:"listen"`
			Port         *int    `json:"port"`
			RouteGroupID *string `json:"route_group_id"`
			Username     *string `json:"username"`
			Password     *string `json:"password"`
			UUID         *string `json:"uuid"`
			Transport    *string `json:"transport"`
			WSPath       *string `json:"ws_path"`
			WSHost       *string `json:"ws_host"`
			TLS          *bool   `json:"tls"`
			ServerName   *string `json:"server_name"`
			TLSCertPath  *string `json:"tls_cert_path"`
			TLSKeyPath   *string `json:"tls_key_path"`
			ObfsPassword *string `json:"obfs_password"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
			return
		}
		updated, err := s.inbounds.Patch(id, inbound.InboundPatch{
			Name:         body.Name,
			Protocol:     body.Protocol,
			Enabled:      body.Enabled,
			Listen:       body.Listen,
			Port:         body.Port,
			RouteGroupID: body.RouteGroupID,
			Username:     body.Username,
			Password:     body.Password,
			UUID:         body.UUID,
			Transport:    body.Transport,
			WSPath:       body.WSPath,
			WSHost:       body.WSHost,
			TLS:          body.TLS,
			ServerName:   body.ServerName,
			TLSCertPath:  body.TLSCertPath,
			TLSKeyPath:   body.TLSKeyPath,
			ObfsPassword: body.ObfsPassword,
		}, shareHost)
		if err != nil {
			s.writeInboundError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := s.inbounds.Delete(id); err != nil {
			s.writeInboundError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET, PUT or DELETE")
	}
}

func (s *Server) writeInboundError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, inbound.ErrInboundNotFound):
		writeAPIError(w, http.StatusNotFound, "inbound_not_found", err.Error())
	case errors.Is(err, inbound.ErrInboundExists):
		writeAPIError(w, http.StatusConflict, "inbound_exists", err.Error())
	case errors.Is(err, inbound.ErrPortConflict):
		writeAPIError(w, http.StatusConflict, "port_conflict", err.Error())
	case errors.Is(err, inbound.ErrRouteGroupMissing):
		writeAPIError(w, http.StatusBadRequest, "route_group_not_found", err.Error())
	case errors.Is(err, inbound.ErrInboundLimit):
		writeAPIError(w, http.StatusBadRequest, "inbound_limit", err.Error())
	case errors.Is(err, inbound.ErrInboundInvalid):
		writeAPIError(w, http.StatusBadRequest, "inbound_invalid", err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

func (s *Server) apiRouteGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, sanitizeRouteGroups(s.mgr.ListRouteGroups()))
	case http.MethodPost:
		var body struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Mode    string `json:"mode"`
			Country string `json:"country"`
			Node    string `json:"node"`
			Enabled *bool  `json:"enabled"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
			return
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		created, err := s.mgr.CreateRouteGroup(state.RouteGroup{
			ID:      body.ID,
			Name:    body.Name,
			Mode:    body.Mode,
			Country: body.Country,
			Node:    body.Node,
			Enabled: enabled,
		})
		if err != nil {
			s.writeRouteGroupError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, sanitizeRouteGroup(created))
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

func (s *Server) apiRouteGroupItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/route-groups/")
	if rest == "" {
		writeAPIError(w, http.StatusNotFound, "route_group_not_found", "route group not found")
		return
	}
	if strings.HasSuffix(rest, "/switch") {
		id := strings.TrimSuffix(rest, "/switch")
		if id == "" || strings.Contains(id, "/") {
			writeAPIError(w, http.StatusNotFound, "route_group_not_found", "route group not found")
			return
		}
		if r.Method != http.MethodPost {
			writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
			return
		}
		updated, err := s.mgr.SwitchRouteGroupNode(id)
		if err != nil {
			s.writeRouteGroupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sanitizeRouteGroup(updated))
		return
	}
	if strings.Contains(rest, "/") {
		writeAPIError(w, http.StatusNotFound, "route_group_not_found", "route group not found")
		return
	}
	id := rest
	switch r.Method {
	case http.MethodGet:
		group, ok := s.mgr.GetRouteGroup(id)
		if !ok {
			writeAPIError(w, http.StatusNotFound, "route_group_not_found", "route group not found")
			return
		}
		writeJSON(w, http.StatusOK, sanitizeRouteGroup(group))
	case http.MethodPut:
		var body struct {
			Name    *string `json:"name"`
			Mode    *string `json:"mode"`
			Country *string `json:"country"`
			Node    *string `json:"node"`
			Enabled *bool   `json:"enabled"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
			return
		}
		updated, err := s.mgr.PatchRouteGroup(id, manager.RouteGroupPatch{
			Name:    body.Name,
			Mode:    body.Mode,
			Country: body.Country,
			Node:    body.Node,
			Enabled: body.Enabled,
		})
		if err != nil {
			s.writeRouteGroupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, sanitizeRouteGroup(updated))
	case http.MethodDelete:
		if err := s.mgr.DeleteRouteGroup(id); err != nil {
			s.writeRouteGroupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET, PUT or DELETE")
	}
}

func (s *Server) writeRouteGroupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, manager.ErrRouteGroupNotFound):
		writeAPIError(w, http.StatusNotFound, "route_group_not_found", err.Error())
	case errors.Is(err, manager.ErrRouteGroupExists):
		writeAPIError(w, http.StatusConflict, "route_group_exists", err.Error())
	case errors.Is(err, manager.ErrRouteGroupInUse):
		writeAPIError(w, http.StatusConflict, "route_group_in_use", err.Error())
	case errors.Is(err, manager.ErrCannotDeleteDefaultGroup):
		writeAPIError(w, http.StatusBadRequest, "route_group_protected", err.Error())
	case errors.Is(err, manager.ErrRouteGroupLimit):
		writeAPIError(w, http.StatusBadRequest, "route_group_limit", err.Error())
	case errors.Is(err, manager.ErrRouteGroupInvalid):
		writeAPIError(w, http.StatusBadRequest, "route_group_invalid", err.Error())
	case errors.Is(err, manager.ErrRouteGroupFixed):
		writeAPIError(w, http.StatusConflict, "route_group_fixed", err.Error())
	case errors.Is(err, manager.ErrRouteGroupDisabled):
		writeAPIError(w, http.StatusConflict, "route_group_disabled", err.Error())
	case errors.Is(err, manager.ErrNoAlternativeNode):
		writeAPIError(w, http.StatusConflict, "no_alternative_node", err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

func (s *Server) apiRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		mode, country, node := s.mgr.RouteConfig()
		writeJSON(w, http.StatusOK, map[string]string{"mode": mode, "country": country, "node": node})
	case http.MethodPut, http.MethodPost:
		var body struct {
			Mode    string `json:"mode"`
			Country string `json:"country"`
			Node    string `json:"node"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
			return
		}
		if err := s.mgr.SetRouteConfig(body.Mode, body.Country, body.Node); err != nil {
			writeAPIError(w, http.StatusBadRequest, "route_invalid", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or PUT")
	}
}

func (s *Server) apiVPNGateSources(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.mgr.VPNGateSourceStatus())
	case http.MethodPut:
		var body struct {
			Text *string `json:"text"`
		}
		if err := decodeJSONLimit(w, r, &body, maxSourceRequestBytes); err != nil {
			code := "invalid_json"
			msg := "bad json"
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				code = "sources_too_large"
				msg = "sources payload too large"
			}
			writeAPIError(w, http.StatusBadRequest, code, msg)
			return
		}
		if body.Text == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok": false, "code": "sources_invalid", "error": "text is required",
				"issues": []vpngate.MirrorIssue{}, "ignored_count": 0,
			})
			return
		}
		update, err := s.mgr.SetVPNGateMirrors(r.Context(), *body.Text)
		if err != nil {
			if errors.Is(err, manager.ErrVPNGateSourcesSave) {
				writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
				return
			}
			code := "sources_invalid"
			if errors.Is(err, vpngate.ErrMirrorTextTooLarge) || errors.Is(err, vpngate.ErrMirrorCountTooLarge) {
				code = "sources_too_large"
			}
			issues := update.Issues
			if issues == nil {
				issues = []vpngate.MirrorIssue{}
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok": false, "code": code, "error": err.Error(), "mirrors": []string{}, "issues": issues, "ignored_count": len(issues),
			})
			return
		}
		issues := update.Issues
		if issues == nil {
			issues = []vpngate.MirrorIssue{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"mirrors":       update.Mirrors,
			"issues":        issues,
			"ignored_count": len(issues),
		})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or PUT")
	}
}

func (s *Server) apiNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.LoadNodes()
	if err != nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	cache, _ := s.store.LoadPurity()
	blacklist, _ := s.store.LoadBlacklist()
	writeJSON(w, http.StatusOK, attachNodeMetadata(nodes, cache, blacklist))
}

type apiNode struct {
	node.Node
	Purity    *purity.Info          `json:"purity,omitempty"`
	Blacklist *state.BlacklistEntry `json:"blacklist,omitempty"`
}

func attachNodeMetadata(nodes []*node.Node, cache map[string]purity.Record, blacklist map[string]state.BlacklistEntry) []apiNode {
	if cache == nil {
		cache = map[string]purity.Record{}
	}
	out := make([]apiNode, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		view := apiNode{Node: *sanitizeNode(n)}
		if rec, ok := cache[n.IP]; ok {
			info := rec.View()
			view.Purity = &info
		} else {
			info := purity.PendingInfo()
			view.Purity = &info
		}
		if entry, ok := blacklist[n.HostName]; ok {
			copied := entry
			view.Blacklist = &copied
		}
		out = append(out, view)
	}
	return out
}

func (s *Server) apiBlacklist(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		bl, err := s.store.LoadBlacklist()
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		}
		writeJSON(w, http.StatusOK, bl)
	case http.MethodPost:
		var body struct {
			Host   string `json:"host"`
			Reason string `json:"reason"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
			return
		}
		count, err := s.mgr.BlacklistHost(body.Host, body.Reason)
		if err != nil {
			if errors.Is(err, manager.ErrBlacklistInvalid) {
				writeAPIError(w, http.StatusBadRequest, "blacklist_invalid", err.Error())
				return
			}
			writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "host": strings.TrimSpace(body.Host), "blacklist_count": count})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

func (s *Server) apiRestoreBlacklistNode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	var body struct {
		Host string `json:"host"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
		return
	}
	restored, count, err := s.mgr.RestoreBlacklistHost(body.Host)
	if err != nil {
		if errors.Is(err, manager.ErrBlacklistTestRunning) {
			writeAPIError(w, http.StatusConflict, "blacklist_test_running", "黑名单验证正在进行")
			return
		}
		if errors.Is(err, manager.ErrBlacklistInvalid) {
			writeAPIError(w, http.StatusBadRequest, "blacklist_invalid", err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": restored, "blacklist_count": count})
}

func (s *Server) apiLogs(w http.ResponseWriter, r *http.Request) {
	n := 200
	if v := r.URL.Query().Get("n"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			n = p
		}
	}
	writeJSON(w, http.StatusOK, logx.Recent(n))
}

func (s *Server) apiLogStream(w http.ResponseWriter, r *http.Request) {
	select {
	case s.sseLimit <- struct{}{}:
		defer func() { <-s.sseLimit }()
	default:
		writeAPIError(w, http.StatusTooManyRequests, "too_many_log_streams", "too many log streams")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	sub, unsubscribe := logx.Subscribe()
	defer unsubscribe()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	send := func(typ string, v any) {
		data, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "data: {\"type\":%q,\"payload\":%s}\n\n", typ, data)
		flusher.Flush()
	}

	// The SSE state snapshot must not leak the raw OpenVPN config or inbound credentials.
	send("state", s.sseStatePayload())
	for {
		select {
		case <-r.Context().Done():
			return
		case entry := <-sub:
			send("log", entry)
		case <-ticker.C:
			send("state", s.sseStatePayload())
		}
	}
}

func (s *Server) apiUpdateNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	s.mgr.TriggerFetch()
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *Server) apiTestBlacklist(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.mgr.BlacklistTestStatus())
	case http.MethodPost:
		var opts manager.BlacklistTestOptions
		if r.Body != nil {
			if err := decodeJSONLimit(w, r, &opts, 64<<10); err != nil && !errors.Is(err, io.EOF) {
				writeAPIError(w, http.StatusBadRequest, "invalid_json", "bad json")
				return
			}
		}
		if err := s.mgr.StartBlacklistTestWithOptions(opts); err != nil {
			if errors.Is(err, manager.ErrBlacklistTestRunning) {
				writeAPIError(w, http.StatusConflict, "blacklist_test_running", "黑名单验证正在进行")
				return
			}
			writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
	}
}

func (s *Server) apiRestoreAvailableBlacklist(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	restored, err := s.mgr.RestoreAvailableBlacklist()
	if err != nil {
		if errors.Is(err, manager.ErrBlacklistTestRunning) {
			writeAPIError(w, http.StatusConflict, "blacklist_test_running", "黑名单验证正在进行")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": restored})
}

// sanitizeNode strips the embedded OpenVPN config (certs + private keys)
// before a node leaves the process.
func sanitizeNode(n *node.Node) *node.Node {
	if n == nil {
		return nil
	}
	c := *n
	c.ConfigText = ""
	return &c
}

func sanitizeRouteGroup(g manager.RouteGroupSnapshot) manager.RouteGroupSnapshot {
	g.CurrentNode = sanitizeNode(g.CurrentNode)
	g.TargetNode = sanitizeNode(g.TargetNode)
	return g
}

func sanitizeRouteGroups(groups []manager.RouteGroupSnapshot) []manager.RouteGroupSnapshot {
	out := make([]manager.RouteGroupSnapshot, 0, len(groups))
	for _, g := range groups {
		out = append(out, sanitizeRouteGroup(g))
	}
	return out
}

func sanitizeSnapshot(snap manager.Snapshot) manager.Snapshot {
	snap.CurrentNode = sanitizeNode(snap.CurrentNode)
	snap.TargetNode = sanitizeNode(snap.TargetNode)
	snap.RouteGroups = sanitizeRouteGroups(snap.RouteGroups)
	return snap
}

type sseState struct {
	manager.Snapshot
	ProxyPort   int    `json:"proxy_port,omitempty"`
	UIPort      int    `json:"ui_port,omitempty"`
	NetworkMode string `json:"network_mode,omitempty"`
	// Pointer preserves an explicit empty array ("inbounds": []) when the last
	// inbound is deleted while keeping the field omitted when inbounds is unset.
	Inbounds *[]inbound.Summary `json:"inbounds,omitempty"`
}

func (s *Server) sseStatePayload() sseState {
	out := sseState{
		Snapshot:    sanitizeSnapshot(s.mgr.Snapshot()),
		ProxyPort:   s.cfg.LocalProxyPort,
		UIPort:      s.cfg.UIPort,
		NetworkMode: s.cfg.NetworkMode,
	}
	if s.inbounds != nil {
		sums := s.inbounds.Summaries()
		out.Inbounds = &sums
	}
	return out
}
