package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode"
)

const (
	maxMountedFolders = 16
	maxFolderDepth    = 8
	maxFolderEntries  = 2000
)

type FolderEntry struct {
	Name     string        `json:"name"`
	Path     string        `json:"path"`
	IsDir    bool          `json:"isDir"`
	DocID    string        `json:"docID,omitempty"`
	Children []FolderEntry `json:"children,omitempty"`
}

type MountedFolder struct {
	Path      string        `json:"path"`
	Name      string        `json:"name"`
	Missing   bool          `json:"missing,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Entries   []FolderEntry `json:"entries"`
}

func normalizeFolderList(paths []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		key := cleanFolderKey(clean)
		if !seen[key] {
			seen[key] = true
			out = append(out, clean)
		}
	}
	return out
}

func cleanFolderKey(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(clean)
	}
	return clean
}

func canonicalFolderPath(p string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(p))
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func ignoreFolderEntry(name string, isDir bool) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return true
	}
	if isDir {
		if strings.EqualFold(name, "node_modules") || strings.HasSuffix(strings.ToLower(name), ".assets") {
			return true
		}
	}
	return false
}

func scanFolder(root string, docByPath map[string]string) MountedFolder {
	name := filepath.Base(root)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = root
	}
	folder := MountedFolder{
		Path:    root,
		Name:    name,
		Entries: []FolderEntry{},
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		folder.Missing = true
		return folder
	}
	count := 0
	truncated := false
	var walk func(dir string, depth int) []FolderEntry
	walk = func(dir string, depth int) []FolderEntry {
		items, err := os.ReadDir(dir)
		if err != nil {
			return []FolderEntry{}
		}
		entries := []FolderEntry{}
		for _, item := range items {
			if count >= maxFolderEntries {
				truncated = true
				break
			}
			if item.Type()&os.ModeSymlink != 0 {
				continue
			}
			isDir := item.IsDir()
			itemName := item.Name()
			if ignoreFolderEntry(itemName, isDir) {
				continue
			}
			full := filepath.Join(dir, itemName)
			if isDir {
				count++
				var children []FolderEntry
				if depth < maxFolderDepth {
					children = walk(full, depth+1)
				} else {
					children = []FolderEntry{}
				}
				entries = append(entries, FolderEntry{
					Name:     itemName,
					Path:     full,
					IsDir:    true,
					Children: children,
				})
				continue
			}
			if !item.Type().IsRegular() || !markdownPath(itemName) {
				continue
			}
			count++
			entries = append(entries, FolderEntry{
				Name:  itemName,
				Path:  full,
				IsDir: false,
				DocID: docByPath[cleanFolderKey(full)],
			})
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].IsDir != entries[j].IsDir {
				return entries[i].IsDir
			}
			li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
			if li != lj {
				return li < lj
			}
			return entries[i].Name < entries[j].Name
		})
		return entries
	}
	folder.Entries = walk(root, 1)
	folder.Truncated = truncated
	return folder
}

func (w *Workspace) folderSnapshot() ([]string, map[string]string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	folders := append([]string(nil), w.folders...)
	docByPath := make(map[string]string, len(w.docs))
	for _, d := range w.docs {
		if d.Path != "" {
			docByPath[cleanFolderKey(d.Path)] = d.ID
		}
	}
	return folders, docByPath
}

func (w *Workspace) Folders() []MountedFolder {
	folders, docByPath := w.folderSnapshot()
	out := make([]MountedFolder, 0, len(folders))
	for _, root := range folders {
		out = append(out, scanFolder(root, docByPath))
	}
	return out
}

func (w *Workspace) AddFolder(path string) ([]MountedFolder, error) {
	resolved, err := canonicalFolderPath(path)
	if err != nil {
		return nil, messageError("bFolderNotFound", nil)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil, messageError("bFolderNotFound", nil)
	}
	w.mu.Lock()
	for _, existing := range w.folders {
		if cleanFolderKey(existing) == cleanFolderKey(resolved) {
			w.mu.Unlock()
			return w.Folders(), nil
		}
		if eInfo, err := os.Stat(existing); err == nil && os.SameFile(info, eInfo) {
			w.mu.Unlock()
			return w.Folders(), nil
		}
	}
	if len(w.folders) >= maxMountedFolders {
		w.mu.Unlock()
		return w.Folders(), nil
	}
	old := append([]string(nil), w.folders...)
	w.folders = append(w.folders, resolved)
	if err := w.saveIndex(); err != nil {
		w.folders = old
		w.mu.Unlock()
		return nil, err
	}
	w.mu.Unlock()
	return w.Folders(), nil
}

func (w *Workspace) RemoveFolder(path string) ([]MountedFolder, error) {
	targetKey := cleanFolderKey(path)
	resolvedKey := targetKey
	if resolved, err := canonicalFolderPath(path); err == nil {
		resolvedKey = cleanFolderKey(resolved)
	}
	w.mu.Lock()
	old := append([]string(nil), w.folders...)
	next := make([]string, 0, len(w.folders))
	changed := false
	for _, existing := range w.folders {
		key := cleanFolderKey(existing)
		if key == targetKey || key == resolvedKey {
			changed = true
			continue
		}
		next = append(next, existing)
	}
	if changed {
		w.folders = next
		if err := w.saveIndex(); err != nil {
			w.folders = old
			w.mu.Unlock()
			return nil, err
		}
	}
	w.mu.Unlock()
	return w.Folders(), nil
}

func (w *Workspace) folderContains(resolvedTarget string) bool {
	w.mu.Lock()
	folders := append([]string(nil), w.folders...)
	w.mu.Unlock()
	for _, folder := range folders {
		root, err := canonicalFolderPath(folder)
		if err != nil {
			continue
		}
		if revealable(root, resolvedTarget) {
			return true
		}
	}
	return false
}

func (w *Workspace) OpenFolderFile(path string) (WorkspaceState, error) {
	if !markdownPath(path) {
		return WorkspaceState{}, messageError("bMarkdownOnly", nil)
	}
	resolved, err := canonicalFolderPath(path)
	if err != nil {
		return WorkspaceState{}, err
	}
	if !w.folderContains(resolved) {
		return WorkspaceState{}, messageError("bFolderPathOutside", nil)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return WorkspaceState{}, messageError("bRegularFileRequired", nil)
	}
	return w.Open(resolved)
}

func (w *Workspace) NewFileInFolder(dirPath, name string) (WorkspaceState, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return WorkspaceState{}, messageError("bNameRequired", nil)
	}
	if name == "." || name == ".." || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
		return WorkspaceState{}, messageError("bInvalidFilename", nil)
	}
	if !markdownPath(name) {
		name += ".md"
	}
	resolvedDir, err := canonicalFolderPath(dirPath)
	if err != nil {
		return WorkspaceState{}, messageError("bFolderNotFound", nil)
	}
	info, err := os.Stat(resolvedDir)
	if err != nil || !info.IsDir() {
		return WorkspaceState{}, messageError("bFolderNotFound", nil)
	}
	if !w.folderContains(resolvedDir) {
		return WorkspaceState{}, messageError("bFolderPathOutside", nil)
	}
	target := filepath.Join(resolvedDir, name)
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return WorkspaceState{}, messageError("bFileAlreadyExists", nil)
		}
		return WorkspaceState{}, err
	}
	_ = f.Close()
	return w.Open(target)
}
