import { printablePath } from "../lib/printable";
import { isAfter } from "../paths/RelativeTime";
import type { Child } from "./legacyRows";

/**
 * measuredAfter says that child's own measurement is later than a listing current through listedThrough, of
 * the inventory listed when one was: a measurement in that inventory, which a refresh wrote into
 * it, is one of its figures however late it was taken.
 */
export function measuredAfter(child: Child, listedThrough: string, listed: string | null) {
  if (!child.current_through) return false;
  if (listed !== null && child.observation_inventory_id === listed) return false;

  return isAfter(child.current_through, listedThrough);
}

/**
 * newerInside is the first of `measurements` that is a registered path under `path` measured after
 * a listing (measuredAfter), whose figures there are older; undefined when none is.
 */
export function newerInside(measurements: Child[], path: string, listedThrough: string, listed: string | null) {
  const below = path.endsWith("/") ? path : `${path}/`;

  return measurements.find((child) => child.path !== path && (path === "" || child.path.startsWith(below)) && measuredAfter(child, listedThrough, listed));
}

/** newerInsideNote is what a page says of a path newerInside found, by the path's last name. */
export function newerInsideNote(path: string) {
  return `Newer refresh inside: ${printablePath(finalComponent(path))}`;
}

/** finalComponent is a path's last name, without the slash that ends a folder's. */
export function finalComponent(path: string) {
  const trimmed = path.endsWith("/") ? path.slice(0, -1) : path;
  return trimmed.split("/").at(-1) || "/";
}
