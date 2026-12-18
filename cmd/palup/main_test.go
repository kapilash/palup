package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/csharp"
)

func TestInstallWithoutFeedReportsMissingSDK(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PALUP_HOME", home)
	t.Setenv("PATH", t.TempDir())
	err := execute(context.Background(), []string{"install", "csharp"}, nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), csharp.SDKDownloadURL) {
		t.Fatalf("no-feed install did not reach SDK detection: %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatal("missing SDK caused installation writes")
	}
}

func TestNuGetConfigValidationPrecedesInstallation(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("PALUP_HOME", home)
	t.Setenv("PATH", t.TempDir())
	config := filepath.Join(dir, "company.config")
	if err := os.WriteFile(config, []byte("<configuration/>"), 0600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--nuget-config", filepath.Join(dir, "missing.config")}, "read --nuget-config"},
		{[]string{"--nuget-config", dir}, "must name a configuration file"},
		{[]string{"--nuget-config", config, "--feed", dir, "--version", "1.0.0"}, "do not combine"},
		{[]string{"--nuget-config", config}, csharp.SDKDownloadURL},
	}
	for _, c := range cases {
		err := execute(context.Background(), append([]string{"install", "csharp"}, c.args...), nil, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("arguments %v: got %v, want %s", c.args, err, c.want)
		}
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatal("invalid configuration options caused installation writes")
	}
}

func TestInitAcceptsProjectAndConfigWithoutInstalling(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("PALUP_HOME", home)
	t.Setenv("PATH", t.TempDir())
	project := filepath.Join(dir, "Existing.csproj")
	original := []byte("<Project/>")
	if err := os.WriteFile(project, original, 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "company.config")
	if err := os.WriteFile(config, []byte("<configuration/>"), 0600); err != nil {
		t.Fatal(err)
	}
	err := execute(context.Background(), []string{
		"init", "csharp", "--project", project, "--nuget-config", config,
	}, nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no C# installation") {
		t.Fatalf("init flags did not reach installed-toolchain selection: %v", err)
	}
	after, err := os.ReadFile(project)
	if err != nil || string(after) != string(original) {
		t.Fatalf("uninstalled init changed project: %s %v", after, err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatal("init unexpectedly tried to install a toolchain")
	}
	if _, err := os.Stat(filepath.Join(dir, ".palup.json")); !os.IsNotExist(err) {
		t.Fatal("uninstalled init published a project pin")
	}
}

func TestListAndGCCommandsOnEmptyHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PALUP_HOME", home)
	if err := execute(context.Background(), []string{"list"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if err := execute(context.Background(), []string{"list", "csharp"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("list csharp failed: %v", err)
	}
	if err := execute(context.Background(), []string{"gc", "--dry-run"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("gc --dry-run failed: %v", err)
	}
	if err := execute(context.Background(), []string{"uninstall", "csharp"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("uninstall without --version or --all succeeded")
	}
	if err := execute(context.Background(), []string{"self", "update"}, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "dev build") {
		t.Fatalf("self update on dev build did not refuse: %v", err)
	}
	if err := execute(context.Background(), []string{"self"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("self without subcommand succeeded")
	}
}
