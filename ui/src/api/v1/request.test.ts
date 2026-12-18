import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { establishSession, resetSessionForTest, whenSessionEnds } from "../session";
import { getPath, type Path } from "./paths";
import { APIFailure, every, getConnectionState, lookupHandle, route, TOO_MANY_REQUESTS, type ErrorBody } from "./request";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

const pathRoot = {
  storage_id: "fs_d6jc2s8fctc5g3p2m7g0",
  path: "",
  description: null,
  tags: { site: "lab-2" },
  effective_tags: { site: { value: "lab-2", inherited: false, inherited_from: null } },
  attributes: {},
  registration_method: "manual",
  registered_at: "2026-11-25T16:48:41.192735911Z",
  updated_at: "2026-11-25T16:48:41.192735911Z",
  observation: null,
} satisfies Path;

async function failureOf(promise: Promise<unknown>) {
  const error = await promise.then(() => undefined, (thrown: unknown) => thrown);
  expect(error).toBeInstanceOf(APIFailure);

  return error as APIFailure;
}

it("reads a path with the session, keeping the empty root path in the query", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json(pathRoot));
  vi.stubGlobal("fetch", fetcher);

  await expect(getPath("work", "")).resolves.toEqual(pathRoot);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage/work/path?path=");
  expect(fetcher.mock.calls[0]?.[1]?.headers).toMatchObject({ accept: "application/json", "X-Varve-UI-Session": "session" });
});

it("keeps the server's error body, its code and its details", async () => {
  const body: ErrorBody = {
    code: "PATH_NOT_REGISTERED",
    message: "atlas/runs/43 is not registered in work",
    details: { storage_id: "fs_d6jc2s8fctc5g3p2m7g0", path: "atlas/runs/43", nearest_registered_path: "atlas" },
    request_id: null,
  };
  const fetcher = vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 404 }));
  vi.stubGlobal("fetch", fetcher);

  const failure = await failureOf(getPath("work", "atlas/runs/43"));
  expect(failure.body).toEqual(body);
  expect(failure.status).toBe(404);
  expect(failure.message).toBe(body.message);
  expect(fetcher.mock.calls[0][0]).toBe("/api/v1/storage/work/path?path=atlas%2Fruns%2F43&include_automatic=true");
});

it("reports an operation not built yet with its own code", async () => {
  const body: ErrorBody = { code: "NOT_IMPLEMENTED", message: "operation is not implemented", details: {}, request_id: null };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: body }, { status: 501 })));

  expect((await failureOf(getPath("work", ""))).body).toEqual(body);
});

it("keeps a code this build does not know", async () => {
  const error = { code: "SOMETHING_NEW", message: "A later release", details: {}, request_id: "req_1" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error }, { status: 409 })));

  const failure = await failureOf(getPath("work", ""));
  expect(failure.code).toBe("SOMETHING_NEW");
  expect(failure.body.request_id).toBe("req_1");
});

it.each([
  ["a body that is not JSON", new Response("<html>Bad gateway</html>", { status: 502 }), "UNAVAILABLE"],
  ["a JSON body without an error", Response.json({ message: "no" }, { status: 404 }), "NOT_FOUND"],
  ["an error that is not an object", Response.json({ error: "denied" }, { status: 403 }), "FORBIDDEN"],
  ["an empty body", new Response(null, { status: 500 }), "INTERNAL"],
])("makes an error body from the status for %s", async (_name, response, code) => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));

  const failure = await failureOf(getPath("work", ""));
  expect(failure.body).toEqual({ code, message: `The server answered ${response.status} without an error body`, details: {}, request_id: null });
  expect(failure.status).toBe(response.status);
});

it("fills the members an error body leaves out", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ error: { code: "INTERNAL", details: [1] } }, { status: 500 })));

  expect((await failureOf(getPath("work", ""))).body).toEqual({ code: "INTERNAL", message: "Request failed (500)", details: {}, request_id: null });
});

it("refuses a successful answer that is not JSON", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("ok", { status: 200 })));

  const failure = await failureOf(getPath("work", ""));
  expect(failure.code).toBe("INTERNAL");
  expect(failure.status).toBe(200);
});

it("tells an unreachable server from a canceled request", async () => {
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("Failed to fetch")));
  expect((await failureOf(getPath("work", ""))).body).toMatchObject({ code: "UNAVAILABLE", request_id: null });

  const controller = new AbortController();
  controller.abort();
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new DOMException("aborted", "AbortError")));
  const failure = await failureOf(getPath("work", "", controller.signal));
  expect(failure.code).toBe("CANCELED");
  expect(failure.status).toBeNull();
});

it("counts the bridge's 502 UNAVAILABLE as no contact, and any other answer, a refusal too, as contact", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "session", write: vi.fn() });
  const unavailable = { error: { code: "UNAVAILABLE", message: "varve is not running", details: {}, request_id: null } };
  const refused = { error: { code: "INTERNAL", message: "a bad gateway of the server's own", details: {}, request_id: null } };
  const states: string[] = [];
  for (const [body, status] of [[unavailable, 502], [pathRoot, 200], [unavailable, 502], [refused, 502]] as const) {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json(body, { status })));
    await getPath(pathRoot.storage_id, "").catch(() => undefined);
    states.push(getConnectionState());
  }

  expect(states).toEqual(["offline", "connected", "offline", "connected"]);
});

it("ends the tab's session once when the browser server refuses it, as after a restart", async () => {
  await establishSession({ hash: "", pathAndQuery: "/", replaceURL: vi.fn(), read: () => "before-restart", write: vi.fn() });
  const ended = vi.fn();
  whenSessionEnds(ended);

  const unauthorized = { error: { code: "UNAUTHORIZED", message: "a valid UI session is required", details: {}, request_id: null } };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(unauthorized, { status: 401 })));
  expect((await failureOf(getPath(pathRoot.storage_id, ""))).code).toBe("UNAUTHORIZED");
  expect((await failureOf(getPath(pathRoot.storage_id, ""))).code).toBe("UNAUTHORIZED");

  expect(ended).toHaveBeenCalledTimes(1);
});

it("escapes each segment and refuses one the URL parser would drop", async () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);

  expect(route`/storage/${"a/b?c#d"}/path`).toBe("/api/v1/storage/a%2Fb%3Fc%23d/path");
  expect(route`/storage/${"%2e%2e"}`).toBe("/api/v1/storage/%252e%252e");
  for (const segment of ["", ".", ".."]) {
    const failure = await failureOf(getPath(segment, ""));
    expect(failure.body).toMatchObject({ code: "INVALID_REQUEST", details: { segment } });
  }
  expect(fetcher).not.toHaveBeenCalled();
});

it("keeps a cancellation while the body is read a cancellation", async () => {
  const controller = new AbortController();
  const reading = { ok: true, status: 200, json: () => {
    controller.abort();
    return Promise.reject(new DOMException("aborted", "AbortError"));
  } };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(reading));

  const failure = await failureOf(getPath("work", "", controller.signal));
  expect(failure.code).toBe("CANCELED");
  expect(failure.status).toBeNull();
});

it("reads every page of a list by its cursor, at the largest page", async () => {
  const fetcher = vi.fn(async (input: string) => Response.json(input.includes("cursor=c2")
    ? { items: ["c"], total: 3, next_cursor: null }
    : { items: ["a", "b"], total: 3, next_cursor: "c2" }));
  vi.stubGlobal("fetch", fetcher);

  await expect(every<string>(route`/storage`)).resolves.toEqual(["a", "b", "c"]);
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual(["/api/v1/storage?limit=1000", "/api/v1/storage?limit=1000&cursor=c2"]);
});

it("refuses a list whose cursor repeats", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ items: [], total: 1, next_cursor: "same" })));

  expect((await failureOf(every(route`/machines`))).code).toBe("INTERNAL");
});

it("looks up a slug whose end resembles an ID, and an ID only by a lookup of its own type", () => {
  expect(lookupHandle("storage", "my-disk_00000000000000000000")).toBe("my-disk_00000000000000000000");
  expect(lookupHandle("storage", "FS_D6JC2S8FCTC5G3P2M7G0")).toBe("fs_d6jc2s8fctc5g3p2m7g0");
  expect(lookupHandle("machine", "fs_d6jc2s8fctc5g3p2m7g0")).toBeNull();
  expect(lookupHandle("storage", "zz_00000000000000000000")).toBeNull();
});

it("reads a 429 as a plain request to slow down, whatever its body, with the wait its Retry-After asks for, and as contact", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response("<html><body>429 Too Many Requests</body></html>", { status: 429, headers: { "content-type": "text/html" } })));
  const plain = await failureOf(getPath("work", ""));
  expect([plain.status, plain.message, plain.body.details]).toEqual([429, TOO_MANY_REQUESTS, {}]);
  // The server was reached: the page is not offline.
  expect(getConnectionState()).not.toBe("offline");

  vi.stubGlobal("fetch", vi.fn(async () => new Response("slow down", { status: 429, headers: { "retry-after": "2" } })));
  const timed = await failureOf(getPath("work", ""));
  expect([timed.message, timed.body.details]).toEqual([TOO_MANY_REQUESTS, { retry_after_seconds: 2 }]);
});
