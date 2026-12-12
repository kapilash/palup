package csharp

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kapilash/palup/internal/sys"
)

func SelectProject(dir, explicit string) (string, error) {
	if explicit == "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		var candidates []string
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(entry.Name()), ".csproj") {
				candidates = append(candidates, entry.Name())
			}
		}
		if len(candidates) != 1 {
			return "", fmt.Errorf("expected one existing .csproj in %s, found %d; use --project PATH (create a project with dotnet new first if needed)", dir, len(candidates))
		}
		explicit = candidates[0]
	}
	if !filepath.IsAbs(explicit) {
		explicit = filepath.Join(dir, explicit)
	}
	file, err := filepath.Abs(explicit)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(file), ".csproj") {
		return "", fmt.Errorf("--project must name a regular .csproj file, not a symlink or directory")
	}
	return file, nil
}

type projectEvaluation struct {
	Properties map[string]string
	Items      struct {
		References []struct {
			Identity        string
			Version         string
			VersionOverride string
		} `json:"PackageReference"`
		Versions []struct {
			Identity string
			Version  string
		} `json:"PackageVersion"`
	}
}

type ProjectState struct {
	NeedsReference    bool
	AdditionalSources string
}

func projectEnv(config string) []string {
	values := map[string]string{
		"DOTNET_CLI_TELEMETRY_OPTOUT":               "1",
		"DOTNET_SKIP_FIRST_TIME_EXPERIENCE":         "1",
		"DOTNET_CLI_WORKLOAD_UPDATE_NOTIFY_DISABLE": "true",
	}
	if config != "" {
		values["RestoreConfigFile"] = config
	}
	return sys.WithEnv(os.Environ(), values)
}

func msbuildValue(value string) string {
	return strings.NewReplacer("%", "%25", ";", "%3B", ",", "%2C").Replace(value)
}

func evaluateProject(ctx context.Context, run sys.Runner, file, config, configuration, framework string) (projectEvaluation, error) {
	var result projectEvaluation
	args := []string{"msbuild", file, "-nologo", "-nr:false",
		"-getProperty:Configurations,Configuration,TargetFramework,TargetFrameworks,ManagePackageVersionsCentrally,RestoreAdditionalProjectSources",
		"-getItem:PackageReference,PackageVersion"}
	if configuration != "" {
		args = append(args, "-p:Configuration="+msbuildValue(configuration))
	}
	if framework != "" {
		args = append(args, "-p:TargetFramework="+msbuildValue(framework))
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out, stderr bytes.Buffer
	if err := run(ctx, sys.Command{
		Exe: "dotnet", Args: args, Dir: filepath.Dir(file), Env: projectEnv(config), Stdout: &out, Stderr: &stderr,
	}); err != nil {
		return result, fmt.Errorf("inspect C# project: %w: %s%s", err, out.String(), stderr.String())
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		return result, fmt.Errorf("read MSBuild project metadata: %w", err)
	}
	return result, nil
}

func list(value string) []string {
	var result []string
	for _, entry := range strings.Split(value, ";") {
		if entry = strings.TrimSpace(entry); entry != "" {
			result = append(result, entry)
		}
	}
	return result
}

func mentionsAnnotations(data []byte) (bool, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	found := false
	for {
		token, err := d.Token()
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return false, fmt.Errorf("read project XML: %w", err)
		}
		if start, ok := token.(xml.StartElement); ok && strings.EqualFold(start.Name.Local, "PackageReference") {
			for _, attr := range start.Attr {
				if strings.EqualFold(attr.Name.Local, "Include") || strings.EqualFold(attr.Name.Local, "Update") || strings.EqualFold(attr.Name.Local, "Remove") {
					for _, id := range list(attr.Value) {
						if strings.EqualFold(id, AnnotationsPackage) {
							found = true
						}
					}
				}
			}
		}
	}
}

func InspectProject(ctx context.Context, run sys.Runner, file, version, config string, data []byte) (ProjectState, error) {
	var state ProjectState
	declared, err := mentionsAnnotations(data)
	if err != nil {
		return state, err
	}
	first, err := evaluateProject(ctx, run, file, config, "", "")
	if err != nil {
		return state, err
	}
	state.AdditionalSources = first.Properties["RestoreAdditionalProjectSources"]
	configurations := list(first.Properties["Configurations"])
	if active := first.Properties["Configuration"]; !slices.Contains(configurations, active) {
		configurations = append(configurations, active)
	}
	present, absent := false, false
	central := false
	for _, configuration := range configurations {
		evaluation := first
		if configuration != first.Properties["Configuration"] {
			evaluation, err = evaluateProject(ctx, run, file, config, configuration, "")
			if err != nil {
				return state, err
			}
		}
		frameworks := list(evaluation.Properties["TargetFrameworks"])
		if len(frameworks) == 0 {
			frameworks = list(evaluation.Properties["TargetFramework"])
		}
		if len(frameworks) == 0 {
			return state, fmt.Errorf("project must declare TargetFramework or TargetFrameworks")
		}
		for _, framework := range frameworks {
			frame := evaluation
			if framework != evaluation.Properties["TargetFramework"] {
				frame, err = evaluateProject(ctx, run, file, config, configuration, framework)
				if err != nil {
					return state, err
				}
			}
			central = central || strings.EqualFold(frame.Properties["ManagePackageVersionsCentrally"], "true")
			matches := 0
			for _, reference := range frame.Items.References {
				if !strings.EqualFold(reference.Identity, AnnotationsPackage) {
					continue
				}
				matches++
				actual := reference.VersionOverride
				if actual == "" {
					actual = reference.Version
				}
				if actual == "" {
					for _, p := range frame.Items.Versions {
						if strings.EqualFold(p.Identity, AnnotationsPackage) {
							actual = p.Version
						}
					}
				}
				if !strings.EqualFold(actual, version) {
					return state, fmt.Errorf("%s references annotations version %q, but C# %s requires %s; reconcile the reference explicitly",
						file, actual, version, version)
				}
			}
			if matches > 1 {
				return state, fmt.Errorf("duplicate annotations references in %s; reconcile them explicitly", file)
			}
			present = present || matches == 1
			absent = absent || matches == 0
		}
	}
	if present && absent || absent && declared {
		return state, fmt.Errorf("conditional or modified annotations reference in %s; make it consistent across configurations and target frameworks first", file)
	}
	if absent && central {
		return state, fmt.Errorf("%s uses central package management; add the matching annotations reference and central version %s explicitly, then rerun init", file, version)
	}
	state.NeedsReference = absent
	return state, nil
}

func AddAnnotations(ctx context.Context, run sys.Runner, file, version, config string, output io.Writer) error {
	if err := run(ctx, sys.Command{
		Exe: "dotnet", Dir: filepath.Dir(file), Env: projectEnv(config), Stdout: output, Stderr: output,
		Args: []string{"add", file, "package", AnnotationsPackage, "--version", version, "--no-restore"},
	}); err != nil {
		return fmt.Errorf("add annotations reference: %w", err)
	}
	return nil
}

func RestoreProject(ctx context.Context, run sys.Runner, file, feed, additionalSources, config string, output io.Writer) error {
	if strings.Contains(feed, ";") {
		return fmt.Errorf("managed package path contains a semicolon, which NuGet source lists cannot represent; choose a PALUP_HOME without semicolons")
	}
	sources := additionalSources
	if sources != "" {
		sources += ";"
	}
	sources += feed
	if err := run(ctx, sys.Command{
		Exe: "dotnet", Dir: filepath.Dir(file), Env: projectEnv(config), Stdout: output, Stderr: output,
		Args: []string{"restore", file, "--disable-build-servers", "--verbosity", "quiet",
			"-p:RestoreAdditionalProjectSources=" + msbuildValue(sources)},
	}); err != nil {
		return fmt.Errorf("restore project with managed annotations: %w; existing NuGet configuration was not changed; check approved sources and package-source mappings", err)
	}
	return nil
}
