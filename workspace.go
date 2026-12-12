package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"liubai/locales"
)

const maxDocument = 8 << 20
const maxPicture = 20 << 20

type Appearance struct {
	Theme      string `json:"theme"`
	Auto       string `json:"auto"`
	LightTheme string `json:"lightTheme"`
	DarkTheme  string `json:"darkTheme"`
	FontSize   int    `json:"fontSize,omitempty"`
	LineWidth  string `json:"lineWidth,omitempty"`
	// FollowSystem mirrors auto == "system" for versions before auto.
	FollowSystem    bool   `json:"followSystem"`
	Layout          string `json:"layout"`
	Source          bool   `json:"source"`
	SidebarDocked   bool   `json:"sidebarDocked"`
	OutlineHidden   bool   `json:"outlineHidden"`
	TypewriterFocus *bool  `json:"typewriterFocus,omitempty"`
}
type Position struct {
	Anchor int     `json:"anchor"`
	Head   int     `json:"head"`
	Scroll float64 `json:"scroll"`
}
type Document struct {
	RecoverySourceID     string            `json:"recoverySourceID,omitempty"`
	RecoverySourceHash   string            `json:"recoverySourceHash,omitempty"`
	RecoveryContentHash  string            `json:"recoveryContentHash,omitempty"`
	ID                   string            `json:"id"`
	Title                string            `json:"title"`
	CustomTitle          bool              `json:"customTitle,omitempty"`
	GeneratedTitleSuffix string            `json:"generatedTitleSuffix,omitempty"`
	Content              string            `json:"content"`
	Excerpt              string            `json:"excerpt,omitempty"`
	Path                 string            `json:"path"`
	Updated              int64             `json:"updated"`
	Revision             int               `json:"revision"`
	Position             Position          `json:"position"`
	DiskHash             string            `json:"diskHash"`
	DiskContentHash      string            `json:"diskContentHash"`
	DiskSize             int64             `json:"diskSize,omitempty"`
	DiskModTime          int64             `json:"diskModTime,omitempty"`
	DiskInode            uint64            `json:"diskInode,omitempty"`
	BOM                  bool              `json:"bom"`
	CRLF                 bool              `json:"crlf"`
	Conflict             bool              `json:"conflict"`
	Status               string            `json:"status"`
	StatusCode           string            `json:"statusCode"`
	Pinned               bool              `json:"pinned,omitempty"`
	ImageAliases         map[string]string `json:"imageAliases,omitempty"`
}
type Summary struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Path    string   `json:"path"`
	Updated int64    `json:"updated"`
	Excerpt string   `json:"excerpt"`
	Tags    []string `json:"tags,omitempty"`
	Warning string   `json:"warning,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
}
type DocStatus struct {
	ID         string `json:"id"`
	Revision   int    `json:"revision"`
	Conflict   bool   `json:"conflict"`
	Status     string `json:"status"`
	StatusCode string `json:"statusCode"`
}
type WorkspaceState struct {
	Capture                CaptureSettings   `json:"capture"`
	Current                Document          `json:"current"`
	Recent                 []Summary         `json:"recent"`
	Appearance             Appearance        `json:"appearance"`
	Notices                []string          `json:"notices,omitempty"`
	NoticeMessages         []localeMessage   `json:"noticeMessages,omitempty"`
	GeneratedTitles        map[string]bool   `json:"-"`
	GeneratedTitleSuffixes map[string]string `json:"-"`
	QuarantineDir          string            `json:"quarantineDir,omitempty"`
}
type index struct {
	Capture          *CaptureSettings `json:"capture,omitempty"`
	LocalePreference string           `json:"localePreference,omitempty"`
	Version          int              `json:"version"`
	Current          string           `json:"current"`
	Appearance       Appearance       `json:"appearance"`
	Folders          []string         `json:"folders,omitempty"`
	Agent            bool             `json:"agent,omitempty"`
}
type Edit struct {
	RecoverySequence uint64   `json:"recoverySequence,omitempty"`
	ID               string   `json:"id"`
	Revision         int      `json:"revision"`
	Content          string   `json:"content"`
	Position         Position `json:"position"`
}
type Workspace struct {
	mu               sync.Mutex
	recovery         map[string]stagedRecovery
	root             string
	docs             map[string]*Document
	positions        map[string]Position
	positionsDirty   bool
	current          string
	capture          CaptureSettings
	appearance       Appearance
	notices          []localeMessage
	localePreference string
	quarantineDir    string
	folders          []string
	agentLog         []agentChange    // what agents changed, oldest first
	now              func() time.Time // the clock of the agent log; time.Now when nil
	agentEnabled     bool             // the user lets agents use Liubai through the liubai command
}

func uid() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func readLimited(path string, n int64) ([]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, n+1))
	if e == nil && int64(len(b)) > n {
		e = messageError("bFileTooLarge", nil)
	}
	return b, e
}
func atomicWrite(path string, data []byte, mode os.FileMode) error {
	return atomicWriteHook(path, data, mode, nil)
}
func writeQuick(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".liubai-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	return renameFile(name, path)
}
func atomicWriteHook(path string, data []byte, mode os.FileMode, beforeRename func(tmp string) error) error {
	return atomicWriteWith(path, data, mode, func(tmp string) error {
		if beforeRename != nil {
			if err := beforeRename(tmp); err != nil {
				return err
			}
		}
		return renameFile(tmp, path)
	})
}

// errKeptTemp marks a commit that lost the document: its temporary file is
// the only copy on disk, so atomicWriteWith keeps it.
var errKeptTemp = errors.New("the document is kept in its temporary file")

// atomicWriteWith writes data to a synced file beside path; commit puts it in place.
func atomicWriteWith(path string, data []byte, mode os.FileMode, commit func(tmp string) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".liubai-*")
	if err != nil {
		return err
	}
	name := f.Name()
	kept := false
	defer func() {
		if !kept {
			os.Remove(name)
		}
	}()
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = commit(name); err != nil {
		kept = errors.Is(err, errKeptTemp)
		return err
	}
	if dir, e := os.Open(filepath.Dir(path)); e == nil {
		_ = dir.Sync()
		dir.Close()
	}
	return nil
}
func decodeFile(data []byte) (content string, bom, crlf bool, err error) {
	bom = strings.HasPrefix(string(data), "\ufeff")
	if bom {
		data = data[3:]
	}
	if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return "", false, false, messageError("bUTF8Only", nil)
	}
	crlf = strings.Contains(string(data), "\r\n")
	content = strings.ReplaceAll(string(data), "\r\n", "\n")
	return
}
func diskBytes(d *Document) []byte {
	s := d.Content
	if d.CRLF {
		s = strings.ReplaceAll(s, "\n", "\r\n")
	}
	if d.BOM {
		s = "\ufeff" + s
	}
	return []byte(s)
}
func normalizeLayout(s string) string {
	if s == "split" || s == "read" {
		return s
	}
	return "single"
}
func openWorkspace(root string) (*Workspace, error) {
	if err := os.MkdirAll(filepath.Join(root, "drafts"), 0700); err != nil {
		return nil, err
	}
	w := &Workspace{capture: defaultCaptureSettings(), root: root, docs: map[string]*Document{}, positions: map[string]Position{}, appearance: Appearance{Theme: "paper", Auto: "system", LightTheme: "paper", DarkTheme: "ink", FollowSystem: true, Layout: "single"}}
	if b, err := readLimited(filepath.Join(root, "positions.json"), 64<<20); err == nil {
		var positions map[string]Position
		if json.Unmarshal(b, &positions) == nil && positions != nil {
			w.positions = positions
		}
	}
	indexPath := filepath.Join(root, "workspace.json")
	if b, err := readLimited(indexPath, 1<<20); err == nil {
		var version struct {
			Version int `json:"version"`
		}
		var x index
		if json.Unmarshal(b, &version) == nil && version.Version > 1 {
			if err := w.quarantine(indexPath, b); err != nil {
				return nil, err
			}
			w.restoreIndex(b)
			w.notices = append(w.notices, localeMessage{Key: "bNewerIndex"})
		} else if json.Unmarshal(b, &x) != nil || x.Version != 1 {
			if err := w.quarantine(indexPath, nil); err != nil {
				return nil, err
			}
			w.notices = append(w.notices, localeMessage{Key: "bRebuiltIndex"})
		} else {
			w.current = x.Current
			if knownLocale(x.LocalePreference) {
				w.localePreference = x.LocalePreference
			}
			if x.Capture != nil {
				w.capture = *x.Capture
			}
			w.agentEnabled = x.Agent
			if validTheme(x.Appearance.Theme) {
				x.Appearance.Layout = normalizeLayout(x.Appearance.Layout)
				normalizeAppearance(&x.Appearance)
				w.appearance = x.Appearance
			}
			w.folders = normalizeFolderList(x.Folders)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	paths, _ := filepath.Glob(filepath.Join(root, "drafts", "*.json"))
	corrupt := 0
	for _, p := range paths {
		b, err := readLimited(p, 64<<20)
		var d Document
		if err != nil || json.Unmarshal(b, &d) != nil || !safeID(d.ID) || filepath.Base(p) != d.ID+".json" || len(d.Content) > maxDocument {
			if err := w.quarantine(p, nil); err != nil {
				return nil, err
			}
			corrupt++
			continue
		}
		if p, ok := w.positions[d.ID]; ok {
			d.Position = clampPosition(d.Content, p)
		}
		w.docs[d.ID] = &d
	}
	if corrupt > 0 {
		w.notices = append(w.notices, localeMessage{Key: "bCorruptDrafts", Args: map[string]any{"count": corrupt}})
	}
	if len(w.docs) == 0 {
		d, err := w.newLocked("")
		if err != nil {
			return nil, err
		}
		w.current = d.ID
	}
	if w.docs[w.current] == nil {
		w.current = w.latest().ID
	}
	// Cleanup is best effort: it must never keep the app from starting.
	_ = w.purgeTrash()
	_ = purgeAgentChanges(root, time.Now())
	w.agentLog = loadAgentChanges(root)
	for id, d := range w.docs {
		if id != w.current && disposable(d) {
			_, _ = w.trash(d)
		}
	}
	if err := errors.Join(w.flushPositions(), w.saveIndex()); err != nil {
		return nil, err
	}
	return w, nil
}
func disposable(d *Document) bool {
	return d.Path == "" && !d.CustomTitle && strings.TrimSpace(d.Content) == ""
}
func (w *Workspace) latest() *Document {
	var latest *Document
	for _, d := range w.docs {
		if latest == nil || d.Updated > latest.Updated || d.Updated == latest.Updated && d.ID < latest.ID {
			latest = d
		}
	}
	return latest
}
func (w *Workspace) purgeTrash() error {
	dir := filepath.Join(w.root, "trash")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.ModTime().Before(cutoff) {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		} else if entry.Name() == "assets" && entry.IsDir() {
			subDir := filepath.Join(dir, "assets")
			subEntries, err := os.ReadDir(subDir)
			if err != nil {
				return err
			}
			for _, sub := range subEntries {
				info, err := sub.Info()
				if err != nil {
					return err
				}
				if info.ModTime().Before(cutoff) {
					if err := os.RemoveAll(filepath.Join(subDir, sub.Name())); err != nil {
						return err
					}
				}
			}
			_ = os.Remove(subDir)
		}
	}
	return nil
}

// trash moves d with its pictures to a folder of its own under trash/ and
// returns the folder's name.
func (w *Workspace) trash(d *Document) (string, error) {
	dir := filepath.Join(w.root, "trash")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	folder := time.Now().Format("20060102-150405") + "-" + d.ID
	target := filepath.Join(dir, folder)
	if err := os.Mkdir(target, 0700); err != nil {
		return "", err
	}
	assets := filepath.Join(w.root, "assets", d.ID)
	movedAssets := false
	if err := renameFile(assets, filepath.Join(target, "assets")); err == nil {
		movedAssets = true
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = os.Remove(target)
		return "", err
	}
	if err := renameFile(filepath.Join(w.root, "drafts", d.ID+".json"), filepath.Join(target, "draft.json")); err != nil {
		if movedAssets {
			err = errors.Join(err, renameFile(filepath.Join(target, "assets"), assets))
		}
		_ = os.Remove(target)
		return "", err
	}
	delete(w.docs, d.ID)
	delete(w.positions, d.ID)
	w.positionsDirty = true
	return folder, nil
}

// untrash moves the draft and the pictures of document id back from
// trash/<folder>, where trash put them, and removes the folder: it is named
// to the second, so the document could not go to the trash again within that
// second while the folder is there. The pictures go first, and go back when
// the draft cannot follow, so when moved is false the folder holds both as it
// did; should the pictures not go back either, the error says so too, and
// they are where the next untrash would put them. When moved is true, the
// draft and the pictures are back, and an error only says the emptied folder
// could not be removed.
func (w *Workspace) untrash(folder, id string) (moved bool, err error) {
	dir := filepath.Join(w.root, "trash", folder)
	pictures, assets := filepath.Join(dir, "assets"), filepath.Join(w.root, "assets", id)
	// Looked for first, unlike in trash: without the assets folder, the move
	// would fail as if there were no pictures.
	_, err = os.Lstat(pictures)
	hasPictures := err == nil
	if hasPictures {
		if err = os.MkdirAll(filepath.Dir(assets), 0700); err == nil {
			err = renameFile(pictures, assets)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return false, err
	}
	if err = renameFile(filepath.Join(dir, "draft.json"), filepath.Join(w.root, "drafts", id+".json")); err != nil {
		if hasPictures {
			err = errors.Join(err, renameFile(assets, pictures))
		}
		return false, err
	}
	return true, os.Remove(dir)
}

// discard removes a document that was never shown, with its pictures; unlike
// trash it keeps nothing.
func (w *Workspace) discard(d *Document) {
	_ = os.Remove(filepath.Join(w.root, "drafts", d.ID+".json"))
	_ = os.RemoveAll(filepath.Join(w.root, "assets", d.ID))
	delete(w.docs, d.ID)
}
func (w *Workspace) activate(d *Document) (WorkspaceState, error) {
	if current := w.docs[w.current]; current != nil && current.ID != d.ID && disposable(current) {
		_, _ = w.trash(current) // best effort: an empty draft that cannot move stays listed
	}
	return w.selectDocument(d)
}
func (w *Workspace) selectDocument(d *Document) (WorkspaceState, error) {
	w.current = d.ID
	w.check(d, true)
	err := errors.Join(w.flushPositions(), w.saveIndex())
	return w.snapshot(), err
}
func (w *Workspace) quarantine(path string, backup []byte) error {
	dir := filepath.Join(w.root, "quarantine")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	base := time.Now().Format("20060102-150405") + "-" + filepath.Base(path)
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += fmt.Sprintf("-%d", n)
		}
		target := filepath.Join(dir, name)
		if _, err := os.Lstat(target); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var err error
		if backup == nil {
			err = renameFile(path, target)
		} else {
			err = atomicWrite(target, backup, 0600)
		}
		if err == nil {
			w.quarantineDir = dir
		}
		return err
	}
}
func (w *Workspace) restoreIndex(b []byte) {
	var x struct {
		Capture          json.RawMessage            `json:"capture"`
		Current          json.RawMessage            `json:"current"`
		LocalePreference json.RawMessage            `json:"localePreference"`
		Appearance       map[string]json.RawMessage `json:"appearance"`
		Folders          json.RawMessage            `json:"folders"`
		Agent            json.RawMessage            `json:"agent"`
	}
	_ = json.Unmarshal(b, &x)
	_ = json.Unmarshal(x.Current, &w.current)
	var folders []string
	if json.Unmarshal(x.Folders, &folders) == nil {
		w.folders = normalizeFolderList(folders)
	}
	_ = json.Unmarshal(x.Agent, &w.agentEnabled)
	var locale string
	if json.Unmarshal(x.LocalePreference, &locale) == nil && knownLocale(locale) {
		w.localePreference = locale
	}
	if len(x.Capture) > 0 {
		_ = json.Unmarshal(x.Capture, &w.capture)
	}
	p := &w.appearance
	var theme, width, layout string
	var size int
	if json.Unmarshal(x.Appearance["theme"], &theme) == nil && validTheme(theme) {
		p.Theme = theme
	}
	var auto, light, dark string
	p.Auto = ""
	if json.Unmarshal(x.Appearance["auto"], &auto) == nil {
		p.Auto = auto
	}
	if json.Unmarshal(x.Appearance["lightTheme"], &light) == nil {
		p.LightTheme = light
	}
	if json.Unmarshal(x.Appearance["darkTheme"], &dark) == nil {
		p.DarkTheme = dark
	}
	if json.Unmarshal(x.Appearance["fontSize"], &size) == nil && (size == 0 || size >= 15 && size <= 22) {
		p.FontSize = size
	}
	if json.Unmarshal(x.Appearance["lineWidth"], &width) == nil && (width == "" || width == "normal" || width == "wide" || width == "full") {
		p.LineWidth = width
	}
	if json.Unmarshal(x.Appearance["layout"], &layout) == nil && (layout == "" || layout == "single" || layout == "split" || layout == "read") {
		p.Layout = normalizeLayout(layout)
	}
	for name, field := range map[string]*bool{"followSystem": &p.FollowSystem, "source": &p.Source, "sidebarDocked": &p.SidebarDocked, "outlineHidden": &p.OutlineHidden} {
		_ = json.Unmarshal(x.Appearance[name], field)
	}
	var typewriter bool
	if json.Unmarshal(x.Appearance["typewriterFocus"], &typewriter) == nil {
		p.TypewriterFocus = &typewriter
	}
	normalizeAppearance(p)
}
func safeID(s string) bool {
	if len(s) != 24 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func (w *Workspace) saveIndex() error {
	b, err := json.Marshal(index{Version: 1, Current: w.current, LocalePreference: w.localePreference, Appearance: w.appearance, Capture: &w.capture, Folders: w.folders, Agent: w.agentEnabled})
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(w.root, "workspace.json"), b, 0600)
}
func (w *Workspace) persist(d *Document) error {
	d.Excerpt = excerptOf(d.Content)
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(w.root, "drafts", d.ID+".json"), b, 0600)
}
func (w *Workspace) newLocked(content string) (*Document, error) {
	d := &Document{ID: uid(), Content: content, Title: inferredTitle(content), Updated: time.Now().UnixMilli(), StatusCode: "draftSaved", Status: locales.In("zh-Hans").BStatusDraftSaved()}
	if err := w.persist(d); err != nil {
		return nil, err
	}
	w.docs[d.ID] = d
	return d, nil
}
func (d *Document) recordDiskInfo(info os.FileInfo) {
	d.DiskSize, d.DiskModTime, d.DiskInode = 0, 0, 0
	if info != nil {
		d.DiskSize = info.Size()
		d.DiskModTime = info.ModTime().UnixNano()
		d.DiskInode = fileIdentity(info)
	}
}
func (w *Workspace) check(d *Document, reload bool) {
	if d.Path == "" {
		return
	}
	info, err := os.Stat(d.Path)
	if err != nil {
		d.Conflict = true
		d.setStatus("fileUnavailable")
		return
	}
	if d.DiskModTime != 0 && d.DiskSize == info.Size() && d.DiskModTime == info.ModTime().UnixNano() && d.DiskInode == fileIdentity(info) && !d.Conflict {
		return
	}
	b, err := readLimited(d.Path, maxDocument)
	if err != nil {
		d.Conflict = true
		d.setStatus("fileUnavailable")
		return
	}
	hash := digest(b)
	if hash == d.DiskHash {
		d.recordDiskInfo(info)
		if d.Conflict {
			d.Conflict = false
			d.setStatus("draftSaved")
			if digest([]byte(d.Content)) == d.DiskContentHash {
				d.setStatus("fileSaved")
			}
		}
		return
	}
	if reload && digest([]byte(d.Content)) == d.DiskContentHash {
		content, bom, crlf, err := decodeFile(b)
		if err != nil {
			d.Conflict = true
			d.setStatus("diskUnreadable")
			return
		}
		d.Content, d.BOM, d.CRLF = content, bom, crlf
		d.DiskHash = hash
		d.DiskContentHash = digest([]byte(content))
		d.recordDiskInfo(info)
		d.ImageAliases = nil
		d.Conflict = false
		d.Revision++
		d.Updated = time.Now().UnixMilli()
		d.setStatus("diskReloaded")
		if err := w.persist(d); err != nil {
			d.setStatus("reloadRecoveryFailed")
		}
		return
	}
	d.Conflict = true
	d.setStatus("diskConflict")
}
func (w *Workspace) snapshot() WorkspaceState {
	list := []Summary{}
	generatedTitles := map[string]bool{}
	generatedTitleSuffixes := map[string]string{}
	for _, d := range w.docs {
		if d.GeneratedTitleSuffix != "" {
			generatedTitleSuffixes[d.ID] = d.GeneratedTitleSuffix
		}
		if d.generatedTitle() {
			generatedTitles[d.ID] = true
		}
		if d.Excerpt == "" {
			d.Excerpt = excerptOf(d.Content)
		}
		list = append(list, summaryOf(d))
	}
	// Equal times fall back to the ID, as in latest(), so the list keeps one order.
	sort.Slice(list, func(i, j int) bool {
		if list[i].Pinned != list[j].Pinned {
			return list[i].Pinned
		}
		return list[i].Updated > list[j].Updated || list[i].Updated == list[j].Updated && list[i].ID < list[j].ID
	})
	return WorkspaceState{GeneratedTitleSuffixes: generatedTitleSuffixes, GeneratedTitles: generatedTitles, Current: *w.docs[w.current], Recent: list, Appearance: w.appearance, Capture: w.capture}
}
func (w *Workspace) State() WorkspaceState {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.check(w.docs[w.current], true)
	s := w.snapshot()
	s.NoticeMessages = append([]localeMessage(nil), w.notices...)
	for _, notice := range w.notices {
		s.Notices = append(s.Notices, notice.render(""))
	}
	s.QuarantineDir = w.quarantineDir
	w.notices = nil
	w.quarantineDir = ""
	return s
}
func (w *Workspace) Status(id string) (DocStatus, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return DocStatus{}, messageError("bDocumentMissing", nil)
	}
	w.check(d, true)
	return DocStatus{d.ID, d.Revision, d.Conflict, d.Status, d.StatusCode}, nil
}
func (w *Workspace) New() (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d, err := w.newLocked("")
	if err != nil {
		return WorkspaceState{}, err
	}
	return w.activate(d)
}

func (w *Workspace) NewWithTitle(title string) (WorkspaceState, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return WorkspaceState{}, messageError("bNameRequired", nil)
	}
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > 256 || strings.ContainsAny(title, "\r\n\x00") {
		return WorkspaceState{}, messageError("bWikiInvalidName", nil)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	d, err := w.newLocked("# " + title + "\n\n")
	if err != nil {
		return WorkspaceState{}, err
	}
	d.Title = title
	d.CustomTitle = true
	if err := w.persist(d); err != nil {
		w.discard(d)
		return WorkspaceState{}, err
	}
	return w.activate(d)
}

func (w *Workspace) SetPinned(id string, pinned bool) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return WorkspaceState{}, messageError("bDocumentMissing", nil)
	}
	if d.Pinned == pinned {
		return w.snapshot(), nil
	}
	old := d.Pinned
	d.Pinned = pinned
	if err := w.persist(d); err != nil {
		d.Pinned = old
		return w.snapshot(), err
	}
	return w.snapshot(), nil
}
func (w *Workspace) Delete(id string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return WorkspaceState{}, messageError("bDocumentMissing", nil)
	}
	folder, err := w.deleteLocked(d)
	if folder == "" {
		return WorkspaceState{}, err
	}
	return w.snapshot(), err
}

// deleteLocked moves d to the trash and returns the name of its folder there.
// An empty draft stands in for the last document, and the latest other one
// becomes current in place of d. An error that comes with a folder means d is
// in the trash, but the positions or the index could not be saved. The caller
// holds w.mu.
func (w *Workspace) deleteLocked(d *Document) (string, error) {
	var replacement *Document
	if len(w.docs) == 1 {
		var err error
		if replacement, err = w.newLocked(""); err != nil {
			return "", err
		}
	}
	folder, err := w.trash(d)
	if err != nil {
		if replacement != nil {
			w.discard(replacement)
		}
		return "", err
	}
	if w.current == d.ID {
		w.current = w.latest().ID
		w.check(w.docs[w.current], true)
	}
	return folder, errors.Join(w.flushPositions(), w.saveIndex())
}
func (w *Workspace) Activate(id string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return WorkspaceState{}, messageError("bDocumentMissing", nil)
	}
	return w.activate(d)
}

// Search navigation may be cancelled after the response; keep both drafts so
// restoring the origin never leaves an editor pointing at a trashed document.
func (w *Workspace) ActivateSearch(id string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return WorkspaceState{}, messageError("bDocumentMissing", nil)
	}
	return w.selectDocument(d)
}
func clampPosition(content string, p Position) Position {
	length := 0
	for _, r := range content {
		length += utf16.RuneLen(r)
	}
	return clampPositionLength(length, p)
}
func clampPositionLength(length int, p Position) Position {
	p.Anchor = max(0, min(length, p.Anchor))
	p.Head = max(0, min(length, p.Head))
	if math.IsNaN(p.Scroll) || math.IsInf(p.Scroll, 0) || p.Scroll < 0 {
		p.Scroll = 0
	}
	return p
}
func (w *Workspace) SavePosition(id string, p Position) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return messageError("bDocumentMissing", nil)
	}
	return w.savePosition(d, p)
}
func (w *Workspace) savePosition(d *Document, p Position) error {
	d.Position = clampPosition(d.Content, p)
	w.positions[d.ID] = d.Position
	w.positionsDirty = true
	return w.flushPositions()
}
func (w *Workspace) flushPositions() error {
	if !w.positionsDirty {
		return nil
	}
	b, err := json.Marshal(w.positions)
	if err == nil {
		err = writeQuick(filepath.Join(w.root, "positions.json"), b, 0600)
	}
	if err == nil {
		w.positionsDirty = false
	}
	return err
}
func (w *Workspace) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushPositions()
}
func (w *Workspace) Update(e Edit) (Document, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.updateLocked(e)
}
func (w *Workspace) updateLocked(e Edit) (Document, error) {
	d := w.docs[e.ID]
	if d == nil {
		return Document{}, messageError("bDocumentMissing", nil)
	}
	if e.Revision != d.Revision {
		return *d, messageError("bDocumentChanged", nil)
	}
	if len(e.Content) > maxDocument || !utf8.ValidString(e.Content) {
		return *d, messageError("bInvalidDocument", nil)
	}
	if d.Content == e.Content && (d.Path == "" || digest([]byte(d.Content)) == d.DiskContentHash && !d.Conflict) {
		err := w.savePosition(d, e.Position)
		return *d, err
	}
	before := *d
	d.Content = e.Content
	d.Position = clampPosition(e.Content, e.Position)
	d.Revision++
	d.Updated = time.Now().UnixMilli()
	if d.Path == "" && !d.CustomTitle {
		d.Title = inferredTitle(e.Content)
		d.GeneratedTitleSuffix = ""
	}
	d.setStatus("draftSaved")
	savedFile := false
	if d.Path != "" {
		w.check(d, false)
		if !d.Conflict {
			contentHash := digest([]byte(d.Content))
			if contentHash == d.DiskContentHash {
				d.setStatus("fileSaved")
			} else if portable, err := w.materialize(d, d.Path, false); err != nil {
				d.setStatus("imageSaveFailed")
			} else {
				clone := *d
				clone.Content = portable
				b := diskBytes(&clone)
				if hash := digest(b); hash == d.DiskHash {
					d.setStatus("fileSaved")
				} else if err := w.writeOriginal(d, b, hash, contentHash); err != nil {
					if e, ok := err.(*catalogError); ok && e.Key == "bReadOnlyTarget" {
						d.setStatus("fileReadOnly")
					} else {
						d.setStatus("fileSaveFailed")
					}
				} else {
					savedFile = true
					d.setStatus("fileSaved")
				}
			}
		}
	}
	if err := w.persist(d); err != nil {
		if !savedFile {
			*d = before
			d.setStatus("saveFailed")
			return *d, err
		}
		d.setStatus("recoveryUpdateFailed")
	}
	// A prior position-only save must not override the newer position in the draft.
	if e.RecoverySequence > 0 {
		if w.recovery == nil {
			w.recovery = map[string]stagedRecovery{}
		}
		if old := w.recovery[e.ID]; old.sequence <= e.RecoverySequence {
			w.recovery[e.ID] = stagedRecovery{sequence: e.RecoverySequence, content: d.Content, position: d.Position, length: recoveryLength(d.Content)}
		}
	}
	if _, ok := w.positions[d.ID]; ok {
		_ = w.savePosition(d, d.Position)
	}
	return *d, nil
}
func (w *Workspace) writeOriginal(d *Document, b []byte, hash, contentHash string) error {
	if err := checkWriteTarget(d.Path); err != nil {
		return err
	}
	current, err := readLimited(d.Path, maxDocument)
	if err != nil {
		return err
	}
	if digest(current) != d.DiskHash {
		d.Conflict = true
		return messageError("bDiskChanged", nil)
	}
	info, err := os.Stat(d.Path)
	if err != nil {
		return err
	}
	if err = replaceFile(d.Path, b, info.Mode().Perm()); err != nil {
		return err
	}
	d.DiskHash = hash
	d.DiskContentHash = contentHash
	info, _ = os.Stat(d.Path)
	d.recordDiskInfo(info)
	d.Conflict = false
	return nil
}
func markdownPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".mdown", ".mkd", ".txt":
		return true
	}
	return false
}

// linkedPath returns the path a link to a local document names, without its
// query and fragment. Links to shares are refused, as images are.
func linkedPath(href string) (string, bool) {
	raw, _, _ := strings.Cut(href, "#")
	raw, _, _ = strings.Cut(raw, "?")
	if p, err := url.PathUnescape(raw); err == nil {
		if drive, share := volumePath(runtime.GOOS, p); share {
			return "", false
		} else if drive {
			return p, true
		}
	}
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return "", false
	}
	p, err := url.PathUnescape(u.EscapedPath())
	return p, err == nil
}
func (w *Workspace) OpenLinked(fromID, href string) (WorkspaceState, error) {
	w.mu.Lock()
	d := w.docs[fromID]
	if d == nil {
		w.mu.Unlock()
		return WorkspaceState{}, messageError("bDocumentMissing", nil)
	}
	source := d.Path
	w.mu.Unlock()
	if source == "" {
		return WorkspaceState{}, messageError("bRelativeLinkWithoutFile", nil)
	}
	path, ok := linkedPath(href)
	if !ok {
		return WorkspaceState{}, messageError("bUnsupportedLink", nil)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(source), path)
	}
	if !markdownPath(path) {
		return WorkspaceState{}, messageError("bMarkdownLinksOnly", nil)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return WorkspaceState{}, messageError("bLinkedDocumentMissing", nil)
	}
	return w.Open(path)
}
func (w *Workspace) Open(path string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d, err := w.load(path)
	if err != nil {
		return WorkspaceState{}, err
	}
	return w.activate(d)
}

// Load lists the document for path without switching to it. A file from
// Finder or a drop can arrive while the page still holds the draft's latest
// input; the page activates the file once that input is saved, so an empty
// draft is only ever judged by what it really contains.
func (w *Workspace) Load(path string) (Document, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d, err := w.load(path)
	if err != nil {
		return Document{}, err
	}
	return *d, nil
}

// docFor is the open document of the file at p. macOS and Windows volumes
// usually ignore letter case, and a file can have other names (hard links,
// Unicode forms), so a different path still names the same file when the
// system says so. Only documents with a case-insensitively equal path or the
// same recorded inode are asked, so files on absent volumes cost nothing.
func (w *Workspace) docFor(p string) *Document {
	for _, d := range w.docs {
		if d.Path == p {
			return d
		}
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil
	}
	inode := fileIdentity(info)
	for _, d := range w.docs {
		if d.Path == "" || !strings.EqualFold(d.Path, p) && (inode == 0 || d.DiskInode != inode) {
			continue
		}
		if other, err := os.Stat(d.Path); err == nil && os.SameFile(info, other) {
			return d
		}
	}
	return nil
}

// resolvedTarget is a path to write as Open would store it: absolute, with
// the links in its folder resolved, so the file stays one document however
// it is reached later. The folder must exist.
func resolvedTarget(path string) (string, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(p)), nil
}
func (w *Workspace) load(path string) (*Document, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		return nil, err
	}
	if d := w.docFor(p); d != nil {
		return d, nil
	}
	b, err := readLimited(p, maxDocument)
	if err != nil {
		return nil, err
	}
	s, bom, crlf, err := decodeFile(b)
	if err != nil {
		return nil, err
	}
	d := &Document{ID: uid(), Title: filepath.Base(p), Content: s, Path: p, Updated: w.listedAt(), DiskHash: digest(b), DiskContentHash: digest([]byte(s)), BOM: bom, CRLF: crlf, StatusCode: "fileSaved", Status: locales.In("zh-Hans").BStatusFileSaved()}
	info, _ := os.Stat(p)
	d.recordDiskInfo(info)
	if err = w.persist(d); err != nil {
		return nil, err
	}
	w.docs[d.ID] = d
	return d, nil
}

// listedAt is the time a file is listed at: now, or just after the newest
// document when that is later, so a file just listed is on top even after the
// clock is set back, and files listed within one millisecond keep their order.
func (w *Workspace) listedAt() int64 {
	t := time.Now().UnixMilli()
	for _, d := range w.docs {
		if d.Updated >= t {
			t = d.Updated + 1
		}
	}
	return t
}
func (w *Workspace) Appearance(p Appearance) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.saveAppearance(p)
}

// saveAppearance validates and commits under w.mu; callers can merge changes
// with the latest preferences without releasing the lock before saving.
func (w *Workspace) saveAppearance(p Appearance) error {
	if !validTheme(p.Theme) || p.LightTheme != "" && (!validTheme(p.LightTheme) || darkTheme(p.LightTheme)) || p.DarkTheme != "" && !darkTheme(p.DarkTheme) {
		return messageError("bUnknownTheme", nil)
	}
	if p.Auto != "" && !validAuto(p.Auto) {
		return messageError("bUnknownAutoSwitch", nil)
	}
	if p.FontSize != 0 && (p.FontSize < 15 || p.FontSize > 22) {
		return messageError("bInvalidFontSize", nil)
	}
	if p.LineWidth != "" && p.LineWidth != "normal" && p.LineWidth != "wide" && p.LineWidth != "full" {
		return messageError("bUnknownLineWidth", nil)
	}
	if p.Layout != "" && p.Layout != "single" && p.Layout != "split" && p.Layout != "read" {
		return messageError("bUnknownLayout", nil)
	}
	p.Layout = normalizeLayout(p.Layout)
	normalizeAppearance(&p)
	old := w.appearance
	w.appearance = p
	if err := w.saveIndex(); err != nil {
		w.appearance = old
		return err
	}
	return nil
}
func (w *Workspace) Reload(id string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil || d.Path == "" {
		return WorkspaceState{}, messageError("bDocumentWithoutFile", nil)
	}
	b, err := readLimited(d.Path, maxDocument)
	if err != nil {
		return WorkspaceState{}, err
	}
	content, bom, crlf, err := decodeFile(b)
	if err != nil {
		return WorkspaceState{}, err
	}
	if digest([]byte(d.Content)) != d.DiskContentHash {
		if _, err = w.recoveryCopy(d, d.Title, d.Content); err != nil {
			return WorkspaceState{}, err
		}
	}
	d.Content = content
	d.ImageAliases = nil
	d.DiskContentHash = digest([]byte(content))
	d.BOM = bom
	d.CRLF = crlf
	d.DiskHash = digest(b)
	info, _ := os.Stat(d.Path)
	d.recordDiskInfo(info)
	d.Conflict = false
	d.setStatus("fileSaved")
	d.Revision++
	if err = w.persist(d); err != nil {
		return WorkspaceState{}, err
	}
	return w.snapshot(), nil
}

// recoveryCopy keeps content, a text of d, in a new draft titled title with
// the recovery suffix, which the sidebar lists. The pictures the text shows
// are copied from where d has them, so that the copy keeps them whatever
// becomes of d. When d is gone (nil), the copy has the text alone.
func (w *Workspace) recoveryCopy(d *Document, title, content string) (*Document, error) {
	var backup Document
	if d != nil {
		backup = *d
	}
	backup.ID = uid()
	backup.Path = ""
	backup.Title = title + locales.BRecoverySuffix()
	backup.GeneratedTitleSuffix = "recovery"
	backup.Content = content
	backup.DiskHash, backup.DiskContentHash = "", ""
	backup.recordDiskInfo(nil)
	backup.Conflict = false
	backup.setStatus("draftSaved")
	backup.Updated = time.Now().UnixMilli()
	if d != nil {
		source := *d
		source.Content = content
		if err := w.copyAssets(&source, &backup); err != nil {
			return nil, err
		}
	}
	if err := w.persist(&backup); err != nil {
		return nil, err
	}
	w.docs[backup.ID] = &backup
	return &backup, nil
}
func (w *Workspace) Overwrite(id string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil || d.Path == "" {
		return WorkspaceState{}, messageError("bDocumentWithoutFile", nil)
	}
	if err := checkWriteTarget(d.Path); err != nil {
		return WorkspaceState{}, err
	}
	b, err := readLimited(d.Path, maxDocument)
	var disk string
	if err == nil {
		if disk, _, _, err = decodeFile(b); err != nil {
			return WorkspaceState{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return WorkspaceState{}, err
	}
	keep := err == nil && digest(b) != d.DiskHash
	// Convert the pictures before keeping the disk version, so that a failure
	// here leaves no copy behind.
	content, err := w.materialize(d, d.Path, false)
	if err != nil {
		return WorkspaceState{}, err
	}
	var backup *Document
	if keep {
		backup = &Document{ID: uid(), Title: d.Title + locales.BDiskVersionSuffix(), GeneratedTitleSuffix: "diskVersion", Content: disk, Updated: time.Now().UnixMilli(), StatusCode: "draftSaved", Status: locales.In("zh-Hans").BStatusDraftSaved()}
		if err = w.copyAssets(&Document{Path: d.Path, Content: disk}, backup); err != nil {
			w.discard(backup)
			return WorkspaceState{}, err
		}
		if err = w.persist(backup); err != nil {
			w.discard(backup)
			return WorkspaceState{}, err
		}
		w.docs[backup.ID] = backup
	}
	clone := *d
	clone.Content = content
	b = diskBytes(&clone)
	if info, e := os.Stat(d.Path); e == nil {
		err = replaceFile(d.Path, b, info.Mode().Perm())
	} else if errors.Is(e, os.ErrNotExist) {
		err = atomicWrite(d.Path, b, 0644)
	} else {
		err = e
	}
	if err != nil {
		// The disk version is still on disk, so its copy goes again.
		if backup != nil {
			w.discard(backup)
		}
		return WorkspaceState{}, err
	}
	d.DiskHash = digest(b)
	d.DiskContentHash = digest([]byte(d.Content))
	info, _ := os.Stat(d.Path)
	d.recordDiskInfo(info)
	d.Conflict = false
	d.setStatus("fileSaved")
	if err = w.persist(d); err != nil {
		d.setStatus("recoveryUpdateFailed")
		return WorkspaceState{}, err
	}
	return w.snapshot(), nil
}
func (w *Workspace) Rename(id, title string) (WorkspaceState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.docs[id]
	if d == nil {
		return WorkspaceState{}, messageError("bDocumentMissing", nil)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return WorkspaceState{}, messageError("bNameRequired", nil)
	}
	if d.Path != "" {
		return WorkspaceState{}, messageError("bRenameExistingFile", nil)
	}
	old := *d
	d.Title = title
	d.CustomTitle = true
	d.GeneratedTitleSuffix = ""
	if err := w.persist(d); err != nil {
		*d = old
		return w.snapshot(), err
	}
	return w.snapshot(), nil
}
