package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kapilash/palup/internal/sys"
)

func setupUpdateFixture(t *testing.T, tag string, payload []byte, corruptDigest bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	if corruptDigest {
		digest = strings.Repeat("0", 64)
	}
	downloads := &atomic.Int32{}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/kapilash/palup/releases/latest", "/repos/kapilash/palup/releases/tags/" + tag:
			json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag,
				"assets": []map[string]any{
					{
						"name":                 "palup-linux-amd64",
						"browser_download_url": server.URL + "/download/palup-linux-amd64",
						"digest":               "sha256:" + digest,
					},
				},
			})
		case "/download/palup-linux-amd64":
			downloads.Add(1)
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, downloads
}

func fakeVersionRunner(version string, fail error) sys.Runner {
	return func(_ context.Context, c sys.Command) error {
		if fail != nil {
			return fail
		}
		if len(c.Args) == 1 && c.Args[0] == "--version" {
			fmt.Fprintln(c.Stdout, "palup "+version)
			return nil
		}
		return fmt.Errorf("unexpected args: %v", c.Args)
	}
}

func TestUpdateRefusesDevBuildWithoutForce(t *testing.T) {
	u := Updater{Platform: "linux/amd64"}
	if _, err := u.Update(context.Background(), Options{CurrentVersion: "dev"}); err == nil || !strings.Contains(err.Error(), "dev build") {
		t.Fatalf("expected dev build refusal, got: %v", err)
	}
}

func TestUpdateCheckAndUpToDate(t *testing.T) {
	server, downloads := setupUpdateFixture(t, "v0.2.0", []byte("new-binary"), false)
	u := Updater{
		Client:   server.Client(),
		APIBase:  server.URL,
		Platform: "linux/amd64",
		Execute:  fakeVersionRunner("v0.2.0", nil),
	}

	res, err := u.Update(context.Background(), Options{
		CurrentVersion: "v0.1.0",
		CheckOnly:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated || res.UpToDate || res.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected check result: %+v", res)
	}
	if downloads.Load() != 0 {
		t.Fatal("check-only downloaded binary")
	}

	res, err = u.Update(context.Background(), Options{CurrentVersion: "v0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpToDate || res.Updated || downloads.Load() != 0 {
		t.Fatalf("already up-to-date should not download: %+v", res)
	}
}

func TestUpdateReplacesBinaryUnixAndWindows(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			server, downloads := setupUpdateFixture(t, "v0.2.0", []byte("new-binary-bytes"), false)
			dir := t.TempDir()
			exe := filepath.Join(dir, "palup")
			if goos == "windows" {
				exe += ".exe"
			}
			if err := os.WriteFile(exe, []byte("old-binary-bytes"), 0755); err != nil {
				t.Fatal(err)
			}

			u := Updater{
				Client:   server.Client(),
				APIBase:  server.URL,
				Platform: "linux/amd64",
				GOOS:     goos,
				Execute:  fakeVersionRunner("v0.2.0", nil),
			}
			res, err := u.Update(context.Background(), Options{
				CurrentVersion: "v0.1.0",
				ExecutablePath: exe,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !res.Updated || res.LatestVersion != "v0.2.0" || downloads.Load() != 1 {
				t.Fatalf("unexpected update result: %+v", res)
			}
			got, err := os.ReadFile(exe)
			if err != nil || string(got) != "new-binary-bytes" {
				t.Fatalf("executable not replaced: %q %v", got, err)
			}
			if goos == "windows" {
				old, err := os.ReadFile(exe + ".old")
				if err != nil || string(old) != "old-binary-bytes" {
					t.Fatalf("windows .old backup missing: %q %v", old, err)
				}
			}
		})
	}
}

func TestUpdateRejectsBadChecksumOrSmokeTest(t *testing.T) {
	for _, tc := range []struct {
		name          string
		corruptDigest bool
		smokeErr      error
		wantErr       string
	}{
		{"bad-sha256", true, nil, "SHA256 mismatch"},
		{"smoke-fail", false, errors.New("exec format error"), "verify downloaded palup binary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := setupUpdateFixture(t, "v0.2.0", []byte("new-binary"), tc.corruptDigest)
			dir := t.TempDir()
			exe := filepath.Join(dir, "palup")
			if err := os.WriteFile(exe, []byte("original"), 0755); err != nil {
				t.Fatal(err)
			}
			u := Updater{
				Client:   server.Client(),
				APIBase:  server.URL,
				Platform: "linux/amd64",
				GOOS:     "linux",
				Execute:  fakeVersionRunner("v0.2.0", tc.smokeErr),
			}
			_, err := u.Update(context.Background(), Options{
				CurrentVersion: "v0.1.0",
				ExecutablePath: exe,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q, got: %v", tc.wantErr, err)
			}
			got, _ := os.ReadFile(exe)
			if string(got) != "original" {
				t.Fatalf("original binary was modified on failure: %q", got)
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != 1 {
				t.Fatalf("staged temp file left behind: %v", entries)
			}
		})
	}
}
