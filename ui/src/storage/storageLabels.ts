import type { MountedAt } from "../navigation";
import type { BucketProvider, Filesystem } from "./machines";

/** ListedBucket is what naming a Bucket needs: its ID and its slug. */
type ListedBucket = { id: string; slug: string | null };

/** providers is the one table of what each provider's Bucket is called. */
const providers: Record<BucketProvider, { label: string; noun: "bucket" | "container" }> = {
  azblob: { label: "Azure container", noun: "container" },
  gcs: { label: "GCS bucket", noun: "bucket" },
  s3: { label: "S3 bucket", noun: "bucket" },
};

/** bucketNoun is what a sentence calls a Bucket of the provider. */
export function bucketNoun(provider?: BucketProvider) {
  return provider ? providers[provider].noun : "bucket";
}

/** storageLabel names a storage resource's type: "Filesystem", or the Bucket's provider such as "S3 bucket" or "Azure container". */
export function storageLabel(kind: "filesystem" | "bucket", provider?: BucketProvider) {
  if (kind === "filesystem") return "Filesystem";
  return provider ? providers[provider].label : "Bucket";
}

/**
 * NamedStorage is what naming a storage needs: its ID, its slug, a Filesystem's locator, and,
 * for a Filesystem with a machine, where it is mounted and the loaded Filesystems a machine
 * address resolves against.
 */
type NamedStorage = { filesystems?: Filesystem[]; id: string; slug: string | null; locator?: string; mountedAt?: MountedAt };

/**
 * storageRef is the segment the inventories pages and a stable link use for a storage: its slug,
 * or a Filesystem's `fs_…` ID when it has none. No slug has an ID's shape, so the two never collide.
 */
export function storageRef(resource: NamedStorage) {
  return resource.slug ?? resource.id;
}

/**
 * storageName is how a storage is shown: its slug, or for a Filesystem without one its machine
 * and the path of its mount, `machine:/path` (a Mac's boot Data volume `mac:/System/Volumes/Data`),
 * or the path alone when its machine is unknown.
 */
export function storageName(resource: NamedStorage) {
  if (resource.slug !== null) return resource.slug;
  if (resource.mountedAt) return `${resource.mountedAt.machine}:${resource.locator ? locatorPath(resource.locator) : resource.mountedAt.path}`;
  return resource.locator ? locatorPath(resource.locator) : resource.id;
}

/**
 * filesystemMountedAt is where a Filesystem is: its machine's name and its machine path, which is
 * `/` for a Mac's boot Data volume, whose boot volume group shows it there, and otherwise the
 * absolute path of its `file://` locator. A Filesystem with another locator has no such place.
 */
export function filesystemMountedAt(filesystem: Pick<Filesystem, "boot_volume_group" | "locator" | "machine">): MountedAt | undefined {
  const machine = filesystem.machine.name;
  if (!filesystem.locator.startsWith("file://")) return undefined;

  return { machine, path: filesystem.boot_volume_group?.root ?? locatorPath(filesystem.locator) };
}

/**
 * namedStorage is a listed Filesystem or Bucket as naming it needs, with a Filesystem's place and
 * the loaded Filesystems its machine address is checked against, when the caller has them.
 */
export function namedStorage(resource: Filesystem | ListedBucket, filesystems?: Filesystem[]): NamedStorage {
  if (!resource.id.toLowerCase().startsWith("fs_")) return resource;

  const filesystem = resource as Filesystem;
  return { filesystems, id: filesystem.id, locator: filesystem.locator, mountedAt: filesystemMountedAt(filesystem), slug: filesystem.slug };
}

/** locatorPath decodes a `file://` locator to its path, a network share's beginning with its server; any other locator is shown as written. */
export function locatorPath(locator: string) {
  if (!locator.startsWith("file://")) return locator;

  let url: URL;
  try { url = new URL(locator.startsWith("file:///") ? locator : `file:///${locator.slice("file://".length)}`); } catch { return locator; }
  try { return url.pathname.split("/").map(decodeURIComponent).join("/"); } catch { return url.pathname; }
}
