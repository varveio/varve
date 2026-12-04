/**
 * BROWSER_CAPABILITIES are the names the pages still check before they offer a part. The api/v1
 * server publishes no capability document: it serves every operation the browser calls, so each
 * part is offered. The names go when the pages stop checking them.
 */
export const BROWSER_CAPABILITIES: string[] = [
  "buckets.create",
  "buckets.usage",
  "buckets.read",
  "buckets.refresh",
  "descriptions.direct",
  "filesystems.create",
  "filesystems.marker",
  "filesystems.usage",
  "filesystems.read",
  "filesystems.refresh",
  "inventories.access-mode",
  "inventories.create",
  "inventories.import",
  "inventories.read",
  "inventories.refresh",
  "machine.mounts",
  "machine.name",
  "machines.read",
  "paths.attributes",
  "paths.sparse",
  "registration.manual-set",
  "tags.direct",
  "tags.effective-read",
];
