package manager

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kapilash/palup/internal/catalog"
	"github.com/kapilash/palup/internal/csharp"
)

type installation struct {
	Schema       int              `json:"schema"`
	Language     string           `json:"language"`
	Version      string           `json:"version"`
	Platform     string           `json:"platform"`
	Nightly      string           `json:"nightly"`
	ArtifactHash string           `json:"artifact_sha256"`
	ToolDLL      string           `json:"tool_dll"`
	ToolHash     string           `json:"tool_sha256"`
	SourceHash   string           `json:"source_sha256,omitempty"`
	Packages     []csharp.Package `json:"packages"`
}

type cachedFeed struct {
	Schema     int              `json:"schema"`
	Version    string           `json:"version"`
	SourceHash string           `json:"source_sha256"`
	Packages   []csharp.Package `json:"packages"`
}

type toolchain struct {
	Schema       int    `json:"schema"`
	ArtifactHash string `json:"artifact_sha256"`
	FStarHash    string `json:"fstar_sha256"`
	Z3           string `json:"z3"`
	Z3Hash       string `json:"z3_sha256"`
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func readJSON(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing data in %s", path)
	}
	return nil
}

func validHash(hash string) bool {
	b, err := hex.DecodeString(hash)
	return err == nil && len(b) == 32
}

func (i installation) validate(version, platform string, release catalog.Release) error {
	artifact, err := release.Artifact(platform)
	if err != nil {
		return err
	}
	if i.Schema != 1 || i.Language != "csharp" || i.Version != version || i.Platform != platform ||
		i.Nightly != release.Nightly || i.ArtifactHash != artifact.SHA256 ||
		!filepath.IsLocal(i.ToolDLL) || filepath.Base(i.ToolDLL) != "palcs.dll" ||
		!validHash(i.ToolHash) || (i.SourceHash != "" && !validHash(i.SourceHash)) {
		return fmt.Errorf("invalid or incompatible C# installation metadata")
	}
	return validatePackages(i.Packages, version)
}

func validatePackages(packages []csharp.Package, version string) error {
	if len(packages) != 2 {
		return fmt.Errorf("invalid C# package metadata")
	}
	for n, id := range []string{csharp.ToolPackage, csharp.AnnotationsPackage} {
		if packages[n].Name != id+"."+version+".nupkg" || !validHash(packages[n].SHA256) {
			return fmt.Errorf("invalid C# package metadata")
		}
	}
	return nil
}

func samePackages(a, b []csharp.Package) bool {
	if len(a) != len(b) {
		return false
	}
	for n := range a {
		if a[n] != b[n] {
			return false
		}
	}
	return true
}
