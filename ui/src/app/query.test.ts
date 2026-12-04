import { expect, it } from "vitest";
import { APIFailure } from "../api/v1/request";
import { retryQuery } from "./query";

const failure = (code: string, status: number | null) => new APIFailure({ code, message: code, details: {}, request_id: null } as unknown as APIFailure["body"], status);

it("retries transient failures but not a 4xx answer", () => {
  expect(retryQuery(0, failure("PATH_NOT_FOUND", 409))).toBe(false);
  expect(retryQuery(0, failure("STORAGE_NOT_FOUND", 404))).toBe(false);
  expect(retryQuery(0, failure("UNAVAILABLE", 503))).toBe(true);
  expect(retryQuery(0, new TypeError("network"))).toBe(true);
  expect(retryQuery(3, new TypeError("network"))).toBe(false);
});
