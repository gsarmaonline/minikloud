package store

import "testing"

func TestLowDisk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts NodeFacts
		low   bool
	}{
		{"not read", NodeFacts{}, false},
		{"plenty", NodeFacts{DiskTotalMB: 100 * 1024, DiskFreeMB: 60 * 1024}, false},
		{"exactly enough", NodeFacts{DiskTotalMB: 100 * 1024, DiskFreeMB: RecommendedFreeDiskMB}, false},
		{"low", NodeFacts{DiskTotalMB: 19 * 1024, DiskFreeMB: 9 * 1024}, true},
	} {
		if got := tc.facts.LowDisk(); got != tc.low {
			t.Errorf("%s: LowDisk = %v, want %v", tc.name, got, tc.low)
		}
	}
}
