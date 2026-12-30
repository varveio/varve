import { useQuery } from "@tanstack/react-query";
import { nearestPathQuery, pathAbove } from "../api/v1/paths";
import { Bookmark } from "lucide-react";
import { useId, useState } from "react";
import { useCanEdit, useCanWrite } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { locationName } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import { Skeleton } from "../components/ui/skeleton";
import { pathRowFromRegistration, registeredAutomatically, type PathRow, type Tags } from "../explorer/legacyRows";
import { AUTOMATIC_TITLE } from "../components/PathList";
import { pathStorage, type StorageResource } from "../explorer/StorageExplorer";
import { middle } from "../attributes/format";
import type { AttachedRun } from "../paths/Observation";
import { PathRecord, TagsPart } from "../paths/PathRecord";
import { ShowCommand } from "./RecordLead";
import { ExactTime } from "../paths/RelativeTime";
import { locatorPath, storageName, storageRef } from "../storage/storageLabels";
import { printablePath } from "../lib/printable";

type StorageKind = "filesystem" | "bucket";

/** PANEL_KEY keeps, in this browser, whether a path's page shows its Registered panel. */
const PANEL_KEY = "varve.registered.open";

/**
 * useRegisteredPanel is whether a path's page shows its Registered panel beside its contents, the
 * default on a path under a storage's root, or leaves the contents the whole width, the default
 * at the root: once chosen, one choice for every path's page, kept in this browser. Both the
 * choice and whether the page is a root are known before the first paint.
 */
export function useRegisteredPanel(root: boolean) {
  // null until the person chooses: the panel then arrives hidden at a storage's root, where the
  // page is the storage's contents, and shown on any path under it, where the record is the page.
  const [chosen, setChosen] = useState<boolean | null>(() => {
    try { const stored = window.localStorage.getItem(PANEL_KEY); return stored === null ? null : stored !== "false"; } catch { return null; }
  });
  const open = chosen ?? !root;

  return {
    open,
    toggle() {
      setChosen(!open);
      try { window.localStorage.setItem(PANEL_KEY, String(!open)); } catch { /* Browser preferences are optional. */ }
    },
  };
}

/** appliedTags are an ancestor's effective tags as a path under it carries them: every one inherited, its own from the ancestor itself. */
function appliedTags(ancestor: PathRow): Tags {
  return Object.fromEntries(Object.entries(ancestor.tags ?? {}).map(([key, tag]) => [key, { ...tag, inherited_from: tag.inherited_from ?? ancestor.path }]));
}

/**
 * RegisteredCard is what the record says of a page's path, beside what the path holds: when it was
 * registered, its description, the paths its attributes name, its tags, its attributes by key
 * prefix, and Refresh details. Every part the person may edit keeps its own Edit. For a path that
 * is not registered it says so and shows the tags that apply there, inherited from the nearest
 * registered path above. Where the page is narrow the card sits above the contents, folded to its
 * description and first tags until "Show record" opens it; `alone` (a file's page, which has no
 * contents) keeps it open. A root's Refresh details also name its inventory and, on a Mac's boot
 * Data volume, where it is shown and scanned.
 */
export function RegisteredCard({ alone = false, contentsID, detailsID, id, inventoriesHref, kind, pending = false, relativePath, resource, row, run, stableHref }: {
  /** alone says the page has nothing but this card under its header. */
  alone?: boolean;
  /** contentsID names the page's lenses, which Skip to contents moves focus to; a file's page has none. */
  contentsID?: string;
  /** detailsID names its Refresh details, which a refresh's result opens. */
  detailsID: string;
  /** id names the panel for the control that shows and hides it (PanelToggle). */
  id?: string;
  /** At a root whose inventories are read, its inventories page. */
  inventoriesHref?: string;
  kind: StorageKind;
  /** pending says the path's own read has not answered. */
  pending?: boolean;
  relativePath: string;
  resource: StorageResource;
  /** The path's record; undefined where the path is not registered. */
  row?: PathRow;
  /** The storage's attached inventory, when it has one. */
  run?: AttachedRun;
  /** stableHref is the same place by its storage's ID, where the page is addressed otherwise. */
  stableHref?: string;
}) {
  const canWrite = useCanWrite();
  const canEdit = useCanEdit();
  const [shown, setShown] = useState(false);
  const bodyID = useId();
  const root = relativePath === "";
  const storage = pathStorage(kind, resource);
  const name = locationName(relativePath, storageName(resource));
  // A path that is not registered carries the tags of the nearest registered path above it.
  const nearest = useQuery({ ...nearestPathQuery(resource.id, pathAbove(kind, relativePath)), enabled: !pending && !row && !root });
  const above = { pending: nearest.isLoading, row: nearest.data ? pathRowFromRegistration(nearest.data) : undefined };

  if (pending) {
    return <aside aria-label={`Registered: ${name}`} className="registered-card panel" id={id} data-alone={alone || undefined}>
      <div className="registered-head"><Bookmark aria-hidden /><h2>Registered</h2></div>
      <div aria-label="Reading the record" className="registered-body registered-skeleton" role="status">
        {[96, 88, 92, 60].map((width) => <Skeleton className="registered-skeleton-row" key={width} style={{ width: `${width}%` }} />)}
      </div>
    </aside>;
  }

  if (!row) {
    const tags = above.row ? appliedTags(above.row) : {};
    return <aside aria-label={`Not registered: ${name}`} className="registered-card panel" id={id} data-alone={alone || undefined} data-expanded={shown || undefined} data-unregistered>
      <div className="registered-head"><Bookmark aria-hidden /><h2>Not registered</h2></div>
      <div className="registered-body" id={bodyID}>
        <p className="registered-plain">
          This path has no description, tags or attributes of its own.
          {above.row && <> It is inside <LocationLink href={storage.href(above.row.path)} title={printablePath(above.row.path || storage.name)}>{above.row.path ? middle(locationName(above.row.path, storage.name), 32) : "the root"}</LocationLink>, a registered path{Object.keys(tags).length > 0 && ", whose tags apply here"}.</>}
        </p>
        {above.pending
          ? <Skeleton className="registered-skeleton-row" style={{ width: "70%" }} />
          : above.row && Object.keys(tags).length > 0 && <TagsPart canEdit={false} path={relativePath} storage={storage} tags={tags} />}
      </div>
      {!alone && Object.keys(tags).length > 0 && <button aria-controls={bodyID} aria-expanded={shown} className="registered-more" onClick={() => setShown(!shown)} type="button">{shown ? "Show fewer tags" : "Show all tags"}</button>}
    </aside>;
  }

  const retention = resource.inventory_retention;
  const extras = {
    inventory: root && inventoriesHref ? { publishedAt: run?.publishedAt, href: inventoriesHref, retention: retention ? { value: retention, storageRef: canWrite ? storageRef(resource) : undefined } : undefined } : undefined,
    placement: root ? bootPlacement(resource) : undefined,
    stableHref,
  };

  // An inventory analysis's own registration is no registration a person made: the card says the
  // folder is registered automatically, with the outline of the mark, and why.
  const automatic = registeredAutomatically(row);
  const heading = automatic ? "Registered automatically" : "Registered";
  return <aside aria-label={`${heading}: ${name}`} className="registered-card panel" id={id} data-alone={alone || undefined} data-expanded={shown || undefined} data-automatic={automatic || undefined}>
    <div className="registered-head">
      <Bookmark aria-hidden fill={automatic ? "none" : "currentColor"} />
      <h2 title={automatic ? AUTOMATIC_TITLE : undefined}>{heading}</h2>
      {row.registered_at && !automatic && <span className="registered-when">registered <ExactTime value={row.registered_at} /></span>}
    </div>
    {contentsID && <Button className="registered-skip" onClick={() => document.getElementById(contentsID)?.querySelector<HTMLElement>("a, button")?.focus()} size="xs" variant="ghost">Skip to contents</Button>}
    {/* varve show prints what this panel holds, so its strip is the panel's own, over the tags. */}
    <ShowCommand automatic={automatic} className="record-show-panel" kind={kind} relativePath={relativePath} resource={resource} />
    <div className="registered-body" id={bodyID}>
      {automatic && <p className="registered-plain">Varve registered this folder to keep its totals. A description, tag or attribute makes the registration yours.</p>}
      <PathRecord canEdit={canEdit} detailsID={detailsID} extras={extras} filesystems={resource.filesystems} key={JSON.stringify([resource.id, relativePath])} layout="page" offersAdd path={relativePath} row={row} storage={storage} />
    </div>
    {!alone && <button aria-controls={bodyID} aria-expanded={shown} className="registered-more" onClick={() => setShown(!shown)} type="button">{shown ? "Show less of the record" : "Show record"}</button>}
  </aside>;
}

/**
 * bootPlacement is where a Mac's boot Data volume is shown and scanned: its boot volume group's
 * root, which its machine shows, and its locator's path, which a scan reads.
 */
function bootPlacement(resource: StorageResource) {
  const group = resource.filesystems?.find((item) => item.id === resource.id)?.boot_volume_group;
  return group && resource.locator ? { machinePath: group.root, scanLocation: locatorPath(resource.locator) } : undefined;
}

/**
 * PanelToggle is the one control of a docked Registered panel: it stands at the right end of the
 * page's top, over the panel's column, in the same place whether the panel shows or not, pressed
 * while it shows. It reads "Registered", "Registered automatically" for a folder an inventory analysis
 * registered to keep its totals, or "Not registered" for a path that is not. It shows only
 * where the panel is docked.
 */
export function PanelToggle({ automatic = false, controls, onToggle, open, registered }: { automatic?: boolean; controls: string; onToggle(): void; open: boolean; registered: boolean }) {
  return <Button aria-controls={controls} aria-expanded={open} aria-pressed={open} className="registered-toggle" onClick={onToggle} title={`${open ? "Hide" : "Show"} what the record says of this path`} variant="outline">
    {/* The word stays short so the docked panel's head keeps its room; the panel says how. */}
    <Bookmark aria-hidden fill={registered && !automatic ? "currentColor" : "none"} />{registered ? automatic ? "Registered automatically" : "Registered" : "Not registered"}
  </Button>;
}
