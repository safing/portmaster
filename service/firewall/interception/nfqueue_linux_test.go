package interception

import (
	"slices"
	"testing"

	"github.com/safing/portmaster/service/network/packet"
)

func TestAcceptFinalOnceRuleOrder(t *testing.T) {
	t.Parallel()

	for version, rules := range map[string][]string{"IPv4": v4rules, "IPv6": v6rules} {
		accept := slices.Index(rules, "filter PORTMASTER-FILTER -m mark --mark 1700 -j RETURN")
		acceptFinal := slices.Index(rules, "filter PORTMASTER-FILTER -m mark --mark 1703 -j ACCEPT")
		saveMark := slices.Index(rules, "filter PORTMASTER-FILTER -j CONNMARK --save-mark")
		if accept < 0 || acceptFinal != accept+1 || saveMark <= acceptFinal {
			t.Errorf("%s: expected mark 1703 immediately after mark 1700 and before CONNMARK --save-mark, got positions %d, %d, %d (1700, 1703, save-mark)",
				version, accept, acceptFinal, saveMark)
		}
	}
}

type acceptTestPacket struct {
	packet.Packet
	accepts int
}

func (p *acceptTestPacket) Accept() error {
	p.accepts++
	return nil
}

type acceptFinalTestPacket struct {
	acceptTestPacket
	finalAccepts int
}

func (p *acceptFinalTestPacket) AcceptFinal() error {
	p.finalAccepts++
	return nil
}

func TestTracedPacketAcceptFinal(t *testing.T) {
	t.Parallel()

	final := &acceptFinalTestPacket{}
	traced := &tracedPacket{Packet: final}
	if err := traced.AcceptFinal(); err != nil {
		t.Fatalf("AcceptFinal failed: %v", err)
	}
	if final.finalAccepts != 1 || final.accepts != 0 {
		t.Errorf("expected one AcceptFinal call, got AcceptFinal=%d Accept=%d", final.finalAccepts, final.accepts)
	}

	basic := &acceptTestPacket{}
	traced = &tracedPacket{Packet: basic}
	if err := traced.AcceptFinal(); err != nil {
		t.Fatalf("AcceptFinal fallback failed: %v", err)
	}
	if basic.accepts != 1 {
		t.Errorf("expected one Accept call, got %d", basic.accepts)
	}
}
