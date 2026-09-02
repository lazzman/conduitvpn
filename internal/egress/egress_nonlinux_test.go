//go:build !linux

package egress

import "testing"

func TestReplaceDefaultDevUnsupportedOnNonLinux(t *testing.T) {
	if err := ReplaceDefaultDev("utun0"); err == nil {
		t.Fatal("ReplaceDefaultDev must fail on non-Linux platforms instead of silently succeeding")
	}
}
