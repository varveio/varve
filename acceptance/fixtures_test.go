// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"

	"github.com/rogpeppe/go-internal/testscript"
)

// The script commands in this file build the parts of a fixture that a file
// of a scenario's archive cannot hold, the same way on every system, so
// that a scenario needs no shell to build its tree.

// hardlink is the script command "hardlink OLD NEW", which gives the file
// OLD a second name, NEW, as ln does.
func hardlink(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 2 {
		ts.Fatalf("usage: hardlink OLD NEW")
	}

	ts.Check(os.Link(ts.MkAbs(args[0]), ts.MkAbs(args[1])))
}

// fill is the script command "fill zeros|random|hole N PATH", which makes
// the file PATH, N bytes long: N zero bytes, N random bytes, which no disk
// can store in less space, or a hole that holds no data and that a disk
// that keeps sparse files gives no space. The file is written out before
// the command ends.
func fill(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 3 {
		ts.Fatalf("usage: fill zeros|random|hole N PATH")
	}
	size, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || size < 0 {
		ts.Fatalf("usage: fill zeros|random|hole N PATH, with N a number of bytes")
	}

	file, err := os.OpenFile(ts.MkAbs(args[2]), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	ts.Check(err)
	switch args[0] {
	case "zeros":
		_, err = io.CopyN(file, zeroReader{}, size)
	case "random":
		_, err = io.CopyN(file, rand.Reader, size)
	case "hole":
		err = makeHole(file, size)
	default:
		err = errors.New("usage: fill zeros|random|hole N PATH")
	}
	if err == nil {
		err = file.Sync()
	}
	ts.Check(errors.Join(err, file.Close()))
}

// zeroReader reads as an endless run of zero bytes.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// syncDisks is the script command "sync", which has the system write out
// what it holds for the disks, as sync does: a disk may put off giving a
// new file its space until then, and a scenario compares that space.
func syncDisks(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 0 {
		ts.Fatalf("usage: sync")
	}

	ts.Check(syncFilesystems())
}

// deny is the script command "deny FOLDER", which closes the folder to the
// user that runs the suite, as mode 000 does, until allow or the end of
// the scenario. It prints "closed" when this user can then no longer list
// the folder, and "open" when it still can, as root can.
func deny(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: deny FOLDER")
	}
	path := ts.MkAbs(args[0])
	if slices.ContainsFunc(current(ts).undo, func(step undoStep) bool { return step.denied == path }) {
		ts.Fatalf("%s is denied already", args[0])
	}

	restore, err := denyReading(path)
	ts.Check(err)
	keepUndo(ts, undoStep{denied: path, restore: restore})

	if _, err := os.ReadDir(path); err != nil {
		fmt.Fprintln(ts.Stdout(), "closed")
	} else {
		fmt.Fprintln(ts.Stdout(), "open")
	}
}

// allow is the script command "allow FOLDER", which opens again a folder
// that deny closed.
func allow(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: allow FOLDER")
	}
	path := ts.MkAbs(args[0])
	state := current(ts)
	i := slices.IndexFunc(state.undo, func(step undoStep) bool { return step.denied == path })
	if i < 0 {
		ts.Fatalf("%s is not denied", args[0])
	}

	ts.Check(state.undo[i].restore())
	state.undo = slices.Delete(state.undo, i, i+1)
}

// hold is the script command "hold FILE", which, until the scenario ends,
// leaves FILE listed in its folder while no program can look at it: it
// cannot be opened, not even to read its attributes. On Windows the file is
// marked for deletion while the harness keeps it open, as a file that
// another program is deleting is, and it is gone once the scenario ends.
// Elsewhere the folder that holds FILE can be listed and not searched, so
// that each name in it is held: give FILE a folder of its own. A user whom
// the system lets past a folder's mode, as root, can still look at it.
func hold(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: hold FILE")
	}

	release, err := holdFile(ts.MkAbs(args[0]))
	ts.Check(err)
	keepUndo(ts, undoStep{restore: release})
}

// undoStep is a change that deny or hold made to the tree, with what
// reverses it.
type undoStep struct {
	denied  string       // the folder deny closed; empty for hold
	restore func() error // gives back what was there before the change
}

// keepUndo has step reversed at the end of the scenario, also after a failed
// line, unless allow reverses it first. The steps still kept are reversed
// last first, before the work directory is removed: a folder closed after
// the one inside it is opened first. A step that cannot be reversed fails
// the scenario, as the tree is then not as the scenario found it.
func keepUndo(ts *testscript.TestScript, step undoStep) {
	state := current(ts)
	if !state.undoing {
		state.undoing = true
		ts.Defer(func() {
			var errs []error
			for _, step := range slices.Backward(state.undo) {
				errs = append(errs, step.restore())
			}
			state.undo = nil
			if err := errors.Join(errs...); err != nil {
				state.t.Fatal("cannot undo what deny or hold changed: ", err)
			}
		})
	}
	state.undo = append(state.undo, step)
}

const (
	// foldsCaseCondition holds where the disk of the scenarios' work
	// directories finds a name by a spelling in another case.
	foldsCaseCondition = "folds-case"

	// denyClosesCondition holds where deny closes a folder to the user
	// that runs the suite: not for root on Linux or macOS.
	denyClosesCondition = "deny-closes"

	// holdHoldsCondition holds where hold keeps a file from being looked
	// at: on Windows, whoever runs the suite, and elsewhere where deny
	// closes a folder, as both stand on a folder's mode.
	holdHoldsCondition = "hold-holds"
)

// fixtureConditions answers the conditions of the fixture commands for
// scenarios whose work directories are made in root, or in the temporary
// folder where root is "". It asks the system there once, by making a
// folder of its own: a mode or a case rule holds for a disk, and another
// root may be on another disk.
func fixtureConditions(root string) func(cond string) (handled, ok bool, err error) {
	foldsCase := sync.OnceValues(func() (bool, error) { return probeFoldsCase(root) })
	denyCloses := sync.OnceValues(func() (bool, error) { return probeDenyCloses(root) })

	return func(cond string) (bool, bool, error) {
		var ok bool
		var err error
		switch cond {
		case foldsCaseCondition:
			ok, err = foldsCase()
		case denyClosesCondition:
			ok, err = denyCloses()
		case holdHoldsCondition:
			ok, err = runtime.GOOS == "windows", nil
			if !ok {
				ok, err = denyCloses()
			}
		default:
			return false, false, nil
		}
		return true, ok, err
	}
}

// probeFoldsCase asks the disk of root whether it ignores case.
func probeFoldsCase(root string) (bool, error) {
	dir, err := os.MkdirTemp(root, "varve-case-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "Probe"), nil, 0o644); err != nil {
		return false, err
	}
	_, err = os.Lstat(filepath.Join(dir, "probe"))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, err
}

// probeDenyCloses denies a folder in root and asks whether this user can
// then still list it.
func probeDenyCloses(root string) (bool, error) {
	dir, err := os.MkdirTemp(root, "varve-deny-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(dir)

	restore, err := denyReading(dir)
	if err != nil {
		return false, err
	}
	_, listErr := os.ReadDir(dir)
	return listErr != nil, restore()
}
