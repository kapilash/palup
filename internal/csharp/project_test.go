package csharp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/sys"
)

func TestProjectSelection(t *testing.T) {
	dir := t.TempDir()
	if _, err := SelectProject(dir, ""); err == nil {
		t.Fatal("selected absent project")
	}
	for _, name := range []string{"One.csproj", "Two.csproj"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("<Project/>"), 0600); err != nil {
			t.Fatal(err)
		}
		if name == "One.csproj" {
			if file, err := SelectProject(dir, ""); err != nil || file != filepath.Join(dir, name) {
				t.Fatalf("single project: %s %v", file, err)
			}
		}
	}
	if _, err := SelectProject(dir, ""); err == nil {
		t.Fatal("guessed between multiple projects")
	}
	if file, err := SelectProject(dir, "Two.csproj"); err != nil || file != filepath.Join(dir, "Two.csproj") {
		t.Fatalf("explicit project: %s %v", file, err)
	}
}

func TestInspectProjectChecksConfigurationsAndFrameworks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    string
		raw     string
		wantErr string
		wantAdd bool
	}{
		{name: "new reference", wantAdd: true},
		{name: "existing reference", mode: "match"},
		{name: "version mismatch", mode: "mismatch", wantErr: "reconcile"},
		{name: "release-only mismatch", mode: "release-mismatch", wantErr: "reconcile"},
		{name: "active custom configuration mismatch", mode: "active-mismatch", wantErr: "reconcile"},
		{name: "framework mismatch", mode: "framework-mismatch", wantErr: "reconcile"},
		{name: "conditional reference", mode: "conditional", wantErr: "conditional"},
		{name: "inactive declared reference", raw: `<Project><ItemGroup><PackageReference Include="` + AnnotationsPackage + `" Condition="false"/></ItemGroup></Project>`, wantErr: "conditional"},
		{name: "central management needs manual reference", mode: "central", wantErr: "central package management"},
		{name: "existing central reference", mode: "central-match"},
		{name: "duplicate references", mode: "duplicate", wantErr: "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(_ context.Context, c sys.Command) error {
				configuration, framework := "Debug", ""
				if tc.mode == "active-mismatch" {
					configuration = "Custom"
				}
				for _, arg := range c.Args {
					if strings.HasPrefix(arg, "-p:Configuration=") {
						configuration = strings.TrimPrefix(arg, "-p:Configuration=")
					}
					if strings.HasPrefix(arg, "-p:TargetFramework=") {
						framework = strings.TrimPrefix(arg, "-p:TargetFramework=")
					}
				}
				refs, versions := []map[string]string{}, []map[string]string{}
				central := ""
				if strings.HasPrefix(tc.mode, "central") {
					central = "true"
				}
				if tc.mode != "" && tc.mode != "central" && !(tc.mode == "conditional" && framework == "net9.0") {
					version := "1.2.3"
					if tc.mode == "mismatch" || tc.mode == "active-mismatch" && configuration == "Custom" || tc.mode == "release-mismatch" && configuration == "Release" ||
						tc.mode == "framework-mismatch" && framework == "net9.0" {
						version = "9.9.9"
					}
					if tc.mode == "central-match" {
						versions = append(versions, map[string]string{"Identity": AnnotationsPackage, "Version": version})
						version = ""
					}
					refs = append(refs, map[string]string{"Identity": AnnotationsPackage, "Version": version})
					if tc.mode == "duplicate" {
						refs = append(refs, refs[0])
					}
				}
				return json.NewEncoder(c.Stdout).Encode(map[string]any{
					"Properties": map[string]string{
						"Configurations": "Debug;Release", "Configuration": configuration,
						"TargetFrameworks": "net10.0;net9.0", "TargetFramework": framework,
						"ManagePackageVersionsCentrally": central, "RestoreAdditionalProjectSources": "approved",
					},
					"Items": map[string]any{"PackageReference": refs, "PackageVersion": versions},
				})
			}
			raw := tc.raw
			if raw == "" {
				raw = "<Project/>"
			}
			state, err := InspectProject(context.Background(), run, filepath.Join(t.TempDir(), "App.csproj"), "1.2.3", "", []byte(raw))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %s", err, tc.wantErr)
				}
			} else if err != nil || state.NeedsReference != tc.wantAdd || state.AdditionalSources != "approved" {
				t.Fatalf("state %+v, error %v", state, err)
			}
		})
	}
}

func TestProjectRestorePreservesSourcesAndConfiguration(t *testing.T) {
	t.Setenv("RestoreConfigFile", "inherited.config")
	for _, config := range []string{"", "company.config"} {
		run := func(_ context.Context, c sys.Command) error {
			if c.Args[0] != "restore" || slices.Contains(c.Args, "--source") {
				t.Fatalf("restore replaces configured sources: %v", c.Args)
			}

			want := "-p:RestoreAdditionalProjectSources=https://approved.test/feed%3Bexisting%3B/local packages"
			if !slices.Contains(c.Args, want) {
				t.Fatalf("additional sources lost or incorrectly escaped: %v", c.Args)
			}
			wantConfig := config
			if wantConfig == "" {
				wantConfig = "inherited.config"
			}
			if !slices.Contains(c.Env, "RestoreConfigFile="+wantConfig) {
				t.Fatalf("NuGet config not preserved: %v", c.Env)
			}
			return errors.New("blocked source")
		}
		err := RestoreProject(context.Background(), run, "App.csproj", "/local packages",
			"https://approved.test/feed;existing", config, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "package-source mappings") {
			t.Fatalf("missing actionable restore failure: %v", err)
		}
	}
}

func TestProjectRestoreRejectsAmbiguousFeedPath(t *testing.T) {
	run := func(context.Context, sys.Command) error {
		t.Fatal("ambiguous feed path reached NuGet")
		return nil
	}
	err := RestoreProject(context.Background(), run, "App.csproj", "/local;packages", "", "", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "PALUP_HOME without semicolons") {
		t.Fatalf("ambiguous source list not rejected: %v", err)
	}
}
