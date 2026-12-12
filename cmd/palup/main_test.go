package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/csharp"
)

func TestInstallWithoutFeedReportsMissingSDK(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PALUP_HOME", home)
	t.Setenv("PATH", t.TempDir())
	err := execute(context.Background(), []string{"install", "csharp"}, nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), csharp.SDKDownloadURL) {
		t.Fatalf("no-feed install did not reach SDK detection: %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatal("missing SDK caused installation writes")
	}
}
