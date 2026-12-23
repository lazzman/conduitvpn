package netfix

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestApplyChunksMultiportRulesAndSurfacesErrors(t *testing.T) {
	origIPT := netfixIPTablesRun
	origIP := netfixIPRun
	origOut := netfixIPOutput
	t.Cleanup(func() {
		netfixIPTablesRun = origIPT
		netfixIPRun = origIP
		netfixIPOutput = origOut
	})

	netfixIPOutput = func(args ...string) ([]byte, error) {
		return []byte("default via 172.17.0.1 dev eth0\n"), nil
	}
	netfixIPRun = func(args ...string) error { return nil }

	var added [][]string
	failAdd := false
	netfixIPTablesRun = func(args ...string) error {
		if len(args) >= 3 && args[2] == "-C" {
			return errors.New("missing")
		}
		if len(args) >= 3 && args[2] == "-A" {
			if failAdd {
				return errors.New("iptables failed")
			}
			added = append(added, append([]string(nil), args...))
		}
		return nil
	}

	var tcpPorts []string
	for i := 0; i < 20; i++ {
		tcpPorts = append(tcpPorts, fmt.Sprint(8000+i))
	}
	// Duplicate ports should be deduplicated cleanly.
	tcpPorts = append(tcpPorts, "8000", "8001")
	udpPorts := []string{"8443", "8444"}

	if err := Apply(tcpPorts, udpPorts); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	var tcpChunks, udpChunks int
	for _, rule := range added {
		joined := strings.Join(rule, " ")
		if strings.Contains(joined, "-p tcp") {
			tcpChunks++
			for i, tok := range rule {
				if tok == "--dports" && i+1 < len(rule) {
					if n := len(strings.Split(rule[i+1], ",")); n > maxMultiportPorts {
						t.Fatalf("tcp chunk exceeded %d ports: %d (%s)", maxMultiportPorts, n, rule[i+1])
					}
				}
			}
		}
		if strings.Contains(joined, "-p udp") {
			udpChunks++
		}
	}
	if tcpChunks != 2 {
		t.Fatalf("expected 2 tcp chunks for 20 unique ports, got %d (rules=%v)", tcpChunks, added)
	}
	if udpChunks != 1 {
		t.Fatalf("expected 1 udp chunk, got %d", udpChunks)
	}

	failAdd = true
	if err := Apply([]string{"8787"}, nil); err == nil {
		t.Fatal("expected Apply to return error when iptables -A fails")
	}
}
