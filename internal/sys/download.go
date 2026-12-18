package sys

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func Hash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func CheckHash(path, want string) error {
	got, err := Hash(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("SHA256 mismatch for %s: expected %s, got %s", path, want, got)
	}
	return nil
}

func checkedDownload(target, digest string) (string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	file := target
	if info.IsDir() {
		file = filepath.Join(target, "archive")
	}
	if err := CheckHash(file, digest); err != nil {
		return "", err
	}
	return file, nil
}

func Download(ctx context.Context, client *http.Client, cache, url, digest string) (string, error) {
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("invalid artifact SHA256 %q", digest)
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return "", err
	}
	target := filepath.Join(cache, digest)
	if _, err := os.Stat(target); err == nil {
		file, err := checkedDownload(target, digest)
		if err != nil {
			return "", fmt.Errorf("damaged download cache; remove %s and retry: %w", target, err)
		}
		return file, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", url, res.Status)
	}
	stage, err := os.MkdirTemp(cache, ".download-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	f, err := os.OpenFile(filepath.Join(stage, "archive"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	const limit = 1 << 30
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > limit {
		return "", fmt.Errorf("download exceeds 1 GiB limit")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != digest {
		return "", fmt.Errorf("SHA256 mismatch for %s: expected %s, got %s", url, digest, got)
	}
	// Renaming a nonempty directory cannot replace a published cache entry.
	if err := os.Rename(stage, target); err != nil {
		file, check := checkedDownload(target, digest)
		if check != nil {
			return "", err
		}
		return file, nil
	}
	return filepath.Join(target, "archive"), nil
}

// DownloadAndHash downloads url into the content-addressed cache directory,
// computes its SHA256 digest, and returns the cached archive path and digest.
func DownloadAndHash(ctx context.Context, client *http.Client, cache, url string) (string, string, error) {
	if err := os.MkdirAll(cache, 0700); err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	res, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("download %s: %s", url, res.Status)
	}
	stage, err := os.MkdirTemp(cache, ".download-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(stage)
	f, err := os.OpenFile(filepath.Join(stage, "archive"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	const limit = 1 << 30
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return "", "", copyErr
	}
	if closeErr != nil {
		return "", "", closeErr
	}
	if n > limit {
		return "", "", fmt.Errorf("download exceeds 1 GiB limit")
	}
	digest := hex.EncodeToString(h.Sum(nil))
	target := filepath.Join(cache, digest)
	if err := os.Rename(stage, target); err != nil {
		file, check := checkedDownload(target, digest)
		if check != nil {
			return "", "", err
		}
		return file, digest, nil
	}
	return filepath.Join(target, "archive"), digest, nil
}
