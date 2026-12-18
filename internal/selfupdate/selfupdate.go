package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kapilash/palup/internal/sys"
)

const (
	DefaultAPIBase = "https://api.github.com"
	DefaultRepo    = "kapilash/palup"
)

var platformAssets = map[string]string{
	"darwin/arm64":  "palup-darwin-arm64",
	"darwin/amd64":  "palup-darwin-amd64",
	"linux/arm64":   "palup-linux-arm64",
	"linux/amd64":   "palup-linux-amd64",
	"windows/amd64": "palup-windows-amd64.exe",
}

type Release struct {
	Tag    string
	URL    string
	SHA256 string
}

type Updater struct {
	Client   *http.Client
	APIBase  string
	Repo     string
	Token    string
	Platform string
	GOOS     string
	Execute  sys.Runner
}

type Options struct {
	CurrentVersion string
	TargetVersion  string
	ExecutablePath string
	CheckOnly      bool
	Force          bool
}

type Result struct {
	CurrentVersion string
	LatestVersion  string
	Updated        bool
	UpToDate       bool
	Executable     string
}

func AssetForPlatform(platform string) (string, error) {
	name, ok := platformAssets[platform]
	if !ok {
		return "", fmt.Errorf("no prebuilt palup binary for %s", platform)
	}
	return name, nil
}

func (u Updater) apiBase() string {
	if u.APIBase != "" {
		return strings.TrimRight(u.APIBase, "/")
	}
	return DefaultAPIBase
}

func (u Updater) repo() string {
	if u.Repo != "" {
		return u.Repo
	}
	if env := os.Getenv("PALUP_RELEASE_REPO"); env != "" {
		return env
	}
	return DefaultRepo
}

func (u Updater) platform() string {
	if u.Platform != "" {
		return u.Platform
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

func (u Updater) goos() string {
	if u.GOOS != "" {
		return u.GOOS
	}
	return runtime.GOOS
}

func (u Updater) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return http.DefaultClient
}

func (u Updater) runner() sys.Runner {
	if u.Execute != nil {
		return u.Execute
	}
	return sys.Run
}

func (u Updater) token() string {
	if u.Token != "" {
		return u.Token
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

func (u Updater) Resolve(ctx context.Context, targetVersion string) (Release, error) {
	platform := u.platform()
	assetName, err := AssetForPlatform(platform)
	if err != nil {
		return Release{}, err
	}
	endpoint := u.apiBase() + "/repos/" + u.repo() + "/releases/latest"
	if targetVersion != "" {
		endpoint = u.apiBase() + "/repos/" + u.repo() + "/releases/tags/" + targetVersion
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "palup")
	if tok := u.token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := u.client().Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("check palup releases: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("check palup releases (%s): %s", endpoint, res.Status)
	}
	var rel githubRelease
	if err := json.NewDecoder(res.Body).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("decode palup release metadata: %w", err)
	}
	if rel.TagName == "" {
		return Release{}, fmt.Errorf("palup release metadata missing tag_name")
	}
	for _, asset := range rel.Assets {
		if asset.Name != assetName {
			continue
		}
		if asset.BrowserDownloadURL == "" {
			return Release{}, fmt.Errorf("palup release %s asset %s missing download URL", rel.TagName, assetName)
		}
		digest, err := parseSHA256Digest(asset.Digest)
		if err != nil {
			return Release{}, fmt.Errorf("palup release %s asset %s: %w", rel.TagName, assetName, err)
		}
		return Release{
			Tag:    rel.TagName,
			URL:    asset.BrowserDownloadURL,
			SHA256: digest,
		}, nil
	}
	return Release{}, fmt.Errorf("palup release %s has no asset %s for %s", rel.TagName, assetName, platform)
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

func (u Updater) Update(ctx context.Context, opts Options) (Result, error) {
	res := Result{CurrentVersion: opts.CurrentVersion}
	if opts.CurrentVersion == "dev" && !opts.CheckOnly && !opts.Force {
		return res, fmt.Errorf("refusing to self-update a dev build; pass --force to replace it anyway")
	}
	rel, err := u.Resolve(ctx, opts.TargetVersion)
	if err != nil {
		return res, err
	}
	res.LatestVersion = rel.Tag
	if opts.CurrentVersion == rel.Tag && !opts.Force {
		res.UpToDate = true
		return res, nil
	}
	if opts.CheckOnly {
		res.UpToDate = opts.CurrentVersion == rel.Tag
		return res, nil
	}

	exePath := opts.ExecutablePath
	if exePath == "" {
		rawExe, err := os.Executable()
		if err != nil {
			return res, fmt.Errorf("locate current executable: %w", err)
		}
		exePath, err = filepath.EvalSymlinks(rawExe)
		if err != nil {
			return res, fmt.Errorf("resolve current executable symlink: %w", err)
		}
	}
	res.Executable = exePath

	info, err := os.Stat(exePath)
	if err != nil {
		return res, fmt.Errorf("stat current executable: %w", err)
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0755
	}

	dir := filepath.Dir(exePath)
	staged, err := u.downloadStaged(ctx, dir, rel.URL, rel.SHA256, mode)
	if err != nil {
		return res, err
	}
	defer os.Remove(staged)

	if err := u.verifyBinary(ctx, staged, rel.Tag); err != nil {
		return res, err
	}

	if err := replaceBinary(exePath, staged, u.goos() == "windows"); err != nil {
		return res, fmt.Errorf("replace %s (if installed via a package manager or system directory, update it there instead): %w", exePath, err)
	}
	res.Updated = true
	return res, nil
}

func (u Updater) downloadStaged(ctx context.Context, dir, url, wantSHA string, mode os.FileMode) (string, error) {
	f, err := os.CreateTemp(dir, ".palup-update-*")
	if err != nil {
		return "", fmt.Errorf("stage update in %s (directory must be writable): %w", dir, err)
	}
	staged := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(staged)
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		f.Close()
		return "", err
	}
	req.Header.Set("User-Agent", "palup")
	res, err := u.client().Do(req)
	if err != nil {
		f.Close()
		return "", fmt.Errorf("download palup binary: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		f.Close()
		return "", fmt.Errorf("download palup binary: %s", res.Status)
	}
	h := sha256.New()
	const limit = 100 << 20 // 100 MiB
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, limit+1))
	chmodErr := f.Chmod(mode)
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if chmodErr != nil {
		return "", chmodErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > limit {
		return "", fmt.Errorf("downloaded binary exceeds 100 MiB limit")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA {
		return "", fmt.Errorf("SHA256 mismatch for %s: expected %s, got %s", url, wantSHA, got)
	}
	cleanup = false
	return staged, nil
}

func (u Updater) verifyBinary(ctx context.Context, path, wantTag string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out, stderr bytes.Buffer
	if err := u.runner()(ctx, sys.Command{
		Exe:    path,
		Args:   []string{"--version"},
		Stdout: &out,
		Stderr: &stderr,
	}); err != nil {
		return fmt.Errorf("verify downloaded palup binary: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	got := strings.TrimSpace(out.String())
	want := "palup " + wantTag
	if got != want {
		return fmt.Errorf("downloaded binary reported %q, expected %q", got, want)
	}
	return nil
}

func replaceBinary(exePath, staged string, windowsMode bool) error {
	if !windowsMode {
		return os.Rename(staged, exePath)
	}
	oldPath := exePath + ".old"
	if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(exePath, oldPath); err != nil {
		return err
	}
	if err := os.Rename(staged, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return err
	}
	return nil
}

// CleanupOld removes any leftover `.old` executable left behind by a Windows self-update.
func CleanupOld() {
	rawExe, err := os.Executable()
	if err != nil {
		return
	}
	exePath, err := filepath.EvalSymlinks(rawExe)
	if err != nil {
		exePath = rawExe
	}
	_ = os.Remove(exePath + ".old")
}
