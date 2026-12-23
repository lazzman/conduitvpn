package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"conduitvpn/internal/config"
	"conduitvpn/internal/node"
	"conduitvpn/internal/state"
)

func TestLoadRouteGroupsMigratesLegacyRouteJSON(t *testing.T) {
	dir := t.TempDir()
	st := state.NewStore(dir)
	if err := st.SaveRoute(state.Route{Mode: "country", Country: "JP", Node: ""}); err != nil {
		t.Fatal(err)
	}

	m := New(config.Config{DataDir: dir, NetworkMode: "host", RouteMode: "auto"})
	groups := m.ListRouteGroups()
	if len(groups) != 1 {
		t.Fatalf("len(groups) = %d, want 1", len(groups))
	}
	if groups[0].ID != state.DefaultRouteGroupID || groups[0].Mode != "country" || groups[0].Country != "JP" || !groups[0].Enabled {
		t.Fatalf("migrated default group = %+v", groups[0])
	}
	if groups[0].EgressMark == 0 || groups[0].EgressTable == 0 {
		t.Fatalf("expected isolated egress policy on host mode: %+v", groups[0])
	}
	mode, country, _ := m.RouteConfig()
	if mode != "country" || country != "JP" {
		t.Fatalf("legacy RouteConfig() = %s/%s, want country/JP", mode, country)
	}
}

func TestRouteGroupCRUDPersistenceAndPolicyIsolation(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, NetworkMode: "container", RouteMode: "auto"}
	m := New(cfg)

	defSnap, ok := m.GetRouteGroup(state.DefaultRouteGroupID)
	if !ok {
		t.Fatal("default route group missing")
	}
	if defSnap.EgressMark == 0 || defSnap.EgressTable == 0 {
		t.Fatalf("container mode should also use isolated egress policy: %+v", defSnap)
	}

	// Create two distinct route groups.
	jp, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "jp",
		Name:    "Japan",
		Mode:    "country",
		Country: "jp",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create jp: %v", err)
	}
	if jp.Country != "JP" || !jp.Enabled || jp.EgressMark == defSnap.EgressMark || jp.EgressTable == defSnap.EgressTable {
		t.Fatalf("jp group unexpected or policy collided: %+v vs default %+v", jp, defSnap)
	}

	us, err := m.CreateRouteGroup(state.RouteGroup{
		Name:    "US Fixed",
		Mode:    "fixed",
		Node:    "vpn-us-01",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create us: %v", err)
	}
	if us.ID != "us-fixed" || us.Enabled || us.EgressMark == jp.EgressMark || us.EgressMark == defSnap.EgressMark {
		t.Fatalf("us group unexpected: %+v", us)
	}

	// EgressForGroup returns distinct controllers per group.
	egDef, err := m.EgressForGroup("")
	if err != nil || egDef != m.Egress() {
		t.Fatalf("default egress mismatch: %v", err)
	}
	egJP, err := m.EgressForGroup("jp")
	if err != nil || egJP == egDef || egJP.Mark() != jp.EgressMark {
		t.Fatalf("jp egress mismatch: ctl=%v err=%v", egJP, err)
	}
	if _, err := m.EgressForGroup("missing"); !errors.Is(err, ErrRouteGroupNotFound) {
		t.Fatalf("missing group err = %v, want ErrRouteGroupNotFound", err)
	}

	// Update group mode and enabled state.
	updated, err := m.UpdateRouteGroup("us-fixed", state.RouteGroup{
		Name:    "US Auto",
		Mode:    "country",
		Country: "us,ca",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("update us-fixed: %v", err)
	}
	if updated.Name != "US Auto" || updated.Mode != "country" || updated.Country != "US,CA" || !updated.Enabled {
		t.Fatalf("updated group = %+v", updated)
	}

	// Persistence across restart.
	restarted := New(cfg)
	groups := restarted.ListRouteGroups()
	if len(groups) != 3 {
		t.Fatalf("restarted groups = %d, want 3", len(groups))
	}
	if groups[0].ID != state.DefaultRouteGroupID || groups[1].ID != "jp" || groups[2].ID != "us-fixed" {
		t.Fatalf("restarted group order = %+v", groups)
	}
	if groups[2].Country != "US,CA" || !groups[2].Enabled {
		t.Fatalf("restarted us-fixed = %+v", groups[2])
	}

	// Cannot delete default or in-use group.
	if err := restarted.DeleteRouteGroup(state.DefaultRouteGroupID); !errors.Is(err, ErrCannotDeleteDefaultGroup) {
		t.Fatalf("delete default err = %v, want ErrCannotDeleteDefaultGroup", err)
	}
	restarted.SetGroupInUseFunc(func(id string) bool { return id == "jp" })
	if err := restarted.DeleteRouteGroup("jp"); !errors.Is(err, ErrRouteGroupInUse) {
		t.Fatalf("delete in-use err = %v, want ErrRouteGroupInUse", err)
	}
	restarted.SetGroupInUseFunc(nil)

	// Delete releases policy and updates persistence.
	jpMark := groups[1].EgressMark
	if err := restarted.DeleteRouteGroup("jp"); err != nil {
		t.Fatalf("delete jp: %v", err)
	}
	if _, ok := restarted.GetRouteGroup("jp"); ok {
		t.Fatal("jp group still exists after delete")
	}
	recreated, err := restarted.CreateRouteGroup(state.RouteGroup{
		ID:      "sg",
		Name:    "Singapore",
		Mode:    "country",
		Country: "SG",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create sg: %v", err)
	}
	if recreated.EgressMark != jpMark {
		t.Fatalf("reused mark = 0x%x, want released mark 0x%x", recreated.EgressMark, jpMark)
	}
}

func TestRouteGroupValidationAndLimit(t *testing.T) {
	m := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})

	if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "default", Mode: "auto"}); !errors.Is(err, ErrRouteGroupExists) {
		t.Fatalf("duplicate default err = %v, want ErrRouteGroupExists", err)
	}
	if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "bad id!", Mode: "auto"}); !errors.Is(err, ErrRouteGroupInvalid) {
		t.Fatalf("bad id err = %v, want ErrRouteGroupInvalid", err)
	}
	if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "no-country", Mode: "country"}); !errors.Is(err, ErrRouteGroupInvalid) {
		t.Fatalf("missing country err = %v, want ErrRouteGroupInvalid", err)
	}
	if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "no-node", Mode: "fixed"}); !errors.Is(err, ErrRouteGroupInvalid) {
		t.Fatalf("missing node err = %v, want ErrRouteGroupInvalid", err)
	}

	for i := 1; i < MaxRouteGroups; i++ {
		if _, err := m.CreateRouteGroup(state.RouteGroup{
			ID:      fmt.Sprintf("g-%d", i),
			Mode:    "auto",
			Enabled: false,
		}); err != nil {
			t.Fatalf("create g-%d: %v", i, err)
		}
	}
	if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "overflow", Mode: "auto"}); !errors.Is(err, ErrRouteGroupLimit) {
		t.Fatalf("overflow err = %v, want ErrRouteGroupLimit", err)
	}
}

func TestMultiGroupProtectionAndDemoSelection(t *testing.T) {
	m := NewDemo(config.Config{DataDir: t.TempDir(), Demo: true, RouteMode: "auto"})

	jp, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "jp",
		Name:    "Japan",
		Mode:    "country",
		Country: "JP",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create jp: %v", err)
	}
	if jp.CurrentNode == nil || jp.CurrentNode.CountryShort != "JP" || jp.State != string(StateConnected) {
		t.Fatalf("demo jp slot = %+v", jp)
	}

	us, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "us",
		Name:    "US",
		Mode:    "fixed",
		Node:    "demo-newyork-01",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create us: %v", err)
	}
	if us.CurrentNode == nil || us.CurrentNode.HostName != "demo-newyork-01" {
		t.Fatalf("demo us slot = %+v", us)
	}

	// Both group-active nodes and fixed nodes are protected from history eviction.
	if !m.isProtectedNode(&node.Node{HostName: "demo-newyork-01", IP: "203.0.113.50"}) {
		t.Fatal("expected non-default group active/fixed node to be protected")
	}

	// Disabling a group clears its active demo node and marks it idle.
	disabled, err := m.UpdateRouteGroup("jp", state.RouteGroup{
		Name:    "Japan",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("disable jp: %v", err)
	}
	if disabled.State != string(StateIdle) || disabled.CurrentNode != nil {
		t.Fatalf("disabled demo slot = %+v", disabled)
	}

	// Snapshot includes all route groups while keeping default at top level.
	snap := m.Snapshot()
	if len(snap.RouteGroups) != 3 {
		t.Fatalf("snapshot route_groups = %d, want 3", len(snap.RouteGroups))
	}
}

func TestRouteGroupConcurrentAccessNoRace(t *testing.T) {
	m := NewDemo(config.Config{DataDir: t.TempDir(), Demo: true, RouteMode: "auto"})
	if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "jp", Mode: "country", Country: "JP", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = m.Snapshot()
			_ = m.ListRouteGroups()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.setCandidatePool(demoNodes(uint32(i)))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.markNodeAlive(&node.Node{HostName: "demo-tokyo-01", IP: "203.0.113.10", LastAliveAt: time.Now().UTC().Format(time.RFC3339)})
		}
	}()
	wg.Wait()
}

func TestRouteCandidateDetailDistinguishesMissingAndBlacklisted(t *testing.T) {
	cases := []struct {
		name                 string
		mode, country, fixed string
		want                 string
	}{
		{name: "country", mode: "country", country: "gb", want: "no candidates for country: GB"},
		{name: "fixed", mode: "fixed", fixed: "vpn-gb-1", want: "locked node not found in candidate pool: vpn-gb-1"},
		{name: "auto", mode: "auto", want: "no candidates for route mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := routeCandidateDetail(tc.mode, tc.country, tc.fixed); got != tc.want {
				t.Fatalf("routeCandidateDetail() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFixedRouteStillRetriesItsPermanentlyBlacklistedTarget(t *testing.T) {
	m := testManager(t, "fixed", "", "vpn-kr-1")
	target := &node.Node{HostName: "vpn-kr-1", IP: "1.1.1.3"}
	m.mu.Lock()
	m.blacklist[target.HostName] = state.BlacklistEntry{Reason: "handshake timeout", MarkedAt: "2026-01-01T00:00:00Z"}
	m.mu.Unlock()

	if !m.defaultSlot.hasEligibleCandidate([]*node.Node{target}) {
		t.Fatal("fixed mode must keep its locked target eligible for retry")
	}
	if !m.defaultSlot.isFixedNode(target) {
		t.Fatal("target should still be recognized as the fixed node")
	}
}

func TestSlotReportsNoCandidatesForRouteMode(t *testing.T) {
	m := testManager(t, "country", "GB", "")
	m.setCandidatePool([]*node.Node{{HostName: "vpn-jp-1", IP: "1.1.1.1", CountryShort: "JP"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.defaultSlot.run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snap := m.Snapshot()
		if snap.State == string(StateDrifting) {
			if snap.Detail != "no candidates for country: GB" {
				t.Fatalf("drifting detail = %q, want country-specific detail", snap.Detail)
			}
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("slot did not stop after cancellation")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	t.Fatalf("slot did not report missing country candidates: %+v", m.Snapshot())
}

func TestUpdateRouteGroupConcurrentDisableEnableConverges(t *testing.T) {
	m := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m.mu.Lock()
	m.taskCtx = ctx
	m.mu.Unlock()
	m.slotsMu.Lock()
	m.running = true
	m.slotsMu.Unlock()

	if _, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "jp",
		Name:    "Japan",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	}); err != nil {
		t.Fatalf("create jp: %v", err)
	}

	m.slotsMu.RLock()
	slot := m.slots["jp"]
	m.slotsMu.RUnlock()

	var starts atomic.Int32
	var active atomic.Int32
	inTeardown := make(chan struct{}, 1)
	releaseTeardown := make(chan struct{})

	slot.runFn = func(slotCtx context.Context) {
		n := starts.Add(1)
		active.Add(1)
		defer active.Add(-1)
		<-slotCtx.Done()
		if n == 1 {
			// Hold the first supervisor in teardown so a concurrent enable
			// arrives while s.running is still true.
			select {
			case inTeardown <- struct{}{}:
			default:
			}
			<-releaseTeardown
		}
	}

	// Enable initially so runFn #1 is active.
	if _, err := m.UpdateRouteGroup("jp", state.RouteGroup{
		Name: "Japan", Mode: "country", Country: "JP", Enabled: true,
	}); err != nil {
		t.Fatalf("initial enable: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for active.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if active.Load() != 1 {
		t.Fatalf("active supervisors = %d, want 1", active.Load())
	}

	// Trigger disable in the background and wait until runFn #1 is stuck in teardown.
	disableDone := make(chan error, 1)
	go func() {
		_, err := m.UpdateRouteGroup("jp", state.RouteGroup{
			Name: "Japan", Mode: "country", Country: "JP", Enabled: false,
		})
		disableDone <- err
	}()
	select {
	case <-inTeardown:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for supervisor teardown")
	}

	// Concurrently re-enable while the old supervisor is still tearing down.
	enableDone := make(chan error, 1)
	go func() {
		_, err := m.UpdateRouteGroup("jp", state.RouteGroup{
			Name: "Japan", Mode: "country", Country: "JP", Enabled: true,
		})
		enableDone <- err
	}()
	// Give the enable call time to update slot.enabled and queue on lifecycleMu.
	time.Sleep(30 * time.Millisecond)
	close(releaseTeardown)

	if err := <-disableDone; err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if err := <-enableDone; err != nil {
		t.Fatalf("re-enable failed: %v", err)
	}

	// The slot must converge to enabled with a live replacement supervisor (#2).
	if !slot.isEnabled() {
		t.Fatal("slot should remain enabled")
	}
	deadline = time.Now().Add(time.Second)
	for (starts.Load() < 2 || active.Load() != 1) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if starts.Load() < 2 || active.Load() != 1 {
		t.Fatalf("supervisor did not restart after disable/enable race: starts=%d active=%d", starts.Load(), active.Load())
	}

	slot.stop()
	if active.Load() != 0 {
		t.Fatalf("supervisor still active after stop: %d", active.Load())
	}
}

func TestPatchRouteGroupClearsStaleModeFieldsAndDestroyBlocksReconcile(t *testing.T) {
	m := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})
	if _, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "jp",
		Name:    "Japan",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}

	// Switching mode to auto must clear stale Country/Node.
	autoMode := "auto"
	updated, err := m.PatchRouteGroup("jp", RouteGroupPatch{Mode: &autoMode})
	if err != nil {
		t.Fatalf("patch to auto: %v", err)
	}
	if updated.Mode != "auto" || updated.Country != "" || updated.Node != "" {
		t.Fatalf("stale mode fields not cleared: %+v", updated)
	}

	// Switching back to country without supplying country must fail validation.
	countryMode := "country"
	if _, err := m.PatchRouteGroup("jp", RouteGroupPatch{Mode: &countryMode}); !errors.Is(err, ErrRouteGroupInvalid) {
		t.Fatalf("patch to country without code err = %v, want ErrRouteGroupInvalid", err)
	}

	// Destroyed slot ignores late reconcile() calls so recycled egress policies
	// cannot be cleared by a deleted group's racing update.
	m.slotsMu.RLock()
	oldSlot := m.slots["jp"]
	m.slotsMu.RUnlock()
	if err := m.DeleteRouteGroup("jp"); err != nil {
		t.Fatalf("delete jp: %v", err)
	}
	oldSlot.reconcile(context.Background(), true)
	if !oldSlot.destroyed {
		t.Fatal("deleted slot should remain destroyed")
	}
}

func TestShutdownRunsBeforeDestroyHookAndRejectsLateDelete(t *testing.T) {
	m := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})
	if _, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "jp",
		Name:    "Japan",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate Manager.Run shutdown sequence: beforeDestroy runs while slots
	// are still alive, and DeleteRouteGroup/CreateRouteGroup are rejected once
	// shuttingDown is set so deleteWG.Add cannot race with deleteWG.Wait.
	m.slotsMu.RLock()
	jpSlot := m.slots["jp"]
	m.slotsMu.RUnlock()

	var events []string
	m.SetBeforeDestroyFunc(func() {
		jpSlot.lifecycleMu.Lock()
		destroyedDuringHook := jpSlot.destroyed
		jpSlot.lifecycleMu.Unlock()
		if destroyedDuringHook {
			t.Errorf("slot was already destroyed before beforeDestroy hook ran")
		}
		events = append(events, "beforeDestroy")
		if err := m.DeleteRouteGroup("jp"); !errors.Is(err, ErrManagerShuttingDown) {
			t.Errorf("DeleteRouteGroup during shutdown = %v, want ErrManagerShuttingDown", err)
		}
		if _, err := m.CreateRouteGroup(state.RouteGroup{ID: "us", Mode: "country", Country: "US"}); !errors.Is(err, ErrManagerShuttingDown) {
			t.Errorf("CreateRouteGroup during shutdown = %v, want ErrManagerShuttingDown", err)
		}
	})

	// Drive the real Manager.Run with a pre-cancelled context so even an early
	// exit during fetchAndBench executes beforeDestroy and destroys all slots.
	// Mark failClosedArmed as already armed (matching cmd/conduitvpn startup) so
	// unprivileged Linux CI runners without CAP_NET_ADMIN do not invoke ip rule add.
	m.slotsMu.Lock()
	m.failClosedArmed = true
	m.slotsMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Run(ctx); err != nil {
		t.Fatalf("Run with cancelled ctx returned error: %v", err)
	}

	jpSlot.lifecycleMu.Lock()
	jpDestroyed := jpSlot.destroyed
	jpSlot.lifecycleMu.Unlock()
	if !jpDestroyed {
		t.Fatal("expected jp slot to be destroyed on early cancelled Run exit")
	}
	if len(events) != 1 || events[0] != "beforeDestroy" {
		t.Fatalf("unexpected beforeDestroy events: %v", events)
	}
}

func TestSetRouteConfigPreservesDefaultGroupNameAndEnabled(t *testing.T) {
	m := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})
	customName := "Primary Exit"
	disabled := false
	if _, err := m.PatchRouteGroup(state.DefaultRouteGroupID, RouteGroupPatch{
		Name:    &customName,
		Enabled: &disabled,
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetRouteConfig("country", "JP", ""); err != nil {
		t.Fatalf("SetRouteConfig: %v", err)
	}
	snap, ok := m.GetRouteGroup(state.DefaultRouteGroupID)
	if !ok {
		t.Fatal("default route group missing")
	}
	if snap.Name != customName || snap.Enabled != false || snap.Mode != "country" || snap.Country != "JP" {
		t.Fatalf("SetRouteConfig clobbered unrelated default fields: %+v", snap)
	}
}

func TestCorruptOrEmptyRouteGroupsJSONRefusesSilentFallback(t *testing.T) {
	// 1. Corrupt JSON must set LoadErr, block ArmFailClosed/Run, and preserve file on disk.
	dir1 := t.TempDir()
	rgPath1 := filepath.Join(dir1, "route_groups.json")
	rawCorrupt := []byte("{not-valid-json")
	if err := os.WriteFile(rgPath1, rawCorrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	m1 := New(config.Config{DataDir: dir1, NetworkMode: "host", RouteMode: "auto"})
	if m1.LoadErr() == nil {
		t.Fatal("expected LoadErr for corrupt route_groups.json")
	}
	if err := m1.ArmFailClosed(); err == nil {
		t.Fatal("expected ArmFailClosed to refuse startup when route_groups.json is corrupt")
	}
	if err := m1.Run(context.Background()); err == nil {
		t.Fatal("expected Run to refuse startup when route_groups.json is corrupt")
	}
	after, err := os.ReadFile(rgPath1)
	if err != nil || string(after) != string(rawCorrupt) {
		t.Fatalf("corrupt route_groups.json must remain untouched, got %q err=%v", string(after), err)
	}

	// 2. Empty [] route_groups.json must also fail startup rather than silently migrating.
	dir2 := t.TempDir()
	rgPath2 := filepath.Join(dir2, "route_groups.json")
	if err := os.WriteFile(rgPath2, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	m2 := New(config.Config{DataDir: dir2, NetworkMode: "host", RouteMode: "auto"})
	if m2.LoadErr() == nil {
		t.Fatal("expected LoadErr for empty [] route_groups.json")
	}
}

func TestDisabledGroupFixedNodeDoesNotConsumeProtectedPool(t *testing.T) {
	m := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})
	if _, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "disabled-fixed",
		Name:    "Disabled Fixed",
		Mode:    "fixed",
		Node:    "stale-vpn-01",
		Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	stale := &node.Node{HostName: "stale-vpn-01", IP: "198.51.100.10", ConfigText: "cfg"}
	if m.isProtectedNode(stale) {
		t.Fatal("disabled route group fixed node must not be protected in candidate pool")
	}
	enabled := true
	if _, err := m.PatchRouteGroup("disabled-fixed", RouteGroupPatch{Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	if !m.isProtectedNode(stale) {
		t.Fatal("enabled route group fixed node must be protected")
	}
}

func TestLocalFailurePreservesNodeReputationAndMonitorsPreservedTunnel(t *testing.T) {
	// Case 1: Cold-start local failure (prepareFiles I/O) must NOT blacklist node.
	dir := t.TempDir()
	blockingFile := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m1 := New(config.Config{DataDir: dir, NetworkMode: "host", RouteMode: "auto", ProbeInterval: 5 * time.Millisecond})
	// Point DataDir to a regular file so prepareFiles fails deterministically with errLocalFailure.
	m1.cfg.DataDir = blockingFile
	cand := &node.Node{HostName: "healthy-vpn", IP: "203.0.113.55", ConfigText: "client\ndev tun\nproto udp\nremote 203.0.113.55 1194\n"}
	err := m1.defaultSlot.connectLoop(context.Background(), []*node.Node{cand})
	if !errors.Is(err, errLocalFailure) {
		t.Fatalf("cold-start local failure err = %v, want errLocalFailure", err)
	}
	if m1.isBlacklisted(cand) {
		t.Fatal("healthy node must NOT be blacklisted on local runtime failure")
	}

	// Case 2: Live handoff encountering errLocalFailure keeps monitoring the
	// preserved serving tunnel instead of returning out of connectLoop unmonitored.
	m2 := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto", ProbeInterval: 10 * time.Millisecond})
	slot := m2.defaultSlot
	curNode := &node.Node{HostName: "cur-vpn", IP: "203.0.113.10", ConfigText: "client\n"}
	nextNode := &node.Node{HostName: "next-vpn", IP: "203.0.113.20", ConfigText: "client\n"}
	slot.setCurrent(curNode)

	live := true
	var connectCalls, monitorCalls int
	slot.testLiveFn = func() bool { return live }
	slot.testConnectFn = func(_ context.Context, _ *node.Node) error {
		connectCalls++
		return fmt.Errorf("%w: injected switch egress error", errLocalFailure)
	}
	slot.testMonitorFn = func(_ context.Context, monitored *node.Node, retryAfter time.Duration) error {
		monitorCalls++
		if monitored.HostName != curNode.HostName {
			t.Errorf("monitored host = %q, want preserved %q", monitored.HostName, curNode.HostName)
		}
		if retryAfter != 10*time.Millisecond {
			t.Errorf("retryAfter = %v, want 10ms", retryAfter)
		}
		if monitorCalls == 1 {
			return errLocalRetry
		}
		// Second backoff: simulate preserved tunnel exiting so connectLoop cleans up and exits.
		live = false
		return errors.New("preserved tunnel exited")
	}

	err = slot.connectLoop(context.Background(), []*node.Node{nextNode})
	if err == nil {
		t.Fatal("expected preserved tunnel exit error, got nil")
	}
	if connectCalls < 2 || monitorCalls != 2 {
		t.Fatalf("expected retry loop keeping preserved tunnel monitored: connectCalls=%d monitorCalls=%d", connectCalls, monitorCalls)
	}
	if m2.isBlacklisted(nextNode) {
		t.Fatal("nextNode must NOT be blacklisted on local failure")
	}
	if !m2.isBlacklisted(curNode) {
		t.Fatal("preserved tunnel that degraded during backoff should be handled normally")
	}
}

func TestCreateRouteGroupAutoGeneratesUniqueIDs(t *testing.T) {
	mgr := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})

	first, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "Japan Node",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create first: %v", err)
	}
	if first.ID != "japan-node" {
		t.Fatalf("first.ID = %q, want japan-node", first.ID)
	}

	second, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "Japan Node",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create second: %v", err)
	}
	if second.ID != "japan-node-2" {
		t.Fatalf("second.ID = %q, want japan-node-2", second.ID)
	}

	defNamed, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "Default",
		Mode:    "auto",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create default-named: %v", err)
	}
	if defNamed.ID != "default-2" {
		t.Fatalf("defNamed.ID = %q, want default-2", defNamed.ID)
	}

	num1, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "日本 1",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create num1: %v", err)
	}
	num2, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "美国 1",
		Mode:    "country",
		Country: "US",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create num2: %v", err)
	}
	if num1.ID != "rg-1" || num2.ID != "rg-1-2" {
		t.Fatalf("numeric-only group ids = (%q, %q), want (rg-1, rg-1-2)", num1.ID, num2.ID)
	}

	chinese, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "日本线路",
		Mode:    "country",
		Country: "JP",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create chinese: %v", err)
	}
	if !strings.HasPrefix(chinese.ID, "rg-") || !validRouteGroupID(chinese.ID) {
		t.Fatalf("chinese.ID = %q, want valid rg-<hex>", chinese.ID)
	}

	unnamed, err := mgr.CreateRouteGroup(state.RouteGroup{
		Name:    "",
		Mode:    "auto",
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("create unnamed: %v", err)
	}
	if !strings.HasPrefix(unnamed.ID, "rg-") || unnamed.Name != unnamed.ID || !validRouteGroupID(unnamed.ID) {
		t.Fatalf("unnamed group = %+v, want Name == ID with rg- prefix", unnamed)
	}

	if _, err := mgr.CreateRouteGroup(state.RouteGroup{
		ID:      "japan-node",
		Name:    "Explicit Dup",
		Mode:    "auto",
		Enabled: false,
	}); !errors.Is(err, ErrRouteGroupExists) {
		t.Fatalf("explicit duplicate group id err = %v, want ErrRouteGroupExists", err)
	}
}

func TestCreateRouteGroupAutoGeneratedIDsConcurrent(t *testing.T) {
	mgr := New(config.Config{DataDir: t.TempDir(), NetworkMode: "host", RouteMode: "auto"})

	const workers = 8
	var waitGroup sync.WaitGroup
	results := make(chan RouteGroupSnapshot, workers)
	errs := make(chan error, workers)

	for idx := 0; idx < workers; idx++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			snap, err := mgr.CreateRouteGroup(state.RouteGroup{
				Name:    "JP Line",
				Mode:    "country",
				Country: "JP",
				Enabled: false,
			})
			if err != nil {
				errs <- err
				return
			}
			results <- snap
		}()
	}
	waitGroup.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent CreateRouteGroup error: %v", err)
	}
	seen := make(map[string]struct{}, workers)
	for snap := range results {
		if !validRouteGroupID(snap.ID) {
			t.Fatalf("invalid generated group id: %q", snap.ID)
		}
		if _, dup := seen[snap.ID]; dup {
			t.Fatalf("duplicate generated group id: %q", snap.ID)
		}
		seen[snap.ID] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("unique group ids = %d, want %d", len(seen), workers)
	}
}
