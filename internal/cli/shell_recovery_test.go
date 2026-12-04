// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"runtime"
	"testing"

	"github.com/spf13/cobra"
)

// TestStepsKeepTheMatchedHTTPHost repeats the --allow-http-host that
// admitted a plain-HTTP endpoint whose host name is no ASCII name, so that
// the step connects again, and still leaves out an unrelated one.
func TestStepsKeepTheMatchedHTTPHost(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	a := &app{}
	command := &cobra.Command{Use: "show"}
	a.flags.add(command)
	args := []string{"--endpoint", "http://bücher.test",
		"--allow-http-host", "bücher.test", "--allow-http-host", "zeitschrift.test?token=EXAMPLE"}
	if err := command.ParseFlags(args); err != nil {
		t.Fatal(err)
	}

	steps := a.connected(command, []step{{label: "to register it", text: "varve register archive:folder"}})
	want := "varve --endpoint 'http://bücher.test' --allow-http-host 'bücher.test' register archive:folder"
	if runtime.GOOS == "windows" {
		want = `varve --endpoint "http://bücher.test" --allow-http-host "bücher.test" register archive:folder`
	}
	if steps[0].text != want {
		t.Errorf("step = %q, want %q", steps[0].text, want)
	}
}

// TestWindowsWordRefusesPowerShellQuotes prints no word on Windows for an
// operand holding a double quotation mark PowerShell reads inside double
// quotes.
func TestWindowsWordRefusesPowerShellQuotes(t *testing.T) {
	for _, word := range []string{"archive:folder”name", "archive:folder“name", "archive:folder„name", `archive:folder"name`} {
		if got, ok := typedWord(word, true); ok {
			t.Errorf("typedWord(%q, windows) = %s, want none", word, got)
		}
	}
	if got, ok := typedWord("archive:my folder", true); got != `"archive:my folder"` || !ok {
		t.Errorf("typedWord of a word with a space on Windows = %s, %v", got, ok)
	}
}
