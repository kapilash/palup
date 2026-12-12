package csharp

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kapilash/palup/internal/sys"
)

func Build(ctx context.Context, run sys.Runner, source, feed, packageCache, version string, output io.Writer) error {
	work := filepath.Dir(source)
	if err := os.WriteFile(filepath.Join(work, "global.json"), []byte(
		`{"sdk":{"version":"10.0.100","rollForward":"latestFeature","allowPrerelease":false}}`), 0600); err != nil {
		return err
	}
	config := filepath.Join(work, "NuGet.Config")
	if err := os.WriteFile(config, []byte(
		`<configuration><packageSources><clear/><add key="nuget.org" value="https://api.nuget.org/v3/index.json"/></packageSources><fallbackPackageFolders><clear/></fallbackPackageFolders></configuration>`), 0600); err != nil {
		return err
	}
	env := sys.WithEnv(os.Environ(), map[string]string{
		"NUGET_PACKAGES":                            packageCache,
		"RestoreConfigFile":                         config,
		"DOTNET_CLI_TELEMETRY_OPTOUT":               "1",
		"DOTNET_SKIP_FIRST_TIME_EXPERIENCE":         "1",
		"DOTNET_CLI_WORKLOAD_UPDATE_NOTIFY_DISABLE": "true",
	})
	for _, project := range []struct{ path, id string }{
		{filepath.Join("src", "Pal.Tool"), ToolPackage},
		{filepath.Join("src", "Pal.Annotations"), AnnotationsPackage},
	} {
		args := []string{"pack", project.path, "-c", "Release", "-o", feed, "--nologo",
			"--disable-build-servers", "--verbosity", "quiet", "-p:PackageVersion=" + version}
		if project.id == AnnotationsPackage {
			// A global PackageId override on Pal.Tool also renames its project references.
			args = append(args, "-p:PackageId="+project.id)
		}
		if err := run(ctx, sys.Command{
			Exe: "dotnet", Dir: source, Env: env, Stdout: output, Stderr: output,
			Args: args,
		}); err != nil {
			return fmt.Errorf("build %s from pinned C# source: %w", project.id, err)
		}
	}
	return nil
}
