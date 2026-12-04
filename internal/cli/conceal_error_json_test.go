// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"testing"
)

func TestLiteralRedactedNameKeepsRegisterStep(t *testing.T) {
	usePOSIXTargetGrammar(t)

	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const body = `{"error":{"code":"PATH_NOT_REGISTERED","message":"atlas[redacted] is not registered in ` + id + `","details":{"storage_id":"` + id + `","path":"atlas[redacted]","nearest_registered_path":null},"request_id":null}}`
	routes := unnamedWorkRoutes()
	routes["GET /api/v1/storage/"+id+"/path"] = []standInAnswer{{http.StatusNotFound, body}}
	server, _ := serveRoutes(t, routes)

	args := []string{"show", "file:///work/atlas[redacted]"}
	t.Setenv("VARVE_OUTPUT", "")
	const operand = "'devbox:/work/atlas[redacted]'"
	runAgainst(t, server, args...).check(t, commandRun{
		exit: 1,
		stderr: "error: devbox:/work/atlas[redacted] is not registered\n" +
			"  to register it: varve register " + operand + "\n",
	})
	for _, format := range []string{"flag", "env"} {
		t.Run(format, func(t *testing.T) {
			if format == "flag" {
				got := runAgainst(t, server, append(args, "-o", "json")...)
				if got.exit != 1 || got.stdout != "" || !sameJSON(t, got.stderr, body) {
					t.Errorf("show literal name = %+v", got)
				}
				return
			}
			t.Setenv("VARVE_OUTPUT", "json")
			got := runAgainst(t, server, args...)
			if got.exit != 1 || got.stdout != "" || !sameJSON(t, got.stderr, body) {
				t.Errorf("show literal name = %+v", got)
			}
		})
	}
}
