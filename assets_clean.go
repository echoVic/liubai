package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type UnusedImageInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type UnusedImagesResult struct {
	Dir        string            `json:"dir"`
	Files      []UnusedImageInfo `json:"files"`
	TotalBytes int64             `json:"totalBytes"`
}

type CleanImagesResult struct {
	Removed    int   `json:"removed"`
	FreedBytes int64 `json:"freedBytes"`
}

func isImageAssetName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".avif", ".bmp", ".ico":
		return true
	}
	return false
}

func (w *Workspace) docAssetDir(d *Document) string {
	if d.Path != "" {
		assetDir := strings.TrimSuffix(filepath.Base(d.Path), filepath.Ext(d.Path)) + ".assets"
		return filepath.Join(filepath.Dir(d.Path), assetDir)
	}
	return filepath.Join(w.root, "assets", d.ID)
}

func (w *Workspace) referencedAssetKeysLocked() map[string]bool {
	used := map[string]bool{}
	record := func(p string) {
		if p == "" {
			return
		}
		used[cleanFolderKey(p)] = true
		if resolved, err := canonicalFolderPath(p); err == nil {
			used[cleanFolderKey(resolved)] = true
		}
	}
	for _, other := range w.docs {
		for _, target := range imageTargets(other.Content) {
			if external(target) {
				continue
			}
			if p, err := w.imagePath(other, target); err == nil {
				record(p)
			}
			if own := ownAssetFile(other.Path, target); own != "" {
				record(own)
			}
		}
	}
	return used
}

func (w *Workspace) findUnusedImagesLocked(d *Document) (UnusedImagesResult, error) {
	dir := w.docAssetDir(d)
	res := UnusedImagesResult{Dir: dir, Files: []UnusedImageInfo{}}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	used := w.referencedAssetKeysLocked()
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if d.Path != "" && !isImageAssetName(name) {
			continue
		}
		full := filepath.Join(dir, name)
		key := cleanFolderKey(full)
		resolvedKey := key
		if resolved, err := canonicalFolderPath(full); err == nil {
			resolvedKey = cleanFolderKey(resolved)
		}
		if used[key] || used[resolvedKey] {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		res.Files = append(res.Files, UnusedImageInfo{Name: name, Size: info.Size()})
		res.TotalBytes += info.Size()
	}
	sort.Slice(res.Files, func(i, j int) bool {
		return res.Files[i].Name < res.Files[j].Name
	})
	return res, nil
}

func (w *Workspace) FindUnusedImages(id string) (UnusedImagesResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return UnusedImagesResult{}, messageError("bDocumentMissing", nil)
	}
	return w.findUnusedImagesLocked(d)
}

func moveFileToTrash(src, dst string) error {
	if err := renameFile(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	info, err := in.Stat()
	if err != nil {
		_ = in.Close()
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".liubai-trash-*")
	if err != nil {
		_ = in.Close()
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = in.Close()
		return err
	}
	_ = in.Close()
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameFile(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return os.Remove(src)
}

func (w *Workspace) CleanUnusedImages(id string, revision int, names []string) (CleanImagesResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return CleanImagesResult{}, messageError("bDocumentMissing", nil)
	}
	if revision >= 0 && revision != d.Revision {
		return CleanImagesResult{}, messageError("bDocumentChanged", nil)
	}
	unused, err := w.findUnusedImagesLocked(d)
	if err != nil {
		return CleanImagesResult{}, err
	}
	byName := make(map[string]UnusedImageInfo, len(unused.Files))
	for _, f := range unused.Files {
		byName[f.Name] = f
	}
	var res CleanImagesResult
	if len(names) == 0 {
		return res, nil
	}
	trashDir := filepath.Join(w.root, "trash", "assets", fmt.Sprintf("%s-%d", d.ID, time.Now().UnixMilli()))
	createdTrash := false
	seen := map[string]bool{}
	for _, name := range names {
		if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") || seen[name] {
			continue
		}
		seen[name] = true
		info, ok := byName[name]
		if !ok {
			continue
		}
		if !createdTrash {
			if err := os.MkdirAll(trashDir, 0o700); err != nil {
				return res, err
			}
			createdTrash = true
		}
		src := filepath.Join(unused.Dir, name)
		dst := filepath.Join(trashDir, name)
		if err := moveFileToTrash(src, dst); err != nil {
			return res, err
		}
		res.Removed++
		res.FreedBytes += info.Size
	}
	if res.Removed > 0 {
		if remaining, err := os.ReadDir(unused.Dir); err == nil && len(remaining) == 0 {
			_ = os.Remove(unused.Dir)
		}
	}
	return res, nil
}
