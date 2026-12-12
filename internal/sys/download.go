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
		if err := CheckHash(target, digest); err != nil {
			return "", fmt.Errorf("damaged download cache; remove %s and retry: %w", target, err)
		}
		return target, nil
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
	f, err := os.CreateTemp(cache, ".download-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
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
	if err := os.Rename(f.Name(), target); err != nil {
		if check := CheckHash(target, digest); check != nil {
			return "", err
		}
	}
	return target, nil
}
