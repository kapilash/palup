package sys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/archivebudget"
)

func TestExtractorEnforcesBudgetBeforeWriting(t *testing.T) {
	for _, kind := range []string{"bytes", "entries", "tar links"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			e := extractor{root: root}
			var size int64
			if kind == "bytes" {
				e.total, size = archivebudget.MaxBytes-1, 2
			} else {
				e.count = archivebudget.MaxEntries
			}
			beforeTotal, beforeCount := e.total, e.count
			if kind == "tar links" {
				file := testArchive(t, "tar.gz", []testEntry{{"entry", "target", 0777, true}})
				err = e.tar(file)
			} else {
				err = e.entry("entry", 0644, size, strings.NewReader("xx"))
			}
			if err == nil || !strings.Contains(err.Error(), "extraction limits") {
				t.Fatalf("budget not enforced: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(dir, "entry")); !os.IsNotExist(err) || len(e.links) != 0 {
				t.Fatal("rejected entry was written or queued")
			}
			if e.total != beforeTotal || e.count != beforeCount {
				t.Fatal("rejected entry changed accounting")
			}
		})
	}
}
