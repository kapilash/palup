package sys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractChainedLinksCannotReachOutside(t *testing.T) {
	for _, format := range []string{"tar.gz", "zip"} {
		t.Run(format, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "extract")
			if err := os.Mkdir(dest, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(parent, "outside"), []byte("outside sentinel"), 0600); err != nil {
				t.Fatal(err)
			}
			archive := testArchive(t, format, []testEntry{
				{"directory", ".", 0777, true},
				{"escape", "directory/../outside", 0777, true},
			})
			if err := Extract(archive, format, dest); err != nil {
				return
			}
			// Windows can normalize ".." before traversing the directory link.
			// Acceptance is safe only when the link cannot reach the outside file.
			if data, err := os.ReadFile(filepath.Join(dest, "escape")); !os.IsNotExist(err) {
				t.Fatalf("chain was not confined to its extraction root: data=%q, error=%v", data, err)
			}
		})
	}
}
