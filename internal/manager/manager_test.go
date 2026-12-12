package manager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kapilash/palup/internal/catalog"
	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/sys"
)

type fakeProcess struct {
	t            *testing.T
	installs     atomic.Int32
	packs        atomic.Int32
	failPack     string
	sdkError     error
	failSetup    bool
	wrongNightly bool
	externalZ3   bool
	childError   error
	mu           sync.Mutex
	child        sys.Command
}

func (p *fakeProcess) run(ctx context.Context, c sys.Command) error {
	p.t.Helper()
	if c.Exe == "dotnet" {
		if len(c.Args) == 1 && c.Args[0] == "--list-sdks" {
			if p.sdkError != nil {
				return p.sdkError
			}
			fmt.Fprintln(c.Stdout, "10.0.100 [sdk]")
			return nil
		}
		if c.Args[0] == "pack" {
			p.packs.Add(1)
			var feed, version string
			id := csharp.ToolPackage
			overriddenID := false
			for i, arg := range c.Args {
				if arg == "-o" {
					feed = c.Args[i+1]
				}
				if strings.HasPrefix(arg, "-p:PackageId=") {
					id = strings.TrimPrefix(arg, "-p:PackageId=")
					overriddenID = true
				}
				if strings.HasPrefix(arg, "-p:PackageVersion=") {
					version = strings.TrimPrefix(arg, "-p:PackageVersion=")
				}
			}
			if id == p.failPack {
				return errors.New("package build failed")
			}
			project := filepath.Base(c.Args[1])
			if project == "Pal.Tool" && overriddenID {
				return errors.New("global PackageId overrides collide in referenced projects")
			}
			if _, err := os.Stat(filepath.Join(c.Dir, c.Args[1], project+".csproj")); err != nil {
				return fmt.Errorf("source project missing: %w", err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(c.Dir), "global.json")); err != nil {
				return fmt.Errorf("SDK selection missing: %w", err)
			}
			if err := os.MkdirAll(feed, 0700); err != nil {
				return err
			}
			writeFeedPackage(p.t, feed, id, version, "built")
			return nil
		}
		if c.Args[0] == "tool" {
			p.installs.Add(1)
			var tool string
			for i, arg := range c.Args {
				if arg == "--tool-path" {
					tool = c.Args[i+1]
				}
			}
			dll := filepath.Join(tool, ".store", "package", "tools", "net10.0", "any", "palcs.dll")
			if err := os.MkdirAll(filepath.Dir(dll), 0700); err != nil {
				return err
			}
			return os.WriteFile(dll, []byte("managed entry point"), 0600)
		}
		if _, err := os.Stat(c.Args[0]); err != nil {
			return fmt.Errorf("DLL was not relocated correctly: %w", err)
		}
		var fstar string
		for _, entry := range c.Env {
			if strings.HasPrefix(entry, "PALCS_FSTAR=") {
				fstar = strings.TrimPrefix(entry, "PALCS_FSTAR=")
			}
		}
		if !filepath.IsAbs(fstar) {
			return errors.New("managed F* environment missing")
		}
		if _, err := os.Stat(fstar); err != nil {
			return err
		}
		if len(c.Args) == 2 && c.Args[1] == "setup" {
			if p.failSetup {
				return errors.New("incompatible package")
			}
			return nil
		}
		p.mu.Lock()
		p.child = c
		p.mu.Unlock()
		return p.childError
	}
	if filepath.Base(c.Exe) == "fstar.exe" {
		if c.Args[0] == "--version" {
			if p.wrongNightly {
				fmt.Fprintln(c.Stdout, "F* nightly-wrong")
			} else {
				fmt.Fprintln(c.Stdout, "F* nightly-2026-12-10")
			}
		} else if c.Args[0] == "--locate_z3" {
			if p.externalZ3 {
				fmt.Fprintln(c.Stdout, filepath.Join(os.TempDir(), "external-z3"))
			} else {
				fmt.Fprintln(c.Stdout, filepath.Join(filepath.Dir(c.Exe), "z3"))
			}
		} else {
			return fmt.Errorf("unexpected F* command: %v", c.Args)
		}
		return nil
	}
	if filepath.Base(c.Exe) == "z3" {
		fmt.Fprintln(c.Stdout, "Z3 version 5.3.0")
		return nil
	}
	return fmt.Errorf("unexpected command: %s %v", c.Exe, c.Args)
}

func fixture(t *testing.T) (*Manager, *fakeProcess, *atomic.Int32) {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"fstar/bin/fstar.exe", "fstar/bin/z3", "fstar/lib/pulse.fst"} {
		body := "bundled " + name
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(archive.Bytes())
	requests := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Write(archive.Bytes())
	}))
	t.Cleanup(server.Close)
	p := &fakeProcess{t: t}
	m := New(t.TempDir(), io.Discard)
	m.Directory = t.TempDir()
	m.Execute = p.run
	m.Client = server.Client()
	m.Release.Platforms = map[string]catalog.Artifact{
		m.Platform: {URL: server.URL, SHA256: hex.EncodeToString(hash[:]), Format: "tar.gz"},
	}
	return m, p, requests
}

func writeFeed(t *testing.T, feed, version, suffix string) {
	t.Helper()
	for _, id := range []string{csharp.ToolPackage, csharp.AnnotationsPackage} {
		writeFeedPackage(t, feed, id, version, suffix)
	}
}

func writeFeedPackage(t *testing.T, feed, id, version, suffix string) {
	t.Helper()
	f, err := os.Create(filepath.Join(feed, id+"."+version+".nupkg"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create(id + ".nuspec")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(w, `<package><metadata><id>%s</id><version>%s</version><description>%s</description></metadata></package>`,
		id, version, suffix)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestInstallDoctorRunAndIdempotence(t *testing.T) {
	m, p, requests := fixture(t)
	feed := t.TempDir()
	writeFeed(t, feed, "0.0.0-local.1", "original")
	ctx := context.Background()
	root, err := m.Install(ctx, feed, "0.0.0-local.1")
	if err != nil {
		t.Fatal(err)
	}
	status, err := m.Doctor(ctx, "")
	if err != nil || status.Root != root {
		t.Fatalf("doctor: %+v, %v", status, err)
	}
	if _, err := m.Install(ctx, feed, "0.0.0-local.1"); err != nil {
		t.Fatal(err)
	}
	if p.installs.Load() != 1 || requests.Load() != 1 {
		t.Fatal("idempotent install repeated provisioning")
	}
	p.childError = errors.New("proof failure")
	err = m.Run(ctx, "", []string{"verify", "Identity.cs"}, strings.NewReader("input"), io.Discard, io.Discard)
	if !errors.Is(err, p.childError) {
		t.Fatalf("child failure lost: %v", err)
	}
	if p.child.Dir != "" || strings.Join(p.child.Args[1:], " ") != "verify Identity.cs" || p.child.Stdin == nil {
		t.Fatalf("child cwd, arguments or input changed: %+v", p.child)
	}
}

func TestInstallRejectsChangedPackages(t *testing.T) {
	m, _, _ := fixture(t)
	feed := t.TempDir()
	writeFeed(t, feed, "1.0.0", "original")
	ctx := context.Background()
	root, err := m.Install(ctx, feed, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, "install.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFeed(t, feed, "1.0.0", "rebuilt")
	if _, err := m.Install(ctx, feed, "1.0.0"); err == nil || !strings.Contains(err.Error(), "different packages") {
		t.Fatalf("mutable version accepted: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(root, "install.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("existing installation was modified")
	}
}

func TestFailedInstallDoesNotPublishOrReplace(t *testing.T) {
	m, p, requests := fixture(t)
	feed := t.TempDir()
	writeFeed(t, feed, "1.0.0", "first")
	writeFeed(t, feed, "2.0.0", "second")
	ctx := context.Background()
	if _, err := m.Install(ctx, feed, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	p.failSetup = true
	if _, err := m.Install(ctx, feed, "2.0.0"); err == nil {
		t.Fatal("incompatible package installed")
	}
	if _, err := os.Stat(m.installDir("2.0.0")); !os.IsNotExist(err) {
		t.Fatal("failed installation published")
	}
	p.failSetup = false
	status, err := m.Doctor(ctx, "")
	if err != nil || status.Version != "1.0.0" {
		t.Fatalf("previous installation lost: %+v %v", status, err)
	}
	if requests.Load() != 1 {
		t.Fatal("identical F* dependency was downloaded again")
	}
}

func TestDoctorDetectsDamagedTool(t *testing.T) {
	m, _, _ := fixture(t)
	feed := t.TempDir()
	writeFeed(t, feed, "1.0.0", "")
	ctx := context.Background()
	root, err := m.Install(ctx, feed, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	var i installation
	if err := readJSON(filepath.Join(root, "install.json"), &i); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, i.ToolDLL), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Doctor(ctx, "1.0.0"); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("damaged tool accepted: %v", err)
	}
}

func TestMultipleVersionsRequireSelection(t *testing.T) {
	m, _, requests := fixture(t)
	feed := t.TempDir()
	ctx := context.Background()
	for _, version := range []string{"1.0.0", "2.0.0"} {
		writeFeed(t, feed, version, "")
		if _, err := m.Install(ctx, feed, version); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Doctor(ctx, ""); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("silently selected a version: %v", err)
	}
	if status, err := m.Doctor(ctx, "1.0.0"); err != nil || status.Version != "1.0.0" {
		t.Fatalf("explicit version: %+v %v", status, err)
	}
	if requests.Load() != 1 {
		t.Fatal("shared dependency downloaded twice")
	}
}

func TestRefusesWrongToolchainBeforePublication(t *testing.T) {
	for _, reason := range []string{"nightly", "external-solver", "digest"} {
		t.Run(reason, func(t *testing.T) {
			m, p, _ := fixture(t)
			p.wrongNightly = reason == "nightly"
			p.externalZ3 = reason == "external-solver"
			if reason == "digest" {
				a := m.Release.Platforms[m.Platform]
				a.SHA256 = strings.Repeat("0", 64)
				m.Release.Platforms[m.Platform] = a
			}
			feed := t.TempDir()
			writeFeed(t, feed, "1.0.0", "")
			if _, err := m.Install(context.Background(), feed, "1.0.0"); err == nil {
				t.Fatal("invalid toolchain accepted")
			}
			if p.installs.Load() != 0 {
				t.Fatal("tool installed before dependency validation")
			}
			if _, err := os.Stat(m.installDir("1.0.0")); !os.IsNotExist(err) {
				t.Fatal("invalid installation published")
			}
		})
	}
}

func TestConcurrentInstall(t *testing.T) {
	m, _, _ := fixture(t)
	feed := t.TempDir()
	writeFeed(t, feed, "1.0.0", "")
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := m.Install(context.Background(), feed, "1.0.0")
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Doctor(context.Background(), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(m.installDir("1.0.0")))
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging directories left behind: %v %v", entries, err)
	}
}

func TestRejectsVersionPathsBeforeFilesystemChanges(t *testing.T) {
	m, p, requests := fixture(t)
	for _, version := range []string{"../../other", "*", "1.0", "1.0.0/next", "1.0.0+metadata"} {
		if _, err := m.Install(context.Background(), t.TempDir(), version); err == nil {
			t.Fatalf("invalid version %q accepted", version)
		}
	}
	if p.installs.Load() != 0 || requests.Load() != 0 {
		t.Fatal("invalid version caused provisioning")
	}
	entries, err := os.ReadDir(m.Home)
	if err != nil || len(entries) != 0 {
		t.Fatal("invalid version modified installation root")
	}
}
