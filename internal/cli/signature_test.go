// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const signatureRefusal = "Remove the signature query from the address and try again."

func TestRefuseTypedSignature(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	for _, tc := range []struct {
		name string
		args []string
		word string
	}{
		{"register", []string{"register", "WORD"}, "s3://b/k?X-Amz-Signature=demo/part"},
		{"edit", []string{"edit", "WORD", "--description", "new"}, "gs://b/k?x-goog-signature=demo"},
		{"tag", []string{"tag", "WORD", "k=v"}, "s3://b/k?SIG="},
		{"untag", []string{"untag", "WORD", "k"}, "s3://b/k?sig"},
		{"unregister", []string{"unregister", "WORD"}, "s3://b/k?sig=x"},
		{"refresh", []string{"refresh", "WORD"}, "s3://b/k?sig=x"},
		{"summary", []string{"summary", "WORD"}, "s3://b/k?sig=x"},
		{"du", []string{"du", "WORD"}, "s3://b/k?sig=x"},
		{"show", []string{"show", "WORD"}, "HTTPS://user:demo@b/k?view=full&X-GOOG-SIGNATURE="},
		{"show-file-drive", []string{"show", "WORD"}, "file:///C:/work/a?sig=DEMO_TOKEN/../a"},
		{"show-file-unc", []string{"show", "WORD"}, "file:////srv/share/public/a?sig=DEMO_TOKEN/long_component/.."},
		{"ls", []string{"ls", "WORD"}, "s3://b/k?x-amz-signature="},
		{"find", []string{"find", "WORD"}, "s3://b/k?sig=x"},
		{"search", []string{"search", "term", "--in", "WORD"}, "s3://b/k?sig=x"},
		{"status", []string{"status", "--under", "WORD"}, "s3://b/k?sig=x"},
		{"relink-source", []string{"relink", "WORD", "archive:new"}, "s3://b/old?sig=x"},
		{"relink-destination", []string{"relink", "archive:old", "WORD"}, "s3://b/new?sig=x"},
		{"add-bucket", []string{"storage", "add", "WORD"}, "s3://b?SIG="},
		{"show-storage", []string{"storage", "show", "WORD"}, "s3://b?sig=x"},
		{"add-filesystem", []string{"storage", "add", "WORD"}, "file:///mnt/disk?sig=x"},
		{"edit-path", []string{"storage", "edit", "archive", "--path", "WORD"}, "file:///mnt/disk?sig=x"},
		{"import-location", []string{"inventory", "import", "archive", "WORD"}, "az://a/b/list?sig=x"},
		{"import-storage", []string{"inventory", "import", "WORD", "/listing"}, "s3://b?sig=x"},
		{"create-inventory", []string{"inventory", "create", "WORD"}, "gs://b?sig=x"},
		{"list-inventory", []string{"inventory", "list", "WORD"}, "s3://b?sig=x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--verbose"}
			for _, arg := range tc.args {
				if arg == "WORD" {
					arg = tc.word
				}
				args = append(args, arg)
			}
			before := requests.Load()
			human := runAgainst(t, server, args...)
			machine := runAgainst(t, server, append(args, "-o", "json")...)
			if after := requests.Load(); after != before {
				t.Errorf("sent %d requests for a signed address", after-before)
			}
			if human.exit != 2 || human.stdout != "" || !strings.Contains(human.stderr, signatureRefusal+"\n  see: varve ") || strings.Contains(human.stderr, "://") {
				t.Errorf("text refusal = %+v", human)
			}
			var body struct {
				Error struct {
					Code    string
					Message string
					Details map[string]any
				}
			}
			if err := json.Unmarshal([]byte(machine.stderr), &body); err != nil ||
				machine.exit != 2 || machine.stdout != "" || body.Error.Code != "INVALID_REQUEST" ||
				body.Error.Message != signatureRefusal || body.Error.Details == nil || len(body.Error.Details) != 0 {
				t.Errorf("JSON refusal = %+v", machine)
			}
		})
	}
}

func TestRegisterRefusesSignatureBeforeBatchInput(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	for _, args := range [][]string{
		{"register", "s3://b/k?sig=x", "-f", "-"},
		{"register", "file:///C:/work/a?sig=DEMO_TOKEN/../a", "-f", "-"},
		{"register", "file:///C:/work/a?sig=DEMO_TOKEN/../a", "-f", "-", "--dry-run"},
	} {
		got := runWithStdin(t, server, "", args...)
		got.check(t, commandRun{
			stderr: "error: " + signatureRefusal + "\n  see: varve register --help\n",
			exit:   2,
		})
	}
	if len(stand.sent) != 0 {
		t.Errorf("sent %d requests for a signed address, want none", len(stand.sent))
	}
}

func TestSignatureLikePathNames(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"

	for _, word := range []string{
		"s3://fixture-bucket/report?",
		"s3://fixture-bucket/report?designature=x",
		"s3://fixture-bucket/report#fragment?sig=x",
		"s3://fixture-bucket/report%3Fsig=x",
		"sample:report?sig=x",
	} {
		t.Run(word, func(t *testing.T) {
			routes := lsRedactRoutes(nil, nil)
			routes["GET /api/v1/storage/sample"] = []standInAnswer{ok(lsRedactBucket)}
			routes["GET /api/v1/storage/"+id+"/path"] = []standInAnswer{
				ok(`{"path":"report?sig=x\t","registered_at":"2026-11-24T03:10:00Z"}`),
			}
			server, _ := serveRoutes(t, routes)
			got := runAgainst(t, server, "show", word)
			if got.exit != 0 || !strings.Contains(got.stdout, `sample:report?sig=x\u{9}`) {
				t.Errorf("show literal or stored name = %+v", got)
			}
		})
	}
}

func TestImportUnreadScheme(t *testing.T) {
	server, stand := serveRoutes(t, nil)
	for _, tc := range []struct{ word, shown string }{
		{"https://example.com/x?view=full", "https://example.com/x?view=full"},
		{"https://u:p@example.com/x@y?view=full#tail", "https://[redacted]@example.com/x@y?view=full#tail"},
	} {
		message := tc.shown + " has a scheme Varve does not read"
		runAgainst(t, server, "inventory", "import", "archive", tc.word).check(t, commandRun{
			exit:   2,
			stderr: "error: " + message + "\n  see: varve inventory import --help\n",
		})
		got := runAgainst(t, server, "inventory", "import", "archive", tc.word, "-o", "json")
		if got.exit != 2 || !strings.Contains(got.stderr, `"message": "`+message+`"`) {
			t.Errorf("unread LOCATION JSON = %+v", got)
		}
	}
	sameWrites(t, stand)
}
