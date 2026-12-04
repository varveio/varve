import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { archive, fakeAPI, work } from "../../test/v1";
import { resetSessionForTest } from "../session";
import { addStorage, storageSettings, updateStorage } from "./storage";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

it("selects the schema by kind and protocol even when settings look like another protocol", () => {
  expect(storageSettings(work, "filesystem")).toEqual(work.settings);
  expect(storageSettings(archive, "s3")).toEqual(archive.settings);
  expect(storageSettings(archive, "gcs")).toBeNull();
  expect(storageSettings({ ...archive, protocol: "future", settings: archive.settings }, "s3")).toBeNull();
});

it("adds storage with a JSON body", async () => {
  const answer = { storage: work, created: true, registration_result: null, marker: null };
  const { fetcher } = fakeAPI({ "/api/v1/storage": answer });

  await expect(addStorage({ kind: "filesystem", settings: { path: "/mnt/work", write_marker: true } })).resolves.toEqual(answer);
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/storage");
  expect((fetcher.mock.calls[0] as unknown[])[1]).toMatchObject({ method: "POST", body: "{\"kind\":\"filesystem\",\"settings\":{\"path\":\"/mnt/work\",\"write_marker\":true}}", headers: { "content-type": "application/json" } });
});

it("puts an inventory in use with a merge patch of its ID alone", async () => {
  const { fetcher } = fakeAPI({ "/api/v1/storage/archive": archive });

  await expect(updateStorage("archive", { inventory_id: "inv_d6jd41gfctc5g3p2m7j0" })).resolves.toEqual(archive);
  expect((fetcher.mock.calls[0] as unknown[])[1]).toMatchObject({ method: "PATCH", body: "{\"inventory_id\":\"inv_d6jd41gfctc5g3p2m7j0\"}", headers: { "content-type": "application/merge-patch+json" } });
});
