package network

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/safing/portmaster/service/network/packet"
	"github.com/safing/portmaster/service/process"
)

func resetDNSRequestConnections() {
	dnsRequestConnectionsLock.Lock()
	defer dnsRequestConnectionsLock.Unlock()

	dnsRequestConnections = make(map[string]*Connection)
}

func dnsTestPacketInfo(srcPort uint16, pid int) packet.Info {
	return packet.Info{
		Inbound:  false,
		Version:  packet.IPv4,
		Protocol: packet.UDP,
		Src:      net.IPv4(127, 0, 0, 1),
		SrcPort:  srcPort,
		Dst:      net.IPv4(127, 0, 0, 53),
		DstPort:  53,
		PID:      pid,
		SeenAt:   time.Now(),
	}
}

func TestDNSRequestConnectionSaveGetAndClean(t *testing.T) { //nolint:paralleltest // Mutates package state.
	resetDNSRequestConnections()
	t.Cleanup(resetDNSRequestConnections)

	now := time.Now().Unix()

	// Ignored PIDs and port 0 must not be stored.
	SaveDNSRequestConnection(&Connection{ID: "undef", PID: process.UndefinedProcessID}, packet.NewInfoPacket(dnsTestPacketInfo(53001, process.UndefinedProcessID)))
	SaveDNSRequestConnection(&Connection{ID: "sys", PID: process.SystemProcessID}, packet.NewInfoPacket(dnsTestPacketInfo(53002, process.SystemProcessID)))
	SaveDNSRequestConnection(&Connection{ID: "noport", PID: 1234}, packet.NewInfoPacket(dnsTestPacketInfo(0, 1234)))

	if _, ok := GetDNSRequestConnection(&packet.Info{Protocol: packet.UDP, Src: net.IPv4(127, 0, 0, 1), SrcPort: 53001}); ok {
		t.Fatal("expected undefined PID connection not to be saved")
	}
	if _, ok := GetDNSRequestConnection(&packet.Info{Protocol: packet.UDP, Src: net.IPv4(127, 0, 0, 1), SrcPort: 53002}); ok {
		t.Fatal("expected system PID connection not to be saved")
	}

	activeConn := &Connection{ID: "active", PID: 2001, Ended: 0}
	recentEndedConn := &Connection{ID: "recent", PID: 2002, Ended: now}
	expiredConn := &Connection{ID: "expired", PID: 2003, Ended: now - 10}

	activeInfo := dnsTestPacketInfo(53010, 2001)
	recentInfo := dnsTestPacketInfo(53011, 2002)
	expiredInfo := dnsTestPacketInfo(53012, 2003)

	SaveDNSRequestConnection(activeConn, packet.NewInfoPacket(activeInfo))
	SaveDNSRequestConnection(recentEndedConn, packet.NewInfoPacket(recentInfo))
	SaveDNSRequestConnection(expiredConn, packet.NewInfoPacket(expiredInfo))

	cleanDNSRequestConnections()

	if got, ok := GetDNSRequestConnection(&activeInfo); !ok || got != activeConn {
		t.Fatalf("expected active connection to remain, got (%v, %v)", got, ok)
	}
	if got, ok := GetDNSRequestConnection(&recentInfo); !ok || got != recentEndedConn {
		t.Fatalf("expected recently ended connection to remain, got (%v, %v)", got, ok)
	}
	if _, ok := GetDNSRequestConnection(&expiredInfo); ok {
		t.Fatal("expected expired connection to be deleted")
	}
}

func TestCleanDNSRequestConnectionsDoesNotBlockSaveOrGet(t *testing.T) { //nolint:paralleltest // Mutates package state.
	resetDNSRequestConnections()
	t.Cleanup(resetDNSRequestConnections)

	conn1 := &Connection{ID: "locked-conn", PID: 3001, Ended: time.Now().Unix() - 10}
	info1 := dnsTestPacketInfo(53100, 3001)
	SaveDNSRequestConnection(conn1, packet.NewInfoPacket(info1))

	// Hold conn1's lock to simulate a slow /proc attribution scan holding conn1.
	conn1.Lock()
	cleanStarted := make(chan struct{})
	cleanDone := make(chan struct{})
	afterDNSRequestSnapshotHook = func() {
		close(cleanStarted)
	}
	t.Cleanup(func() { afterDNSRequestSnapshotHook = nil })
	go func() {
		cleanDNSRequestConnections()
		close(cleanDone)
	}()
	select {
	case <-cleanStarted:
	case <-time.After(1 * time.Second):
		conn1.Unlock()
		t.Fatal("cleanDNSRequestConnections did not reach post-snapshot synchronization point")
	}

	// Neither GetDNSRequestConnection nor SaveDNSRequestConnection (even while
	// holding another connection's lock, matching packetHandlerHandleConn) may block.
	var gotConn *Connection
	var gotOK bool
	opDone := make(chan struct{})
	go func() {
		defer close(opDone)
		gotConn, gotOK = GetDNSRequestConnection(&info1)
		conn2 := &Connection{ID: "concurrent-save", PID: 3002}
		info2 := dnsTestPacketInfo(53101, 3002)
		conn2.Lock()
		SaveDNSRequestConnection(conn2, packet.NewInfoPacket(info2))
		conn2.Unlock()
	}()

	select {
	case <-opDone:
	case <-time.After(1 * time.Second):
		conn1.Unlock()
		t.Fatal("SaveDNSRequestConnection or GetDNSRequestConnection blocked while cleanDNSRequestConnections ran")
	}
	if !gotOK || gotConn != conn1 {
		conn1.Unlock()
		t.Fatalf("expected conn1 from GetDNSRequestConnection, got (%v, %v)", gotConn, gotOK)
	}

	// Cleanup must finish immediately even while conn1 is still locked,
	// skipping the busy entry instead of blocking on it.
	select {
	case <-cleanDone:
	case <-time.After(1 * time.Second):
		conn1.Unlock()
		t.Fatal("cleanDNSRequestConnections blocked on locked conn1")
	}

	if got, ok := GetDNSRequestConnection(&info1); !ok || got != conn1 {
		conn1.Unlock()
		t.Fatalf("expected busy locked conn1 to be skipped by cleanup, got (%v, %v)", got, ok)
	}

	conn1.Unlock()

	// Once conn1 is unlocked and expired, a subsequent cleanup pass removes it.
	afterDNSRequestSnapshotHook = nil
	cleanDNSRequestConnections()

	if _, ok := GetDNSRequestConnection(&info1); ok {
		t.Fatal("expected expired conn1 to be removed after unlock and subsequent cleanup")
	}
}

func TestCleanDNSRequestConnectionsPreservesReplacedKey(t *testing.T) { //nolint:paralleltest // Mutates package state.
	resetDNSRequestConnections()
	t.Cleanup(resetDNSRequestConnections)

	info := dnsTestPacketInfo(53200, 4001)
	oldConn := &Connection{ID: "old", PID: 4001, Ended: time.Now().Unix() - 10}
	SaveDNSRequestConnection(oldConn, packet.NewInfoPacket(info))

	newConn := &Connection{ID: "new", PID: 4002, Ended: 0}
	hookCalled := false
	afterDNSRequestSnapshotHook = func() {
		hookCalled = true
		// Replace the same key after snapshot is taken, before cleanup checks
		// expiration and removes expired entries.
		SaveDNSRequestConnection(newConn, packet.NewInfoPacket(info))
	}
	t.Cleanup(func() { afterDNSRequestSnapshotHook = nil })
	cleanDNSRequestConnections()
	afterDNSRequestSnapshotHook = nil
	if !hookCalled {
		t.Fatal("expected post-snapshot hook to run")
	}

	if got, ok := GetDNSRequestConnection(&info); !ok || got != newConn {
		t.Fatalf("expected replaced connection %v to be preserved, got (%v, %v)", newConn, got, ok)
	}
}

func TestLookupDNSRequestAttribution(t *testing.T) { //nolint:paralleltest // Mutates package state.
	resetDNSRequestConnections()
	t.Cleanup(resetDNSRequestConnections)

	ctx := context.Background()
	info := dnsTestPacketInfo(53300, 5001)

	if pid, proc, ok := lookupDNSRequestAttribution(ctx, &info, "example.com."); ok || pid != process.UndefinedProcessID || proc != nil {
		t.Fatalf("expected miss for empty map, got (%d, %v, %v)", pid, proc, ok)
	}

	expectedProc := &process.Process{Pid: 5001, Name: "test-proc"}
	conn := &Connection{ID: "dns-attr", PID: 5001, process: expectedProc}
	SaveDNSRequestConnection(conn, packet.NewInfoPacket(info))

	pid, proc, ok := lookupDNSRequestAttribution(ctx, &info, "example.com.")
	if !ok || pid != 5001 || proc != expectedProc {
		t.Fatalf("expected (5001, %v, true), got (%d, %v, %v)", expectedProc, pid, proc, ok)
	}

	conn.Lock()
	conn.Ended = time.Now().Unix() - 10
	conn.Unlock()
	if pid, proc, ok := lookupDNSRequestAttribution(ctx, &info, "example.com."); ok || pid != process.UndefinedProcessID || proc != nil {
		t.Fatalf("expected expired connection to be ignored, got (%d, %v, %v)", pid, proc, ok)
	}

	conn.Lock()
	conn.Ended = 0
	conn.PID = process.UnidentifiedProcessID
	conn.Unlock()
	if pid, proc, ok := lookupDNSRequestAttribution(ctx, &info, "example.com."); ok || pid != process.UndefinedProcessID || proc != nil {
		t.Fatalf("expected negative PID connection to be ignored, got (%d, %v, %v)", pid, proc, ok)
	}

	// Busy connections must not stall the nameserver worker.
	conn.Lock()
	conn.PID = 5001
	if pid, proc, ok := lookupDNSRequestAttribution(ctx, &info, "example.com."); ok || pid != process.UndefinedProcessID || proc != nil {
		conn.Unlock()
		t.Fatalf("expected busy locked connection to be skipped, got (%d, %v, %v)", pid, proc, ok)
	}
	conn.Unlock()
}

func TestDNSRequestConnectionsConcurrency(t *testing.T) { //nolint:paralleltest // Mutates package state.
	resetDNSRequestConnections()
	t.Cleanup(resetDNSRequestConnections)

	const numConns = 64
	conns := make([]*Connection, numConns)
	infos := make([]packet.Info, numConns)
	for i := range numConns {
		pid := 6000 + i
		conns[i] = &Connection{
			ID:      "conc",
			PID:     pid,
			process: &process.Process{Pid: pid, Name: "worker"},
		}
		infos[i] = dnsTestPacketInfo(uint16(54000+i), pid) //nolint:gosec // Test data.
	}

	var wg sync.WaitGroup
	// Writers holding conn.Lock() like packetHandlerHandleConn -> filterHandler -> SaveDNSRequestConnection.
	for worker := range 4 {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			for round := range 200 {
				idx := (round + offset) % numConns
				c := conns[idx]
				info := infos[idx]
				c.Lock()
				if round%5 == 0 {
					c.Ended = time.Now().Unix() - 10
				} else {
					c.Ended = 0
				}
				SaveDNSRequestConnection(c, packet.NewInfoPacket(info))
				c.Unlock()
			}
		}(worker * 7)
	}

	// Readers simulating nameserver -> NewConnectionFromDNSRequest.
	ctx := context.Background()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := range 200 {
				info := infos[round%numConns]
				_, _, _ = lookupDNSRequestAttribution(ctx, &info, "example.com.")
			}
		}()
	}

	// Periodic cleaner.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 50 {
			cleanDNSRequestConnections()
		}
	}()

	wg.Wait()
}
