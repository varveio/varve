import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import type { Filesystem } from "./machines";
import { pathSelector } from "../components/PathRowParts";
import { resourceHref } from "../navigation";
import { MAC, MAC_DATA, macFilesystem, macFilesystems } from "../test/fixtures/mac";
import { fakeAPI, storyAnswers, work } from "../test/v1";
import { namedStorage } from "./storageLabels";
import { addressedFilesystem, addressTitle, filesystemPageAddress, linkAddress, readSegment, rowAddress, type StorageLists, useFilesystemHref } from "./addresses";

const devbox = { id: "mch_00000000000000000000", name: "devbox" };
const laptop = { id: "mch_11111111111111111110", name: "laptop" };

function filesystem(id: string, path: string, machine: typeof devbox, slug: string | null = null) {
  return { id, slug, locator: `file://${path}`, machine, marker_expected: false, boot_volume_group: null, live_listing: true, created_at: "2026-10-04T00:00:00Z", updated_at: "2026-10-04T00:00:00Z" } as Filesystem;
}

const lists: StorageLists = {
  buckets: [],
  filesystems: [
    filesystem("fs_00000000000000000100", "/", devbox),
    filesystem("fs_00000000000000000200", "/people/alice", devbox),
    filesystem("fs_00000000000000000300", "/workspaces", devbox, "work"),
    filesystem("fs_00000000000000000400", "/people/alice", laptop),
  ],
  machines: [devbox, laptop],
};

it.each([
  ["/s/devbox/people/alice/projects", "devbox › /people/alice/projects"],
  // The folder `/` is the machine's page, named by the machine alone.
  ["/s/devbox", "devbox"],
  ["/s/devbox/", "devbox"],
  ["/s/laptop/C%3A/data", "laptop › /C:/data"],
  // The ID of a Filesystem without an alias names the same place.
  ["/s/fs_00000000000000000200/projects", "devbox › /people/alice/projects"],
  // An escaped segment keeps the machine form, read from the same raw path the page reads.
  ["/s/fs_00000000000000000100/a%20b", "devbox › /a b"],
  // A row the deeper Filesystem shadows is named by its ID.
  ["/s/fs_00000000000000000100/people/alice", "fs_00000000000000000100"],
  // An alias stays as today.
  ["/s/work/runs", "runs · work"],
  ["/s/fs_00000000000000000300/runs", "runs · fs_00000000000000000300"],
  ["/s/inventories", "inventories"],
  ["/s/nowhere/x", "x · nowhere"],
])("names %s in the tab as %s", (pathname, title) => {
  expect(addressTitle(pathname, lists)).toBe(title);
});

it("finds the Filesystem an address opens, by machine, alias or ID", () => {
  const opened = (pathname: string) => {
    const found = addressedFilesystem(pathname, lists);
    return found && [found.filesystem.id, found.relativePath];
  };
  expect(opened("/s/devbox/people/alice/x")).toEqual(["fs_00000000000000000200", "x"]);
  expect(opened("/s/devbox/people/other")).toEqual(["fs_00000000000000000100", "people/other"]);
  expect(opened("/s/laptop/people/alice")).toEqual(["fs_00000000000000000400", ""]);
  expect(opened("/s/laptop/etc")).toBeUndefined();
  expect(opened("/s/work")).toEqual(["fs_00000000000000000300", ""]);
  expect(opened("/s/fs_00000000000000000100/a%20b")).toEqual(["fs_00000000000000000100", "a b"]);
  expect(opened("/s/new")).toBeUndefined();
});

it("reads a first segment as a typed ID, then a slug or alias, then a machine", () => {
  const archive = { id: "bk_00000000000000000000", slug: "archive" } as StorageLists["buckets"][number];
  const named: StorageLists = { ...lists, buckets: [archive], machines: [...lists.machines, { id: "mch_22222222222222222220", name: "archive" }, { id: "mch_33333333333333333330", name: "inventories" }] };

  expect(readSegment("inventories", named)).toEqual({ kind: "machine", machine: "inventories" });
  expect(readSegment("fs_00000000000000000200", named)).toMatchObject({ kind: "id", filesystem: { id: "fs_00000000000000000200" } });
  expect(readSegment("bk_00000000000000000000", named)).toMatchObject({ kind: "id", bucket: { slug: "archive" } });
  // A segment shaped like an ID is never a name, even when nothing has that ID.
  expect(readSegment("fs_99999999999999999990", { ...named, machines: [...named.machines, { id: "mch_44444444444444444440", name: "fs_99999999999999999990" }] })).toEqual({ bucket: undefined, filesystem: undefined, kind: "id" });
  expect(readSegment("archive", named)).toMatchObject({ kind: "name", bucket: { slug: "archive" } });
  expect(readSegment("work", named)).toMatchObject({ kind: "name", filesystem: { slug: "work" } });
  expect(readSegment("devbox", named)).toEqual({ kind: "machine", machine: "devbox" });
  expect(readSegment("nowhere", named)).toEqual({ kind: "none" });
});

it("names a row by its machine and path only when that address leads back to the same row", () => {
  const root = { filesystems: lists.filesystems, id: "fs_00000000000000000100", mountedAt: { machine: "devbox", path: "/" }, slug: null };
  const people = { ...root, id: "fs_00000000000000000200", mountedAt: { machine: "devbox", path: "/people/alice" } };

  expect(rowAddress(root, "etc")).toEqual(root.mountedAt);
  // The root at `/` is the folder `/`, so its row and copied selector keep the machine form.
  expect(rowAddress(root, "")).toEqual(root.mountedAt);
  // A registered row of the parent at the child's root, and one below it, lead elsewhere.
  expect(rowAddress(root, "people/alice")).toBe(root.id);
  expect(rowAddress(root, "people/alice/x")).toBe(root.id);
  expect(rowAddress(people, "x")).toEqual(people.mountedAt);
  // Without the loaded list nothing can be checked, so the ID is used.
  expect(rowAddress({ ...root, filesystems: undefined }, "etc")).toBe(root.id);
  // A page reached by its ID keeps linking by it.
  expect(linkAddress({ ...root, byID: true }, "etc")).toBe(root.id);
  expect(rowAddress({ ...root, slug: "rootfs" }, "people/alice")).toBe("rootfs");
});

it("opens the own page of the Filesystem at / by its ID, since its root's machine address is the machine's page", () => {
  const root = { filesystems: lists.filesystems, id: "fs_00000000000000000100", mountedAt: { machine: "devbox", path: "/" }, slug: null };
  const people = { ...root, id: "fs_00000000000000000200", mountedAt: { machine: "devbox", path: "/people/alice" } };

  expect(filesystemPageAddress(root)).toBe(root.id);
  expect(filesystemPageAddress({ ...root, slug: "boot" })).toBe("boot");
  // Any other Filesystem's page is its root's address.
  expect(filesystemPageAddress(people)).toEqual(people.mountedAt);
});

it("links a scan's result by the Filesystem's slug once the storage list holds it, and by its ID until then", async () => {
  fakeAPI(storyAnswers());
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children);
  try {
    const { result } = renderHook(() => useFilesystemHref(), { wrapper });

    expect(result.current(work.id)).toBe(`/s/${work.id}`);
    await waitFor(() => expect(result.current(work.id)).toBe("/s/work"));
    expect(result.current(work.id, { view: "overview" })).toBe("/s/work?view=overview");
  } finally {
    vi.unstubAllGlobals();
  }
});

describe("a Mac's boot Data volume", () => {
  const filesystems = macFilesystems();
  const lists = { buckets: [], filesystems, machines: [MAC] };
  const data = namedStorage(filesystems[0], filesystems);

  it("is at the machine's / and opens by the spellings a person types", () => {
    expect(data.mountedAt).toEqual({ machine: "mac", path: "/" });
    expect(addressedFilesystem("/s/mac/Applications/alice", lists)).toMatchObject({ filesystem: { id: MAC_DATA }, relativePath: "Applications/alice" });
    expect(addressedFilesystem("/s/mac/System/Volumes/Data/Applications/alice", lists)).toMatchObject({ filesystem: { id: MAC_DATA }, relativePath: "Applications/alice" });
    expect(addressedFilesystem("/s/mac/usr/bin", lists)).toBeUndefined();
  });

  it("copies and links a row in the spelling the machine shows when it leads back, else the long one, else the ID", () => {
    expect(pathSelector("filesystem", rowAddress(data, "Applications/alice"), "Applications/alice", "fs_00000000000000000000")).toBe("mac:/Applications/alice");
    expect(resourceHref("filesystem", rowAddress(data, "Applications/alice"), "Applications/alice")).toBe("/s/mac/Applications/alice");
    expect(pathSelector("filesystem", rowAddress(data, "usr/share"), "usr/share", "fs_00000000000000000000")).toBe("mac:/System/Volumes/Data/usr/share");
    // The Media volume shadows this row under both spellings.
    expect(rowAddress(data, "Volumes/Media/x")).toBe(MAC_DATA);
    expect(pathSelector("filesystem", rowAddress(namedStorage(filesystems[1], filesystems), "x"), "x", "fs_00000000000000000000")).toBe("mac:/Volumes/Media/x");
  });

  it("never reads a name that is not UTF-8 as its percent-encoded spelling, and gives it no machine address", () => {
    const odd = macFilesystem("fs_00000000000000008000", "/System/Volumes/Data/Users/%FF");
    const withOdd = [...filesystems, odd];
    const oddLists = { buckets: [], filesystems: withOdd, machines: [MAC] };
    // A typed %FF is the three characters, a folder of the Data volume, as the CLI resolves mac:/Users/%FF/x.
    expect(addressedFilesystem("/s/mac/Users/%25FF/x", oddLists)).toMatchObject({ filesystem: { id: MAC_DATA }, relativePath: "Users/%FF/x" });
    expect(rowAddress(namedStorage(odd, withOdd), "")).toBe(odd.id);
    expect(rowAddress(namedStorage(odd, withOdd), "x")).toBe(odd.id);
  });

  it("writes a row through a firmlink that renames its folder, and the address leads back", () => {
    const renamed = [macFilesystem(MAC_DATA, "/System/Volumes/Data", { root: "/", firmlinks: [{ machine_path: "/People", filesystem_path: "Users" }] })];
    const address = rowAddress(namedStorage(renamed[0], renamed), "Users/alice");
    expect(pathSelector("filesystem", address, "Users/alice", "fs_00000000000000000000")).toBe("mac:/People/alice");
    const href = resourceHref("filesystem", address, "Users/alice");
    expect(href).toBe("/s/mac/People/alice");
    expect(addressedFilesystem(href, { buckets: [], filesystems: renamed, machines: [MAC] })).toMatchObject({ filesystem: { id: MAC_DATA }, relativePath: "Users/alice" });
  });

  it("opens its own page by its ID, its root being the machine's page, and an alias comes first", () => {
    expect(filesystemPageAddress(data)).toBe(MAC_DATA);
    const aliased = macFilesystems("macintosh-hd");
    expect(pathSelector("filesystem", rowAddress(namedStorage(aliased[0], aliased), ""), "", "fs_00000000000000000000")).toBe("macintosh-hd:");
  });
});
