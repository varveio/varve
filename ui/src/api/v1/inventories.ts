import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { rememberReport } from "../../inventories/startedReports";
import type { components } from "../v1.gen";
import { every, get, post, route } from "./request";

/** Inventory is one listing of a whole storage: made by the server, sent by a client, or imported (`origin`). */
export type Inventory = components["schemas"]["Inventory"];

export type InventoryStatus = components["schemas"]["InventoryStatus"];

export type InventoryPage = components["schemas"]["InventoryPage"];

/** CreateInventoryResult is an inventory, and whether the call that answered it recorded it. */
export type CreateInventoryResult = components["schemas"]["CreateInventoryResult"];

/** CreateInventoryRequest starts a live listing or a server-side provider report conversion. */
export type CreateInventoryRequest = components["schemas"]["CreateInventoryRequest"];

type InventoryChangeResult = components["schemas"]["InventoryChangeResult"];

/** ACTIVE_STATUSES are the statuses of an inventory whose listing has not ended. */
export const ACTIVE_STATUSES: readonly InventoryStatus[] = ["pending", "running", "canceling"];

/** inventoryKeys are the query keys of inventory reads; `all` is the prefix of every one. */
export const inventoryKeys = {
  all: ["v1", "inventory"] as const,
  forStorage: (storageID: string) => ["v1", "inventory", "storage", storageID] as const,
  active: (storageID: string) => ["v1", "inventory", "storage", storageID, "active"] as const,
  newest: (storageID: string, limit: number) => ["v1", "inventory", "storage", storageID, "newest", limit] as const,
  pages: (limit: number) => ["v1", "inventory", "pages", limit] as const,
  one: (inventoryID: string) => ["v1", "inventory", "one", inventoryID] as const,
};

/** InventorySelection is what `listInventories` selects by: one storage, by slug or ID, and one status. */
export type InventorySelection = { storage?: string; status?: InventoryStatus };

/** listInventories reads one page of inventories, newest first, after `cursor` when given. */
export async function listInventories(selection: InventorySelection, limit: number, cursor?: string, signal?: AbortSignal) {
  return get<InventoryPage>(route`/inventories`, { ...selection, limit, cursor }, signal);
}

/**
 * activeInventories reads every inventory of a storage whose listing has not ended, one status at
 * a time, since a list selects by one status.
 */
export async function activeInventories(storage: string, signal?: AbortSignal) {
  const lists = await Promise.all(ACTIVE_STATUSES.map((status) => every<Inventory>(route`/inventories`, { storage, status }, signal)));

  return lists.flat();
}

/** getInventory reads one inventory by its ID. */
export async function getInventory(inventoryID: string, signal?: AbortSignal) {
  return get<Inventory>(route`/inventories/${inventoryID}`, undefined, signal);
}

/**
 * createInventory starts a listing of a whole storage (live or converting a remote provider
 * report), or joins a compatible active one. Only a Bucket is listed without credentials;
 * `anonymous` and `report` are mutually exclusive. The report of a conversion is remembered under
 * its inventory (rememberReport), so a failed one can be asked for again.
 */
export async function createInventory(storage: string, request: boolean | CreateInventoryRequest) {
  const body = typeof request === "boolean" ? (request ? { anonymous: true } : {}) : request;
  const result = await post<CreateInventoryResult>(route`/storage/${storage}/inventories`, body);
  if (body.report) rememberReport(result.inventory.id, body.report);

  return result;
}

/**
 * importListing starts to import a listing that sits in an object store as an inventory of the
 * storage, by its address as typed (`commitInventory`). The inventory it answers is active until the
 * server has read the listing, and is then put in use as the contract's default says.
 */
export async function importListing(storage: string, location: string) {
  return post<CreateInventoryResult>(route`/storage/${storage}/inventories/commit`, { location });
}

/** cancelInventory asks a listing, or an import, to stop. The operation takes no body, so none is sent. */
export async function cancelInventory(inventoryID: string) {
  return post<InventoryChangeResult>(route`/inventories/${inventoryID}/cancel`, undefined);
}

/** resumeInventory starts another attempt of an interrupted listing. The operation takes no body, so none is sent. */
export async function resumeInventory(inventoryID: string) {
  return post<InventoryChangeResult>(route`/inventories/${inventoryID}/resume`, undefined);
}

/** inventoryQuery reads one inventory. */
export const inventoryQuery = (inventoryID: string) => queryOptions({
  queryKey: inventoryKeys.one(inventoryID),
  queryFn: ({ signal }) => getInventory(inventoryID, signal),
});

/** activeInventoriesQuery reads a storage's inventories whose listing has not ended. */
export const activeInventoriesQuery = (storageID: string) => queryOptions({
  queryKey: inventoryKeys.active(storageID),
  queryFn: ({ signal }) => activeInventories(storageID, signal),
});

/** newestInventoriesQuery reads a storage's newest inventories, at most `limit` of them. */
export const newestInventoriesQuery = (storageID: string, limit: number) => queryOptions({
  queryKey: inventoryKeys.newest(storageID, limit),
  queryFn: async ({ signal }) => (await listInventories({ storage: storageID }, limit, undefined, signal)).items,
});

/** inventoryPagesQuery reads every storage's inventories, `limit` at a time, page after page as asked. */
export const inventoryPagesQuery = (limit: number) => infiniteQueryOptions({
  queryKey: inventoryKeys.pages(limit),
  queryFn: ({ pageParam, signal }) => listInventories({}, limit, pageParam, signal),
  initialPageParam: undefined as string | undefined,
  getNextPageParam: (last) => last.next_cursor ?? undefined,
});
