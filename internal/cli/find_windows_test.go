// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestFindNativeWindowsMachineScope checks the wire path for a local Windows operand.
func TestFindNativeWindowsMachineScope(t *testing.T) {
	const native = `D:\work`
	const wire = "/D:/work"
	server, _ := serveRoutes(t, nil)
	client, err := apiv1.NewClientWithResponses(server.URL + "/api/v1/")
	if err != nil {
		t.Fatal(err)
	}

	s := &session{
		app:    &app{host: thisHost()},
		client: client,
		record: &apiv1.Record{OwnMachine: &apiv1.Machine{ID: "mch_d6jc2rofctc5g3p2m7f0", Slug: "host"}},
	}
	var filter apiv1.PathFilter
	typed := typedTarget{word: native, form: formLocal, local: native, windows: true}
	if err := s.scopeQuery(t.Context(), typed, &filter); err != nil {
		t.Fatal(err)
	}
	if filter.Machine == nil || filter.Machine.Path == nil || *filter.Machine.Path != wire {
		t.Fatalf("machine filter = %+v, want %q", filter.Machine, wire)
	}
}
