package web

import (
	"io/fs"
	"testing"
)

func TestEmbedFSAndBuilt(t *testing.T) {
	sub := FS()
	if sub == nil {
		t.Fatal("FS returned nil")
	}
	// dist/.gitkeep is always tracked in the embedded tree.
	if _, err := fs.Stat(sub, ".gitkeep"); err != nil {
		t.Fatalf("expected .gitkeep in embedded FS: %v", err)
	}
	_, idxErr := fs.Stat(sub, "index.html")
	if got, want := Built(), idxErr == nil; got != want {
		t.Fatalf("Built() = %v, want %v", got, want)
	}
}
