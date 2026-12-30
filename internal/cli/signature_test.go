// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

const signatureRefusal = "Remove the signature query from the address and try again."

// TestRefuseTypedSignature checks that an address typed with a signature
// query is refused as a mistake of the command line before any request,
// in text and in JSON, with nothing of the address in the text: before
// register reads its batch input too.
func TestRefuseTypedSignature(t *testing.T) {
	server, stand := serveRoutes(t, nil)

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
		{"patterns", []string{"patterns", "WORD"}, "s3://b/k?sig=x"},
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
		{"register-batch", []string{"register", "WORD", "-f", "-"}, "s3://b/k?sig=x"},
		{"register-batch-file-drive", []string{"register", "WORD", "-f", "-"}, "file:///C:/work/a?sig=DEMO_TOKEN/../a"},
		{"fragment", []string{"ls", "WORD"}, "s3://b/k#X-Amz-Signature=demo"},
		{"fragment-with-a-query", []string{"show", "WORD"}, "s3://fixture-bucket/report#fragment?sig=x"},
		{"encoded", []string{"show", "WORD"}, "s3://fixture-bucket/report%3Fsig=x"},
		{"encoded-twice", []string{"ls", "WORD"}, "gs://b/k%253FX%2DGoog%2DSignature%3Ddemo"},
		{"session-token", []string{"ls", "WORD"}, "s3://b/k?X-Amz-Security-Token=demo"},
		{"signature-version-2", []string{"storage", "add", "WORD"}, "s3://b/k?AWSAccessKeyId=a&Signature=demo"},
		{"delegation-token", []string{"ls", "WORD"}, "hdfs://nn/p?delegation=demo"},
		{"one-slash", []string{"ls", "WORD"}, "s3:/b/k?X-Amz-Signature=demo"},
		{"no-slash", []string{"storage", "add", "WORD"}, "s3:b/k?X-Amz-Signature=demo"},
		{"register-batch-dry-run", []string{"register", "WORD", "-f", "-", "--dry-run"}, "file:///C:/work/a?sig=DEMO_TOKEN/../a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--verbose"}
			for _, arg := range tc.args {
				if arg == "WORD" {
					arg = tc.word
				}
				args = append(args, arg)
			}
			command := tc.args[0]
			if command == "storage" || command == "inventory" {
				command += " " + tc.args[1]
			}
			// Only what takes a TARGET can name the key by its storage.
			step := "  to name a key that holds this text: type STORAGE:KEY, as in archive:report?token=x\n"
			if strings.HasPrefix(command, "storage ") || strings.HasPrefix(command, "inventory ") {
				step = ""
			}
			runAgainstInput(t, server, "", args...).check(t, commandRun{
				stderr: "error: " + signatureRefusal + "\n" + step + "  see: varve " + command + " --help\n",
				exit:   exitUsage,
			})
			machine := runAgainstInput(t, server, "", append(args, "-o", "json")...)
			const want = `{"error": {"code": "INVALID_REQUEST", "message": "` + signatureRefusal + `", "details": {}, "request_id": null}}`
			if machine.exit != exitUsage || machine.stdout != "" || !sameJSON(t, machine.stderr, want) {
				t.Errorf("JSON refusal = %+v, want exit %d and %s", machine, exitUsage, want)
			}
			if len(stand.sent) != 0 {
				t.Errorf("sent %d requests for a signed address", len(stand.sent))
			}
		})
	}
}

func TestSignatureLikePathNames(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"

	for _, word := range []string{
		"s3://fixture-bucket/report?",
		"s3://fixture-bucket/report?designature=x",
		"s3://fixture-bucket/report#fragment?design=x",
		"s3://fixture-bucket/report%3Fdesign=x",
		"s3://fixture-bucket/tok/clip&sr=44100.wav",
		"s3://fixture-bucket/tok;token=x/clip%26sig=x",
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
