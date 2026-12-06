//go:build windows

package main

import (
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// launchCommand starts exe, Liubai's program, in the background: with no
// console, and in a process group of its own, so that it runs on when the
// command and the console it ran in are gone. It runs in its own folder, not
// holding on to the folder the agent works in.
func launchCommand(exe string) (*exec.Cmd, error) {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 /* DETACHED_PROCESS */ | syscall.CREATE_NEW_PROCESS_GROUP}
	return cmd, nil
}

// systemLanguage is the first of the user's preferred languages for Windows,
// or "" when it cannot be told.
func systemLanguage() string {
	languages, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(languages) == 0 {
		return ""
	}
	return languages[0]
}
