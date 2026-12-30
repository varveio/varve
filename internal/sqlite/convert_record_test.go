// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const convertScript = "../../scripts/migrate-v04-to-v05.py"

// TestConvertedRecordOpens converts a populated record of a 0.4 release
// candidate with the script the upgrade guide names, and opens the result.
// The fixture is an SQL dump of a record that v0.4.0-rc.2 wrote, with
// neutral paths and names.
func TestConvertedRecordOpens(t *testing.T) {
	python := pythonForScripts(t)

	dump, err := os.ReadFile("testdata/record-v0.4.0-rc.2.sql")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "varve.db")
	db := rollbackDatabase(t, source)
	execAll(t, db, string(dump))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := snapshotFiles(t, []string{source, source + "-wal", source + "-shm", source + "-journal"})

	// The folder does not exist, as in the guide's steps.
	converted := filepath.Join(t.TempDir(), "db.new", "varve.db")
	if output, err := exec.CommandContext(t.Context(), python, convertScript, source, converted).CombinedOutput(); err != nil {
		t.Fatalf("convert: %v\n%s", err, output)
	}
	requireFilesUnchanged(t, "the conversion", before)

	store, err := Open(t.Context(), converted)
	if err != nil {
		t.Fatal(err)
	}
	got := queryLines(t, store.db, convertedRows)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tag 1:lab/runs/42 owner=dana",
		"attribute 1:lab/runs/42 done b true",
		"attribute 1:lab/runs/42 lr n 0.00025",
		"attribute 1:lab/runs/42 model s v1",
		"attribute 1:lab/runs/42 seed n 7",
		"bucket 2 s3 {\"region\":\"us-east-1\",\"endpoint_url\":\"http://127.0.0.1:5566\",\"path_style\":\"true\"} - 0",
		"bucket 3 s3 {\"region\":\"eu-west-1\",\"path_style\":\"false\"} - 0",
		"bucket 4 gcs {} {\"location\":\"us-central1\",\"location_type\":\"region\"} 0",
		"path 1:lab manual directory 1 40960",
		"path 1:lab/gone manual absent - -",
		"path 1:lab/runs manual directory 1 40960",
		"path 1:lab/runs/42 manual directory 1 40960",
		"path 2: manual prefix 62 18400",
		"path 2:runs/ parent prefix 60 18390",
		"path 2:runs/00/ manual prefix 10 2890",
		"path 3: manual - - -",
		"path 4: manual - - -",
		"inventory 1 completed",
		"inventory 2 completed in use",
		"inventory 3 completed in use, analyzed",
		"class 2: STANDARD 2",
		"class 2:runs/ STANDARD 40",
		"class 2:runs/ STANDARD_IA 10",
		"class 2:runs/00/ STANDARD_IA 10",
		"profile 2:",
		"profile 2:runs/",
		"profile 2:runs/00/",
		// Over the count of the paths: the number of a removed one is not used again.
		"last path number 13",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("converted record =\n%q\nwant\n%q", got, want)
	}
	// The script leaves the comments of the schema out.
	if got, want := withoutComments(schemaOf(t, converted)), withoutComments(schemaOf(t, freshRecord(t))); !slices.Equal(got, want) {
		t.Errorf("schema =\n%q\nwant\n%q", got, want)
	}
}

// TestConvertRefusesAnOpenRecord gives the script a record that this process
// has open, as a server of the release candidate does: what that server wrote
// after the copy would be lost. Once it is closed, the record converts.
func TestConvertRefusesAnOpenRecord(t *testing.T) {
	python := pythonForScripts(t)
	dump, err := os.ReadFile("testdata/record-v0.4.0-rc.2.sql")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "varve.db")
	db := rollbackDatabase(t, source)
	execAll(t, db, string(dump))
	execAll(t, db, "PRAGMA journal_mode = WAL; UPDATE path_tags SET value = value;")
	folder := filepath.Join(t.TempDir(), "db.new")
	convert := func() (string, error) {
		output, err := exec.CommandContext(t.Context(), python, convertScript, source, filepath.Join(folder, "varve.db")).CombinedOutput()
		return string(output), err
	}

	output, err := convert()
	if err == nil || !strings.Contains(output, "another process has this record open") {
		t.Errorf("convert an open record = %v\n%s", err, output)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("destination folder: %v, want none", err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if output, err := convert(); err != nil {
		t.Errorf("convert the closed record: %v\n%s", err, output)
	}
}

// TestConvertRefusesAnEarlierRecord gives the script a record at the schema
// version of 0.3.0: it says that the record cannot be converted, and writes
// nothing.
func TestConvertRefusesAnEarlierRecord(t *testing.T) {
	python := pythonForScripts(t)
	source := seedV04Record(t, 2)
	folder := filepath.Join(t.TempDir(), "db.new")

	output, err := exec.CommandContext(t.Context(), python, convertScript, source, filepath.Join(folder, "varve.db")).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "Varve 0.3.0 or earlier wrote this record (schema version 2), and it cannot be converted") {
		t.Errorf("convert = %v\n%s", err, output)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("destination folder: %v, want none", err)
	}
}

// TestConvertRefusesMetadataTheReleaseRefuses gives the script a record with
// one description, tag or credential name in each place that the rules of this
// release refuse. It names each place and field, and writes nothing.
func TestConvertRefusesMetadataTheReleaseRefuses(t *testing.T) {
	python := pythonForScripts(t)
	dump, err := os.ReadFile("testdata/record-v0.4.0-rc.2.sql")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "varve.db")
	db := rollbackDatabase(t, source)
	execAll(t, db, string(dump))
	execAll(t, db, `
		UPDATE machines SET description = printf('%.4097c', 'x'), tags = json_object('owner', printf('%.2049c', 'x'));
		UPDATE cloud_accounts SET description = char(0xa0), tags = json_object('Owner', 'dana'), settings = json_object('aws_profile', 'a' || char(0x85) || 'b');
		UPDATE bucket_bindings SET settings = json_set(settings, '$.aws_profile', 'a' || char(0xfeff) || 'b') WHERE storage_pk = 3;
		UPDATE paths SET description = ' ' WHERE storage_pk = 1 AND path = 'lab';
		UPDATE paths SET description = ' a' || char(13, 10, 9) || 'b' || char(13) WHERE storage_pk = 1 AND path = 'lab/runs/42';
		UPDATE paths SET description = 'a' || char(13) || 'b' WHERE storage_pk = 3 AND path = '';
		UPDATE path_tags SET value = 'a' || char(0x9b) || 'b';
		INSERT INTO path_tags (storage_pk, path, key, value) VALUES
			(1, 'lab/runs/42', 'padded', printf('%.2048c', 'x') || ' '),
			(1, 'lab/runs/42', 'long', printf('%.2049c', 'x'));`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	folder := filepath.Join(t.TempDir(), "db.new")
	output, err := exec.CommandContext(t.Context(), python, convertScript, source, filepath.Join(folder, "varve.db")).CombinedOutput()
	if err == nil {
		t.Errorf("convert succeeded:\n%s", output)
	}
	const credential = " is not 1 to 128 characters without white space or a control character"
	var got []string
	for line := range strings.Lines(strings.ReplaceAll(string(output), "\r\n", "\n")) {
		if problem, found := strings.CutPrefix(line, "  - "); found {
			got = append(got, strings.TrimSuffix(problem, "\n"))
		}
	}
	want := []string{
		"machines: sandbox: description is over 4096 UTF-8 bytes",
		"machines: sandbox key='owner': value is over 2048 UTF-8 bytes",
		"cloud_accounts: lab-aws: description is empty or only white space",
		"cloud_accounts: lab-aws key='Owner': not a tag key of Varve 0.5",
		"cloud_accounts: lab-aws: aws_profile" + credential,
		"bucket_bindings: storage=prod: aws_profile" + credential,
		"paths: storage=work path='lab': description is empty or only white space",
		"paths: storage=prod path='': description holds U+000D",
		"path_tags: storage=work path='lab/runs/42' key='owner': value holds U+009B",
		"path_tags: storage=work path='lab/runs/42' key='long': value is over 2048 UTF-8 bytes",
	}
	if !slices.Equal(got, want) {
		t.Errorf("problems =\n%s\nwant\n%s\noutput:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), output)
	}
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("destination folder: %v, want none", err)
	}
}

// TestConvertNamesEachRowTheSchemaRefuses gives the script rows that a 0.4
// record takes and this schema does not. It names the table, the row and the
// rule of each, prints no traceback and leaves no output.
func TestConvertNamesEachRowTheSchemaRefuses(t *testing.T) {
	python := pythonForScripts(t)
	dump, err := os.ReadFile("testdata/record-v0.4.0-rc.2.sql")
	if err != nil {
		t.Fatal(err)
	}
	const nul = "CAST(X'610062' AS TEXT)"
	for name, test := range map[string]struct {
		change string
		want   []string
	}{
		"an ID of a machine and a storage": {
			"DROP TRIGGER machines_id_update; UPDATE machines SET machine_id = (SELECT storage_id FROM storage_resources WHERE storage_pk = 1)", []string{"storages: work: ", "already in use"},
		},
		"a NUL byte in a machine slug":        {"UPDATE machines SET name = " + nul, []string{"machines: ", "machines_slug"}},
		"an account without a display name":   {"UPDATE cloud_accounts SET name = ''", []string{"cloud_accounts: lab-aws: ", "cloud_accounts_name_nonempty"}},
		"a NUL byte in a display name":        {"UPDATE cloud_accounts SET name = " + nul, []string{"cloud_accounts: lab-aws: ", "cloud_accounts_texts_no_nul"}},
		"account settings with one key twice": {`UPDATE cloud_accounts SET settings = '{"aws_profile":"a","aws_profile":"b"}'`, []string{"cloud_accounts: lab-aws: ", "cloud_accounts_settings_object"}},
		"settings that are a list":            {"UPDATE cloud_accounts SET settings = '[]'", []string{"cloud_accounts: lab-aws: settings is not a JSON object"}},
		"an empty boot volume group":          {"UPDATE storage_resources SET boot_volume_group = '{}' WHERE storage_pk = 1", []string{"storages: work: ", "storages_boot_group_shape"}},
		"a disk at a remote address":          {"UPDATE storage_resources SET declared_locator = 'hdfs://nn/work', current_locator = 'hdfs://nn/work' WHERE storage_pk = 1", []string{"storages: work: ", "storages_file_uri_iff_machine_fs"}},
		"a NUL byte in a Bucket's slug":       {"UPDATE storage_resources SET slug = " + nul + " WHERE storage_pk = 3", []string{"storages: ", "storages_texts_no_nul"}},
		"two refused rows of one table": {
			"UPDATE storage_resources SET slug = CAST(X'6100' || CAST(storage_pk AS BLOB) AS TEXT) WHERE storage_pk > 2",
			[]string{"refuses 2 row(s)", "storages_texts_no_nul"},
		},
		"a storage without its root": {
			"PRAGMA foreign_keys = OFF; DELETE FROM paths WHERE storage_pk = 3 AND path = ''", []string{"storage_resources: storage prod (storage_pk=3) has no registration of its root"},
		},
		"a time that is none":               {"UPDATE machines SET created_at = 'yesterday'", []string{"machines: ", "machines.created_at", "unexpected timestamp format: 'yesterday'"}},
		"a time in year 0":                  {"UPDATE paths SET registered_at = '0000-05-01T00:00:00Z' WHERE path = 'lab/runs/42'", []string{"paths: storage=work path='lab/runs/42': ", "paths.registered_at", "'0000-05-01T00:00:00'"}},
		"a day that is none":                {"UPDATE cloud_accounts SET updated_at = '2026-02-30T00:00:00Z'", []string{"cloud_accounts: lab-aws: ", "cloud_accounts.updated_at"}},
		"a report's observation at no time": {"ALTER TABLE paths ADD COLUMN observation_from_report INTEGER NOT NULL DEFAULT 0; UPDATE paths SET observed_at = 'then', observation_from_report = 1 WHERE path = 'lab/runs/42'", []string{"paths: storage=work path='lab/runs/42': ", "'then'"}},
		"digests that are none":             {"PRAGMA ignore_check_constraints = ON; UPDATE inventories SET manifest_sha256 = 'zz'; UPDATE inventory_handles SET manifest_sha256 = 'zz'", []string{"inventories: ", "inventories.manifest_sha256", "unexpected SHA-256 format: 'zz'"}},
		"an inventory without its start":    {"UPDATE inventories SET observed_from = NULL WHERE inventory_pk = 1", []string{"inventories: ", "inventories_completed_has_result"}},
		"a disk at another spelling":        {"UPDATE storage_resources SET declared_locator = 'file:////srv/work', current_locator = 'file:////srv/work' WHERE storage_pk = 1", []string{"storages: work: ", "storages_file_uri_canonical"}},
		"a count below zero":                {"PRAGMA ignore_check_constraints = ON; UPDATE paths SET io_error_count = -1 WHERE path = 'lab/runs/42'", []string{"paths: storage=work path='lab/runs/42': "}},
		"a NUL byte in an attribute key":    {"UPDATE path_attributes SET key = " + nul + " WHERE key = 'seed'", []string{"path_attributes: storage=work path='lab/runs/42' key='a\\x00b': contains NUL byte"}},
	} {
		t.Run(name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "varve.db")
			db := rollbackDatabase(t, source)
			execAll(t, db, string(dump), test.change)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(t.TempDir(), "db.new")
			output, err := exec.CommandContext(t.Context(), python, convertScript, source, filepath.Join(folder, "varve.db")).CombinedOutput()
			if err == nil || strings.Contains(string(output), "Traceback") {
				t.Errorf("convert = %v\n%s", err, output)
			}
			for _, want := range test.want {
				if !strings.Contains(string(output), want) {
					t.Errorf("no %q in the output:\n%s", want, output)
				}
			}
			entries, err := os.ReadDir(folder)
			if err == nil && len(entries) > 0 || err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("destination folder holds %v, %v, want nothing", entries, err)
			}
		})
	}
}

// TestConvertKeepsTheAttributesOfAStorage converts a record of a later release
// candidate, whose storages have attributes.
func TestConvertKeepsTheAttributesOfAStorage(t *testing.T) {
	python := pythonForScripts(t)
	dump, err := os.ReadFile("testdata/record-v0.4.0-rc.2.sql")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "varve.db")
	db := rollbackDatabase(t, source)
	execAll(t, db, string(dump), `ALTER TABLE storage_resources ADD COLUMN attributes TEXT NOT NULL DEFAULT '{}'`,
		`UPDATE storage_resources SET attributes = json_object('tier', slug) WHERE storage_pk IN (1, 3)`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	converted := filepath.Join(t.TempDir(), "db.new", "varve.db")
	if output, err := exec.CommandContext(t.Context(), python, convertScript, source, converted).CombinedOutput(); err != nil {
		t.Fatalf("convert: %v\n%s", err, output)
	}
	store, err := Open(t.Context(), converted)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	got := queryLines(t, store.db, "SELECT slug || ' ' || attributes FROM storages ORDER BY slug")
	want := []string{"archive {}", "gdata {}", `prod {"tier":"prod"}`, `work {"tier":"work"}`}
	if !slices.Equal(got, want) {
		t.Errorf("attributes = %q, want %q", got, want)
	}
}

// convertedRows names what a converted record holds, one line a row. It
// leaves out the root of storage 1, whose figures are of the machine that
// made the fixture.
const convertedRows = `
SELECT 'tag ' || storage_pk || ':' || path || ' ' || key || '=' || value
FROM path_tags JOIN paths USING (path_pk)
UNION ALL
SELECT 'attribute ' || storage_pk || ':' || path || ' ' || key || ' ' || kind || ' ' || value
FROM path_attributes JOIN paths USING (path_pk)
UNION ALL
SELECT 'bucket ' || storage_pk || ' ' || protocol || ' ' || options || ' ' || coalesce(pricing_settings, '-') || ' ' || anonymous
FROM storages
WHERE kind = 'bucket'
UNION ALL
SELECT 'path ' || storage_pk || ':' || path || ' ' || registration_method || ' ' || coalesce(observed_kind, '-')
  || ' ' || coalesce(subtree_file_count, '-') || ' ' || coalesce(subtree_size_bytes, '-')
FROM paths
WHERE (storage_pk, path) <> (1, '')
UNION ALL
SELECT 'inventory ' || inventory_pk || ' ' || status || iif(location_in_use, ' in use', '') || iif(analyzed, ', analyzed', '')
FROM (
  SELECT
    i.inventory_pk,
    i.status,
    h.inventory_pk IS NOT NULL AS location_in_use,
    h.figures_manifest_sha256 IS NOT NULL
      AND h.figures_manifest_sha256 = h.manifest_sha256
      AND h.profiles_manifest_sha256 = h.manifest_sha256
      AND h.figures_registration_generation = s.registration_generation AS analyzed
  FROM inventories AS i
  JOIN storages AS s USING (storage_pk)
  LEFT JOIN inventory_selections AS h ON h.inventory_pk = i.inventory_pk
)
UNION ALL
SELECT 'class ' || storage_pk || ':' || path || ' ' || storage_class || ' ' || file_count
FROM path_storage_class_totals JOIN paths USING (path_pk)
UNION ALL
SELECT 'profile ' || storage_pk || ':' || path
FROM path_profiles JOIN paths USING (path_pk)
UNION ALL
SELECT 'last path number ' || seq
FROM sqlite_sequence
WHERE name = 'paths'`

// withoutComments removes the comment and empty lines of each statement.
func withoutComments(schema []string) []string {
	comment := regexp.MustCompile(`(?m)^ *(--.*)?\n`)
	statements := make([]string, len(schema))
	for i, statement := range schema {
		statements[i] = comment.ReplaceAllString(statement, "")
	}
	return statements
}

// pythonForScripts returns a Python that can run the repository's scripts.
// Without one the test is skipped, except in CI.
func pythonForScripts(t *testing.T) string {
	t.Helper()

	for _, name := range []string{"python3", "python"} {
		// Running it tells Python from the stub Windows can have in its place.
		if exec.CommandContext(t.Context(), name, "-c", "import sqlite3").Run() == nil {
			return name
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("no Python to run the conversion script")
	}
	t.Skip("no Python to run the conversion script")
	return ""
}
