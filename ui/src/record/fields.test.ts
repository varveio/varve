import { expect, it } from "vitest";
import { tokenLabel, valuesLabel } from "./RecordFilterBar";
import { parseAttributeSort, parseRecordSearch } from "../navigation";
import { columnsValue, parseColumns } from "./fields";
import { tokenizeQuery } from "./query";

it("reads key columns in order, once each, and spells them back", () => {
  const columns = parseColumns("t:my-core.pipeline,a:task.realtime-s,size,a:task.realtime-s,x:bad,a:Bad");
  expect(columns).toEqual([{ kind: "tag", key: "my-core.pipeline" }, { kind: "attribute", key: "task.realtime-s" }]);
  expect(columnsValue(columns)).toBe("t:my-core.pipeline,a:task.realtime-s");
  expect(columnsValue([])).toBeUndefined();
});

it("reads an attribute order by its last segment, so a key may end in -desc", () => {
  expect(parseAttributeSort("a:run-desc:asc")).toEqual({ key: "run-desc", dir: "asc" });
  expect(parseAttributeSort("size-desc")).toBeUndefined();
  expect(parseRecordSearch({ sort: "a:task.peak-rss-bytes:desc" }).sort).toBe("a:task.peak-rss-bytes:desc");
});

it("says a chip's values joined by commas, quoting one that holds a comma", () => {
  expect(valuesLabel(["succ,eeded", "1.50", "OK"])).toBe("\"succ,eeded\", 1.50, OK");
});

it("says each item of the query in a chip's words", () => {
  const text = "env:prod,dev -stage:tmp @task.exit-code:137,143 size:>=1GiB modified:<now-90d -owner:* @error:* @cpu:10..100 pipeline:my-* \"exit code\" (a:b OR c:d) \"size\":big";
  expect(tokenizeQuery(text).tokens.map((token) => tokenLabel(text, token))).toEqual([
    "env: prod, dev",
    "not stage: tmp",
    "@task.exit-code: 137, 143",
    "size ≥ 1.0 GiB",
    "modified < now-90d",
    "no owner",
    "has @error",
    "@cpu 10 – 100",
    "pipeline: my-*",
    "\"exit code\"",
    "(a:b OR c:d)",
    "\"size\": big",
  ]);
});
