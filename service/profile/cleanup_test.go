package profile

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

	hasFiles := func(string) bool { return true }
	noLinks := statMap(nil)

	assert.Equal(t, pathExists, checkPathForOS("/usr/bin/alive", "linux", statMap(map[string]error{
		"/usr/bin/alive": nil,
	}), noLinks, hasFiles))

	assert.Equal(t, pathMissing, checkPathForOS("/usr/bin/gone", "linux", statMap(map[string]error{"/": nil}), noLinks, hasFiles))

	assert.Equal(t, pathUnknown, checkPathForOS("relative/gone", "linux", statMap(map[string]error{}), noLinks, hasFiles))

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
		assert.Equal(t, pathUnknown, checkPathForOS(p, "linux", noStat, noStat, hasFiles), p)
	}
	for _, p := range []string{`\\nas\share\tool.exe`, `//nas/share/tool.exe`, `\\?\UNC\nas\share\tool.exe`} {
		assert.Equal(t, pathUnknown, checkPathForOS(p, "windows", noStat, noStat, hasFiles), p)
	}
	assert.Equal(t, pathMissing, checkPathForOS("/mntfoo/app", "linux", statMap(map[string]error{"/": nil}), noLinks, hasFiles))

	assert.Equal(t, pathUnknown, checkPathForOS("/root/secret", "linux", statMap(map[string]error{
		"/root/secret": fs.ErrPermission,
	}), noLinks, hasFiles))

	assert.Equal(t, pathUnknown, checkPathForOS("/io/fail", "linux", statMap(map[string]error{
		"/io/fail": errors.New("input/output error"),
	}), noLinks, hasFiles))

	assert.Equal(t, pathMissing, checkPathForOS(`C:\Program Files\Old\app.exe`, "windows", statMap(map[string]error{
		`C:\`: nil,
	}), noLinks, hasFiles))

	// A drive or folder that is linked or mounted into another folder is not available.
	assert.Equal(t, pathUnknown, checkPathForOS(`C:\Games\Old/app.exe`, "windows", statMap(map[string]error{
		`C:\`: nil,
	}), statMap(map[string]error{
		`C:\`: nil, `C:\Games`: nil,
	}), hasFiles))

	assert.Equal(t, pathUnknown, checkPathForOS(`E:\Games\app.exe`, "windows", statMap(map[string]error{
		`C:\`: nil,
	}), noLinks, hasFiles))

	assert.Equal(t, pathUnknown, checkPathForOS("", "windows", statMap(map[string]error{}), noLinks, hasFiles))
}

func TestCheckPathBelowUnavailableJunction(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("junctions only exist on Windows")
	}

	dir := t.TempDir()
	target, junction := filepath.Join(dir, "target"), filepath.Join(dir, "junction")
	require.NoError(t, os.Mkdir(target, 0o700))
	require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", junction, target).Run())
	app := filepath.Join(junction, "App", "app.exe")
	assert.Equal(t, pathMissing, defaultCheckPath(app))

	require.NoError(t, os.Remove(target))
	assert.Equal(t, pathUnknown, defaultCheckPath(app))
}

func TestCheckPathOnUnmountedStorage(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("directories of uninstalled apps may be left empty on Windows")
	}

	// The directory that storage is mounted on is empty while it is not mounted.
	mountPoint := t.TempDir()
	app := filepath.Join(mountPoint, "apps", "tool", "tool")
	assert.Equal(t, pathUnknown, defaultCheckPath(app))

	// The storage is mounted, but the app is gone.
	require.NoError(t, os.WriteFile(filepath.Join(mountPoint, "other"), nil, 0o600))
	assert.Equal(t, pathMissing, defaultCheckPath(app))

	// The app or its directory is a symlink to storage that is not mounted.
	links := t.TempDir()
	for _, name := range []string{"dir", "tool"} {
		require.NoError(t, os.Symlink(filepath.Join(links, "unmounted", name), filepath.Join(links, name)))
	}
	assert.Equal(t, pathUnknown, defaultCheckPath(filepath.Join(links, "dir", "sub", "tool")))
	assert.Equal(t, pathUnknown, defaultCheckPath(filepath.Join(links, "tool")))
	assert.Equal(t, pathMissing, defaultCheckPath(filepath.Join(links, "other")))

	// The symlink works, but the storage below its target may be unavailable.
	require.NoError(t, os.Symlink(mountPoint, filepath.Join(links, "mounts")))
	assert.Equal(t, pathUnknown, defaultCheckPath(filepath.Join(links, "mounts", "share", "tool")))

	// The state of the storage cannot be checked.
	stat := func(path string) (fs.FileInfo, error) {
		if path == "/srv" {
			return nil, errors.New("input/output error")
		}
		return nil, fs.ErrNotExist
	}
	assert.Equal(t, pathUnknown, checkPathForOS("/srv/apps/tool", "linux", stat, stat, isAvailableDir))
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

// currentRefs returns references to the current revisions of the given profiles.
func currentRefs(t *testing.T, scopedIDs ...string) []DeadProfileRef {
	t.Helper()

	refs := make([]DeadProfileRef, 0, len(scopedIDs))
	for _, scopedID := range scopedIDs {
		ref := DeadProfileRef{ScopedID: scopedID}
		if r, err := profileDB.Get(ProfilesDBPath + scopedID); err == nil {
			p, err := EnsureProfile(r)
			require.NoError(t, err)
			ref.Revision = profileRevision(p)
		}
		refs = append(refs, ref)
	}
	return refs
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
	setTestInUseCheck(t, func() (InUseCheck, error) {
		return func(scopedID string, _ []string) bool { return scopedID == runningProfile.ScopedID() }, nil
	})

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
	cleanupRes := CleanupDeadProfiles(currentRefs(t,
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
	))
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
		InputData: []byte(`{"profiles":[]}`),
	}
	_, err = handleCleanupDeadProfiles(badReq)
	var statusErr api.HTTPStatusProvider
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusBadRequest, statusErr.HTTPStatus())

	validReq := &api.Request{
		Request:   &http.Request{Header: http.Header{"Content-Type": []string{"application/json"}}},
		InputData: []byte(`{"profiles":[{"scopedID":"` + customDead.ScopedID() + `","revision":"` + dead[0].Revision + `"}]}`),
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

	// All changes happen within the same second as saving the profiles.
	result := cleanupDeadProfiles(currentRefs(t, edited.ScopedID(), removed.ScopedID()), func(path string) pathStatus {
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

func TestCleanupSkipsProfilesChangedSinceListed(t *testing.T) { //nolint:paralleltest // Uses the global database.
	ensureTestCoreDB(t)
	allMissing := func(string) pathStatus { return pathMissing }

	newProfile := func() *Profile {
		return New(&Profile{
			ID:     "customized",
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/gone/customized"},
			},
		})
	}
	require.NoError(t, newProfile().Save())
	listed, err := findDeadProfiles(allMissing)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.False(t, listed[0].HasCustomSettings)

	// The user adds settings while the profile is listed as not having any.
	customized := newProfile()
	customized.Config = map[string]any{CfgOptionEndpointsKey: []string{"- tracker.example"}}
	require.NoError(t, customized.Save())
	t.Cleanup(func() { _ = customized.delete() })

	for _, revision := range []string{listed[0].Revision, ""} {
		result := cleanupDeadProfiles([]DeadProfileRef{{ScopedID: listed[0].ScopedID, Revision: revision}}, allMissing)
		assert.Equal(t, []string{listed[0].ScopedID}, result.Skipped)
	}

	// It can be deleted after listing it again.
	listed, err = findDeadProfiles(allMissing)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.True(t, listed[0].HasCustomSettings)
	result := cleanupDeadProfiles([]DeadProfileRef{{ScopedID: listed[0].ScopedID, Revision: listed[0].Revision}}, allMissing)
	assert.Equal(t, []string{listed[0].ScopedID}, result.Deleted)
}

func TestDeadProfilesFailWithoutProcessList(t *testing.T) { //nolint:paralleltest // Uses global state.
	refs := saveDeadTestProfiles(t, "no-processes")
	setTestInUseCheck(t, func() (InUseCheck, error) { return nil, errors.New("no process list") })
	allMissing := func(string) pathStatus { return pathMissing }

	_, err := findDeadProfiles(allMissing)
	require.Error(t, err)
	result := cleanupDeadProfiles(refs, allMissing)
	assert.Equal(t, []string{"local/no-processes"}, result.Failed)
	assert.Empty(t, result.Deleted)
}

// TestCleanupChecksEachProfileBeforeDeletion checks that apps are not regarded as
// dead if they are started or installed again during the cleanup.
func TestCleanupChecksEachProfileBeforeDeletion(t *testing.T) { //nolint:paralleltest // Uses global state.
	refs := saveDeadTestProfiles(t, "first", "started", "installed")
	exists := func(id string) bool {
		_, err := profileDB.Get(ProfilesDBPath + "local/" + id)
		return err == nil
	}

	// The first app is started while its own path is checked, the others are
	// started or installed after the first profile was processed.
	for _, startFirst := range []bool{true, false} {
		firstChecked := false
		setTestInUseCheck(t, func() (InUseCheck, error) {
			running := map[string]bool{
				"/opt/gone/first":   startFirst && firstChecked,
				"/opt/gone/started": startFirst || !exists("first"),
			}
			return func(_ string, paths []string) bool { return running[paths[0]] }, nil
		})
		result := cleanupDeadProfiles(refs, func(path string) pathStatus {
			firstChecked = true
			if path == "/opt/gone/installed" && (startFirst || !exists("first")) {
				return pathExists
			}
			return pathMissing
		})
		if startFirst {
			assert.Empty(t, result.Deleted)
		} else {
			assert.Equal(t, []string{"local/first"}, result.Deleted)
			assert.Equal(t, []string{"local/started", "local/installed"}, result.Skipped)
		}
	}
}

func setTestInUseCheck(t *testing.T, newCheck func() (InUseCheck, error)) {
	t.Helper()

	prevInUseCheck := newInUseCheck
	t.Cleanup(func() { newInUseCheck = prevInUseCheck })
	SetInUseCheck(newCheck)
}

// saveDeadTestProfiles saves profiles for /opt/gone/<id> and returns references to them.
func saveDeadTestProfiles(t *testing.T, ids ...string) []DeadProfileRef {
	t.Helper()
	ensureTestCoreDB(t)

	scopedIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		p := New(&Profile{
			ID:     id,
			Source: SourceLocal,
			Fingerprints: []Fingerprint{
				{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: "/opt/gone/" + id},
			},
		})
		require.NoError(t, p.Save())
		t.Cleanup(func() { _ = p.delete() })
		scopedIDs = append(scopedIDs, p.ScopedID())
	}
	return currentRefs(t, scopedIDs...)
}
