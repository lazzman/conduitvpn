//go:build !linux && !darwin

package egress

import (
	"fmt"
	"syscall"
)

func armFailClosedPolicy(_ Policy) error { return nil }

func setupPolicyRoute(_ Policy, _, _ string) error {
	return fmt.Errorf("isolated tunnel routing is only supported on Linux and macOS")
}

func clearDeviceScopeRoute(_ string) {}

func clearPolicyRoute(_ Policy, _ string) error { return nil }

func destroyPolicyRoute(_ Policy, _ string) {}

func switchPolicyRoute(_ Policy, _, _ string) error {
	return fmt.Errorf("isolated tunnel routing is only supported on Linux and macOS")
}

func setupDevicePolicyRoute(_ Policy, _ string) error {
	return fmt.Errorf("temporary tunnel verification is only supported on Linux and macOS")
}

func clearDevicePolicyRoute(_ Policy, _ string) {}

func bindPolicySocket(_ Policy, _ string, _ syscall.RawConn) error {
	return fmt.Errorf("isolated tunnel routing is only supported on Linux and macOS")
}

func replaceDefaultDev(_ string) error {
	return fmt.Errorf("container-mode default route replacement is only supported on Linux")
}
