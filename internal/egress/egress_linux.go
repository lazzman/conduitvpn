//go:build linux

package egress

import (
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	routeMark          = "0xc0de"
	routeTable         = "51820"
	routePriority      = "10001"
	probeRouteMark     = "0xc0df"
	probeRouteTable    = "51821"
	probeRoutePriority = "10002"

	// failClosedPriorityOffset places each policy's unreachable fallback rule
	// after its tunnel table lookup (10000..10300) and well before the main
	// table (32766), so marked sockets never fall through to eth0 when a tun
	// device disappears or the slot is idle/disabled.
	failClosedPriorityOffset = 10000
	maxRuleDeletePasses      = 8
)

var (
	ipRun    = defaultRunIP
	ipOutput = defaultOutputIP
)

func (p Policy) failClosedPriority() int {
	return p.Priority + failClosedPriorityOffset
}

type ruleState int

const (
	ruleMissing ruleState = iota
	rulePresent
	ruleConflict
)

func parseMarkToken(token string) (uint64, bool) {
	base, mask, hasMask := strings.Cut(token, "/")
	if hasMask {
		m, err := strconv.ParseUint(mask, 0, 32)
		if err != nil || m != 0xffffffff {
			return 0, false
		}
	}
	val, err := strconv.ParseUint(base, 0, 32)
	if err != nil {
		return 0, false
	}
	return val, true
}

func matchesPolicyRuleLine(line string, p Policy, wantAction string) bool {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	markMatched := false
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "fwmark" {
			if val, ok := parseMarkToken(fields[i+1]); ok && val == uint64(p.Mark) {
				markMatched = true
				break
			}
		}
	}
	if !markMatched {
		return false
	}
	switch wantAction {
	case "unreachable":
		return slices.Contains(fields, "unreachable")
	case "lookup":
		wantTable := strconv.Itoa(p.Table)
		for i := 0; i+1 < len(fields); i++ {
			if (fields[i] == "lookup" || fields[i] == "table") && fields[i+1] == wantTable {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func inspectPolicyRule(family string, priority int, p Policy, wantAction string) (ruleState, error) {
	out, err := ipOutput(family, "rule", "show", "priority", strconv.Itoa(priority))
	if err != nil {
		return ruleMissing, err
	}
	var found, other bool
	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if matchesPolicyRuleLine(line, p, wantAction) {
			found = true
		} else {
			other = true
		}
	}
	if other {
		return ruleConflict, fmt.Errorf("priority %d (%s) occupied by unrelated policy rule", priority, family)
	}
	if found {
		return rulePresent, nil
	}
	return ruleMissing, nil
}

func ipv6PolicyRoutingAvailable() bool {
	_, err := ipOutput("-6", "rule", "show", "priority", "0")
	return err == nil
}

func ensureIPv6FailClosedRule(p Policy) (bool, error) {
	fcPrio := p.failClosedPriority()
	state, err := inspectPolicyRule("-6", fcPrio, p, "unreachable")
	if err != nil {
		if state == ruleConflict {
			return false, fmt.Errorf("verify ipv6 fail-closed policy rule: %w", err)
		}
		if !ipv6PolicyRoutingAvailable() {
			return false, nil
		}
		return false, fmt.Errorf("inspect ipv6 fail-closed policy rule: %w", err)
	}
	if state == rulePresent {
		return false, nil
	}
	if err := ipRun("-6", "rule", "add", "fwmark", p.markHex(), "unreachable", "priority", strconv.Itoa(fcPrio)); err != nil {
		if !ipv6PolicyRoutingAvailable() {
			return false, nil
		}
		return false, fmt.Errorf("install ipv6 fail-closed policy rule: %w", err)
	}
	return true, nil
}

// ensureFailClosedRule guarantees the unreachable fallback rule exists at
// p.failClosedPriority() for IPv4 (and IPv6 when available) without ever
// deleting the last remaining guard or mistaking an unrelated rule for ours.
func ensureFailClosedRule(p Policy) error {
	_, _, err := ensureFailClosedRuleDelta(p)
	return err
}

func ensureFailClosedRuleDelta(p Policy) (addedV4 bool, addedV6 bool, err error) {
	fcPrio := p.failClosedPriority()
	state, err := inspectPolicyRule("-4", fcPrio, p, "unreachable")
	if err != nil {
		return false, false, fmt.Errorf("verify fail-closed policy rule: %w", err)
	}
	if state != rulePresent {
		if err := ipRun("rule", "add", "fwmark", p.markHex(), "unreachable", "priority", strconv.Itoa(fcPrio)); err != nil {
			return false, false, fmt.Errorf("install fail-closed policy rule: %w", err)
		}
		addedV4 = true
	}
	addedV6, err = ensureIPv6FailClosedRule(p)
	if err != nil {
		if addedV4 {
			deleteRuleLoop("fwmark", p.markHex(), "unreachable", "priority", strconv.Itoa(fcPrio))
		}
		return false, false, err
	}
	return addedV4, addedV6, nil
}

// ensureLookupRule guarantees the table lookup rule exists at p.Priority.
func ensureLookupRule(p Policy) error {
	state, err := inspectPolicyRule("-4", p.Priority, p, "lookup")
	if err != nil {
		return fmt.Errorf("verify tunnel policy rule: %w", err)
	}
	if state == rulePresent {
		return nil
	}
	table := strconv.Itoa(p.Table)
	prio := strconv.Itoa(p.Priority)
	if err := ipRun("rule", "add", "fwmark", p.markHex(), "table", table, "priority", prio); err != nil {
		return fmt.Errorf("install tunnel policy rule: %w", err)
	}
	return nil
}

func isBenignFlushError(err error) bool {
	if err == nil {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "not found")
}

func flushPolicyTable(table int) error {
	if err := ipRun("route", "flush", "table", strconv.Itoa(table)); err != nil && !isBenignFlushError(err) {
		return fmt.Errorf("flush tunnel policy table %d: %w", table, err)
	}
	return nil
}

func armFailClosedPolicy(p Policy) error {
	// Arm the unreachable rule first so there is never an unprotected window,
	// then flush any stale route from a previous ungraceful exit.
	// If a later step fails, roll back only the rules newly added during this
	// call so we neither leak partial kernel state nor remove pre-existing rules.
	addedV4, addedV6, err := ensureFailClosedRuleDelta(p)
	if err != nil {
		return err
	}
	if err := flushPolicyTable(p.Table); err != nil {
		fcPrio := strconv.Itoa(p.failClosedPriority())
		if addedV6 {
			deleteFamilyRuleLoop("-6", "fwmark", p.markHex(), "unreachable", "priority", fcPrio)
		}
		if addedV4 {
			deleteRuleLoop("fwmark", p.markHex(), "unreachable", "priority", fcPrio)
		}
		return err
	}
	return nil
}

// setupPolicyRoute installs the tunnel route while preserving the unreachable
// fail-closed rule at every step — including on failure paths.
func setupPolicyRoute(p Policy, _ string, device string) error {
	if err := ensureFailClosedRule(p); err != nil {
		return err
	}
	table := strconv.Itoa(p.Table)
	if err := ipRun("route", "replace", "default", "dev", device, "table", table); err != nil {
		_ = ipRun("route", "flush", "table", table)
		return fmt.Errorf("install tunnel route: %w", err)
	}
	if err := ensureLookupRule(p); err != nil {
		_ = ipRun("route", "flush", "table", table)
		return err
	}
	return nil
}

// clearPolicyRoute ensures the unreachable fail-closed rule is present BEFORE
// flushing the tunnel table and removing the table lookup rule, so external
// marked sockets (sing-box) never fall back to the main table.
func clearPolicyRoute(p Policy, _ string) error {
	if err := ensureFailClosedRule(p); err != nil {
		return err
	}
	table := strconv.Itoa(p.Table)
	prio := strconv.Itoa(p.Priority)
	if err := flushPolicyTable(p.Table); err != nil {
		return err
	}
	deleteRuleLoop("fwmark", p.markHex(), "table", table, "priority", prio)
	return nil
}

// destroyPolicyRoute completely removes all policy rules (including the
// fail-closed fallback) and flushes the table when a policy slot is released
// after all bound inbounds have been stopped.
func destroyPolicyRoute(p Policy, _ string) {
	table := strconv.Itoa(p.Table)
	prio := strconv.Itoa(p.Priority)
	fcPrio := strconv.Itoa(p.failClosedPriority())
	deleteRuleLoop("fwmark", p.markHex(), "table", table, "priority", prio)
	deleteRuleLoop("fwmark", p.markHex(), "unreachable", "priority", fcPrio)
	deleteFamilyRuleLoop("-6", "fwmark", p.markHex(), "unreachable", "priority", fcPrio)
	_ = ipRun("route", "flush", "table", table)
}

func deleteRuleLoop(args ...string) {
	deleteFamilyRuleLoop("", args...)
}

func deleteFamilyRuleLoop(family string, args ...string) {
	var cmd []string
	if family != "" {
		cmd = append(cmd, family)
	}
	cmd = append(cmd, "rule", "del")
	cmd = append(cmd, args...)
	for i := 0; i < maxRuleDeletePasses; i++ {
		if err := ipRun(cmd...); err != nil {
			break
		}
	}
}

func policyRouteCommands(p Policy, device string) [][]string {
	table := strconv.Itoa(p.Table)
	prio := strconv.Itoa(p.Priority)
	fcPrio := strconv.Itoa(p.failClosedPriority())
	return [][]string{
		{"rule", "add", "fwmark", p.markHex(), "unreachable", "priority", fcPrio},
		{"route", "replace", "default", "dev", device, "table", table},
		{"rule", "add", "fwmark", p.markHex(), "table", table, "priority", prio},
	}
}

func policyRouteCleanupCommands(p Policy) [][]string {
	table := strconv.Itoa(p.Table)
	prio := strconv.Itoa(p.Priority)
	fcPrio := strconv.Itoa(p.failClosedPriority())
	return [][]string{
		{"rule", "del", "fwmark", p.markHex(), "table", table, "priority", prio},
		{"rule", "del", "fwmark", p.markHex(), "unreachable", "priority", fcPrio},
		{"route", "flush", "table", table},
	}
}

func switchPolicyRoute(p Policy, _ string, device string) error {
	if err := ensureFailClosedRule(p); err != nil {
		return err
	}
	if err := ipRun(switchPolicyRouteArgs(p, device)...); err != nil {
		return fmt.Errorf("switch tunnel route: %w", err)
	}
	if err := ensureLookupRule(p); err != nil {
		return err
	}
	return nil
}

func switchPolicyRouteArgs(p Policy, device string) []string {
	return []string{"route", "replace", "default", "dev", device, "table", strconv.Itoa(p.Table)}
}

func clearDeviceScopeRoute(_ string) {}

func setupDevicePolicyRoute(p Policy, device string) error {
	return setupPolicyRoute(p, "", device)
}

func clearDevicePolicyRoute(p Policy, _ string) {
	destroyPolicyRoute(p, "")
}

func bindPolicySocket(p Policy, _ string, raw syscall.RawConn) error {
	return markSocket(raw, p.Mark)
}

// Legacy helper wrappers retained for existing unit tests.
func hostRouteCommands(device string) [][]string {
	return policyRouteCommands(legacyHostPolicy, device)
}

func hostRouteCleanupCommands() [][]string {
	return policyRouteCleanupCommands(legacyHostPolicy)
}

func switchHostRouteArgs(device string) []string {
	return switchPolicyRouteArgs(legacyHostPolicy, device)
}

func defaultRunIP(args ...string) error {
	out, err := exec.Command("ip", args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

func defaultOutputIP(args ...string) ([]byte, error) {
	return exec.Command("ip", args...).Output()
}

func markSocket(raw syscall.RawConn, mark int) error {
	var setErr error
	err := raw.Control(func(fd uintptr) {
		setErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, mark)
	})
	if err != nil {
		return err
	}
	if setErr != nil {
		return fmt.Errorf("mark tunnel socket: %w", setErr)
	}
	return nil
}

func replaceDefaultDev(device string) error {
	if err := ipRun(replaceDefaultDevArgs(device)...); err != nil {
		return fmt.Errorf("replace default route: %w", err)
	}
	return nil
}

func replaceDefaultDevArgs(device string) []string {
	return []string{"route", "replace", "default", "dev", device}
}
