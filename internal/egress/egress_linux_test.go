//go:build linux

package egress

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestHostRouteCommands(t *testing.T) {
	want := [][]string{
		{"rule", "add", "fwmark", routeMark, "unreachable", "priority", "20001"},
		{"route", "replace", "default", "dev", "tun0", "table", routeTable},
		{"rule", "add", "fwmark", routeMark, "table", routeTable, "priority", routePriority},
	}
	if got := hostRouteCommands("tun0"); !reflect.DeepEqual(got, want) {
		t.Fatalf("host route commands = %#v, want %#v", got, want)
	}
	cleanup := hostRouteCleanupCommands()
	if len(cleanup) != 3 || cleanup[0][0] != "rule" || cleanup[1][0] != "rule" || cleanup[2][0] != "route" {
		t.Fatalf("unexpected cleanup commands: %#v", cleanup)
	}
}

func TestSwitchAndReplaceDefaultCommands(t *testing.T) {
	wantSwitch := []string{"route", "replace", "default", "dev", "tun1", "table", routeTable}
	if got := switchHostRouteArgs("tun1"); !reflect.DeepEqual(got, wantSwitch) {
		t.Fatalf("switch commands = %#v, want %#v", got, wantSwitch)
	}
	wantDefault := []string{"route", "replace", "default", "dev", "tun1"}
	if got := replaceDefaultDevArgs("tun1"); !reflect.DeepEqual(got, wantDefault) {
		t.Fatalf("replace default = %#v, want %#v", got, wantDefault)
	}
}

func TestScopedPolicyRouteCommands(t *testing.T) {
	p := Policy{Mark: 0xc103, Table: 51903, Priority: 10103}
	want := [][]string{
		{"rule", "add", "fwmark", "0xc103", "unreachable", "priority", "20103"},
		{"route", "replace", "default", "dev", "tun3", "table", "51903"},
		{"rule", "add", "fwmark", "0xc103", "table", "51903", "priority", "10103"},
	}
	if got := policyRouteCommands(p, "tun3"); !reflect.DeepEqual(got, want) {
		t.Fatalf("policy route commands = %#v, want %#v", got, want)
	}
	wantCleanup := [][]string{
		{"rule", "del", "fwmark", "0xc103", "table", "51903", "priority", "10103"},
		{"rule", "del", "fwmark", "0xc103", "unreachable", "priority", "20103"},
		{"route", "flush", "table", "51903"},
	}
	if got := policyRouteCleanupCommands(p); !reflect.DeepEqual(got, wantCleanup) {
		t.Fatalf("policy cleanup commands = %#v, want %#v", got, wantCleanup)
	}
	wantSwitch := []string{"route", "replace", "default", "dev", "tun9", "table", "51903"}
	if got := switchPolicyRouteArgs(p, "tun9"); !reflect.DeepEqual(got, wantSwitch) {
		t.Fatalf("policy switch commands = %#v, want %#v", got, wantSwitch)
	}
}

func TestLinuxFailClosedRulePreservedOnSetupFailureAndClear(t *testing.T) {
	origRun := ipRun
	origOut := ipOutput
	t.Cleanup(func() {
		ipRun = origRun
		ipOutput = origOut
	})

	rules4 := map[string]string{}
	rules6 := map[string]string{}
	failRoute := false
	failLookup := false
	failFlush := false
	failEnsureFC := false

	ipOutput = func(args ...string) ([]byte, error) {
		if len(args) == 5 && args[1] == "rule" && args[2] == "show" && args[3] == "priority" {
			if args[0] == "-4" {
				if line, ok := rules4[args[4]]; ok {
					return []byte(line + "\n"), nil
				}
				return nil, nil
			}
			if args[0] == "-6" {
				if args[4] == "0" {
					return []byte("0: from all lookup local\n"), nil
				}
				if line, ok := rules6[args[4]]; ok {
					return []byte(line + "\n"), nil
				}
				return nil, nil
			}
		}
		return nil, nil
	}
	ipRun = func(args ...string) error {
		cmd := strings.Join(args, " ")
		isV6 := len(args) > 0 && args[0] == "-6"
		if isV6 {
			args = args[1:]
		}
		if len(args) >= 2 && args[0] == "rule" && args[1] == "add" {
			prio := args[len(args)-1]
			if strings.Contains(cmd, "unreachable") {
				if failEnsureFC {
					return errors.New("unreachable add failed")
				}
				line := prio + ": from all fwmark 0xc103 unreachable"
				if isV6 {
					rules6[prio] = line
				} else {
					rules4[prio] = line
				}
				return nil
			}
			if failLookup {
				return errors.New("lookup add failed")
			}
			rules4[prio] = prio + ": from all fwmark 0xc103 lookup 51903"
			return nil
		}
		if len(args) >= 2 && args[0] == "rule" && args[1] == "del" {
			prio := args[len(args)-1]
			target := rules4
			if isV6 {
				target = rules6
			}
			if _, ok := target[prio]; !ok {
				return errors.New("not found")
			}
			delete(target, prio)
			return nil
		}
		if len(args) >= 2 && args[0] == "route" && args[1] == "flush" && failFlush {
			return errors.New("permission denied")
		}
		if len(args) >= 2 && args[0] == "route" && args[1] == "replace" && failRoute {
			return errors.New("route replace failed")
		}
		return nil
	}

	p := Policy{Mark: 0xc103, Table: 51903, Priority: 10103}
	if err := armFailClosedPolicy(p); err != nil {
		t.Fatalf("armFailClosedPolicy: %v", err)
	}
	if rules4["20103"] == "" || rules6["20103"] == "" {
		t.Fatalf("unreachable rules not armed: v4=%v v6=%v", rules4, rules6)
	}

	// Real route flush error during armFailClosedPolicy must surface.
	failFlush = true
	if err := armFailClosedPolicy(p); err == nil {
		t.Fatal("expected armFailClosedPolicy to fail on real flush error")
	}
	failFlush = false

	// Setup failure on route replace must NOT delete the unreachable guard.
	failRoute = true
	if err := setupPolicyRoute(p, "", "tun3"); err == nil {
		t.Fatal("expected setupPolicyRoute to fail when route replace fails")
	}
	if rules4["20103"] == "" || rules6["20103"] == "" {
		t.Fatal("unreachable rule was removed during failed route setup")
	}

	// Setup failure on lookup rule add must NOT delete the unreachable guard.
	failRoute = false
	failLookup = true
	if err := setupPolicyRoute(p, "", "tun3"); err == nil {
		t.Fatal("expected setupPolicyRoute to fail when lookup rule add fails")
	}
	if rules4["20103"] == "" || rules6["20103"] == "" {
		t.Fatal("unreachable rule was removed during failed lookup rule setup")
	}

	// Successful setup + clear keeps unreachable intact while removing lookup.
	failLookup = false
	if err := setupPolicyRoute(p, "", "tun3"); err != nil {
		t.Fatalf("setupPolicyRoute: %v", err)
	}
	if rules4["10103"] == "" || rules4["20103"] == "" || rules6["20103"] == "" {
		t.Fatalf("expected lookup + v4/v6 unreachable rules active, got v4=%v v6=%v", rules4, rules6)
	}

	// If ensureFailClosedRule fails during clearPolicyRoute, do NOT remove lookup rule.
	delete(rules4, "20103")
	failEnsureFC = true
	if err := clearPolicyRoute(p, "tun3"); err == nil {
		t.Fatal("expected clearPolicyRoute to fail when unreachable guard cannot be ensured")
	}
	if rules4["10103"] == "" {
		t.Fatal("clearPolicyRoute removed lookup rule despite failing to ensure unreachable guard")
	}
	failEnsureFC = false

	if err := clearPolicyRoute(p, "tun3"); err != nil {
		t.Fatalf("clearPolicyRoute: %v", err)
	}
	if rules4["10103"] != "" {
		t.Fatal("expected lookup rule removed after clearPolicyRoute")
	}
	if rules4["20103"] == "" || rules6["20103"] == "" {
		t.Fatal("expected unreachable rule preserved after clearPolicyRoute")
	}

	// Destroy removes both v4 and v6 rules.
	destroyPolicyRoute(p, "tun3")
	if rules4["10103"] != "" || rules4["20103"] != "" || rules6["20103"] != "" {
		t.Fatalf("expected all rules removed after destroyPolicyRoute, got v4=%v v6=%v", rules4, rules6)
	}
}

func TestLinuxRuleIdentityRejectsUnrelatedRuleAtPriority(t *testing.T) {
	origRun := ipRun
	origOut := ipOutput
	t.Cleanup(func() {
		ipRun = origRun
		ipOutput = origOut
	})

	p := Policy{Mark: 0xc104, Table: 51904, Priority: 10104}

	ipOutput = func(args ...string) ([]byte, error) {
		if len(args) == 5 && args[0] == "-4" && args[4] == "20104" {
			// Same priority occupied by another component's rule (wrong fwmark & action).
			return []byte("20104: from all fwmark 0xbeef lookup main\n"), nil
		}
		return nil, nil
	}
	ipRun = func(args ...string) error { return nil }

	if err := ensureFailClosedRule(p); err == nil {
		t.Fatal("expected ensureFailClosedRule to reject unrelated rule occupying same priority")
	}

	// Lookup priority conflict with different table must also be rejected.
	ipOutput = func(args ...string) ([]byte, error) {
		if len(args) == 5 && args[0] == "-4" && args[4] == "10104" {
			return []byte("10104: from all fwmark 0xc104 lookup 99999\n"), nil
		}
		return nil, nil
	}
	if err := ensureLookupRule(p); err == nil {
		t.Fatal("expected ensureLookupRule to reject rule with wrong table at same priority")
	}
}

func TestLinuxIPv6DisabledGracefullySkipped(t *testing.T) {
	origRun := ipRun
	origOut := ipOutput
	t.Cleanup(func() {
		ipRun = origRun
		ipOutput = origOut
	})

	p := Policy{Mark: 0xc105, Table: 51905, Priority: 10105}
	v4Added := false
	ipOutput = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-6" {
			return nil, errors.New("RTNETLINK answers: Operation not supported")
		}
		return nil, nil
	}
	ipRun = func(args ...string) error {
		if len(args) > 0 && args[0] == "rule" && args[1] == "add" {
			v4Added = true
		}
		return nil
	}
	if err := ensureFailClosedRule(p); err != nil {
		t.Fatalf("expected IPv4 fail-closed to succeed when IPv6 routing is unavailable: %v", err)
	}
	if !v4Added {
		t.Fatal("expected IPv4 unreachable rule to be added")
	}
}

func TestLinuxArmFailClosedRollsBackOnlyNewlyAddedRulesOnPartialFailure(t *testing.T) {
	origRun := ipRun
	origOut := ipOutput
	t.Cleanup(func() {
		ipRun = origRun
		ipOutput = origOut
	})

	p := Policy{Mark: 0xc106, Table: 51906, Priority: 10106}
	rules4 := map[string]string{}
	rules6 := map[string]string{}
	failV6Add := false
	failFlush := false

	ipOutput = func(args ...string) ([]byte, error) {
		if len(args) == 5 && args[1] == "rule" && args[2] == "show" && args[3] == "priority" {
			if args[0] == "-4" {
				if line, ok := rules4[args[4]]; ok {
					return []byte(line + "\n"), nil
				}
				return nil, nil
			}
			if args[0] == "-6" {
				if args[4] == "0" {
					return []byte("0: from all lookup local\n"), nil
				}
				if line, ok := rules6[args[4]]; ok {
					return []byte(line + "\n"), nil
				}
				return nil, nil
			}
		}
		return nil, nil
	}
	ipRun = func(args ...string) error {
		isV6 := len(args) > 0 && args[0] == "-6"
		if isV6 {
			args = args[1:]
		}
		if len(args) >= 2 && args[0] == "rule" && args[1] == "add" {
			prio := args[len(args)-1]
			if isV6 {
				if failV6Add {
					return errors.New("ipv6 rule add failed")
				}
				rules6[prio] = prio + ": from all fwmark 0xc106 unreachable"
				return nil
			}
			rules4[prio] = prio + ": from all fwmark 0xc106 unreachable"
			return nil
		}
		if len(args) >= 2 && args[0] == "rule" && args[1] == "del" {
			prio := args[len(args)-1]
			if isV6 {
				if _, ok := rules6[prio]; !ok {
					return errors.New("not found")
				}
				delete(rules6, prio)
				return nil
			}
			if _, ok := rules4[prio]; !ok {
				return errors.New("not found")
			}
			delete(rules4, prio)
			return nil
		}
		if len(args) >= 2 && args[0] == "route" && args[1] == "flush" && failFlush {
			return errors.New("flush permission denied")
		}
		return nil
	}

	// Case 1: IPv4 succeeds, IPv6 fails -> newly added IPv4 rule must be rolled back.
	failV6Add = true
	if err := armFailClosedPolicy(p); err == nil {
		t.Fatal("expected armFailClosedPolicy to fail when IPv6 rule add fails")
	}
	if rules4["20106"] != "" || rules6["20106"] != "" {
		t.Fatalf("partial IPv4 rule leaked after IPv6 failure: v4=%v v6=%v", rules4, rules6)
	}

	// Case 2: IPv4 + IPv6 succeed, route flush fails -> both newly added rules rolled back.
	failV6Add = false
	failFlush = true
	if err := armFailClosedPolicy(p); err == nil {
		t.Fatal("expected armFailClosedPolicy to fail when route flush fails")
	}
	if rules4["20106"] != "" || rules6["20106"] != "" {
		t.Fatalf("partial v4/v6 rules leaked after flush failure: v4=%v v6=%v", rules4, rules6)
	}

	// Case 3: Pre-existing IPv4 rule already present, IPv6 newly added, flush fails ->
	// pre-existing IPv4 rule MUST be preserved while newly added IPv6 rule is rolled back.
	rules4["20106"] = "20106: from all fwmark 0xc106 unreachable"
	if err := armFailClosedPolicy(p); err == nil {
		t.Fatal("expected armFailClosedPolicy to fail on flush error")
	}
	if rules4["20106"] == "" {
		t.Fatal("pre-existing IPv4 rule was erroneously deleted during rollback")
	}
	if rules6["20106"] != "" {
		t.Fatal("newly added IPv6 rule was not rolled back on flush failure")
	}
}
