package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitialPasswordFileIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	f, err := stageInitialPassword(dir, "generated-pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.commit(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, initialPasswordFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(f.path)
	if string(data) != "generated-pass\n" {
		t.Fatalf("content = %q", data)
	}

	other := t.TempDir()
	staged, err := stageInitialPassword(other, "unused")
	if err != nil {
		t.Fatal(err)
	}
	staged.discard()
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatalf("discard left files: %v", entries)
	}
}
