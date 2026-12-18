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

func (m *Manager) InstallPlan(opts InstallOptions) (resolvedPin, error) {
	pin, err := m.projectPin(opts.Version, opts.FStar)
	if err != nil {
		return resolvedPin{}, err
	}
	if opts.Feed != "" {
		if pin.Version == "" {
			return resolvedPin{}, fmt.Errorf("--feed requires an explicit --version or a project pin")
		}
		if err := catalog.ValidateVersion(pin.Version); err != nil {
			return resolvedPin{}, err
		}
	} else if pin.Version != "" {
		if _, ok := csharp.VersionToTag(pin.Version); !ok {
			return resolvedPin{}, fmt.Errorf("automatic source installation requires a %sYYYYMMDD version (got %q); use --feed DIR --version VERSION for other packages", csharp.NightlyVersionPrefix, pin.Version)
		}
	}
	return pin, nil
}

func (m *Manager) feedDir(version, commit string) string {
	return filepath.Join(m.Home, "feeds", "csharp", m.platformDir(), version+"-"+commit)
}

func (m *Manager) checkFeed(root, version, commit string) (cachedFeed, error) {
	var f cachedFeed
	if err := readJSON(filepath.Join(root, "feed.json"), &f); err != nil {
		return f, err
	}
	if f.Schema != 1 || f.Version != version || f.SourceCommit != commit || !validHash(f.SourceHash) {
		return f, fmt.Errorf("invalid cached C# feed metadata")
	}
	if err := validatePackages(f.Packages, f.Version); err != nil {
		return f, err
	}
	for _, p := range f.Packages {
		if err := sys.CheckHash(filepath.Join(root, "packages", p.Name), p.SHA256); err != nil {
			return f, err
		}
	}
	return f, nil
}

func (m *Manager) prepareFeed(ctx context.Context, src csharp.SourceRelease, needFStar bool) (feedDir, sourceHash, sourceFStar string, err error) {
	target := m.feedDir(src.Version, src.Commit)
	if _, err := os.Stat(target); err == nil {
		f, err := m.checkFeed(target, src.Version, src.Commit)
		if err != nil {
			return "", "", "", fmt.Errorf("cached C# packages are invalid (not overwritten): %w", err)
		}
		if !needFStar || f.FStar != "" {
			return filepath.Join(target, "packages"), f.SourceHash, f.FStar, nil
		}
	} else if !os.IsNotExist(err) {
		return "", "", "", err
	}
	fmt.Fprintf(m.Log, "palup: downloading C# source %s (%s)\n", src.Tag, src.Commit)
	archive, digest, err := sys.DownloadAndHash(ctx, m.client(), filepath.Join(m.Home, "cache"), src.URL)
	if err != nil {
		return "", "", "", err
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", "", "", err
	}
	work, err := os.MkdirTemp(parent, ".build-")
	if err != nil {
		return "", "", "", err
	}
	defer os.RemoveAll(work)
	if err := sys.Extract(archive, src.Format, work); err != nil {
		return "", "", "", fmt.Errorf("extract C# source snapshot: %w", err)
	}
	root := filepath.Join(work, "pal-csharp-"+src.Commit)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		entries, readErr := os.ReadDir(work)
		if readErr == nil && len(entries) == 1 && entries[0].IsDir() {
			root = filepath.Join(work, entries[0].Name())
		}
	}
	fstarTag, fstarErr := csharp.ReadFStarVersion(root)
	if fstarErr != nil && needFStar {
		return "", "", "", fstarErr
	}
	feed := filepath.Join(work, "packed")
	fmt.Fprintf(m.Log, "palup: building C# packages %s with the .NET 10 SDK\n", src.Version)
	if err := csharp.Build(ctx, m.Execute, root, feed, filepath.Join(m.Home, "cache", "nuget"), src.Version, m.NuGetConfig, m.Log); err != nil {
		return "", "", "", err
	}
	stage, err := os.MkdirTemp(parent, ".feed-")
	if err != nil {
		return "", "", "", err
	}
	defer os.RemoveAll(stage)
	packages, err := csharp.CopyPackages(feed, filepath.Join(stage, "packages"), src.Version)
	if err != nil {
		return "", "", "", err
	}
	f := cachedFeed{
		Schema:       1,
		Version:      src.Version,
		SourceCommit: src.Commit,
		SourceHash:   digest,
		FStar:        fstarTag,
		Packages:     packages,
	}
	if err := writeJSON(filepath.Join(stage, "feed.json"), f); err != nil {
		return "", "", "", err
	}
	if err := os.Rename(stage, target); err != nil {
		if _, check := m.checkFeed(target, src.Version, src.Commit); check != nil {
			return "", "", "", fmt.Errorf("publish C# package cache: %w (existing cache: %v)", err, check)
		}
	}
	return filepath.Join(target, "packages"), digest, fstarTag, nil
}
