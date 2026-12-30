// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// metadataKind is one kind of thing that has a description and tags, with the
// requests that edit one and add another.
type metadataKind struct {
	name string
	// edit is the target of the PATCH that edits the thing the record has.
	edit string
	// add is the target of the POST that adds another, and members gives the
	// members of its body beside those under test. n makes each new.
	add     string
	members func(n int) string
	// thing takes the thing out of the answer to the PATCH, and to the POST.
	edited, added func(answer map[string]any) map[string]any
	// noSlug marks a kind that is not named by a slug.
	noSlug bool
}

func whole(answer map[string]any) map[string]any { return answer }

func member(name string) func(map[string]any) map[string]any {
	return func(answer map[string]any) map[string]any {
		inner, _ := answer[name].(map[string]any)
		return inner
	}
}

// metadataKinds are every kind of thing with a description and tags. A new
// kind is added here, and then has to keep the rules the tests of this file
// hold the others to.
var metadataKinds = []metadataKind{
	{
		name: "path", edit: "/api/v1/storage/archive/path?path=atlas/", edited: member("registration"),
		add: "/api/v1/storage/archive/paths", added: member("registration"), noSlug: true,
		members: func(n int) string { return fmt.Sprintf(`"path": "runs/%d/"`, n) },
	},
	{
		name: "bucket", edit: "/api/v1/storage/archive", edited: whole,
		add: "/api/v1/storage", added: member("storage"),
		members: func(n int) string {
			return fmt.Sprintf(`"uri": "s3://example-new-%d", "options": {"region": "eu-west-1"}`, n)
		},
	},
	{
		name: "filesystem", edit: "/api/v1/storage/work", edited: whole,
		add: "/api/v1/storage", added: member("storage"),
		members: func(n int) string {
			return fmt.Sprintf(`"filesystem": {"external_uri": "hdfs://new-%d"}`, n)
		},
	},
	{
		name: "machine", edit: "/api/v1/machines/sandbox", edited: whole,
		add: "/api/v1/machines", added: member("machine"),
		members: func(n int) string { return fmt.Sprintf(`"slug": "new-%d"`, n) },
	},
	{
		name: "cloud account", edit: "/api/v1/cloud-accounts/lab-aws", edited: whole,
		add: "/api/v1/cloud-accounts", added: member("cloud_account"),
		members: func(n int) string { return fmt.Sprintf(`"name": "new-%d", "provider": "aws"`, n) },
	},
}

// newMetadataRecord holds one thing of each of metadataKinds.
func newMetadataRecord(t *testing.T) patchRecord {
	t.Helper()
	record := newPatchRecord(t)
	for _, add := range []struct{ target, body string }{
		{"/api/v1/machines", `{"slug": "sandbox"}`},
		{"/api/v1/storage/archive/paths", `{"path": "atlas/", "refresh": false}`},
	} {
		if status, answer := record.serve(t, http.MethodPost, add.target, add.body); status != http.StatusCreated {
			t.Fatalf("POST %s = %d %v", add.target, status, answer)
		}
	}

	return record
}

// refusal is a refused request's answer as the tests of this file compare it.
type refusal struct{ code, details, message string }

func invalid(field, problem string) refusal {
	return refusal{"INVALID_REQUEST", fmt.Sprintf(`{"field": %q}`, field), fmt.Sprintf(`"%s" %s`, field, problem)}
}

// wrongType is the refusal of a value of the wrong JSON type, made while the
// body is read.
func wrongType(field, problem string) refusal {
	return refusal{"INVALID_REQUEST", fmt.Sprintf(`{"field": %q}`, field), field + " " + problem}
}

func invalidKey(key, reason, message string) refusal {
	return refusal{"INVALID_KEY", fmt.Sprintf(`{"key": %q, "reason": %q}`, key, reason), message}
}

func wantRefusal(t *testing.T, what string, status int, answer map[string]any, want refusal) {
	t.Helper()
	failure, _ := answer["error"].(map[string]any)
	if status != http.StatusBadRequest || failure["code"] != want.code || failure["message"] != want.message {
		t.Fatalf("%s = %d %v, want 400 %s %q", what, status, answer, want.code, want.message)
	}
	wantJSON(t, failure["details"], want.details)
}

// TestDescriptionAndTagRulesAreOne sends the same descriptions and tags to
// every kind of thing that has them, in an edit and in an add, and wants the
// same answer from each: the value as stored, or one code, details and
// message (api/v1/spec/api/tags-and-descriptions.md). It is here rather than
// beside the rule because it catches a kind whose requests go round it.
func TestDescriptionAndTagRulesAreOne(t *testing.T) {
	const grammar = " is not a key: a key is at most 128 lowercase letters, digits, '.', '_' and '-', starting with a letter or digit"
	const reserved = `"varve.owner" is written by Varve itself: a request may not set or remove a key beginning "varve."`
	long := strings.Repeat("k", 129)
	const control = ": the only control characters it may hold are a line break and a tab"

	for _, test := range []struct {
		name string
		body string
		// want is the member's stored value, when refused is zero.
		want    string
		refused refusal
		// editOnly marks a body with a null, which only an edit takes.
		editOnly bool
	}{
		{name: "a tag", body: `"tags": {"owner": "dana"}`, want: `{"owner": "dana"}`},
		{name: "no tags", body: `"tags": {}`, want: `{}`},
		{name: "every form of key", body: `"tags": {"0a.b_c-": "x", "varve": "x"}`, want: `{"0a.b_c-": "x", "varve": "x"}`},
		{name: "the longest key", body: `"tags": {"` + long[1:] + `": "x"}`, want: `{"` + long[1:] + `": "x"}`},
		{name: "a key too long", body: `"tags": {"` + long + `": "x"}`, refused: invalidKey(long, "grammar", `"`+long+`"`+grammar)},
		{name: "an empty key", body: `"tags": {"": "x"}`, refused: invalidKey("", "grammar", `""`+grammar)},
		{name: "an uppercase key", body: `"tags": {"Owner": "x"}`, refused: invalidKey("Owner", "grammar", `"Owner"`+grammar)},
		{name: "a key with a space", body: `"tags": {" owner": "x"}`, refused: invalidKey(" owner", "grammar", `" owner"`+grammar)},
		{name: "a key that starts with a dot", body: `"tags": {".owner": "x"}`, refused: invalidKey(".owner", "grammar", `".owner"`+grammar)},
		{name: "a key outside ASCII", body: `"tags": {"é": "x"}`, refused: invalidKey("é", "grammar", `"é"`+grammar)},
		{name: "a key of Varve's", body: `"tags": {"varve.owner": "x"}`, refused: invalidKey("varve.owner", "reserved", reserved)},
		{name: "removing a key outside the grammar", body: `"tags": {"Owner": null}`, refused: invalidKey("Owner", "grammar", `"Owner"`+grammar), editOnly: true},
		{name: "removing a key of Varve's", body: `"tags": {"varve.owner": null}`, refused: invalidKey("varve.owner", "reserved", reserved), editOnly: true},

		{name: "a value trimmed", body: `"tags": {"owner": "\u00a0 dana b\n"}`, want: `{"owner": "dana b"}`},
		{name: "a value with a line break and a tab", body: `"tags": {"owner": "a\n\tb"}`, want: `{"owner": "a\n\tb"}`},
		{name: "a value with CRLF", body: `"tags": {"owner": "a\r\nb\r\n"}`, want: `{"owner": "a\nb"}`},
		{name: "a value with a carriage return", body: `"tags": {"owner": "a\rb"}`, refused: invalid("tags.owner", "holds U+000D"+control)},
		{name: "a value with U+0001", body: `"tags": {"owner": "a\n\u0001b"}`, refused: invalid("tags.owner", "holds U+0001"+control)},
		{name: "a value with U+001B", body: `"tags": {"owner": "\u001b[31mred"}`, refused: invalid("tags.owner", "holds U+001B"+control)},
		{name: "a value with U+007F", body: `"tags": {"owner": "a\u007f"}`, refused: invalid("tags.owner", "holds U+007F"+control)},
		{name: "a value with U+009F", body: `"tags": {"owner": "a\u009fb"}`, refused: invalid("tags.owner", "holds U+009F"+control)},
		{name: "a value with characters that are no controls", body: `"tags": {"owner": "a\u00a0\u200b\u2028b"}`, want: `{"owner": "a\u00a0\u200b\u2028b"}`},
		{name: "the longest value", body: `"tags": {"owner": " ` + strings.Repeat("é", 1024) + ` "}`, want: `{"owner": "` + strings.Repeat("é", 1024) + `"}`},
		{name: "a value too long in bytes", body: `"tags": {"owner": "` + strings.Repeat("é", 1024) + `x"}`, refused: invalid("tags.owner", "is longer than 2048 UTF-8 bytes: it has 2049")},
		{name: "a value of 3,000 bytes", body: `"tags": {"owner": "` + strings.Repeat("x", 3000) + `"}`, refused: invalid("tags.owner", "is longer than 2048 UTF-8 bytes: it has 3000")},
		{name: "an empty value", body: `"tags": {"owner": ""}`, refused: invalid("tags.owner", "is empty or only white space")},
		{name: "a value of white space", body: `"tags": {"owner": " \u00a0\t"}`, refused: invalid("tags.owner", "is empty or only white space")},
		{name: "a value with U+0000", body: `"tags": {"owner": "a\u0000b"}`, refused: invalid("tags.owner", "holds U+0000"+control)},
		{name: "a value not UTF-8", body: "\"tags\": {\"owner\": \"a\xffb\"}", want: `{"owner": "a\ufffdb"}`},
		{name: "a value that is a number", body: `"tags": {"owner": 5}`, refused: wrongType("tags.owner", "is not a string")},
		{name: "tags that are a list", body: `"tags": ["owner"]`, refused: wrongType("tags", "is not an object")},
		{name: "the first wrong tag by key", body: `"tags": {"c": "", "b": "", "a": "x"}`, refused: invalid("tags.b", "is empty or only white space")},

		{name: "a description", body: `"description": "The lab's data"`, want: `"The lab's data"`},
		{name: "a description trimmed", body: `"description": "\t x y \u00a0"`, want: `"x y"`},
		{name: "a description not UTF-8", body: "\"description\": \"a\xffb\"", want: `"a\ufffdb"`},
		{name: "a description that is a number", body: `"description": 5`, refused: wrongType("description", "has the wrong type")},
		{name: "a description with line breaks and a tab", body: `"description": "a\n\n\tb"`, want: `"a\n\n\tb"`},
		{name: "a description with CRLF", body: `"description": "a\r\n\r\nb\r\n"`, want: `"a\n\nb"`},
		{name: "a description with a carriage return", body: `"description": "a\r\r\nb"`, refused: invalid("description", "holds U+000D"+control)},
		{name: "a description with U+001F", body: `"description": "a\u001fb"`, refused: invalid("description", "holds U+001F"+control)},
		{name: "a description with U+007F", body: `"description": "a\u007fb"`, refused: invalid("description", "holds U+007F"+control)},
		{name: "a description with U+0080", body: `"description": "a\u0080b"`, refused: invalid("description", "holds U+0080"+control)},
		{name: "the longest description", body: `"description": " ` + strings.Repeat("é", 2047) + `\r\nx "`, want: `"` + strings.Repeat("é", 2047) + `\nx"`},
		{name: "a description too long in bytes", body: `"description": "` + strings.Repeat("é", 2048) + `x"`, refused: invalid("description", "is longer than 4096 UTF-8 bytes: it has 4097")},
		{name: "an empty description", body: `"description": ""`, refused: invalid("description", "is empty or only white space")},
		{name: "a description of white space", body: `"description": "  "`, refused: invalid("description", "is empty or only white space")},
		{name: "a description with U+0000", body: `"description": "a\u0000"`, refused: invalid("description", "holds U+0000"+control)},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newMetadataRecord(t)
			field, _, _ := strings.Cut(strings.TrimPrefix(test.body, `"`), `"`)

			for n, kind := range metadataKinds {
				_, before := record.serve(t, http.MethodPatch, kind.edit, `{"description": "kept", "tags": {"kept": "x"}}`)
				status, answer := record.serve(t, http.MethodPatch, kind.edit, `{`+test.body+`}`)
				if test.refused == (refusal{}) {
					if status != http.StatusOK {
						t.Fatalf("edit a %s = %d %v", kind.name, status, answer)
					}
					got := kind.edited(answer)[field]
					if tags, ok := got.(map[string]any); ok {
						// An edit leaves the tag it does not name.
						if tags["kept"] != "x" {
							t.Fatalf("edit a %s left tags %v, want kept beside them", kind.name, tags)
						}
						delete(tags, "kept")
					}
					wantJSON(t, got, test.want)
				} else {
					wantRefusal(t, "edit a "+kind.name, status, answer, test.refused)
					_, after := record.serve(t, http.MethodPatch, kind.edit, `{}`)
					wantJSON(t, kind.edited(after), jsonText(t, kind.edited(before)))
				}

				if test.editOnly {
					continue
				}
				status, answer = record.serve(t, http.MethodPost, kind.add, `{`+kind.members(n)+`, `+test.body+`}`)
				if test.refused == (refusal{}) {
					if status != http.StatusCreated {
						t.Fatalf("add a %s = %d %v", kind.name, status, answer)
					}
					wantJSON(t, kind.added(answer)[field], test.want)
				} else {
					wantRefusal(t, "add a "+kind.name, status, answer, test.refused)
				}
			}
		})
	}
}

// TestTagEditsAreOne applies the same edits to the tags of every kind: a key
// set, replaced and removed leaves the others, and null removes them all.
func TestTagEditsAreOne(t *testing.T) {
	record := newMetadataRecord(t)
	for _, kind := range metadataKinds {
		for _, edit := range []struct{ tags, want string }{
			{`{"a": "1", "b": "2", "c": "3"}`, `{"a": "1", "b": "2", "c": "3"}`},
			{`{"a": null, "b": "two", "d": "4", "absent": null}`, `{"b": "two", "c": "3", "d": "4"}`},
			{`{}`, `{"b": "two", "c": "3", "d": "4"}`},
			{`null`, `{}`},
		} {
			status, answer := record.serve(t, http.MethodPatch, kind.edit, `{"tags": `+edit.tags+`}`)
			if status != http.StatusOK {
				t.Fatalf("edit the tags of a %s = %d %v", kind.name, status, answer)
			}
			wantJSON(t, kind.edited(answer)["tags"], edit.want)
		}
	}
}

// TestNullsOfAnAdd gives null for a description, for all tags and for one tag
// in the request that adds each kind. A request that registers a path is a
// patch when the path is registered already, so it takes a null as one. No
// other add changes what is recorded, and each refuses a null alike.
func TestNullsOfAnAdd(t *testing.T) {
	record := newMetadataRecord(t)
	for _, test := range []struct{ body, field string }{
		{`"description": null`, "description"},
		{`"tags": null`, "tags"},
		{`"tags": {"owner": null}`, "tags.owner"},
	} {
		for n, kind := range metadataKinds {
			status, answer := record.serve(t, http.MethodPost, kind.add, `{`+kind.members(n)+`, `+test.body+`}`)
			if kind.name != "path" {
				wantRefusal(t, "add a "+kind.name+" with "+test.body, status, answer, wrongType(test.field, "cannot be null"))
				continue
			}

			target := "/api/v1/storage/archive/path?path=atlas/"
			_, before := record.serve(t, http.MethodPatch, target, `{"description": "kept", "tags": {"owner": "dana"}}`)
			if tags := kind.edited(before)["tags"].(map[string]any); tags["owner"] != "dana" {
				t.Fatalf("PATCH %s = %v", target, before)
			}
			status, answer = record.serve(t, http.MethodPost, kind.add, `{"path": "atlas/", `+test.body+`}`)
			added := kind.added(answer)
			if status != http.StatusOK && status != http.StatusCreated {
				t.Fatalf("register a path again with %s = %d %v", test.body, status, answer)
			}
			if test.field == "description" {
				wantJSON(t, added["description"], `null`)
				wantJSON(t, added["tags"], `{"owner": "dana"}`)
			} else {
				wantJSON(t, added["description"], `"kept"`)
				wantJSON(t, added["tags"], `{}`)
			}
		}
	}
}

// TestStoredTextIsStillEdited puts in the record a description and a tag that
// no request may give now, as an earlier version stored them. Each is shown
// and does not keep the rest of its thing from being edited. A request may
// replace or remove it, and may not give it again.
func TestStoredTextIsStillEdited(t *testing.T) {
	const control = "holds U+0001: the only control characters it may hold are a line break and a tab"
	for _, test := range []struct{ name, stored, description, tag string }{
		{"a control character", "a\x01b", control, control},
		{"too long", strings.Repeat("x", 5000), "is longer than 4096 UTF-8 bytes: it has 5000", "is longer than 2048 UTF-8 bytes: it has 5000"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newMetadataRecord(t)
			for _, kind := range metadataKinds {
				if status, answer := record.serve(t, http.MethodPatch, kind.edit, `{"description": "old", "tags": {"owner": "old"}}`); status != http.StatusOK {
					t.Fatalf("edit a %s = %d %v", kind.name, status, answer)
				}
			}
			text := `'` + test.stored + `'`
			updateRecord(t, record.database,
				`UPDATE paths SET description = `+text+` WHERE description = 'old'`,
				`UPDATE path_tags SET value = `+text+` WHERE value = 'old'`,
				`UPDATE machines SET description = `+text+`, tags = json_set(tags, '$.owner', `+text+`) WHERE description = 'old'`,
				`UPDATE cloud_accounts SET description = `+text+`, tags = json_set(tags, '$.owner', `+text+`) WHERE description = 'old'`)

			stored := jsonText(t, test.stored)
			for _, kind := range metadataKinds {
				want := func(body, description, tags string) {
					t.Helper()
					status, answer := record.serve(t, http.MethodPatch, kind.edit, body)
					if status != http.StatusOK {
						t.Fatalf("edit a %s with %.60s = %d %v", kind.name, body, status, answer)
					}
					wantJSON(t, kind.edited(answer)["description"], description)
					wantJSON(t, kind.edited(answer)["tags"], tags)
				}
				want(`{"tags": {"team": "ops"}}`, stored, `{"owner": `+stored+`, "team": "ops"}`)
				status, answer := record.serve(t, http.MethodPatch, kind.edit, `{"description": `+stored+`}`)
				wantRefusal(t, "give a "+kind.name+" its description again", status, answer, invalid("description", test.description))
				status, answer = record.serve(t, http.MethodPatch, kind.edit, `{"tags": {"owner": `+stored+`}}`)
				wantRefusal(t, "give a "+kind.name+" its tag again", status, answer, invalid("tags.owner", test.tag))
				want(`{"description": "new"}`, `"new"`, `{"owner": `+stored+`, "team": "ops"}`)
				want(`{"description": null, "tags": {"owner": null}}`, `null`, `{"team": "ops"}`)
			}
		})
	}
}

// TestATagFilterReadsAValueAsAWriteStoresIt gives a write and then each
// filter the same text, and wants the path found; and it finds a value
// stored before the rules by that value, which no write takes now.
func TestATagFilterReadsAValueAsAWriteStoresIt(t *testing.T) {
	record := newMetadataRecord(t)
	const edit = "/api/v1/storage/archive/path?path=atlas/"
	found := func(value string) map[string]int {
		t.Helper()
		counts := map[string]int{}
		for _, query := range []string{"note:", "direct:note:", "(-note:* OR note:", "-note:"} {
			text := query + pathquery.QuoteValue(value)
			if strings.HasPrefix(query, "(") {
				text += ")"
			}
			status, answer := record.serve(t, http.MethodPost, "/api/v1/paths/query", `{"filter": {"query": `+jsonText(t, "path:atlas/ "+text)+`}}`)
			items, _ := answer["items"].([]any)
			if status != http.StatusOK {
				t.Fatalf("query %q = %d %v", text, status, answer)
			}
			counts[query] = len(items)
		}
		return counts
	}
	one := map[string]int{"note:": 1, "direct:note:": 1, "(-note:* OR note:": 1, "-note:": 0}
	none := map[string]int{"note:": 0, "direct:note:": 0, "(-note:* OR note:": 0, "-note:": 1}

	for _, value := range []string{"a\r\nb", " a\nb\t", "a\nb"} {
		if status, answer := record.serve(t, http.MethodPatch, edit, `{"tags": {"note": `+jsonText(t, value)+`}}`); status != http.StatusOK {
			t.Fatalf("tag with %q = %d %v", value, status, answer)
		}
		if got := found(value); !maps.Equal(got, one) {
			t.Errorf("filters by %q find %v, want %v", value, got, one)
		}
	}
	if got := found("a\rb"); !maps.Equal(got, none) {
		t.Errorf("filters by another value find %v, want %v", got, none)
	}

	for _, stored := range []string{"a\x01b", "a\r\nb", " a ", "a\rb"} {
		updateRecord(t, record.database, `UPDATE path_tags SET value = '`+stored+`' WHERE key = 'note'`)
		if got := found(stored); !maps.Equal(got, one) {
			t.Errorf("filters by the stored %q find %v, want %v", stored, got, one)
		}
	}
}

// TestTextSchemasTakeWhatTheServerTakes compares the patterns of TagValue
// and Description with the check of a request, for each character of the
// ranges they name at the start, inside and at the end of a text. The
// length is left out: the schemas state it in words. TagFilter takes any.
func TestTextSchemasTakeWhatTheServerTakes(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	schemas := doc.Components.Schemas
	texts := []string{"", " ", "\r\n", "a\r\nb", "a\r\r\nb", "\r\r\na", "a \t\n\r\n b", "\v \u2003\va\u0085\r", "a \x01", "😀", strings.Repeat("é", 2048) + " "}
	for character := rune(0); character <= 0x3001; character++ {
		if text := string(character); character < 0x100 || unicode.IsSpace(character) || unicode.IsSpace(character-1) || unicode.IsSpace(character+1) {
			texts = append(texts, text, text+"a", "a"+text+"b", "a"+text)
		}
	}
	for _, text := range texts {
		_, tagErr := storage.CleanTagValue("owner", text)
		if len(text) > storage.MaxTagValueBytes {
			tagErr = nil
		}
		if err := schemas["TagValue"].Value.VisitJSON(text); (err == nil) != (tagErr == nil) {
			t.Errorf("TagValue of %.20q: the schema says %v, the server %v", text, err, tagErr)
		}
		_, descriptionErr := storage.CleanDescription(text)
		if err := schemas["Description"].Value.VisitJSON(text); (err == nil) != (descriptionErr == nil) {
			t.Errorf("Description %.20q: the schema says %v, the server %v", text, err, descriptionErr)
		}
		if err := schemas["TagFilter"].Value.VisitJSON(map[string]any{"owner": []any{text}}); err != nil {
			t.Errorf("TagFilter of %.20q: %v", text, err)
		}
	}
}

// TestAStoredCredentialNameIsStillEdited opens a record that holds profiles
// no request may give now, as an earlier version stored them. Each is shown
// and does not keep the rest of its Bucket or cloud account from being
// edited. A request may replace or remove it, and may not give it again.
func TestAStoredCredentialNameIsStillEdited(t *testing.T) {
	for _, removal := range []struct {
		profile string
		want    any
	}{
		{`null`, nil},
		{`"lab"`, "lab"},
	} {
		database := filepath.Join(t.TempDir(), "db", "varve.db")
		store, err := sqlite.Open(t.Context(), database)
		if err != nil {
			t.Fatal(err)
		}
		service := unknownProviderService(store)
		profile, archive := "lab-readonly", "archive"
		if _, _, err := service.AddCloudAccount(t.Context(), storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: &profile}); err != nil {
			t.Fatal(err)
		}
		addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &archive, Options: map[string]string{storage.OptionRegion: "eu-west-1", storage.OptionProfile: profile}})
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		updateRecord(t, database,
			`UPDATE bucket_bindings SET settings = replace(settings, 'lab-readonly', 'a' || char(0xfeff) || 'b')`,
			`UPDATE cloud_accounts SET settings = replace(settings, 'lab-readonly', 'a' || char(0x85) || 'b')`)

		if store, err = sqlite.Open(t.Context(), database); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		handler := NewHandler(Backend{Service: unknownProviderService(store), Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store})
		for _, thing := range []struct{ target, object, stored string }{
			{"/api/v1/storage/archive", "options", "a\ufeffb"},
			{"/api/v1/cloud-accounts/lab-aws", "aws", "a\u0085b"},
		} {
			serve := func(method, body string) (int, any, map[string]any) {
				status, answer := serveJSON(t, handler, method, thing.target, body)
				settings, _ := answer[thing.object].(map[string]any)
				return status, settings["profile"], answer
			}
			if status, got, answer := serve(http.MethodGet, ""); status != http.StatusOK || got != thing.stored {
				t.Errorf("GET %s = %d %v, want the profile %q", thing.target, status, answer, thing.stored)
			}
			if status, got, answer := serve(http.MethodPatch, `{"tags": {"owner": "dana"}}`); status != http.StatusOK || got != thing.stored {
				t.Errorf("tag %s = %d %v, want the profile %q", thing.target, status, answer, thing.stored)
			}
			status, _, answer := serve(http.MethodPatch, `{"`+thing.object+`": {"profile": `+jsonText(t, thing.stored)+`}}`)
			wantRefusal(t, "give "+thing.target+" its profile again", status, answer,
				invalid(thing.object+".profile", "is not the name of a credential: 1 to 128 characters, without white space or a control character"))
			if status, got, answer := serve(http.MethodPatch, `{"`+thing.object+`": {"profile": `+removal.profile+`}}`); status != http.StatusOK || got != removal.want {
				t.Errorf("give %s the profile %s = %d %v", thing.target, removal.profile, status, answer)
			}
		}
	}
}

// TestSlugRefusalsAreOne gives every kind that has a slug the same slugs no
// thing may have, and wants the same refusal from each.
func TestSlugRefusalsAreOne(t *testing.T) {
	record := newMetadataRecord(t)
	form := invalid("slug", "is not a slug: at most 222 lowercase letters, digits, '.', '_' and '-', starting and ending with a letter or digit, and not the shape of an ID")
	scheme := invalid("slug", "is reserved: it is the scheme of a URI")

	for _, test := range []struct {
		slug string
		want refusal
	}{
		{"", form},
		{"Lab", form},
		{"-lab", form},
		{strings.Repeat("a", 223), form},
		{"fs_d6jc2s8fctc5g3p2m7g0", form},
		{"later_d6jc2s8fctc5g3p2m7g0", form},
		{"s3", scheme},
		{"https", scheme},
		{"tigris", scheme},
		{"g", invalid("slug", "is reserved: a single letter before a colon reads as a Windows drive")},
	} {
		for n, kind := range metadataKinds {
			if kind.noSlug {
				continue
			}
			body := fmt.Sprintf(`{"slug": %q}`, test.slug)
			status, answer := record.serve(t, http.MethodPatch, kind.edit, body)
			wantRefusal(t, fmt.Sprintf("give a %s the slug %q", kind.name, test.slug), status, answer, test.want)

			if kind.name != "machine" {
				body = fmt.Sprintf(`{%s, "slug": %q}`, kind.members(n), test.slug)
			}
			status, answer = record.serve(t, http.MethodPost, kind.add, body)
			wantRefusal(t, fmt.Sprintf("add a %s with the slug %q", kind.name, test.slug), status, answer, test.want)
		}
	}

	// A name with the shape of an ID gives no slug, for one reason.
	const shape = "zz_d6jc2s8fctc5g3p2m7g0"
	for _, add := range []struct{ target, resource, body string }{
		{"/api/v1/storage", "bucket", `{"uri": "gs://` + shape + `"}`},
		{"/api/v1/cloud-accounts", "cloud_account", `{"name": "` + shape + `", "provider": "gcp"}`},
	} {
		status, answer := record.serve(t, http.MethodPost, add.target, add.body)
		wantRefusal(t, "add "+add.body, status, answer, refusal{
			"SLUG_REQUIRED", `{"resource": "` + add.resource + `", "candidate": "` + shape + `", "reason": "invalid"}`,
			`"` + shape + `" cannot be the slug of the ` + strings.ReplaceAll(add.resource, "_", " ") + `: it is not a valid slug; give it a slug`,
		})
	}
}

// TestAWSProfileNamesAreOne gives a cloud account and an S3 Bucket the same
// profile names: the contract's AWSProfile holds for both.
func TestAWSProfileNamesAreOne(t *testing.T) {
	record := newMetadataRecord(t)
	const problem = "is not the name of a credential: 1 to 128 characters, without white space or a control character"
	for n, test := range []struct {
		name, profile string
		refused       bool
	}{
		{"a name", "lab-readonly", false},
		{"128 characters of two bytes", strings.Repeat("é", 128), false},
		{"129 characters", strings.Repeat("a", 129), true},
		{"empty", "", true},
		{"a space", "a b", true},
		{"a no-break space", "a\u00a0b", true},
		{"a line separator", "a\u2028b", true},
		{"U+FEFF", "a\ufeffb", true},
		{"U+0000", "a\x00b", true},
		{"U+007F", "a\u007fb", true},
		{"U+0080", "a\u0080b", true},
		{"U+0085", "a\u0085b", true},
	} {
		value := jsonText(t, test.profile)
		for _, set := range []struct{ target, field, body, member string }{
			{"/api/v1/cloud-accounts/lab-aws", "aws.profile", `{"aws": {"profile": ` + value + `}}`, "aws"},
			{"/api/v1/storage/archive", "options.profile", `{"options": {"profile": ` + value + `}}`, "options"},
		} {
			status, answer := record.serve(t, http.MethodPatch, set.target, set.body)
			if test.refused {
				wantRefusal(t, test.name+" as "+set.field, status, answer, invalid(set.field, problem))
			} else if got, _ := answer[set.member].(map[string]any); status != http.StatusOK || got["profile"] != test.profile {
				t.Errorf("%s as %s = %d %v", test.name, set.field, status, answer)
			}
		}
		for _, add := range []struct{ target, field, body string }{
			{"/api/v1/cloud-accounts", "aws.profile", fmt.Sprintf(`{"name": "new-%d", "provider": "aws", "aws": {"profile": %s}}`, n, value)},
			{"/api/v1/storage", "options.profile", fmt.Sprintf(`{"uri": "s3://example-new-%d", "options": {"region": "eu-west-1", "profile": %s}}`, n, value)},
		} {
			status, answer := record.serve(t, http.MethodPost, add.target, add.body)
			if test.refused {
				wantRefusal(t, test.name+" as a new "+add.field, status, answer, invalid(add.field, problem))
			} else if status != http.StatusCreated {
				t.Errorf("%s as a new %s = %d %v", test.name, add.field, status, answer)
			}
		}
	}
}
