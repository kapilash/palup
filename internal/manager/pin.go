package manager

import (
	"fmt"
	"os"

	"github.com/kapilash/palup/internal/catalog"
	"github.com/kapilash/palup/internal/project"
)

func (m *Manager) directory() (string, error) {
	if m.Directory != "" {
		return m.Directory, nil
	}
	return os.Getwd()
}

func (m *Manager) projectVersion(requested string) (string, error) {
	if requested != "" {
		if err := catalog.ValidateVersion(requested); err != nil {
			return "", err
		}
	}
	dir, err := m.directory()
	if err != nil {
		return "", err
	}
	file, config, err := project.Find(dir)
	if err != nil {
		return "", err
	}
	pin, err := config.CSharp()
	if err != nil {
		return "", err
	}
	if pin == nil {
		return requested, nil
	}
	if pin.FStar != m.Release.Nightly || pin.Z3 != m.Release.Solver {
		return "", fmt.Errorf("%s pins F* %s / Z3 %s, which this palup catalog does not support; the pin was not changed",
			file, pin.FStar, pin.Z3)
	}
	if requested != "" && requested != pin.Version {
		return "", fmt.Errorf("%s pins C# %s, not %s; update the project pin and annotations deliberately instead of overriding it",
			file, pin.Version, requested)
	}
	return pin.Version, nil
}
