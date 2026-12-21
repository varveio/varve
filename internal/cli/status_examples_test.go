// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestStatusProductionView(t *testing.T) {
	root := testtemp.ResolvedDir(t)
	t.Chdir(root)
	machinePath := filepath.ToSlash(root)
	if filepath.VolumeName(root) != "" {
		machinePath = "/" + machinePath
	}
	t.Setenv("VARVE_PATH_MAP", "")
	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(filepath.Join(t.TempDir(), "home")), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	var asked []url.Values
	handler := service.NewAPIHandler(backend)
	client, err := apiclient.Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/record" {
			asked = append(asked, r.URL.Query())
		}
		if r.URL.Path == "/api/v1/record/status" {
			t.Errorf("status asked %s, which is no route: the status is a view of getRecord", r.URL)
		}
		handler.ServeHTTP(w, r)
	}))
	if err != nil {
		t.Fatal(err)
	}
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return client, func() error { return nil }, nil
	}

	var added bytes.Buffer
	add := cli.New(connect, connect, &added, &added, cli.BuildInfo{}, cli.Runners{})
	if exit := cli.Run(t.Context(), add, []string{"storage", "add", root, "--no-refresh", "-o", "json"}); exit != 0 {
		t.Fatalf("storage add: exit %d: %s", exit, added.String())
	}
	var receipt struct {
		Storage apiv1.Storage `json:"storage"`
	}
	if err := json.Unmarshal(added.Bytes(), &receipt); err != nil || receipt.Storage.ID == "" {
		t.Fatalf("storage add printed %q: %v", added.String(), err)
	}
	work := receipt.Storage
	filesystem, err := work.Settings.AsFilesystemSettings()
	if err != nil || work.Kind != apiv1.StorageKindFilesystem {
		t.Fatalf("storage add did not return Filesystem settings: %v", err)
	}

	t.Run("unslugged Filesystem", func(t *testing.T) {
		machine, err := backend.Store.GetRecordMachine(t.Context())
		if err != nil || machine == nil {
			t.Fatalf("record machine = %v, error %v", machine, err)
		}

		asked = nil
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, []string{"status"}); exit != 0 || stderr.Len() != 0 || len(asked) != 1 {
			t.Fatalf("unslugged status: exit %d, stderr %q, reads %v", exit, stderr.String(), asked)
		}
		checkStatusLine(t, stdout.String(), "Here: "+machine.Name+":"+machinePath)
		checkStatusLine(t, stdout.String(), "ID: "+work.ID)
		if strings.Contains(stdout.String(), "Effective tags:") {
			t.Errorf("status printed empty Effective tags: %q", stdout.String())
		}
	})

	var edited bytes.Buffer
	edit := cli.New(connect, connect, &edited, &edited, cli.BuildInfo{}, cli.Runners{})
	if exit := cli.Run(t.Context(), edit, []string{"storage", "edit", work.ID, "--slug", "work"}); exit != 0 {
		t.Fatalf("storage edit: exit %d: %s", exit, edited.String())
	}

	t.Run("TestStatusUnmarkedLocalPlacement", func(t *testing.T) {
		path := placedIn(t, filesystem, root)

		for _, format := range []string{"json", "table"} {
			asked = nil
			var stdout, stderr bytes.Buffer
			command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
			if exit := cli.Run(t.Context(), command, []string{"status", "-o", format}); exit != 0 || stderr.Len() != 0 {
				t.Fatalf("%s status: exit %d, stderr %q", format, exit, stderr.String())
			}
			if len(asked) != 1 || asked[0].Get("view") != "status" {
				t.Fatalf("record requests %v, want one status view", asked)
			}
			var location apiv1.MachineScope
			if err := json.Unmarshal([]byte(asked[0].Get("location")), &location); err != nil ||
				location.ID != "-" || location.Path == nil || *location.Path != machinePath {
				t.Fatalf("location = %s, want the working folder of the record's own machine", asked[0].Get("location"))
			}
			if format == "json" {
				var record apiv1.Record
				if err := json.Unmarshal(stdout.Bytes(), &record); err != nil || record.Status == nil {
					t.Fatalf("status response %q: %v", stdout.String(), err)
				}
				if here := record.Status.Here; here.State != apiv1.RecordStatusHereStateExact ||
					here.Target == nil || here.Target.StorageID != work.ID || here.Target.Path != path {
					t.Errorf("here = %+v with target %+v, want the registered path %s:%s", here, here.Target, work.ID, path)
				}
			} else {
				checkStatusLine(t, stdout.String(), "Here: work:"+path)
				checkStatusLine(t, stdout.String(), "ID: "+work.ID)
			}
		}
	})
	t.Run("TestStatusNativeUnderUsesOneRecordRead", func(t *testing.T) {
		asked = nil
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, []string{"-v", "status", "--under", ".", "-o", "json"}); exit != 0 {
			t.Fatalf("status: exit %d, stderr %q", exit, stderr.String())
		}
		if len(asked) != 1 || asked[0].Get("view") != "status" {
			t.Fatalf("record requests %v, want one status view", asked)
		}

		var under apiv1.MachineScope
		if err := json.Unmarshal([]byte(asked[0].Get("under")), &under); err != nil ||
			len(asked[0]["under"]) != 1 || under.ID != filesystem.MachineID ||
			under.Path == nil || *under.Path != machinePath {
			t.Fatalf("incorrect native under: %v", asked)
		}
	})

	now := time.Now()
	store, err := recordStore(backend)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateBucket(t.Context(), storage.BucketRecord{
		ID: extid.Payload{1}, Slug: "archive", Provider: storage.BucketProviderGCS,
		Namespace: "gcs", Name: "status-archive", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	for _, seed := range [][]string{
		{"project", "--tag", "project=a"},
		{"project/reports", "--tag", "kind=report", "--description", "Reports"},
		{"other", "--tag", "project=b", "--tag", "kind=report", "--description", "Other reports"},
		{"excluded", "--tag", "project=c", "--tag", "kind=report", "--description", "Excluded"},
	} {
		args := append([]string{"register", "work:" + seed[0], "--no-refresh"}, seed[1:]...)
		var output bytes.Buffer
		command := cli.New(connect, connect, &output, &output, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, args); exit != 0 {
			t.Fatalf("register: exit %d: %s", exit, output.String())
		}
	}
	cwd, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_PATH_MAP", cwd+"=work:project/child")

	run := func(t *testing.T, args ...string) *apiv1.RecordStatus {
		t.Helper()
		asked = nil
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if exit := cli.Run(t.Context(), command, append([]string{"status", "-o", "json"}, args...)); exit != 0 || stderr.Len() != 0 {
			t.Fatalf("status %v: exit %d, stdout %q, stderr %q", args, exit, stdout.String(), stderr.String())
		}
		if len(asked) != 1 || !slices.Equal(asked[0]["view"], []string{"status"}) {
			t.Fatalf("record requests %v, want one status view", asked)
		}
		var record apiv1.Record
		if err := json.Unmarshal(stdout.Bytes(), &record); err != nil || record.Status == nil {
			t.Fatalf("status response %q: %v", stdout.String(), err)
		}
		return record.Status
	}

	t.Run("TestStatusReadsCountsInOneRoundTrip", func(t *testing.T) {
		got := run(t)
		if got.Counts.FilesystemCount != 1 || got.Counts.BucketCount != 1 || got.Counts.RegisteredPathCount != 7 || got.Conventions != nil {
			t.Fatalf("plain status: %+v", got)
		}
	})
	t.Run("TestStatusShowsAppliedScope", func(t *testing.T) {
		got := run(t, "--include", "conventions")
		if got.Here.State != apiv1.RecordStatusHereStateRegisteredAncestor ||
			got.Here.Nearest == nil || got.Here.Nearest.Target.Path != "project" ||
			got.Here.Nearest.EffectiveTags["project"].Value != "a" ||
			got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeNearest {
			t.Fatalf("automatic scope: %+v", got)
		}
	})
	t.Run("TestStatusIncludesConventions", func(t *testing.T) {
		got := run(t, "--include", "conventions")
		if !slices.Equal(asked[0]["include"], []string{"conventions"}) ||
			got.Conventions == nil || len(got.Conventions.Items) != 1 ||
			got.Conventions.Items[0].Target.Path != "project/reports" || got.Conventions.More {
			t.Fatalf("local examples: %+v", got.Conventions)
		}
	})
	t.Run("TestStatusRepeatedTagsImplyExamplesAndShowsEffectiveTagFilters", func(t *testing.T) {
		tags := []string{"project=a", "project=b", "kind=report"}
		got := run(t, "--tag", tags[0], "--tag", tags[1], "--tag", tags[2])
		if !slices.Equal(asked[0]["tag"], tags) || asked[0].Has("include") || got.Conventions == nil {
			t.Fatalf("tag request %v, conventions %+v", asked, got.Conventions)
		}
		var paths []string
		for _, item := range got.Conventions.Items {
			paths = append(paths, item.Target.Path)
		}
		slices.Sort(paths)
		if !slices.Equal(paths, []string{"other", "project/reports"}) ||
			!reflect.DeepEqual(got.Conventions.Tags, apiv1.TagFilter{"project": {"a", "b"}, "kind": {"report"}}) {
			t.Fatalf("tag-filtered examples %v, filters %+v", paths, got.Conventions.Tags)
		}
	})
	t.Run("TestStatusUnderAloneSendsExactScope", func(t *testing.T) {
		got := run(t, "--under", "work:project")
		var under apiv1.StoragePath
		if err := json.Unmarshal([]byte(asked[0].Get("under")), &under); err != nil ||
			len(asked[0]["under"]) != 1 || under.StorageID != work.ID || under.Path != "project" || asked[0].Has("tag") {
			t.Fatalf("incorrect under without tags: %v", asked)
		}
		if got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeUnder ||
			len(got.Conventions.Items) != 1 || got.Conventions.Items[0].Target.Path != "project/reports" {
			t.Fatalf("scoped examples without tags: %+v", got.Conventions)
		}
	})

	t.Run("TestStatusPlacementExamplesUnderTarget", func(t *testing.T) {
		got := run(t, "--under", "work:project", "--tag", "kind=report")
		var under apiv1.StoragePath
		if err := json.Unmarshal([]byte(asked[0].Get("under")), &under); err != nil ||
			len(asked[0]["under"]) != 1 || under.StorageID != work.ID || under.Path != "project" {
			t.Fatalf("incorrect under: %v", asked)
		}
		if got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeUnder ||
			len(got.Conventions.Items) != 1 || got.Conventions.Items[0].Target.Path != "project/reports" {
			t.Fatalf("scoped examples: %+v", got.Conventions)
		}
		got = run(t, "--under", "work:project", "--tag", "project=b")
		if got.Conventions == nil || got.Conventions.Items == nil || len(got.Conventions.Items) != 0 || got.Counts.RegisteredPathCount != 7 {
			t.Fatalf("narrowed empty examples: %+v", got)
		}
	})

	t.Run("table from the real server", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		args := []string{"status", "--under", "work:project", "--tag", "kind=report"}
		if exit := cli.Run(t.Context(), command, args); exit != 0 || stderr.Len() != 0 {
			t.Fatalf("status %v: exit %d, stderr %q", args, exit, stderr.String())
		}
		normalized := strings.Join(strings.Fields(stdout.String()), " ")
		for _, want := range []string{
			"Record contains 1 Filesystem, 1 Bucket, 7 registered paths",
			"Nearest registered path: work:project",
			"Effective tags: project=a",
			"Scope: under " + work.ID + ":project",
			"Tags: kind=report",
			work.ID + ":project/reports (under) Reports",
		} {
			if !strings.Contains(normalized, want) {
				t.Errorf("status missing %q in %q", want, normalized)
			}
		}
		wantEnding := work.ID + ":project/reports (under) Reports\n"
		if !strings.HasSuffix(stdout.String(), wantEnding) {
			t.Errorf("complete sample must end with %q: %q", wantEnding, stdout.String())
		}
	})

	t.Run("empty sample table from the real server", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		args := []string{"status", "--under", "work:project", "--tag", "project=b"}
		if exit := cli.Run(t.Context(), command, args); exit != 0 || stderr.Len() != 0 {
			t.Fatalf("status %v: exit %d, stderr %q", args, exit, stderr.String())
		}
		if !strings.HasSuffix(stdout.String(), "\nno suitable example shown\n") {
			t.Errorf("empty sample must end with the empty-sample footer: %q", stdout.String())
		}
	})

	asked = nil
	var stdout, stderr bytes.Buffer
	command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
	exit := cli.Run(t.Context(), command, []string{"status", "--under", "nowhere:atlas"})
	if exit != 1 || stdout.String() != "" || strings.Contains(stderr.String(), "not implemented") || !strings.Contains(stderr.String(), "nowhere") || len(asked) != 0 {
		t.Errorf("--under nowhere:atlas: exit %d, stdout %q, stderr %q, %d reads of the record; want exit 1 for the storage that is not there and no read sent", exit, stdout.String(), stderr.String(), len(asked))
	}
}

// placedIn is the path inside filesystem of the folder, as
// api/v1/spec/api/schemas/FilesystemSettings.md places a machine's path: after the Filesystem's path, or on a Mac's boot
// disk after the deepest firmlink whose machine path holds it (on a Mac the
// temporary folder is under /private, a firmlink, and not under the Data
// volume's mount point).
func placedIn(t *testing.T, filesystem apiv1.FilesystemSettings, folder string) string {
	t.Helper()
	depth := func(path string) int {
		return len(strings.FieldsFunc(filepath.ToSlash(path), func(r rune) bool { return r == '/' }))
	}

	placed, deepest := "", -1
	if relative, err := filepath.Rel(filesystem.Path, folder); err == nil && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		placed, deepest = filepath.ToSlash(relative), depth(filesystem.Path)
		if placed == "." {
			placed = ""
		}
	}
	if group := filesystem.BootVolumeGroup; group != nil {
		slashed := filepath.ToSlash(folder)
		for _, firmlink := range group.Firmlinks {
			rest, under := strings.CutPrefix(slashed, firmlink.MachinePath)
			if !under || (rest != "" && !strings.HasPrefix(rest, "/")) || depth(firmlink.MachinePath) <= deepest {
				continue
			}
			placed, deepest = strings.TrimPrefix(firmlink.FilesystemPath+rest, "/"), depth(firmlink.MachinePath)
		}
	}
	if deepest < 0 {
		t.Fatalf("no part of Filesystem %+v holds %s", filesystem, folder)
	}
	return placed
}

func checkStatusLine(t *testing.T, output, want string) {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if strings.Join(strings.Fields(line), " ") == want {
			return
		}
	}
	t.Errorf("status missing line %q in %q", want, output)
}
