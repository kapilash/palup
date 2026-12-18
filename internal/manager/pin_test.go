package manager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/project"
)

func writeProjectPin(t *testing.T, m *Manager, version string) string {
	t.Helper()
	return writeProjectPinWithFStar(t, m, version, testNightly, testSolver)
}

func writeProjectPinWithFStar(t *testing.T, m *Manager, version, nightly, solver string) string {
	t.Helper()
	data, err := (project.Config{}).WithCSharp(project.Toolchain{
		Version: version, FStar: nightly, Z3: solver,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.Directory, project.PinFile)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProjectPinSelectsInstalledVersionAndRejectsOverrides(t *testing.T) {
	m, p, _ := fixture(t)
	ctx := context.Background()
	feed := t.TempDir()
	for _, version := range []string{"1.2.3", "2.3.4"} {
		writeFeed(t, feed, version, "original")
		if _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: version}); err != nil {
			t.Fatal(err)
		}
	}
	writeProjectPin(t, m, "1.2.3")
	if s, err := m.Doctor(ctx, ""); err != nil || s.Version != "1.2.3" {
		t.Fatalf("doctor did not select pinned version: %+v %v", s, err)
	}
	if err := m.Run(ctx, "", []string{"verify", "Identity.cs"}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.child.Args[0], m.installDir("1.2.3")+string(filepath.Separator)) {
		t.Fatalf("run selected another version: %v", p.child.Args)
	}
	if pin, err := m.InstallPlan(InstallOptions{Feed: feed}); err != nil || pin.Version != "1.2.3" {
		t.Fatalf("install ignored pin: %+v %v", pin, err)
	}
	if _, err := m.Install(ctx, InstallOptions{Feed: feed}); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []func() error{
		func() error { _, err := m.Install(ctx, InstallOptions{Feed: feed, Version: "2.3.4"}); return err },
		func() error { _, err := m.Doctor(ctx, "2.3.4"); return err },
		func() error { return m.Run(ctx, "2.3.4", []string{"setup"}, nil, nil, nil) },
	} {
		if err := operation(); err == nil || !strings.Contains(err.Error(), "pins C# 1.2.3") {
			t.Fatalf("explicit version bypassed pin: %v", err)
		}
	}
	writeProjectPin(t, m, "3.4.5")
	if _, err := m.Doctor(ctx, ""); err == nil || !strings.Contains(err.Error(), "3.4.5 is not installed") {
		t.Fatalf("missing pinned installation fell back: %v", err)
	}
	if _, err := m.InstallPlan(InstallOptions{}); err == nil || !strings.Contains(err.Error(), "use --feed") {
		t.Fatalf("unavailable source version fell back: %v", err)
	}
}

func TestProjectPinRejectsInvalidToolchainFormat(t *testing.T) {
	m, _, _ := fixture(t)
	writeProjectPinWithFStar(t, m, testVersion, "nightly-unsupported", testSolver)
	if _, err := m.InstallPlan(InstallOptions{}); err == nil || !strings.Contains(err.Error(), "unsupported F* version") {
		t.Fatalf("unsupported project toolchain was ignored: %v", err)
	}
}
