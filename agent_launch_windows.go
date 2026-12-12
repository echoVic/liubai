//go:build windows

package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	detachedProcess        = 0x00000008 // DETACHED_PROCESS
	createBreakawayFromJob = 0x01000000 // CREATE_BREAKAWAY_FROM_JOB
)

// launchCommand starts exe, Liubai's program, in the background: with no
// console, and in a process group of its own, so that it runs on when the
// command and the console it ran in are gone. It runs in its own folder, not
// holding on to the folder the agent works in.
func launchCommand(exe string) (*exec.Cmd, error) {
	return launchCommandWithFlags(exe, detachedProcess|syscall.CREATE_NEW_PROCESS_GROUP|createBreakawayFromJob), nil
}

func launchCommandWithFlags(exe string, flags uint32) *exec.Cmd {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	return cmd
}

// startLaunchCommand starts exe, breaking away from the caller's job when
// permitted so an interrupted agent command does not kill Liubai, and retrying
// without breakaway when the job denies it.
func startLaunchCommand(exe string) (*exec.Cmd, error) {
	cmd, err := launchCommand(exe)
	if err != nil {
		return nil, err
	}
	err = cmd.Start()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		cmd = launchCommandWithFlags(exe, detachedProcess|syscall.CREATE_NEW_PROCESS_GROUP)
		err = cmd.Start()
	}
	return cmd, err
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
