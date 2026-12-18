package manager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/fstar"
	"github.com/kapilash/palup/internal/sys"
)

const (
	testNightly = "nightly-2026-12-16"
	testSolver  = "5.3.0"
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
		var fstarExe string
		for _, entry := range c.Env {
			if strings.HasPrefix(entry, "PALCS_FSTAR=") {
				fstarExe = strings.TrimPrefix(entry, "PALCS_FSTAR=")
			}
		}
		if !filepath.IsAbs(fstarExe) {
			return errors.New("managed F* environment missing")
		}
		if _, err := os.Stat(fstarExe); err != nil {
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
				// Read the tag embedded in the fake fstar.exe file so multi-nightly tests work seamlessly.
				data, err := os.ReadFile(c.Exe)
				if err == nil && strings.HasPrefix(string(data), "F* ") {
					fmt.Fprintln(c.Stdout, strings.TrimSpace(string(data)))
				} else {
					fmt.Fprintln(c.Stdout, "F* "+testNightly)
				}
			}
		} else if c.Args[0] == "--help" {
			fmt.Fprintf(c.Stdout, "--z3version <version>\n    Set the version of Z3 that is to be used. Default: %s\n", testSolver)
		} else if c.Args[0] == "--locate_z3" {
			if len(c.Args) != 2 {
				return fmt.Errorf("last option 'locate_z3' takes an argument but has none")
			}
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
		fmt.Fprintln(c.Stdout, "Z3 version "+testSolver)
		return nil
	}
	return fmt.Errorf("unexpected command: %s %v", c.Exe, c.Args)
}

func makeFStarArchive(t *testing.T, tag string) ([]byte, string) {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"fstar/bin/fstar.exe": "F* " + tag,
		"fstar/bin/z3":        "bundled z3 for " + tag,
		"fstar/lib/pulse.fst": "bundled pulse for " + tag,
	}
	for _, name := range []string{"fstar/bin/fstar.exe", "fstar/bin/z3", "fstar/lib/pulse.fst"} {
		body := files[name]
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
	return archive.Bytes(), hex.EncodeToString(hash[:])
}

type fakeFStarServer struct {
	server       *httptest.Server
	downloads    *atomic.Int32
	latestTag    string
	releases     map[string]struct{ data []byte; sha string }
	corruptHash  bool
	platformName string
}

func newFakeFStarServer(t *testing.T, platform string, tags ...string) *fakeFStarServer {
	t.Helper()
	assetName, _, err := fstar.AssetForPlatform(platform)
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeFStarServer{
		downloads:    &atomic.Int32{},
		releases:     map[string]struct{ data []byte; sha string }{},
		platformName: assetName,
	}
	for _, tag := range tags {
		data, sha := makeFStarArchive(t, tag)
		fs.releases[tag] = struct{ data []byte; sha string }{data, sha}
		fs.latestTag = tag
	}
	fs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/FStarLang/FStar-nightly/releases/latest":
			fs.writeRelease(w, fs.latestTag)
		case strings.HasPrefix(r.URL.Path, "/repos/FStarLang/FStar-nightly/releases/tags/"):
			tag := strings.TrimPrefix(r.URL.Path, "/repos/FStarLang/FStar-nightly/releases/tags/")
			fs.writeRelease(w, tag)
		case strings.HasPrefix(r.URL.Path, "/download/"):
			tag := strings.TrimPrefix(r.URL.Path, "/download/")
			rel, ok := fs.releases[tag]
			if !ok {
				http.NotFound(w, r)
				return
			}
			fs.downloads.Add(1)
			w.Write(rel.data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fs.server.Close)
	return fs
}

func (fs *fakeFStarServer) writeRelease(w http.ResponseWriter, tag string) {
	rel, ok := fs.releases[tag]
	if !ok {
		http.NotFound(w, nil)
		return
	}
	sha := rel.sha
	if fs.corruptHash {
		sha = strings.Repeat("0", 64)
	}
	json.NewEncoder(w).Encode(map[string]any{
		"tag_name": tag,
		"assets": []map[string]any{
			{
				"name":                 fs.platformName,
				"browser_download_url": fs.server.URL + "/download/" + tag,
				"digest":               "sha256:" + sha,
			},
		},
	})
}

func fixture(t *testing.T) (*Manager, *fakeProcess, *atomic.Int32) {
	t.Helper()
	p := &fakeProcess{t: t}
	m := New(t.TempDir(), io.Discard)
	m.Directory = t.TempDir()
	m.Platform = "linux/amd64"
	m.Execute = p.run
	fs := newFakeFStarServer(t, m.Platform, testNightly)
	m.Client = fs.server.Client()
	m.FStar = fstar.Resolver{Client: fs.server.Client(), APIBase: fs.server.URL}
	return m, p, fs.downloads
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
	res, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "0.0.0-local.1"})
	if err != nil {
		t.Fatal(err)
	}
	status, err := m.Doctor(ctx, "")
	if err != nil || status.Root != res.Root || status.Nightly != testNightly || status.Solver != testSolver {
		t.Fatalf("doctor: %+v, %v", status, err)
	}
	if _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "0.0.0-local.1"}); err != nil {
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
	res, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(res.Root, "install.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFeed(t, feed, "1.0.0", "rebuilt")
	if _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "1.0.0"}); err == nil || !strings.Contains(err.Error(), "different packages") {
		t.Fatalf("mutable version accepted: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(res.Root, "install.json"))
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
	if _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	p.failSetup = true
	if _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "2.0.0"}); err == nil {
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
	res, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	var i installation
	if err := readJSON(filepath.Join(res.Root, "install.json"), &i); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res.Root, i.ToolDLL), []byte("modified"), 0600); err != nil {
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
		if _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: version}); err != nil {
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
			p := &fakeProcess{t: t}
			m := New(t.TempDir(), io.Discard)
			m.Directory = t.TempDir()
			m.Platform = "linux/amd64"
			m.Execute = p.run
			fs := newFakeFStarServer(t, m.Platform, testNightly)
			fs.corruptHash = reason == "digest"
			m.Client = fs.server.Client()
			m.FStar = fstar.Resolver{Client: fs.server.Client(), APIBase: fs.server.URL}
			p.wrongNightly = reason == "nightly"
			p.externalZ3 = reason == "external-solver"

			feed := t.TempDir()
			writeFeed(t, feed, "1.0.0", "")
			if _, err := m.Install(context.Background(), InstallOptions{Feed: feed, Version: "1.0.0"}); err == nil {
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
			_, err := m.Install(context.Background(), InstallOptions{Feed: feed, Version: "1.0.0"})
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
		if _, err := m.Install(context.Background(), InstallOptions{Feed: t.TempDir(), Version: version}); err == nil {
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
