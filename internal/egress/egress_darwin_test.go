//go:build darwin

package egress

import (
	"reflect"
	"strings"
	"testing"
)

func TestDarwinScopeRouteArgs(t *testing.T) {
	wantAdd := []string{"-n", "add", "-net", "0.0.0.0/0", "-interface", "utun7", "-ifscope", "utun7"}
	if got := darwinScopeRouteAddArgs("utun7"); !reflect.DeepEqual(got, wantAdd) {
		t.Fatalf("darwinScopeRouteAddArgs = %#v, want %#v", got, wantAdd)
	}
	wantDel := []string{"-n", "delete", "-net", "0.0.0.0/0", "-interface", "utun7", "-ifscope", "utun7"}
	if got := darwinScopeRouteDeleteArgs("utun7"); !reflect.DeepEqual(got, wantDel) {
		t.Fatalf("darwinScopeRouteDeleteArgs = %#v, want %#v", got, wantDel)
	}
}

func TestDarwinProbeCleanupPreservesServingScopedRoute(t *testing.T) {
	origRunner := darwinRunRoute
	darwinScopeMu.Lock()
	darwinScopeRefs = map[string]int{}
	darwinScopeMu.Unlock()
	t.Cleanup(func() {
		darwinRunRoute = origRunner
		darwinScopeMu.Lock()
		darwinScopeRefs = map[string]int{}
		darwinScopeMu.Unlock()
	})

	var calls []string
	darwinRunRoute = func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}

	probePolicy := Policy{Mark: 0xc200, Table: 52000, Priority: 10200}
	slotPolicy := Policy{Mark: 0xc100, Table: 51900, Priority: 10100}

	// 1. Temporary probe installs scoped route on utun5 (ref=1).
	if err := setupDevicePolicyRoute(probePolicy, "utun5"); err != nil {
		t.Fatalf("setupDevicePolicyRoute: %v", err)
	}
	// 2. Serving controller takes ownership of utun5 (ref=2).
	if err := setupPolicyRoute(slotPolicy, "", "utun5"); err != nil {
		t.Fatalf("setupPolicyRoute: %v", err)
	}
	callsBeforeProbeCleanup := len(calls)

	// 3. Deferred probe cleanup runs on coldStart/switchTo return: must NOT delete utun5!
	clearDevicePolicyRoute(probePolicy, "utun5")
	if len(calls) != callsBeforeProbeCleanup {
		t.Fatalf("probe cleanup unexpectedly executed route commands while serving controller owns utun5: %v", calls[callsBeforeProbeCleanup:])
	}

	// 4. Re-configuring same device on serving controller does not leak refcount.
	if err := setupPolicyRoute(slotPolicy, "utun5", "utun5"); err != nil {
		t.Fatalf("re-setup same device: %v", err)
	}

	// 5. Serving controller clears utun5 (ref=0) -> NOW route delete runs!
	if err := clearPolicyRoute(slotPolicy, "utun5"); err != nil {
		t.Fatalf("clearPolicyRoute: %v", err)
	}
	wantDel := strings.Join(darwinScopeRouteDeleteArgs("utun5"), " ")
	if len(calls) == callsBeforeProbeCleanup || calls[len(calls)-1] != wantDel {
		t.Fatalf("expected final command %q, got %v", wantDel, calls)
	}

	// 6. Probe failure path (without serving controller) cleans up immediately.
	calls = nil
	if err := setupDevicePolicyRoute(probePolicy, "utun9"); err != nil {
		t.Fatalf("setupDevicePolicyRoute utun9: %v", err)
	}
	clearDevicePolicyRoute(probePolicy, "utun9")
	wantDel9 := strings.Join(darwinScopeRouteDeleteArgs("utun9"), " ")
	if len(calls) == 0 || calls[len(calls)-1] != wantDel9 {
		t.Fatalf("expected probe failure cleanup %q, got %v", wantDel9, calls)
	}
}
