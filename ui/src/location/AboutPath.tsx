import { useState } from "react";
import { Button } from "../components/ui/button";
import { useCanEdit, useCanWrite } from "../app/access";
import { locationName } from "../components/PathRowParts";
import { pathStorage, type StorageResource } from "../explorer/StorageExplorer";
import type { PathRow } from "../explorer/legacyRows";
import type { AttachedRun } from "../paths/Observation";
import { PathRecord } from "../paths/PathRecord";
import { locatorPath, storageName, storageRef } from "../storage/storageLabels";

/** ABOUT_SIDE_KEY keeps, in this browser, whether a page's About sits beside its contents. */
const ABOUT_SIDE_KEY = "varve.about.side";

/**
 * useAboutSide is whether About sits beside a page's contents where there is room (the default)
 * or above them at every width, kept in this browser like the sidebar's collapse.
 */
export function useAboutSide() {
  const [side, setSide] = useState(() => {
    try { return window.localStorage.getItem(ABOUT_SIDE_KEY) !== "false"; } catch { return true; }
  });

  return {
    side,
    toggle() {
      const next = !side;
      setSide(next);
      try { window.localStorage.setItem(ABOUT_SIDE_KEY, String(next)); } catch { /* Browser preferences are optional. */ }
    },
  };
}

/**
 * AboutPath is a registered path's own record on its page: what the path is, read before what is
 * in it. It sits beside the page's contents when there is room, else above them. A root's Refresh
 * details also name its inventory and, on a Mac's boot Data volume, where it is shown and scanned.
 */
export function AboutPath({ contentsID, detailsID, inventoriesHref, kind, relativePath, resource, row, run, stableHref }: {
  /** contentsID names the page's views, which Skip to contents moves focus to; a file's page has none. */
  contentsID?: string;
  /** detailsID names its Refresh details, which a refresh's result opens. */
  detailsID: string;
  /** At a root whose inventories are read, its inventories page. */
  inventoriesHref?: string;
  kind: "filesystem" | "bucket";
  relativePath: string;
  resource: StorageResource;
  row: PathRow;
  /** The storage's attached inventory, when it has one. */
  run?: AttachedRun;
  /** stableHref is the same place by its storage's ID, where the page is addressed otherwise. */
  stableHref?: string;
}) {
  const canWrite = useCanWrite();
  const canEdit = useCanEdit();
  const root = relativePath === "";
  const retention = resource.inventory_retention;
  const extras = {
    inventory: root && inventoriesHref ? { publishedAt: run?.publishedAt, href: inventoriesHref, retention: retention ? { value: retention, storageRef: canWrite ? storageRef(resource) : undefined } : undefined } : undefined,
    placement: root ? bootPlacement(resource) : undefined,
    stableHref,
  };

  return <aside aria-label={`About ${locationName(relativePath, storageName(resource))}`} className="about">
    {contentsID && <Button className="about-skip" onClick={() => document.getElementById(contentsID)?.querySelector<HTMLElement>("a, button")?.focus()} size="xs" variant="ghost">Skip to contents</Button>}
    <h2 className="about-title">About</h2>
    <PathRecord canEdit={canEdit} detailsID={detailsID} extras={extras} filesystems={resource.filesystems} key={JSON.stringify([resource.id, relativePath])} layout="page" offersAdd path={relativePath} row={row} storage={pathStorage(kind, resource)} />
  </aside>;
}

/**
 * bootPlacement is where a Mac's boot Data volume is shown and where it is scanned, for its root's
 * record: its boot volume group's root and its locator's path. Any other Filesystem has none.
 */
function bootPlacement(resource: StorageResource) {
  const group = resource.filesystems?.find((item) => item.id === resource.id)?.boot_volume_group;
  return group && resource.locator ? { machinePath: group.root, scanLocation: locatorPath(resource.locator) } : undefined;
}
