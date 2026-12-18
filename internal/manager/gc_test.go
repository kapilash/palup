package manager

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/fstar"
)

func TestMultiNightlyListUninstallAndGC(t *testing.T) {
	p := &fakeProcess{t: t}
	m := New(t.TempDir(), io.Discard)
	m.Directory = t.TempDir()
	m.Platform = "linux/amd64"
	m.Execute = p.run

	fs := newFakeFStarServer(t, m.Platform, "nightly-2026-12-10", "nightly-2026-12-16")
	m.Client = fs.server.Client()
	m.FStar = fstar.Resolver{Client: fs.server.Client(), APIBase: fs.server.URL}

	oldCommit := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	newCommit := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	srcServer, _ := newFakeSourceServer(t,
		fakeCSharpTag{tag: "olympus/nightly-2026-12-10", commit: oldCommit, fstarDate: "2026-12-10"},
		fakeCSharpTag{tag: "olympus/nightly-2026-12-18", commit: newCommit, fstarDate: "2026-12-16"},
	)
	m.CSharpSrc = csharp.SourceResolver{
		Client:       srcServer.Client(),
		APIBase:      srcServer.URL,
		CodeloadBase: srcServer.URL,
	}

	ctx := context.Background()
	// Install older pinned nightly first, then latest nightly.
	oldRes, err := m.Install(ctx, InstallOptions{Version: "0.0.0-nightly.20261210"})
	if err != nil {
		t.Fatal(err)
	}
	if oldRes.Nightly != "nightly-2026-12-10" {
		t.Fatalf("expected nightly-2026-12-10, got %s", oldRes.Nightly)
	}
	newRes, err := m.Install(ctx, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if newRes.Version != "0.0.0-nightly.20261218" || newRes.Nightly != "nightly-2026-12-16" {
		t.Fatalf("unexpected latest install: %+v", newRes)
	}

	// Create a nuget cache sentinel to confirm GC never deletes cache/nuget.
	nugetSentinel := filepath.Join(m.Home, "cache", "nuget", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(nugetSentinel), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nugetSentinel, []byte("nuget cache"), 0600); err != nil {
		t.Fatal(err)
	}

	// List should show both tools and both F* toolchains in use.
	listed, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 2 || len(listed.Toolchains) != 2 {
		t.Fatalf("unexpected list: %+v", listed)
	}
	for _, tc := range listed.Toolchains {
		if !tc.Referenced {
			t.Fatalf("expected toolchain %s to be referenced", tc.Nightly)
		}
	}

	// Uninstall older pal-csharp version (without --gc yet).
	unres, err := m.Uninstall("0.0.0-nightly.20261210", false, false)
	if err != nil || len(unres.Removed) != 1 || unres.Removed[0] != "0.0.0-nightly.20261210" {
		t.Fatalf("unexpected uninstall result: %+v %v", unres, err)
	}

	// List should now mark nightly-2026-12-10 as unreferenced.
	listed, err = m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 1 || listed.Tools[0].Version != "0.0.0-nightly.20261218" {
		t.Fatalf("unexpected tools after uninstall: %+v", listed.Tools)
	}
	unreferenced := 0
	for _, tc := range listed.Toolchains {
		if tc.Nightly == "nightly-2026-12-10" && !tc.Referenced {
			unreferenced++
		}
	}
	if unreferenced != 1 {
		t.Fatalf("expected nightly-2026-12-10 to be unreferenced: %+v", listed.Toolchains)
	}

	// Dry-run GC should report items without deleting them.
	dry, err := m.GC(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.Removed) == 0 || dry.BytesReclaimed == 0 {
		t.Fatalf("dry-run GC found nothing to remove: %+v", dry)
	}
	if _, err := os.Stat(filepath.Join(m.Home, "toolchains", "nightly-2026-12-10")); err != nil {
		t.Fatalf("dry-run GC deleted toolchain: %v", err)
	}

	// Real GC should remove unreferenced toolchain, feed, and cache entries.
	realGC, err := m.GC(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(realGC.Removed) != len(dry.Removed) || realGC.BytesReclaimed != dry.BytesReclaimed {
		t.Fatalf("real GC differed from dry-run: real=%+v dry=%+v", realGC, dry)
	}
	if _, err := os.Stat(filepath.Join(m.Home, "toolchains", "nightly-2026-12-10")); !os.IsNotExist(err) {
		t.Fatalf("unreferenced toolchain was not removed: %v", err)
	}
	if _, err := os.Stat(nugetSentinel); err != nil {
		t.Fatalf("GC removed cache/nuget: %v", err)
	}

	// Remaining installation must still pass Doctor cleanly.
	status, err := m.Doctor(ctx, "")
	if err != nil || status.Version != "0.0.0-nightly.20261218" || status.Nightly != "nightly-2026-12-16" {
		t.Fatalf("doctor failed after GC: %+v %v", status, err)
	}
}

func TestInstallFStarOverrideAndInlineGC(t *testing.T) {
	p := &fakeProcess{t: t}
	m := New(t.TempDir(), io.Discard)
	m.Directory = t.TempDir()
	m.Platform = "linux/amd64"
	m.Execute = p.run

	fs := newFakeFStarServer(t, m.Platform, "nightly-2026-12-10", "nightly-2026-12-18")
	m.Client = fs.server.Client()
	m.FStar = fstar.Resolver{Client: fs.server.Client(), APIBase: fs.server.URL}

	// Leave an orphan toolchain directory behind before installing with GC: true.
	orphan := filepath.Join(m.Home, "toolchains", "nightly-2026-01-01", "linux-amd64-"+string(make([]byte, 0))+"0000000000000000000000000000000000000000000000000000000000000000")
	if err := os.MkdirAll(orphan, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "dummy"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}

	feed := t.TempDir()
	writeFeed(t, feed, "1.0.0", "local")
	res, err := m.Install(context.Background(), InstallOptions{
		Feed:    feed,
		Version: "1.0.0",
		FStar:   "nightly-2026-12-10",
		GC:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Nightly != "nightly-2026-12-10" {
		t.Fatalf("expected --fstar override nightly-2026-12-10, got %s", res.Nightly)
	}
	if res.GC == nil || len(res.GC.Removed) == 0 {
		t.Fatalf("expected inline --gc to remove orphan toolchain: %+v", res.GC)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan toolchain still exists after --gc")
	}
}
