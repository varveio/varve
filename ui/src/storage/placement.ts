import type { Filesystem } from "./machines";
import { pathComponents } from "../navigation";
import { locatorPath } from "./storageLabels";

/**
 * Placement resolves the addresses of one machine from its Filesystems alone, as the server and
 * the CLI do (`Machine.Resolve` in `internal/storagepath/placement.go`). On a machine with a boot
 * volume group, a Mac's boot Data volume, every path is first written in its Data spelling:
 * through the deepest firmlink whose machine path contains it, into the Data volume's locator. On
 * any other machine nothing is rewritten. Paths are component lists, compared exactly; a locator
 * component that is not UTF-8 keeps its bytes (locatorComponents), so it never equals a typed
 * name, and a row below one has no spelling to write.
 */
export type Placement = {
  /** boot is the machine's boot Data volume, when it has a boot volume group. */
  boot?: Filesystem;
  dataSpelling(path: string[]): string[];
  machineSpelling(dataPath: string[]): string[] | undefined;
  resolve(path: string[]): { filesystem: Filesystem; relativePath: string } | undefined;
  spellings(filesystem: Filesystem, relativePath: string): string[][];
};

type Firmlink = { machine: string[]; target: string[] };

/** placementOf prepares the Filesystems of the machine named `machine` for resolution. */
export function placementOf(filesystems: Filesystem[], machine: string): Placement {
  // An older server sends a null machine despite the type.
  const own = filesystems.filter((item) => (item.machine as Filesystem["machine"] | null)?.name === machine);
  const roots = new Map(own.map((filesystem) => [filesystem.id, rootOf(filesystem)]));

  // The first Filesystem with a boot volume group and a place gives the machine its group, rooted at `/`.
  const boot = own.find((filesystem) => filesystem.boot_volume_group && roots.get(filesystem.id)?.windows === false);
  const data = boot ? roots.get(boot.id)!.components : [];
  const firmlinks: Firmlink[] = (boot?.boot_volume_group?.firmlinks ?? [])
    .filter((firmlink) => firmlink.machine_path.startsWith("/") && canonical(firmlink.machine_path.slice(1)) && canonical(firmlink.filesystem_path))
    .map((firmlink) => ({ machine: pathComponents(firmlink.machine_path), target: pathComponents(firmlink.filesystem_path) }));

  // A machine's paths are all Windows paths or all not (addStorage).
  const windows = [...roots.values()].every((root) => root?.windows);
  const dataSpelling = (path: string[]) => {
    if (windows) return windowsSpelling(path);

    const through = deepest(firmlinks.filter((firmlink) => startsWith(path, firmlink.machine)), (firmlink) => firmlink.machine.length);
    return through ? [...data, ...through.target, ...path.slice(through.machine.length)] : path;
  };
  const machineSpelling = (dataPath: string[]) => {
    if (!boot) return undefined;
    if (same(dataPath, data)) return [];

    const through = deepest(firmlinks.filter((firmlink) => startsWith(dataPath, [...data, ...firmlink.target])), (firmlink) => firmlink.target.length);
    return through ? [...through.machine, ...dataPath.slice(data.length + through.target.length)] : undefined;
  };
  const places = new Map(own.flatMap((filesystem) => {
    const root = roots.get(filesystem.id);
    return root ? [[filesystem.id, dataSpelling(root.components)] as const] : [];
  }));

  const resolve = (path: string[]) => {
    // No name holds a NUL, so a path with one names no row, never one that is not UTF-8.
    if (path.some((component) => component.includes("\u0000"))) return undefined;
    if (boot && path.length === 0) return { filesystem: boot, relativePath: "" };

    const spelled = dataSpelling(path);
    const containing = own.filter((filesystem) => {
      const place = places.get(filesystem.id);
      return place !== undefined && startsWith(spelled, place);
    });
    const found = deepest(containing, (filesystem) => places.get(filesystem.id)!.length);
    // Two Filesystems at one place name no row; the record never holds them.
    if (!found || containing.filter((filesystem) => places.get(filesystem.id)!.length === places.get(found.id)!.length).length > 1) return undefined;

    return { filesystem: found, relativePath: spelled.slice(places.get(found.id)!.length).join("/") };
  };

  const spellings = (filesystem: Filesystem, relativePath: string) => {
    const root = roots.get(filesystem.id);
    if (!root || !utf8(root.components)) return [];

    const dataPath = dataSpelling([...root.components, ...pathComponents(relativePath)]);
    if (filesystem.id === boot?.id && relativePath === "") return [[], dataPath];

    const shown = machineSpelling(dataPath);
    return shown && !same(shown, dataPath) ? [shown, dataPath] : [dataPath];
  };

  return { boot, dataSpelling, machineSpelling, resolve, spellings };
}

/** Root is a Filesystem's place as a machine address spells it, and whether that is a Windows path. */
export type Root = { components: string[]; windows: boolean };

/**
 * rootOf reads a Filesystem's place from its locator: a Windows path begins with a drive, or with a
 * network share's server and share. `path`, the path as its machine spells it, settles a locator
 * that could be a drive or a POSIX folder of its name, as one of a server's own machine can.
 */
export function rootOf(filesystem: Pick<Filesystem, "locator" | "path">): Root | undefined {
  const { locator, path } = filesystem;
  if (locator.startsWith("file:///")) {
    const components = locatorComponents(locator);
    const windows = path === undefined ? /^file:\/\/\/[A-Za-z]:(\/|$)/.test(locator) : /^[A-Za-z]:/.test(path);
    return { components: windows ? windowsSpelling(components) : components, windows };
  }
  if (!locator.startsWith("file://")) return undefined;

  const components = windowsSpelling(locatorComponents(`file:///${locator.slice("file://".length)}`));
  return components.length > 1 ? { components, windows: true } : undefined;
}

/** windowsSpelling writes a Windows path's drive, or its server and share, in the one case that places are compared in: only for the letters A to Z does case not matter. */
function windowsSpelling(path: string[]): string[] {
  if (/^[A-Za-z]:$/.test(path[0] ?? "")) return [path[0].toUpperCase(), ...path.slice(1)];
  return path.map((component, index) => index < 2 ? component.replace(/[A-Z]/g, (letter) => letter.toLowerCase()) : component);
}

/**
 * locatorComponents are a file locator's path components as identities: each decoded, or kept
 * encoded behind a NUL when it is not UTF-8, so a literal `%20` in a name never equals a space.
 */
export function locatorComponents(locator: string): string[] {
  let pathname: string;
  try { pathname = new URL(locator).pathname; } catch { return pathComponents(locatorPath(locator)); }

  return pathComponents(pathname).map((raw) => {
    try { return decodeURIComponent(raw); } catch { return `\u0000${raw}`; }
  });
}

/**
 * canonical says whether `path` is a canonical Filesystem path other than the root, as a firmlink's
 * paths are below `/` (`Firmlink` in `api/v1/openapi.yaml`); a firmlink outside that grammar is ignored.
 */
function canonical(path: string) {
  return path !== "" && !path.includes("\u0000") && path.split("/").every((component) => component !== "" && component !== "." && component !== "..");
}

/** utf8 says whether every component is UTF-8, so a path made of them can be written. */
function utf8(components: string[]) {
  return components.every((component) => !component.startsWith("\u0000"));
}

/** startsWith says whether `path` lies at or below `base`, by components. */
export function startsWith(path: string[], base: string[]) {
  return base.length <= path.length && base.every((component, index) => component === path[index]);
}

function same(left: string[], right: string[]) {
  return left.length === right.length && startsWith(left, right);
}

/** deepest is the item with the greatest depth, the first of equals. */
function deepest<T>(items: T[], depth: (item: T) => number): T | undefined {
  return items.reduce<T | undefined>((best, item) => best === undefined || depth(item) > depth(best) ? item : best, undefined);
}
