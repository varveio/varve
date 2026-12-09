// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

// TestReadingLiveAsksWhetherTheServerIsReadOnly asks readingLive about a
// storage with no inventory in use, at an endpoint, before anything else
// of the session has read the record: it reads the record itself, so a
// read-only server is not read live and any other is, whatever was asked
// first. The record is read once for the session.
func TestReadingLiveAsksWhetherTheServerIsReadOnly(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		reads := 0
		endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/record" {
				t.Errorf("%s %s, want only the record read", r.Method, r.URL.Path)
			}
			reads++
			w.Header().Set("Content-Type", "application/json")
			if readOnly {
				_, _ = w.Write([]byte(`{"server": {"read_only": true}}`))
			} else {
				_, _ = w.Write([]byte(`{"server": {"read_only": false}}`))
			}
		}))
		client, err := apiv1.NewClientWithResponses(endpoint.URL + "/api/v1")
		if err != nil {
			t.Fatal(err)
		}
		command := &cobra.Command{}
		command.SetContext(t.Context())
		s := &session{command: command, client: client, endpoint: endpoint.URL, machines: map[string]apiv1.Machine{}, target: &resolved{}}

		if live := s.readingLive(); live == readOnly {
			t.Errorf("read-only %t: readingLive = %t before the record was read", readOnly, live)
		}
		if s.noInventoryLive(t.Context(), *s.target) == readOnly || s.serverReadOnly(t.Context()) != readOnly {
			t.Errorf("read-only %t: noInventoryLive and serverReadOnly do not say so", readOnly)
		}
		if reads != 1 {
			t.Errorf("read-only %t: the record was read %d times, want once", readOnly, reads)
		}
		endpoint.Close()
	}
}
