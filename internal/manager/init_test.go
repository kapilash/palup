package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kapilash/palup/internal/csharp"
	"github.com/kapilash/palup/internal/project"
	"github.com/kapilash/palup/internal/sys"
)

type projectProcess struct {
	base         *fakeProcess
	adds         int
	failAdd      bool
	failRestore  bool
	afterRestore func() error
	restore      sys.Command
}

func (p *projectProcess) run(ctx context.Context, c sys.Command) error {
	if c.Exe != "dotnet" {
		return p.base.run(ctx, c)
	}
	switch c.Args[0] {
	case "msbuild":
		data, err := os.ReadFile(c.Args[1])
		if err != nil {
			return err
		}
		refs := []map[string]string{}
		if strings.Contains(string(data), csharp.AnnotationsPackage) {
			match := regexp.MustCompile(`Version="([^"]+)"`).FindSubmatch(data)
			if len(match) != 2 {
				return errors.New("fake project lacks a package version")
			}
			refs = append(refs, map[string]string{"Identity": csharp.AnnotationsPackage, "Version": string(match[1])})
		}
		configuration := "Debug"
		for _, arg := range c.Args {
			if strings.HasPrefix(arg, "-p:Configuration=") {
				configuration = strings.TrimPrefix(arg, "-p:Configuration=")
			}
		}
		return json.NewEncoder(c.Stdout).Encode(map[string]any{
			"Properties": map[string]string{
				"Configurations": "Debug;Release", "Configuration": configuration,
				"TargetFramework": "net10.0", "RestoreAdditionalProjectSources": "approved",
			},
			"Items": map[string]any{"PackageReference": refs},
		})
	case "add":
		p.adds++
		data, err := os.ReadFile(c.Args[1])
		if err != nil {
			return err
		}
		version := c.Args[slices.Index(c.Args, "--version")+1]
		reference := fmt.Sprintf(`<ItemGroup><PackageReference Include="%s" Version="%s"/></ItemGroup>`, csharp.AnnotationsPackage, version)
		data = bytes.Replace(data, []byte("</Project>"), []byte(reference+"</Project>"), 1)
		if err := os.WriteFile(c.Args[1], data, 0600); err != nil {
			return err
		}
		if p.failAdd {
			return errors.New("package addition failed after a partial edit")
		}
		return nil
	case "restore":
		p.restore = c
		if p.afterRestore != nil {
			if err := p.afterRestore(); err != nil {
				return err
			}
		}
		if p.failRestore {
			return errors.New("approved feed unavailable")
		}
		return nil
	default:
		return p.base.run(ctx, c)
	}
}

func initFixture(t *testing.T) (*Manager, *projectProcess, string) {
	t.Helper()
	m, base, _ := fixture(t)
	feed := t.TempDir()
	writeFeed(t, feed, "1.2.3", "original")
	if _, err := m.Install(context.Background(), InstallOptions{Feed: feed, Version: "1.2.3"}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(m.Directory, "Existing.csproj")
	data := []byte("<Project Sdk=\"Microsoft.NET.Sdk\">\n  <PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup>\n</Project>\n")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	process := &projectProcess{base: base}
	m.Execute = process.run
	return m, process, file
}

func TestInitAddsReferencePinsAndIsIdempotent(t *testing.T) {
	m, p, file := initFixture(t)
	config := filepath.Join(m.Directory, "company.config")
	configData := []byte("<configuration><packageSources><clear/></packageSources></configuration>")
	if err := os.WriteFile(config, configData, 0600); err != nil {
		t.Fatal(err)
	}
	m.NuGetConfig = config
	result, err := m.Init(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Project != file || result.Version != "1.2.3" {
		t.Fatalf("unexpected result %+v", result)
	}
	projectData, _ := os.ReadFile(file)
	pinData, _ := os.ReadFile(result.Pin)
	configAfter, _ := os.ReadFile(config)
	if !bytes.Contains(projectData, []byte(csharp.AnnotationsPackage)) || !bytes.Equal(configAfter, configData) {
		t.Fatal("annotations missing or NuGet config changed")
	}
	if bytes.Contains(pinData, []byte(m.Home)) || bytes.Contains(pinData, []byte(config)) {
		t.Fatal("pin contains machine-specific paths")
	}
	_, parsed, err := project.Find(m.Directory)
	if err != nil {
		t.Fatal(err)
	}
	pinned, _ := parsed.CSharp()
	if pinned == nil || pinned.Version != "1.2.3" || pinned.FStar != testNightly || pinned.Z3 != testSolver {
		t.Fatalf("incorrect project pin: %s", pinData)
	}
	wantSources := "-p:RestoreAdditionalProjectSources=approved%3B" + filepath.Join(m.installDir("1.2.3"), "packages")
	if !slices.Contains(p.restore.Args, wantSources) || !slices.Contains(p.restore.Env, "RestoreConfigFile="+config) {
		t.Fatalf("restore omitted approved configuration or managed packages: %+v", p.restore)
	}
	if _, err := m.Init(context.Background(), file, ""); err != nil {
		t.Fatal(err)
	}
	againProject, _ := os.ReadFile(file)
	againPin, _ := os.ReadFile(result.Pin)
	if p.adds != 1 || !bytes.Equal(againProject, projectData) || !bytes.Equal(againPin, pinData) {
		t.Fatal("second init changed project files")
	}
}

func TestInitRollsBackItsEditOnFailure(t *testing.T) {
	for _, failure := range []string{"add", "restore", "pin changed"} {
		t.Run(failure, func(t *testing.T) {
			m, p, file := initFixture(t)
			original, _ := os.ReadFile(file)
			pin := filepath.Join(m.Directory, project.PinFile)
			switch failure {
			case "add":
				p.failAdd = true
			case "restore":
				p.failRestore = true
			case "pin changed":
				p.afterRestore = func() error { return os.WriteFile(pin, []byte("external edit"), 0600) }
			}
			if _, err := m.Init(context.Background(), "", ""); err == nil {
				t.Fatal("init unexpectedly succeeded")
			}
			after, _ := os.ReadFile(file)
			if !bytes.Equal(after, original) {
				t.Fatalf("failed init left a project edit:\n%s", after)
			}
			if failure == "pin changed" {
				data, _ := os.ReadFile(pin)
				if string(data) != "external edit" {
					t.Fatal("concurrent pin edit overwritten")
				}
			} else if _, err := os.Stat(pin); !os.IsNotExist(err) {
				t.Fatal("failed init published a project pin")
			}
			if _, err := os.Stat(pin + ".lock"); !os.IsNotExist(err) {
				t.Fatal("failed init leaked its lock")
			}
		})
	}
}

func TestInitDoesNotRollBackConcurrentProjectEdits(t *testing.T) {
	m, p, file := initFixture(t)
	p.afterRestore = func() error { return os.WriteFile(file, []byte("external edit"), 0600) }
	_, err := m.Init(context.Background(), "", "")
	if err == nil || !strings.Contains(err.Error(), "could not roll back project edit safely") {
		t.Fatalf("concurrent edit not reported: %v", err)
	}
	data, _ := os.ReadFile(file)
	if string(data) != "external edit" {
		t.Fatal("concurrent project edit was overwritten")
	}
	if _, err := os.Stat(filepath.Join(m.Directory, project.PinFile)); !os.IsNotExist(err) {
		t.Fatal("concurrent project edit still published a pin")
	}
}

func TestInitUsesExplicitProjectsPinAndReusesParent(t *testing.T) {
	m, p, file := initFixture(t)
	parent := m.Directory
	child := filepath.Join(parent, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(child, filepath.Base(file))
	if err := os.Rename(file, nestedFile); err != nil {
		t.Fatal(err)
	}
	parentPin := writeProjectPin(t, m, "1.2.3")
	before, _ := os.ReadFile(parentPin)
	m.Directory = t.TempDir()
	writeProjectPin(t, m, "9.9.9")
	result, err := m.Init(context.Background(), nestedFile, "")
	if err != nil || result.Version != "1.2.3" || result.Pin != parentPin {
		t.Fatalf("explicit project ignored its own parent pin: %+v %v", result, err)
	}
	after, _ := os.ReadFile(parentPin)
	if !bytes.Equal(before, after) || p.adds != 1 {
		t.Fatal("compatible ancestor pin was rewritten")
	}
	if _, err := os.Stat(filepath.Join(child, project.PinFile)); !os.IsNotExist(err) {
		t.Fatal("unnecessary nested pin created")
	}
}

func TestInitRejectsAnnotationsConflictWithoutEdits(t *testing.T) {
	m, p, file := initFixture(t)
	data := []byte(`<Project><PackageReference Include="` + csharp.AnnotationsPackage + `" Version="9.9.9"/></Project>`)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Init(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "reconcile") {
		t.Fatalf("annotations conflict ignored: %v", err)
	}
	after, _ := os.ReadFile(file)
	if p.adds != 0 || !bytes.Equal(after, data) {
		t.Fatal("conflicting annotations were overwritten")
	}
}

func TestInitPreservesOtherToolPins(t *testing.T) {
	m, _, _ := initFixture(t)
	pin := filepath.Join(m.Directory, project.PinFile)
	if err := os.WriteFile(pin, []byte(`{"schema":1,"tools":{"go":{"version":"future"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Init(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	_, config, err := project.Find(m.Directory)
	if err != nil || !bytes.Contains(config.Tools["go"], []byte("future")) {
		t.Fatalf("other tool pin lost: %+v %v", config, err)
	}
}
