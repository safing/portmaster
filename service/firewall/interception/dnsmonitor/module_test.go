package dnsmonitor

import "testing"

func TestDNSMonitorIsActive(t *testing.T) {
	t.Parallel()

	var nilMonitor *DNSMonitor
	if nilMonitor.IsActive() {
		t.Fatal("nil DNSMonitor must not report active")
	}

	dl := &DNSMonitor{}
	if dl.IsActive() {
		t.Fatal("new DNSMonitor must not report active before listener starts")
	}

	dl.active.Store(true)
	if !dl.IsActive() {
		t.Fatal("expected DNSMonitor to report active when active flag is set")
	}

	if err := dl.Stop(); err != nil {
		t.Fatalf("Stop returned unexpected error: %v", err)
	}
	if dl.IsActive() {
		t.Fatal("expected DNSMonitor to report inactive after Stop")
	}
}
