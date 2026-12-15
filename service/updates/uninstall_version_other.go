//go:build !windows

package updates

func setWindowsUninstallVersion(_ string) error {
	return nil
}
