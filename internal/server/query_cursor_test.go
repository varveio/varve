// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestPathCursorStaysWithItsRequest refuses a path cursor sent back with
// any member of the request changed, the page size and groups included,
// and takes it back with the grouping keys in another order.
func TestPathCursorStaysWithItsRequest(t *testing.T) {
	record := newQueryRecord(t)
	for _, path := range []string{"atlas", "atlas/runs", "notes"} {
		record.register(t, "work", path, `,"tags":{"retention":"keep"},"refresh":false`)
	}
	members := `"include":["items","groups"],"group_by":["retention","stage"],"group_sort":"paths","group_limit":5,"limit":1`
	first := record.query(t, `{`+members+`}`)
	if first.NextCursor == nil {
		t.Fatal("the first page has no cursor")
	}
	cursor := `,"cursor":"` + *first.NextCursor + `"`

	again := record.query(t, `{`+members+cursor+`}`)
	if len(again.Items) != 1 || again.Items[0].Path == first.Items[0].Path {
		t.Fatalf("the same request with the cursor = %s", paths(again))
	}
	reordered := record.query(t, `{`+strings.Replace(members, `["retention","stage"]`, `["stage","retention"]`, 1)+cursor+`}`)
	if paths(reordered) != paths(again) {
		t.Fatalf("the grouping keys reordered = %s, want %s", paths(reordered), paths(again))
	}

	for name, filter := range map[string]string{
		"empty_filter":  `{}`,
		"include_varve": `{"include_varve":false}`,
	} {
		t.Run(name, func(t *testing.T) {
			page := record.query(t, `{`+members+`,"filter":`+filter+cursor+`}`)
			if paths(page) != paths(again) {
				t.Fatalf("page with explicit default = %s, want %s", paths(page), paths(again))
			}
		})
	}

	for name, changed := range map[string]string{
		"limit":       strings.Replace(members, `"limit":1`, `"limit":2`, 1),
		"include":     strings.Replace(members, `["items","groups"]`, `["groups"]`, 1),
		"group_by":    strings.Replace(members, `["retention","stage"]`, `["retention"]`, 1),
		"group_sort":  strings.Replace(members, `"paths"`, `"files"`, 1),
		"group_limit": strings.Replace(members, `"group_limit":5`, `"group_limit":6`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+changed+cursor+`}`, apierr.CodeInvalidCursor, nil)
		})
	}
}

// TestTagListCursorStaysWithItsLimit refuses a tag key or value cursor sent
// back with another page size.
func TestTagListCursorStaysWithItsLimit(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"retention":"keep","owner":"dana"},"refresh":false`)
	record.register(t, "work", "notes", `,"tags":{"retention":"scratch"},"refresh":false`)

	for target, second := range map[string]string{
		"/api/v1/tag-keys":                  `{"items":[{"key":"retention","path_count":2,"value_count":2}],"next_cursor":null,"total":2}`,
		"/api/v1/tag-keys/retention/values": `{"items":[{"path_count":1,"value":"scratch"}],"key":"retention","next_cursor":null,"total":2}`,
	} {
		t.Run(target, func(t *testing.T) {
			status, body := record.call(t, http.MethodGet, target+"?limit=1", "")
			var page struct {
				NextCursor *string `json:"next_cursor"`
			}
			if status != http.StatusOK || json.Unmarshal(body, &page) != nil || page.NextCursor == nil {
				t.Fatalf("first page = %d %s", status, body)
			}
			if status, body := record.call(t, http.MethodGet, target+"?limit=1&cursor="+*page.NextCursor, ""); status != http.StatusOK {
				t.Fatalf("the same request with the cursor = %d %s", status, body)
			} else {
				wantJSON(t, json.RawMessage(body), second)
			}
			record.refused(t, http.MethodGet, target+"?limit=2&cursor="+*page.NextCursor, "", apierr.CodeInvalidCursor, nil)
		})
	}
}

// reissue decodes a cursor, lets change edit its members, and encodes it
// with the members it kept in their issued order and any added after, so
// the result differs from the encoder's spelling only by the change.
func reissue(t *testing.T, cursor string, change func(map[string]any)) string {
	t.Helper()
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]any{}
	if err := json.Unmarshal(data, &members); err != nil {
		t.Fatal(err)
	}
	order := memberOrder(t, data)

	change(members)
	for _, name := range slices.Sorted(maps.Keys(members)) {
		if !slices.Contains(order, name) {
			order = append(order, name)
		}
	}

	var out bytes.Buffer
	out.WriteByte('{')
	for _, name := range order {
		value, kept := members[name]
		if !kept {
			continue
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		pair, err := json.Marshal(map[string]any{name: value})
		if err != nil {
			t.Fatal(err)
		}
		out.Write(pair[1 : len(pair)-1])
	}
	out.WriteByte('}')

	return base64.RawURLEncoding.EncodeToString(out.Bytes())
}

// memberOrder is the names of a JSON object's members in the order given.
func memberOrder(t *testing.T, data []byte) []string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		t.Fatal(err)
	}
	var order []string
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		order = append(order, name.(string))
	}

	return order
}

// TestCursorKeepsItsSortValue refuses a cursor that lost its value of the
// sort, a number or a time, and takes back one whose value is null, which
// continues among the paths without one.
func TestCursorKeepsItsSortValue(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", ``)
	record.register(t, "work", "atlas/README.md", ``)
	record.register(t, "work", "atlas/runs/42", ``)
	record.register(t, "work", "atlas/drafts", `,"refresh":false`)
	record.register(t, "work", "atlas/runs", `,"refresh":false`)
	scope := fmt.Sprintf(`"filter":{"storage_ids":[%q],"under_path":"atlas"},"direction":"desc"`, record.id.String())

	for _, test := range []struct{ sort, member string }{
		{"file_size", "n"},
		{"refreshed", "t"},
	} {
		t.Run(test.sort, func(t *testing.T) {
			body := `{` + scope + `,"sort":"` + test.sort + `","limit":1`
			first := record.query(t, body+`}`)
			if first.NextCursor == nil {
				t.Fatal("the first page has no cursor")
			}
			if same := reissue(t, *first.NextCursor, func(map[string]any) {}); same != *first.NextCursor {
				t.Fatalf("reissue respelled %s as %s", *first.NextCursor, same)
			}
			lost := reissue(t, *first.NextCursor, func(members map[string]any) {
				if members[test.member] == nil {
					t.Fatalf("cursor has no value in %q: %v", test.member, members)
				}
				delete(members, test.member)
			})
			record.refused(t, http.MethodPost, "/api/v1/paths/query", body+`,"cursor":"`+lost+`"}`, apierr.CodeInvalidCursor, nil)
		})
	}

	body := `{` + scope + `,"sort":"file_size","limit":4`
	measured := record.query(t, body+`}`)
	if paths(measured) != "atlas,atlas/README.md,atlas/runs/42,atlas/drafts" || measured.NextCursor == nil {
		t.Fatalf("a page ending at the first null = %s", paths(measured))
	}
	tail := record.query(t, body+`,"cursor":"`+*measured.NextCursor+`"}`)
	if paths(tail) != "atlas/runs" || tail.NextCursor != nil {
		t.Fatalf("after a null value = %s", paths(tail))
	}
}

// TestCursorIsReadOnlyAsIssued refuses a cursor with a member left out or
// added, or longer than the encoder can emit, and takes back one issued
// for a long path or tag value.
func TestCursorIsReadOnlyAsIssued(t *testing.T) {
	record := newQueryRecord(t)
	long := strings.Repeat("<deep & \"quoted\"> ", 64)
	value := strings.Repeat("v<&>", 4096)
	record.register(t, "work", "atlas", `,"refresh":false`)
	record.register(t, "work", "atlas/"+long, `,"tags":{"note":"`+value+`"},"refresh":false`)
	record.register(t, "work", "atlas/zz", `,"refresh":false`)
	record.register(t, "work", "notes", `,"tags":{"note":"`+value+`z"},"refresh":false`)
	scope := `"filter":{"storage_ids":["` + record.id.String() + `"],"under_path":"atlas"},"limit":1`

	first := record.query(t, `{`+scope+`}`)
	if paths(first) != "atlas" {
		t.Fatalf("first page = %s", paths(first))
	}
	second := record.query(t, `{`+scope+`,"cursor":"`+*first.NextCursor+`"}`)
	if paths(second) != "atlas/"+long || second.NextCursor == nil {
		t.Fatalf("second page = %s", paths(second))
	}
	third := record.query(t, `{`+scope+`,"cursor":"`+*second.NextCursor+`"}`)
	if paths(third) != "atlas/zz" || third.NextCursor != nil {
		t.Fatalf("after the long path = %s", paths(third))
	}
	all := `"filter":{"storage_ids":["` + record.id.String() + `"]},"limit":2`
	ending := record.query(t, `{`+all+`}`)
	if paths(ending) != ",atlas" || ending.NextCursor == nil {
		t.Fatalf("a page ending at atlas = %s", paths(ending))
	}
	status, body := record.call(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1", "")
	var values apiv1.TagValuePage
	if status != http.StatusOK || json.Unmarshal(body, &values) != nil || values.NextCursor == nil {
		t.Fatalf("first page of values = %d %.200s", status, body)
	}
	status, body = record.call(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1&cursor="+*values.NextCursor, "")
	if status != http.StatusOK || !strings.Contains(string(body), `z"}],"key":"note","next_cursor":null`) {
		t.Fatalf("after a long value = %d %.200s", status, body)
	}

	for name, cursor := range map[string]string{
		"no path":        reissue(t, *ending.NextCursor, func(members map[string]any) { delete(members, "p") }),
		"no storage":     reissue(t, *ending.NextCursor, func(members map[string]any) { delete(members, "s") }),
		"unknown member": reissue(t, *ending.NextCursor, func(members map[string]any) { members["x"] = "y" }),
		"now no instant": reissue(t, *ending.NextCursor, func(members map[string]any) { members["now"] = "yesterday" }),
		"now added":      reissue(t, *ending.NextCursor, func(members map[string]any) { members["now"] = "2026-12-08T00:00:00.000000000Z" }),
	} {
		t.Run(name, func(t *testing.T) {
			record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+all+`,"cursor":"`+cursor+`"}`, apierr.CodeInvalidCursor, nil)
		})
	}
	reading := `"filter":{"storage_ids":["` + record.id.String() + `"],"query":"registered:<=now"},"limit":2`
	timed := record.query(t, `{`+reading+`}`)
	if timed.NextCursor == nil {
		t.Fatalf("a page of a query that reads now = %s", paths(timed))
	}
	record.query(t, `{`+reading+`,"cursor":"`+*timed.NextCursor+`"}`)
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{`+reading+`,"cursor":"`+reissue(t, *timed.NextCursor, func(members map[string]any) { delete(members, "now") })+`"}`, apierr.CodeInvalidCursor, nil)

	unknown := reissue(t, *values.NextCursor, func(members map[string]any) { members["x"] = "y" })
	record.refused(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1&cursor="+unknown, "", apierr.CodeInvalidCursor, nil)

	// A path cursor this long cannot fit in a request body; a tag-list one
	// travels in the query string. This one is spelled as the encoder
	// would and carries the request's fingerprint, so only its length
	// refuses it.
	if same := reissue(t, *values.NextCursor, func(map[string]any) {}); same != *values.NextCursor {
		t.Fatalf("reissue respelled %s as %s", *values.NextCursor, same)
	}
	oversized := reissue(t, *values.NextCursor, func(members map[string]any) {
		members["a"] = strings.Repeat("v", 6*maxBodyBytes+cursorMembersLength)
	})
	if len(oversized) <= maxCursorLength {
		t.Fatalf("an oversized cursor is %d long, the most is %d", len(oversized), maxCursorLength)
	}
	record.refused(t, http.MethodGet, "/api/v1/tag-keys/note/values?limit=1&cursor="+oversized, "", apierr.CodeInvalidCursor, nil)
}

// maxAnchoredCursor bounds a cursor that carries its last path by an
// anchor, whatever the path's length, the query's own members left out.
const maxAnchoredCursor = 512

// longPath is a path under data, nearly as long as a request body may be,
// that sorts between data/a and data/c.
var longPath = "data/b" + strings.Repeat("x", 800<<10)

// sealedRecord is a query record, with data/a, longPath and data/c
// registered and tagged team=blue.
func sealedRecord(t *testing.T) queryRecord {
	t.Helper()
	base := newTestRecord(t)
	record := queryRecord{testRecord: base, handler: responsecheck.Handler(t, NewHandler(base.backend))}
	for _, path := range []string{"data/a", longPath, "data/c"} {
		record.register(t, "work", path, `,"tags":{"team":"blue"},"refresh":false`)
	}
	return record
}

// registrationKey is the key of path's registration in the record's
// storage.
func (record queryRecord) registrationKey(t *testing.T, id extid.StorageID, path string) storage.RegistrationKey {
	t.Helper()
	state, err := record.store.GetMetadataState(t.Context(), id.Owner(), path)
	if err != nil || state.RegistrationKey == 0 {
		t.Fatalf("the registration of %.20s = %v", path, err)
	}
	return state.RegistrationKey
}

// queryPages pages a queryPaths body of members one path at a time, and
// returns the paths, a long one as "long", and each cursor issued.
func (record queryRecord) queryPages(t *testing.T, members string) ([]string, []string) {
	t.Helper()
	var listed, cursors []string
	body := `{` + members + `,"limit":1}`
	for range 5 {
		status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", body)
		var page apiv1.PathQueryResult
		if status != http.StatusOK || json.Unmarshal(answer, &page) != nil {
			t.Fatalf("query %.200s = %d %.300s", body, status, answer)
		}
		for _, item := range page.Items {
			listed = append(listed, shortName(item.Path))
		}
		if page.NextCursor == nil {
			return listed, cursors
		}
		cursors = append(cursors, *page.NextCursor)
		body = fmt.Sprintf(`{%s,"limit":1,"cursor":%q}`, members, *page.NextCursor)
	}
	t.Fatalf("the query did not end: %v", listed)
	return nil, nil
}

// listPages pages listPaths with query one path at a time, as queryPages
// does.
func (record queryRecord) listPages(t *testing.T, query url.Values) ([]string, []string) {
	t.Helper()
	var listed, cursors []string
	query.Set("limit", "1")
	for range 5 {
		page := record.list(t, "work", query)
		for _, item := range page.Items {
			listed = append(listed, shortName(item.Path))
		}
		if page.NextCursor == nil {
			return listed, cursors
		}
		cursors = append(cursors, *page.NextCursor)
		query.Set("cursor", *page.NextCursor)
	}
	t.Fatalf("the list did not end: %v", listed)
	return nil, nil
}

func shortName(path string) string {
	if len(path) > maxCursorPath {
		return "long"
	}
	return path
}

// TestALongPathsCursorCanBeSentBack pages queryPaths and listPaths one
// path at a time across a path nearly as long as a request body may be, in
// ascending and descending order and in an order where every path ties.
// The cursor that ends at it is short enough to send back, and every path
// is listed once, in order.
func TestALongPathsCursorCanBeSentBack(t *testing.T) {
	record := sealedRecord(t)
	ascending, descending := "data/a,long,data/c", "data/c,long,data/a"
	for name, test := range map[string]struct {
		members string
		want    string
	}{
		"path":            {`"filter":{"query":"team:blue"}`, ascending},
		"path_descending": {`"filter":{"query":"team:blue"},"direction":"desc"`, descending},
		"tied_tag":        {`"filter":{"query":"team:blue"},"sort":"team"`, ascending},
		"tied_tag_desc":   {`"filter":{"query":"team:blue"},"sort":"team","direction":"desc"`, ascending},
	} {
		t.Run("query_"+name, func(t *testing.T) {
			listed, cursors := record.queryPages(t, test.members)
			if strings.Join(listed, ",") != test.want {
				t.Fatalf("pages = %v, want %s", listed, test.want)
			}
			for _, cursor := range cursors {
				if len(cursor) > maxAnchoredCursor {
					t.Errorf("a cursor is %d bytes", len(cursor))
				}
			}
		})
	}
	for name, test := range map[string]struct {
		query url.Values
		want  string
	}{
		"path":                  {values("under_path", "data"), ascending},
		"path_descending":       {values("under_path", "data", "direction", "desc"), descending},
		"registered":            {values("under_path", "data", "sort", "registered"), ascending},
		"registered_descending": {values("under_path", "data", "sort", "registered", "direction", "desc"), descending},
	} {
		t.Run("list_"+name, func(t *testing.T) {
			listed, cursors := record.listPages(t, test.query)
			if strings.Join(listed, ",") != test.want {
				t.Fatalf("pages = %v, want %s", listed, test.want)
			}
			for _, cursor := range cursors {
				if len(cursor) > maxAnchoredCursor {
					t.Errorf("a cursor is %d bytes", len(cursor))
				}
			}
		})
	}
}

// TestACursorCarriesAPathOfUpTo1024Bytes pages past a path of 1024 bytes,
// which the cursor carries itself, unsealed, and one of 1025, which it
// carries by a sealed anchor.
func TestACursorCarriesAPathOfUpTo1024Bytes(t *testing.T) {
	record := newQueryRecord(t)
	short := "data/a" + strings.Repeat("y", maxCursorPath-len("data/a"))
	long := "data/b" + strings.Repeat("y", maxCursorPath+1-len("data/b"))
	for _, path := range []string{short, long, "data/c"} {
		record.register(t, "work", path, `,"refresh":false`)
	}

	_, cursors := record.listPages(t, values("under_path", "data"))
	var inline listCursor
	if len(cursors) != 2 || !decodeCursor(cursors[0], &inline) || inline.After != short {
		t.Fatalf("the cursor after %d bytes does not carry the path", len(short))
	}
	if decodeCursor(cursors[1], &inline) {
		t.Fatalf("the cursor after %d bytes carries the path", len(long))
	}
}

// TestAnInlineCursorOfALongPathIsStillTaken sends back a cursor that
// carries a long path itself, as one issued before anchors did, and
// continues after it: data/b and many y sort after longPath and before
// data/c.
func TestAnInlineCursorOfALongPathIsStillTaken(t *testing.T) {
	record := sealedRecord(t)
	long := "data/b" + strings.Repeat("y", 2*maxCursorPath)
	record.register(t, "work", long, `,"tags":{"team":"blue"},"refresh":false`)

	members := `"filter":{"query":"team:blue"}`
	first := record.query(t, `{`+members+`,"limit":1}`)
	var issued pathCursor
	if first.NextCursor == nil || !decodeCursor(*first.NextCursor, &issued) {
		t.Fatal("the first page has no inline cursor")
	}
	issued.Path = long
	legacy := *encodeCursor(issued)
	if page := record.query(t, fmt.Sprintf(`{%s,"limit":1,"cursor":%q}`, members, legacy)); paths(page) != "data/c" {
		t.Fatalf("the page after an inline long path = %.100s", paths(page))
	}

	_, request, _, err := pathList(record.id, apiv1.ListPathsParams{UnderPath: ptr("data"), Limit: ptr(1)}, record.sealer())
	if err != nil {
		t.Fatal(err)
	}
	page := record.list(t, "work", values("under_path", "data", "limit", "1", "cursor", *request.next(long)))
	if listed(page) != "data/c (4)" {
		t.Fatalf("the list page after an inline long path = %.100s", listed(page))
	}
}

// sealer seals anchors as the record's handler does, so that a test can
// seal an anchor the server never issued.
func (record queryRecord) sealer() anchorSealer {
	ops, err := newOperations(record.backend, HandlerLimits{}.life())
	if err != nil {
		panic(err)
	}
	return ops.anchors
}

// anchoredCursor is a queryPaths cursor whose anchor names key and the
// digest of path, sealed by sealer for fingerprint and storage id.
func anchoredCursor(sealer anchorSealer, fingerprint, binding string, id extid.StorageID, key storage.RegistrationKey, path string) string {
	anchor := sealer.seal(pathAnchor{Key: key, Digest: pathDigest(path)}, binding)
	return *encodeCursor(pathCursor{Fingerprint: fingerprint, StorageID: id.String(), Anchor: anchor})
}

// TestALongPathsCursorHidesItsAnchor reads the bytes of a cursor that
// ends at a long path, and of its anchor: neither the registration's key,
// as JSON or as a member's number or text, nor the path's digest, as text
// or bytes, is in them.
func TestALongPathsCursorHidesItsAnchor(t *testing.T) {
	record := sealedRecord(t)
	_, cursors := record.queryPages(t, `"filter":{"query":"team:blue"}`)
	_, listed := record.listPages(t, values("under_path", "data"))
	key := record.registrationKey(t, record.id, longPath)
	digest := sha256.Sum256([]byte(longPath))
	for _, cursor := range []string{cursors[1], listed[1]} {
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			t.Fatal(err)
		}
		inner := []byte{}
		var decoded struct {
			Anchor string `json:"r"`
		}
		if json.Unmarshal(data, &decoded) != nil || decoded.Anchor == "" {
			t.Fatalf("cursor %s has no anchor", data)
		}
		if inner, err = base64.RawURLEncoding.DecodeString(decoded.Anchor); err != nil {
			t.Fatal(err)
		}
		for _, bytes := range [][]byte{data, inner} {
			for _, shown := range [][]byte{[]byte(`"k":` + strconv.FormatInt(int64(key), 10)), []byte(`"k"`), []byte(pathDigest(longPath)), digest[:]} {
				if strings.Contains(string(bytes), string(shown)) {
					t.Errorf("cursor %s shows %q", data, shown)
				}
			}
		}
		// No member of the cursor is the key as a number or as text.
		var members map[string]any
		if json.Unmarshal(data, &members) != nil {
			t.Fatalf("cursor %s is not an object", data)
		}
		for name, value := range members {
			if value == float64(key) || value == strconv.FormatInt(int64(key), 10) {
				t.Errorf("cursor member %s is the key", name)
			}
		}
	}
}

// TestALongPathsCursorIsRefusedOnceItsRegistrationIsGone refuses with
// INVALID_CURSOR a cursor whose anchor's digest is not its registration's
// path, one that names another registration, one sealed with another key
// or for another request, one whose anchor was changed or is not base64url,
// and one whose registration was removed since, even once the path is
// registered again.
func TestALongPathsCursorIsRefusedOnceItsRegistrationIsGone(t *testing.T) {
	record := sealedRecord(t)
	members := `"filter":{"query":"team:blue"},"limit":1`
	_, cursors := record.queryPages(t, `"filter":{"query":"team:blue"}`)
	_, listed := record.listPages(t, values("under_path", "data"))
	anchored, listAnchored := cursors[1], listed[1]
	refused := func(cursor string) {
		t.Helper()
		record.refused(t, http.MethodPost, "/api/v1/paths/query", fmt.Sprintf(`{%s,"cursor":%q}`, members, cursor), apierr.CodeInvalidCursor, nil)
	}

	var decoded pathCursor
	if !decodeCursor(anchored, &decoded) || decoded.Anchor == "" {
		t.Fatal("the cursor after the long path has no anchor")
	}
	binding := anchorBinding(decoded.Fingerprint, decoded.StorageID)
	anchor, opened := record.sealer().open(decoded.Anchor, binding)
	if !opened || anchor.Key != record.registrationKey(t, record.id, longPath) {
		t.Fatalf("the anchor = %+v, %v", anchor, opened)
	}
	refused(anchoredCursor(record.sealer(), decoded.Fingerprint, binding, record.id, anchor.Key, longPath+"y"))
	refused(anchoredCursor(record.sealer(), decoded.Fingerprint, binding, record.id, record.registrationKey(t, record.id, "data/c"), longPath))
	refused(anchoredCursor(newAnchorSealer([32]byte([]byte("another key of thirty-two bytes!"))), decoded.Fingerprint, binding, record.id, anchor.Key, longPath))
	refused(anchoredCursor(record.sealer(), decoded.Fingerprint, anchorBinding("another request", decoded.StorageID), record.id, anchor.Key, longPath))
	tampered := decoded
	tampered.Anchor = decoded.Anchor[:20] + string(decoded.Anchor[20]^1) + decoded.Anchor[21:]
	refused(*encodeCursor(tampered))
	// + is not in the base64url alphabet; first, it leaves no byte decoded.
	tampered.Anchor = "+" + decoded.Anchor[1:]
	refused(*encodeCursor(tampered))
	if page := record.query(t, fmt.Sprintf(`{%s,"cursor":%q}`, members, anchoredCursor(record.sealer(), decoded.Fingerprint, binding, record.id, anchor.Key, longPath))); paths(page) != "data/c" {
		t.Fatalf("the page after a resealed anchor = %s", paths(page))
	}

	service := record.backend.Service
	if err := service.UnregisterPath(t.Context(), storage.NamedStorage{ID: record.id}, longPath, true, func(storage.MetadataState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	refused(anchored)
	record.register(t, "work", longPath, `,"tags":{"team":"blue"},"refresh":false`)
	refused(anchored)
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=data&limit=1&cursor="+url.QueryEscape(listAnchored), "", apierr.CodeInvalidCursor, nil)
}

// TestAnAnchorOutsideItsQueryIsRefused seals, as the server would, cursors
// of a query restricted to one storage and to data, whose anchors name a
// registration of another storage, or one outside data. Each is refused
// with INVALID_CURSOR, so a cursor tells of no registration its query
// could not list.
func TestAnAnchorOutsideItsQueryIsRefused(t *testing.T) {
	record := sealedRecord(t)
	slug := "other"
	created, err := record.backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: t.TempDir(), Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	otherID := created.Resource.ID()
	outside := "else/" + strings.Repeat("z", 2*maxCursorPath)
	record.register(t, "work", outside, `,"tags":{"team":"blue"},"refresh":false`)
	record.register(t, "other", longPath, `,"tags":{"team":"blue"},"refresh":false`)

	members := fmt.Sprintf(`"filter":{"storage_ids":[%q],"under_path":"data","query":"team:blue"},"limit":1`, record.id)
	first := record.query(t, `{`+members+`}`)
	var issued pathCursor
	if first.NextCursor == nil || !decodeCursor(*first.NextCursor, &issued) {
		t.Fatal("the first page has no inline cursor")
	}
	fingerprint := issued.Fingerprint
	for name, forged := range map[string]string{
		"other_storage": anchoredCursor(record.sealer(), fingerprint, anchorBinding(fingerprint, otherID.String()), otherID, record.registrationKey(t, otherID, longPath), longPath),
		"outside_under": anchoredCursor(record.sealer(), fingerprint, anchorBinding(fingerprint, record.id.String()), record.id, record.registrationKey(t, record.id, outside), outside),
	} {
		t.Run(name, func(t *testing.T) {
			record.refused(t, http.MethodPost, "/api/v1/paths/query", fmt.Sprintf(`{%s,"cursor":%q}`, members, forged), apierr.CodeInvalidCursor, nil)
		})
	}

	// The same seal with an anchor in the query's scope is taken.
	inScope := anchoredCursor(record.sealer(), fingerprint, anchorBinding(fingerprint, record.id.String()), record.id, record.registrationKey(t, record.id, longPath), longPath)
	if page := record.query(t, fmt.Sprintf(`{%s,"cursor":%q}`, members, inScope)); paths(page) != "data/c" {
		t.Fatalf("the page after the anchor in scope = %s", paths(page))
	}
}

// keylessStore is the record's store but for the key of a page's last
// registration, which it leaves zero.
type keylessStore struct{ *sqlite.Store }

func (store keylessStore) QueryPaths(ctx context.Context, request storage.PathQuery) (storage.PathQueryResult, error) {
	result, err := store.Store.QueryPaths(ctx, request)
	result.LastRegistration = 0
	return result, err
}

func (store keylessStore) ListPaths(ctx context.Context, list storage.PathList) (storage.PathListPage, error) {
	page, err := store.Store.ListPaths(ctx, list)
	page.LastRegistration = 0
	return page, err
}

// TestAPageWithoutItsLastRegistrationIsAnError answers INTERNAL a page that
// has more when the store gives no key for its last registration, the
// path short or not, rather than a cursor that a long path would break.
func TestAPageWithoutItsLastRegistrationIsAnError(t *testing.T) {
	base := newTestRecord(t)
	base.backend.Store = keylessStore{base.store}
	record := queryRecord{testRecord: base, handler: NewHandler(base.backend)}
	for _, path := range []string{"data/a", "data/c"} {
		record.register(t, "work", path, `,"refresh":false`)
	}
	record.refused(t, http.MethodPost, "/api/v1/paths/query", `{"limit":1}`, apierr.CodeInternal, nil)
	record.refused(t, http.MethodGet, "/api/v1/storage/work/paths?under_path=data&limit=1", "", apierr.CodeInternal, nil)
}

// TestAContinuationOfAQueryNearlyAsLongAsABodyIsTaken pages a query whose
// filter alone is nearly as long as a body may be: the continuation, which
// repeats the filter and adds the cursor, is taken, and the same body
// with more than a cursor's length past the limit is refused with 413.
func TestAContinuationOfAQueryNearlyAsLongAsABodyIsTaken(t *testing.T) {
	record := newQueryRecord(t)
	under := strings.Repeat("u", maxBodyBytes-200)
	for _, path := range []string{under + "/a", under + "/b"} {
		record.register(t, "work", path, `,"refresh":false`)
	}

	members := fmt.Sprintf(`"filter":{"under_path":%q},"limit":1`, under)
	first := record.query(t, `{`+members+`}`)
	if first.NextCursor == nil {
		t.Fatal("the first page has no cursor")
	}
	status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", fmt.Sprintf(`{%s,"cursor":%q}`, members, *first.NextCursor))
	if status != http.StatusOK || !strings.Contains(string(answer), `/b"`) {
		t.Fatalf("the continuation = %d %.200s", status, answer)
	}

	padded := fmt.Sprintf(`{%s,"cursor":%q}%s`, members, *first.NextCursor, strings.Repeat(" ", 400))
	if status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", padded); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("a continuation past the limit but for its cursor = %d %.200s", status, answer)
	}
	if status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", `{`+members+`}`+strings.Repeat(" ", 400)); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("a first page past the limit = %d %.200s", status, answer)
	}
}

// TestAContinuationOfAQueryExactlyAsLongAsABodyIsTaken pages a query whose
// first body is exactly as long as a body may be: its continuation, which
// adds the cursor member, is taken. A first body one byte longer is
// refused with 413.
func TestAContinuationOfAQueryExactlyAsLongAsABodyIsTaken(t *testing.T) {
	record := newQueryRecord(t)
	shell := `{"filter":{"under_path":""},"limit":1}`
	under := strings.Repeat("u", maxBodyBytes-len(shell))
	for _, path := range []string{under + "/a", under + "/b"} {
		// The path is too long to register in a body of its own.
		if _, err := record.backend.Service.CreatePath(t.Context(), record.id, path, storage.PathPatch{}); err != nil {
			t.Fatal(err)
		}
	}

	members := fmt.Sprintf(`"filter":{"under_path":%q},"limit":1`, under)
	if body := `{` + members + `}`; len(body) != maxBodyBytes {
		t.Fatalf("the first body is %d bytes", len(body))
	}
	first := record.query(t, `{`+members+`}`)
	if first.NextCursor == nil {
		t.Fatal("the first page has no cursor")
	}
	status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", fmt.Sprintf(`{%s,"cursor":%q}`, members, *first.NextCursor))
	if status != http.StatusOK || !strings.Contains(string(answer), `/b"`) {
		t.Fatalf("the continuation = %d %.200s", status, answer)
	}

	longer := fmt.Sprintf(`{"filter":{"under_path":%q},"limit":1}`, under+"u")
	if status, answer := record.call(t, http.MethodPost, "/api/v1/paths/query", longer); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("a first body one byte past the limit = %d %.200s", status, answer)
	}
}
