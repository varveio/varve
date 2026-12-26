import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { unlistedCost, UnlistedCostNote } from "./PathCost";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const LISTED = "2026-11-24T03:10:00.123456789Z";
const nothing = { kind: null, observed_at: LISTED, current_through: LISTED };

it("knows no cost where the inventory lists nothing and the path is newer than it, as show says", () => {
  const never = { kind: null, current_through: null };
  expect(unlistedCost(nothing, { ...never, registered_at: "2026-11-24T03:10:00.123456790Z" })).toBe("registered");
  // Registered before the listing ended, the inventory's nothing is a real zero.
  expect(unlistedCost(nothing, { ...never, registered_at: LISTED })).toBeUndefined();
  expect(unlistedCost(nothing, { kind: "prefix", current_through: "2026-11-25T00:00:00Z", registered_at: LISTED })).toBe("measured");
  expect(unlistedCost(nothing, { kind: "absent", current_through: "2026-11-25T00:00:00Z", registered_at: LISTED })).toBeUndefined();
  // A store's own report is current through a time before the one it states.
  const report = { ...nothing, current_through: "2026-11-22T03:10:00.123456789Z" };
  expect(unlistedCost(report, { ...never, registered_at: "2026-11-23T00:00:00Z" })).toBe("registered");
  expect(unlistedCost(report, { kind: "prefix", current_through: "2026-11-23T00:00:00Z", registered_at: LISTED })).toBe("measured");
  // Where the inventory lists something there, it prices it.
  expect(unlistedCost({ kind: "prefix", current_through: LISTED }, { ...never, registered_at: "2026-11-25T00:00:00Z" })).toBeUndefined();
});

it("says why the cost is not known, with no command, and reads nothing", () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);
  render(<UnlistedCostNote reason="registered" usage={nothing} />);
  const note = screen.getByRole("note", { name: "Cost" });
  expect(note.textContent).toBe("Cost not known: the inventory current through 24 Nov 2026, 03:10 UTC lists nothing here, and the path was registered after it.");
  expect(within(note).queryByRole("button")).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});
