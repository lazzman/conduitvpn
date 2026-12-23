package manager

import (
	"errors"
	"testing"

	"conduitvpn/internal/config"
	"conduitvpn/internal/state"
)

func TestDemoSwitchBlacklistAndSingleRestore(t *testing.T) {
	cfg := config.Load()
	cfg.Demo = true
	cfg.DataDir = t.TempDir()
	m := NewDemo(cfg)

	initial, ok := m.GetRouteGroup(state.DefaultRouteGroupID)
	if !ok || initial.CurrentNode == nil {
		t.Fatalf("expected initial demo current node, got %+v", initial)
	}
	firstHost := initial.CurrentNode.HostName

	switched, err := m.SwitchRouteGroupNode(state.DefaultRouteGroupID)
	if err != nil {
		t.Fatalf("SwitchRouteGroupNode failed: %v", err)
	}
	if switched.CurrentNode == nil || switched.CurrentNode.HostName == firstHost {
		t.Fatalf("expected switched node != %q, got %+v", firstHost, switched.CurrentNode)
	}
	secondHost := switched.CurrentNode.HostName

	count, err := m.BlacklistHost(secondHost, "captcha")
	if err != nil || count != 1 {
		t.Fatalf("BlacklistHost(%q) = (%d, %v), want (1, nil)", secondHost, count, err)
	}
	afterBL, _ := m.GetRouteGroup(state.DefaultRouteGroupID)
	if afterBL.CurrentNode == nil || afterBL.CurrentNode.HostName == secondHost {
		t.Fatalf("expected demo slot to fail over off blacklisted %q, got %+v", secondHost, afterBL.CurrentNode)
	}

	restored, count, err := m.RestoreBlacklistHost(secondHost)
	if err != nil || !restored || count != 0 {
		t.Fatalf("RestoreBlacklistHost(%q) = (%v, %d, %v), want (true, 0, nil)", secondHost, restored, count, err)
	}

	restoredAgain, count, err := m.RestoreBlacklistHost(secondHost)
	if err != nil || restoredAgain || count != 0 {
		t.Fatalf("second RestoreBlacklistHost = (%v, %d, %v), want (false, 0, nil)", restoredAgain, count, err)
	}
}

func TestSwitchRouteGroupNodeRejectsFixedAndDisabled(t *testing.T) {
	cfg := config.Load()
	cfg.Demo = true
	cfg.DataDir = t.TempDir()
	m := NewDemo(cfg)

	if _, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "fixed-jp",
		Name:    "Fixed JP",
		Mode:    "fixed",
		Node:    "demo-tokyo-01",
		Enabled: true,
	}); err != nil {
		t.Fatalf("create fixed group: %v", err)
	}
	if _, err := m.SwitchRouteGroupNode("fixed-jp"); !errors.Is(err, ErrRouteGroupFixed) {
		t.Fatalf("fixed switch err = %v, want ErrRouteGroupFixed", err)
	}

	if _, err := m.CreateRouteGroup(state.RouteGroup{
		ID:      "off-group",
		Name:    "Off",
		Mode:    "auto",
		Enabled: false,
	}); err != nil {
		t.Fatalf("create disabled group: %v", err)
	}
	if _, err := m.SwitchRouteGroupNode("off-group"); !errors.Is(err, ErrRouteGroupDisabled) {
		t.Fatalf("disabled switch err = %v, want ErrRouteGroupDisabled", err)
	}

	if _, err := m.BlacklistHost("", ""); !errors.Is(err, ErrBlacklistInvalid) {
		t.Fatalf("empty blacklist host err = %v, want ErrBlacklistInvalid", err)
	}
}
