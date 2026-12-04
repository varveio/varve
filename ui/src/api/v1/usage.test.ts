import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { atlasUsage } from "../../test/v1-usage";
import { establishSession, resetSessionForTest } from "../session";
import { getUsage } from "./usage";
import { APIFailure, type ErrorBody } from "./request";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

async function failureOf(promise: Promise<unknown>) {
  const error = await promise.then(() => undefined, (thrown: unknown) => thrown);
  expect(error).toBeInstanceOf(APIFailure);

  return error as APIFailure;
}

it("reads the Overview of a path with the session, the path in the query", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(atlasUsage));
  vi.stubGlobal("fetch", fetcher);

  await expect(getUsage("archive", "atlas/")).resolves.toEqual(atlasUsage);
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/archive/usage?path=atlas%2F");
  expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ accept: "application/json", "X-Varve-UI-Session": "session" });
});

it("sends the root as an empty path", async () => {
  const fetcher = vi.fn(async (_input: string) => Response.json({ ...atlasUsage, path: "" }));
  vi.stubGlobal("fetch", fetcher);

  await getUsage("fs_d6jc2s8fctc5g3p2m7g0", "");
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/usage?path=");
});

it("throws a storage with no inventory in use as an APIFailure", async () => {
  const body: ErrorBody = { code: "INVENTORY_REQUIRED", message: "work has no inventory in use", details: { storage_id: "fs_d6jc2s8fctc5g3p2m7g0", reason: "no_inventory" }, request_id: "req_1" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 409 })));

  const failure = await failureOf(getUsage("work", ""));
  expect(failure.body).toEqual(body);
  expect(failure.status).toBe(409);
});

it("refuses a storage segment that would name another route, before any request", async () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);

  expect((await failureOf(getUsage("..", ""))).code).toBe("INVALID_REQUEST");
  expect(fetcher).not.toHaveBeenCalled();
});
