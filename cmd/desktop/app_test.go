package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStatPath_NotExist: ENOENT is the expected "missing" case, NOT a Go-side
// error. The frontend treats Exists=false as "skip with 'not found' toast".
func TestStatPath_NotExist(t *testing.T) {
	a := NewApp()
	got := a.StatPath(filepath.Join(t.TempDir(), "definitely-not-here"))
	if got.Exists {
		t.Errorf("Exists=true for missing path; want false")
	}
	if got.Err != "" {
		t.Errorf("Err=%q; want empty (ENOENT is not an error)", got.Err)
	}
}

// TestStatPath_File: a regular file with known size is reported as such.
func TestStatPath_File(t *testing.T) {
	a := NewApp()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.bin")
	data := []byte("hello-dragdrop")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got := a.StatPath(p)
	if !got.Exists {
		t.Fatalf("Exists=false; want true")
	}
	if got.IsDir {
		t.Errorf("IsDir=true; want false")
	}
	if got.Size != int64(len(data)) {
		t.Errorf("Size=%d; want %d", got.Size, len(data))
	}
	if got.Err != "" {
		t.Errorf("Err=%q; want empty", got.Err)
	}
}

// TestStatPath_Dir: a directory is reported with IsDir=true.
func TestStatPath_Dir(t *testing.T) {
	a := NewApp()
	got := a.StatPath(t.TempDir())
	if !got.Exists {
		t.Fatalf("Exists=false; want true")
	}
	if !got.IsDir {
		t.Errorf("IsDir=false; want true")
	}
}
