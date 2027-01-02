import { vi } from "vitest";
import type { EntryPage } from "../api/v1/contents";
import type { Inventory } from "../api/v1/inventories";
import type { Machine } from "../api/v1/machines";
import type { PathUsage } from "../api/v1/usage";
import type { Path } from "../api/v1/paths";
import type { Storage } from "../api/v1/storage";
import { archiveRoot, devbox, Failure, labbox, page, record, work } from "./v1";
import { archiveInUse, archiveRunning } from "./v1-inventories";
import { workUsage } from "./v1-usage";

/**
 * The machine page fixture gives devbox seven Filesystems, including a root with an inventory in
 * use and nested mounts, and gives labbox one Filesystem at `/data`.
 */
export const ROOT = "fs_00000000000000000010";
export const HOME = "fs_00000000000000000020";
export const WORK = "fs_00000000000000000030";
export const SRV = "fs_00000000000000000040";
export const NODE_MODULES = "fs_00000000000000000050";
export const HOME_CACHE = "fs_00000000000000000060";
export const DATA = "fs_00000000000000000070";
export const USB = "fs_00000000000000000080";

/** inventoryOf is the ID a listing of a Filesystem gets in this story. */
export function inventoryOf(storageID: string) {
  return `inv_${storageID.slice(3)}`;
}

/** rootInventory is the inventory in use of the Filesystem at `/`. */
export const rootInventory = { ...archiveInUse, id: inventoryOf(ROOT), storage_id: ROOT } satisfies Inventory;

function filesystem(id: string, slug: string, path: string, machineID = devbox.id, inventoryID: string | null = null): Storage {
  return { ...work, id, slug, uri: `file://${path}`, inventory_id: inventoryID, filesystem: { ...work.filesystem, machine_id: machineID, path } };
}

export const machineStorage: Storage[] = [
  filesystem(WORK, "work", "/workspaces"),
  filesystem(ROOT, "root", "/", devbox.id, rootInventory.id),
  filesystem(HOME, "home", "/home"),
  filesystem(SRV, "srv", "/srv"),
  filesystem(DATA, "data", "/data", labbox.id),
  filesystem(NODE_MODULES, "node-modules", "/workspaces/app/node_modules"),
  filesystem(HOME_CACHE, "cache", "/home/u/.cache"),
  filesystem(USB, "usb", "/mnt/usb"),
];

/** measuredRoot is a Filesystem's root as a live refresh three days ago measured it, `bytes` in 3 files. */
export function measuredRoot(storageID: string, bytes: number, observation: Partial<NonNullable<Path["observation"]>> = {}): Path {
  const observed = { ...archiveRoot.observation, observed_at: new Date(Date.now() - 3 * 86_400_000).toISOString(), source: "live", inventory_id: null, kind: "directory", subtree: { ...archiveRoot.observation.subtree, size_bytes: bytes, unmeasured_entries: 4 } } as const;
  return { ...archiveRoot, storage_id: storageID, observation: { ...observed, ...observation } };
}

/** unmeasuredRoot is a Filesystem's registered root that nothing has measured. */
export function unmeasuredRoot(storageID: string): Path {
  return { ...archiveRoot, storage_id: storageID, observation: null };
}

/** MachineStory is what a test changes in the story; the rest answers as above. */
export type MachineStory = {
  /** The server's features (`Server.features`). */
  features?: string[];
  /** The record's own machine (`Record.machine`), devbox where not given. */
  machine?: Machine | null;
  /** The inventory in use of the Filesystem at `/`, rootInventory where not given. */
  inventory?: Inventory;
  /** What the Overview of the Filesystem at `/` changes of workUsage. */
  overview?: Partial<PathUsage>;
  /** Each Filesystem's page of entries at its root; without one, its read is unexpected. */
  entries?: Record<string, EntryPage>;
  /** Each Filesystem's root read; a Filesystem without one has a registered root nothing measured. */
  roots?: Record<string, Path | Failure>;
  /** The inventories listed for the Filesystem at `/`, newest first. */
  listed?: Inventory[];
  /** Each new listing's reads in order, the last repeated; without one it completes at once and is in use. */
  scripts?: Record<string, Partial<Inventory>[]>;
  /** A refusal of the request for a listing of a Filesystem. */
  refused?: Record<string, Failure>;
};

/** Post is a write the page sent: its method's target, without the query, and the query's `path`. */
export type Post = { path: string; at: string | null };

/**
 * serveMachine answers the machine page's v1 reads from the story, follows each listing a test
 * starts by its script, and records every write. Anything else is a 404 the test sees in `unexpected`.
 */
export function serveMachine(story: MachineStory = {}) {
  const posts: Post[] = [];
  const unexpected: string[] = [];
  const scripts = Object.fromEntries(Object.entries(story.scripts ?? {}).map(([id, script]) => [id, [...script]]));
  const roots: Record<string, Path | Failure> = { [ROOT]: measuredRoot(ROOT, 2048), ...story.roots };

  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = new URL(String(input), "http://varve.test");
    const path = url.pathname.replace(/^\/api\/v1/, "");
    const answer = (value: unknown) => value instanceof Failure
      ? Response.json({ error: { code: value.code, message: value.message, details: {}, request_id: null } }, { status: value.status })
      : Response.json(value);

    // The record's query is a read sent as a POST: no registered path matches it.
    if (path === "/paths/query") return answer({ items: [], total: 0, next_cursor: null });
    if (init?.method === "POST") {
      posts.push({ path, at: url.searchParams.get("path") });
      const listing = /^\/storage\/(fs_[^/]+)\/inventories$/.exec(path);
      if (listing && story.refused?.[listing[1]]) return answer(story.refused[listing[1]]);
      if (listing) return answer({ inventory: { ...archiveRunning, id: inventoryOf(listing[1]), storage_id: listing[1], status: "pending", progress: null }, created: true });
    }

    const storage = /^\/storage\/(fs_[^/]+)(\/path|\/usage|\/entries)?$/.exec(path);
    const machine = /^\/machines\/([^/]+)$/.exec(path);
    const inventory = /^\/inventories\/(inv_[^/]+)$/.exec(path);
    if (path === "/record") return answer({ ...record, server: { features: story.features ?? [] }, own_machine: story.machine === undefined ? devbox : story.machine });
    if (path === "/storage") return answer(page(machineStorage));
    if (path === "/machines") return answer(page([devbox, labbox]));
    if (machine) return answer([devbox, labbox].find((item) => item.slug === machine[1] || item.id === machine[1]) ?? new Failure(404, "NOT_FOUND"));
    if (storage && storage[2] === "/path") return answer(roots[storage[1]] ?? unmeasuredRoot(storage[1]));
    if (storage && storage[2] === "/usage") return answer({ ...workUsage, storage_id: storage[1], ...(storage[1] === ROOT && { inventory_id: rootInventory.id }), ...(storage[1] === ROOT ? story.overview : {}) });
    if (storage && storage[2] === "/entries" && story.entries?.[storage[1]]) return answer(story.entries[storage[1]]);
    if (storage && !storage[2]) return answer(machineStorage.find((item) => item.id === storage[1]) ?? new Failure(404, "NOT_FOUND"));
    if (path === "/inventories") {
      const listed = url.searchParams.get("storage") === ROOT ? story.listed ?? [rootInventory] : [];
      const status = url.searchParams.get("status");
      return answer(page(status ? listed.filter((item) => item.status === status) : listed));
    }
    if (inventory?.[1] === rootInventory.id && !scripts[ROOT]) return answer(story.inventory ?? rootInventory);
    if (inventory) {
      const storageID = `fs_${inventory[1].slice(4)}`;
      const listed = story.listed?.find((item) => item.id === inventory[1]);
      if (listed) return answer(listed);
      const script = scripts[storageID] ?? [{}];
      const next = script.length > 1 ? script.shift()! : script[0];
      return answer({ ...archiveInUse, id: inventory[1], storage_id: storageID, ...next });
    }

    unexpected.push(`${init?.method ?? "GET"} ${path}`);
    return answer(new Failure(404, "NOT_FOUND"));
  });
  vi.stubGlobal("fetch", fetcher);

  return { fetcher, posts, unexpected };
}
