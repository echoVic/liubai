package main

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

// agentProtocol is the version of the requests and replies that the liubai
// command and Liubai exchange. A command of another version is refused.
const agentProtocol = 1

// agentRequest is the line the liubai command sends to Liubai.
type agentRequest struct {
	V       int       `json:"v"`
	Command string    `json:"command"`
	Agent   string    `json:"agent"`
	Args    AgentArgs `json:"args"`
}

// agentResponse is the line Liubai answers with: the result of the command, or
// why it failed.
type agentResponse struct {
	SchemaVersion int           `json:"schemaVersion"`
	OK            bool          `json:"ok"`
	Result        any           `json:"result,omitempty"`
	Error         *AgentFailure `json:"error,omitempty"`
}

// agentUsage is the usage line of each command Liubai serves. skill and help
// are the liubai command's own and are not here.
var agentUsage = map[string]string{
	"list":      "liubai list [--tag <tag>] [--limit <n>]",
	"search":    "liubai search <text> [--tag <tag>] [--limit <n>]",
	"tags":      "liubai tags",
	"backlinks": "liubai backlinks <id> [--limit <n>]",
	"resolve":   "liubai resolve <title> [--limit <n>]",
	"read":      "liubai read <id>",
	"new":       "liubai new [--title <title>] [--tag <tag>]... [--file <path>]",
	"append":    "liubai append <id> [--tag <tag>]... [--file <path>]",
	"write":     "liubai write <id> --revision <n> [--file <path>]",
	"rename":    "liubai rename <id> <title>",
	"tag":       "liubai tag <id> [--add <tag>]... [--remove <tag>]...",
	"delete":    "liubai delete <id>",
}

// agentBlank reports whether s holds nothing but white space, which counts as
// no value at all.
func agentBlank(s string) bool { return strings.TrimSpace(s) == "" }

// checkAgentArgs refuses a command that Liubai does not serve, or whose
// arguments are not enough. A command that lacks its text, or the revision of
// a write, says so; one that lacks anything else gets its usage line.
func checkAgentArgs(command string, a AgentArgs) error {
	usage, ok := agentUsage[command]
	if !ok {
		return messageError("bAgentUnknownCommand", map[string]any{"command": command})
	}
	missing := messageError("bAgentUsage", map[string]any{"usage": usage})
	if slices.Contains([]string{"read", "backlinks", "append", "write", "tag", "delete", "rename"}, command) && agentBlank(a.ID) {
		return missing
	}
	switch command {
	case "search":
		if agentBlank(a.Query) {
			return missing
		}
	case "resolve", "rename":
		if agentBlank(a.Title) {
			return missing
		}
	case "tag":
		named := func(tag string) bool { return !agentBlank(tag) }
		if !slices.ContainsFunc(a.Add, named) && !slices.ContainsFunc(a.Remove, named) {
			return missing
		}
	case "write":
		if a.Revision == nil {
			return messageError("bAgentRevisionRequired", nil)
		}
		if agentBlank(a.Content) {
			return messageError("bAgentNoContent", nil)
		}
	case "new":
		if agentBlank(a.Content) && agentBlank(a.Title) {
			return messageError("bAgentNoContent", nil)
		}
	case "append":
		if agentBlank(a.Content) {
			return messageError("bAgentNoContent", nil)
		}
	}
	return nil
}

// agentCodes is the code of the failure that each message of the catalog
// stands for, by the key of the message. Any other error is "failed".
var agentCodes = map[string]string{
	"bDocumentMissing":       "not_found",
	"bDocumentChanged":       "stale_revision",
	"bDiskChanged":           "disk_changed",
	"bRenameExistingFile":    "cannot_rename_file",
	"bAgentTitleTaken":       "title_taken",
	"bAgentBusy":             "busy",
	"bAgentUsage":            "usage",
	"bAgentUnknownCommand":   "usage",
	"bAgentRevisionRequired": "usage",
	"bAgentNoContent":        "usage",
	"bInvalidDocument":       "invalid",
	"bNameRequired":          "invalid",
	"bCaptureEmpty":          "invalid",
	"bCaptureInvalidTags":    "invalid",
	"bCaptureTagsMetadata":   "invalid",
	"bFilterInvalidTag":      "invalid",
	"bWikiInvalidName":       "invalid",
	"bSearchInvalidQuery":    "invalid", // normalizeSearchQuery
	"bSearchQueryTooLong":    "invalid",
	"bSearchQueryLineBreak":  "invalid",
	"bAgentVersionMismatch":  "version_mismatch",
	"bAgentUnavailable":      "unavailable", // the liubai command's own
	"bAgentBlocked":          "blocked",     // the liubai command's own
}

// agentFailure is how err is reported to an agent: the code that tells it what
// to do, and the message in locale. The code is that of the first message of
// the catalog in err (see agentCodes), or "failed" for any other error. There is
// no failure without an error. An empty locale is the language of the
// interface, which errorIn asks the interface for: Liubai may leave it empty,
// but the liubai command must not, as it must not start the interface.
func agentFailure(err error, locale string) *AgentFailure {
	if err == nil {
		return nil
	}
	code := "failed"
	var catalog *catalogError
	if errors.As(err, &catalog) {
		code = cmp.Or(agentCodes[catalog.Key], code)
	}
	return &AgentFailure{Code: code, Message: errorIn(err, locale)}
}

// agentRefusal is the response to a request that failed with err.
func agentRefusal(err error, locale string) agentResponse {
	return agentResponse{SchemaVersion: agentProtocol, Error: agentFailure(err, locale)}
}
