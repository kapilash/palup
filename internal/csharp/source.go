package csharp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kapilash/palup/internal/fstar"
)

const (
	DefaultAPIBase      = "https://api.github.com"
	DefaultCodeloadBase = "https://codeload.github.com"
	DefaultRepo         = "FStarLang/pal-csharp"

	NightlyTagPrefix     = "olympus/nightly-"
	NightlyVersionPrefix = "0.0.0-nightly."
)

type SourceRelease struct {
	Tag     string
	Commit  string
	Version string
	URL     string
	Format  string
}

type SourceResolver struct {
	Client       *http.Client
	APIBase      string
	CodeloadBase string
	Repo         string
	Token        string
}

// TagToVersion maps "olympus/nightly-2026-12-18" -> "0.0.0-nightly.20261218".
func TagToVersion(tag string) (string, bool) {
	if !strings.HasPrefix(tag, NightlyTagPrefix) {
		return "", false
	}
	date := strings.TrimPrefix(tag, NightlyTagPrefix)
	if len(date) != len("2006-01-02") {
		return "", false
	}
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return "", false
	}
	return NightlyVersionPrefix + t.Format("20060102"), true
}

// VersionToTag maps "0.0.0-nightly.20261218" -> "olympus/nightly-2026-12-18".
func VersionToTag(version string) (string, bool) {
	if !strings.HasPrefix(version, NightlyVersionPrefix) {
		return "", false
	}
	compact := strings.TrimPrefix(version, NightlyVersionPrefix)
	if len(compact) != len("20060102") {
		return "", false
	}
	t, err := time.Parse("20060102", compact)
	if err != nil {
		return "", false
	}
	return NightlyTagPrefix + t.Format("2006-01-02"), true
}

// ReadFStarVersion reads the pinned F* nightly tag from an extracted pal-csharp source tree.
func ReadFStarVersion(sourceRoot string) (string, error) {
	sourcePin := filepath.Join(sourceRoot, "tools", "fstar-source.txt")
	if _, err := os.Stat(sourcePin); err == nil {
		return "", fmt.Errorf("pal-csharp source pins a source-built F* (%s); pass --fstar nightly or --fstar nightly-YYYY-MM-DD to override", sourcePin)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	versionFile := filepath.Join(sourceRoot, "tools", "fstar-version.txt")
	data, err := os.ReadFile(versionFile)
	if err != nil {
		return "", fmt.Errorf("read pal-csharp F* version pin: %w", err)
	}
	tag, err := fstar.NormalizeTag(string(data))
	if err != nil {
		return "", fmt.Errorf("invalid %s: %w", versionFile, err)
	}
	if fstar.IsFloating(tag) {
		return "", fmt.Errorf("%s must specify a dated F* nightly version", versionFile)
	}
	return tag, nil
}

func (r SourceResolver) apiBase() string {
	if r.APIBase != "" {
		return strings.TrimRight(r.APIBase, "/")
	}
	return DefaultAPIBase
}

func (r SourceResolver) codeloadBase() string {
	if r.CodeloadBase != "" {
		return strings.TrimRight(r.CodeloadBase, "/")
	}
	return DefaultCodeloadBase
}

func (r SourceResolver) repo() string {
	if r.Repo != "" {
		return r.Repo
	}
	return DefaultRepo
}

func (r SourceResolver) client() *http.Client {
	if r.Client != nil {
		return r.Client
	}
	return http.DefaultClient
}

func (r SourceResolver) token() string {
	if r.Token != "" {
		return r.Token
	}
	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		return t
	}
	return os.Getenv("GH_TOKEN")
}

type gitRef struct {
	Ref    string `json:"ref"`
	Object struct {
		Type string `json:"type"`
		SHA  string `json:"sha"`
		URL  string `json:"url"`
	} `json:"object"`
}

func (r SourceResolver) getJSON(ctx context.Context, url string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "palup")
	if tok := r.token(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := r.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func (r SourceResolver) derefCommit(ctx context.Context, ref gitRef) (string, error) {
	if ref.Object.Type == "commit" || ref.Object.Type == "" {
		if ref.Object.SHA == "" {
			return "", fmt.Errorf("tag %s missing commit SHA", ref.Ref)
		}
		return ref.Object.SHA, nil
	}
	if ref.Object.Type == "tag" {
		tagURL := ref.Object.URL
		if tagURL == "" {
			tagURL = r.apiBase() + "/repos/" + r.repo() + "/git/tags/" + ref.Object.SHA
		}
		var tagObj struct {
			Object struct {
				Type string `json:"type"`
				SHA  string `json:"sha"`
			} `json:"object"`
		}
		if err := r.getJSON(ctx, tagURL, &tagObj); err != nil {
			return "", fmt.Errorf("resolve annotated tag %s: %w", ref.Ref, err)
		}
		if tagObj.Object.SHA == "" {
			return "", fmt.Errorf("annotated tag %s missing target commit SHA", ref.Ref)
		}
		return tagObj.Object.SHA, nil
	}
	return "", fmt.Errorf("unsupported git object type %q for %s", ref.Object.Type, ref.Ref)
}

// Resolve resolves either the latest olympus/nightly-YYYY-MM-DD tag (when version == "")
// or the exact tag corresponding to a 0.0.0-nightly.YYYYMMDD version.
func (r SourceResolver) Resolve(ctx context.Context, version string) (SourceRelease, error) {
	if version != "" {
		tag, ok := VersionToTag(version)
		if !ok {
			return SourceRelease{}, fmt.Errorf("automatic source installation requires a %sYYYYMMDD version (got %q); use --feed DIR --version VERSION for other packages", NightlyVersionPrefix, version)
		}
		endpoint := r.apiBase() + "/repos/" + r.repo() + "/git/ref/tags/" + tag
		var ref gitRef
		if err := r.getJSON(ctx, endpoint, &ref); err != nil {
			return SourceRelease{}, fmt.Errorf("resolve pal-csharp tag %s: %w", tag, err)
		}
		commit, err := r.derefCommit(ctx, ref)
		if err != nil {
			return SourceRelease{}, err
		}
		return SourceRelease{
			Tag:     tag,
			Commit:  commit,
			Version: version,
			URL:     r.codeloadBase() + "/" + r.repo() + "/tar.gz/" + commit,
			Format:  "tar.gz",
		}, nil
	}

	endpoint := r.apiBase() + "/repos/" + r.repo() + "/git/matching-refs/tags/" + NightlyTagPrefix
	var refs []gitRef
	if err := r.getJSON(ctx, endpoint, &refs); err != nil {
		return SourceRelease{}, fmt.Errorf("list pal-csharp %s* tags: %w", NightlyTagPrefix, err)
	}
	type candidate struct {
		tag     string
		version string
		ref     gitRef
	}
	var candidates []candidate
	for _, ref := range refs {
		tag := strings.TrimPrefix(ref.Ref, "refs/tags/")
		ver, ok := TagToVersion(tag)
		if !ok {
			continue
		}
		candidates = append(candidates, candidate{tag: tag, version: ver, ref: ref})
	}
	if len(candidates) == 0 {
		return SourceRelease{}, fmt.Errorf("no %sYYYY-MM-DD tags found in %s", NightlyTagPrefix, r.repo())
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].tag < candidates[j].tag
	})
	latest := candidates[len(candidates)-1]
	commit, err := r.derefCommit(ctx, latest.ref)
	if err != nil {
		return SourceRelease{}, err
	}
	return SourceRelease{
		Tag:     latest.tag,
		Commit:  commit,
		Version: latest.version,
		URL:     r.codeloadBase() + "/" + r.repo() + "/tar.gz/" + commit,
		Format:  "tar.gz",
	}, nil
}
