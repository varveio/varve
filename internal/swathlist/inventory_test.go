// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/swathrun"
)

func TestInventoryFilesLayout(t *testing.T) {
	base := filepath.Join(t.TempDir(), "inventories")
	files := NewInventoryFiles(base, "bk_one", "inv_two")

	for _, path := range []struct{ got, want string }{
		{files.Folder(), filepath.Join(base, "bk_one", "inv_two")},
		{files.OwnerPath(), filepath.Join(base, "bk_one", "inv_two.owner")},
		{files.SupervisorPath(), filepath.Join(base, "bk_one", "inv_two.supervisor")},
		{files.OutputLockPath(), filepath.Join(base, "bk_one", "inv_two", ".swath", "lock")},
		{files.ReportPath(3), filepath.Join(base, "bk_one", "inv_two.3.report.json")},
		{files.LogPath(3), filepath.Join(base, "bk_one", "inv_two.3.log")},
	} {
		if path.got != path.want {
			t.Errorf("path %q, want %q", path.got, path.want)
		}
	}
}

func TestOwnershipCreateAcquireAbandon(t *testing.T) {
	workspace, err := OpenWorkspace(t.TempDir(), "inventories", "bk_one")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	files := workspace.Files("inv_two")

	created, err := workspace.CreateOwnership(files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.CreateOwnership(files); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second CreateOwnership error = %v, want fs.ErrExist", err)
	}
	if _, err := workspace.AcquireOwnership(files); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("AcquireOwnership of held locks error = %v, want ErrLockHeld", err)
	}
	requireLock(t, files.OwnerPath(), true)
	requireLock(t, files.SupervisorPath(), true)

	if err := created.Release(); err != nil {
		t.Fatal(err)
	}
	requireLock(t, files.OwnerPath(), false)
	requireLock(t, files.SupervisorPath(), false)

	// A missing owner file is recreated by an acquisition.
	if err := os.Remove(files.OwnerPath()); err != nil {
		t.Fatal(err)
	}
	acquired, err := workspace.AcquireOwnership(files)
	if err != nil {
		t.Fatalf("AcquireOwnership with a missing owner file: %v", err)
	}
	requireLock(t, files.OwnerPath(), true)

	if err := acquired.Abandon(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{files.OwnerPath(), files.SupervisorPath()} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s after Abandon: %v", path, err)
		}
	}
}

func TestStartInventoryListsWithReportAndLog(t *testing.T) {
	// Resolved: on macOS the temporary folder is reached through the /var symbolic link.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "source")
	for _, name := range []string{"a/one", "b/two"} {
		path := filepath.Join(source, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	workspace, err := OpenWorkspace(dir, "inventories", "bk_one")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	files := workspace.Files("inv_two")
	ownership, err := workspace.CreateOwnership(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.MakeFolder(files); err != nil {
		t.Fatal(err)
	}

	child, err := workspace.StartInventory(files, 1, FilesystemListing(source), thisChild(t), ownership, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := ownership.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-child.Done():
	case <-time.After(waitLimit):
		_ = child.Kill()
		t.Fatalf("listing child did not exit within %s", waitLimit)
	}
	if err := child.Stop(); err != nil {
		t.Fatalf("Stop after exit: %v", err)
	}
	if end, err := child.End(); err != nil || end.Result.Status != swath.ListCompleted || end.Result.Class != "ok" || !end.Result.Complete || end.Err != nil {
		t.Fatalf("End() = (%+v, %v), want a complete listing", end, err)
	}
	requireLock(t, files.OwnerPath(), false)

	outcome, err := ReadReport(files.ReportPath(1))
	if err != nil || outcome == nil || outcome.Class != "ok" || outcome.OutputOwned {
		t.Fatalf("ReadReport = (%+v, %v), want class ok", outcome, err)
	}
	manifest, err := ReadManifest(t.Context(), files.Folder(), ListedSource{Kind: "local"}, nil)
	if err != nil || manifest == nil {
		t.Fatalf("ReadManifest = (%+v, %v)", manifest, err)
	}
	if !manifest.OfResource || !manifest.Whole || !manifest.Complete || manifest.Unreadable != 0 || manifest.Rows == 0 || len(manifest.SHA256) != 64 || manifest.ListingFinishedAt.IsZero() || manifest.ListingStartedAt == nil {
		t.Fatalf("manifest facts = %+v", manifest)
	}
	sample, err := ReadProgress(files.Folder())
	if err != nil || sample == nil || sample.State != "done" || sample.AttemptID == "" || sample.RowsFetched == 0 || sample.AsOf.IsZero() {
		t.Fatalf("ReadProgress = (%+v, %v)", sample, err)
	}
	if _, err := os.Stat(files.LogPath(1)); err != nil {
		t.Fatalf("child log: %v", err)
	}
}

func TestReadReport(t *testing.T) {
	dir := t.TempDir()

	for _, test := range []struct {
		name    string
		content string
		want    string
	}{
		{name: "missing", want: "<nil>"},
		{name: "no outcome", content: `{"report_version":1,"outcome":{"status":"failed","exit_code":2,"resumable":false}}`, want: "<nil>"},
		{
			name:    "resumable stop",
			content: `{"outcome":{"status":"stopped","class":"terminated","exit_code":143,"resumable":true,"error":"stopped by SIGTERM"}}`,
			want:    "terminated//true/false/stopped by SIGTERM",
		},
		{
			name:    "auth failure",
			content: `{"outcome":{"status":"failed","class":"fatal","cause":"auth","exit_code":1,"resumable":true,"error":"access denied"}}`,
			want:    "fatal/auth/true/false/access denied",
		},
		{
			name:    "another process owns the output",
			content: `{"outcome":{"status":"failed","class":"fatal","exit_code":1,"resumable":false,"error":"another swath process owns this output directory (/x)","unrecorded":"another process owns the output"}}`,
			want:    "fatal//false/true/another swath process owns this output directory (/x)",
		},
		{
			name:    "a refusal that quotes the words",
			content: `{"outcome":{"status":"failed","class":"fatal","cause":"access_denied","exit_code":1,"resumable":false,"error":"denied: another swath process owns this output directory"}}`,
			want:    "fatal/access_denied/false/false/denied: another swath process owns this output directory",
		},
		{
			name:    "a stop that quotes the words",
			content: `{"outcome":{"status":"stopped","class":"terminated","exit_code":143,"resumable":true,"error":"another swath process owns this output directory"}}`,
			want:    "terminated//true/false/another swath process owns this output directory",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(test.name, " ", "-")+".json")
			if test.content != "" {
				writeFile(t, path, test.content)
			}

			outcome, err := ReadReport(path)
			if err != nil {
				t.Fatal(err)
			}
			got := "<nil>"
			if outcome != nil {
				got = strings.Join([]string{outcome.Class, outcome.Cause, strconv.FormatBool(outcome.Resumable), strconv.FormatBool(outcome.OutputOwned), outcome.Message}, "/")
			}
			if got != test.want {
				t.Fatalf("ReadReport = %q, want %q", got, test.want)
			}
		})
	}
}

func TestReadProgress(t *testing.T) {
	folder := t.TempDir()
	if sample, err := ReadProgress(folder); err != nil || sample != nil {
		t.Fatalf("ReadProgress without a file = (%+v, %v)", sample, err)
	}

	writeFile(t, filepath.Join(folder, ".swath", "progress.json"), `{"progress_version":1,"attempt_id":"a1","run_id":"r1","state":"listing","rows_fetched":40,"rows_emitted":10,"rows_retained":7,"object_bytes":123,"as_of":"2026-11-19T12:00:01.000000Z"}`)
	sample, err := ReadProgress(folder)
	if err != nil {
		t.Fatal(err)
	}
	if sample.AttemptID != "a1" || sample.State != "listing" || sample.RowsFetched != 40 || *sample.RowsRetained != 7 || *sample.ObjectBytes != 123 || !sample.AsOf.Equal(time.Date(2026, 11, 19, 12, 0, 1, 0, time.UTC)) {
		t.Fatalf("sample = %+v", sample)
	}

	writeFile(t, filepath.Join(folder, ".swath", "progress.json"), `{"progress_version":1,"attempt_id":"a1","state":"listing","rows_fetched":0,"rows_retained":0,"as_of":"2026-11-19T12:00:01.000000Z"}`)
	sample, err = ReadProgress(folder)
	if err != nil || sample.ObjectBytes != nil {
		t.Fatalf("sample without object_bytes = (%+v, %v)", sample, err)
	}
}

func TestReadManifest(t *testing.T) {
	folder := t.TempDir()
	bucket := ListedSource{Kind: "s3", Container: "b"}
	if manifest, err := ReadManifest(t.Context(), folder, bucket, nil); err != nil || manifest != nil {
		t.Fatalf("ReadManifest without a manifest = (%+v, %v)", manifest, err)
	}

	content := `{"format":"seekparquet","format_version":1,"schema_id":"swath.s3.objects.v1","key":{"column":"key","unique":true},
"parts":[{"path":"parts/a.parquet","rows":3,"bytes":10,"min_key_base64":"YQ==","max_key_base64":"Yw=="},{"path":"parts/b.parquet","rows":4,"bytes":10,"min_key_base64":"ZA==","max_key_base64":"Zw=="}],
"extensions":{"swath":{"version":1,"published_at":"2026-11-19T12:00:03.000000Z","source":{"kind":"s3","uri":"s3://b","container":"b"},"scope":{"kind":"whole"},
"coverage":{"complete":true,"stop_reason":"end_of_scope","unreadable":0,"exclusions":[],"filters":[],"listing_started_at":"2026-11-19T12:00:00.000000Z","listing_finished_at":"2026-11-19T12:00:02.000000Z"},
"collected":{"columns":[]},"committed_object_bytes":99}}}`
	writeFile(t, filepath.Join(folder, "manifest.json"), content)

	manifest, err := ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !manifest.OfResource || !manifest.Whole {
		t.Fatalf("manifest of the whole Bucket = %+v", manifest)
	}
	started := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	want := manifestFacts{complete: true, rows: 7, bytes: 99, started: &started, finished: time.Date(2026, 11, 19, 12, 0, 2, 0, time.UTC)}
	if got := factsOf(manifest); !reflect.DeepEqual(got, want) || len(manifest.SHA256) != 64 {
		t.Fatalf("manifest facts = %+v (sha %q), want %+v", got, manifest.SHA256, want)
	}
	if size := manifest.DatasetBytes; size == nil || *size != 10+10+int64(len(content)) {
		t.Fatalf("dataset bytes = %v, want both parts' bytes and the manifest's %d", size, len(content))
	}
	unsized := strings.Replace(content, `"rows":4,"bytes":10,`, `"rows":4,`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), unsized)
	if manifest, err := ReadManifest(t.Context(), folder, bucket, nil); err != nil || manifest.DatasetBytes != nil || !manifest.Complete {
		t.Fatalf("manifest with a part of no size = (%+v, %v), want no dataset size", manifest, err)
	}
	for _, bytes := range []string{"9223372036854775807", "-1"} {
		outOfRange := strings.Replace(content, `"rows":4,"bytes":10,`, `"rows":4,"bytes":`+bytes+`,`, 1)
		writeFile(t, filepath.Join(folder, "manifest.json"), outOfRange)
		if manifest, err := ReadManifest(t.Context(), folder, bucket, nil); err != nil || manifest.DatasetBytes != nil || !manifest.Complete {
			t.Fatalf("manifest with a part of %s bytes = (%+v, %v), want a complete listing with no dataset size", bytes, manifest, err)
		}
	}

	if manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "s3", Container: "other"}, nil); err != nil || manifest.OfResource || !manifest.Complete {
		t.Fatalf("manifest read for another Bucket = (%+v, %v), want not of the resource", manifest, err)
	}
	if manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "gcs", Container: "b"}, nil); err != nil || manifest.OfResource {
		t.Fatalf("manifest read for another provider = (%+v, %v), want not of the resource", manifest, err)
	}

	prefix := strings.Replace(content, `"scope":{"kind":"whole"}`, `"scope":{"kind":"prefix","prefix":"a/"}`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), prefix)
	manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil || manifest.Whole || !manifest.OfResource || !manifest.Complete {
		t.Fatalf("prefix manifest = (%+v, %v), want not whole", manifest, err)
	}

	filtered := strings.Replace(content, `"filters":[]`, `"filters":[{"filter":"include","value":"a*"}]`, 1)
	filtered = strings.Replace(filtered, `"unreadable":0`, `"unreadable":2`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), filtered)
	manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil || !manifest.Filtered || manifest.Unreadable != 2 {
		t.Fatalf("filtered manifest = (%+v, %v)", manifest, err)
	}

	// A whole scope that names a prefix contradicts itself, and a manifest
	// that omits a coverage member, or counts a negative number of
	// unreadable entries, shows no listing that covers its scope.
	contradictory := strings.Replace(content, `"scope":{"kind":"whole"}`, `"scope":{"kind":"whole","prefix":"a/"}`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), contradictory)
	manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil || manifest.Whole {
		t.Fatalf("whole manifest naming a prefix = (%+v, %v), want not whole", manifest, err)
	}
	malformed := strings.Replace(content, `"scope":{"kind":"whole"}`, `"scope":{"kind":"whole","prefix":42}`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), malformed)
	manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil || manifest == nil || manifest.Whole {
		t.Fatalf("whole manifest with a malformed prefix = (%+v, %v), want read and not whole", manifest, err)
	}
	// A member of another type than swath writes makes the metadata
	// unreadable, which reads as a manifest without it and never as an error.
	mistyped := strings.Replace(content, `"filters":[]`, `"filters":[42]`, 1)
	if mistyped == content {
		t.Fatal("the fixture manifest has no empty filters member to replace")
	}
	writeFile(t, filepath.Join(folder, "manifest.json"), mistyped)
	manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil || manifest == nil || manifest.OfResource || manifest.Whole || manifest.Complete {
		t.Fatalf("manifest with a mistyped filter = (%+v, %v), want read and showing no coverage", manifest, err)
	}

	for _, member := range []struct{ present, changed string }{
		{`"complete":true,`, ``},
		{`"stop_reason":"end_of_scope",`, ``},
		{`"unreadable":0,`, ``},
		{`"filters":[],`, ``},
		{`"unreadable":0,`, `"unreadable":-1,`},
	} {
		writeFile(t, filepath.Join(folder, "manifest.json"), strings.Replace(content, member.present, member.changed, 1))
		manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
		if err != nil || manifest.Complete || manifest.ReachedEnd {
			t.Fatalf("manifest with %s as %q = (%+v, %v), want incomplete and short of its end", member.present, member.changed, manifest, err)
		}
	}

	unknown := strings.Replace(content, `"version":1`, `"version":2`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), unknown)
	manifest, err = ReadManifest(t.Context(), folder, bucket, nil)
	if err != nil || manifest.Complete || manifest.OfResource || manifest.Whole || manifest.Rows != 7 {
		t.Fatalf("manifest of an unknown swath version = (%+v, %v), want incomplete", manifest, err)
	}
}

// TestReadManifestOfAFilesystem judges a local listing by its kind and
// root, ignoring one trailing separator, and reads a listing kept to one
// filesystem that could not read some entries as at the end of its scope,
// filtered only by the filter a Filesystem accepts.
func TestReadManifestOfAFilesystem(t *testing.T) {
	folder := t.TempDir()
	content := `{"format":"seekparquet","format_version":1,"schema_id":"swath.local.entries.v1","key":{"column":"key","unique":true},
"parts":[{"path":"parts/a.parquet","rows":3,"bytes":10,"min_key_base64":"YQ==","max_key_base64":"Yw=="}],
"extensions":{"swath":{"version":1,"published_at":"2026-11-19T12:00:03.000000Z","source":{"kind":"local","uri":"/data/work/"},"scope":{"kind":"whole"},
"coverage":{"complete":false,"stop_reason":"end_of_scope","unreadable":2,"exclusions":[],"filters":[{"filter":"one_file_system","value":null}],"listing_started_at":"2026-11-19T12:00:00.000000Z","listing_finished_at":"2026-11-19T12:00:02.000000Z"},
"collected":{"columns":[]}}}}`
	writeFile(t, filepath.Join(folder, "manifest.json"), content)

	manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "local", Root: "/data/work"}, nil)
	if err != nil || !manifest.OfResource || !manifest.Whole || manifest.Complete || !manifest.ReachedEnd || manifest.Unreadable != 2 || !manifest.Filtered || manifest.UnacceptedFilter {
		t.Fatalf("manifest of the Filesystem = (%+v, %v)", manifest, err)
	}
	if manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "local", Root: "/data/other"}, nil); err != nil || manifest.OfResource {
		t.Fatalf("manifest read for another root = (%+v, %v), want not of the resource", manifest, err)
	}

	// A manifest that names no path is of no Filesystem, the root included.
	for _, source := range []string{`"source":{"kind":"local"}`, `"source":{"kind":"local","uri":""}`} {
		writeFile(t, filepath.Join(folder, "manifest.json"), strings.Replace(content, `"source":{"kind":"local","uri":"/data/work/"}`, source, 1))
		if manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "local", Root: "/"}, nil); err != nil || manifest.OfResource {
			t.Fatalf("manifest with %s read for the root = (%+v, %v), want not of the resource", source, manifest, err)
		}
	}
	writeFile(t, filepath.Join(folder, "manifest.json"), content)

	noDirs := strings.Replace(content, `{"filter":"one_file_system","value":null}`, `{"filter":"one_file_system","value":null},{"filter":"no_dirs","value":null}`, 1)
	writeFile(t, filepath.Join(folder, "manifest.json"), noDirs)
	if manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "local", Root: "/data/work"}, nil); err != nil || !manifest.UnacceptedFilter {
		t.Fatalf("manifest filtered by no_dirs = (%+v, %v), want an unaccepted filter", manifest, err)
	}
}

type manifestFacts struct {
	complete bool
	rows     int64
	bytes    int64
	started  *time.Time
	finished time.Time
}

func factsOf(manifest *swathrun.Manifest) manifestFacts {
	facts := manifestFacts{complete: manifest.Complete, rows: manifest.Rows, started: manifest.ListingStartedAt, finished: manifest.ListingFinishedAt}
	if manifest.CommittedObjectBytes != nil {
		facts.bytes = *manifest.CommittedObjectBytes
	}
	return facts
}

func requireLock(t *testing.T, path string, want bool) {
	t.Helper()
	held, err := ProbeLock(path)
	if err != nil || held != want {
		t.Fatalf("ProbeLock(%s) = (%v, %v), want held=%v", path, held, err, want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestEvidenceThatDoesNotParseReadsAsAbsent covers a run folder whose
// evidence files are not what swath writes: each reads as no evidence and
// none is an error, so the folder's inventory can always settle.
func TestEvidenceThatDoesNotParseReadsAsAbsent(t *testing.T) {
	folder := t.TempDir()
	bucket := ListedSource{Kind: "s3", Container: "archive"}

	for _, content := range []string{`{"parts":{}}`, `{"parts":[{"rows":1}`, `not json`} {
		writeFile(t, filepath.Join(folder, manifestName), content)
		manifest, err := ReadManifest(t.Context(), folder, bucket, nil)
		if err != nil || manifest == nil || manifest.SHA256 == "" || manifest.OfResource || manifest.Whole || manifest.Complete || manifest.ReachedEnd {
			t.Fatalf("manifest %q = (%+v, %v), want read and showing nothing", content, manifest, err)
		}
	}

	if err := os.MkdirAll(filepath.Join(folder, swathWorkspace), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(folder, swathWorkspace, progressName), `{"state":`)
	if sample, err := ReadProgress(folder); err != nil || sample != nil {
		t.Fatalf("progress = (%+v, %v), want none", sample, err)
	}

	report := filepath.Join(folder, "report.json")
	writeFile(t, report, `{"outcome":[]}`)
	if outcome, err := ReadReport(report); err != nil || outcome != nil {
		t.Fatalf("report = (%+v, %v), want none", outcome, err)
	}
}

// TestManifestTimesOutsideTheRecordableYearsAreAbsent covers a finish time
// that leaves the years RFC 3339 carries once it is put in UTC: the
// manifest then shows no time its listing finished.
func TestManifestTimesOutsideTheRecordableYearsAreAbsent(t *testing.T) {
	folder := t.TempDir()
	content := `{"parts":[],"extensions":{"swath":{"version":` + strconv.Itoa(swathMetadataVersion) + `,"source":{"kind":"s3","container":"archive"},"scope":{"kind":"whole"},` +
		`"coverage":{"complete":true,"stop_reason":"end_of_scope","unreadable":0,"filters":[],"listing_started_at":"2026-11-19T12:00:00Z","listing_finished_at":"9999-12-31T23:59:59-01:00"}}}}`
	writeFile(t, filepath.Join(folder, manifestName), content)

	manifest, err := ReadManifest(t.Context(), folder, ListedSource{Kind: "s3", Container: "archive"}, nil)
	if err != nil || manifest == nil || !manifest.OfResource || !manifest.ListingFinishedAt.IsZero() || manifest.Complete {
		t.Fatalf("manifest = (%+v, %v), want of the resource with no finish time and not complete", manifest, err)
	}
}

// TestManifestCountsAFileItsEntriesShareOnce reads a manifest whose
// entries select two ranges of one file and the whole of another: its
// rows are the entries' rows, and its dataset's size counts each file
// once.
func TestManifestCountsAFileItsEntriesShareOnce(t *testing.T) {
	content := []byte(`{"parts": [
		{"path": "data/part-00000.parquet", "rows": 1, "bytes": 3000, "first_row": 0, "file_rows": 5},
		{"path": "other/part-00000.parquet", "rows": 4, "bytes": 700},
		{"path": "data/part-00000.parquet", "rows": 2, "bytes": 3000, "first_row": 3, "file_rows": 5}
	]}`)
	facts, _, err := decodeManifest(content, nil, ListedSource{Kind: "local"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if facts.Rows != 7 || facts.DatasetBytes == nil || *facts.DatasetBytes != int64(len(content))+3700 {
		t.Fatalf("rows %d, dataset bytes %v; want 7 and %d", facts.Rows, facts.DatasetBytes, len(content)+3700)
	}
}
