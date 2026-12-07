package main

import (
	"cmp"
	"strings"
	"time"

	"liubai/locales"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// agentView is the Agent tab: whether agents may use Liubai, what was
// installed for them, and the log of the changes they made, each of which the
// user can undo. What a click did not do is said beside what was clicked, not
// below the log, which can be longer than the window.
func (s *settingsWindow) agentView(c *ui.Context, m locales.Messages) {
	t, scale, locale := c.Theme(), c.Preferences().TextScale, s.locale()
	note := func(text string, color ui.Color) { ui.Text(c, text).FontSize(12 * scale).TextColor(color) }
	enabled := s.desktop.w.AgentEnabled()
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
			ui.Text(c, m.FAgentUseLiubai()).Grow(1)
			if enabled {
				ui.Button(c, m.FAgentRemove()).OnClick(s.removeAgent)
			} else {
				ui.Button(c, m.FAgentInstall()).OnClick(s.installAgent)
			}
		})
		if err := s.errors[3]; err != nil {
			note(errorIn(err, locale), t.Danger)
		}
		if !enabled {
			return
		}
		installed := s.agentInstalled()
		if len(installed.Agents) > 0 {
			note(m.FAgentInstalled(agentNames(installed.Agents, locale)), t.TextMuted)
		} else {
			note(m.FAgentNoAgentFound(), t.TextMuted)
		}
		if installed.CommandTaken != "" {
			note(m.FAgentCommandTaken(installed.CommandTaken), t.TextMuted)
		}
		if err := s.desktop.agentError(); err != nil {
			note(m.FAgentSocketFailed(err.Error()), t.Danger)
		}
	})
	ui.Divider(c).FillWidth()
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Text(c, m.FAgentLog()).FontSize(15 * scale).Bold()
		changes := s.desktop.w.AgentChanges()
		if len(changes) == 0 {
			ui.Text(c, m.FAgentLogEmpty()).TextColor(t.TextMuted)
			return
		}
		now := time.Now()
		// Columns, so that the changes line up: when, who, what, and Undo,
		// by their first lines, above what the undo of the change said.
		grid := ui.Grid(c).FillWidth().ColumnTracks(ui.FitContent(), ui.FitContent(), ui.Fr(1), ui.FitContent())
		grid.Gap(12).AlignItems(ui.Baseline).Children(func() {
			for _, v := range changes {
				action := agentActionText(v, m)
				ui.Text(c, agentTimeLabel(v.Time, now, m, locale)).TextColor(t.TextMuted)
				ui.Text(c, cmp.Or(v.Agent, m.FAgentUnknown())).TextColor(t.TextMuted)
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, action)
					said := s.undoNotes[v.ID]
					for _, u := range said.docs {
						note(agentUndoText(u, m), t.TextMuted)
					}
					if said.failure != "" {
						note(said.failure, t.Danger)
					}
				})
				if v.Undone.IsZero() {
					// Keyed by the change: the focus stays with its button
					// as newer changes come in above it.
					ui.Button(c.Key(v.ID), m.FAgentUndo()).Description(action).OnClick(func() { s.undoAgentChange(v.ID) })
				} else {
					ui.Text(c, m.FAgentUndone()).TextColor(t.TextMuted)
				}
			}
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

// agentInstalled is what is installed for agents, as the Agent tab shows it.
// Looking reads the home folder, too much for every frame: the tab looks once,
// and again after installing or removing, and when the window is shown
// (ShowSettings).
func (s *settingsWindow) agentInstalled() AgentInstallStatus {
	if s.installed == nil {
		status := s.desktop.agentInstaller().Status()
		s.installed = &status
	}
	return *s.installed
}

// installAgent installs the liubai command and the skills, and lets agents in.
// Why it did not goes under the button, until the next Install or Remove.
func (s *settingsWindow) installAgent() {
	_, s.errors[3] = s.desktop.installAgent()
	s.installed = nil
}

// removeAgent turns agents away, and removes what was installed for them.
// What it could not do goes under the button, until the next Install or
// Remove.
func (s *settingsWindow) removeAgent() {
	s.errors[3], s.installed = s.desktop.removeAgent(), nil
}

// undoAgentChange undoes the change id, and shows in its row what that did,
// in place of what its last undo said. While the page is ready the undo goes
// through it (Desktop.undoAgentChange) and waits for it, so in the app it runs
// off the main thread, without w.mu, and what it did comes back to the main
// thread through the window. Without the window integration, as in tests, it
// runs at once.
func (s *settingsWindow) undoAgentChange(id string) {
	delete(s.undoNotes, id)
	if s.desktop.native == nil || s.win == nil {
		s.agentUndone(id, s.desktop.undoAgentChange(id))
		return
	}
	win := s.win
	go func() {
		result := s.desktop.undoAgentChange(id)
		win.Update(func() { s.agentUndone(id, result) })
	}()
}

// agentUndone shows in the row of the change id what undoing it did: why it
// failed, or which documents it could not put back as they were. The main
// window says so too when the undo went through the page. Each row keeps its
// own: an undo refused while the page undid another change keeps saying so
// when the other's result comes.
func (s *settingsWindow) agentUndone(id string, result AgentResult) {
	var said agentUndoNote
	if result.Error != nil {
		said.failure = result.Error.Message
	}
	for _, u := range result.Undo {
		if u.Result != "restored" {
			said.docs = append(said.docs, u)
		}
	}
	if said.failure == "" && len(said.docs) == 0 {
		delete(s.undoNotes, id)
		return
	}
	if s.undoNotes == nil {
		s.undoNotes = map[string]agentUndoNote{}
	}
	s.undoNotes[id] = said
}

// agentUndoText says what undoing a change did to a document it could not put
// back as it was, as the main window's toast does.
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
