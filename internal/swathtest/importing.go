// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

// Import is a listing to import. Location is a folder of this machine, which
// goes through a drop-off, or an address in an object store, which commitInventory
// names. ManifestDigest, when not nil, is sent in place of the digest of the
// folder's own manifest.
type Import struct {
	Location       string
	Use            *bool
	ManifestDigest *string
}

// ImportListing imports a listing into storage and waits for the inventory to
// end. An answer that is not a success is an error, and so is an inventory that
// failed: an *apierr.Error of its error. Any other end than completed is one too.
func (record *Record) ImportListing(ctx context.Context, storage string, wanted Import) (apiv1.CreateInventoryResult, error) {
	commit := apiv1.CommitInventoryRequest{Use: wanted.Use, ManifestDigest: wanted.ManifestDigest}
	if inObjectStore(wanted.Location) {
		commit.Location = &wanted.Location
	} else {
		origin := apiv1.DropOffOriginImported
		reserved, err := record.Client.ReserveDropOffWithResponse(ctx, storage, apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindServerFolder, Origin: &origin})
		if err != nil {
			return apiv1.CreateInventoryResult{}, err
		}
		dropped, err := FirstBody(reserved.StatusCode(), reserved.Body, reserved.JSON201)
		if err != nil {
			return apiv1.CreateInventoryResult{}, err
		}
		if err := placeListing(wanted.Location, *dropped.PutAt); err != nil {
			return apiv1.CreateInventoryResult{}, err
		}
		commit.Handle, commit.ImportedFrom = &dropped.Handle, &wanted.Location
		if commit.ManifestDigest == nil {
			commit.ManifestDigest = new(folderDigest(wanted.Location))
		}
	}
	response, err := record.Client.CommitInventoryWithResponse(ctx, storage, commit)
	if err != nil {
		return apiv1.CreateInventoryResult{}, err
	}
	result, err := FirstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
	if err != nil {
		return result, err
	}
	for result.Inventory.Status == apiv1.InventoryStatusRunning || result.Inventory.Status == apiv1.InventoryStatusCanceling {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
		if result.Inventory, err = record.Inventory(ctx, result.Inventory.ID); err != nil {
			return result, err
		}
	}
	if failure := result.Inventory.Error; failure != nil {
		return result, apierr.New(apierr.Code(failure.Code), failure.Message, failure.Details)
	}
	if result.Inventory.Status != apiv1.InventoryStatusCompleted {
		return result, fmt.Errorf("the inventory imported ended %s", result.Inventory.Status)
	}
	return result, nil
}

// Importing is ImportListing by requests of the wire's JSON. members are
// those of commitInventory, with a folder as the location too. It returns the
// last answer, with the inventory as it is once its commit has ended.
func (record Wired) Importing(t *testing.T, storage string, members map[string]any) (int, map[string]any) {
	t.Helper()
	call := func(method, target, body string) (int, map[string]any) { return record.Call(t, method, target, body) }
	return importing(t, call, storage, members)
}

// Importing is Wired.Importing into work.
func (record Lister) Importing(t *testing.T, members map[string]any) (int, map[string]any) {
	t.Helper()
	return importing(t, record.Serve, "work", members)
}

func importing(t *testing.T, call func(method, target, body string) (int, map[string]any), storage string, members map[string]any) (int, map[string]any) {
	t.Helper()
	commit := map[string]any{}
	for name, value := range members {
		commit[name] = value
	}
	if location, named := members["location"].(string); named && !inObjectStore(location) {
		status, reserved := call(http.MethodPost, "/api/v1/storage/"+storage+"/drop-offs", `{"kind": "server_folder", "origin": "imported"}`)
		if status != http.StatusCreated {
			return status, reserved
		}
		if err := placeListing(location, reserved["put_at"].(string)); err != nil {
			t.Fatal(err)
		}
		delete(commit, "location")
		commit["handle"], commit["imported_from"] = reserved["handle"], location
		if commit["manifest_digest"] == nil {
			commit["manifest_digest"] = folderDigest(location)
		}
	}
	status, answer := call(http.MethodPost, "/api/v1/storage/"+storage+"/inventories/commit", marshaled(t, commit))
	inventory, _ := answer["inventory"].(map[string]any)
	if inventory["status"] == "running" {
		answer["inventory"] = WaitEnded(t, call, inventory["id"].(string))
	}
	return status, answer
}

func inObjectStore(location string) bool { return strings.Contains(location, "://") }

// folderDigest is the digest of the manifest in folder, or of none.
func folderDigest(folder string) string {
	var manifest []byte
	path := filepath.Join(folder, "manifest.json")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		manifest, _ = os.ReadFile(path)
	}
	sum := sha256.Sum256(manifest)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// placeListing puts all that folder holds into to: a link as a link and a
// special file as itself. A folder that is not there puts nothing.
func placeListing(folder, to string) error {
	folder, err := filepath.EvalSymlinks(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(folder, path)
		if err != nil || name == "." {
			return err
		}
		target := filepath.Join(to, name)
		switch {
		case entry.IsDir():
			return os.Mkdir(target, 0o700)
		case entry.Type().IsRegular():
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, content, 0o600)
		case entry.Type()&fs.ModeSymlink != 0:
			leads, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(leads, target)
		}
		// Windows shows a junction, the link testtemp.DirectoryLink makes
		// there, as an irregular file, which no hard link can be made to.
		if leads, err := os.Readlink(path); err == nil {
			if inside, err := filepath.Rel(folder, leads); err == nil && filepath.IsLocal(inside) {
				leads = filepath.Join(to, inside)
			}
			return testtemp.Junction(leads, target)
		}
		return os.Link(path, target)
	})
}

func marshaled(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
