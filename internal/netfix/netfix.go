// Package netfix repairs reply routing under 方案 B.
//
// With redirect-gateway the container's /1 routes send *all* traffic
// through tun0 — including the HTTP responses of inbound services
// (web UI, proxy listener). External clients then never see a reply.
//
// The fix marks inbound connections to the service ports and routes the
// replies of those connections via the docker bridge (eth0), while
// freshly-initiated outbound traffic (the proxy) keeps egressing through
// the VPN via the main table.
package netfix

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"conduitvpn/internal/logx"
)

const mark = "0x1"
const table = "101"
const maxMultiportPorts = 15

var (
	netfixIPTablesRun = defaultRunIPTables
	netfixIPRun       = defaultRunIP
	netfixIPOutput    = defaultOutputIP
)

func defaultRunIPTables(args ...string) error {
	return exec.Command("iptables", args...).Run()
}

func defaultRunIP(args ...string) error {
	return exec.Command("ip", args...).Run()
}

func defaultOutputIP(args ...string) ([]byte, error) {
	return exec.Command("ip", args...).Output()
}

// chunkPorts deduplicates non-empty port entries and splits them into batches
// of at most size ports so each iptables -m multiport rule stays within Linux's
// 15-port kernel limit.
func chunkPorts(ports []string, size int) [][]string {
	if size < 1 {
		size = maxMultiportPorts
	}
	seen := make(map[string]bool, len(ports))
	unique := make([]string, 0, len(ports))
	for _, raw := range ports {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		unique = append(unique, p)
	}
	var chunks [][]string
	for i := 0; i < len(unique); i += size {
		end := i + size
		if end > len(unique) {
			end = len(unique)
		}
		chunks = append(chunks, unique[i:end])
	}
	return chunks
}

// Apply is idempotent: it only adds rules that are missing. tcpPorts/udpPorts
// are the service ports whose reply traffic must go via the docker bridge
// instead of the tunnel.
func Apply(tcpPorts, udpPorts []string) error {
	gw, dev, err := defaultGateway()
	if err != nil {
		return err
	}

	var errs []error
	enable := func(rule []string) {
		if err := netfixIPTablesRun(append([]string{"-t", "mangle", "-C"}, rule...)...); err != nil {
			if cerr := netfixIPTablesRun(append([]string{"-t", "mangle", "-A"}, rule...)...); cerr != nil {
				logx.Warn("netfix iptables add failed", "rule", strings.Join(rule, " "), "err", cerr)
				errs = append(errs, fmt.Errorf("iptables -A %s: %w", strings.Join(rule, " "), cerr))
			}
		}
	}

	// Mark inbound service connections (TCP + optional UDP) in <=15-port chunks
	// to obey Linux multiport limits, then mark their replies.
	for _, chunk := range chunkPorts(tcpPorts, maxMultiportPorts) {
		enable([]string{"PREROUTING", "-i", dev, "-p", "tcp", "-m", "multiport", "--dports", strings.Join(chunk, ","), "-j", "CONNMARK", "--set-mark", mark})
	}
	for _, chunk := range chunkPorts(udpPorts, maxMultiportPorts) {
		enable([]string{"PREROUTING", "-i", dev, "-p", "udp", "-m", "multiport", "--dports", strings.Join(chunk, ","), "-j", "CONNMARK", "--set-mark", mark})
	}
	enable([]string{"OUTPUT", "-m", "connmark", "--mark", mark, "-j", "MARK", "--set-mark", mark})

	// ip: route marked replies via the docker gateway.
	if err := netfixIPRun("rule", "add", "fwmark", mark, "table", table, "pref", "100"); err != nil {
		logx.Warn("netfix ip rule (may already exist)", "err", err)
	}
	if err := netfixIPRun("route", "add", "default", "via", gw, "dev", dev, "table", table); err != nil {
		logx.Warn("netfix ip route (may already exist)", "err", err)
	}
	return errors.Join(errs...)
}

// defaultGateway extracts the container's default gateway + interface,
// e.g. "default via 172.17.0.1 dev eth0".
func defaultGateway() (string, string, error) {
	out, err := netfixIPOutput("route", "show", "default")
	if err != nil {
		return "", "", fmt.Errorf("ip route show default: %w", err)
	}
	fields := strings.Fields(string(out))
	for i, f := range fields {
		if f == "via" && i+1 < len(fields) {
			gw := fields[i+1]
			for j := i + 2; j+1 < len(fields); j++ {
				if fields[j] == "dev" {
					return gw, fields[j+1], nil
				}
			}
		}
	}
	return "", "", fmt.Errorf("no default gateway found in %q", strings.TrimSpace(string(out)))
}
