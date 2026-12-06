// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

// TestFixtureCommands builds a tree with the fixture commands, without
// varve, and checks it with the system's own calls through look.
func TestFixtureCommands(t *testing.T) {
	script := `
fill zeros 5000 tree/zeros.bin
look size tree/zeros.bin 5000
look zeros tree/zeros.bin
fill random 4096 tree/random.bin
look size tree/random.bin 4096
fill hole 1048576 tree/hole.bin
look size tree/hole.bin 1048576
look zeros tree/hole.bin
hardlink tree/zeros.bin tree/second.bin
look same tree/zeros.bin tree/second.bin
symlink tree/link -> zeros.bin
sync

mkdir tree/locked
deny tree/locked
[deny-closes] stdout '\Aclosed\n\z'
[!deny-closes] stdout '\Aopen\n\z'
[deny-closes] look closed tree/locked
allow tree/locked
look open tree/locked
deny tree/locked
cp tree/zeros.bin tree/held/busy.txt
hold tree/held/busy.txt
look listed tree/held busy.txt
[hold-holds] look unopenable tree/held/busy.txt
[!hold-holds] look size tree/held/busy.txt 5000

# Left denied, the outer folder after the inner one: the end opens the
# outer one first, as the inner one cannot be reached before.
mkdir tree/outer/inner
deny tree/outer/inner
deny tree/outer

-- tree/held/.keep --
`
	if ran := runFixtureScript(t, script); ran.failed {
		t.Fatalf("the fixture commands built the wrong tree:\n%s", ran.log.String())
	}
}

// TestFixtureUndoFails shows that a scenario fails when the end cannot give
// back what deny changed: here the folder is gone.
func TestFixtureUndoFails(t *testing.T) {
	script := `
mkdir tree/gone
deny tree/gone
rm tree/gone
`
	ran := runFixtureScript(t, script)
	if !ran.failed || !strings.Contains(ran.log.String(), "cannot undo what deny or hold changed") {
		t.Fatalf("the scenario did not fail for what it could not undo:\n%s", ran.log.String())
	}
}

// TestDenyKeepsMode shows that deny and hold give a folder back its whole
// mode, its sticky and setgid bits included.
func TestDenyKeepsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder on Windows has an access list, which deny gives back whole")
	}
	folder := filepath.Join(t.TempDir(), "shared")
	want := 0o750 | os.ModeDir | os.ModeSticky | os.ModeSetgid
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, want); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "busy.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mode := func() os.FileMode {
		t.Helper()
		info, err := os.Stat(folder)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode()
	}
	if mode() != want {
		t.Skipf("this system gives the folder the mode %v, not %v", mode(), want)
	}

	restore, err := denyReading(folder)
	if err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if got := mode(); got != want {
		t.Errorf("deny gave the folder back the mode %v, not %v", got, want)
	}

	release, err := holdFile(filepath.Join(folder, "busy.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if got := mode(); got != want {
		t.Errorf("hold gave the folder back the mode %v, not %v", got, want)
	}
}

// runFixtureScript runs script with the fixture commands and look, and
// returns how it ended.
func runFixtureScript(t *testing.T, script string) *outcome {
	t.Helper()

	conditions := fixtureConditions("")
	params := testscript.Params{
		Dir: writeScenario(t, "fixtures.txtar", script),
		Setup: func(env *testscript.Env) error {
			env.Values[runKey{}] = &run{t: env.T()}
			return nil
		},
		Condition: func(cond string) (bool, error) {
			if handled, ok, err := conditions(cond); handled {
				return ok, err
			}
			return false, errors.New("unknown condition " + cond)
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"allow":    allow,
			"deny":     deny,
			"fill":     fill,
			"hardlink": hardlink,
			"hold":     hold,
			"look":     look,
			"sync":     syncDisks,
		},
	}

	var ran outcome
	testscript.RunT(&ran, params)
	return &ran
}

// look is the test's own script command, "look QUESTION PATH...", which
// checks a fixture through the system's calls.
func look(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) < 2 {
		ts.Fatalf("usage: look QUESTION PATH...")
	}
	path := ts.MkAbs(args[1])

	switch args[0] {
	case "size":
		info, err := os.Stat(path)
		ts.Check(err)
		if want, _ := strconv.ParseInt(args[2], 10, 64); info.Size() != want {
			ts.Fatalf("%s is %d bytes long, not %d", args[1], info.Size(), want)
		}
	case "zeros":
		data, err := os.ReadFile(path)
		ts.Check(err)
		if bytes.ContainsFunc(data, func(r rune) bool { return r != 0 }) {
			ts.Fatalf("%s holds more than zeros", args[1])
		}
	case "same":
		first, err := os.Stat(path)
		ts.Check(err)
		second, err := os.Stat(ts.MkAbs(args[2]))
		ts.Check(err)
		if !os.SameFile(first, second) {
			ts.Fatalf("%s and %s are two files", args[1], args[2])
		}
	case "closed", "open":
		_, err := os.ReadDir(path)
		if (err == nil) != (args[0] == "open") {
			ts.Fatalf("%s is not %s: %v", args[1], args[0], err)
		}
	case "listed":
		entries, err := os.ReadDir(path)
		ts.Check(err)
		if !slices.ContainsFunc(entries, func(entry os.DirEntry) bool { return entry.Name() == args[2] }) {
			ts.Fatalf("%s does not list %s", args[1], args[2])
		}
	case "unopenable":
		if _, err := os.Lstat(path); err == nil {
			ts.Fatalf("%s can be looked at", args[1])
		}
	default:
		ts.Fatalf("no such question: %s", args[0])
	}
}
