import { createContext } from "react";

/** isReservedKey says whether a key holds the UI's own display settings (`ui.`), which no picker offers. */
export function isReservedKey(key: string) {
  return key.startsWith("ui.");
}

/** byKey compares two keys by their bytes, so an order never depends on the browser's locale. */
export function byKey(left: string, right: string) {
  return left < right ? -1 : left > right ? 1 : 0;
}

/** byCount orders keys by how many registered paths carry them, most first, ties by key. */
export function byCount(left: { key: string; pathCount: number }, right: { key: string; pathCount: number }) {
  return right.pathCount - left.pathCount || byKey(left.key, right.key);
}

/**
 * keyOrder is the one order of tag keys: the storage's featured keys in the owner's order, then
 * every other key by how many registered paths carry it, most first, ties by key. A featured key
 * no path carries is left out, as are the UI's own `ui.` keys. The counts are the whole record's.
 */
export function keyOrder(featured: string[], keys: { key: string; pathCount: number }[]): string[] {
  const listed = keys.filter((item) => !isReservedKey(item.key));
  const present = new Set(listed.map((item) => item.key));
  const lead = [...new Set(featured)].filter((key) => present.has(key) && !isReservedKey(key));
  return [...lead, ...listed.filter((item) => !lead.includes(item.key)).sort(byCount).map((item) => item.key)];
}

/** FeaturedKeys is the featured tag keys of the storage a page shows, `ui.featured-tags` on its root; none across storages. */
export const FeaturedKeys = createContext<string[]>([]);
