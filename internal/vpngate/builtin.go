package vpngate

import (
	"net/url"
	"regexp"
	"strings"
)

// OfficialMirrorListURL is the VPNGate page that publishes the daily rotating
// list of official volunteer mirror sites.
const OfficialMirrorListURL = "https://www.vpngate.net/en/sites.aspx"

// MaxDiscoveredOfficialMirrors caps how many mirrors auto-discovery adds from
// sites.aspx so a single refresh stays fast and bounded.
const MaxDiscoveredOfficialMirrors = 6

var builtinCSVFeedURLs = []string{
	"https://raw.githubusercontent.com/GeorgeXie2333/vpngate-list-mirror/main/data/vpngate.csv",
	"https://raw.githubusercontent.com/sinspired/VpngateAPI/main/servers.csv",
	"https://cdn.jsdelivr.net/gh/GeorgeXie2333/vpngate-list-mirror@latest/data/vpngate.csv",
}

// BuiltinCSVFeedURLs returns a copy of the built-in public VPNGate CSV mirror
// endpoints. Each URL serves a full VPNGate /api/iphone/ compatible CSV file
// directly over HTTPS.
func BuiltinCSVFeedURLs() []string {
	return append([]string(nil), builtinCSVFeedURLs...)
}

var (
	mirrorListBlockRe = regexp.MustCompile(`(?is)<ul[^>]*class=['"][^'"]*listBigArrow[^'"]*['"][^>]*>(.*?)</ul>`)
	mirrorHrefRe      = regexp.MustCompile(`(?i)href=['"](https?://[^'"]+)['"]`)
)

// ParseOfficialMirrorList extracts normalized mirror origins from the HTML of
// https://www.vpngate.net/en/sites.aspx. It only reads links inside the mirror
// list block (or fallback lines carrying "Mirror location") so unrelated footer
// links on the page are never treated as mirrors.
func ParseOfficialMirrorList(raw []byte) []string {
	html := string(raw)
	var candidates []string
	if m := mirrorListBlockRe.FindStringSubmatch(html); len(m) == 2 {
		for _, hm := range mirrorHrefRe.FindAllStringSubmatch(m[1], -1) {
			if len(hm) == 2 {
				candidates = append(candidates, hm[1])
			}
		}
	}
	if len(candidates) == 0 {
		for _, line := range strings.Split(html, "\n") {
			if !strings.Contains(strings.ToLower(line), "mirror location") {
				continue
			}
			sources, _ := ParseMirrorText(line)
			candidates = append(candidates, sources...)
		}
	}

	out := make([]string, 0, MaxDiscoveredOfficialMirrors)
	seen := make(map[string]struct{}, MaxDiscoveredOfficialMirrors)
	for _, rawURL := range candidates {
		origin, err := NormalizeMirrorOrigin(rawURL)
		if err != nil {
			continue
		}
		if isOfficialVPNGateOrigin(origin) {
			continue
		}
		if _, dup := seen[origin]; dup {
			continue
		}
		seen[origin] = struct{}{}
		out = append(out, origin)
		if len(out) >= MaxDiscoveredOfficialMirrors {
			break
		}
	}
	return out
}

func isOfficialVPNGateOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "vpngate.net" || host == "www.vpngate.net"
}
