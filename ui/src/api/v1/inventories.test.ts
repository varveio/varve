import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { archiveCanceling, archiveExternal, archiveInUse, archivePending, archiveResumed, archiveRunning, inventoryPage } from "../../test/v1-inventories";
import { establishSession, resetSessionForTest } from "../session";
import { activeInventories, cancelInventory, createInventory, getInventory, importListing, listInventories, resumeInventory } from "./inventories";
import { APIFailure, type ErrorBody } from "./request";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

/** stub answers every request with `answer` and returns the fetch it stubbed. */
function stub(answer: (url: string) => unknown) {
  const fetcher = vi.fn(async (input: string, _init?: RequestInit) => Response.json(answer(input)));
  vi.stubGlobal("fetch", fetcher);

  return fetcher;
}

it("reads one inventory with the session", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = stub(() => archiveInUse);

  await expect(getInventory(archiveInUse.id)).resolves.toEqual(archiveInUse);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0");
  expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ accept: "application/json", "X-Varve-UI-Session": "session" });
});

it("lists one page of a storage's inventories by storage, status, limit and cursor", async () => {
  const fetcher = stub(() => inventoryPage([archiveInUse], 3, "next"));

  await expect(listInventories({ storage: "archive", status: "completed" }, 5, "c1")).resolves.toEqual(inventoryPage([archiveInUse], 3, "next"));
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/inventories?storage=archive&status=completed&limit=5&cursor=c1");
});

it("reads every active inventory, one status at a time, following each list's cursor", async () => {
  const fetcher = stub((url) => {
    if (url.includes("status=running") && !url.includes("cursor=")) return inventoryPage([archiveRunning], 2, "more");
    if (url.includes("status=running")) return inventoryPage([archivePending], 2);
    return inventoryPage([]);
  });

  await expect(activeInventories("bk_d6jc2u0fctc5g3p2m7hg")).resolves.toEqual([archiveRunning, archivePending]);
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual([
    "/api/v1/inventories?storage=bk_d6jc2u0fctc5g3p2m7hg&status=pending&limit=1000",
    "/api/v1/inventories?storage=bk_d6jc2u0fctc5g3p2m7hg&status=running&limit=1000",
    "/api/v1/inventories?storage=bk_d6jc2u0fctc5g3p2m7hg&status=canceling&limit=1000",
    "/api/v1/inventories?storage=bk_d6jc2u0fctc5g3p2m7hg&status=running&limit=1000&cursor=more",
  ]);
});

it("starts a listing with an empty body, asks for no credentials by name, or sends a report conversion request", async () => {
  const fetcher = stub(() => ({ inventory: archivePending, created: true }));

  await expect(createInventory("archive", false)).resolves.toEqual({ inventory: archivePending, created: true });
  await createInventory("archive", true);
  await createInventory("archive", {
    report: {
      format: "s3-inventory",
      location: "s3://example-inventories/archive/manifest.json",
      options: { s3_region: "us-east-1", anonymous: true },
    },
  });
  expect(fetcher.mock.calls.map((call) => [call[0], call[1]?.method, call[1]?.body])).toEqual([
    ["/api/v1/storage/archive/inventories", "POST", "{}"],
    ["/api/v1/storage/archive/inventories", "POST", "{\"anonymous\":true}"],
    [
      "/api/v1/storage/archive/inventories",
      "POST",
      "{\"report\":{\"format\":\"s3-inventory\",\"location\":\"s3://example-inventories/archive/manifest.json\",\"options\":{\"s3_region\":\"us-east-1\",\"anonymous\":true}}}",
    ],
  ]);
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ "content-type": "application/json" });
});

it("imports a listing by its location alone", async () => {
  const fetcher = stub(() => ({ inventory: archiveExternal, created: true }));

  await importListing("archive", "s3://example-inventories/archive/2026-11-20/");
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/archive/inventories/commit");
  expect(fetcher.mock.calls[0]?.[1]?.body).toBe("{\"location\":\"s3://example-inventories/archive/2026-11-20/\"}");
});

it("cancels and resumes an inventory with no body", async () => {
  const stopped = { inventory: archiveCanceling, changed: false };
  const resumed = { inventory: archiveResumed, changed: true };
  const fetcher = stub((url) => url.endsWith("/cancel") ? stopped : resumed);

  await expect(cancelInventory(archiveRunning.id)).resolves.toEqual(stopped);
  await expect(resumeInventory(archiveRunning.id)).resolves.toEqual(resumed);
  expect(fetcher.mock.calls.map((call) => [call[0], call[1]?.method, call[1]?.body])).toEqual([
    ["/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0/cancel", "POST", undefined],
    ["/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0/resume", "POST", undefined],
  ]);
});

it("throws the server's failure as an APIFailure", async () => {
  const body: ErrorBody = { code: "INVENTORY_NOT_FOUND", message: "no inventory has this ID", details: { inventory: "inv_d6jd41gfctc5g3p2m7j8" }, request_id: null };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 404 })));

  const failure = await getInventory("inv_d6jd41gfctc5g3p2m7j8").then(() => undefined, (thrown: unknown) => thrown);
  expect(failure).toBeInstanceOf(APIFailure);
  expect((failure as APIFailure).body).toEqual(body);
  expect((failure as APIFailure).status).toBe(404);
});
