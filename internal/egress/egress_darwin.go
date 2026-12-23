//go:build darwin

package egress

import (
	"fmt"
	"net"
	"os/exec"
	"sync"
	"syscall"
)

// IP_BOUND_IF is the Darwin IPv4 socket option. Isolated mode intentionally
// uses IPv4 only because the OpenVPN tunnel implementation is IPv4-only.
const ipBoundIf = 25

var (
	darwinScopeMu   sync.Mutex
	darwinScopeRefs = map[string]int{}
	darwinRunRoute  = func(args ...string) error {
		return exec.Command("route", args...).Run()
	}
)

// armFailClosedPolicy is a no-op on macOS: Go sockets fail closed via
// Controller.ready before any device is bound, and sing-box routes through
// the loopback SOCKS5 bridge managed by the same Controller.
func armFailClosedPolicy(_ Policy) error { return nil }

func darwinScopeRouteAddArgs(device string) []string {
	return []string{"-n", "add", "-net", "0.0.0.0/0", "-interface", device, "-ifscope", device}
}

func darwinScopeRouteDeleteArgs(device string) []string {
	return []string{"-n", "delete", "-net", "0.0.0.0/0", "-interface", device, "-ifscope", device}
}

// acquireDarwinScopeRoute installs or retains an interface-scoped IPv4 default
// route on utunN using per-device reference counting. This allows a temporary
// probe (NewDeviceProber) to hand off the route cleanly to a serving
// Controller: defer cleanupRoute() decrements its own reference without
// deleting the route now owned by the serving Controller.
func acquireDarwinScopeRoute(device string) error {
	if device == "" {
		return fmt.Errorf("tunnel device is required")
	}
	darwinScopeMu.Lock()
	defer darwinScopeMu.Unlock()
	if darwinScopeRefs[device] > 0 {
		darwinScopeRefs[device]++
		return nil
	}
	// Remove any stale scoped route left by a prior run before adding.
	_ = darwinRunRoute(darwinScopeRouteDeleteArgs(device)...)
	if err := darwinRunRoute(darwinScopeRouteAddArgs(device)...); err != nil {
		return fmt.Errorf("install macOS ifscope route for %s: %w", device, err)
	}
	darwinScopeRefs[device] = 1
	return nil
}

func releaseDarwinScopeRoute(device string) {
	if device == "" {
		return
	}
	darwinScopeMu.Lock()
	defer darwinScopeMu.Unlock()
	refs := darwinScopeRefs[device]
	if refs > 1 {
		darwinScopeRefs[device] = refs - 1
		return
	}
	delete(darwinScopeRefs, device)
	_ = darwinRunRoute(darwinScopeRouteDeleteArgs(device)...)
}

func setupPolicyRoute(_ Policy, prevDevice, device string) error {
	if prevDevice != "" && prevDevice == device {
		// Controller already holds a reference to this exact device.
		return nil
	}
	return acquireDarwinScopeRoute(device)
}

func clearDeviceScopeRoute(device string) {
	releaseDarwinScopeRoute(device)
}

func clearPolicyRoute(_ Policy, device string) error {
	releaseDarwinScopeRoute(device)
	return nil
}

func destroyPolicyRoute(_ Policy, device string) {
	releaseDarwinScopeRoute(device)
}

func switchPolicyRoute(p Policy, prevDevice, device string) error {
	// Make-before-break: acquire the new scoped route first; Controller.Switch
	// releases prevDevice after updating c.device.
	return setupPolicyRoute(p, prevDevice, device)
}

func setupDevicePolicyRoute(_ Policy, device string) error {
	return acquireDarwinScopeRoute(device)
}

func clearDevicePolicyRoute(_ Policy, device string) {
	releaseDarwinScopeRoute(device)
}

func bindPolicySocket(_ Policy, device string, raw syscall.RawConn) error {
	iface, err := net.InterfaceByName(device)
	if err != nil {
		return err
	}
	var setErr error
	err = raw.Control(func(fd uintptr) {
		setErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipBoundIf, iface.Index)
	})
	if err != nil {
		return err
	}
	if setErr != nil {
		return fmt.Errorf("bind socket to %s: %w", device, setErr)
	}
	return nil
}

func replaceDefaultDev(_ string) error {
	return fmt.Errorf("container-mode default route replacement is only supported on Linux")
}
