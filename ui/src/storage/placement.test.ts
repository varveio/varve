import { describe, expect, it } from "vitest";
import type { Filesystem } from "./machines";
import { macFilesystem, macFilesystems } from "../test/fixtures/mac";
import { pathComponents } from "../navigation";
import { placementOf } from "./placement";
import vectorFile from "../../../internal/storagepath/testdata/placement-vectors.json";

type VectorRow = { filesystem: string; path: string } | null;

/** PlacementVectors is the vector file's shape; a vector may hold a boot volume group the API types forbid. */
type PlacementVectors = {
  cases: Array<{
    name: string;
    filesystems: Array<{ id: string; locator: string; boot_volume_group?: { root: string; firmlinks: Array<{ machine_path: string; filesystem_path: string }> } }>;
    resolve: Array<{ path: string; row: VectorRow }>;
    print: Array<{ row: NonNullable<VectorRow>; spellings?: string[]; printed: string | null }>;
  }>;
};

const vectors = vectorFile as PlacementVectors;

/**
 * The cases the server's placement test also runs (internal/storagepath/placement_test.go), so the
 * browser resolves and prints a machine's addresses as the server and the CLI do. A scope is the
 * server's alone to expand, so their scopes are not run here.
 */
describe.each(vectors.cases)("$name", (vector) => {
  const filesystems: Filesystem[] = vector.filesystems.map((item) => ({ ...macFilesystem(item.id, "/"), locator: item.locator, boot_volume_group: (item.boot_volume_group ?? null) as Filesystem["boot_volume_group"] }));
  const placement = placementOf(filesystems, "mac");
  const resolve = (path: string[]): VectorRow => {
    const found = placement.resolve(path);
    return found ? { filesystem: found.filesystem.id, path: found.relativePath } : null;
  };

  it("resolves each path to its row", () => {
    expect(vector.resolve.map(({ path }) => ({ path, row: resolve(pathComponents(path)) }))).toEqual(vector.resolve);
  });

  it("prints each row by the first spelling that leads back to it", () => {
    const printed = vector.print.map((entry) => {
      const filesystem = filesystems.find((item) => item.id === entry.row.filesystem)!;
      const spellings = placement.spellings(filesystem, entry.row.path);
      const back = spellings.find((spelling) => {
        const row = resolve(spelling);
        return row?.filesystem === entry.row.filesystem && row.path === entry.row.path;
      });
      const written = (spelling: string[]) => `/${spelling.join("/")}`;
      return { row: entry.row, ...("spellings" in entry ? { spellings: spellings.map(written) } : {}), printed: back ? written(back) : null };
    });
    expect(printed).toEqual(vector.print);
  });
});

it("keeps a locator name that is not UTF-8 apart from every typed name, and gives its rows no spelling", () => {
  const odd = macFilesystem("fs_00000000000000008000", "/System/Volumes/Data/Users/%FF");
  const placement = placementOf([...macFilesystems(), odd], "mac");
  expect(placement.resolve(pathComponents("/Users/\u0000%FF/x"))).toBeUndefined();
  expect(placement.spellings(odd, "x")).toEqual([]);
});

it("reads a locator of a server's own machine by the path that machine shows", () => {
  const folder = { ...macFilesystem("fs_00000000000000009000", "/C:/x"), path: "/C:/x" };
  const drive = { ...macFilesystem("fs_0000000000000000a000", "/c:/x"), path: "C:\\x" };
  expect(placementOf([folder], "mac").resolve(["c:", "x"])).toBeUndefined();
  expect(placementOf([folder], "mac").resolve(["C:", "x", "a"])).toEqual({ filesystem: folder, relativePath: "a" });
  expect(placementOf([drive], "mac").resolve(["c:", "x", "a"])).toEqual({ filesystem: drive, relativePath: "a" });
});
