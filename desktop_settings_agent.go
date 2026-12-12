package main

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"liubai/locales"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// agentView is the Agent tab: whether agents may use Liubai, what was
// installed for them, and the log of the changes they made, each of which the
// user can undo. What a click did not do is said beside what was clicked, not
// below the log, which can be longer than the window.
func (sw *settingsWindow) agentView(locale string, m locales.Messages) {
	c := ui.Current()
	noteStyle := func(color s.Color) s.Attr {
		return s.Of(s.FontSize(func() float32 { return 12 * c.Preferences().TextScale }), s.TextColor(color))
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Text(m.FAgentUseLiubai()).Style(s.Grow(1))
			ui.Show(sw.agentEnabled, func() {
				ui.Button(m.FAgentRemove()).OnClick(sw.removeAgent)
			}, func() {
				ui.Button(m.FAgentInstall()).OnClick(sw.installAgent)
			})
		})
		ui.Show(func() bool { return sw.errors[3].Get() != nil }, func() {
			ui.Text(func() string { return errorIn(sw.errors[3].Get(), locale) }).Style(noteStyle(s.Palette.Danger))
		})
		ui.Show(sw.agentEnabled, func() {
			installed := ui.NewMemoFunc(func() AgentInstallStatus {
				sw.installGen.Get()
				return sw.desktop.agentInstaller().Status()
			}, func(a, b AgentInstallStatus) bool {
				return a.CommandTaken == b.CommandTaken && slices.Equal(a.Agents, b.Agents)
			})
			ui.Show(func() bool { return len(installed.Get().Agents) > 0 }, func() {
				ui.Text(func() string {
					return m.FAgentInstalled(agentNames(installed.Get().Agents, locale))
				}).Style(noteStyle(s.Palette.TextMuted))
			}, func() {
				ui.Text(m.FAgentNoAgentFound()).Style(noteStyle(s.Palette.TextMuted))
			})
			ui.Show(func() bool { return installed.Get().CommandTaken != "" }, func() {
				ui.Text(func() string {
					return m.FAgentCommandTaken(installed.Get().CommandTaken)
				}).Style(noteStyle(s.Palette.TextMuted))
			})
			ui.Show(func() bool { return sw.agentErr.Get() != nil }, func() {
				ui.Text(func() string {
					if err := sw.agentErr.Get(); err != nil {
						return m.FAgentSocketFailed(err.Error())
					}
					return ""
				}).Style(noteStyle(s.Palette.Danger))
			})
		})
	})

	ui.Divider().Style(s.Width(s.Fill))

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Text(m.FAgentLog()).Style(
			s.FontSize(func() float32 { return 15 * c.Preferences().TextScale }),
			s.FontWeight(s.Bold),
		)
		ui.Show(func() bool { return len(sw.agentChanges.Get()) == 0 }, func() {
			ui.Text(m.FAgentLogEmpty()).Style(s.TextColor(s.Palette.TextMuted))
		}, func() {
			// Columns, so that the changes line up: when, who, what, and Undo,
			// by their first lines, above what the undo of the change said.
			ui.Box().Style(
				s.Width(s.Fill),
				s.Columns(s.Tracks(s.FitContent(), s.FitContent(), s.Fr(1), s.FitContent())),
				s.Gap(12), s.Align(s.Baseline),
			).Children(func() {
				ui.For(sw.agentChanges, func(v AgentChangeView) string { return v.ID }, func(v AgentChangeView) {
					action := agentActionText(v, m)
					rowNote := ui.NewMemoFunc(func() agentUndoNote {
						return sw.undoNotes.Get()[v.ID]
					}, func(a, b agentUndoNote) bool {
						return a.failure == b.failure && slices.Equal(a.docs, b.docs)
					})
					ui.Text(agentTimeLabel(v.Time, time.Now(), m, locale)).Style(s.TextColor(s.Palette.TextMuted))
					ui.Text(cmp.Or(v.Agent, m.FAgentUnknown())).Style(s.TextColor(s.Palette.TextMuted))
					ui.Column().Style(s.Gap(4)).Children(func() {
						ui.Text(action)
						ui.Dynamic(func() {
							said := rowNote.Get()
							for _, u := range said.docs {
								ui.Text(agentUndoText(u, m)).Style(noteStyle(s.Palette.TextMuted))
							}
							if said.failure != "" {
								ui.Text(said.failure).Style(noteStyle(s.Palette.Danger))
							}
						})
					})
					if v.Undone.IsZero() {
						ui.Button(m.FAgentUndo()).Description(action).OnClick(func() { sw.undoAgentChange(v.ID) })
					} else {
						ui.Text(m.FAgentUndone()).Style(s.TextColor(s.Palette.TextMuted))
					}
				})
			})
		})
	})
}

// agentUndoNote is what the last undo of a change from the Agent tab said, in
// the row of the change: why it failed, or the documents it did not put back
// as they were.
type agentUndoNote struct {
	failure string
	docs    []AgentUndoDoc
}

// installAgent installs the liubai command and the skills, and lets agents in.
// Why it did not goes under the button, until the next Install or Remove.
func (sw *settingsWindow) installAgent() {
	_, err := sw.desktop.installAgent()
	sw.errors[3].Set(err)
	sw.syncAgent()
	sw.installGen.Set(sw.installGen.Peek() + 1)
}

// removeAgent turns agents away, and removes what was installed for them.
// What it could not do goes under the button, until the next Install or
// Remove.
func (sw *settingsWindow) removeAgent() {
	sw.errors[3].Set(sw.desktop.removeAgent())
	sw.syncAgent()
	sw.installGen.Set(sw.installGen.Peek() + 1)
}

// undoAgentChange undoes the change id, and shows in its row what that did,
// in place of what its last undo said. While the page is ready the undo goes
// through it (Desktop.undoAgentChange) and waits for it, so in the app it runs
// off the main thread, without w.mu, and what it did comes back to the main
// thread through the window. Without the window integration, as in tests, it
// runs at once.
func (sw *settingsWindow) undoAgentChange(id string) {
	if notes := sw.undoNotes.Peek(); notes != nil {
		if _, ok := notes[id]; ok {
			next := maps.Clone(notes)
			delete(next, id)
			sw.undoNotes.Set(next)
		}
	}
	if sw.desktop.native == nil || sw.win == nil {
		sw.agentUndone(id, sw.desktop.undoAgentChange(id))
		return
	}
	win := sw.win
	go func() {
		result := sw.desktop.undoAgentChange(id)
		win.Update(func() { sw.agentUndone(id, result) })
	}()
}

// agentUndone shows in the row of the change id what undoing it did: why it
// failed, or which documents it could not put back as they were. The main
// window says so too when the undo went through the page. Each row keeps its
// own: an undo refused while the page undid another change keeps saying so
// when the other's result comes.
func (sw *settingsWindow) agentUndone(id string, result AgentResult) {
	sw.ensureInit()
	var said agentUndoNote
	if result.Error != nil {
		said.failure = result.Error.Message
	}
	for _, u := range result.Undo {
		if u.Result != "restored" {
			said.docs = append(said.docs, u)
		}
	}
	next := maps.Clone(sw.undoNotes.Peek())
	if said.failure == "" && len(said.docs) == 0 {
		delete(next, id)
	} else {
		if next == nil {
			next = map[string]agentUndoNote{}
		}
		next[id] = said
	}
	sw.undoNotes.Set(next)
	sw.syncAgent()
}

// agentUndoText says what undoing a change did to a document it could not put
// back as they were, as the main window's toast does.
func agentUndoText(u AgentUndoDoc, m locales.Messages) string {
	switch u.Result {
	case "recovery":
		return m.FAgentUndoRecovery(u.Title, u.Copy)
	case "kept":
		return m.FAgentUndoKept(u.Title)
	case "missing":
		return m.FAgentUndoMissing(u.Title)
	case "title-changed":
		return m.FAgentUndoTitleChanged(u.Title)
	case "file-missing":
		return m.FAgentUndoFileMissing(u.Title)
	}
	return m.FAgentUndone()
}

// agentNames lists the names of agents as the language of locale does.
func agentNames(names []string, locale string) string {
	if i18n.Base(locale) == "zh" {
		return strings.Join(names, "、")
	}
	return strings.Join(names, ", ")
}

// agentTimeLabel is when a change was made, as the Agent tab lists it: the
// time of day after today or yesterday, and otherwise after the date, written
// in the way of locale (Dec 1, 12月1日). Days are those of the clock where now
// is. The log keeps 30 days, so the date needs no year.
func agentTimeLabel(t, now time.Time, m locales.Messages, locale string) string {
	t = t.In(now.Location())
	clock := t.Format("15:04")
	switch agentDay(now).Sub(agentDay(t)) {
	case 0:
		return m.FAgentToday(clock)
	case 24 * time.Hour:
		return m.FAgentYesterday(clock)
	}
	return i18n.FormatDate(locale, t, i18n.DateOptions{Skeleton: "MMMd"}) + " " + clock
}

// agentDay is the day of t, as its midnight in UTC, where every day is as long.
func agentDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// agentActionText says what an agent did in a change of the log.
func agentActionText(v AgentChangeView, m locales.Messages) string {
	switch v.Action {
	case "new":
		return m.FAgentCreated(v.Title)
	case "append":
		if v.Count > 1 {
			return m.FAgentAppendedTimes(v.Title, v.Count)
		}
		return m.FAgentAppended(v.Title)
	case "write":
		return m.FAgentRewrote(v.Title)
	case "tag":
		return m.FAgentTagged(v.Title)
	case "delete":
		return m.FAgentDeleted(v.Title)
	case "rename":
		if v.Links > 0 {
			return m.FAgentRetitledLinks(v.OldTitle, v.NewTitle, v.Links)
		}
		return m.FAgentRetitled(v.OldTitle, v.NewTitle)
	}
	return v.Title // what a newer Liubai logged
}
