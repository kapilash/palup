package sys

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type testEntry struct {
	name string
	body string
	mode fs.FileMode
	link bool
}

func testArchive(t *testing.T, format string, entries []testEntry) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "bundle")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	if format == "tar.gz" {
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, e := range entries {
			h := &tar.Header{Name: e.name, Mode: int64(e.mode.Perm()), Size: int64(len(e.body))}
			if e.link {
				h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.body, 0
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if !e.link {
				if _, err := tw.Write([]byte(e.body)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		zw := zip.NewWriter(f)
		for _, e := range entries {
			h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
			mode := e.mode
			if e.link {
				mode |= fs.ModeSymlink
			}
			h.SetMode(mode)
			w, err := zw.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestExtractBundles(t *testing.T) {
	for _, format := range []string{"tar.gz", "zip"} {
		t.Run(format, func(t *testing.T) {
			dest := t.TempDir()
			archive := testArchive(t, format, []testEntry{
				{"fstar/bin/fstar.exe", "executable", 0755, false},
				{"fstar/lib/pulse.fst", "library", 0644, false},
			})
			if err := Extract(archive, format, dest); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dest, "fstar", "lib", "pulse.fst"))
			if err != nil || string(got) != "library" {
				t.Fatalf("library: %q, %v", got, err)
			}
			info, err := os.Stat(filepath.Join(dest, "fstar", "bin", "fstar.exe"))
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
				t.Fatal("executable bit lost")
			}
		})
	}
}

func TestExtractRejectsEscapesAndOverwrites(t *testing.T) {
	cases := map[string][]testEntry{
		"parent":    {{"../outside", "bad", 0644, false}},
		"absolute":  {{"/outside", "bad", 0644, false}},
		"drive":     {{"C:/outside", "bad", 0644, false}},
		"backslash": {{`..\outside`, "bad", 0644, false}},
		"link":      {{"fstar/link", "../../outside", 0777, true}},
		"link-abs":  {{"fstar/link", "/outside", 0777, true}},
		"overwrite": {{"file", "first", 0644, false}, {"file", "second", 0644, false}},
		"file-dir":  {{"file", "first", 0644, false}, {"file/child", "bad", 0644, false}},
		"link-chain": {
			{"directory", ".", 0777, true},
			{"escape", "directory/../outside", 0777, true},
		},
	}
	for _, format := range []string{"tar.gz", "zip"} {
		for name, entries := range cases {
			t.Run(format+"/"+name, func(t *testing.T) {
				parent := t.TempDir()
				dest := filepath.Join(parent, "extract")
				if err := os.Mkdir(dest, 0700); err != nil {
					t.Fatal(err)
				}
				if err := Extract(testArchive(t, format, entries), format, dest); err == nil {
					t.Fatal("unsafe archive accepted")
				}
				if _, err := os.Stat(filepath.Join(parent, "outside")); !os.IsNotExist(err) {
					t.Fatalf("archive escaped extraction root: %v", err)
				}
			})
		}
	}
}

func TestExtractRelativeLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating Unix bundle symlinks requires Windows developer privileges")
	}
	for _, format := range []string{"tar.gz", "zip"} {
		t.Run(format, func(t *testing.T) {
			dest := t.TempDir()
			archive := testArchive(t, format, []testEntry{
				{"fstar/bin/alias", "../lib/program", 0777, true},
				{"fstar/lib/program", "target", 0755, false},
			})
			if err := Extract(archive, format, dest); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dest, "fstar", "bin", "alias"))
			if err != nil || string(got) != "target" {
				t.Fatalf("relative link: %q, %v", got, err)
			}
		})
	}
}

func TestExtractRejectsPreexistingEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privileges")
	}
	dest, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dest, "fstar")); err != nil {
		t.Fatal(err)
	}
	archive := testArchive(t, "tar.gz", []testEntry{{"fstar/outside", "bad", 0644, false}})
	err := Extract(archive, "tar.gz", dest)
	if err == nil {
		t.Fatalf("preexisting symlink escape: %v", err)
	}
}
