package manager

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"conduitvpn/internal/benchmark"
	"conduitvpn/internal/config"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/node"
	"conduitvpn/internal/state"
	"conduitvpn/internal/vpngate"
)

const (
	mirrorAPIPath             = "/api/iphone/"
	maxSourceFetchConcurrency = 10
	officialMirrorCacheTTL    = 30 * time.Minute
	officialMirrorRetryDelay  = 5 * time.Minute
	officialMirrorFetchMax    = 8 * time.Second
	builtinSourceFetchMax     = 12 * time.Second
)

type VPNGateSourceAttempt struct {
	URL        string `json:"url"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type VPNGateSourceStatus struct {
	OfficialURL   string                 `json:"official_url"`
	Mirrors       []string               `json:"mirrors"`
	CurrentSource string                 `json:"current_source"`
	LastAttemptAt string                 `json:"last_attempt_at"`
	LastSuccessAt string                 `json:"last_success_at"`
	Attempts      []VPNGateSourceAttempt `json:"attempts"`
	Refreshing    bool                   `json:"refreshing"`
}

type VPNGateMirrorUpdate struct {
	Mirrors []string              `json:"mirrors"`
	Issues  []vpngate.MirrorIssue `json:"issues,omitempty"`
}

var ErrVPNGateSourcesSave = errors.New("could not persist VPNGate mirror configuration")

func (m *Manager) loadVPNGateSources() {
	sources, err := m.store.LoadVPNGateSources()
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			logx.Debug("no VPNGate mirror configuration yet", "err", err)
		}
		return
	}
	valid := make([]string, 0, len(sources.Mirrors))
	seen := make(map[string]struct{})
	for _, raw := range sources.Mirrors {
		if len(valid) >= vpngate.MaxMirrorCount {
			break
		}
		source, err := vpngate.NormalizeMirrorSource(raw)
		if err != nil {
			continue
		}
		origin, err := vpngate.MirrorSourceOrigin(source)
		if err != nil {
			continue
		}
		if _, ok := seen[origin]; ok {
			continue
		}
		seen[origin] = struct{}{}
		valid = append(valid, source)
	}
	m.sourceMu.Lock()
	m.mirrors = valid
	m.sourceStatus.Mirrors = redactSourceURLs(valid)
	m.sourceMu.Unlock()
	if len(valid) > 0 {
		logx.Info("VPNGate mirrors loaded", "count", len(valid))
	}
}

func (m *Manager) VPNGateSourceStatus() VPNGateSourceStatus {
	m.sourceMu.Lock()
	defer m.sourceMu.Unlock()
	status := m.sourceStatus
	status.OfficialURL = redactSourceURL(m.cfg.APIURL)
	status.Mirrors = redactSourceURLs(m.mirrors)
	status.Attempts = append([]VPNGateSourceAttempt{}, m.sourceStatus.Attempts...)
	return status
}

// redactSourceURL removes userinfo before a source URL reaches the Web UI or
// structured logs. The original URL remains in sourceEndpoint for requests.
func redactSourceURL(raw string) string {
	return vpngate.RedactSourceURL(raw)
}

func redactSourceURLs(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	redacted := make([]string, 0, len(values))
	for _, value := range values {
		redacted = append(redacted, redactSourceURL(value))
	}
	return redacted
}

func cloneStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return append([]string{}, values...)
}

func cloneNode(n *node.Node) *node.Node {
	if n == nil {
		return nil
	}
	c := *n
	return &c
}

func (m *Manager) SetVPNGateMirrors(ctx context.Context, text string) (VPNGateMirrorUpdate, error) {
	ctx = nonNilContext(ctx)
	if len(text) > vpngate.MaxMirrorTextBytes {
		return VPNGateMirrorUpdate{}, fmt.Errorf("%w: mirror text exceeds %d bytes (got %d)", vpngate.ErrMirrorTextTooLarge, vpngate.MaxMirrorTextBytes, len(text))
	}
	if err := ctx.Err(); err != nil {
		return VPNGateMirrorUpdate{}, err
	}
	if strings.TrimSpace(text) == "" {
		m.sourceMu.Lock()
		err := m.store.SaveVPNGateSources(state.VPNGateSources{Mirrors: []string{}})
		if err == nil {
			m.mirrors = []string{}
			m.sourceStatus.Mirrors = []string{}
		}
		m.sourceMu.Unlock()
		if err != nil {
			return VPNGateMirrorUpdate{}, fmt.Errorf("%w: %v", ErrVPNGateSourcesSave, err)
		}
		m.triggerSourceRefresh()
		return VPNGateMirrorUpdate{Mirrors: []string{}}, nil
	}

	sources, issues := vpngate.ParseMirrorText(text)
	if len(sources) > vpngate.MaxMirrorCount {
		return VPNGateMirrorUpdate{}, fmt.Errorf("%w: mirror list exceeds %d entries (got %d)", vpngate.ErrMirrorCountTooLarge, vpngate.MaxMirrorCount, len(sources))
	}
	m.sourceMu.Lock()
	existing := cloneStrings(m.mirrors)
	m.sourceMu.Unlock()
	sources = preserveMirrorCredentials(sources, existing)
	if !m.demo {
		var checkedIssues []vpngate.MirrorIssue
		sources, checkedIssues = m.validateMirrorOrigins(ctx, sources, 5*time.Second)
		issues = append(issues, checkedIssues...)
		if err := ctx.Err(); err != nil {
			return VPNGateMirrorUpdate{Mirrors: redactSourceURLs(sources), Issues: issues}, err
		}
	}
	if len(sources) == 0 {
		return VPNGateMirrorUpdate{Issues: issues}, errors.New("no valid HTTP(S) mirror URL found")
	}
	if err := ctx.Err(); err != nil {
		return VPNGateMirrorUpdate{Mirrors: redactSourceURLs(sources), Issues: issues}, err
	}
	m.sourceMu.Lock()
	err := m.store.SaveVPNGateSources(state.VPNGateSources{Mirrors: sources})
	if err == nil {
		m.mirrors = append([]string(nil), sources...)
		m.sourceStatus.Mirrors = redactSourceURLs(sources)
	}
	m.sourceMu.Unlock()
	if err != nil {
		return VPNGateMirrorUpdate{}, fmt.Errorf("%w: %v", ErrVPNGateSourcesSave, err)
	}
	m.triggerSourceRefresh()
	return VPNGateMirrorUpdate{Mirrors: redactSourceURLs(sources), Issues: issues}, nil
}

// preserveMirrorCredentials keeps existing Basic Auth for a redacted source
// returned by the settings API. Pasting the same source with userinfo replaces
// its credentials; deleting it and saving removes them.
func preserveMirrorCredentials(sources, existing []string) []string {
	protectedByOrigin := make(map[string]string)
	for _, source := range existing {
		if !vpngate.HasMirrorSourceCredentials(source) {
			continue
		}
		origin, err := vpngate.MirrorSourceOrigin(source)
		if err == nil {
			protectedByOrigin[origin] = source
		}
	}
	preserved := cloneStrings(sources)
	for i, source := range preserved {
		if vpngate.HasMirrorSourceCredentials(source) {
			continue
		}
		origin, err := vpngate.MirrorSourceOrigin(source)
		if err != nil {
			continue
		}
		if protected, ok := protectedByOrigin[origin]; ok {
			preserved[i] = protected
		}
	}
	return preserved
}

func (m *Manager) validateMirrorOrigins(ctx context.Context, sources []string, timeout time.Duration) ([]string, []vpngate.MirrorIssue) {
	ctx = nonNilContext(ctx)
	validator := m.mirrorValidator
	if validator == nil {
		validator = vpngate.ValidateMirrorOrigin
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	results := make([]error, len(sources))
	semaphore := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, source := range sources {
		i, source := i, source
		wg.Add(1)
		go func() {
			defer wg.Done()
			origin, err := vpngate.MirrorSourceOrigin(source)
			if err != nil {
				results[i] = err
				return
			}
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				results[i] = ctx.Err()
				return
			}
			defer func() { <-semaphore }()
			checkCtx, cancel := context.WithTimeout(ctx, timeout)
			results[i] = validator(checkCtx, origin)
			cancel()
		}()
	}
	wg.Wait()
	checked := make([]string, 0, len(sources))
	issues := make([]vpngate.MirrorIssue, 0)
	for i, source := range sources {
		if err := results[i]; err != nil {
			issues = append(issues, vpngate.MirrorIssue{Token: redactSourceURL(source), Reason: err.Error()})
			continue
		}
		checked = append(checked, source)
	}
	return checked, issues
}

func (m *Manager) validateMirror(ctx context.Context, origin string, timeout time.Duration) error {
	ctx = nonNilContext(ctx)
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	validator := m.mirrorValidator
	if validator == nil {
		validator = vpngate.ValidateMirrorOrigin
	}
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return validator(checkCtx, origin)
}

func mirrorEndpoint(source string) string {
	if normalized, err := vpngate.NormalizeMirrorSource(source); err == nil {
		source = normalized
	}
	return strings.TrimRight(source, "/") + mirrorAPIPath
}

type sourceEndpoint struct {
	URL     string
	Origin  string
	Builtin bool
}

func (m *Manager) sourceList() []sourceEndpoint {
	m.sourceMu.Lock()
	mirrors := append([]string(nil), m.mirrors...)
	m.sourceMu.Unlock()
	return buildSourceList(m.cfg.APIURL, mirrors)
}

func buildSourceList(officialURL string, mirrors []string) []sourceEndpoint {
	sources := make([]sourceEndpoint, 0, len(mirrors)+1)
	seen := make(map[string]struct{}, len(mirrors)+1)
	if officialURL != "" {
		sources = append(sources, sourceEndpoint{URL: officialURL})
		seen[officialURL] = struct{}{}
	}
	for _, mirror := range mirrors {
		origin, err := vpngate.MirrorSourceOrigin(mirror)
		if err != nil {
			continue
		}
		endpoint := mirrorEndpoint(mirror)
		if _, dup := seen[endpoint]; dup {
			continue
		}
		seen[endpoint] = struct{}{}
		sources = append(sources, sourceEndpoint{URL: endpoint, Origin: origin})
	}
	return sources
}

func appendBuiltinSources(sources []sourceEndpoint, discoveredMirrors, builtinCSVURLs []string) []sourceEndpoint {
	seen := make(map[string]struct{}, len(sources)+len(discoveredMirrors)+len(builtinCSVURLs))
	for _, s := range sources {
		seen[redactSourceURL(s.URL)] = struct{}{}
	}
	for _, mirror := range discoveredMirrors {
		origin, err := vpngate.MirrorSourceOrigin(mirror)
		if err != nil {
			continue
		}
		endpoint := mirrorEndpoint(mirror)
		key := redactSourceURL(endpoint)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		sources = append(sources, sourceEndpoint{URL: endpoint, Origin: origin, Builtin: true})
	}
	for _, raw := range builtinCSVURLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		origin, err := vpngate.MirrorSourceOrigin(raw)
		if err != nil {
			continue
		}
		key := redactSourceURL(raw)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		sources = append(sources, sourceEndpoint{URL: raw, Origin: origin, Builtin: true})
	}
	return sources
}

func (m *Manager) discoverOfficialMirrors(ctx context.Context) []string {
	sitesURL := strings.TrimSpace(m.officialSitesURL)
	if !m.cfg.BuiltinMirrors || sitesURL == "" {
		return nil
	}
	now := m.now()
	m.sourceMu.Lock()
	if !m.discoveredAt.IsZero() {
		ttl := officialMirrorCacheTTL
		if !m.discoveredOK {
			ttl = officialMirrorRetryDelay
		}
		if now.Sub(m.discoveredAt) < ttl {
			cached := cloneStrings(m.discoveredMirrors)
			m.sourceMu.Unlock()
			return cached
		}
	}
	m.sourceMu.Unlock()

	timeout := m.fetchTimeout()
	if timeout > officialMirrorFetchMax {
		timeout = officialMirrorFetchMax
	}
	raw, err := vpngate.NewClient(m.fetchUpstream, timeout).Fetch(ctx, sitesURL)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		logx.Debug("VPNGate official mirror discovery failed", "url", redactSourceURL(sitesURL), "err", err)
		m.sourceMu.Lock()
		m.discoveredAt = now
		m.discoveredOK = false
		cached := cloneStrings(m.discoveredMirrors)
		m.sourceMu.Unlock()
		return cached
	}
	discovered := vpngate.ParseOfficialMirrorList(raw)
	m.sourceMu.Lock()
	m.discoveredAt = now
	if len(discovered) > 0 {
		m.discoveredMirrors = discovered
		m.discoveredOK = true
		m.sourceMu.Unlock()
		logx.Info("VPNGate official mirrors discovered", "count", len(discovered))
		return cloneStrings(discovered)
	}
	m.discoveredOK = false
	cached := cloneStrings(m.discoveredMirrors)
	m.sourceMu.Unlock()
	return cached
}

// beginSourceRefresh snapshots the configured source list before any network
// work starts. A configuration update that races with this call is therefore
// guaranteed to apply on the next refresh round, never halfway through one.
func (m *Manager) beginSourceRefresh() []sourceEndpoint {
	m.sourceMu.Lock()
	mirrors := append([]string(nil), m.mirrors...)
	m.sourceStatus.Refreshing = true
	m.sourceStatus.OfficialURL = redactSourceURL(m.cfg.APIURL)
	m.sourceStatus.Mirrors = redactSourceURLs(mirrors)
	m.sourceStatus.Attempts = []VPNGateSourceAttempt{}
	m.sourceStatus.LastAttemptAt = time.Now().Format(time.RFC3339)
	m.sourceMu.Unlock()
	return buildSourceList(m.cfg.APIURL, mirrors)
}

func (m *Manager) finishSourceRefresh(attempts []VPNGateSourceAttempt, current string, success bool) {
	now := time.Now().Format(time.RFC3339)
	m.sourceMu.Lock()
	m.sourceStatus.Refreshing = false
	if success {
		m.sourceStatus.CurrentSource = current
	}
	m.sourceStatus.Attempts = append([]VPNGateSourceAttempt{}, attempts...)
	if success {
		m.sourceStatus.LastSuccessAt = now
	}
	m.sourceMu.Unlock()
}

func (m *Manager) requestRefresh() {
	m.refreshPendingMu.Lock()
	wasPending := m.refreshSeq != m.refreshConsumed
	m.refreshSeq++
	m.refreshPendingMu.Unlock()
	if wasPending {
		return
	}
	select {
	case m.refreshCh <- struct{}{}:
	default:
	}
}

// takeRefreshRequest consumes one coalesced refresh request. Keeping the
// request sequence separate from the wake-up channel prevents a request that
// arrives while a refresh is starting or running from being lost.
func (m *Manager) takeRefreshRequest() bool {
	m.refreshPendingMu.Lock()
	defer m.refreshPendingMu.Unlock()
	if m.refreshSeq == m.refreshConsumed {
		return false
	}
	m.refreshConsumed = m.refreshSeq
	return true
}

func (m *Manager) triggerSourceRefresh() {
	if m.demo {
		m.refreshDemoNodes()
		return
	}
	m.requestRefresh()
}

func (m *Manager) refreshLoop(ctx context.Context) {
	ctx = nonNilContext(ctx)
	ticker := time.NewTicker(m.refreshInterval())
	defer ticker.Stop()
	defer func() {
		m.refreshPendingMu.Lock()
		m.refreshConsumed = m.refreshSeq
		m.refreshPendingMu.Unlock()
		// Do not leave a queued indicator behind when the manager is shutting
		// down before the pending request can be serviced.
		m.sourceMu.Lock()
		m.sourceStatus.Refreshing = false
		m.sourceMu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.requestRefresh()
		case <-m.refreshCh:
			for m.takeRefreshRequest() {
				m.refreshNodes(ctx, false)
				if ctx.Err() != nil {
					return
				}
			}
		}
	}
}

type sourceFetchResult struct {
	displayURL string
	attempt    VPNGateSourceAttempt
	nodes      []*node.Node
}

type retainedCandidate struct {
	node               *node.Node
	protected          bool
	prevAliveAt        time.Time
	prevTunnelVerified time.Time
}

func (m *Manager) refreshNodes(ctx context.Context, foreground bool) []*node.Node {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()
	ctx = nonNilContext(ctx)

	if m.demo {
		m.refreshDemoNodes()
		return m.candidateSnapshot()
	}
	if foreground {
		for _, slot := range m.allSlots() {
			if !slot.isEnabled() {
				continue
			}
			slot.mu.Lock()
			connected := slot.state == StateConnected
			slot.mu.Unlock()
			if !connected {
				slot.setState(StateFetching, "")
			}
		}
	}
	sources := m.beginSourceRefresh()
	if m.cfg.BuiltinMirrors {
		discovered := m.discoverOfficialMirrors(ctx)
		sources = appendBuiltinSources(sources, discovered, m.builtinCSVURLs)
	}
	results := m.fetchAllSources(ctx, sources)

	attempts := make([]VPNGateSourceAttempt, 0, len(results))
	succeededURLs := make([]string, 0, len(results))
	fetchedSets := make([][]*node.Node, 0, len(results))
	for _, res := range results {
		if res.attempt.URL == "" {
			continue
		}
		attempts = append(attempts, res.attempt)
		if res.attempt.OK {
			succeededURLs = append(succeededURLs, res.displayURL)
			fetchedSets = append(fetchedSets, res.nodes)
		}
	}

	if ctx.Err() != nil {
		return m.fallbackCachedNodes(ctx, attempts, false)
	}
	if len(succeededURLs) == 0 {
		logx.Warn("all VPNGate sources failed; falling back to cached nodes")
		return m.fallbackCachedNodes(ctx, attempts, true)
	}

	now := m.now().UTC()
	nowStr := now.Format(time.RFC3339)

	existing := m.existingNodesForMerge()
	existingByKey := indexNodesByDedupKey(existing)
	fresh, freshKeys := mergeFetchedNodes(fetchedSets, existingByKey, nowStr)
	fresh = m.preferProtectedNodes(m.preferRecentlyVerified(node.SortByScore(fresh)))
	if m.cfg.MaxScanRows > 0 && len(fresh) > m.cfg.MaxScanRows {
		fresh = fresh[:m.cfg.MaxScanRows]
		freshKeys = indexNodeKeys(fresh)
	}

	ttl := m.nodeHistoryTTL()
	retained := m.collectRetainedHistory(existing, freshKeys, now, ttl)
	if m.cfg.MaxScanRows > 0 {
		if len(fresh) >= m.cfg.MaxScanRows {
			retained = filterPreferredRetained(retained)
		}
		if len(retained) > m.cfg.MaxScanRows {
			retained = retained[:m.cfg.MaxScanRows]
		}
	}

	toBench := make([]*node.Node, 0, len(fresh)+len(retained))
	toBench = append(toBench, fresh...)
	for _, item := range retained {
		toBench = append(toBench, item.node)
	}

	summary := currentSourceSummary(succeededURLs)
	logx.Info("benchmarking candidates",
		"source", summary,
		"sources_ok", len(succeededURLs),
		"sources_total", len(sources),
		"fresh", len(fresh),
		"history_candidates", len(retained),
		"count", len(toBench),
	)
	m.runBenchmark(ctx, toBench)
	if ctx.Err() != nil {
		return m.fallbackCachedNodes(ctx, attempts, false)
	}
	for _, n := range toBench {
		if n != nil && n.Tested && n.LatencyMS > 0 {
			n.LastTCPReachableAt = nowStr
		}
	}

	keptRetained := selectAliveRetained(retained, now, ttl)
	candidates, retainedCount := m.assembleCandidatePool(fresh, keptRetained, m.cfg.MaxScanRows, now, ttl)

	if err := m.store.SaveNodes(candidates); err != nil {
		logx.Warn("save nodes failed", "err", err)
	}
	if ctx.Err() != nil {
		return m.fallbackCachedNodes(ctx, attempts, false)
	}
	m.setCandidatePool(candidates)
	m.finishSourceRefresh(attempts, summary, true)
	logx.Info("VPNGate sources aggregated",
		"source", summary,
		"sources_ok", len(succeededURLs),
		"sources_total", len(sources),
		"fresh", len(fresh),
		"retained", retainedCount,
		"nodes", len(candidates),
	)
	m.enrichPurity(ctx, candidates)
	return candidates
}

func (m *Manager) fetchAllSources(ctx context.Context, sources []sourceEndpoint) []sourceFetchResult {
	results := make([]sourceFetchResult, len(sources))
	if len(sources) == 0 {
		return results
	}
	timeout := m.fetchTimeout()
	validationTimeout := mirrorValidationTimeout(timeout)
	client := vpngate.NewClient(m.fetchUpstream, timeout)
	builtinTimeout := timeout
	if builtinTimeout > builtinSourceFetchMax {
		builtinTimeout = builtinSourceFetchMax
	}
	builtinClient := client
	if builtinTimeout != timeout {
		builtinClient = vpngate.NewClient(m.fetchUpstream, builtinTimeout)
	}

	concurrency := maxSourceFetchConcurrency
	if len(sources) < concurrency {
		concurrency = len(sources)
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, source := range sources {
		i, source := i, source
		wg.Add(1)
		go func() {
			defer wg.Done()
			displayURL := redactSourceURL(source.URL)
			attempt := VPNGateSourceAttempt{URL: displayURL}
			finish := func(errMsg string) {
				attempt.Error = errMsg
				attempt.FinishedAt = m.now().Format(time.RFC3339)
				results[i] = sourceFetchResult{displayURL: displayURL, attempt: attempt}
			}

			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				finish(ctx.Err().Error())
				return
			}
			defer func() { <-sem }()

			if err := ctx.Err(); err != nil {
				finish(err.Error())
				return
			}
			if source.Origin != "" {
				if err := m.validateMirror(ctx, source.Origin, validationTimeout); err != nil {
					logx.Warn("VPNGate mirror rejected", "url", displayURL, "err", err)
					finish(err.Error())
					return
				}
			}

			fetchClient := client
			if source.Builtin {
				fetchClient = builtinClient
			}
			raw, err := fetchClient.Fetch(ctx, source.URL)
			if err != nil {
				logx.Warn("VPNGate source fetch failed", "url", displayURL, "err", err)
				finish(err.Error())
				return
			}
			parsed, err := vpngate.Parse(raw)
			if err != nil {
				logx.Warn("VPNGate source parse failed", "url", displayURL, "err", err)
				finish("parse: " + err.Error())
				return
			}
			if len(parsed) == 0 {
				logx.Warn("VPNGate source returned no valid nodes", "url", displayURL)
				finish("parse: no valid nodes")
				return
			}
			attempt.OK = true
			attempt.FinishedAt = m.now().Format(time.RFC3339)
			results[i] = sourceFetchResult{
				displayURL: displayURL,
				attempt:    attempt,
				nodes:      parsed,
			}
		}()
	}
	wg.Wait()
	return results
}

func (m *Manager) fallbackCachedNodes(ctx context.Context, attempts []VPNGateSourceAttempt, enrich bool) []*node.Node {
	// An in-memory pool may be newer than the last successful disk write.
	// Keep it authoritative during a transient source outage; only fall back
	// to the persisted list when no candidate cache exists yet.
	cached := m.candidateSnapshot()
	if len(cached) == 0 {
		persisted, err := m.store.LoadNodes()
		if err == nil && len(persisted) > 0 {
			cached = persisted
			m.setCandidatePool(cached)
		} else if err != nil {
			logx.Debug("cached VPNGate nodes unavailable", "err", err)
		}
	}
	m.finishSourceRefresh(attempts, "", false)
	if enrich && ctx.Err() == nil {
		m.enrichPurity(ctx, cached)
	}
	return cached
}

func (m *Manager) existingNodesForMerge() []*node.Node {
	if cached := m.candidateSnapshot(); len(cached) > 0 {
		return cached
	}
	persisted, err := m.store.LoadNodes()
	if err != nil {
		return nil
	}
	return persisted
}

func mergeFetchedNodes(sets [][]*node.Node, existingByKey map[string]*node.Node, nowStr string) ([]*node.Node, map[string]struct{}) {
	byKey := make(map[string]*node.Node)
	order := make([]string, 0)
	for _, set := range sets {
		for _, n := range set {
			if n == nil {
				continue
			}
			key := nodeDedupKey(n)
			if prev, exists := byKey[key]; !exists {
				byKey[key] = cloneNode(n)
				order = append(order, key)
			} else if preferFetchedNode(n, prev) {
				byKey[key] = cloneNode(n)
			}
		}
	}

	merged := make([]*node.Node, 0, len(order))
	keys := make(map[string]struct{}, len(order))
	for _, key := range order {
		n := byKey[key]
		n.LastSeenAt = nowStr
		if old, ok := existingByKey[key]; ok && old != nil {
			n.LastAliveAt = old.LastAliveAt
			n.LastTunnelVerifiedAt = old.LastTunnelVerifiedAt
			n.LastTCPReachableAt = old.LastTCPReachableAt
		}
		merged = append(merged, n)
		keys[key] = struct{}{}
	}
	return merged, keys
}

func (m *Manager) collectRetainedHistory(existing []*node.Node, freshKeys map[string]struct{}, now time.Time, ttl time.Duration) []retainedCandidate {
	if ttl <= 0 || len(existing) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(existing))
	retained := make([]retainedCandidate, 0)

	for _, old := range existing {
		if old == nil || old.ConfigText == "" {
			continue
		}
		key := nodeDedupKey(old)
		if _, inFresh := freshKeys[key]; inFresh {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		protected := m.isProtectedNode(old)
		if !protected && m.isBlacklisted(old) {
			continue
		}

		aliveAt, hasAliveAt := parseNodeTime(old.LastAliveAt)
		tunnelVerifiedAt, hasTunnelVerifiedAt := recentTunnelVerifiedAt(old, now, ttl)
		seenAt, hasSeenAt := parseNodeTime(old.LastSeenAt)
		if !protected {
			// Retain nodes with prior evidence, but keep TCP reachability and
			// real tunnel health separate: legacy LastAliveAt can only act as
			// an eviction timestamp and never proves tunnel verification.
			tcpReachableAt, hasTCPReachableAt := parseNodeTime(old.LastTCPReachableAt)
			if !hasTCPReachableAt && old.Tested && old.LatencyMS > 0 {
				tcpReachableAt, hasTCPReachableAt = aliveAt, hasAliveAt
			}
			hasTCPHistory := hasTCPReachableAt || (old.Tested && old.LatencyMS > 0)
			hasLiveness := hasTunnelVerifiedAt || hasAliveAt || hasTCPHistory
			if !hasLiveness {
				continue
			}
			refTime := tcpReachableAt
			hasRef := hasTCPReachableAt
			if hasTunnelVerifiedAt {
				refTime = tunnelVerifiedAt
				hasRef = true
			}
			if !hasRef && hasAliveAt {
				refTime = aliveAt
				hasRef = true
			}
			if !hasRef && hasSeenAt {
				refTime = seenAt
				hasRef = true
			}
			if hasRef && now.Sub(refTime) > ttl {
				continue
			}
		}

		cloned := cloneNode(old)
		cloned.Tested = false
		cloned.LatencyMS = 0
		retained = append(retained, retainedCandidate{
			node:               cloned,
			protected:          protected,
			prevAliveAt:        aliveAt,
			prevTunnelVerified: tunnelVerifiedAt,
		})
	}

	sort.SliceStable(retained, func(i, j int) bool {
		if retained[i].protected != retained[j].protected {
			return retained[i].protected
		}
		iVerified := !retained[i].prevTunnelVerified.IsZero()
		jVerified := !retained[j].prevTunnelVerified.IsZero()
		if iVerified != jVerified {
			return iVerified
		}
		if iVerified && !retained[i].prevTunnelVerified.Equal(retained[j].prevTunnelVerified) {
			return retained[i].prevTunnelVerified.After(retained[j].prevTunnelVerified)
		}
		if !retained[i].prevAliveAt.Equal(retained[j].prevAliveAt) {
			return retained[i].prevAliveAt.After(retained[j].prevAliveAt)
		}
		return retained[i].node.Score > retained[j].node.Score
	})
	return retained
}

func filterPreferredRetained(items []retainedCandidate) []retainedCandidate {
	out := make([]retainedCandidate, 0, len(items))
	for _, item := range items {
		if item.protected || !item.prevTunnelVerified.IsZero() {
			out = append(out, item)
		}
	}
	return out
}

func selectAliveRetained(items []retainedCandidate, now time.Time, ttl time.Duration) []retainedCandidate {
	kept := make([]retainedCandidate, 0, len(items))
	for _, item := range items {
		n := item.node
		if n == nil {
			continue
		}
		if n.Tested && n.LatencyMS > 0 {
			kept = append(kept, item)
			continue
		}
		if item.protected {
			kept = append(kept, item)
			continue
		}
		graceAt := item.prevTunnelVerified
		if graceAt.IsZero() {
			graceAt = item.prevAliveAt
		}
		if isUDPProto(n.RemoteProto) && ttl > 0 && !graceAt.IsZero() && !graceAt.After(now) && now.Sub(graceAt) <= ttl {
			kept = append(kept, item)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].protected != kept[j].protected {
			return kept[i].protected
		}
		iReachable := kept[i].node.Tested && kept[i].node.LatencyMS > 0
		jReachable := kept[j].node.Tested && kept[j].node.LatencyMS > 0
		if iReachable != jReachable {
			return iReachable
		}
		if iReachable && kept[i].node.LatencyMS != kept[j].node.LatencyMS {
			return kept[i].node.LatencyMS < kept[j].node.LatencyMS
		}
		if !kept[i].prevTunnelVerified.Equal(kept[j].prevTunnelVerified) {
			return kept[i].prevTunnelVerified.After(kept[j].prevTunnelVerified)
		}
		if !kept[i].prevAliveAt.Equal(kept[j].prevAliveAt) {
			return kept[i].prevAliveAt.After(kept[j].prevAliveAt)
		}
		return kept[i].node.Score > kept[j].node.Score
	})
	return kept
}

func (manager *Manager) preferProtectedNodes(nodes []*node.Node) []*node.Node {
	protected := make([]*node.Node, 0, len(nodes))
	remaining := make([]*node.Node, 0, len(nodes))
	for _, candidate := range nodes {
		if manager.isProtectedNode(candidate) {
			protected = append(protected, candidate)
		} else {
			remaining = append(remaining, candidate)
		}
	}
	return append(protected, remaining...)
}

func (manager *Manager) assembleCandidatePool(fresh []*node.Node, retained []retainedCandidate, maxRows int, now time.Time, ttl time.Duration) ([]*node.Node, int) {
	type poolCandidate struct {
		node       *node.Node
		protected  bool
		retained   bool
		verifiedAt time.Time
	}
	pool := make([]poolCandidate, 0, len(fresh)+len(retained))
	for _, candidate := range fresh {
		if candidate != nil {
			protected := manager.isProtectedNode(candidate)
			var verifiedAt time.Time
			if protected || !manager.isBlacklisted(candidate) {
				verifiedAt, _ = recentTunnelVerifiedAt(candidate, now, ttl)
			}
			pool = append(pool, poolCandidate{node: candidate, protected: protected, verifiedAt: verifiedAt})
		}
	}
	for _, item := range retained {
		if item.node != nil {
			var verifiedAt time.Time
			if item.protected || !manager.isBlacklisted(item.node) {
				verifiedAt, _ = recentTunnelVerifiedAt(item.node, now, ttl)
			}
			pool = append(pool, poolCandidate{node: item.node, protected: item.protected, retained: true, verifiedAt: verifiedAt})
		}
	}
	sort.SliceStable(pool, func(leftIndex, rightIndex int) bool {
		if pool[leftIndex].protected != pool[rightIndex].protected {
			return pool[leftIndex].protected
		}
		if pool[leftIndex].protected {
			return false
		}
		iVerified := !pool[leftIndex].verifiedAt.IsZero()
		jVerified := !pool[rightIndex].verifiedAt.IsZero()
		if iVerified != jVerified {
			return iVerified
		}
		if iVerified && !pool[leftIndex].verifiedAt.Equal(pool[rightIndex].verifiedAt) {
			return pool[leftIndex].verifiedAt.After(pool[rightIndex].verifiedAt)
		}
		if pool[leftIndex].retained != pool[rightIndex].retained {
			return !pool[leftIndex].retained
		}
		return false
	})
	if maxRows > 0 && len(pool) > maxRows {
		pool = pool[:maxRows]
	}
	out := make([]*node.Node, 0, len(pool))
	retainedCount := 0
	for _, candidate := range pool {
		out = append(out, candidate.node)
		if candidate.retained {
			retainedCount++
		}
	}
	return node.SortByScore(out), retainedCount
}

func currentSourceSummary(succeeded []string) string {
	switch len(succeeded) {
	case 0:
		return ""
	case 1:
		return succeeded[0]
	default:
		return fmt.Sprintf("%s (+%d)", succeeded[0], len(succeeded)-1)
	}
}

func nodeDedupKey(n *node.Node) string {
	if n == nil {
		return ""
	}
	if ip := strings.TrimSpace(n.IP); ip != "" {
		return "ip:" + ip
	}
	return candidateKey(n)
}

func preferFetchedNode(candidate, existing *node.Node) bool {
	return candidate.Score > existing.Score
}

func indexNodesByDedupKey(nodes []*node.Node) map[string]*node.Node {
	idx := make(map[string]*node.Node, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		key := nodeDedupKey(n)
		if _, exists := idx[key]; !exists {
			idx[key] = n
		}
	}
	return idx
}

func indexNodeKeys(nodes []*node.Node) map[string]struct{} {
	idx := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		idx[nodeDedupKey(n)] = struct{}{}
	}
	return idx
}

func isSameNode(a, b *node.Node) bool {
	if a == nil || b == nil {
		return false
	}
	if a.IP != "" && b.IP != "" && a.IP == b.IP {
		return true
	}
	return a.HostName != "" && b.HostName != "" && a.HostName == b.HostName
}

func isUDPProto(proto string) bool {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "", "udp", "udp4":
		return true
	default:
		return false
	}
}

func parseNodeTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func recentTunnelVerifiedAt(candidate *node.Node, now time.Time, ttl time.Duration) (time.Time, bool) {
	if candidate == nil || ttl <= 0 {
		return time.Time{}, false
	}
	verifiedAt, ok := parseNodeTime(candidate.LastTunnelVerifiedAt)
	if !ok {
		return time.Time{}, false
	}
	if verifiedAt.After(now) || now.Sub(verifiedAt) > ttl {
		return time.Time{}, false
	}
	return verifiedAt, true
}

func (m *Manager) now() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc()
	}
	return time.Now()
}

func (m *Manager) nodeHistoryTTL() time.Duration {
	if m.cfg.NodeHistoryTTL < 0 {
		return 0
	}
	if m.cfg.NodeHistoryTTL > 0 {
		return m.cfg.NodeHistoryTTL
	}
	return config.DefaultNodeHistoryTTL
}

func (m *Manager) runBenchmark(ctx context.Context, nodes []*node.Node) {
	if len(nodes) == 0 {
		return
	}
	runner := m.benchRunner
	if runner == nil {
		runner = benchmark.Run
	}
	runner(ctx, nodes, m.benchConcurrency(), m.benchTimeout())
}

// markNodeAlive updates the verified liveness timestamp for a node that just
// passed a real tunnel health check so it can be incrementally retained even
// when it temporarily rotates out of the VPNGate feed.
func (m *Manager) markNodeAlive(n *node.Node) {
	if n == nil {
		return
	}
	nowStr := m.now().UTC().Format(time.RFC3339)

	for _, slot := range m.allSlots() {
		slot.mu.Lock()
		if slot.current != nil && isSameNode(slot.current, n) {
			c := cloneNode(slot.current)
			c.LastAliveAt = nowStr
			c.LastTunnelVerifiedAt = nowStr
			slot.current = c
		}
		slot.mu.Unlock()
	}

	key := nodeDedupKey(n)
	m.candidateMu.Lock()
	updated := false
	next := make([]*node.Node, len(m.candidatePool))
	for i, item := range m.candidatePool {
		if item != nil && nodeDedupKey(item) == key {
			c := cloneNode(item)
			c.LastAliveAt = nowStr
			c.LastTunnelVerifiedAt = nowStr
			next[i] = c
			updated = true
		} else {
			next[i] = item
		}
	}
	if updated {
		m.candidatePool = next
	}
	m.candidateMu.Unlock()
	m.recordNodeVerifiedSuccess(n)
}

func (m *Manager) fetchTimeout() time.Duration {
	if m.cfg.FetchTimeout > 0 {
		return m.cfg.FetchTimeout
	}
	return 30 * time.Second
}

func mirrorValidationTimeout(fetchTimeout time.Duration) time.Duration {
	const max = 5 * time.Second
	if fetchTimeout <= 0 || fetchTimeout > max {
		return max
	}
	return fetchTimeout
}

func (m *Manager) benchConcurrency() int {
	if m.cfg.BenchConcurrency > 0 {
		return m.cfg.BenchConcurrency
	}
	return 1
}

func (m *Manager) benchTimeout() time.Duration {
	if m.cfg.BenchTimeout > 0 {
		return m.cfg.BenchTimeout
	}
	return 10 * time.Second
}

func nonNilContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (m *Manager) setCandidatePool(nodes []*node.Node) {
	clean := make([]*node.Node, 0, len(nodes))
	for _, n := range nodes {
		if n != nil {
			clean = append(clean, cloneNode(n))
		}
	}
	m.candidateMu.Lock()
	m.candidatePool = clean
	m.candidateMu.Unlock()
	m.broadcastCandidates()
}

func (m *Manager) candidateSnapshot() []*node.Node {
	m.candidateMu.RLock()
	defer m.candidateMu.RUnlock()
	return append([]*node.Node(nil), m.candidatePool...)
}
