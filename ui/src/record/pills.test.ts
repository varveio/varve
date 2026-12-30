import { expect, it } from "vitest";
import { tokenLabel, tokenParts, tokenStep, valuesLabel } from "./pills";
import { tokenizeQuery } from "./query";

/** parts says each item of a query as a pill's key and value parts. */
function parts(text: string) {
  return tokenizeQuery(text).tokens.map((token) => tokenParts(text, token));
}


it("says a pill's values joined by commas, quoting one that holds a comma", () => {
  expect(valuesLabel(["succ,eeded", "1.50", "OK"])).toBe("\"succ,eeded\", 1.50, OK");
});

it("says each item of the query in a pill's words", () => {
  const text = "env:prod,dev -stage:tmp @task.exit-code:137,143 size:>=1GiB modified:<now-90d -owner:* @error:* @cpu:10..100 pipeline:nf-* \"exit code\" (a:b OR c:d) \"size\":big";
  expect(tokenizeQuery(text).tokens.map((token) => tokenLabel(text, token))).toEqual([
    "env: prod, dev",
    "not stage: tmp",
    "@task.exit-code: 137, 143",
    "size ≥ 1.0 GiB",
    "modified < now-90d",
    "no owner",
    "has @error",
    "@cpu 10 – 100",
    "pipeline: nf-*",
    "\"exit code\"",
    "(a:b OR c:d)",
    "\"size\": big",
  ]);
});

it("splits each item into what it is about and its value", () => {
  expect(parts("my-core.pipeline:sigma,omega -stage:tmp owner:* -owner:* direct:kind:a,b @task.exit-code:137 size:>1GiB modified:<now-90d refresh:never,absent sigma (a OR b)")).toEqual([
    { key: "my-core.pipeline:", value: "sigma, omega" },
    { key: "not stage:", value: "tmp" },
    { key: "has", value: "owner" },
    { key: "no", value: "owner" },
    { key: "kind (direct):", value: "a, b" },
    { key: "@task.exit-code:", value: "137" },
    { key: "size >", value: "1.0 GiB" },
    { key: "modified <", value: "now-90d" },
    { key: "refresh:", value: "never, absent" },
    { key: "", value: "\"sigma\"" },
    { key: "", value: "(a OR b)" },
  ]);
});

it("writes the sizes of a files query as the page does", () => {
  expect(parts("file_size:>=16KiB file_size:<1MiB on_disk:>1GB size:<2.5TB")).toEqual([
    { key: "file_size ≥", value: "16.0 KiB" },
    { key: "file_size <", value: "1.0 MiB" },
    { key: "on_disk >", value: "1 GB" },
    { key: "size <", value: "2.5 TB" },
  ]);
  // A quoted size, as one with a space is typed, and one past the whole numbers a double holds.
  expect(parts('size:>="1.2 TiB" size:<"2 GB" file_size:>9PiB')).toEqual([
    { key: "size ≥", value: "1.2 TiB" },
    { key: "size <", value: "2 GB" },
    { key: "file_size >", value: "9.0 PiB" },
  ]);
});

it("opens a direct tag in its tag step set to direct, refresh states in theirs, and leaves a negated tag to the bar", () => {
  const steps = (text: string) => tokenizeQuery(text).tokens.map(tokenStep);
  expect(steps("direct:env:prod refresh:never,absent -stage:tmp sigma")).toEqual([{ kind: "tag", key: "env", direct: true }, { kind: "refresh" }, undefined, undefined]);
});
