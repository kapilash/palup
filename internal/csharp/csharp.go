package csharp

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kapilash/palup/internal/sys"
)

const ToolPackage = "FStarLang.PalCSharp.Tool"
const AnnotationsPackage = "FStarLang.PalCSharp.Annotations"
const SDKDownloadURL = "https://dotnet.microsoft.com/download/dotnet/10.0"

const sdkGuidance = "Install the .NET 10 SDK (not just the runtime) for your OS and architecture:\n" +
	SDKDownloadURL + "\nThen open a new terminal and rerun palup."

type Package struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

func SDK(ctx context.Context, run sys.Runner) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := run(ctx, sys.Command{Exe: "dotnet", Args: []string{"--list-sdks"}, Stdout: &out, Stderr: &out}); err != nil {
		return fmt.Errorf("cannot find a usable .NET SDK: %w\n%s", err, sdkGuidance)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.HasPrefix(fields[0], "10.0.") && !strings.Contains(fields[0], "-") {
			return nil
		}
	}
	installed := strings.TrimSpace(out.String())
	if installed == "" {
		installed = "(none)"
	}
	return fmt.Errorf("the .NET 10 SDK is required; installed SDKs:\n%s\n%s", installed, sdkGuidance)
}

func CopyPackages(feed, destination, version string) ([]Package, error) {
	entries, err := os.ReadDir(feed)
	if err != nil {
		return nil, fmt.Errorf("read local NuGet feed: %w", err)
	}
	if err := os.MkdirAll(destination, 0700); err != nil {
		return nil, err
	}
	var packages []Package
	for _, id := range []string{ToolPackage, AnnotationsPackage} {
		name := id + "." + version + ".nupkg"
		source := ""
		for _, entry := range entries {
			if !entry.IsDir() && strings.EqualFold(entry.Name(), name) {
				if source != "" {
					return nil, fmt.Errorf("ambiguous package %s in local feed", name)
				}
				source = filepath.Join(feed, entry.Name())
			}
		}
		if source == "" {
			return nil, fmt.Errorf("local feed must contain %s (a flat dotnet pack output directory)", name)
		}
		digest, err := copyPackage(source, filepath.Join(destination, name))
		if err != nil {
			return nil, err
		}
		if err := validatePackage(filepath.Join(destination, name), id, version); err != nil {
			return nil, err
		}
		packages = append(packages, Package{Name: name, SHA256: digest})
	}
	return packages, nil
}

func validatePackage(file, id, version string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return fmt.Errorf("invalid NuGet package %s: %w", file, err)
	}
	defer z.Close()
	found := false
	for _, entry := range z.File {
		if filepath.Base(entry.Name) != entry.Name || !strings.HasSuffix(strings.ToLower(entry.Name), ".nuspec") {
			continue
		}
		if found {
			return fmt.Errorf("multiple nuspec files in %s", file)
		}
		found = true
		f, err := entry.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
		f.Close()
		if err != nil {
			return err
		}
		if len(data) > 1<<20 {
			return fmt.Errorf("nuspec exceeds 1 MiB in %s", file)
		}
		var spec struct {
			XMLName  xml.Name `xml:"package"`
			Metadata struct {
				ID      string `xml:"id"`
				Version string `xml:"version"`
			} `xml:"metadata"`
		}
		if err := xml.Unmarshal(data, &spec); err != nil {
			return fmt.Errorf("invalid nuspec in %s: %w", file, err)
		}
		if !strings.EqualFold(spec.Metadata.ID, id) || !strings.EqualFold(spec.Metadata.Version, version) {
			return fmt.Errorf("%s must contain %s version %s, got %s version %s",
				file, id, version, spec.Metadata.ID, spec.Metadata.Version)
		}
	}
	if !found {
		return fmt.Errorf("no nuspec in %s", file)
	}
	return nil
}

func copyPackage(source, destination string) (string, error) {
	src, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(dst, h), src)
	closeErr := dst.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func Install(ctx context.Context, run sys.Runner, stage, version string, output io.Writer) (string, error) {
	cache, err := os.MkdirTemp("", "palup-nuget-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(cache)
	var source bytes.Buffer
	if err := xml.EscapeText(&source, []byte(filepath.Join(stage, "packages"))); err != nil {
		return "", err
	}
	config := filepath.Join(cache, "NuGet.Config")
	content := `<configuration><packageSources><clear/><add key="palup-local" value="` +
		source.String() + `"/></packageSources><fallbackPackageFolders><clear/></fallbackPackageFolders></configuration>`
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		return "", err
	}
	env := sys.WithEnv(os.Environ(), map[string]string{
		"NUGET_PACKAGES":                    filepath.Join(cache, "packages"),
		"DOTNET_CLI_TELEMETRY_OPTOUT":       "1",
		"DOTNET_SKIP_FIRST_TIME_EXPERIENCE": "1",
	})
	err = run(ctx, sys.Command{
		Exe: "dotnet", Dir: stage, Env: env, Stdout: output, Stderr: output,
		Args: []string{"tool", "install", ToolPackage, "--version", version,
			"--tool-path", filepath.Join(stage, "tool"), "--configfile", config, "--verbosity", "quiet"},
	})
	if err != nil {
		return "", fmt.Errorf("install C# tool from local feed: %w", err)
	}
	var dll string
	err = filepath.WalkDir(filepath.Join(stage, "tool"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == "palcs.dll" && filepath.Base(filepath.Dir(path)) == "any" {
			if dll != "" {
				return fmt.Errorf("installed tool contains multiple palcs.dll entry points")
			}
			dll, err = filepath.Rel(stage, path)
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if dll == "" {
		return "", fmt.Errorf("installed tool does not contain palcs.dll")
	}
	// Invoke the DLL directly: a shim may embed the staging directory's path.
	return dll, nil
}
