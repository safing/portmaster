package process

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	processInfo "github.com/shirou/gopsutil/process"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfileInUse(t *testing.T) { //nolint:paralleltest // Uses the global process storage.
	info, err := processInfo.NewProcess(int32(os.Getpid()))
	require.NoError(t, err)
	createdAt, err := info.CreateTime()
	require.NoError(t, err)

	exited := exec.Command(os.Args[0], "-test.run=^$")
	require.NoError(t, exited.Run())

	for name, tc := range map[string]struct {
		process *Process
		running bool
	}{
		"running":    {&Process{Pid: os.Getpid(), CreatedAt: createdAt}, true},
		"PID reused": {&Process{Pid: os.Getpid(), CreatedAt: createdAt - 1000}, onLinux},
		"exited":     {&Process{Pid: exited.Process.Pid, CreatedAt: createdAt}, false},
		"virtual":    {&Process{Pid: UnidentifiedProcessID}, true},
		"system":     {&Process{Pid: SystemProcessID}, true},
	} {
		tc.process.PrimaryProfileID = "local/" + name
		tc.process.processKey = name
		processesLock.Lock()
		processes[name] = tc.process
		processesLock.Unlock()
		t.Cleanup(func() {
			processesLock.Lock()
			defer processesLock.Unlock()
			delete(processes, name)
		})

		assert.Equal(t, tc.running, isProfileInUse("local/"+name), name)
	}
	assert.False(t, isProfileInUse("local/other"))
}

// TestUnknownRunningProcessUsesProfile checks that running apps are recognized
// even if they have not used the network yet.
func TestUnknownRunningProcessUsesProfile(t *testing.T) {
	t.Parallel()

	if os.Getenv("PORTMASTER_TEST_WAIT") != "" {
		_, _ = os.Stdout.WriteString("running\n")
		_, _ = io.Copy(io.Discard, os.Stdin) // Wait until the parent test is done.
		return
	}

	self, err := os.Executable()
	require.NoError(t, err)
	data, err := os.ReadFile(self)
	require.NoError(t, err)
	appPath := filepath.Join(t.TempDir(), "app.exe")
	require.NoError(t, os.WriteFile(appPath, data, 0o700)) //nolint:gosec // Must be executable.

	app := exec.Command(appPath, "-test.run=^TestUnknownRunningProcessUsesProfile$")
	app.Env = append(os.Environ(), "PORTMASTER_TEST_WAIT=1")
	stdin, err := app.StdinPipe()
	require.NoError(t, err)
	stdout, err := app.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, app.Start())
	stop := func() {
		_ = stdin.Close()
		_ = app.Wait()
	}
	t.Cleanup(stop)
	// The path of the process may not be up to date right after starting it.
	_, err = stdout.Read(make([]byte, 1))
	require.NoError(t, err)

	// Running executables can only be deleted on Linux.
	path := appPath
	if onLinux {
		require.NoError(t, os.Remove(appPath))
	} else {
		path = strings.ToUpper(appPath)
	}

	inUse, err := newProfileInUseCheck()
	require.NoError(t, err)
	assert.True(t, inUse("local/unknown", []string{"/other", path}))
	assert.False(t, inUse("local/unknown", []string{"/other", path + " (deleted)"}))

	stop()
	inUse, err = newProfileInUseCheck()
	require.NoError(t, err)
	assert.False(t, inUse("local/unknown", []string{path}))
}
