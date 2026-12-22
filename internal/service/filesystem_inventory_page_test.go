// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

type fullLevelReader struct {
	explore.InventoryReader
}

func (reader fullLevelReader) ListFilesystemInventoryChildren(ctx context.Context, filesystem storage.FilesystemRecord, handle storage.InventoryHandleRecord, request storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	request.DeferTotals = false
	return reader.InventoryReader.ListFilesystemInventoryChildren(ctx, filesystem, handle, request)
}

func TestInventoryNamePageBytes(t *testing.T) {
	for _, fixture := range []string{swathtest.LocalEntries, swathtest.LocalNames, "wide-root"} {
		t.Run(fixture, func(t *testing.T) {
			h := newBrowseHarness(t)
			id, root := h.record.InventoryFilesystemID(t)
			if fixture == "wide-root" {
				swathtest.WriteMachineFiles(t, root, map[string]int{"10000": 1, "10001": 2, "10002": 3, "10003": 4, "files/0": 5, "files/1": 6})
				if got := h.record.ListInventory(t, id.String()); !got.InUse {
					t.Fatal(got)
				}
			} else {
				seedGroupInventory(t, h.record.backend, id, swathtest.LocalAt(t, fixture, root))
			}
			backend := h.record.backend
			backend.Explore = teststorage.NewExplore(h.record.store, explore.Readers{Buckets: fullLevelReader{h.source}}, nil)
			full := NewAPIHandler(backend)
			selected := NewAPIHandler(h.record.backend)
			// Each service signs its own cursors, so each follows its own and
			// the pages are compared without them.
			for _, direction := range []string{"asc", "desc"} {
				query := url.Values{"direction": {direction}, "sort": {"name"}, "limit": {"2"}}
				fullQuery, selectedQuery := query, url.Values{"direction": {direction}, "sort": {"name"}, "limit": {"2"}}
				for {
					read := func(handler http.Handler, query url.Values) (*httptest.ResponseRecorder, apiv1.EntryPage) {
						recorder := httptest.NewRecorder()
						handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/storage/"+id.String()+"/entries?"+query.Encode(), nil))
						var page apiv1.EntryPage
						if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
							t.Fatalf("%d %s: %v", recorder.Code, recorder.Body, err)
						}
						return recorder, page
					}
					before, fullPage := read(full, fullQuery)
					after, selectedPage := read(selected, selectedQuery)
					beforeBody := bytes.Replace(before.Body.Bytes(), []byte(cursorText(fullPage.NextCursor)), nil, 1)
					afterBody := bytes.Replace(after.Body.Bytes(), []byte(cursorText(selectedPage.NextCursor)), nil, 1)
					if before.Code != 200 || after.Code != 200 || (fullPage.NextCursor == nil) != (selectedPage.NextCursor == nil) || !bytes.Equal(beforeBody, afterBody) {
						t.Fatalf("%s: full %d %s, selected %d %s", query.Encode(), before.Code, before.Body, after.Code, after.Body)
					}
					if selectedPage.NextCursor == nil {
						break
					}
					fullQuery.Set("cursor", *fullPage.NextCursor)
					selectedQuery.Set("cursor", *selectedPage.NextCursor)
				}
			}
		})
	}
}

// cursorText is a page's next cursor as its body has it, "" for none.
func cursorText(cursor *string) string {
	if cursor == nil {
		return "\x00"
	}
	return `"` + *cursor + `"`
}
