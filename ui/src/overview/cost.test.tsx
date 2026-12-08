import { cleanup, render } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { PathUsage } from "../api/v1/usage";
import { atlasUsage, measure } from "../test/v1-usage";
import { type Cost, costFact, CostNotes, costWords, UsdText } from "./cost";

afterEach(cleanup);

const cost = (monthly_usd: string | null, billable_bytes = 1): Cost => ({ monthly_usd, billable_bytes, unpriced_objects: 0, unpriced_bytes: 0, price_basis: monthly_usd === null ? null : "provider", objects_at_minimum: 0 });

/** usd writes an amount in the test machine's locale, whole or to the cent. */
const usd = (amount: number, digits = 0) => new Intl.NumberFormat(undefined, { currency: "USD", maximumFractionDigits: digits, minimumFractionDigits: digits, style: "currency" }).format(amount);

/** label is the whole-dollar amount UsdText shows, without its accessible name. */
function label(wire: Cost) {
  const { container } = render(<UsdText bounded={false} cost={wire} />);
  const shown = container.querySelector("[aria-hidden]")?.textContent ?? container.textContent;
  cleanup();

  return shown;
}

it("writes an estimate in whole dollars with separators and no abbreviation, rounding halves away from zero", () => {
  expect(label(cost("14209.600000"))).toBe(usd(14210));
  expect(label(cost("312.499999"))).toBe(usd(312));
  expect(label(cost("312.500000"))).toBe(usd(313));
  expect(label(cost("1234567.000000"))).toBe(usd(1234567));
  expect(label(cost("1.000000"))).toBe(usd(1));
  expect(costFact(cost("312.000000"), false)).toBe(`${usd(312, 2)} / month`);
});

it("reads under a dollar as <$1, nothing at all as $0, and an unpriced estimate as a dash", () => {
  expect(label(cost("0.999999"))).toBe(`<${usd(1)}`);
  // A positive amount the server's scale rounds to zero is still under a dollar.
  expect(label(cost("0.000000", 10))).toBe(`<${usd(1)}`);
  expect(label(cost("0.000000", 0))).toBe(usd(0));
  expect(label(cost(null, 0))).toBe("—");
  expect(costFact(cost(null, 0), false)).toBeUndefined();
});

// The cases of the CLI's TestCostLowerBoundNeverAbovePriced: the wire rounds an amount to the
// millionth, up by as much as half of one, so a lower bound of 1.000000 may have been priced below
// a dollar.
it("takes a millionth off a lower bound before rounding it down, as du does", () => {
  const shown = (wire: Cost, isBound: boolean) => {
    const { container } = render(<UsdText bounded={isBound} cost={wire} />);
    const parts = [container.querySelector("[aria-hidden]")?.textContent, container.querySelector(".visually-hidden")?.textContent];
    cleanup();

    return parts;
  };

  expect(shown(cost("1.000000"), true)).toEqual([`≥${usd(0)}`, `at least ${usd(0.99, 2)}`]);
  expect(shown(cost("1.000001"), true)).toEqual([`≥${usd(1)}`, `at least ${usd(1, 2)}`]);
  expect(shown(cost("1.000000"), false)).toEqual([usd(1), usd(1, 2)]);
  expect(shown(cost("1160.000000"), true)).toEqual([`≥${usd(1159)}`, `at least ${usd(1159.99, 2)}`]);
  expect(costFact(cost("0.000000", 0), true)).toBe(`at least ${usd(0, 2)} / month`);
});

it("gives the amount to the cent for the hover and accessible name", () => {
  expect(costFact(cost("14209.600000"), false)).toBe(`${usd(14209.6, 2)} / month`);
  expect(costFact({ ...cost("3.080000"), price_basis: "assumed" }, false)).toBe(`${usd(3.08, 2)} / month`);
  expect(costFact(cost("1.234567"), false)).toBe(`${usd(1.23, 2)} / month`);
  expect(costFact(cost("0.015000"), false)).toBe(`${usd(0.02, 2)} / month`);
  expect(costFact(cost("0.004999"), false)).toBe(`under ${usd(0.01, 2)} / month`);
  expect(costFact(cost("0.000000", 0), false)).toBe(`${usd(0, 2)} / month`);
});

/** overview is an Overview priced from S3's table with the given classes, as `getUsage` answers it. */
function overview(classes: PathUsage["classes"]): PathUsage {
  return {
    ...atlasUsage,
    pricing: { service: "aws-s3", region: "eu-west-1", dimensions: {}, currency: "USD", rates_as_of: "2026-11-24", price_basis: "provider" },
    estimated_storage_cost: cost("0.023000", 1 << 30),
    classes,
  };
}

/** notes is the text CostNotes shows for an Overview. */
function notes(answer: PathUsage) {
  const { container } = render(<CostNotes name="archive" overview={answer} />);
  const shown = container.textContent;
  cleanup();

  return shown;
}

it("says Intelligent-Tiering uses Frequent Access where a class of it prices objects that can move, as show does", () => {
  const tiered = (files: number, bytes: number) => ({ storage_class: "INTELLIGENT_TIERING", subtree: measure(files, bytes), estimated_storage_cost: cost("0.023000", bytes) });
  const standard = { storage_class: "STANDARD", subtree: measure(1, 1 << 30), estimated_storage_cost: cost("0.023000", 1 << 30) };

  expect(notes(overview([tiered(1, 1 << 30)]))).toBe("Estimated at 24 Nov 2026 list prices, in USD; bills and savings may differ. Requests, retrieval, egress, free allowances, discounts and taxes are outside the estimate. Intelligent-Tiering uses Frequent Access. A colder tier costs less.");
  expect(notes(overview([standard, tiered(2, 256 * 1024)]))).toContain(costWords.tier);
  // No Intelligent-Tiering, small objects that stay at Frequent Access, or no amount: no note.
  expect(notes(overview([standard]))).not.toContain("Intelligent-Tiering");
  expect(notes(overview([tiered(2, 256 * 1024 - 1)]))).not.toContain("Intelligent-Tiering");
  expect(notes(overview([{ ...tiered(1, 1 << 30), estimated_storage_cost: cost(null, 0) }]))).not.toContain("Intelligent-Tiering");
});

it("states the flat-namespace assumption only for a priced Azure Overview", () => {
  const sentence = "Azure rates assume a flat namespace.";
  const azure: PathUsage = {
    ...overview([]),
    pricing: { service: "azure-blob", region: "eastus", dimensions: {}, currency: "USD", rates_as_of: "2026-11-24", price_basis: "provider" },
    estimated_storage_cost: cost("0.020800", 1 << 30),
  };

  expect(notes(azure)).toContain(sentence);
  expect(notes({ ...azure, estimated_storage_cost: { ...cost(null, 0), unpriced_objects: 1, unpriced_bytes: 1 << 30 } })).not.toContain(sentence);
  expect(notes(overview([]))).not.toContain(sentence);
});

it("shows the count and size of unpriced files bare when unread entries were the only omission", () => {
  const answer = {
    ...overview([]),
    coverage: "truncated",
    unread_entries: 1,
    unread_entries_only: 1,
    estimated_storage_cost: { ...cost("0.023000"), unpriced_objects: 2, unpriced_bytes: 1100 },
  } satisfies PathUsage;

  expect(notes({ ...answer, estimated_storage_cost: { ...answer.estimated_storage_cost, price_basis: "assumed" } })).toMatch(/2 files, 1\.1 KiB have no price\. Estimated at Amazon S3 us-east-1 list prices; this endpoint's real prices may differ\.$/);
  expect(notes(answer)).toMatch(/ bills and savings may differ\. Requests, retrieval, egress, free allowances, discounts and taxes are outside the estimate\. 2 files, 1\.1 KiB have no price\.$/);
});

it("says only that nothing could be priced when the estimate has no amount", () => {
  const unknown = { storage_class: "UNKNOWN_CLASS", subtree: measure(1, 1 << 30), estimated_storage_cost: { ...cost(null, 0), unpriced_objects: 1, unpriced_bytes: 1 << 30 } };

  const shown = notes({ ...overview([unknown]), estimated_storage_cost: unknown.estimated_storage_cost });

  expect(shown).toBe("Nothing here could be priced.");
  expect(shown).not.toContain("Requests, retrieval, egress, free allowances, discounts and taxes are outside the estimate.");
});

it("says each cost sentence in the words of the contract", async () => {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const showRules = readFileSync(new NodeURL("../../../api/v1/spec/cli/commands/show.md", import.meta.url), "utf8");
  const costTopic = readFileSync(new NodeURL("../../../api/v1/cli/topics/cost.yaml", import.meta.url), "utf8").replace(/\s+/g, " ");
  const { exclusions, ...showWords } = costWords;

  expect(costTopic).toContain(exclusions);
  for (const words of Object.values(showWords)) expect(showRules).toContain(words);
});
