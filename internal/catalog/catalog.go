package catalog

import (
	"fmt"
	"regexp"
)

var exactVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)

func ValidateVersion(version string) error {
	if !exactVersion.MatchString(version) {
		return fmt.Errorf("specify an exact package version such as 0.0.0-nightly.20261218 (got %q)", version)
	}
	return nil
}
