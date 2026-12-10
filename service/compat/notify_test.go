package compat

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/safing/portmaster/base/config"
	"github.com/safing/portmaster/base/database/dbmodule"
	"github.com/safing/portmaster/base/notifications"
	"github.com/safing/portmaster/service/mgr"
)

var errTestDNSCheckFailed = errors.New("self-check #2: dns integration check failed: did not receive test query after 45s")

type compatNotifyTestInstance struct {
	dataDir string
	cfg     *config.Config
}

func (i *compatNotifyTestInstance) DataDir() string                    { return i.dataDir }
func (i *compatNotifyTestInstance) Config() *config.Config             { return i.cfg }
func (i *compatNotifyTestInstance) SetCmdLineOperation(_ func() error) {}

func runCompatTests(m *testing.M) int {
	dataDir, err := os.MkdirTemp("", "pm-compat-notify-test-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dataDir) }()

	inst := &compatNotifyTestInstance{dataDir: dataDir}
	must := func(err error, name string) {
		if err != nil {
			panic(name + ": " + err.Error())
		}
	}

	db, err := dbmodule.New(inst)
	must(err, "dbmodule.New")
	inst.cfg, err = config.New(inst)
	must(err, "config.New")
	notifs, err := notifications.New(inst)
	must(err, "notifications.New")

	must(db.Start(), "db.Start")
	must(inst.cfg.Start(), "cfg.Start")
	must(notifs.Start(), "notifications.Start")

	return m.Run()
}

func TestMain(m *testing.M) {
	os.Exit(runCompatTests(m))
}

func TestSystemIssueNotifyIncludesErrorDetails(t *testing.T) { //nolint:paralleltest // Mutates package-level notification state.
	origModule := module
	origNotif := systemIssueNotification
	t.Cleanup(func() {
		resetSystemIssue()
		module = origModule
		systemIssueNotification = origNotif
	})

	m := mgr.New("CompatTest")
	module = &Compat{
		mgr:    m,
		states: mgr.NewStateMgr(m),
	}
	systemIssueNotification = nil

	systemCompatibilityIssue.notify(errTestDNSCheckFailed)

	if systemIssueNotification == nil {
		t.Fatal("expected compatibility notification to be created")
	}
	if !strings.Contains(systemIssueNotification.Message, errTestDNSCheckFailed.Error()) {
		t.Fatalf("expected notification message to include failure details %q, got:\n%s",
			errTestDNSCheckFailed.Error(), systemIssueNotification.Message)
	}
}
