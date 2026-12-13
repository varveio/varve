import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { resetSessionForTest } from "../api/session";
import { machineUsageQuery, overviewParameters, overviewPartsQuery } from "./analysis";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

it("sends the files query as it is written, a + escaped", () => {
  const parameters = overviewParameters(["types"], { query: "env:prod ext:bam modified:<2026-11-01T00:00:00+01:00" });
  expect(parameters.get("query")).toBe("env:prod ext:bam modified:<2026-11-01T00:00:00+01:00");
  expect(parameters.toString()).toContain("query=env%3Aprod+ext%3Abam+modified%3A%3C2026-11-01T00%3A00%3A00%2B01%3A00");
});

it("sends no query without filters, and the timeline unit only with parts", () => {
  expect(overviewParameters([], { query: " ", resolution: "day" }).toString()).toBe("");
  expect(overviewParameters(["timeline"], { query: "", resolution: "day" }).toString()).toBe("include=timeline&resolution=day");
});

it("asks for each part as include once, in order, and for none without include", async () => {
  const fetcher = vi.fn(async (_input: string) => Response.json({}));
  vi.stubGlobal("fetch", fetcher);
  const read = (options: { queryFn?: unknown }) => (options.queryFn as (context: { signal: AbortSignal }) => Promise<unknown>)({ signal: new AbortController().signal });

  await read(overviewPartsQuery("archive", "atlas/", ["tags"]));
  await read(overviewPartsQuery("archive", "atlas/", ["tags", "timeline"]));
  await read(overviewPartsQuery("archive", "atlas/", []));
  await read(machineUsageQuery("-", ["tags", "hints"], { query: "" }));
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual([
    "/api/v1/storage/archive/usage?include=tags&path=atlas%2F",
    "/api/v1/storage/archive/usage?include=tags&include=timeline&path=atlas%2F",
    "/api/v1/storage/archive/usage?path=atlas%2F",
    "/api/v1/machines/-/usage?include=tags&include=hints",
  ]);
});
