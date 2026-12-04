// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegisterBatchPlainHTTPEndpointNote(t *testing.T) {
	const (
		id        = "bk_d6jc2u0fctc5g3p2m7hg"
		bucket    = `{"id":"` + id + `","slug":"work","kind":"bucket","protocol":"s3","settings":{"endpoint_url":"http://minio.lab.example:9000"}}`
		note      = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n  endpoint: http://minio.lab.example:9000\n"
		live      = `{"path":"atlas","status":"created","result":{"refresh":{"outcome":"succeeded","source":"live"}}}`
		failed    = `{"path":"backup","status":"created","result":{"refresh":{"outcome":"failed","source":null}}}`
		skipped   = `{"path":"atlas","status":"created","result":{"refresh":{"outcome":"skipped","source":null}}}`
		inventory = `{"path":"backup","status":"created","result":{"refresh":{"outcome":"succeeded","source":"inventory"}}}`
		unwritten = `{"path":"other","status":"failed","result":null}`
		lines     = "created work:atlas\ncreated work:backup\nfailed work:other\n"
	)
	manifest := filepath.Join(t.TempDir(), "paths.json")
	if err := os.WriteFile(manifest, []byte(`{"items":[{"path":"atlas","refresh":true},{"path":"backup","refresh":true},{"path":"other","refresh":true}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name  string
		items string
		json  bool
		want  commandRun
	}{
		{"live and failed reads, one note", live + "," + failed + "," + unwritten, false, commandRun{stdout: lines, stderr: note, exit: 1}},
		{"live read alone", live + "," + inventory + "," + unwritten, false, commandRun{stdout: lines, stderr: note, exit: 1}},
		{"failed read alone", skipped + "," + failed + "," + unwritten, false, commandRun{stdout: lines, stderr: note, exit: 1}},
		{"skipped and inventory reads", skipped + "," + inventory + "," + unwritten, false, commandRun{stdout: lines, exit: 1}},
		{"JSON", live + "," + failed + "," + unwritten, true, commandRun{exit: 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `{"storage_id":"` + id + `","items":[` + test.items + `]}`
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work":                    {ok(bucket)},
				"POST /api/v1/storage/" + id + "/paths/batch": {ok(body)},
			})

			args := []string{"register", "work:", "-f", manifest}
			if test.json {
				args = append(args, "-o", "json")
				got := runAgainst(t, server, args...)
				if got.exit != test.want.exit || got.stderr != "" || !sameJSON(t, got.stdout, body) {
					t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, the batch result, and empty stderr", got.exit, got.stdout, got.stderr)
				}
				return
			}
			runAgainst(t, server, args...).check(t, test.want)
		})
	}
}
