//go:build linux

package firewall

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/safing/portmaster/base/api"
	"github.com/safing/portmaster/base/config"
	"github.com/safing/portmaster/base/database/dbmodule"
	"github.com/safing/portmaster/base/metrics"
	"github.com/safing/portmaster/base/notifications"
	"github.com/safing/portmaster/service/compat"
	"github.com/safing/portmaster/service/core/base"
	"github.com/safing/portmaster/service/firewall/interception/dnsmonitor"
	"github.com/safing/portmaster/service/intel/filterlists"
	"github.com/safing/portmaster/service/mgr"
	"github.com/safing/portmaster/service/netenv"
	"github.com/safing/portmaster/service/netquery"
	"github.com/safing/portmaster/service/network"
	"github.com/safing/portmaster/service/network/packet"
	"github.com/safing/portmaster/service/process"
	"github.com/safing/portmaster/service/profile"
	"github.com/safing/portmaster/service/resolver"
	"github.com/safing/portmaster/service/ui"
	"github.com/safing/portmaster/service/updates"
	"github.com/safing/portmaster/spn/access"
	"github.com/safing/portmaster/spn/captain"
)

type firewallTestInstance struct {
	dataDir      string
	db           *dbmodule.DBModule
	cfg          *config.Config
	apiMod       *api.API
	metricsMod   *metrics.Metrics
	baseMod      *base.Base
	intelUpdates *updates.Updater
	filterLists  *filterlists.FilterLists
	netenvMod    *netenv.NetEnv
	profileMod   *profile.ProfileModule
	processMod   *process.ProcessModule
	networkMod   *network.Network
	resolverM    *resolver.ResolverModule
	dnsMon       *dnsmonitor.DNSMonitor
	fw           *Firewall
}

func (i *firewallTestInstance) DataDir() string                             { return i.dataDir }
func (i *firewallTestInstance) BinDir() string                              { return i.dataDir }
func (i *firewallTestInstance) Config() *config.Config                      { return i.cfg }
func (i *firewallTestInstance) NetEnv() *netenv.NetEnv                      { return i.netenvMod }
func (i *firewallTestInstance) Profile() *profile.ProfileModule             { return i.profileMod }
func (i *firewallTestInstance) Network() *network.Network                   { return i.networkMod }
func (i *firewallTestInstance) Resolver() *resolver.ResolverModule          { return i.resolverM }
func (i *firewallTestInstance) DNSMonitor() *dnsmonitor.DNSMonitor          { return i.dnsMon }
func (i *firewallTestInstance) BinaryUpdates() *updates.Updater             { return nil }
func (i *firewallTestInstance) IntelUpdates() *updates.Updater              { return i.intelUpdates }
func (i *firewallTestInstance) Captain() *captain.Captain                   { return nil }
func (i *firewallTestInstance) Access() *access.Access                      { return nil }
func (i *firewallTestInstance) NetQuery() *netquery.NetQuery                { return nil }
func (i *firewallTestInstance) Notifications() *notifications.Notifications { return nil }
func (i *firewallTestInstance) Restart()                                    {}
func (i *firewallTestInstance) Shutdown()                                   {}
func (i *firewallTestInstance) UI() *ui.UI                                  { return nil }
func (i *firewallTestInstance) Ready() bool                                 { return true }
func (i *firewallTestInstance) SetCmdLineOperation(_ func() error)          {}
func (i *firewallTestInstance) ShuttingDown() <-chan struct{}               { return nil }
func (i *firewallTestInstance) GetEventSPNConnected() *mgr.EventMgr[struct{}] {
	return mgr.NewEventMgr[struct{}]("spn connect", nil)
}

var testInst *firewallTestInstance

func runFirewallTests(m *testing.M) int {
	dataDir, err := os.MkdirTemp("", "pm-firewall-test-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dataDir) }()

	api.SetDefaultAPIListenAddress("127.0.0.1:0")

	inst := &firewallTestInstance{dataDir: dataDir}
	must := func(err error, name string) {
		if err != nil {
			panic(name + ": " + err.Error())
		}
	}

	inst.db, err = dbmodule.New(inst)
	must(err, "db.New")
	inst.cfg, err = config.New(inst)
	must(err, "cfg.New")
	inst.apiMod, err = api.New(inst)
	must(err, "api.New")
	inst.metricsMod, err = metrics.New(inst)
	must(err, "metrics.New")
	inst.baseMod, err = base.New(inst)
	must(err, "base.New")
	inst.intelUpdates, err = updates.New(inst, "IntelTest", updates.Config{
		Name:              "IntelTest",
		Directory:         dataDir,
		DownloadDirectory: dataDir,
		PurgeDirectory:    dataDir,
		IndexFile:         "index.json",
	})
	must(err, "intelUpdates.New")
	inst.filterLists, err = filterlists.New(inst)
	must(err, "filterLists.New")
	inst.netenvMod, err = netenv.New(inst)
	must(err, "netenv.New")
	inst.profileMod, err = profile.NewModule(inst)
	must(err, "profile.New")
	inst.processMod, err = process.New(inst)
	must(err, "process.New")
	inst.resolverM, err = resolver.New(inst)
	must(err, "resolver.New")
	inst.networkMod, err = network.New(inst)
	must(err, "network.New")
	inst.fw, err = New(inst)
	must(err, "firewall.New")

	must(inst.db.Start(), "db.Start")
	must(inst.cfg.Start(), "cfg.Start")
	must(inst.metricsMod.Start(), "metrics.Start")
	must(config.SetConfigOption(profile.CfgOptionFilterListsKey, []string{}), "disable filter lists in test")
	must(inst.baseMod.Start(), "base.Start")
	must(inst.netenvMod.Start(), "netenv.Start")
	must(inst.profileMod.Start(), "profile.Start")
	must(inst.resolverM.Start(), "resolver.Start")
	must(inst.networkMod.Start(), "network.Start")
	getConfig()

	_ = SetNameserverIPMatcher(func(ip net.IP) bool {
		return ip.Equal(net.IPv4(127, 0, 0, 17)) || ip.Equal(net.IPv6loopback)
	})

	testInst = inst
	return m.Run()
}

func TestMain(m *testing.M) {
	os.Exit(runFirewallTests(m))
}

type fakeDNSPacket struct {
	packet.Base

	payload []byte

	accepts               int
	permanentAccepts      int
	permanentAcceptFinals int
	blocks                int
	permanentBlocks       int
	drops                 int
	permanentDrops        int
	reroutesNS            int
}

func newFakeDNSPacket(srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, pid int, inbound bool, payload []byte) *fakeDNSPacket {
	p := &fakeDNSPacket{payload: payload}
	p.SetCtx(context.Background())
	p.SetPacketInfo(packet.Info{
		Inbound:  inbound,
		Version:  packet.IPv4,
		Protocol: packet.UDP,
		Src:      srcIP,
		SrcPort:  srcPort,
		Dst:      dstIP,
		DstPort:  dstPort,
		PID:      pid,
		SeenAt:   time.Now(),
	})
	return p
}

func (p *fakeDNSPacket) LoadPacketData() error { return nil }
func (p *fakeDNSPacket) Payload() []byte       { return p.payload }

func (p *fakeDNSPacket) Accept() error {
	p.accepts++
	return nil
}

func (p *fakeDNSPacket) PermanentAccept() error {
	p.permanentAccepts++
	return nil
}

func (p *fakeDNSPacket) PermanentAcceptFinal() error {
	p.permanentAcceptFinals++
	return nil
}

func (p *fakeDNSPacket) Block() error {
	p.blocks++
	return nil
}

func (p *fakeDNSPacket) PermanentBlock() error {
	p.permanentBlocks++
	return nil
}

func (p *fakeDNSPacket) Drop() error {
	p.drops++
	return nil
}

func (p *fakeDNSPacket) PermanentDrop() error {
	p.permanentDrops++
	return nil
}

func (p *fakeDNSPacket) RerouteToNameserver() error {
	p.reroutesNS++
	return nil
}

func (p *fakeDNSPacket) RerouteToTunnel() error   { return nil }
func (p *fakeDNSPacket) RerouteToSplitTun() error { return nil }

func packDNSQuery(t *testing.T, domain string) []byte {
	t.Helper()
	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(domain), dns.TypeA)
	b, err := msg.Pack()
	if err != nil {
		t.Fatalf("failed to pack dns query: %v", err)
	}
	return b
}

func packDNSResponse(t *testing.T, domain string, answerIP net.IP) []byte {
	t.Helper()
	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(domain), dns.TypeA)
	msg.Response = true
	msg.Answer = []dns.RR{
		&dns.A{
			Hdr: dns.RR_Header{
				Name:   dns.Fqdn(domain),
				Rrtype: dns.TypeA,
				Class:  dns.ClassINET,
				Ttl:    60,
			},
			A: answerIP,
		},
	}
	b, err := msg.Pack()
	if err != nil {
		t.Fatalf("failed to pack dns response: %v", err)
	}
	return b
}

func setConfiguredNameservers(t *testing.T, servers []string) {
	t.Helper()
	wantDisabled := len(servers) == 0
	if testInst.resolverM.IsDisabled() == wantDisabled {
		return
	}
	if err := config.SetConfigOption(resolver.CfgOptionNameServersKey, servers); err != nil {
		t.Fatalf("failed to set %s: %v", resolver.CfgOptionNameServersKey, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if testInst.resolverM.IsDisabled() == wantDisabled {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("resolver IsDisabled() = %v, want %v", testInst.resolverM.IsDisabled(), wantDisabled)
}

func spawnHelperProcess(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to spawn helper process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

func buildCompleteConn(t *testing.T, pkt *fakeDNSPacket) *network.Connection {
	t.Helper()
	conn := network.NewIncompleteConnection(pkt)
	conn.Lock()
	defer conn.Unlock()
	if err := conn.GatherConnectionInfo(pkt); err != nil {
		t.Fatalf("GatherConnectionInfo failed: %v", err)
	}
	if !conn.DataIsComplete() {
		t.Fatalf("expected connection data to be complete")
	}
	return conn
}

var profileSeq atomic.Uint64

func updateProfileConfig(t *testing.T, proc *process.Process, cfg map[string]any) {
	t.Helper()
	// Pre-create a unique profile matched by path before GetProfile is called,
	// so no asynchronous profile update event races with decideOnConnection.
	seq := profileSeq.Add(1)
	uniquePath := fmt.Sprintf("/usr/local/bin/pm-test-%s-%d", t.Name(), seq)
	fps := []profile.Fingerprint{
		{
			Type:      profile.FingerprintTypePathID,
			Operation: profile.FingerprintOperationEqualsID,
			Value:     uniquePath,
		},
	}
	p := profile.New(&profile.Profile{
		ID:               profile.DeriveProfileID(fps),
		Source:           profile.SourceLocal,
		Name:             t.Name(),
		PresentationPath: uniquePath,
		Fingerprints:     fps,
		Config:           cfg,
	})
	if err := p.Save(); err != nil {
		t.Fatalf("failed to save test profile: %v", err)
	}

	proc.Lock()
	proc.Path = uniquePath
	proc.MatchingPath = uniquePath
	proc.Unlock()

	if _, err := proc.GetProfile(context.Background()); err != nil {
		t.Fatalf("GetProfile failed: %v", err)
	}
}

func TestFilterHandlerInspectsOwnSelfCheckDNSWhenResolverDisabled(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	query := packDNSQuery(t, "aselfcheck123b"+compat.DNSCheckInternalDomainScope)
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54321,
		net.IPv4(192, 168, 44, 1), 53,
		ownPID, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	inspecting := conn.Inspecting
	conn.Unlock()

	if !inspecting {
		t.Fatalf("expected Portmaster's own self-check DNS connection to be inspected when resolver is disabled")
	}
	if pkt.accepts != 1 || pkt.permanentAcceptFinals != 0 || pkt.permanentAccepts != 0 {
		t.Fatalf("expected packet to be handled by inspectDNSPacket (accepts=1, permanent=0), got accepts=%d permanentAccepts=%d permanentAcceptFinals=%d",
			pkt.accepts, pkt.permanentAccepts, pkt.permanentAcceptFinals)
	}
}

func TestFilterHandlerInspectsOwnSelfCheckLocalhostDNSWhenNoDNSMonitor(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	query := packDNSQuery(t, "alocalhost123b"+compat.DNSCheckInternalDomainScope)
	pkt := newFakeDNSPacket(
		net.IPv4(127, 0, 0, 1), 54322,
		net.IPv4(127, 0, 0, 1), 53,
		ownPID, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	inspecting := conn.Inspecting
	conn.Unlock()

	if !inspecting {
		t.Fatalf("expected Portmaster's own self-check query to localhost DNS to be inspected when no OS DNS monitor is active")
	}
	if pkt.accepts != 1 {
		t.Fatalf("expected inspectDNSPacket to accept query once, got accepts=%d", pkt.accepts)
	}
}

func TestFilterHandlerDoesNotInspectPreAuthenticatedOwnDNS(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	const srcPort uint16 = 54323
	registerPreAuthenticatedPort(uint8(packet.UDP), srcPort)

	query := packDNSQuery(t, "example.com.")
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), srcPort,
		net.IPv4(192, 168, 44, 1), 53,
		ownPID, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	inspecting := conn.Inspecting
	conn.Unlock()

	if inspecting {
		t.Fatalf("pre-authenticated Portmaster DNS connection must not be inspected")
	}
	if pkt.permanentAcceptFinals != 1 {
		t.Fatalf("expected PermanentAcceptFinal=1 for pre-authenticated own connection, got %d", pkt.permanentAcceptFinals)
	}
}

func TestFilterHandlerRespectsBlockVerdictOnOutgoingDNSWhenResolverDisabled(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	pid := spawnHelperProcess(t)
	proc, err := process.GetOrFindProcess(context.Background(), pid)
	if err != nil {
		t.Fatalf("GetOrFindProcess failed: %v", err)
	}
	updateProfileConfig(t, proc, map[string]any{
		profile.CfgOptionDefaultActionKey: profile.DefaultActionBlockValue,
	})

	query := packDNSQuery(t, "blocked.example.org.")
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54324,
		net.IPv4(192, 168, 44, 1), 53,
		pid, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	verdict := conn.Verdict
	inspecting := conn.Inspecting
	conn.Unlock()

	if verdict != network.VerdictBlock {
		t.Fatalf("expected VerdictBlock, got %s", verdict)
	}
	if inspecting {
		t.Fatalf("blocked DNS connection must not enter inspection")
	}
	if pkt.accepts != 0 {
		t.Fatalf("blocked DNS connection must not be accepted, got accepts=%d", pkt.accepts)
	}
	if pkt.permanentBlocks != 1 && pkt.blocks != 1 {
		t.Fatalf("expected blocked verdict on packet, got blocks=%d permanentBlocks=%d", pkt.blocks, pkt.permanentBlocks)
	}
}

func TestFilterHandlerInspectsSystemResolverUpstreamDNSWhenNoDNSMonitor(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	pid := spawnHelperProcess(t)
	proc, err := process.GetOrFindProcess(context.Background(), pid)
	if err != nil {
		t.Fatalf("GetOrFindProcess failed: %v", err)
	}
	proc.Lock()
	proc.Path = "/usr/bin/dnsmasq"
	proc.Unlock()
	if err := proc.RefetchProfile(context.Background()); err != nil {
		t.Fatalf("RefetchProfile failed: %v", err)
	}
	if !proc.IsSystemResolver() {
		t.Fatalf("expected helper process to be classified as system resolver")
	}

	query := packDNSQuery(t, "upstream-test.example.org.")
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54325,
		net.IPv4(192, 168, 44, 1), 53,
		pid, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	inspecting := conn.Inspecting
	conn.Unlock()

	if !inspecting {
		t.Fatalf("expected system resolver upstream UDP/53 connection to be inspected when no OS DNS monitor is active")
	}

	// Simulate inbound DNS answer and confirm it is cached globally for domain attribution.
	answerIP := net.IPv4(93, 184, 216, 44)
	resp := packDNSResponse(t, "upstream-test.example.org.", answerIP)
	respPkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 1), 53,
		net.IPv4(192, 168, 44, 26), 54325,
		pid, true, resp,
	)
	conn.Lock()
	inspectDNSPacket(conn, respPkt)
	conn.Unlock()

	ipInfo, err := resolver.GetIPInfo(resolver.IPInfoProfileScopeGlobal, answerIP.String())
	if err != nil {
		t.Fatalf("expected resolved domain to be cached in global scope, got err: %v", err)
	}
	mostRecent := ipInfo.MostRecentDomain()
	if mostRecent == nil || mostRecent.Domain != "upstream-test.example.org." {
		t.Fatalf("expected cached domain upstream-test.example.org., got %+v", mostRecent)
	}
}

func TestFilterHandlerInspectsAppDNSWithEndpointAllowRuleWhenResolverDisabled(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	pid := spawnHelperProcess(t)
	proc, err := process.GetOrFindProcess(context.Background(), pid)
	if err != nil {
		t.Fatalf("GetOrFindProcess failed: %v", err)
	}
	updateProfileConfig(t, proc, map[string]any{
		profile.CfgOptionEndpointsKey: []string{"+ LAN"},
	})

	query := packDNSQuery(t, "allowrule.example.org.")
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54326,
		net.IPv4(192, 168, 44, 1), 53,
		pid, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	inspecting := conn.Inspecting
	conn.Unlock()

	if !inspecting {
		t.Fatalf("expected app UDP/53 connection allowed by endpoint rule to still be inspected when resolver is disabled")
	}
}

func TestFilterHandlerReroutesDNSWhenResolverEnabled(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{"dns://1.1.1.1:53"})
	t.Cleanup(func() { setConfiguredNameservers(t, []string{}) })

	query := packDNSQuery(t, "reroute.example.org.")
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54327,
		net.IPv4(192, 168, 44, 1), 53,
		ownPID, false, query,
	)

	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	filterHandler(conn, pkt)
	verdict := conn.Verdict
	inspecting := conn.Inspecting
	conn.Unlock()

	if verdict != network.VerdictRerouteToNameserver {
		t.Fatalf("expected VerdictRerouteToNameserver when resolver is enabled, got %s", verdict)
	}
	if inspecting {
		t.Fatalf("rerouted DNS connection must not be marked as inspecting")
	}
	if pkt.reroutesNS != 1 {
		t.Fatalf("expected RerouteToNameserver=1, got %d", pkt.reroutesNS)
	}
}

func TestInspectDNSPacketNonDNSPayloadRespectsPreventBypassing(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	// Case 1: PreventBypassing enabled (default) -> non-DNS UDP/53 packet is blocked.
	pidBlocked := spawnHelperProcess(t)
	pktBlocked := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54328,
		net.IPv4(192, 168, 44, 1), 53,
		pidBlocked, false, []byte("not-a-dns-packet"),
	)
	connBlocked := buildCompleteConn(t, pktBlocked)
	connBlocked.Lock()
	filterHandler(connBlocked, pktBlocked)
	verdictBlocked := connBlocked.Verdict
	connBlocked.Unlock()

	if verdictBlocked != network.VerdictBlock || pktBlocked.permanentBlocks != 1 {
		t.Fatalf("expected non-DNS UDP/53 packet to be permanently blocked when PreventBypassing=true, got verdict=%s permanentBlocks=%d",
			verdictBlocked, pktBlocked.permanentBlocks)
	}

	// Case 2: PreventBypassing disabled -> non-DNS UDP/53 packet is accepted and inspection stops.
	pidAllowed := spawnHelperProcess(t)
	procAllowed, err := process.GetOrFindProcess(context.Background(), pidAllowed)
	if err != nil {
		t.Fatalf("GetOrFindProcess failed: %v", err)
	}
	updateProfileConfig(t, procAllowed, map[string]any{
		profile.CfgOptionPreventBypassingKey: false,
	})
	pktAllowed := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54329,
		net.IPv4(192, 168, 44, 1), 53,
		pidAllowed, false, []byte("not-a-dns-packet"),
	)
	connAllowed := buildCompleteConn(t, pktAllowed)
	connAllowed.Lock()
	filterHandler(connAllowed, pktAllowed)
	verdictAllowed := connAllowed.Verdict
	inspectingAllowed := connAllowed.Inspecting
	connAllowed.Unlock()

	if verdictAllowed != network.VerdictAccept || inspectingAllowed {
		t.Fatalf("expected non-DNS UDP/53 packet to be accepted and stop inspecting when PreventBypassing=false, got verdict=%s inspecting=%v",
			verdictAllowed, inspectingAllowed)
	}
	if pktAllowed.permanentBlocks != 0 || pktAllowed.blocks != 0 {
		t.Fatalf("expected no block verdict when PreventBypassing=false, got blocks=%d permanentBlocks=%d",
			pktAllowed.blocks, pktAllowed.permanentBlocks)
	}
}

func TestInspectDNSPacketRespectsChangedVerdict(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})

	query := packDNSQuery(t, "changed.example.org.")
	pkt := newFakeDNSPacket(
		net.IPv4(192, 168, 44, 26), 54330,
		net.IPv4(192, 168, 44, 1), 53,
		ownPID, false, query,
	)
	conn := buildCompleteConn(t, pkt)
	conn.Lock()
	conn.Verdict = network.VerdictBlock
	conn.Inspecting = true
	inspectDNSPacket(conn, pkt)
	inspecting := conn.Inspecting
	conn.Unlock()

	if inspecting {
		t.Fatal("expected inspectDNSPacket to stop inspecting once verdict is no longer Accept")
	}
	if pkt.accepts != 0 {
		t.Fatalf("expected no Accept verdict for blocked connection, got accepts=%d", pkt.accepts)
	}
	if pkt.permanentBlocks != 1 && pkt.blocks != 1 {
		t.Fatalf("expected Block verdict for blocked connection, got blocks=%d permanentBlocks=%d", pkt.blocks, pkt.permanentBlocks)
	}
}
