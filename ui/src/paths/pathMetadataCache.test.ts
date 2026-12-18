import { QueryClient } from "@tanstack/react-query";
import { expect, it } from "vitest";
import { type PathRow, rowKeys } from "../explorer/legacyRows";
import { usageKeys } from "../api/v1/usage";
import { pathKeys, type PathWriteResult } from "../api/v1/paths";
import { recordKeys } from "../record/reads";
import { archiveRoot } from "../test/v1";
import { applyPathWrite, invalidatePathReads } from "./pathMetadataCache";

const stored = { ...archiveRoot, storage_id: "fs_written", path: "atlas", description: "Atlas runs", observation: null };
const result = { registration: stored, created: false, changed: true, refresh: { outcome: "skipped", source: null, error: null } } satisfies PathWriteResult;

it("marks every read a path write can change stale, and no other storage's paths", () => {
  const queryClient = new QueryClient();
  const written = pathKeys.path("fs_written", "atlas");
  const below = pathKeys.path("fs_written", "atlas/runs/42");
  const other = pathKeys.path("fs_other", "atlas");
  const overview = usageKeys.one("fs_other", "");
  const record = recordKeys.page({}, { field: "path", dir: "asc" });
  for (const key of [written, below, other, overview, record, recordKeys.tagKeys]) queryClient.setQueryData(key, {});

  void applyPathWrite(queryClient, "fs_written", result);

  expect(queryClient.getQueryState(written)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(below)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(other)?.isInvalidated).toBe(false);
  // A machine's page shows the Overview of each of its Filesystems, so every Overview is stale.
  expect(queryClient.getQueryState(overview)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(record)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(recordKeys.tagKeys)?.isInvalidated).toBe(true);
});

it("marks stale the effective tags a nested Filesystem's root compares with its folder's", () => {
  const queryClient = new QueryClient();
  const folder = [...pathKeys.path("fs_written", "atlas"), "effective-tags"];
  queryClient.setQueryData(folder, {});

  void applyPathWrite(queryClient, "fs_written", result);

  expect(queryClient.getQueryState(folder)?.isInvalidated).toBe(true);
});

it("shows what the write stored on the cached row of its path at once", () => {
  const queryClient = new QueryClient();
  const key = rowKeys.path("fs_written", "atlas");
  queryClient.setQueryData<Partial<PathRow>>(key, { path: "atlas", description: null, registered: true, registration_method: "parent" });

  void applyPathWrite(queryClient, "fs_written", result);

  // A description set on an automatic registration makes it manual.
  expect(queryClient.getQueryData<PathRow>(key)).toMatchObject({ description: "Atlas runs", registered: true, registration_method: "manual" });
});

it("marks a storage's summaries stale with its other reads of the inventory, so none outlives a refresh into it", async () => {
  const client = new QueryClient();
  const here = ["patterns", "bk_1", "atlas/", "inv_1"];
  const elsewhere = ["patterns", "bk_2", "atlas/", "inv_2"];
  client.setQueryData(here, {});
  client.setQueryData(elsewhere, {});

  await invalidatePathReads(client, "bk_1");
  expect([client.getQueryState(here)?.isInvalidated, client.getQueryState(elsewhere)?.isInvalidated]).toEqual([true, false]);
});
