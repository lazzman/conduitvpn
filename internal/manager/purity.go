package manager

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"conduitvpn/internal/logx"
	"conduitvpn/internal/node"
	"conduitvpn/internal/purity"
)

func (m *Manager) enrichPurity(ctx context.Context, nodes []*node.Node) {
	if m.demo || m.purityLookup == nil || len(nodes) == 0 {
		return
	}
	ips := uniqueNodeIPs(nodes)
	if len(ips) == 0 {
		return
	}
	m.purityRunMu.Lock()
	m.purityQueued = mergeUniqueStrings(m.purityQueued, ips)
	if m.purityRunning {
		m.purityRunMu.Unlock()
		return
	}
	m.purityRunning = true
	m.purityRunMu.Unlock()
	go m.runPurityWorker(ctx)
}

func (m *Manager) runPurityWorker(ctx context.Context) {
	stopped := false
	defer func() {
		if stopped {
			return
		}
		m.purityRunMu.Lock()
		m.purityQueued = nil
		m.purityPending.Store(0)
		m.purityRunning = false
		m.purityRunMu.Unlock()
	}()
	for {
		m.purityRunMu.Lock()
		if ctx.Err() != nil || len(m.purityQueued) == 0 {
			if ctx.Err() != nil {
				m.purityQueued = nil
			}
			m.purityPending.Store(0)
			m.purityRunning = false
			stopped = true
			m.purityRunMu.Unlock()
			return
		}
		ips := m.purityQueued
		m.purityQueued = nil
		m.purityRunMu.Unlock()

		m.lookupPurityIPs(ctx, ips)
	}
}

func (m *Manager) lookupPurity(ctx context.Context, nodes []*node.Node) {
	m.lookupPurityIPs(ctx, uniqueNodeIPs(nodes))
	m.purityPending.Store(0)
}

func (m *Manager) lookupPurityIPs(ctx context.Context, ips []string) {
	pending := make([]string, 0, len(ips))
	m.purityMu.Lock()
	cache := m.loadPurityCache()
	now := time.Now()
	for _, ip := range ips {
		if rec, ok := cache[ip]; ok && rec.Fresh(now) {
			continue
		}
		pending = append(pending, ip)
	}
	m.purityMu.Unlock()
	if len(pending) == 0 {
		logx.Info("purity lookup skipped", "cached", len(ips))
		return
	}

	m.purityPending.Store(int32(len(pending)))
	logx.Info("purity lookup started", "count", len(pending))

	updatedAny := false
	for i, ip := range pending {
		if ctx.Err() != nil {
			logx.Warn("purity lookup canceled", "done", i, "count", len(pending))
			return
		}
		rec, err := m.purityLookup(ctx, ip)
		for errors.Is(err, purity.ErrRateLimited) {
			wait := purity.RetryAfter(err)
			logx.Warn("purity lookup rate limited", "ip", ip, "ttl", wait.String())
			select {
			case <-ctx.Done():
				logx.Warn("purity lookup canceled", "done", i, "count", len(pending))
				return
			case <-time.After(wait):
			}
			rec, err = m.purityLookup(ctx, ip)
		}
		if ctx.Err() != nil {
			return
		}
		checked := time.Now().UTC().Format(time.RFC3339)
		m.purityMu.Lock()
		cache := m.loadPurityCache()
		if err != nil {
			cache[ip] = purity.Record{Error: err.Error(), CheckedAt: checked}
			logx.Warn("purity lookup failed", "ip", ip, "err", err)
		} else {
			rec.CheckedAt = checked
			cache[ip] = rec
			updatedAny = true
			logx.Debug("purity lookup ok", "ip", ip, "source", rec.Source, "hosting", rec.Hosting)
		}
		if err := m.store.SavePurity(cache); err != nil {
			logx.Warn("save purity cache failed", "err", err)
		}
		if left := int32(len(pending) - i - 1); left > 0 {
			m.purityPending.Store(left)
		}
		m.purityMu.Unlock()
	}
	logx.Info("purity lookup finished", "count", len(pending))
	if updatedAny {
		for _, s := range m.allSlots() {
			if !s.isEnabled() {
				continue
			}
			mode, _, _ := s.routeConfig()
			if mode == "country" && s.currentNode() == nil {
				s.notifyCandidates()
			}
		}
	}
}

func (m *Manager) effectiveCountryCode(n *node.Node, cache map[string]purity.Record) string {
	if n == nil {
		return ""
	}
	if rec, ok := cache[n.IP]; ok && rec.Error == "" {
		if cc := strings.ToUpper(strings.TrimSpace(rec.Country)); cc != "" {
			return cc
		}
	}
	return strings.ToUpper(strings.TrimSpace(n.CountryShort))
}

func uniqueNodeIPs(nodes []*node.Node) []string {
	ips := make([]string, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		if n == nil || n.IP == "" {
			continue
		}
		if _, ok := seen[n.IP]; ok {
			continue
		}
		seen[n.IP] = struct{}{}
		ips = append(ips, n.IP)
	}
	return ips
}

func mergeUniqueStrings(existing, incoming []string) []string {
	if len(incoming) == 0 {
		return existing
	}
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	out := make([]string, 0, len(existing)+len(incoming))
	for _, s := range existing {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, s := range incoming {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func (m *Manager) loadPurityCache() map[string]purity.Record {
	cache, err := m.store.LoadPurity()
	if err != nil || cache == nil {
		if err != nil {
			logx.Warn("load purity cache failed", "err", err)
		}
		return map[string]purity.Record{}
	}
	return cache
}

func (m *Manager) preferNonHosting(nodes []*node.Node) []*node.Node {
	if len(nodes) < 2 {
		return nodes
	}
	m.purityMu.Lock()
	cache := m.loadPurityCache()
	m.purityMu.Unlock()
	preferred := make([]*node.Node, 0, len(nodes))
	rest := make([]*node.Node, 0, len(nodes))
	for _, n := range nodes {
		rec, ok := cache[n.IP]
		if ok && rec.Error == "" && !rec.Hosting {
			preferred = append(preferred, n)
			continue
		}
		rest = append(rest, n)
	}
	return append(m.preferRecentlyVerified(preferred), m.preferRecentlyVerified(rest)...)
}

// preferRecentlyVerified keeps the existing order for unverified nodes while
// moving recently healthy tunnel nodes ahead of TCP-only candidates. This is a
// preference, not an eligibility rule: a node without health history remains
// available for failover.
func (manager *Manager) preferRecentlyVerified(nodes []*node.Node) []*node.Node {
	if len(nodes) < 2 {
		return nodes
	}
	now := manager.now().UTC()
	ttl := manager.nodeHistoryTTL()
	verifiedTimes := make(map[*node.Node]time.Time, len(nodes))
	for _, candidate := range nodes {
		if candidate != nil && !manager.isBlacklisted(candidate) {
			verifiedTimes[candidate], _ = recentTunnelVerifiedAt(candidate, now, ttl)
		}
	}
	out := append([]*node.Node(nil), nodes...)
	sort.SliceStable(out, func(leftIndex, rightIndex int) bool {
		iAt := verifiedTimes[out[leftIndex]]
		jAt := verifiedTimes[out[rightIndex]]
		iOK := !iAt.IsZero()
		jOK := !jAt.IsZero()
		if iOK != jOK {
			return iOK
		}
		if iOK && !iAt.Equal(jAt) {
			return iAt.After(jAt)
		}
		iDeadTCP := isKnownDeadTCP(out[leftIndex])
		jDeadTCP := isKnownDeadTCP(out[rightIndex])
		if iDeadTCP != jDeadTCP {
			return !iDeadTCP
		}
		return false
	})
	return out
}

func isKnownDeadTCP(n *node.Node) bool {
	if n == nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(n.RemoteProto)), "tcp") && n.Tested && n.LatencyMS == 0
}

func (m *Manager) seedDemoPurity(nodes []*node.Node) {
	recs := map[string]purity.Record{
		"203.0.113.10": {Source: "isp", Country: "JP", Postal: "100-0001", City: "Tokyo", Region: "Tokyo", Org: "Demo ISP", Attrs: []string{"vpn"}, CheckedAt: "demo"},
		"203.0.113.20": {Source: "isp", Country: "KR", Postal: "03121", City: "Seoul", Org: "Demo Broadband", Attrs: []string{"vpn"}, CheckedAt: "demo"},
		"203.0.113.30": {Source: "hosting", Hosting: true, Country: "SG", Postal: "018956", City: "Singapore", Attrs: []string{"vpn", "hosting"}, CheckedAt: "demo"},
		"203.0.113.40": {Source: "business", Country: "DE", Postal: "60311", City: "Frankfurt", Attrs: []string{"vpn"}, CheckedAt: "demo"},
		"203.0.113.50": {Source: "hosting", Hosting: true, Country: "US", Postal: "10001", City: "New York", Attrs: []string{"vpn", "hosting"}, CheckedAt: "demo"},
	}
	if err := m.store.SavePurity(recs); err != nil {
		logx.Warn("save demo purity failed", "err", err)
	}
}
