// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

func setupClientPatchService(t *testing.T) (*listerRecord, extid.StorageID, string, string) {
	t.Helper()
	tree := t.TempDir()
	for name, body := range map[string]string{
		"a/one.txt":     "hello",
		"a/sub/two.txt": "world!",
	} {
		full := filepath.Join(tree, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	lister := openListerRecord(t, Home(t.TempDir()), t.TempDir())
	status, m := lister.serve(http.MethodPost, "/api/v1/machines", `{"slug": "client-box"}`)
	if status != http.StatusCreated {
		t.Fatalf("addMachine = %d %v", status, m)
	}
	machineID := m["machine"].(map[string]any)["id"].(string)
	status, s := lister.serve(http.MethodPost, "/api/v1/storage", `{"slug": "remote", "filesystem": {"path": "`+filepath.ToSlash(tree)+`", "machine_id": "`+machineID+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, s)
	}
	id, err := extid.ParseStorageID(s["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a", "a/sub"} {
		if st, ans := lister.serve(http.MethodPost, "/api/v1/storage/remote/paths", `{"path": "`+p+`", "refresh": false}`); st != http.StatusCreated {
			t.Fatalf("register %s = %d %v", p, st, ans)
		}
	}

	// List and commit the initial inventory.
	listed := filepath.Join(t.TempDir(), "listing")
	res, err := swath.List(t.Context(), swath.ListOptions{
		Source:        tree,
		Output:        listed,
		OneFileSystem: true,
		Metadata:      "stat",
		Stdout:        io.Discard,
		Stderr:        io.Discard,
	})
	if err != nil || res.Status != swath.ListCompleted {
		t.Fatalf("swath.List = (%+v, %v)", res, err)
	}
	dropRes, err := lister.backend.DropOffs.Reserve(t.Context(), dropoff.Reservation{
		Storage: id,
		Kind:    dropoff.ServerFolder,
		Origin:  string(storage.OriginClient),
		Check:   func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(dropRes.PutAt, os.DirFS(listed)); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(listed, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	msum := sha256.Sum256(manifestBytes)
	digest := storage.ManifestDigest(hex.EncodeToString(msum[:]))
	commitBody := `{"handle": "` + dropRes.Handle + `", "manifest_digest": "` + digest + `"}`
	status, committed := lister.serve(http.MethodPost, "/api/v1/storage/remote/inventories/commit", commitBody)
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, committed)
	}
	invID := committed["inventory"].(map[string]any)["id"].(string)
	if inventory := swathtest.WaitEnded(t, lister.serve, invID); inventory["in_use"] != true {
		t.Fatalf("the inventory ended as %v, want it in use", inventory)
	}
	return lister, id, tree, invID
}

func stageClientPatchDropOff(t *testing.T, lister *listerRecord, id extid.StorageID, tree string, base *storage.InventoryBase, tokenDigest string) (string, string) {
	t.Helper()
	patchDir := t.TempDir()
	bound, err := localfs.NewSource("test").Bind(storage.FormatFilesystemLocator(tree))
	if err != nil {
		t.Fatal(err)
	}
	written, err := listingread.ArmPatch(bound, "a", base.Manifest, base.BaseListsFolder, storage.CaptureWhole, patchDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := observation.ObserveMany(t.Context(), bound, observation.Target{Path: "a"}, []string{"a", "a/sub"}, observation.Limits{}); err != nil {
		t.Fatal(err)
	}
	patchBytes, err := written()
	if err != nil || len(patchBytes) == 0 {
		t.Fatalf("written = (%d, %v)", len(patchBytes), err)
	}
	var listedParts struct {
		Parts []struct {
			Path string `json:"path"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(patchBytes, &listedParts); err != nil {
		t.Fatal(err)
	}
	dropRes, err := lister.backend.DropOffs.Reserve(t.Context(), dropoff.Reservation{
		Storage:         id,
		Kind:            dropoff.Upload,
		PlanTokenDigest: tokenDigest,
		ExpiresAt:       time.Now().UTC().Add(time.Hour),
		Check:           func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lister.backend.DropOffs.Put(t.Context(), dropoff.File{Storage: id, Handle: dropRes.Handle, Name: "patch.json", Body: strings.NewReader(string(patchBytes)), Check: func(context.Context) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	for _, part := range listedParts.Parts {
		f, err := os.Open(filepath.Join(patchDir, filepath.FromSlash(part.Path)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = lister.backend.DropOffs.Put(t.Context(), dropoff.File{Storage: id, Handle: dropRes.Handle, Name: part.Path, Body: f, Check: func(context.Context) error { return nil }})
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	psum := sha256.Sum256(patchBytes)
	return dropRes.Handle, hex.EncodeToString(psum[:])
}

// TestClientPatchServiceRefusalsAndRecovery verifies that:
//  1. C13 require_full refuses a truncated read before writing any new manifest
//     version file into the inventory folder.
//  2. Group 2 write failures when applying a patch return INTERNAL without
//     writing observations or ending the drop-off, so a retry after restoring
//     folder permissions succeeds and updates the inventory.
func TestClientPatchServiceRefusalsAndRecovery(t *testing.T) {
	lister, id, tree, invID := setupClientPatchService(t)
	if err := os.WriteFile(filepath.Join(tree, "a", "three.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, base, err := lister.backend.Refresher.BeginPathRefresh(t.Context(), id, "a", true)
	if err != nil || base == nil {
		t.Fatalf("BeginPathRefresh = (%+v, %v, %v)", plan, base, err)
	}
	tokenDigest := strings.Repeat("a", 64)
	handle, patchDigest := stageClientPatchDropOff(t, lister, id, tree, base, tokenDigest)

	inUse, ok, err := lister.store.InventoryInUse(t.Context(), id)
	if err != nil || !ok || inUse.Handle == nil {
		t.Fatalf("InventoryInUse = (%+v, %v, %v)", inUse, ok, err)
	}
	invFolder := inUse.Handle.Location
	countManifestFiles := func() int {
		t.Helper()
		var n int
		_ = filepath.WalkDir(invFolder, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
				n++
			}
			return nil
		})
		return n
	}
	beforeManifests := countManifestFiles()

	// 1. C13 require_full with truncated child refuses before writing any new
	// manifest file in invFolder.
	truncatedReq := storage.ClientRefresh{
		Plan:        plan,
		RequireFull: true,
		Results: []storage.ClientPathResult{
			{
				Path: "a", Reached: true,
				Observation: &storage.ClientObservation{
					Kind: observation.KindDirectory, Coverage: observation.CoverageFull,
					Subtree: &storage.StatsRecord{Count: 3, SizeBytes: new(int64(14))}, Exclusions: &observation.Exclusions{},
				},
			},
			{
				Path: "a/sub", Reached: true,
				Observation: &storage.ClientObservation{
					Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated,
					Subtree: &storage.StatsRecord{Count: 1, SizeBytes: new(int64(6))}, Exclusions: &observation.Exclusions{},
				},
			},
		},
		Patch: &storage.ClientPatchDropOff{
			DropOffs:        lister.backend.DropOffs,
			Handle:          handle,
			ManifestSHA256:  patchDigest,
			PlanTokenDigest: tokenDigest,
		},
	}
	var state storage.PublicationState
	_, err = lister.backend.Refresher.CompletePathRefresh(t.Context(), id, "a", truncatedReq, &state)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeIncompleteCoverage {
		t.Fatalf("require_full truncated = %v, want INCOMPLETE_COVERAGE", err)
	}
	if state != storage.PublicationNotPublished {
		t.Errorf("state = %v, want PublicationNotPublished", state)
	}
	if after := countManifestFiles(); after != beforeManifests {
		t.Errorf("manifest json count = %d, want unchanged %d (C13 must precede patch write)", after, beforeManifests)
	}

	// 2. Group 2 write failure returns INTERNAL, writes no observation, and
	// keeps the drop-off usable so retrying after restoring permissions works.
	if os.Geteuid() == 0 {
		t.Skip("chmod 0500 does not block root")
	}
	// Make every directory under invFolder read-only so writing a new version fails.
	var locked []string
	_ = filepath.WalkDir(invFolder, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			locked = append(locked, path)
		}
		return nil
	})
	for i := len(locked) - 1; i >= 0; i-- {
		if err := os.Chmod(locked[i], 0o500); err != nil {
			t.Fatal(err)
		}
	}
	restore := func() {
		for _, dir := range locked {
			_ = os.Chmod(dir, 0o700)
		}
	}
	t.Cleanup(restore)

	fullReq := truncatedReq
	fullReq.RequireFull = false
	fullReq.Results[1].Observation.Coverage = observation.CoverageFull

	beforeRow, err := lister.store.GetRegisteredPath(t.Context(), id.Owner(), "a")
	if err != nil {
		t.Fatal(err)
	}

	_, err = lister.backend.Refresher.CompletePathRefresh(t.Context(), id, "a", fullReq, &state)
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInternal {
		t.Fatalf("read-only inventory folder = %v, want INTERNAL (Group 2)", err)
	}
	if state != storage.PublicationNotPublished {
		t.Errorf("state after Group 2 failure = %v, want PublicationNotPublished", state)
	}
	// Verify NO new observation was written to path "a" (still the prior inventory observation).
	row, err := lister.store.GetRegisteredPath(t.Context(), id.Owner(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if row.Observation == nil || beforeRow.Observation == nil || !row.Observation.ObservedAt.Equal(beforeRow.Observation.ObservedAt) || row.Observation.Source != beforeRow.Observation.Source {
		t.Errorf("path a observation changed after Group 2 failure: got %+v, want unchanged %+v", row.Observation, beforeRow.Observation)
	}

	// Restore permissions and retry with the SAME drop-off handle!
	restore()
	outcome, err := lister.backend.Refresher.CompletePathRefresh(t.Context(), id, "a", fullReq, &state)
	if err != nil || state != storage.PublicationPublished {
		t.Fatalf("retry after restoring permissions = (%+v, %v), state=%v", outcome, err, state)
	}
	if outcome.Result.InventoryID == nil || (extid.ID{Type: extid.Inventory, Payload: *outcome.Result.InventoryID}).String() != invID {
		t.Errorf("inventory_id = %v, want %s", outcome.Result.InventoryID, invID)
	}
}
