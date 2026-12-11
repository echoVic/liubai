//go:build windows

package main

import (
	"slices"
	"syscall"
	"testing"
)

func TestLaunchCommand(t *testing.T) {
	const exe = `C:\Program Files\Liubai\Liubai.exe`
	cmd, err := launchCommand(exe)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != exe || !slices.Equal(cmd.Args, []string{exe}) {
		t.Errorf("%s %q, want %s with no arguments", cmd.Path, cmd.Args, exe)
	}
	// In the background, with no console, and on its own: the command that
	// opened it may end at once, and it breaks away from the caller's job so
	// interrupting the command does not kill Liubai.
	const detached = 0x00000008  // DETACHED_PROCESS
	const breakaway = 0x01000000 // CREATE_BREAKAWAY_FROM_JOB
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&detached == 0 || cmd.SysProcAttr.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 || cmd.SysProcAttr.CreationFlags&breakaway == 0 {
		t.Errorf("SysProcAttr = %+v, want DETACHED_PROCESS, CREATE_NEW_PROCESS_GROUP and CREATE_BREAKAWAY_FROM_JOB", cmd.SysProcAttr)
	}
	// It does not hold on to the folder the agent works in.
	if cmd.Dir != `C:\Program Files\Liubai` {
		t.Errorf("Dir = %q, want the folder of the exe", cmd.Dir)
	}
}

func TestCLIReadsWindowsLanguage(t *testing.T) {
	if lang := systemLanguage(); lang == "" {
		t.Error("no preferred UI language")
	} else {
		t.Logf("the system's first language here: %q", lang)
	}
}
