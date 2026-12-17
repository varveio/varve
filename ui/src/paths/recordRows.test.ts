import { describe, expect, it } from "vitest";
import { bylineKeys, foldLayout, isCategorical, isLong, orderedKeys, recordLayout, shortKey, tagLayout, type RecordLayout } from "./recordRows";

const entries = (...keys: string[]) => keys.map((key) => ({ key }));
/** shape is a layout as [prefix, keys] pairs, "" for the keys with no dot. */
const shape = (layout: RecordLayout<{ key: string }>) => layout.groups.map((group) => [group.prefix ?? "", group.rows.map((row) => row.key)]);
/** survey is n keys of one prefix, as a catalog product carries them. */
const survey = (n: number) => [...Array(n).keys()].map((index) => `survey.k${String(index).padStart(2, "0")}`);

describe("recordLayout", () => {
  it("keeps 3 and 8 rows flat, in the same order a longer section groups them", () => {
    const three = recordLayout(entries("task.cpu", "owner", "error.message"), []);
    expect([three.flat, three.total]).toEqual([true, 3]);
    expect(shape(three)).toEqual([["", ["owner"]], ["error", ["error.message"]], ["task", ["task.cpu"]]]);

    const eight = recordLayout(entries(...survey(8)), []);
    expect([eight.flat, eight.total]).toEqual([true, 8]);
  });

  it("groups 9, 12 and 40 rows by prefix, one group for one prefix", () => {
    for (const n of [9, 12, 40]) {
      const layout = recordLayout(entries(...survey(n)), []);
      expect([layout.flat, layout.total, layout.groups.length]).toEqual([false, n, 1]);
      expect(layout.groups[0]).toMatchObject({ prefix: "survey" });
    }
  });

  it("orders seven prefixes: keys with no dot, error, the chosen prefixes in the order they first appear, A to Z, provenance last", () => {
    const layout = recordLayout(
      entries("zeta.a", "owner", "derived.from", "nextflow.status", "description.source", "alpha.x", "error.message", "git.commit", "area", "nextflow.duration-s", "ui.view.big"),
      ["git.commit", "nextflow.duration-s", "nextflow.status", "derived.from", "error.message"],
    );
    expect(layout.total).toBe(10);
    expect(shape(layout)).toEqual([
      ["", ["area", "owner"]],
      ["error", ["error.message"]],
      ["git", ["git.commit"]],
      ["nextflow", ["nextflow.duration-s", "nextflow.status"]],
      ["alpha", ["alpha.x"]],
      ["zeta", ["zeta.a"]],
      ["derived", ["derived.from"]],
      ["description", ["description.source"]],
    ]);
  });

  it("puts the chosen keys first in their group, in the owner's order, then the rest A to Z by their bytes", () => {
    const layout = recordLayout(entries("survey.time-end", "survey.bbox", "survey.Zed", "survey.product-url", "survey.catalog-bytes"), ["survey.product-url", "gone.key", "survey.catalog-bytes"]);
    expect(shape(layout)).toEqual([["survey", ["survey.product-url", "survey.catalog-bytes", "survey.Zed", "survey.bbox", "survey.time-end"]]]);
  });

  it("never orders groups by their size, so siblings with more or fewer keys keep one order", () => {
    const few = recordLayout(entries("b.one", "a.one", ...survey(9).map((key) => key.replace("survey", "b"))), []);
    const many = recordLayout(entries("b.one", ...[...Array(9).keys()].map((index) => `a.k${index}`)), []);
    expect(few.groups.map((group) => group.prefix)).toEqual(["a", "b"]);
    expect(many.groups.map((group) => group.prefix)).toEqual(["a", "b"]);
  });

  it("gives a prefix with a single key its own group, as it does one with many", () => {
    const layout = recordLayout(entries(...survey(9), "error.message"), []);
    expect(shape(layout)[0]).toEqual(["error", ["error.message"]]);
  });

  it("shows a key that starts or ends with its first dot whole, with the keys with no dot", () => {
    const layout = recordLayout(entries("owner", ".hidden", "run.", ".", "run.status", ...survey(5)), []);
    expect(shape(layout)).toEqual([["", [".", ".hidden", "owner", "run."]], ["run", ["run.status"]], ["survey", survey(5)]]);
    expect([".hidden", "run.", ".", "run.status", "owner"].map(shortKey)).toEqual([".hidden", "run.", ".", "status", "owner"]);
  });

  it("drops the UI's own keys", () => {
    expect(recordLayout(entries("ui.featured-tags", "owner", "ui.view.big"), ["ui.featured-tags"]).total).toBe(1);
  });
});

it("lists keys for an editor in the order the record shows them", () => {
  expect(orderedKeys(["task.cpu", "ui.header-attributes", "owner", "error.message", "task.a"], ["task.cpu"])).toEqual(["owner", "error.message", "task.cpu", "task.a"]);
});

it("lays out a path's own tags first, then each source's, the nearest first, flat by the count of all of them", () => {
  const tag = (key: string, source: string | null = null) => ({ key, source });
  const layout = tagLayout([tag("area", ""), tag("my-core.ref", "runs/a/"), tag("my-core.pipeline", "runs/"), tag("folder.kind"), tag("my-core.test-size")], ["my-core.pipeline"]);
  expect(layout.flat).toBe(true);
  expect(layout.total).toBe(5);
  expect(layout.blocks.map((block) => [block.source, block.groups.flatMap((group) => group.rows.map((row) => row.key))])).toEqual([
    // my-core leads folder: the storage features one of its keys.
    [null, ["my-core.test-size", "folder.kind"]],
    ["runs/a/", ["my-core.ref"]],
    ["runs/", ["my-core.pipeline"]],
    ["", ["area"]],
  ]);
  expect(tagLayout([...Array(9).keys()].map((index) => tag(`k.${index}`, index < 5 ? null : "runs/")), []).flat).toBe(false);
});

describe("foldLayout", () => {
  it("shows a section of 12 rows whole", () => {
    expect(foldLayout(recordLayout(entries(...survey(12)), []))).toMatchObject({ hidden: 0, prefixes: [] });
  });

  it("cuts a longer one to its first 10, naming every prefix it hides from, a group cut in the middle included", () => {
    // owner, git (2), survey (9), zz (2): the cut falls inside survey, and zz is hidden whole.
    const fold = foldLayout(recordLayout(entries("owner", "git.a", "git.b", ...survey(9), "zz.a", "zz.b"), []));
    expect(fold.hidden).toBe(4);
    expect(fold.prefixes).toEqual(["survey", "zz"]);
    expect(fold.groups.flatMap((group) => group.rows)).toHaveLength(10);

    const forty = foldLayout(recordLayout(entries(...survey(40)), []));
    expect([forty.hidden, forty.prefixes, forty.groups[0].rows.length]).toEqual([30, ["survey"], 10]);
  });

  it("names no prefix where it hides a key with no dot, which is in no group", () => {
    const loose = foldLayout(recordLayout(entries(...[...Array(11).keys()].map((index) => `k${String(index + 1).padStart(2, "0")}`), "git.a", "git.b"), []));
    expect([loose.hidden, loose.prefixes]).toEqual([3, []]);
  });
});

it("names a path's description.* keys for its byline, the source first", () => {
  const attributes = { "description.updated": "2026-12-01", "description.source": "catalog", "survey.kind": "product" };
  expect(bylineKeys(attributes)).toEqual(["description.source", "description.updated"]);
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

it("reads a word or a short phrase as a category, and a figure, a date, a duration or a long value as text", () => {
  for (const value of ["FAILED", "sigma", "test profile", "eu-west-1", "v2.1-rc"]) expect(isCategorical(value)).toBe(true);
  for (const value of ["42", "3.5", "1,024", "2026-11-02T08:15:00Z", "2026-11-02", "PT3H12M", "P2D", "", "  ", "two\nlines", "pipeline run --profile test --input samplesheet.csv --resume", 42, true, null]) expect(isCategorical(value)).toBe(false);
});
