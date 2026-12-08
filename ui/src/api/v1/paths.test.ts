import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { archiveRoot } from "../../test/v1";
import { establishSession, resetSessionForTest } from "../session";
import { registerPath, listPaths, refreshPath, updatePath, type Path, type PathWriteResult } from "./paths";
import { APIFailure, BRIDGE_BODY_LIMIT, type ErrorBody } from "./request";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

const runs = { ...archiveRoot, path: "atlas/runs/", observation: null } satisfies Path;
const run42 = { ...archiveRoot, path: "atlas/runs/42", observation: null } satisfies Path;

async function failureOf(promise: Promise<unknown>) {
  const error = await promise.then(() => undefined, (thrown: unknown) => thrown);
  expect(error).toBeInstanceOf(APIFailure);

  return error as APIFailure;
}

it("lists a storage's paths with the session, selecting by under_path and nearest_descendants", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json({ items: [runs], total: 1, next_cursor: null }));
  vi.stubGlobal("fetch", fetcher);

  await expect(listPaths("archive", { under_path: "atlas/", nearest_descendants: true })).resolves.toEqual([runs]);
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/archive/paths?under_path=atlas%2F&nearest_descendants=true&limit=1000");
  expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();
  expect(fetcher.mock.calls[0]?.[1]?.body).toBeUndefined();
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ accept: "application/json", "X-Varve-UI-Session": "session" });
});

it("reads the page after a page by its cursor", async () => {
  const fetcher = vi.fn(async (input: string) => Response.json(input.includes("cursor=")
    ? { items: [run42], total: 3, next_cursor: null }
    : { items: [archiveRoot, runs], total: 3, next_cursor: "eyJhZnRlciI6ImF0bGFzL3J1bnMvIn0" }));
  vi.stubGlobal("fetch", fetcher);

  await expect(listPaths("archive")).resolves.toEqual([archiveRoot, runs, run42]);
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual([
    "/api/v1/storage/archive/paths?limit=1000",
    "/api/v1/storage/archive/paths?limit=1000&cursor=eyJhZnRlciI6ImF0bGFzL3J1bnMvIn0",
  ]);
});

it("throws the server's failure as an APIFailure", async () => {
  const body: ErrorBody = { code: "NOT_FOUND", message: "no storage is named scratch", details: {}, request_id: null };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 404 })));

  const failure = await failureOf(listPaths("scratch"));
  expect(failure.body).toEqual(body);
  expect(failure.status).toBe(404);
});

it("shows an operation the server has not built as one", async () => {
  const body: ErrorBody = { code: "NOT_IMPLEMENTED", message: "operation is not implemented", details: {}, request_id: null };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 501 })));

  const failure = await failureOf(listPaths("work"));
  expect(failure.code).toBe("NOT_IMPLEMENTED");
  expect(failure.status).toBe(501);
});

const written = { registration: run42, created: true, changed: true, refresh: { outcome: "skipped", source: null, error: null } } satisfies PathWriteResult;

it("registers a path with a JSON body that names it", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(written, { status: 201 }));
  vi.stubGlobal("fetch", fetcher);

  await expect(registerPath("archive", "atlas/runs/42")).resolves.toEqual(written);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/archive/paths");
  expect(fetcher.mock.calls[0]?.[1]).toMatchObject({ method: "POST", body: JSON.stringify({ path: "atlas/runs/42" }) });
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ "content-type": "application/json", "X-Varve-UI-Session": "session" });
});

it("edits a path with a merge patch, naming the path in the query", async () => {
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(written));
  vi.stubGlobal("fetch", fetcher);

  await updatePath("archive", "", { tags: { team: null, site: "lab" } });
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/archive/path?path=");
  expect(fetcher.mock.calls[0]?.[1]).toMatchObject({ method: "PATCH", body: JSON.stringify({ tags: { team: null, site: "lab" } }) });
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ "content-type": "application/merge-patch+json" });
});

it("refuses an edit longer than the bridge reads before any request", async () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);

  const failure = await failureOf(updatePath("archive", "atlas", { description: "é".repeat(BRIDGE_BODY_LIMIT / 2) }));
  expect(failure.code).toBe("INVALID_REQUEST");
  expect(failure.status).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});

it("refreshes a path from the source named, or lets the server choose", async () => {
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json({ error: { code: "NOT_IMPLEMENTED", message: "not yet", details: {}, request_id: "r1" } }, { status: 501 }));
  vi.stubGlobal("fetch", fetcher);

  expect((await failureOf(refreshPath("archive", "atlas/runs/42", "live"))).code).toBe("NOT_IMPLEMENTED");
  await failureOf(refreshPath("archive", "a b"));
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/archive/path/refresh?path=atlas%2Fruns%2F42");
  expect(fetcher.mock.calls[0]?.[1]).toMatchObject({ method: "POST", body: JSON.stringify({ source: "live" }) });
  expect(fetcher.mock.calls[1]?.[0]).toBe("/api/v1/storage/archive/path/refresh?path=a+b");
  expect(fetcher.mock.calls[1]?.[1]?.body).toBe("{}");
});
