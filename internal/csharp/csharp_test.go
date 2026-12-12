package csharp

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func packageFile(t *testing.T, feed, filename, id, version string) {
	t.Helper()
	f, err := os.Create(filepath.Join(feed, filename))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create(id + ".nuspec")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(w, `<package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd"><metadata><id>%s</id><version>%s</version></metadata></package>`, id, version)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCopyPackagesValidatesIdentityNotJustFilename(t *testing.T) {
	for _, issue := range []string{"wrong-id", "wrong-version", "missing-annotations"} {
		t.Run(issue, func(t *testing.T) {
			feed := t.TempDir()
			id, version := ToolPackage, "1.0.0"
			if issue == "wrong-id" {
				id = "Unrelated.Tool"
			}
			if issue == "wrong-version" {
				version = "2.0.0"
			}
			packageFile(t, feed, ToolPackage+".1.0.0.nupkg", id, version)
			if issue != "missing-annotations" {
				packageFile(t, feed, AnnotationsPackage+".1.0.0.nupkg", AnnotationsPackage, "1.0.0")
			}
			if _, err := CopyPackages(feed, t.TempDir(), "1.0.0"); err == nil {
				t.Fatal("mismatched or missing package accepted")
			}
		})
	}
}

func TestCopyPackagesAcceptsCaseInsensitiveNuGetNames(t *testing.T) {
	feed, destination := t.TempDir(), t.TempDir()
	for _, id := range []string{ToolPackage, AnnotationsPackage} {
		packageFile(t, feed, strings.ToLower(id)+".1.0.0.nupkg", id, "1.0.0")
	}
	packages, err := CopyPackages(feed, destination, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packages {
		if _, err := os.Stat(filepath.Join(destination, p.Name)); err != nil {
			t.Fatal(err)
		}
	}
}
