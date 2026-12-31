// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// killedCommitVariable has TestACommitWhoseServerIsKilled be the server that is
// killed. It holds a killedCommit.
const killedCommitVariable = "VARVE_TEST_KILLED_COMMIT"

// killedCommitExit is the exit status of a server that was killed where the test
// wants it.
const killedCommitExit = 9

// killedCommit is a commit during which its server is killed, at the point At.
type killedCommit struct {
	Home, At, Storage, Handle, Digest string
}

// TestACommitWhoseServerIsKilled ends the process of a server at each point of a
// commit from a drop-off. One that had not completed the inventory leaves the
// handle good: the same commit records another. One that had, answers the same
// commit with that inventory, though the drop-off was not ended. Neither records
// the listing twice.
func TestACommitWhoseServerIsKilled(t *testing.T) {
	if killed := os.Getenv(killedCommitVariable); killed != "" {
		commitUntilKilled(t, killed)
		return
	}
	for _, test := range []struct {
		at string
		// completed says that the inventory was completed before.
		completed bool
	}{
		{"the row is written", false},
		{"the listing is kept", false},
		{"the inventory is to be completed", false},
		{"the inventory is completed", true},
	} {
		t.Run(test.at, func(t *testing.T) {
			fixture := newCommitFixture(t)
			at := fixture.listing(t, "run")
			killed, err := json.Marshal(killedCommit{string(fixture.record.home), test.at, at.storage, at.handle, at.digest})
			if err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			server := exec.CommandContext(t.Context(), executable, "-test.run", "^TestACommitWhoseServerIsKilled$")
			server.Env = append(os.Environ(), killedCommitVariable+"="+string(killed))
			output, err := server.CombinedOutput()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != killedCommitExit {
				t.Fatalf("the server ended with %v, want to have it killed when %s:\n%s", err, test.at, output)
			}

			handler := fixture.record.Handler
			inventory := committed(t, handler, at, nil, !test.completed)
			if inventory["status"] != "completed" || inventory["in_use"] != true {
				t.Errorf("the same commit again = %v, want an inventory completed and in use", inventory)
			}
			if again := started(t, handler, at, nil, false); again["id"] != inventory["id"] {
				t.Errorf("the same commit once more = %v, want the inventory %s", again["id"], inventory["id"])
			}
			completed := slices.DeleteFunc(fixture.inventories(t, at.storage), func(id string) bool {
				return mustCall(t, handler, http.MethodGet, "/api/v1/inventories/"+id, "", http.StatusOK)["status"] != "completed"
			})
			copies := slices.DeleteFunc(fixture.left(t, fixture.id), func(name string) bool {
				return strings.HasPrefix(name, ".received-") || strings.HasSuffix(name, ".owner")
			})
			if want := []string{inventory["id"].(string)}; !slices.Equal(completed, want) || !slices.Equal(copies, want) {
				t.Errorf("the inventories %q are completed and the copies %q kept, want %q alone", completed, copies, want)
			}
			if files := fixture.dropOffFiles(t); len(files) != 0 {
				t.Errorf("the drop-offs hold %q, want nothing", files)
			}
		})
	}
}

// commitUntilKilled makes the commit that killed describes, in a server whose
// process ends without a word at its point.
func commitUntilKilled(t *testing.T, killed string) {
	var commit killedCommit
	if err := json.Unmarshal([]byte(killed), &commit); err != nil {
		t.Fatal(err)
	}
	when := func(at string) func() {
		return func() {
			if commit.At == at {
				os.Exit(killedCommitExit)
			}
		}
	}
	backend, closeRecord, err := OpenBackendWith(t.Context(), Home(commit.Home), "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	backend.Service.SetPlacement(ownClient)
	fixture := commitFixture{sendFixture: sendFixture{record: wireRecord(t, Home(commit.Home), backend, closeRecord)}}
	store := eventStore{
		Store:   fixture.record.store,
		settle:  func(context.Context) error { when("the inventory is to be completed")(); return nil },
		settled: when("the inventory is completed"),
	}
	handler := fixture.over(t, store, func(inbox storage.ListingInbox) storage.ListingInbox {
		return faultInbox{
			ListingInbox: inbox,
			copying:      func(context.Context) { when("the row is written")() },
			keep: func(_ extid.Payload, keep func() error) error {
				err := keep()
				when("the listing is kept")()
				return err
			},
		}
	})
	inventory := started(t, handler, namedListing{storage: commit.Storage, handle: commit.Handle, digest: commit.Digest}, nil, true)
	t.Fatalf("the commit ended as %v, and no point %q was met", ended(t, handler, inventory["id"].(string)), commit.At)
}
