// Package egress controls which network path application-initiated
// connections use.
//
// Isolated controllers bind each tunnel slot to its own routing policy
// (Linux: dedicated SO_MARK + ip rule + routing table; macOS: IP_BOUND_IF)
// and fail closed until a verified tunnel device is configured. Legacy
// container mode remains supported via New("container") for compatibility.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"
)

var (
	ErrTunnelNotReady    = errors.New("tunnel egress is not ready")
	ErrNoAvailablePolicy = errors.New("no available egress routing policy slot")
)

// Policy identifies one isolated kernel routing policy slot.
// On Linux, Mark is the SO_MARK/fwmark, Table is the iproute2 routing table,
// and Priority is the ip rule priority. On macOS, sockets bind directly to
// the tunnel interface so Policy values are informational identifiers only.
type Policy struct {
	Mark     int
	Table    int
	Priority int
}

func (p Policy) Valid() bool {
	return p.Mark > 0 && p.Table > 0 && p.Priority > 0
}

func (p Policy) markHex() string {
	return fmt.Sprintf("0x%x", p.Mark)
}

const (
	// Reserved ranges avoid colliding with netfix (mark 0x1 / table 101)
	// and legacy single-tunnel constants (0xc0de/51820, 0xc0df/51821).
	defaultGroupBaseMark     = 0xc100
	defaultGroupBaseTable    = 51900
	defaultGroupBasePriority = 10100
	defaultGroupCapacity     = 64

	probeBaseMark     = 0xc200
	probeBaseTable    = 52000
	probeBasePriority = 10200
	probeCapacity     = 64
)

var legacyHostPolicy = Policy{
	Mark:     0xc0de,
	Table:    51820,
	Priority: 10001,
}

var probeAllocator = NewAllocator(probeBaseMark, probeBaseTable, probeBasePriority, probeCapacity)

// Allocator hands out unique Policy slots for concurrent tunnel groups or
// temporary verification tunnels.
type Allocator struct {
	baseMark     int
	baseTable    int
	basePriority int
	capacity     int

	mu   sync.Mutex
	used []bool
}

// NewAllocator creates a thread-safe allocator for capacity disjoint policies.
func NewAllocator(baseMark, baseTable, basePriority, capacity int) *Allocator {
	if capacity < 1 {
		capacity = 1
	}
	return &Allocator{
		baseMark:     baseMark,
		baseTable:    baseTable,
		basePriority: basePriority,
		capacity:     capacity,
		used:         make([]bool, capacity),
	}
}

// NewGroupAllocator returns an allocator sized for reusable route groups.
func NewGroupAllocator() *Allocator {
	return NewAllocator(defaultGroupBaseMark, defaultGroupBaseTable, defaultGroupBasePriority, defaultGroupCapacity)
}

// Allocate reserves the lowest free Policy slot.
func (a *Allocator) Allocate() (Policy, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, taken := range a.used {
		if !taken {
			a.used[i] = true
			return Policy{
				Mark:     a.baseMark + i,
				Table:    a.baseTable + i,
				Priority: a.basePriority + i,
			}, nil
		}
	}
	return Policy{}, ErrNoAvailablePolicy
}

// Release returns a previously allocated Policy slot to the pool.
func (a *Allocator) Release(p Policy) {
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := p.Table - a.baseTable
	if idx < 0 || idx >= a.capacity {
		return
	}
	if p.Mark == a.baseMark+idx && p.Priority == a.basePriority+idx {
		a.used[idx] = false
	}
}

type Controller struct {
	mode     string
	isolated bool
	policy   Policy

	mu              sync.RWMutex
	device          string
	ready           bool
	failClosedArmed bool
}

// New constructs a controller using the legacy mode semantics:
// "host" uses an isolated policy (fail-closed) and "container" relies on the
// namespace default route. Multi-tunnel callers should use NewIsolated.
func New(mode string) *Controller {
	if mode == "host" {
		return &Controller{
			mode:     mode,
			isolated: true,
			policy:   legacyHostPolicy,
			ready:    false,
		}
	}
	return &Controller{
		mode:     mode,
		isolated: false,
		ready:    mode == "container" || mode == "",
	}
}

// NewIsolated constructs a fail-closed controller bound to a dedicated routing
// policy so multiple OpenVPN tunnels can coexist safely in both container and
// host network modes.
func NewIsolated(policy Policy) *Controller {
	if !policy.Valid() {
		policy = legacyHostPolicy
	}
	return &Controller{
		mode:     "isolated",
		isolated: true,
		policy:   policy,
		ready:    false,
	}
}

// HostMode reports whether the controller enforces per-tunnel socket binding
// and policy routing instead of relying on the global default route.
func (c *Controller) HostMode() bool { return c.isolated }

// Isolated reports whether this controller isolates traffic to its own tunnel
// device and routing policy.
func (c *Controller) Isolated() bool { return c.isolated }

// Policy returns the routing policy assigned to this controller.
func (c *Controller) Policy() Policy {
	if !c.isolated {
		return Policy{}
	}
	return c.policy
}

// Mark returns the Linux SO_MARK / fwmark assigned to this controller, or 0
// when running without isolated policy routing.
func (c *Controller) Mark() int {
	if !c.isolated {
		return 0
	}
	return c.policy.Mark
}

// Table returns the Linux routing table assigned to this controller, or 0
// when running without isolated policy routing.
func (c *Controller) Table() int {
	if !c.isolated {
		return 0
	}
	return c.policy.Table
}

// Device returns the currently bound tunnel device name, if ready.
func (c *Controller) Device() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.device
}

func (c *Controller) Ready() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ready
}

// FailClosedArmed reports whether kernel-level fail-closed policy protection
// has been verified active for this controller.
func (c *Controller) FailClosedArmed() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.failClosedArmed
}

// Configure enables isolated egress only after the OpenVPN-created device is
// visible. Non-isolated mode deliberately remains a no-op.
func (c *Controller) Configure(device string) error {
	if !c.isolated {
		return nil
	}
	if device == "" {
		return errors.New("OpenVPN did not report a tunnel device")
	}
	if _, err := net.InterfaceByName(device); err != nil {
		return err
	}
	c.mu.RLock()
	prev, wasReady := c.device, c.ready
	c.mu.RUnlock()
	if !wasReady {
		prev = ""
	}
	if err := setupPolicyRoute(c.policy, prev, device); err != nil {
		return err
	}
	c.mu.Lock()
	c.device = device
	c.ready = true
	c.failClosedArmed = true
	c.mu.Unlock()
	if prev != "" && prev != device {
		clearDeviceScopeRoute(prev)
	}
	return nil
}

// Switch moves isolated sockets onto a new tunnel device without dropping
// the existing policy rule. Non-isolated mode is a no-op.
func (c *Controller) Switch(device string) error {
	if !c.isolated {
		return nil
	}
	if device == "" {
		return errors.New("OpenVPN did not report a tunnel device")
	}
	if _, err := net.InterfaceByName(device); err != nil {
		return err
	}
	c.mu.RLock()
	prev, wasReady := c.device, c.ready
	c.mu.RUnlock()
	if !wasReady {
		prev = ""
	}
	if err := switchPolicyRoute(c.policy, prev, device); err != nil {
		return err
	}
	c.mu.Lock()
	c.device = device
	c.ready = true
	c.failClosedArmed = true
	c.mu.Unlock()
	if prev != "" && prev != device {
		clearDeviceScopeRoute(prev)
	}
	return nil
}

// ArmFailClosed installs kernel-level fail-closed policy protection for this
// controller's mark before any tunnel is established, ensuring marked external
// sockets (such as sing-box direct outbounds) never fall through to the main
// table when no tunnel is active.
func (c *Controller) ArmFailClosed() error {
	if !c.isolated {
		return nil
	}
	if err := armFailClosedPolicy(c.policy); err != nil {
		return err
	}
	c.mu.Lock()
	c.failClosedArmed = true
	c.mu.Unlock()
	return nil
}

// ReplaceDefaultDev points the namespace default route at device. Kept for
// legacy container-mode single-tunnel compatibility.
func ReplaceDefaultDev(device string) error {
	if device == "" {
		return errors.New("tunnel device is required")
	}
	return replaceDefaultDev(device)
}

// Clear removes the active tunnel route before the tunnel is stopped and
// immediately makes future application dials fail closed while preserving the
// slot's kernel fail-closed rule for external marked sockets.
func (c *Controller) Clear() {
	if !c.isolated {
		return
	}
	c.mu.Lock()
	prev := c.device
	c.ready = false
	c.device = ""
	c.mu.Unlock()
	if err := clearPolicyRoute(c.policy, prev); err != nil {
		c.mu.Lock()
		c.failClosedArmed = false
		c.mu.Unlock()
	}
}

// Destroy tears down all kernel policy rules and routes owned by this
// controller when its route group is permanently deleted.
func (c *Controller) Destroy() {
	if !c.isolated {
		return
	}
	c.mu.Lock()
	prev := c.device
	c.ready = false
	c.failClosedArmed = false
	c.device = ""
	c.mu.Unlock()
	destroyPolicyRoute(c.policy, prev)
}

func ipv4Network(network string) string {
	switch network {
	case "tcp":
		return "tcp4"
	case "udp":
		return "udp4"
	default:
		return network
	}
}

func (c *Controller) network(network string) string {
	if !c.isolated {
		return network
	}
	return ipv4Network(network)
}

func (c *Controller) control(_, _ string, raw syscall.RawConn) error {
	if !c.isolated {
		return nil
	}
	c.mu.RLock()
	device, ready := c.device, c.ready
	c.mu.RUnlock()
	if !ready {
		return ErrTunnelNotReady
	}
	return bindPolicySocket(c.policy, device, raw)
}

// DialContext creates an application dial constrained to the active tunnel in
// isolated mode. Callers still own their context timeout.
func (c *Controller) DialContext(ctx context.Context, network, address string, timeout, keepAlive time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout, KeepAlive: keepAlive}
	if c.isolated {
		d.Control = c.control
	}
	return d.DialContext(ctx, c.network(network), address)
}

// NewDeviceDialer returns a dial function constrained to one temporary tunnel
// plus its cleanup function. It never changes any serving controller and
// allocates its own isolated policy so concurrent handoff and blacklist probes
// cannot collide.
func NewDeviceDialer(device string) (func(context.Context, string, string, time.Duration, time.Duration) (net.Conn, error), func(), error) {
	if device == "" {
		return nil, nil, errors.New("tunnel device is required")
	}
	policy, err := probeAllocator.Allocate()
	if err != nil {
		return nil, nil, err
	}
	if err := setupDevicePolicyRoute(policy, device); err != nil {
		probeAllocator.Release(policy)
		return nil, nil, err
	}
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			clearDevicePolicyRoute(policy, device)
			probeAllocator.Release(policy)
		})
	}
	dial := func(ctx context.Context, network, address string, timeout, keepAlive time.Duration) (net.Conn, error) {
		d := net.Dialer{
			Timeout:   timeout,
			KeepAlive: keepAlive,
			Control: func(_, _ string, raw syscall.RawConn) error {
				return bindPolicySocket(policy, device, raw)
			},
		}
		return d.DialContext(ctx, ipv4Network(network), address)
	}
	return dial, cleanup, nil
}

// Resolver returns a DNS resolver whose UDP requests follow the same egress
// policy as proxied TCP traffic.
func (c *Controller) Resolver(server string) *net.Resolver {
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "53")
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return c.DialContext(ctx, network, server, 5*time.Second, 0)
		},
	}
}
