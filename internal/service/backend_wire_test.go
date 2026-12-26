// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
)

// openWired serves the backend open returns over home through the handler
// the command line builds.
func openWired(t *testing.T, open func() (server.Backend, func() error, error)) *apiv1.ClientWithResponses {
	t.Helper()
	return swathtest.OpenWired(t, open)
}

// recordBody is getRecord's body as the wire carries it.
type recordBody struct {
	HomePath   string           `json:"home_path"`
	OwnMachine *json.RawMessage `json:"own_machine"`
}

func getRecord(t *testing.T, client *apiv1.ClientWithResponses) recordBody {
	t.Helper()
	response, err := client.GetRecordWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK {
		t.Fatalf("getRecord = %d %s", response.StatusCode(), response.Body)
	}

	var body recordBody
	if err := json.Unmarshal(response.Body, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestOpenBackendServesRecordAndMounts(t *testing.T) {
	if !mounts.Supported {
		t.Skip("this platform's mount table is not read")
	}
	home := Home(filepath.Join(t.TempDir(), "home"))
	client := openWired(t, func() (server.Backend, func() error, error) {
		return OpenBackend(t.Context(), home, "test")
	})

	assertRecordAndMounts(t, client, home)
}

// assertRecordAndMounts checks that the handler behind client answers
// getRecord with home and no machine, and listMachineMounts of machine
// "-" with machine_id null and a mounts array, creating no machine.
func assertRecordAndMounts(t *testing.T, client *apiv1.ClientWithResponses, home Home) {
	t.Helper()
	if body := getRecord(t, client); body.HomePath != string(home) || body.OwnMachine != nil {
		t.Fatalf("getRecord = %+v, want home %q and no machine", body, home)
	}

	response, err := client.ListMachineMountsWithResponse(t.Context(), "-", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK {
		t.Fatalf("listMachineMounts = %d %s", response.StatusCode(), response.Body)
	}
	var report struct {
		MachineID *string           `json:"machine_id"`
		Mounts    []json.RawMessage `json:"mounts"`
	}
	if err := json.Unmarshal(response.Body, &report); err != nil {
		t.Fatal(err)
	}
	if report.MachineID != nil || report.Mounts == nil {
		t.Fatalf("listMachineMounts = %s, want machine_id null and a mounts array", response.Body)
	}

	if body := getRecord(t, client); body.OwnMachine != nil {
		t.Fatalf("listMachineMounts created a machine: %+v", body)
	}
}

func TestOpenServerServesRecordAndMounts(t *testing.T) {
	if !mounts.Supported {
		t.Skip("this platform's mount table is not read")
	}
	home := Home(filepath.Join(t.TempDir(), "home"))
	selected, err := OpenServer(t.Context(), home, "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := selected.Close(); err != nil {
			t.Error(err)
		}
	})

	client, err := apiclient.Local(selected.Handler())
	if err != nil {
		t.Fatal(err)
	}
	assertRecordAndMounts(t, client, home)
}

func TestOpenReadBackendReportsSelectedHome(t *testing.T) {
	home := Home(filepath.Join(t.TempDir(), "home"))
	client := openWired(t, func() (server.Backend, func() error, error) {
		return OpenReadBackend(t.Context(), home, "test")
	})

	if body := getRecord(t, client); body.HomePath != string(home) {
		t.Fatalf("getRecord home_path = %q, want the selected home %q", body.HomePath, home)
	}
	if _, err := os.Stat(string(home)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the read created the home: %v", err)
	}
}

// TestEveryBackendReadsTheRecord opens a backend through each constructor
// of this package, in turn over the record the first creates, and reads
// the record through Backend.Store. A nil pointer there would not be an
// absent store (server.Backend.Store): each read through it would fail
// instead of being NOT_IMPLEMENTED.
func TestEveryBackendReadsTheRecord(t *testing.T) {
	ctx := t.Context()
	home := Home(filepath.Join(t.TempDir(), "home"))
	opens := []struct {
		name string
		open func() (server.Backend, func() error, error)
	}{
		{"OpenBackend", func() (server.Backend, func() error, error) {
			return OpenBackend(ctx, home, "test")
		}},
		{"OpenReadBackend", func() (server.Backend, func() error, error) {
			return OpenReadBackend(ctx, home, "test")
		}},
		{"OpenReadBackend without a record", func() (server.Backend, func() error, error) {
			return OpenReadBackend(ctx, Home(filepath.Join(t.TempDir(), "none")), "test")
		}},
		{"OpenServer", func() (server.Backend, func() error, error) {
			selected, err := OpenServer(ctx, home, "test", nil)
			if err != nil {
				return server.Backend{}, nil, err
			}
			return selected.backend, selected.Close, nil
		}},
		{"OpenReadOnlyServer", func() (server.Backend, func() error, error) {
			selected, err := OpenReadOnlyServer(ctx, home, server.BuildStamp{Version: "test"}, nil)
			if err != nil {
				return server.Backend{}, nil, err
			}
			return selected.backend, selected.Close, nil
		}},
	}

	for _, constructor := range opens {
		backend, closeRecord, err := constructor.open()
		if err != nil {
			t.Fatalf("%s: %v", constructor.name, err)
		}
		if backend.Store == nil {
			t.Errorf("%s composed no store", constructor.name)
		} else if _, err := backend.Store.ListResources(ctx); err != nil {
			t.Errorf("%s: read the record: %v", constructor.name, err)
		}
		if err := closeRecord(); err != nil {
			t.Fatalf("%s: close: %v", constructor.name, err)
		}
	}
}
