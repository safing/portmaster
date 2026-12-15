//go:build windows

package updates

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

const (
	portmasterUninstallPath64 = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Portmaster`
	portmasterUninstallPath32 = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Portmaster`
)

func setWindowsUninstallVersion(version string) error {
	return setUninstallDisplayVersionInPaths(
		registry.LOCAL_MACHINE,
		[]string{portmasterUninstallPath64, portmasterUninstallPath32},
		version,
	)
}

func setUninstallDisplayVersionInPaths(root registry.Key, keyPaths []string, version string) error {
	var errs []error
	for _, keyPath := range keyPaths {
		if err := setUninstallDisplayVersion(root, keyPath, version); err != nil {
			errs = append(errs, fmt.Errorf("uninstall entry %s: %w", keyPath, err))
		}
	}

	return errors.Join(errs...)
}

func setUninstallDisplayVersion(root registry.Key, keyPath, version string) error {
	key, err := registry.OpenKey(root, keyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open uninstall registry key: %w", err)
	}
	defer func() { _ = key.Close() }()

	currentVersion, _, err := key.GetStringValue("DisplayVersion")
	if err == nil && currentVersion == version {
		return nil
	}

	if err := key.SetStringValue("DisplayVersion", version); err != nil {
		return fmt.Errorf("set uninstall DisplayVersion: %w", err)
	}

	return nil
}
