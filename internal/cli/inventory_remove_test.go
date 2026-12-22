// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

func TestInventoryRemove(t *testing.T) {
	const deleteRoute = "DELETE /api/v1/inventories/" + standInInventoryID

	t.Run("a managed inventory", func(t *testing.T) {
		server, stand := serveRoutes(t, map[string][]standInAnswer{deleteRoute: {ok(standInNotUsed)}, workByID: {ok(standInWork)}})
		runAgainst(t, server, "inventory", "remove", standInInventoryID).check(t, commandRun{stdout: "Removed inventory inv_d6jf8q0fctc5g3p2m7k0 of work\n"})
		sameWrites(t, stand, deleteRoute)
	})

	t.Run("an external inventory is left where it is", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{deleteRoute: {ok(standInExternal)}, workByID: {ok(standInWork)}})
		runAgainst(t, server, "inventory", "remove", standInInventoryID).check(t, commandRun{
			stdout: "Removed inventory inv_d6jf8q0fctc5g3p2m7k0 of work\n  left where it is: s3://example-inventories/work/\n",
		})
	})

	t.Run("the one in use is refused", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			deleteRoute: {refusal(409, "INVENTORY_IN_USE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
			workByID:    {ok(standInWork)},
		})
		runAgainst(t, server, "inventory", "remove", standInInventoryID).check(t, commandRun{
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 is the inventory in use for work\n" +
				"  to use another: varve inventory use INVENTORY\n" +
				"  to use none: varve storage edit work --no-inventory\n",
			exit: 1,
		})
	})

	t.Run("one being listed is refused", func(t *testing.T) {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			deleteRoute: {refusal(409, "INVENTORY_ACTIVE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`)},
			workByID:    {ok(standInWork)},
		})
		runAgainst(t, server, "inventory", "remove", standInInventoryID).check(t, commandRun{
			stderr: "error: work is being listed (inv_d6jf8q0fctc5g3p2m7k0)\n" +
				"  to stop that listing: varve inventory cancel inv_d6jf8q0fctc5g3p2m7k0\n",
			exit: 1,
		})
	})
}
