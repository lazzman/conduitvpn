package egress

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHostModeFailsClosedBeforeTunnel(t *testing.T) {
	c := New("host")
	if c.Ready() {
		t.Fatal("host egress must start unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := c.DialContext(ctx, "tcp", "127.0.0.1:1", time.Second, 0)
	if !errors.Is(err, ErrTunnelNotReady) {
		t.Fatalf("dial error = %v, want ErrTunnelNotReady", err)
	}
}

func TestContainerModeIsReady(t *testing.T) {
	if !New("container").Ready() {
		t.Fatal("container egress should rely on its namespace route immediately")
	}
}

func TestNewDeviceDialerRequiresDevice(t *testing.T) {
	_, _, err := NewDeviceDialer("")
	if err == nil {
		t.Fatal("missing device should be rejected")
	}
}

func TestReplaceDefaultDevRequiresDevice(t *testing.T) {
	if err := ReplaceDefaultDev(""); err == nil {
		t.Fatal("empty device should be rejected")
	}
}

func TestHostSwitchRequiresDevice(t *testing.T) {
	if err := New("host").Switch(""); err == nil {
		t.Fatal("empty device should be rejected")
	}
}

func TestContainerSwitchIsNoop(t *testing.T) {
	if err := New("container").Switch(""); err != nil {
		t.Fatalf("container switch = %v", err)
	}
}

func TestAllocatorDisjointPoliciesAndReuse(t *testing.T) {
	alloc := NewAllocator(0xc100, 51900, 10100, 2)
	p1, err := alloc.Allocate()
	if err != nil {
		t.Fatalf("first allocate: %v", err)
	}
	p2, err := alloc.Allocate()
	if err != nil {
		t.Fatalf("second allocate: %v", err)
	}
	if p1 == p2 || p1.Mark == p2.Mark || p1.Table == p2.Table || p1.Priority == p2.Priority {
		t.Fatalf("policies collided: %+v vs %+v", p1, p2)
	}
	if _, err := alloc.Allocate(); !errors.Is(err, ErrNoAvailablePolicy) {
		t.Fatalf("third allocate error = %v, want ErrNoAvailablePolicy", err)
	}
	alloc.Release(p1)
	p3, err := alloc.Allocate()
	if err != nil {
		t.Fatalf("reallocate after release: %v", err)
	}
	if p3 != p1 {
		t.Fatalf("reallocated policy = %+v, want %+v", p3, p1)
	}
}

func TestIsolatedControllerFailsClosedAndExposesPolicy(t *testing.T) {
	p := Policy{Mark: 0xc105, Table: 51905, Priority: 10105}
	c := NewIsolated(p)
	if !c.Isolated() || !c.HostMode() {
		t.Fatal("isolated controller must report isolated and host mode")
	}
	if c.Ready() {
		t.Fatal("isolated controller must start not ready")
	}
	if c.Mark() != p.Mark || c.Table() != p.Table || c.Policy() != p {
		t.Fatalf("policy mismatch: mark=%x table=%d policy=%+v", c.Mark(), c.Table(), c.Policy())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.DialContext(ctx, "tcp", "127.0.0.1:1", time.Second, 0); !errors.Is(err, ErrTunnelNotReady) {
		t.Fatalf("dial error = %v, want ErrTunnelNotReady", err)
	}
	if err := c.Configure(""); err == nil {
		t.Fatal("empty device should be rejected")
	}
	if err := c.Switch(""); err == nil {
		t.Fatal("empty switch device should be rejected")
	}
}

func TestIPv4NetworkNormalization(t *testing.T) {
	if got := ipv4Network("tcp"); got != "tcp4" {
		t.Fatalf("ipv4Network(tcp) = %q, want tcp4", got)
	}
	if got := ipv4Network("udp"); got != "udp4" {
		t.Fatalf("ipv4Network(udp) = %q, want udp4", got)
	}
	if got := ipv4Network("tcp4"); got != "tcp4" {
		t.Fatalf("ipv4Network(tcp4) = %q, want tcp4", got)
	}
}
