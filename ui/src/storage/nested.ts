import type { Filesystem } from "./machines";
import type { Tags } from "../explorer/legacyRows";
import { pathComponents } from "../navigation";
import { comparePaths } from "./addresses";
import { placementOf, startsWith } from "./placement";

/**
 * RegisteredPlace is where a Filesystem is registered: its parent machine's ID and the components
 * of its registration path. A component that is not UTF-8 keeps its percent-encoded spelling
 * behind a NUL, which no decoded name holds, so it equals only itself, and `utf8` is false.
 */
export type RegisteredPlace = { components: string[]; machineID: string; utf8: boolean };

/** registeredPlace reads a Filesystem's place from its registration locator alone; bound locators take no part. */
export function registeredPlace(filesystem: Filesystem): RegisteredPlace | undefined {
  // An older server sends a null machine despite the type.
  const machineID = (filesystem.machine as Filesystem["machine"] | null)?.id;
  if (!machineID || !filesystem.locator.startsWith("file://")) return undefined;

  let url: URL;
  try { url = new URL(filesystem.locator); } catch { return undefined; }
  let utf8 = true;
  const components = pathComponents(url.pathname).map((raw) => {
    try { return decodeURIComponent(raw); } catch {
      utf8 = false;
      return `\u0000${raw}`;
    }
  });

  return { components, machineID, utf8 };
}

/**
 * FilesystemBelow is a Filesystem located at or below a folder. `place` is its registration path in
 * its Data spelling, which no other Filesystem of the machine shares. `path` is its absolute path
 * and `relative` its path inside the folder's Filesystem, both only when its path is UTF-8.
 */
export type FilesystemBelow = { filesystem: Filesystem; path?: string; place: string; relative?: string };

/**
 * spelledPlaces reads every Filesystem of the machine with `machineID` at its place in the Data
 * spelling of that machine's boot volume group (placementOf), the one namespace addresses use;
 * on any other machine a place is its registration path.
 */
function spelledPlaces(filesystems: Filesystem[], machineID: string) {
  // An older server sends a null machine despite the type.
  const ofMachine = filesystems.filter((item) => (item.machine as Filesystem["machine"] | null)?.id === machineID);
  const placement = placementOf(ofMachine, ofMachine[0]?.machine.name ?? "");
  const places = new Map(ofMachine.flatMap((filesystem) => {
    const place = registeredPlace(filesystem);
    return place ? [[filesystem.id, { ...place, components: placement.dataSpelling(place.components) }] as const] : [];
  }));

  return { placement, places };
}

/**
 * filesystemsBelow lists, in path order, every Filesystem other than the one with `ownerID` whose
 * parent is the same machine, by ID, and whose registration path, in its Data spelling, lies at or
 * under a spelling of the folder `relativePath` of that Filesystem, compared by components. A tag on the
 * folder reaches none of them. The root of a Mac's boot Data volume is also the machine's `/`, so
 * every other Filesystem of the Mac is below it.
 */
export function filesystemsBelow(filesystems: Filesystem[], ownerID: string, relativePath: string): FilesystemBelow[] {
  const owner = filesystems.find((item) => item.id === ownerID);
  const ownerPlace = owner && registeredPlace(owner);
  if (!ownerPlace) return [];

  const { placement, places } = spelledPlaces(filesystems, ownerPlace.machineID);
  const root = places.get(ownerID)!.components;
  const folder = placement.dataSpelling([...ownerPlace.components, ...pathComponents(relativePath)]);
  const shown = placement.machineSpelling(folder);
  const spellings = shown ? [folder, shown] : [folder];
  const below: Array<FilesystemBelow & { components: string[] }> = [];
  for (const filesystem of filesystems) {
    const other = filesystem.id === ownerID ? undefined : places.get(filesystem.id);
    const matched = other && spellings.find((spelling) => startsWith(other.components, spelling));
    if (!other || !matched) continue;

    const readable = other.utf8 && ownerPlace.utf8 && startsWith(folder, root);
    below.push({
      components: other.components,
      filesystem,
      path: other.utf8 ? `/${(placement.machineSpelling(other.components) ?? other.components).join("/")}` : undefined,
      place: `/${other.components.join("/")}`,
      relative: readable ? [...folder, ...other.components.slice(matched.length)].slice(root.length).join("/") : undefined,
    });
  }

  return below
    .sort((left, right) => comparePaths(left.components, right.components) || left.filesystem.id.localeCompare(right.filesystem.id))
    .map(({ filesystem, path, place, relative }) => ({ filesystem, path, place, relative }));
}

/**
 * ContainingFolder is the folder a Filesystem is mounted on: the deepest other Filesystem of its
 * machine whose registration path strictly contains its own, and the path inside that one.
 * `relativePath` is absent when the path inside cannot be written as UTF-8; `path`, the absolute path,
 * and `outerPath`, the containing Filesystem's path, are each absent when they cannot.
 */
export type ContainingFolder = { filesystem: Filesystem; outerPath?: string; path?: string; relativePath?: string };

/**
 * containingFolder finds the folder the Filesystem with `id` is mounted on, if it is inside
 * another, comparing places in their Data spelling. The machine's `/` is not a spelling here: a
 * folder of the sealed system is no folder of the Data volume, so its tags are never offered.
 */
export function containingFolder(filesystems: Filesystem[], id: string): ContainingFolder | undefined {
  const inner = filesystems.find((item) => item.id === id);
  const innerPlace = inner && registeredPlace(inner);
  if (!innerPlace) return undefined;

  const { placement, places } = spelledPlaces(filesystems, innerPlace.machineID);
  const place = places.get(id)!;
  let best: { filesystem: Filesystem; place: RegisteredPlace } | undefined;
  for (const filesystem of filesystems) {
    const outer = filesystem.id === id ? undefined : places.get(filesystem.id);
    if (!outer || outer.components.length >= place.components.length) continue;
    if (startsWith(place.components, outer.components) && (!best || outer.components.length > best.place.components.length)) best = { filesystem, place: outer };
  }
  if (!best) return undefined;

  const inside = place.components.slice(best.place.components.length);
  const shown = (components: string[]) => `/${(placement.machineSpelling(components) ?? components).join("/")}`;
  return {
    filesystem: best.filesystem,
    outerPath: best.place.utf8 ? shown(best.place.components) : undefined,
    path: place.utf8 ? shown(place.components) : undefined,
    relativePath: inside.some((component) => component.startsWith("\u0000")) ? undefined : inside.join("/"),
  };
}

/** FolderTag is one of the containing folder's tags as the nested Filesystem's root sees it. */
export type FolderTag = { key: string; reserved: boolean; value: string } & ({ state: "missing" } | { here: string; state: "differs" });

/**
 * folderTagsNotApplied compares the folder's effective tags with the root's direct ones: a key
 * the root carries with the same value is left out, one with another value differs, and the rest
 * are missing. A reserved `varve.` key is shown and never sent.
 */
export function folderTagsNotApplied(folder: Tags, root: Tags): FolderTag[] {
  const result: FolderTag[] = [];
  for (const [key, entry] of Object.entries(folder).sort(([left], [right]) => left.localeCompare(right))) {
    const own = root[key]?.inherited_from === null ? root[key] : undefined;
    const reserved = key.startsWith("varve.");
    if (own?.value === entry.value) continue;

    result.push(own ? { here: own.value, key, reserved, state: "differs", value: entry.value } : { key, reserved, state: "missing", value: entry.value });
  }

  return result;
}

/** tagsToAdd is what the add button sends: the writable missing keys, never a reserved or differing one. */
export function tagsToAdd(tags: FolderTag[]): Record<string, string> {
  return Object.fromEntries(tags.filter((tag) => tag.state === "missing" && !tag.reserved).map((tag) => [tag.key, tag.value]));
}
