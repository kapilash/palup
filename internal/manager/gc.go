package manager

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kapilash/palup/internal/catalog"
)

type InstalledTool struct {
	Language string
	Version  string
	Platform string
	Nightly  string
	Solver   string
	Root     string
}

type InstalledToolchain struct {
	Nightly    string
	Platform   string
	Hash       string
	Solver     string
	Root       string
	Referenced bool
}

type ListResult struct {
	Tools      []InstalledTool
	Toolchains []InstalledToolchain
}

type RemovedEntry struct {
	Kind  string
	Path  string
	Bytes int64
}

type GCResult struct {
	DryRun         bool
	Removed        []RemovedEntry
	BytesReclaimed int64
}

type UninstallResult struct {
	Removed []string
	GC      *GCResult
}

func (m *Manager) scanAllInstallations() ([]installation, error) {
	installsRoot := filepath.Join(m.Home, "installs")
	langDirs, err := os.ReadDir(installsRoot)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []installation
	for _, lang := range langDirs {
		if !lang.IsDir() || strings.HasPrefix(lang.Name(), ".") {
			continue
		}
		verDirs, err := os.ReadDir(filepath.Join(installsRoot, lang.Name()))
		if err != nil {
			return nil, err
		}
		for _, ver := range verDirs {
			if !ver.IsDir() || strings.HasPrefix(ver.Name(), ".") {
				continue
			}
			platDirs, err := os.ReadDir(filepath.Join(installsRoot, lang.Name(), ver.Name()))
			if err != nil {
				return nil, err
			}
			for _, plat := range platDirs {
				if !plat.IsDir() || strings.HasPrefix(plat.Name(), ".") {
					continue
				}
				metaPath := filepath.Join(installsRoot, lang.Name(), ver.Name(), plat.Name(), "install.json")
				var i installation
				if err := readJSON(metaPath, &i); err != nil {
					continue
				}
				all = append(all, i)
			}
		}
	}
	return all, nil
}

func (m *Manager) List() (ListResult, error) {
	var res ListResult
	all, err := m.scanAllInstallations()
	if err != nil {
		return res, err
	}
	liveToolchains := map[string]bool{}
	for _, i := range all {
		pdir := strings.ReplaceAll(i.Platform, "/", "-")
		tcRoot := filepath.Join(m.Home, "toolchains", i.Nightly, pdir+"-"+i.ArtifactHash)
		liveToolchains[tcRoot] = true
		if i.Language == "csharp" && i.Platform == m.Platform {
			solver := i.Solver
			if solver == "" {
				var t toolchain
				if err := readJSON(filepath.Join(tcRoot, "toolchain.json"), &t); err == nil {
					solver = t.Z3Version
				}
			}
			res.Tools = append(res.Tools, InstalledTool{
				Language: i.Language,
				Version:  i.Version,
				Platform: i.Platform,
				Nightly:  i.Nightly,
				Solver:   solver,
				Root:     m.installDir(i.Version),
			})
		}
	}
	sort.Slice(res.Tools, func(a, b int) bool {
		return res.Tools[a].Version < res.Tools[b].Version
	})

	tcBase := filepath.Join(m.Home, "toolchains")
	nightlies, err := os.ReadDir(tcBase)
	if err != nil && !os.IsNotExist(err) {
		return res, err
	}
	for _, n := range nightlies {
		if !n.IsDir() || strings.HasPrefix(n.Name(), ".") {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(tcBase, n.Name()))
		if err != nil {
			return res, err
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			root := filepath.Join(tcBase, n.Name(), e.Name())
			var t toolchain
			if err := readJSON(filepath.Join(root, "toolchain.json"), &t); err != nil {
				continue
			}
			plat := ""
			if idx := strings.LastIndex(e.Name(), "-"); idx > 0 {
				rawPlat := e.Name()[:idx]
				if pIdx := strings.Index(rawPlat, "-"); pIdx > 0 {
					plat = rawPlat[:pIdx] + "/" + rawPlat[pIdx+1:]
				}
			}
			res.Toolchains = append(res.Toolchains, InstalledToolchain{
				Nightly:    n.Name(),
				Platform:   plat,
				Hash:       t.ArtifactHash,
				Solver:     t.Z3Version,
				Root:       root,
				Referenced: liveToolchains[root],
			})
		}
	}
	sort.Slice(res.Toolchains, func(a, b int) bool {
		if res.Toolchains[a].Nightly != res.Toolchains[b].Nightly {
			return res.Toolchains[a].Nightly < res.Toolchains[b].Nightly
		}
		return res.Toolchains[a].Platform < res.Toolchains[b].Platform
	})
	return res, nil
}

func (m *Manager) Uninstall(version string, all bool, gc bool) (UninstallResult, error) {
	var res UninstallResult
	if all && version != "" {
		return res, fmt.Errorf("do not combine --all with --version")
	}
	if !all && version == "" {
		return res, fmt.Errorf("specify --version VERSION or --all to uninstall")
	}
	parent := filepath.Join(m.Home, "installs", "csharp")
	var targets []string
	if all {
		entries, err := os.ReadDir(parent)
		if err != nil && !os.IsNotExist(err) {
			return res, err
		}
		for _, entry := range entries {
			if !entry.IsDir() || catalog.ValidateVersion(entry.Name()) != nil {
				continue
			}
			if _, err := os.Stat(m.installDir(entry.Name())); err == nil {
				targets = append(targets, entry.Name())
			}
		}
		sort.Strings(targets)
	} else {
		if err := catalog.ValidateVersion(version); err != nil {
			return res, err
		}
		if _, err := os.Stat(m.installDir(version)); os.IsNotExist(err) {
			return res, fmt.Errorf("C# %s is not installed for %s", version, m.Platform)
		} else if err != nil {
			return res, err
		}
		targets = []string{version}
	}
	for _, ver := range targets {
		dir := m.installDir(ver)
		if err := os.RemoveAll(dir); err != nil {
			return res, err
		}
		removeIfEmpty(filepath.Dir(dir))
		res.Removed = append(res.Removed, ver)
	}
	if gc {
		gcRes, err := m.GC(false)
		if err != nil {
			return res, err
		}
		res.GC = &gcRes
	}
	return res, nil
}

func (m *Manager) GC(dryRun bool) (GCResult, error) {
	res := GCResult{DryRun: dryRun}
	all, err := m.scanAllInstallations()
	if err != nil {
		return res, err
	}
	liveToolchains := map[string]bool{}
	liveHashes := map[string]bool{}
	liveFeeds := map[string]bool{}
	for _, i := range all {
		pdir := strings.ReplaceAll(i.Platform, "/", "-")
		tcRoot := filepath.Join(m.Home, "toolchains", i.Nightly, pdir+"-"+i.ArtifactHash)
		liveToolchains[tcRoot] = true
		if i.ArtifactHash != "" {
			liveHashes[i.ArtifactHash] = true
		}
		if i.SourceHash != "" {
			liveHashes[i.SourceHash] = true
		}
		if i.SourceCommit != "" {
			liveFeeds[filepath.Join(m.Home, "feeds", i.Language, pdir, i.Version+"-"+i.SourceCommit)] = true
		}
		if i.SourceHash != "" {
			liveFeeds[filepath.Join(m.Home, "feeds", i.Language, pdir, i.Version+"-"+i.SourceHash)] = true
		}
	}

	removePath := func(kind, path string) error {
		size := dirSize(path)
		if !dryRun {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
		res.Removed = append(res.Removed, RemovedEntry{Kind: kind, Path: path, Bytes: size})
		res.BytesReclaimed += size
		return nil
	}

	// 1. Unreferenced F* toolchains and stale extraction staging dirs.
	tcBase := filepath.Join(m.Home, "toolchains")
	if nightlies, err := os.ReadDir(tcBase); err == nil {
		for _, n := range nightlies {
			if !n.IsDir() {
				continue
			}
			nDir := filepath.Join(tcBase, n.Name())
			entries, err := os.ReadDir(nDir)
			if err != nil {
				return res, err
			}
			for _, e := range entries {
				full := filepath.Join(nDir, e.Name())
				if strings.HasPrefix(e.Name(), ".extract-") {
					if err := removePath("staging", full); err != nil {
						return res, err
					}
					continue
				}
				if e.IsDir() && !liveToolchains[full] {
					if err := removePath("toolchain", full); err != nil {
						return res, err
					}
				}
			}
			if !dryRun {
				removeIfEmpty(nDir)
			}
		}
	} else if !os.IsNotExist(err) {
		return res, err
	}

	// 2. Unreferenced cached package feeds and stale build/feed staging dirs.
	feedsBase := filepath.Join(m.Home, "feeds")
	if langs, err := os.ReadDir(feedsBase); err == nil {
		for _, lang := range langs {
			if !lang.IsDir() {
				continue
			}
			langDir := filepath.Join(feedsBase, lang.Name())
			plats, err := os.ReadDir(langDir)
			if err != nil {
				return res, err
			}
			for _, plat := range plats {
				if !plat.IsDir() {
					continue
				}
				platDir := filepath.Join(langDir, plat.Name())
				entries, err := os.ReadDir(platDir)
				if err != nil {
					return res, err
				}
				for _, e := range entries {
					full := filepath.Join(platDir, e.Name())
					if strings.HasPrefix(e.Name(), ".build-") || strings.HasPrefix(e.Name(), ".feed-") {
						if err := removePath("staging", full); err != nil {
							return res, err
						}
						continue
					}
					if e.IsDir() && !liveFeeds[full] {
						if err := removePath("feed", full); err != nil {
							return res, err
						}
					}
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return res, err
	}

	// 3. Orphaned download archives and stale download staging dirs (preserve cache/nuget).
	cacheBase := filepath.Join(m.Home, "cache")
	if entries, err := os.ReadDir(cacheBase); err == nil {
		for _, e := range entries {
			if e.Name() == "nuget" {
				continue
			}
			full := filepath.Join(cacheBase, e.Name())
			if strings.HasPrefix(e.Name(), ".download-") {
				if err := removePath("staging", full); err != nil {
					return res, err
				}
				continue
			}
			if validHash(e.Name()) && !liveHashes[e.Name()] {
				if err := removePath("cache", full); err != nil {
					return res, err
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return res, err
	}

	// 4. Stale install staging dirs.
	installsBase := filepath.Join(m.Home, "installs")
	if langs, err := os.ReadDir(installsBase); err == nil {
		for _, lang := range langs {
			if !lang.IsDir() {
				continue
			}
			langDir := filepath.Join(installsBase, lang.Name())
			vers, err := os.ReadDir(langDir)
			if err != nil {
				return res, err
			}
			for _, ver := range vers {
				if !ver.IsDir() {
					continue
				}
				verDir := filepath.Join(langDir, ver.Name())
				entries, err := os.ReadDir(verDir)
				if err != nil {
					return res, err
				}
				for _, e := range entries {
					if strings.HasPrefix(e.Name(), ".install-") {
						if err := removePath("staging", filepath.Join(verDir, e.Name())); err != nil {
							return res, err
						}
					}
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return res, err
	}

	return res, nil
}

func removeIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 0 {
		os.Remove(dir)
	}
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
