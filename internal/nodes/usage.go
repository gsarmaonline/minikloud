package nodes

import (
	"bufio"
	"context"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/store"
)

// usage is one reading of a node's counters. The CPU and network ones only
// grow, so a rate is the difference between two readings.
type usage struct {
	at         time.Time
	busy       uint64 // CPU jiffies spent working
	total      uint64 // all CPU jiffies
	rx, tx     uint64 // network bytes received and sent
	memAvailKB int64
	load1      float64
	hasCPU     bool
	hasNet     bool
	hasMem     bool
	hasLoad    bool
}

func parseUsage(out string) usage {
	var u usage
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		switch k {
		case "cpu_jiffies":
			if len(f) == 2 {
				b, e1 := strconv.ParseUint(f[0], 10, 64)
				t, e2 := strconv.ParseUint(f[1], 10, 64)
				u.busy, u.total, u.hasCPU = b, t, e1 == nil && e2 == nil && t > 0
			}
		case "net_bytes":
			if len(f) == 2 {
				rx, e1 := strconv.ParseUint(f[0], 10, 64)
				tx, e2 := strconv.ParseUint(f[1], 10, 64)
				u.rx, u.tx, u.hasNet = rx, tx, e1 == nil && e2 == nil
			}
		case "mem_avail_kb":
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			u.memAvailKB, u.hasMem = n, err == nil && n > 0
		case "load1":
			l, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			u.load1, u.hasLoad = l, err == nil
		}
	}
	return u
}

// measure turns a reading, and the one before it, into the values to record:
// percentages of what the node has, and bytes a second on the network.
func measure(prev, cur usage, facts store.NodeFacts) map[string]float64 {
	out := map[string]float64{}
	if cur.hasCPU && prev.hasCPU && cur.total > prev.total && cur.busy >= prev.busy {
		out["cpu"] = 100 * float64(cur.busy-prev.busy) / float64(cur.total-prev.total)
	}
	if cur.hasNet && prev.hasNet && cur.rx >= prev.rx && cur.tx >= prev.tx {
		if dt := cur.at.Sub(prev.at).Seconds(); dt > 0 {
			out["net_rx"] = float64(cur.rx-prev.rx) / dt
			out["net_tx"] = float64(cur.tx-prev.tx) / dt
		}
	}
	if cur.hasMem && facts.MemoryMB > 0 {
		used := 100 * (1 - float64(cur.memAvailKB)/1024/float64(facts.MemoryMB))
		out["mem"] = clampPct(used)
	}
	if cur.hasLoad {
		out["load"] = cur.load1
	}
	if facts.DiskTotalMB > 0 {
		out["disk"] = clampPct(100 * float64(facts.DiskTotalMB-facts.DiskFreeMB) / float64(facts.DiskTotalMB))
	}
	return out
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// record keeps what a node's check measured.
func (m *Manager) record(ctx context.Context, id int64, facts store.NodeFacts, cur usage) {
	cur.at = time.Now()
	m.mu.Lock()
	prev := m.last[id]
	m.last[id] = cur
	m.mu.Unlock()
	if m.metrics == nil {
		return
	}
	// Keeping them can be slow, and a check does not wait for it.
	values := measure(prev, cur, facts)
	go func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_ = m.metrics.Add(cctx, "node", strconv.FormatInt(id, 10), "", cur.at, values)
	}()
}
