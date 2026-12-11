//go:build !darwin && !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

// launchCommand has no way to open Liubai here: it is released for macOS and
// Windows only.
func launchCommand(exe string) (*exec.Cmd, error) {
	return nil, fmt.Errorf("the command cannot open Liubai on %s", runtime.GOOS)
}

func startLaunchCommand(exe string) (*exec.Cmd, error) {
	cmd, err := launchCommand(exe)
	if err != nil {
		return nil, err
	}
	return cmd, cmd.Start()
}

// systemLanguage tells no language here: messages are in English unless
// Liubai's own setting says otherwise.
func systemLanguage() string { return "" }
