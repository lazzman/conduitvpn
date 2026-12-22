package vpngate

import (
	"net/url"
	"strings"
	"testing"
)

func TestBuiltinCSVFeedURLsValidAndUnique(t *testing.T) {
	urls := BuiltinCSVFeedURLs()
	if len(urls) == 0 {
		t.Fatal("BuiltinCSVFeedURLs returned empty slice")
	}
	seen := make(map[string]struct{}, len(urls))
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" {
			t.Fatalf("invalid built-in CSV feed URL: %q (err=%v)", raw, err)
		}
		if _, err := MirrorSourceOrigin(raw); err != nil {
			t.Fatalf("MirrorSourceOrigin(%q) failed: %v", raw, err)
		}
		if _, dup := seen[raw]; dup {
			t.Fatalf("duplicate built-in CSV feed URL: %q", raw)
		}
		seen[raw] = struct{}{}
	}
	// Mutating the returned slice must not affect subsequent calls.
	urls[0] = "https://mutated.example/bad.csv"
	again := BuiltinCSVFeedURLs()
	if again[0] == "https://mutated.example/bad.csv" {
		t.Fatal("BuiltinCSVFeedURLs did not return a defensive copy")
	}
}

func TestParseOfficialMirrorListExtractsMirrorsAndIgnoresFooterLinks(t *testing.T) {
	html := `<!doctype html><html><body>
<span id="Label1"><ul class='listBigArrow'>
<li><strong><a href='http://150.40.105.3:24869/en/' target='_blank'>http://150.40.105.3:24869/en/</a></strong>&nbsp;(Mirror location: Croatia)</li>
<li><strong><a href='http://KD014101010239.ppp-bb.dion.ne.jp:8895/en/' target='_blank'>http://KD014101010239.ppp-bb.dion.ne.jp:8895/en/</a></strong>&nbsp;(Mirror location: Japan)</li>
<li><strong><a href='http://150.40.105.3:24869/cn/' target='_blank'>duplicate</a></strong></li>
<li><strong><a href='https://www.vpngate.net/en/' target='_blank'>primary</a></strong></li>
<li><strong><a href='http://150.40.105.4:48555/en/'>m3</a></strong></li>
<li><strong><a href='http://150.40.105.5:32536/en/'>m4</a></strong></li>
<li><strong><a href='http://60.121.145.71:65265/en/'>m5</a></strong></li>
<li><strong><a href='http://220.102.175.247:47201/en/'>m6</a></strong></li>
<li><strong><a href='http://203.0.113.99:9999/en/'>m7-over-cap</a></strong></li>
</ul></span>
<footer>
  <a href="http://www.softether.org/">SoftEther</a>
  <a href="http://www.tsukuba.ac.jp/english/">Tsukuba</a>
  <a href="https://github.com/SoftEtherVPN/SoftEtherVPN/">GitHub</a>
</footer>
</body></html>`

	got := ParseOfficialMirrorList([]byte(html))
	want := []string{
		"http://150.40.105.3:24869",
		"http://kd014101010239.ppp-bb.dion.ne.jp:8895",
		"http://150.40.105.4:48555",
		"http://150.40.105.5:32536",
		"http://60.121.145.71:65265",
		"http://220.102.175.247:47201",
	}
	if len(got) != len(want) {
		t.Fatalf("ParseOfficialMirrorList len=%d (%#v), want %d (%#v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("mirror[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseOfficialMirrorListFallbackLines(t *testing.T) {
	html := strings.Join([]string{
		"<p>http://www.softether.org/</p>",
		"<p>http://150.40.105.5:32536/en/ (Mirror location: Croatia)</p>",
		"<p>http://60.121.145.71:65265/en/ (Mirror location: Japan)</p>",
	}, "\n")
	got := ParseOfficialMirrorList([]byte(html))
	if len(got) != 2 || got[0] != "http://150.40.105.5:32536" || got[1] != "http://60.121.145.71:65265" {
		t.Fatalf("fallback mirrors = %#v", got)
	}
}
