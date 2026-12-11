package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
)

// locale is the language the interface shows: the one the user chose, or the
// system's when they chose none.
func (d *Desktop) locale() string {
	d.w.mu.Lock()
	tag := d.w.localePreference
	d.w.mu.Unlock()
	if tag == "" {
		tag = i18n.Locale()
	}
	return tag
}

// agentFailed is the result of a change that was refused or could not be made.
// Its lists print as [], so that the page can go through them all the same.
func agentFailed(err error, locale string) AgentResult {
	result := newAgentResult()
	result.Error = agentFailure(err, locale)
	return result
}

// AgentApply makes a change an agent asked for with the liubai command, and
// returns what the page has to show of it. A change that is refused is the
// Error of the result, with the code the command reports.
func (d *Desktop) AgentApply(req AgentApplyRequest) AgentResult {
	return d.agentApplyIn(req, d.locale())
}

// agentApplyIn is AgentApply with the titles and messages in locale. The app
// answers in the language of its interface; the -web server answers in the
// page's, which comes with each request. An empty locale is the interface's
// language, as in the workspace.
func (d *Desktop) agentApplyIn(req AgentApplyRequest, locale string) AgentResult {
	result, err := d.w.AgentApply(req, locale)
	if err != nil {
		return agentFailed(err, locale)
	}
	d.agentChanged()
	return result
}

// UndoAgentChange undoes a change an agent made, and returns what the page has
// to show of it. A change that cannot be undone is the Error of the result.
func (d *Desktop) UndoAgentChange(id string) AgentResult {
	return d.undoAgentChangeIn(id, d.locale())
}

// undoAgentChangeIn is UndoAgentChange with the titles and messages in locale
// (see agentApplyIn).
func (d *Desktop) undoAgentChangeIn(id, locale string) AgentResult {
	result, err := d.w.UndoAgentChange(id, locale)
	if err != nil {
		return agentFailed(err, locale)
	}
	d.agentChanged()
	return result
}

// undoAgentChange is how the Agent page of the settings undoes a change: through
// the page when it is ready, so that the editor takes the undo in, and in the
// workspace otherwise.
func (d *Desktop) undoAgentChange(id string) AgentResult {
	if !d.agentPageReady() {
		return d.UndoAgentChange(id)
	}
	return agentUndoResponse(d.askAgentPage("liubaiAgentUndo", id), d.locale())
}

// agentUndoResponse turns an empty answer from the page (no error and no undo
// outcome) into a failed result, like agentChangeResponse does for changes.
func agentUndoResponse(result AgentResult, locale string) AgentResult {
	if result.Error == nil && len(result.Undo) == 0 {
		return agentFailed(errors.New("the undo gave no reply"), locale)
	}
	return result
}

// agentChanged tells the windows that agents changed documents. The main
// window follows its open document again, its file and whether it is edited,
// as after Delete or Reload: the change may be to that document, or may have
// opened another. The settings window, when it is open, lists the change; its
// state belongs to the main thread, as in ShowSettings. Neither waits; call it
// without w.mu held.
func (d *Desktop) agentChanged() {
	d.syncNative("")
	if d.native == nil || d.win == nil {
		return
	}
	d.win.Update(func() {
		if d.settings != nil && d.settings.win != nil {
			d.settings.win.Invalidate()
		}
	})
}

// agentPageReady reports whether changes can go through the page: it is there
// and has asked for its state, so it holds what the user sees.
func (d *Desktop) agentPageReady() bool {
	return d.native != nil && d.win != nil && d.pageReady.Load()
}

// agentPageCall is the script that calls fn, a function of the page, with arg
// as its argument.
func agentPageCall(fn string, arg any) (string, error) {
	b, err := json.Marshal(arg)
	if err != nil {
		return "", err
	}
	return "window." + fn + "(" + string(b) + ")", nil
}

// askAgentPage calls fn, a function of the page, with arg as its argument. The
// page answers with an AgentResult once it has taken the change in. An error
// of the call is a failure of the change.
func (d *Desktop) askAgentPage(fn string, arg any) AgentResult {
	code, err := agentPageCall(fn, arg)
	if err != nil {
		return agentFailed(err, d.locale())
	}
	result, err := mygo.EvalAs[AgentResult](d.win.Page(), code)
	if err != nil {
		return agentFailed(err, d.locale())
	}
	return result
}

// handleAgent answers a request of the liubai command. Questions are answered
// from the workspace. A change goes through the page when it is ready, which
// refreshes the sidebar, the backlinks and the drawer in the same call, and is
// made in the workspace otherwise.
func (d *Desktop) handleAgent(req agentRequest) agentResponse {
	locale := d.locale()
	if req.V != agentProtocol {
		return agentRefusal(messageError("bAgentVersionMismatch", nil), locale)
	}
	if err := checkAgentArgs(req.Command, req.Args); err != nil {
		return agentRefusal(err, locale)
	}
	args := req.Args
	var result any
	var err error
	switch req.Command {
	case "list":
		result, err = d.w.AgentList(args.Tag, args.Limit, locale)
	case "search":
		result, err = d.w.AgentSearch(args.Query, args.Tag, args.Limit, locale)
	case "tags":
		result = struct {
			Tags []TagSummary `json:"tags"`
		}{d.w.AgentTags(locale)}
	case "backlinks":
		result, err = d.w.AgentBacklinks(args.ID, args.Limit, locale)
	case "resolve":
		result, err = d.w.AgentResolve(args.Title, args.Limit, locale)
	case "read":
		result, err = d.w.AgentRead(args.ID, locale)
	default: // new, append, write, rename, tag or delete: checkAgentArgs refused any other command
		return agentChangeResponse(d.applyAgent(AgentApplyRequest{Agent: req.Agent, Command: req.Command, Args: args}), locale)
	}
	if err != nil {
		return agentRefusal(err, locale)
	}
	return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: result}
}

// applyAgent makes the change an agent asks for, through the page when it is
// ready (window.liubaiAgentApply has the workspace make it) and in the
// workspace otherwise.
func (d *Desktop) applyAgent(req AgentApplyRequest) AgentResult {
	if !d.agentPageReady() {
		return d.AgentApply(req)
	}
	return d.askAgentPage("liubaiAgentApply", req)
}

// startAgent opens the socket the liubai command reaches Liubai through, once
// the user lets agents in and the page is ready to take their changes in. The
// -web server has no integration, and opens none. Calling it again keeps an
// open socket, and tries again after a failure, whose reason the settings page
// shows (agentError).
func (d *Desktop) startAgent() {
	if d.native == nil || !d.pageReady.Load() {
		return
	}
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	if d.agent != nil || !d.w.AgentEnabled() {
		return
	}
	// What the server itself refuses is in the language of the interface too.
	reject := func(err error) agentResponse { return agentRefusal(err, d.locale()) }
	d.agent, d.agentErr = listenAgent(agentSocketPath(d.w.root), d.handleAgent, reject)
}

// stopAgent closes the socket, and forgets why it could not open: the liubai
// command reaches Liubai no more. A request being answered still gets its
// answer.
func (d *Desktop) stopAgent() {
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	if d.agent != nil {
		_ = d.agent.Close()
	}
	d.agent, d.agentErr = nil, nil
}

// agentError is why the socket could not open, for the settings page, or nil.
func (d *Desktop) agentError() error {
	d.agentMu.Lock()
	defer d.agentMu.Unlock()
	return d.agentErr
}

// agentInstaller installs the liubai command and the skills for this Liubai:
// into the user's home folder, for this program, links resolved as when the
// command opens Liubai. Tests give the home folder and the program instead.
func (d *Desktop) agentInstaller() agentInstaller {
	i := agentInstaller{Home: d.agentHome, Exe: d.agentExe, GOOS: runtime.GOOS, Version: mygo.App.Version()}
	if i.Home == "" {
		i.Home, _ = os.UserHomeDir()
	}
	if i.Exe == "" {
		if exe, err := os.Executable(); err == nil {
			if resolved, err := filepath.EvalSymlinks(exe); err == nil {
				exe = resolved
			}
			i.Exe = exe
		}
	}
	return i
}

// installAgent installs the liubai command and the skills, lets agents in, and
// opens the socket: what the Agent page of the settings does to install. An
// installation that fails lets no agent in.
func (d *Desktop) installAgent() (AgentInstallStatus, error) {
	status, err := d.agentInstaller().Install()
	if err != nil {
		return status, err
	}
	if err := d.w.SetAgentEnabled(true); err != nil {
		return status, err
	}
	d.startAgent()
	return status, nil
}

// removeAgent turns agents away, closes the socket, and removes the liubai
// command and the skills Liubai installed; the log of their changes stays.
// The setting goes first: a page that reloads meanwhile then opens no socket
// again. When it cannot be saved, nothing else changes.
func (d *Desktop) removeAgent() error {
	if err := d.w.SetAgentEnabled(false); err != nil {
		return err
	}
	d.stopAgent()
	return d.agentInstaller().Remove()
}

// agentChangeResponse is the response to a change, from what making it gave:
// the failure, or the reply that says what stands now.
func agentChangeResponse(result AgentResult, locale string) agentResponse {
	switch {
	case result.Error != nil:
		return agentResponse{SchemaVersion: agentProtocol, Error: result.Error}
	case result.Reply == nil:
		// An answer with neither says nothing of the change, so it is no success.
		return agentRefusal(errors.New("the change gave no reply"), locale)
	}
	return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: result.Reply}
}
