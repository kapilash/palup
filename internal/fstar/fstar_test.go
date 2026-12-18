package fstar

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeTag(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "nightly", true},
		{"nightly", "nightly", true},
		{"2026-12-16", "nightly-2026-12-16", true},
		{"nightly-2026-12-16", "nightly-2026-12-16", true},
		{"  2026-12-16\n", "nightly-2026-12-16", true},
		{"nightly-2026-13-40", "", false},
		{"v2026.12.16", "", false},
		{"latest", "", false},
	}
	for _, c := range cases {
		got, err := NormalizeTag(c.in)
		if c.ok && (err != nil || got != c.want) {
			t.Errorf("NormalizeTag(%q) = (%q, %v), want (%q, nil)", c.in, got, err, c.want)
		}
		if !c.ok && err == nil {
			t.Errorf("NormalizeTag(%q) succeeded with %q, want error", c.in, got)
		}
	}
}

func TestParseZ3Version(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"Z3 version 5.3.0", "5.3.0", true},
		{"Z3 version 4.13.3 - 64 bit\n", "4.13.3", true},
		{"not z3", "", false},
		{"Z3 version ", "", false},
	}
	for _, c := range cases {
		got, err := ParseZ3Version(c.in)
		if c.ok && (err != nil || got != c.want) {
			t.Errorf("ParseZ3Version(%q) = (%q, %v), want (%q, nil)", c.in, got, err, c.want)
		}
		if !c.ok && err == nil {
			t.Errorf("ParseZ3Version(%q) succeeded with %q, want error", c.in, got)
		}
	}
}

func TestParseDefaultZ3(t *testing.T) {
	help := "--z3version <version>\n    Set the version of Z3 that is to be used. Default: 5.3.0\n--locate_z3 <version>\n"
	got, ok := ParseDefaultZ3(help)
	if !ok || got != "5.3.0" {
		t.Fatalf("ParseDefaultZ3: got (%q, %v), want (5.3.0, true)", got, ok)
	}
	if _, ok := ParseDefaultZ3("--other\n"); ok {
		t.Fatal("ParseDefaultZ3 unexpectedly matched")
	}
}

func TestResolverLatestAndPinned(t *testing.T) {
	sha := strings.Repeat("a", 64)
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "nightly-2026-12-16",
			"assets": []map[string]any{
				{
					"name":                 "fstar-Linux-x86_64.tar.gz",
					"browser_download_url": "https://example.invalid/fstar-Linux-x86_64.tar.gz",
					"digest":               "sha256:" + sha,
				},
			},
		})
	}))
	defer server.Close()

	res := Resolver{Client: server.Client(), APIBase: server.URL, Token: "tok123"}

	rel, err := res.Resolve(context.Background(), "nightly", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/repos/FStarLang/FStar-nightly/releases/latest" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if gotAuth != "Bearer tok123" {
		t.Fatalf("unexpected auth header: %q", gotAuth)
	}
	if rel.Tag != "nightly-2026-12-16" || rel.Artifact.SHA256 != sha || rel.Artifact.Format != "tar.gz" {
		t.Fatalf("unexpected release: %+v", rel)
	}

	rel, err = res.Resolve(context.Background(), "2026-12-16", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/repos/FStarLang/FStar-nightly/releases/tags/nightly-2026-12-16" {
		t.Fatalf("unexpected pinned path: %s", gotPath)
	}
	if rel.Tag != "nightly-2026-12-16" {
		t.Fatalf("unexpected tag: %s", rel.Tag)
	}
}

func TestResolverRejectsMissingDigest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "nightly-2026-12-16",
			"assets": []map[string]any{
				{
					"name":                 "fstar-Linux-x86_64.tar.gz",
					"browser_download_url": "https://example.invalid/fstar.tar.gz",
				},
			},
		})
	}))
	defer server.Close()

	res := Resolver{Client: server.Client(), APIBase: server.URL}
	if _, err := res.Resolve(context.Background(), "nightly", "linux/amd64"); err == nil || !strings.Contains(err.Error(), "missing sha256 digest") {
		t.Fatalf("expected missing digest error, got: %v", err)
	}
}
