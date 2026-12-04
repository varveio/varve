import { describe, expect, it } from "vitest";
import type { PathRow } from "../explorer/legacyRows";
import { formatCount, formatSize, pathFacets, scopeBreadcrumbs } from "./metrics";

function row(path: string): PathRow {
  return { path } as PathRow;
}

describe("active PathRow presentation metrics", () => {
  it("derives immediate navigation paths without inventing PathRow rows", () => {
    expect(pathFacets("team", [row("team/deep/leaf"), row("team/direct")])).toEqual([
      { hasDescendants: true, path: "team/deep", row: null },
      { hasDescendants: false, path: "team/direct", row: expect.objectContaining({ path: "team/direct" }) },
    ]);
  });

  it("builds cumulative route breadcrumbs", () => {
    expect(scopeBreadcrumbs("team/deep")).toEqual(["", "team", "team/deep"]);
  });

  it("formats observed zero distinctly from missing observations", () => {
    expect(formatCount({ count: 0, bytes: 0, modified_at: null })).toBe("0");
    expect(formatSize({ count: 0, bytes: 0, modified_at: null })).toBe("0 B");
    expect(formatCount(null)).toBe("—");
  });
});
