import { expect, it } from "vitest";
import { columnsValue, parseColumns } from "./fields";

it("reads key columns in order, once each, and spells them back", () => {
  const columns = parseColumns("t:my-core.pipeline,a:task.realtime-s,size,a:task.realtime-s,x:bad,a:Bad");
  expect(columns).toEqual([{ kind: "tag", key: "my-core.pipeline" }, { kind: "attribute", key: "task.realtime-s" }]);
  expect(columnsValue(columns)).toBe("t:my-core.pipeline,a:task.realtime-s");
  expect(columnsValue([])).toBeUndefined();
});

