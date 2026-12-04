import { expect, it } from "vitest";
import { shareLabel } from "./charts";

it.each([
  [0, 1000, "0%"],
  [1, 1000, "<1%"],
  [10, 1000, "1%"],
  [994, 1000, "99%"],
  [995, 1000, ">99%"],
  [999, 1000, ">99%"],
  [1000, 1000, "100%"],
])("writes %i of %i as %s, never a whole or no share it is not", (part, whole, label) => {
  expect(shareLabel(part, whole)).toBe(label);
});
