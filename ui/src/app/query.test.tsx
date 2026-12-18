import { afterEach, expect, it, vi } from "vitest";
import { machineKeys } from "../api/v1/machines";
import { APIFailure, get, post, route, TOO_MANY_REQUESTS } from "../api/v1/request";
import { Failure, fakeAPI, record } from "../test/v1";
import { queryClient, retryDelay, retryQuery } from "./query";

const failure = (code: string, status: number | null) => new APIFailure({ code, message: code, details: {}, request_id: null } as unknown as APIFailure["body"], status);

afterEach(() => {
  queryClient.clear();
  vi.unstubAllGlobals();
});

it("retries transient failures but not a 4xx answer", () => {
  expect(retryQuery(0, failure("PATH_NOT_FOUND", 409))).toBe(false);
  expect(retryQuery(0, failure("STORAGE_NOT_FOUND", 404))).toBe(false);
  expect(retryQuery(0, failure("UNAVAILABLE", 503))).toBe(true);
  expect(retryQuery(0, new TypeError("network"))).toBe(true);
  expect(retryQuery(3, new TypeError("network"))).toBe(false);
});

it("reads the record again when the server refuses a request as read-only, and not on another refusal", async () => {
  queryClient.setQueryData(machineKeys.record, record);
  fakeAPI({ "/api/v1/storage/archive/paths": new Failure(403, "FORBIDDEN"), "/api/v1/storage/archive/inventories": new Failure(403, "READ_ONLY") });

  await expect(post(route`/storage/${"archive"}/paths`, { path: "a/" })).rejects.toMatchObject({ code: "FORBIDDEN" });
  expect(queryClient.getQueryState(machineKeys.record)?.isInvalidated).toBe(false);

  await expect(post(route`/storage/${"archive"}/inventories`, {})).rejects.toMatchObject({ code: "READ_ONLY" });
  expect(queryClient.getQueryState(machineKeys.record)?.isInvalidated).toBe(true);
});

it("asks a read again after a 429, three times at most, waiting as its Retry-After asks or 1 s, 2 s and 4 s", () => {
  const limited = (details: Record<string, unknown> = {}) => new APIFailure({ code: "UNAVAILABLE", message: "slow down", details, request_id: null } as unknown as APIFailure["body"], 429);

  expect([0, 1, 2, 3].map((count) => retryQuery(count, limited()))).toEqual([true, true, true, false]);
  expect([0, 1, 2].map((count) => retryDelay(count, limited()))).toEqual([1000, 2000, 4000]);
  expect(retryDelay(0, limited({ retry_after_seconds: 2 }))).toBe(2000);
  // A long wait is capped, so the page gives up and says so within the minute.
  expect(retryDelay(0, limited({ retry_after_seconds: 120 }))).toBe(10_000);
  // Any other failure keeps the usual backoff.
  expect(retryDelay(1, new TypeError("network"))).toBe(2000);
});

it("gives up on a read that is still refused with 429 after its tries, with the plain message", async () => {
  vi.useFakeTimers();
  const fetcher = vi.fn(async () => new Response("<html>429</html>", { status: 429 }));
  vi.stubGlobal("fetch", fetcher);
  const read = queryClient.fetchQuery({ queryKey: ["limited"], queryFn: ({ signal }) => get(route`/record`, undefined, signal) }).catch((error: unknown) => error);

  await vi.advanceTimersByTimeAsync(8000);
  const error = await read;
  vi.useRealTimers();
  expect(fetcher).toHaveBeenCalledTimes(4);
  expect(error).toBeInstanceOf(APIFailure);
  expect((error as APIFailure).message).toBe(TOO_MANY_REQUESTS);
});

it("asks again, from the error notice, only the failed reads the page shows now", async () => {
  const { AppError } = await import("./App");
  const { render, screen, fireEvent, cleanup } = await import("@testing-library/react");
  const { QueryClient, QueryClientProvider, QueryObserver } = await import("@tanstack/react-query");
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const shown = vi.fn(async () => { throw new Error("shown read failed"); });
  const left = vi.fn(async () => { throw new Error("an earlier page's read failed"); });
  // One failed read is observed, as a mounted page's is; the other was left behind by an earlier page.
  const observer = new QueryObserver(client, { queryKey: ["shown"], queryFn: shown });
  const unsubscribe = observer.subscribe(() => undefined);
  await client.fetchQuery({ queryKey: ["left"], queryFn: left }).catch(() => undefined);
  await vi.waitFor(() => expect(client.getQueryState(["shown"])?.status).toBe("error"));

  render(<QueryClientProvider client={client}><AppError error={new Error("shown read failed")} /></QueryClientProvider>);
  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await vi.waitFor(() => expect(shown).toHaveBeenCalledTimes(2));
  expect(left).toHaveBeenCalledTimes(1);
  unsubscribe();
  cleanup();
});
