package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// agentGuide is what liubai skill prints: how an agent uses the command.
//
//go:embed agent_guide.md
var agentGuide string

// cliEnv is what the liubai command works with: defaultCLIEnv's in Liubai,
// a test's own in tests. The command makes no call that starts the interface
// (see main), so its messages are in Locale, never in i18n.Locale().
type cliEnv struct {
	Stdin    io.Reader
	StdinTTY bool // standard input is a terminal or another device, which is never read
	Stdout   io.Writer
	Getenv   func(string) string
	Root     string                              // the data folder of the Liubai to reach
	Dial     func(path string) (net.Conn, error) // connects to Liubai's socket
	Launch   func() error                        // opens Liubai, without waiting for it
	Wait     time.Duration                       // how long a Liubai just opened has to open its socket
	Locale   string                              // the language of what the command says itself: zh-Hans or en
}

// defaultCLIEnv is the liubai command's environment: the process's standard
// input and output and environment variables, the data folder of the Liubai
// to reach, and the way to open the Liubai the command is part of. The data
// folder is LIUBAI_DATA_DIR, or else the one Liubai uses without -data-dir.
func defaultCLIEnv() cliEnv {
	root := os.Getenv("LIUBAI_DATA_DIR")
	launch := func() error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		return launchLiubai(exe)
	}
	if root != "" {
		// The Liubai it would open keeps its documents in its own folder, and
		// never opens the socket of this one.
		launch = func() error { return errors.New("LIUBAI_DATA_DIR is set, so the command does not open Liubai") }
	} else if config, err := os.UserConfigDir(); err == nil {
		root = filepath.Join(config, "Liubai") // as in main
	}
	// Standard input that cannot even be looked at is not read either.
	tty := true
	if info, err := os.Stdin.Stat(); err == nil {
		tty = info.Mode()&os.ModeCharDevice != 0
	}
	return cliEnv{
		Stdin:    os.Stdin,
		StdinTTY: tty,
		Stdout:   os.Stdout,
		Getenv:   os.Getenv,
		Root:     root,
		Dial:     func(path string) (net.Conn, error) { return net.DialTimeout("unix", path, 2*time.Second) },
		Launch:   launch,
		Wait:     15 * time.Second,
		Locale:   cliLocale(root),
	}
}

// runCLI runs the liubai command, args being what follows --cli, and returns
// its exit code: 0 when the command succeeded, 1 when it was used wrong and 2
// when it failed otherwise. It prints one line of JSON, Liubai's answer or why
// there is none, except for skill, which prints the guide. skill and help need
// no Liubai; a command that is wrong never reaches it.
func runCLI(args []string, env cliEnv) int {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "skill":
		_, _ = io.WriteString(env.Stdout, agentGuide)
		return 0
	case "", "help", "-h", "--help":
		return cliPrint(env, cliHelp())
	}
	req, err := cliRequest(command, args[1:], env)
	if err != nil {
		return cliPrint(env, agentRefusal(err, env.Locale))
	}
	conn, err := cliConnect(env)
	if err != nil {
		return cliPrint(env, agentRefusal(err, env.Locale))
	}
	defer conn.Close()
	reply, code, err := cliAsk(conn, req)
	if err != nil {
		// Whether a change was made is not known: the guide says to read first.
		return cliPrint(env, agentRefusal(cliUnavailable(err), env.Locale))
	}
	_, _ = env.Stdout.Write(reply)
	return code
}

// cliPrint prints resp as a line of JSON and returns the exit code it stands
// for.
func cliPrint(env cliEnv, resp agentResponse) int {
	line, _ := agentLine(resp) // strings and numbers always encode
	_, _ = env.Stdout.Write(line)
	return cliExitCode(resp.OK, resp.Error)
}

// cliExitCode is the exit code of an answer: 0 for a success, 1 when the
// command was used wrong and 2 for any other failure.
func cliExitCode(ok bool, failure *AgentFailure) int {
	switch {
	case ok:
		return 0
	case failure != nil && failure.Code == "usage":
		return 1
	}
	return 2
}

// cliHelp is what liubai help prints: the usage of each command Liubai serves,
// by the command's name, and the command that prints the whole guide.
func cliHelp() agentResponse {
	var usage []string
	for _, command := range slices.Sorted(maps.Keys(agentUsage)) {
		usage = append(usage, agentUsage[command])
	}
	return agentResponse{SchemaVersion: agentProtocol, OK: true, Result: struct {
		Usage []string `json:"usage"`
		Guide string   `json:"guide"`
	}{usage, "liubai skill"}}
}

// cliRequest is the request for Liubai that command and its arguments make,
// with the text of new, append and write. A command Liubai does not serve, an
// option it does not take, and arguments that are not right or not enough are
// usage errors (checkAgentArgs).
//
// Options may come anywhere after the command, as --name value or
// --name=value; after --, every argument is a word. Search and resolve take
// their words as one text, rename the words after the id as the title, and
// the other commands take an id or nothing.
func cliRequest(command string, args []string, env cliEnv) (agentRequest, error) {
	usage, ok := agentUsage[command]
	if !ok {
		return agentRequest{}, messageError("bAgentUnknownCommand", map[string]any{"command": command})
	}
	wrong := messageError("bAgentUsage", map[string]any{"usage": usage})
	var a AgentArgs
	var words []string
	var file string
	given := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "--") {
			words = append(words, arg)
			continue
		}
		name, value, inline := strings.Cut(arg[2:], "=")
		takes, many := cliOption(usage, name)
		if !takes || given[name] && !many {
			return agentRequest{}, wrong
		}
		given[name] = true
		if !inline {
			if i+1 == len(args) {
				return agentRequest{}, wrong
			}
			i++
			value = args[i]
		}
		var err error
		switch name {
		case "tag":
			if many { // new and append give tags; list and search look for one
				a.Tags = append(a.Tags, value)
			} else {
				a.Tag = value
			}
		case "add":
			a.Add = append(a.Add, value)
		case "remove":
			a.Remove = append(a.Remove, value)
		case "title":
			a.Title = value
		case "file":
			file = value
		case "limit":
			a.Limit, err = strconv.Atoi(value)
		case "revision":
			var n int
			n, err = strconv.Atoi(value)
			a.Revision = &n
		}
		if err != nil {
			return agentRequest{}, wrong
		}
	}
	switch command {
	case "search":
		a.Query = strings.Join(words, " ")
	case "resolve":
		a.Title = strings.Join(words, " ")
	case "rename":
		if len(words) > 0 {
			a.ID, a.Title = words[0], strings.Join(words[1:], " ")
		}
	default:
		ids := 0
		if strings.Contains(usage, " <id>") {
			ids = 1
		}
		if len(words) > ids {
			return agentRequest{}, wrong
		}
		if len(words) == 1 {
			a.ID = words[0]
		}
	}
	if takes, _ := cliOption(usage, "file"); takes {
		pre := a
		pre.Content = "x"
		if err := checkAgentArgs(command, pre); err != nil {
			return agentRequest{}, err
		}
		text, err := cliText(env, file, given["file"])
		if err != nil {
			return agentRequest{}, err
		}
		a.Content = text
	}
	if err := checkAgentArgs(command, a); err != nil {
		return agentRequest{}, err
	}
	return agentRequest{V: agentProtocol, Command: command, Agent: agentName(env.Getenv), Args: a}, nil
}

// cliOption reports whether a command whose usage line is usage takes the
// option name, written there as --name <value> or [--name <value>], and
// whether it may be given more than once, as one written [--name <value>]...
// may. Only a whole word of the line names an option.
func cliOption(usage, name string) (takes, many bool) {
	words := strings.Fields(usage)
	for i := 0; i+1 < len(words); i++ {
		if strings.TrimPrefix(words[i], "[") == "--"+name && strings.HasPrefix(words[i+1], "<") {
			return true, strings.HasSuffix(words[i+1], "]...")
		}
	}
	return false, false
}

// cliMaxText is the most of a text the command reads. Its line ends and byte
// order mark aside, a text that long is still longer than a document may be:
// \r\n takes two bytes and becomes one. So the text normalizeAgentText refuses
// is refused all the same when the command reads no further.
const cliMaxText = 2*maxDocument + 4

// cliText is the text of new, append or write: the file that --file names, or
// else standard input unless it is a terminal. It is "" when there is none,
// which checkAgentArgs judges.
func cliText(env cliEnv, file string, fromFile bool) (string, error) {
	r := env.Stdin
	switch {
	case fromFile:
		f, err := os.Open(file)
		if err != nil {
			return "", err
		}
		defer f.Close()
		r = f
	case env.StdinTTY:
		// Never read: the command would wait for typing that never comes.
		return "", nil
	}
	b, err := io.ReadAll(io.LimitReader(r, cliMaxText))
	if err != nil {
		return "", err
	}
	return normalizeAgentText(b)
}

// normalizeAgentText is the text an agent gave, as Liubai keeps it: without
// the byte order mark it may start with, and with \n for each \r\n, as tools on
// Windows write. Text that is not UTF-8, or longer than a document may be, is
// refused.
func normalizeAgentText(b []byte) (string, error) {
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	if !utf8.Valid(b) {
		return "", messageError("bInvalidDocument", nil)
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if len(text) > maxDocument {
		return "", messageError("bInvalidDocument", nil)
	}
	return text, nil
}

// cliRedial is how often the command dials Liubai again once it opened it.
const cliRedial = 200 * time.Millisecond

// cliConnect connects to the Liubai at env.Root. When nobody is there, Liubai
// is not running: the command opens it, once, and gives it env.Wait to open
// its socket. Liubai may be starting already, so opening it again hands over
// at once and the command waits all the same. A connection that the system
// keeps the command from, as an agent's sandbox does, opens nothing: a Liubai
// opened from inside a sandbox may be kept in it.
func cliConnect(env cliEnv) (net.Conn, error) {
	if env.Root == "" {
		return nil, cliUnavailable(errors.New("there is no data folder: neither LIUBAI_DATA_DIR nor the user's config folder is known"))
	}
	path := agentSocketPath(env.Root)
	conn, err := env.Dial(path)
	if err == nil {
		return conn, nil
	}
	switch classifyDial(err) {
	case "blocked":
		return nil, messageError("bAgentBlocked", nil)
	case "other":
		return nil, cliUnavailable(err)
	}
	if err := env.Launch(); err != nil {
		return nil, cliUnavailable(err)
	}
	for deadline := time.Now().Add(env.Wait); time.Now().Before(deadline); {
		time.Sleep(min(cliRedial, time.Until(deadline)))
		if conn, err = env.Dial(path); err == nil {
			return conn, nil
		}
		if classifyDial(err) == "blocked" {
			return nil, messageError("bAgentBlocked", nil)
		}
	}
	return nil, cliUnavailable(err)
}

// cliUnavailable is the failure to reach Liubai, with what went wrong on a
// line of its own.
func cliUnavailable(cause error) error {
	return errors.Join(messageError("bAgentUnavailable", nil), cause)
}

// classifyDial tells why dialing Liubai's socket failed: "blocked" when the
// system keeps the command from it, as an agent's sandbox does (EACCES, EPERM;
// on Windows also WSAEACCES and ERROR_ACCESS_DENIED); "absent" when nobody
// listens there, as when Liubai is not running or crashed (ENOENT,
// ECONNREFUSED; on Windows also WSAECONNREFUSED, ERROR_FILE_NOT_FOUND and
// ERROR_PATH_NOT_FOUND); "other" for anything else. fs.ErrPermission and
// fs.ErrNotExist stand for those errors of each system, but Winsock's own.
func classifyDial(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission) || runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10013)):
		return "blocked"
	case errors.Is(err, fs.ErrNotExist) || agentRefused(err):
		return "absent"
	}
	return "other"
}

// cliReplyTimeout is how long the command waits for Liubai's answer. A change
// that goes through the page may take a while, and may still be made after the
// command gave up.
var cliReplyTimeout = 60 * time.Second

// cliAsk sends req to Liubai on conn, and returns the line Liubai answers with,
// as it came, and the exit code it stands for. No answer, or one that is no
// answer of Liubai's, is an error.
func cliAsk(conn net.Conn, req agentRequest) ([]byte, int, error) {
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false) // Markdown's <, > and & take a byte each
	_ = enc.Encode(req)      // strings and numbers always encode
	_ = conn.SetWriteDeadline(time.Now().Add(cliReplyTimeout))
	if _, err := conn.Write(line.Bytes()); err != nil {
		return nil, 0, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(cliReplyTimeout))
	reply, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return nil, 0, err
	}
	var answer struct {
		OK    bool          `json:"ok"`
		Error *AgentFailure `json:"error"`
	}
	if err := json.Unmarshal(reply, &answer); err != nil {
		return nil, 0, fmt.Errorf("Liubai's answer is not JSON: %w", err)
	}
	return reply, cliExitCode(answer.OK, answer.Error), nil
}

// agentName is the agent that runs the command, as its environment tells:
// "Claude Code", "Codex", or "" when it does not tell.
func agentName(getenv func(string) string) string {
	switch {
	case getenv("CLAUDECODE") != "" || strings.HasPrefix(getenv("AI_AGENT"), "claude-code"):
		return "Claude Code"
	case getenv("CODEX_THREAD_ID") != "":
		return "Codex"
	}
	return ""
}

// launchLiubai opens the Liubai that exe belongs to, and does not wait for it.
func launchLiubai(exe string) error {
	cmd, err := startLaunchCommand(exe)
	if err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // so that it leaves nothing behind once done
	return nil
}

// cliLocale is the language of the messages the command makes itself, as
// Liubai's interface shows its own: the language chosen in Liubai, or else the
// system's first.
func cliLocale(root string) string {
	tag := ""
	if root != "" {
		if b, err := readLimited(filepath.Join(root, "workspace.json"), 1<<20); err == nil {
			var index struct {
				LocalePreference string `json:"localePreference"`
			}
			if json.Unmarshal(b, &index) == nil {
				tag = index.LocalePreference
			}
		}
	}
	if tag == "" {
		tag = systemLanguage()
	}
	return cliLanguage(tag)
}

// cliLanguage is the language of Liubai's for a language tag: zh-Hans for any
// Chinese, en for anything else.
func cliLanguage(tag string) string {
	if strings.HasPrefix(strings.ToLower(tag), "zh") {
		return "zh-Hans"
	}
	return "en"
}
