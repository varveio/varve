// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
)

// FakeAzureAccount is an http.Handler standing in for an Azure Blob
// service. It answers Get Account Information and List Blobs for a
// container holding a.txt and d/b.txt, and counts the List Blobs requests in
// Listings, which must be set. The account reports a hierarchical
// namespace when Hierarchical is set, and then lists one directory at a
// time, with d and the empty directory e as entries of their own. Get Account Information is refused
// 403, with the message InformationMessage when it is set, when
// RefuseInformation is. A List Blobs request is answered RefuseStatus (400
// when unset) with the message RefuseListing when it is set.
type FakeAzureAccount struct {
	Hierarchical       bool
	RefuseInformation  bool
	InformationMessage string
	RefuseListing      string
	RefuseStatus       int
	Listings           *atomic.Int32
}

// ServeHTTP answers one request of the Blob service.
func (account FakeAzureAccount) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	w.Header().Set("x-ms-version", "2025-01-05")
	w.Header().Set("x-ms-request-id", "fake")

	switch {
	case query.Get("restype") == "account" && account.RefuseInformation:
		w.Header().Set("x-ms-error-code", "AuthorizationFailure")
		if account.InformationMessage == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, azureError, "AuthorizationFailure", account.InformationMessage)
	case query.Get("restype") == "account":
		w.Header().Set("x-ms-sku-name", "Standard_LRS")
		w.Header().Set("x-ms-account-kind", "StorageV2")
		w.Header().Set("x-ms-is-hns-enabled", fmt.Sprint(account.Hierarchical))
		w.WriteHeader(http.StatusOK)
	case query.Get("restype") == "container" && query.Get("comp") == "list" && account.RefuseListing != "":
		account.Listings.Add(1)
		status, code := http.StatusBadRequest, "InvalidQueryParameterValue"
		if account.RefuseStatus != 0 {
			status, code = account.RefuseStatus, http.StatusText(account.RefuseStatus)
		}
		w.Header().Set("x-ms-error-code", code)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		fmt.Fprintf(w, azureError, code, account.RefuseListing)
	case query.Get("restype") == "container" && query.Get("comp") == "list" && account.Hierarchical:
		account.Listings.Add(1)
		var body strings.Builder
		body.WriteString(`<?xml version="1.0" encoding="utf-8"?><EnumerationResults ContainerName="cont"><Blobs>`)
		for _, entry := range []struct{ name, element string }{
			{"a.txt", fmt.Sprintf(azureBlob, "a.txt", 3, "<ResourceType>file</ResourceType>")},
			{"d", fmt.Sprintf(azureDirectory, "d/")},
			{"d/b.txt", fmt.Sprintf(azureBlob, "d/b.txt", 5, "<ResourceType>file</ResourceType>")},
			{"e", fmt.Sprintf(azureDirectory, "e/")},
		} {
			if below, listed := strings.CutPrefix(entry.name, query.Get("prefix")); listed && !strings.Contains(below, "/") {
				body.WriteString(entry.element)
			}
		}
		body.WriteString(`</Blobs><NextMarker/></EnumerationResults>`)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, body.String())
	case query.Get("restype") == "container" && query.Get("comp") == "list":
		account.Listings.Add(1)
		var body strings.Builder
		body.WriteString(`<?xml version="1.0" encoding="utf-8"?><EnumerationResults ContainerName="cont"><Blobs>`)
		switch prefix := query.Get("prefix"); {
		case query.Get("delimiter") == "" && prefix == "":
			fmt.Fprintf(&body, azureBlob, "a.txt", 3, "")
			fmt.Fprintf(&body, azureBlob, "d/b.txt", 5, "")
		case prefix == "":
			fmt.Fprintf(&body, azureBlob, "a.txt", 3, "")
			body.WriteString(`<BlobPrefix><Name>d/</Name></BlobPrefix>`)
		case strings.HasPrefix(prefix, "d/"):
			fmt.Fprintf(&body, azureBlob, "d/b.txt", 5, "")
		}
		body.WriteString(`</Blobs><NextMarker/></EnumerationResults>`)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, body.String())
	default:
		w.Header().Set("x-ms-error-code", "UnsupportedQueryParameter")
		w.WriteHeader(http.StatusBadRequest)
	}
}

const azureError = `<?xml version="1.0" encoding="utf-8"?>` +
	`<Error><Code>%s</Code><Message>%s</Message></Error>`

const azureBlob = `<Blob><Name>%s</Name><Properties>` +
	`<Last-Modified>Mon, 01 Jan 2024 00:00:00 GMT</Last-Modified><Etag>0x8D0000000000001</Etag>` +
	`<Content-Length>%d</Content-Length><BlobType>BlockBlob</BlobType><AccessTier>Hot</AccessTier>%s` +
	`</Properties></Blob>`

const azureDirectory = `<BlobPrefix><Name>%s</Name><Properties>` +
	`<Last-Modified>Mon, 01 Jan 2024 00:00:00 GMT</Last-Modified><Etag>0x8D0000000000002</Etag>` +
	`<Content-Length>0</Content-Length><BlobType>BlockBlob</BlobType><ResourceType>directory</ResourceType>` +
	`</Properties></BlobPrefix>`
