package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFindAndCleanUnusedImagesForSavedFileAndDraft(t *testing.T) {
	w := workspace(t)
	pngB64 := base64.StdEncoding.EncodeToString(tinyPNG())

	// 1. Draft case: import 2 images, reference only 1 in content.
	draft := w.State().Current
	img1, err := w.ImportImage(draft.ID, "keep.png", pngB64)
	if err != nil {
		t.Fatal(err)
	}
	// Make a second distinct image by flipping a pixel/bytes? Use another PNG or write directly to assets/<id>/.
	draftAssets := filepath.Join(w.root, "assets", draft.ID)
	orphanDraft := filepath.Join(draftAssets, "orphan-draft.png")
	if err := os.WriteFile(orphanDraft, tinyPNG(), 0o600); err != nil {
		t.Fatal(err)
	}
	draft, err = w.Update(Edit{ID: draft.ID, Revision: draft.Revision, Content: "![keep](" + img1.Destination + ")\n"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.FindUnusedImages(draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Name != "orphan-draft.png" {
		t.Fatalf("draft unused = %+v", res)
	}
	if _, err := w.CleanUnusedImages(draft.ID, draft.Revision-1, []string{"orphan-draft.png"}); err == nil {
		t.Fatal("stale revision accepted")
	}
	cleaned, err := w.CleanUnusedImages(draft.ID, draft.Revision, []string{"orphan-draft.png", img1.Name})
	if err != nil {
		t.Fatal(err)
	}
	// img1.Name is still referenced so it must NOT be removed!
	if cleaned.Removed != 1 {
		t.Fatalf("expected 1 removed, got %+v", cleaned)
	}
	if _, err := os.Stat(orphanDraft); !os.IsNotExist(err) {
		t.Fatal("orphan draft image was not moved")
	}
	if _, err := os.Stat(filepath.Join(draftAssets, img1.Name)); err != nil {
		t.Fatal("referenced draft image was deleted")
	}

	// 2. Saved .md file case: keep referenced image + non-image user file, clean orphan image, remove empty dir when all cleaned.
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "article.md")
	_ = os.WriteFile(mdPath, []byte("# Article\n"), 0o644)
	st, err := w.Open(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	fileDoc := st.Current
	savedAssets := filepath.Join(dir, "article.assets")
	_ = os.MkdirAll(savedAssets, 0o755)
	_ = os.WriteFile(filepath.Join(savedAssets, "used.png"), tinyPNG(), 0o644)
	_ = os.WriteFile(filepath.Join(savedAssets, "unused1.png"), tinyPNG(), 0o644)
	_ = os.WriteFile(filepath.Join(savedAssets, "notes.txt"), []byte("keep me"), 0o644)

	fileDoc, err = w.Update(Edit{ID: fileDoc.ID, Revision: fileDoc.Revision, Content: "![](article.assets/used.png)\n"})
	if err != nil {
		t.Fatal(err)
	}
	res, err = w.FindUnusedImages(fileDoc.ID)
	if err != nil || len(res.Files) != 1 || res.Files[0].Name != "unused1.png" {
		t.Fatalf("saved file unused = %+v, %v", res, err)
	}
	cleaned, err = w.CleanUnusedImages(fileDoc.ID, fileDoc.Revision, []string{"unused1.png", "notes.txt"})
	if err != nil || cleaned.Removed != 1 {
		t.Fatalf("clean saved = %+v, %v", cleaned, err)
	}
	if _, err := os.Stat(filepath.Join(savedAssets, "notes.txt")); err != nil {
		t.Fatal("non-image file in .assets was touched")
	}
	matches, _ := filepath.Glob(filepath.Join(w.root, "trash", "assets", "*", "unused1.png"))
	if len(matches) != 1 {
		t.Fatalf("expected unused1.png in trash/assets, found %v", matches)
	}
}

func TestPurgeTrashRemovesOldCleanedAssets(t *testing.T) {
	w := workspace(t)
	oldDir := filepath.Join(w.root, "trash", "assets", "old-1")
	newDir := filepath.Join(w.root, "trash", "assets", "new-1")
	_ = os.MkdirAll(oldDir, 0o700)
	_ = os.MkdirAll(newDir, 0o700)
	_ = os.WriteFile(filepath.Join(oldDir, "old.png"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(newDir, "new.png"), []byte("y"), 0o600)
	oldTime := time.Now().Add(-31 * 24 * time.Hour)
	_ = os.Chtimes(oldDir, oldTime, oldTime)

	if err := w.purgeTrash(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatal("expired trash/assets dir was not purged")
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Fatal("recent trash/assets dir was wrongly purged")
	}
}
