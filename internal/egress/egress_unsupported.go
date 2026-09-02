//go:build !linux && !darwin

package egress

import (
	"fmt"
	"syscall"
)

func setupHostRoute(_ string) error {
	return fmt.Errorf("NETWORK_MODE=host is only supported on Linux and macOS")
}

func clearHostRoute() {}

func bindSocket(_ string, _ syscall.RawConn) error {
	return fmt.Errorf("NETWORK_MODE=host is only supported on Linux and macOS")
}

func bindDeviceSocket(_ string, _ syscall.RawConn) error {
	return fmt.Errorf("temporary tunnel verification is only supported on Linux and macOS")
}

func setupDeviceRoute(_ string) (func(), error) {
	return nil, fmt.Errorf("temporary tunnel verification is only supported on Linux and macOS")
}

func switchHostRoute(_ string) error {
	return fmt.Errorf("NETWORK_MODE=host is only supported on Linux and macOS")
}

func replaceDefaultDev(_ string) error {
	return fmt.Errorf("container-mode default route replacement is only supported on Linux")
}
