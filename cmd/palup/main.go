package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/kapilash/palup/internal/manager"
	"github.com/kapilash/palup/internal/selfupdate"
	"github.com/kapilash/palup/internal/sys"
)

var (
	version = "dev"
	repo    = ""
)

const usage = `Usage:
  palup install csharp [--version VERSION] [--fstar TAG] [--nuget-config PATH] [--gc]
  palup install csharp --feed DIR --version VERSION [--fstar TAG] [--gc]
  palup uninstall csharp (--version VERSION | --all) [--gc]
  palup list [csharp]
  palup gc [--dry-run]
  palup init csharp [--project PATH] [--version VERSION] [--nuget-config PATH]
  palup doctor csharp [--version VERSION]
  palup run csharp [--version VERSION] -- <palcs arguments>
  palup self update [--check] [--version TAG] [--force]
  palup --version

Downloads the latest olympus/nightly-YYYY-MM-DD pal-csharp source tag (or a pinned
0.0.0-nightly.YYYYMMDD version), builds/caches packages with the .NET 10 SDK, and
provisions the matching F* nightly bundle from FStarLang/FStar-nightly.
Use --fstar nightly or --fstar nightly-YYYY-MM-DD to override the F* nightly version.
Source builds honor user NuGet settings; use --nuget-config for an explicit file.
Use --feed and --version to supply existing local packages instead.
SDK download: https://dotnet.microsoft.com/download/dotnet/10.0
PALUP_HOME overrides the per-user installation directory.
GITHUB_TOKEN (or GH_TOKEN) is used if set when querying GitHub APIs.
init adds a matching annotations reference to an existing C# project and pins it.
install, doctor, and run honor the nearest parent .palup.json.
No shell profiles or system SDKs are modified; no dotnet tool is registered.
`

func main() {
	selfupdate.CleanupOld()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	err := execute(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	fmt.Fprintln(os.Stderr, "palup:", err)
	if errors.Is(err, context.Canceled) {
		os.Exit(130)
	}
	os.Exit(sys.ExitCode(err))
}

func execute(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprint(stdout, usage)
		return nil
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(stdout, "palup", version)
		return nil
	}
	command := args[0]
	switch command {
	case "gc":
		return executeGC(args[1:], stdout, stderr)
	case "list":
		return executeList(args[1:], stdout, stderr)
	case "self":
		return executeSelf(ctx, args[1:], stdout, stderr)
	case "install", "uninstall", "init", "doctor", "run":
		// handled below
	default:
		return fmt.Errorf("unknown command %q; see palup --help", command)
	}
	if len(args) < 2 || args[1] != "csharp" {
		return fmt.Errorf("expected %s followed by csharp; see palup --help", command)
	}
	flags := flag.NewFlagSet(command+" csharp", flag.ContinueOnError)
	flags.SetOutput(stderr)
	selection := flags.String("version", "", "exact C# package version")
	var feed, fstarTag, nugetConfig, projectFile string
	var runGC, uninstallAll bool
	if command == "install" {
		flags.StringVar(&feed, "feed", "", "flat local NuGet feed directory")
		flags.StringVar(&fstarTag, "fstar", "", "F* nightly override (nightly or nightly-YYYY-MM-DD)")
		flags.BoolVar(&runGC, "gc", false, "remove unreferenced F* toolchains and caches after install")
	}
	if command == "uninstall" {
		flags.BoolVar(&uninstallAll, "all", false, "uninstall all C# versions for the current platform")
		flags.BoolVar(&runGC, "gc", false, "remove unreferenced F* toolchains and caches after uninstall")
	}
	if command == "install" || command == "init" {
		flags.StringVar(&nugetConfig, "nuget-config", "", "NuGet.Config for dependency restore")
	}
	if command == "init" {
		flags.StringVar(&projectFile, "project", "", "existing .csproj (default: the only .csproj in the current directory)")
	}
	if err := flags.Parse(args[2:]); err != nil {
		return err
	}
	if command != "run" && flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	if command == "run" && flags.NArg() == 0 {
		return fmt.Errorf("run requires palcs arguments after -- (for example: -- verify Identity.cs)")
	}
	home, err := sys.Home()
	if err != nil {
		return err
	}
	m := manager.New(home, stderr)
	if nugetConfig != "" {
		if feed != "" {
			return fmt.Errorf("--nuget-config applies to source builds; do not combine it with --feed")
		}
		m.NuGetConfig, err = filepath.Abs(nugetConfig)
		if err != nil {
			return err
		}
		info, err := os.Stat(m.NuGetConfig)
		if err != nil {
			return fmt.Errorf("read --nuget-config: %w", err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("--nuget-config must name a configuration file")
		}
	}
	switch command {
	case "install":
		if feed != "" {
			feed, err = filepath.Abs(feed)
			if err != nil {
				return err
			}
		}
		res, err := m.Install(ctx, manager.InstallOptions{
			Feed:    feed,
			Version: *selection,
			FStar:   fstarTag,
			GC:      runGC,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Installed C# %s for %s (F* %s, Z3 %s)\nLocal packages: %s\n",
			res.Version, res.Platform, res.Nightly, res.Solver, filepath.Join(res.Root, "packages"))
		if res.GC != nil {
			printGCResult(stdout, *res.GC)
		}
	case "uninstall":
		res, err := m.Uninstall(*selection, uninstallAll, runGC)
		if err != nil {
			return err
		}
		if len(res.Removed) == 0 {
			fmt.Fprintf(stdout, "No C# versions installed for %s\n", m.Platform)
		} else {
			for _, ver := range res.Removed {
				fmt.Fprintf(stdout, "Uninstalled C# %s (%s)\n", ver, m.Platform)
			}
		}
		if res.GC != nil {
			printGCResult(stdout, *res.GC)
		}
	case "init":
		result, err := m.Init(ctx, projectFile, *selection)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Initialized %s with C# %s\nProject pin: %s\n", result.Project, result.Version, result.Pin)
	case "doctor":
		s, err := m.Doctor(ctx, *selection)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "C# %s (%s): ready\nF*: %s\nZ3: %s\nExecutable: %s\nLocal packages: %s\n",
			s.Version, s.Platform, s.Nightly, s.Solver, s.FStar, filepath.Join(s.Root, "packages"))
	case "run":
		return m.Run(ctx, *selection, flags.Args(), stdin, stdout, stderr)
	}
	return nil
}

func executeSelf(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "update" {
		return fmt.Errorf("usage: palup self update [--check] [--version TAG] [--force]")
	}
	flags := flag.NewFlagSet("self update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	checkOnly := flags.Bool("check", false, "check for updates without replacing palup")
	target := flags.String("version", "", "specific release tag to install (default: latest)")
	force := flags.Bool("force", false, "update even if already at that version or running a dev build")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	updater := selfupdate.Updater{Repo: repo}
	res, err := updater.Update(ctx, selfupdate.Options{
		CurrentVersion: version,
		TargetVersion:  *target,
		CheckOnly:      *checkOnly,
		Force:          *force,
	})
	if err != nil {
		return err
	}
	switch {
	case *checkOnly && res.UpToDate:
		fmt.Fprintf(stdout, "palup %s is up to date\n", res.CurrentVersion)
	case *checkOnly:
		fmt.Fprintf(stdout, "Update available: %s -> %s\n", res.CurrentVersion, res.LatestVersion)
	case res.UpToDate:
		fmt.Fprintf(stdout, "palup %s is already up to date\n", res.CurrentVersion)
	case res.Updated:
		fmt.Fprintf(stdout, "Updated palup %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.Executable)
	}
	return nil
}

func executeGC(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("gc", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dryRun := flags.Bool("dry-run", false, "show what would be removed without deleting anything")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	home, err := sys.Home()
	if err != nil {
		return err
	}
	m := manager.New(home, stderr)
	res, err := m.GC(*dryRun)
	if err != nil {
		return err
	}
	printGCResult(stdout, res)
	return nil
}

func executeList(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 || (flags.NArg() == 1 && flags.Arg(0) != "csharp") {
		return fmt.Errorf("usage: palup list [csharp]")
	}
	home, err := sys.Home()
	if err != nil {
		return err
	}
	m := manager.New(home, stderr)
	res, err := m.List()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "C# installations (%s):\n", m.Platform)
	if len(res.Tools) == 0 {
		fmt.Fprintln(stdout, "  (none)")
	} else {
		for _, t := range res.Tools {
			solver := t.Solver
			if solver == "" {
				solver = "unknown"
			}
			fmt.Fprintf(stdout, "  %s  (F* %s, Z3 %s)\n", t.Version, t.Nightly, solver)
		}
	}
	fmt.Fprintln(stdout, "F* toolchains:")
	if len(res.Toolchains) == 0 {
		fmt.Fprintln(stdout, "  (none)")
	} else {
		for _, tc := range res.Toolchains {
			state := "in use"
			if !tc.Referenced {
				state = "unreferenced"
			}
			solver := tc.Solver
			if solver == "" {
				solver = "unknown"
			}
			fmt.Fprintf(stdout, "  %s  %s  (Z3 %s, %s)\n", tc.Nightly, tc.Platform, solver, state)
		}
	}
	return nil
}

func printGCResult(w io.Writer, res manager.GCResult) {
	if len(res.Removed) == 0 {
		fmt.Fprintln(w, "Nothing to clean up.")
		return
	}
	verb := "Removed"
	if res.DryRun {
		verb = "Would remove"
	}
	for _, entry := range res.Removed {
		fmt.Fprintf(w, "%s %s: %s (%s)\n", verb, entry.Kind, entry.Path, formatBytes(entry.Bytes))
	}
	if res.DryRun {
		fmt.Fprintf(w, "Would reclaim %s across %d item(s).\n", formatBytes(res.BytesReclaimed), len(res.Removed))
	} else {
		fmt.Fprintf(w, "Reclaimed %s across %d item(s).\n", formatBytes(res.BytesReclaimed), len(res.Removed))
	}
}

func formatBytes(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.1f GiB", float64(b)/gb)
	case b >= mb:
		return fmt.Sprintf("%.1f MiB", float64(b)/mb)
	case b >= kb:
		return fmt.Sprintf("%.1f KiB", float64(b)/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}
