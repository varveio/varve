// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"testing"
	"unicode/utf16"
)

// TestPowerShellCommandRoundTrip checks the arguments a native executable receives.
func TestPowerShellCommandRoundTrip(t *testing.T) {
	const executable = "VARVE_POWERSHELL_TEST_EXE"
	if os.Getenv(executable) != "" {
		separator := slices.Index(os.Args, "argv")
		if separator == -1 {
			t.Fatal("missing argument separator")
		}
		if err := json.NewEncoder(os.Stdout).Encode(os.Args[separator+1:]); err != nil {
			t.Fatal(err)
		}
		return
	}

	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(executable, path)
	for _, word := range []string{`archive:folder space\`, "--%"} {
		if got := thisHost().commandLine("varve show", word); got != untypable {
			t.Errorf("command for %q = %q, want %q", word, got, untypable)
		}
	}

	words := []string{"@missing", "archive:a,b", "archive:O'Brien", `C:\café folder`, `C:\trailing\`, "archive:100%", "archive:another folder"}
	line := thisHost().commandLine("& $env:"+executable+" '-test.run=^TestPowerShellCommandRoundTrip$' argv", words...)
	line = "[Console]::OutputEncoding = [Text.UTF8Encoding]::new(); " + line
	var encoded []byte
	for _, unit := range utf16.Encode([]rune(line)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, unit)
	}
	cmd := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("PowerShell replay failed: %v\n%s", err, out)
	}
	var got []string
	first, _, _ := bytes.Cut(out, []byte{'\n'})
	if err := json.Unmarshal(first, &got); err != nil {
		t.Fatalf("PowerShell replay output = %q: %v", out, err)
	}
	if !slices.Equal(got, words) {
		t.Errorf("PowerShell argv = %q, want %q", got, words)
	}
}
