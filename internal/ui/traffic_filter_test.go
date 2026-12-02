package ui

import (
	"modbus-ai-studio/internal/modbus"
	"strings"
	"testing"
	"time"
)

func TestPacketCriteria(t *testing.T) {
	n := func(v uint64) *uint64 { return &v }
	now := time.Now()
	c := packetCriteria{slave: n(1), function: n(3), startAddress: n(15), endAddress: n(20), from: now, to: now}
	p := modbus.Packet{Time: now, Slave: 1, Function: 3, Address: 10, Count: 6}
	if !c.matches(p) {
		t.Fatal("overlapping interval and inclusive time should match")
	}
	p.Count = 5
	if c.matches(p) {
		t.Fatal("non-overlapping interval matched")
	}
	p.Count = 6
	p.Time = now.Add(time.Nanosecond)
	if c.matches(p) {
		t.Fatal("time beyond end matched")
	}
}
func TestPacketSearchCacheRetention(t *testing.T) {
	tpanel := &trafficPanel{}
	p := modbus.Packet{Raw: []byte{1, 3, 0, 1}}
	tpanel.appendPackets([]modbus.Packet{p})
	if len(tpanel.searchCache) != 1 || tpanel.searchCache[0] == "" {
		t.Fatal("missing cache")
	}
	old := tpanel.searchCache[0]
	tpanel.appendPackets([]modbus.Packet{p})
	if tpanel.searchCache[0] != old || len(tpanel.searchCache) != 2 {
		t.Fatal("cache lost")
	}
	tpanel.appendPackets(make([]modbus.Packet, maxTraffic))
	if len(tpanel.searchCache) != maxTraffic || len(tpanel.all) != maxTraffic {
		t.Fatal("cache retention mismatch")
	}
}
var packetSearchBenchmarkCount int

func BenchmarkPacketSearchCached(b *testing.B) {
	ps := make([]modbus.Packet, maxTraffic)
	for i := range ps {
		ps[i].Raw = []byte{1, 3, 0, 1, 0, 2, 0x95, 0xcb}
	}
	cache := packetSearchTexts(ps)
	count := 0
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, s := range cache {
			if strings.Contains(s, "030001") {
				count++
			}
		}
	}
	packetSearchBenchmarkCount = count
}
