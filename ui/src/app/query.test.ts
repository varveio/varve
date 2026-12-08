import { afterEach, expect, it, vi } from "vitest";
import { machineKeys } from "../api/v1/machines";
import { APIFailure, post, route } from "../api/v1/request";
import { Failure, fakeAPI, record } from "../test/v1";
import { queryClient, retryQuery } from "./query";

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
  fakeAPI({ "/api/v1/storage": new Failure(403, "FORBIDDEN"), "/api/v1/inventories": new Failure(403, "READ_ONLY") });

  await expect(post(route`/storage`, {})).rejects.toMatchObject({ code: "FORBIDDEN" });
  expect(queryClient.getQueryState(machineKeys.record)?.isInvalidated).toBe(false);

  await expect(post(route`/inventories`, {})).rejects.toMatchObject({ code: "READ_ONLY" });
  expect(queryClient.getQueryState(machineKeys.record)?.isInvalidated).toBe(true);
});
