// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"os/exec"
	"testing"
)

// TestAPrivateFolderHasNoAccessList makes a private folder in one whose access
// control list it inherits. A chmod that refuses the list fails the test: a
// skip would hide that nothing was confirmed. The refusal's reason has no
// exported name.
func TestAPrivateFolderHasNoAccessList(t *testing.T) {
	for _, test := range []struct {
		name, entry string
		want        error
		holds       map[string]string
	}{
		{"accepted with no access list", "", nil, map[string]string{"a": "folder"}},
		{"refused under an inherited access list", "everyone allow list,search,directory_inherit", errAccessList, map[string]string{}},
		{"accepted where only files inherit", "everyone allow read,file_inherit,only_inherit", nil, map[string]string{"a": "folder"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := t.TempDir()
			if test.entry != "" {
				if said, err := exec.Command("/bin/chmod", "+a", test.entry, path).CombinedOutput(); err != nil {
					t.Fatalf("chmod +a: %v: %s", err, said)
				}
			}
			top, err := OpenFolder(path)
			if err != nil {
				t.Fatal(err)
			}
			defer top.Close()
			made, err := top.MakePrivateFolder("a")
			if err == nil {
				defer made.Close()
			}
			if !errors.Is(err, test.want) {
				t.Errorf("MakePrivateFolder = %v, want %v", err, test.want)
			}
			wantKinds(t, path, test.holds)
		})
	}
}
