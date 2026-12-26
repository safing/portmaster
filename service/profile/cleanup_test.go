package profile

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safing/portmaster/base/api"
	"github.com/safing/portmaster/base/database"
)

func TestVolumeRoot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		goos string
		want string
	}{
		{name: "unix absolute", path: "/usr/bin/app", goos: "linux", want: "/"},
		{name: "unix relative", path: "bin/app", goos: "linux", want: ""},
		{name: "windows drive backslash", path: `C:\Program Files\App\app.exe`, goos: "windows", want: `C:\`},
		{name: "windows drive forward slash", path: "d:/Games/game.exe", goos: "windows", want: `d:\`},
		{name: "windows unc", path: `\\fileserver\share\dir\app.exe`, goos: "windows", want: ""},
		{name: "windows unc forward slash", path: `//fileserver/share/app.exe`, goos: "windows", want: ""},
		{name: "windows extended drive", path: `\\?\C:\VeryLong\app.exe`, goos: "windows", want: `\\?\C:\`},
		{name: "windows extended unc", path: `\\?\UNC\nas\apps\tool.exe`, goos: "windows", want: ""},
		{name: "windows device path ignored", path: `\\.\PhysicalDrive0`, goos: "windows", want: ""},
		{name: "windows drive-relative ignored", path: `C:relative\app.exe`, goos: "windows", want: ""},
		{name: "windows relative ignored", path: `relative\app.exe`, goos: "windows", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, volumeRoot(tc.path, tc.goos))
		})
	}
}

func TestCheckPathForOS(t *testing.T) {
	t.Parallel()

	statMap := func(results map[string]error) func(string) (fs.FileInfo, error) {
		return func(path string) (fs.FileInfo, error) {
			err, ok := results[path]
			if !ok {
				return nil, fs.ErrNotExist
			}
			return nil, err
		}
	}

	assert.Equal(t, pathExists, checkPathForOS("/usr/bin/alive", "linux", statMap(map[string]error{
		"/usr/bin/alive": nil,
	})))

	assert.Equal(t, pathMissing, checkPathForOS("/usr/bin/gone", "linux", statMap(map[string]error{})))

	assert.Equal(t, pathUnknown, checkPathForOS("relative/gone", "linux", statMap(map[string]error{})))

	// Apps on removable, network or manually mounted storage may just be
	// unavailable. These paths must not be accessed at all, as this may block.
	noStat := func(path string) (fs.FileInfo, error) {
		t.Errorf("unexpected access to %s", path)
		return nil, fs.ErrNotExist
	}
	for _, p := range []string{
		"/media/user/usb/app", "/run/media/user/usb/app", "/mnt/games/app",
		"/var/mnt/games/app", "/run/user/1000/gvfs/app", "//mnt/games/app",
	} {
		assert.Equal(t, pathUnknown, checkPathForOS(p, "linux", noStat), p)
	}
	for _, p := range []string{`\\nas\share\tool.exe`, `//nas/share/tool.exe`, `\\?\UNC\nas\share\tool.exe`} {
		assert.Equal(t, pathUnknown, checkPathForOS(p, "windows", noStat), p)
	}
	assert.Equal(t, pathMissing, checkPathForOS("/mntfoo/app", "linux", statMap(map[string]error{})))

	assert.Equal(t, pathUnknown, checkPathForOS("/root/secret", "linux", statMap(map[string]error{
		"/root/secret": fs.ErrPermission,
	})))

	assert.Equal(t, pathUnknown, checkPathForOS("/io/fail", "linux", statMap(map[string]error{
		"/io/fail": errors.New("input/output error"),
	})))

	assert.Equal(t, pathMissing, checkPathForOS(`C:\Program Files\Old\app.exe`, "windows", statMap(map[string]error{
		`C:\`: nil,
	})))

	assert.Equal(t, pathUnknown, checkPathForOS(`E:\Games\app.exe`, "windows", statMap(map[string]error{
		`C:\`: nil,
	})))

	assert.Equal(t, pathUnknown, checkPathForOS("", "windows", statMap(map[string]error{})))
}

func TestExtractExactPathFingerprints(t *testing.T) {
	t.Parallel()

	t.Run("exact path", func(t *testing.T) {
		t.Parallel()
		paths, ok := extractExactPathFingerprints(&Profile{
			ID:     "p1",
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/app/bin"},
			},
		})
		assert.True(t, ok)
		assert.Equal(t, []string{"/opt/app/bin"}, paths)
	})

	t.Run("multiple exact paths deduplicated", func(t *testing.T) {
		t.Parallel()
		paths, ok := extractExactPathFingerprints(&Profile{
			ID:     "p2",
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/v1/app"},
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/v2/app"},
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/v1/app"},
			},
		})
		assert.True(t, ok)
		assert.Equal(t, []string{"/opt/v1/app", "/opt/v2/app"}, paths)
	})

	t.Run("legacy linked path", func(t *testing.T) {
		t.Parallel()
		paths, ok := extractExactPathFingerprints(&Profile{
			ID:         "legacy",
			Source:     SourceLocal,
			LinkedPath: "/opt/legacy/app",
		})
		assert.True(t, ok)
		assert.Equal(t, []string{"/opt/legacy/app"}, paths)
	})

	ineligible := []struct {
		name    string
		profile *Profile
	}{
		{name: "nil", profile: nil},
		{name: "special source", profile: &Profile{ID: "p", Source: SourceSpecial, LinkedPath: "/a"}},
		{name: "internal", profile: &Profile{ID: "p", Source: SourceLocal, Internal: true, LinkedPath: "/a"}},
		{name: "special ID", profile: &Profile{ID: SystemProfileID, Source: SourceLocal, LinkedPath: "/a"}},
		{name: "underscore ID", profile: &Profile{ID: "_custom", Source: SourceLocal, LinkedPath: "/a"}},
		{name: "no fingerprints", profile: &Profile{ID: "empty", Source: SourceLocal}},
		{name: "winstore tag", profile: &Profile{
			ID:               "store",
			Source:           SourceLocal,
			PresentationPath: `C:\Program Files\WindowsApps\Foo_1.0\foo.exe`,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypeTagID, Key: "winstore-app-name", Operation: FingerprintOperationEqualsID, Value: "Foo"},
			},
		}},
		{name: "mixed exact and prefix", profile: &Profile{
			ID:     "mixed",
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/a"},
				{Type: FingerprintTypePathID, Operation: FingerprintOperationPrefixID, Value: "/opt/foo/"},
			},
		}},
		{name: "regex path", profile: &Profile{
			ID:     "regex",
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationRegexID, Value: `^/opt/foo/.*`},
			},
		}},
		{name: "blank fingerprint value", profile: &Profile{
			ID:     "blank",
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "   "},
			},
		}},
	}

	for _, tc := range ineligible {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			paths, ok := extractExactPathFingerprints(tc.profile)
			assert.False(t, ok)
			assert.Nil(t, paths)
		})
	}
}

func TestHasCustomSettings(t *testing.T) {
	t.Parallel()

	assert.False(t, hasCustomSettings(&Profile{}))
	assert.False(t, hasCustomSettings(&Profile{
		Config: map[string]any{"filter": map[string]any{}},
	}))
	assert.True(t, hasCustomSettings(&Profile{
		LastEdited: 1700000000,
	}))
	assert.True(t, hasCustomSettings(&Profile{
		Config: map[string]any{
			"filter": map[string]any{
				"endpoints": []string{"- example.com"},
			},
		},
	}))
	assert.True(t, hasCustomSettings(&Profile{
		Config: map[string]any{
			"filter": map[any]any{
				"defaultAction": "block",
			},
		},
	}))
}

func TestFindAndCleanupDeadProfiles(t *testing.T) {
	ensureTestCoreDB(t)

	// Reset package state used by tests and restore on cleanup.
	prevMeta := meta
	meta = &ProfilesMetadata{States: make(map[string]*MetaState)}
	activeProfilesLock.Lock()
	prevActive := activeProfiles
	activeProfiles = make(map[string]*Profile)
	activeProfilesLock.Unlock()
	t.Cleanup(func() {
		meta = prevMeta
		activeProfilesLock.Lock()
		activeProfiles = prevActive
		activeProfilesLock.Unlock()
	})

	tmpDir := t.TempDir()
	aliveBin := filepath.Join(tmpDir, "alive-app")
	require.NoError(t, os.WriteFile(aliveBin, []byte("ok"), 0o600))
	deadBinA := filepath.Join(tmpDir, "deleted-updater-v1")
	deadBinB := filepath.Join(tmpDir, "deleted-updater-v2")
	deadBinCustom := filepath.Join(tmpDir, "deleted-custom-app")
	deadBinActive := filepath.Join(tmpDir, "deleted-but-active")

	saveProfile := func(p *Profile) *Profile {
		p = New(p)
		require.NoError(t, p.Save())
		t.Cleanup(func() {
			_ = p.delete()
		})
		return p
	}

	untouchedDead := saveProfile(&Profile{
		ID:               "dead-untouched",
		Source:           SourceLocal,
		Name:             "LogiOptions+ Updater",
		PresentationPath: deadBinA,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinA},
		},
	})
	knownLastSeen := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	meta.States[untouchedDead.ScopedID()] = &MetaState{
		State: MetaStateSeen,
		At:    knownLastSeen,
	}

	customDead := saveProfile(&Profile{
		ID:               "dead-custom",
		Source:           SourceLocal,
		Name:             "Custom Rule App",
		PresentationPath: deadBinCustom,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinCustom},
		},
		Config: map[string]any{
			CfgOptionEndpointsKey: []string{"- tracker.example"},
		},
	})

	mergedDead := saveProfile(&Profile{
		ID:               "dead-merged",
		Source:           SourceLocal,
		Name:             "Merged Dead App",
		PresentationPath: "",
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinA},
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinB},
		},
	})

	partiallyAlive := saveProfile(&Profile{
		ID:               "partially-alive",
		Source:           SourceLocal,
		Name:             "Partially Alive Merged App",
		PresentationPath: deadBinA,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinA},
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: aliveBin},
		},
	})

	aliveProfile := saveProfile(&Profile{
		ID:               "alive-profile",
		Source:           SourceLocal,
		Name:             "Alive App",
		PresentationPath: aliveBin,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: aliveBin},
		},
	})

	cachedDead := saveProfile(&Profile{
		ID:               "cached-dead",
		Source:           SourceLocal,
		Name:             "Recently Uninstalled App",
		PresentationPath: deadBinActive,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinActive},
		},
	})
	// Recently used profiles stay in the 1-hour activeProfiles cache even after
	// exiting and being uninstalled; they must still be detected as dead.
	addActiveProfile(cachedDead)

	// Files of running apps may be missing too, eg. in containers.
	runningProfile := saveProfile(&Profile{
		ID:               "running-profile",
		Source:           SourceLocal,
		Name:             "Running App",
		PresentationPath: deadBinA,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: deadBinA},
		},
	})
	prevInUseCheck := inUseCheck
	SetInUseCheck(func(scopedID string) bool { return scopedID == runningProfile.ScopedID() })
	t.Cleanup(func() { inUseCheck = prevInUseCheck })

	tagProfile := saveProfile(&Profile{
		ID:               "winstore-profile",
		Source:           SourceLocal,
		Name:             "Store App",
		PresentationPath: deadBinA,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypeTagID, Key: "winstore-app-name", Operation: FingerprintOperationEqualsID, Value: "Example.StoreApp"},
		},
	})

	specialProfile := saveProfile(&Profile{
		ID:               SystemProfileID,
		Source:           SourceLocal,
		Name:             SystemProfileName,
		PresentationPath: deadBinA,
	})

	// Run real filesystem scan through FindDeadProfiles().
	dead, err := FindDeadProfiles()
	require.NoError(t, err)
	require.Len(t, dead, 4)

	// Sorted alphabetically by Name: Custom Rule App, LogiOptions+ Updater, Merged Dead App, Recently Uninstalled App.
	assert.Equal(t, customDead.ScopedID(), dead[0].ScopedID)
	assert.True(t, dead[0].HasCustomSettings)

	assert.Equal(t, untouchedDead.ScopedID(), dead[1].ScopedID)
	assert.False(t, dead[1].HasCustomSettings)
	require.NotNil(t, dead[1].LastSeen)
	assert.Equal(t, knownLastSeen, *dead[1].LastSeen)
	// Scanning must not overwrite LastSeen.
	assert.Equal(t, knownLastSeen, *meta.GetLastSeen(untouchedDead.ScopedID()))

	assert.Equal(t, mergedDead.ScopedID(), dead[2].ScopedID)
	assert.Equal(t, deadBinA, dead[2].PresentationPath)
	assert.Equal(t, []string{deadBinA, deadBinB}, dead[2].MissingPaths)

	assert.Equal(t, cachedDead.ScopedID(), dead[3].ScopedID)
	assert.False(t, dead[3].HasCustomSettings)

	// Verify API read handler returns the same list.
	rawResp, err := handleGetDeadProfiles(&api.Request{})
	require.NoError(t, err)
	resp, ok := rawResp.(*deadProfilesResponse)
	require.True(t, ok)
	assert.Len(t, resp.Profiles, 4)

	// Cleanup with a mix of valid dead, cached dead, duplicate, alive, tag, special, non-local, and nonexistent IDs.
	cleanupRes := CleanupDeadProfiles([]string{
		untouchedDead.ScopedID(),
		untouchedDead.ScopedID(), // duplicate
		mergedDead.ScopedID(),
		cachedDead.ScopedID(),
		aliveProfile.ScopedID(),
		partiallyAlive.ScopedID(),
		tagProfile.ScopedID(),
		specialProfile.ScopedID(),
		runningProfile.ScopedID(),
		"special/readonly",
		"local/does-not-exist",
		"   ",
	})
	assert.Equal(t, []string{untouchedDead.ScopedID(), mergedDead.ScopedID(), cachedDead.ScopedID()}, cleanupRes.Deleted)
	assert.Empty(t, cleanupRes.Failed)
	assert.ElementsMatch(t, []string{
		aliveProfile.ScopedID(),
		partiallyAlive.ScopedID(),
		tagProfile.ScopedID(),
		specialProfile.ScopedID(),
		runningProfile.ScopedID(),
		"special/readonly",
		"local/does-not-exist",
	}, cleanupRes.Skipped)

	// Deleted profiles should no longer exist in DB; skipped and unselected profiles must remain.
	_, err = profileDB.Get(ProfilesDBPath + untouchedDead.ScopedID())
	assert.ErrorIs(t, err, database.ErrNotFound)
	_, err = profileDB.Get(ProfilesDBPath + mergedDead.ScopedID())
	assert.ErrorIs(t, err, database.ErrNotFound)
	_, err = profileDB.Get(ProfilesDBPath + cachedDead.ScopedID())
	assert.ErrorIs(t, err, database.ErrNotFound)

	for _, kept := range []*Profile{customDead, aliveProfile, partiallyAlive, tagProfile, specialProfile, runningProfile} {
		_, getErr := profileDB.Get(ProfilesDBPath + kept.ScopedID())
		assert.NoError(t, getErr, "expected profile %s to be kept", kept.ScopedID())
	}

	// Verify API cleanup handler validation and execution.
	badReq := &api.Request{
		Request:   &http.Request{Header: http.Header{"Content-Type": []string{"application/json"}}},
		InputData: []byte(`{"ids":[]}`),
	}
	_, err = handleCleanupDeadProfiles(badReq)
	var statusErr api.HTTPStatusProvider
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusBadRequest, statusErr.HTTPStatus())

	validReq := &api.Request{
		Request:   &http.Request{Header: http.Header{"Content-Type": []string{"application/json"}}},
		InputData: []byte(`{"ids":["` + customDead.ScopedID() + `"]}`),
	}
	cleanupAPIRaw, err := handleCleanupDeadProfiles(validReq)
	require.NoError(t, err)
	cleanupAPIRes, ok := cleanupAPIRaw.(*CleanupDeadProfilesResult)
	require.True(t, ok)
	assert.Equal(t, []string{customDead.ScopedID()}, cleanupAPIRes.Deleted)

	// After cleaning up all 3 dead profiles, scan returns an empty non-nil slice.
	remaining, err := FindDeadProfiles()
	require.NoError(t, err)
	assert.NotNil(t, remaining)
	assert.Empty(t, remaining)
}

func TestDeadProfileScanReleasesQueryBeforeCheckingPaths(t *testing.T) { //nolint:paralleltest // Uses the global database.
	ensureTestCoreDB(t)

	// Use more profiles than the query buffers.
	for i := range 30 {
		p := New(&Profile{
			ID:     fmt.Sprintf("slow-disk-%d", i),
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: fmt.Sprintf("/opt/slow/%d", i)},
			},
		})
		require.NoError(t, p.Save())
		t.Cleanup(func() { _ = p.delete() })
	}

	// Queries fail when a record is not consumed within a second.
	var slowOnce sync.Once
	dead, err := findDeadProfiles(func(string) pathStatus {
		slowOnce.Do(func() { time.Sleep(1500 * time.Millisecond) })
		return pathMissing
	})
	require.NoError(t, err)
	assert.Len(t, dead, 30)
}

func TestCleanupSkipsProfilesChangedDuringCheck(t *testing.T) { //nolint:paralleltest // Uses the global database.
	ensureTestCoreDB(t)

	newProfile := func(id string) *Profile {
		return New(&Profile{
			ID:     id,
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/gone/" + id},
			},
		})
	}
	edited, removed := newProfile("edited"), newProfile("removed")
	require.NoError(t, edited.Save())
	require.NoError(t, removed.Save())
	t.Cleanup(func() { _ = edited.delete() })
	// The modified time only has a resolution of one second.
	edited.Meta().Modified -= 10

	result := cleanupDeadProfiles([]string{edited.ScopedID(), removed.ScopedID()}, func(path string) pathStatus {
		if path == "/opt/gone/removed" {
			assert.NoError(t, removed.delete())
			return pathMissing
		}

		// Simulate the user saving the profile in the meantime.
		changed := newProfile("edited")
		changed.Name = "Changed"
		assert.NoError(t, changed.Save())
		return pathMissing
	})

	assert.Empty(t, result.Deleted)
	assert.Empty(t, result.Failed)
	assert.Equal(t, []string{edited.ScopedID(), removed.ScopedID()}, result.Skipped)
	_, err := profileDB.Get(ProfilesDBPath + edited.ScopedID())
	assert.NoError(t, err)
}
