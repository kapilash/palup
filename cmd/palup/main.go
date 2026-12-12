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
  palup install csharp --feed DIR --version VERSION
  palup doctor csharp [--version VERSION]
  palup run csharp [--version VERSION] -- <palcs arguments>
  palup --version

Developer preview: requires the .NET 10 SDK and a flat local NuGet feed
containing matching FStarLang.PalCSharp.Tool and Annotations packages.
PALUP_HOME overrides the per-user installation directory.
No project files, shell profiles, or system SDKs are modified.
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
		return fmt.Errorf("expected install, doctor, or run followed by csharp; see palup --help")
	}
	command := args[0]
	if command != "install" && command != "doctor" && command != "run" {
		return fmt.Errorf("unknown command %q; see palup --help", command)
	}
	flags := flag.NewFlagSet(command+" csharp", flag.ContinueOnError)
	flags.SetOutput(stderr)
	selection := flags.String("version", "", "exact C# package version")
	var feed string
	if command == "install" {
		flags.StringVar(&feed, "feed", "", "flat local NuGet feed directory")
	}
	if err := flags.Parse(args[2:]); err != nil {
		return err
	}
	if command != "run" && flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	if command == "install" && (feed == "" || *selection == "") {
		return fmt.Errorf("install requires --feed DIR and --version VERSION")
	}
	if command == "run" && flags.NArg() == 0 {
		return fmt.Errorf("run requires palcs arguments after -- (for example: -- verify Identity.cs)")
	}
	home, err := sys.Home()
	if err != nil {
		return err
	}
	m := manager.New(home, stderr)
	switch command {
	case "install":
		feed, err := filepath.Abs(feed)
		if err != nil {
			return err
		}
		root, err := m.Install(ctx, feed, *selection)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Installed C# %s for %s\nLocal packages: %s\n", *selection, m.Platform, filepath.Join(root, "packages"))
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
