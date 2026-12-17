import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useServerAccess } from "../app/access";
import { fakeAPI, storyAnswers } from "../test/v1";
import { unlistedCost, UnlistedCostNote } from "./PathCost";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const LISTED = "2026-11-24T03:10:00.123456789Z";
const nothing = { kind: null, observed_at: LISTED };

it("knows no cost where the inventory lists nothing and the path is newer than it, as show says", () => {
  const never = { kind: null, observed_at: null };
  expect(unlistedCost(nothing, { ...never, registered_at: "2026-11-24T03:10:00.123456790Z" })).toBe("registered");
  // Registered before the listing ended, the inventory's nothing is a real zero.
  expect(unlistedCost(nothing, { ...never, registered_at: LISTED })).toBeUndefined();
  expect(unlistedCost(nothing, { kind: "prefix", observed_at: "2026-11-25T00:00:00Z", registered_at: LISTED })).toBe("measured");
  expect(unlistedCost(nothing, { kind: "absent", observed_at: "2026-11-25T00:00:00Z", registered_at: LISTED })).toBeUndefined();
  // Where the inventory lists something there, it prices it.
  expect(unlistedCost({ kind: "prefix", observed_at: LISTED }, { ...never, registered_at: "2026-11-25T00:00:00Z" })).toBeUndefined();
});

/** Access shows which server the record's read says this is, so a test can wait until it is known. */
function Access() {
  return <output>{useServerAccess()}</output>;
}

/**
 * renderNote renders the note of `projects/new/`, registered after the inventory of a Bucket read
 * live (`live`) whose inventory is managed or imported (`ownership`), and whose stored figures are
 * counted, or none of them (`counted`): the summary of its paths has a file count, or none.
 */
function renderNote(readOnly: boolean, live: boolean, ownership = "managed", counted = true) {
  const summary = { path_count: 2, file_count: counted ? 10 : null, unobserved_count: 1, uncounted_count: counted ? 0 : 2, counted_above_count: 0, truncated_count: 0 };
  const api = fakeAPI({
    ...storyAnswers({ readOnly }),
    "/api/v1/inventories/inv_1": { id: "inv_1", ownership, scope_prefix: null },
    "/api/v1/paths/query": { items: [], next_cursor: null, summary },
  });
  render(<QueryClientProvider client={new QueryClient()}>
    <Access />
    <UnlistedCostNote path="projects/new/" reason="registered" storage={{ id: "bk_1", slug: "atlas", live_listing: live, inventory_id: "inv_1" }} usage={nothing} />
  </QueryClientProvider>);
  return api;
}

it("gives the step that measures a path registered after the inventory: a refresh where the Bucket is read live", async () => {
  const { fetcher } = renderNote(false, true);
  const note = screen.getByRole("note", { name: "Cost" });
  expect(note.textContent).toMatch(/^Cost not known: the inventory as of 24 Nov 2026, 03:10 UTC lists nothing here, and the path was registered after it\./);
  expect(await within(note).findByRole("button", { name: "Copy command: varve refresh atlas:projects/new/" })).toBeTruthy();
  expect(within(note).getByText("To measure it:")).toBeTruthy();
  // The step is chosen from the record alone: no usage, no listing.
  expect(fetcher.mock.calls.map(([input]) => String(input)).filter((url) => url.includes("/usage"))).toEqual([]);
});

it("gives no step where no one command gives the path figures", async () => {
  // Not read live, a new inventory would need a count after it; an imported inventory takes no
  // refresh; and where the Bucket's stored figures were never counted, one refresh counts none, as
  // show says.
  for (const [live, ownership, counted] of [[false, "managed", true], [true, "external", true], [true, "managed", false]] as const) {
    const { fetcher } = renderNote(false, live, ownership, counted);
    await waitFor(() => expect(fetcher.mock.calls.map(([input]) => String(input))).toContain("/api/v1/inventories/inv_1"));
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(within(screen.getByRole("note", { name: "Cost" })).queryByRole("button")).toBeNull();
    cleanup();
  }
});

it("says why the cost is not known on a read-only server, with no step", async () => {
  renderNote(true, true);
  const note = screen.getByRole("note", { name: "Cost" });
  // Once the record's read says which server this is, a step would show.
  expect(await screen.findByText("read-only")).toBeTruthy();
  expect(within(note).getByText(/Cost not known/)).toBeTruthy();
  expect(within(note).queryByRole("button")).toBeNull();
});
