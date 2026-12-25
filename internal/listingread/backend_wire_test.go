// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/server"
)

// openWired serves the backend open returns over home through the handler
// the command line builds.
func openWired(t *testing.T, open func() (server.Backend, func() error, error)) *apiv1.ClientWithResponses {
	t.Helper()
	backend, closeRecord, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	client, err := apiclient.Local(apiHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	return client
}
