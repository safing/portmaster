package updates

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestUpdateUninstallVersionWritesNormalizedVersion(t *testing.T) {
	t.Parallel()

	var calls []string
	updater := &Updater{
		cfg: Config{
			UpdateWindowsUninstallVersion: true,
		},
		uninstallVersionWriter: func(version string) error {
			calls = append(calls, version)
			return nil
		},
	}

	updater.updateUninstallVersion("v2.2.9")

	if len(calls) != 1 || calls[0] != "2.2.9" {
		t.Fatalf("expected one writer call with %q, got %v", "2.2.9", calls)
	}
}

func TestUpdateUninstallVersionSkipsWhenDisabled(t *testing.T) {
	t.Parallel()

	called := false
	updater := &Updater{
		cfg: Config{
			UpdateWindowsUninstallVersion: false,
		},
		uninstallVersionWriter: func(string) error {
			called = true
			return nil
		},
	}

	updater.updateUninstallVersion("2.2.9")

	if called {
		t.Fatal("expected uninstall version update to be skipped when disabled")
	}
}

func TestUpdateUninstallVersionHandlesWriteFailure(t *testing.T) {
	t.Parallel()

	updateErr := errors.New("registry update failed")
	var gotVersion string
	updater := &Updater{
		cfg: Config{
			UpdateWindowsUninstallVersion: true,
		},
		uninstallVersionWriter: func(version string) error {
			gotVersion = version
			return updateErr
		},
	}

	updater.updateUninstallVersion("2.2.9")

	if gotVersion != "2.2.9" {
		t.Fatalf("expected writer call with %q, got %q", "2.2.9", gotVersion)
	}
}

func TestNormalizeUninstallVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		version   string
		want      string
		wantValid bool
	}{
		{name: "release", version: "2.2.9", want: "2.2.9", wantValid: true},
		{name: "prefixed release", version: "v2.2.9", want: "2.2.9", wantValid: true},
		{name: "prerelease", version: "2.2.9-beta.1", want: "2.2.9-beta.1", wantValid: true},
		{name: "empty", version: "", wantValid: false},
		{name: "zero", version: "0.0.0", wantValid: false},
		{name: "prefixed zero", version: "v0.0.0", wantValid: false},
		{name: "dev build", version: "dev build", wantValid: false},
		{name: "tagged dev build", version: "2.2.9 dev build", wantValid: false},
		{name: "dev prerelease", version: "2.2.9-dev", wantValid: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, ok := normalizeUninstallVersion(test.version)
			if got != test.want || ok != test.wantValid {
				t.Fatalf("normalizeUninstallVersion(%q) = (%q, %t), want (%q, %t)",
					test.version, got, ok, test.want, test.wantValid)
			}
		})
	}
}

func TestUpdateUninstallVersionSkipsNonReleasableVersions(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"", "0.0.0", "dev build", "2.2.9 dev build", "2.2.9-dev"} {
		called := false
		updater := &Updater{
			cfg: Config{
				UpdateWindowsUninstallVersion: true,
			},
			uninstallVersionWriter: func(string) error {
				called = true
				return nil
			},
		}
		updater.updateUninstallVersion(version)

		if called {
			t.Fatalf("expected uninstall version update to be skipped for %q", version)
		}
	}
}

func TestReconcileWindowsUninstallVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		productName string
		version     string
		wantVersion string
		wantCalled  bool
	}{
		{
			name:        "updates first fixed release",
			productName: "Portmaster",
			version:     "2.2.9",
			wantVersion: "2.2.9",
			wantCalled:  true,
		},
		{
			name:        "normalizes version",
			productName: "Portmaster",
			version:     "v2.2.9",
			wantVersion: "2.2.9",
			wantCalled:  true,
		},
		{
			name:        "allows prerelease",
			productName: "Portmaster",
			version:     "2.2.9-beta.1",
			wantVersion: "2.2.9-beta.1",
			wantCalled:  true,
		},
		{
			name:        "skips non-Portmaster product",
			productName: "SPN Hub",
			version:     "2.2.9",
		},
		{
			name:        "skips dev build",
			productName: "Portmaster",
			version:     "2.2.9 dev build",
		},
		{
			name:        "skips zero version",
			productName: "Portmaster",
			version:     "0.0.0",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var gotVersion string
			called := false
			var warnings []string
			reconcileWindowsUninstallVersion(
				test.productName,
				test.version,
				func(version string) error {
					called = true
					gotVersion = version
					return nil
				},
				func(format string, args ...any) {
					warnings = append(warnings, fmt.Sprintf(format, args...))
				},
			)

			if called != test.wantCalled {
				t.Fatalf("writer called = %t, want %t", called, test.wantCalled)
			}
			if gotVersion != test.wantVersion {
				t.Fatalf("writer received version %q, want %q", gotVersion, test.wantVersion)
			}
			if len(warnings) != 0 {
				t.Fatalf("unexpected warnings: %v", warnings)
			}
		})
	}
}

func TestReconcileWindowsUninstallVersionLogsWriteFailure(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("registry write failed")
	var warnings []string
	reconcileWindowsUninstallVersion(
		"Portmaster",
		"2.2.9",
		func(string) error {
			return writeErr
		},
		func(format string, args ...any) {
			warnings = append(warnings, fmt.Sprintf(format, args...))
		},
	)

	if len(warnings) != 1 {
		t.Fatalf("expected one warning, got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], writeErr.Error()) {
		t.Fatalf("expected warning to contain %q, got %q", writeErr.Error(), warnings[0])
	}
}
