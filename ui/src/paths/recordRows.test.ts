import { expect, it } from "vitest";
import type { Tags } from "../explorer/legacyRows";
import { attributeLead, isLong, recordRows, tagLead } from "./recordRows";

const entries = (...keys: string[]) => keys.map((key) => ({ key }));
const keys = (rows: { key: string }[]) => rows.map((row) => row.key);

function tags(direct: string[], inherited: string[] = []): Tags {
  return Object.fromEntries([
    ...direct.map((key) => [key, { value: "v", inherited_from: null }]),
    ...inherited.map((key) => [key, { value: "v", inherited_from: "runs/" }]),
  ]);
}

// A failed run with many tags: 10 tags of its own and 6 from its results folder.
const busy = tags(
  ["folder.kind", "nextflow.failure", "nextflow.profile", "nextflow.run-outcome", "nextflow.variant", "nextflow.version", "my-core.test-size", "params.aligner", "params.genome", "runner.fusion"],
  ["area", "my-core.pipeline", "my-core.ref", "my-core.release", "my-core.release-status", "written.year"],
);
const featured = ["my-core.pipeline", "area", "nextflow.run-outcome", "data.kind", "nextflow.failure", "tool"];

it("drops the UI's own keys from every section", () => {
  const rows = recordRows(entries("ui.featured-tags", "owner", "ui.view.big"), ["ui.featured-tags"]);
  expect(rows.total).toBe(1);
  expect([...keys(rows.lead), ...keys(rows.loose)]).toEqual(["owner"]);
  expect(tagLead(["ui.view.big"], tags(["ui.view.big", "stage"]))).toEqual(["stage"]);
  expect(attributeLead(["ui.header-attributes"], { "ui.header-attributes": "[]", owner: "a" })).toEqual(["owner"]);
});

it("leads with the featured keys the path carries, in the owner's order, topped up to 6 with its own tags before inherited ones", () => {
  expect(tagLead(featured, busy)).toEqual(["my-core.pipeline", "area", "nextflow.run-outcome", "nextflow.failure", "folder.kind", "my-core.test-size"]);
  // A featured key the path lacks is skipped; the top-up takes its own tags first, then inherited ones, each by key.
  expect(tagLead(["gone", "b"], tags(["b", "Z"], ["a", "c", "d", "e"]))).toEqual(["b", "Z", "a", "c", "d", "e"]);
  // No more than 6 lead, however many keys are featured.
  expect(tagLead(["a", "b", "c", "d", "e", "f", "g"], tags(["a", "b", "c", "d", "e", "f", "g"]))).toHaveLength(6);
});

it("keeps a section of 8 rows flat, in lead order, with no groups", () => {
  const rows = recordRows(entries("b.y", "b.x", "a.z", "c", "d.one", "d.two", "e", "f"), ["e", "b.x"]);
  expect(keys(rows.lead)).toEqual(["e", "b.x"]);
  expect(keys(rows.loose)).toEqual(["a.z", "b.y", "c", "d.one", "d.two", "f"]);
  expect(rows.groups).toEqual([]);
  expect(rows.total).toBe(8);
});

it("groups the rest of a longer section by namespace, loose keys first, and shows no key twice", () => {
  const rows = recordRows(Object.keys(busy).map((key) => ({ key })), tagLead(featured, busy));
  expect(rows.total).toBe(16);
  expect(keys(rows.lead)).toEqual(["my-core.pipeline", "area", "nextflow.run-outcome", "nextflow.failure", "folder.kind", "my-core.test-size"]);
  // A namespace with one remaining key stays loose, with its whole key.
  expect(keys(rows.loose)).toEqual(["runner.fusion", "written.year"]);
  expect(rows.groups.map((group) => [group.namespace, keys(group.rows)])).toEqual([
    ["my-core", ["my-core.ref", "my-core.release", "my-core.release-status"]],
    ["nextflow", ["nextflow.profile", "nextflow.variant", "nextflow.version"]],
    ["params", ["params.aligner", "params.genome"]],
  ]);
  const all = [...rows.lead, ...rows.loose, ...rows.groups.flatMap((group) => group.rows)].map((row) => row.key);
  expect(new Set(all).size).toBe(all.length);
  expect(all).toHaveLength(16);
});

it("orders keys and namespaces by their bytes, not the locale", () => {
  const rows = recordRows(entries("b.b", "b.B", "a", "Z", "B.x", "B.y", "b.a", "c", "d"), []);
  expect(keys(rows.loose)).toEqual(["Z", "a", "c", "d"]);
  expect(rows.groups.map((group) => [group.namespace, keys(group.rows)])).toEqual([["B", ["B.x", "B.y"]], ["b", ["b.B", "b.a", "b.b"]]]);
});

it("leads attributes with the storage's setting, else the header ranking, topped up to 6 by key", () => {
  const attributes = {
    "nextflow.cpu-hours": 996.5, "nextflow.duration-s": 69229, "nextflow.latest-status": "failed", "error.process": "COUNT", "error.message": "timeout",
    "nextflow.work-dir": "s3://b/work", "git.revision": "1.2.0", "nextflow.run-name": "calm_otter",
  };
  const setting = ["nextflow.latest-status", "nextflow.cpu-hours", "nextflow.duration-s", "error.process", "error.message", "task.exit-code", "nextflow.work-dir", "my-core.docs-url"];
  expect(attributeLead(setting, attributes)).toEqual(["nextflow.latest-status", "nextflow.cpu-hours", "nextflow.duration-s", "error.process", "error.message", "nextflow.work-dir"]);
  // Without the setting: status, durations, hours, places, then the rest by key.
  expect(attributeLead(undefined, attributes)).toEqual(["nextflow.latest-status", "nextflow.duration-s", "nextflow.cpu-hours", "nextflow.work-dir", "error.message", "error.process"]);
  expect(attributeLead(["nextflow.run-name"], { "nextflow.run-name": "x", b: 1, a: 2 })).toEqual(["nextflow.run-name", "a", "b"]);
});

it("tops up an attribute lead with what went wrong first and where a value came from last", () => {
  // A failed task: its error leads ahead of the rest, and provenance never takes a lead row ahead of a fact.
  const task = {
    "task.exit-code": 1, "task.realtime-s": 12, "task.error": "Error in fit$intercept", "registry.id": "quickqc", "description.source": "my-core",
    "derived.size-class": "small", "module.url": "https://example.org/modules/x", "nextflow.process": "QUICKQC", "run.failure": "OOM",
  };
  expect(attributeLead(["task.exit-code", "task.realtime-s"], task)).toEqual(["task.exit-code", "task.realtime-s", "run.failure", "task.error", "module.url", "nextflow.process"]);
  expect(attributeLead([], { "error.process": "COUNT", "commit.message": "fix", a: 1, "b.id": 2 })).toEqual(["commit.message", "error.process", "a", "b.id"]);
});

it("reads a row as long by its value, its line breaks and its key, each by where it shows", () => {
  expect(isLong("x".repeat(48), "key", "card")).toBe(false);
  expect(isLong("x".repeat(49), "key", "card")).toBe(true);
  // A page's column is narrower than a card.
  expect(isLong("x".repeat(24), "key", "page")).toBe(false);
  expect(isLong("x".repeat(25), "key", "page")).toBe(true);
  expect(isLong("two\nlines", "key", "card")).toBe(true);
  // A key never ends in an ellipsis: one too long for its column takes its own line.
  expect(isLong("v", "my-core.docs-match-basis", "page")).toBe(true);
  expect(isLong("v", "my-core.docs-match-basis", "card")).toBe(false);
});
