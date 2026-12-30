import { expect, it } from "vitest";
import { templateParts } from "./patternTemplate";

const placeholders = (pattern: string) => templateParts(pattern).flatMap((part) => "placeholder" in part ? part.placeholder : []);
const text = (pattern: string) => templateParts(pattern).map((part) => "placeholder" in part ? `<${part.placeholder}>` : part.text).join("");

// The names are those that the pattern library tests its documented expression with (docs/json.md),
// each before `{1}_{2}.bin`, whose two placeholders are then the only ones.
it.each([
  ["plain-", "plain-"],
  ["\\{1\\}-", "{1}-"],
  ["a\\\\\\{2\\}-", "a\\{2}-"],
  ["a\\u{A}\\{3\\}-", "a\n{3}-"],
  ["u\\{41\\}\\\\-", "u{41}\\-"],
  ["\\\\\\\\u-", "\\\\u-"],
  ["x\\{FF\\}-", "x{FF}-"],
])("reads the placeholders past the escapes of %s", (written, name) => {
  expect(placeholders(`${written}{1}_{2}.bin`)).toEqual([1, 2]);
  expect(text(`${written}{1}_{2}.bin`)).toBe(`${name}<1>_<2>.bin`);
});

it("takes no digit of an escape for a placeholder, and writes the text as the pattern has it", () => {
  expect(templateParts("a\\u{1}b\\x{FF}-{1}")).toEqual([{ written: "a\\u{1}b\\x{FF}-", text: "a\u0001b\uFFFD-" }, { placeholder: 1 }]);
  expect(text("\\u{1F600}/{12}")).toBe("\u{1F600}/<12>");
  expect(templateParts("")).toEqual([]);
});
