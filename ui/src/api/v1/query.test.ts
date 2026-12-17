import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { archiveRoot } from "../../test/v1";
import { establishSession, resetSessionForTest } from "../session";
import type { components } from "../v1.gen";
import { listTagKeys, MAX_GET_ADDRESS, pathQueryParameters, queryPaths, setGetAddressLimitForTest, type PathQuery, type PathQueryResult } from "./query";
import { APIFailure, BRIDGE_BODY_LIMIT, type ErrorBody } from "./request";

beforeEach(() => {
  resetSessionForTest();
  setGetAddressLimitForTest(MAX_GET_ADDRESS);
});
afterEach(() => vi.unstubAllGlobals());

type TagKeyPage = components["schemas"]["TagKeyPage"];

const query = {
  filter: { storage_ids: [archiveRoot.storage_id], query: "atlas" },
  include: ["items"],
  sort: "file_size",
  direction: "desc",
  limit: 50,
} satisfies PathQuery;

const firstPage = {
  items: [{ ...archiveRoot, match: { fields: ["path"], keys: [] } }],
  total: 2,
  omitted_automatic_count: 0,
  next_cursor: "eyJhZnRlciI6IiJ9",
  groups: {},
} satisfies PathQueryResult;

async function failureOf(promise: Promise<unknown>) {
  const error = await promise.then(() => undefined, (thrown: unknown) => thrown);
  expect(error).toBeInstanceOf(APIFailure);

  return error as APIFailure;
}

it("asks a short query with GET, its members as parameters, with the session", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(firstPage));
  vi.stubGlobal("fetch", fetcher);

  await expect(queryPaths(query)).resolves.toEqual(firstPage);
  const [address, init] = fetcher.mock.calls[0] ?? [];
  expect(address).toBe(`/api/v1/paths?storage_ids=${archiveRoot.storage_id}&query=atlas&include=items&sort=file_size&direction=desc&limit=50`);
  expect(init?.method).toBeUndefined();
  expect(init?.body).toBeUndefined();
  expect(init?.headers).toMatchObject({ accept: "application/json", "X-Varve-UI-Session": "session" });
});

it("posts a query whose address would be longer than the limit, the longest query text included", async () => {
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(firstPage));
  vi.stubGlobal("fetch", fetcher);
  const long = { ...query, filter: { ...query.filter, query: "a".repeat(4096) } } satisfies PathQuery;

  await expect(queryPaths(long)).resolves.toEqual(firstPage);
  const [address, init] = fetcher.mock.calls[0] ?? [];
  expect(address).toBe("/api/v1/paths/query");
  expect(init?.method).toBe("POST");
  expect(JSON.parse(String(init?.body))).toEqual(long);
  expect(init?.headers).toMatchObject({ "content-type": "application/json" });
});

it("names each member as GET /api/v1/paths takes it", () => {
  expect(pathQueryParameters({
    filter: { machine: { id: "mch_d6jc2rofctc5g3p2m7f0", path: "/srv/atlas" }, include_varve: true, strictly_under: false },
    item_attributes: [],
    group_by: ["project", "area"],
    group_limit: 5,
  })).toEqual({
    machine: "mch_d6jc2rofctc5g3p2m7f0",
    machine_path: "/srv/atlas",
    include_varve: "true",
    strictly_under: "false",
    item_attributes: [""],
    group_by: ["project", "area"],
    group_limit: "5",
  });
  expect(pathQueryParameters({ filter: { under_path: "" } })).toEqual({ under_path: "" });
  expect(pathQueryParameters({ item_attributes: [""] })).toBeNull();
  expect(pathQueryParameters({ filter: { storage_ids: [""] } })).toBeNull();
  expect(pathQueryParameters({ group_by: ["", "area"] })).toEqual({ group_by: ["", "area"] });
});

it("asks a list as its parameter once per element, in order, whatever the element holds", async () => {
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(firstPage));
  vi.stubGlobal("fetch", fetcher);

  await expect(queryPaths({ include: ["groups"], group_by: ["project,area", "", "a&b=c", "project", "project"] })).resolves.toEqual(firstPage);
  const [address, init] = fetcher.mock.calls[0] ?? [];
  expect(address).toBe("/api/v1/paths?include=groups&group_by=project%2Carea&group_by=&group_by=a%26b%3Dc&group_by=project&group_by=project");
  expect(init?.method).toBeUndefined();
});

it("asks an empty list with GET as one empty value, and posts a list of one empty element", async () => {
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(firstPage));
  vi.stubGlobal("fetch", fetcher);

  await expect(queryPaths({ filter: { query: "atlas" }, item_attributes: [] })).resolves.toEqual(firstPage);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/paths?query=atlas&item_attributes=");
  expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();

  const empty = { include: ["groups"], group_by: [""] } satisfies PathQuery;
  await expect(queryPaths(empty)).resolves.toEqual(firstPage);
  const [address, init] = fetcher.mock.calls[1] ?? [];
  expect(address).toBe("/api/v1/paths/query");
  expect(init?.method).toBe("POST");
  expect(JSON.parse(String(init?.body))).toEqual(empty);
});

it("asks the next page with the same query and the cursor of the page before", async () => {
  const lastPage = { ...firstPage, items: [], next_cursor: null } satisfies PathQueryResult;
  const fetcher = vi.fn(async (input: string) => Response.json(input.includes("cursor=") ? lastPage : firstPage));
  vi.stubGlobal("fetch", fetcher);

  const page = await queryPaths(query);
  await expect(queryPaths({ ...query, cursor: page.next_cursor ?? undefined })).resolves.toEqual(lastPage);
  expect(fetcher.mock.calls.map((call) => new URL(call[0], "http://example.org").searchParams.get("cursor"))).toEqual([null, "eyJhZnRlciI6IiJ9"]);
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
