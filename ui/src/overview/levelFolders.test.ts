import { QueryClient } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import type { Entry } from "../api/v1/contents";
import { entryPage, folder } from "../test/overview-page";
import { archive } from "../test/v1";
import { atlasUsage, measure } from "../test/v1-usage";
import { levelFoldersQuery } from "./levelFolders";

afterEach(() => {
  vi.unstubAllGlobals();
});

const file: Entry = { ...folder("atlas/notes.txt", "prefix", 0, 0, null), kind: "object", entry: { size_bytes: 10, allocated_bytes: null, last_modified_at: null }, subtree: null };

it("follows cursors, ordered by kind last first, until the first object, and keeps the folders", async () => {
  const measured = folder("atlas/2026/", "directory", 310, 8246337208, null, "Results");
  const pages = [
    entryPage(atlasUsage, [{ ...measured, subtree: { ...measure(310, 8246337208, 4096), last_modified_at: null } }], { next_cursor: "next" }),
    entryPage(atlasUsage, [folder("atlas/drafts/", "prefix", 10, 3661768, null), file], { next_cursor: "more" }),
  ];
  const fetcher = vi.fn(async (input: string | URL | Request) => Response.json(pages[new URL(String(input), "http://varve.test").searchParams.has("cursor") ? 1 : 0]));
  vi.stubGlobal("fetch", fetcher);

  const level = await new QueryClient().fetchQuery(levelFoldersQuery(archive.id, atlasUsage.inventory_id, "atlas/"));

  expect(level.complete).toBe(true);
  expect(level.entries.map((entry) => entry.subtree?.allocated_bytes)).toEqual([4096, null]);
  expect(level.entries.map((entry) => [entry.path, entry.description])).toEqual([["atlas/2026/", "Results"], ["atlas/drafts/", null]]);
  expect(fetcher.mock.calls.map((call) => String(call[0]))).toEqual([
    `/api/v1/storage/${archive.id}/entries?path=atlas%2F&source=inventory&sort=kind&direction=desc&limit=1000`,
    `/api/v1/storage/${archive.id}/entries?path=atlas%2F&source=inventory&sort=kind&direction=desc&limit=1000&cursor=next`,
  ]);
});

it("refuses a page of another inventory than the Overview's, so nothing of it is joined", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(entryPage({ ...atlasUsage, inventory_id: "inv_d6jd41gfctc5g3p2m7zz" }, [folder("atlas/2026/", "prefix", 310, 8246337208, null, "Results")]))));

  await expect(new QueryClient().fetchQuery(levelFoldersQuery(archive.id, atlasUsage.inventory_id, "atlas/"))).rejects.toThrow("the inventory in use changed");
});

it.each([
  ["truncated", "truncated", undefined, null, true],
  ["unread-only", "truncated", 1, null, false],
  ["paginated", "full", undefined, "next", false],
] as const)("keeps %s size bounds separate from level completeness", async (_, coverage, unread_entries_only, next_cursor, sizeBound) => {
  const page = entryPage(atlasUsage, [folder("atlas/2026/", "prefix", 310, 8246337208, null)], { coverage, next_cursor });
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...page, listing: { ...page.listing, unread_entries_only } })));

  const level = await new QueryClient().fetchQuery(levelFoldersQuery(archive.id, atlasUsage.inventory_id, "atlas/", 1));

  expect({ complete: level.complete, bounds: level.entries.map((entry) => entry.sizeBound) }).toEqual({ complete: false, bounds: [sizeBound] });
});

it("reads no folders of a level too large to order by kind, which the server refuses before reading it", async () => {
  const fetcher = vi.fn(async () => Response.json({ error: { code: "SORT_READ_LIMIT", message: "too many objects", details: { field: "sort", limit_files: 1000000 }, request_id: null } }, { status: 422 }));
  vi.stubGlobal("fetch", fetcher);

  const level = await new QueryClient().fetchQuery(levelFoldersQuery(archive.id, atlasUsage.inventory_id, "atlas/"));

  expect(level).toEqual({ entries: [], complete: false });
  expect(fetcher).toHaveBeenCalledTimes(1);
});
