import { useQuery } from "@tanstack/react-query";
import { type Machine, machineListQuery } from "../api/v1/machines";
import { type Storage, storageListQuery } from "../api/v1/storage";
import { machineAddressPath, type MountedAt, parseMachinePathname, parseStoragePathname, pathComponents, StoragePathURLParseError, type RecordSearch, resourceHref, type StorageAddress } from "../navigation";
import { type Filesystem, recordFilesystems } from "./machines";
import { locatorComponents, placementOf, rootOf } from "./placement";
import { filesystemMountedAt, locatorPath, namedStorage } from "./storageLabels";

/** KnownMachine is a machine the browser can name and address. */
export type KnownMachine = { id: string; name: string };

/**
 * knownMachines is every machine the record names, once each: the machine list where the
 * server gives one, then each Filesystem's parent, then the record's own machine once it exists.
 */
export function knownMachines(filesystems: Filesystem[], machines: KnownMachine[] = [], own?: KnownMachine | null): KnownMachine[] {
  const byName = new Map<string, KnownMachine>();
  for (const machine of machines) byName.set(machine.name, { id: machine.id, name: machine.name });
  for (const { machine } of filesystems) {
    if (!byName.has(machine.name)) byName.set(machine.name, { id: machine.id, name: machine.name });
  }
  if (own && !byName.has(own.name)) byName.set(own.name, { id: own.id, name: own.name });

  return [...byName.values()];
}

/**
 * storageLists are the lists an address is resolved against, from the record's storage and
 * machines (`listStorage`, `listMachines`) and its own machine (`getRecord`).
 */
export function storageLists(storage: Storage[], machines: Machine[], own: Machine | null | undefined): StorageLists {
  const filesystems = recordFilesystems(storage, machines);
  const named = machines.map((machine) => ({ id: machine.id, name: machine.slug }));

  return {
    buckets: storage.filter((item) => item.kind === "bucket"),
    filesystems,
    machines: knownMachines(filesystems, named, own && { id: own.id, name: own.slug }),
  };
}

/** TYPED_ID is the shape of a typed ID: a type code, an underscore, and 20 base32hex characters (the ID patterns of `api/v1/openapi.yaml`). */
const TYPED_ID = /^[a-z][a-z0-9_]*_[0-9a-v]{20}$/i;

/** StorageLists are the browser's loaded lists an address is resolved against. */
export type StorageLists = { buckets: Storage[]; filesystems: Filesystem[]; machines: KnownMachine[] };

/**
 * SegmentReading is what the first segment of a `/s/…` address names. `id` is a segment with a
 * typed ID's shape, which names that Filesystem or Bucket and nothing else; `name` is a Bucket's
 * slug or a Filesystem's alias; `machine` is a machine's name.
 */
export type SegmentReading =
  | { bucket?: Storage; filesystem?: Filesystem; kind: "id" }
  | { bucket?: Storage; filesystem?: Filesystem; kind: "name" }
  | { kind: "machine"; machine: string }
  | { kind: "none" };

/**
 * readSegment reads a first address segment in this order: a typed ID, a Bucket's slug or a
 * Filesystem's alias, then a machine's name. A segment shaped like an ID is never read as a
 * name. Lists still loading simply match nothing.
 */
export function readSegment(segment: string, lists: StorageLists): SegmentReading {
  if (TYPED_ID.test(segment)) {
    const id = segment.toLowerCase();
    return { bucket: lists.buckets.find((item) => item.id === id), filesystem: lists.filesystems.find((item) => item.id === id), kind: "id" };
  }

  const filesystem = lists.filesystems.find((item) => item.slug === segment);
  const bucket = filesystem ? undefined : lists.buckets.find((item) => item.slug === segment);
  if (filesystem || bucket) return { bucket, filesystem, kind: "name" };

  if (lists.machines.some((machine) => machine.name === segment)) return { kind: "machine", machine: segment };
  return { kind: "none" };
}

/** MachinePathMatch is the Filesystem a path on a machine is in, and the path inside it. */
export type MachinePathMatch = { filesystem: Filesystem; relativePath: string };

/**
 * resolveMachinePath finds the Filesystem of `machine` whose registration path, in its Data
 * spelling, is the deepest that contains `path` in its Data spelling, and the rest of the path
 * inside it (placementOf). The address route opens what it returns, and a link is written by
 * machine and path only when it returns that same row (rowAddress).
 */
export function resolveMachinePath(filesystems: Filesystem[], machine: string, path: string): MachinePathMatch | undefined {
  return placementOf(filesystems, machine).resolve(pathComponents(path));
}

/**
 * AddressedStorage is what rowAddress needs of a storage: its ID and slug, where it is mounted,
 * the loaded Filesystems a machine address resolves against, and whether the page showing it was
 * reached by its ID.
 */
export type AddressedStorage = { byID?: boolean; filesystems?: Filesystem[]; id: string; mountedAt?: MountedAt; slug: string | null };

/**
 * rowAddress is what a copied selector or the tab names a row by: its storage's slug; for a
 * Filesystem without one, its machine and the first of its spellings, as the machine shows it and
 * then in its Data spelling, that resolves back to exactly this Filesystem and path; otherwise its
 * ID. A row a deeper Filesystem shadows is therefore named by ID, and so is one whose
 * Filesystem's locator is not UTF-8. The address returned is the part of the spelling above
 * `relativePath`, which every link and selector joins with `relativePath` again, or, for a spelling that does
 * not end in `relativePath`, such as `/People/alice` for `Users/alice`, that spelling for this row alone.
 */
export function rowAddress(storage: AddressedStorage, relativePath: string): StorageAddress {
  if (storage.slug !== null) return storage.slug;

  const place = storage.mountedAt;
  const filesystem = storage.filesystems?.find((item) => item.id === storage.id);
  if (!place || !storage.filesystems || !filesystem) return storage.id;

  const placement = placementOf(storage.filesystems, place.machine);
  const below = pathComponents(relativePath);
  for (const spelling of placement.spellings(filesystem, relativePath)) {
    const found = placement.resolve(spelling);
    if (found?.filesystem.id !== storage.id || found.relativePath !== relativePath) continue;

    const above = spelling.length - below.length;
    const endsInRow = above >= 0 && below.every((component, index) => spelling[above + index] === component);
    if (endsInRow) return { machine: place.machine, path: `/${spelling.slice(0, above).join("/")}` };
    return { machine: place.machine, path: `/${spelling.join("/")}`, row: relativePath };
  }

  return storage.id;
}

/**
 * filesystemPageAddress is what a link to a Filesystem's own page names it by. That is its root's
 * address, except for a Filesystem without an alias whose root is the folder `/`, the one at `/` or
 * a Mac's boot Data volume: that address is the machine's page, so its own page is opened by its ID.
 */
export function filesystemPageAddress(storage: AddressedStorage): StorageAddress {
  const address = rowAddress(storage, "");
  if (typeof address !== "string" && pathComponents(address.path).length === 0) return storage.id;
  return address;
}

/** linkAddress is what a link names a row by: rowAddress, except that a page reached by its storage's ID keeps linking by ID. */
export function linkAddress(storage: AddressedStorage, relativePath: string): StorageAddress {
  return storage.byID ? storage.id : rowAddress(storage, relativePath);
}

/** addressedFilesystem is the Filesystem a `/s/…` address opens and the path inside it, when it opens one. */
export function addressedFilesystem(pathname: string, lists: StorageLists): MachinePathMatch | undefined {
  const raw = pathname.split("/")[2];
  if (raw === undefined) return undefined;

  try {
    const segment = decodeURIComponent(raw);
    const reading = readSegment(segment, lists);
    if ((reading.kind === "id" || reading.kind === "name") && reading.filesystem) return { filesystem: reading.filesystem, relativePath: parseStoragePathname(pathname, segment) };
    if (reading.kind !== "machine") return undefined;

    return resolveMachinePath(lists.filesystems, segment, parseMachinePathname(pathname, segment));
  } catch (error) {
    if (error instanceof StoragePathURLParseError || error instanceof URIError) return undefined;
    throw error;
  }
}

/** namedBelow names a path below a storage by its last component before the storage, `runs/ · archive`; a storage's root is the storage alone. */
function namedBelow(pathname: string, storage: string) {
  const below = pathname.split("/").slice(3).filter(Boolean).at(-1);
  if (below === undefined) return storage;

  try { return `${decodeURIComponent(below)}${pathname.endsWith("/") ? "/" : ""} · ${storage}`; } catch { return storage; }
}

/**
 * addressTitle names a `/s/…` address the way its page shows it, from the same raw path the page
 * reads: a machine's name for its page, `machine › /path` for any other address on a machine, and
 * for a Filesystem's ID when that machine address leads back to the same row; otherwise the first
 * segment as written, after the path's last component where the address is below the storage's
 * root. It is undefined for an address it cannot read.
 */
export function addressTitle(pathname: string, lists: StorageLists): string | undefined {
  const raw = pathname.split("/")[2];
  if (raw === undefined) return undefined;

  let segment: string;
  try { segment = decodeURIComponent(raw); } catch { return undefined; }

  if (readSegment(segment, lists).kind === "machine") {
    try {
      const path = parseMachinePathname(pathname, segment);
      return path === "/" ? segment : `${segment} › ${path}`;
    } catch { return segment; }
  }

  const opened = addressedFilesystem(pathname, lists);
  if (!opened || opened.filesystem.slug !== null) return namedBelow(pathname, segment);

  const named = { filesystems: lists.filesystems, id: opened.filesystem.id, mountedAt: filesystemMountedAt(opened.filesystem), slug: null };
  const address = rowAddress(named, opened.relativePath);
  return typeof address === "string" ? segment : `${address.machine} › ${machineAddressPath(address, opened.relativePath)}`;
}

/**
 * PlacedFilesystem is a Filesystem under its machine, with its path as shown and the components of
 * its registration locator, which compare places.
 */
export type PlacedFilesystem = { components: string[]; filesystem: Filesystem; path: string };

/** comparePaths orders two paths component by component; a path comes before the paths inside it. */
export function comparePaths(left: string[], right: string[]) {
  for (let index = 0; index < Math.min(left.length, right.length); index += 1) {
    const compared = left[index].localeCompare(right[index]);
    if (compared) return compared;
  }

  return left.length - right.length;
}

/**
 * placeFilesystems orders a machine's Filesystems by registration path, component by component,
 * so each one follows the Filesystem it lies inside. A Mac's boot Data volume is at `/`, where its
 * boot volume group shows it, and so comes first.
 */
export function placeFilesystems(filesystems: Filesystem[]): PlacedFilesystem[] {
  return filesystems
    .map((filesystem) => filesystem.boot_volume_group
      ? { components: [], filesystem, path: filesystem.boot_volume_group.root }
      : { components: rootOf(filesystem)?.components ?? locatorComponents(filesystem.locator), filesystem, path: locatorPath(filesystem.locator) })
    .sort((left, right) => comparePaths(left.components, right.components) || left.filesystem.id.localeCompare(right.filesystem.id));
}

/**
 * useFilesystemHref links a Filesystem known only by its ID, as a result page holds it: by its
 * machine address once the loaded Filesystem list confirms that address leads back to it, and by
 * its ID until then or otherwise.
 */
export function useFilesystemHref() {
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const items = storage.data && machines.data ? recordFilesystems(storage.data, machines.data) : undefined;

  return (id: string, search?: RecordSearch) => {
    const filesystem = items?.find((item) => item.id === id);
    return resourceHref("filesystem", filesystem ? filesystemPageAddress(namedStorage(filesystem, items)) : id, "", search);
  };
}
