// Command verify checks the real archive-accounting core and a failing mutation.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kapilash/palup/internal/sys"
)

func main() {
	palgo := flag.String("palgo-root", "../pal-go", "local pal-go checkout")
	fstar := flag.String("fstar-home", os.Getenv("FSTAR_HOME"), "F*/Pulse root (default: FSTAR_HOME or pal-go/tools/fstar)")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "verify: expected flags only; see -help")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := verify(ctx, *palgo, *fstar); err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		os.Exit(1)
	}
}

func mutate(source []byte) ([]byte, error) {
	const guard = "size > MaxBytes-total"
	if bytes.Count(source, []byte(guard)) != 1 {
		return nil, fmt.Errorf("expected exactly one cumulative-size guard; update the negative control deliberately")
	}
	return bytes.Replace(source, []byte(guard), []byte("size > MaxBytes"), 1), nil
}

func modules(out string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(out, "TranslationErrors.fst")); !os.IsNotExist(err) {
		return nil, fmt.Errorf("translation sentinel exists or cannot be checked: %s", out)
	}
	data, err := os.ReadFile(filepath.Join(out, "order.txt"))
	if err != nil {
		return nil, err
	}
	var result []string
	for _, name := range strings.Fields(string(data)) {
		ext := filepath.Ext(name)
		if filepath.Base(name) != name || strings.ContainsAny(name, `/\:`) || (ext != ".fst" && ext != ".fsti") {
			return nil, fmt.Errorf("invalid generated module %q", name)
		}
		result = append(result, filepath.Join(out, name))
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("translation produced no proof modules")
	}
	return result, nil
}

func proofFailure(log []byte) bool {
	return bytes.Contains(log, []byte("Error 19 ")) &&
		(bytes.Contains(log, []byte("Failed to prove pure property")) ||
			bytes.Contains(log, []byte("Could not prove post-condition")))
}

func verify(ctx context.Context, palgoRoot, fstarHome string) error {
	repo, err := os.Getwd()
	if err != nil {
		return err
	}
	palgoRoot, err = filepath.Abs(palgoRoot)
	if err != nil {
		return err
	}
	if fstarHome == "" {
		fstarHome = filepath.Join(palgoRoot, "tools", "fstar")
	}
	fstarHome, err = filepath.Abs(fstarHome)
	if err != nil {
		return err
	}
	fstar := filepath.Join(fstarHome, "bin", "fstar.exe")
	source, err := os.ReadFile(filepath.Join(repo, "internal", "archivebudget", "budget.go"))
	if err != nil {
		return fmt.Errorf("run from the palup repository root: %w", err)
	}
	for _, file := range []string{fstar, filepath.Join(palgoRoot, "cmd", "palgo", "main.go")} {
		if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("missing prerequisite %s; supply compatible local PAL-Go and F*/Pulse checkouts", file)
		}
	}
	badSource, err := mutate(source)
	if err != nil {
		return err
	}
	parent := filepath.Join(repo, "bin", "proof")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, "run-")
	if err != nil {
		return err
	}
	fmt.Println("Proof artifacts:", work)
	env := sys.WithEnv(os.Environ(), map[string]string{"GOWORK": "off"})
	run := func(dir, exe string, args ...string) error {
		return sys.Run(ctx, sys.Command{
			Exe: exe, Args: args, Dir: dir, Env: env, Stdout: os.Stdout, Stderr: os.Stderr,
		})
	}
	negative := filepath.Join(work, "negative")
	if err := os.Mkdir(negative, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(negative, "budget.go"), badSource, 0600); err != nil {
		return err
	}
	if err := run(negative, "go", "mod", "init", "example.com/palup-proof-negative"); err != nil {
		return err
	}
	if err := run(work, "go", "work", "init", repo, palgoRoot, negative); err != nil {
		return err
	}
	env = sys.WithEnv(env, map[string]string{"GOWORK": filepath.Join(work, "go.work")})
	palgo := filepath.Join(work, "palgo")
	if runtime.GOOS == "windows" {
		palgo += ".exe"
	}
	if err := run(palgoRoot, "go", "build", "-o", palgo, "./cmd/palgo"); err != nil {
		return fmt.Errorf("build local palgo: %w", err)
	}
	if err := run(repo, fstar, "--version"); err != nil {
		return err
	}
	library := filepath.Join(work, "library")
	if err := os.Mkdir(library, 0700); err != nil {
		return err
	}
	includes := []string{"--include", filepath.Join(palgoRoot, "pulse"),
		"--include", filepath.Join(palgoRoot, "pulse", "conc"), "--include", library}
	// Check the numeric core's PAL-Go support implementations, not just interfaces.
	for _, name := range []string{"Pulse.Lib.Go.Arith.fsti", "Pulse.Lib.Go.Arith.fst", "Pulse.Lib.Go.Seq.fst"} {
		args := append([]string{"--cache_checked_modules", "--cache_dir", library,
			"--already_cached", "Prims,FStar,Pulse,-Pulse.Lib.Go,-Pulse.Lib.Conc"}, includes...)
		args = append(args, filepath.Join(palgoRoot, "pulse", name))
		if err := run(repo, fstar, args...); err != nil {
			return fmt.Errorf("verify PAL-Go support %s: %w", name, err)
		}
	}
	for _, variant := range []string{"positive", "negative"} {
		dir, pkg := repo, "./internal/archivebudget"
		if variant == "negative" {
			dir, pkg = negative, "."
			if err := run(dir, "go", "build", "."); err != nil {
				return fmt.Errorf("negative control must remain valid Go: %w", err)
			}
		}
		out, cache := filepath.Join(work, variant+"-out"), filepath.Join(work, variant+"-cache")
		if err := run(dir, palgo, "-no-trusted", "-o", out, pkg); err != nil {
			return fmt.Errorf("%s translation failed (not a proof rejection): %w", variant, err)
		}
		files, err := modules(out)
		if err != nil {
			return err
		}
		if err := os.Mkdir(cache, 0700); err != nil {
			return err
		}
		rejected := false
		for _, file := range files {
			args := append([]string{"--cache_checked_modules", "--cache_dir", cache,
				"--already_cached", "Prims,FStar,Pulse",
				"--using_facts_from", "* -FStar.BitVector -Pulse.Lib.Go.Arith.pow2_64_val",
				"--z3rlimit", "10", "--z3refresh"}, includes...)
			args = append(args, "--include", out, "--include", cache, file)
			if variant == "positive" {
				if err := run(repo, fstar, args...); err != nil {
					return fmt.Errorf("real accounting proof failed: %w", err)
				}
				continue
			}
			var log bytes.Buffer
			err := sys.Run(ctx, sys.Command{
				Exe: fstar, Args: args, Dir: repo, Env: env, Stdout: &log, Stderr: &log,
			})
			if writeErr := os.WriteFile(filepath.Join(work, "negative.log"), log.Bytes(), 0600); writeErr != nil {
				return writeErr
			}
			if err == nil {
				continue
			}
			var exit *exec.ExitError
			if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() != 1 || !proofFailure(log.Bytes()) {
				return fmt.Errorf("negative control failed for an unexpected reason: %w\n%s", err, log.String())
			}
			rejected = true
			break
		}
		if variant == "negative" && !rejected {
			return fmt.Errorf("negative control unexpectedly verified")
		}
		fmt.Printf("PASS %s: %s\n", variant, map[string]string{
			"positive": "real installer accounting verified",
			"negative": "Go-compilable broken accounting rejected by Pulse",
		}[variant])
	}
	return nil
}
