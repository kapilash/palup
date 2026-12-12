package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNearestPinAndOtherTools(t *testing.T) {
	root := t.TempDir()
	data := []byte(`{"schema":1,"tools":{"go":{"version":"future","custom":true}}}`)
	if err := os.WriteFile(filepath.Join(root, PinFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	file, config, err := Find(child)
	if err != nil || file != filepath.Join(root, PinFile) {
		t.Fatalf("ancestor pin: %s %v", file, err)
	}
	updated, err := config.WithCSharp(Toolchain{Version: "1.2.3", FStar: "nightly-test", Z3: "5.3.0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, PinFile), updated, 0600); err != nil {
		t.Fatal(err)
	}
	file, config, err = Find(child)
	if err != nil || file != filepath.Join(child, PinFile) {
		t.Fatalf("nearest pin: %s %v", file, err)
	}
	var other map[string]any
	if err := json.Unmarshal(config.Tools["go"], &other); err != nil || other["custom"] != true {
		t.Fatalf("other tool configuration lost: %s %v", updated, err)
	}
	pin, err := config.CSharp()
	if err != nil || pin.Version != "1.2.3" {
		t.Fatalf("C# pin: %+v %v", pin, err)
	}
}

func TestRejectInvalidPins(t *testing.T) {
	for _, data := range []string{
		`null`,
		`{"schema":2,"tools":{}}`,
		`{"schema":1,"tools":null}`,
		`{"schema":1,"tools":{},"unexpected":true}`,
		`{"schema":1,"tools":{}} {}`,
		`{"schema":1,"tools":{"csharp":null}}`,
		`{"schema":1,"tools":{"csharp":{"version":"*","fstar":"test","z3":"test"}}}`,
		`{"schema":1,"tools":{"csharp":{"version":"1.2.3","z3":"test"}}}`,
		`{"schema":1,"tools":{"csharp":{"version":"1.2.3","fstar":"test","z3":"test","path":"/machine"}}}`,
	} {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("accepted invalid pin %s", data)
		}
	}
}

func TestInvalidNearestPinDoesNotFallBack(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, PinFile), []byte(`{"schema":1,"tools":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, PinFile), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Find(child); err == nil || !strings.Contains(err.Error(), filepath.Join(child, PinFile)) {
		t.Fatalf("invalid nearest pin was ignored: %v", err)
	}
}
