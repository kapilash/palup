package catalog

import (
	"fmt"
	"regexp"
)

type Artifact struct {
	URL    string
	SHA256 string
	Format string
}

type Source struct {
	Commit   string
	Version  string
	Artifact Artifact
}

type Release struct {
	Nightly   string
	Solver    string
	CSharp    Source
	Platforms map[string]Artifact
}

// Preview pins the complete upstream bundles, not standalone F* executables.
func Preview() Release {
	const base = "https://github.com/FStarLang/FStar-nightly/releases/download/nightly-2026-12-10/"
	return Release{
		Nightly: "nightly-2026-12-10",
		Solver:  "5.3.0",
		CSharp: Source{
			Commit:  "108e16e03cb8cb3af7d5496aa30745f6758d0678",
			Version: "0.0.0-preview.108e16e",
			Artifact: Artifact{
				URL:    "https://codeload.github.com/FStarLang/pal-csharp/tar.gz/108e16e03cb8cb3af7d5496aa30745f6758d0678",
				SHA256: "2ea70d9c5b671b83a2f56c306da3c65268e61af5c8ee3ce814f87cf92cda1ff9",
				Format: "tar.gz",
			},
		},
		Platforms: map[string]Artifact{
			"darwin/arm64": {base + "fstar-Darwin-arm64.tar.gz", "042570a61d57fb80ec623701781b6278576736946d1f62cfbfa03ffb29c8229f", "tar.gz"},
			"darwin/amd64": {base + "fstar-Darwin-x86_64.tar.gz", "68f2afc76b3a120c2994bda924d881b444f04940533e8c7291487db8eb0e5dc1", "tar.gz"},
			"linux/arm64":  {base + "fstar-Linux-aarch64.tar.gz", "850415afd92be947f805001584234853d19a8dffd15e55767f8d8ef7fa213d92", "tar.gz"},
			"linux/amd64":  {base + "fstar-Linux-x86_64.tar.gz", "8a9455600dfbc3b39a6c60ecae6f742fcff2ebfd489d8be1f8799974f006a00c", "tar.gz"},
			"windows/amd64": {base + "fstar-Windows_NT-x86_64.zip",
				"031364fcc9c0184bfb83a60af1903bba21b57340c32b7f8582173f2a8752dfd2", "zip"},
		},
	}
}

func (r Release) Artifact(platform string) (Artifact, error) {
	a, ok := r.Platforms[platform]
	if !ok {
		return Artifact{}, fmt.Errorf("no native F* bundle for %s", platform)
	}
	return a, nil
}

var exactVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)

func ValidateVersion(version string) error {
	if !exactVersion.MatchString(version) {
		return fmt.Errorf("specify an exact package version such as 0.0.0-local.1 (got %q)", version)
	}
	return nil
}
