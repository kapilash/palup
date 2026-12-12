package archivebudget

import (
	"math"
	"testing"
)

func TestAdmitBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		total, entries, size int64
		ok                   bool
	}{
		{"ordinary entry", 12, 3, 5, true},
		{"exact byte limit", MaxBytes - 1, 0, 1, true},
		{"last empty entry", MaxBytes, MaxEntries - 1, 0, true},
		{"cumulative excess", 1, 0, MaxBytes, false},
		{"entry excess", 0, MaxEntries, 0, false},
		{"negative size", 0, 0, -1, false},
		{"minimum size", 0, 0, math.MinInt64, false},
		{"maximum size", 1, 0, math.MaxInt64, false},
		{"invalid negative total", -1, 0, 0, false},
		{"invalid maximum total", math.MaxInt64, 0, math.MaxInt64, false},
		{"invalid negative count", 0, -1, 0, false},
		{"invalid maximum count", 0, math.MaxInt64, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			total, entries, ok := Admit(tc.total, tc.entries, tc.size)
			if ok != tc.ok {
				t.Fatalf("admission = %v, want %v", ok, tc.ok)
			}
			wantTotal, wantEntries := tc.total, tc.entries
			if tc.ok {
				wantTotal += tc.size
				wantEntries++
			}
			if total != wantTotal || entries != wantEntries {
				t.Fatalf("accounting = (%d, %d), want (%d, %d)", total, entries, wantTotal, wantEntries)
			}
		})
	}
}
