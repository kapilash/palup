package manager

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kapilash/palup/internal/catalog"
	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/fstar"
	"github.com/kapilash/palup/internal/sys"
)

type Manager struct {
	Home        string
	Directory   string
	Platform    string
	NuGetConfig string
	Client      *http.Client
	FStar       fstar.Resolver
	CSharpSrc   csharp.SourceResolver
	Execute     sys.Runner
	Log         io.Writer
}

type InstallOptions struct {
	Feed    string
	Version string
	FStar   string
	GC      bool
}

type InstallResult struct {
	Version  string
	Platform string
	Root     string
	Nightly  string
	Solver   string
	GC       *GCResult
}

type Status struct {
	Version  string
	Platform string
	Root     string
	FStar    string
	Nightly  string
	Solver   string
}

func New(home string, log io.Writer) *Manager {
	return &Manager{
		Home:     home,
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Client:   http.DefaultClient,
		Execute:  sys.Run,
		Log:      log,
	}
}

func (m *Manager) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return http.DefaultClient
}

func (m *Manager) fstarResolver() fstar.Resolver {
	r := m.FStar
	if r.Client == nil {
		r.Client = m.client()
	}
	return r
}

func (m *Manager) csharpResolver() csharp.SourceResolver {
	r := m.CSharpSrc
	if r.Client == nil {
		r.Client = m.client()
	}
	return r
}

func (m *Manager) platformDir() string {
	return strings.ReplaceAll(m.Platform, "/", "-")
}

func (m *Manager) installDir(version string) string {
	return filepath.Join(m.Home, "installs", "csharp", version, m.platformDir())
}

func (m *Manager) toolchainDir(nightly, sha256 string) string {
	return filepath.Join(m.Home, "toolchains", nightly, m.platformDir()+"-"+sha256)
}

func (m *Manager) Install(ctx context.Context, opts InstallOptions) (InstallResult, error) {
	var res InstallResult
	if !fstar.SupportedPlatform(m.Platform) {
		return res, fmt.Errorf("no native F* bundle for %s", m.Platform)
	}
	pin, err := m.InstallPlan(opts)
	if err != nil {
		return res, err
	}
	if err := csharp.SDK(ctx, m.Execute); err != nil {
		return res, err
	}

	version := pin.Version
	fstarTag := pin.FStar
	wantZ3 := pin.Z3
	feed := opts.Feed
	var sourceCommit, sourceHash string

	if feed == "" {
		src, err := m.csharpResolver().Resolve(ctx, version)
		if err != nil {
			return res, err
		}
		version = src.Version
		sourceCommit = src.Commit
		target := m.installDir(version)
		if _, err := os.Stat(target); err == nil {
			i, _, tc, err := m.check(ctx, target, version)
			if err != nil {
				return res, fmt.Errorf("existing installation is invalid (not overwritten): %w", err)
			}
			matchesSource := i.SourceCommit == sourceCommit || (i.SourceCommit == "" && i.SourceHash != "")
			matchesFStar := fstarTag == "" || fstar.IsFloating(fstarTag) || i.Nightly == fstarTag
			matchesZ3 := wantZ3 == "" || tc.Z3Version == wantZ3
			if matchesSource && matchesFStar && matchesZ3 {
				res = InstallResult{
					Version: version, Platform: m.Platform, Root: target,
					Nightly: i.Nightly, Solver: tc.Z3Version,
				}
				if opts.GC {
					gcRes, err := m.GC(false)
					if err != nil {
						return res, err
					}
					res.GC = &gcRes
				}
				return res, nil
			}
		} else if !os.IsNotExist(err) {
			return res, err
		}
		var sourceFStar string
		feed, sourceHash, sourceFStar, err = m.prepareFeed(ctx, src, fstarTag == "")
		if err != nil {
			return res, err
		}
		if fstarTag == "" {
			fstarTag = sourceFStar
		}
	} else if fstarTag == "" {
		fstarTag = "nightly"
	}

	target := m.installDir(version)
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return res, err
	}
	stage, err := os.MkdirTemp(parent, ".install-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(stage)
	packages, err := csharp.CopyPackages(feed, filepath.Join(stage, "packages"), version)
	if err != nil {
		return res, err
	}
	if _, err := os.Stat(target); err == nil {
		i, tc, err := m.checkExisting(ctx, target, version, packages, fstarTag, wantZ3)
		if err != nil {
			return res, err
		}
		res = InstallResult{
			Version: version, Platform: m.Platform, Root: target,
			Nightly: i.Nightly, Solver: tc.Z3Version,
		}
		if opts.GC {
			gcRes, err := m.GC(false)
			if err != nil {
				return res, err
			}
			res.GC = &gcRes
		}
		return res, nil
	} else if !os.IsNotExist(err) {
		return res, err
	}

	tcRoot, tcMeta, err := m.resolveAndEnsureToolchain(ctx, fstarTag, wantZ3)
	if err != nil {
		return res, err
	}
	dll, err := csharp.Install(ctx, m.Execute, stage, version, m.Log)
	if err != nil {
		return res, err
	}
	hash, err := sys.Hash(filepath.Join(stage, dll))
	if err != nil {
		return res, err
	}
	if err := m.setup(ctx, stage, dll, tcRoot); err != nil {
		return res, err
	}
	i := installation{
		Schema:       1,
		Language:     "csharp",
		Version:      version,
		Platform:     m.Platform,
		Nightly:      tcMeta.Nightly,
		Solver:       tcMeta.Z3Version,
		ArtifactHash: tcMeta.ArtifactHash,
		ToolDLL:      dll,
		ToolHash:     hash,
		SourceCommit: sourceCommit,
		SourceHash:   sourceHash,
		Packages:     packages,
	}
	if err := writeJSON(filepath.Join(stage, "install.json"), i); err != nil {
		return res, err
	}
	if err := os.Rename(stage, target); err != nil {
		if existing, existingTC, check := m.checkExisting(ctx, target, version, packages, tcMeta.Nightly, wantZ3); check != nil {
			return res, fmt.Errorf("publish installation: %w (existing installation: %v)", err, check)
		} else {
			i, tcMeta = existing, existingTC
		}
	}
	res = InstallResult{
		Version:  version,
		Platform: m.Platform,
		Root:     target,
		Nightly:  i.Nightly,
		Solver:   tcMeta.Z3Version,
	}
	if opts.GC {
		gcRes, err := m.GC(false)
		if err != nil {
			return res, err
		}
		res.GC = &gcRes
	}
	return res, nil
}

func (m *Manager) checkExisting(ctx context.Context, target, version string, packages []csharp.Package, wantFStar, wantZ3 string) (installation, toolchain, error) {
	i, _, tc, err := m.check(ctx, target, version)
	if err != nil {
		return i, tc, fmt.Errorf("existing installation is invalid (not overwritten): %w", err)
	}
	if !samePackages(i.Packages, packages) {
		return i, tc, fmt.Errorf("version %s is already installed from different packages; use a distinct package version", version)
	}
	if wantFStar != "" && !fstar.IsFloating(wantFStar) && i.Nightly != wantFStar {
		return i, tc, fmt.Errorf("version %s is already installed with F* %s, not %s; uninstall it first or use a distinct package version", version, i.Nightly, wantFStar)
	}
	if wantZ3 != "" && tc.Z3Version != wantZ3 {
		return i, tc, fmt.Errorf("version %s is already installed with Z3 %s, not %s", version, tc.Z3Version, wantZ3)
	}
	return i, tc, nil
}

func (m *Manager) findCachedToolchain(ctx context.Context, nightly, wantZ3 string) (string, toolchain, bool, error) {
	dir := filepath.Join(m.Home, "toolchains", nightly)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return "", toolchain{}, false, nil
	}
	if err != nil {
		return "", toolchain{}, false, err
	}
	prefix := m.platformDir() + "-"
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		hash := strings.TrimPrefix(entry.Name(), prefix)
		if !validHash(hash) {
			continue
		}
		candidate := filepath.Join(dir, entry.Name())
		tc, err := m.checkToolchain(ctx, candidate, nightly, hash, wantZ3)
		if err != nil {
			return "", toolchain{}, false, fmt.Errorf("existing F* toolchain %s is invalid (not overwritten): %w", candidate, err)
		}
		return candidate, tc, true, nil
	}
	return "", toolchain{}, false, nil
}

func (m *Manager) resolveAndEnsureToolchain(ctx context.Context, tag, wantZ3 string) (string, toolchain, error) {
	if !fstar.IsFloating(tag) {
		if root, tc, ok, err := m.findCachedToolchain(ctx, tag, wantZ3); err != nil {
			return "", toolchain{}, err
		} else if ok {
			return root, tc, nil
		}
	}
	rel, err := m.fstarResolver().Resolve(ctx, tag, m.Platform)
	if err != nil {
		return "", toolchain{}, err
	}
	return m.ensureToolchain(ctx, rel, wantZ3)
}

func (m *Manager) ensureToolchain(ctx context.Context, rel fstar.Release, wantZ3 string) (string, toolchain, error) {
	target := m.toolchainDir(rel.Tag, rel.Artifact.SHA256)
	if _, err := os.Stat(target); err == nil {
		tc, err := m.checkToolchain(ctx, target, rel.Tag, rel.Artifact.SHA256, wantZ3)
		return target, tc, err
	} else if !os.IsNotExist(err) {
		return "", toolchain{}, err
	}
	fmt.Fprintf(m.Log, "palup: downloading F* %s for %s\n", rel.Tag, m.Platform)
	archive, err := sys.Download(ctx, m.client(), filepath.Join(m.Home, "cache"), rel.Artifact.URL, rel.Artifact.SHA256)
	if err != nil {
		return "", toolchain{}, err
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", toolchain{}, err
	}
	stage, err := os.MkdirTemp(parent, ".extract-")
	if err != nil {
		return "", toolchain{}, err
	}
	defer os.RemoveAll(stage)
	if err := sys.Extract(archive, rel.Artifact.Format, stage); err != nil {
		return "", toolchain{}, fmt.Errorf("extract F* bundle: %w", err)
	}
	solver, solverVersion, err := m.probeToolchain(ctx, stage, rel.Tag, wantZ3)
	if err != nil {
		return "", toolchain{}, err
	}
	fstarHash, err := sys.Hash(filepath.Join(stage, "fstar", "bin", "fstar.exe"))
	if err != nil {
		return "", toolchain{}, err
	}
	solverHash, err := sys.Hash(filepath.Join(stage, solver))
	if err != nil {
		return "", toolchain{}, err
	}
	t := toolchain{
		Schema:       1,
		Nightly:      rel.Tag,
		ArtifactHash: rel.Artifact.SHA256,
		FStarHash:    fstarHash,
		Z3:           solver,
		Z3Version:    solverVersion,
		Z3Hash:       solverHash,
	}
	if err := writeJSON(filepath.Join(stage, "toolchain.json"), t); err != nil {
		return "", toolchain{}, err
	}
	if err := os.Rename(stage, target); err != nil {
		existing, check := m.checkToolchain(ctx, target, rel.Tag, rel.Artifact.SHA256, wantZ3)
		if check != nil {
			return "", toolchain{}, fmt.Errorf("publish F* toolchain: %w (existing toolchain: %v)", err, check)
		}
		return target, existing, nil
	}
	return target, t, nil
}

func (m *Manager) probe(ctx context.Context, dir string, env []string, exe string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out, stderr bytes.Buffer
	if err := m.Execute(ctx, sys.Command{
		Exe: exe, Args: args, Dir: dir, Env: env, Stdout: &out, Stderr: &stderr,
	}); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(exe), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func (m *Manager) probeToolchain(ctx context.Context, root, nightly, wantZ3 string) (string, string, error) {
	home := filepath.Join(root, "fstar")
	exe := filepath.Join(home, "bin", "fstar.exe")
	env := sys.ToolchainEnv(os.Environ(), home)
	version, err := m.probe(ctx, home, env, exe, "--version")
	if err != nil {
		return "", "", err
	}
	first, _, _ := strings.Cut(version, "\n")
	if strings.TrimSpace(first) != "F* "+nightly {
		return "", "", fmt.Errorf("expected F* %s, got %q", nightly, first)
	}
	z3Version := wantZ3
	if z3Version == "" {
		if helpOut, helpErr := m.probe(ctx, home, env, exe, "--help"); helpErr == nil {
			if parsed, ok := fstar.ParseDefaultZ3(helpOut); ok {
				z3Version = parsed
			}
		}
		if z3Version == "" {
			return "", "", fmt.Errorf("could not determine default Z3 version from F* %s", nightly)
		}
	}
	solver, err := m.probe(ctx, home, env, exe, "--locate_z3", z3Version)
	if err != nil {
		return "", "", err
	}
	if !filepath.IsAbs(solver) {
		return "", "", fmt.Errorf("F* did not locate an absolute bundled Z3 path: %q", solver)
	}
	rel, err := filepath.Rel(home, solver)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", fmt.Errorf("F* selected Z3 outside its bundle: %q", solver)
	}
	z3Out, err := m.probe(ctx, home, env, solver, "--version")
	if err != nil {
		return "", "", err
	}
	solverVersion, err := fstar.ParseZ3Version(z3Out)
	if err != nil {
		return "", "", err
	}
	if solverVersion != z3Version {
		return "", "", fmt.Errorf("expected Z3 version %s, got %q", z3Version, z3Out)
	}
	relRoot, err := filepath.Rel(root, solver)
	return relRoot, solverVersion, err
}

func (m *Manager) checkToolchain(ctx context.Context, root, nightly, artifactHash, wantZ3 string) (toolchain, error) {
	var t toolchain
	if err := readJSON(filepath.Join(root, "toolchain.json"), &t); err != nil {
		return t, err
	}
	if t.Schema != 1 || t.ArtifactHash != artifactHash || !filepath.IsLocal(t.Z3) ||
		!validHash(t.FStarHash) || !validHash(t.Z3Hash) {
		return t, fmt.Errorf("invalid F* toolchain metadata")
	}
	if t.Nightly != "" && t.Nightly != nightly {
		return t, fmt.Errorf("invalid F* toolchain metadata: expected %s, got %s", nightly, t.Nightly)
	}
	t.Nightly = nightly
	for _, file := range []struct{ path, hash string }{
		{filepath.Join("fstar", "bin", "fstar.exe"), t.FStarHash}, {t.Z3, t.Z3Hash},
	} {
		if err := sys.CheckHash(filepath.Join(root, file.path), file.hash); err != nil {
			return t, err
		}
	}
	expectedZ3 := wantZ3
	if expectedZ3 == "" {
		expectedZ3 = t.Z3Version
	}
	solver, solverVersion, err := m.probeToolchain(ctx, root, nightly, expectedZ3)
	if err != nil {
		return t, err
	}
	if solver != t.Z3 {
		return t, fmt.Errorf("bundled Z3 selection changed")
	}
	t.Z3Version = solverVersion
	return t, nil
}

func (m *Manager) setup(ctx context.Context, root, dll, tcRoot string) error {
	_, err := m.probe(ctx, root, sys.ToolchainEnv(os.Environ(), filepath.Join(tcRoot, "fstar")),
		"dotnet", filepath.Join(root, dll), "setup")
	if err != nil {
		return fmt.Errorf("C# tool rejected the pinned toolchain: %w", err)
	}
	return nil
}

func (m *Manager) check(ctx context.Context, root, version string) (installation, string, toolchain, error) {
	var i installation
	var tc toolchain
	if err := readJSON(filepath.Join(root, "install.json"), &i); err != nil {
		return i, "", tc, err
	}
	if err := i.validate(version, m.Platform); err != nil {
		return i, "", tc, err
	}
	if err := sys.CheckHash(filepath.Join(root, i.ToolDLL), i.ToolHash); err != nil {
		return i, "", tc, err
	}
	for _, p := range i.Packages {
		if err := sys.CheckHash(filepath.Join(root, "packages", p.Name), p.SHA256); err != nil {
			return i, "", tc, err
		}
	}
	tcRoot := m.toolchainDir(i.Nightly, i.ArtifactHash)
	tc, err := m.checkToolchain(ctx, tcRoot, i.Nightly, i.ArtifactHash, i.Solver)
	if err != nil {
		return i, "", tc, err
	}
	if err := m.setup(ctx, root, i.ToolDLL, tcRoot); err != nil {
		return i, "", tc, err
	}
	return i, tcRoot, tc, nil
}

func (m *Manager) selectVersion(version string) (resolvedPin, error) {
	pin, err := m.projectPin(version, "")
	if err != nil {
		return resolvedPin{}, err
	}
	if pin.Version != "" {
		return pin, catalog.ValidateVersion(pin.Version)
	}
	parent := filepath.Join(m.Home, "installs", "csharp")
	entries, err := os.ReadDir(parent)
	if err != nil && !os.IsNotExist(err) {
		return resolvedPin{}, err
	}
	var versions []string
	for _, entry := range entries {
		if !entry.IsDir() || catalog.ValidateVersion(entry.Name()) != nil {
			continue
		}
		if _, err := os.Stat(m.installDir(entry.Name())); err == nil {
			versions = append(versions, entry.Name())
		} else if !os.IsNotExist(err) {
			return resolvedPin{}, err
		}
	}
	if len(versions) == 0 {
		return resolvedPin{}, fmt.Errorf("no C# installation for %s; run palup install csharp", m.Platform)
	}
	if len(versions) > 1 {
		return resolvedPin{}, fmt.Errorf("multiple C# versions installed (%s); select one with --version", strings.Join(versions, ", "))
	}
	pin.Version = versions[0]
	return pin, nil
}

func (m *Manager) Doctor(ctx context.Context, version string) (Status, error) {
	var status Status
	if !fstar.SupportedPlatform(m.Platform) {
		return status, fmt.Errorf("no native F* bundle for %s", m.Platform)
	}
	pin, err := m.selectVersion(version)
	if err != nil {
		return status, err
	}
	if err := csharp.SDK(ctx, m.Execute); err != nil {
		return status, err
	}
	root := m.installDir(pin.Version)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return status, fmt.Errorf("C# %s is not installed for %s; run palup install csharp (local versions require --feed)", pin.Version, m.Platform)
	} else if err != nil {
		return status, err
	}
	i, tcRoot, tc, err := m.check(ctx, root, pin.Version)
	if err != nil {
		return status, err
	}
	if pin.File != "" {
		if i.Nightly != pin.FStar || tc.Z3Version != pin.Z3 {
			return status, fmt.Errorf("%s pins F* %s / Z3 %s, but installed C# %s uses F* %s / Z3 %s",
				pin.File, pin.FStar, pin.Z3, pin.Version, i.Nightly, tc.Z3Version)
		}
	}
	return Status{
		Version:  pin.Version,
		Platform: m.Platform,
		Root:     root,
		FStar:    filepath.Join(tcRoot, "fstar", "bin", "fstar.exe"),
		Nightly:  i.Nightly,
		Solver:   tc.Z3Version,
	}, nil
}

func (m *Manager) Run(ctx context.Context, version string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	status, err := m.Doctor(ctx, version)
	if err != nil {
		return err
	}
	var i installation
	if err := readJSON(filepath.Join(status.Root, "install.json"), &i); err != nil {
		return err
	}
	return m.Execute(ctx, sys.Command{
		Exe: "dotnet", Args: append([]string{filepath.Join(status.Root, i.ToolDLL)}, args...),
		Env:   sys.ToolchainEnv(os.Environ(), filepath.Dir(filepath.Dir(status.FStar))),
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
	})
}
