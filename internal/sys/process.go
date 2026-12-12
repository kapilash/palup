package sys

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type Command struct {
	Exe    string
	Args   []string
	Dir    string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type Runner func(context.Context, Command) error

func Run(ctx context.Context, c Command) error {
	cmd := exec.CommandContext(ctx, c.Exe, c.Args...)
	cmd.Dir, cmd.Env = c.Dir, c.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Stdin, c.Stdout, c.Stderr
	return cmd.Run()
}

func ExitCode(err error) int {
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		return exit.ExitCode()
	}
	return 1
}

func Home() (string, error) {
	if home := os.Getenv("PALUP_HOME"); home != "" {
		return filepath.Abs(home)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "windows":
		if data := os.Getenv("LOCALAPPDATA"); data != "" {
			return filepath.Join(data, "palup"), nil
		}
		return filepath.Join(home, "AppData", "Local", "palup"), nil
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "palup"), nil
	default:
		if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
			return filepath.Join(data, "palup"), nil
		}
		return filepath.Join(home, ".local", "share", "palup"), nil
	}
}

func WithEnv(base []string, values map[string]string) []string {
	env := make([]string, 0, len(base)+len(values))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		replace := false
		for name := range values {
			if strings.EqualFold(key, name) {
				replace = true
				break
			}
		}
		if !replace {
			env = append(env, entry)
		}
	}
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func ToolchainEnv(base []string, fstarHome string) []string {
	env := make([]string, 0, len(base)+2)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "FSTAR") || strings.HasPrefix(key, "Z3") || key == "PALCS_FSTAR" {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "FSTAR_HOME="+fstarHome, "PALCS_FSTAR="+filepath.Join(fstarHome, "bin", "fstar.exe"))
}
