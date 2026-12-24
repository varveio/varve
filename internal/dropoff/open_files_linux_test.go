// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/dropoff"
)

type panicking struct{ started bool }

func (body *panicking) Read(p []byte) (int, error) {
	if body.started {
		panic("the body's reader fails")
	}
	body.started = true
	p[0] = '1'
	return 1, nil
}

// TestABodyThatPanicsLeavesNoFileOpen reads the process's open files, which
// only Linux lists.
func TestABodyThatPanicsLeavesNoFileOpen(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	dropoff.WaitCleanups(drops)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Put kept the panic of the body's reader")
			}
		}()
		_, _ = drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "a", Body: &panicking{}, Check: there})
	}()

	open, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range open {
		// One that closed since, as the listing's own, has no target.
		if target, err := os.Readlink(filepath.Join("/proc/self/fd", file.Name())); err == nil && strings.HasPrefix(target, home.folder) {
			t.Errorf("%s is open", target)
		}
	}
	home.wantFiles(t, map[string]string{})
	mustPut(t, drops, made.Handle, "a", "1")
}
