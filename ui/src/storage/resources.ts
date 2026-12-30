import { clientsRead } from "../api/clientsRead";
import { type Storage, storageOption } from "../api/v1/storage";
import type { StorageInventorySource, StorageResource } from "../explorer/StorageExplorer";

/** BucketProvider names a Bucket's provider as the location pages and the inspector name it. */
export type BucketProvider = "s3" | "gcs" | "azblob";

/** FilesystemPlacement is the resolved machine placement of a local disk Filesystem. */
export type FilesystemPlacement = {
  machine: string | null;
  mountedAt?: StorageResource["mountedAt"];
  onOwnMachine: boolean;
};

const legacyProviders: Record<string, BucketProvider> = { azure_blob: "azblob", gcs: "gcs", s3: "s3" };
const canonicalProtocols: Record<BucketProvider, string> = { azblob: "azure_blob", gcs: "gcs", s3: "s3" };

/**
 * StorageReportCapabilities holds the canonical protocol, effective reader, and inventory
 * creation capability of a StorageResource for report format compatibility and mode gating.
 */
export type StorageReportCapabilities = {
  protocol: string | null;
  reader: "server" | "client" | null;
  canCreateInventory: boolean;
};

/**
 * resourceCapabilities derives a resource's canonical protocol and effective reader in one place,
 * reusing the same `clientsRead` and `inventorySource` rules as `toStorageResource`.
 */
export function resourceCapabilities(
  kind: "bucket" | "filesystem",
  resource: Pick<StorageResource, "canCreateInventory" | "clientOnly" | "inventorySource" | "protocol" | "provider">,
  storage?: Pick<Storage, "filesystem" | "protocol" | "reader">,
): StorageReportCapabilities {
  const protocol = storage?.protocol
    ?? resource.protocol
    ?? (resource.provider ? canonicalProtocols[resource.provider] : null);
  const isLocalDisk = kind === "filesystem" && protocol === null;
  const isImportOnly = resource.inventorySource === "import_only"
    || (kind === "filesystem" && storage?.filesystem === null && storage?.reader === null);
  const isClientOnly = resource.clientOnly === true
    || resource.inventorySource === "client"
    || (storage?.reader === "client" && clientsRead());
  const reader: StorageReportCapabilities["reader"] = isLocalDisk || isImportOnly
    ? null
    : isClientOnly
    ? "client"
    : "server";
  const canCreateInventory = resource.canCreateInventory ?? (!isLocalDisk && !isImportOnly && !isClientOnly);
  return { protocol, reader, canCreateInventory };
}

/**
 * toStorageResource converts a wire Storage into a StorageResource with explicit,
 * machine-independent capability fields (`sizeBasis`, `canCreateInventory`,
 * `inventorySource`, `liveSupported`). Local disk machine placement is supplied
 * by the caller from `machines.ts`.
 */
export function toStorageResource(
  storage: Storage,
  placement?: FilesystemPlacement,
  features?: string[],
): StorageResource {
  if (storage.filesystem) {
    const onOwnMachine = placement?.onOwnMachine ?? false;
    return {
      attributes: storage.attributes,
      canCreateInventory: onOwnMachine,
      id: storage.id,
      inventory_id: storage.inventory_id,
      inventory_retention: storage.inventory_retention,
      inventorySource: onOwnMachine ? "server" : "other_machine",
      live_listing: storage.live_listing,
      liveSupported: features?.includes("live.filesystem"),
      locator: storage.uri,
      machine: placement ? placement.machine : "another machine",
      mountedAt: placement?.mountedAt,
      sizeBasis: "allocated",
      slug: storage.slug,
    };
  }

  const protocol = storage.protocol;
  const clientOnly = storage.reader === "client" && clientsRead();
  if (storage.kind === "filesystem") {
    const importOnly = storage.reader === null;
    const inventorySource: StorageInventorySource = importOnly ? "import_only" : clientOnly ? "client" : "server";
    return {
      attributes: storage.attributes,
      canCreateInventory: !importOnly && !clientOnly,
      clientOnly,
      id: storage.id,
      inventory_id: storage.inventory_id,
      inventory_retention: storage.inventory_retention,
      inventorySource,
      live_listing: storage.live_listing,
      liveSupported: false,
      locator: storage.uri,
      machine: null,
      protocol,
      sizeBasis: "logical",
      slug: storage.slug,
    };
  }

  return {
    attributes: storage.attributes,
    aws_profile: storageOption(storage, "profile"),
    canCreateInventory: !clientOnly,
    clientOnly,
    cloud_account_id: storage.cloud_account_id,
    id: storage.id,
    inventory_id: storage.inventory_id,
    inventory_retention: storage.inventory_retention,
    inventorySource: clientOnly ? "client" : "server",
    live_listing: storage.live_listing,
    liveSupported: features?.includes(`live.${protocol}`),
    locator: storage.uri,
    protocol,
    provider: protocol ? legacyProviders[protocol] : undefined,
    region: storageOption(storage, "region") ?? undefined,
    sizeBasis: "logical",
    slug: storage.slug,
    storage_account: protocol === "azure_blob" ? storage.uri.split("/")[2] ?? null : null,
  };
}
