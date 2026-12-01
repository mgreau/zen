package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateWorkBranch(t *testing.T) {
	tests := []struct {
		branch    string
		wantError bool
	}{
		{"feature", false},
		{"DEV-123-feature", false},
		{"", true},
		{"-feature", true},
		{"mgreau/feature", true},
		{"nested/feature", true},
		{"two words", true},
		{" feature", true},
		{"tab\tname", true},
	}
	for _, test := range tests {
		t.Run(test.branch, func(t *testing.T) {
			err := validateWorkBranch(test.branch)
			if (err != nil) != test.wantError {
				t.Fatalf("validateWorkBranch(%q) error = %v, want error %t", test.branch, err, test.wantError)
			}
		})
	}
}

func TestReadContextFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, n int, fill byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte{fill}, n), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := readContextFile(write("ok", maxContextFileBytes, 'a')); err != nil {
		t.Errorf("file at the limit rejected: %v", err)
	}
	if _, err := readContextFile(write("big", maxContextFileBytes+1, 'a')); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("oversized file: err = %v, want a limit error", err)
	}
	if _, err := readContextFile(write("blank", 5, ' ')); err == nil {
		t.Error("blank file accepted")
	}
	if _, err := readContextFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing file accepted")
	}
}
