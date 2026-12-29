import { afterEach, expect, it, vi } from "vitest";
import type { Storage } from "../api/v1/storage";
import * as clientsReadModule from "../api/clientsRead";
import { toStorageResource } from "./resources";

afterEach(() => {
  vi.restoreAllMocks();
});

function baseStorage(overrides: Partial<Storage> = {}): Storage {
  return {
    id: "fs_00000000000000000001",
    kind: "filesystem",
    slug: "analytics",
    uri: "hdfs://analytics",
    protocol: "hdfs",
    reader: "server",
    anonymous: false,
    description: null,
    tags: {},
    cloud_account_id: null,
    options: {},
    filesystem: null,
    attributes: {},
    live_listing: false,
    inventory_id: null,
    inventory_retention: "all",
    pricing_settings: null,
    created_at: "2026-12-28T00:00:00Z",
    updated_at: "2026-12-28T00:00:00Z",
    ...overrides,
  };
}

it("derives explicit capabilities for local, remote, import-only and bucket storages", () => {
  vi.spyOn(clientsReadModule, "clientsRead").mockReturnValue(true);

  const localOwn = toStorageResource(baseStorage({
    uri: "/srv/data",
    protocol: null,
    reader: null,
    filesystem: {
      machine_id: "mch_00000000000000000001",
      path: "/srv/data",
      marker_required: true,
      boot_volume_group: null,
    },
  }), { machine: "workstation", onOwnMachine: true }, ["live.filesystem"]);
  expect(localOwn).toMatchObject({
    sizeBasis: "allocated",
    canCreateInventory: true,
    inventorySource: "server",
    liveSupported: true,
    machine: "workstation",
  });

  const localOther = toStorageResource(baseStorage({
    uri: "/srv/data",
    protocol: null,
    reader: null,
    filesystem: {
      machine_id: "mch_00000000000000000002",
      path: "/srv/data",
      marker_required: true,
      boot_volume_group: null,
    },
  }), { machine: "other-host", onOwnMachine: false }, ["live.filesystem"]);
  expect(localOther).toMatchObject({
    sizeBasis: "allocated",
    canCreateInventory: false,
    inventorySource: "other_machine",
    liveSupported: true,
    machine: "other-host",
  });

  const hdfsServer = toStorageResource(baseStorage({ protocol: "hdfs", reader: "server" }), undefined, ["live.filesystem"]);
  expect(hdfsServer).toMatchObject({
    sizeBasis: "logical",
    canCreateInventory: true,
    inventorySource: "server",
    liveSupported: false,
    machine: null,
    protocol: "hdfs",
  });

  const hdfsClient = toStorageResource(baseStorage({ protocol: "hdfs", reader: "client" }), undefined, ["live.filesystem"]);
  expect(hdfsClient).toMatchObject({
    sizeBasis: "logical",
    canCreateInventory: false,
    clientOnly: true,
    inventorySource: "client",
    liveSupported: false,
    machine: null,
  });

  const external = toStorageResource(baseStorage({
    slug: "dwd",
    uri: "https://opendata.dwd.de/",
    protocol: "external",
    reader: null,
  }), undefined, ["live.filesystem"]);
  expect(external).toMatchObject({
    sizeBasis: "logical",
    canCreateInventory: false,
    inventorySource: "import_only",
    liveSupported: false,
    machine: null,
    protocol: "external",
  });

  const bucket = toStorageResource(baseStorage({
    id: "bk_00000000000000000001",
    kind: "bucket",
    slug: "archive",
    uri: "s3://archive",
    protocol: "s3",
    reader: "server",
    anonymous: false,
  }), undefined, ["live.s3"]);
  expect(bucket).toMatchObject({
    sizeBasis: "logical",
    canCreateInventory: true,
    inventorySource: "server",
    liveSupported: true,
    provider: "s3",
  });
});
