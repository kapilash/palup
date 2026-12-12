package csharp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/sys"
)

func TestBuildHonorsNuGetConfiguration(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		name := "inherited"
		if explicit {
			name = "explicit"
		}
		t.Run(name, func(t *testing.T) {
			work := t.TempDir()
			source := filepath.Join(work, "source")
			if err := os.Mkdir(source, 0700); err != nil {
				t.Fatal(err)
			}
			inherited := filepath.Join(work, "user.config")
			t.Setenv("RestoreConfigFile", inherited)
			want, config := inherited, ""
			if explicit {
				config = filepath.Join(work, "approved.config")
				want = config
			}
			calls := 0
			run := func(ctx context.Context, c sys.Command) error {
				calls++
				var got string
				for _, entry := range c.Env {
					key, value, _ := strings.Cut(entry, "=")
					if strings.EqualFold(key, "RestoreConfigFile") {
						got = value
					}
				}
				if got != want {
					t.Fatalf("restore configuration changed: got %q, want %q", got, want)
				}
				return nil
			}
			if err := Build(context.Background(), run, source, filepath.Join(work, "feed"),
				filepath.Join(work, "cache"), "1.0.0", config, io.Discard); err != nil {
				t.Fatal(err)
			}
			if calls != 2 {
				t.Fatal("both package builds must use the approved configuration")
			}
			if _, err := os.Stat(filepath.Join(work, "NuGet.Config")); !os.IsNotExist(err) {
				t.Fatal("build generated a NuGet configuration instead of using the user's sources")
			}
		})
	}
}
