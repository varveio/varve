import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { archiveRoot } from "../../test/v1";
import { establishSession, resetSessionForTest } from "../session";
import type { components } from "../v1.gen";
import { listTagKeys, queryPaths, type PathQuery, type PathQueryResult } from "./query";
import { APIFailure, BRIDGE_BODY_LIMIT, type ErrorBody } from "./request";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

type TagKeyPage = components["schemas"]["TagKeyPage"];

const query = {
  filter: { storage_ids: [archiveRoot.storage_id], terms: ["atlas"] },
  include: ["items"],
  sort: "size_bytes",
  direction: "desc",
  limit: 50,
} satisfies PathQuery;

const firstPage = {
  items: [{ ...archiveRoot, match: { fields: ["path"], keys: [] } }],
  total: 2,
  next_cursor: "eyJhZnRlciI6IiJ9",
  groups: {},
} satisfies PathQueryResult;

async function failureOf(promise: Promise<unknown>) {
  const error = await promise.then(() => undefined, (thrown: unknown) => thrown);
  expect(error).toBeInstanceOf(APIFailure);

  return error as APIFailure;
}

it("posts the query as JSON with the session and no query string", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(firstPage));
  vi.stubGlobal("fetch", fetcher);

  await expect(queryPaths(query)).resolves.toEqual(firstPage);
  const [address, init] = fetcher.mock.calls[0] ?? [];
  expect(address).toBe("/api/v1/paths/query");
  expect(init?.method).toBe("POST");
  expect(JSON.parse(String(init?.body))).toEqual(query);
  expect(init?.headers).toMatchObject({ accept: "application/json", "content-type": "application/json", "X-Varve-UI-Session": "session" });
});

it("asks the next page with the same query and the cursor of the page before", async () => {
  const lastPage = { ...firstPage, items: [], next_cursor: null } satisfies PathQueryResult;
  const fetcher = vi.fn(async (_input: string, init?: RequestInit) => Response.json("cursor" in JSON.parse(String(init?.body)) ? lastPage : firstPage));
  vi.stubGlobal("fetch", fetcher);

  const page = await queryPaths(query);
  await expect(queryPaths({ ...query, cursor: page.next_cursor ?? undefined })).resolves.toEqual(lastPage);
  expect(fetcher.mock.calls.map((call) => JSON.parse(String(call[1]?.body)))).toEqual([query, { ...query, cursor: "eyJhZnRlciI6IiJ9" }]);
});

it("throws the server's failure as an APIFailure", async () => {
  const body: ErrorBody = { code: "INVALID_REQUEST", message: "under_path needs exactly one storage", details: { field: "filter.under_path" }, request_id: null };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 400 })));

  const failure = await failureOf(queryPaths({ filter: { under_path: "atlas" } }));
  expect(failure.body).toEqual(body);
  expect(failure.status).toBe(400);
});

it("shows an operation the server has not built as one", async () => {
  const body: ErrorBody = { code: "NOT_IMPLEMENTED", message: "operation is not implemented", details: {}, request_id: null };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 501 })));

  const failure = await failureOf(queryPaths({}));
  expect(failure.code).toBe("NOT_IMPLEMENTED");
  expect(failure.status).toBe(501);
});

it("takes the server's body budget as the bridge's limit", () => {
  // api/v1, *The size of a body*: 1 MiB as sent, the maxShapedBody of the Go bridge and ui/proxy-policy.mjs.
  expect(BRIDGE_BODY_LIMIT).toBe(1048576);
});

it("sends a query of the bridge's limit and refuses one byte more before any request", async () => {
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(firstPage));
  vi.stubGlobal("fetch", fetcher);
  const padding = BRIDGE_BODY_LIMIT - JSON.stringify({ cursor: "" }).length;

  await expect(queryPaths({ cursor: "c".repeat(padding) })).resolves.toEqual(firstPage);
  expect(new TextEncoder().encode(String(fetcher.mock.calls[0]?.[1]?.body)).length).toBe(BRIDGE_BODY_LIMIT);

  // Counted in UTF-8 bytes: one "é" in place of a "c" is one byte over, though no longer as a string.
  for (const cursor of ["c".repeat(padding + 1), `${"c".repeat(padding - 1)}é`]) {
    const failure = await failureOf(queryPaths({ cursor }));
    expect(failure.code).toBe("INVALID_REQUEST");
    expect(failure.message).toMatch(/too large for the browser's bridge/);
    expect(failure.body.details).toEqual({ size_bytes: BRIDGE_BODY_LIMIT + 1, limit_bytes: BRIDGE_BODY_LIMIT });
    expect(failure.status).toBeNull();
  }
  expect(fetcher).toHaveBeenCalledTimes(1);
});

it("reads every tag key, following the cursor to the last page", async () => {
  const first = { items: [{ key: "kind", path_count: 2, value_count: 2 }], total: 2, next_cursor: "k2" } satisfies TagKeyPage;
  const last = { items: [{ key: "project", path_count: 3, value_count: 1 }], total: 2, next_cursor: null } satisfies TagKeyPage;
  const fetcher = vi.fn(async (input: string) => Response.json(input.includes("cursor=k2") ? last : first));
  vi.stubGlobal("fetch", fetcher);

  await expect(listTagKeys()).resolves.toEqual([...first.items, ...last.items]);
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual(["/api/v1/tag-keys?limit=1000", "/api/v1/tag-keys?limit=1000&cursor=k2"]);
});

it("throws a tag read's failure as an APIFailure", async () => {
  const body: ErrorBody = { code: "INVALID_REQUEST", message: "tag_key is not a key", details: { field: "tag_key" }, request_id: "req_1" };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ error: body }, { status: 400 })));

  const failure = await failureOf(listTagKeys());
  expect(failure.body).toEqual(body);
  expect(failure.status).toBe(400);
});
