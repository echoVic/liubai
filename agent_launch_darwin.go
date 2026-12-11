//go:build darwin

package main

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// launchCommand opens the app that exe is the program of, …/X.app/Contents/
// MacOS/X: open -g opens it without taking the focus from the agent. A program
// outside an app, as go build makes, has no app to open.
func launchCommand(exe string) (*exec.Cmd, error) {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || filepath.Ext(app) != ".app" {
		return nil, fmt.Errorf("%s is not the program of an app, so the command cannot open Liubai", exe)
	}
	return &exec.Cmd{Path: "/usr/bin/open", Args: []string{"open", "-g", app}}, nil
}

func startLaunchCommand(exe string) (*exec.Cmd, error) {
	cmd, err := launchCommand(exe)
	if err != nil {
		return nil, err
	}
	return cmd, cmd.Start()
}

// systemLanguage is the first of the languages the user prefers in System
// Settings, or "" when it cannot be told.
func systemLanguage() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return ""
	}
	return firstAppleLanguage(string(out))
}

// firstAppleLanguage is the first item of the list that defaults prints,
// ("zh-Hans-CN", "en-CN") on lines of their own, an item quoted unless it
// needs no quotes.
func firstAppleLanguage(list string) string {
	list = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(list), "("), ")")
	first, _, _ := strings.Cut(list, ",")
	return strings.Trim(strings.TrimSpace(first), `"`)
}
