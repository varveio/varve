// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestManagedInventoryRetentionThroughCreate(t *testing.T) {
	home, _ := seedHome(t)
	run := func(args ...string) []byte {
		t.Helper()
		output, err := varveProcess(t, string(home), args).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, output)
		}
		return output
	}

	for _, step := range []struct {
		retention string
		want      int
	}{
		{"all", 1},
		{"all", 2},
		{"all", 3},
		{"latest", 1},
	} {
		run("storage", "edit", "work", "--inventory-retention", step.retention)
		var created apiv1.CreateInventoryResult
		if err := json.Unmarshal(run("inventory", "create", "work", "-o", "json"), &created); err != nil {
			t.Fatal(err)
		}
		var list apiv1.InventoryPage
		if err := json.Unmarshal(run("inventory", "list", "work", "-o", "json"), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != step.want {
			t.Fatalf("after inventory create under %s: got %d inventories, want %d", step.retention, len(list.Items), step.want)
		}
		if created.Inventory.ID == "" || list.Items[0].ID != created.Inventory.ID {
			t.Fatalf("newest inventory = %q, want created inventory %q", list.Items[0].ID, created.Inventory.ID)
		}
	}
}
