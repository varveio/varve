import { describe, expect, it } from "vitest";
import type { Filesystem } from "./machines";
import { MAC_MEDIA, MAC_DATA, macFilesystem, macFilesystems } from "../test/fixtures/mac";
import { containingFolder, filesystemsBelow, folderTagsNotApplied, tagsToAdd } from "./nested";
import { filesystemStarts, foldersHoldingVolumes, pinnedVolumes } from "./volumes";

const dev = { id: "mch_00000000000000000001", name: "dev" };
const ops = { id: "mch_00000000000000000002", name: "ops" };

function placed(id: string, locator: string, machine: { id: string; name: string } | null = dev, slug: string | null = null) {
  return { id, slug, locator, machine, marker_expected: false, boot_volume_group: null, live_listing: true, created_at: "2026-11-24T00:00:00Z", updated_at: "2026-11-24T00:00:00Z" } as unknown as Filesystem;
}

const filesystems = [
  placed("fs_root", "file:///"),
  placed("fs_home", "file:///people"),
  placed("fs_u", "file:///people/alice"),
  placed("fs_odd", "file:///people/%FF"),
  placed("fs_srv", "file:///srv"),
  placed("fs_ops", "file:///people/alice", ops),
  placed("fs_orphan", "file:///people/bob", null),
  placed("fs_else", "file:///elsewhere"),
];

it("lists the Filesystems of the same machine at or below a folder, other than its own", () => {
  // A Filesystem located exactly at the folder is not covered by its tags either.
  expect(filesystemsBelow(filesystems, "fs_root", "people").map((item) => item.filesystem.id)).toEqual(["fs_home", "fs_odd", "fs_u"]);
  // Its own root names only what lies deeper.
  expect(filesystemsBelow(filesystems, "fs_home", "").map((item) => item.filesystem.id)).toEqual(["fs_odd", "fs_u"]);
  expect(filesystemsBelow(filesystems, "fs_root", "").map((item) => item.filesystem.id)).toEqual(["fs_else", "fs_home", "fs_odd", "fs_u", "fs_srv"]);
  expect(filesystemsBelow(filesystems, "fs_u", "x")).toEqual([]);
  expect(filesystemsBelow(filesystems, "fs_orphan", "")).toEqual([]);
});

it("keeps a path that is not UTF-8 without writing it", () => {
  const odd = filesystemsBelow(filesystems, "fs_root", "people").find((item) => item.filesystem.id === "fs_odd");
  expect(odd).toEqual({ filesystem: filesystems[3], path: undefined, place: "/people/\u0000%FF", relative: undefined });
  const u = filesystemsBelow(filesystems, "fs_root", "people").find((item) => item.filesystem.id === "fs_u");
  expect(u).toMatchObject({ path: "/people/alice", relative: "people/alice" });
});

it("finds the folder a Filesystem is in, in the deepest Filesystem of its machine that contains it", () => {
  expect(containingFolder(filesystems, "fs_u")).toMatchObject({ filesystem: { id: "fs_home" }, outerPath: "/people", path: "/people/alice", relativePath: "alice" });
  expect(containingFolder(filesystems, "fs_home")).toMatchObject({ filesystem: { id: "fs_root" }, path: "/people", relativePath: "people" });
  expect(containingFolder(filesystems, "fs_odd")).toEqual({ filesystem: filesystems[1], outerPath: "/people", path: undefined, relativePath: undefined });
  // Only the path inside the containing Filesystem must be UTF-8 to be read.
  const outer = placed("fs_outer", "file:///people/%FF");
  expect(containingFolder([outer, placed("fs_inner", "file:///people/%FF/child")], "fs_inner")).toEqual({ filesystem: outer, outerPath: undefined, path: undefined, relativePath: "child" });
  expect(containingFolder(filesystems, "fs_root")).toBeUndefined();
  expect(containingFolder(filesystems, "fs_ops")).toBeUndefined();
});

it("reads a drive in either case, and a share under its server", () => {
  const pc = [placed("fs_drive", "file:///C:/x"), placed("fs_inner", "file:///c:/x/y"), placed("fs_share", "file://nas/lab"), placed("fs_deep", "file://nas/lab/runs")];
  expect(filesystemsBelow(pc, "fs_drive", "")).toMatchObject([{ filesystem: { id: "fs_inner" }, path: "/C:/x/y", relative: "y" }]);
  expect(filesystemsBelow(pc, "fs_share", "")).toMatchObject([{ filesystem: { id: "fs_deep" }, path: "/nas/lab/runs", relative: "runs" }]);
  expect(containingFolder(pc, "fs_deep")).toMatchObject({ filesystem: { id: "fs_share" }, relativePath: "runs" });
});

it("leaves out matching tags, marks differing ones, and adds only writable missing keys", () => {
  const folder = {
    project: { value: "alpha", inherited_from: "" },
    team: { value: "infra", inherited_from: null },
    owner: { value: "ana", inherited_from: "" },
    "varve.kind": { value: "store", inherited_from: "" },
  };
  const root = { team: { value: "infra", inherited_from: null }, owner: { value: "bo", inherited_from: null } };

  const tags = folderTagsNotApplied(folder, root);
  expect(tags).toEqual([
    { here: "bo", key: "owner", reserved: false, state: "differs", value: "ana" },
    { key: "project", reserved: false, state: "missing", value: "alpha" },
    { key: "varve.kind", reserved: true, state: "missing", value: "store" },
  ]);
  expect(tagsToAdd(tags)).toEqual({ project: "alpha" });
  expect(tagsToAdd(folderTagsNotApplied({ "varve.kind": { value: "store", inherited_from: "" } }, {}))).toEqual({});
});

describe("a Mac's boot Data volume", () => {
  const filesystems = [...macFilesystems(), macFilesystem("fs_00000000000000007000", "/workspaces")];

  it("pins each volume where its recorded place starts: the Media volume in Volumes, /workspaces at the root", () => {
    const starts = filesystemStarts(filesystems, MAC_DATA);
    expect(pinnedVolumes(starts, "Volumes", filesystems).map((volume) => volume.name)).toEqual(["Media"]);
    expect(pinnedVolumes(starts, "", filesystems).map((volume) => volume.name)).toEqual(["workspaces"]);
    expect(foldersHoldingVolumes(starts, "")).toEqual(["Applications", "Volumes"]);
  });

  it("pins a volume at /workspaces and one at the Data volume's own workspaces as two rows", () => {
    const both = [...filesystems, macFilesystem("fs_00000000000000009000", "/System/Volumes/Data/workspaces")];
    const pinned = pinnedVolumes(filesystemStarts(both, MAC_DATA), "", both);
    expect(pinned.map((volume) => [volume.name, volume.boundary.filesystem.id])).toEqual([["workspaces", "fs_00000000000000009000"], ["workspaces", "fs_00000000000000007000"]]);
    expect(new Set(pinned.map((volume) => volume.key)).size).toBe(2);
  });

  it("finds the folder of the Data volume a volume is mounted on, never a folder of the sealed system", () => {
    expect(containingFolder(filesystems, MAC_MEDIA)).toMatchObject({ filesystem: { id: MAC_DATA }, outerPath: "/", path: "/Volumes/Media", relativePath: "Volumes/Media" });
    expect(containingFolder(filesystems, "fs_00000000000000007000")).toBeUndefined();
  });
});
