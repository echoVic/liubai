package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestFoldersMountScanFilterAndPersist(t *testing.T) {
	w := workspace(t)
	dir := t.TempDir()
	outside := t.TempDir()

	// Create valid files, ignored dirs, non-markdown files, and symlink escaping folder.
	_ = os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "node_modules", "pkg"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "note.assets"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "note.md"), []byte("# Note"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "plain.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".hidden.md"), []byte("hidden"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".git", "config.md"), []byte("git"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "node_modules", "pkg", "readme.md"), []byte("nm"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "note.assets", "ignored.md"), []byte("assets"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "sub", "child.markdown"), []byte("# Child"), 0o644)
	_ = os.WriteFile(filepath.Join(outside, "secret.md"), []byte("secret"), 0o644)
	_ = os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "escape.md"))

	folders, err := w.AddFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) != 1 || folders[0].Missing {
		t.Fatalf("unexpected folders: %+v", folders)
	}
	// Duplicate add should deduplicate.
	folders, err = w.AddFolder(dir)
	if err != nil || len(folders) != 1 {
		t.Fatalf("duplicate add: %+v, %v", folders, err)
	}
	entries := folders[0].Entries
	// Expect only "sub" (dir) and "note.md" (file).
	if len(entries) != 2 || !entries[0].IsDir || entries[0].Name != "sub" || entries[1].IsDir || entries[1].Name != "note.md" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	if len(entries[0].Children) != 2 {
		t.Fatalf("expected deep dir and child.markdown in sub, got: %+v", entries[0].Children)
	}

	// OpenFolderFile works inside folder and links DocID, rejects outside & symlink escape.
	st, err := w.OpenFolderFile(filepath.Join(dir, "note.md"))
	if err != nil || st.Current.Content != "# Note" {
		t.Fatalf("OpenFolderFile: %+v, %v", st.Current, err)
	}
	folders = w.Folders()
	if folders[0].Entries[1].DocID != st.Current.ID {
		t.Fatalf("expected DocID %q, got %q", st.Current.ID, folders[0].Entries[1].DocID)
	}
	if _, err := w.OpenFolderFile(filepath.Join(outside, "secret.md")); err == nil {
		t.Fatal("expected outside OpenFolderFile to fail")
	}
	if _, err := w.OpenFolderFile(filepath.Join(dir, "escape.md")); err == nil {
		t.Fatal("expected symlink escape OpenFolderFile to fail")
	}

	// Reopening workspace preserves mounted folders.
	reopened, err := openWorkspace(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Folders(); len(got) != 1 || got[0].Path != folders[0].Path {
		t.Fatalf("persisted folders = %+v", got)
	}

	// RemoveFolder unmounts without deleting files on disk.
	after, err := reopened.RemoveFolder(dir)
	if err != nil || len(after) != 0 {
		t.Fatalf("RemoveFolder = %+v, %v", after, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "note.md")); err != nil {
		t.Fatal("RemoveFolder touched disk file")
	}
}

func TestNewFileInFolderValidationAndNoOverwrite(t *testing.T) {
	w := workspace(t)
	dir := t.TempDir()
	outside := t.TempDir()
	if _, err := w.AddFolder(dir); err != nil {
		t.Fatal(err)
	}

	st, err := w.NewFileInFolder(dir, "diary")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(st.Current.Path) != "diary.md" {
		t.Fatalf("expected .md suffix, got %q", st.Current.Path)
	}
	// Attempting to create the same name again must refuse to overwrite.
	if _, err := w.NewFileInFolder(dir, "diary.md"); err == nil {
		t.Fatal("expected existing file error")
	}
	// Traversal / invalid names / outside dir rejected.
	for _, bad := range []string{"", "   ", "../evil.md", "a/b.md", "a\\b.md", ".."} {
		if _, err := w.NewFileInFolder(dir, bad); err == nil {
			t.Fatalf("accepted invalid filename %q", bad)
		}
	}
	if _, err := w.NewFileInFolder(outside, "x.md"); err == nil {
		t.Fatal("accepted outside directory")
	}
}

func TestFolderWatchManagerSyncAndStop(t *testing.T) {
	changed := make(chan string, 4)
	watches := map[string]*testFileWatch{}
	m := folderWatchManager{
		start: func(_ context.Context, path string) (documentFileWatch, error) {
			w := &testFileWatch{events: make(chan []mygo.FileEvent, 4), done: make(chan struct{})}
			watches[path] = w
			return w, nil
		},
		changed: func(dir string) { changed <- dir },
	}
	defer m.stopAll()

	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")
	m.sync(context.Background(), []string{dirA})
	if len(watches) != 1 || watches[dirA] == nil {
		t.Fatalf("expected watch for dirA: %+v", watches)
	}
	watches[dirA].events <- []mygo.FileEvent{{Op: mygo.FileCreate, Path: "new.md"}}
	select {
	case got := <-changed:
		if got != dirA {
			t.Fatalf("changed dir = %q, want %q", got, dirA)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for folder change")
	}

	m.sync(context.Background(), []string{dirB})
	select {
	case <-watches[dirA].done:
	case <-time.After(time.Second):
		t.Fatal("removed folder watch did not stop")
	}
	if len(m.entries) != 1 || m.entries[dirB] == nil {
		t.Fatalf("expected only dirB watched, got %+v", m.entries)
	}
}
