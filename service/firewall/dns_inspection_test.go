//go:build linux

package firewall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/miekg/dns"

	"github.com/safing/portmaster/base/api"
	"github.com/safing/portmaster/base/config"
	"github.com/safing/portmaster/base/database"
	"github.com/safing/portmaster/base/database/dbmodule"
	"github.com/safing/portmaster/base/metrics"
	"github.com/safing/portmaster/base/notifications"
	"github.com/safing/portmaster/service/compat"
	"github.com/safing/portmaster/service/core/base"
	"github.com/safing/portmaster/service/firewall/interception/dnsmonitor"
	"github.com/safing/portmaster/service/intel"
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
	network.SetDefaultFirewallHandler(defaultFirewallHandler)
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
	acceptFinals          int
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

func (p *fakeDNSPacket) AcceptFinal() error {
	p.acceptFinals++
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

// Override the getter for this test without notifying unrelated config listeners.
func disableFirewallOption(t *testing.T, option *config.BoolOption) {
	t.Helper()
	original := *option
	*option = func() bool { return false }
	t.Cleanup(func() { *option = original })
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

	t.Run("privacy filter enabled", func(t *testing.T) {
		if !filterEnabled() {
			t.Fatal("expected privacy filter to be enabled")
		}
		testOwnSelfCheckDNS(t)
	})
	t.Run("privacy filter disabled", func(t *testing.T) {
		disableFirewallOption(t, &filterEnabled)
		testOwnSelfCheckDNS(t)
	})
}

func testOwnSelfCheckDNS(t *testing.T) {
	t.Helper()
	const subdomain = "aselfcheck123b"
	domain := subdomain + compat.DNSCheckInternalDomainScope
	var submittedDomains []string
	submit := submitDNSCheckDomain
	submitDNSCheckDomain = func(domain string) net.IP {
		submittedDomains = append(submittedDomains, domain)
		return submit(domain)
	}
	t.Cleanup(func() { submitDNSCheckDomain = submit })

	query := packDNSQuery(t, domain)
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
	if pkt.acceptFinals != 1 || pkt.accepts != 0 || pkt.permanentAcceptFinals != 0 || pkt.permanentAccepts != 0 {
		t.Fatalf("expected one AcceptFinal for the outbound query, got acceptFinals=%d accepts=%d permanentAccepts=%d permanentAcceptFinals=%d",
			pkt.acceptFinals, pkt.accepts, pkt.permanentAccepts, pkt.permanentAcceptFinals)
	}
	if len(submittedDomains) != 1 || submittedDomains[0] != subdomain {
		t.Fatalf("expected one self-check submission for %q, got %v", subdomain, submittedDomains)
	}

	respPkt := newFakeDNSPacket(pkt.Info().Dst, 53, pkt.Info().Src, pkt.Info().SrcPort,
		ownPID, true, packDNSResponse(t, domain, net.IPv4(192, 168, 44, 2)))
	conn.Lock()
	inspectDNSPacket(conn, respPkt)
	conn.Unlock()
	if respPkt.accepts != 1 || respPkt.acceptFinals != 0 || respPkt.permanentAccepts != 0 || respPkt.permanentAcceptFinals != 0 {
		t.Fatalf("expected one Accept for the inbound reply, got accepts=%d acceptFinals=%d permanentAccepts=%d permanentAcceptFinals=%d",
			respPkt.accepts, respPkt.acceptFinals, respPkt.permanentAccepts, respPkt.permanentAcceptFinals)
	}
	if len(submittedDomains) != 1 {
		t.Fatalf("expected no further self-check submission for the reply, got %v", submittedDomains)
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
	if pkt.acceptFinals != 1 {
		t.Fatalf("expected inspectDNSPacket to accept query once, got acceptFinals=%d", pkt.acceptFinals)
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
	disableFirewallOption(t, &permanentVerdicts)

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
	followup := newFakeDNSPacket(pktAllowed.Info().Src, pktAllowed.Info().SrcPort,
		pktAllowed.Info().Dst, 53, pidAllowed, false, packDNSQuery(t, "example.com."))
	connAllowed := buildCompleteConn(t, pktAllowed)
	connAllowed.Lock()
	connAllowed.SetFirewallHandler(filterHandler)
	filterHandler(connAllowed, pktAllowed)
	verdictAllowed := connAllowed.Verdict
	inspectingAllowed := connAllowed.Inspecting

	// With inspection stopped, HandlePacket applies the default verdict synchronously.
	// Holding the connection lock prevents a still-registered handler from running.
	connAllowed.HandlePacket(followup)
	followupAccepts := followup.accepts
	connAllowed.StopFirewallHandler()
	connAllowed.Unlock()

	if verdictAllowed != network.VerdictAccept || inspectingAllowed {
		t.Fatalf("expected non-DNS UDP/53 packet to be accepted and stop inspecting when PreventBypassing=false, got verdict=%s inspecting=%v",
			verdictAllowed, inspectingAllowed)
	}
	if pktAllowed.permanentBlocks != 0 || pktAllowed.blocks != 0 {
		t.Fatalf("expected no block verdict when PreventBypassing=false, got blocks=%d permanentBlocks=%d",
			pktAllowed.blocks, pktAllowed.permanentBlocks)
	}
	if pktAllowed.accepts != 1 || pktAllowed.permanentAccepts != 0 {
		t.Fatalf("expected a non-permanent accept, got accepts=%d permanentAccepts=%d",
			pktAllowed.accepts, pktAllowed.permanentAccepts)
	}
	if followupAccepts != 1 {
		t.Fatalf("expected the follow-up packet to reach the default handler directly, got accepts=%d", followupAccepts)
	}
}

func TestInspectDNSPacketWithPrivacyFilterDisabled(t *testing.T) { //nolint:paralleltest // Mutates package-level firewall/resolver state.
	setConfiguredNameservers(t, []string{})
	disableFirewallOption(t, &filterEnabled)

	pid := spawnHelperProcess(t)
	proc, err := process.GetOrFindProcess(context.Background(), pid)
	if err != nil {
		t.Fatalf("GetOrFindProcess failed: %v", err)
	}
	updateProfileConfig(t, proc, nil)
	lp := proc.Profile()
	lp.LockForUsage()
	preventBypassing := lp.PreventBypassing()
	lp.UnlockForUsage()
	if !preventBypassing {
		t.Fatal("expected default PreventBypassing to be enabled")
	}

	localIP, serverIP := net.IPv4(192, 168, 44, 26), net.IPv4(192, 168, 44, 1)
	malformed := newFakeDNSPacket(localIP, 54331, serverIP, 53, pid, false, []byte("not-a-dns-packet"))
	conn := buildCompleteConn(t, malformed)
	conn.Lock()
	filterHandler(conn, malformed)
	verdict, inspecting := conn.Verdict, conn.Inspecting
	conn.Unlock()
	if verdict != network.VerdictAccept || inspecting || malformed.permanentAccepts != 1 || malformed.blocks != 0 || malformed.permanentBlocks != 0 {
		t.Fatalf("expected malformed payload to pass via verdictHandler and stop inspection, got verdict=%s inspecting=%v permanentAccepts=%d blocks=%d permanentBlocks=%d",
			verdict, inspecting, malformed.permanentAccepts, malformed.blocks, malformed.permanentBlocks)
	}

	const domain = "passive-dns.example.org."
	query := newFakeDNSPacket(localIP, 54332, serverIP, 53, pid, false, packDNSQuery(t, domain))
	conn = buildCompleteConn(t, query)
	conn.Lock()
	filterHandler(conn, query)
	inspecting = conn.Inspecting
	conn.Unlock()
	if !inspecting || query.accepts != 1 || query.acceptFinals != 0 {
		t.Fatalf("expected valid query to be inspected and accepted, got inspecting=%v accepts=%d acceptFinals=%d",
			inspecting, query.accepts, query.acceptFinals)
	}

	answerIP := net.IPv4(93, 184, 216, 45)
	answer := newFakeDNSPacket(serverIP, 53, localIP, 54332, pid, true, packDNSResponse(t, domain, answerIP))
	conn.Lock()
	inspectDNSPacket(conn, answer)
	conn.Unlock()
	if answer.accepts != 1 || answer.acceptFinals != 0 {
		t.Fatalf("expected valid answer to be accepted, got accepts=%d acceptFinals=%d", answer.accepts, answer.acceptFinals)
	}
	ipInfo, err := resolver.GetIPInfo(lp.LocalProfile().ID, answerIP.String())
	if err != nil {
		t.Fatalf("expected DNS answer to be cached: %v", err)
	}
	if mostRecent := ipInfo.MostRecentDomain(); mostRecent == nil || mostRecent.Domain != domain {
		t.Fatalf("expected cached domain %q, got %+v", domain, mostRecent)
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

func passiveDNSAnswerRecords(domain, cnameTarget string, answerIP net.IP) []dns.RR {
	fqdn := dns.Fqdn(domain)
	target := dns.Fqdn(cnameTarget)
	return []dns.RR{
		&dns.CNAME{
			Hdr: dns.RR_Header{
				Name:   fqdn,
				Rrtype: dns.TypeCNAME,
				Class:  dns.ClassINET,
				Ttl:    60,
			},
			Target: target,
		},
		&dns.A{
			Hdr: dns.RR_Header{
				Name:   target,
				Rrtype: dns.TypeA,
				Class:  dns.ClassINET,
				Ttl:    60,
			},
			A: answerIP,
		},
	}
}

// These fixtures assign private fields on fresh objects to reproduce states
// that the public connection and profile constructors cannot create.
func setConnectionProcessForTest(conn *network.Connection, proc *process.Process) {
	field := reflect.ValueOf(conn).Elem().FieldByName("process")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(reflect.ValueOf(proc))
}

func setProcessProfileForTest(proc *process.Process, layeredProfile *profile.LayeredProfile) {
	field := reflect.ValueOf(proc).Elem().FieldByName("profile")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(reflect.ValueOf(layeredProfile))
}

func assertPassiveDNSCache(t *testing.T, profileID string, ip net.IP, domain, cname string) {
	t.Helper()
	if profileID == "" {
		info, err := resolver.GetIPInfo(resolver.IPInfoProfileScopeGlobal, ip.String())
		if !errors.Is(err, database.ErrNotFound) {
			t.Fatalf("expected no cache entry for %s, got %+v, err=%v", ip, info, err)
		}
		return
	}

	info, err := resolver.GetIPInfo(profileID, ip.String())
	if err != nil {
		t.Fatalf("expected cache entry for %s in profile %q: %v", ip, profileID, err)
	}
	resolved := info.MostRecentDomain()
	if resolved == nil || resolved.Domain != domain || !slices.Equal(resolved.CNAMEs, []string{cname}) {
		t.Fatalf("expected cached domain %q with CNAME %q, got %+v", domain, cname, resolved)
	}
}

func TestPassiveDNSProfileAttribution(t *testing.T) { //nolint:paralleltest // Uses shared test process and database state.
	const domain = "passive-dns-profile.example.org."
	const cname = "passive-dns-profile.cdn.example.org."
	const qtype = dns.Type(dns.TypeA)
	query := &resolver.Query{FQDN: domain, QType: qtype}

	t.Run("nil connection", func(t *testing.T) {
		ip := net.IPv4(192, 168, 45, 10)
		cache := &resolver.RRCache{Domain: domain, Question: qtype, Answer: passiveDNSAnswerRecords(domain, cname, ip)}
		UpdateIPsAndCNAMEs(query, cache, nil)
		assertPassiveDNSCache(t, "", ip, domain, cname)
	})

	procWithoutLocalProfile := &process.Process{Pid: 43102}
	setProcessProfileForTest(procWithoutLocalProfile, &profile.LayeredProfile{})
	for i, tc := range []struct {
		name         string
		proc         *process.Process
		validProfile bool
	}{
		{name: "nil process"},
		{name: "nil profile", proc: &process.Process{Pid: 43101}},
		{name: "nil local profile", proc: procWithoutLocalProfile},
		{name: "valid profile", validProfile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := tc.proc
			var profileID string
			if tc.validProfile {
				pid := spawnHelperProcess(t)
				var err error
				proc, err = process.GetOrFindProcess(context.Background(), pid)
				if err != nil {
					t.Fatalf("GetOrFindProcess failed: %v", err)
				}
				updateProfileConfig(t, proc, nil)
				localProfile := proc.Profile().LocalProfile()
				if localProfile == nil || localProfile.ID == "" {
					t.Fatal("expected test process to have a local profile with an ID")
				}
				profileID = localProfile.ID
			}

			serverIP := net.IPv4(192, 168, 44, 1)
			conn := &network.Connection{
				Type:    network.IPConnection,
				Verdict: network.VerdictAccept,
				Entity:  (&intel.Entity{IP: serverIP}).Init(53),
			}
			if proc != nil {
				conn.PID = proc.Pid
				setConnectionProcessForTest(conn, proc)
			}

			t.Run("update cache", func(t *testing.T) {
				ip := net.IPv4(192, 168, 45, byte(11+i))
				cache := &resolver.RRCache{Domain: domain, Question: qtype, Answer: passiveDNSAnswerRecords(domain, cname, ip)}
				dnsConn := &network.Connection{
					Type:   network.DNSRequest,
					Entity: &intel.Entity{CNAME: []string{"previous.example.org."}},
				}
				if proc != nil {
					setConnectionProcessForTest(dnsConn, proc)
				}
				wantCNAMEs := []string{"previous.example.org."}
				if tc.validProfile {
					wantCNAMEs = []string{cname}
				}

				UpdateIPsAndCNAMEs(query, cache, dnsConn)

				if !slices.Equal(dnsConn.Entity.CNAME, wantCNAMEs) {
					t.Errorf("connection CNAMEs = %v, want %v", dnsConn.Entity.CNAME, wantCNAMEs)
				}
				assertPassiveDNSCache(t, profileID, ip, domain, cname)
			})

			t.Run("inspect response", func(t *testing.T) {
				ip := net.IPv4(192, 168, 45, byte(20+i))
				msg := new(dns.Msg)
				msg.SetQuestion(domain, dns.TypeA)
				msg.Response = true
				msg.Answer = passiveDNSAnswerRecords(domain, cname, ip)
				payload, err := msg.Pack()
				if err != nil {
					t.Fatalf("failed to pack DNS response: %v", err)
				}
				pkt := newFakeDNSPacket(serverIP, 53, net.IPv4(192, 168, 44, 26), 54400, conn.PID, true, payload)
				conn.Lock()
				inspectDNSPacket(conn, pkt)
				conn.Unlock()

				if pkt.accepts != 1 || pkt.acceptFinals != 0 || pkt.permanentAccepts != 0 || pkt.permanentAcceptFinals != 0 {
					t.Errorf("expected one ordinary acceptance, got accepts=%d acceptFinals=%d permanentAccepts=%d permanentAcceptFinals=%d",
						pkt.accepts, pkt.acceptFinals, pkt.permanentAccepts, pkt.permanentAcceptFinals)
				}
				if pkt.blocks != 0 || pkt.permanentBlocks != 0 || pkt.drops != 0 || pkt.permanentDrops != 0 {
					t.Errorf("unexpected block or drop, got blocks=%d permanentBlocks=%d drops=%d permanentDrops=%d",
						pkt.blocks, pkt.permanentBlocks, pkt.drops, pkt.permanentDrops)
				}
				assertPassiveDNSCache(t, profileID, ip, domain, cname)
			})
		})
	}
}
