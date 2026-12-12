package project

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kapilash/palup/internal/catalog"
)

const PinFile = ".palup.json"

type Toolchain struct {
	Version string `json:"version"`
	FStar   string `json:"fstar"`
	Z3      string `json:"z3"`
}

type Config struct {
	Schema int                        `json:"schema"`
	Tools  map[string]json.RawMessage `json:"tools"`
}

func decode(data []byte, value any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON data")
	}
	return nil
}

func Parse(data []byte) (Config, error) {
	var c Config
	if err := decode(data, &c); err != nil {
		return c, err
	}
	if c.Schema != 1 || c.Tools == nil {
		return c, fmt.Errorf("expected pin schema 1 and a tools object")
	}
	if _, err := c.CSharp(); err != nil {
		return c, err
	}
	return c, nil
}

func (c Config) CSharp() (*Toolchain, error) {
	raw, exists := c.Tools["csharp"]
	if !exists {
		return nil, nil
	}
	var p Toolchain
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if err := catalog.ValidateVersion(p.Version); err != nil {
		return nil, err
	}
	if p.FStar == "" || p.Z3 == "" {
		return nil, fmt.Errorf("C# pin must specify fstar and z3 versions")
	}
	return &p, nil
}

func (c Config) WithCSharp(p Toolchain) ([]byte, error) {
	if c.Tools == nil {
		c = Config{Schema: 1, Tools: map[string]json.RawMessage{}}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	tools := make(map[string]json.RawMessage, len(c.Tools)+1)
	for key, value := range c.Tools {
		tools[key] = value
	}
	tools["csharp"] = raw
	c.Tools = tools
	data, err := json.MarshalIndent(c, "", "  ")
	return append(data, '\n'), err
}

func Find(start string) (string, Config, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", Config{}, err
	}
	for {
		file := filepath.Join(dir, PinFile)
		info, err := os.Lstat(file)
		if err == nil {
			if !info.Mode().IsRegular() {
				return "", Config{}, fmt.Errorf("%s must be a regular file, not a symlink or directory", file)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return "", Config{}, err
			}
			c, err := Parse(data)
			if err != nil {
				return "", Config{}, fmt.Errorf("invalid %s: %w", file, err)
			}
			return file, c, nil
		}
		if !os.IsNotExist(err) {
			return "", Config{}, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", Config{}, nil
		}
		dir = parent
	}
}
