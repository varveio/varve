import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { devbox, devboxMounts, fakeAPI } from "../../test/v1";
import { resetSessionForTest } from "../session";
import { listMachineMounts, updateRecordMachine } from "./machines";

beforeEach(() => resetSessionForTest());
afterEach(() => vi.unstubAllGlobals());

it("reads the record's own machine's mounts as -, asking for the hidden ones by name", async () => {
  const { fetcher } = fakeAPI({ "/api/v1/machines/-/mounts": devboxMounts });

  await expect(listMachineMounts(false)).resolves.toEqual(devboxMounts);
  await listMachineMounts(true);
  expect(fetcher.mock.calls.map((call) => call[0])).toEqual(["/api/v1/machines/-/mounts", "/api/v1/machines/-/mounts?all=true"]);
});

it("names the record's own machine with a merge patch", async () => {
  const { fetcher } = fakeAPI({ "/api/v1/record/machine": devbox });

  await expect(updateRecordMachine({ slug: "devbox" })).resolves.toEqual(devbox);
  expect((fetcher.mock.calls[0] as unknown[])[1]).toMatchObject({ method: "PATCH", body: "{\"slug\":\"devbox\"}", headers: { "content-type": "application/merge-patch+json" } });
});
