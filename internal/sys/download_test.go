package sys

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDownloadVerifiesBeforeCaching(t *testing.T) {
	const payload = "complete toolchain archive"
	hash := sha256.Sum256([]byte(payload))
	digest := hex.EncodeToString(hash[:])
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, payload)
	}))
	defer server.Close()
	cache := t.TempDir()
	file, err := Download(context.Background(), server.Client(), cache, server.URL, digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Download(context.Background(), server.Client(), cache, server.URL, digest); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatal("verified archive was not reused")
	}
	if err := os.WriteFile(file, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Download(context.Background(), server.Client(), cache, server.URL, digest); err == nil {
		t.Fatal("damaged cache accepted")
	}
}

func TestDownloadRejectsMismatchAndHTTPFailure(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				fmt.Fprint(w, "wrong archive")
			}))
			defer server.Close()
			cache := t.TempDir()
			digest := strings.Repeat("0", 64)
			if _, err := Download(context.Background(), server.Client(), cache, server.URL, digest); err == nil {
				t.Fatal("failed download accepted")
			}
			entries, err := os.ReadDir(cache)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed download left files: %v, %v", entries, err)
			}
			if _, err := os.Stat(filepath.Join(cache, digest)); !os.IsNotExist(err) {
				t.Fatal("failed archive published")
			}
		})
	}
}

func TestToolchainEnvIsIsolated(t *testing.T) {
	home := filepath.Join(t.TempDir(), "fstar")
	env := ToolchainEnv([]string{
		"PATH=keep", "FSTAR_HOME=old", "FSTAR_LIB=old", "Z3_EXE=old",
		"palcs_fstar=old", "OTHER=keep",
	}, home)
	values := map[string]string{}
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
	}
	if values["FSTAR_HOME"] != home || values["PALCS_FSTAR"] != filepath.Join(home, "bin", "fstar.exe") {
		t.Fatalf("wrong managed environment: %v", env)
	}
	if _, exists := values["FSTAR_LIB"]; exists {
		t.Fatal("inherited F* library override")
	}
	if _, exists := values["Z3_EXE"]; exists {
		t.Fatal("inherited solver override")
	}
	if _, exists := values["palcs_fstar"]; exists {
		t.Fatal("duplicate case-insensitive PALCS_FSTAR")
	}
	if values["PATH"] != "keep" || values["OTHER"] != "keep" {
		t.Fatal("unrelated environment was changed")
	}
}
