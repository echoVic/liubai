// Command liubai-cli is how an agent runs Liubai's command on Windows: the
// skill that Liubai installs for Codex there names it. Liubai.exe is a GUI
// program, which PowerShell starts without waiting for it or taking what it
// prints. This console program, installed beside it, runs it with --cli and
// the arguments it was given, as they came and through no shell, waits for
// it and exits as it does. Liubai reads and writes this program's own
// standard input, output and error, so nothing is copied.
//
// It builds everywhere, so that go vet ./... and go test ./... cover it, but
// only Windows ships it: scripts/build-cli-helper.mjs builds it into
// resources/windows-<arch>/, which MyGo puts beside Liubai.exe.
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"unicode/utf8"
)

// app is Liubai's program, beside this one. MyGo names it after the name in
// mygo.json.
const app = "Liubai.exe"

func main() {
	self, err := os.Executable()
	if err != nil {
		os.Exit(unavailable(os.Stdout, "cannot find "+app+": "+err.Error()))
	}
	os.Exit(run(filepath.Join(filepath.Dir(self), app), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run runs program with --cli and args, its standard input, output and error
// being stdin, stdout and stderr, and returns the exit code to leave with:
// the program's, or 2 when it cannot be started.
func run(program string, args []string, stdin, stdout, stderr *os.File) int {
	cmd := exec.Command(program, append([]string{"--cli"}, args...)...)
	// The files themselves, which the program inherits. One that this
	// program lacks is left to os/exec, which gives the null device.
	if stdin != nil {
		cmd.Stdin = stdin
	}
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if stderr != nil {
		cmd.Stderr = stderr
	}
	if err := cmd.Start(); err != nil {
		return unavailable(stdout, "cannot start "+program+": "+err.Error())
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); errors.As(err, &exit) {
		return exit.ExitCode()
	} else if err != nil {
		return 2
	}
	return 0
}

// unavailable prints why there is no Liubai to ask as the command itself
// does: one line of JSON, a failure of code "unavailable". It returns the
// command's exit code for it, 2.
func unavailable(stdout *os.File, message string) int {
	_, _ = stdout.WriteString(`{"schemaVersion":1,"ok":false,"error":{"code":"unavailable","message":` + jsonString(message) + "}}\n")
	return 2
}

// jsonString is s as a JSON string. encoding/json would do, but would make
// this program a third bigger.
func jsonString(s string) string {
	const hex = "0123456789abcdef"
	b := []byte{'"'}
	for _, r := range s { // a byte that is not UTF-8 comes as U+FFFD
		switch {
		case r == '"' || r == '\\':
			b = append(b, '\\', byte(r))
		case r < 0x20:
			b = append(b, '\\', 'u', '0', '0', hex[r>>4], hex[r&15])
		default:
			b = utf8.AppendRune(b, r)
		}
	}
	return string(append(b, '"'))
}
