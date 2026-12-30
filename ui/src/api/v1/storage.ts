import { queryOptions } from "@tanstack/react-query";
import type { SizeBasis } from "../../paths/metrics";
import type { components } from "../v1.gen";
import { every, get, patch, post, route } from "./request";

/**
 * Storage is a Filesystem or a Bucket; `kind` says which. `slug` is null for a Filesystem that has
 * none, which is named by its machine and path.
 */
export type Storage = components["schemas"]["Storage"];

/** Bucket is a Storage of kind `bucket`, which always has a slug. */
export type Bucket = Storage & { kind: "bucket"; slug: string };

/** isBucket reports whether a storage is a Bucket. */
export function isBucket(storage: Storage): storage is Bucket {
  return storage.kind === "bucket" && storage.slug !== null;
}

/** isRemoteFilesystem reports whether a storage is a Filesystem of no machine: one read over a protocol, as HDFS is, or known only by imported listings. */
export function isRemoteFilesystem(storage: Pick<Storage, "filesystem" | "kind">) {
  return storage.kind === "filesystem" && storage.filesystem === null;
}

/** storageSizeBasis is the size a storage shows: space on disk for a machine's Filesystem; length for a Bucket and for a Filesystem of no machine, whose listings record no space on disk. */
export function storageSizeBasis(storage: Pick<Storage, "filesystem" | "kind">): SizeBasis {
  return storage.kind === "filesystem" && !isRemoteFilesystem(storage) ? "allocated" : "logical";
}

/** storageKeys are the query keys of storage reads; `all` is the prefix of every one. */
export const storageKeys = {
  all: ["v1", "storage"] as const,
  list: ["v1", "storage", "list"] as const,
  one: (storage: string) => ["v1", "storage", "one", storage] as const,
};

/** listStorage reads every Filesystem and Bucket of the record: those without a slug first, then in slug order. */
export async function listStorage(signal?: AbortSignal) {
  return every<Storage>(route`/storage`, {}, signal);
}

/** getStorage reads one Filesystem or Bucket by its slug or ID. */
export async function getStorage(storage: string, signal?: AbortSignal) {
  return get<Storage>(route`/storage/${storage}`, undefined, signal);
}

export const storageListQuery = queryOptions({ queryKey: storageKeys.list, queryFn: ({ signal }) => listStorage(signal) });

export const storageQuery = (storage: string) => queryOptions({ queryKey: storageKeys.one(storage), queryFn: ({ signal }) => getStorage(storage, signal) });

/** storageOption is a Bucket's option as text, or null when it has none by that name. */
export function storageOption(storage: Storage, name: string): string | null {
  const value = storage.options?.[name];
  return value === undefined ? null : String(value);
}

/** BucketOptions are a Bucket's options by name. */
export type BucketOptions = components["schemas"]["BucketOptions"];

/** NewBucket says which Bucket and how it is read, as far as both browser bridges admit. */
export type NewBucket = Pick<components["schemas"]["CheckStorageRequest"], "uri" | "options" | "anonymous">;

/** NewStorage is the create body the browser sends: what both browser bridges admit. */
export type NewStorage = { slug?: string } & (
  | { filesystem: { path: string; write_marker?: boolean; mount_only?: true } }
  | NewBucket
);

type StoragePatch = Required<Pick<components["schemas"]["StoragePatch"], "inventory_id">>;

/** CreateStorageResult is what adding storage did: the storage, whether it is new, and its marker. */
export type CreateStorageResult = Omit<components["schemas"]["CreateStorageResult"], "storage"> & { storage: Storage };

/** MarkerOutcome is what became of a Filesystem's marker that an add asked for. */
export type MarkerOutcome = components["schemas"]["MarkerOutcome"];

/** addStorage adds a Filesystem or a Bucket; storage already recorded answers `created: false`. */
export async function addStorage(request: NewStorage) {
  return post<CreateStorageResult>(route`/storage`, request);
}

/** StorageCheck is whether a Bucket could be read, why not, and options that would make it readable. */
export type StorageCheck = components["schemas"]["StorageCheck"];

/** checkNewStorage tries to read a Bucket that need not be recorded, and records nothing. */
export async function checkNewStorage(bucket: NewBucket) {
  return post<StorageCheck>(route`/storage-check`, bucket);
}

/** updateStorage applies one edit to a storage; `inventory_id` puts that inventory in use. */
export async function updateStorage(storage: string, edit: StoragePatch) {
  return patch<Storage>(route`/storage/${storage}`, { inventory_id: edit.inventory_id });
}
