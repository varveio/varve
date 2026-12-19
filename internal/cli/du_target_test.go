// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

// TestMain makes this test binary a listing child when it is started as
// one, as an inventory's lister is, so that a test can take a Filesystem's
// inventory through the production backend. Every other start runs the
// tests.
func TestMain(m *testing.M) {
	if swathlist.IsChild(os.Args[1:]) {
		os.Exit(swathlist.RunChild(os.Stdin, os.Stdout, os.Stderr))
	}

	os.Exit(m.Run())
}

// TestDuTarget is du of a TARGET that is no folder to add up
// (api/v1/spec/cli/commands/du.md, the note of `kind`), through the
// production backend: a file and a symbolic link are refused whatever the
// coverage, a path that a complete listing lacks is refused, an empty
// folder counts its own blocks, and an incomplete listing gives a missing
// path a row with a warning.
func TestDuTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Filesystem on Windows waits for its lister")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	// Each temporary folder is the top of its own mount, so that it is
	// added as a Filesystem of its own and its listing is of it alone.
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	home := service.Home(filepath.Join(t.TempDir(), "home"))
	connect := func(open func(context.Context, service.Home, string) (server.Backend, func() error, error)) cli.Connect {
		return func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			backend, closeRecord, err := open(ctx, home, "test")
			if err != nil {
				return nil, nil, err
			}
			client, err := apiclient.Local(service.NewAPIHandler(backend))
			if err != nil {
				return nil, nil, errors.Join(err, closeRecord())
			}
			return client, closeRecord, nil
		}
	}
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		root := cli.New(connect(service.OpenReadBackend), connect(service.OpenBackend), &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		status := cli.Run(t.Context(), root, args)
		return status, stdout.String(), stderr.String()
	}
	must := func(t *testing.T, args ...string) string {
		t.Helper()
		status, stdout, stderr := run(args...)
		if status != 0 {
			t.Fatalf("%v exited %d: %s", args, status, stderr)
		}
		return stdout
	}
	source := regexp.MustCompile(`\AInventory as of [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} UTC · [0-9]+[smhd] ago\n\z`)
	refused := func(t *testing.T, stderr string, args ...string) {
		t.Helper()
		status, stdout, got := run(append([]string{"du"}, args...)...)
		if status != 1 || !source.MatchString(stdout) || got != stderr {
			t.Fatalf("du %v: exit %d, stdout %q, stderr %q; want exit 1, the source line alone, stderr %q", args, status, stdout, got, stderr)
		}
	}
	// refusedFile is refused for a file of a Filesystem, args[0], whose
	// space on disk, which the error gives, is the platform's: the error
	// is stderr with ON_DISK in place of the entry's allocated_bytes that
	// -o json answers, written as a size.
	refusedFile := func(t *testing.T, stderr string, args ...string) {
		t.Helper()
		_, stdout, _ := run("du", args[0], "-o", "json")
		var answer apiv1.PathUsage
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil || answer.Entry == nil || answer.Entry.AllocatedBytes == nil {
			t.Fatalf("du %s -o json: %q, %v; want an entry with allocated_bytes", args[0], stdout, err)
		}
		onDisk := fmt.Sprintf("%d B", *answer.Entry.AllocatedBytes)
		if allocated := *answer.Entry.AllocatedBytes; allocated >= 1024 {
			onDisk = fmt.Sprintf("%.1f KiB", float64(allocated)/1024)
		}
		refused(t, strings.Replace(stderr, "ON_DISK", onDisk+" on disk", 1), args...)
	}

	work := testtemp.ResolvedDir(t)
	writeDuFile(t, filepath.Join(work, "top.txt"), "direct\n")
	writeDuFile(t, filepath.Join(work, "data", "a.txt"), "seven b")
	if err := os.Mkdir(filepath.Join(work, "hollow"), 0o755); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, "top.txt", filepath.Join(work, "link"))
	must(t, "storage", "add", work, "--slug", "work")
	must(t, "inventory", "create", "work")

	t.Run("a file", func(t *testing.T) {
		refusedFile(t, "error: work:data/a.txt is a file (ON_DISK), not a folder\n  to see it in its folder: varve ls work:data\n", "work:data/a.txt")
		refusedFile(t, "error: work:top.txt is a file (ON_DISK), not a folder\n  to see it in its folder: varve ls work:\n", "work:top.txt", "--by", "class")

		status, stdout, stderr := run("du", "work:data/a.txt", "-o", "json")
		var answer apiv1.PathUsage
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("exit %d, stdout %q: %v", status, stdout, err)
		}
		if status != 1 || stderr != "" || answer.Kind == nil || *answer.Kind != apiv1.EntryKindFile ||
			answer.Entry == nil || answer.Entry.SizeBytes == nil || *answer.Entry.SizeBytes != 7 || answer.Subtree.FileCount == nil || *answer.Subtree.FileCount != 0 {
			t.Fatalf("exit %d, stderr %q, answer %s", status, stderr, stdout)
		}

		status, stdout, _ = run("du", "work:data/a.txt", "-o", "tsv")
		header := "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n"
		if status != 1 || stdout != header {
			t.Fatalf("tsv: exit %d, stdout %q", status, stdout)
		}
	})

	t.Run("a symbolic link", func(t *testing.T) {
		refused(t, "error: work:link is a symbolic link, and Varve does not follow links\n  to see it in its folder: varve ls work:\n", "work:link")
	})

	t.Run("a path not in the listing", func(t *testing.T) {
		refused(t, "error: no such path in this inventory: work:data/nothing\n  to see what is there: varve ls work:data\n", "work:data/nothing")
		refused(t, "error: no such path in this inventory: work:nothing/below\n  to see what is there: varve ls work:nothing\n", "work:nothing/below")
	})

	t.Run("an empty folder", func(t *testing.T) {
		tsv := must(t, "du", "work:hollow", "-d", "0", "-o", "tsv")
		_, row, _ := strings.Cut(tsv, "\n")
		columns := strings.Split(strings.TrimSpace(row), "\t")
		if len(columns) != 13 || columns[2] != "0" || columns[3] != "0" || columns[6] == `\N` {
			t.Fatalf("empty folder must report zero files and its directory allocation: %s", tsv)
		}
		status, stdout, stderr := run("du", "work:hollow", "-d", "0")
		if status != 0 || stderr != "" || !regexp.MustCompile(`(?m)^work:hollow +0 +[0-9.]+ (?:[KMGTPE]i)?B$`).MatchString(stdout) {
			t.Fatalf("exit %d, stdout %q, stderr %q", status, stdout, stderr)
		}
	})

	t.Run("row ages in a refreshed range", func(t *testing.T) {
		must(t, "register", "work:data", "--no-refresh")
		writeDuFile(t, filepath.Join(work, "data", "new", "b.txt"), "new file")
		var refresh apiv1.RefreshResult
		raw := must(t, "refresh", "work:data", "-o", "json")
		if err := json.Unmarshal([]byte(raw), &refresh); err != nil {
			t.Fatal(err)
		}

		read := func(target string) apiv1.PathUsage {
			t.Helper()
			raw := must(t, "du", target, "-d", "2", "-o", "json")
			var got apiv1.PathUsage
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		root, selected := read("work:"), read("work:data/new")
		check := func(label string, got *apiv1.Timestamp, want time.Time) {
			t.Helper()
			if got == nil || !got.Equal(want) {
				t.Errorf("%s observed at %v, want %v", label, got, want)
			}
		}
		listed := root.ObservedAt.Time
		if selected.RowObservedAt == nil || !selected.RowObservedAt.After(listed) {
			t.Fatalf("selected row observed at %v, want later than the listing at %v", selected.RowObservedAt, listed)
		}
		refreshed := refresh.ObservedAt.Time
		check("selected row", selected.RowObservedAt, refreshed)
		check("root", root.RowObservedAt, listed)
		check("selected listing", &selected.ObservedAt, listed)
		if len(root.Children) != 2 {
			t.Fatalf("root children = %+v", root.Children)
		}
		for _, child := range root.Children {
			switch child.DisplayName {
			case "data":
				check("refreshed child", child.ObservedAt, refreshed)
				if len(child.Children) != 1 || child.Children[0].DisplayName != "new" {
					t.Fatalf("refreshed subtree = %+v", child.Children)
				}
				check("nested child", child.Children[0].ObservedAt, refreshed)
			case "hollow":
				check("sibling", child.ObservedAt, listed)
			default:
				t.Fatalf("unexpected root child %+v", child)
			}
		}

		client, closeRecord, err := connect(service.OpenReadBackend)(t.Context(), func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = closeRecord() }()

		view := apiv1.UsageViewLargest
		response, err := client.GetUsageWithResponse(t.Context(), "work", &apiv1.GetUsageParams{View: &view})
		if err != nil || response.JSON200 == nil || response.JSON200.Largest == nil {
			t.Fatalf("Filesystem view=largest: %v %v", response, err)
		}
		var foundFile bool
		for _, entry := range *response.JSON200.Largest {
			if entry.Kind == apiv1.EntryKindFile {
				foundFile = true
				if entry.ObservedAt != nil {
					t.Errorf("largest file %q has observed_at %v, want it absent", entry.Path, entry.ObservedAt)
				}
			}
		}
		if !foundFile {
			t.Fatal("Filesystem largest view contains no file entries")
		}

		const note = " (some rows are newer)"
		for _, target := range []string{"work:", "work:data/new"} {
			table := must(t, "du", target, "-d", "2")
			lines := strings.Split(table, "\n")
			if len(lines) < 3 || !strings.HasPrefix(lines[0], "Inventory as of ") || !strings.HasSuffix(lines[0], note) || strings.Count(table, note) != 1 || !strings.Contains(lines[1], "OBSERVED") {
				t.Errorf("%s must say once, on the source line, that some rows are newer, and show OBSERVED:\n%s", target, table)
			}
		}
		if table := must(t, "du", "work:", "-d", "2"); !regexp.MustCompile(`(?m)^data/new +1 `).MatchString(table) {
			t.Errorf("a row two levels down must print its path relative to TARGET:\n%s", table)
		}
		if table := must(t, "du", "work:", "-d", "0"); strings.Contains(table, note) || strings.Contains(table, "OBSERVED") {
			t.Errorf("hidden refreshed rows dated the table:\n%s", table)
		}
		if tsv := must(t, "du", "work:data/new", "-d", "0", "-o", "tsv"); !strings.Contains(tsv, "\t"+refreshed.UTC().Format("2006-01-02T15:04:05.000000000Z")+"\t") {
			t.Errorf("selected TSV row must report its refresh time %v:\n%s", refreshed, tsv)
		}
	})

	stdout := must(t, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "-o", "json")
	var added apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(stdout), &added); err != nil {
		t.Fatal(err)
	}
	bucketID, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: bucketID}
	fixture, err := filepath.Abs("../service/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), home, bucket, fixture); err != nil {
		t.Fatal(err)
	}
	usage := func(t *testing.T, args ...string) (int, string, apiv1.PathUsage) {
		t.Helper()
		status, stdout, stderr := run(append([]string{"du", "-o", "json"}, args...)...)
		var answer apiv1.PathUsage
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("du %v -o json: exit %d, stdout %q: %v", args, status, stdout, err)
		}
		return status, stderr, answer
	}

	t.Run("a key prefix no key begins with", func(t *testing.T) {
		refused(t, "error: no such path in this inventory: archive:nothing/\n  to see what is there: varve ls archive:\n", "archive:nothing/")
		refused(t, "error: no such path in this inventory: archive:ia/nothing/\n  to see what is there: varve ls archive:ia/\n", "archive:ia/nothing/")

		status, stdout, stderr := run("du", "archive:ia/", "-d", "0")
		if status != 0 || !regexp.MustCompile(`(?m)^archive:ia/ +5 +324\.8 KiB +`).MatchString(stdout) {
			t.Fatalf("a key prefix: exit %d, stdout %q, stderr %q", status, stdout, stderr)
		}
	})

	// A Bucket path without a final slash names the one object with that
	// key (docs/concepts/targets.md): du looks it up and adds nothing up.
	t.Run("a Bucket object", func(t *testing.T) {
		refused(t, "error: archive:top.txt is a file (2.0 KiB), not a folder\n  to see it in its folder: varve ls archive:\n", "archive:top.txt")
		refused(t, "error: archive:ia/exact is a file (128.0 KiB), not a folder\n  to see it in its folder: varve ls archive:ia/\n", "archive:ia/exact")
		refused(t, "error: archive:top.txt is a file (2.0 KiB), not a folder\n  to see it in its folder: varve ls archive:\n", "archive:top.txt", "--by", "class")

		status, stderr, answer := usage(t, "archive:top.txt")
		if answer.Kind == nil || *answer.Kind != apiv1.EntryKindObject {
			got := "<nil>"
			if answer.Kind != nil {
				got = string(*answer.Kind)
			}
			t.Fatalf("Bucket object kind = %q, want %q", got, apiv1.EntryKindObject)
		}
		if status != 1 || stderr != "" ||
			answer.Entry == nil || answer.Entry.SizeBytes == nil || *answer.Entry.SizeBytes != 2000 || answer.Entry.AllocatedBytes != nil ||
			answer.Coverage != apiv1.CoverageFull || answer.Subtree.FileCount == nil || *answer.Subtree.FileCount != 0 || len(answer.Classes) != 1 ||
			answer.Classes[0].StorageClass == nil || *answer.Classes[0].StorageClass != "STANDARD" ||
			answer.Classes[0].Subtree.FileCount == nil || *answer.Classes[0].Subtree.FileCount != 1 || answer.Classes[0].Subtree.SizeBytes == nil || *answer.Classes[0].Subtree.SizeBytes != 2000 {
			t.Fatalf("-o json: exit %d, stderr %q, answer %+v", status, stderr, answer)
		}

		status, stdout, _ := run("du", "archive:top.txt", "-o", "tsv")
		header := "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n"
		if status != 1 || stdout != header {
			t.Fatalf("-o tsv: exit %d, stdout %q", status, stdout)
		}

		client, closeRecord, err := connect(service.OpenReadBackend)(t.Context(), func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = closeRecord() }()
		path, view := "top.txt", apiv1.UsageViewLargest
		response, err := client.GetUsageWithResponse(t.Context(), bucket.String(), &apiv1.GetUsageParams{Path: &path, Depth: new(0), View: &view})
		if err != nil || response.JSON200 == nil || response.JSON200.Largest == nil || len(*response.JSON200.Largest) != 0 ||
			response.JSON200.Kind == nil || *response.JSON200.Kind != apiv1.EntryKindObject {
			t.Fatalf("view=largest: %v %s", err, response.Body)
		}
	})

	t.Run("a Bucket key not in the listing", func(t *testing.T) {
		refused(t, "error: no such path in this inventory: archive:missing\n  to see what is there: varve ls archive:\n", "archive:missing")
		refused(t, "error: no such path in this inventory: archive:ia/missing\n  to see what is there: varve ls archive:ia/\n", "archive:ia/missing")

		status, stderr, answer := usage(t, "archive:missing")
		if status != 1 || stderr != "" || answer.Kind != nil || answer.Entry != nil || answer.Coverage != apiv1.CoverageFull || answer.Subtree.FileCount == nil || *answer.Subtree.FileCount != 0 {
			t.Fatalf("-o json: exit %d, stderr %q, answer %+v", status, stderr, answer)
		}
	})

	// Keys begin with ia/ and keep/, and an object is at keep/, but no
	// object has the key ia or keep: typed without the slash, each is its
	// folder (api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash).
	t.Run("a Bucket key whose folder is in the listing", func(t *testing.T) {
		status, stdout, stderr := run("du", "archive:ia", "-d", "0")
		if status != 0 || !regexp.MustCompile(`(?m)^archive:ia/ +5 +324\.8 KiB +`).MatchString(stdout) {
			t.Fatalf("du archive:ia: exit %d, stdout %q, stderr %q", status, stdout, stderr)
		}
		for _, path := range []string{"ia", "keep"} {
			status, stderr, answer := usage(t, "archive:"+path)
			if status != 0 || stderr != "" || answer.Path != path+"/" || answer.Kind == nil || *answer.Kind != apiv1.EntryKindPrefix {
				t.Errorf("du archive:%s -o json: exit %d, stderr %q, answer %+v; want the prefix %s/", path, status, stderr, answer, path)
			}
		}
	})

	t.Run("a Bucket key not in an incomplete listing", func(t *testing.T) {
		// The record keeps one inventory of a location and a manifest: the
		// truncated one is of a copy.
		copied := testtemp.ResolvedDir(t)
		if err := os.CopyFS(copied, os.DirFS(fixture)); err != nil {
			t.Fatal(err)
		}
		if err := useFixtureCoverage(t.Context(), home, bucket, copied, storage.InventoryCoverageTruncated); err != nil {
			t.Fatal(err)
		}

		status, stdout, stderr := run("du", "archive:missing", "-d", "0")
		wantErr := "warning: the listing is not complete\n" +
			"warning: archive:missing is not in this inventory, which is incomplete: it may be missing, or in what the listing left out\n"
		// The notes of a Bucket's cost follow the two warnings.
		if status != 0 || !strings.HasPrefix(stderr, wantErr) || !regexp.MustCompile(`(?m)^archive:missing +≥0 +≥0 B +`).MatchString(stdout) {
			t.Fatalf("exit %d, stdout %q, stderr %q", status, stdout, stderr)
		}

		refused(t, "error: archive:top.txt is a file (2.0 KiB), not a folder\n  to see it in its folder: varve ls archive:\n", "archive:top.txt")
	})

	t.Run("an incomplete listing", func(t *testing.T) {
		partial := testtemp.ResolvedDir(t)
		writeDuFile(t, filepath.Join(partial, "a.txt"), "a")
		closed := filepath.Join(partial, "closed")
		if err := os.Mkdir(closed, 0o755); err != nil {
			t.Fatal(err)
		}
		writeDuFile(t, filepath.Join(closed, "b.txt"), "b")
		testtemp.Unreadable(t, closed)
		must(t, "storage", "add", partial, "--slug", "partial")
		must(t, "inventory", "create", "partial")

		status, stdout, stderr := run("du", "partial:closed/b.txt", "-d", "0")
		wantErr := "note: 1 entry could not be read in this inventory\n" +
			"warning: partial:closed/b.txt is not in this inventory, which is incomplete: it may be missing, or in what the listing left out\n"
		if status != 0 || stderr != wantErr || !regexp.MustCompile(`(?m)^partial:closed/b\.txt +0 +0 B$`).MatchString(stdout) {
			t.Fatalf("exit %d, stdout %q, stderr %q", status, stdout, stderr)
		}

		status, _, stderr = run("du", "partial:closed/b.txt", "--by", "class")
		if status != 0 || stderr != wantErr {
			t.Fatalf("--by class: exit %d, stderr %q", status, stderr)
		}

		status, stdout, _ = run("du", "partial:closed/b.txt", "--by", "class", "-o", "tsv")
		header := "storage_class\tfile_count\tsize_bytes\tmonthly_usd\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\n"
		if status != 0 || stdout != header {
			t.Fatalf("--by class -o tsv: exit %d, stdout %q", status, stdout)
		}

		status, stdout, _ = run("du", "partial:closed/b.txt", "--by", "class", "-o", "tsv", "--no-header")
		if status != 0 || stdout != "" {
			t.Fatalf("--by class -o tsv --no-header: exit %d, stdout %q", status, stdout)
		}

		refusedFile(t, "error: partial:a.txt is a file (ON_DISK), not a folder\n  to see it in its folder: varve ls partial:\n", "partial:a.txt")
	})
}

func writeDuFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
