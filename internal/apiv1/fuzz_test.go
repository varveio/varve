// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"encoding/json"
	"testing"
)

// fuzzBodies make each request body the server decodes, empty.
var fuzzBodies = []func() json.Unmarshaler{
	func() json.Unmarshaler { return new(CreatePathRequest) },
	func() json.Unmarshaler { return new(PathPatch) },
	func() json.Unmarshaler { return new(PathQuery) },
	func() json.Unmarshaler { return new(PathBatchRequest) },
	func() json.Unmarshaler { return new(CreateStorageRequest) },
	func() json.Unmarshaler { return new(StoragePatch) },
	func() json.Unmarshaler { return new(WriteMarkerRequest) },
	func() json.Unmarshaler { return new(MachinePatch) },
	func() json.Unmarshaler { return new(RefreshRequest) },
	func() json.Unmarshaler { return new(CreateInventoryRequest) },
	func() json.Unmarshaler { return new(ReserveDropOffRequest) },
	func() json.Unmarshaler { return new(CommitInventoryRequest) },
	func() json.Unmarshaler { return new(AnalyzeInventoryRequest) },
	func() json.Unmarshaler { return new(CreateCloudAccountRequest) },
	func() json.Unmarshaler { return new(CloudAccountPatch) },
}

// FuzzStrictBody reads any bytes as each request body. The check for a
// member given twice refuses nothing a JSON encoder writes, and a body
// decodes only when it is one JSON value, with nothing after it. A body
// that decodes encodes as the client sends it, which decodes again to the
// same encoding.
func FuzzStrictBody(f *testing.F) {
	for _, body := range []string{
		`{}`, `{"path":null}`, `{"path":""}`, `{"path":"a/b"}`, `{"items":null}`, `{"items":[]}`,
		`{"items":[{}]}`, `{"items":[{"path":""}]}`, `{"filter":{"machine":{}}}`,
		`{"filter":{"machine":{"id":""}}}`, `{"items":[{"path":"a"}],"atomic":true}`,
		`{"items":[{"path":"a"}],"dry_run":null}`, `{"filter":null}`, `{"include":["items"]}`,
		`{"sort":"path"}`, `{"direction":"asc"}`, `{"limit":5}`, `{"cursor":"next"}`,
		`{"group_by":["project"]}`, `{"group_sort":"paths"}`, `{"group_limit":3}`,
		`{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0","path":"/work"}}}`,
		`{"filter":{"registered_at":{"extra":true}}}`, `{"filter":{"size_bytes":{"extra":true}}}`,
		`{"filter":{"extra":true}}`, `{"path":"a","refresh":null}`,
		`{"filter":{"registered_at":{"after":"2026-11-01T00:00:00.000000000Z"}}}`,
		`null`, `[]`, `"x"`, `1e999`, `{"Slug":"a"}`, `{"slug":"a","name":"b"}`, `{"slug":null}`,
		`{"refresh":null,"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r"}}`, `{"live_listing":"yes"}`,
		`{"tags":{"team":null}}`, `{"tags":{"site":"x","team":5}}`, `{"tags":"team"}`, `{"kind":"bucket","protocol":"s3","settings":null}`,
		`{"kind":"bucket","protocol":"s3","settings":{"bucket":"b"}}`, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","Region":"r"}}`,
		`{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r","profile":null}}`, `{"kind":"bucket","protocol":"gcs","settings":{}}`,
		`{"kind":"bucket","protocol":"gcs","settings":{"bucket":"b","location":null}}`, `{"kind":"bucket","protocol":"azure_blob","settings":{"storage_account":"a"}}`,
		`{"kind":"bucket","protocol":"azure_blob","settings":{"storage_account":"a","container":"c","tier":"hot"}}`, `{"kind":"filesystem","settings":{}}`,
		`{"kind":"filesystem","settings":{"path":"/x","write_marker":null}}`, `{"live_listing":null}`, `{"slug":5}`,
		`{"inventory_id":5}`, `{"tags":{"site":null,"team":true}}`, `{"kind":"bucket","protocol":"s3","settings":{"region":null}}`,
		`{"kind":"bucket","protocol":"s3","settings":{"endpoint_url":"https://x"}}`, `{"kind":"bucket","protocol":"gcs","settings":{"data_locations":"us"}}`,
		`{"tags":{"team":null,"team":"ops"}}`, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r"},"slug":"a","slug":"b"}`,
		`{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r","bucket":"c"}}`, `{"slug":null,"slug":"cold"}`,
		`{"path":"a"} {}`, `{"path":"a"}x`, `{"path":"a"`,
	} {
		f.Add([]byte(body))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if !json.Valid(data) {
			// What is not JSON is left to the check of its syntax; this
			// only must not crash.
			_ = RepeatedMember(data, "")
		} else {
			// A number is kept as its text: JSON has no limit on its size.
			decoder := json.NewDecoder(bytes.NewReader(data))
			decoder.UseNumber()
			var value any
			if err := decoder.Decode(&value); err != nil {
				t.Fatalf("valid JSON %q does not decode: %v", data, err)
			}
			encoded, err := json.Marshal(value)
			if err != nil {
				t.Fatalf("encode %q: %v", data, err)
			}
			if err := RepeatedMember(encoded, ""); err != nil {
				t.Fatalf("RepeatedMember(%q), the encoding of %q, = %v", encoded, data, err)
			}
		}

		for _, body := range fuzzBodies {
			checkStrictBody(t, data, body)
		}
	})
}

// checkStrictBody decodes data into a new body as the body's own UnmarshalJSON
// does, without encoding/json's check of the whole input first.
func checkStrictBody(t *testing.T, data []byte, body func() json.Unmarshaler) {
	first := body()
	if err := first.UnmarshalJSON(data); err != nil {
		return
	}
	if !json.Valid(data) {
		t.Fatalf("%T accepted %q, which is not one JSON value", first, data)
	}

	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("%T accepted %q, which does not encode: %v", first, data, err)
	}
	second := body()
	if err := json.Unmarshal(encoded, second); err != nil {
		t.Fatalf("%T accepted %q, whose encoding %q is refused: %v", first, data, encoded, err)
	}
	again, err := json.Marshal(second)
	if err != nil || !bytes.Equal(again, encoded) {
		t.Fatalf("%T accepted %q, encoded as %q, which decodes and encodes as %q, %v", first, data, encoded, again, err)
	}
}
