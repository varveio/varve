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
