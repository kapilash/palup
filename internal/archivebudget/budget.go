// Package archivebudget checks extraction accounting without performing I/O.
package archivebudget

const MaxBytes = 4 << 30
const MaxEntries = 200000

// Admit reserves one entry and its declared size, leaving rejected states unchanged.
//
//pal:ensures ok == (0 <= total && total <= MaxBytes && 0 <= entries && entries < MaxEntries && 0 <= size && size <= MaxBytes-total)
//pal:ensures !ok || (nextTotal == total+size && nextEntries == entries+1)
//pal:ensures !ok || (0 <= nextTotal && nextTotal <= MaxBytes && 0 <= nextEntries && nextEntries <= MaxEntries)
//pal:ensures ok || (nextTotal == total && nextEntries == entries)
func Admit(total, entries, size int64) (nextTotal, nextEntries int64, ok bool) {
	if total < 0 || total > MaxBytes || entries < 0 || entries >= MaxEntries || size < 0 {
		return total, entries, false
	}
	if size > MaxBytes-total {
		return total, entries, false
	}
	return total + size, entries + 1, true
}
