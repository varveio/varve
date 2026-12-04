import { queryOptions } from "@tanstack/react-query";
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

type SettingsMember = keyof SettingsByMember;

type SettingsByMember = {
  filesystem: components["schemas"]["FilesystemSettings"];
  s3: components["schemas"]["S3Settings"];
  gcs: components["schemas"]["GCSSettings"];
  azure_blob: components["schemas"]["AzureBlobSettings"];
};

type Settings<Member extends SettingsMember> = SettingsByMember[Member];

/** storageSettings reads the requested settings when they apply to the storage's kind and protocol. */
export function storageSettings<Member extends SettingsMember>(
  storage: Storage,
  member: Member,
): Settings<Member> | null;
export function storageSettings(storage: Storage, member: SettingsMember): Settings<SettingsMember> | null {
  if (member === "filesystem" ? storage.kind !== "filesystem" : storage.kind !== "bucket" || storage.protocol !== member) {
    return null;
  }

  return storage.settings as Settings<SettingsMember>;
}

/** BrowserCreateSettings lists the create settings both browser bridges admit. */
type BrowserCreateSettings = {
  filesystem: { path: string; write_marker?: boolean; mount_only?: true };
  s3: { bucket: string; region: string; path_style?: boolean };
  gcs: { bucket: string };
};

/** NewStorage is the create body the browser sends. */
export type NewStorage = { slug?: string } & {
  [Member in keyof BrowserCreateSettings]: { settings: BrowserCreateSettings[Member] } &
    (Member extends "filesystem" ? { kind: "filesystem" } : { kind: "bucket"; protocol: Member });
}[keyof BrowserCreateSettings];

type StorageCreate = {
  [Member in keyof BrowserCreateSettings]: { member: Member; settings: BrowserCreateSettings[Member]; slug?: string };
}[keyof BrowserCreateSettings];

type StoragePatch = Required<Pick<components["schemas"]["StoragePatch"], "inventory_id">>;

/** storageBody builds a browser create body or an inventory selection patch. */
export function storageBody(input: StorageCreate): NewStorage;
export function storageBody(input: StoragePatch): StoragePatch;
export function storageBody(input: StorageCreate | StoragePatch): NewStorage | StoragePatch {
  if ("inventory_id" in input) return { inventory_id: input.inventory_id };

  const { member, settings, slug } = input;
  // StorageCreate pairs each member with the settings for that member.
  const selectors = member === "filesystem" ? { kind: "filesystem" } : { kind: "bucket", protocol: member };
  return { ...selectors, settings, ...(slug ? { slug } : {}) } as NewStorage;
}

/** CreateStorageResult is what adding storage did: the storage, whether it is new, and its marker. */
export type CreateStorageResult = Omit<components["schemas"]["CreateStorageResult"], "storage"> & { storage: Storage };

/** MarkerOutcome is what became of a Filesystem's marker that an add asked for. */
export type MarkerOutcome = components["schemas"]["MarkerOutcome"];

/** addStorage adds a Filesystem or a Bucket; storage already recorded answers `created: false`. */
export async function addStorage(request: NewStorage) {
  return post<CreateStorageResult>(route`/storage`, request);
}

/** updateStorage applies one edit to a storage; `inventory_id` puts that inventory in use. */
export async function updateStorage(storage: string, edit: StoragePatch) {
  return patch<Storage>(route`/storage/${storage}`, storageBody(edit));
}
