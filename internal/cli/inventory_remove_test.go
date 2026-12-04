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

// TestInventoryOperand checks that only a canonical inventory ID is sent:
// a letter past v, or a last character other than 0 or g, names no
// inventory and is refused before any request. An ID in uppercase, wholly
// or in part, is sent in its canonical lowercase spelling.
func TestInventoryOperand(t *testing.T) {
	const deleteRoute = "DELETE /api/v1/inventories/" + standInInventoryID
	for _, word := range []string{"inv_D6JF8Q0FCTC5G3P2M7K0", "INV_D6JF8Q0FCTC5G3P2M7K0", "Inv_d6jf8q0fctc5g3p2m7k0"} {
		t.Run(word, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{deleteRoute: {ok(standInNotUsed)}, workByID: {ok(standInWork)}})
			runAgainst(t, server, "inventory", "remove", word).check(t, commandRun{stdout: "Removed inventory inv_d6jf8q0fctc5g3p2m7k0 of work\n"})
			sameWrites(t, stand, deleteRoute)
		})
	}

	for _, word := range []string{"inv_zzzzzzzzzzzzzzzzzzzz", "inv_d6jf8q0fctc5g3p2m7k1", "ca_d6jf8q0fctc5g3p2m7k0", "inv_d6jf8q0fctc5g3p2m7k", "İnv_d6jf8q0fctc5g3p2m7k0"} {
		t.Run(word, func(t *testing.T) {
			server, stand := serveRoutes(t, nil)
			runAgainst(t, server, "inventory", "remove", word).check(t, commandRun{
				stderr: "error: \"" + word + "\" is not an INVENTORY (inv_…)\n  see: varve inventory remove --help\n",
				exit:   2,
			})
			if len(stand.sent) != 0 {
				t.Errorf("sent %v, want no request", stand.sent)
			}
		})
	}
}
