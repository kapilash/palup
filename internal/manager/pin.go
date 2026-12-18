package manager

import (
	"fmt"
	"os"

	"github.com/kapilash/palup/internal/catalog"
	"github.com/kapilash/palup/internal/fstar"
	"github.com/kapilash/palup/internal/project"
)

func (m *Manager) directory() (string, error) {
	if m.Directory != "" {
		return m.Directory, nil
	}
	return os.Getwd()
}

type resolvedPin struct {
	File    string
	Version string
	FStar   string
	Z3      string
}

func (m *Manager) projectPin(requestedVersion, requestedFStar string) (resolvedPin, error) {
	if requestedVersion != "" {
		if err := catalog.ValidateVersion(requestedVersion); err != nil {
			return resolvedPin{}, err
		}
	}
	var normalizedFStar string
	if requestedFStar != "" {
		var err error
		normalizedFStar, err = fstar.NormalizeTag(requestedFStar)
		if err != nil {
			return resolvedPin{}, err
		}
	}
	dir, err := m.directory()
	if err != nil {
		return resolvedPin{}, err
	}
	file, config, err := project.Find(dir)
	if err != nil {
		return resolvedPin{}, err
	}
	pin, err := config.CSharp()
	if err != nil {
		return resolvedPin{}, err
	}
	if pin == nil {
		return resolvedPin{Version: requestedVersion, FStar: normalizedFStar}, nil
	}
	pinFStar, err := fstar.NormalizeTag(pin.FStar)
	if err != nil || fstar.IsFloating(pinFStar) {
		return resolvedPin{}, fmt.Errorf("%s pins unsupported F* version %q; expected nightly-YYYY-MM-DD", file, pin.FStar)
	}
	if requestedVersion != "" && requestedVersion != pin.Version {
		return resolvedPin{}, fmt.Errorf("%s pins C# %s, not %s; update the project pin and annotations deliberately instead of overriding it",
			file, pin.Version, requestedVersion)
	}
	if normalizedFStar != "" && normalizedFStar != pinFStar {
		return resolvedPin{}, fmt.Errorf("%s pins F* %s, not %s; update the project pin deliberately instead of overriding it",
			file, pinFStar, normalizedFStar)
	}
	return resolvedPin{
		File:    file,
		Version: pin.Version,
		FStar:   pinFStar,
		Z3:      pin.Z3,
	}, nil
}
