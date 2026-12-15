package updates

import (
	"strings"

	semver "github.com/hashicorp/go-version"

	"github.com/safing/portmaster/base/info"
	"github.com/safing/portmaster/base/log"
)

const portmasterProductName = "Portmaster"

// ReconcileWindowsUninstallVersion updates the DisplayVersion of existing
// per-machine Portmaster uninstall entries (64-bit and WOW6432Node views) to
// the current release version. Non-Portmaster products, development versions,
// and missing entries are skipped. Registry errors are logged so they cannot
// block startup.
func ReconcileWindowsUninstallVersion() {
	productInfo := info.GetInfo()
	reconcileWindowsUninstallVersion(
		productInfo.Name,
		productInfo.Version,
		setWindowsUninstallVersion,
		log.Warningf,
	)
}

func reconcileWindowsUninstallVersion(
	productName string,
	currentVersion string,
	writer func(string) error,
	warnf func(string, ...any),
) {
	if productName != portmasterProductName {
		return
	}

	if err := writeUninstallDisplayVersion(currentVersion, writer); err != nil && warnf != nil {
		warnf("updates: failed to reconcile uninstall entry DisplayVersion: %s", err)
	}
}

func (u *Updater) updateUninstallVersion(version string) {
	if !u.cfg.UpdateWindowsUninstallVersion {
		return
	}

	if err := writeUninstallDisplayVersion(version, u.uninstallVersionWriter); err != nil {
		log.Warningf("updates/%s: failed to update uninstall entry DisplayVersion: %s", u.cfg.Name, err)
	}
}

func writeUninstallDisplayVersion(version string, writer func(string) error) error {
	normalized, ok := normalizeUninstallVersion(version)
	if !ok || writer == nil {
		return nil
	}

	return writer(normalized)
}

func normalizeUninstallVersion(version string) (string, bool) {
	version = strings.TrimSpace(version)
	if version == "" || strings.Contains(strings.ToLower(version), "dev") {
		return "", false
	}

	parsed, err := semver.NewVersion(version)
	if err != nil || parsed.Core().Equal(zeroVersion) {
		return "", false
	}

	return parsed.String(), true
}
