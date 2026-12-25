import { useQuery } from "@tanstack/react-query";
import { type Machine, recordMachine, recordQuery } from "../api/v1/machines";
import { clientsRead } from "../api/clientsRead";
import { type Storage, storageSettings } from "../api/v1/storage";
import type { StorageResource } from "../explorer/StorageExplorer";

/**
 * THIS_MACHINE and BUCKETS are the reserved `machine` URL values beside a machine name:
 * `?machine=_this` keeps this machine's Filesystems, `?machine=_buckets` keeps every
 * Bucket, and `?machine=NAME` keeps that machine's Filesystems. A machine name follows the
 * slug rule and begins with a letter or digit, so a value starting with `_` is never one.
 */
export const THIS_MACHINE = "_this";
export const BUCKETS = "_buckets";

/** Firmlink is one firmlink of a Mac's boot volume group: a machine path and the Filesystem path it leads to. */
export type Firmlink = { machine_path: string; filesystem_path: string };

/**
 * Filesystem is a Filesystem in the shape the machine-address placement, the volumes met while
 * browsing and the nested-Filesystem notes take, until they take the api/v1 Storage. Its machine
 * is named by slug, and its boot volume group, for a Mac's boot Data volume, puts it at `/`.
 */
export type Filesystem = {
  id: string;
  slug: string | null;
  locator: string;
  /** path is where the Filesystem is, as its machine spells it (`settings.path`). */
  path?: string;
  machine: { id: string; name: string };
  marker_expected: boolean;
  boot_volume_group: { root: "/"; firmlinks: Firmlink[] } | null;
  live_listing: boolean;
  created_at: string;
  updated_at: string;
};

/** BucketProvider names a Bucket's provider as the location pages and the inspector name it. */
export type BucketProvider = "s3" | "gcs" | "azblob";

/**
 * useRecordMachine reads the record's own machine (`getRecord`). pending is true while that read
 * is outstanding; machine is null while the record has none, and undefined when the read failed.
 */
export function useRecordMachine() {
  const record = useQuery(recordQuery);
  return { machine: record.isSuccess ? recordMachine(record.data) : undefined, pending: record.isPending, features: record.data?.server?.features ?? [] };
}

const legacyProviders: Record<string, BucketProvider> = { azure_blob: "azblob", gcs: "gcs", s3: "s3" };

/**
 * storageResource is a storage as the location pages read it. A Filesystem names its machine when
 * that is not the record's own, and where it is mounted. A Bucket names its provider, its cloud
 * account and its own AWS profile or Azure storage account. clientOnly says that only the client
 * that runs a command reads it (clientsRead).
 */
export function storageResource(storage: Storage, machines: Machine[], own: Machine | null | undefined, features?: string[]): StorageResource {
  const settings = storageSettings(storage, "filesystem");
  if (settings) {
    const machine = machines.find((item) => item.id === settings.machine_id)?.slug;
    const bootDisk = (settings.boot_volume_group ?? null) !== null;
    return {
      id: storage.id,
      inventory_retention: storage.inventory_retention,
      live_listing: storage.live_listing,
      liveSupported: features?.includes("live.filesystem"),
      inventory_id: storage.inventory_id,
      locator: storage.uri,
      machine: settings.machine_id === own?.id ? null : machine ?? "another machine",
      mountedAt: machine ? { machine, path: bootDisk ? "/" : settings.path } : undefined,
      slug: storage.slug,
    };
  }

  const protocol = storage.protocol;
  return {
    aws_profile: storageSettings(storage, "s3")?.profile ?? null,
    clientOnly: storage.reader === "client" && clientsRead(),
    cloud_account_id: storage.cloud_account_id,
    id: storage.id,
    inventory_retention: storage.inventory_retention,
    live_listing: storage.live_listing,
    liveSupported: features?.includes(`live.${protocol}`),
    inventory_id: storage.inventory_id,
    locator: storage.uri,
    region: storageSettings(storage, "s3")?.region ?? undefined,
    provider: protocol ? legacyProviders[protocol] : undefined,
    slug: storage.slug,
    storage_account: storageSettings(storage, "azure_blob")?.storage_account ?? null,
  };
}

/**
 * legacyFilesystem is a Filesystem of a machine in the shape above.
 */
function legacyFilesystem(storage: Storage, machine: Machine): Filesystem {
  const settings = storageSettings(storage, "filesystem")!;
  const boot = settings.boot_volume_group ?? null;
  return {
    boot_volume_group: boot ? { firmlinks: boot.firmlinks, root: "/" } : null,
    created_at: storage.created_at,
    id: storage.id,
    live_listing: storage.live_listing,
    locator: storage.uri,
    machine: { id: machine.id, name: machine.slug },
    marker_expected: settings.marker_required,
    path: settings.path,
    slug: storage.slug,
    updated_at: storage.updated_at,
  };
}

/** machineFilesystems is every Filesystem of a machine, in the shape above. */
export function machineFilesystems(storage: Storage[], machine: Machine): Filesystem[] {
  return storage.filter((item) => storageSettings(item, "filesystem")?.machine_id === machine.id).map((item) => legacyFilesystem(item, machine));
}

/** recordFilesystems is every Filesystem of the record, each machine's in the shape above. */
export function recordFilesystems(storage: Storage[], machines: Machine[]): Filesystem[] {
  return machines.flatMap((machine) => machineFilesystems(storage, machine));
}
