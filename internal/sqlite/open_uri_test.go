// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordConnectorDriveAndUNCPaths(t *testing.T) {
	for _, test := range []struct {
		name      string
		native    string
		sqliteURI string
	}{
		{
			name:      "drive",
			native:    `C:\record folder\varve #1.db`,
			sqliteURI: "file:///C:/record%20folder/varve%20%231.db",
		},
		{
			name:      "UNC",
			native:    `\\server\share\record folder\varve #1.db`,
			sqliteURI: "file:////server/share/record%20folder/varve%20%231.db",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkReadRecordDSN(t, windowsRecordPath, test.native, test.sqliteURI)
		})
	}

	dsn := readDataSourceName(filepath.Join(t.TempDir(), "varve.db"))
	_, rawQuery, _ := strings.Cut(dsn, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("mode") != "ro" || len(query["_pragma"]) != 2 {
		t.Errorf("SQLite read options = %v, want read-only mode and both pragmas", query)
	}
}

func TestRecordConnectorPOSIXDriveLikePath(t *testing.T) {
	checkReadRecordDSN(t, posixRecordPath, "/C:/record folder/varve #1.db", "file:///C:/record%20folder/varve%20%231.db")
}

func checkReadRecordDSN(t *testing.T, flavor recordPathFlavor, path, wantURI string) {
	t.Helper()
	dsn := flavor.readDataSourceName(path)
	filename, _, _ := strings.Cut(dsn, "?")
	if filename != wantURI {
		t.Errorf("SQLite URI = %q, want %q", filename, wantURI)
	}

	connector, err := newRecordConnector(dsn, flavor)
	if err != nil {
		t.Fatal(err)
	}
	if connector.path != path {
		t.Errorf("connector path for %q = %q, want %q", dsn, connector.path, path)
	}
}

func TestRecordConnectorRejectsEscapedDriveSeparator(t *testing.T) {
	connector, err := newRecordConnector("file:///C:/record%2Ffolder/varve.db?mode=ro", windowsRecordPath)
	if err == nil {
		t.Errorf("connector accepted an escaped drive-path separator as %q", connector.path)
	}
}
