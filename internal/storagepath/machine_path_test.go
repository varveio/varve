// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"slices"
	"strings"
	"testing"
)

// TestMachinePathForms reads each accepted form of a path on another
// machine (api/v1/spec/api/addStorage.md, The path on another machine): the
// path answered and the locator that identifies it, on any system.
func TestMachinePathForms(t *testing.T) {
	for _, test := range []struct{ name, path, answered, current string }{
		{"the POSIX root", "/", "/", "file:///"},
		{"a POSIX path", "/mnt/work", "/mnt/work", "file:///mnt/work"},
		{"a POSIX name Windows refuses", `/mnt/a:b*?"<>|\c. /nul`, `/mnt/a:b*?"<>|\c. /nul`, "file:///mnt/a:b%2A%3F%22%3C%3E%7C%5Cc.%20/nul"},
		{"a POSIX name that is an escape", "/mnt/a%20b", "/mnt/a%20b", "file:///mnt/a%2520b"},
		{"a POSIX name with a control character", "/mnt/a\tb", "/mnt/a\tb", "file:///mnt/a%09b"},
		{"one slash before a backslash", `/\nas\lab`, `/\nas\lab`, "file:///%5Cnas%5Clab"},
		{"a POSIX folder named as a drive", "/C:/x", "/C:/x", "file:///C%3A/x"},
		{"a POSIX root folder named as a drive", "/C:", "/C:", "file:///C%3A"},
		{"a POSIX folder named as a lower drive", "/c:/x", "/c:/x", "file:///c%3A/x"},
		{"a POSIX folder whose name begins as a drive", "/C:x", "/C:x", "file:///C:x"},
		{"a POSIX path named as a share", "/nas/lab", "/nas/lab", "file:///nas/lab"},

		{"a drive", `D:\`, `D:\`, "file:///D:"},
		{"a drive with a slash", "C:/", `C:\`, "file:///C:"},
		{"a drive's folder", `D:\data`, `D:\data`, "file:///D:/data"},
		{"a lower drive, slashes, one at the end", "c:/data/", `C:\data`, "file:///C:/data"},
		{"a separator at the end", `D:\data\`, `D:\data`, "file:///D:/data"},
		{"mixed separators", `D:\a/b\c`, `D:\a\b\c`, "file:///D:/a/b/c"},
		{"a folder's case is kept", `D:\Data`, `D:\Data`, "file:///D:/Data"},
		{"a name Windows takes", `D:\a b#c@d%20[é].x`, `D:\a b#c@d%20[é].x`, "file:///D:/a%20b%23c@d%2520%5B%C3%A9%5D.x"},
		{"a name that begins as a device", `D:\console\com10\com0\lpt\nul_`, `D:\console\com10\com0\lpt\nul_`, "file:///D:/console/com10/com0/lpt/nul_"},

		{"a share", `\\nas\lab`, `\\nas\lab`, "file://nas/lab"},
		{"a share with a separator at the end", `\\nas\lab\`, `\\nas\lab`, "file://nas/lab"},
		{"a share's folder", `\\nas\lab\data`, `\\nas\lab\data`, "file://nas/lab/data"},
		{"a share in its first case", "//NAS/Lab/data", `\\NAS\Lab\data`, "file://nas/lab/data"},
		{"a share's folder keeps its case", `\\NAS\Lab\Data`, `\\NAS\Lab\Data`, "file://nas/lab/Data"},
		{"a share with spaces", `\\my nas\the lab\x`, `\\my nas\the lab\x`, "file://my%20nas/the%20lab/x"},
		{"a share with escapes", `\\n%41s[1]\l%2Fb`, `\\n%41s[1]\l%2Fb`, "file://n%2541s%5B1%5D/l%252fb"},
		{"a hidden share", `\\nas\c$`, `\\nas\c$`, "file://nas/c$"},
	} {
		t.Run(test.name, func(t *testing.T) {
			current, declared, ok := MachinePathLocators(test.path)
			if !ok || current != test.current {
				t.Fatalf("MachinePathLocators(%q) = (%q, _, %v), want %q", test.path, current, ok, test.current)
			}
			if answered, ok := RecordedMachinePath(declared, current, false); !ok || answered != test.answered {
				t.Fatalf("the path recorded at (%q, %q) = (%q, %v), want %q", declared, current, answered, ok, test.answered)
			}
		})
	}
}

// TestMachinePathRefusals refuses each path outside the accepted forms, on
// any system.
func TestMachinePathRefusals(t *testing.T) {
	cases := map[string]string{
		"an empty path":                     "",
		"a relative path":                   "data",
		"a relative Windows path":           `data\x`,
		"one backslash":                     `\data`,
		"a drive alone":                     "D:",
		"a path relative to a drive":        "D:data",
		"two letters before a colon":        `DD:\data`,
		"a letter outside A to Z":           `É:\data`,
		"invalid UTF-8":                     "/a\xff",
		"invalid UTF-8 on a drive":          "D:\\a\xff",
		"invalid UTF-8 on a share":          "\\\\nas\\lab\xff",
		"a NUL":                             "/a\x00",
		"a NUL on a drive":                  "D:\\a\x00",
		"a POSIX slash at the end":          "/mnt/work/",
		"an empty POSIX component":          "/mnt//work",
		"a POSIX .":                         "/mnt/./work",
		"a POSIX ..":                        "/mnt/../work",
		"a drive and two separators":        `D:\\`,
		"an empty component on a drive":     `D:\a\\b`,
		"two separators at the end":         `D:\a\\`,
		"a . on a drive":                    `D:\.\a`,
		"a .. on a drive":                   `D:\a\..`,
		"a server alone":                    `\\nas`,
		"a server and a separator":          `\\nas\`,
		"no server":                         `\\\lab\x`,
		"an empty share":                    `\\nas\\x`,
		"three slashes":                     "///nas/lab",
		"two separators at a share's end":   `\\nas\lab\\`,
		"a server that is .":                `\\.\C:`,
		"a server that is ..":               `\\..\lab`,
		"a share that is ..":                `\\nas\..\x`,
		"the ? namespace":                   `\\?\C:\data`,
		"the ? namespace of a share":        `\\?\UNC\nas\lab`,
		"the . namespace":                   `\\.\pipe\x`,
		"mixed separators before a server":  `\/nas\lab`,
		"a # in a server":                   `\\n#s\lab`,
		"an @ in a server":                  `\\nas@SSL\lab`,
		"a # in a share":                    `\\nas\l#b`,
		"an @ in a share":                   `\\nas\l@b`,
		"a colon in a server":               `\\nas:80\lab`,
		"a server that is a device":         `\\nul\lab`,
		"a share that is a device":          `\\nas\con`,
		"a share's component with a stream": `\\nas\lab\a:b`,
	}
	for _, character := range []string{":", "*", "?", `"`, "<", ">", "|", "\x01", "\t", "\x1f"} {
		cases["a component with "+character] = `D:\a` + character + `b\c`
	}
	for _, ending := range []string{".", " ", "...", ". "} {
		cases["a component that ends in "+ending] = `D:\a` + ending + `\c`
	}
	for _, device := range strings.Fields("CON prn Aux NUL conin$ CONOUT$ COM1 com9 COM¹ com² COM³ LPT1 lpt9 LPT¹ lpt² LPT³ nul.txt con.tar.gz") {
		cases["the device "+device] = `D:\a\` + device
	}
	cases["a device with spaces before its dot"] = `D:\NUL  .txt`

	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			if current, _, ok := MachinePathLocators(path); ok {
				t.Fatalf("MachinePathLocators(%q) = %q, want refused", path, current)
			}
		})
	}
}

// TestSameMachinePath compares two paths by the locators that identify
// them, as one machine's record finds a Filesystem.
func TestSameMachinePath(t *testing.T) {
	for _, test := range []struct {
		left, right string
		same        bool
	}{
		{"d:/data", `D:\data\`, true},
		{`D:\data`, `D:\Data`, false},
		{`\\NAS\Lab\data`, "//nas/lab/data", true},
		{`\\nas\lab\data`, `\\nas\lab\Data`, false},
		{`\\École\DONNéES`, `\\École\données`, true},
		{`\\ÉCOLE\lab`, `\\école\lab`, false},
		{`\\ΣΑΣ\lab`, `\\σας\lab`, false},
		{"\\\\\u212Aelvin\\lab", `\\KELVIN\LAB`, false},
		{`\\nas\ſtore`, `\\nas\STORE`, false},
		{`\\İ\lab`, `\\i\lab`, false},
		{"/C:/x", `C:\x`, false},
		{"/C:", `C:\`, false},
		{"/nas/lab", `\\nas\lab`, false},
		{"/mnt/work", "/mnt/Work", false},
	} {
		left, _, leftOK := MachinePathLocators(test.left)
		right, _, rightOK := MachinePathLocators(test.right)
		if !leftOK || !rightOK || (left == right) != test.same {
			t.Errorf("%q and %q are recorded at %q and %q, want one path %v", test.left, test.right, left, right, test.same)
		}
		inside, windows := WindowsRelative(test.left, test.right)
		if same := windows && inside == ""; same != test.same {
			t.Errorf("WindowsRelative(%q, %q) = (%q, %v), want one path %v", test.left, test.right, inside, windows, test.same)
		}
	}
}

// TestLocatorNativePath shows the locators a record can already hold as
// their machine spells them.
func TestLocatorNativePath(t *testing.T) {
	for locator, want := range map[string]string{
		"file:///D:/data":        `D:\data`,
		"file:///D:":             `D:\`,
		"file:///D:/":            `D:\`,
		"file:///d:/data":        `D:\data`,
		"file:///D:/a%3Ab":       "/D:/a:b",
		"file:///D:/a%5Cb":       `/D:/a\b`,
		"file:///mnt/work/":      "/mnt/work",
		"file:///mnt/%FF":        "/mnt/\xff",
		"file://Server/Share/":   `\\Server\Share\`,
		"file://Server/Share":    `\\Server\Share`,
		"file://Server/Share/a/": `\\Server\Share\a`,
	} {
		if got, ok := LocatorNativePath(locator, false); !ok || got != want {
			t.Errorf("LocatorNativePath(%q) = (%q, %v), want %q", locator, got, ok, want)
		}
	}
	if got, ok := RecordedMachinePath("file:///tmp/a", "file:///private/tmp/a", false); !ok || got != "/private/tmp/a" {
		t.Errorf("a path declared through a link = (%q, %v), want the one it leads to", got, ok)
	}
}

// TestOwnLocatorIsReadAsThisSystemReadsIt reads locators of the record's own
// machine, which runs this program: only on Windows do they name a drive
// or a share.
func TestOwnLocatorIsReadAsThisSystemReadsIt(t *testing.T) {
	for _, test := range []struct{ locator, posix, windows string }{
		{"file:///C:/x", "/C:/x", `C:\x`},
		{"file:///c:/x", "/c:/x", `C:\x`},
		{"file:///C%3A/x", "/C:/x", `C:\x`},
		{"file:///C:/", "/C:", `C:\`},
		{"file:///mnt/work", "/mnt/work", "/mnt/work"},
		{"file://nas/lab", "", `\\nas\lab`},
	} {
		want := test.posix
		if NativeWindows {
			want = test.windows
		}
		if got, ok := LocatorNativePath(test.locator, true); got != want || ok != (want != "") {
			t.Errorf("LocatorNativePath(%q) of the own machine = (%q, %v), want %q", test.locator, got, ok, want)
		}
	}
}

// TestLocatorSpellings lists where a Filesystem of another machine can be
// recorded: a drive's letter in either case.
func TestLocatorSpellings(t *testing.T) {
	for current, want := range map[string][]string{
		"file:///D:/data":   {"file:///D:/data", "file:///d:/data"},
		"file:///D:":        {"file:///D:", "file:///d:"},
		"file:///D%3A/data": {"file:///D%3A/data"},
		"file:///D:x":       {"file:///D:x"},
		"file:///Data":      {"file:///Data"},
		"file://nas/lab":    {"file://nas/lab"},
	} {
		if got := LocatorSpellings(current); !slices.Equal(got, want) {
			t.Errorf("LocatorSpellings(%q) = %q, want %q", current, got, want)
		}
	}
}
