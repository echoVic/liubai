package main

import (
	"context"
	"errors"
	"io"
	"log"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

var diskChanged = mygo.NewEvent[string]("liubai:disk-changed")
var foldersChanged = mygo.NewEvent[string]("liubai:folders-changed")

type documentFileWatch interface {
	Next(context.Context) ([]mygo.FileEvent, error)
	Close() error
	Done() <-chan struct{}
}

// A single owner retargets the manager. stop joins the Next loop before
// another watch starts, so a late batch cannot notify the previous document.
type fileWatchManager struct {
	start   func(context.Context, string) (documentFileWatch, error)
	changed func(string)
	id      string
	path    string
	watch   documentFileWatch
	cancel  context.CancelFunc
	done    chan struct{}
}

func (m *fileWatchManager) stop() {
	if m.watch == nil {
		return
	}
	m.cancel()
	_ = m.watch.Close()
	<-m.done
	<-m.watch.Done()
	m.watch, m.cancel, m.done = nil, nil, nil
	m.id, m.path = "", ""
}

func (m *fileWatchManager) retarget(ctx context.Context, id, path string) error {
	if m.watch != nil && m.id == id && m.path == path {
		select {
		case <-m.done:
			// A stopped stream (e.g. a removed parent directory) can be retried.
		default:
			return nil
		}
	}
	m.stop()
	if path == "" {
		return nil
	}
	life, cancel := context.WithCancel(ctx)
	w, err := m.start(life, path)
	if err != nil {
		cancel()
		return err
	}
	done := make(chan struct{})
	m.id, m.path, m.watch, m.cancel, m.done = id, path, w, cancel, done
	go func() {
		defer close(done)
		defer w.Close()
		for {
			events, err := w.Next(life)
			if err != nil {
				if life.Err() == nil && !errors.Is(err, io.EOF) {
					log.Printf("监听文稿失败：%v", err) // i18n-ignore: diagnostic log, not interface text
				}
				return
			}
			if life.Err() != nil {
				return
			}
			if len(events) != 0 {
				m.changed(id)
			}
		}
	}()
	return nil
}

func watchDocument(ctx context.Context, path string) (documentFileWatch, error) {
	return mygo.WatchFiles(ctx, path, mygo.FileWatchOptions{Debounce: 100 * time.Millisecond})
}

func watchFolderDir(ctx context.Context, dir string) (documentFileWatch, error) {
	return mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
		Recursive: true,
		HintsOnly: true,
		Debounce:  250 * time.Millisecond,
		Ignore:    func(rel string, isDir bool) bool { return ignoreFolderEntry(filepath.Base(rel), isDir) },
	})
}

type folderWatchEntry struct {
	watch  documentFileWatch
	cancel context.CancelFunc
	done   chan struct{}
}

type folderWatchManager struct {
	start   func(context.Context, string) (documentFileWatch, error)
	changed func(string)
	entries map[string]*folderWatchEntry
}

func (m *folderWatchManager) stopEntry(path string, entry *folderWatchEntry) {
	entry.cancel()
	_ = entry.watch.Close()
	<-entry.done
	<-entry.watch.Done()
	delete(m.entries, path)
}

func (m *folderWatchManager) stopAll() {
	for path, entry := range m.entries {
		m.stopEntry(path, entry)
	}
}

func (m *folderWatchManager) sync(ctx context.Context, dirs []string) {
	if m.entries == nil {
		m.entries = map[string]*folderWatchEntry{}
	}
	want := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if dir != "" {
			want[dir] = true
		}
	}
	for path, entry := range m.entries {
		if !want[path] {
			m.stopEntry(path, entry)
		}
	}
	for dir := range want {
		if entry, ok := m.entries[dir]; ok {
			select {
			case <-entry.done:
				m.stopEntry(dir, entry)
			default:
				continue
			}
		}
		life, cancel := context.WithCancel(ctx)
		w, err := m.start(life, dir)
		if err != nil {
			cancel()
			continue
		}
		done := make(chan struct{})
		entry := &folderWatchEntry{watch: w, cancel: cancel, done: done}
		m.entries[dir] = entry
		go func(dir string, entry *folderWatchEntry) {
			defer close(entry.done)
			defer entry.watch.Close()
			for {
				events, err := entry.watch.Next(life)
				if err != nil {
					if life.Err() == nil && !errors.Is(err, io.EOF) {
						log.Printf("监听文件夹失败：%v", err) // i18n-ignore: diagnostic log, not interface text
					}
					return
				}
				if life.Err() != nil {
					return
				}
				if len(events) != 0 {
					m.changed(dir)
				}
			}
		}(dir, entry)
	}
}
