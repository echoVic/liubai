//go:build darwin

package main

import (
	"slices"
	"testing"
)

func TestLaunchCommand(t *testing.T) {
	for exe, app := range map[string]string{
		"/Applications/Liubai.app/Contents/MacOS/Liubai":           "/Applications/Liubai.app",
		"/Users/a/My Apps/留白.app/Contents/MacOS/Liubai":            "/Users/a/My Apps/留白.app",
		"/Users/a/Applications/Liubai 2.app/Contents/MacOS/Liubai": "/Users/a/Applications/Liubai 2.app",
	} {
		cmd, err := launchCommand(exe)
		if err != nil {
			t.Errorf("%s: %v", exe, err)
			continue
		}
		if want := []string{"open", "-g", app}; !slices.Equal(cmd.Args, want) || cmd.Path != "/usr/bin/open" {
			t.Errorf("%s: %s %q, want /usr/bin/open %q", exe, cmd.Path, cmd.Args, want)
		}
	}
	// A program outside an app, as go build makes it, has no app to open.
	for _, exe := range []string{"/tmp/liubai", "/Applications/Liubai.app/Contents/Liubai", "/Users/a/Liubai/Contents/MacOS/Liubai"} {
		if cmd, err := launchCommand(exe); err == nil {
			t.Errorf("%s: %q, want an error", exe, cmd.Args)
		}
	}
}

func TestCLIReadsAppleLanguages(t *testing.T) {
	// What defaults read -g AppleLanguages prints.
	for list, want := range map[string]string{
		"(\n    \"zh-Hans-CN\",\n    \"en-CN\"\n)\n": "zh-Hans-CN",
		"(\n    \"zh-Hans-CN\"\n)\n":                 "zh-Hans-CN",
		"(\n    en,\n    \"zh-Hans\"\n)\n":           "en",
		"(\n)\n":                                     "",
		"":                                           "",
	} {
		if got := firstAppleLanguage(list); got != want {
			t.Errorf("firstAppleLanguage(%q) = %q, want %q", list, got, want)
		}
	}
	t.Logf("the system's first language here: %q", systemLanguage())
}
