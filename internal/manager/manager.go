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
	"github.com/kapilash/palup/internal/sys"
)

type Manager struct {
	Home        string
	Directory   string
	Platform    string
	NuGetConfig string
	Release     catalog.Release
	Client      *http.Client
	Execute     sys.Runner
	Log         io.Writer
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
		Home: home, Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Release: catalog.Preview(), Client: http.DefaultClient, Execute: sys.Run, Log: log,
	}
}

func (m *Manager) platformDir() string {
	return strings.ReplaceAll(m.Platform, "/", "-")
}

func (m *Manager) installDir(version string) string {
	return filepath.Join(m.Home, "installs", "csharp", version, m.platformDir())
}

func (m *Manager) toolchainDir(a catalog.Artifact) string {
	return filepath.Join(m.Home, "toolchains", m.Release.Nightly, m.platformDir()+"-"+a.SHA256)
}

func (m *Manager) Install(ctx context.Context, feed, version string) (string, error) {
	version, err := m.InstallVersion(feed, version)
	if err != nil {
		return "", err
	}
	artifact, err := m.Release.Artifact(m.Platform)
	if err != nil {
		return "", err
	}
	if err := csharp.SDK(ctx, m.Execute); err != nil {
		return "", err
	}
	target := m.installDir(version)
	var sourceHash string
	if feed == "" {
		sourceHash = m.Release.CSharp.Artifact.SHA256
		if _, err := os.Stat(target); err == nil {
			i, _, err := m.check(ctx, target, version)
			if err != nil {
				return "", fmt.Errorf("existing installation is invalid (not overwritten): %w", err)
			}
			if i.SourceHash == sourceHash {
				return target, nil
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		feed, err = m.prepareFeed(ctx)
		if err != nil {
			return "", err
		}
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	packages, err := csharp.CopyPackages(feed, filepath.Join(stage, "packages"), version)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(target); err == nil {
		return target, m.checkExisting(ctx, target, version, packages)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tcRoot, err := m.ensureToolchain(ctx, artifact)
	if err != nil {
		return "", err
	}
	dll, err := csharp.Install(ctx, m.Execute, stage, version, m.Log)
	if err != nil {
		return "", err
	}
	hash, err := sys.Hash(filepath.Join(stage, dll))
	if err != nil {
		return "", err
	}
	if err := m.setup(ctx, stage, dll, tcRoot); err != nil {
		return "", err
	}
	i := installation{
		Schema: 1, Language: "csharp", Version: version, Platform: m.Platform,
		Nightly: m.Release.Nightly, ArtifactHash: artifact.SHA256,
		ToolDLL: dll, ToolHash: hash, SourceHash: sourceHash, Packages: packages,
	}
	if err := writeJSON(filepath.Join(stage, "install.json"), i); err != nil {
		return "", err
	}
	if err := os.Rename(stage, target); err != nil {
		// Another installer may have published this exact version while we worked.
		if check := m.checkExisting(ctx, target, version, packages); check != nil {
			return "", fmt.Errorf("publish installation: %w (existing installation: %v)", err, check)
		}
	}
	return target, nil
}

func (m *Manager) checkExisting(ctx context.Context, target, version string, packages []csharp.Package) error {
	i, _, err := m.check(ctx, target, version)
	if err != nil {
		return fmt.Errorf("existing installation is invalid (not overwritten): %w", err)
	}
	if !samePackages(i.Packages, packages) {
		return fmt.Errorf("version %s is already installed from different packages; use a distinct package version", version)
	}
	return nil
}

func (m *Manager) ensureToolchain(ctx context.Context, artifact catalog.Artifact) (string, error) {
	target := m.toolchainDir(artifact)
	if _, err := os.Stat(target); err == nil {
		return target, m.checkToolchain(ctx, target, artifact)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	fmt.Fprintf(m.Log, "palup: downloading F* %s for %s\n", m.Release.Nightly, m.Platform)
	archive, err := sys.Download(ctx, m.Client, filepath.Join(m.Home, "cache"), artifact.URL, artifact.SHA256)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".extract-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := sys.Extract(archive, artifact.Format, stage); err != nil {
		return "", fmt.Errorf("extract F* bundle: %w", err)
	}
	solver, err := m.probeToolchain(ctx, stage)
	if err != nil {
		return "", err
	}
	fstarHash, err := sys.Hash(filepath.Join(stage, "fstar", "bin", "fstar.exe"))
	if err != nil {
		return "", err
	}
	solverHash, err := sys.Hash(filepath.Join(stage, solver))
	if err != nil {
		return "", err
	}
	t := toolchain{Schema: 1, ArtifactHash: artifact.SHA256, FStarHash: fstarHash, Z3: solver, Z3Hash: solverHash}
	if err := writeJSON(filepath.Join(stage, "toolchain.json"), t); err != nil {
		return "", err
	}
	if err := os.Rename(stage, target); err != nil {
		if check := m.checkToolchain(ctx, target, artifact); check != nil {
			return "", fmt.Errorf("publish F* toolchain: %w (existing toolchain: %v)", err, check)
		}
	}
	return target, nil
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

func (m *Manager) probeToolchain(ctx context.Context, root string) (string, error) {
	home := filepath.Join(root, "fstar")
	exe := filepath.Join(home, "bin", "fstar.exe")
	env := sys.ToolchainEnv(os.Environ(), home)
	version, err := m.probe(ctx, home, env, exe, "--version")
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(version, "\n")
	if strings.TrimSpace(first) != "F* "+m.Release.Nightly {
		return "", fmt.Errorf("expected F* %s, got %q", m.Release.Nightly, first)
	}
	solver, err := m.probe(ctx, home, env, exe, "--locate_z3", m.Release.Solver)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(solver) {
		return "", fmt.Errorf("F* did not locate an absolute bundled Z3 path: %q", solver)
	}
	rel, err := filepath.Rel(home, solver)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("F* selected Z3 outside its bundle: %q", solver)
	}
	version, err = m.probe(ctx, home, env, solver, "--version")
	if err != nil {
		return "", err
	}
	want := "Z3 version " + m.Release.Solver
	if version != want && !strings.HasPrefix(version, want+" - ") {
		return "", fmt.Errorf("expected %s, got %q", want, version)
	}
	return filepath.Rel(root, solver)
}

func (m *Manager) checkToolchain(ctx context.Context, root string, artifact catalog.Artifact) error {
	var t toolchain
	if err := readJSON(filepath.Join(root, "toolchain.json"), &t); err != nil {
		return err
	}
	if t.Schema != 1 || t.ArtifactHash != artifact.SHA256 || !filepath.IsLocal(t.Z3) ||
		!validHash(t.FStarHash) || !validHash(t.Z3Hash) {
		return fmt.Errorf("invalid F* toolchain metadata")
	}
	for _, file := range []struct{ path, hash string }{
		{filepath.Join("fstar", "bin", "fstar.exe"), t.FStarHash}, {t.Z3, t.Z3Hash},
	} {
		if err := sys.CheckHash(filepath.Join(root, file.path), file.hash); err != nil {
			return err
		}
	}
	solver, err := m.probeToolchain(ctx, root)
	if err != nil {
		return err
	}
	if solver != t.Z3 {
		return fmt.Errorf("bundled Z3 selection changed")
	}
	return nil
}

func (m *Manager) setup(ctx context.Context, root, dll, tcRoot string) error {
	_, err := m.probe(ctx, root, sys.ToolchainEnv(os.Environ(), filepath.Join(tcRoot, "fstar")),
		"dotnet", filepath.Join(root, dll), "setup")
	if err != nil {
		return fmt.Errorf("C# tool rejected the pinned toolchain: %w", err)
	}
	return nil
}

func (m *Manager) check(ctx context.Context, root, version string) (installation, string, error) {
	var i installation
	if err := readJSON(filepath.Join(root, "install.json"), &i); err != nil {
		return i, "", err
	}
	if err := i.validate(version, m.Platform, m.Release); err != nil {
		return i, "", err
	}
	if err := sys.CheckHash(filepath.Join(root, i.ToolDLL), i.ToolHash); err != nil {
		return i, "", err
	}
	for _, p := range i.Packages {
		if err := sys.CheckHash(filepath.Join(root, "packages", p.Name), p.SHA256); err != nil {
			return i, "", err
		}
	}
	artifact, err := m.Release.Artifact(m.Platform)
	if err != nil {
		return i, "", err
	}
	tcRoot := m.toolchainDir(artifact)
	if err := m.checkToolchain(ctx, tcRoot, artifact); err != nil {
		return i, "", err
	}
	if err := m.setup(ctx, root, i.ToolDLL, tcRoot); err != nil {
		return i, "", err
	}
	return i, tcRoot, nil
}

func (m *Manager) selectVersion(version string) (string, error) {
	var err error
	version, err = m.projectVersion(version)
	if err != nil {
		return "", err
	}
	if version != "" {
		return version, catalog.ValidateVersion(version)
	}
	parent := filepath.Join(m.Home, "installs", "csharp")
	entries, err := os.ReadDir(parent)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	var versions []string
	for _, entry := range entries {
		if !entry.IsDir() || catalog.ValidateVersion(entry.Name()) != nil {
			continue
		}
		if _, err := os.Stat(m.installDir(entry.Name())); err == nil {
			versions = append(versions, entry.Name())
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	if len(versions) == 0 {
		return "", fmt.Errorf("no C# installation for %s; run palup install csharp", m.Platform)
	}
	if len(versions) > 1 {
		return "", fmt.Errorf("multiple C# versions installed (%s); select one with --version", strings.Join(versions, ", "))
	}
	return versions[0], nil
}

func (m *Manager) Doctor(ctx context.Context, version string) (Status, error) {
	var status Status
	if _, err := m.Release.Artifact(m.Platform); err != nil {
		return status, err
	}
	version, err := m.selectVersion(version)
	if err != nil {
		return status, err
	}
	if err := csharp.SDK(ctx, m.Execute); err != nil {
		return status, err
	}
	root := m.installDir(version)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return status, fmt.Errorf("C# %s is not installed for %s; run palup install csharp (local versions require --feed)", version, m.Platform)
	} else if err != nil {
		return status, err
	}
	_, tcRoot, err := m.check(ctx, root, version)
	if err != nil {
		return status, err
	}
	return Status{
		Version: version, Platform: m.Platform, Root: root,
		FStar:   filepath.Join(tcRoot, "fstar", "bin", "fstar.exe"),
		Nightly: m.Release.Nightly, Solver: m.Release.Solver,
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
