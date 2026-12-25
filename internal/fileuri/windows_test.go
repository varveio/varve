// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"fmt"
	"testing"
)

func TestWindowsComponentsRejectInvalidCharactersBeforeCleaning(t *testing.T) {
	for _, invalid := range ":*?\"<>|" {
		path := fmt.Sprintf(`\work\bad%c\..\item`, invalid)
		if ValidWindowsComponents(path) {
			t.Errorf("accepted %q before cleaning", path)
		}
	}

	for invalid := rune(0); invalid < 32; invalid++ {
		path := fmt.Sprintf(`\work\bad%c\..\item`, invalid)
		if ValidWindowsComponents(path) {
			t.Errorf("accepted %q before cleaning", path)
		}
	}

	if !ValidWindowsComponents(`\work\ordinary\..\item`) {
		t.Error("refused ordinary navigation")
	}
}

func TestValidWindowsPathSharesTheFileURIShareRule(t *testing.T) {
	for _, volume := range []string{`\\server@SSL\share`, `\\server#1\share`, `\\server\share#1`, `\\?\share`, `\\.\share`} {
		if ValidWindowsPath(volume+`\work`, volume, `\work`) {
			t.Errorf("accepted the share %q, which DecodeUNC refuses in its file URI", volume)
		}
	}

	if !ValidWindowsPath(`\\server\share$\work`, `\\server\share$`, `\work`) {
		t.Error("refused an ordinary administrative share")
	}
}

func TestFoldVolume(t *testing.T) {
	for input, want := range map[string]string{
		"D:":        "d:",
		"NAS/Lab":   "nas/lab",
		"École/DON": "École/don",
		"İ/\u212A":  "İ/\u212A",
	} {
		if got := FoldVolume(input); got != want {
			t.Errorf("FoldVolume(%q) = %q, want %q", input, got, want)
		}
	}
}
