import { expect, it } from "vitest";
import { archiveExternal, archiveFailed, archiveInterrupted, archiveInUse, workNamesRefused } from "../test/v1-inventories";
import { inventoryState, isActive, listsFromHere, refreshPlan } from "./model";
import { rememberReport } from "./startedReports";

it("offers Retry use and List again for a names-only import, with the reason it was refused", () => {
  const state = inventoryState(workNamesRefused);

  expect(state.status).toBe("Not in use");
  expect(state.actions).toEqual(["use", "start"]);
  expect(state.useLabel).toBe("Retry use");
  expect(state.startLabel).toBe("List again");
  expect(state.shown).toBe("Varve could not put this inventory in use.");
  expect(state.detail).toBe("This listing cannot be used as it is. Try another listing for this storage.");
});

it.each([
  {
    ended: "was interrupted",
    inventory: { ...archiveInterrupted, interruption_reason: "network" as const },
    shown: "The import of the report at s3://reports/manifest.json stopped before it finished.",
    detail: "It could not reach the storage over the network.",
  },
  {
    ended: "failed for an unknown reason",
    inventory: { ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "unknown" } } },
    shown: "Varve could not import the report at s3://reports/manifest.json.",
    detail: "The report could not be converted. The lister's log on the server's machine may say why.",
  },
])("says why the import of a report $ended, and offers the import again", ({ inventory, shown, detail }) => {
  rememberReport(inventory.id, { format: "s3-inventory", location: "s3://reports/manifest.json" });
  const state = inventoryState(inventory);
  window.sessionStorage.clear();

  expect(state).toMatchObject({ shown, detail, actions: ["import"] });
});

it("names the code of a refused use whose reason it has no sentence for", () => {
  const refusal = { ...workNamesRefused.use_error, code: "INVENTORY_ACTIVE" as const, details: {} };

  expect(inventoryState({ ...workNamesRefused, use_error: refusal }).detail).toBe("INVENTORY_ACTIVE");
});

it("says why a listing failed by its reason alone", () => {
  expect(inventoryState(archiveFailed)).toMatchObject({ status: "Failed", shown: "The provider refused access or no credentials were found on the server.", detail: null });
  expect(inventoryState({ ...archiveFailed, error: null })).toMatchObject({ shown: "The listing failed.", detail: null });
});

it("has a sentence for every reason the contract gives a failed listing, and shows a reported host or region", () => {
  const reasons = ["access_denied", "not_found", "network", "configuration", "timeout", "disk", "memory", "incomplete", "not_listable", "host_not_found", "region_redirect", "unknown"];
  for (const reason of reasons) {
    const failed = { ...archiveFailed, error: { ...archiveFailed.error, details: { reason } } };
    expect(inventoryState(failed).detail, reason).toBeNull();
  }

  const redirect = { ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "region_redirect", region: "us-east-1" } } };
  expect(inventoryState(redirect).shown).toBe("The bucket is in another region (us-east-1).");

  const host = { ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "host_not_found", host: "archive.s3.example.net" } } };
  expect(inventoryState(host).shown).toBe("The host archive.s3.example.net was not found, so the listing did not start.");

  const setting = { ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "configuration", setting: "VARVE_HDFS_NAMENODES" } } };
  expect(inventoryState(setting).shown).toBe("VARVE_HDFS_NAMENODES is not set for the Varve server, or does not give the listing what it needs.");
});

it("does not call a missing report missing storage where it cannot tell which a failed inventory read", () => {
  const missing = { ...archiveFailed, error: { ...archiveFailed.error, details: { reason: "not_found" } } };
  expect(inventoryState(missing).shown).toBe("The storage to list was not found. For a report import, it is the report that was not found.");
});

it("says a refused listing without credentials was made without them", () => {
  expect(inventoryState({ ...archiveFailed, anonymous: true }).shown).toBe("Access was refused to a listing without credentials: the storage may not be public.");
});

it("has a sentence for every reason the contract gives a refused use", () => {
  for (const reason of ["other_storage", "scoped", "not_completed", "outside_prefix", "unreadable", "volume_changed", "index_too_large", "empty_listing"]) {
    const refusal = { ...workNamesRefused.use_error, details: { reason } };
    const detail = inventoryState({ ...workNamesRefused, use_error: refusal }).detail;
    expect(detail, reason).not.toBe("INVENTORY_NOT_USABLE");
  }
});

it.each([
  ["incomplete", "Its listing ended without covering the storage."],
  ["unread_entries", "Its listing could not read every entry of the storage."],
])("says what a listing refused for the cause %s lacks, and offers no use to retry", (cause, detail) => {
  const use_error = { ...workNamesRefused.use_error, details: { reason: "unreadable", cause } };
  expect(inventoryState({ ...archiveExternal, use_error })).toMatchObject({ status: "Not in use", detail, actions: ["start"] });
});

it("browses an inventory in use, and offers List again", () => {
  expect(inventoryState(archiveInUse)).toMatchObject({ status: "In use", actions: ["browse", "start"], startLabel: "List again" });
});

const completedListings = [
  { name: "external prefix", inventory: { ...archiveExternal, scope_prefix: "photos/" }, usable: true, refusal: "unreadable" },
  { name: "managed prefix", inventory: { ...archiveInUse, in_use: false, scope_prefix: "photos" }, usable: false, refusal: "scoped" },
  { name: "external whole", inventory: archiveExternal, usable: true, refusal: "unreadable" },
  { name: "managed whole", inventory: { ...archiveInUse, in_use: false }, usable: true, refusal: "unreadable" },
];

it.each(completedListings)("offers actions for a completed $name listing", ({ inventory, usable }) => {
  expect(inventoryState(inventory)).toMatchObject({
    status: "Complete",
    shown: null,
    actions: usable ? ["use", "start"] : ["start"],
    useLabel: "Use this one",
    startLabel: "List again",
  });
});

it.each(completedListings)("offers actions after refusing use of a $name listing", ({ inventory, usable, refusal }) => {
  const use_error = { ...workNamesRefused.use_error, details: { reason: refusal } };

  expect(inventoryState({ ...inventory, use_error })).toMatchObject({
    status: "Not in use",
    shown: "Varve could not put this inventory in use.",
    actions: usable ? ["use", "start"] : ["start"],
    useLabel: "Retry use",
    startLabel: "List again",
  });
});

it.each(["other_storage", "scoped"])("does not offer Retry use for an imported prefix refused as %s", (reason) => {
  const use_error = { ...workNamesRefused.use_error, details: { reason } };

  expect(inventoryState({ ...archiveExternal, scope_prefix: "photos/", use_error }).actions).toEqual(["start"]);
});

it("counts the contract's active statuses as active, and the old client's while ListingRun reads them", () => {
  for (const status of ["pending", "running", "canceling", "requested", "starting", "importing"]) expect(isActive(status)).toBe(true);
  for (const status of ["completed", "failed", "canceled", "interrupted"]) expect(isActive(status)).toBe(false);
});

it("plans a live read where the server lists, naming the source only with an inventory in use", () => {
  expect(refreshPlan({ inventoryInUse: false, listsHere: true })).toEqual({ reads: "live", named: false });
  expect(refreshPlan({ inventoryInUse: true, listsHere: true })).toEqual({ reads: "live", named: true });
});

it("plans only an inventory refresh where the server cannot list", () => {
  expect(refreshPlan({ inventoryInUse: false, listsHere: false })).toBeUndefined();
  expect(refreshPlan({ inventoryInUse: true, listsHere: false })).toEqual({ reads: "inventory", named: true });
});

it("lists every Bucket from here, an Azure container as an S3 one", () => {
  expect(listsFromHere("bucket", {})).toBe(true);
  expect(listsFromHere("filesystem", {})).toBe(true);
  expect(listsFromHere("filesystem", { machine: "devbox" })).toBe(false);
});

it("lists no Bucket that only the client reads", () => {
  expect(listsFromHere("bucket", { clientOnly: true })).toBe(false);
});

it("uses explicit canCreateInventory for remote and external filesystems", () => {
  expect(listsFromHere("filesystem", { canCreateInventory: false })).toBe(false);
  expect(listsFromHere("filesystem", { canCreateInventory: true })).toBe(true);
});
