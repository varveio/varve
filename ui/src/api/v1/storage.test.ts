import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { archive, devbox, fakeAPI, work } from "../../test/v1";
import { storageResource } from "../../storage/machines";
import { resetSessionForTest } from "../session";
import { addStorage, storageOption, updateStorage } from "./storage";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

it("reads an option as text, and one the storage does not have as null", () => {
  const bucket = { ...archive, options: { region: "eu-west-1", path_style: false } };
  expect(storageOption(bucket, "region")).toBe("eu-west-1");
  expect(storageOption(bucket, "path_style")).toBe("false");
  expect(storageOption(bucket, "profile")).toBeNull();
  expect(storageOption(work, "region")).toBeNull();
});

it("carries storage container attributes onto StorageResource", () => {
  const bucket = { ...archive, attributes: { env: "prod", formats: ["bam", "fastq"] } };
  const filesystem = { ...work, attributes: { tier: "scratch", fast: true } };
  expect(storageResource(bucket, [], null).attributes).toEqual({ env: "prod", formats: ["bam", "fastq"] });
  expect(storageResource(filesystem, [devbox], devbox).attributes).toEqual({ tier: "scratch", fast: true });
});

it("adds storage with a JSON body", async () => {
  const answer = { storage: work, created: true, registration_result: null, marker: null };
  const { fetcher } = fakeAPI({ "/api/v1/storage": answer });

  await expect(addStorage({ filesystem: { path: "/mnt/work", write_marker: true } })).resolves.toEqual(answer);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage");
  expect((fetcher.mock.calls[0] as unknown[])[1]).toMatchObject({ method: "POST", body: "{\"filesystem\":{\"path\":\"/mnt/work\",\"write_marker\":true}}", headers: { "content-type": "application/json" } });
});

it("puts an inventory in use with a merge patch of its ID alone", async () => {
  const { fetcher } = fakeAPI({ "/api/v1/storage/archive": archive });

  await expect(updateStorage("archive", { inventory_id: "inv_d6jd41gfctc5g3p2m7j0" })).resolves.toEqual(archive);
  expect((fetcher.mock.calls[0] as unknown[])[1]).toMatchObject({ method: "PATCH", body: "{\"inventory_id\":\"inv_d6jd41gfctc5g3p2m7j0\"}", headers: { "content-type": "application/merge-patch+json" } });
});
