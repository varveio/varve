import { useQuery } from "@tanstack/react-query";
import { nearestPathQuery, pathAbove } from "../api/v1/paths";
import { Bookmark, ChevronsRight } from "lucide-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useCanEdit, useCanWrite } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { locationName } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import { Skeleton } from "../components/ui/skeleton";
import { pathRowFromRegistration, type PathRow, type Tags } from "../explorer/legacyRows";
import { pathStorage, type StorageResource } from "../explorer/StorageExplorer";
import { middle } from "../attributes/format";
import { DescriptionField } from "../paths/DescriptionField";
import type { AttachedRun } from "../paths/Observation";
import { PathRecord, TagsPart } from "../paths/PathRecord";
import { ExactTime } from "../paths/RelativeTime";
import { locatorPath, storageName, storageRef } from "../storage/storageLabels";
import { RelatedPaths } from "./RelatedPaths";

type StorageKind = "filesystem" | "bucket";

/** PANEL_KEY keeps, in this browser, whether a path's page shows its Registered panel. */
const PANEL_KEY = "varve.registered.open";

/**
 * useRegisteredPanel is whether a path's page shows its Registered panel beside its contents, the
 * default, or leaves the contents the whole width: one choice for every path's page, kept in this
 * browser and read before the first paint. After a press, `focus` names the control that took the
 * place of the one pressed, for the keyboard to land on.
 */
export function useRegisteredPanel(showID: string, hideID: string) {
  const [open, setOpen] = useState(() => {
    try { return window.localStorage.getItem(PANEL_KEY) !== "false"; } catch { return true; }
  });
  const moved = useRef(false);
  useEffect(() => {
    if (!moved.current) return;
    moved.current = false;
    document.getElementById(open ? hideID : showID)?.focus();
  }, [hideID, open, showID]);

  return {
    open,
    toggle() {
      moved.current = true;
      setOpen(!open);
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
export function RegisteredCard({ alone = false, contentsID, detailsID, hide, inventoriesHref, kind, pending = false, relativePath, resource, row, run, stableHref }: {
  /** alone says the page has nothing but this card under its header. */
  alone?: boolean;
  /** contentsID names the page's lenses, which Skip to contents moves focus to; a file's page has none. */
  contentsID?: string;
  /** detailsID names its Refresh details, which a refresh's result opens. */
  detailsID: string;
  /** hide is the control in the panel's head that hides it where it is docked beside the contents (HidePanel). */
  hide?: ReactNode;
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
    return <aside aria-label={`Registered: ${name}`} className="registered-card panel" data-alone={alone || undefined}>
      <div className="registered-head"><Bookmark aria-hidden /><h2>Registered</h2>{hide}</div>
      <div aria-label="Reading the record" className="registered-body registered-skeleton" role="status">
        {[96, 88, 92, 60].map((width) => <Skeleton className="registered-skeleton-row" key={width} style={{ width: `${width}%` }} />)}
      </div>
    </aside>;
  }

  if (!row) {
    const tags = above.row ? appliedTags(above.row) : {};
    return <aside aria-label={`Not registered: ${name}`} className="registered-card panel" data-alone={alone || undefined} data-expanded={shown || undefined} data-unregistered>
      <div className="registered-head"><Bookmark aria-hidden /><h2>Not registered</h2>{hide}</div>
      <div className="registered-body" id={bodyID}>
        <p className="registered-plain">
          This path has no description, tags or attributes of its own.
          {above.row && <> It is inside <LocationLink href={storage.href(above.row.path)} title={above.row.path || storage.name}>{above.row.path ? middle(locationName(above.row.path, storage.name), 32) : "the root"}</LocationLink>, a registered path{Object.keys(tags).length > 0 && ", whose tags apply here"}.</>}
        </p>
        {above.pending
          ? <Skeleton className="registered-skeleton-row" style={{ width: "70%" }} />
          : above.row && Object.keys(tags).length > 0 && <TagsPart canEdit={false} layout="page" path={relativePath} storage={storage} tags={tags} />}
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

  return <aside aria-label={`Registered: ${name}`} className="registered-card panel" data-alone={alone || undefined} data-expanded={shown || undefined}>
    <div className="registered-head">
      <Bookmark aria-hidden fill="currentColor" />
      <h2>Registered</h2>
      {row.registered_at && <span className="registered-when">registered <ExactTime value={row.registered_at} /></span>}
      {hide}
    </div>
    {contentsID && <Button className="registered-skip" onClick={() => document.getElementById(contentsID)?.querySelector<HTMLElement>("a, button")?.focus()} size="xs" variant="ghost">Skip to contents</Button>}
    <div className="registered-body" id={bodyID}>
      {(row.description || canEdit) && <DescriptionField canEdit={canEdit} description={row.description} key={JSON.stringify([resource.id, relativePath, "description"])} path={relativePath} storageID={resource.id} />}
      <RelatedPaths attributes={row.attributes} listed={Boolean(run || resource.inventory_id)} storageID={resource.id} />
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

/** HidePanel is the control in the Registered panel's head that hides the panel; it shows only where the panel is docked. */
export function HidePanel({ id, onHide }: { id: string; onHide(): void }) {
  return <Button aria-expanded aria-label="Hide the Registered panel" className="registered-hide" id={id} onClick={onHide} size="icon-xs" title="Hide this panel" variant="ghost"><ChevronsRight /></Button>;
}

/**
 * ShowPanel stands at the end of a page's title row while its Registered panel is hidden, and
 * brings it back: "Registered", "Not registered" for a path that is not, with how many related
 * paths the panel holds where it has any.
 */
export function ShowPanel({ id, links, onShow, registered }: { id: string; links: number; onShow(): void; registered: boolean }) {
  return <Button aria-expanded={false} className="registered-show" id={id} onClick={onShow} title="Show what the record says of this path" variant="outline">
    <Bookmark aria-hidden fill={registered ? "currentColor" : "none"} />{registered ? "Registered" : "Not registered"}{links > 0 && <span className="secondary"> · {links} {links === 1 ? "link" : "links"}</span>}
  </Button>;
}
