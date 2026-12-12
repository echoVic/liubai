package main

import (
	"context"
	"encoding/json"
	"flag"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"liubai/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/transfer"
)

var desktopAction = mygo.NewEvent[string]("liubai:action")
var documentOpened = mygo.NewEvent[WorkspaceState]("liubai:opened")
var openFailed = mygo.NewEvent[OpenFailure]("liubai:open-failed")

type OpenFailure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type Desktop struct {
	capture      *captureController
	capturePanel *mygo.Window
	settings     *settingsWindow
	w            *Workspace
	win          *mygo.Window
	menuAction   func(string) func(*mygo.MenuItem, *mygo.Window)
	native       *desktopIntegration
	allowClose   atomic.Bool
	pending      atomic.Bool
	pageReady    atomic.Bool
	agentMu      sync.Mutex   // guards agent and agentErr
	agent        *agentServer // the socket the liubai command reaches Liubai through, while it is open
	agentErr     error        // why the socket could not open, for the settings page
	agentHome    string       // the home folder the liubai command and the skills go in, for tests; the user's when empty
	agentExe     string       // the program the liubai command runs, for tests; this one when empty
}

// openPath opens a file from Finder, a drop or a second launch. Once the page
// has a document it may hold input not yet sent, so the file is only listed
// and the page activates it after saving (liubai:opened); before that the
// file replaces an empty draft at once.
func (d *Desktop) openPath(path string) {
	defer d.syncNative("")
	var opened Document
	var err error
	// Open With in Finder offers any file; only what a drop accepts opens.
	if !markdownPath(path) {
		err = messageError("bMarkdownOnly", nil)
	} else if d.pageReady.Load() {
		opened, err = d.w.Load(path)
	} else {
		var state WorkspaceState
		state, err = d.w.Open(path)
		opened = state.Current
	}
	if err != nil {
		d.openFailure(path, err)
	} else {
		d.syncNative(opened.Path)
		if d.native != nil {
			// The page reads only the id; every window receives the event.
			_ = documentOpened.Broadcast(WorkspaceState{Current: Document{ID: opened.ID}})
		}
	}
	if d.win != nil {
		d.win.Show()
		d.win.Focus()
	}
}

// openFailure tells the user that the file at path did not open: on the page
// once it is ready, otherwise with the state the page asks for first.
func (d *Desktop) openFailure(path string, err error) {
	if !d.pageReady.Load() || d.native == nil {
		d.w.notifyMessage(localeMessage{Key: "bOpenFailed", Args: map[string]any{"name": filepath.Base(path), "error": err.Error()}})
		return
	}
	_ = openFailed.Broadcast(OpenFailure{Path: path, Error: err.Error()})
}

func (d *Desktop) State() WorkspaceState {
	d.pageReady.Store(true)
	d.startAgent()
	defer d.syncNative("")
	return valueIn(d.w.State(), i18n.Locale()).(WorkspaceState)
}
func (d *Desktop) Update(e Edit) (Document, error) {
	doc, err := d.w.Update(e)
	d.savedNative(e.ID, err)
	doc = documentIn(doc, i18n.Locale())
	// The page keeps its own text; sending it back on every autosave would
	// copy the whole document each time.
	doc.Content = ""
	return doc, err
}
func (d *Desktop) SavePosition(id string, p Position) error { return d.w.SavePosition(id, p) }

// Search has no caller in the page (the sidebar filters); scripts/check-search.py tests it through /api.
func (d *Desktop) Search(query string) (SearchResponse, error) {
	return d.w.Search(query, i18n.Locale())
}
func (d *Desktop) FilterDocuments(request DocumentFilterRequest) (DocumentFilterResponse, error) {
	return d.w.FilterDocuments(request, i18n.Locale())
}
func (d *Desktop) ResolveWikiLink(request WikiResolveRequest) (SearchResponse, error) {
	return d.w.ResolveWikiLink(request, i18n.Locale())
}
func (d *Desktop) Backlinks(id string) (BacklinkResponse, error) {
	return d.w.Backlinks(id, i18n.Locale())
}
func (d *Desktop) New() (WorkspaceState, error) {
	s, err := d.w.New()
	return d.currentResult(s, err, false)
}
func (d *Desktop) NewWithTitle(title string) (WorkspaceState, error) {
	s, err := d.w.NewWithTitle(title)
	return d.currentResult(s, err, false)
}
func (d *Desktop) SetPinned(id string, pinned bool) (WorkspaceState, error) {
	s, err := d.w.SetPinned(id, pinned)
	return valueIn(s, i18n.Locale()).(WorkspaceState), err
}
func (d *Desktop) SetTags(id string, revision int, tags []string) (TagEditResult, error) {
	r, err := d.w.SetTags(id, revision, tags)
	d.savedNative(id, err)
	return valueIn(r, i18n.Locale()).(TagEditResult), err
}
func (d *Desktop) FindUnusedImages(id string) (UnusedImagesResult, error) {
	return d.w.FindUnusedImages(id)
}
func (d *Desktop) CleanUnusedImages(id string, revision int, names []string) (CleanImagesResult, error) {
	return d.w.CleanUnusedImages(id, revision, names)
}
func (d *Desktop) Folders() []MountedFolder {
	return d.w.Folders()
}
func (d *Desktop) OpenFolder(ctx context.Context) ([]MountedFolder, error) {
	defer d.syncNative("")
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BOpenFolder(), Directory: true})
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return d.w.Folders(), nil
	}
	return d.w.AddFolder(paths[0])
}
func (d *Desktop) RemoveFolder(path string) ([]MountedFolder, error) {
	defer d.syncNative("")
	return d.w.RemoveFolder(path)
}
func (d *Desktop) OpenFolderFile(path string) (WorkspaceState, error) {
	s, err := d.w.OpenFolderFile(path)
	return d.currentResult(s, err, true)
}
func (d *Desktop) NewFileInFolder(dirPath, name string) (WorkspaceState, error) {
	s, err := d.w.NewFileInFolder(dirPath, name)
	return d.currentResult(s, err, true)
}
func (d *Desktop) Activate(id string) (WorkspaceState, error) {
	s, err := d.w.Activate(id)
	return d.currentResult(s, err, true)
}
func (d *Desktop) ActivateSearch(id string) (WorkspaceState, error) {
	s, err := d.w.ActivateSearch(id)
	return d.currentResult(s, err, true)
}
func (d *Desktop) Delete(id string) (WorkspaceState, error) {
	s, err := d.w.Delete(id)
	return d.currentResult(s, err, false)
}
func (d *Desktop) Status(id string) (DocStatus, error) {
	defer d.syncNative("")
	status, err := d.w.Status(id)
	return valueIn(status, i18n.Locale()).(DocStatus), err
}
func (d *Desktop) Overwrite(id string) (WorkspaceState, error) {
	s, err := d.w.Overwrite(id)
	d.savedNative(id, err)
	return d.currentResult(s, err, false)
}

// Appearance has no caller in the page (it sends UpdateAppearance); scripts/shoot-themes.py sets themes with it through /api.
func (d *Desktop) Appearance(p Appearance) error {
	if err := d.w.Appearance(p); err != nil {
		return err
	}
	if d.native != nil {
		syncWindowTheme(p)
		_ = captureAppearance.Broadcast(p)
	}
	return nil
}

// themeSourceFor is the appearance the app's theme asks of native UI. Modes
// that read the system's appearance leave it to the system: a forced source
// also turns the pages' prefers-color-scheme, which could then never go back.
func themeSourceFor(p Appearance, now time.Time) mygo.ThemeSource {
	id := p.Theme
	switch p.Auto {
	case "system", "seasons":
		return mygo.ThemeSystem
	case "hours":
		id = hoursTheme(now.Hour())
	}
	if darkTheme(id) {
		return mygo.ThemeDark
	}
	return mygo.ThemeLight
}

// windowBackground paints the window before the page loads, in the
// background of the theme the page is about to show.
func windowBackground(p Appearance, now time.Time, systemDark bool) string {
	return nativeThemes[resolveAppearanceTheme(p, now, systemDark)].page
}

// syncWindowTheme has Windows draw the window buttons, which sit on the page,
// and the menus in the app's theme rather than the system's; the pages'
// prefers-color-scheme follows it too. macOS draws traffic lights alike in
// either, and its menus and sheets keep the system's.
func syncWindowTheme(p Appearance) {
	if s := themeSourceFor(p, time.Now()); runtime.GOOS == "windows" && mygo.Theme.Source() != s {
		mygo.Theme.SetSource(s)
	}
}
func (d *Desktop) ImportImage(id, name, data string) (ImageResult, error) {
	return d.w.ImportImage(id, name, data)
}
func (d *Desktop) ReadImage(id, dest string) (ImageResult, error) { return d.w.ReadImage(id, dest) }
func (d *Desktop) Reload(id string) (WorkspaceState, error) {
	s, err := d.w.Reload(id)
	if err == nil {
		d.savedNative(id, nil)
	}
	return d.currentResult(s, err, false)
}
func (d *Desktop) Rename(id, title string) (WorkspaceState, error) {
	s, err := d.w.Rename(id, title)
	return d.currentResult(s, err, false)
}
func (d *Desktop) OpenLinked(id, href string) (WorkspaceState, error) {
	s, err := d.w.OpenLinked(id, href)
	return d.currentResult(s, err, true)
}
func (d *Desktop) Open(ctx context.Context) (WorkspaceState, error) {
	defer d.syncNative("")
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BOpenMarkdown(), Multiple: true, Filters: []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md", "markdown", "mdown", "mkd", "txt"}}}})
	if err != nil {
		return WorkspaceState{}, err
	}
	return d.openChosen(paths)
}

// openChosen opens the files chosen in the Open dialog, which may be several,
// such as every document in a folder. Each is listed, the first chosen on top,
// and the first that opens is shown. A file that does not open is named, as a
// failed drop is, and the rest open anyway; when none opens, or none was
// chosen, the document on screen stays.
func (d *Desktop) openChosen(paths []string) (WorkspaceState, error) {
	failed := make([]error, len(paths))
	var first Document
	// A file listed later is newer, so listing from the last puts the first on top.
	for i := len(paths) - 1; i >= 0; i-- {
		doc, err := d.w.Load(paths[i])
		if err != nil {
			failed[i] = err
			continue
		}
		d.syncNative(doc.Path)
		first = doc
	}
	for i, err := range failed {
		if err != nil {
			d.openFailure(paths[i], err)
		}
	}
	if first.ID == "" {
		return valueIn(d.w.State(), i18n.Locale()).(WorkspaceState), nil
	}
	s, err := d.w.Activate(first.ID)
	return d.currentResult(s, err, true)
}
func (d *Desktop) SaveAs(ctx context.Context, id string) (ExportResult, error) {
	defer d.syncNative("")
	// Name the document being saved, without State's side effects (draining notices, checking the disk).
	d.w.mu.Lock()
	doc := d.w.docs[id]
	if doc == nil {
		d.w.mu.Unlock()
		return ExportResult{}, messageError("bDocumentMissing", nil)
	}
	name := documentFilename(documentIn(*doc, i18n.Locale()).Title, ".md")
	d.w.mu.Unlock()
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BSaveMarkdown(), DefaultPath: name, Filters: []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}}})
	if err != nil {
		return ExportResult{}, err
	}
	if path == "" {
		return ExportResult{Cancelled: true}, nil
	}
	result, err := d.w.SaveAs(id, path)
	d.savedNative(id, err)
	d.w.mu.Lock()
	current := d.w.current
	d.w.mu.Unlock()
	if err == nil && result.Document.ID == current {
		d.syncNative(result.Document.Path)
	}
	return result, err
}
func (d *Desktop) Export(ctx context.Context, id string, allowMissing bool) (ExportResult, error) {
	d.w.mu.Lock()
	doc := d.w.docs[id]
	if doc == nil {
		d.w.mu.Unlock()
		return ExportResult{}, messageError("bDocumentMissing", nil)
	}
	name := documentFilename(documentIn(*doc, i18n.Locale()).Title, ".zip")
	d.w.mu.Unlock()
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BExportZIP(), DefaultPath: name, Filters: []mygo.FileFilter{{Name: "ZIP", Extensions: []string{"zip"}}}})
	if err != nil {
		return ExportResult{}, err
	}
	if path == "" {
		return ExportResult{Cancelled: true}, nil
	}
	r, err := d.w.Export(id, path, allowMissing)
	r.Document = Document{} // the page reads the path and the image counts only
	return r, err
}
func (d *Desktop) Delivery(id string) (Delivery, error) {
	r, err := d.w.Delivery(id)
	return deliveryIn(r, i18n.Locale()), err
}
func (d *Desktop) CopyRich(html, text string) error {
	if len(html)+len(text) > 64<<20 {
		return messageError("bCopyTooLarge", nil)
	}
	return mygo.Clipboard.Write(transfer.New(transfer.NewItem(transfer.Bytes(transfer.HTML, []byte(html)), transfer.Bytes(transfer.Text, []byte(text)))))
}
func (d *Desktop) ClipboardText() (string, error) {
	text, err := mygo.Clipboard.ReadFormat(transfer.Text)
	return string(text), err
}
func (d *Desktop) OpenLink(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto") {
		return messageError("bUnsupportedLink", nil)
	}
	return mygo.Shell.OpenExternal(raw)
}
func (d *Desktop) Rescue(ctx context.Context, id, content string) (ExportResult, error) {
	path, e := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BSaveRecovery(), DefaultPath: locales.BRecoveryFilename(), Filters: []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}}})
	if e != nil {
		return ExportResult{}, e
	}
	if path == "" {
		return ExportResult{Cancelled: true}, nil
	}
	return d.w.SaveRecovery(id, content, path)
}
func (d *Desktop) PDF(ctx context.Context, title string) (ExportResult, error) {
	if d.native == nil || d.win == nil {
		return ExportResult{}, messageError("bDesktopPDFOnly", nil)
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BExportPDF(), DefaultPath: documentFilename(title, ".pdf"), Filters: []mygo.FileFilter{{Name: "PDF", Extensions: []string{"pdf"}}}})
	if err != nil {
		return ExportResult{}, err
	}
	if path == "" {
		return ExportResult{Cancelled: true}, nil
	}
	b, err := d.win.Page().PrintToPDF(mygo.PDFOptions{PageSize: mygo.PageA4, Background: true})
	if err != nil {
		return ExportResult{}, err
	}
	if err = checkWriteTarget(path); err != nil {
		return ExportResult{}, err
	}
	if err = atomicWrite(path, b, 0644); err != nil {
		return ExportResult{}, err
	}
	return ExportResult{Path: path}, nil
}
func (d *Desktop) SaveHTML(ctx context.Context, title, html string) (ExportResult, error) {
	if len(html) > 64<<20 {
		return ExportResult{}, messageError("bHTMLTooLarge", nil)
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BSaveHTML(), DefaultPath: documentFilename(title, ".html"), Filters: []mygo.FileFilter{{Name: "HTML", Extensions: []string{"html"}}}})
	if err != nil {
		return ExportResult{}, err
	}
	if path == "" {
		return ExportResult{Cancelled: true}, nil
	}
	if err = checkWriteTarget(path); err != nil {
		return ExportResult{}, err
	}
	if err = atomicWrite(path, []byte(html), 0644); err != nil {
		return ExportResult{}, err
	}
	return ExportResult{Path: path}, nil
}
func (d *Desktop) SaveDOCX(ctx context.Context, title string, data []byte) (ExportResult, error) {
	if len(data) > 64<<20 {
		return ExportResult{}, messageError("bWordTooLarge", nil)
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: locales.BSaveWordDocument(), DefaultPath: documentFilename(title, ".docx"), Filters: []mygo.FileFilter{{Name: "Word", Extensions: []string{"docx"}}}})
	if err != nil {
		return ExportResult{}, err
	}
	if path == "" {
		return ExportResult{Cancelled: true}, nil
	}
	if err = checkWriteTarget(path); err != nil {
		return ExportResult{}, err
	}
	if err = atomicWrite(path, data, 0644); err != nil {
		return ExportResult{}, err
	}
	return ExportResult{Path: path}, nil
}
func (d *Desktop) Close() {
	d.allowClose.Store(true)
	if d.native != nil {
		mygo.App.Quit()
	}
}
func (d *Desktop) SetPending(pending bool) {
	d.pending.Store(pending)
	if d.native != nil {
		d.native.mu.Lock()
		d.native.edited.setPending(time.Now(), pending)
		d.native.mu.Unlock()
		d.native.signal()
	}
}

func (d *Desktop) StageRecovery(update RecoveryUpdate) error { return d.w.stageRecovery(update) }

func (d *Desktop) RecoveryNamespace() string { return digest([]byte(d.w.root))[:24] }

func (d *Desktop) RestoreRecovery(update RecoveryUpdate) error {
	// Each renderer restart begins a fresh sequence. Restoration occurs before
	// the editor is seeded, and creates a separate, deduplicated draft.
	d.w.mu.Lock()
	exists := d.w.docs[update.ID] != nil
	update.Sequence = d.w.recovery[update.ID].sequence + 1
	d.w.mu.Unlock()
	if !exists {
		return nil
	} // Intentionally removed documents stay removed.
	if err := d.w.stageRecovery(update); err != nil {
		return err
	}
	err := d.w.flushRecovery()
	if err != nil {
		// Failed replay stays in the renderer journal. It must not become the
		// seed for the new renderer's live sequence, which begins at one.
		d.w.mu.Lock()
		delete(d.w.recovery, update.ID)
		d.w.mu.Unlock()
	}
	return err
}

// Reveal shows the quarantine folder State reported. It lies in the
// workspace, and nothing outside it is revealed for the page.
func (d *Desktop) Reveal(path string) {
	if revealable(d.w.root, path) {
		mygo.Shell.ShowItemInFolder(path)
	}
}
func (d *Desktop) RevealDocument(id string) error {
	d.w.mu.Lock()
	doc := d.w.docs[id]
	path := ""
	if doc != nil {
		path = doc.Path
	}
	d.w.mu.Unlock()
	if doc == nil {
		return messageError("bDocumentMissing", nil)
	}
	if path == "" {
		return messageError("bDraftHasNoFile", nil)
	}
	if _, err := os.Stat(path); err != nil {
		return messageError("bFileUnavailable", nil)
	}
	mygo.Shell.ShowItemInFolder(path)
	return nil
}
func (d *Desktop) CheckForUpdates() { updater.CheckForUpdates() }
func (d *Desktop) About()           { showAbout(locales.In(i18n.Locale())) }
func (d *Desktop) requestClose()    { _ = desktopAction.Broadcast("close") }

func revealable(root, path string) bool {
	if path == "" {
		return false
	}
	root, e1 := filepath.Abs(root)
	p, e2 := filepath.Abs(path)
	rel, e3 := filepath.Rel(root, p)
	return e1 == nil && e2 == nil && e3 == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func quitAllowed(allowClose, pending bool) bool { return allowClose || !pending }

// feedbackURL is the app's GitHub issue form. The menus and the settings
// window both lead there, so that reporting a problem needs no search.
const feedbackURL = "https://github.com/echoVic/liubai/issues/new"

func menuTemplate(action func(string) func(*mygo.MenuItem, *mygo.Window)) []*mygo.MenuItem {
	return menuTemplateFor(runtime.GOOS, locales.In(i18n.Locale()), action)
}

func showAbout(msgs locales.Messages) {
	mygo.App.ShowAboutPanel(mygo.AboutPanelOptions{ApplicationName: msgs.BMenuAppName(), ApplicationVersion: mygo.App.Version()})
}

// appNameFor is the name MyGo knows the app by: it keys the single-instance
// lock, PathUserData (window state, recent documents, the updater's state)
// and on Windows the WebView2 profile. Windows also keeps the chosen language
// in PathUserData, and a second launch finds the first by the lock, so there
// the name is mygo.json's in every language and only the window title is
// localized. macOS keeps the language in the app's defaults, hands
// documents to the running app, and gets PathUserData from pinUserData.
func appNameFor(goos string, msgs locales.Messages) string {
	if goos == "darwin" {
		return msgs.BMenuAppName()
	}
	return "Liubai"
}

// pinUserData returns config/Liubai for PathUserData. MyGo would put its
// state under App.Name(), which on macOS follows the language, so switching
// language started window positions, Open Recent and the update choices
// afresh. Each file there comes over from a localized folder when that copy
// was written last, and the copy it displaces takes its place, so nothing is
// deleted and a launch in an older version still finds its own.
func pinUserData(config string, names []string) (string, error) {
	dir := filepath.Join(config, "Liubai")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for _, name := range names {
		if name == "Liubai" || name == "" || filepath.Base(name) != name {
			continue
		}
		for _, file := range []string{"window-state.json", "recent-documents.json", "updater.json"} {
			adoptUserFile(filepath.Join(config, name, file), filepath.Join(dir, file))
		}
	}
	return dir, nil
}

// adoptUserFile swaps src and dst when src is newer, in three renames
// through src+".moving"; a launch cut short between them is completed or
// undone by the next.
func adoptUserFile(src, dst string) {
	held := src + ".moving"
	if _, err := os.Stat(held); err == nil {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			_ = os.Rename(held, dst)
		} else if _, err := os.Stat(src); os.IsNotExist(err) {
			_ = os.Rename(held, src)
		}
	}
	from, err := os.Stat(src)
	if err != nil || !from.Mode().IsRegular() {
		return
	}
	to, err := os.Stat(dst)
	exists := err == nil
	if exists && !from.ModTime().After(to.ModTime()) || !exists && !os.IsNotExist(err) {
		return
	}
	if os.Rename(src, held) != nil {
		return
	}
	if exists && os.Rename(dst, src) != nil {
		_ = os.Rename(held, src)
		return
	}
	if os.Rename(held, dst) != nil {
		if exists {
			_ = os.Rename(src, dst)
		}
		_ = os.Rename(held, src)
	}
}

// pinLogs returns ~/Library/Logs/Liubai for PathLogs, created. Since MyGo
// 0.11 a packaged app writes the panic that ends it to crash.log there, and
// on macOS PathLogs is ~/Library/Logs/<App.Name()>, which follows the
// language as PathUserData did. MyGo creates only its default folders, not
// one given to SetPath.
func pinLogs(home string) (string, error) {
	dir := filepath.Join(home, "Library", "Logs", "Liubai")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// menuTemplateFor follows the habits of each system. macOS has the app menu
// and the Window menu. Windows has neither: Exit ends File, and Help holds the
// update check and About. Its menus open with Alt or F10, since the window has
// no menu bar under its hidden title bar.
func menuTemplateFor(goos string, msgs locales.Messages, action func(string) func(*mygo.MenuItem, *mygo.Window)) []*mygo.MenuItem {
	mac := goos == "darwin"
	about := &mygo.MenuItem{Label: msgs.BMenuAbout(), Click: func(*mygo.MenuItem, *mygo.Window) { showAbout(msgs) }}
	updates := &mygo.MenuItem{Label: msgs.BMenuCheckForUpdates(), Click: func(*mygo.MenuItem, *mygo.Window) { updater.CheckForUpdates() }}
	feedback := &mygo.MenuItem{Label: msgs.BMenuFeedback(), Click: func(*mygo.MenuItem, *mygo.Window) { _ = mygo.Shell.OpenExternal(feedbackURL) }}
	// Microsoft Pinyin and Sogou switch to Traditional Chinese on Ctrl+Shift+F,
	// so Windows has Typora's F8 for focus mode, and its Ctrl+Y for redo.
	focus, redo := "CmdOrCtrl+Shift+F", "CmdOrCtrl+Shift+Z"
	if !mac {
		focus, redo = "F8", "Ctrl+Y"
	}
	file := []*mygo.MenuItem{{Label: msgs.BMenuNew(), Accelerator: "CmdOrCtrl+N", Click: action("new")}, {Label: msgs.BMenuOpen(), Accelerator: "CmdOrCtrl+O", Click: action("open")}, {Role: mygo.RoleOpenRecent, Label: msgs.BMenuOpenRecent()}, {Label: msgs.BMenuCapture(), Click: action("capture")}, {Label: msgs.BMenuOpenFolder(), Click: action("openFolder")}, mygo.Separator(), {Label: msgs.BMenuSave(), Accelerator: "CmdOrCtrl+S", Click: action("save")}, {Label: msgs.BMenuSaveAs(), Accelerator: "CmdOrCtrl+Shift+S", Click: action("saveAs")}, mygo.Separator(), {Label: msgs.BMenuExport(), Click: action("deliver")}, {Label: msgs.BMenuExportPDF(), Accelerator: "CmdOrCtrl+P", Click: action("pdf")}, mygo.Separator()}
	editItems := []*mygo.MenuItem{{Label: msgs.BMenuUndo(), Accelerator: "CmdOrCtrl+Z", Click: action("undo")}, {Label: msgs.BMenuRedo(), Accelerator: redo, Click: action("redo")}, mygo.Separator(), {Role: mygo.RoleCut, Label: msgs.BMenuCut()}, {Role: mygo.RoleCopy, Label: msgs.BMenuCopy()}, {Role: mygo.RolePaste, Label: msgs.BMenuPaste()}, {Label: msgs.BMenuPastePlain(), Accelerator: "CmdOrCtrl+Shift+V", Click: action("pastePlain")}, {Role: mygo.RoleSelectAll, Label: msgs.BMenuSelectAll()}, mygo.Separator(), {Label: msgs.BMenuFind(), Accelerator: "CmdOrCtrl+F", Click: action("find")}}
	settings := &mygo.MenuItem{Label: msgs.FSettings(), Accelerator: "CmdOrCtrl+,", Click: action("settings")}
	if !mac {
		editItems = append(editItems, mygo.Separator(), settings)
	}
	edit := &mygo.MenuItem{Label: msgs.BMenuEdit(), Submenu: editItems}
	view := &mygo.MenuItem{Label: msgs.BMenuView(), Submenu: []*mygo.MenuItem{{Label: msgs.BMenuFocus(), Accelerator: focus, Click: action("focus")}, {Label: msgs.BMenuLayout(), Accelerator: "CmdOrCtrl+\\", Click: action("layout")}, {Label: msgs.BMenuRead(), Accelerator: "CmdOrCtrl+Shift+R", Click: action("read")}, {Label: msgs.BMenuSource(), Accelerator: "CmdOrCtrl+Shift+M", Click: action("source")}, {Label: msgs.BMenuCommands(), Accelerator: "CmdOrCtrl+K", Click: action("commands")}, {Label: msgs.BMenuQuickSwitch(), Accelerator: "CmdOrCtrl+J", Click: action("quickSwitch")}, mygo.Separator(), {Role: mygo.RoleToggleFullScreen, Label: msgs.BMenuFullscreen()}}}
	if !mac {
		return []*mygo.MenuItem{
			{Label: msgs.BMenuFile(), Submenu: append(file, &mygo.MenuItem{Role: mygo.RoleQuit, Label: msgs.BMenuExit()})},
			edit, view,
			{Label: msgs.BMenuHelp(), Submenu: []*mygo.MenuItem{updates, feedback, mygo.Separator(), about}},
		}
	}
	return []*mygo.MenuItem{
		{Label: msgs.BMenuAppName(), Submenu: []*mygo.MenuItem{about, updates, feedback, mygo.Separator(), settings, mygo.Separator(), {Role: mygo.RoleHide, Label: msgs.BMenuHide()}, {Role: mygo.RoleHideOthers, Label: msgs.BMenuHideOthers()}, {Role: mygo.RoleUnhide, Label: msgs.BMenuShowAll()}, mygo.Separator(), {Role: mygo.RoleQuit, Label: msgs.BMenuQuit()}}},
		{Label: msgs.BMenuFile(), Submenu: append(file, &mygo.MenuItem{Role: mygo.RoleClose, Label: msgs.BMenuCloseWindow()})},
		edit, view,
		{Label: msgs.BMenuWindow(), Submenu: []*mygo.MenuItem{{Role: mygo.RoleMinimize, Label: msgs.BMenuMinimize()}, {Role: mygo.RoleZoom, Label: msgs.BMenuZoom()}, mygo.Separator(), {Role: mygo.RoleFront, Label: msgs.BMenuFront()}}},
	}
}

func main() {
	// The liubai command, before anything that may start the interface: the
	// flags' help below asks the interface for its language.
	if len(os.Args) > 1 && os.Args[1] == "--cli" {
		os.Exit(runCLI(os.Args[2:], defaultCLIEnv()))
	}
	webAddr := flag.String("web", "", locales.BWebHelp())
	dataDir := flag.String("data-dir", "", locales.BDataDirHelp())
	flag.Parse()
	if *webAddr == "" {
		mygo.App.SetName(appNameFor(runtime.GOOS, locales.In(i18n.Locale())))
	}
	web := frontendFiles()
	if *webAddr == "" && os.Getenv("MYGO_GENERATE") != "" {
		mygo.Bind(&Desktop{})
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *webAddr == "" {
		if !mygo.App.RequestSingleInstanceLock() {
			return
		}
		if runtime.GOOS == "darwin" {
			var names []string
			for _, l := range locales.Catalog.Languages() {
				names = append(names, appNameFor(runtime.GOOS, locales.In(l)))
			}
			if config, err := os.UserConfigDir(); err == nil {
				if dir, err := pinUserData(config, names); err == nil {
					mygo.App.SetPath(mygo.PathUserData, dir)
				}
			}
			// Before App.Run, which starts writing crashes to PathLogs.
			if home, err := os.UserHomeDir(); err == nil {
				if dir, err := pinLogs(home); err == nil {
					mygo.App.SetPath(mygo.PathLogs, dir)
				}
			}
		}
	}
	root := *dataDir
	if root == "" {
		p, e := os.UserConfigDir()
		if e != nil {
			log.Fatal(e)
		}
		root = filepath.Join(p, "Liubai")
		if *webAddr != "" {
			root = filepath.Join(p, "Liubai-Development")
		}
	}
	w, err := openWorkspace(root)
	if err != nil {
		if *webAddr != "" {
			log.Fatal(err)
		}
		mygo.App.WhenReady(func() {
			_, _ = mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError, Title: locales.BStartupFailed(), Message: locales.BStorageUnavailable(), Detail: root + "\n" + err.Error(), Buttons: []string{locales.BExit()}})
			mygo.App.Quit()
		})
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}
	d := &Desktop{w: w}
	if *webAddr != "" {
		if err := serveWeb(*webAddr, web, d); err != nil {
			log.Fatal(err)
		}
		return
	}
	// The liubai command and the skills follow Liubai when it moved or was
	// updated. The -web server leaves them to the app.
	if w.AgentEnabled() {
		if err := d.agentInstaller().Refresh(); err != nil {
			log.Print(err)
		}
	}
	// Check every 4 hours instead of the default day, so a new release shows up the same day.
	mygo.Use(updater.New(updater.Options{Interval: 4 * time.Hour}))
	if runtime.GOOS != "darwin" {
		// Off macOS MyGo keeps the chosen language in a file of PathUserData,
		// which 0.6.0 looked for under the localized app name. The workspace's
		// choice, the one the language setting shows, decides.
		mygo.App.SetLocale(w.localePreference)
	}
	d.native = newDesktopIntegration(w)
	defer d.native.cancel()
	mygo.SetFrontend(web)
	mygo.Bind(d)
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		mygo.GlobalShortcut.UnregisterAll()
		d.native.cancel()
		if err := w.Flush(); err != nil {
			log.Print(err)
		}
	})
	mygo.App.OnQuit(d.stopAgent)
	mygo.App.WhenReady(func() {
		w.mu.Lock()
		appearance := w.appearance
		w.mu.Unlock()
		syncWindowTheme(appearance)
		if runtime.GOOS == "windows" {
			// The hours change the theme on the clock, with no Appearance call.
			go func() {
				for range time.Tick(time.Minute) {
					w.mu.Lock()
					p := w.appearance
					w.mu.Unlock()
					syncWindowTheme(p)
				}
			}()
		}
		bg := windowBackground(appearance, time.Now(), mygo.Theme.IsDark())
		// On Windows the window buttons are as tall as the 64px top bar; macOS ignores TitleBarHeight.
		d.win = mygo.NewWindow(mygo.WindowOptions{Title: locales.BMenuAppName(), URL: "/", Width: 1120, Height: 820, MinWidth: 680, MinHeight: 540, Hidden: true, TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: 64, BackgroundColor: bg, StateKey: "liubai-editor"})
		go d.native.run(d.win)
		openedAtLogin := mygo.App.WasOpenedAtLogin()
		d.win.OnReadyToShow(func() {
			if !openedAtLogin {
				d.win.Show()
			}
		})
		d.initCapture()
		// The hidden capture panel outlives the editor window, so close the app explicitly.
		d.win.OnClosed(func() { mygo.App.Quit() })
		d.win.OnFileDrop(func(e *mygo.FileDropEvent) {
			var paths []string
			for _, path := range e.Paths {
				if markdownPath(path) {
					paths = append(paths, path)
				} else if !strings.HasPrefix(mime.TypeByExtension(strings.ToLower(filepath.Ext(path))), "image/") {
					_ = openFailed.Broadcast(OpenFailure{Path: path, Error: locales.BMarkdownOnly()})
				}
			}
			go func() {
				for i := len(paths) - 1; i >= 0; i-- {
					d.openPath(paths[i])
				}
			}()
		})
		d.win.OnClose(func(e *mygo.CloseEvent) {
			if quitAllowed(d.allowClose.Load(), d.pending.Load()) {
				d.allowClose.Store(true)
				return
			}
			e.PreventDefault()
			d.requestClose()
		})
		action := func(s string) func(*mygo.MenuItem, *mygo.Window) {
			return func(*mygo.MenuItem, *mygo.Window) {
				if s == "capture" {
					d.ShowCapture()
					return
				}
				if s == "settings" {
					d.ShowSettings("")
					return
				}
				_ = desktopAction.Emit(d.win, s)
			}
		}
		d.menuAction = action
		d.refreshLocale()
		mygo.App.OnLocaleChanged(func(string) { d.refreshLocale() })
		mygo.App.OnActivate(func(visible bool) {
			if !visible {
				d.win.Show()
				d.win.Focus()
			}
		})
		d.win.Page().OnWillNavigate(func(e *mygo.NavigateEvent) { e.PreventDefault() })
	})
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if e.SessionEnding {
			d.allowClose.Store(true)
			if err := d.w.flushRecovery(); err != nil {
				log.Printf("session recovery: %v", err)
			}
			return
		}
		if !quitAllowed(d.allowClose.Load(), d.pending.Load()) {
			e.PreventDefault()
			d.requestClose()
		} else {
			d.allowClose.Store(true)
		}
	})
	mygo.App.OnOpenFile(func(path string) {
		go d.openPath(path)
	})
	// A second launch hands its files to OnOpenFile; without any, it still asks for the window.
	mygo.App.OnSecondInstance(func([]string, string) {
		if d.win != nil {
			d.win.Show()
			d.win.Focus()
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// Development mode uses the same workspace service with an isolated data dir.
// No unrestricted file-path API is exposed; file import/export uses the browser.
func serveWeb(addr string, web fs.FS, d *Desktop) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return os.ErrInvalid
	}
	mux := http.NewServeMux()
	type ticket struct {
		path, name string
		created    time.Time
	}
	downloadDir := filepath.Join(d.w.root, "downloads")
	if err := os.MkdirAll(downloadDir, 0700); err != nil {
		return err
	}
	if files, err := os.ReadDir(downloadDir); err == nil {
		for _, f := range files {
			if info, e := f.Info(); e == nil && time.Since(info.ModTime()) > 10*time.Minute {
				_ = os.Remove(filepath.Join(downloadDir, f.Name()))
			}
		}
	}
	downloads := map[string]ticket{}
	var downloadMu sync.Mutex
	mux.HandleFunc("/download/", func(out http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Host != addr {
			http.Error(out, "invalid request", 400)
			return
		}
		token := strings.TrimPrefix(r.URL.Path, "/download/")
		downloadMu.Lock()
		t, ok := downloads[token]
		downloadMu.Unlock()
		if !ok || time.Since(t.created) > 10*time.Minute {
			http.NotFound(out, r)
			return
		}
		out.Header().Set("Content-Type", "application/zip")
		out.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": t.name}))
		out.Header().Set("Cache-Control", "no-store")
		http.ServeFile(out, r, t.path)
	})
	mux.Handle("/", http.FileServer(http.FS(web)))
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Host != addr {
			http.Error(w, "invalid request", 400)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+addr {
			http.Error(w, "invalid origin", 400)
			return
		}
		var req struct {
			Locale string            `json:"locale"`
			Method string            `json:"method"`
			Args   []json.RawMessage `json:"args"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		arg := func(i int, v any) error {
			if i >= len(req.Args) {
				return os.ErrInvalid
			}
			return json.Unmarshal(req.Args[i], v)
		}
		var value any
		var e error
		switch req.Method {
		case "State":
			value = d.State()
		case "Search":
			var query string
			e = arg(0, &query)
			if e == nil {
				value, e = d.w.Search(query, req.Locale)
			}
		case "FilterDocuments":
			var request DocumentFilterRequest
			e = arg(0, &request)
			if e == nil {
				value, e = d.w.FilterDocuments(request, req.Locale)
			}
		case "ResolveWikiLink":
			var request WikiResolveRequest
			e = arg(0, &request)
			if e == nil {
				value, e = d.w.ResolveWikiLink(request, req.Locale)
			}
		case "Backlinks":
			var id string
			e = arg(0, &id)
			if e == nil {
				value, e = d.w.Backlinks(id, req.Locale)
			}
		case "SetLocale":
			var tag string
			e = arg(0, &tag)
			if e == nil {
				e = d.SetLocale(tag)
			}
		case "SaveCapture", "AppendCapture":
			var note CaptureRequest
			e = arg(0, &note)
			if e == nil {
				if req.Method == "SaveCapture" {
					value, e = d.SaveCapture(note)
				} else {
					value, e = d.AppendCapture(note)
				}
			}
		case "HideCapture":
			d.HideCapture()
		case "ShowCapture":
			d.ShowCapture()
		case "GetCaptureSettings":
			value = d.GetCaptureSettings()
		case "GetCaptureContext":
			value = d.GetCaptureContext()
		case "SetCaptureSettings":
			var p CaptureSettings
			e = arg(0, &p)
			if e == nil {
				e = d.SetCaptureSettings(p)
			}
		case "New":
			value, e = d.New()
		case "NewWithTitle":
			var title string
			e = arg(0, &title)
			if e == nil {
				value, e = d.w.NewWithTitle(title)
			}
		case "SetPinned":
			var id string
			var pinned bool
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &pinned)
			}
			if e == nil {
				value, e = d.w.SetPinned(id, pinned)
			}
		case "SetTags":
			var id string
			var revision int
			var tags []string
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &revision)
			}
			if e == nil {
				e = arg(2, &tags)
			}
			if e == nil {
				value, e = d.w.SetTags(id, revision, tags)
			}
		case "FindUnusedImages":
			var id string
			e = arg(0, &id)
			if e == nil {
				value, e = d.w.FindUnusedImages(id)
			}
		case "CleanUnusedImages":
			var id string
			var revision int
			var names []string
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &revision)
			}
			if e == nil {
				e = arg(2, &names)
			}
			if e == nil {
				value, e = d.w.CleanUnusedImages(id, revision, names)
			}
		case "Folders":
			value = d.w.Folders()
		case "AddFolder":
			var path string
			e = arg(0, &path)
			if e == nil {
				value, e = d.w.AddFolder(path)
			}
		case "RemoveFolder":
			var path string
			e = arg(0, &path)
			if e == nil {
				value, e = d.w.RemoveFolder(path)
			}
		case "OpenFolderFile":
			var path string
			e = arg(0, &path)
			if e == nil {
				value, e = d.w.OpenFolderFile(path)
			}
		case "NewFileInFolder":
			var dirPath, name string
			e = arg(0, &dirPath)
			if e == nil {
				e = arg(1, &name)
			}
			if e == nil {
				value, e = d.w.NewFileInFolder(dirPath, name)
			}
		case "RevealDocument":
			e = messageError("bDesktopOnly", nil)
		case "SetPending":
			var pending bool
			e = arg(0, &pending)
		case "StageRecovery":
			var update RecoveryUpdate
			e = arg(0, &update)
			if e == nil {
				e = d.StageRecovery(update)
			}
		case "RecoveryNamespace":
			value = d.RecoveryNamespace()
		case "RestoreRecovery":
			var update RecoveryUpdate
			e = arg(0, &update)
			if e == nil {
				e = d.RestoreRecovery(update)
			}
		case "Update":
			var x Edit
			e = arg(0, &x)
			if e == nil {
				// valueIn below titles the document from its text, so it stays in.
				value, e = d.w.Update(x)
			}
		case "SavePosition":
			var id string
			var p Position
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &p)
			}
			if e == nil {
				e = d.SavePosition(id, p)
			}
		case "Activate", "ActivateSearch", "Reload", "Status", "Overwrite", "Delete":
			var id string
			e = arg(0, &id)
			if e == nil {
				switch req.Method {
				case "Activate":
					value, e = d.Activate(id)
				case "ActivateSearch":
					value, e = d.ActivateSearch(id)
				case "Reload":
					value, e = d.Reload(id)
				case "Status":
					value, e = d.Status(id)
				case "Overwrite":
					value, e = d.Overwrite(id)
				case "Delete":
					value, e = d.Delete(id)
				}
			}
		case "Appearance":
			var x Appearance
			e = arg(0, &x)
			if e == nil {
				e = d.Appearance(x)
			}
		case "UpdateAppearance":
			var change AppearanceChange
			e = arg(0, &change)
			if e == nil {
				value, e = d.UpdateAppearance(change)
			}
		case "OpenLinked":
			var id, href string
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &href)
			}
			if e == nil {
				value, e = d.OpenLinked(id, href)
			}
		case "Rename":
			var id, title string
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &title)
			}
			if e == nil {
				value, e = d.Rename(id, title)
			}
		case "AgentApply":
			var request AgentApplyRequest
			e = arg(0, &request)
			if e == nil {
				value = d.agentApplyIn(request, req.Locale)
			}
		case "UndoAgentChange":
			var id string
			e = arg(0, &id)
			if e == nil {
				value = d.undoAgentChangeIn(id, req.Locale)
			}
		case "ReadImage":
			var id, dest string
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &dest)
			}
			if e == nil {
				value, e = d.ReadImage(id, dest)
			}
		case "ImportImage":
			var id, name, b string
			e = arg(0, &id)
			if e == nil {
				e = arg(1, &name)
			}
			if e == nil {
				e = arg(2, &b)
			}
			if e == nil {
				value, e = d.ImportImage(id, name, b)
			}
		case "Delivery":
			var id string
			e = arg(0, &id)
			if e == nil {
				var r Delivery
				r, e = d.w.Delivery(id)
				value = deliveryIn(r, req.Locale)
			}
		case "ExportBrowser":
			var id string
			var allow bool
			e = arg(0, &id)
			if len(req.Args) > 1 && e == nil {
				e = arg(1, &allow)
			}
			if e == nil {
				p := filepath.Join(downloadDir, "export-"+uid()+".zip")
				var result ExportResult
				result, e = d.w.Export(id, p, allow)
				if e == nil && result.Path != "" {
					token := uid()
					downloadMu.Lock()
					for key, t := range downloads {
						if time.Since(t.created) > 10*time.Minute {
							os.Remove(t.path)
							delete(downloads, key)
						}
					}
					downloads[token] = ticket{p, documentFilename(documentIn(result.Document, req.Locale).Title, ".zip"), time.Now()}
					downloadMu.Unlock()
					value = map[string]any{"url": "/download/" + token, "missing": result.Missing, "external": result.External}
				} else if e == nil {
					value = map[string]any{"missing": result.Missing, "external": result.External}
				}
			}
		default:
			e = os.ErrInvalid
		}
		out := map[string]any{"value": valueIn(value, req.Locale)}
		if e != nil {
			out["error"] = strings.TrimSpace(errorIn(e, req.Locale))
			if catalog, ok := e.(*catalogError); ok {
				out["errorCode"] = catalog.Key
				out["errorArgs"] = catalog.Args
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	s := http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Print("留白本地开发版已启动，使用独立存档") // i18n-ignore: diagnostic log, not interface text
	return s.ListenAndServe()
}
