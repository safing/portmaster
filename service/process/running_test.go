package process

import (
	"os"
	"os/exec"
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
