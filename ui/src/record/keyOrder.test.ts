import { expect, it } from "vitest";
import { keyOrder } from "./keyOrder";

const keys = [
  { key: "tool", pathCount: 40 },
  { key: "area", pathCount: 9 },
  { key: "data.kind", pathCount: 40 },
  { key: "ui.view.big", pathCount: 99 },
  { key: "my-core.pipeline", pathCount: 113 },
  { key: "Zeta", pathCount: 40 },
];

it("lists the featured keys first in the owner's order, then the rest by paths, most first, ties by bytes", () => {
  expect(keyOrder(["area", "gone", "my-core.pipeline", "area", "ui.featured-tags"], keys)).toEqual(["area", "my-core.pipeline", "Zeta", "data.kind", "tool"]);
});

it("orders by paths alone with nothing featured, and leaves out the UI's own keys", () => {
  expect(keyOrder([], keys)).toEqual(["my-core.pipeline", "Zeta", "data.kind", "tool", "area"]);
});
