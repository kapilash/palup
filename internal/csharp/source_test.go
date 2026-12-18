package csharp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTagVersionRoundTrip(t *testing.T) {
	ver, ok := TagToVersion("olympus/nightly-2026-12-18")
	if !ok || ver != "0.0.0-nightly.20261218" {
		t.Fatalf("TagToVersion: got (%q, %v)", ver, ok)
	}
	tag, ok := VersionToTag(ver)
	if !ok || tag != "olympus/nightly-2026-12-18" {
		t.Fatalf("VersionToTag: got (%q, %v)", tag, ok)
	}
	if _, ok := TagToVersion("olympus/nightly-bad"); ok {
		t.Fatal("accepted invalid tag")
	}
	if _, ok := VersionToTag("1.2.3"); ok {
		t.Fatal("accepted non-nightly version")
	}
}

func TestReadFStarVersion(t *testing.T) {
	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	if err := os.MkdirAll(tools, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "fstar-version.txt"), []byte("2026-12-16\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFStarVersion(dir)
	if err != nil || got != "nightly-2026-12-16" {
		t.Fatalf("ReadFStarVersion: got (%q, %v)", got, err)
	}
	if err := os.WriteFile(filepath.Join(tools, "fstar-source.txt"), []byte("commit=abc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFStarVersion(dir); err == nil || !strings.Contains(err.Error(), "source-built F*") {
		t.Fatalf("expected source-built error, got: %v", err)
	}
}

func TestSourceResolverLatestAndPinned(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/FStarLang/pal-csharp/git/matching-refs/tags/olympus/nightly-":
			json.NewEncoder(w).Encode([]map[string]any{
				{
					"ref":    "refs/tags/olympus/nightly-2026-12-10",
					"object": map[string]any{"type": "commit", "sha": "1111111111111111111111111111111111111111"},
				},
				{
					"ref":    "refs/tags/olympus/nightly-2026-12-18",
					"object": map[string]any{"type": "tag", "sha": "tagobj123", "url": server.URL + "/repos/FStarLang/pal-csharp/git/tags/tagobj123"},
				},
				{
					"ref":    "refs/tags/olympus/nightly-invalid",
					"object": map[string]any{"type": "commit", "sha": "3333333333333333333333333333333333333333"},
				},
			})
		case "/repos/FStarLang/pal-csharp/git/tags/tagobj123":
			json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]any{"type": "commit", "sha": "2222222222222222222222222222222222222222"},
			})
		case "/repos/FStarLang/pal-csharp/git/ref/tags/olympus/nightly-2026-12-10":
			json.NewEncoder(w).Encode(map[string]any{
				"ref":    "refs/tags/olympus/nightly-2026-12-10",
				"object": map[string]any{"type": "commit", "sha": "1111111111111111111111111111111111111111"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	res := SourceResolver{Client: server.Client(), APIBase: server.URL, CodeloadBase: server.URL}

	latest, err := res.Resolve(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if latest.Tag != "olympus/nightly-2026-12-18" || latest.Version != "0.0.0-nightly.20261218" ||
		latest.Commit != "2222222222222222222222222222222222222222" {
		t.Fatalf("unexpected latest: %+v", latest)
	}

	pinned, err := res.Resolve(context.Background(), "0.0.0-nightly.20261210")
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Tag != "olympus/nightly-2026-12-10" || pinned.Commit != "1111111111111111111111111111111111111111" {
		t.Fatalf("unexpected pinned: %+v", pinned)
	}
}
