import { expect, it } from "vitest";
import { overviewParameters } from "./analysis";

it("sends the files query as it is written, a + escaped", () => {
  const parameters = overviewParameters(["types"], { query: "env:prod ext:bam modified:<2026-11-01T00:00:00+01:00" });
  expect(parameters.get("query")).toBe("env:prod ext:bam modified:<2026-11-01T00:00:00+01:00");
  expect(parameters.toString()).toContain("query=env%3Aprod+ext%3Abam+modified%3A%3C2026-11-01T00%3A00%3A00%2B01%3A00");
});

it("sends no query without filters, and the timeline unit only with parts", () => {
  expect(overviewParameters([], { query: " ", resolution: "day" }).toString()).toBe("");
  expect(overviewParameters(["timeline"], { query: "", resolution: "day" }).toString()).toBe("include=timeline&resolution=day");
});
