package inbound

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"conduitvpn/internal/egress"
	"conduitvpn/internal/logx"
	"conduitvpn/internal/proxy"
	"conduitvpn/internal/state"
)

const (
	singboxCheckTimeout   = 5 * time.Second
	maxSingboxRespawnWait = 30 * time.Second
)

// singboxTarget describes how sing-box routes traffic for one RouteGroup.
type singboxTarget struct {
	GroupID     string
	RoutingMark int // Linux SO_MARK when > 0
	BridgePort  int // loopback SOCKS5 port when RoutingMark == 0
}

func formatSingboxDNSAddress(dnsServer string, preferTCP bool) string {
	s := strings.TrimSpace(dnsServer)
	if s == "" {
		s = "8.8.8.8"
	}
	if strings.Contains(s, "://") {
		if preferTCP && strings.HasPrefix(strings.ToLower(s), "udp://") {
			return "tcp://" + s[len("udp://"):]
		}
		return s
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host = strings.Trim(s, "[]")
		port = "53"
	}
	if preferTCP {
		return "tcp://" + net.JoinHostPort(host, port)
	}
	return "udp://" + net.JoinHostPort(host, port)
}

// buildSingboxConfig constructs a complete sing-box configuration hosting all
// enabled VLESS, VMess, and Hysteria2 inbounds and routing both data and DNS
// for each inbound tag to its bound RouteGroup outbound.
func buildSingboxConfig(dataDir, dnsServer string, items []state.Inbound, targets map[string]singboxTarget) (map[string]any, error) {
	cfg, _, err := buildSingboxConfigWithBackups(dataDir, dnsServer, items, targets)
	return cfg, err
}

func buildSingboxConfigWithBackups(dataDir, dnsServer string, items []state.Inbound, targets map[string]singboxTarget) (map[string]any, []*certSnapshot, error) {
	inbounds := make([]any, 0, len(items))
	byGroup := make(map[string][]string)
	var certBackups []*certSnapshot
	fail := func(err error) (map[string]any, []*certSnapshot, error) {
		restoreCertBackups(certBackups)
		return nil, nil, err
	}

	for _, in := range items {
		if !in.Enabled || !isSingboxProtocol(in.Protocol) {
			continue
		}
		tag := "in-" + in.ID
		var ib map[string]any

		switch in.Protocol {
		case ProtoVLESS:
			certPath, keyPath, snap, err := ensureTLSFilesWithBackup(dataDir, in.ID, in.ServerName, in.TLSCertPath, in.TLSKeyPath)
			if err != nil {
				return fail(fmt.Errorf("vless %s tls: %w", in.ID, err))
			}
			if snap != nil {
				certBackups = append(certBackups, snap)
			}
			ib = map[string]any{
				"type":        "vless",
				"tag":         tag,
				"listen":      in.Listen,
				"listen_port": in.Port,
				"users":       []any{map[string]any{"uuid": in.UUID}},
				"tls": map[string]any{
					"enabled":          true,
					"certificate_path": certPath,
					"key_path":         keyPath,
				},
			}
			if in.Transport == TransportWS {
				ib["transport"] = buildWSTransport(in.WSPath, in.WSHost)
			}

		case ProtoVMess:
			ib = map[string]any{
				"type":        "vmess",
				"tag":         tag,
				"listen":      in.Listen,
				"listen_port": in.Port,
				"users":       []any{map[string]any{"uuid": in.UUID, "alterId": 0}},
			}
			if in.TLS {
				certPath, keyPath, snap, err := ensureTLSFilesWithBackup(dataDir, in.ID, in.ServerName, in.TLSCertPath, in.TLSKeyPath)
				if err != nil {
					return fail(fmt.Errorf("vmess %s tls: %w", in.ID, err))
				}
				if snap != nil {
					certBackups = append(certBackups, snap)
				}
				ib["tls"] = map[string]any{
					"enabled":          true,
					"certificate_path": certPath,
					"key_path":         keyPath,
				}
			}
			if in.Transport == TransportWS {
				ib["transport"] = buildWSTransport(in.WSPath, in.WSHost)
			}

		case ProtoHysteria2:
			certPath, keyPath, snap, err := ensureTLSFilesWithBackup(dataDir, in.ID, in.ServerName, in.TLSCertPath, in.TLSKeyPath)
			if err != nil {
				return fail(fmt.Errorf("hysteria2 %s tls: %w", in.ID, err))
			}
			if snap != nil {
				certBackups = append(certBackups, snap)
			}
			ib = map[string]any{
				"type":        "hysteria2",
				"tag":         tag,
				"listen":      in.Listen,
				"listen_port": in.Port,
				"users":       []any{map[string]any{"password": in.Password}},
				"tls": map[string]any{
					"enabled":          true,
					"certificate_path": certPath,
					"key_path":         keyPath,
				},
			}
			if in.ObfsPassword != "" {
				ib["obfs"] = map[string]any{
					"type":     "salamander",
					"password": in.ObfsPassword,
				}
			}
		}

		inbounds = append(inbounds, ib)
		byGroup[in.RouteGroupID] = append(byGroup[in.RouteGroupID], tag)
	}

	groupIDs := make([]string, 0, len(byGroup))
	for gid := range byGroup {
		groupIDs = append(groupIDs, gid)
	}
	sort.Strings(groupIDs)

	outbounds := make([]any, 0, len(groupIDs))
	// Always reject IPv6 literal destinations (ConduitVPN tunnels are IPv4-only)
	// and host loopback targets (preventing bypass via Linux's priority-0 local
	// table or reaching internal loopback services).
	rules := make([]any, 0, len(groupIDs)*2+2)
	rules = append(rules,
		map[string]any{"ip_version": 6, "action": "reject"},
		map[string]any{"ip_cidr": []string{"127.0.0.0/8", "::1/128"}, "action": "reject"},
	)
	dnsServers := make([]any, 0, len(groupIDs))
	dnsRules := make([]any, 0, len(groupIDs))

	for _, gid := range groupIDs {
		t, ok := targets[gid]
		if !ok {
			return fail(fmt.Errorf("%w: %s", ErrRouteGroupMissing, gid))
		}
		outTag := "rg-" + gid
		dnsTag := "dns-" + gid
		useTCPDNS := false
		var ob map[string]any
		if t.RoutingMark > 0 {
			ob = map[string]any{
				"type":         "direct",
				"tag":          outTag,
				"routing_mark": t.RoutingMark,
			}
		} else if t.BridgePort > 0 {
			ob = map[string]any{
				"type":        "socks",
				"tag":         outTag,
				"server":      "127.0.0.1",
				"server_port": t.BridgePort,
				"version":     "5",
			}
			// The internal Go loopback SOCKS5 bridge only implements TCP CONNECT
			// (no UDP ASSOCIATE), so use TCP DNS over the bridge and reject UDP
			// data traffic explicitly instead of letting it fail ambiguously.
			useTCPDNS = true
			rules = append(rules, map[string]any{
				"inbound": byGroup[gid],
				"network": "udp",
				"action":  "reject",
			})
		} else {
			ob = map[string]any{
				"type": "direct",
				"tag":  outTag,
			}
		}
		dnsAddr := formatSingboxDNSAddress(dnsServer, useTCPDNS)
		outbounds = append(outbounds, ob)
		rules = append(rules, map[string]any{
			"inbound":  byGroup[gid],
			"outbound": outTag,
		})
		// Detour DNS queries for each inbound through its bound RouteGroup
		// outbound so domain resolution never leaks via the host/container eth0.
		dnsServers = append(dnsServers, map[string]any{
			"tag":      dnsTag,
			"address":  dnsAddr,
			"detour":   outTag,
			"strategy": "ipv4_only",
		})
		dnsRules = append(dnsRules, map[string]any{
			"inbound": byGroup[gid],
			"server":  dnsTag,
		})
	}

	finalOutbound := "direct"
	if len(groupIDs) > 0 {
		finalOutbound = "rg-" + groupIDs[0]
	} else {
		outbounds = append(outbounds, map[string]any{"type": "direct", "tag": "direct"})
	}

	cfg := map[string]any{
		"log":       map[string]any{"level": "warn"},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"route": map[string]any{
			"rules": rules,
			"final": finalOutbound,
		},
	}
	if len(dnsServers) > 0 {
		cfg["dns"] = map[string]any{
			"servers":  dnsServers,
			"rules":    dnsRules,
			"final":    "dns-" + groupIDs[0],
			"strategy": "ipv4_only",
		}
	}
	return cfg, certBackups, nil
}

func buildWSTransport(path, host string) map[string]any {
	tr := map[string]any{
		"type": "ws",
		"path": normalizeWSPath(path),
	}
	if host != "" {
		tr["headers"] = map[string]any{"Host": host}
	}
	return tr
}

// singboxEngine abstracts the external sing-box subprocess so tests can
// verify dynamic reconfiguration and rollback without a sing-box binary.
type singboxEngine interface {
	Apply(ctx context.Context, stagePath, cfgPath string, tcpProbeAddrs []string) error
	Stop()
}

type managedProc struct {
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
}

func newManagedProc(cmd *exec.Cmd) *managedProc {
	mp := &managedProc{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() {
		mp.waitErr = cmd.Wait()
		close(mp.done)
	}()
	return mp
}

func (p *managedProc) killAndWait() {
	if p == nil || p.cmd == nil {
		return
	}
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	if p.done != nil {
		<-p.done
	}
}

type execSingboxEngine struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	proc   *managedProc
	done   chan struct{}

	// Injectable hooks for deterministic unit testing of readiness, rollback,
	// and stop/watch races without requiring a sing-box binary.
	checkFn        func(ctx context.Context, path string) error
	spawnFn        func(ctx context.Context, path string) (*managedProc, error)
	onRuntimeError func(err error)
	readyTimeout   time.Duration
	respawnDelay   time.Duration
	maxRespawnWait time.Duration
}

func newExecSingboxEngine(onRuntimeError func(err error)) singboxEngine {
	return &execSingboxEngine{
		onRuntimeError: onRuntimeError,
		readyTimeout:   10 * time.Second,
		respawnDelay:   2 * time.Second,
		maxRespawnWait: maxSingboxRespawnWait,
	}
}

func defaultSingboxCheck(ctx context.Context, cfgPath string) error {
	checkCtx, cancel := context.WithTimeout(ctx, singboxCheckTimeout)
	defer cancel()
	out, err := exec.CommandContext(checkCtx, "sing-box", "check", "-c", cfgPath).CombinedOutput()
	if err != nil {
		logx.Warn("sing-box config check failed", "err", err, "output", truncateLog(string(out), 300))
		if errors.Is(checkCtx.Err(), context.DeadlineExceeded) {
			return errors.New("sing-box config validation timed out")
		}
		return errors.New("sing-box config validation failed")
	}
	return nil
}

// Apply validates stagePath before atomically promoting it to cfgPath and
// replacing any running process. If readiness verification fails, the new
// process is cleanly reaped without deadlocking Stop or leaving orphans.
func (e *execSingboxEngine) Apply(parentCtx context.Context, stagePath, cfgPath string, tcpProbeAddrs []string) error {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	checkFn := e.checkFn
	if checkFn == nil {
		checkFn = defaultSingboxCheck
	}
	if err := checkFn(parentCtx, stagePath); err != nil {
		_ = os.Remove(stagePath)
		return err
	}
	if stagePath != cfgPath {
		if err := os.Rename(stagePath, cfgPath); err != nil {
			_ = os.Remove(stagePath)
			return err
		}
	}

	e.Stop()

	// Verify none of the target TCP ports are already held by a foreign process
	// after stopping our previous sing-box instance, so waitSingboxReady cannot
	// mistake a foreign listener for our newly spawned sing-box process.
	if err := checkForeignTCPListeners(tcpProbeAddrs); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(parentCtx)
	spawnFn := e.spawnFn
	if spawnFn == nil {
		spawnFn = spawnSingbox
	}
	mp, err := spawnFn(ctx, cfgPath)
	if err != nil {
		cancel()
		return err
	}

	timeout := e.readyTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if err := waitSingboxReady(ctx, mp, tcpProbeAddrs, timeout); err != nil {
		cancel()
		mp.killAndWait()
		return err
	}

	done := make(chan struct{})
	e.mu.Lock()
	e.cancel = cancel
	e.proc = mp
	e.done = done
	e.mu.Unlock()

	go e.watch(ctx, cfgPath, mp, done)
	return nil
}

func (e *execSingboxEngine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	proc := e.proc
	done := e.done
	e.cancel = nil
	e.proc = nil
	e.done = nil
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if proc != nil && proc.cmd != nil && proc.cmd.Process != nil {
		_ = proc.cmd.Process.Kill()
	}
	if done != nil {
		<-done
	} else if proc != nil {
		proc.killAndWait()
	}
}

func (e *execSingboxEngine) watch(ctx context.Context, cfgPath string, cur *managedProc, done chan struct{}) {
	defer close(done)
	spawnFn := e.spawnFn
	if spawnFn == nil {
		spawnFn = spawnSingbox
	}
	respawnDelay := e.respawnDelay
	if respawnDelay <= 0 {
		respawnDelay = 2 * time.Second
	}
	maxWait := e.maxRespawnWait
	if maxWait < respawnDelay {
		maxWait = maxSingboxRespawnWait
	}
	delay := respawnDelay

	for {
		if cur != nil {
			<-cur.done
			err := cur.waitErr
			if ctx.Err() != nil {
				return
			}
			logx.Warn("sing-box inbound process exited, restarting", "err", err)
			if e.onRuntimeError != nil {
				e.onRuntimeError(fmt.Errorf("sing-box exited: %v", err))
			}
			cur = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if ctx.Err() != nil {
			return
		}
		next, serr := spawnFn(ctx, cfgPath)
		if serr != nil {
			logx.Error("sing-box inbound respawn failed, retrying", "err", serr, "retry_in", delay.String())
			if e.onRuntimeError != nil {
				e.onRuntimeError(fmt.Errorf("sing-box respawn failed: %v", serr))
			}
			delay *= 2
			if delay > maxWait {
				delay = maxWait
			}
			continue
		}
		delay = respawnDelay
		e.mu.Lock()
		if ctx.Err() != nil {
			e.mu.Unlock()
			next.killAndWait()
			return
		}
		e.proc = next
		e.mu.Unlock()
		if e.onRuntimeError != nil {
			e.onRuntimeError(nil)
		}
		cur = next
	}
}

func checkForeignTCPListeners(tcpProbeAddrs []string) error {
	for _, addr := range tcpProbeAddrs {
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return fmt.Errorf("inbound address %s is already in use by another process", addr)
		}
	}
	return nil
}

func spawnSingbox(ctx context.Context, cfgPath string) (*managedProc, error) {
	cmd := exec.CommandContext(ctx, "sing-box", "run", "-c", cfgPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn sing-box: %w", err)
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 16*1024), 512*1024)
		for sc.Scan() {
			logx.Debug("sing-box-in", "line", sc.Text())
		}
	}()
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 16*1024), 512*1024)
		for sc.Scan() {
			logx.Debug("sing-box-in", "line", sc.Text())
		}
	}()
	return newManagedProc(cmd), nil
}

// probeTargetAddr resolves the TCP address to dial when verifying that a
// sing-box inbound listener is bound. Wildcard addresses map to their
// corresponding loopback, while specific interface IPs are probed directly.
func probeTargetAddr(listen string, port int) string {
	host := strings.Trim(strings.TrimSpace(listen), "[]")
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func waitSingboxReady(ctx context.Context, mp *managedProc, tcpProbeAddrs []string, timeout time.Duration) error {
	var done <-chan struct{}
	if mp != nil {
		done = mp.done
	}
	if len(tcpProbeAddrs) == 0 {
		// UDP-only (hysteria2): verify process remains alive through settle window.
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-done:
			return fmt.Errorf("sing-box udp inbound exited prematurely: %v", mp.waitErr)
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			select {
			case <-done:
				return fmt.Errorf("sing-box udp inbound exited prematurely: %v", mp.waitErr)
			default:
				return nil
			}
		}
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			return fmt.Errorf("sing-box exited prematurely: %v", mp.waitErr)
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		allReady := true
		for _, addr := range tcpProbeAddrs {
			conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
			if err != nil {
				allReady = false
				break
			}
			_ = conn.Close()
		}
		if allReady {
			// Confirm our spawned process has not already exited after bind failure.
			select {
			case <-done:
				return fmt.Errorf("sing-box exited prematurely: %v", mp.waitErr)
			default:
				return nil
			}
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-done:
			timer.Stop()
			return fmt.Errorf("sing-box exited prematurely: %v", mp.waitErr)
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("sing-box inbound listeners not ready within %s", timeout)
}

func writeSingboxStageConfigFile(dataDir string, cfg map[string]any) (stagePath, finalPath string, err error) {
	dir := filepath.Join(dataDir, "inbounds")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", "", err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", "", err
	}
	finalPath = filepath.Join(dir, "singbox.json")
	stagePath = fmt.Sprintf("%s.stage.%d", finalPath, time.Now().UnixNano())
	if err := os.WriteFile(stagePath, raw, 0o600); err != nil {
		return "", "", err
	}
	if err := os.Chmod(stagePath, 0o600); err != nil {
		_ = os.Remove(stagePath)
		return "", "", err
	}
	return stagePath, finalPath, nil
}

func truncateLog(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// shouldUseRoutingMark determines whether sing-box can use Linux SO_MARK
// directly instead of an internal loopback SOCKS5 bridge. Only permitted when
// kernel-level fail-closed protection has been verified active on the slot.
func shouldUseRoutingMark(ctl *egress.Controller) bool {
	return runtime.GOOS == "linux" && ctl != nil && ctl.Mark() > 0 && ctl.FailClosedArmed()
}

// startLoopbackBridge creates a local-only SOCKS5 bridge bound to a RouteGroup's
// egress controller so sing-box inbounds also work on non-Linux hosts (macOS).
func startLoopbackBridge(dnsServer string, maxConns int, ctl *egress.Controller) (*proxy.Server, int, error) {
	srv := proxy.New("127.0.0.1", 0, "", "", dnsServer, maxConns, ctl)
	if err := srv.Start(); err != nil {
		return nil, 0, err
	}
	tcpAddr, ok := srv.Addr().(*net.TCPAddr)
	if !ok {
		_ = srv.Close()
		return nil, 0, fmt.Errorf("unexpected bridge addr %v", srv.Addr())
	}
	return srv, tcpAddr.Port, nil
}
