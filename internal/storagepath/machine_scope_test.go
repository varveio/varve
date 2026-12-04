// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import "testing"

func TestMachineScopePath(t *testing.T) {
	for _, test := range []struct {
		name    string
		input   string
		windows bool
		want    string
	}{
		{"posix", "/data/a %20b", false, "/data/a %20b"},
		{"posix-backslash", `/data/a\b`, false, `/data/a\b`},
		{"posix-refuses-drive", `D:\data`, false, ""},
		{"windows-native", `D:\data\a %20b`, true, "/D:/data/a %20b"},
		{"windows-mixed", `D:/data\work`, true, "/D:/data/work"},
		{"windows-drive-case", `d:\data\work`, true, "/D:/data/work"},
		{"windows-empty-components", `D:\\data//`, true, "/D:/data"},
		{"windows-drive-root", `D:\`, true, "/D:"},
		{"windows-machine-root", "/", true, "/"},
		{"windows-tree-form", "/D:/data", true, "/D:/data"},
		{"windows-drive-relative", `D:data`, true, ""},
		{"windows-dot-dot", `D:\data\..\work`, true, ""},
		{"windows-stream", `D:\data\work:stream`, true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := machineScopePath(test.input, test.windows)
			if got != test.want || ok != (test.want != "") {
				t.Fatalf("machineScopePath(%q) = (%q, %v), want %q", test.input, got, ok, test.want)
			}
		})
	}
}
