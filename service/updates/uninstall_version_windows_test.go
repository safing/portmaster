//go:build windows

package updates

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func testUninstallKeyPath(name string) string {
	return fmt.Sprintf(`Software\PortmasterUninstallTest-%d-%s`, os.Getpid(), name)
}

func createTestUninstallKey(t *testing.T, version string) string {
	t.Helper()

	keyPath := testUninstallKeyPath(strings.ReplaceAll(t.Name(), "/", "-"))
	createTestUninstallKeyAt(t, keyPath, version)
	return keyPath
}

func createTestUninstallKeyAt(t *testing.T, keyPath, version string) {
	t.Helper()

	key, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatalf("create test uninstall key: %v", err)
	}
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
	})

	if err := key.SetStringValue("DisplayName", "Portmaster"); err != nil {
		_ = key.Close()
		t.Fatalf("set DisplayName: %v", err)
	}
	if err := key.SetStringValue("DisplayVersion", version); err != nil {
		_ = key.Close()
		t.Fatalf("set DisplayVersion: %v", err)
	}
	if err := key.Close(); err != nil {
		t.Fatalf("close test uninstall key: %v", err)
	}
}

func readTestUninstallDisplayVersion(t *testing.T, keyPath string) string {
	t.Helper()

	key, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open test uninstall key: %v", err)
	}
	defer func() { _ = key.Close() }()

	version, _, err := key.GetStringValue("DisplayVersion")
	if err != nil {
		t.Fatalf("get DisplayVersion: %v", err)
	}

	return version
}

func requireTestUninstallKeyMissing(t *testing.T, keyPath string) {
	t.Helper()

	key, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err == nil {
		_ = key.Close()
		t.Fatalf("expected uninstall key %q to remain absent", keyPath)
	}
	if !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("unexpected error opening missing uninstall key: %v", err)
	}
}

func TestSetUninstallDisplayVersion(t *testing.T) {
	t.Parallel()

	keyPath := createTestUninstallKey(t, "2.0.24")

	if err := setUninstallDisplayVersion(registry.CURRENT_USER, keyPath, "2.2.9"); err != nil {
		t.Fatalf("set uninstall DisplayVersion: %v", err)
	}
	if err := setUninstallDisplayVersion(registry.CURRENT_USER, keyPath, "2.2.9"); err != nil {
		t.Fatalf("repeat set uninstall DisplayVersion: %v", err)
	}

	if version := readTestUninstallDisplayVersion(t, keyPath); version != "2.2.9" {
		t.Fatalf("expected DisplayVersion %q, got %q", "2.2.9", version)
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open test uninstall key: %v", err)
	}
	defer func() { _ = key.Close() }()

	displayName, _, err := key.GetStringValue("DisplayName")
	if err != nil {
		t.Fatalf("get DisplayName: %v", err)
	}
	if displayName != "Portmaster" {
		t.Fatalf("expected DisplayName %q, got %q", "Portmaster", displayName)
	}
}

func TestSetUninstallDisplayVersionInPaths(t *testing.T) {
	t.Parallel()

	t.Run("updates both registry views", func(t *testing.T) {
		keyPath64 := testUninstallKeyPath("both-64")
		keyPath32 := testUninstallKeyPath("both-32")
		createTestUninstallKeyAt(t, keyPath64, "2.0.24")
		createTestUninstallKeyAt(t, keyPath32, "2.1.0")

		if err := setUninstallDisplayVersionInPaths(
			registry.CURRENT_USER,
			[]string{keyPath64, keyPath32},
			"2.2.9",
		); err != nil {
			t.Fatalf("set uninstall DisplayVersion in paths: %v", err)
		}

		if version := readTestUninstallDisplayVersion(t, keyPath64); version != "2.2.9" {
			t.Fatalf("expected 64-bit view DisplayVersion %q, got %q", "2.2.9", version)
		}
		if version := readTestUninstallDisplayVersion(t, keyPath32); version != "2.2.9" {
			t.Fatalf("expected 32-bit view DisplayVersion %q, got %q", "2.2.9", version)
		}
	})

	t.Run("updates only existing registry view", func(t *testing.T) {
		keyPath64 := testUninstallKeyPath("only-64")
		keyPath32 := testUninstallKeyPath("only-32-missing")
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath32)
		createTestUninstallKeyAt(t, keyPath64, "2.0.24")

		if err := setUninstallDisplayVersionInPaths(
			registry.CURRENT_USER,
			[]string{keyPath64, keyPath32},
			"2.2.9",
		); err != nil {
			t.Fatalf("set uninstall DisplayVersion in paths: %v", err)
		}

		if version := readTestUninstallDisplayVersion(t, keyPath64); version != "2.2.9" {
			t.Fatalf("expected existing view DisplayVersion %q, got %q", "2.2.9", version)
		}
		requireTestUninstallKeyMissing(t, keyPath32)
	})

	t.Run("continues after view error", func(t *testing.T) {
		keyPath := testUninstallKeyPath("continue-existing")
		createTestUninstallKeyAt(t, keyPath, "2.0.24")

		err := setUninstallDisplayVersionInPaths(
			registry.CURRENT_USER,
			[]string{"bad\x00path", keyPath},
			"2.2.9",
		)
		if err == nil {
			t.Fatal("expected error from invalid uninstall path")
		}
		if !strings.Contains(err.Error(), "bad\x00path") {
			t.Fatalf("expected error to identify invalid path, got %q", err)
		}
		if version := readTestUninstallDisplayVersion(t, keyPath); version != "2.2.9" {
			t.Fatalf("expected existing view DisplayVersion %q after partial failure, got %q", "2.2.9", version)
		}
	})

	t.Run("aggregates view errors", func(t *testing.T) {
		err := setUninstallDisplayVersionInPaths(
			registry.CURRENT_USER,
			[]string{"bad\x00first", "bad\x00second"},
			"2.2.9",
		)
		if err == nil {
			t.Fatal("expected aggregated error from invalid uninstall paths")
		}
		for _, badPath := range []string{"bad\x00first", "bad\x00second"} {
			if !strings.Contains(err.Error(), badPath) {
				t.Fatalf("expected aggregated error to include %q, got %q", badPath, err)
			}
		}
	})
}

func TestReconcileWindowsUninstallVersionStartup(t *testing.T) {
	t.Parallel()

	keyPath64 := testUninstallKeyPath("startup-64")
	keyPath32 := testUninstallKeyPath("startup-32")
	createTestUninstallKeyAt(t, keyPath64, "2.0.24")
	createTestUninstallKeyAt(t, keyPath32, "2.0.24")

	writer := func(version string) error {
		return setUninstallDisplayVersionInPaths(
			registry.CURRENT_USER,
			[]string{keyPath64, keyPath32},
			version,
		)
	}
	var warnings []string
	warnf := func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}

	reconcileWindowsUninstallVersion("Portmaster", "2.2.9", writer, warnf)
	if len(warnings) != 0 {
		t.Fatalf("unexpected startup warnings: %v", warnings)
	}
	for _, keyPath := range []string{keyPath64, keyPath32} {
		if version := readTestUninstallDisplayVersion(t, keyPath); version != "2.2.9" {
			t.Fatalf("expected DisplayVersion %q after startup for %q, got %q", "2.2.9", keyPath, version)
		}
	}

	reconcileWindowsUninstallVersion("Portmaster", "2.2.9", writer, warnf)
	if len(warnings) != 0 {
		t.Fatalf("unexpected repeated startup warnings: %v", warnings)
	}
	for _, keyPath := range []string{keyPath64, keyPath32} {
		if version := readTestUninstallDisplayVersion(t, keyPath); version != "2.2.9" {
			t.Fatalf("expected DisplayVersion %q to remain idempotent for %q, got %q", "2.2.9", keyPath, version)
		}
	}
}

func TestSetUninstallDisplayVersionSkipsMissingKey(t *testing.T) {
	t.Parallel()

	keyPath := testUninstallKeyPath("missing-set")
	_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
	if err := setUninstallDisplayVersion(registry.CURRENT_USER, keyPath, "2.2.9"); err != nil {
		t.Fatalf("expected missing uninstall key to be skipped, got: %v", err)
	}

	requireTestUninstallKeyMissing(t, keyPath)
}

func TestReconcileWindowsUninstallVersionSkipsMissingKey(t *testing.T) {
	t.Parallel()

	keyPath := testUninstallKeyPath("missing-reconcile")
	_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)

	var warnings []string
	reconcileWindowsUninstallVersion(
		"Portmaster",
		"2.2.9",
		func(version string) error {
			return setUninstallDisplayVersion(registry.CURRENT_USER, keyPath, version)
		},
		func(format string, args ...any) {
			warnings = append(warnings, fmt.Sprintf(format, args...))
		},
	)

	if len(warnings) != 0 {
		t.Fatalf("expected missing uninstall key to be skipped, got warnings: %v", warnings)
	}

	requireTestUninstallKeyMissing(t, keyPath)
}
