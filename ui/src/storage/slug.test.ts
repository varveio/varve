import { expect, it } from "vitest";
import { APIFailure } from "../api/v1/request";
import { suggestedSlug } from "./slug";

const refused = (code: "SLUG_REQUIRED" | "SLUG_IN_USE", details: Record<string, unknown>) => new APIFailure({ code, message: "refused", details, request_id: null }, 400);

it("suggests what the command line does, and nothing where it suggests nothing", () => {
  expect(suggestedSlug(refused("SLUG_REQUIRED", { resource: "bucket", candidate: null, reason: "invalid" }))).toBeNull();
  expect(suggestedSlug(refused("SLUG_REQUIRED", { resource: "bucket", candidate: "My Disk", reason: "invalid" }))).toBe("my-disk");
  expect(suggestedSlug(refused("SLUG_REQUIRED", { resource: "bucket", candidate: "photos", reason: "in_use" }))).toBeNull();
  expect(suggestedSlug(refused("SLUG_REQUIRED", { resource: "bucket", candidate: "-x-", reason: "invalid" }))).toBeNull();
  expect(suggestedSlug(refused("SLUG_IN_USE", { resource: "filesystem" }))).toBeNull();
  expect(suggestedSlug(new Error("offline"))).toBeNull();
});
