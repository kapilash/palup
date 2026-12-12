package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModulesRejectsIncompleteTranslations(t *testing.T) {
	for _, tc := range []struct {
		name, order string
		sentinel    bool
	}{
		{"empty order", "", false},
		{"escaping path", "../Unrelated.fst", false},
		{"windows escaping path", `..\Unrelated.fst`, false},
		{"wrong file kind", "Unrelated.txt", false},
		{"translation failed", "Func_budget.fst", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "order.txt"), []byte(tc.order), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.sentinel {
				if err := os.WriteFile(filepath.Join(dir, "TranslationErrors.fst"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := modules(dir); err == nil {
				t.Fatal("invalid translation accepted as a proof target")
			}
		})
	}
}

func TestMutationFailsClosedWhenGuardChanges(t *testing.T) {
	for _, source := range []string{"a different implementation", "size > MaxBytes-total; size > MaxBytes-total"} {
		if _, err := mutate([]byte(source)); err == nil {
			t.Fatal("stale or ambiguous mutation accepted")
		}
	}
}

func TestNegativeControlRequiresProofDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		log string
		ok  bool
	}{
		{"All verification conditions discharged successfully", false},
		{"fstar.exe not found", false},
		{"* Error 72 at module.fst: Identifier not found", false},
		{"* Error 19 at module.fst: parser failure", false},
		{"* Error 19 at module.fst: Failed to prove pure property", true},
		{"* Error 19 at module.fst: Could not prove post-condition", true},
	} {
		if actual := proofFailure([]byte(tc.log)); actual != tc.ok {
			t.Errorf("proof diagnostic %q: got %v, want %v", tc.log, actual, tc.ok)
		}
	}
}
