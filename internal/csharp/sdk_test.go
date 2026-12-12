package csharp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/sys"
)

func TestSDKRequiresStableDotnet10AndProvidesInstallLink(t *testing.T) {
	for _, output := range []string{"", "9.0.100 [sdk]", "11.0.100 [sdk]", "10.0.100-preview.1 [sdk]"} {
		t.Run(output, func(t *testing.T) {
			run := func(ctx context.Context, c sys.Command) error {
				fmt.Fprint(c.Stdout, output)
				return nil
			}
			err := SDK(context.Background(), run)
			if err == nil || !strings.Contains(err.Error(), SDKDownloadURL) || !strings.Contains(err.Error(), "not just the runtime") {
				t.Fatalf("missing actionable SDK guidance: %v", err)
			}
		})
	}
	run := func(ctx context.Context, c sys.Command) error {
		fmt.Fprintln(c.Stdout, "11.0.100 [sdk]\n10.0.114 [sdk]")
		return nil
	}
	if err := SDK(context.Background(), run); err != nil {
		t.Fatal(err)
	}
}
