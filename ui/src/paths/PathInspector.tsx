import { vocabulary } from "../api/vocabulary.gen";
import { Check, ChevronDown, ChevronUp, Copy, X } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { useCallback, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import type { BucketProvider, Filesystem } from "../storage/machines";
import type { PathRow } from "../explorer/legacyRows";
import { LocationLink } from "../components/LocationLink";
import { PathText } from "../components/PathRowParts";
import { Button } from "../components/ui/button";
import { LoadingRegion, Notice } from "../components/ui/region";
import { pathRecordQuery } from "../explorer/legacyRows";
import { Sheet, SheetClose, SheetContent, SheetTitle } from "../components/ui/sheet";
import { copyText } from "../lib/clipboard";
import { FilesystemsBelowLine } from "../storage/NestedFilesystems";
import { storageLabel } from "../storage/storageLabels";
import { AttributesField } from "./AttributesField";
import { DescriptionField } from "./DescriptionField";
import { kindLabels } from "./kindLabels";
import { lengthLabel, ON_DISK } from "./metrics";
import { Detail, ExactDetails, observationFacts } from "./Observation";
import { OpenEditorsContext } from "./openEditors";
import { ExactTime, RelativeTime } from "./RelativeTime";
import { TagsField } from "./TagsField";
import { retentionCommand } from "../storage/InventoryRetentionNote";
import { sentence } from "../lib/utils";

/** InspectorStorage identifies the Filesystem or Bucket that holds an inspected path. */
export type InspectorStorage = {
  id: string;
  kind: "filesystem" | "bucket";
  /** name is how the storage is shown: its slug, or a Filesystem's path when it has none. */
  name: string;
  provider?: BucketProvider;
};

type PathInspectorProps = {
  capabilities: string[];
  /** finalFocus receives focus when the sheet closes; by default focus returns to where it was. */
  finalFocus?: RefObject<HTMLElement | null>;
  /** locationHref adds "Open location →"; omit it when the inspector is opened from that location. */
  locationHref?: string;
  /** onNext and onPrevious add row stepping, also on ↓ and ↑; pass null for the end of the list to disable one. */
  onNext?: (() => void) | null;
  onOpenChange(open: boolean): void;
  onPrevious?: (() => void) | null;
  open: boolean;
  path: string;
  /** row is the row the inspector was opened from; it shows at once while the path is read. */
  row?: PathRow | null;
  storage: InspectorStorage;
  /** filesystems is the Filesystem list the page holds, which names the Filesystems a folder's tags do not reach. */
  filesystems?: Filesystem[];
  /** exactOpen opens Exact details at once, as the header's coverage reason does. */
  exactOpen?: boolean;
  /** At a root, the inventory date, if available, its inventories page, and how many inventories it keeps. */
  inventory?: { publishedAt?: string; href: string; retention?: { value: string; storageRef: string } };
  /**
   * At the root of a Mac's boot Data volume, where its machine shows it and where it is scanned:
   * its boot volume group's root and its locator's path.
   */
  placement?: { machinePath: string; scanLocation: string };
  /** stableHref is the same place by its storage's ID, where the page is addressed otherwise. */
  stableHref?: string;
  /**
   * unregistered is the registration action available for a path the record does not hold.
   */
  unregistered?: { onRegister?(): void; registering?: boolean };
  /** listingFacts shows the measurements from the listing that supplied the row. */
  listingFacts?: ReactNode;
};

function finalName(path: string, storageName: string) {
  if (!path) return storageName;

  const trimmed = path.endsWith("/") ? path.slice(0, -1) : path;
  const name = trimmed.split("/").at(-1) || "/";
  return path.endsWith("/") && name !== "/" ? `${name}/` : name;
}

/**
 * PathInspector is the right-hand detail sheet for one path: where it is, its facts, and its
 * editable description, tags and attributes, with the exact evidence collapsed beneath. It
 * reads the path's record itself, so it can open from any list row or from the location page.
 */
export function PathInspector({ finalFocus, onOpenChange, open, ...props }: PathInspectorProps) {
  const popup = useRef<HTMLDivElement>(null);
  const [openEditors, setOpenEditors] = useState(0);
  const reportEditor = useCallback((delta: 1 | -1) => setOpenEditors((count) => count + delta), []);

  // Stepping replaces the details and would drop an unsaved draft, so it waits while an editor is open.
  const held = openEditors > 0;
  const onNext = held && props.onNext !== undefined ? null : props.onNext;
  const onPrevious = held && props.onPrevious !== undefined ? null : props.onPrevious;

  // A pointer open focuses the sheet itself, so no control shows a focus ring; a keyboard open focuses the first control.
  return <Sheet open={open} onOpenChange={onOpenChange}>
    <SheetContent ref={popup} className="path-inspector" finalFocus={finalFocus} initialFocus={(openType) => openType === "keyboard" ? true : popup.current} onKeyDown={(event) => stepWithArrows(event, onPrevious, onNext)} showCloseButton={false} side="inspector">
      <OpenEditorsContext.Provider value={reportEditor}>
        {open && <InspectorBody {...props} held={held} onNext={onNext} onPrevious={onPrevious} />}
      </OpenEditorsContext.Provider>
    </SheetContent>
  </Sheet>;
}

// Arrow keys keep their own meaning in text entry and in the sheet's popups.
const ARROW_KEY_OWNERS = "input, textarea, select, [contenteditable='true'], [role='combobox'], [role='listbox'], [role='menu'], [role='radiogroup']";

/** stepWithArrows moves to the previous or next row on ↑ or ↓ unless the focused control uses the key. */
function stepWithArrows(event: KeyboardEvent<HTMLDivElement>, onPrevious: PathInspectorProps["onPrevious"], onNext: PathInspectorProps["onNext"]) {
  const step = event.key === "ArrowUp" ? onPrevious : event.key === "ArrowDown" ? onNext : undefined;
  const target = event.target as HTMLElement;
  if (!step || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  if (!event.currentTarget.contains(target) || target.closest(ARROW_KEY_OWNERS)) return;

  event.preventDefault();
  // The details remount for the next path; focus inside them moves to the sheet so the keys keep working.
  if (target.closest(".inspector-body")) event.currentTarget.focus({ preventScroll: true });
  step();
}

function InspectorBody({ capabilities, exactOpen, filesystems, held, inventory, listingFacts, locationHref, onNext, onPrevious, path, placement, row, stableHref, storage, unregistered }: Omit<PathInspectorProps, "finalFocus" | "onOpenChange" | "open"> & { held: boolean }) {
  const current = useQuery(pathRecordQuery(storage.id, path));
  // The row's own record shows until the read answers; null means the path is not registered.
  const data = current.data !== undefined ? current.data : row ?? null;
  const stepping = onNext !== undefined || onPrevious !== undefined;
  const heldTitle = held ? "Save or cancel the open edit first" : undefined;

  return <>
    <div className="inspector-header">
      <p className="inspector-trail"><span>{storage.name}</span>{path && <><span aria-hidden className="dim"> / </span><span className="font-mono"><PathText value={path} /></span></>}</p>
      <div className="inspector-controls">
        {stepping && <>
          {/* The ends stay focusable, so stepping onto the last row keeps focus on its control. */}
          <Button aria-label="Previous path" disabled={!onPrevious} focusableWhenDisabled title={heldTitle} onClick={() => onPrevious?.()} size="icon-sm" variant="ghost"><ChevronUp aria-hidden /></Button>
          <Button aria-label="Next path" disabled={!onNext} focusableWhenDisabled title={heldTitle} onClick={() => onNext?.()} size="icon-sm" variant="ghost"><ChevronDown aria-hidden /></Button>
        </>}
        <SheetClose render={<Button aria-label="Close details" size="icon-sm" variant="ghost" />}><X aria-hidden /></SheetClose>
      </div>
    </div>
    <div className="inspector-body">
      <div className="inspector-title-row">
        <SheetTitle aria-label={path || storage.name} className="inspector-title">{finalName(path, storage.name)}</SheetTitle>
        {locationHref && <LocationLink className="inspector-open" href={locationHref}>Open location →</LocationLink>}
      </div>
      {!data && current.isPending && <LoadingRegion label="Loading path…" />}
      {current.error && <Notice kind="error">{sentence(current.error.message)}</Notice>}
      {/* Each path owns its drafts; stepping is held while one is open, so a remount never drops one. */}
      {listingFacts}
      {data && <InspectorDetails key={JSON.stringify([storage.id, path])} capabilities={capabilities} exactOpen={exactOpen} filesystems={filesystems} inventory={inventory} path={path} placement={placement} row={data} stableHref={stableHref} storage={storage} />}
      {!data && !current.isPending && !current.error && <>
        <div className="location-unregistered">
          <p className="secondary">This path is not registered</p>
          {unregistered?.onRegister && <Button aria-label="Register this path" disabled={unregistered.registering} onClick={unregistered.onRegister} variant="outline">{unregistered.registering ? "Registering…" : "Register"}</Button>}
        </div>
        {/* The tags the listing says it inherits, read only: setting one would register the path. */}
        {row?.tags && Object.keys(row.tags).length > 0 && <div className="inspector-section">
          <h3>Tags</h3>
          <TagsField canEdit={false} effective={row.tags} path={path} storageID={storage.id} variant="rows" />
        </div>}
      </>}
    </div>
  </>;
}

function InspectorDetails({ capabilities, exactOpen, filesystems, inventory, path, placement, row, stableHref, storage }: Pick<PathInspectorProps, "exactOpen" | "filesystems" | "inventory" | "placement" | "stableHref"> & {
  capabilities: string[];
  path: string;
  row: PathRow;
  storage: InspectorStorage;
}) {
  const facts = new Map(observationFacts(row).map((fact) => [fact.label, fact]));
  const kind = row.kind === null ? "never refreshed" : <span title={row.kind}>{kindLabels[row.kind]}</span>;
  const fact = (label: string) => {
    const entry = facts.get(label);
    return <Detail contractLabel={entry?.contractLabel} label={label} value={entry?.value ?? "—"} />;
  };

  return <>
    <dl aria-label="Path facts" className="facts-grid">
      <Detail label="Storage" value={<>{storage.name} <span className="secondary">· {storageLabel(storage.kind, storage.provider)}</span></>} />
      <Detail contractLabel="registered_at" label="Registered" value={!row.registered ? "Not registered" : row.registered_at ? <ExactTime value={row.registered_at} /> : "unknown"} />
      {fact("Refreshed")}
      {facts.get(ON_DISK)?.value && fact(ON_DISK)}
      {fact(lengthLabel(storage.kind))}
      {fact("Files")}
      {placement && <Detail label="Machine path" value={<PathText value={placement.machinePath} />} />}
      {placement && <Detail label="Scan location" value={<PathText value={placement.scanLocation} />} />}
      {inventory && <Detail label={inventory.publishedAt ? vocabulary["inventory-date"].term : vocabulary["inventory"].term} value={<>{inventory.publishedAt ? <RelativeTime value={inventory.publishedAt} /> : "None"} · <LocationLink href={inventory.href}>All inventories</LocationLink></>} />}
      {inventory?.retention && <Detail label="Inventory retention" value={<>{inventory.retention.value}. Change it with <code>{retentionCommand(inventory.retention.storageRef)}</code>.</>} />}
      {stableHref && <Detail label="Stable link" value={<StableLink href={stableHref} />} />}
    </dl>
    <section aria-label="Refresh details" className="inspector-section">
      <h3>Refresh details</h3>
      <dl className="facts-grid">
        <Detail contractLabel="kind" label="Found as" value={kind} />
        {fact("Coverage")}
      </dl>
    </section>
    {row.registered && <>
      <div className="inspector-section">
        <h3>Description</h3>
        <DescriptionField canEdit={capabilities.includes("descriptions.direct")} description={row.description} path={path} storageID={storage.id} />
      </div>
      <div className="inspector-section">
        <h3>Tags</h3>
        <TagsField canEdit={capabilities.includes("tags.direct")} effective={row.tags} entryNote={storage.kind === "filesystem" && <FilesystemsBelowLine filesystems={filesystems} path={path} storageID={storage.id} />} path={path} storageID={storage.id} variant="rows" />
      </div>
      {capabilities.includes("paths.attributes") && <div className="inspector-section">
        <h3>Attributes</h3>
        <AttributesField attributes={row.attributes} canEdit path={path} storageID={storage.id} />
      </div>}
    </>}
    <ExactDetails open={exactOpen} row={row} />
  </>;
}

/**
 * StableLink is the same place by its storage's ID, which keeps naming it after a machine or a
 * path is renamed: a real link, with a button that copies its full address.
 */
export function StableLink({ href }: { href: string }) {
  const [copied, setCopied] = useState(false);
  return <span className="inline-flex flex-wrap items-center gap-1">
    <LocationLink href={href} title="A registered path is identified by its storage and its path. This link uses the Filesystem ID, which never changes.">{href}</LocationLink>
    <Button aria-label="Copy stable link" onClick={() => void copyText(new URL(href, window.location.origin).href).then(() => setCopied(true), () => undefined)} size="icon-xs" title={copied ? "Copied!" : "Copy stable link"} variant="ghost">{copied ? <Check aria-hidden /> : <Copy aria-hidden />}</Button>
  </span>;
}
