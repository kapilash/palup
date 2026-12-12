package manager

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kapilash/palup/internal/catalog"
	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/sys"
)

func (m *Manager) InstallVersion(feed, version string) (string, error) {
	var err error
	version, err = m.projectVersion(version)
	if err != nil {
		return "", err
	}
	if feed != "" {
		if version == "" {
			return "", fmt.Errorf("--feed requires an explicit --version or a project pin")
		}
	} else {
		pinned := m.Release.CSharp.Version
		if version == "" {
			version = pinned
		} else if version != pinned {
			return "", fmt.Errorf("automatic source installation provides %s; use --feed DIR --version VERSION for other packages", pinned)
		}
	}
	return version, catalog.ValidateVersion(version)
}

func (m *Manager) feedDir() string {
	source := m.Release.CSharp
	return filepath.Join(m.Home, "feeds", "csharp", m.platformDir(), source.Version+"-"+source.Artifact.SHA256)
}

func (m *Manager) checkFeed(root string) error {
	var f cachedFeed
	if err := readJSON(filepath.Join(root, "feed.json"), &f); err != nil {
		return err
	}
	source := m.Release.CSharp
	if f.Schema != 1 || f.Version != source.Version || f.SourceHash != source.Artifact.SHA256 {
		return fmt.Errorf("invalid cached C# feed metadata")
	}
	if err := validatePackages(f.Packages, f.Version); err != nil {
		return err
	}
	for _, p := range f.Packages {
		if err := sys.CheckHash(filepath.Join(root, "packages", p.Name), p.SHA256); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) prepareFeed(ctx context.Context) (string, error) {
	target := m.feedDir()
	if _, err := os.Stat(target); err == nil {
		if err := m.checkFeed(target); err != nil {
			return "", fmt.Errorf("cached C# packages are invalid (not overwritten): %w", err)
		}
		return filepath.Join(target, "packages"), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	source := m.Release.CSharp
	fmt.Fprintf(m.Log, "palup: downloading C# source %s\n", source.Commit)
	archive, err := sys.Download(ctx, m.Client, filepath.Join(m.Home, "cache"), source.Artifact.URL, source.Artifact.SHA256)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(parent, ".build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	if err := sys.Extract(archive, source.Artifact.Format, work); err != nil {
		return "", fmt.Errorf("extract C# source snapshot: %w", err)
	}
	root := filepath.Join(work, "pal-csharp-"+source.Commit)
	feed := filepath.Join(work, "packed")
	fmt.Fprintf(m.Log, "palup: building C# packages %s with the .NET 10 SDK\n", source.Version)
	if err := csharp.Build(ctx, m.Execute, root, feed, filepath.Join(m.Home, "cache", "nuget"), source.Version, m.NuGetConfig, m.Log); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".feed-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	packages, err := csharp.CopyPackages(feed, filepath.Join(stage, "packages"), source.Version)
	if err != nil {
		return "", err
	}
	f := cachedFeed{Schema: 1, Version: source.Version, SourceHash: source.Artifact.SHA256, Packages: packages}
	if err := writeJSON(filepath.Join(stage, "feed.json"), f); err != nil {
		return "", err
	}
	if err := os.Rename(stage, target); err != nil {
		if check := m.checkFeed(target); check != nil {
			return "", fmt.Errorf("publish C# package cache: %w (existing cache: %v)", err, check)
		}
	}
	return filepath.Join(target, "packages"), nil
}
