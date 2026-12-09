import { type QueryKey, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import type { Filesystem } from "./machines";
import { pathRecordQuery, type PathRow } from "../explorer/legacyRows";
import type { Boundary } from "../components/PathList";
import { resourceHref } from "../navigation";
import { sizeLabel } from "../overview/cost";
import { savedSizeBound, sizeFacts, swathRunSuffix } from "../paths/metrics";
import { relativeTime } from "../paths/RelativeTime";
import { filesystemsBelow } from "./nested";
import { filesystemPageAddress } from "./addresses";
import { locatorPath, namedStorage } from "./storageLabels";

/** watched holds what each element on watch does when it comes on screen or leaves it, under one observer for the page. */
const watched = new Map<Element, (shown: boolean) => void>();
let observer: IntersectionObserver | undefined;

/** watch calls `onShown` as the element comes on screen and leaves it, until the returned stop. */
function watch(element: Element, onShown: (shown: boolean) => void) {
  observer ??= new IntersectionObserver((entries) => {
    for (const entry of entries) watched.get(entry.target)?.(entry.isIntersecting);
  });
  watched.set(element, onShown);
  observer.observe(element);
  return () => {
    watched.delete(element);
    observer?.unobserve(element);
    // The last element gone takes the observer with it, so the next page starts a fresh one.
    if (watched.size === 0) {
      observer?.disconnect();
      observer = undefined;
    }
  };
}

/**
 * useSeen reports whether the element has been on screen, so a row makes its optional read only
 * once it is shown; an element that wants no read (`watch` false) is not watched. With `dwell`,
 * the element must stay on screen that many milliseconds, so rows scrolled past ask for nothing.
 * A browser without IntersectionObserver counts every row as shown.
 */
export function useSeen<T extends Element>(wanted = true, { dwell = 0 } = {}) {
  const ref = useRef<T>(null);
  const [seen, setSeen] = useState(() => typeof IntersectionObserver === "undefined");

  useEffect(() => {
    const element = ref.current;
    if (seen || !wanted || !element) return;

    let timer: ReturnType<typeof setTimeout> | undefined;
    const stop = watch(element, (shown) => {
      clearTimeout(timer);
      if (shown && dwell <= 0) setSeen(true);
      else if (shown) timer = setTimeout(() => setSeen(true), dwell);
    });
    return () => {
      clearTimeout(timer);
      stop();
    };
  }, [dwell, seen, wanted]);

  return [ref, seen] as const;
}

/**
 * VolumeSize is one Filesystem's own size as its root's last refresh measured it: bytes, space on
 * disk (null where the refresh recorded none) and files, and where the figures came from.
 */
export type VolumeSize = { bytes: number | null; allocated: number | null; files: number; bound: boolean; source: string; nestedMounts?: number };

/** volumeSize reads a volume's size from its root, or undefined when nothing measured it. */
export function volumeSize(name: string, root: PathRow | null | undefined): VolumeSize | undefined {
  if (!root?.stats) return undefined;

  const observed = root.observed_at ? ` · observed ${relativeTime(root.observed_at)}${swathRunSuffix(root.observation_source)}` : "";
  return { bytes: root.stats.bytes, allocated: root.stats.allocated_bytes ?? null, files: root.stats.count, bound: savedSizeBound(root), nestedMounts: root.exclusions?.nested_mount, source: `From the filesystem ${name}${observed}` };
}

/**
 * Volumes are the other Filesystems of the machine met while browsing one of them: `inside` lists
 * those at or below a folder of it, from the Filesystem list the page already holds, by the
 * placement Files uses; `canRead` says whether their roots can be read for their sizes.
 */
export type Volumes = { canRead: boolean; inside(path: string): Filesystem[] };

/** volumesOf finds the volumes in a Filesystem's folders; with `strictly`, one starting at the folder itself is left out. */
export function volumesOf(filesystems: Filesystem[] | undefined, ownerID: string, canRead: boolean, strictly: boolean): Volumes {
  return {
    canRead,
    inside: (path) => !filesystems || path === ""
      ? []
      : filesystemsBelow(filesystems, ownerID, path).filter((item) => !strictly || item.relative !== path).map((item) => item.filesystem),
  };
}

/** volumeName is how a volume met while browsing is named: its alias, else its path. */
export function volumeName(filesystem: Filesystem) {
  return filesystem.slug ?? locatorPath(filesystem.locator);
}

/**
 * keptRead makes a volume's root read once and keep it for the session: a failed read is not
 * retried, and a row seen again is not read again.
 */
const keptRead = { gcTime: Infinity, retry: false, retryOnMount: false, staleTime: Infinity } as const;

/**
 * useUnfailed says whether the read with a query key has not failed while its cache entry lasts.
 * A row seen again starts its read disabled until it is on screen, and enabling a failed read
 * would ask again, so a read kept once per session or visit is enabled only while unfailed.
 */
export function useUnfailed() {
  const client = useQueryClient();
  return (queryKey: QueryKey) => client.getQueryState(queryKey)?.status !== "error";
}

/**
 * useVolumeRoot reads the root of the Filesystem that starts at a row once the row is on screen,
 * and keeps it. It answers undefined for a row where no Filesystem starts.
 */
export function useVolumeRoot<T extends Element>(filesystem: Filesystem | undefined, canRead: boolean) {
  const unfailed = useUnfailed();
  const [ref, seen] = useSeen<T>(Boolean(filesystem) && canRead);
  const root = useQuery({ ...pathRecordQuery(filesystem?.id ?? "", ""), ...keptRead, enabled: filesystem !== undefined && canRead && seen && unfailed(pathRecordQuery(filesystem.id, "").queryKey) });
  const size = filesystem && !root.isError ? volumeSize(volumeName(filesystem), root.data) : undefined;

  return [ref, size] as const;
}

/** useVolumeSizes are the sizes of several volumes, each root read once `read` is set and kept. */
function useVolumeSizes(filesystems: Filesystem[], read: boolean) {
  const unfailed = useUnfailed();
  const roots = useQueries({ queries: filesystems.map((filesystem) => ({ ...pathRecordQuery(filesystem.id, ""), ...keptRead, enabled: read && unfailed(pathRecordQuery(filesystem.id, "").queryKey) })) });

  return new Map(filesystems.map((filesystem, index) => [filesystem.id, roots[index].isError ? undefined : volumeSize(volumeName(filesystem), roots[index].data)]));
}

/**
 * VolumesInside is the quiet line of a folder that holds other Filesystems of the machine deeper
 * inside: their own sizes in the order of their names, read from each one's root once the line is
 * on screen. The folder's own figures stay as its listing measured them; nothing here is added to them.
 */
export function VolumesInside({ canRead, className, filesystems }: { canRead: boolean; className: string; filesystems: Filesystem[] }) {
  const [ref, seen] = useSeen<HTMLSpanElement>();
  const named = [...filesystems].sort((left, right) => volumeName(left).localeCompare(volumeName(right)));
  const read = useVolumeSizes(named, canRead && seen);
  const sizes = named.map((filesystem) => read.get(filesystem.id));
  const count = named.length === 1 ? "a volume inside" : `${named.length.toLocaleString()} volumes inside`;

  const each = named.map((filesystem, index) => {
    const size = sizes[index];
    return size
      ? `${sizeFacts("filesystem", sizeLabel(size.bytes, size.bound), sizeLabel(size.allocated, size.bound))} · ${size.source}`
      : `${volumeName(filesystem)} · Size unavailable`;
  });

  const phone = named.flatMap((filesystem, index) => {
    const size = sizes[index];
    return size ? [`${volumeName(filesystem)} ${sizeFacts("filesystem", sizeLabel(size.bytes, size.bound), sizeLabel(size.allocated, size.bound))}`] : [];
  });

  return <span className={className} ref={ref} title={sizes.some(Boolean) ? `Separate filesystems, each size its own and never added to this folder's: ${each.join("; ")}` : undefined}>
    {count}{phone.length > 0 && <span className="phone-facts">: {phone.join("; ")}</span>}
  </span>;
}

/**
 * FilesystemStart is a path of a Filesystem where another Filesystem of its machine starts, and
 * that Filesystem. `key` is its place in its Data spelling: two Filesystems may start at one path,
 * such as `/workspaces` and `/System/Volumes/Data/workspaces` on a Mac's Data volume, and each keeps
 * its own row.
 */
export type FilesystemStart = { filesystem: Filesystem; key: string; path: string };

/**
 * filesystemStarts lists each path of a Filesystem where another Filesystem of its machine starts,
 * from the Filesystem list the page already holds: the same placement Files uses, compared by
 * machine ID and path components, so a row links to the Filesystem placed there. A path that is
 * not UTF-8 is not placed.
 */
export function filesystemStarts(filesystems: Filesystem[] | undefined, ownerID: string): FilesystemStart[] {
  if (!filesystems) return [];

  return filesystemsBelow(filesystems, ownerID, "").flatMap((item) => item.relative ? [{ filesystem: item.filesystem, key: item.place, path: item.relative }] : []);
}

/** boundaryOf is how a row where `filesystem` starts names and opens it. */
export function boundaryOf(filesystem: Filesystem, filesystems: Filesystem[] | undefined): Boundary {
  return { filesystem, href: resourceHref("filesystem", filesystemPageAddress(namedStorage(filesystem, filesystems)), ""), name: filesystem.slug ?? locatorPath(filesystem.locator) };
}

/** PinnedVolume is a row where another Filesystem starts directly in the folder listed: its path, its name there, that Filesystem, and its start's key. */
export type PinnedVolume = { boundary: Boundary; key: string; name: string; path: string };

/**
 * pinnedVolumes are the rows where another Filesystem starts directly in the folder `relativePath`, in
 * name order. They come from the Filesystem list the page holds, so Files and Overview pin every
 * one at the top, none waits for a listing's page, and none moves when its size arrives.
 */
export function pinnedVolumes(starts: FilesystemStart[], relativePath: string, filesystems: Filesystem[] | undefined): PinnedVolume[] {
  const below = relativePath === "" ? "" : `${relativePath}/`;

  return starts
    .filter(({ path }) => path !== relativePath && path.startsWith(below) && !path.slice(below.length).includes("/"))
    .map(({ filesystem, key, path }) => ({ boundary: boundaryOf(filesystem, filesystems), key, name: path.slice(below.length), path }))
    .sort((left, right) => left.name.localeCompare(right.name) || left.key.localeCompare(right.key));
}

/**
 * foldersHoldingVolumes are the folders directly in `relativePath` that hold another Filesystem starting
 * deeper inside, in name order, from the same placement as filesystemStarts.
 */
export function foldersHoldingVolumes(starts: FilesystemStart[], relativePath: string): string[] {
  const below = relativePath === "" ? "" : `${relativePath}/`;
  const names = new Set<string>();
  for (const { path } of starts) {
    if (path === relativePath || !path.startsWith(below)) continue;

    const rest = path.slice(below.length);
    const separator = rest.indexOf("/");
    if (separator > 0) names.add(rest.slice(0, separator));
  }

  return [...names].sort((left, right) => left.localeCompare(right)).map((name) => `${below}${name}`);
}
