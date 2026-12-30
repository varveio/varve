// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// TestTheSchemaRefusesMetadataTheServiceRefuses writes, straight into the
// database, text, tags and attributes that a request is refused for, and
// changes of what a registration names, and finds each refused by the rule it
// breaks.
func TestTheSchemaRefusesMetadataTheServiceRefuses(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	registerTestPath(t, store, id, "runs", storage.RegisterPathInput{
		Tags:       map[string]string{"team": "nlp"},
		Attributes: map[string]storage.AttributeValue{"owner": "ana", "labels": []string{"gold", "silver"}},
	}, inventoryTestTime)
	registerTestPath(t, store, id, "other", storage.RegisterPathInput{}, inventoryTestTime)

	// before NUL after, as text.
	const nul = "CAST(X'6265666F7265006166746572' AS TEXT)"
	long := func(length int) string { return "'" + strings.Repeat("v", length) + "'" }
	path := func(columns string) string {
		return "INSERT INTO paths (storage_pk, registered_at, updated_at, path" + columns
	}
	tag := func(key, value string) string {
		return "INSERT INTO path_tags (path_pk, key, value) SELECT path_pk, " + key + ", " + value + " FROM paths WHERE path = 'runs'"
	}
	attribute := func(key, kind, value, num string) string {
		return "INSERT INTO path_attributes (path_pk, key, kind, value, numeric_value) SELECT path_pk, " + key + ", '" + kind + "', " + value + ", " + num + " FROM paths WHERE path = 'runs'"
	}

	for _, statement := range []string{
		tag("'long'", long(storage.MaxTagValueBytes)),
		tag("'lines'", "'a' || char(10, 9, 32, 160) || '\\-b'"),
		"UPDATE paths SET description = " + long(storage.MaxDescriptionBytes),
		attribute("'long'", "s", long(storage.MaxAttributeStringBytes), "NULL"),
		attribute("'empty'", "s", "''", "NULL"),
		attribute("'labels'", "m", "'bronze'", "NULL"),
		attribute("'largest'", "n", "'1.7976931348623157e308'", "1.7976931348623157e308"),
		"UPDATE path_attributes SET value = 'bob' WHERE key = 'owner'",
		"UPDATE path_attributes SET key = 'marks' WHERE key = 'labels'",
	} {
		if err := acceptedThenUndone(t.Context(), store, statement); err != nil {
			t.Errorf("%.120s = %v, want it written", statement, err)
		}
	}

	for _, write := range []struct {
		name      string
		statement string
		rule      string
	}{
		{"NUL in a path", path(") SELECT storage_pk, 0, 0, " + nul + " FROM storages"), "paths_path"},
		{"NUL in a description", "UPDATE paths SET description = " + nul, "paths_description"},
		{"an escape in a description", "UPDATE paths SET description = 'a' || char(27) || '[2J'", "paths_description"},
		{"a carriage return in a description", "UPDATE paths SET description = 'a' || char(13) || 'b'", "paths_description"},
		{"a long description", "UPDATE paths SET description = " + long(storage.MaxDescriptionBytes+1), "paths_description"},
		{"NUL in a tag key", tag(nul, "'v'"), "path_tags_key"},
		{"NUL in a tag value", tag("'k'", nul), "path_tags_value"},
		{"a control character of Latin-1 in a tag value", tag("'k'", "'a' || char(155) || 'b'"), "path_tags_value"},
		{"an empty tag value", tag("'k'", "''"), "path_tags_value"},
		{"a long tag value", tag("'k'", long(storage.MaxTagValueBytes+1)), "path_tags_value"},
		{"a long tag key", tag(long(129), "'v'"), "path_tags_key"},
		{"NUL in an attribute key", attribute(nul, "s", "'v'", "NULL"), "path_attributes_key"},
		{"NUL in an attribute value", attribute("'k'", "s", nul, "NULL"), "path_attributes_value"},
		{"NUL in a set member", attribute("'k'", "m", nul, "NULL"), "path_attributes_value"},
		{"a long attribute value", attribute("'k'", "s", long(storage.MaxAttributeStringBytes+1), "NULL"), "path_attributes_value"},
		{"an infinite number", attribute("'k'", "n", "'inf'", "9e999"), "path_attributes_numeric_value_finite"},
		{"a negative infinite number", attribute("'k'", "n", "'-inf'", "-9e999"), "path_attributes_numeric_value_finite"},
		{"a number that is none", attribute("'k'", "n", "'nan'", "9e999 - 9e999"), "path_attributes_numeric_value_kind"},
		{"a second scalar", attribute("'owner'", "s", "'bob'", "NULL"), "one scalar or one set"},
		{"a scalar beside a set", attribute("'labels'", "b", "'true'", "NULL"), "one scalar or one set"},
		{"a member beside a scalar", attribute("'owner'", "m", "'bob'", "NULL"), "one scalar or one set"},
		{"a member made a scalar", "UPDATE path_attributes SET kind = 's' WHERE value = 'gold'", "one scalar or one set"},
		{"a scalar moved to a set", "UPDATE path_attributes SET key = 'labels' WHERE key = 'owner'", "one scalar or one set"},
		{"a replaced scalar", strings.Replace(attribute("'owner'", "s", "'bob'", "NULL"), "INSERT", "INSERT OR REPLACE", 1), "one scalar or one set"},
		{"a replacing insert", "INSERT OR REPLACE INTO paths (storage_pk, path, registered_at, updated_at) SELECT storage_pk, path, 1, 1 FROM paths WHERE path = 'runs'", "path already registered"},
		{"a replacing insert of a key", "INSERT OR REPLACE INTO paths (path_pk, storage_pk, path, registered_at, updated_at) SELECT path_pk, storage_pk, 'new', 1, 1 FROM paths WHERE path = 'runs'", "path already registered"},
		{"a replacing rename", "UPDATE OR REPLACE paths SET path = 'other' WHERE path = 'runs'", "keeps its storage and path"},
		{"a renamed path", "UPDATE paths SET path = 'moved' WHERE path = 'runs'", "keeps its storage and path"},
		{"a path of another storage", "UPDATE paths SET storage_pk = 99 WHERE path = 'runs'", "keeps its storage and path"},
		{"another key of a path", "UPDATE paths SET path_pk = 99 WHERE path = 'other'", "keeps its storage and path"},
	} {
		t.Run(write.name, func(t *testing.T) {
			err := acceptedThenUndone(t.Context(), store, write.statement)
			if err == nil || !strings.Contains(err.Error(), write.rule) {
				t.Errorf("%.160s = %v, want it refused by %q", write.statement, err, write.rule)
			}
		})
	}
}

// TestProfileAndRulesNeedARegisteredPath stores a profile and rules of a path
// that is not registered: each is an error, and no row is written under a
// number that is no path's.
func TestProfileAndRulesNeedARegisteredPath(t *testing.T) {
	record := newFiguresRecord(t)
	storagePK, err := getStoragePK(t.Context(), sqlcgen.New(record.store.db), record.id)
	if err != nil {
		t.Fatal(err)
	}
	before := queryLines(t, record.store.db, "SELECT count(*) FROM path_profiles UNION ALL SELECT count(*) FROM path_pattern_rules")

	if err := insertEncodedProfile(t.Context(), sqlcgen.New(record.store.db), storagePK, "none/", []byte("\x00{}"), nil); err == nil {
		t.Error("a profile of a path that is not registered is stored")
	}
	if err := insertEncodedRules(t.Context(), sqlcgen.New(record.store.db), storagePK, "none/", 1, []byte("\x00{}")); err == nil {
		t.Error("rules of a path that is not registered are stored")
	}
	after := queryLines(t, record.store.db, "SELECT count(*) FROM path_profiles UNION ALL SELECT count(*) FROM path_pattern_rules")
	if strings.Join(after, " ") != strings.Join(before, " ") {
		t.Errorf("profiles and rules = %v, were %v", after, before)
	}
}
