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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentDownloadsDoNotReplacePublishedArchive(t *testing.T) {
	const payload = "verified immutable archive"
	hash := sha256.Sum256([]byte(payload))
	digest := hex.EncodeToString(hash[:])
	started, releaseSecond := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	var release sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if n == 2 {
			close(started)
		}
		select {
		case <-started:
		case <-r.Context().Done():
			return
		}
		if n == 2 {
			select {
			case <-releaseSecond:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprint(w, payload)
	}))
	defer server.Close()
	defer release.Do(func() { close(releaseSecond) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type result struct {
		file string
		err  error
	}
	results := make(chan result, 2)
	cache := t.TempDir()
	for range 2 {
		go func() {
			file, err := Download(ctx, server.Client(), cache, server.URL, digest)
			results <- result{file, err}
		}()
	}
	first := <-results
	if first.err != nil {
		t.Fatal(first.err)
	}
	f, err := os.Open(first.file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	release.Do(func() { close(releaseSecond) })
	second := <-results
	if second.err != nil {
		t.Fatal(second.err)
	}
	after, err := os.Stat(second.file)
	if err != nil {
		t.Fatal(err)
	}
	if first.file != second.file || !os.SameFile(before, after) {
		t.Fatal("second downloader replaced an archive already in use")
	}
}

func TestDownloadReusesLegacyFileCache(t *testing.T) {
	const payload = "previous cache layout"
	hash := sha256.Sum256([]byte(payload))
	digest := hex.EncodeToString(hash[:])
	cache := t.TempDir()
	old := filepath.Join(cache, digest)
	if err := os.WriteFile(old, []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("valid legacy cache was downloaded again")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	file, err := Download(context.Background(), server.Client(), cache, server.URL, digest)
	if err != nil || file != old {
		t.Fatalf("legacy cache was not preserved: %s %v", file, err)
	}
}
