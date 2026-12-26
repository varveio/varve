import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { establishSession, resetSessionForTest } from "../session";
import { listEntries, type Entry, type EntryPage } from "./contents";
import { APIFailure, type ErrorBody } from "./request";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

const config: Entry = {
  path: "atlas/runs/config.yaml",
  display_name: "config.yaml",
  raw_key: null,
  kind: "file",
  entry: { size_bytes: 13345, allocated_bytes: 16384, last_modified_at: "2026-11-20T09:12:44.000000000Z" },
  subtree: null,
  issue: null,
  raw_link_target: null,
  registration: null,
};

function page(items: Entry[], nextCursor: string | null): EntryPage {
  return {
    path: "",
    items,
    total: nextCursor === null ? items.length : null,
    next_cursor: nextCursor,
    hidden_automatic_count: 0,
    listing: { source: "live", inventory_id: null, observed_at: "2026-11-25T16:51:10.000912004Z", current_through: "2026-11-25T16:51:10.000912004Z", coverage: "full" },
    warnings: [],
  };
}

it("lists one level with the session, by path, source, sort and direction", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(page([config], null)));
  vi.stubGlobal("fetch", fetcher);

  await expect(listEntries("work", { path: "atlas/runs", source: "live", sort: "file_size", direction: "desc" })).resolves.toEqual(page([config], null));
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/work/entries?path=atlas%2Fruns&source=live&sort=file_size&direction=desc");
  expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ accept: "application/json", "X-Varve-UI-Session": "session" });
});

it("reads the page after a page by passing its cursor back with the same request", async () => {
  const fetcher = vi.fn(async (input: string) => Response.json(input.includes("cursor=") ? page([config], null) : page([], "eyJhZnRlciI6IjQyIn0")));
  vi.stubGlobal("fetch", fetcher);

  const first = await listEntries("work", { path: "atlas/runs" });
  expect(first.next_cursor).toBe("eyJhZnRlciI6IjQyIn0");
  await expect(listEntries("work", { path: "atlas/runs", cursor: first.next_cursor! })).resolves.toEqual(page([config], null));
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual([
    "/api/v1/storage/work/entries?path=atlas%2Fruns",
    "/api/v1/storage/work/entries?path=atlas%2Fruns&cursor=eyJhZnRlciI6IjQyIn0",
  ]);
});

it("throws the server's failure as an APIFailure", async () => {
  const body: ErrorBody = { code: "INVENTORY_REQUIRED", message: "no inventory is in use", details: {}, request_id: "req_1" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 409 })));

  const error = await listEntries("archive", { source: "inventory" }).then(() => undefined, (thrown: unknown) => thrown);
  expect(error).toBeInstanceOf(APIFailure);
  expect((error as APIFailure).body).toEqual(body);
  expect((error as APIFailure).status).toBe(409);
});
