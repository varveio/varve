// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAnAnswerNotFromVarveIsNoFaultOfVarve points a read at a stand-in for
// a load balancer, which answers without Varve's error: the command fails
// with exit 1 and a sentence a person can act on, and never calls it a
// fault in varve.
func TestAnAnswerNotFromVarveIsNoFaultOfVarve(t *testing.T) {
	for _, test := range []struct {
		status int
		want   string
	}{
		{http.StatusNotFound, "error: no Varve server answered at %s: check the address (a server under a base path is addressed with it, e.g. https://host/path)\n"},
		{http.StatusServiceUnavailable, "error: the server is unavailable right now\n"},
	} {
		stand := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(test.status)
			_, _ = w.Write([]byte("<html>load balancer</html>"))
		}))
		run := runAgainst(t, stand, "storage", "list")
		want := commandRun{stderr: strings.Replace(test.want, "%s", stand.URL, 1), exit: 1}
		run.check(t, want)
		stand.Close()
	}
}
