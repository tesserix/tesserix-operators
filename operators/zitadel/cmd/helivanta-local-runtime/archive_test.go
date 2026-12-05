//go:build identityfixture

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestLocalArchiveRetainsImmutableEvidenceAcrossRestarts(t *testing.T) {
	directory := t.TempDir()
	a := localArchive{directory}
	name := "helivanta/prod/tenants/test/revisions/123/identity.yaml"
	content := []byte("kind: TEST\n")
	generation, err := a.Put(context.Background(), name, content)
	if err != nil || generation == "" {
		t.Fatalf("archive: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g, e := (localArchive{directory}).Put(context.Background(), name, content)
			if e != nil || g != generation {
				t.Errorf("replay changed evidence: %v", e)
			}
		}()
	}
	wg.Wait()
	if _, err = a.Put(context.Background(), name, []byte("different")); err == nil {
		t.Fatal("immutable evidence overwritten")
	}
	raw, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil || string(raw) != string(content) {
		t.Fatal("archive changed")
	}
	info, err := os.Stat(filepath.Join(directory, name))
	if err != nil || info.Mode().Perm()&0222 != 0 {
		t.Fatal("retained evidence remains writable")
	}
}

func TestLocalArchiveRejectsEscapesOversizedDataAndCancelledWrites(t *testing.T) {
	a := localArchive{t.TempDir()}
	for _, name := range []string{"../escape.yaml", "/absolute.yaml", "a/../../escape.yaml", "file.txt", "a\\escape.yaml"} {
		if _, err := a.Put(context.Background(), name, []byte("test")); err == nil {
			t.Fatal("unsafe archive name accepted")
		}
	}
	if _, err := a.Put(context.Background(), "large.yaml", make([]byte, 16385)); err == nil {
		t.Fatal("oversized archive accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Put(ctx, "cancelled.yaml", []byte("test")); err == nil {
		t.Fatal("cancelled write accepted")
	}
	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(a.directory, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Put(context.Background(), "escape/leak.yaml", []byte("test")); err == nil {
		t.Fatal("archive symlink escaped private directory")
	}
}
