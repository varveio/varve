// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

func listTreeForPatch(t *testing.T, tree string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "listing")
	res, err := swath.List(t.Context(), swath.ListOptions{
		Source:        tree,
		Output:        out,
		OneFileSystem: true,
		Metadata:      "stat",
		Stdout:        io.Discard,
		Stderr:        io.Discard,
	})
	if err != nil || res.Status != swath.ListCompleted {
		t.Fatalf("swath.List = (%+v, %v)", res, err)
	}
	return out
}

func addClientTreeStorage(t *testing.T, record pushRecord, slug, tree string) {
	t.Helper()
	machine, err := record.client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"slug": "`+slug+`-host"}`))
	if err != nil || machine.JSON201 == nil {
		t.Fatalf("addMachine = %v %v", err, machine)
	}
	record.add(t, `{"slug": "`+slug+`", "filesystem": {"path": "`+filepath.ToSlash(tree)+`", "machine_id": "`+machine.JSON201.Machine.ID+`"}}`)
}

// TestReserveDropOffWithPlanTokenRefusals verifies R1 through R5 in contract
// order when reserving a drop-off for a refresh patch, and that a successful
// reservation answers origin null and the plan's expires_at.
func TestReserveDropOffWithPlanTokenRefusals(t *testing.T) {
	record := newPushRecord(t)
	tree := t.TempDir()
	addClientTreeStorage(t, record, "remote", tree)
	record.register(t, "remote", "a")

	// Seed a real refreshable inventory on remote so beginPathRefresh can offer
	// an inventory_base.
	if err := os.MkdirAll(filepath.Join(tree, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "a", "one.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed := listTreeForPatch(t, tree)
	origin := apiv1.DropOffOriginClient
	res, err := record.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindServerFolder, Origin: &origin})
	if err != nil || res.JSON201 == nil {
		t.Fatalf("reserve listing = %v %v", err, res)
	}
	if err := os.CopyFS(*res.JSON201.PutAt, os.DirFS(listed)); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(listed, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	msum := sha256.Sum256(manifestBytes)
	mdigest := storage.ManifestDigest(hex.EncodeToString(msum[:]))
	commitRes, err := record.client.CommitInventoryWithResponse(t.Context(), "remote", apiv1.CommitInventoryRequest{Handle: &res.JSON201.Handle, ManifestDigest: &mdigest})
	if err != nil || commitRes.JSON201 == nil {
		t.Fatalf("commitInventory = %v %v", err, commitRes)
	}
	waitInUse(t, record.client, commitRes.JSON201.Inventory.ID)

	clock := &setClock{}
	clock.set(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	reads := listingread.New(record.backend.Store.(*sqlite.Store), listingread.Options{})
	t.Cleanup(func() { _ = reads.Close() })
	record.backend.Refresher = storage.NewRefresher(record.backend.Store.(*sqlite.Store), reads.Resolver("test"), record.backend.Service, clock.now)
	served, other := record.bound(t, server.HandlerLimits{})

	withBase := served.begin(t, "remote", "a")
	if withBase.InventoryBase == nil {
		t.Fatal("expected inventory_base on plan")
	}
	noBaseFlag := false
	noBaseResp, err := served.client.BeginPathRefreshWithResponse(t.Context(), "remote", &apiv1.BeginPathRefreshParams{Path: "a", IncludeInventoryBase: &noBaseFlag})
	if err != nil || noBaseResp.JSON200 == nil || noBaseResp.JSON200.InventoryBase != nil {
		t.Fatalf("begin without base = %v %v", err, noBaseResp)
	}
	noBase := *noBaseResp.JSON200

	otherPlan := other.begin(t, "remote", "a")

	// R1: both or neither of origin and plan_token.
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "plan_token" {
		t.Errorf("neither origin nor plan_token = %s %v, want INVALID_REQUEST plan_token", code, details)
	}
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, Origin: &origin, PlanToken: &withBase.PlanToken})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "plan_token" {
		t.Errorf("both origin and plan_token = %s %v, want INVALID_REQUEST plan_token", code, details)
	}

	// R2: malformed token -> INVALID_REQUEST; unknown handler -> plan_unknown;
	// another storage -> INVALID_REQUEST plan_token.
	badToken := "not-a-token"
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &badToken})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "plan_token" {
		t.Errorf("malformed plan_token = %s %v, want INVALID_REQUEST plan_token", code, details)
	}
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &otherPlan.PlanToken})
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_unknown" {
		t.Errorf("other handler plan_token = %s %v, want PATH_REFRESH_CONFLICT plan_unknown", code, details)
	}
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "work", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &withBase.PlanToken})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "plan_token" {
		t.Errorf("other storage plan_token = %s %v, want INVALID_REQUEST plan_token", code, details)
	}

	// R4: plan without inventory_base -> no_inventory_base.
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &noBase.PlanToken})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "plan_token" || details["reason"] != "no_inventory_base" {
		t.Errorf("no_inventory_base = %s %v, want INVALID_REQUEST plan_token no_inventory_base", code, details)
	}

	// R5: server_folder not offered for a patch -> kind_not_offered.
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindServerFolder, PlanToken: &withBase.PlanToken})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "kind" || details["reason"] != "kind_not_offered" {
		t.Errorf("server_folder patch = %s %v, want INVALID_REQUEST kind kind_not_offered", code, details)
	}

	// Success: origin is null, expires_at matches plan's expires_at.
	okRes, err := served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &withBase.PlanToken})
	if err != nil || okRes.JSON201 == nil {
		t.Fatalf("reserve upload for patch = %v %v", err, okRes)
	}
	if okRes.JSON201.Origin != nil {
		t.Errorf("origin = %v, want nil", *okRes.JSON201.Origin)
	}
	if !okRes.JSON201.ExpiresAt.Time.Equal(withBase.ExpiresAt.Time) {
		t.Errorf("expires_at = %v, want %v", okRes.JSON201.ExpiresAt.Time, withBase.ExpiresAt.Time)
	}

	// K1: commitInventory refuses a plan drop-off handle as handle_not_valid.
	_, err = served.client.CommitInventoryWithResponse(t.Context(), "remote", apiv1.CommitInventoryRequest{Handle: &okRes.JSON201.Handle, ManifestDigest: &mdigest})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "handle" || details["reason"] != "handle_not_valid" {
		t.Errorf("commitInventory with plan handle = %s %v, want INVALID_REQUEST handle handle_not_valid", code, details)
	}

	// R3: used plan -> plan_used; expired plan -> expired.
	usedPlan := served.begin(t, "remote", "a")
	if _, err := served.client.CompletePathRefreshWithResponse(t.Context(), "remote", &apiv1.CompletePathRefreshParams{Path: "a"}, apiv1.CompletePathRefreshRequest{PlanToken: usedPlan.PlanToken, Paths: usedPlan.Paths, Results: []apiv1.PathReadResult{}}); err != nil {
		t.Fatal(err)
	}
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &usedPlan.PlanToken})
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
		t.Errorf("used plan reserve = %s %v, want PATH_REFRESH_CONFLICT plan_used", code, details)
	}

	clock.set(withBase.ExpiresAt.Time)
	_, err = served.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, PlanToken: &withBase.PlanToken})
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "expired" {
		t.Errorf("expired plan reserve = %s %v, want PATH_REFRESH_CONFLICT expired", code, details)
	}
}

// waitInUse waits until the commit of the inventory id has ended, and requires it
// in use.
func waitInUse(t *testing.T, client *apiv1.ClientWithResponses, id string) {
	t.Helper()
	swathtest.Poll(t, "inventory "+id, func() bool {
		answer, err := client.GetInventoryWithResponse(t.Context(), id, nil)
		if err != nil || answer.JSON200 == nil {
			t.Fatalf("getInventory = %v %v", answer, err)
		}
		inventory := answer.JSON200
		if inventory.Status == apiv1.InventoryStatusRunning {
			return false
		}
		if !inventory.InUse {
			t.Fatalf("the inventory ended as %+v, want it in use", inventory)
		}
		return true
	})
}

// TestCompletePathRefreshPatchDropOff exercises the full 4-step drop-off
// patch sequence (begin -> reserve -> upload -> complete), C1/C5/C14/C17
// refusals keeping the drop-off usable until completion succeeds, and replay
// returning plan_used.
func TestCompletePathRefreshPatchDropOff(t *testing.T) {
	record := newPushRecord(t)
	tree := t.TempDir()
	addClientTreeStorage(t, record, "remote", tree)
	record.register(t, "remote", "a")

	if err := os.MkdirAll(filepath.Join(tree, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "a", "one.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed := listTreeForPatch(t, tree)
	origin := apiv1.DropOffOriginClient
	res, err := record.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindServerFolder, Origin: &origin})
	if err != nil || res.JSON201 == nil {
		t.Fatalf("reserve listing = %v %v", err, res)
	}
	if err := os.CopyFS(*res.JSON201.PutAt, os.DirFS(listed)); err != nil {
		t.Fatal(err)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(listed, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	msum := sha256.Sum256(manifestBytes)
	mdigest := storage.ManifestDigest(hex.EncodeToString(msum[:]))
	commitRes, err := record.client.CommitInventoryWithResponse(t.Context(), "remote", apiv1.CommitInventoryRequest{Handle: &res.JSON201.Handle, ManifestDigest: &mdigest})
	if err != nil || commitRes.JSON201 == nil {
		t.Fatalf("commitInventory = %v %v", err, commitRes)
	}
	invID := commitRes.JSON201.Inventory.ID
	waitInUse(t, record.client, invID)

	// Add a new file in a/ and generate a real patch via ArmPatch.
	if err := os.WriteFile(filepath.Join(tree, "a", "two.txt"), []byte("world!"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := record.begin(t, "remote", "a")
	if plan.InventoryBase == nil {
		t.Fatal("expected inventory_base")
	}

	patchDir := t.TempDir()
	bound, err := localfs.NewSource("test").Bind(storage.FormatFilesystemLocator(tree))
	if err != nil {
		t.Fatal(err)
	}
	written, err := listingread.ArmPatch(bound, "a", plan.InventoryBase.Manifest, plan.InventoryBase.BaseListsFolder, storage.CaptureWhole, patchDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := observation.ObserveMany(t.Context(), bound, observation.Target{Path: "a"}, []string{"a"}, observation.Limits{}); err != nil {
		t.Fatal(err)
	}
	patchBytes, err := written()
	if err != nil || len(patchBytes) == 0 {
		t.Fatalf("written patch = (%d bytes, %v)", len(patchBytes), err)
	}
	var listedParts struct {
		Parts []struct {
			Path string `json:"path"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(patchBytes, &listedParts); err != nil || len(listedParts.Parts) == 0 {
		t.Fatalf("unmarshal patch parts = %v, len=%d", err, len(listedParts.Parts))
	}
	psum := sha256.Sum256(patchBytes)
	patchDigest := storage.ManifestDigest(hex.EncodeToString(psum[:]))

	// Reserve a patch drop-off bound to plan.
	dropRes, err := record.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{
		Kind:      apiv1.DropOffKindUpload,
		PlanToken: &plan.PlanToken,
	})
	if err != nil || dropRes.JSON201 == nil {
		t.Fatalf("reserveDropOff = %v %v", err, dropRes)
	}
	handle := dropRes.JSON201.Handle
	results := []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(2, 11)}}
	publishRemote := func(body apiv1.CompletePathRefreshRequest) (*apiv1.CompletePathRefreshResponse, error) {
		return record.client.CompletePathRefreshWithResponse(t.Context(), "remote", &apiv1.CompletePathRefreshParams{Path: "a"}, body)
	}

	// C1: handle without patch_manifest_digest, and reverse.
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "patch_manifest_digest" {
		t.Errorf("handle alone = %s %v, want INVALID_REQUEST patch_manifest_digest", code, details)
	}
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, PatchManifestDigest: &patchDigest})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "handle" {
		t.Errorf("digest alone = %s %v, want INVALID_REQUEST handle", code, details)
	}

	// C5: listing handle refused as handle_not_valid.
	listingDrop, err := record.client.ReserveDropOffWithResponse(t.Context(), "remote", apiv1.ReserveDropOffRequest{Kind: apiv1.DropOffKindUpload, Origin: &origin})
	if err != nil || listingDrop.JSON201 == nil {
		t.Fatal(err)
	}
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &listingDrop.JSON201.Handle, PatchManifestDigest: &patchDigest})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "handle" || details["reason"] != "handle_not_valid" {
		t.Errorf("listing handle = %s %v, want INVALID_REQUEST handle handle_not_valid", code, details)
	}

	// C14: patch.json not uploaded yet -> not_a_patch; drop-off stays open.
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle, PatchManifestDigest: &patchDigest})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "handle" || details["reason"] != "not_a_patch" {
		t.Errorf("missing patch.json = %s %v, want INVALID_REQUEST handle not_a_patch", code, details)
	}

	// Upload patch.json (and an extra ignored file per decision (f)), then
	// complete BEFORE uploading parts -> C17 part_missing; drop-off stays open!
	put := func(name string, data []byte) {
		t.Helper()
		resp, err := record.client.UploadDropOffFileWithBodyWithResponse(t.Context(), "remote", handle, &apiv1.UploadDropOffFileParams{Name: name}, "application/octet-stream", bytes.NewReader(data))
		if err != nil || resp.JSON200 == nil {
			t.Fatalf("upload %s = %v %v", name, err, resp)
		}
	}
	put("patch.json", patchBytes)
	put("extra-ignored.txt", []byte("ignored"))

	// C14: wrong patch_manifest_digest -> digest_mismatch.
	wrongDigest := storage.ManifestDigest(strings.Repeat("0", 64))
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle, PatchManifestDigest: &wrongDigest})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "handle" || details["reason"] != "digest_mismatch" {
		t.Errorf("wrong digest = %s %v, want INVALID_REQUEST handle digest_mismatch", code, details)
	}

	// C17: part missing before parts uploaded.
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle, PatchManifestDigest: &patchDigest})
	if code, details := failure(t, err); code != "INVALID_REQUEST" || details["field"] != "handle" || details["reason"] != "part_missing" || details["part"] != listedParts.Parts[0].Path {
		t.Errorf("missing part = %s %v, want INVALID_REQUEST handle part_missing %s", code, details, listedParts.Parts[0].Path)
	}

	// Upload the parts, then complete with the SAME handle!
	for _, part := range listedParts.Parts {
		data, err := os.ReadFile(filepath.Join(patchDir, filepath.FromSlash(part.Path)))
		if err != nil {
			t.Fatal(err)
		}
		put(part.Path, data)
	}

	completed, err := publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle, PatchManifestDigest: &patchDigest})
	if err != nil || completed.JSON200 == nil {
		t.Fatalf("completePathRefresh with patch = %v %v", err, completed)
	}
	if completed.JSON200.InventoryID == nil || *completed.JSON200.InventoryID != invID {
		t.Errorf("inventory_id = %v, want %s", completed.JSON200.InventoryID, invID)
	}

	// Verify the updated inventory lists two.txt!
	entries, err := record.client.ListEntriesWithResponse(t.Context(), "remote", &apiv1.ListEntriesParams{Path: new("a")})
	if err != nil || entries.JSON200 == nil {
		t.Fatalf("listEntries a = %v %v", err, entries)
	}
	foundTwo := false
	for _, item := range entries.JSON200.Items {
		if item.DisplayName == "two.txt" {
			foundTwo = true
		}
	}
	if !foundTwo {
		t.Errorf("listEntries after patch did not include two.txt: %+v", entries.JSON200.Items)
	}

	// Replay with the same plan is PATH_REFRESH_CONFLICT (plan_used).
	_, err = publishRemote(apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle, PatchManifestDigest: &patchDigest})
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
		t.Errorf("replay after success = %s %v, want PATH_REFRESH_CONFLICT plan_used", code, details)
	}

	// C3 on a restarted handler is plan_unknown.
	restarted := httptest.NewServer(responsecheck.Handler(t, server.NewHandler(record.backend)))
	t.Cleanup(restarted.Close)
	client2, err := apiclient.Remote(restarted.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client2.CompletePathRefreshWithResponse(t.Context(), "remote", &apiv1.CompletePathRefreshParams{Path: "a"}, apiv1.CompletePathRefreshRequest{
		PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results, Handle: &handle, PatchManifestDigest: &patchDigest,
	})
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_unknown" {
		t.Errorf("restarted handler = %s %v, want PATH_REFRESH_CONFLICT plan_unknown", code, details)
	}
}
