package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kapilash/palup/internal/csharp"
)

const (
	testTag     = "olympus/nightly-2026-12-18"
	testVersion = "0.0.0-nightly.20261218"
	testCommit  = "108e16e03cb8cb3af7d5496aa30745f6758d0678"
)

func makeSourceArchive(t *testing.T, commit, fstarDate string) []byte {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{"comment": commit},
	}); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"pal-csharp-" + commit + "/src/Pal.Tool/Pal.Tool.csproj":               "<Project/>",
		"pal-csharp-" + commit + "/src/Pal.Annotations/Pal.Annotations.csproj": "<Project/>",
		"pal-csharp-" + commit + "/tools/fstar-version.txt":                    fstarDate + "\n",
	}
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(body))}); err != nil {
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
	return archive.Bytes()
}

type fakeCSharpTag struct {
	tag       string
	commit    string
	fstarDate string
	archive   []byte
}

func newFakeSourceServer(t *testing.T, tags ...fakeCSharpTag) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	for i := range tags {
		tags[i].archive = makeSourceArchive(t, tags[i].commit, tags[i].fstarDate)
	}
	downloads := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/FStarLang/pal-csharp/git/matching-refs/tags/olympus/nightly-":
			var refs []map[string]any
			for _, tg := range tags {
				refs = append(refs, map[string]any{
					"ref":    "refs/tags/" + tg.tag,
					"object": map[string]any{"type": "commit", "sha": tg.commit},
				})
			}
			json.NewEncoder(w).Encode(refs)
		case strings.HasPrefix(r.URL.Path, "/repos/FStarLang/pal-csharp/git/ref/tags/"):
			want := strings.TrimPrefix(r.URL.Path, "/repos/FStarLang/pal-csharp/git/ref/tags/")
			for _, tg := range tags {
				if tg.tag == want {
					json.NewEncoder(w).Encode(map[string]any{
						"ref":    "refs/tags/" + tg.tag,
						"object": map[string]any{"type": "commit", "sha": tg.commit},
					})
					return
				}
			}
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/FStarLang/pal-csharp/tar.gz/"):
			commit := strings.TrimPrefix(r.URL.Path, "/FStarLang/pal-csharp/tar.gz/")
			for _, tg := range tags {
				if tg.commit == commit {
					downloads.Add(1)
					w.Write(tg.archive)
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, downloads
}

func sourceFixture(t *testing.T) (*Manager, *fakeProcess, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	m, p, fstarRequests := fixture(t)
	server, sourceRequests := newFakeSourceServer(t, fakeCSharpTag{
		tag:       testTag,
		commit:    testCommit,
		fstarDate: "2026-12-16",
	})
	m.CSharpSrc = csharp.SourceResolver{
		Client:       server.Client(),
		APIBase:      server.URL,
		CodeloadBase: server.URL,
	}
	return m, p, sourceRequests, fstarRequests
}

func TestAutomaticInstallBuildsPackagesAndReusesInstallation(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	ctx := context.Background()
	res, err := m.Install(ctx, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	status, err := m.Doctor(ctx, "")
	if err != nil || status.Root != res.Root || status.Version != testVersion || status.Nightly != testNightly {
		t.Fatalf("doctor after automatic install: %+v %v", status, err)
	}
	if p.packs.Load() != 2 || p.installs.Load() != 1 || sourceRequests.Load() != 1 || fstarRequests.Load() != 1 {
		t.Fatal("automatic install did not build both packages and provision the toolchain")
	}
	if err := os.RemoveAll(m.feedDir(testVersion, testCommit)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if p.packs.Load() != 2 || p.installs.Load() != 1 || sourceRequests.Load() != 1 || fstarRequests.Load() != 1 {
		t.Fatal("reinstall downloaded or built an already-installed source release")
	}
}

func TestAutomaticReinstallUsesCachedPackages(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	ctx := context.Background()
	res, err := m.Install(ctx, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(res.Root); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, InstallOptions{Version: testVersion}); err != nil {
		t.Fatal(err)
	}
	if p.packs.Load() != 2 || p.installs.Load() != 2 || sourceRequests.Load() != 1 || fstarRequests.Load() != 1 {
		t.Fatal("cached packages or shared F* dependency were not reused")
	}
	if err := os.RemoveAll(res.Root); err != nil {
		t.Fatal(err)
	}
	packageFile := filepath.Join(m.feedDir(testVersion, testCommit), "packages", csharp.ToolPackage+"."+testVersion+".nupkg")
	if err := os.WriteFile(packageFile, []byte("damaged cache"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, InstallOptions{}); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("corrupted package cache accepted: %v", err)
	}
}

func TestFailedAutomaticBuildDoesNotPublishPackages(t *testing.T) {
	m, p, _, fstarRequests := sourceFixture(t)
	p.failPack = csharp.AnnotationsPackage
	ctx := context.Background()
	if _, err := m.Install(ctx, InstallOptions{}); err == nil {
		t.Fatal("partial package build accepted")
	}
	for _, target := range []string{m.feedDir(testVersion, testCommit), m.installDir(testVersion)} {
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("partial build published at %s: %v", target, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(m.feedDir(testVersion, testCommit)))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed build left a staging directory: %v %v", entries, err)
	}
	if fstarRequests.Load() != 0 || p.installs.Load() != 0 {
		t.Fatal("failed package build continued into toolchain installation")
	}
	p.failPack = ""
	if _, err := m.Install(ctx, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestMissingSDKStopsBootstrapWithInstallationLink(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	p.sdkError = errors.New("dotnet not found")
	if _, err := m.Install(context.Background(), InstallOptions{}); err == nil || !strings.Contains(err.Error(), csharp.SDKDownloadURL) {
		t.Fatalf("missing SDK guidance: %v", err)
	}
	if sourceRequests.Load() != 0 || fstarRequests.Load() != 0 || p.packs.Load() != 0 {
		t.Fatal("download or build started without the required SDK")
	}
	entries, err := os.ReadDir(m.Home)
	if err != nil || len(entries) != 0 {
		t.Fatal("missing SDK changed installation state")
	}
}

func TestInstallOptionsDoNotGuessVersions(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	for _, opts := range []InstallOptions{
		{Version: "9.0.0"},
		{Feed: t.TempDir()},
	} {
		if _, err := m.Install(context.Background(), opts); err == nil {
			t.Fatalf("invalid source/feed options accepted: %+v", opts)
		}
	}
	if p.packs.Load() != 0 || p.installs.Load() != 0 || sourceRequests.Load() != 0 || fstarRequests.Load() != 0 {
		t.Fatal("invalid options caused provisioning")
	}
}
