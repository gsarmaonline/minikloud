package nodes

import (
	"testing"
	"time"

	"minikloud/internal/store"
)

func TestUsageRates(t *testing.T) {
	out := "cpu_jiffies=100 1000\nmem_avail_kb=1048576\nnet_bytes=5000 2000\nload1=0.52\n"
	a := parseUsage(out)
	if !a.hasCPU || a.busy != 100 || a.total != 1000 || !a.hasNet || a.rx != 5000 || a.tx != 2000 || !a.hasMem || a.load1 != 0.52 {
		t.Fatalf("parse: %+v", a)
	}
	a.at = time.Unix(1000, 0)
	b := parseUsage("cpu_jiffies=160 1200\nmem_avail_kb=1048576\nnet_bytes=8000 2600\nload1=1\n")
	b.at = time.Unix(1060, 0)
	facts := store.NodeFacts{MemoryMB: 4096, DiskTotalMB: 20000, DiskFreeMB: 5000}
	got := measure(a, b, facts)
	want := map[string]float64{"cpu": 30, "net_rx": 50, "net_tx": 10, "mem": 75, "disk": 75, "load": 1}
	for k, v := range want {
		if d := got[k] - v; d < -0.001 || d > 0.001 {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	// The first reading has nothing to compare with, and a reboot resets the counters.
	first := measure(usage{}, b, facts)
	if _, ok := first["cpu"]; ok {
		t.Error("cpu from one reading")
	}
	if _, ok := first["net_rx"]; ok {
		t.Error("net from one reading")
	}
	rebooted := parseUsage("cpu_jiffies=5 50\nnet_bytes=10 10\n")
	rebooted.at = time.Unix(1120, 0)
	if m := measure(b, rebooted, facts); len(m) > 2 {
		t.Errorf("rates after a reboot: %v", m)
	}
}
