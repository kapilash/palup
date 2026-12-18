package fstar

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	DefaultAPIBase = "https://api.github.com"
	DefaultRepo    = "FStarLang/FStar-nightly"
)

type Artifact struct {
	URL    string
	SHA256 string
	Format string
}

type Release struct {
	Tag      string
	Artifact Artifact
}

type Resolver struct {
	Client  *http.Client
	APIBase string
	Repo    string
	Token   string
}

type platformAsset struct {
	name   string
	format string
}

var platformAssets = map[string]platformAsset{
	"darwin/arm64":  {name: "fstar-Darwin-arm64.tar.gz", format: "tar.gz"},
	"darwin/amd64":  {name: "fstar-Darwin-x86_64.tar.gz", format: "tar.gz"},
	"linux/arm64":   {name: "fstar-Linux-aarch64.tar.gz", format: "tar.gz"},
	"linux/amd64":   {name: "fstar-Linux-x86_64.tar.gz", format: "tar.gz"},
	"windows/amd64": {name: "fstar-Windows_NT-x86_64.zip", format: "zip"},
}

func SupportedPlatform(platform string) bool {
	_, ok := platformAssets[platform]
	return ok
}

func AssetForPlatform(platform string) (name, format string, err error) {
	a, ok := platformAssets[platform]
	if !ok {
		return "", "", fmt.Errorf("no native F* bundle for %s", platform)
	}
	return a.name, a.format, nil
}

// NormalizeTag normalizes a nightly F* selector:
//   - "" or "nightly" -> "nightly" (floating latest)
//   - "YYYY-MM-DD" or "nightly-YYYY-MM-DD" -> "nightly-YYYY-MM-DD"
func NormalizeTag(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" || s == "nightly" {
		return "nightly", nil
	}
	date := strings.TrimPrefix(s, "nightly-")
	if len(date) != len("2006-01-02") {
		return "", fmt.Errorf("invalid F* nightly version %q (expected nightly or nightly-YYYY-MM-DD)", input)
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return "", fmt.Errorf("invalid F* nightly version %q (expected nightly or nightly-YYYY-MM-DD)", input)
	}
	return "nightly-" + date, nil
}

func IsFloating(tag string) bool {
	return tag == "" || tag == "nightly"
}

// ParseZ3Version parses the output of `z3 --version` (e.g. "Z3 version 5.3.0 - 64 bit")
// and returns the version string (e.g. "5.3.0").
func ParseZ3Version(output string) (string, error) {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	line = strings.TrimSpace(line)
	const prefix = "Z3 version "
	if !strings.HasPrefix(line, prefix) {
		return "", fmt.Errorf("unexpected Z3 version output %q", line)
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	version, _, _ := strings.Cut(rest, " ")
	version = strings.TrimSpace(version)
	if version == "" {
		return "", fmt.Errorf("unexpected Z3 version output %q", line)
	}
	return version, nil
}

// ParseDefaultZ3 extracts the default Z3 version from `fstar.exe --help` output
// (looking for `--z3version` followed by `Default: <version>`).
func ParseDefaultZ3(helpOutput string) (string, bool) {
	lines := strings.Split(helpOutput, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "--z3version") {
			continue
		}
		for j := i + 1; j < len(lines) && j <= i+4; j++ {
			trimmed := strings.TrimSpace(lines[j])
			if strings.HasPrefix(trimmed, "--") {
				break
			}
			if _, after, ok := strings.Cut(trimmed, "Default:"); ok {
				fields := strings.Fields(after)
				if len(fields) > 0 {
					return strings.TrimRight(fields[0], ".,)"), true
				}
			}
		}
	}
	return "", false
}

func (r Resolver) apiBase() string {
	if r.APIBase != "" {
		return strings.TrimRight(r.APIBase, "/")
	}
	return DefaultAPIBase
}

func (r Resolver) repo() string {
	if r.Repo != "" {
		return r.Repo
	}
	return DefaultRepo
}

func (r Resolver) client() *http.Client {
	if r.Client != nil {
		return r.Client
	}
	return http.DefaultClient
}

func (r Resolver) token() string {
	if r.Token != "" {
		return r.Token
	}
	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		return t
	}
	return os.Getenv("GH_TOKEN")
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

func (r Resolver) Resolve(ctx context.Context, tag, platform string) (Release, error) {
	assetName, format, err := AssetForPlatform(platform)
	if err != nil {
		return Release{}, err
	}
	normalized, err := NormalizeTag(tag)
	if err != nil {
		return Release{}, err
	}
	endpoint := r.apiBase() + "/repos/" + r.repo() + "/releases/latest"
	if !IsFloating(normalized) {
		endpoint = r.apiBase() + "/repos/" + r.repo() + "/releases/tags/" + normalized
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "palup")
	if tok := r.token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := r.client().Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("resolve F* release %s: %w", normalized, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("resolve F* release %s: %s", normalized, res.Status)
	}
	var rel githubRelease
	if err := json.NewDecoder(res.Body).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("decode F* release metadata: %w", err)
	}
	if rel.TagName == "" {
		return Release{}, fmt.Errorf("F* release metadata missing tag_name")
	}
	if !IsFloating(normalized) && rel.TagName != normalized {
		return Release{}, fmt.Errorf("expected F* release tag %s, got %s", normalized, rel.TagName)
	}
	for _, asset := range rel.Assets {
		if asset.Name != assetName {
			continue
		}
		if asset.BrowserDownloadURL == "" {
			return Release{}, fmt.Errorf("F* release %s asset %s missing download URL", rel.TagName, assetName)
		}
		digest, err := parseSHA256Digest(asset.Digest)
		if err != nil {
			return Release{}, fmt.Errorf("F* release %s asset %s: %w", rel.TagName, assetName, err)
		}
		return Release{
			Tag: rel.TagName,
			Artifact: Artifact{
				URL:    asset.BrowserDownloadURL,
				SHA256: digest,
				Format: format,
			},
		}, nil
	}
	return Release{}, fmt.Errorf("F* release %s has no asset %s for %s", rel.TagName, assetName, platform)
}

func parseSHA256Digest(digest string) (string, error) {
	if !strings.HasPrefix(digest, "sha256:") {
		return "", fmt.Errorf("missing sha256 digest in release metadata (got %q)", digest)
	}
	hexPart := strings.ToLower(strings.TrimPrefix(digest, "sha256:"))
	b, err := hex.DecodeString(hexPart)
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("invalid sha256 digest %q", digest)
	}
	return hexPart, nil
}
