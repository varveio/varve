import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { PathUsage } from "../api/v1/usage";
import { renderOverviewPage } from "../test/overview-page";
import { archive, work } from "../test/v1";
import { atlasUsage, measure, unpricedCost, workUsage } from "../test/v1-usage";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const classed = {
  ...atlasUsage,
  classes: [
    { storage_class: "STANDARD", subtree: measure(10, 6_000_000_000), estimated_storage_cost: unpricedCost(measure(10, 6_000_000_000)) },
    { storage_class: "GLACIER", subtree: measure(300, 2_000_000_000), estimated_storage_cost: unpricedCost(measure(300, 2_000_000_000)) },
    { storage_class: null, subtree: measure(12, 250_000_000), estimated_storage_cost: unpricedCost(measure(12, 250_000_000)) },
  ],
} satisfies PathUsage;

/** classRows are the Storage class table's rows, each its cells' text. */
async function classRows() {
  const panel = await screen.findByRole("region", { name: "Storage classes" });
  return within(panel).getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell").map((cell) => cell.textContent));
}

it("lists a Bucket's storage classes by size with their shares, the objects with no class as No value", async () => {
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? classed : undefined, { relativePath: "atlas/", resource: { id: archive.id, slug: "archive" } });

  expect(within(await screen.findByRole("region", { name: "Storage classes" })).getByRole("button", { name: "Storage class" }).getAttribute("aria-pressed")).toBe("true");
  expect(await classRows()).toEqual([
    ["Standard", "", "5.6 GiB", "73%"],
    ["Glacier", "", "1.9 GiB", "24%"],
    ["No value", "", "238.4 MiB", "3%"],
  ]);
  expect(screen.getByText("Glacier").closest("tr")?.getAttribute("title")).toBe("300 files");
});

it("drops a class's file count from its hover past the safe integer range", async () => {
  const huge = { ...classed, classes: [{ ...classed.classes[0], subtree: measure(2 ** 53, 6_000_000_000) }] };
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? huge : undefined, { relativePath: "atlas/", resource: { id: archive.id, slug: "archive" } });

  expect(await classRows()).toEqual([["Standard", "", "5.6 GiB", "73%"]]);
  expect(screen.getByText("Standard").closest("tr")?.hasAttribute("title")).toBe(false);
});

it("shows a dash for a class's file count past the safe integer range under the files measure", async () => {
  const huge = { ...classed, classes: [{ ...classed.classes[0], subtree: measure(2 ** 53, 6_000_000_000) }] };
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? huge : undefined, { relativePath: "atlas/", resource: { id: archive.id, slug: "archive" }, search: { measure: "files" } });

  expect((await classRows())[0].slice(0, 3)).toEqual(["Standard", "", "—"]);
});

it("orders the classes by files under the files measure", async () => {
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? classed : undefined, { relativePath: "atlas/", resource: { id: archive.id, slug: "archive" }, search: { measure: "files" } });

  expect(await classRows()).toEqual([
    ["Glacier", "", "300", "93%"],
    ["No value", "", "12", "4%"],
    ["Standard", "", "10", "3%"],
  ]);
});

it("shows no storage classes for a Filesystem, whose files have none", async () => {
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? workUsage : undefined, { kind: "filesystem", resource: { id: work.id, slug: "work" } });

  await screen.findByRole("region", { name: "Folders" });
  expect(screen.queryByRole("region", { name: /What the files are|Storage classes/ })).toBeNull();
});

/** billed is a priced estimate of $1 a month with `objects_at_minimum` as given. */
function billed(objects_at_minimum: number) {
  return { monthly_usd: "1.000000", billable_bytes: 1_310_720, unpriced_objects: 0, unpriced_bytes: 0, price_basis: "provider" as const, objects_at_minimum };
}

it("says how many small files are billed at their class minimum", async () => {
  const minimum = { ...classed, estimated_storage_cost: billed(10), classes: [{ storage_class: "STANDARD_IA", subtree: measure(10, 1000), estimated_storage_cost: billed(10) }] } satisfies PathUsage;
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? minimum : undefined, { relativePath: "atlas/", resource: { id: archive.id, slug: "archive" } });

  await classRows();
  expect(screen.getByText(/10 files are smaller than their class's minimum size and billed at it\./)).toBeTruthy();
});

it("says nothing about a minimum when no file is billed at one", async () => {
  const minimum = { ...classed, estimated_storage_cost: billed(0), classes: [{ storage_class: "STANDARD", subtree: measure(10, 1000), estimated_storage_cost: billed(0) }] } satisfies PathUsage;
  renderOverviewPage((url) => url.pathname.endsWith("/usage") ? minimum : undefined, { relativePath: "atlas/", resource: { id: archive.id, slug: "archive" }, search: { measure: "cost" } });

  await classRows();
  expect(screen.queryByText(/minimum size/)).toBeNull();
});
