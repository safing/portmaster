package network

import (
	"context"
	"math"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tevino/abool"

	"github.com/safing/portmaster/base/database"
	"github.com/safing/portmaster/base/database/query"
	_ "github.com/safing/portmaster/base/database/storage/hashmap"
	"github.com/safing/portmaster/service/mgr"
	"github.com/safing/portmaster/service/process"
	"github.com/safing/portmaster/service/profile"
	"github.com/safing/portmaster/service/updates"
)

type testProcessInstance struct{}

func (testProcessInstance) BinaryUpdates() *updates.Updater { return nil }

var setupReattributionTestOnce sync.Once

// setupReattributionTest sets up the global state that can only be set up once.
func setupReattributionTest(t *testing.T) {
	t.Helper()

	setupReattributionTestOnce.Do(func() {
		dir, err := os.MkdirTemp("", "portmaster-reattribution-test-")
		require.NoError(t, err)
		require.NoError(t, database.Initialize(dir))
		_, err = database.Register(&database.Database{
			Name:        "core",
			Description: "Unit Test Core Database",
			StorageType: "hashmap",
		})
		require.NoError(t, err)
		_, err = process.New(testProcessInstance{})
		require.NoError(t, err)
	})
}

func newEndedTestConnection(path string) *Connection {
	return &Connection{
		ID:      "ended",
		process: &process.Process{Pid: 4242, Path: path},
		Ended:   time.Now().Unix(),
		ProcessContext: ProcessContext{
			Profile: "deleted-profile",
			Source:  string(profile.SourceLocal),
		},
		dataComplete: abool.NewBool(true),
	}
}

// TestEndedConnectionDoesNotRecreateDeletedProfile checks that connections that
// have already ended, or whose process has exited, do not bring back a profile
// that was just deleted.
func TestEndedConnectionDoesNotRecreateDeletedProfile(t *testing.T) { //nolint:paralleltest // Uses the global database.
	setupReattributionTest(t)

	ended := newEndedTestConnection("/opt/uninstalled/app")
	// Closed connections may linger after the process has exited.
	lingering := newEndedTestConnection("/opt/uninstalled/app")
	lingering.Ended = 0
	lingering.process.Pid = math.MaxInt32 // Above the maximum PID.

	for _, conn := range []*Connection{ended, lingering} {
		assert.False(t, reAttributeConnection(context.Background(), conn, "deleted-profile", string(profile.SourceLocal)))
		assert.Equal(t, "deleted-profile", conn.ProcessContext.Profile)
	}

	// No profile may have been created.
	db := database.NewInterface(&database.Options{Local: true, Internal: true})
	it, err := db.Query(query.New(profile.ProfilesDBPath))
	require.NoError(t, err)
	for r := range it.Next {
		t.Errorf("unexpected profile: %s", r.Key())
	}
	require.NoError(t, it.Err())
}

// TestEndedConnectionMovesToExistingProfile checks that connections that have
// already ended are still moved to another matching profile, eg. after a merge.
func TestEndedConnectionMovesToExistingProfile(t *testing.T) { //nolint:paralleltest // Uses the global database.
	setupReattributionTest(t)
	prevModule := module
	module = &Network{EventConnectionReattributed: mgr.NewEventMgr[string](ConnectionReattributedEvent, mgr.New("test"))}
	t.Cleanup(func() { module = prevModule })

	merged := profile.New(&profile.Profile{
		ID:               "merged-profile",
		Source:           profile.SourceLocal,
		Name:             "Merged",
		PresentationPath: "/opt/merged/app",
		Fingerprints: []profile.Fingerprint{{
			Type:      profile.FingerprintTypePathID,
			Operation: profile.FingerprintOperationEqualsID,
			Value:     "/opt/merged/app",
		}},
	})
	require.NoError(t, merged.Save())
	t.Cleanup(func() {
		db := database.NewInterface(&database.Options{Local: true, Internal: true})
		assert.NoError(t, db.Delete(merged.Key()))
	})

	conn := newEndedTestConnection("/opt/merged/app")
	t.Cleanup(conn.delete)
	assert.True(t, reAttributeConnection(context.Background(), conn, "deleted-profile", string(profile.SourceLocal)))
	assert.Equal(t, "merged-profile", conn.ProcessContext.Profile)
}
