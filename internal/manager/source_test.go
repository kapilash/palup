package manager

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func sourceFixture(t *testing.T) (*Manager, *fakeProcess, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	m, p, fstarRequests := fixture(t)
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{"comment": m.Release.CSharp.Commit},
	}); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"Pal.Tool", "Pal.Annotations"} {
		name := "pal-csharp-" + m.Release.CSharp.Commit + "/src/" + project + "/" + project + ".csproj"
		body := "<Project/>"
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
	hash := sha256.Sum256(archive.Bytes())
	requests := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Write(archive.Bytes())
	}))
	t.Cleanup(server.Close)
	m.Release.CSharp.Artifact.URL = server.URL
	m.Release.CSharp.Artifact.SHA256 = hex.EncodeToString(hash[:])
	return m, p, requests, fstarRequests
}

func TestAutomaticInstallBuildsPackagesAndReusesInstallation(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	ctx := context.Background()
	root, err := m.Install(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	status, err := m.Doctor(ctx, "")
	if err != nil || status.Root != root || status.Version != m.Release.CSharp.Version {
		t.Fatalf("doctor after automatic install: %+v %v", status, err)
	}
	if p.packs.Load() != 2 || p.installs.Load() != 1 || sourceRequests.Load() != 1 || fstarRequests.Load() != 1 {
		t.Fatal("automatic install did not build both packages and provision the toolchain")
	}
	if err := os.RemoveAll(m.feedDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if p.packs.Load() != 2 || p.installs.Load() != 1 || sourceRequests.Load() != 1 || fstarRequests.Load() != 1 {
		t.Fatal("reinstall downloaded or built an already-installed source release")
	}
}

func TestAutomaticReinstallUsesCachedPackages(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	ctx := context.Background()
	root, err := m.Install(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, "", m.Release.CSharp.Version); err != nil {
		t.Fatal(err)
	}
	if p.packs.Load() != 2 || p.installs.Load() != 2 || sourceRequests.Load() != 1 || fstarRequests.Load() != 1 {
		t.Fatal("cached packages or shared F* dependency were not reused")
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	packageFile := filepath.Join(m.feedDir(), "packages", csharp.ToolPackage+"."+m.Release.CSharp.Version+".nupkg")
	if err := os.WriteFile(packageFile, []byte("damaged cache"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(ctx, "", ""); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("corrupted package cache accepted: %v", err)
	}
}

func TestFailedAutomaticBuildDoesNotPublishPackages(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	p.failPack = csharp.AnnotationsPackage
	ctx := context.Background()
	if _, err := m.Install(ctx, "", ""); err == nil {
		t.Fatal("partial package build accepted")
	}
	for _, target := range []string{m.feedDir(), m.installDir(m.Release.CSharp.Version)} {
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("partial build published at %s: %v", target, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(m.feedDir()))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed build left a staging directory: %v %v", entries, err)
	}
	if fstarRequests.Load() != 0 || p.installs.Load() != 0 {
		t.Fatal("failed package build continued into toolchain installation")
	}
	p.failPack = ""
	if _, err := m.Install(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if sourceRequests.Load() != 1 {
		t.Fatal("retry did not reuse the checksummed source archive")
	}
}

func TestSourceHashCheckedBeforeBuild(t *testing.T) {
	m, p, _, fstarRequests := sourceFixture(t)
	m.Release.CSharp.Artifact.SHA256 = strings.Repeat("0", 64)
	if _, err := m.Install(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("source with wrong checksum accepted: %v", err)
	}
	if p.packs.Load() != 0 || p.installs.Load() != 0 || fstarRequests.Load() != 0 {
		t.Fatal("unverified source was built")
	}
}

func TestMissingSDKStopsBootstrapWithInstallationLink(t *testing.T) {
	m, p, sourceRequests, fstarRequests := sourceFixture(t)
	p.sdkError = errors.New("dotnet not found")
	if _, err := m.Install(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), csharp.SDKDownloadURL) {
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
	for _, args := range []struct{ feed, version string }{
		{"", "9.0.0"}, {t.TempDir(), ""},
	} {
		if _, err := m.Install(context.Background(), args.feed, args.version); err == nil {
			t.Fatalf("invalid source/feed options accepted: %+v", args)
		}
	}
	if p.packs.Load() != 0 || p.installs.Load() != 0 || sourceRequests.Load() != 0 || fstarRequests.Load() != 0 {
		t.Fatal("invalid options caused provisioning")
	}
}
