package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/project"
)

type Initialized struct {
	Project string
	Pin     string
	Version string
}

type fileSnapshot struct {
	path   string
	data   []byte
	mode   os.FileMode
	exists bool
}

func snapshot(path string) (fileSnapshot, error) {
	s := fileSnapshot{path: path}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if !info.Mode().IsRegular() {
		return s, fmt.Errorf("%s must be a regular file, not a symlink or directory", path)
	}
	s.data, err = os.ReadFile(path)
	s.mode, s.exists = info.Mode().Perm(), true
	return s, err
}

func (s fileSnapshot) unchanged() error {
	now, err := snapshot(s.path)
	if err != nil {
		return err
	}
	if now.exists != s.exists || !bytes.Equal(now.data, s.data) {
		return fmt.Errorf("%s changed during initialization; it was not overwritten", s.path)
	}
	return nil
}

func replaceFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".palup-write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func publishPin(before fileSnapshot, data []byte) error {
	if err := before.unchanged(); err != nil {
		return err
	}
	if before.exists {
		return replaceFile(before.path, data, before.mode)
	}
	f, err := os.OpenFile(before.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		os.Remove(before.path)
		return err
	}
	return nil
}

func (m *Manager) Init(ctx context.Context, explicitProject, version string) (result Initialized, err error) {
	dir, err := m.directory()
	if err != nil {
		return result, err
	}
	file, err := csharp.SelectProject(dir, explicitProject)
	if err != nil {
		return result, err
	}
	dir = filepath.Dir(file)
	pinFile, _, err := project.Find(dir)
	if err != nil {
		return result, err
	}
	if pinFile == "" {
		pinFile = filepath.Join(dir, project.PinFile)
	}
	lockFile := pinFile + ".lock"
	lock, err := os.OpenFile(lockFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, fmt.Errorf("lock project initialization: %w; if %s is stale, remove it only after checking no other init is running", err, lockFile)
	}
	lock.Close()
	defer os.Remove(lockFile)

	pinBefore, err := snapshot(pinFile)
	if err != nil {
		return result, err
	}
	var config project.Config
	if pinBefore.exists {
		config, err = project.Parse(pinBefore.data)
		if err != nil {
			return result, err
		}
	}
	selected := *m
	selected.Directory = dir
	status, err := selected.Doctor(ctx, version)
	if err != nil {
		return result, err
	}
	before, err := snapshot(file)
	if err != nil {
		return result, err
	}
	state, err := csharp.InspectProject(ctx, m.Execute, file, status.Version, m.NuGetConfig, before.data)
	if err != nil {
		return result, err
	}
	if err := before.unchanged(); err != nil {
		return result, err
	}
	after := before
	defer func() {
		if err == nil || bytes.Equal(before.data, after.data) {
			return
		}
		if checkErr := after.unchanged(); checkErr != nil {
			err = errors.Join(err, fmt.Errorf("could not roll back project edit safely: %w", checkErr))
			return
		}
		if restoreErr := replaceFile(file, before.data, before.mode); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("roll back project edit: %w", restoreErr))
		}
	}()
	if state.NeedsReference {
		addErr := csharp.AddAnnotations(ctx, m.Execute, file, status.Version, m.NuGetConfig, m.Log)
		edited, readErr := snapshot(file)
		if readErr != nil || !edited.exists {
			return result, errors.Join(addErr, readErr, fmt.Errorf("cannot read project after package addition; it was not overwritten"))
		}
		after = edited
		if addErr != nil {
			return result, addErr
		}
		added, err := csharp.InspectProject(ctx, m.Execute, file, status.Version, m.NuGetConfig, after.data)
		if err != nil {
			return result, err
		}
		if added.NeedsReference {
			return result, fmt.Errorf("annotations reference did not become available in the evaluated project")
		}
	}
	if err := csharp.RestoreProject(ctx, m.Execute, file, filepath.Join(status.Root, "packages"),
		state.AdditionalSources, m.NuGetConfig, m.Log); err != nil {
		return result, err
	}
	if err := after.unchanged(); err != nil {
		return result, err
	}
	if err := pinBefore.unchanged(); err != nil {
		return result, err
	}
	pinned, err := config.CSharp()
	if err != nil {
		return result, err
	}
	if pinned == nil {
		data, err := config.WithCSharp(project.Toolchain{
			Version: status.Version, FStar: status.Nightly, Z3: status.Solver,
		})
		if err != nil {
			return result, err
		}
		if err := publishPin(pinBefore, data); err != nil {
			return result, fmt.Errorf("write project pin: %w", err)
		}
	}
	return Initialized{Project: file, Pin: pinFile, Version: status.Version}, nil
}
