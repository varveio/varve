import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { unlistedCost, UnlistedCostNote } from "./PathCost";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const LISTED = "2026-11-24T03:10:00.123456789Z";
const nothing = { kind: null, observed_at: LISTED };

it("knows no cost where the inventory lists nothing and the path was measured after it, as show says", () => {
  expect(unlistedCost(nothing, { kind: "prefix", observed_at: "2026-11-24T03:10:00.123456790Z" })).toBe("measured");
  // Measured before the listing ended, the inventory's nothing is a real zero.
  expect(unlistedCost(nothing, { kind: "prefix", observed_at: LISTED })).toBeUndefined();
  expect(unlistedCost(nothing, { kind: "absent", observed_at: "2026-11-25T00:00:00Z" })).toBeUndefined();
  // A path never refreshed has the inventory's zero, as show prices it.
  expect(unlistedCost(nothing, { kind: null, observed_at: null })).toBeUndefined();
  // Where the inventory lists something there, it prices it.
  expect(unlistedCost({ kind: "prefix", observed_at: LISTED }, { kind: "prefix", observed_at: "2026-11-25T00:00:00Z" })).toBeUndefined();
});

it("says why the cost is not known, with no command, and reads nothing", () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);
  render(<UnlistedCostNote reason="measured" usage={nothing} />);
  const note = screen.getByRole("note", { name: "Cost" });
  expect(note.textContent).toBe("Cost not known: the inventory as of 24 Nov 2026, 03:10 UTC lists nothing here, and the path was measured after it.");
  expect(within(note).queryByRole("button")).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});
