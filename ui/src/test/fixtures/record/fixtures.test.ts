import { expect, it } from "vitest";
import { rootOnly } from "./index";

it("keeps the rootOnly fixture's declared statistics", () => {
  const rows = rootOnly.queryResponse.items;

  expect({
    ephemeral: rows.filter((row) => row.tags?.lifecycle?.value === "ephemeral").length,
    filesystems: rootOnly.filesystems.items.length,
    neverObserved: rows.filter((row) => row.kind === null).length,
    rows: rows.length,
  }).toEqual({ rows: 1, filesystems: 1, ephemeral: 0, neverObserved: 0 });
});

it("keeps every rootOnly resource and row ID schema-valid", () => {
  const ids = [
    ...rootOnly.filesystems.items.map((resource) => resource.id),
    ...rootOnly.buckets.items.map((resource) => resource.id),
    ...rootOnly.queryResponse.items.map((row) => row.storage_id),
  ];

  expect(ids.every((id) => /^(?:fs|bk)_[0-9a-v]{19}[0g]$/i.test(id))).toBe(true);
});

it("uses the Filesystem's creation time as the rootOnly row's registered_at", () => {
  const [row] = rootOnly.queryResponse.items;

  expect(Object.hasOwn(row, "registered_at")).toBe(true);
  expect(row.registered_at).toBe(rootOnly.filesystems.items[0].created_at);
});
