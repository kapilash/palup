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
	"github.com/kapilash/palup/internal/sys"
)

var version = "dev"

const usage = `Usage:
  palup install csharp [--nuget-config PATH]
  palup install csharp --feed DIR --version VERSION
  palup init csharp [--project PATH] [--version VERSION] [--nuget-config PATH]
  palup doctor csharp [--version VERSION]
  palup run csharp [--version VERSION] -- <palcs arguments>
  palup --version

Downloads pinned C# source and builds/caches packages with the .NET 10 SDK.
Source builds honor user NuGet settings; use --nuget-config for an explicit file.
Use --feed and --version to supply existing local packages instead.
SDK download: https://dotnet.microsoft.com/download/dotnet/10.0
PALUP_HOME overrides the per-user installation directory.
init adds a matching annotations reference to an existing C# project and pins it.
install, doctor, and run honor the nearest parent .palup.json.
No shell profiles or system SDKs are modified; no dotnet tool is registered.
`

func main() {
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
	if len(args) < 2 || args[1] != "csharp" {
		return fmt.Errorf("expected install, init, doctor, or run followed by csharp; see palup --help")
	}
	command := args[0]
	if command != "install" && command != "init" && command != "doctor" && command != "run" {
		return fmt.Errorf("unknown command %q; see palup --help", command)
	}
	flags := flag.NewFlagSet(command+" csharp", flag.ContinueOnError)
	flags.SetOutput(stderr)
	selection := flags.String("version", "", "exact C# package version")
	var feed, nugetConfig, projectFile string
	if command == "install" {
		flags.StringVar(&feed, "feed", "", "flat local NuGet feed directory")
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
		selected, err := m.InstallVersion(feed, *selection)
		if err != nil {
			return err
		}
		if feed != "" {
			feed, err = filepath.Abs(feed)
			if err != nil {
				return err
			}
		}
		root, err := m.Install(ctx, feed, selected)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Installed C# %s for %s\nLocal packages: %s\n", selected, m.Platform, filepath.Join(root, "packages"))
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
