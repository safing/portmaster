package profile

import (
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safing/portmaster/base/database"
	_ "github.com/safing/portmaster/base/database/storage/hashmap"
)

var initTestCoreDBOnce sync.Once

func ensureTestCoreDB(t *testing.T) {
	t.Helper()

	var initErr error
	initTestCoreDBOnce.Do(func() {
		dir, err := os.MkdirTemp("", "portmaster-profile-cleanup-test-")
		if err != nil {
			initErr = err
			return
		}
		if err := database.Initialize(dir); err != nil {
			initErr = err
			return
		}
		if _, err := database.Register(&database.Database{
			Name:        "core",
			Description: "Unit Test Core Database",
			StorageType: "hashmap",
		}); err != nil {
			initErr = err
			return
		}
	})
	require.NoError(t, initErr)
}

type testPathMatchingData string

func (md testPathMatchingData) Tags() []Tag            { return nil }
func (md testPathMatchingData) Env() map[string]string { return nil }
func (md testPathMatchingData) Path() string           { return string(md) }
func (md testPathMatchingData) MatchingPath() string   { return "" }
func (md testPathMatchingData) Cmdline() string        { return "" }

func TestLayeredProfileUpdateAfterDeletion(t *testing.T) { //nolint:paralleltest // Uses the global database.
	ensureTestCoreDB(t)

	md := testPathMatchingData("/opt/uninstalled/app")
	stored := New(&Profile{
		ID:                  "layered-update",
		Source:              SourceLocal,
		Name:                "Uninstalled App",
		PresentationPath:    md.Path(),
		UsePresentationPath: false,
		Fingerprints: []Fingerprint{
			{Type: FingerprintTypePathID, Operation: FingerprintOperationEqualsID, Value: md.Path()},
		},
	})
	require.NoError(t, stored.Save())
	p, err := GetExistingLocalProfile("", md)
	require.NoError(t, err)
	lp := p.LayeredProfile()

	// Delete the profile, as done by the profile update feed.
	require.NoError(t, stored.delete())
	p.outdated.Set()
	require.True(t, lp.NeedsUpdate())

	// The process has exited: Keep the last version and do not create a new one.
	lp.Update(md, nil, false) // Picks up the global config on first use.
	revision := lp.RevisionCnt()
	assert.Equal(t, revision, lp.Update(md, nil, false))
	assert.Same(t, p, lp.LocalProfile())
	_, err = GetExistingLocalProfile("", md)
	require.ErrorIs(t, err, database.ErrNotFound)

	// The process is still running: Create a new profile.
	lp.Update(md, func() *Profile {
		return New(&Profile{ID: "layered-update-new", Source: SourceLocal, Fingerprints: stored.Fingerprints})
	}, true)
	assert.Equal(t, "layered-update-new", lp.LocalProfile().ID)
	require.NoError(t, lp.LocalProfile().delete())
}
