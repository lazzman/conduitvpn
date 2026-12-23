package tunnel

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestClassifyHandshake(t *testing.T) {
	tun := New()
	go tun.classify("Initialization Sequence Completed")
	select {
	case <-tun.handshakeCh:
	case <-time.After(time.Second):
		t.Fatal("handshake not detected")
	}
}

func TestClassifyAuthFail(t *testing.T) {
	tun := New()
	go tun.classify("AUTH_FAILED,server: auth failure")
	select {
	case ev := <-tun.events:
		if ev.Type != EventAuthFail {
			t.Fatalf("want EventAuthFail, got %s", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("auth fail event not emitted")
	}
}

func TestClassifyTunFail(t *testing.T) {
	tun := New()
	go tun.classify("ERROR: Cannot allocate TUN/TAP dev dynamically")
	select {
	case ev := <-tun.events:
		if ev.Type != EventTunFail {
			t.Fatalf("want EventTunFail, got %s", ev.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("tun fail event not emitted")
	}

	// WaitHandshakeContext must return a typed ErrTunUnavailable error on EventTunFail.
	tun2 := New()
	go tun2.classify("ERROR: Cannot open TUN/TAP dev /dev/net/tun: No such file or directory")
	err := tun2.WaitHandshakeContext(context.Background(), time.Second)
	if !errors.Is(err, ErrTunUnavailable) {
		t.Fatalf("WaitHandshakeContext err = %v, want errors.Is(_, ErrTunUnavailable)", err)
	}
}

func TestWaitHandshakeTimeout(t *testing.T) {
	tun := New()
	start := time.Now()
	err := tun.WaitHandshake(200 * time.Millisecond)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if time.Since(start) < 150*time.Millisecond {
		t.Fatal("returned too early")
	}
}

func TestWaitHandshakeContextCancellation(t *testing.T) {
	tun := New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tun.WaitHandshakeContext(ctx, time.Second); err == nil {
		t.Fatal("cancelled context should stop handshake wait")
	}
}

func TestOpenVPNArgsRouteNoPull(t *testing.T) {
	args := openVPNArgs(Options{ConfigFile: "node.ovpn", AuthFile: "auth", RouteNoPull: true})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--dev tun") || !strings.Contains(joined, "--route-nopull") {
		t.Fatalf("args = %v", args)
	}
	for _, flag := range []string{"--connect-retry 1", "--connect-timeout 5", "--resolv-retry 2"} {
		if !strings.Contains(joined, flag) {
			t.Fatalf("args missing fast-fail flag %q: %v", flag, args)
		}
	}
}

func TestCaptureDevice(t *testing.T) {
	tun := New()
	tun.captureDevice("[out] TUN/TAP device /dev/tun0 opened")
	if got := tun.Device(); got != "tun0" {
		t.Fatalf("linux device = %q, want tun0", got)
	}
	tun.captureDevice("[out] Opened utun device utun7")
	if got := tun.Device(); got != "utun7" {
		t.Fatalf("darwin device = %q, want utun7", got)
	}
	if isTunnelDevice("tunnel") || isTunnelDevice("tun") || isTunnelDevice("utun") {
		t.Fatal("non-device names must not be accepted")
	}
}

func TestStopIdle(t *testing.T) {
	tun := New()
	if err := tun.Stop(); err != nil {
		t.Fatalf("stop on idle tunnel should be a no-op: %v", err)
	}
}

func TestWaitHandshakeFastFailsOnTransportErrors(t *testing.T) {
	cases := []string{
		"[out] TCP: connect to [AF_INET]203.0.113.10:443 failed: Connection refused",
		"[out] TLS Error: TLS key negotiation failed to occur within 60 seconds",
		"[out] write UDPv4: Network is unreachable (code=101)",
	}
	for _, line := range cases {
		tun := New()
		go func(l string) {
			time.Sleep(5 * time.Millisecond)
			tun.classify(l)
		}(line)
		start := time.Now()
		err := tun.WaitHandshake(2 * time.Second)
		if err == nil || !strings.Contains(err.Error(), "connect failed") {
			t.Fatalf("line %q -> err=%v, want connect failed", line, err)
		}
		if time.Since(start) > 500*time.Millisecond {
			t.Fatalf("line %q did not fail fast: took %v", line, time.Since(start))
		}
	}
}

func TestWaitHandshakeToleratesTransientConnectionReset(t *testing.T) {
	tun := New()
	go func() {
		time.Sleep(5 * time.Millisecond)
		tun.classify("[out] Connection reset, restarting [0]")
		time.Sleep(5 * time.Millisecond)
		tun.classify("[out] Initialization Sequence Completed")
	}()
	if err := tun.WaitHandshake(2 * time.Second); err != nil {
		t.Fatalf("transient connection reset before handshake should be tolerated, got %v", err)
	}
}

func TestConnectFailIgnoredAfterHandshake(t *testing.T) {
	tun := New()
	tun.classify("[out] Initialization Sequence Completed")
	<-tun.Events() // consume EventHandshake
	tun.classify("[out] Connection reset, restarting [0]")
	ev := <-tun.Events()
	if ev.Type != EventLog {
		t.Fatalf("post-handshake event = %v, want EventLog", ev.Type)
	}
}
